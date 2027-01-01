"use strict";
const assert=require("node:assert/strict");
const {spawn}=require("node:child_process");
const {randomBytes}=require("node:crypto");
const fs=require("node:fs");
const path=require("node:path");
const {setTimeout:delay}=require("node:timers/promises");

// All writes target a fresh paused demo. Reopen the same volume to check the
// durable queue and its audit independently of the browser's local selection.
module.exports=async ({page,data,localAddress,snap,stop})=>{
  const addr=await localAddress(), url="http://"+addr, viewport=page.viewportSize();
  assert.match(addr,/^127\.0\.0\.1:\d+$/);
  const dir=fs.mkdtempSync(path.join(data,"goal-queue-")), root=randomBytes(32).toString("hex");
  let server;
  const start=async()=>{
    server=spawn(path.resolve(process.env.PILOT_BIN),["-listen",addr,"-data",dir],{
      env:{...process.env,FORGEPILOT_TOKEN:root,FORGEPILOT_TOKEN_FILE:""},windowsHide:true,stdio:"inherit"
    });
    for(let i=0;i<60;i++) {
      try { if ((await fetch(url+"/readyz",{redirect:"error"})).ok) return; } catch {}
      await delay(100);
    }
    assert.fail("Paused goal queue demo did not start");
  };
  const api=async(route,body,key=root,status=200)=>{
    const res=await fetch(url+"/api/v1/"+route,{headers:{Authorization:"Bearer "+key,"Content-Type":"application/json"},
      redirect:"error",...(body?{method:"POST",body:JSON.stringify(body)}:{})});
    assert.equal(res.status,status,route);
    return res.json();
  };
  const queue=url+"/api/goals/queue",repo="demo/checkout", writes=[];
  const record=req=>{if (req.url()===queue && req.method()==="POST") writes.push(req.postDataJSON());};
  const action=value=>page.selectOption("#goal-queue-action",value);
  const step=n=>page.locator('[data-goal-queue-step="'+n+'"]');
  const click=id=>page.click("#goal-queue-"+id);
  const layout=async()=>{
    for(const sel of ["html","#goals-dialog","#goal-content","#goal-selected","#goal-queue-box","#goal-queue","#goal-queue-list"]) {
      assert.ok(await page.locator(sel).evaluate(el=>el.clientWidth>0 && el.scrollWidth<=el.clientWidth+1),
        sel+" queue overflow at "+page.viewportSize().width);
    }
  };
  try {
    await start();
    const initial=await api("state");
    assert.equal(initial.mode,"demo");
    assert.equal(initial.tasks?.length||0,0);
    await api("pause",{paused:true});
    assert.ok((await api("state")).paused);
    const milestone="金额验证", filter="结算核对";
    const other=await api("goals",{repo,title:"文案验收",steps:[{title:"检查提示语"}]});
    const {id}=await api("goals",{repo,title:filter+"与回归验收",steps:[
      {title:"核对优惠金额",milestone},
      {title:"验证组合支付结果",milestone:"支付回归",depends_on:[1]},
      {title:"核对运费",milestone},
      {title:"处理退款舍入",milestone,priority:true},
      {title:"复核收据与订单记录",milestone:"支付回归",depends_on:[2,3]}
    ]});
    const goal=async key=>(await api("goals",undefined,key)).goals.find(g=>g.id===id);
    const first=await goal();
    assert.match(first.queue_revision,/^[0-9a-f]{64}$/);
    const ids=(...numbers)=>numbers.map(n=>first.steps[n-1].id);
    const audit=async()=> (await api("access")).audit.filter(e=>e.target_id===id).map(e=>[e.action,e.role]);
    const submit=async(action,numbers)=>{
      const before=await goal(), count=writes.length;
      const [reply]=await Promise.all([
        page.waitForResponse(res=>res.url()===queue && res.request().method()==="POST"),click("confirm")
      ]);
      assert.equal(reply.status(),200);
      const result=await reply.json();
      assert.equal(result.updated,numbers.length);
      assert.equal(writes.length,count+1);
      assert.deepEqual(writes[count],{goal_id:id,revision:before.queue_revision,action,ids:ids(...numbers)});
      await page.waitForFunction(message=>document.getElementById("goal-queue-status")?.textContent===message,result.message);
      await page.waitForSelector("#goal-queue-open");
      assert.equal(await page.inputValue("#goal-filter-query"),filter);
      assert.equal(await page.getAttribute("[data-goal-id][aria-pressed=true]","data-goal-id"),id);
      const after=await goal();
      assert.notEqual(after.queue_revision,before.queue_revision);
      assert.deepEqual((await api("goals?view=summary")).goals.find(g=>g.id===id),after);
      assert.ok((await api("state")).paused);
      return after;
    };
    page.on("request",record);
    await page.setViewportSize({width:1360,height:880});
    await page.goto(url+"/#/goals");
    await page.fill("#token",root);
    await page.click("#login-form .primary");
    await page.waitForSelector("#goal-queue-open");
    await page.fill("#goal-filter-query",filter);
    await click("open");
    await step(5).check();
    await page.selectOption("#goal-queue-milestone",milestone);
    await click("select");
    await click("open");
    assert.ok(await page.isHidden("#goal-queue"));
    await click("open");
    assert.ok(await step(5).isChecked() && await step(1).isChecked());
    await action("prioritize");
    assert.match(await page.innerText("#goal-queue-count"),/#1、#3、#5.*排除.*#4/s);
    await layout();
    await page.locator("#goal-queue").scrollIntoViewIfNeeded();
    await snap("goal-queue");
    await click("preview");
    assert.deepEqual(await page.locator("#goal-queue-list strong").allTextContents(),
      [1,3,5].map(n=>"#"+n+" "+first.steps[n-1].title));
    await click("back");
    assert.ok(await step(5).isChecked());
    await click("preview");
    const prioritized=await submit("prioritize",[1,3,5]);
    assert.deepEqual(prioritized.steps.map(s=>s.prioritized),[true,false,true,true,true]);
    assert.deepEqual((await api("state")).tasks.slice(-3).map(t=>t.id),ids(5,3,1));

    await click("open");
    await action("prioritize");
    assert.ok(await step(1).isDisabled());
    await action("pause");
    await step(2).check();
    await step(1).check();
    await click("preview");
    const paused=await submit("pause",[1,2]);
    assert.deepEqual(paused.steps.map(s=>!!s.paused),[true,true,false,false,false]);
    assert.deepEqual(paused.steps[1].depends_on,[1]);

    await page.setViewportSize({width:320,height:720});
    await click("open");
    await action("resume");
    assert.ok(await step(3).isDisabled());
    await step(1).check();
    await layout();
    await click("preview");
    await layout();
    assert.match(await page.innerText("#goal-queue-risk"),/演示.*费用.*GitHub/);
    await page.locator("#goal-queue-review").scrollIntoViewIfNeeded();
    await snap("mobile-goal-queue");
    const resumed=await submit("resume",[1]);
    assert.deepEqual(resumed.steps.map(s=>!!s.paused),[false,true,false,false,false]);

    // A concurrent edit outside the selected steps invalidates this review.
    await click("open");
    await action("resume");
    await step(2).check();
    await click("preview");
    await api("goals/queue",{goal_id:id,revision:resumed.queue_revision,action:"pause",ids:ids(4)});
    await page.click("#goal-refresh");
    await page.waitForSelector("#goal-queue-reload");
    assert.ok(await page.isHidden("#goal-queue-confirm"));
    assert.match(await page.innerText("#goal-queue-status"),/变化/);
    await click("reload");
    await page.waitForSelector("#goal-queue-action");
    assert.equal(await page.locator("[data-goal-queue-step]:checked").count(),0);
    assert.equal(writes.length,3);

    // Change a different row after the browser submits but before its
    // request reaches the service. The old transaction must fail as a unit.
    await action("resume");
    await step(2).check();
    await click("preview");
    const race=async route=>{
      const revision=route.request().postDataJSON().revision;
      await api("goals/queue",{goal_id:id,revision,action:"pause",ids:ids(5)});
      await route.continue();
    };
    await page.route(queue,race,{times:1});
    const [conflict]=await Promise.all([page.waitForResponse(r=>r.url()===queue),click("confirm")]);
    assert.equal(conflict.status(),409);
    await page.waitForSelector("#goal-queue-reload");
    assert.match(await page.innerText("#goal-queue-status"),/变化/);
    assert.ok((await goal()).steps[1].paused);
    await click("reload");
    await action("resume");
    await step(2).check();
    await click("preview");
    // An incomplete success reply is not proof of a write. The intercepted
    // request never reaches the server and must not be retried automatically.
    await page.route(queue,route=>route.fulfill({status:200,json:{updated:0}}),{times:1});
    await click("confirm");
    await page.waitForSelector("#goal-queue-reload");
    assert.match(await page.innerText("#goal-queue-status"),/结果未确认/);
    assert.equal(writes.length,5);
    await click("reload");
    await step(1).check();
    await page.click("#goal-filter-reset");
    await page.click('[data-goal-id="'+other.id+'"]');
    assert.ok(await page.isHidden("#goal-queue"));
    const stable=await goal();
    assert.deepEqual(stable.steps.map(s=>!!s.paused),[false,true,false,true,true]);
    const log=[["goals.pause","admin"],["goals.pause","admin"],["goals.resume","admin"],["goals.pause","admin"],["goals.prioritize","admin"]];
    assert.deepEqual(await audit(),log);

    const viewer=await api("access/tokens",{name:"Queue reader",role:"viewer",days:1});
    const view=await goal(viewer.token);
    assert.ok(!view.queue_revision && view.steps.every(t=>!t.queue_actions && !t.queue_publication));
    await page.evaluate(key=>sessionStorage.setItem("forgepilot-token",key),viewer.token);
    await page.reload();
    await page.waitForSelector("#goal-selected-title");
    assert.ok(await page.isHidden("#goal-queue-open"));
    await api("goals/queue",{goal_id:id,revision:stable.queue_revision,action:"resume",ids:ids(2)},viewer.token,403);

    await page.goto("about:blank");
    await stop(server);
    await start();
    const restored=await goal();
    assert.deepEqual(restored.steps,stable.steps);
    assert.notEqual(restored.queue_revision,stable.queue_revision);
    assert.deepEqual(await audit(),log);
    const end=await api("state");
    assert.ok(end.paused && end.mode==="demo" && end.spent_usd===0 && end.tasks.every(t=>!t.attempt && t.status==="queued"));
    assert.deepEqual(end.tasks.slice(-3).map(t=>t.id),ids(5,3,1));
    console.log("Goal queue selection, ordering, stale confirmation, viewer, audit and restart verified");
  } finally {
    page.off("request",record);
    try {
      await page.goto("about:blank");
      await page.setViewportSize(viewport);
    } finally { await stop(server); }
  }
};
