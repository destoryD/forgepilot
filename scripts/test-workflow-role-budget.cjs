"use strict";
const assert=require("node:assert/strict");

// The paused review volume has already spent the reviewer's $2 daily cap.
// Only the draft changes here. Both quotes come from the actual controller.
module.exports=async function workflowRoleBudget({page,url,repo,snap}) {
  const endpoint=url+"/api/workflows/preview",posts=[],size=page.viewportSize();
  const record=req=>{if (req.method()==="POST") posts.push(req.url());};
  const phases=["first","repair","review_first","review_repair"];
  const warning=page.locator("#wt-role-budget");
  const preview=async()=>{
    const reply=page.waitForResponse(r=>r.url()===endpoint && r.request().method()==="POST");
    await page.click("#wt-preview");
    const response=await reply;
    assert.equal(response.status(),200);
    const result=await response.json();
    assert.equal(result.repo,repo);
    assert.equal(result.mode,"live");
    await page.waitForSelector("#wt-result");
    return result;
  };
  const shot=async name=>{
    await warning.evaluate(el=>el.scrollIntoView({block:"center"}));
    for (const css of ["html","#wt-result","#wt-role-budget",".wt-mode"]) {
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
  } finally {
    page.off("request",record);
    await page.setViewportSize(size);
  }
};
