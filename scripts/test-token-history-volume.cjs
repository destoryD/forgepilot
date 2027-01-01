"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");
const path=require("node:path");
const {randomUUID}=require("node:crypto");

// Use a fresh, isolated control plane and the actual authenticated API.
// The only allowed model is liveCatalog's loopback OpenAI fixture.
module.exports=async ({page,url,headers,data,config,plans,startControl,stopControl,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.match(config.model_endpoint,/^http:\/\/127\.0\.0\.1:\d+\/primary$/);
  assert.equal(config.scan_minutes,0);
  const dir=fs.mkdtempSync(path.join(data,"token-history-")),before=plans.length;
  const brief={repo:config.repositories[0].name,title:"独立规划留存边界复测"};
  const request=async (name,body)=>{
    const response=await fetch(url+"/api/v1/"+name,{headers,redirect:"error",
      ...(body?{method:"POST",body:JSON.stringify(body)}:{})});
    return {status:response.status,result:await response.json()};
  };
  const api=async (name,body,expected=200)=>{
    const {status,result}=await request(name,body);
    assert.equal(status,expected,name+" "+(result.error||""));
    return result;
  };
  const start=()=>startControl(dir);
  let first,last,cost=0;
  try {
    await start();
    const initial=await api("state");
    assert.equal(initial.mode,"live");
    assert.equal(initial.tasks?.length||0,0);
    // The same brief, UTC day and receipt window have one stable quote.
    // Each independent test authorization below still has its own key.
    let day=initial.day,quote=await api("goals/plan/preview",brief);
    assert.equal(quote.provider,"default");
    for(let n=0;n<65;n++) {
      const full=n===64?await api("goals/plan/preview",brief):null;
      last={...brief,revision:quote.revision,idempotency_key:randomUUID(),confirm:true};
      if(!n) first=last;
      let {status,result}=await request("goals/plan",last);
      if(status===409) {
        // Only a confirmed UTC rollover can renew this unused authorization.
        assert.equal(result.error,"需求、进程、日期、配置或规划记录范围已变化，请先核对原请求和费用，再重新预览估价");
        const today=(await api("state")).day;
        assert.ok(today>day,"unexpected quote conflict on the same UTC day");
        assert.equal(plans.length,before+n);
        const next=await api("goals/plan/preview",brief);
        assert.notEqual(next.revision,quote.revision);
        assert.deepEqual(next,{...quote,revision:next.revision});
        // Midnight can fall immediately before or after the full-window check.
        if(full && full.revision!==quote.revision) assert.deepEqual(full,next);
        day=today;
        quote=next;
        last.revision=quote.revision;
        result=await api("goals/plan",last);
      } else {
        assert.equal(status,200,result.error);
        if(full) assert.equal(full.revision,quote.revision);
      }
      if(full) assert.equal(full.receipt_window,quote.receipt_window);
      assert.ok(!result.replayed && !result.estimated && result.cost_usd>0);
      cost+=result.cost_usd;
    }
    const rotated=await api("goals/plan/preview",brief);
    assert.notEqual(rotated.receipt_window,quote.receipt_window);
    assert.notEqual(rotated.revision,quote.revision);
    await api("goals/plan",first,409);
    assert.ok((await api("goals/plan",last)).replayed);
    const details=await api("state?view=report");
    assert.ok(details.planning_at_cap && details.planning_calls.length===64);
    assert.equal(details.tasks.length,0);
    const history=await api("tokens/history");
    assert.ok(history.planning && !history.partial);
    assert.equal(history.rows.reduce((sum,row)=>sum+row.archived,0),1);
    assert.equal(history.rows.reduce((sum,row)=>sum+row.calls,0),65);
    // These model receipts report input and output but no cache fields.
    // Evicting the first call must not make it uncheckable after restart.
    for(const row of history.rows) {
      assert.deepEqual(row.cache_coverage,{known:row.calls,reported:0});
    }
    assert.ok(Math.abs(history.rows.reduce((sum,r)=>sum+r.cost_usd,0)-cost)<1e-9);
    await stopControl();
    await start();
    assert.deepEqual((await api("tokens/history")).rows,history.rows);
    await page.goto(url+"/#/tokens");
    await page.waitForSelector("#tokens-content");
    await page.selectOption("#tokens-period","all");
    assert.equal(await page.innerText("#tokens-total"),(64*422).toLocaleString("zh-CN"));
    await page.click("#tokens-tab-history");
    await page.waitForSelector("#tokens-history-rows li");
    for(const [key,value] of Object.entries({calls:65,input:65*340,output:65*82,total:65*422,archived:1,missing:0,estimated:0})) {
      assert.equal(await page.innerText("#tokens-history-"+key),value.toLocaleString("zh-CN"),key);
    }
    assert.equal(await page.innerText("#tokens-history-cache-coverage"),"0 / 65（0%）");
    assert.equal(await page.innerText("#tokens-history-cache-unreported"),"65");
    assert.equal(await page.innerText("#tokens-history-cache-unknown"),"0");
    assert.equal(await page.innerText("#tokens-history-cache"),"—");
    const [file]=await Promise.all([page.waitForEvent("download"),page.click("#tokens-export")]);
    const raw=fs.readFileSync(await file.path(),"utf8");
    assert.ok(!/独立规划留存边界复测|核对归档与恢复|idempotency_key|planner-v1|fake-model|fake-github/.test(raw));
    const exported=JSON.parse(raw);
    assert.equal(exported.metric,"tokens");
    assert.equal(exported.total.total,27430);
    assert.deepEqual(exported.total.cache_coverage,{known:65,reported:0,unknown:0});
    assert.ok(Math.abs(exported.total.cost_usd-cost)<1e-9);
    await snap("token-history-volume");
    // Keep the same authorized daily totals when changing the chart, even
    // if the test receipts span more than one UTC day.
    await page.selectOption("#tokens-history-metric","cost_usd");
    const amounts=exported.series.filter(b=>b.cost_usd>0);
    const peak=amounts.reduce((p,b)=>p.cost_usd>=b.cost_usd?p:b);
    const caption=await page.innerText("#tokens-history-peak");
    assert.ok(caption.includes(peak.from) && caption.includes("$"+peak.cost_usd.toLocaleString("en-US",{
      minimumFractionDigits:2,maximumFractionDigits:6
    })));
    const heights=await page.locator("#tokens-history-chart rect").evaluateAll(nodes=>nodes.map(n=>Number(n.getAttribute("height"))));
    assert.equal(heights.length,amounts.length);
    for(const [i,height] of heights.entries()) assert.ok(Math.abs(height-amounts[i].cost_usd/peak.cost_usd*100)<1e-8);
    const [fees]=await Promise.all([page.waitForEvent("download"),page.click("#tokens-export")]);
    assert.deepEqual(JSON.parse(fs.readFileSync(await fees.path(),"utf8")),{...exported,metric:"cost_usd"});
    assert.equal(plans.length-before,65);
    console.log("Live history preserved 65 plans, 27,430 tokens, retained window and billed cost across restart");
  } finally {
    await page.goto("about:blank");
    await stopControl();
  }
};
