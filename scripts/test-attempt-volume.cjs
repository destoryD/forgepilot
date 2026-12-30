"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");
const path=require("node:path");
const {createHash}=require("node:crypto");
const digest=value=>createHash("sha256").update(value).digest("hex");

// A paused, disposable controller. The latest review lost its backup response
// before shutdown. Let startup settle it, then restart from the resulting disk
// state. Only the final UI checks for invalid or unexpected data use mocks.
module.exports=async function attemptVolume({page,url,repo,data,headers,snap,startControl,stopControl}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(page.url(),"about:blank");
  const original=path.join(data,"live.json"),before=digest(fs.readFileSync(original));
  const id="ba5e000000013201",title="核对支付回调的重复处理";
  const start=Date.now()-120000;
  const at=seconds=>new Date(start+seconds*1000).toISOString();
  const call=(attempt,second,stage,name,model,status,cost,extra={})=>({
    attempt,time:at(second),name,stage,model,provider:"default",status,duration_ms:480,
    usage:{prompt_tokens:cost?1000:0,completion_tokens:cost?250:0},cost_usd:cost,...extra
  });
  // A zero-cost interrupted attempt is allowed to reuse its number. The
  // oldest summary no longer has a corresponding batch of retained calls.
  const calls=[
    call(2,11,"plan","规划","planner-interrupted","failed",0),
    call(2,21,"plan","规划","planner-current","ok",.005),
    call(2,22,"code","主 Agent","writer-primary","failed",0,{rate_limit_retries:1}),
    call(2,24,"code","主 Agent","writer-backup","ok",.025,{fallback:true}),
    call(2,28,"review","审查","review-primary","failed",.02),
    call(3,45,"review","审查","review-primary","failed",.005)
  ];
  const history=[
    {attempt:1,started_at:at(0),finished_at:at(6),status:"retry",failure:"测试失败",calls:2,cost_usd:.01},
    {attempt:2,started_at:at(10),finished_at:at(12),status:"interrupted",calls:1,cost_usd:0},
    {attempt:2,started_at:at(20),finished_at:at(29),status:"failed",failure:"审查未通过",calls:4,cost_usd:.05},
    {attempt:3,started_at:at(40),status:"reviewing",review_source_attempt:2,calls:1,cost_usd:.005}
  ];
  const task={id,title,repo:repo.name,base:repo.base,branch:"forgepilot/"+id,key:digest(id),source:"manual",
    status:"reviewing",attempt:3,max_attempts:3,created_at:at(0),updated_at:at(46),cost_usd:.065,agent_calls:calls};
  const pending={task_id:id,repo:repo.name,attempt:3,attempt_started_at:at(40),started_at:at(46),
    stage:"review",name:"审查",slot:"reviewer",provider:"default",model:"review-backup",fallback:true,estimate_usd:.125};
  const seed={mode:"live",schema_version:10,paused:true,tasks:[task],history:{[id]:history},inflight_calls:[pending]};
  const endpoint="attempts?id="+id;
  const get=async route=>{
    const res=await fetch(url+"/api/"+route,{headers,redirect:"error"});
    assert.equal(res.status,200,route);
    return res.json();
  };
  const read=async()=>{
    const state=await get("state");
    assert.ok(state.paused && !state.history && !state.inflight_calls);
    assert.equal(state.tasks.length,1);
    const [current]=state.tasks;
    assert.equal(current.id,id);
    assert.equal(current.status,"failed");
    assert.equal(current.agent_calls.length,7);
    assert.equal(current.cost_usd,.19);
    const body=await get("v1/"+endpoint);
    assert.deepEqual(await get(endpoint),body);
    assert.doesNotMatch(JSON.stringify(body),/inflight_calls|attempt_started_at|estimate_usd|journal_digest/);
    assert.doesNotMatch(JSON.stringify(body),/settings_at_claim|revision/);
    const attempts=body.attempts;
    assert.deepEqual(attempts.map(a=>a.attempt),[3,2,2,1]);
    const [recovered,retry,interrupted,missing]=attempts;
    assert.equal(missing.calls,2);
    assert.equal(missing.cost_usd,.01);
    assert.equal(missing.calls_incomplete,true);
    assert.ok(!("agent_calls" in missing));
    for (const a of [recovered,retry,interrupted]) {
      assert.ok(!a.calls_incomplete);
      assert.equal(a.agent_calls.length,a.calls);
      assert.ok(Math.abs(a.agent_calls.reduce((n,c)=>n+c.cost_usd,0)-a.cost_usd)<1e-10);
    }
    assert.deepEqual(interrupted.agent_calls,current.agent_calls.slice(0,1));
    assert.deepEqual(retry.agent_calls,current.agent_calls.slice(1,5));
    assert.deepEqual(recovered.agent_calls,current.agent_calls.slice(5));
    assert.equal(retry.agent_calls[1].rate_limit_retries,1);
    assert.ok(retry.agent_calls[2].fallback);
    assert.equal(recovered.review_source_attempt,2);
    assert.equal(recovered.status,"interrupted");
    assert.equal(recovered.estimated,true);
    const last=recovered.agent_calls.at(-1);
    assert.ok(last.fallback && last.estimated && last.status==="failed");
    assert.equal(last.cost_usd,.125);
    assert.equal(last.duration_ms,0);
    assert.deepEqual(last.usage,{prompt_tokens:0,completion_tokens:0});
    return body;
  };
  const desktop=page.viewportSize(),dir=fs.mkdtempSync(path.join(data,"attempts-"));
  const volume=path.join(dir,"live.json");
  try {
    fs.writeFileSync(volume,JSON.stringify(seed),{flag:"wx"});
    await startControl(dir);
    const settled=await read();
    assert.ok(settled.attempts.every(a=>!Object.hasOwn(a,"settings_snapshot")));
    const settings=await get("settings");
    assert.match(settings.revision,/^[a-f0-9]{64}$/);
    await stopControl();
    const disk=JSON.parse(fs.readFileSync(volume,"utf8"));
    assert.ok(disk.paused && !disk.inflight_calls && !disk.pending);
    assert.doesNotMatch(JSON.stringify(disk.history),/agent_calls|calls_incomplete/);
    // Same counter, different deployments. An older reference must never
    // point to the current or retained settings just because the numbers match.
    assert.equal(disk.settings.version,0);
    disk.history[id][3].settings_at_claim={version:0,revision:settings.revision};
    disk.history[id][2].settings_at_claim={version:0,revision:digest("previous deployment")};
    fs.writeFileSync(volume,JSON.stringify(disk));
    settled.attempts[0].settings_snapshot={version:0,state:"current"};
    settled.attempts[1].settings_snapshot={version:0,state:"unavailable"};
    await startControl(dir);
    assert.deepEqual(await read(),settled);

    await page.goto(url);
    await page.locator("#rows .task-link").filter({hasText:title}).click();
    const load=async button=>{
      const [response]=await Promise.all([
        page.waitForResponse(r=>r.url()===url+"/api/"+endpoint && r.request().method()==="GET"),
        page.click(button)
      ]);
      assert.deepEqual(await response.json(),settled);
      await page.waitForSelector('#attempts-list [data-attempt-number="1"] .attempt-incomplete');
    };
    await load("#attempts-open");
    const cards=page.locator("#attempts-list [data-attempt-number]");
    assert.deepEqual(await cards.evaluateAll(nodes=>nodes.map(n=>n.dataset.attemptNumber)),["3","2","2","1"]);
    const [latest,second,earlier,oldest]=[0,1,2,3].map(i=>cards.nth(i));
    const line=".attempt-settings";
    assert.equal(await cards.locator(line).count(),2);
    assert.equal(await latest.locator(line+" strong").innerText(),"领取时设置 · 版本 0");
    assert.equal(await latest.locator(line+" span").innerText(),"当前仍生效");
    assert.match(await second.locator(line).innerText(),/原设置已不可查/);
    assert.equal(await second.locator(line+" button").count(),0);
    assert.equal(await earlier.locator(line).count(),0);
    assert.equal(await cards.locator(".attempt-comparison").count(),0);
    await snap("attempt-settings-current");
    assert.equal(await oldest.locator(".attempt-call,details.attempt-calls").count(),0);
    assert.ok((await oldest.locator(".attempt-incomplete").innerText()).trim());
    const expand=async(card,count)=>{
      const details=card.locator("details.attempt-calls");
      if (!await details.evaluate(el=>el.open)) await details.locator(":scope > summary").click();
      const entries=details.locator(".attempt-call");
      await entries.first().waitFor();
      assert.equal(await entries.count(),count);
      return entries;
    };
    const firstCalls=await expand(earlier,1);
    assert.match(await firstCalls.first().innerText(),/planner-interrupted/);
    const secondCalls=await expand(second,4);
    assert.doesNotMatch(await second.innerText(),/planner-interrupted/);
    assert.match(await secondCalls.filter({hasText:"writer-backup"}).innerText(),/备用/);
    await second.evaluate(el=>el.scrollIntoView({block:"center"}));
    await snap("attempt-calls");
    const recovered=await expand(latest,2);
    const unknown=await recovered.filter({hasText:"review-backup"}).innerText();
    assert.match(unknown,/耗时未知/);
    assert.match(unknown,/估算/);
    assert.match(unknown,/0\.125/);
    assert.match(await secondCalls.filter({hasText:"writer-primary"}).innerText(),/限流重试 1 次/);
    for (const width of [375,320]) {
      await page.setViewportSize({width,height:812});
      await latest.evaluate(el=>el.scrollIntoView({block:"center"}));
      assert.ok(await page.locator("#attempts-dialog,.attempt-card,details.attempt-calls[open] .attempt-call").evaluateAll(nodes=>
        nodes.every(el=>el.clientWidth>0 && el.scrollWidth<=el.clientWidth+1)),"attempt overflow at "+width);
      if (width===375) await snap("mobile-attempt-calls");
    }
    await load("#attempts-refresh");
    assert.equal(await cards.count(),4);
    assert.deepEqual(await read(),settled);
    await page.keyboard.press("Escape");
    await page.click("#detail [data-close]");
    await page.setViewportSize(desktop);
    const wasDark=await page.getAttribute("html","data-theme")==="dark";
    if(!wasDark) await page.click("#nav-theme");
    await page.locator("#rows .task-link").filter({hasText:title}).click();
    await load("#attempts-open");
    await expand(latest,2);
    await page.setViewportSize({width:320,height:812});
    assert.equal(await page.getAttribute("html","data-theme"),"dark");
    await snap("dark-attempt-calls");
    await page.click("#attempts-close");
    await page.click("#detail [data-close]");
    await page.setViewportSize(desktop);
    if(!wasDark) await page.click("#nav-theme");
    await page.locator("#rows .task-link").filter({hasText:title}).click();
    await load("#attempts-open");
    const openHistory=async()=>{
      const requests=[];
      const track=req=>{
        const path=new URL(req.url()).pathname;
        if (req.method()!=="GET" || path.startsWith("/api/settings/versions/")) requests.push(path);
      };
      page.on("request",track);
      try {
        await latest.locator(line+" button").click();
        await page.waitForSelector("#pref-panel-history");
        await page.waitForSelector("#attempts-dialog",{state:"detached"});
        assert.equal(new URL(page.url()).hash,"#/history");
        assert.equal(await page.locator("#attempts-dialog,dialog[open]").count(),0);
        assert.deepEqual(requests,[]);
      } finally {page.off("request",track);}
    };
    await openHistory();
    assert.equal((await get("settings")).revision,settings.revision);
    await page.click("#pref-tab-jobs");
    await page.fill("#pref-daily_tasks",String(settings.config.daily_tasks===1000000?999999:settings.config.daily_tasks+1));
    const [saved]=await Promise.all([
      page.waitForResponse(r=>r.url()===url+"/api/settings" && r.request().method()==="POST"),
      page.click("#pref-save")
    ]);
    assert.equal(saved.status(),200);
    await page.waitForFunction(()=>!document.querySelector("#pref-editor").disabled && document.querySelector("#pref-save").disabled);
    const changed=await get("settings");
    assert.notEqual(changed.revision,settings.revision);
    assert.equal(changed.versions[0].id,settings.revision);
    assert.equal(changed.versions[0].version,0);
    settled.attempts[0].settings_snapshot.state="retained";
    settled.attempts[0].settings_comparison={current_version:1,changed_fields:["daily_tasks"]};
    assert.deepEqual(await read(),settled);
    await page.goto(url+"/#/tasks/"+id);
    await page.waitForSelector("#task-detail-page[open] #attempts-open");
    await load("#attempts-open");
    assert.match(await latest.locator(line).innerText(),/历史版本已留存/);
    assert.equal(await second.locator(line+" button").count(),0);
    await snap("attempt-settings-retained");
    const comparison=latest.locator(".attempt-comparison"),toggle=comparison.locator("summary");
    assert.equal(await cards.locator(".attempt-comparison").count(),1);
    assert.equal(await comparison.evaluate(el=>el.open),false);
    assert.equal(await toggle.innerText(),"与当前版本 1 相比，1 项设置不同");
    await toggle.click();
    assert.deepEqual(await comparison.locator("li").allTextContents(),["每日任务限额"]);
    assert.match(await comparison.innerText(),/全局在线设置.*可能不影响本任务/);
    assert.doesNotMatch(await comparison.innerText(),/daily_tasks|[a-f0-9]{64}/);
    await snap("attempt-settings-comparison");
    await toggle.click();
    await page.setViewportSize({width:320,height:812});
    assert.ok(await cards.locator(line).evaluateAll(rows=>rows.length===2 && rows.every(el=>
      el.clientWidth>0 && el.scrollWidth<=el.clientWidth+1)));
    await snap("mobile-attempt-settings");
    await toggle.press("Enter");
    await comparison.locator("li").waitFor();
    await comparison.evaluate(el=>el.scrollIntoView({block:"center"}));
    assert.ok(await comparison.evaluate(el=>el.clientWidth>0 && el.scrollWidth<=el.clientWidth+1));
    await snap("mobile-attempt-settings-comparison");
    await openHistory();
    assert.match(await page.innerText("#pref-panel-history .pf-versions"),/版本 0/);
    assert.equal((await get("settings")).revision,changed.revision);
    await page.setViewportSize(desktop);
    // A new revision can have exactly the values of the retained version.
    await page.click("#pref-reset");
    const [reset]=await Promise.all([
      page.waitForResponse(r=>r.url()===url+"/api/settings" && r.request().method()==="POST"),
      page.click("#pref-prompt[open] #pref-accept")
    ]);
    assert.equal(reset.status(),200);
    assert.equal(reset.request().postDataJSON().reset,true);
    await page.waitForSelector("#pref-editor:enabled");
    const restored=await get("settings");
    assert.deepEqual(restored.config,settings.config);
    assert.notEqual(restored.revision,settings.revision);
    settled.attempts[0].settings_comparison={current_version:2,changed_fields:[]};
    assert.deepEqual(await read(),settled);
    await page.click("#pref-close");
    await page.locator("#rows .task-link").filter({hasText:title}).click();
    await load("#attempts-open");
    assert.equal(await comparison.innerText(),"与当前在线设置一致（版本 2）");
    assert.equal(await toggle.count(),0);
    assert.equal(await latest.locator(line+" button").count(),1);
    await checkVisibility({page,url,endpoint,id,rows:settled.attempts});
    console.log("Attempt details, reused numbers, missing history and single-charge recovery across restart verified");
  } finally {
    await page.goto("about:blank").catch(()=>{});
    await stopControl();
    assert.equal(path.dirname(dir),path.resolve(data));
    fs.rmSync(dir,{recursive:true,force:true});
    assert.equal(digest(fs.readFileSync(original)),before);
    await page.setViewportSize(desktop);
  }
};

// Deliberately return the administrator's attempt response for less privileged
// identities to check the browser's independent visibility guard.
async function checkVisibility({page,url,endpoint,id,rows}) {
  const sample=rows[0],snapshot=sample.settings_snapshot;
  const invalid=[
    {simulated:true},{hidden:true},{replay:true},
    ...[{version:"0"},{version:-1},{version:2**53},{state:"__proto__"},{revision:"private"}]
      .map(fields=>({settings_snapshot:{...snapshot,...fields}}))
  ].map(extra=>({...sample,...extra}));
  let role="admin",selected=false,mode="live",projection=invalid;
  const match=url+"/api/**";
  const inject=async route=>{
    const request=route.request(),target=request.url();
    if (request.method()!=="GET") return route.continue();
    if (target===url+"/api/"+endpoint && role==="admin" && !selected && mode==="live")
      return route.fulfill({json:{attempts:projection}});
    if (target===url+"/api/access/me" && (role!=="admin" || selected)) {
      const response=await route.fetch({maxRedirects:0});
      return route.fulfill({response,json:{...await response.json(),role,scope:selected?"selected":"all"}});
    }
    if (target===url+"/api/state?view=summary" && mode==="demo") {
      const response=await route.fetch({maxRedirects:0});
      return route.fulfill({response,json:{...await response.json(),mode}});
    }
    return route.continue();
  };
  await page.route(match,inject);
  try {
    for ([role,selected,mode] of [["admin",false,"live"],["operator",false,"live"],
      ["admin",true,"live"],["admin",false,"demo"]]) {
      await page.goto("about:blank");
      await page.goto(url+"/#/tasks/"+id);
      await page.click("#task-detail-page[open] #attempts-open");
      await page.waitForSelector("#attempts-list .attempt-card");
      assert.deepEqual(await page.evaluate(()=>[accessRole,scopedAccess,state.mode]),[role,selected,mode]);
      const bad=role==="admin" && !selected && mode==="live";
      assert.equal(await page.locator("#attempts-list .attempt-card").count(),bad?invalid.length:rows.length);
      assert.equal(await page.locator(".attempt-settings").count(),0);
      assert.equal(await page.locator(".attempt-comparison").count(),0);
      if (bad) await checkComparisons(page,sample,async batch=>{
        projection=batch;
        await page.click("#attempts-refresh");
        await page.waitForSelector("#attempts-refresh:enabled");
        assert.equal(await page.locator("#attempts-list .attempt-card").count(),batch.length);
      });
    }
  } finally { await page.unroute(match,inject); }
}

async function checkComparisons(page,sample,refresh) {
  const valid={current_version:2,changed_fields:["agents","workers"]};
  const bad=[
    undefined,null,{},[],{...valid,revision:"private-sentinel"},
    ...[0,-1,2.5,"2",2**53].map(current_version=>({...valid,current_version})),
    ...[null,"model",[null],["__proto__"],["agents","agents"],["workers","agents"],
      ["agents","<b>private-sentinel</b>"]].map(changed_fields=>({...valid,changed_fields}))
  ].map(settings_comparison=>({...sample,settings_comparison}));
  for (const state of ["current","unavailable"]) {
    bad.push({...sample,settings_snapshot:{version:0,state},settings_comparison:valid});
  }
  const panel=page.locator(".attempt-comparison");
  for (let i=0;i<bad.length;i+=8) {
    const batch=bad.slice(i,i+8);
    await refresh(batch);
    assert.equal(await page.locator(".attempt-settings").count(),batch.length);
    assert.equal(await panel.count(),0);
    assert.doesNotMatch(await page.innerText("#attempts-list"),/private-sentinel/);
  }
  const fields=["agents","daily_prs","daily_tasks","daily_usd","disabled_repos","input_per_million_usd",
    "issue_label","max_files","max_lines","max_retries","model","model_concurrency","model_routes",
    "output_per_million_usd","poll_minutes","prompt_templates","repo_policies","require_approval",
    "review_model","scan_minutes","scanners","timeout_minutes","workers","workflow"];
  await refresh([{...sample,settings_comparison:{current_version:Number.MAX_SAFE_INTEGER,changed_fields:fields}}]);
  assert.equal(await panel.count(),1);
  await panel.locator("summary").click();
  const labels=await panel.locator("li").allTextContents();
  assert.equal(new Set(labels).size,fields.length);
  assert.ok(labels.every(name=>/[\u4e00-\u9fff]/.test(name) && !name.includes("_")));
  assert.match(await panel.innerText(),/9007199254740991.*24 项设置不同/);
  const desktop=page.viewportSize();
  try {
    await page.setViewportSize({width:320,height:812});
    assert.ok(await page.locator(".attempt-comparison,.attempt-settings,.attempt-card").evaluateAll(nodes=>
      nodes.every(el=>el.clientWidth>0 && el.scrollWidth<=el.clientWidth+1)));
  } finally {await page.setViewportSize(desktop);}
}
