"use strict";
const assert=require("node:assert/strict");

// Only replace GET responses in liveCatalog's disposable, paused controller.
// No job, inference request or change to the persisted accounting is needed.
module.exports=async function pendingCallsUI({page,url,id,snap=async()=>{}}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  assert.match(id,/^[0-9a-f]{16}$/);
  assert.ok(await page.evaluate(()=>state.mode==="live" && state.paused && window.pilotIsAdmin()));
  const viewport=page.viewportSize(), theme=await page.getAttribute("html","data-theme");
  const {task,summary,tag}=await page.evaluate(async id=>({
    task:await window.pilotAPI("tasks/"+id),summary:state,tag:stateTag
  }),id);
  const other=id==="c149000000000002"?"c149000000000003":"c149000000000002";
  const now=Date.now(), time=ms=>new Date(now-ms).toISOString();
  const row={...summary.tasks.find(t=>t.id===id),attempt:2,max_attempts:3,paused:false,archived:false,
    created_at:time(120000),updated_at:time(0),title:"为已付款订单补充重复扣款检查",status:"running",cost_usd:0};
  assert.equal(row.id,id);
  const reviewRow={...row,id:other,status:"reviewing",title:"核对订单取消后的退款状态"};
  const plan={attempt:2,stage:"plan",name:"任务规划",provider:"primary",model:"plan-v1",fallback:false,
    started_at:time(22000).replace("Z","123456Z"),estimate_usd:.017};
  const risk={...plan,name:"风险检查",model:"risk-v2",started_at:time(18000),estimate_usd:.008};
  const backup={...risk,fallback:true,provider:"standby",model:"risk-backup",started_at:time(6000),estimate_usd:.004};
  const code={...plan,stage:"code",name:"主 Agent",model:"patch-v3"};
  const review={...plan,stage:"review",name:"独立审查",model:"review-v2"};
  const settled=(call,cost_usd,duration_ms,status="ok")=>({
    attempt:call.attempt,stage:call.stage,name:call.name,provider:call.provider,model:call.model,
    fallback:call.fallback,time:new Date(Date.parse(call.started_at)+duration_ms).toISOString(),
    status,cost_usd,duration_ms,usage:{prompt_tokens:12,completion_tokens:2}
  });
  const partial=[settled(plan,.0000002,3),settled(risk,.001,12000,"failed")];
  const unexpected=[],validators=[];
  let pending=[plan,risk],calls=[],role="admin",mode="live";
  const match=u=>u.origin===url && u.pathname.startsWith("/api/");
  const inject=async route=>{
    const req=route.request(), path=new URL(req.url()).pathname;
    if (req.method()!=="GET") {
      unexpected.push(req.method()+" "+path);
      return route.abort();
    }
    const item=[row,reviewRow].find(t=>path==="/api/tasks/"+t.id);
    if (item) {
      validators.push(req.headers()["if-none-match"]);
      const records=item===row?calls:[];
      const json={...task,...item,branch:"forgepilot/"+item.id,error:"",logs:[],agent_calls:records,
        cost_usd:records.reduce((sum,c)=>sum+c.cost_usd,0),pending_calls:item===row?pending:[review]};
      return route.fulfill({json,headers:{"X-State-Tag":tag,ETag:'"pending-'+validators.length+'"'}});
    }
    if (req.url()===url+"/api/state?view=summary") {
      const json={...summary,mode,running:2,tasks:[row,reviewRow],actions:{},task_estimates:{}};
      return route.fulfill({json,headers:{"X-State-Tag":tag,ETag:'"pending-summary"'}});
    }
    if (path==="/api/access/me" && role!=="admin") {
      const response=await route.fetch({maxRedirects:0});
      return route.fulfill({response,json:{...await response.json(),role}});
    }
    if (/^\/api\/(tasks\/|workflows\/|providers|models)/.test(path)) {
      unexpected.push(path);
      return route.abort();
    }
    return route.continue();
  };
  const panel=page.locator("#pending-calls"), rows=panel.locator("li.pending-call");
  const log=page.locator("#detail-body .agent-log");
  const loaded=key=>page.waitForFunction(key=>selected===key && detailReady() &&
    document.querySelector("#detail-body .ref")?.textContent===key,key);
  const login=async()=>{
    await page.reload();
    await page.waitForSelector("#rows .task-link");
  };
  const open=async()=>{
    await page.click('#rows tr[data-id="'+id+'"] .task-link');
    await loaded(id);
    await page.waitForSelector("#detail:modal .meta");
  };
  const close=async()=>{
    await page.click("#detail [data-close]");
    await page.waitForSelector("#detail-body .meta",{state:"detached"});
  };
  const check=async expected=>{
    await panel.waitFor();
    const text=await panel.innerText(), phase={plan:"规划",code:"编码",review:"审查"};
    assert.match(text,/已登记，待结算/);
    assert.equal(await page.locator("#detail-body .status").first().innerText(),phase[expected[0].stage]+"中");
    assert.ok(text.includes("第 2 次 · "+phase[expected[0].stage]+" · "+expected.length+" 个角色"));
    assert.equal(await rows.count(),expected.length);
    for (const call of expected) {
      const entry=rows.filter({hasText:call.name});
      assert.equal(await entry.locator("b").innerText(),call.name);
      assert.ok((await entry.locator("code").innerText()).includes(call.provider+" / "+call.model));
      assert.ok((await entry.locator("time").innerText()).trim());
      assert.equal(await entry.locator("time").getAttribute("datetime"),call.started_at);
      assert.ok((await entry.locator(".pending-estimate").innerText()).includes("$"+call.estimate_usd));
      assert.equal((await entry.innerText()).includes("备用"),call.fallback);
    }
  };
  const hidden=async()=>{
    assert.equal(await page.locator("#pending-calls,#pending-calls-refresh").count(),0);
    assert.doesNotMatch(await page.innerText("#detail-body"),/已登记，待结算|plan-v1|risk-v2|review-v2|patch-v3|private\.invalid/);
  };
  const refresh=async(next,records=[])=>{
    pending=next;
    calls=records;
    const n=validators.length;
    await Promise.all([page.waitForResponse(r=>r.url()===url+"/api/tasks/"+id),page.click("#pending-calls-refresh")]);
    await loaded(id);
    assert.equal(validators.length,n+1);
    assert.equal(validators[n],'"pending-'+n+'"',"refresh must revalidate the displayed task");
  };
  await page.route(match,inject);
  try {
    await page.setViewportSize({width:1360,height:880});
    await login();
    await open();
    await check([plan,risk]);
    assert.equal(await log.count(),0);
    await page.click("#detail-page-open");
    await page.waitForSelector("#task-detail-page[open] #pending-calls");
    await check([plan,risk]);
    await panel.evaluate(el=>el.scrollIntoView({block:"center"}));
    await snap("pending-calls");
    await refresh([backup],partial);
    await check([backup]);
    assert.doesNotMatch(await panel.innerText(),/plan-v1|risk-v2/);
    const paid=await log.locator("li").filter({hasText:plan.name}).innerText();
    assert.ok(paid.includes("$0.0000002") && paid.includes("3 毫秒"),paid);
    await page.setViewportSize({width:320,height:740});
    await page.evaluate(async()=>{
      document.documentElement.dataset.theme="dark";
      await new Promise(requestAnimationFrame);
      await Promise.allSettled(document.getAnimations().filter(a=>a instanceof CSSTransition).map(a=>a.finished));
    });
    await panel.evaluate(el=>el.scrollIntoView({block:"center"}));
    for (const selector of ["html","#task-detail-page","#detail-body","#pending-calls",".pending-call"]) {
      assert.ok(await page.locator(selector).evaluate(el=>el.scrollWidth<=el.clientWidth+1),"overflow "+selector);
    }
    await snap("mobile-pending-calls");
    await page.setViewportSize(viewport);
    await page.evaluate(value=>document.documentElement.dataset.theme=value||"light",theme);
    await refresh(undefined,[...partial,settled(backup,.002,730)]);
    assert.equal(await panel.count(),0);
    assert.equal(await log.locator("li").count(),3);
    assert.match(await log.innerText(),/risk-backup/);

    // The shared host must release the previous task's pending and settled rows.
    await page.evaluate(key=>window.ForgeNavigation.open("tasks/"+key),other);
    await loaded(other);
    await check([review]);
    assert.equal(await log.count(),0);
    pending=[code];
    calls=[];
    await page.goBack();
    await loaded(id);
    await check([code]);
    assert.doesNotMatch(await page.innerText("#detail-body"),/review-v2|risk-backup/);
    await page.click("#task-page-back");
    await page.waitForSelector("#task-workspace");
    assert.equal(await panel.count(),0);

    const seven=Array.from({length:7},(_,i)=>({...plan,name:"分析 "+(i+1)}));
    pending=seven;
    await open();
    await check(seven);
    await close();
    for (const invalid of [null,[],[...seven,risk],[{...plan,name:"Design"},{...risk,name:"design"}],
      [plan,code],[review],[code,{...code,name:"另一角色"}],
      [plan,{...risk,attempt:1}],[{...plan,stage:"unknown"}],[{...plan,model:"\u200b\u0300"}],
      [plan,{...risk,provider:"https://private.invalid"}],[{...plan,name:""}],
      [{...plan,started_at:"2026-02-29T10:00:00Z"}],[{...plan,started_at:"2026-02-28T10:00:00+08:00"}],
      [{...plan,estimate_usd:-1}],[{...plan,fallback:undefined}]]) {
      pending=invalid;
      await open();
      await hidden();
      await close();
    }
    pending=[plan,risk];
    for ([role,mode] of [["operator","live"],["admin","demo"]]) {
      await login();
      assert.ok(await page.evaluate(([r,m])=>accessRole===r && state.mode===m,[role,mode]));
      await open();
      await hidden();
      await close();
    }
    assert.deepEqual(unexpected,[]);
    console.log("Pending calls, partial settlement, precision, task navigation and role restrictions verified");
  } finally {
    await page.unroute(match,inject);
    await page.setViewportSize(viewport);
    await login();
  }
};
