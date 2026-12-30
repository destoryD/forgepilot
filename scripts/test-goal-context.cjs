"use strict";
const assert=require("node:assert/strict");

// Use the disposable native-protocol controller after the live catalog test.
// Pause before adding a real two-step goal. No task can reach a worker.
exports.settings=async function goalContextSettings({page,url,repo,headers,snap=async()=>{}}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  const request=(name,data)=>fetch(url+"/api/"+name,{headers,redirect:"error",
    ...(data?{method:"POST",body:JSON.stringify(data)}:{})});
  const get=async name=>{
    const res=await request(name);
    assert.equal(res.status,200);
    return res.json();
  };
  const input='#pref-workflow [data-work="goal_context_files"]';
  const save=async n=>{
    await page.fill(input,String(n));
    const sent=page.waitForResponse(r=>r.url()===url+"/api/settings" && r.request().method()==="POST");
    await page.click("#pref-save");
    const res=await sent;
    assert.equal(res.status(),200);
    assert.equal(res.request().postDataJSON().values.workflow.goal_context_files,n);
    await page.waitForFunction(()=>!document.querySelector("#pref-editor").disabled);
    const current=await get("settings");
    assert.equal(current.config.workflow.goal_context_files||0,n);
    assert.equal(current.config.workflow.pause_review_failure,true);
  };
  const old=await get("settings");
  assert.equal(old.config.workflow.goal_context_files,8);
  assert.equal((await request("pause",{paused:true})).status,200);
  assert.ok((await get("state?view=summary")).paused);
  for(const bad of [9,-1,1.5,null,"4"]) {
    const values={workflow:{...old.config.workflow,goal_context_files:bad}};
    const response=await request("settings",{revision:old.revision,values});
    assert.ok([400,409].includes(response.status));
  }
  assert.equal((await get("settings")).revision,old.revision);
  await page.click("#settings-open");
  await page.click("#pref-tab-workflow");
  assert.equal(await page.inputValue(input),"8");
  const cap='#pref-workflow [data-work="scan_limit"]';
  const prior=await page.inputValue(cap);
  for (const raw of ["10001","-1","1.5","1e-999","0","1","10000"]) {
    await page.fill(cap,raw);
    assert.equal(await page.getAttribute(cap,"aria-invalid"),["0","1","10000"].includes(raw)?null:"true");
  }
  await page.fill(cap,prior);
  for (const bad of ["9","1.5","-1","1e-999"]) {
    await page.fill(input,bad);
    assert.equal(await page.getAttribute(input,"aria-invalid"),"true");
  }
  await save(0);
  const plan=await request("goals",{title:"核对支付状态",repo,steps:[
    {title:"梳理付款状态"},{title:"为付款状态添加回归测试",depends_on:[1]}]});
  assert.equal(plan.status,200);
  const {id}=await plan.json();
  const list=(await get("state?view=summary")).tasks.filter(t=>t.goal_id===id);
  assert.equal(list.length,2);
  const next=list.find(t=>t.depends_on?.length);
  assert.ok(next && !next.goal_context);
  const detail="tasks/"+next.id;
  assert.ok(!(await get(detail)).goal_context);
  await page.fill(input,"3");
  await page.locator("#pref-workflow .wf-goal-context").scrollIntoViewIfNeeded();
  await snap("goal-context-setting");
  await save(3);
  assert.deepEqual((await get(detail)).goal_context,{limit:3,dependencies:1,completed:0,candidates:0,paths:[]});
  assert.ok(!(await get("tasks/"+next.depends_on[0])).goal_context);
  await page.click("#pref-close");
  await page.reload();
  await page.waitForSelector("#rows .task-link");
  await page.evaluate(id=>window.openPilotTask(id),next.id);
  await page.waitForSelector("#goal-context");
  assert.match(await page.innerText("#goal-context-count"),/暂无候选.*上限 3/);
  await page.click("#detail [data-close]");
  const end=await get("state?view=summary");
  assert.ok(end.paused && end.running===0 && list.every(t=>!t.attempt));
  console.log("Goal context strict settings, live save and direct dependency eligibility verified");
};

// Read-only browser fixture on the paused local controller. Change just
// the task projection; no model, runner, repository or goal is invoked.
exports.detail=async function goalContextDetail({page,url,id,snap=async()=>{}}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  assert.match(id,/^[0-9a-f]{16}$/);
  assert.ok(await page.evaluate(()=>state.paused && state.mode==="live" && !state.restore_required));
  const endpoint=url+"/api/tasks/"+id,original=page.viewportSize(),unexpected=[];
  const paths=["internal/order/payment.go","internal/order/payment_test.go",
    "internal/checkout/status.go","internal/checkout/status_test.go"];
  const hint={limit:4,dependencies:2,completed:1,candidates:7,paths};
  const call={attempt:1,provider:"default",model:"local",cost_usd:.01,status:"ok",duration_ms:430,
    usage:{prompt_tokens:512,completion_tokens:40}};
  const history=[{...call,name:"规划",stage:"plan",goal_context_files:2},
    {...call,name:"主 Agent",stage:"code",status:"failed",goal_context_files:1,rate_limit_retries:1},
    {...call,name:"主 Agent",stage:"code",fallback:true,goal_context_files:3},
    {...call,name:"审查",stage:"review",goal_context_files:3}];
  const projection={source:"goal",goal_id:"a".repeat(16),depends_on:["b".repeat(16),"c".repeat(16)],
    title:"为付款状态补齐回归测试",goal_context:hint,agent_calls:[],logs:[]};
  let extra={},restore=false;
  const panel="#goal-context",calls="#detail .agent-log";
  const match=u=>u.origin===url && u.pathname.startsWith("/api/");
  const inject=async route=>{
    const req=route.request();
    if (req.method()!=="GET") {
      unexpected.push(req.url());
      return route.abort();
    }
    if (req.url()===url+"/api/attempts?id="+id) {
      const started_at="2026-01-01T12:00:00Z",time="2026-01-01T12:00:01Z";
      const agent_calls=history.map(c=>({...c,time}));
      Object.assign(agent_calls[0],{cost_usd:.0000002,duration_ms:3,cache_read_usd:.0000001,
        usage:{...call.usage,cache_read_tokens:8}});
      agent_calls.push({...agent_calls[2],goal_context_files:9});
      return route.fulfill({json:{attempts:[{attempt:1,status:"failed",started_at,
        finished_at:time,agent_calls,calls:agent_calls.length,cost_usd:.0400002}]}});
    }
    if (![endpoint,url+"/api/state?view=summary"].includes(req.url())) return route.continue();
    const headers={...req.headers()};
    delete headers["if-none-match"];
    const response=await route.fetch({headers,maxRedirects:0});
    if (response.status()!==200) return route.fulfill({response});
    const json=await response.json();
    if (req.url()===endpoint) Object.assign(json,projection,extra);
    else json.restore_required=restore;
    await route.fulfill({response,json});
  };
  const open=async(patch={})=>{
    extra=patch;
    await page.evaluate(id=>window.openPilotTask(id),id);
    await page.waitForSelector("#detail-body .meta");
  };
  const close=async()=>{
    await page.click("#detail [data-close]");
    await page.waitForSelector("#detail-body .meta",{state:"detached"});
  };
  const layout=async selector=>assert.ok(await page.locator(selector).evaluate(el=>el.scrollWidth<=el.clientWidth+1),"overflow "+selector);
  await page.route(match,inject);
  try {
    for (const patch of [{goal_context:undefined},{goal_context:{...hint,limit:0}},
      {goal_context:{...hint,completed:3}},{goal_context:{...hint,paths:[...paths,"extra"]}},
      {goal_id:""},{depends_on:[]},{base:"",branch:""},{repo:"disabled/repo"}]) {
      await open(patch);
      assert.equal(await page.locator(panel).count(),0);
      await close();
    }
    await open({goal_context:{...hint,completed:0,candidates:0,paths:[]}});
    assert.match(await page.innerText(panel),/暂无候选/);
    await close();
    await open({goal_context:{...hint,completed:2,candidates:0,paths:[]}});
    assert.match(await page.innerText(panel),/身份和路径授权/);
    await close();
    const unusual=[...paths.slice(0,2),"internal/"+("very-long-package-name-".repeat(6))+"summary.go","internal/<b>sample</b>.go"];
    await open({goal_context:{...hint,paths:unusual}});
    await page.setViewportSize({width:375,height:812});
    assert.deepEqual(await page.locator(panel+" li").allTextContents(),unusual);
    assert.equal(await page.locator(panel+" li b").count(),0);
    await layout(panel+" ol");
    await close();
    await page.setViewportSize(original);
    await open();
    assert.match(await page.innerText(panel),/已合并 1 \/ 2/);
    assert.match(await page.innerText("#goal-context-count"),/候选 7 个.*上限 4 个/);
    assert.deepEqual(await page.locator(panel+" li").allTextContents(),paths);
    assert.match(await page.innerText(panel),/相关性评分相同/);
    await page.focus(panel+" ol");
    await layout(panel+" ol");
    await snap("goal-context");
    restore=true;
    await page.evaluate(()=>window.refreshPilot());
    await page.waitForSelector(panel,{state:"detached"});
    restore=false;
    await page.evaluate(()=>window.refreshPilot());
    await page.waitForSelector(panel);
    await page.setViewportSize({width:375,height:812});
    await page.locator(panel).scrollIntoViewIfNeeded();
    for (const key of [panel,panel+" ol","#detail-body"]) await layout(key);
    await snap("mobile-goal-context");
    await close();
    // Historical counts survive a later setting change. Do not manufacture
    // counts for old records or attach them to an independent review.
    await open({goal_context:undefined,agent_calls:[{...call,name:"规划",stage:"plan"},...history]});
    assert.equal(await page.locator(panel).count(),0);
    assert.deepEqual(await page.locator(calls+" .gc-packed").allTextContents(),
      ["请求含前置文件 3 个","请求含前置文件 1 个","请求含前置文件 2 个"]);
    assert.match(await page.innerText(calls),/限流重试 1 次/);
    await page.locator(calls).scrollIntoViewIfNeeded();
    await layout(calls);
    await snap("mobile-goal-files");
    await page.click("#attempts-open");
    await page.click(".attempt-calls summary");
    const rows=page.locator(".attempt-call");
    assert.equal(await rows.count(),5);
    assert.deepEqual((await rows.allTextContents()).map(s=>s.match(/请求含前置文件 (\d+) 个/)?.[1]),
      ["2","1","3",undefined,undefined]);
    const first=await rows.first().innerText();
    assert.match(first,/\$0\.0000002/);
    assert.match(first,/3 毫秒/);
    assert.match(first,/缓存读取 8.*\$0\.0000001/);
    assert.match(await rows.nth(1).innerText(),/限流重试 1 次/);
    assert.match(await rows.nth(2).innerText(),/备用/);
    await layout(".attempt-calls");
    await page.click("#attempts-close");
    assert.equal(await page.locator("#attempts-dialog").count(),0);
    await close();
    await open({goal_context:{...hint,completed:2},agent_calls:history});
    await page.evaluate(async()=>{
      document.documentElement.dataset.theme="dark";
      await new Promise(requestAnimationFrame);
      await Promise.all(document.getAnimations().filter(a=>a instanceof CSSTransition).map(a=>a.finished.catch(()=>{})));
    });
    await page.locator(panel).scrollIntoViewIfNeeded();
    await snap("dark-goal-context");
    await close();
    assert.deepEqual(unexpected,[]);
    console.log("Goal context paths, hidden projections, restore lock, actual request counts and responsive layouts verified");
  } finally {
    await page.unroute(match,inject);
    await page.setViewportSize(original);
    await page.reload();
    await page.waitForSelector("#rows .task-link");
  }
};
