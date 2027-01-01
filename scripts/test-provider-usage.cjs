"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");
const path=require("node:path");
const {randomUUID}=require("node:crypto");

// Exercise real planner receipts. One local provider, three bound names and
// three different coverage states. No directory probes or repository writes.
module.exports=async ({page,url,headers,data,config,plans,startControl,stopControl,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.match(config.model_endpoint,/^http:\/\/127\.0\.0\.1:\d+\/primary$/);
  assert.equal(config.scan_minutes,0);
  const dir=fs.mkdtempSync(path.join(data,"provider-usage-")),before=plans.length;
  const brief={repo:config.repositories[0].name,title:"核对缓存计量覆盖"};
  const api=async (name,body)=>{
    const r=await fetch(url+"/api/v1/"+name,{headers,redirect:"error",
      ...(body?{method:"POST",body:JSON.stringify(body)}:{})});
    const result=await r.json();
    assert.equal(r.status,200,name+" "+(result.error||""));
    return result;
  };
  const zero="coverage_zero", unknown="coverage_unknown", hit="coverage_hit";
  const bind=async (planner,writer=zero)=>{
    const {revision}=await api("settings");
    await api("settings",{revision,values:{agents:{
      main:{model:writer,fallback:{model:unknown}},reviewer:{model:"reviewer-v2",provider:"secondary"},
      planner:{enabled:true,model:planner}
    }}});
  };
  const select=page.locator("#provider-usage-model"),tokens=page.locator("#provider-usage .pv-tokens dd");
  const check=async (key,coverage,share,parts)=>{
    assert.equal(await select.inputValue(),key);
    assert.equal(await page.innerText("#provider-cache-coverage"),coverage);
    assert.equal(await page.innerText("#provider-cache-share"),share);
    assert.equal(await page.innerText("#provider-usage-missing"),"0 次");
    assert.deepEqual(await tokens.allTextContents(),parts);
  };
  const summary=()=>check("all","2 / 3","16.7%",["60","15","10","0"]);
  const refresh=async()=>{
    const next=page.waitForResponse(r=>r.url()===url+"/api/providers");
    await page.click("#providers-refresh");
    const response=await next;
    await page.waitForSelector("#providers-refresh:enabled");
    return response;
  };
  const shot=async name=>{
    await page.locator("#provider-usage").evaluate(el=>el.scrollIntoView({block:"center"}));
    await page.evaluate(()=>document.fonts.ready);
    for(const key of ["providers-dialog","provider-detail","provider-usage","provider-coverage","provider-usage-model"]) {
      assert.ok(await page.locator("#"+key).evaluate(el=>{
        const box=el.getBoundingClientRect();
        return el.clientWidth>0 && el.scrollWidth<=el.clientWidth+1 && box.left>=-1 && box.right<=innerWidth+1;
      }),"provider layout "+key);
    }
    await snap(name);
  };
  const size=page.viewportSize();
  try {
    await startControl(dir);
    let cost=0;
    for(const name of [zero,unknown,hit]) {
      await bind(name);
      const quote=await api("goals/plan/preview",brief);
      assert.equal(quote.model,name);
      assert.equal(quote.provider,"default");
      const plan=await api("goals/plan",{...brief,revision:quote.revision,idempotency_key:randomUUID(),confirm:true});
      assert.ok(!plan.estimated && !plan.replayed && plan.cost_usd>0);
      cost+=plan.cost_usd;
    }
    const original=await api("providers"),p=original.providers[0];
    assert.equal(p.model_usage.length,3);
    assert.equal(p.usage.calls,3);
    assert.equal(p.usage.usage_calls,3);
    assert.equal(p.usage.cache_reported_calls,2);
    assert.equal(p.usage.planning_calls,3);
    assert.ok(Math.abs(p.usage.cost_usd-cost)<1e-12);
    const history=await api("tokens/history");
    assert.equal(history.rows.reduce((n,r)=>n+r.cache_coverage.known,0),3);
    assert.equal(history.rows.reduce((n,r)=>n+r.cache_coverage.reported,0),2);
    assert.equal(history.rows.reduce((n,r)=>n+r.read,0),10);
    await stopControl();
    await startControl(dir);
    assert.deepEqual((await api("tokens/history")).rows,history.rows);
    const restored=(await api("providers")).providers[0];
    assert.deepEqual(restored.usage,p.usage);
    assert.deepEqual(restored.model_usage,p.model_usage);

    await page.setViewportSize({width:1360,height:880});
    await page.goto(url+"/#/providers");
    await select.waitFor();
    await summary();
    await shot("provider-usage");
    await select.selectOption(":"+zero);
    await check(":"+zero,"1 / 1","0.0%",["20","5","0","0"]);
    await page.click('#providers-list [data-provider="secondary"]');
    assert.equal(await select.count(),0);
    await page.click('#providers-list [data-provider="default"]');
    await check(":"+zero,"1 / 1","0.0%",["20","5","0","0"]);
    await select.selectOption(":"+unknown);
    await check(":"+unknown,"0 / 1","—",["20","5","—","—"]);
    assert.match(await page.innerText("#provider-usage"),/没有可用的缓存拆分/);
    await select.selectOption(":"+hit);
    await check(":"+hit,"1 / 1","50.0%",["20","5","10","0"]);
    const theme=await page.getAttribute("html","data-theme");
    if(theme!=="dark") await page.click("#nav-theme");
    await page.setViewportSize({width:320,height:748});
    await shot("mobile-provider-usage");
    await select.selectOption(":"+zero);
    await bind(hit,"new-writer");
    const updated=await (await refresh()).json();
    assert.ok(!JSON.stringify(updated).includes(zero));
    assert.equal(await select.inputValue(),"!");
    assert.match(await page.innerText("#provider-coverage"),/不可用/);
    assert.equal(await tokens.count(),0);
    assert.ok(!(await page.innerText("#provider-detail")).includes(zero));
    await select.selectOption("other");
    await check("other","1 / 1","0.0%",["20","5","0","0"]);
    await select.selectOption("all");
    await summary();
    await page.setViewportSize({width:1360,height:880});
    if(theme!=="dark") await page.click("#nav-theme");

    // Simulate old controllers and invalid aggregates without disclosing
    // retired names or retaining prior totals after an invalid response.
    const endpoint=url+"/api/providers";
    const mock=async payload=>{
      await page.route(endpoint,route=>route.fulfill({json:payload}),{times:1});
      await refresh();
    };
    const legacy=structuredClone(updated);
    for(const item of legacy.providers) delete item.model_usage;
    for(const u of [legacy.unassigned,...legacy.providers.map(item=>item.usage)]) {
      delete u.cache_reported_calls;
      delete u.usage_calls;
    }
    await mock(legacy);
    assert.equal(await select.count(),0);
    assert.equal(await page.innerText("#provider-cache-coverage"),"—");
    assert.deepEqual(await tokens.allTextContents(),["60","15","10","0"]);
    for(const changes of [{model:"private-retired"},{usage:{...updated.providers[0].model_usage[0].usage,cache_reported_calls:2}}]){
      const invalid=structuredClone(updated);
      Object.assign(invalid.providers[0].model_usage[0],changes);
      await mock(invalid);
      await page.waitForSelector("#providers-status.pv-error");
      assert.equal(await tokens.count(),0);
      assert.ok(!(await page.locator("#providers-dialog").textContent()).includes("private-retired"));
    }
    await refresh();
    await summary();
    assert.equal(plans.length-before,3);
    assert.equal((await api("state")).tasks?.length||0,0);
    assert.deepEqual((await api("providers")).providers[0].usage,p.usage);
    console.log("Provider model usage, cache coverage, restart, binding removal, narrow mode and legacy replies verified");
  } finally {
    await page.goto("about:blank");
    await page.setViewportSize(size);
    await stopControl();
  }
};
