"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");

// Use the live control plane and its loopback planner. No report or recovery
// endpoints are replaced here. The generated brief must not reach the export.
module.exports=async ({page,url,plans,receipt,generated,afterRecovery=false})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  const writes=[];
  const record=r=>{
    if(r.url().startsWith(url+"/api/") && r.method()==="POST") writes.push(new URL(r.url()).pathname);
  };
  page.on("request",record);
  try {
    if(!afterRecovery) {
      const original=generated.request().postDataJSON();
      await page.click("#goals-open");
      await page.click("#goal-new");
      await page.fill("#goal-title",original.title);
      await page.fill("#goal-description",original.description);
      await page.click("#goal-plan summary");
      const [response]=await Promise.all([
        page.waitForResponse(r=>r.url()===url+"/api/goals/plan/replay"),
        page.click("#goal-plan-original")
      ]);
      assert.equal(response.status(),200);
      const {revision,confirm,...expected}=original;
      assert.ok(revision && confirm);
      const actual=response.request().postDataJSON();
      assert.deepEqual(Object.keys(actual).sort(),Object.keys(expected).sort());
      assert.ok(Object.keys(expected).every(k=>expected[k]===actual[k]));
      const draft=await response.json();
      assert.ok(draft.replayed && draft.cost_usd===receipt.cost_usd);
      assert.deepEqual(draft.steps,receipt.steps);
      await page.waitForSelector("#goal-plan-results");
      assert.equal(await page.locator("#goal-plan-list li").count(),2);
      page.once("dialog",d=>d.accept());
      await page.click("#goal-close");
    }
    const [response]=await Promise.all([
      page.waitForResponse(r=>r.url()===url+"/api/state?view=usage"),
      page.evaluate(()=>window.ForgeNavigation.open("tokens"))
    ]);
    assert.equal(response.status(),200);
    const report=await response.json();
    assert.equal(report.mode,"live");
    assert.equal(report.view,"usage");
    assert.equal(report.planning_calls.length,1);
    await page.waitForSelector("#tokens-content");
    await page.selectOption("#tokens-period","all");
    for(const [id,value] of [["total","422"],["input","340"],["output","82"],["average","422"]]) {
      assert.equal(await page.innerText("#tokens-"+id),value);
    }
    assert.match(await page.innerText("#tokens-calls"),/planner-v1/);
    await page.selectOption("#tokens-group","task");
    assert.equal(await page.locator("#tokens-groups button").count(),afterRecovery?2:1);
    const [download]=await Promise.all([page.waitForEvent("download"),page.click("#tokens-export")]);
    const raw=fs.readFileSync(await download.path(),"utf8");
    assert.ok(!/核对归档|梳理人工|中断恢复|idempotency_key|receipt_window|fake-github|fake-model/.test(raw));
    const {metrics}=JSON.parse(raw);
    assert.equal(metrics.total,422);
    assert.equal(metrics.estimated,afterRecovery?1:0);
    assert.equal(metrics.missing,afterRecovery?1:0);
    assert.ok(Math.abs(metrics.cost-(receipt.cost_usd+(afterRecovery ? .125 : 0)))<1e-9);
    if(afterRecovery) {
      await page.selectOption("#tokens-kind","missing");
      assert.equal(await page.innerText("#tokens-total"),"—");
      await page.click("#tokens-calls button");
      await page.waitForSelector("#detail[open] .agent-log");
      assert.match(await page.innerText("#detail .agent-log"),/预留额估算/);
      await page.keyboard.press("Escape");
      await page.waitForSelector("#detail[open]",{state:"hidden"});
      assert.equal(await page.inputValue("#tokens-kind"),"missing");
    }
    await page.click("#tokens-close");
    assert.equal(plans.length,1);
    assert.deepEqual(writes,afterRecovery?[]:["/api/goals/plan/replay"]);
    console.log("Planning receipt and Token usage verified without recharging, after recovery:",afterRecovery);
  } finally {
    page.off("request",record);
  }
};
