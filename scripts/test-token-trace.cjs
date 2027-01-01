"use strict";
const usageFixture=require("./usage-fixture.cjs");
const assert=require("node:assert/strict");
const fs=require("node:fs");

// The first period of this 366-day window is half a month. Its highest
// expense still has two retained task calls, but the token peak has none.
const day="2027-01-15", from="2026-01-15", to="2026-01-31", repo="demo/checkout", other="demo/cart";
const row=(day,input,extra={})=>({day,repo,kind:"task",calls:1,missing:0,failed:0,estimated:0,
  archived:0,input,output:0,read:0,write:0,cost_usd:.125,...extra});
const history={view:"token_history",mode:"live",day,from,planning:true,partial:false,rows:[
  row(from,1600,{calls:2,archived:1,failed:1,cost_usd:.625}),row(to,900),
  row(from,600,{kind:"planning",failed:1}),row(from,5000,{repo:other,failed:1}),
  row("2026-02-01",400),
  ...Array.from({length:9},(_,i)=>row("2026-"+String(i+3).padStart(2,"0")+"-08",i?100:4800,{archived:1})),
  row(day,300)
]};
function call(date,input,status="ok",stage="code") {
  return {time:date+"T08:00:00Z",stage,status,name:stage==="goal"?"目标规划":"研发",provider:"local",
    model:stage==="goal"?"planner":"writer",cost_usd:.125,usage:{prompt_tokens:input,completion_tokens:0}};
}
function task(id,repo,...agent_calls) {
  return {id:id.repeat(16),repo,status:"merged",created_at:agent_calls[0].time,cost_usd:.125*agent_calls.length,agent_calls};
}
const report={view:"report",mode:"live",day,spent_usd:.125,repositories:[repo,other],
  planning_calls:[{repo,estimated:false,call:call(from,600,"failed","goal")}],
  tasks:[task("a",repo,call("2026-01-14",700,"failed"),call(from,1400,"failed"),call(to,900),
    call("2026-02-01",400),call(day,300)),task("b",other,call(from,5000,"failed"))]};

module.exports=async ({page,url,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  const open=id=>page.evaluate(id=>window.ForgeNavigation.open(id),id);
  const el=id=>page.locator("#tokens-"+id), h=id=>el("history-"+id);
  const bin=date=>h("rows").locator('li[data-history-from="'+date+'"]');
  const detail=date=>bin(date).locator("button[data-history-detail]");
  const api=url+"/api/**", calls=url+"/api/state?view=usage", trend=url+"/api/tokens/history";
  const unexpected=[];
  let next;
  const guard=async route=>{
    const req=route.request();
    if(req.method()==="GET") {
      if(![calls,trend].includes(req.url())) return route.fallback();
      if(req.url()===next?.endpoint) {
        const {json,tag,status}=next;
        next=null;
        return route.fulfill({status,json:usageFixture(json),headers:{"X-State-Tag":tag}});
      }
    }
    unexpected.push(req.method()+" "+req.url());
    return route.fulfill({status:409,json:{error:"意外请求"}});
  };
  async function load(button,json=report,tag='"trace-fixture"',status=200) {
    const endpoint=json===history?trend:calls;
    next={endpoint,json:status===200?json:{error:"暂时无法读取"},tag,status};
    const [response]=await Promise.all([page.waitForResponse(endpoint),button?button.click():open("tokens")]);
    assert.equal(response.status(),status);
    await page.locator("#tokens-refresh:enabled").waitFor();
    assert.equal(next,null);
    assert.deepEqual(unexpected,[]);
  }
  const selected=async (get,fields)=>{
    for(const [id,value] of Object.entries(fields)) assert.equal(await get(id).inputValue(),value,id);
  };
  const traced=async (kind,total)=>{
    assert.ok(await el("trace").isVisible());
    await selected(el,{period:"custom",from,to,repo:":"+repo,kind});
    assert.equal(await el("total").innerText(),total);
  };
  const denied=async narrowed=>{
    await load(el("refresh"),narrowed,'"restricted"');
    assert.ok(await el("error").isVisible());
    assert.ok(await el("export").isDisabled());
    for(const id of ["groups","calls","total"]) assert.equal(await el(id).textContent(),"");
  };
  const filters={period:"366",unit:"month",repo,kind:"task",metric:"cost_usd"};
  await page.route(api,guard);
  try {
    await load();
    await load(el("tab-history"),history);
    for(const [id,value] of Object.entries(filters)) if(id!=="metric") await h(id).selectOption(value);
    assert.ok(await h("peak-detail").isHidden());
    await h("next").click();
    const archived=bin("2026-03-01");
    assert.match(await archived.innerText(),/已全部归档/);
    assert.equal(await archived.locator("button").count(),0);
    await h("metric").selectOption("cost_usd");
    assert.match(await h("peak").innerText(),/2026-01-15.*2026-01-31/);
    assert.equal(await h("page").innerText(),"2 / 2");
    await h("peak-detail").scrollIntoViewIfNeeded();
    await snap("token-trace-peak");
    await load(h("peak-detail"));
    await traced("task","2,300");
    assert.match(await el("trace-note").innerText(),/2 次调用.*1 次已归档/);
    const lastDay=el("chart").locator("button").last();
    await lastDay.press("Enter");
    assert.equal(await el("total").innerText(),"900");
    await el("return").press("Enter");
    await traced("task","2,300");
    assert.ok(await lastDay.evaluate(b=>document.activeElement===b));
    await el("kind").selectOption("failed");
    await traced("failed","1,400");
    assert.equal(await el("calls").locator("li").count(),1);
    const [file]=await Promise.all([page.waitForEvent("download"),el("export").click()]);
    const data=JSON.parse(fs.readFileSync(await file.path(),"utf8"));
    assert.deepEqual(data.trace,{from,to,kind:"task",repo});
    assert.deepEqual([data.kind,data.metrics.calls,data.metrics.failed,data.metrics.total],["failed",1,1,1400]);
    await el("reset").click();
    await traced("task","2,300");
    await el("trace").scrollIntoViewIfNeeded();
    await snap("token-trace");
    const previousSize=page.viewportSize();
    try {
      await page.setViewportSize({width:320,height:760});
      await el("trace").scrollIntoViewIfNeeded();
      const positions=await Promise.all(["advanced","reset"].map(id=>el(id).boundingBox()));
      assert.ok(Math.abs(positions[0].y-positions[1].y)<2);
      await snap("mobile-token-trace");
    } finally {
      await page.setViewportSize(previousSize);
    }
    await load(el("trace-back"),history,'"retry"',503);
    assert.ok(await el("error").isVisible());
    assert.ok(await el("export").isDisabled());
    await load(el("refresh"),history);
    await selected(h,filters);
    assert.equal(await page.evaluate(()=>document.activeElement.id),"tokens-history-peak-detail");
    assert.equal(await h("page").innerText(),"2 / 2");
    // Matching totals do not prove that an earlier archive count is current.
    await load(detail(from),report,'"newer"');
    await traced("task","2,300");
    assert.doesNotMatch(await el("trace-note").innerText(),/1 次已归档/);
    await denied({...report,repositories:[other],planning_calls:[],tasks:[report.tasks[1]]});

    await load(el("trace-back"),history);
    assert.equal(await page.evaluate(()=>document.activeElement.dataset.historyDetail),from);
    await h("kind").selectOption("planning");
    await load(detail(from));
    await traced("planning","600");
    const {planning_calls,...tasksOnly}=report;
    await denied(tasksOnly);
    await load(el("trace-back"),history);
    await h("kind").selectOption("all");
    await load(h("peak-detail"));
    await traced("all","2,900");
    await load(el("trace-clear"));
    assert.ok(await el("trace").isHidden());
    assert.ok(await el("content").isVisible());
    await selected(el,{period:"week",repo:"",kind:"all"});
    await el("period").selectOption("today");
    assert.equal(await el("total").innerText(),"300");
  } finally {
    try { await open("tasks"); }
    finally { await page.unroute(api,guard); }
  }
  assert.deepEqual(unexpected,[]);
  assert.equal(new URL(page.url()).hash,"#/tasks");
  console.log("Token trace verified across clipped, archived and restricted periods");
};
