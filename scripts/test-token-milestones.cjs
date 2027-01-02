"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");

// Steps 1 and 3 share a milestone and span two UTC days. Another milestone
// has a receipt gap. The unnamed step belongs only to the whole-goal ledger.
const id="95e617c8f234b0ad",repo="market/checkout",day="2026-06-17",previous="2026-06-16";
const payment="支付联调",compatibility="兼容性回归与跨版本结算边界核验";
const call=(time,label,input,output,read,write,cost_usd,status="ok")=>({
  time,label,input,output,read,write,cost_usd,status
});
const fixture={view:"goal_usage",goal_id:id,repo,mode:"live",day,step_count:4,cost_usd:1.125,
  labels:[
    {stage:"code",name:"结算开发",provider:"aurora",model:"atlas-2"},
    {stage:"review",name:"兼容性评审",provider:"harbor",model:"beacon-1"}
  ],
  tasks:[
    {id:"b17a2bea683959d6",repo,milestone:payment,created_at:previous+"T08:00:00Z",status:"merged",cost_usd:.25,
      agent_calls:[call(previous+"T08:01:00Z",0,2000,500,300,100,.25)]},
    {id:"eca04bb7da09e625",repo,milestone:compatibility,created_at:previous+"T08:00:00Z",status:"merged",cost_usd:.625,
      agent_calls:[call(previous+"T09:01:00Z",0,6000,800,2400,200,.25),call(day+"T07:03:00Z",1,2000,200,400,0,.125)]},
    {id:"6da14108a7a004bf",repo,milestone:payment,created_at:previous+"T08:00:00Z",status:"failed",cost_usd:.125,
      agent_calls:[call(day+"T08:01:00Z",0,3000,500,1000,200,.125,"failed")]},
    {id:"471c7a4d513c8bd2",repo,created_at:previous+"T08:00:00Z",status:"merged",cost_usd:.125,
      agent_calls:[call(day+"T08:05:00Z",0,1200,300,0,0,.125)]}
  ]};
const legacy={...fixture,tasks:fixture.tasks.map(({milestone,...task})=>task)};

async function checkCSV(file) {
  const text=fs.readFileSync(await file.path(),"utf8");
  assert.ok(text.startsWith("\uFEFF") && text.endsWith("\r\n"));
  assert.ok(!text.includes(payment) && !text.includes(compatibility));
  const lines=text.slice(1,-2).split("\r\n"),columns=lines.shift().split(",");
  assert.deepEqual(columns,["day_utc","time","repo","task_id","goal_id","step","stage","agent","provider",
    "model","status","source","review_rejection_recorded","fallback","estimated","usage_reported",
    "input_tokens","output_tokens","total_tokens","cache_status","cache_read_tokens","cache_write_tokens","cost_usd"]);
  const rows=lines.map(line=>{
    const cells=line.split(",");
    assert.equal(cells.length,columns.length);
    return ["goal_id","step","task_id","day_utc","total_tokens","cost_usd"].map(k=>cells[columns.indexOf(k)]);
  });
  assert.deepEqual(rows,[
    [id,"3",fixture.tasks[2].id,day,"3500","0.125"],
    [id,"1",fixture.tasks[0].id,previous,"2500","0.25"]
  ]);
}

module.exports=async ({page,url,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  const saved=page.viewportSize(),routeID="goals/"+id+"/usage";
  const open=route=>page.evaluate(route=>window.ForgeNavigation.open(route),route);
  const el=id=>page.locator("#tokens-"+id);
  const selector=el("goal-step"),panel=el("goal-milestones"),rows=el("goal-milestone-rows").locator("li");
  const api=url+"/api/**",endpoint=url+"/api/state?view=usage&goal="+id;
  const etag='"goal_usage.milestones"',oldTag='"goal_usage.legacy"';
  const unexpected=[],csvFiles=[];
  const record=file=>{if(file.suggestedFilename().endsWith(".csv")) csvFiles.push(file.suggestedFilename());};
  let next;
  const guard=async route=>{
    const req=route.request();
    if(req.method()==="GET") {
      if(req.url()===endpoint && next) {
        const reply=next;
        next=undefined;
        return route.fulfill(reply);
      }
      // The background board can poll. Milestones themselves must come
      // from the authorized goal snapshot, even on a fresh deep link.
      if([url+"/api/state?view=summary",url+"/api/state?view=token_today"].includes(req.url()) ||
          !/^\/api\/(?:v1\/)?(?:state|goals|tasks|tokens)\b/.test(new URL(req.url()).pathname)) return route.fallback();
    }
    unexpected.push(req.method()+" "+req.url());
    return route.fulfill({status:409,json:{error:"意外请求"}});
  };
  const load=async ({action="refresh",status=200,json=fixture,prior=etag}={})=>{
    const headers={"Cache-Control":"no-store","X-State-Tag":'"goal-state"'};
    if(status<400) headers.ETag=json===legacy?oldTag:etag;
    next=status===304?{status,headers}:{status,headers,json};
    const [response]=await Promise.all([page.waitForResponse(endpoint),action==="open"?open(routeID):el(action).click()]);
    assert.equal(response.status(),status);
    assert.equal(response.request().headers()["if-none-match"],action==="open"?undefined:prior);
    await page.locator("#tokens-refresh:enabled").waitFor();
    assert.equal(next,undefined);
    assert.deepEqual(unexpected,[]);
    assert.equal(new URL(page.url()).hash,"#/"+routeID);
  };
  const download=async()=>{
    const [file]=await Promise.all([page.waitForEvent("download"),el("export").click()]);
    const data=JSON.parse(fs.readFileSync(await file.path(),"utf8"));
    assert.deepEqual(data.goal,{id,repo,step_count:4,cost_usd:1.125});
    return data;
  };
  const all=async()=>{
    assert.equal(await selector.inputValue(),"");
    assert.equal(await el("period").inputValue(),"all");
    assert.equal(await el("total").innerText(),"16,500");
    assert.equal(await el("goal-cost").innerText(),"$1.125");
    assert.equal(await el("goal-retained").innerText(),"$0.875");
  };
  const concealed=async()=>{
    assert.ok(await panel.isHidden());
    assert.equal(await rows.count(),0);
    assert.equal(await selector.locator('option[value^="@"]').count(),0);
    const html=await el("page").innerHTML();
    assert.ok(!html.includes(payment) && !html.includes(compatibility));
  };
  const shots=async()=>{
    for(const [width,height] of [[1360,880],[320,760]]) {
      await page.setViewportSize({width,height});
      await panel.evaluate(async box=>{
        await document.fonts.ready;
        box.scrollIntoView({block:"center",behavior:"instant"});
        await new Promise(requestAnimationFrame);
        await Promise.allSettled(document.getAnimations().filter(a=>a instanceof CSSTransition).map(a=>a.finished));
      });
      for(const box of [el("page"),el("goal"),panel,rows.first(),rows.last(),rows.last().locator("button"),selector]) {
        assert.ok(await box.evaluate(n=>{
          const rect=n.getBoundingClientRect();
          return rect.width>0 && rect.left>=-1 && rect.right<=innerWidth+1 && n.scrollWidth<=n.clientWidth+1;
        }),"milestone layout overflows at "+width);
      }
      await snap((width===320?"mobile-":"")+"goal-milestones");
    }
    await page.setViewportSize(saved);
  };
  page.on("download",record);
  await page.route(api,guard);
  try {
    await load({action:"open"});
    await all();
    assert.deepEqual(await selector.evaluate(n=>[...n.options].map(o=>o.value).filter(v=>v.startsWith(":"))),
      fixture.tasks.map(t=>":"+t.id));
    assert.deepEqual(await selector.evaluate(n=>[...n.options].map(o=>o.value).filter(v=>v.startsWith("@"))),
      ["@"+payment,"@"+compatibility]);
    await panel.locator("summary").click();
    assert.equal(await rows.count(),2);
    const first=await rows.first().innerText(),second=await rows.last().innerText();
    for(const part of [payment,"6,000","$0.375"]) assert.ok(first.includes(part),part);
    for(const part of [compatibility,"9,000","$0.625","$0.375"]) assert.ok(second.includes(part),part);
    const whole=await download();
    assert.equal(whole.filters.milestone,undefined);
    assert.equal(whole.filters.task,undefined);
    const ledger=whole.goal_totals;
    assert.deepEqual([ledger.retained.calls,ledger.retained.total,ledger.retained.cost],[5,16500,.875]);
    assert.deepEqual(ledger.milestones.map(m=>[m.name,m.steps,m.cost_usd,m.retained.calls,m.retained.total,m.retained.cost]),
      [[payment,[1,3],.375,2,6000,.375],[compatibility,[2],.625,2,9000,.375]]);

    await selector.selectOption({value:"@"+compatibility});
    assert.equal(await rows.last().locator("button").getAttribute("aria-current"),"true");
    assert.equal(await el("total").innerText(),"9,000");
    assert.match(await el("warning").innerText(),/历史记录可能缺失/);
    await shots();
    await rows.first().locator("button").click();
    assert.equal(await rows.first().locator("button").getAttribute("aria-current"),"true");
    assert.equal(await rows.last().locator("button").getAttribute("aria-current"),"false");
    assert.equal(await selector.inputValue(),"@"+payment);
    assert.equal(await el("total").innerText(),"6,000");
    assert.equal(await el("read").innerText(),"1,300");
    assert.equal(await el("write").innerText(),"300");
    await load({status:304});
    assert.equal(await selector.inputValue(),"@"+payment);
    assert.equal(await el("total").innerText(),"6,000");
    assert.equal(await el("goal-cost").innerText(),"$1.125");
    assert.equal(await el("goal-retained").innerText(),"$0.875");
    assert.doesNotMatch(await el("warning").textContent(),/历史记录可能缺失/);
    const selected=await download();
    assert.equal(selected.filters.milestone,payment);
    assert.equal(selected.filters.task,undefined);
    assert.deepEqual(selected.goal_totals,ledger);
    assert.deepEqual([selected.metrics.calls,selected.metrics.total,selected.metrics.cost,
      selected.groups.map(g=>g.total)],[2,6000,.375,[3500,2500]]);
    const [file]=await Promise.all([page.waitForEvent("download"),load({action:"csv",status:304})]);
    await checkCSV(file);

    // Current and previous periods must share the same scope. Today's
    // unnamed code call and the other milestone's reviewer do not count.
    await el("period").selectOption("today");
    assert.equal(await el("total").innerText(),"3,500");
    await el("roles-toggle").click();
    assert.equal(await el("roles-rows").locator("tr").count(),1);
    assert.match(await el("roles-rows").innerText(),/结算开发/);
    assert.deepEqual(await el("roles-rows").locator("td").allTextContents(),["2,500","3,500","+1,000"]);
    await selector.selectOption(":"+fixture.tasks[2].id);
    const one=await download();
    assert.equal(one.filters.task,fixture.tasks[2].id);
    assert.equal(one.filters.milestone,undefined);
    assert.deepEqual(one.goal_totals,ledger);
    await el("reset").click();
    await all();

    // A similar name cannot silently add an unrelated task at refresh.
    const regrouped=structuredClone(fixture);
    regrouped.tasks[3].milestone=payment;
    await selector.selectOption({value:"@"+payment});
    await load({json:regrouped});
    assert.equal(await selector.inputValue(),"!");
    assert.ok(await el("error").isVisible());
    assert.ok(await el("export").isDisabled() && await el("csv").isDisabled());
    await el("reset").click();
    await load();
    await all();

    // Old servers and a narrowed path policy can both omit the names.
    // The same goal and task IDs alone must not revive a hidden group.
    await selector.selectOption({value:"@"+payment});
    await load({json:legacy});
    await concealed();
    assert.equal(await selector.inputValue(),"!");
    assert.ok(await el("error").isVisible());
    assert.equal(await el("total").textContent(),"");
    assert.ok(await el("export").isDisabled() && await el("csv").isDisabled());
    await el("reset").click();
    await all();
    await concealed();
    const plain=await download();
    assert.equal(plain.filters.milestone,undefined);
    assert.equal(plain.goal_totals.milestones?.length??0,0);
    const raw=JSON.stringify(plain);
    assert.ok(!raw.includes(payment) && !raw.includes(compatibility));

    await load({prior:oldTag});
    await selector.selectOption({value:"@"+compatibility});
    await load({action:"csv",status:403,json:{error:"无权读取"}});
    await el("error").filter({hasText:"已取消导出"}).waitFor();
    await concealed();
    assert.ok(await el("content").isHidden() && await el("goal").isHidden());
    assert.ok(await el("export").isDisabled() && await el("csv").isDisabled());
    assert.doesNotMatch(await el("page").textContent(),/market\/checkout|atlas-2|beacon-1/);
    assert.deepEqual(csvFiles,[file.suggestedFilename()]);
  } finally {
    try {
      await page.setViewportSize(saved);
      await open("tasks");
      await page.locator("#task-workspace").waitFor();
    } finally {
      page.off("download",record);
      await page.unroute(api,guard);
    }
  }
  assert.deepEqual(unexpected,[]);
  assert.equal(new URL(page.url()).hash,"#/tasks");
  console.log("Goal milestone usage, filtering and revocation verified");
};
