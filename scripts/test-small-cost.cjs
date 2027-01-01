"use strict";
const assert=require("node:assert/strict");

// Keep the demo session and browser rendering intact. Only substitute the
// dashboard and goal reads. No tasks, settings or ledger entries are written.
module.exports=async function smallCost(page,snap) {
  const {origin}=new URL(page.url());
  assert.match(origin,/^http:\/\/127\.0\.0\.1:\d+$/);
  const {base,tag}=await page.evaluate(()=>({base:state,tag:stateTag}));
  assert.equal(base.mode,"demo");
  const repo=base.repositories[0], api=origin+"/api/**";
  assert.ok(repo && tag);
  const el=id=>page.locator("#"+id);
  const inspect=async (id,name)=>{
    const initial=page.viewportSize();
    try {
      for(const narrow of [false,true]) {
        if(narrow) await page.setViewportSize({width:320,height:780});
        await el(id).scrollIntoViewIfNeeded();
        assert.ok(await el(id).isVisible());
        assert.ok(await el(id).evaluate(node=>node.parentNode.scrollWidth<=node.parentNode.clientWidth+1 &&
          document.documentElement.scrollWidth<=innerWidth+1),name+" overflow");
        await snap((narrow?"mobile-":"")+name);
      }
    } finally {
      await page.setViewportSize(initial);
    }
  };
  const open=id=>page.evaluate(id=>window.ForgeNavigation.open(id),id);
  const cases=[
    [.003,"$0.003"],[.000125,"$0.000125"],[.000001,"$0.000001"],
    [5e-7,"＜$0.000001"],[0,"$0.00"],[.0600005+.01+.01,"$0.080001"],[undefined,"—"]
  ];
  const goals=cases.map(([cost_usd],i)=>({
    id:String(i+1).repeat(16),title:"金额核对 "+i,repo,base:"main",cost_usd,
    created_at:"2026-12-01T08:00:00Z",completed:1,waiting:0,blocked:0,
    steps:[{id:"a"+String(i+1).repeat(15),title:"校对结果",status:"merged",completed:true}]
  }));
  let snapshot=base,reads=0;
  const unexpected=[];
  const inject=async route=>{
    const req=route.request(),path=req.url().slice(origin.length);
    if(req.method()!=="GET") {unexpected.push(path);return route.abort();}
    if(path==="/api/state?view=summary") return route.fulfill({
      headers:{"X-State-Tag":tag,ETag:'"small-cost-'+(++reads)+'"'},json:snapshot
    });
    if(path.startsWith("/api/goals?view=summary")) return route.fulfill({
      json:{mode:"live",remaining:10,max_tasks:10,repositories:[repo],goals}
    });
    return route.fallback();
  };
  const refresh=async (spent_usd,reserved_usd,events=base.inbox_events)=>{
    const budget_usd=.003126;
    snapshot={...base,mode:"live",spent_usd,reserved_usd,budget_usd,attempt_usd:.000001,inbox_events:events,
      repo_limits:{...base.repo_limits,[repo]:{...base.repo_limits?.[repo],
        daily_usd:budget_usd,spent_usd,reserved_usd}}};
    await page.evaluate(()=>window.refreshPilot());
    assert.ok(await el("network").isHidden());
  };
  await page.route(api,inject);
  try {
    await refresh(.003,.000001);
    assert.equal(await el("spent_usd").textContent(),"$0.003");
    assert.equal(await el("budget_usd").textContent(),"/ $0.003126");
    assert.deepEqual(await el("cost-progress").evaluate(p=>[p.max,p.value]),[.003126,.003]);
    await inspect("spent_usd","small-cost");
    await open("system");
    await el("sys-cost").waitFor();
    assert.equal(await el("sys-budget").innerText(),"$0.003126");
    assert.equal(await el("sys-available").innerText(),"$0.000125");
    await inspect("sys-available","small-budget");
    for(const [amount,label] of cases) {
      await refresh(amount,.000001);
      if(amount!==undefined) assert.equal(await page.evaluate(n=>window.ForgeReportData.usd(n),amount),label);
      assert.equal(await el("spent_usd").textContent(),label);
      assert.equal(await el("sys-cost").innerText(),label+" / $0.000001");
      assert.ok((await el("sys-repos").innerText()).includes("已用 "+label+" · 预留 $0.000001 · 上限 $0.003126"));
    }
    assert.equal(await el("sys-available").innerText(),"—");
    assert.equal(await el("cost-progress").getAttribute("value"),null);
    await refresh(0,0);
    assert.equal(await el("sys-cost").innerText(),"$0.00 / $0.00");
    assert.equal(await el("sys-available").innerText(),"$0.003126");
    assert.equal(await el("cost-progress").getAttribute("value"),"0");
    const events=[{kind:"budget",id:"rounding-fixture"}];
    await refresh(.0600005+.01+.01,5e-7,events);
    await open("inbox");
    const budget=page.locator('#inbox-list [data-kind="budget"] p');
    assert.equal(await budget.innerText(),"今日已用 $0.080001，预留 ＜$0.000001，预算 $0.003126。");
    await refresh(0,0);
    await open("goals");
    for(const [i,g] of goals.entries()) {
      await page.locator('[data-goal-id="'+g.id+'"]').click();
      assert.equal(await el("goal-selected-title").innerText(),g.title);
      assert.equal(await page.locator("#goal-selected .goal-caption small").last().innerText(),"费用 "+cases[i][1]);
      if(i===3) await inspect("goal-selected","small-goal");
    }
    // Remove the fixture selection before the next real goal read.
    await el("goal-filter-query").fill("没有匹配的目标");
    assert.equal(await el("goal-selected").count(),0);
  } finally {
    try {
      await open("tasks");
      await el("task-workspace").waitFor();
    } finally {
      await page.unroute(api,inject);
      await page.evaluate(()=>window.refreshPilot());
    }
  }
  assert.deepEqual(unexpected,[]);
  assert.equal(await page.evaluate(()=>state.mode),"demo");
};
