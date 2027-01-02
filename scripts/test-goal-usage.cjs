"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");

// One older step still has a booked cost but no retained calls. Its charge
// belongs in the goal header, never in the model ranking or filtered totals.
const id="95e617c8f234b0ad", repo="market/checkout", day="2026-06-17";
const goal={id,repo,step_count:3,cost_usd:.75};
const fixture={view:"goal_usage",goal_id:id,repo,mode:"live",day,step_count:3,cost_usd:.75,
  labels:[
    {stage:"code",name:"结算开发",provider:"aurora",model:"atlas-2"},
    {stage:"review",name:"兼容性评审",provider:"harbor",model:"beacon-1"}
  ],
  tasks:[
    {id:"b17a2bea683959d6",repo,created_at:"2026-05-24T08:00:00Z",status:"merged",cost_usd:.25,agent_calls:[]},
    {id:"eca04bb7da09e625",repo,created_at:"2026-06-02T09:00:00Z",status:"merged",cost_usd:.375,agent_calls:[
      {time:"2026-06-02T09:01:00Z",label:0,status:"ok",input:6000,output:800,read:2400,write:200,cost_usd:.25},
      {time:"2026-06-02T09:03:00Z",label:1,status:"ok",input:2000,output:200,read:400,write:0,cost_usd:.125}
    ]},
    {id:"6da14108a7a004bf",repo,created_at:day+"T08:00:00Z",status:"failed",cost_usd:.125,agent_calls:[
      {time:day+"T08:01:00Z",label:0,status:"failed",input:3000,output:500,read:1000,write:200,cost_usd:.125}
    ]}
  ]};

module.exports=async ({page,url,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  const saved=page.viewportSize(), path="goals/"+id+"/usage";
  const open=route=>page.evaluate(route=>window.ForgeNavigation.open(route),route);
  const el=id=>page.locator("#tokens-"+id);
  const api=url+"/api/**", endpoint=url+"/api/state?view=usage&goal="+id, etag='"goal_usage.fixture"';
  const unexpected=[];
  let next;
  const guard=async route=>{
    const req=route.request();
    if(req.method()==="GET") {
      if(req.url()===endpoint && next) {
        const reply=next;
        next=undefined;
        return route.fulfill(reply);
      }
      // Do not interfere with background dashboard or session checks.
      if(req.url()===url+"/api/state?view=summary" || !/^\/api\/(?:v1\/)?(?:state|goals|tasks|tokens)\b/.test(new URL(req.url()).pathname)) {
        return route.fallback();
      }
    }
    unexpected.push(req.method()+" "+req.url());
    return route.fulfill({status:409,json:{error:"意外请求"}});
  };
  const load=async({first=false,status=200,json=fixture,prior}={})=>{
    const headers={"Cache-Control":"no-store","X-State-Tag":'"goal-state"'};
    if(status<400) headers.ETag=json===fixture?etag:'"unexpected-shape"';
    next=status===304?{status,headers}:{status,headers,json};
    const [response]=await Promise.all([page.waitForResponse(endpoint),first?open(path):el("refresh").click()]);
    assert.equal(response.status(),status);
    assert.equal(response.request().headers()["if-none-match"],prior);
    await page.locator("#tokens-refresh:enabled").waitFor();
    assert.equal(next,undefined);
    assert.deepEqual(unexpected,[]);
    assert.equal(new URL(page.url()).hash,"#/"+path);
    assert.ok(await el("tab-history").isHidden());
  };
  const summary=async()=>{
    assert.ok(await el("goal").isVisible());
    assert.ok((await el("goal").innerText()).includes(repo));
    assert.match(await el("goal-steps").innerText(),/3 个步骤/);
    assert.equal(await el("goal-cost").innerText(),"$0.75");
    assert.equal(await el("goal-retained").innerText(),"$0.50");
    assert.equal(await el("goal-calls").innerText(),"3");
    assert.match(await el("goal-note").innerText(),/差额/);
    assert.equal(await el("repo").inputValue(),":"+repo);
    assert.ok(await el("repo").isDisabled());
  };
  const all=async()=>{
    await summary();
    assert.equal(await el("period").inputValue(),"all");
    assert.equal(await el("group").inputValue(),"task");
    for(const [key,n] of Object.entries({total:"12,500",input:"11,000",output:"1,500",read:"3,800",write:"400"})) {
      assert.equal(await el(key).innerText(),n,key);
    }
    assert.equal(await el("groups").locator("button[data-token-group]").count(),2);
  };
  const download=async(expected=goal)=>{
    const [file]=await Promise.all([page.waitForEvent("download"),el("export").click()]);
    const data=JSON.parse(fs.readFileSync(await file.path(),"utf8"));
    assert.deepEqual(data.goal,expected);
    return data;
  };
  const cleared=async()=>{
    assert.ok(await el("error").isVisible());
    assert.ok(await el("export").isDisabled());
    assert.ok(await el("content").isHidden() && await el("goal").isHidden());
    for(const key of ["goal-cost","goal-retained","groups","calls","total"]) assert.equal(await el(key).textContent(),"");
    assert.doesNotMatch(await el("page").textContent(),/market\/checkout|atlas-2|beacon-1/);
  };
  await page.route(api,guard);
  try {
    await load({first:true});
    await all();
    await el("goal-breakdown").locator("summary").click();
    const steps=el("goal-rows").locator("li");
    assert.equal(await steps.count(),3);
    assert.match(await steps.first().innerText(),/步骤 1[\s\S]*累计 \$0\.25[\s\S]*留存 \$0\.00 · 有差额[\s\S]*无留存调用/);
    assert.match(await steps.nth(1).innerText(),/9,000 Token · 2 次/);
    assert.match(await steps.nth(2).innerText(),/3,500 Token · 1 次/);
    for(const [name,width,height] of [["goal-usage",1360,880],["mobile-goal-usage",320,760]]) {
      await page.setViewportSize({width,height});
      await page.evaluate(async()=>{
        window.scrollTo(0,0);
        await document.fonts.ready;
        await new Promise(requestAnimationFrame);
        await Promise.allSettled(document.getAnimations().filter(a=>a instanceof CSSTransition).map(a=>a.finished));
      });
      for(const key of ["page","goal","content","groups","calls"]) {
        assert.ok(await el(key).evaluate(n=>n.clientWidth>0 && n.scrollWidth<=n.clientWidth+1),key+" overflows at "+width);
      }
      await snap(name);
    }
    await page.setViewportSize(saved);
    await el("kind").selectOption("failed");
    await el("period").selectOption("today");
    await el("group").selectOption("model");
    await load({status:304,prior:etag});
    await summary();
    assert.equal(await el("total").innerText(),"3,500");
    const failed=await download();
    assert.deepEqual(failed.goal_totals.steps.map(r=>[r.step,r.cost_usd,r.retained.calls,r.retained.total]),
      [[1,.25,0,0],[2,.375,2,9000],[3,.125,1,3500]]);
    assert.deepEqual([failed.goal_totals.retained.total,failed.goal_totals.retained.cost],[12500,.5]);
    assert.deepEqual([failed.kind,failed.group,failed.from,failed.to,failed.metrics.calls,failed.metrics.failed,
      failed.metrics.cost,failed.groups.length,failed.groups[0].name],["failed","model",day,day,1,1,.125,1,"aurora / atlas-2"]);
    await el("reset").click();
    await all();
    const data=await download();
    assert.deepEqual(data.goal_totals,failed.goal_totals);
    assert.deepEqual([data.group,data.metrics.calls,data.metrics.cost,data.metrics.total,data.groups.map(g=>g.total)],
      ["task",3,.5,12500,[9000,3500]]);

    // The amount on the step remains booked even if only measured calls
    // are selected. Warnings in the unfiltered header must remain visible.
    const partial=structuredClone(fixture);
    // Task recovery persists a failed call, while interrupted is a plan status.
    partial.tasks[1].agent_calls.push({time:"2026-06-02T09:04:00Z",label:1,status:"failed",
      input:0,output:0,cost_usd:.125,estimated:true});
    partial.tasks[1].cost_usd+=.125;
    partial.cost_usd+=.125;
    await load({json:partial,prior:etag});
    await el("advanced").click();
    await el("meter").selectOption("measured");
    await el("goal-breakdown").locator("summary").click();
    assert.match(await el("goal-note").innerText(),/1 次用量未记录.*1 次估算/);
    assert.match(await steps.nth(1).innerText(),/9,000 Token · 3 次 · 1 次用量未记录 · 1 次估算/);
    const measured=await download({...goal,cost_usd:.875});
    assert.deepEqual([measured.metrics.calls,measured.metrics.missing,measured.metrics.estimated],[3,0,0]);
    assert.deepEqual([measured.goal_totals.retained.calls,measured.goal_totals.retained.estimated],[4,1]);
    await el("reset").click();
    // A legacy goal can have a booked amount on every step but no surviving receipts.
    const booked=structuredClone(fixture);
    booked.labels=[];
    for(const t of booked.tasks) t.agent_calls=[];
    await load({json:booked,prior:'"unexpected-shape"'});
    assert.match(await el("empty").innerText(),/可导出步骤对账/);
    const ledger=await download();
    assert.deepEqual(ledger.goal_totals.steps.map(r=>r.cost_usd),[.25,.375,.125]);
    assert.deepEqual([ledger.goal_totals.retained.calls,ledger.metrics.calls,ledger.metrics.cost,ledger.groups],[0,0,0,[]]);
    assert.match(ledger.warnings,/无法还原 Token 数/);
    await el("kind").selectOption("failed");
    assert.ok(await el("export").isDisabled());
    await el("reset").click();
    await el("period").selectOption("today");
    assert.ok(await el("export").isDisabled());
    await el("reset").click();
    assert.ok(await el("export").isEnabled());
    await load({prior:'"unexpected-shape"'});
    await all();
    await el("kind").selectOption("fallback");
    assert.ok(await el("export").isDisabled());
    await el("reset").click();

    // A stale proxy or an older server must not silently broaden the scope.
    const full={view:"usage",mode:"live",day,spent_usd:.125,repositories:[repo],repo_limits:{},
      labels:fixture.labels,tasks:fixture.tasks};
    for(const bad of [{json:{...fixture,goal_id:"0".repeat(16)}},{json:full},{status:404,json:{error:"目标不可见"}}]) {
      await load({...bad,prior:etag});
      await cleared();
      await load();
      await all();
    }
    await load({status:403,prior:etag,json:{error:"无权读取"}});
    await cleared();
    console.log("Goal-scoped step costs, retained usage, filters, exports, 304 and revocation verified");
  } finally {
    try {
      await page.setViewportSize(saved);
      await open("tasks");
      await page.locator("#task-workspace").waitFor();
    } finally {
      await page.unroute(api,guard);
    }
  }
  assert.deepEqual(unexpected,[]);
  assert.equal(new URL(page.url()).hash,"#/tasks");
};
