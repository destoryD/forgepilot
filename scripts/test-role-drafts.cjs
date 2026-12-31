"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");

// Use the clean demo editor. Every operation is local to the draft.
module.exports=async function roleDrafts({page}) {
  const root=page.locator("#pref-agents"), main=root.locator('[data-role="main"]');
  const roles=root.locator('[data-role="specialist"]');
  const first=roles.nth(0), other=roles.nth(1), copy=roles.nth(2);
  const field=(card,key)=>card.locator('[data-key="'+key+'"]');
  const parallel=card=>card.locator('[data-orch="parallel"]');
  const gate=card=>card.locator('[data-orch="depends"][value="审查"]');
  const retries=card=>field(card,"rate_limit_retries"), delay=card=>field(card,"retry_delay_seconds");
  const pause=async(card,seconds)=>{
    await retries(card).fill("1");
    await delay(card).fill(seconds);
    await retries(card).fill("");
    assert.ok(await delay(card).isDisabled());
  };
  const template=async preset=>{
    await root.locator('[data-rl="preset"]').selectOption(preset);
    await root.locator('[data-rl="apply"]').click();
  };
  const serial=async card=>{
    await parallel(card).check();
    await gate(card).check();
    await parallel(card).uncheck();
  };
  const viewport=page.viewportSize();
  const fit=async width=>{
    await page.setViewportSize({width,height:width===320?720:880});
    assert.ok(await root.evaluate(el=>el.scrollWidth<=el.clientWidth+1),"role panel overflows at "+width);
  };
  assert.equal(await roles.count(),0);
  assert.ok(await page.isDisabled("#pref-discard"));
  await main.locator(".ag-advanced summary").click();
  await pause(main,"9");
  await root.locator(".role-library > summary").click();
  await template("security");
  await first.locator('[data-orch="when"]').selectOption("first");
  await serial(first);
  await pause(first,"7");
  await field(first,"temperature").fill("0");
  await first.locator('[data-fb="model"]').fill("review-standby");
  await first.locator('[data-fb="input_per_million_usd"]').fill("0");
  await fit(1360);
  await template("test-analyze");
  await serial(other);
  await pause(other,"5");
  await fit(320);
  await first.locator('[data-rl="duplicate"]').click();
  assert.equal(await roles.count(),3);
  assert.ok(!await field(copy,"enabled").isChecked());
  assert.equal(await field(copy,"name").inputValue(),"安全合规审查 副本");
  await fit(320);
  await template("plan");
  assert.ok(await field(root.locator('[data-role="planner"]'),"enabled").isChecked());
  for(const card of [first,other,copy]) {
    assert.match(await card.locator(".orch-note").innerText(),/暂留 1 项并行依赖/);
    assert.ok(await gate(card).isHidden());
  }
  page.once("dialog",dialog=>dialog.accept());
  const download=page.waitForEvent("download");
  await root.locator('[data-rl="export"]').click();
  const {agents}=JSON.parse(fs.readFileSync(await (await download).path(),"utf8"));
  for(const role of [agents.main,...agents.specialists]) {
    for(const key of ["parallel","depends_on","retry_delay_seconds"]) assert.ok(!Object.hasOwn(role,key));
  }
  const [source,,duplicate]=agents.specialists;
  assert.equal(source.temperature,0);
  assert.equal(source.fallback.input_per_million_usd,0);
  assert.deepEqual(duplicate,{...source,name:"安全合规审查 副本",enabled:false});

  // Restoring a held dependency must revalidate its stage. Edits to the
  // copy must never change the source or another card's retained values.
  await fit(1360);
  await field(copy,"stage").selectOption("plan");
  await parallel(copy).check();
  assert.equal(await gate(copy).getAttribute("aria-invalid"),"true");
  await field(copy,"stage").selectOption("review");
  assert.equal(await gate(copy).getAttribute("aria-invalid"),null);
  await gate(copy).uncheck();
  for(const [card,seconds] of [[copy,"7"],[first,"7"],[other,"5"],[main,"9"]]) {
    await retries(card).fill("1");
    assert.equal(await delay(card).inputValue(),seconds);
    if (card===copy) await delay(card).fill("12");
  }
  for(const card of [first,other]) {
    await parallel(card).check();
    assert.ok(await gate(card).isChecked());
  }
  assert.ok(!await gate(copy).isChecked());
  assert.equal(await delay(copy).inputValue(),"12");
  assert.equal(await root.locator("[aria-invalid=true]").count(),0);
  await page.setViewportSize(viewport);
  await page.click("#pref-discard");
  await page.click("#pref-accept");
  assert.equal(await roles.count(),0);
  assert.ok(await page.isDisabled("#pref-save"));
  console.log("Role copies and templates preserve independent draft dependencies and retry delays");
};
