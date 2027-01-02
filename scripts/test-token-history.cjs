"use strict";
const usageFixture=require("./usage-fixture.cjs");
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
      calls:3,missing:+(i===2),estimated:+(i===2),failed:+(i===1),read:300*v,write:50*v,cost_usd:v/32,
      ...(i?{cache_coverage:{known:2,reported:1}}:{})
    })),
    row("2026-12-30",shop,800,200,{kind:"planning",calls:2,read:350,write:50,cache_coverage:{known:1,reported:1}}),
    row("2026-12-31",shop,0,0,{calls:2,missing:2,estimated:2,failed:2,cost_usd:.25}),
    row(day,checkout,300,100,{calls:10,missing:1,estimated:1,failed:1,read:120,write:15,archived:3,
      cache_coverage:{known:6,reported:4}}),
    row(day,shop,1200,400,{kind:"planning",calls:2,estimated:1,read:300,write:100,cost_usd:.5,
      cache_coverage:{known:2,reported:2}})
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
  const report=url+"/api/state?view=usage", history=url+"/api/tokens/history", api=url+"/api/**";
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
        return route.fulfill({json:usageFixture(json),status});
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
  const cache=async (amount,ratio,unreported,unknown)=>{
    assert.equal(await h("cache").innerText(),amount);
    assert.equal(await h("cache-coverage").innerText(),ratio);
    await stat("cache-unreported",unreported);
    await stat("cache-unknown",unknown);
  };
  // Pace the burst of real exports. A fast headless browser can otherwise
  // throttle repeated downloads while the page is still accepting clicks.
  let lastDownload=0;
  const rawDownload=async ()=>{
    const wait=lastDownload+160-Date.now();
    if(wait>0) await new Promise(resolve=>setTimeout(resolve,wait));
    const [file]=await Promise.all([page.waitForEvent("download"),el("export").click()]);
    lastDownload=Date.now();
    return fs.readFileSync(await file.path(),"utf8");
  };
  const download=async ()=>{
    const raw=await rawDownload();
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
      const {known,reported,unknown}=b.cache_coverage;
      assert.deepEqual(b.cache_coverage,{known,reported,unknown});
      assert.ok(known>=reported && reported>=0 && unknown>=0);
      assert.equal(known+unknown,b.calls-b.missing);
    }
    for(const [key,n] of Object.entries(data.total)) {
      if(key==="cache_coverage") {
        for(const k of ["known","reported","unknown"]) {
          assert.equal(data.series.reduce((v,b)=>v+b.cache_coverage[k],0),n[k],k);
        }
      } else assert.equal(data.series.reduce((v,b)=>v+b[key],0),n,key);
    }
    return data;
  };
  const trend=async (metric,title,peak,count)=>{
    assert.ok(await h("trend").isVisible());
    assert.equal(await h("metric").inputValue(),metric);
    assert.equal(await h("title").innerText(),title);
    const caption=await h("peak").innerText();
    assert.match(caption,peak);
    const graph=h("chart"),label=await graph.getAttribute("aria-label");
    assert.ok(label.includes(title) && label.includes(caption),label);
    assert.equal(await graph.locator("svg").count(),1);
    assert.equal(await graph.locator("g").count(),count);
    assert.equal(await graph.locator("rect").count(),count*(metric==="tokens"?2:1));
    assert.equal(await h("legend").isHidden(),metric!=="tokens");
  };
  const component=async (base,metric,title,peak,count)=>{
    await choose("metric",metric,base.total.total);
    await trend(metric,title,peak,count);
    // Compare every single bar against the original ordered series. Empty
    // periods stay in the download but must not create zero-height bars.
    const values=base.series.map(b=>b[metric]).filter(n=>n>0), max=Math.max(...values);
    assert.equal(values.length,count);
    const bars=await h("chart").locator("g").evaluateAll(nodes=>nodes.map(g=>{
      const rects=g.querySelectorAll("rect");
      return rects.length===1?Number(rects[0].getAttribute("height")):null;
    }));
    values.forEach((n,i)=>assert.ok(Math.abs(bars[i]-n/max*100)<1e-6,metric+" bar "+i));
  };
  const noWrites=async title=>{
    assert.ok(await h("trend").isVisible());
    assert.equal(await h("metric").inputValue(),"write");
    assert.equal(await h("title").innerText(),title);
    assert.ok(await h("legend").isHidden());
    const caption=await h("peak").innerText();
    assert.match(caption,/\b0 Token\b/);
    assert.doesNotMatch(caption,/\d{4}-\d{2}/);
    assert.equal(await h("peak-detail").count(),0);
    assert.equal(await h("chart").locator("g,rect").count(),0);
  };
  const costShot=async name=>{
    await h("trend").evaluate(async node=>{
      await document.fonts.ready;
      node.scrollIntoView({block:"center",behavior:"instant"});
      await new Promise(resolve=>requestAnimationFrame(resolve));
    });
    for(const id of ["trend","title","metric","chart","peak"]) {
      assert.ok(await h(id).evaluate(node=>{
        const r=node.getBoundingClientRect();
        return r.width>0 && r.left>=-1 && r.right<=innerWidth+1 && r.top>=0 && r.bottom<=innerHeight+1 &&
          node.scrollWidth<=node.clientWidth+1;
      }),name+" "+id+" outside viewport");
    }
    await snap(name);
  };
  const shot=async name=>{
    await page.evaluate(async()=>{
      window.scrollTo(0,0);
      await document.fonts.ready;
      await new Promise(resolve=>requestAnimationFrame(resolve));
      await Promise.allSettled(document.getAnimations().filter(a=>a instanceof CSSTransition).map(a=>a.finished));
    });
    for(const selector of ["html","body","#tokens-page","#tokens-history","#tokens-history-chart","#tokens-history-rows",
      "#tokens-history-cache-summary","#tokens-history-cache-summary dd","#tokens-history-rows li:first-child .tu-history-cache"]) {
      const box=await page.locator(selector).evaluate(node=>{
        const {left,right}=node.getBoundingClientRect();
        return {left,right,width:node.clientWidth,content:node.scrollWidth,viewport:innerWidth};
      });
      assert.ok(box.width>0 && box.left>=-1 && box.right<=box.viewport+1 && box.content<=box.width+1,
        selector+" overflows "+JSON.stringify(box));
    }
    await snap(name);
    for(const [suffix,target] of [["cache",h("cache-summary")],["periods",h("rows").locator("li").first()]]) {
      await target.evaluate(node=>node.scrollIntoView({block:"center",behavior:"instant"}));
      assert.ok(await target.evaluate(node=>{
        const {top,bottom}=node.getBoundingClientRect();
        return top>=0 && bottom<=innerHeight+1;
      }),name+" "+suffix+" outside viewport");
      await snap(name+"-"+suffix);
    }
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
      input:38300,output:9700,total:48000,read:14270,write:2415,cost_usd:2.40625,
      cache_coverage:{known:25,reported:15,unknown:14}};
    for(const key of ["total","input","output","calls","missing","estimated","archived","failed"]) {
      await stat(key,totals[key]);
    }
    assert.equal(await h("cost").innerText(),"$2.40625");
    assert.match(await h("coverage").innerText(),/39\s*\/\s*43/);
    assert.match(await h("warning").innerText(),/未记录/);
    assert.match(await h("chart").getAttribute("aria-label"),/9,000.*2026-12-27/);
    await trend("tokens","每日用量",/9,000 Token.*2026-12-27/,11);
    await cache("14,270 / 2,415","15 / 25（60.0%）",10,14);
    const rows=h("rows").locator("li"), rowCache=i=>rows.nth(i).locator(".tu-history-cache");
    assert.match(await rowCache(0).innerText(),/420 \/ 115\s*拆分覆盖 6 \/ 8（75.0%） · 未见拆分 2 · 无法核对 3/);
    await shot("token-history");
    await page.setViewportSize({width:320,height:720});
    await cache("14,270 / 2,415","15 / 25（60.0%）",10,14);
    assert.match(await rowCache(0).innerText(),/拆分覆盖 6 \/ 8（75.0%）/);
    await shot("mobile-token-history");
    await page.setViewportSize(desktop);
    assert.equal(await rows.count(),8);
    assert.match(await rows.first().innerText(),/2027-01-01/);
    await h("next").click();
    assert.equal(await rows.count(),4);
    assert.match(await rows.last().innerText(),/2026-12-03/);
    assert.match(await rowCache(3).innerText(),/600 \/ 100\s*拆分覆盖 未知 · 无法核对 3/);
    assert.ok(await h("next").isDisabled());
    const secondPage=await rows.allInnerTexts();
    await choose("metric","cost_usd",48000);
    await trend("cost_usd","每日费用",/\$0\.625.*2027-01-01/,12);
    assert.equal(await h("page").innerText(),"2 / 2");
    assert.deepEqual(await rows.allInnerTexts(),secondPage);
    // The 31st has no known tokens, but accounts for 40% of the peak charge.
    const noUsage=h("chart").locator("g").nth(10);
    assert.match(await noUsage.locator("title").textContent(),/2026-12-31.*\$0\.25.*估算 2 次.*未记录 2 次/);
    assert.equal(Number(await noUsage.locator("rect").getAttribute("height")),40);
    const dailyCost=await save();
    assert.equal(dailyCost.metric,"cost_usd");
    assert.equal(dailyCost.series.at(-2).cost_usd,.25);
    await costShot("token-history-cost");
    await page.setViewportSize({width:320,height:720});
    await trend("cost_usd","每日费用",/\$0\.625.*2027-01-01/,12);
    await costShot("mobile-token-history-cost");
    await page.setViewportSize(desktop);
    for(const [metric,title,peak] of [
      ["input","每日输入",/7,200 Token · 2026-12-27/],
      ["output","每日输出",/1,800 Token · 2026-12-27/],
      ["read","每日缓存读取",/2,700 Token · 2026-12-27/],
      ["write","每日缓存写入",/450 Token · 2026-12-27/]
    ]) {
      await component(dailyCost,metric,title,peak,11);
      assert.equal(await h("page").innerText(),"2 / 2");
      assert.deepEqual(await rows.allInnerTexts(),secondPage);
    }
    assert.deepEqual(await save(),{...dailyCost,metric:"write"});
    await costShot("token-history-write");
    await page.setViewportSize({width:320,height:720});
    await trend("write","每日缓存写入",/450 Token · 2026-12-27/,11);
    await costShot("mobile-token-history-write");
    const plot=h("chart");
    const point=async (position,expected)=>{
      assert.equal(await plot.getAttribute("aria-valuenow"),String(position));
      assert.match(await h("peak").innerText(),expected);
      assert.equal(await plot.getAttribute("aria-valuetext"),await h("peak").textContent());
    };
    assert.equal(await plot.getAttribute("role"),"slider");
    assert.equal(await plot.getAttribute("aria-valuemax"),"30");
    await point(25,/450 Token · 2026-12-27/);
    const bounds=await plot.boundingBox();
    await plot.click({position:{x:bounds.width*27.5/30,y:16}});
    await point(28,/2026-12-30.*缓存写入 50 Token/);
    await h("later").click();
    await point(29,/2026-12-31.*用量未记录/);
    await plot.press("End");
    await point(30,/2027-01-01.*缓存写入 115 Token/);
    assert.ok(await h("later").isDisabled());
    assert.match(await h("point-detail").getAttribute("aria-label"),/2027-01-01/);
    await plot.press("Home");
    await point(1,/2026-12-03.*缓存写入 100 Token.*覆盖 未知/);
    assert.ok(await h("earlier").isDisabled());
    await plot.press("ArrowRight");
    await point(2,/2026-12-04.*暂无调用/);
    assert.equal(await h("peak-action").innerText(),"");
    await plot.press("PageUp");
    await point(12,/2026-12-14/);
    await plot.press("PageDown");
    await plot.press("ArrowLeft");
    await point(1,/2026-12-03/);
    await h("to-peak").click();
    await point(25,/450 Token · 2026-12-27/);
    assert.ok(await h("to-peak").isDisabled());
    assert.equal(await h("page").innerText(),"2 / 2");
    await choose("metric","tokens",48000);
    await trend("tokens","每日用量",/9,000 Token.*2026-12-27/,11);
    assert.equal(await h("page").innerText(),"2 / 2");
    await page.setViewportSize(desktop);
    assert.deepEqual(await rows.allInnerTexts(),secondPage);
    await h("prev").click();
    const daily=await save();
    assert.equal(daily.metric,"tokens");
    assert.deepEqual(dailyCost,{...daily,metric:"cost_usd"});
    assert.deepEqual(daily.total,totals);
    assert.equal(daily.from,"2026-12-03");
    assert.equal(daily.unit,"day");
    assert.equal(daily.period,"30");
    assert.equal(daily.series.length,30);
    assert.equal(daily.series[1].calls,0);
    assert.deepEqual(daily.series[0].cache_coverage,{known:0,reported:0,unknown:3});
    assert.deepEqual(daily.series[1].cache_coverage,{known:0,reported:0,unknown:0});
    assert.equal(daily.series.at(-2).missing,2);
    assert.equal(daily.series.at(-1).total,2000);
    assert.deepEqual(daily.series.at(-1).cache_coverage,{known:8,reported:6,unknown:3});

    await choose("period","month",2000);
    assert.match(await h("range").innerText(),/2027-01-01.*UTC/);
    await choose("period","90",56000);
    assert.match(await h("range").innerText(),/2026-10-04/);
    await choose("period","366",72000);
    await choose("unit","month",72000);
    await choose("metric","cost_usd",72000);
    await trend("cost_usd","每月费用",/\$1\.90625.*2026-12-01.*2026-12-31/,4);
    const yearly=await save();
    assert.equal(yearly.metric,"cost_usd");
    assert.deepEqual(yearly.series.map(b=>b.cost_usd),[.125,0,0,0,0,0,0,0,0,.25,0,1.90625,.625]);
    assert.equal(yearly.from,data.from);
    assert.equal(yearly.unit,"month");
    assert.equal(yearly.clipped,false);
    assert.equal(yearly.series.length,13);
    assert.deepEqual(yearly.series.map(b=>b.total),[9000,0,0,0,0,0,0,0,0,12000,0,49000,2000]);
    assert.equal(yearly.series.at(-1).from,day);
    assert.deepEqual(yearly.total.cache_coverage,{known:25,reported:15,unknown:18});
    assert.deepEqual(yearly.series.at(-2).cache_coverage,{known:17,reported:9,unknown:12});
    assert.deepEqual(yearly.series.at(-1).cache_coverage,daily.series.at(-1).cache_coverage);
    await component(yearly,"input","每月输入",/38,800 Token · 2026-12-01.*2026-12-31/,4);
    await component(yearly,"output","每月输出",/10,200 Token · 2026-12-01.*2026-12-31/,4);
    await component(yearly,"write","每月缓存写入",/2,300 Token · 2026-12-01.*2026-12-31/,2);
    await component(yearly,"read","每月缓存读取",/13,850 Token · 2026-12-01.*2026-12-31/,2);
    assert.deepEqual(await save(),{...yearly,metric:"read"});

    await h("reset").click();
    assert.equal(await h("metric").inputValue(),"tokens");
    await choose("repo",shop,2600);
    await choose("kind","task",null);
    await stat("missing",2);
    await cache("—","未知",0,0);
    assert.equal(await h("cost").innerText(),"$0.25");
    assert.ok(await h("empty").isHidden());
    assert.equal((await save()).total.calls,2);
    await trend("cost_usd","每日费用",/\$0\.25.*2026-12-31.*未记录 2 次/,1);
    assert.ok(await h("metric").locator('option[value="tokens"]').isDisabled());
    assert.equal((await save()).metric,"cost_usd");
    await choose("period","month",null);
    await h("empty").waitFor();
    assert.ok(await h("trend").isHidden());
    assert.ok(await el("export").isDisabled());
    assert.equal(await rows.count(),0);
    await choose("kind","planning",1600);
    await choose("period","30",2600);
    assert.equal(await h("metric").inputValue(),"tokens");
    await choose("metric","cost_usd",2600);
    await trend("cost_usd","每日费用",/\$0\.50.*2027-01-01/,2);
    const filtered=await save();
    assert.equal(filtered.metric,"cost_usd");
    assert.equal(filtered.repo,shop);
    assert.equal(filtered.kind,"planning");
    assert.equal(filtered.total.calls,4);
    assert.equal(filtered.total.total,2600);
    assert.equal(filtered.total.estimated,1);
    assert.equal(filtered.total.archived,2);
    assert.deepEqual(filtered.total.cache_coverage,{known:3,reported:3,unknown:1});
    await cache("650 / 150","3 / 3（100%）",0,1);
    await component(filtered,"read","每日缓存读取",/350 Token · 2026-12-30/,2);
    assert.match(await h("peak-detail").getAttribute("aria-label"),/2026-12-30/);
    await component(filtered,"write","每日缓存写入",/100 Token · 2027-01-01/,2);
    assert.match(await h("peak-detail").getAttribute("aria-label"),/2027-01-01/);
    assert.deepEqual(await save(),{...filtered,metric:"write"});
    await choose("metric","cost_usd",2600);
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
    await cache("—","未知",0,3);
    const byDay=await download();
    assert.equal(byDay.repo,alias);
    assert.equal(byDay.unit,"day");
    assert.equal(byDay.total.cost_usd,.0800005);
    assert.equal(byDay.total.calls,3);
    assert.deepEqual(byDay.total.cache_coverage,{known:0,reported:0,unknown:3});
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

    // The same three unarchived calls are added individually in the report
    // and by source in history. Only the displayed dollars should round.
    const single=detail(),task=single.tasks[0],call=task.agent_calls[0];
    task.cost_usd=call.cost_usd=.0600005;
    call.usage={prompt_tokens:120001,completion_tokens:0};
    single.spent_usd=.0600005+.01+.01;
    single.planning_calls=[1,2].map(i=>({repo:task.repo,estimated:false,call:{
      ...call,time:day+"T00:0"+i+":00Z",stage:"goal",name:"规划",model:"planner",
      cost_usd:.01,usage:{prompt_tokens:20000,completion_tokens:0}
    }}));
    await load(single,{endpoint:report,action:"tab-detail"});
    await el("period").selectOption("today");
    assert.equal(await el("total").innerText(),"160,001");
    assert.equal(await el("cost").innerText(),"时段费用 $0.080001");
    const detailJSON=JSON.parse(await rawDownload());
    assert.deepEqual([detailJSON.from,detailJSON.to,detailJSON.metrics.calls],[day,day,3]);
    const sequential=call.cost_usd+single.planning_calls[0].call.cost_usd+single.planning_calls[1].call.cost_usd;
    assert.equal(sequential,.0600005+.01+.01);
    assert.equal(single.spent_usd,sequential);
    assert.equal(detailJSON.metrics.cost,.0800005);
    assert.equal(detailJSON.trend[0].cost,detailJSON.metrics.cost);
    await el("reset").click();
    const bucket=(kind,calls,input,cost_usd)=>({...data.rows[0],day,repo:task.repo,kind,calls,input,
      output:0,cost_usd,archived:0,cache_coverage:{known:calls,reported:0}});
    await load({...data,rows:[bucket("planning",2,40000,.02),bucket("task",1,120001,.0600005)]},
      {action:"tab-history"});
    await choose("period","month",160001); // January 1 is the only day in this month so far.
    await choose("metric","cost_usd",160001);
    await trend("cost_usd","每日费用",/\$0\.080001.*2027-01-01/,1);
    assert.equal(await h("cost").innerText(),"$0.080001");
    assert.match(await rows.first().innerText(),/\$0\.080001/);
    const historyJSON=await save();
    assert.deepEqual([historyJSON.from,historyJSON.to,historyJSON.total.calls,historyJSON.total.archived],[day,day,3,0]);
    assert.equal(historyJSON.total.cost_usd,.02+.0600005);
    assert.notEqual(historyJSON.total.cost_usd,sequential);
    assert.equal(historyJSON.total.cost_usd,detailJSON.metrics.cost);
    await h("reset").click();

    // Only a valid split proves that a zero is measured. An older row with
    // a positive read still cannot tell us how many calls supplied a split.
    const sample={...data.rows[0],input:20,output:5,archived:0};
    const zero={...sample,day:"2026-12-29",cache_coverage:{known:1,reported:1}};
    const absent={...sample,day:"2026-12-30",repo:shop,cache_coverage:{known:1,reported:0}};
    const hit={...zero,day:"2026-12-31",repo:shop,kind:"planning",read:10};
    const legacy={...sample,day,kind:"planning",read:12,archived:1};
    await load({...data,rows:[zero,absent,hit,legacy]});
    const cacheReads=reads.length;
    await stat("total",100);
    await cache("22 / 0","2 / 3（66.7%）",1,1);
    assert.match(await rowCache(0).innerText(),/12 \/ —\s*拆分覆盖 未知 · 无法核对 1/);
    assert.match(await rowCache(1).innerText(),/10 \/ 0\s*拆分覆盖 1 \/ 1（100%）/);
    assert.match(await rowCache(2).innerText(),/—\s*拆分覆盖 0 \/ 1（0%） · 未见拆分 1/);
    assert.match(await rowCache(3).innerText(),/0 \/ 0\s*拆分覆盖 1 \/ 1（100%）/);
    const split=await save();
    assert.deepEqual(split.total.cache_coverage,{known:3,reported:2,unknown:1});
    await component(split,"read","每日缓存读取",/12 Token · 2027-01-01/,2);
    await h("chart").press("ArrowLeft");
    await point(29,/缓存读取 10 Token/);
    await h("earlier").click();
    await point(28,/无可核对的缓存读取记录/);
    await h("earlier").click();
    await point(27,/缓存读取 0 Token/);
    await choose("metric","write",100);
    await noWrites("每日缓存写入");
    assert.ok(await h("browse").isHidden());
    assert.ok(await plot.isHidden());
    assert.deepEqual(await save(),{...split,metric:"write"});
    await choose("unit","month",100);
    await noWrites("每月缓存写入");
    assert.deepEqual((await save()).total,split.total);
    assert.match(await rowCache(1).innerText(),/拆分覆盖 2 \/ 3（66.7%） · 未见拆分 1/);
    await choose("kind","task",50);
    await cache("0 / 0","1 / 2（50.0%）",1,0);
    await choose("repo",checkout,25);
    await cache("0 / 0","1 / 1（100%）",0,0);
    await noWrites("每月缓存写入");
    assert.deepEqual((await save()).total.cache_coverage,{known:1,reported:1,unknown:0});
    await choose("repo",shop,25);
    await cache("—","0 / 1（0%）",1,0);
    await trend("tokens","每月用量",/25 Token.*2026-12/,1);
    for(const field of ["read","write"]) {
      assert.ok(await h("metric").locator('option[value="'+field+'"]').isDisabled());
    }
    const noSplit=await save();
    assert.deepEqual(noSplit.total.cache_coverage,{known:1,reported:0,unknown:0});
    assert.equal(noSplit.metric,"tokens");
    // A verified zero must restore the preferred metric, never a fake peak.
    await choose("repo",checkout,25);
    await noWrites("每月缓存写入");
    await choose("repo",shop,25);
    await choose("kind","all",50);
    await noWrites("每月缓存写入");
    await choose("metric","read",50);
    await trend("read","每月缓存读取",/10 Token.*2026-12/,1);
    assert.ok(await h("peak-detail").isVisible());
    await choose("metric","write",50);
    await noWrites("每月缓存写入");
    await h("reset").click();
    assert.equal(await h("metric").inputValue(),"tokens");
    await choose("period","month",25);
    await cache("12 / —","未知",0,1);
    await choose("metric","read",25);
    await trend("read","每日缓存读取",/12 Token · 2027-01-01/,1);
    assert.equal(reads.length,cacheReads);
    assert.deepEqual(unexpected,[]);
    await h("reset").click();
    await load({...data,rows:[{...absent,calls:2,read:10,archived:1}]});
    await cache("10 / —","0 / 1（0%）",1,1);
    assert.deepEqual((await save()).total.cache_coverage,{known:1,reported:0,unknown:1});
    await load({...data,rows:[{...legacy,read:0,write:7}]});
    await cache("— / 7","未知",0,1);
    assert.match(await rowCache(0).innerText(),/— \/ 7\s*拆分覆盖 未知 · 无法核对 1/);

    // The preferred metric survives filters with no data for that metric.
    // Zero-cost, unmetered calls are still exportable even without a chart.
    const emptyCall={...sample,day:"2026-12-30",repo:shop,input:0,output:0,missing:1,cost_usd:0};
    await load({...data,rows:[{...zero,cost_usd:0},emptyCall,{...legacy,cost_usd:.000001}]});
    const before=reads.length;
    await choose("metric","cost_usd",50);
    await trend("cost_usd","每日费用",/\$0\.000001.*2027-01-01/,1);
    await choose("kind","task",25);
    await trend("tokens","每日用量",/25 Token.*2026-12-29/,1);
    assert.ok(await h("metric").locator('option[value="cost_usd"]').isDisabled());
    assert.equal((await save()).metric,"tokens");
    await choose("repo",shop,null);
    assert.ok(await h("trend").isHidden());
    assert.equal(await h("chart").locator("svg").count(),0);
    const noMetric=await save();
    assert.equal(noMetric.metric,null);
    assert.equal(noMetric.total.calls,1);
    await choose("repo","",25);
    await choose("kind","all",50);
    await trend("cost_usd","每日费用",/\$0\.000001.*2027-01-01/,1);
    assert.equal(reads.length,before);
    assert.deepEqual(unexpected,[]);
    await h("reset").click();

    for(const malformed of [
      {...data,rows:[...data.rows,data.rows[0]]},
      {...data,rows:[{...data.rows[0],read:8001}]},
      {...data,planning:false},
      ...[null,[],{},false,{known:1},{known:1,reported:0,unknown:0},{known:0,reported:0},
        {known:"1",reported:0},{known:.5,reported:0},{known:1,reported:null},
        {known:1,reported:-1},{known:1,reported:.5},{known:1,reported:2}
      ].map(cache_coverage=>({...data,rows:[{...zero,cache_coverage}]})),
      {...data,rows:[{...zero,missing:1,calls:2,cache_coverage:{known:2,reported:1}}]},
      {...data,rows:[{...zero,input:0}]},
      {...data,rows:[{...absent,read:1}]},
      {...data,rows:[{...absent,write:1}]}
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
