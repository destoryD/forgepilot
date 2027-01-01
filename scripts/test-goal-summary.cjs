"use strict";

const assert=require("node:assert/strict");
const {spawn}=require("node:child_process");
const {randomBytes}=require("node:crypto");
const fs=require("node:fs");
const path=require("node:path");
const {setTimeout:delay}=require("node:timers/promises");

// Exercise real conditional GETs on a disposable, paused demo. The full API
// provides the reference IDs and steps, never a mocked browser response.
module.exports=async ({page,data,localAddress,snap,stop})=>{
  const addr=await localAddress(),url="http://"+addr,viewport=page.viewportSize();
  assert.match(addr,/^127\.0\.0\.1:\d+$/);
  const dir=fs.mkdtempSync(path.join(data,"goal-summary-")),token=randomBytes(32).toString("hex");
  const headers={Authorization:"Bearer "+token,"Content-Type":"application/json"};
  const server=spawn(path.resolve(process.env.PILOT_BIN),["-listen",addr,"-data",dir],{
    env:{...process.env,FORGEPILOT_TOKEN:token,FORGEPILOT_TOKEN_FILE:""},windowsHide:true,stdio:"inherit"
  });
  const api=async (route,body)=>{
    const r=await fetch(url+"/api/v1/"+route,{headers,redirect:"error",
      ...(body?{method:"POST",body:JSON.stringify(body)}:{})});
    assert.equal(r.status,200,route);
    return r.json();
  };
  const goalsURL=address=>{
    const u=new URL(address);
    return u.origin===url && /^\/api\/(?:v1\/)?goals$/.test(u.pathname) ? u.searchParams : null;
  };
  const unexpected=[],track=req=>{
    const q=goalsURL(req.url());
    if (q && (req.method()!=="GET" || q.get("view")!=="summary")) unexpected.push(req.method()+" goals");
  };
  try {
    for (let i=0;i<50;i++) {
      try {if ((await fetch(url+"/readyz",{redirect:"error"})).ok) break;} catch {}
      await delay(100);
    }
    const initial=await api("state");
    assert.equal(initial.mode,"demo");
    assert.equal(initial.tasks?.length||0,0);
    await api("pause",{paused:true});
    assert.ok((await api("state")).paused);
    const {revision}=await api("settings");
    await api("settings",{revision,values:{daily_tasks:150}});
    assert.equal((await api("goals")).remaining,150);

    const areas=["购物车","订单确认","优惠券","库存同步","支付回执","运费计算","退款申请","电子发票","售后记录"];
    const changes=["统一金额显示","补齐异常提示","优化移动端布局","检查键盘操作","完善回归用例"];
    const milestone="灰度验收",ids=[];
    for (let i=0;i<43;i++) {
      const area=areas[i%areas.length],change=changes[Math.floor(i/areas.length)];
      const plan={repo:"demo/checkout",title:area+" · "+change,
        description:"核对"+area+"的现有流程，完成调整后复测。",
        steps:[
          {title:"梳理"+area+"现有行为",milestone:"范围确认"},
          {title:change+"并复测",milestone:i===6 || i===38 ? milestone : "功能验收",depends_on:[1]}
        ]};
      const saved=await api("goals",plan);
      assert.ok(saved.created);
      assert.match(saved.id,/^[0-9a-f]{16}$/);
      ids.unshift(saved.id);
    }
    // Keep the same 43 goals and three pages. One paused bulk admission
    // makes even the compact usage projection exceed 16 KiB without calls.
    const items=Array.from({length:45},(_,i)=>({repo:"demo/checkout",title:"核对结算明细 "+(i+1)}));
    const bulk=await api("tasks/bulk",{items,idempotency_key:"report-encoding-fixture"});
    assert.equal(bulk.created,items.length);
    const taskCount=86+items.length;
    const {goals,paused}=await api("goals");
    assert.ok(paused);
    assert.deepEqual(goals.map(g=>g.id),ids);
    const hits=goals.filter(g=>g.steps.some(s=>s.milestone===milestone));
    assert.equal(hits.length,2);

    const consistent=async (goal,rows)=>{
      await page.waitForFunction(({id,title,steps})=>{
        const selected=document.querySelector('[data-goal-id][aria-pressed="true"]');
        const tasks=[...document.querySelectorAll("#goal-selected [data-goal-task]")];
        return selected?.dataset.goalId===id && document.querySelector("#goal-selected-title")?.textContent===title &&
          tasks.length===steps.length && tasks.every((node,i)=>node.dataset.goalTask===steps[i].id);
      },goal);
      await page.locator("#goal-refresh:enabled").waitFor();
      const list=page.locator("[data-goal-id]");
      assert.deepEqual(await list.evaluateAll(nodes=>nodes.map(n=>n.dataset.goalId)),rows.map(g=>g.id));
      assert.deepEqual(await list.locator("strong").allTextContents(),rows.map(g=>g.title));
      assert.equal(await page.locator('[data-goal-id][aria-pressed="true"]').count(),1);
      assert.deepEqual(await page.locator("#goal-selected [data-goal-task] strong").allTextContents(),goal.steps.map(s=>s.title));
      assert.match(await page.innerText("#goal-step-2"),/依赖 #1/);
    };
    const expand=async (goal,rows,action)=>{
      const focus=goal===goals[0]?null:goal.id;
      const [r]=await Promise.all([
        page.waitForResponse(res=>{
          const q=goalsURL(res.url());
          return q?.get("view")==="summary" && q.get("focus")===focus && res.status()===200;
        }),action()
      ]);
      const board=await r.json();
      assert.ok(board.paused && board.mode==="demo");
      assert.deepEqual(board.goals.map(g=>g.id),ids);
      assert.deepEqual(board.goals.filter(g=>!g.summary),[goal]);
      for (const row of board.goals) {
        if (row.id===goal.id) continue;
        assert.equal(row.summary,true);
        assert.deepEqual(row.steps,goals[ids.indexOf(row.id)].steps.map(({title,milestone})=>({title,milestone})));
      }
      await consistent(goal,rows);
      return r.headers().etag;
    };
    const layout=async ()=>{
      for (const selector of ["html","#goals-dialog","#goal-content","#goal-selected"]) {
        assert.ok(await page.locator(selector).evaluate(el=>el.scrollWidth<=el.clientWidth+1),selector+" overflow");
      }
    };
    const pick=g=>page.click('[data-goal-id="'+g.id+'"]');
    await page.setViewportSize({width:1360,height:880});
    page.on("request",track);
    await page.goto(url+"/#/goals");
    await page.fill("#token",token);
    const dashboard=status=>page.waitForResponse(r=>r.url()===url+"/api/state?view=summary" && r.status()===status);
    const summary=dashboard(200);
    const first=await expand(goals[0],goals.slice(0,20),()=>page.click("#login-form .primary"));
    assert.ok(first);
    const large=await summary,previous=large.headers();
    assert.match((await large.request().allHeaders())["accept-encoding"],/\bgzip\b/i);
    assert.equal(previous["content-encoding"],"gzip");
    assert.match(previous.vary,/accept-encoding/i);
    assert.equal((await large.json()).tasks.length,taskCount);
    const [cached]=await Promise.all([dashboard(304),page.evaluate(()=>window.refreshPilot())]);
    assert.equal(cached.request().headers()["if-none-match"],previous.etag);
    assert.equal(cached.headers().etag,previous.etag);
    assert.equal(cached.headers()["x-state-tag"],previous["x-state-tag"]);
    await expand(goals[20],goals.slice(20,40),()=>page.click("#goal-page-next"));
    await expand(goals[40],goals.slice(40),()=>page.click("#goal-page-next"));
    assert.ok(await page.isDisabled("#goal-page-next"));
    await expand(goals[42],goals.slice(40),()=>pick(goals[42]));
    await expand(hits[0],hits,()=>page.fill("#goal-filter-query",milestone));
    const tag=await expand(hits[1],hits,()=>pick(hits[1]));
    assert.ok(tag && tag!==first);
    const selected=await page.locator("#goal-selected").elementHandle();
    // Wait for the periodic poll. The explicit refresh button forces a 200.
    const poll=await page.waitForResponse(res=>{
      const q=goalsURL(res.url());
      return q?.get("focus")===hits[1].id && res.status()===304;
    },{timeout:10000});
    assert.equal(poll.request().headers()["if-none-match"],tag);
    assert.equal(poll.headers().etag,tag);
    await consistent(hits[1],hits);
    assert.ok(await selected.evaluate(el=>el.isConnected),"unchanged poll replaced the selected goal");
    await selected.dispose();
    assert.equal(await page.inputValue("#goal-filter-query"),milestone);
    await layout();
    await snap("goal-summary");
    await page.setViewportSize({width:320,height:720});
    await expand(hits[0],hits,()=>pick(hits[0]));
    await layout();
    await snap("mobile-goal-summary");
    await page.click("#goal-filter-reset");
    await consistent(goals[0],goals.slice(0,20));
    assert.deepEqual(unexpected,[]);
    const state=await api("state");
    assert.ok(state.paused && state.mode==="demo" && state.spent_usd===0);
    assert.equal(state.tasks.length,taskCount);
    assert.ok(state.tasks.every(t=>t.status==="queued" && !t.attempt && !t.agent_calls?.length));
    const updated=dashboard(200);
    await api("tasks",{repo:"demo/checkout",title:"核对付款后的发票申请"});
    await page.evaluate(()=>window.refreshPilot());
    const changed=await updated;
    assert.equal(changed.headers()["content-encoding"],"gzip");
    assert.notEqual(changed.headers().etag,previous.etag);
    assert.notEqual(changed.headers()["x-state-tag"],previous["x-state-tag"]);
    assert.equal((await changed.json()).tasks.length,taskCount+1);
    await page.waitForFunction(count=>state?.tasks.length===count && state.paused,taskCount+1);
    const report=(view,status)=>page.waitForResponse(r=>r.url()===url+"/api/state?view="+view && r.status()===status);
    for(const [route,prefix,content] of [
      ["tokens","tokens","#tokens-content"],["costs","costs","#costs-content"],["reports","report","#report-filters"]
    ]) {
      const view=route==="reports"?"report":"usage";
      const [firstReport]=await Promise.all([report(view,200),page.evaluate(id=>window.ForgeNavigation.open(id),route)]);
      assert.equal(firstReport.request().headers()["if-none-match"],undefined);
      assert.equal(firstReport.headers()["content-encoding"],"gzip");
      assert.match(firstReport.headers().vary,/accept-encoding/i);
      const body=await firstReport.json();
      assert.equal(body.view,view);
      assert.equal(body.tasks.length,taskCount+1);
      if(view==="usage") {
        assert.deepEqual(body.labels,[]);
        assert.ok(body.tasks.every(t=>Array.isArray(t.agent_calls) && !t.agent_calls.length));
      }
      await page.locator(content).waitFor();
      const refresh="#"+prefix+"-refresh";
      const [reused]=await Promise.all([report(view,304),page.click(refresh)]);
      assert.equal(reused.request().headers()["if-none-match"],firstReport.headers().etag);
      assert.equal(reused.headers().etag,firstReport.headers().etag);
      await page.locator(refresh+":enabled").waitFor();
      assert.ok(await page.isVisible(content));
      if(route==="tokens") assert.ok(await page.isDisabled("#tokens-export"));
    }
    // A new task changes the state while the same report remains open.
    await api("tasks",{repo:"demo/checkout",title:"确认报表重新获取新增任务"});
    const [changedReport]=await Promise.all([report("report",200),page.click("#report-refresh")]);
    assert.ok(changedReport.request().headers()["if-none-match"]);
    assert.notEqual(changedReport.headers().etag,changedReport.request().headers()["if-none-match"]);
    assert.equal((await changedReport.json()).tasks.length,taskCount+2);
    await page.locator('#pilot-report[data-phase="ready"]').waitFor();
    console.log("Compressed reports and conditional refresh verified on Token, cost and report pages");
    console.log("Compressed dashboard and conditional refresh verified before and after a task change");
    console.log("Paused demo goal summaries, three pages, milestone search, detail selection and 304 verified");
  } finally {
    page.off("request",track);
    try {
      await page.goto("about:blank");
      await page.setViewportSize(viewport);
    } finally {
      await stop(server);
    }
  }
};
