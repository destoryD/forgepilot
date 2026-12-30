// Run from test-pages.cjs on its signed-in local demo. Model only the read
// projections so that no goal, task, approval or PR is created.
"use strict";
const assert = require("node:assert/strict");

module.exports = async ({page,url,snap})=>{
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  const baseline=await page.evaluate(()=>state);
  assert.equal(baseline.mode,"demo");
  const viewport=page.viewportSize(), theme=await page.getAttribute("html","data-theme");
  const time="2026-12-01T12:00:00Z", repo="demo/checkout", id=n=>n.toString(16).padStart(16,"0");
  const goal=id(100), writes=[], api=url+"/api/**";
  const step=(n,title,status,extra={})=>({id:id(n),title,status,completed:status==="pr_open",
    waiting:false,blocked:false,archived:false,prioritized:false,...extra});
  // Later-numbered prerequisites and two paths from #1 to #5. #5 affects
  // three distinct steps and should sort before #4, which affects two.
  const original=[
    step(1,"验收合计金额","queued",{depends_on:[2,3],waiting_on:[2,3],blocked:true,blocked_by:[4,5]}),
    step(2,"核对优惠","queued",{depends_on:[5,6],waiting_on:[5],blocked:true,blocked_by:[5]}),
    step(3,"核对运费","queued",{depends_on:[4,5],waiting_on:[4,5],blocked:true,blocked_by:[4,5]}),
    step(4,"导入地区表","cancelled",{archived:true,blocked:true,blocked_by:[4]}),
    step(5,'校验 <b>金额</b> 与 "币种"',"failed",{blocked:true,blocked_by:[5]}),
    step(6,"整理规则","pr_open"),
    step(7,"核对差额","queued",{depends_on:[6],paused:true}),
    step(8,"更新文档","queued",{depends_on:[7],waiting:true,waiting_on:[7]})
  ];
  let phase="blocked",revision=0;
  const project=()=>original.map((task,i)=>{
    const n=i+1;
    if (phase==="resolved" && n<=5) {
      if (n===1) return step(n,task.title,"queued",{depends_on:[2,3],waiting:true,waiting_on:[2,3]});
      return step(n,task.title,n>3?"pr_open":n===2?"awaiting_approval":"queued",{depends_on:task.depends_on});
    }
    if (phase==="private") return {...task,title:"历史任务已隐藏"};
    if (phase==="legacy") {
      const {completed,waiting_on,blocked_by,...legacy}=task;
      return legacy;
    }
    if (phase==="cycle" && n===5) return {...task,depends_on:[1]};
    return task;
  });
  const fixtures=route=>{
    const request=route.request(), u=new URL(request.url());
    if (request.method()!=="GET") {
      writes.push(request.method()+" "+u.pathname);
      return route.fulfill({status:409,json:{error:"Unexpected write during goal inspection"}});
    }
    const path=u.pathname.replace(/^\/api\/(?:v1\/)?/,"");
    if (path==="goals") {
      const steps=project(), hidden=phase==="private";
      return route.fulfill({json:{mode:"demo",remaining:7,max_tasks:24,paused:false,storage_fault:false,
        repositories:[repo],goals:[{id:goal,repo,title:hidden?"旧目标 · 路径范围已变更":"结算流程验收",
          base:hidden?"":"main",disabled:hidden,created_at:time,description:hidden?"":"进度 "+(++revision),
          completed:steps.filter(t=>t.status==="pr_open").length,waiting:steps.filter(t=>t.waiting).length,
          blocked:steps.filter(t=>t.blocked).length,cost_usd:0,steps}]}});
    }
    const send=(json,tag)=>route.fulfill({json,headers:{"X-State-Tag":'"dependency-test"',ETag:'"'+tag+'"'}});
    const tasks=original.map(t=>({id:t.id,title:t.title,repo,source:"goal",goal_id:goal,status:t.status,
      archived:t.archived,paused:t.paused,prioritized:t.prioritized,depends_on:t.depends_on?.map(id),
      created_at:time,updated_at:time,attempt:0,max_attempts:3,pr_number:0,pr_url:"",cost_usd:0,next_run:time}));
    if (path==="state" && u.searchParams.get("view")==="summary") return send({...baseline,tasks},"summary");
    const task=tasks.find(t=>path==="tasks/"+t.id);
    if (task) return send({...task,base:"main",branch:"",logs:[]},task.id);
    return route.fallback();
  };
  const focus=id=>page.waitForFunction(id=>document.activeElement?.id===id,id);
  const order=()=>page.locator("#goal-tasks [data-goal-task]").evaluateAll(bs=>bs.map(b=>b.dataset.goalTask));
  const reload=async next=>{
    phase=next;
    await page.click("#goal-refresh");
    await page.locator("#goal-refresh:enabled").waitFor();
  };
  await page.route(api,fixtures);
  try {
    await page.click('#nav-panel [data-nav="goals"]');
    await page.locator('#goal-next[data-goal-jump="5"]').waitFor();
    assert.deepEqual(await order(),original.map(t=>t.id));
    assert.match(await page.innerText("#goal-guide"),/影响 3 个后续步骤/);
    assert.equal(await page.locator("#goal-selected b").count(),0);
    assert.equal(await page.locator("#goal-guide .goal-refs button").innerText(),"#4");
    await page.locator("#goal-by-layer").press("Enter");
    await focus("goal-by-layer");
    assert.deepEqual(await page.locator(".goal-layer").evaluateAll(layers=>layers.map(layer=>
      Array.from(layer.querySelectorAll("[data-goal-task]"),b=>b.dataset.goalTask))),
      [[4,5,6],[2,3,7],[1,8]].map(row=>row.map(id)));
    await snap("goal-dependencies");
    const bottom=page.locator("#goal-step-1").locator("..");
    assert.deepEqual(await bottom.locator(".waiting button").allTextContents(),["#2","#3"]);
    assert.deepEqual(await bottom.locator(".roots button").allTextContents(),["#4","#5"]);
    await bottom.locator(".waiting button").first().press("Enter");
    await focus("goal-step-2");
    assert.equal(await page.locator("dialog[open]").count(),0);
    await page.click("#goal-next");
    await focus("goal-step-5");
    await page.keyboard.press("Enter");
    await page.locator("#detail[open] #detail-body h3").waitFor();
    assert.equal(await page.innerText("#detail-body h3"),original[4].title);
    // The real three-second poll replaces the opener while details are open.
    const old=await page.innerText(".goal-description");
    await page.waitForFunction(text=>document.querySelector(".goal-description").textContent!==text,old,{timeout:8000});
    await page.keyboard.press("Escape");
    await focus("goal-step-5");
    assert.equal(await page.getAttribute("#goal-by-layer","aria-pressed"),"true");

    await page.click("#nav-theme");
    await page.setViewportSize({width:320,height:640});
    await page.locator("#goal-guide").evaluate(el=>el.scrollIntoView({block:"start"}));
    for (const selector of ["#goals-dialog","#goal-selected","#goal-guide","#goal-tasks"]) {
      assert.ok(await page.locator(selector).evaluate(el=>el.scrollWidth<=el.clientWidth+1),selector+" overflow");
    }
    await snap("mobile-goal-dependencies");
    await page.click("#goal-roots-1-4");
    await focus("goal-step-4");
    await reload("resolved");
    await page.locator('#goal-next[data-goal-jump="2"]').waitFor();
    assert.match(await page.innerText("#goal-guide"),/待审批/);
    assert.equal(await page.locator(".goal-refs.roots").count(),0);
    assert.equal(await page.locator(".goal-layer").count(),3);
    await page.click("#goal-by-list");
    assert.deepEqual(await order(),original.map(t=>t.id));
    // The summary deliberately still contains the prior, readable title.
    await reload("private");
    await page.locator("#goal-selected .goal-warning").waitFor();
    assert.doesNotMatch(await page.locator("#goal-content").innerHTML(),/币种|地区表|合计金额/);
    for (const next of ["legacy","cycle"]) {
      await reload(next);
      assert.equal(await page.locator("#goal-layout,#goal-guide").count(),0);
      assert.deepEqual(await order(),original.map(t=>t.id));
    }
    await page.click("#goal-close");
    assert.deepEqual(writes,[]);
  } finally {
    await page.unroute(api,fixtures);
    await page.setViewportSize(viewport);
    await page.evaluate(()=>window.ForgeNavigation.open("tasks"));
    await page.evaluate(()=>window.refreshPilot());
    if (await page.getAttribute("html","data-theme")!==theme) await page.click("#nav-theme");
  }
  console.log("Goal dependency layers, root causes, polling, focus and fallback verified");
};
