// Uses test-ui.cjs's isolated live-mode controller and a loopback provider.
// No generation may occur while navigating or checking the directory.
"use strict";
const assert=require("node:assert/strict");

async function providerDemo(page,snap) {
  await page.click('[data-nav="providers"]');
  await page.waitForSelector("#providers-demo");
  assert.equal(await page.isVisible("#provider-check"),false);
  assert.match(page.url(),/#\/providers$/);
  await snap("providers-demo");
  await page.click("#providers-close");
  await page.waitForSelector("#providers-dialog",{state:"hidden"});
}

async function providerLive({page,url,headers,plans,requests,catalogPath,native,receipt,providerKey,standbyKey,snap}){
  const read=async()=>{
    const response=await fetch(url+"/api/v1/providers",{headers});
    assert.equal(response.status,200);
    const text=await response.text();
    for (const value of [providerKey,standbyKey,"fake-model","/secondary","/primary","识别过期任务","demo/sample"])
      assert.ok(!text.includes(value),"private information included in provider summary");
    return JSON.parse(text);
  };
  const layout=async ()=>{
    for (const id of ["providers-dialog","provider-detail","provider-bindings","provider-usage"]){
      assert.ok(await page.locator("#"+id).evaluate(el=>el.scrollWidth<=el.clientWidth+1 && el.getBoundingClientRect().right<=innerWidth+1),"provider overflow "+id);
    }
  };
  await page.setViewportSize({width:1360,height:880});
  const local=await read();
  assert.deepEqual(local.providers.map(p=>p.id),["default","secondary"]);
  const [primary,secondary]=local.providers;
  assert.equal(primary.usage.calls,native?1:2);
  assert.equal(primary.usage.planning_calls,1);
  assert.equal(primary.usage.rate_limit_retries,0);
  assert.equal(primary.usage.duration_samples,1);
  assert.equal(primary.usage.estimated,native?0:1);
  assert.ok(Math.abs(primary.usage.cost_usd-receipt.cost_usd-(native?0:.125))<1e-10);
  assert.ok(!secondary.last_check && !primary.last_check);
  await page.keyboard.press("Control+k");
  await page.fill("#nav-command","模型服务商");
  await page.keyboard.press("Enter");
  await page.waitForSelector('#providers-list [data-provider="default"]');
  assert.equal(await page.innerText("#provider-name"),"default");
  assert.match(await page.innerText("#provider-usage"),/含目标拆解 1 次/);
  assert.match(await page.innerText("#provider-usage"),/限流重试 0 次/);
  await layout();
  await snap("providers");
  await page.click('#providers-list [data-provider="secondary"]');
  assert.match(await page.innerText("#provider-bindings"),/reviewer-v2/);
  assert.match(await page.innerText("#provider-bindings"),/未确认/);
  const refresh=page.waitForResponse(r=>r.url()===url+"/api/providers");
  await page.click("#providers-refresh");
  assert.equal((await refresh).status(),200);
  await page.waitForSelector('#provider-check:enabled');
  assert.equal(await page.innerText("#provider-name"),"secondary");
  assert.equal(requests.length,2);
  const checked=page.waitForResponse(r=>r.url()===url+"/api/providers/check");
  await page.click("#provider-check");
  const result=await checked;
  assert.equal(result.status(),200);
  assert.deepEqual(result.request().postDataJSON(),{provider:"secondary"});
  const row=await result.json();
  assert.equal(row.last_check.key_number,2);
  assert.equal(row.keys.preferred,2);
  assert.equal(row.last_check.model_count,2);
  assert.equal(row.last_check.status,"ok");
  assert.equal(row.keys.switches,1);
  assert.equal(row.keys.rejected,1);
  assert.ok(row.bindings.some(b=>b.stage==="review" && b.matched));
  await page.waitForFunction(()=>document.querySelector("#provider-bindings").textContent.includes("已列出"));
  assert.match(await page.innerText("#provider-check-info"),/密钥 #2/);
  assert.ok(await page.isDisabled("#provider-check"));
  const limited=await fetch(url+"/api/v1/providers/check",{method:"POST",headers,body:JSON.stringify({provider:"secondary"})});
  assert.equal(limited.status,429);
  assert.ok(Number(limited.headers.get("Retry-After"))>0);
  const view=await read();
  assert.deepEqual(view.providers[1],row);
  await layout();
  await snap("provider-check");
  await page.setViewportSize({width:375,height:812});
  await page.selectOption("#providers-select","default");
  await layout();
  await snap("mobile-providers");
  await page.selectOption("#providers-select","secondary");
  await layout();
  await snap("mobile-provider-check");
  await page.setViewportSize({width:1360,height:880});
  await page.click("#providers-routes");
  await page.waitForSelector("#route-test-source");
  await page.click("#pref-close");
  assert.deepEqual(requests,Array(native?3:4).fill(catalogPath));
  assert.equal(plans.length,1);
  console.log("Provider summaries, retained planning charges, key rotation, catalog checks and cooldown verified");
}
module.exports={providerDemo,providerLive};
