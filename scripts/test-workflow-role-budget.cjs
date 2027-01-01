"use strict";
const assert=require("node:assert/strict");

// The paused review volume has already spent the reviewer's $2 daily cap.
// Only the draft changes here. Use actual quotes except the explicit
// response variations for the repository label, ledger day and stale timestamp.
module.exports=async function workflowRoleBudget({page,url,repo,snap,checkDay}) {
  const endpoint=url+"/api/workflows/preview",posts=[],size=page.viewportSize();
  const record=req=>{if (req.method()==="POST") posts.push(req.url());};
  const phases=["first","repair","review_first","review_repair"];
  const warning=page.locator("#wt-role-budget");
  const preview=async(button="#wt-preview",projectedDay)=>{
    const reply=page.waitForResponse(r=>r.url()===endpoint && r.request().method()==="POST");
    await page.click(button);
    const response=await reply;
    assert.equal(response.status(),200);
    const result=await response.json();
    assert.equal(result.repo,repo);
    assert.equal(result.mode,"live");
    if (projectedDay) {
      checkDay(result.budget_at.slice(0,10));
      assert.equal(result.budget_day,projectedDay);
    } else checkDay(result.budget_day);
    await page.waitForSelector("#wt-result");
    assert.match(result.budget_at,/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?Z$/);
    assert.equal(await page.getAttribute("#wt-budget-at","datetime"),result.budget_at);
    assert.equal(await page.innerText("#wt-budget-at"),result.budget_at.slice(0,19).replace("T"," ")+" UTC");
    return result;
  };
  const shot=async(name,focus=warning)=>{
    await focus.evaluate(el=>el.scrollIntoView({block:"center"}));
    for (const css of ["html","#wt-result","#wt-role-budget",".wt-mode","#wt-snapshot","#wt-daily-budget"]) {
      assert.ok(await page.locator(css).evaluate(el=>el.scrollWidth<=el.clientWidth+1),"overflow "+css);
    }
    await snap(name);
  };
  page.on("request",record);
  try {
    await page.click("#pref-tab-workflow");
    await page.waitForSelector("#wt-preview:enabled");
    await page.selectOption("#wt-repo",repo);
    const limited=await preview();
    for (const key of phases) {
      const button="#wt-"+key.replace("_","-");
      const item=limited[key];
      assert.equal(item.role_budget_slot,"reviewer");
      assert.ok(item.reserved_usd>0 && !item.blocked && !item.blocked_reason);
      await page.click(button);
      assert.match(await page.innerText(button),/\$.*角色额度不足/);
      assert.equal(await page.innerText("#wt-cap"),"预留金额含备用模型");
      assert.ok(await warning.isVisible());
      assert.match(await warning.innerText(),/「审查」今日额度暂不足.*UTC.*在途预留.*其他派发条件/);
      if (key==="first") await shot("workflow-role-budget");
    }
    assert.match(await page.innerText("#wt-review-help"),/人工批准发布/);
    await page.setViewportSize({width:320,height:640});
    for (const key of phases) {
      const button=page.locator("#wt-"+key.replace("_","-"));
      assert.deepEqual((await button.innerText()).split("\n").slice(1),[
        await button.locator(".wt-stage-price").textContent(), "角色额度不足"
      ]);
      assert.match(await button.locator(".wt-stage-price").textContent(),/^\$[0-9.]+$/);
    }
    await shot("mobile-workflow-role-budget");
    await page.setViewportSize(size);

    const reviewer='#pref-agents [data-role="reviewer"]',cap=reviewer+' [data-key="daily_usd"]';
    await page.click("#pref-tab-agents");
    if (await page.isHidden(reviewer+" .ag-advanced summary")) await page.click(reviewer+" .ag-fold");
    if (await page.isHidden(cap)) await page.click(reviewer+" .ag-advanced summary");
    assert.equal(await page.inputValue(cap),"2");
    await page.fill(cap,"");
    await page.click("#pref-tab-workflow");
    assert.ok(await page.isHidden("#wt-result"));
    const free=await preview();
    for (const key of phases) {
      const {role_budget_slot,...quote}=limited[key];
      assert.deepEqual(free[key],quote);
    }
    assert.ok(await warning.isHidden());
    assert.doesNotMatch(await page.innerText(".wt-mode"),/额度不足/);
    await page.click("#pref-tab-agents");
    await page.fill(cap,"2");
    assert.ok(await page.isDisabled("#pref-save") && await page.isDisabled("#pref-discard"));
    await page.click("#pref-tab-workflow");
    assert.deepEqual(posts,[endpoint,endpoint]);

    // The disposable controller has spent at least $2, most of it outside
    // the repository ledger. Only the global draft cap is changed here.
    const daily=page.locator("#wt-daily-budget"), original=await page.inputValue("#pref-daily_usd");
    await page.click("#pref-tab-models");
    await page.fill("#pref-daily_usd","2");
    await page.click("#pref-tab-workflow");
    const global=await preview();
    for (const key of phases) {
      assert.deepEqual(global[key],{...limited[key],budget_gate:"budget"});
      await page.click("#wt-"+key.replace("_","-"));
      assert.match(await daily.innerText(),/全局今日额度暂不足.*在途预留/);
      assert.ok(await warning.isVisible());
    }
    const selected=async()=>assert.equal(await page.getAttribute("#wt-review-repair","aria-pressed"),"true");
    await page.click("#pref-tab-agents");
    await page.click("#pref-tab-workflow");
    await selected();
    assert.match(await page.innerText("#wt-freshness"),/返回工作流.*重新试算/);
    assert.ok(await daily.isHidden() && await warning.isHidden());
    assert.doesNotMatch(await page.innerText(".wt-mode"),/额度不足/);
    assert.equal(posts.length,3);
    await preview("#wt-recalculate");
    await selected();
    assert.ok(await daily.isVisible() && await warning.isVisible());

    // Simulate clock rollback without changing the host clock or ledger.
    // Keep a fresh server timestamp, but retain a later accounting day.
    const retainedDay=new Date(Date.parse(global.budget_day+"T00:00:00Z")+2*86400000).toISOString().slice(0,10);
    const stale={...global,budget_at:"2000-01-01T23:59:59Z"};
    const sameRepo={...global,review_repair:{...global.review_repair,budget_gate:"repo_budget"}};
    const replies=[sameRepo,{...sameRepo,budget_day:retainedDay},stale];
    const inject=route=>route.fulfill({json:replies.shift()});
    await page.route(endpoint,inject);
    try {
      await preview("#wt-recalculate");
      await selected();
      assert.match(await daily.innerText(),/仓库今日额度暂不足.*继承全局额度/);
      assert.match(await page.innerText("#wt-review-repair"),/仓库及角色受限/);
      await page.setViewportSize({width:320,height:720});
      await shot("mobile-workflow-daily-budget");
      const freshness=page.locator("#wt-freshness");
      const price=page.locator("#wt-review-repair .wt-stage-price"),before=await price.innerText();
      await preview("#wt-recalculate",retainedDay);
      await selected();
      assert.equal(await price.innerText(),before);
      assert.equal(await freshness.innerText(),"当前沿用 "+retainedDay+" 的额度，请核对服务器时间。");
      assert.ok(await page.isVisible("#wt-freshness.wt-warn"));
      assert.match(await daily.innerText(),/仓库本记账日额度暂不足/);
      assert.match(await warning.innerText(),/「审查」本记账日额度暂不足/);
      await shot("mobile-workflow-clock-rollback",freshness);
      await page.click("#wt-first");
      assert.match(await daily.innerText(),/全局本记账日额度暂不足/);
      await page.click("#wt-review-repair");
      assert.match(await daily.innerText(),/仓库本记账日额度暂不足/);
      await preview("#wt-recalculate");
      await selected();
      assert.match(await page.innerText("#wt-freshness"),/跨过 UTC 零点/);
      assert.ok(await daily.isHidden() && await warning.isHidden());
      assert.doesNotMatch(await page.innerText(".wt-mode"),/额度不足/);
      assert.equal(replies.length,0);
    } finally {
      await page.unroute(endpoint,inject);
      await page.setViewportSize(size);
    }
    const refreshed=await preview("#wt-recalculate");
    await selected();
    assert.deepEqual(refreshed.review_repair,global.review_repair);
    assert.ok(await daily.isVisible() && await warning.isVisible());
    assert.equal(await page.locator("#wt-freshness.wt-warn").count(),0);
    assert.match(await daily.innerText(),/全局今日额度暂不足/);
    assert.match(await warning.innerText(),/「审查」今日额度暂不足/);
    await page.click("#pref-tab-models");
    await page.fill("#pref-daily_usd",original);
    await page.click("#pref-tab-workflow");
    assert.ok(await page.isHidden("#wt-result") && await page.isDisabled("#pref-save"));
    assert.deepEqual(posts,Array(8).fill(endpoint));
    console.log("Workflow retained accounting day after simulated clock rollback verified");
    console.log("Workflow shared budgets, UTC snapshot expiry and same-phase refresh verified");
  } finally {
    page.off("request",record);
    await page.setViewportSize(size);
  }
};
