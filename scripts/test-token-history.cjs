"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");

// A fixed UTC year boundary keeps the first and last included dates testable
// irrespective of the browser's local day. Costs are exact binary fractions.
const day="2027-01-01", checkout="demo/checkout", shop="demo/shop";
function fixture() {
  const row=(day,repo,input,output,extra={})=>({
    day,repo,kind:"task",calls:1,missing:0,estimated:0,failed:0,
    input,output,read:0,write:0,cost_usd:.125,archived:1,...extra
  });
  return {view:"token_history",mode:"live",day,from:"2026-01-01",planning:true,partial:false,rows:[
    row("2026-01-01",checkout,8000,1000),
    row("2026-10-03",shop,6000,1000),
    row("2026-10-04",shop,4000,1000),
    row("2026-12-02",checkout,2000,1000),
    ...[2,5,3,1,8,4,7,6,9].map((v,i)=>row("2026-12-"+String(3*i+3).padStart(2,"0"),checkout,800*v,200*v,{
      calls:3,missing:+(i===2),estimated:+(i===2),failed:+(i===1),read:300*v,write:50*v,cost_usd:v/32
    })),
    row("2026-12-30",shop,800,200,{kind:"planning",calls:2,read:350,write:50}),
    row("2026-12-31",shop,0,0,{calls:2,missing:2,estimated:2,failed:2,cost_usd:.25}),
    row(day,checkout,300,100,{calls:10,missing:1,estimated:1,failed:1,read:120,write:15,archived:3}),
    row(day,shop,1200,400,{kind:"planning",calls:2,estimated:1,read:300,write:100,cost_usd:.5})
  ]};
}
function detail() {
  const repo="demo/detail-only", time=day+"T00:10:00Z";
  return {view:"report",mode:"live",day,spent_usd:.125,repositories:[repo],planning_calls:[],tasks:[{
    id:"de01".repeat(4),repo,source:"manual",status:"merged",attempt:1,created_at:time,updated_at:time,
    cost_usd:.125,agent_calls:[{time,attempt:1,status:"ok",stage:"code",model:"detail-model",
      name:"开发",provider:"detail-provider",cost_usd:.125,usage:{prompt_tokens:100,completion_tokens:20}}]
  }]};
}

module.exports=async ({page,url,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  const desktop={width:1360,height:880}, saved=page.viewportSize();
  const open=id=>page.evaluate(id=>window.ForgeNavigation.open(id),id);
  const el=id=>page.locator("#tokens-"+id), h=id=>el("history-"+id);
  const report=url+"/api/state?view=report", history=url+"/api/tokens/history", api=url+"/api/**";
  const reads=[],unexpected=[];
  let next;
  const guard=async route=>{
    const req=route.request();
    if(req.method()==="GET") {
      if(![report,history].includes(req.url())) return route.fallback();
      if(next && req.url()===next.endpoint) {
        const {json,status,hold}=next;
        next=null;
        reads.push(req.url());
        if(hold) await hold;
        return route.fulfill({json,status});
      }
    }
    unexpected.push(req.method()+" "+new URL(req.url()).pathname);
    return route.fulfill({status:409,json:{error:"意外请求"}});
  };
  const cleared=async ()=>{
    assert.ok(await el("content").isHidden());
    assert.ok(await el("history").isHidden());
    assert.ok(await el("export").isDisabled());
    assert.equal(await el("history").textContent(),"");
    assert.doesNotMatch(await el("page").textContent(),/demo\/|detail-model|detail-provider/);
  };
  const load=async (json,{endpoint=history,action="refresh",status=200,pending=false}={})=>{
    let release;
    next={endpoint,json,status,hold:pending && new Promise(resolve=>{release=resolve;})};
    const response=page.waitForResponse(r=>r.url()===endpoint);
    try {
      await Promise.all([page.waitForRequest(endpoint),action==="open"?open("tokens"):el(action).click()]);
      if(pending) {
        await el("loading").waitFor();
        await cleared();
      }
    } finally {
      release?.();
    }
    assert.equal((await response).status(),status);
    assert.equal(next,null);
    await page.locator("#tokens-refresh:enabled").waitFor();
    assert.ok(await el("loading").isHidden());
    assert.deepEqual(unexpected,[]);
  };
  const tab=async name=>{
    for(const key of ["detail","history"]) {
      assert.equal(await el("tab-"+key).getAttribute("aria-pressed"),String(key===name));
    }
  };
  const stat=async (key,n)=>{
    const expected=n===null?"—":n.toLocaleString("en-US");
    assert.equal((await h(key).innerText()).trim(),expected,key);
  };
  const choose=async (key,value,n)=>{
    await h(key).selectOption(value);
    assert.equal(await h(key).inputValue(),value);
    await stat("total",n);
  };
  const download=async ()=>{
    const [file]=await Promise.all([page.waitForEvent("download"),el("export").click()]);
    const raw=fs.readFileSync(await file.path(),"utf8");
    assert.doesNotMatch(raw,/detail-only|detail-model|agent_calls|"(tasks|rows|groups)"/);
    const data=JSON.parse(raw);
    assert.equal(data.view,"token_history");
    assert.equal(data.mode,"live");
    assert.equal(data.day,day);
    assert.equal(data.to,day);
    assert.equal(data.timezone,"UTC");
    return data;
  };
  const save=async ()=>{
    const data=await download();
    assert.equal(data.series[0].from,data.from);
    assert.equal(data.series.at(-1).to,data.to);
    for(const [i,b] of data.series.entries()) {
      assert.ok(b.from<=b.to);
      if(i) assert.equal(Date.parse(b.from)-Date.parse(data.series[i-1].to),86400000);
      assert.equal(b.total,b.input+b.output);
    }
    for(const [key,n] of Object.entries(data.total)) {
      assert.equal(data.series.reduce((v,b)=>v+b[key],0),n,key);
    }
    return data;
  };
  const shot=async name=>{
    await page.evaluate(async()=>{
      window.scrollTo(0,0);
      await document.fonts.ready;
      await new Promise(resolve=>requestAnimationFrame(resolve));
      await Promise.allSettled(document.getAnimations().filter(a=>a instanceof CSSTransition).map(a=>a.finished));
    });
    for(const selector of ["html","body","#tokens-page","#tokens-history","#tokens-history-chart","#tokens-history-rows"]) {
      const box=await page.locator(selector).evaluate(node=>{
        const {left,right}=node.getBoundingClientRect();
        return {left,right,width:node.clientWidth,content:node.scrollWidth,viewport:innerWidth};
      });
      assert.ok(box.width>0 && box.left>=-1 && box.right<=box.viewport+1 && box.content<=box.width+1,
        selector+" overflows "+JSON.stringify(box));
    }
    await snap(name);
  };
  const data=fixture();
  await page.route(api,guard);
  try {
    await page.setViewportSize(desktop);
    await load(detail(),{endpoint:report,action:"open"});
    await tab("detail");
    assert.equal(await el("total").innerText(),"120");
    assert.deepEqual(reads,[report],"the default view must not preload long-term usage");

    await load(data,{action:"tab-history",pending:true});
    await tab("history");
    assert.ok(await el("content").isHidden());
    assert.equal(await h("period").inputValue(),"30");
    assert.equal(await h("unit").inputValue(),"day");
    assert.match(await h("range").innerText(),/2026-12-03.*2027-01-01.*UTC/);
    const totals={calls:43,missing:4,estimated:5,failed:4,archived:15,
      input:38300,output:9700,total:48000,read:14270,write:2415,cost_usd:2.40625};
    for(const key of ["total","input","output","calls","missing","estimated","archived","failed"]) {
      await stat(key,totals[key]);
    }
    assert.equal(await h("cost").innerText(),"$2.40625");
    assert.match(await h("coverage").innerText(),/39\s*\/\s*43/);
    assert.match(await h("warning").innerText(),/未记录/);
    assert.match(await h("chart").getAttribute("aria-label"),/9,000.*2026-12-27/);
    await shot("token-history");
    await page.setViewportSize({width:320,height:720});
    await shot("mobile-token-history");
    await page.setViewportSize(desktop);
    const rows=h("rows").locator("li");
    assert.equal(await rows.count(),8);
    assert.match(await rows.first().innerText(),/2027-01-01/);
    await h("next").click();
    assert.equal(await rows.count(),4);
    assert.match(await rows.last().innerText(),/2026-12-03/);
    assert.ok(await h("next").isDisabled());
    await h("prev").click();
    const daily=await save();
    assert.deepEqual(daily.total,totals);
    assert.equal(daily.from,"2026-12-03");
    assert.equal(daily.unit,"day");
    assert.equal(daily.period,"30");
    assert.equal(daily.series.length,30);
    assert.equal(daily.series[1].calls,0);
    assert.equal(daily.series.at(-2).missing,2);
    assert.equal(daily.series.at(-1).total,2000);

    await choose("period","month",2000);
    assert.match(await h("range").innerText(),/2027-01-01.*UTC/);
    await choose("period","90",56000);
    assert.match(await h("range").innerText(),/2026-10-04/);
    await choose("period","366",72000);
    await choose("unit","month",72000);
    const yearly=await save();
    assert.equal(yearly.from,data.from);
    assert.equal(yearly.unit,"month");
    assert.equal(yearly.clipped,false);
    assert.equal(yearly.series.length,13);
    assert.deepEqual(yearly.series.map(b=>b.total),[9000,0,0,0,0,0,0,0,0,12000,0,49000,2000]);
    assert.equal(yearly.series.at(-1).from,day);

    await h("reset").click();
    await choose("repo",shop,2600);
    await choose("kind","task",null);
    await stat("missing",2);
    assert.equal(await h("cost").innerText(),"$0.25");
    assert.ok(await h("empty").isHidden());
    assert.equal((await save()).total.calls,2);
    await choose("period","month",null);
    await h("empty").waitFor();
    assert.ok(await el("export").isDisabled());
    assert.equal(await rows.count(),0);
    await choose("kind","planning",1600);
    await choose("period","30",2600);
    const filtered=await save();
    assert.equal(filtered.repo,shop);
    assert.equal(filtered.kind,"planning");
    assert.equal(filtered.total.calls,4);
    assert.equal(filtered.total.total,2600);
    assert.equal(filtered.total.estimated,1);
    assert.equal(filtered.total.archived,2);
    assert.deepEqual(reads,[report,history],"filters, pagination and downloads must reuse the current snapshot");

    // Both selected dimensions disappear. Until reset, neither may widen to all.
    const from="2026-12-22";
    await load({...data,planning:false,partial:true,from,
      rows:data.rows.filter(r=>r.repo===checkout && r.day>=from)},{pending:true});
    await el("error").waitFor();
    assert.match(await el("error").innerText(),/不可用/);
    for(const key of ["repo","kind"]) assert.equal(await h(key).inputValue(),"!");
    assert.doesNotMatch(await el("page").textContent(),/demo\/shop/);
    assert.equal(await h("total").count(),0);
    assert.ok(await el("export").isDisabled());
    await h("reset").click();
    await stat("total",15400);
    assert.ok(await el("error").isHidden());
    assert.equal(await h("kind").locator('option[value="planning"]').count(),0);
    assert.match(await h("warning").innerText(),/不完整/);
    const clipped=await save();
    assert.equal(clipped.planning,false);
    assert.equal(clipped.partial,true);
    assert.equal(clipped.clipped,true);
    assert.equal(clipped.from,from);
    assert.equal(clipped.series.length,11);

    // Exact storage keys can differ only in case, even within one UTC day.
    // These three costs also straddle the six-decimal rounding boundary if
    // summed from daily subtotals instead of the original authorized rows.
    const alias="Demo/Shop";
    const priced=(day,repo,cost_usd)=>({...data.rows[0],day,repo,cost_usd});
    const mixed=[
      priced("2026-12-21",alias,.01),
      priced("2026-12-22",alias,.01),
      priced("2026-12-22",shop,.0600005),
      priced(day,checkout,1)
    ];
    await load({...data,rows:mixed});
    assert.equal(await h("repo").locator("option").count(),3);
    await choose("repo",alias,27000);
    assert.equal(await h("cost").innerText(),"$0.080001");
    const byDay=await download();
    assert.equal(byDay.repo,alias);
    assert.equal(byDay.unit,"day");
    assert.equal(byDay.total.cost_usd,.0800005);
    assert.equal(byDay.total.calls,3);
    await choose("unit","month",27000);
    assert.equal(await h("cost").innerText(),"$0.080001");
    const byMonth=await download();
    assert.equal(byMonth.unit,"month");
    assert.deepEqual(byMonth.total,byDay.total);

    // After a narrower refresh retain only the spelling and rows still visible.
    await load({...data,rows:mixed.slice(2)},{pending:true});
    assert.equal(await h("repo").inputValue(),shop);
    assert.ok(!(await el("page").textContent()).includes(alias));
    await stat("total",9000);
    const narrowed=await save();
    assert.equal(narrowed.repo,shop);
    assert.equal(narrowed.total.cost_usd,.0600005);
    assert.equal(narrowed.total.calls,1);
    await h("reset").click();

    for(const malformed of [
      {...data,rows:[...data.rows,data.rows[0]]},
      {...data,rows:[{...data.rows[0],read:8001}]},
      {...data,planning:false}
    ]) {
      await load(malformed);
      await el("error").waitFor();
      await cleared();
    }
    await load(data);
    await stat("total",48000);
    await load({error:"无权读取"},{status:403,pending:true});
    await el("error").waitFor();
    await cleared();
    await load({...data,mode:"demo",rows:[]});
    await h("empty").waitFor();
    assert.match(await h("empty").innerText(),/模拟/);
    assert.ok(await el("export").isDisabled());
    await load(data);
    await stat("total",48000);
    await load(detail(),{endpoint:report,action:"tab-detail",pending:true});
    await tab("detail");
    assert.equal(await el("total").innerText(),"120");
    assert.ok(await el("history").isHidden());
    await el("close").click();
    await page.locator("#task-workspace").waitFor();
  } finally {
    try {
      await page.setViewportSize(desktop);
      await open("tasks");
    } finally {
      await page.unroute(api,guard);
      await page.setViewportSize(saved);
    }
  }
  assert.deepEqual(unexpected,[]);
  assert.equal(new URL(page.url()).hash,"#/tasks");
  console.log("Token history verified across UTC boundaries, archive totals, exports, scope changes and failed refreshes");
};
