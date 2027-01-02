"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");

// Usage retains only today's three receipts. The older six, including a
// failed call with no tokens, change both the token and the expense leaders.
const day="2027-01-02",peak="2027-01-01",prior="2026-12-31";
const checkout="demo/checkout",shop="demo/shop",planner="demo/planner",absent="demo/docs",
  cache="demo/cache",long="demo/"+"warehouse".repeat(7),failed="demo/unmetered";
const row=(repo,input,output,cost_usd,extra={})=>({
  day,repo,kind:"task",calls:1,missing:0,estimated:0,failed:0,archived:0,
  input,output,read:0,write:0,cost_usd,cache_coverage:{known:1,reported:1},...extra
});
const archive=(repo,input,output,cost_usd,extra)=>row(repo,input,output,cost_usd,{
  day:prior,archived:1,archived_usage:{input,output,cost_usd},...extra
});
const retained=[row(checkout,100,0,.25),row(shop,200,1600,1),row(shop,100,100,.25,{kind:"planning"})];
const history={view:"token_history",mode:"live",day,from:"2026-01-02",partial:false,planning:true,rows:[
  archive(planner,900,100,.5,{kind:"planning",read:80,cache_coverage:undefined}),
  archive(absent,490,10,.125,{cache_coverage:{known:1,reported:0}}),
  archive(cache,293,7,.25,{read:280,write:10}),
  archive(long,197,3,.125,{read:1}),
  archive(failed,0,0,12,{missing:1,estimated:1,failed:1,cache_coverage:undefined}),
  archive(checkout,5000,900,1.5,{day:peak,read:50}),...retained
]};
const time=day+"T12:00:00Z";
const call=({kind,cost_usd,input,output,read,write})=>({
  label:kind==="task"?0:1,time,status:"ok",cost_usd,input,output,read,write
});
const usage={view:"usage",mode:"live",day,spent_usd:1.5,repo_limits:{},
  repositories:[checkout,shop,planner,absent,cache,long,failed],
  labels:["code","goal"].map(stage=>({stage,provider:"local",name:stage,model:"test"})),
  tasks:retained.slice(0,2).map((r,i)=>({repo:r.repo,id:String(i+1).repeat(16),created_at:time,
    status:"merged",cost_usd:r.cost_usd,agent_calls:[call(r)]})),
  planning_calls:[{repo:shop,estimated:false,call:call(retained[2])}]};

module.exports=async ({page,url,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  const saved=page.viewportSize(),desktop={width:1360,height:880};
  const open=id=>page.evaluate(id=>window.ForgeNavigation.open(id),id);
  const el=id=>page.locator("#tokens-"+id),h=id=>el("history-"+id),rank=id=>h("rank-"+id);
  const rows=rank("rows").locator("li[data-history-repo]");
  const item=name=>rank("rows").locator('li[data-history-repo="'+name+'"]');
  const choose=name=>item(name).locator('button[data-rank-repo="'+name+'"]').click();
  const order=async (...names)=>assert.deepEqual(await rows.evaluateAll(xs=>xs.map(x=>x.dataset.historyRepo)),names);
  const check=async (name,value,share)=>{
    assert.equal(await item(name).locator(".tu-rank-value").innerText(),value,name);
    if(share) assert.equal(await item(name).locator(".tu-rank-share").innerText(),share,name);
  };
  const api=url+"/api/**",report=url+"/api/state?view=usage",trend=url+"/api/tokens/history";
  const unexpected=[];
  let next;
  const guard=async route=>{
    const req=route.request();
    if(req.method()==="GET") {
      if(![report,trend].includes(req.url())) return route.fallback();
      if(req.url()===next?.endpoint) {
        const {json,status}=next;
        next=null;
        return route.fulfill({json,status});
      }
    }
    unexpected.push(req.method()+" "+req.url());
    return route.fulfill({status:409,json:{error:"意外请求"}});
  };
  const load=async (button,json,status=200)=>{
    const endpoint=json===usage?report:trend;
    next={endpoint,json,status};
    const [res]=await Promise.all([page.waitForResponse(endpoint),button?button.click():open("tokens")]);
    assert.equal(res.status(),status);
    await page.locator("#tokens-refresh:enabled").waitFor();
    assert.equal(next,null);
    assert.deepEqual(unexpected,[]);
  };
  await page.route(api,guard);
  try {
    await page.setViewportSize(desktop);
    await load(null,usage);
    await el("group").selectOption("repo");
    assert.deepEqual(await el("groups").locator("strong").allTextContents(),[shop,checkout]);
    assert.equal(await el("total").innerText(),"2,100");
    await load(el("tab-history"),history);
    assert.equal(await h("total").innerText(),"10,000");
    assert.equal(await rank("scope").inputValue(),"period");
    await order(checkout,shop,planner,absent,cache,long);
    await check(checkout,"6,000","60.0%");
    await check(shop,"2,000","20.0%");
    assert.match(await item(checkout).locator(".tu-rank-note").innerText(),/2 次调用.*已归档 1 次/);
    for(const width of [1360,320]) {
      await page.setViewportSize({width,height:width===320?740:880});
      await h("ranking").evaluate(async box=>{
        await document.fonts.ready;
        box.scrollIntoView({block:"start",behavior:"instant"});
      });
      assert.ok(await rank("title").evaluate(n=>{
        const rect=n.getBoundingClientRect();
        return n.contains(document.elementFromPoint(rect.left+5,rect.top+6));
      }),"ranking heading is clear of the fixed toolbar");
      for(const box of [h("ranking"),rank("rows"),item(long),item(long).locator("button")]) {
        assert.ok(await box.evaluate(n=>{
          const r=n.getBoundingClientRect();
          return r.width>0 && r.left>=-1 && r.right<=innerWidth+1 && n.scrollWidth<=n.clientWidth+1;
        }),"ranking overflow at "+width);
      }
      await snap((width===320?"mobile-":"")+"token-repo-ranking");
    }
    await page.setViewportSize(desktop);
    await rank("next").click();
    await order(failed);
    await check(failed,"—","—");
    assert.match(await item(failed).locator(".tu-rank-note").innerText(),/用量未记录 1 次/);
    await rank("prev").click();
    await h("metric").selectOption("cost_usd");
    assert.equal(await rows.first().getAttribute("data-history-repo"),failed);
    await check(failed,"$12.00","75.0%");
    await h("metric").selectOption("output");
    await order(shop,checkout,planner,absent,cache,long);
    await check(shop,"1,700");
    await h("metric").selectOption("read");
    await order(cache,planner,checkout,long,shop,absent);
    await check(cache,"280");
    await check(planner,"80");
    await check(shop,"0","0.0%");
    await check(absent,"—","—");
    assert.match(await item(planner).locator(".tu-rank-cache").innerText(),/无法核对 1/);
    assert.match(await item(absent).locator(".tu-rank-cache").innerText(),/未见拆分 1/);

    await h("metric").selectOption("tokens");
    await rank("scope").selectOption("point");
    assert.ok((await rank("range").innerText()).includes(peak));
    await order(checkout);
    await check(checkout,"5,900","100.0%");
    await h("chart").press("ArrowRight");
    assert.ok((await rank("range").innerText()).includes(day));
    await order(shop,checkout);
    await check(shop,"2,000","95.2%");
    await choose(shop);
    assert.equal(await h("repo").inputValue(),shop);
    await order(shop);
    await check(shop,"2,000","100.0%");
    await rank("all").click();
    assert.equal(await h("repo").inputValue(),"");
    await order(shop,checkout);
    await h("to-peak").click();
    await h("earlier").click();
    await order(planner,absent,cache,long,failed);
    await h("earlier").click();
    await order();
    assert.ok(await rank("empty").isVisible());
    await h("unit").selectOption("month");
    assert.match(await rank("range").innerText(),/2027-01-01.*2027-01-02/);
    await order(checkout,shop);
    await check(checkout,"6,000","75.0%");
    await h("earlier").click();
    assert.match(await rank("range").innerText(),/2026-12-04.*2026-12-31/);
    await check(planner,"1,000","50.0%");

    // December is the peak for writes. Keep January selected even
    // though the shop reported exactly zero and has no chart of its own.
    await h("metric").selectOption("write");
    await h("later").click();
    await order(checkout,shop);
    await choose(shop);
    assert.ok(await h("chart").isHidden());
    assert.equal(await rank("scope").inputValue(),"point");
    assert.match(await rank("range").innerText(),/2027-01-01.*2027-01-02.*缓存写入/);
    await check(shop,"0","—");
    await rank("all").click();
    await order(checkout,shop);
    assert.match(await rank("range").innerText(),/2027-01-01.*2027-01-02/);
    await h("metric").selectOption("tokens");
    await h("earlier").click();

    // The graph cursor is not an export filter. The file still covers the
    // entire selected period and does not acquire repository ranking rows.
    const [file]=await Promise.all([page.waitForEvent("download"),el("export").click()]);
    const raw=fs.readFileSync(await file.path(),"utf8"),data=JSON.parse(raw);
    assert.doesNotMatch(raw,/demo\/|ranking|rank_scope/);
    assert.deepEqual([data.repo,data.total.total,data.total.archived,data.series.length],["",10000,6,2]);
    await h("reset").click();
    assert.equal(await rank("scope").inputValue(),"period");
    await h("kind").selectOption("planning");
    await order(planner,shop);
    await check(shop,"200","16.7%");
    await choose(planner);
    await order(planner);
    await load(el("refresh"),{...history,planning:false,rows:[retained[1]]});
    for(const key of ["repo","kind"]) assert.equal(await h(key).inputValue(),"!");
    assert.ok(await el("export").isDisabled());
    assert.ok(await h("ranking").isHidden());
    assert.doesNotMatch(await el("history").textContent(),/demo\/planner|demo\/checkout/);
    await h("reset").click();
    await order(shop);
    await check(shop,"1,800","100.0%");
    await h("metric").selectOption("write");
    await check(shop,"0","—");
    assert.ok(await rank("scope").locator('option[value="point"]').isDisabled());
    await load(el("refresh"),{error:"无权读取"},403);
    assert.ok(await el("error").isVisible());
    assert.equal(await el("history").textContent(),"");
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
  console.log("Token repository ranking, archive coverage, selected periods and permissions verified");
};
