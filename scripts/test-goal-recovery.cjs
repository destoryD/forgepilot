"use strict";
const assert=require("node:assert/strict");

// The disposable live controller has already billed one local planning call.
// Only the board's creation quota is overlaid. The saved draft, lookup,
// remaining capacity in the lookup response and ledger all come from Go.
module.exports=async ({page,url,snap,plans,receipt,headers,liveState})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  assert.equal(plans.length,1);
  await page.waitForSelector("#goal-new:enabled");
  assert.ok(await page.isHidden("#goal-recover"));
  const desktop=page.viewportSize(), board=url+"/api/goals?view=summary", lookup=url+"/api/goals/plan/lookup";
  const posts=[];
  const record=req=>{
    if (req.method()==="POST" && req.url().startsWith(url+"/api/")) posts.push(req.url().slice(url.length));
  };
  const exhausted=async route=>{
    if (route.request().method()!=="GET") return route.fallback();
    const headers={...route.request().headers()};
    delete headers["if-none-match"];
    const response=await route.fetch({headers});
    assert.equal(response.status(),200);
    // The quota override is a different representation. Its validator
    // must never make the unmodified service return 304 for this body.
    return route.fulfill({response,headers:{...response.headers(),etag:'"zero-quota-test"'},
      json:{...await response.json(),remaining:0}});
  };
  const narrow=async (name,selectors)=>{
    await page.setViewportSize({width:320,height:740});
    await page.locator(selectors.at(-1)).scrollIntoViewIfNeeded();
    for (const id of ["html","#goals-dialog",...selectors]) {
      assert.ok(await page.locator(id).evaluate(el=>el.clientWidth>0 && el.scrollWidth<=el.clientWidth+1),
        "overflow in "+id);
    }
    await snap(name);
  };
  const readOnly=async()=>{
    for (const id of ["#goal-plan-preview","#goal-plan-confirm","#goal-plan-apply","#goal-submit","#goal-add","#goal-import"]) {
      assert.ok(await page.isHidden(id),id+" available during read-only recovery");
    }
    assert.equal(await page.locator("[data-goal-title]").count(),0);
  };
  page.on("request",record);
  await page.route(board,exhausted);
  try {
    await page.click("#goal-refresh");
    await page.waitForSelector("#goal-recover");
    assert.ok(await page.isDisabled("#goal-new"));
    await snap("goal-recover");
    await narrow("mobile-goal-recover",[".goal-controls","#goal-recover"]);
    await page.click("#goal-recover");
    await page.waitForSelector("#goal-recover-note");
    await readOnly();
    const input={repo:await page.inputValue("#goal-repo"),title:"整理历史任务",description:"识别过期任务，分阶段核对归档与恢复。"};
    // The API counts code points, while HTML maxlength counts UTF-16 units.
    // Check the exact boundary without submitting a second valid lookup.
    const title="目".repeat(119)+"📦", description="说".repeat(799)+"📦";
    await page.fill("#goal-title",title);
    await page.fill("#goal-description",description);
    for (const [id,value,limit] of [["#goal-title",title,120],["#goal-description",description,800]]) {
      assert.equal(await page.inputValue(id),value);
      await page.fill(id,value+"多");
      await page.click("#goal-plan-lookup");
      await page.waitForSelector("#goal-plan-status.problem");
      assert.ok((await page.innerText("#goal-plan-status")).includes(String(limit)));
      assert.deepEqual(posts,[]);
      await page.fill(id,value);
      assert.ok(await page.isHidden("#goal-plan-status"));
    }
    await page.fill("#goal-title",input.title);
    await page.fill("#goal-description",input.description);
    await page.check("#goal-original-enable");
    const paths=page.locator("#goal-original-paths"), find=page.locator("#goal-plan-lookup");
    await paths.waitFor();
    assert.ok(await find.isDisabled());
    const files=Array.from({length:9},(_,i)=>"internal/file"+i+".go");
    await paths.fill(files.join("\n"));
    assert.ok(await find.isDisabled());
    await paths.fill(files.slice(0,8).join("\n"));
    assert.ok(await find.isEnabled());
    await narrow("mobile-goal-recovery-paths",["#goal-form","#goal-index-original","#goal-original-paths"]);
    await paths.fill([files[0],files[0]].join("\n"));
    assert.ok(await find.isDisabled());
    await readOnly();
    await page.uncheck("#goal-original-enable");
    assert.equal(await paths.inputValue(),"");
    assert.ok(await paths.isHidden() && await find.isEnabled());
    await readOnly();
    await page.press("#goal-title","Enter");
    assert.deepEqual(posts,[]);
    const pending=page.waitForResponse(r=>r.url()===lookup && r.request().method()==="POST");
    await page.click("#goal-plan-lookup");
    const response=await pending, draft=await response.json();
    assert.equal(response.status(),200);
    assert.deepEqual(response.request().postDataJSON(),input);
    assert.equal(draft.replayed,true);
    assert.deepEqual(draft.steps,receipt.steps);
    assert.equal(draft.cost_usd,receipt.cost_usd);
    assert.ok(draft.remaining>0);
    await page.waitForSelector("#goal-plan-results");
    await readOnly();
    const rows=page.locator("#goal-plan-list li");
    assert.equal(await rows.count(),2);
    assert.match(await rows.first().innerText(),/识别过期任务/);
    assert.match(await rows.last().innerText(),/核对归档与恢复[\s\S]*等待 #1/);
    assert.equal(await page.locator("#goal-plan-list input").count(),0);
    assert.match(await page.innerText("#goal-plan-status"),/未重复调用.*planner-v1/);
    await narrow("mobile-goal-recovery-results",["#goal-form","#goal-plan-results","#goal-plan-list"]);
    await page.setViewportSize(desktop);
    await page.locator("#goal-plan-results").scrollIntoViewIfNeeded();
    await snap("goal-recovery-results");
    assert.deepEqual(posts,["/api/goals/plan/lookup"]);
    assert.equal(plans.length,1);
    const after=await (await fetch(url+"/api/v1/state",{headers})).json();
    assert.equal(after.spent_usd,liveState.spent_usd);
    assert.equal(after.tasks?.length||0,0);
  } finally {
    page.off("request",record);
    await page.unroute(board,exhausted);
    await page.setViewportSize(desktop);
  }
  const fresh=page.waitForResponse(r=>r.url()===board && r.request().method()==="GET");
  await page.click("#goal-back");
  const result=await fresh;
  assert.equal(result.request().headers()["if-none-match"],undefined);
  assert.equal(result.status(),200);
  assert.ok((await result.json()).remaining>0);
  await page.waitForSelector("#goal-new:enabled");
  assert.ok(await page.isHidden("#goal-recover"));
  console.log("Read-only draft recovery at zero task quota, unchanged charges and restored creation verified");
};
