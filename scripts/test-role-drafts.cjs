"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");

// Use the clean demo editor. Every operation is local to the draft.
module.exports=async function roleDrafts({page,snap}) {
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
  const exportRoles=async()=>{
    page.once("dialog",dialog=>dialog.accept());
    const download=page.waitForEvent("download");
    await root.locator('[data-rl="export"]').click();
    return fs.readFileSync(await (await download).path());
  };
  const importRoles=async(buffer,count)=>{
    page.once("dialog",dialog=>dialog.accept());
    await root.locator('[data-rl="import"]').setInputFiles({name:"roles.json",mimeType:"application/json",buffer});
    await page.waitForFunction(n=>document.querySelectorAll('#pref-agents [data-role="specialist"]').length===n,count);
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
  const exported=await exportRoles();
  const {agents}=JSON.parse(exported.toString("utf8"));
  for(const role of [agents.main,...agents.specialists]) {
    for(const key of ["parallel","depends_on","retry_delay_seconds"]) assert.ok(!Object.hasOwn(role,key));
  }
  const [source,,duplicate]=agents.specialists;
  assert.equal(source.temperature,0);
  assert.equal(source.fallback.input_per_million_usd,0);
  assert.deepEqual(duplicate,{...source,name:"安全合规审查 副本",enabled:false});

  // A workflow recipe appends a role to the current draft. A suspended
  // edge may have become invalid while hidden, but it is still our edit.
  await fit(1360);
  const renamed=copy.locator('[data-orch="depends"][value="测试分析"]');
  await parallel(copy).check();
  await renamed.check();
  await parallel(copy).uncheck();
  await field(other,"name").fill("已改名的分析角色");
  await page.click("#pref-tab-workflow");
  await page.waitForSelector("#wt-template:enabled");
  const preview=async()=>{
    await page.selectOption("#wt-template","release");
    const reply=page.waitForResponse(r=>new URL(r.url()).pathname==="/api/workflows/preview" && r.request().method()==="POST");
    await page.click("#wt-preview");
    const response=await reply;
    assert.equal(response.status(),200);
    const team=response.request().postDataJSON().values.agents;
    for(const role of [team.main,...team.specialists.slice(0,3)]) {
      assert.ok(!Object.hasOwn(role,"depends_on") && !Object.hasOwn(role,"retry_delay_seconds"));
    }
    await page.waitForSelector("#wt-result");
    return response.json();
  };
  await preview();
  await page.click("#wt-apply");
  await page.click("#pref-accept");
  await page.waitForSelector("#wt-apply",{state:"hidden"});
  await preview();
  assert.ok(await page.isHidden("#wt-apply"),"reapplying a recipe would duplicate its role");
  await page.click("#pref-tab-agents");
  assert.equal(await roles.count(),4);
  const added=roles.nth(3);
  assert.equal(await field(added,"name").inputValue(),"发布前独立补丁复核");
  assert.equal(await delay(added).inputValue(),"");
  assert.equal(await added.locator('[data-orch="depends"]:checked').count(),0);

  // Only the original owns the release recipe, even after an export/import.
  await added.locator(".ag-fold").click();
  await added.locator(".ag-advanced summary").click();
  const mark="[ForgePilot/release/review] ";
  // Exercise every catalog ID through the real copy action. A future
  // recipe must not leave a second marker when its role is duplicated.
  const ids=await page.locator("#wt-template option").evaluateAll(list=>list.map(o=>o.value).filter(Boolean));
  assert.ok(ids.includes("dependencies") && ids.includes("release"));
  const otherMarks=ids.filter(id=>id!=="release")
    .map(id=>"[ForgePilot/"+id+"/plan][ForgePilot/"+id+"/review]").join("");
  const prompt=await field(added,"prompt").inputValue()+"\n保留 [ForgePilot/local/review] 和 [ForgePilot/release/plan]。";
  assert.ok(prompt.startsWith(mark));
  await field(added,"prompt").fill(otherMarks+prompt);
  await added.locator('[data-orch="advice-mode"]').selectOption("none");
  await added.locator('[data-rl="duplicate"]').click();
  assert.match(await root.locator('[data-rl="notice"]').innerText(),/副本已独立/);
  assert.equal(await field(added,"prompt").inputValue(),otherMarks+prompt);
  await field(added,"prompt").fill(prompt);
  const releaseFile=await exportRoles();
  const [original,detached]=JSON.parse(releaseFile.toString("utf8")).agents.specialists.slice(3);
  assert.equal(original.prompt,prompt);
  assert.deepEqual(original.advice_from,[]);
  assert.deepEqual(detached,{...original,name:original.name+" 副本",enabled:false,prompt:prompt.slice(mark.length)});
  await page.click("#pref-tab-workflow");
  const together=await preview();
  assert.deepEqual(together.changes,[]);
  assert.deepEqual(together.agents.specialists.slice(3),[original,detached]);
  assert.ok(await page.isHidden("#wt-apply"));
  await page.click("#pref-tab-agents");
  page.once("dialog",dialog=>dialog.accept());
  await added.locator('[data-action="remove"]').click();
  await page.click("#pref-tab-workflow");
  const replaced=await preview();
  assert.deepEqual(replaced.agents.specialists[3],detached);
  assert.equal(replaced.agents.specialists[4].name,original.name);
  assert.ok(replaced.agents.specialists[4].prompt.startsWith(mark));
  await page.click("#wt-apply");
  await page.click("#pref-accept");
  await page.click("#pref-tab-agents");
  assert.equal(await roles.count(),5);
  assert.ok(!await field(roles.nth(3),"enabled").isChecked());
  assert.ok(await field(roles.nth(4),"enabled").isChecked());

  for(const card of [main,first,other,copy]) {
    if (await card.locator(".ag-body").isHidden()) await card.locator(".ag-fold").click();
    if (await retries(card).isHidden()) await card.locator(".ag-advanced summary").click();
  }
  assert.match(await copy.locator(".orch-note").innerText(),/暂留 2 项并行依赖/);
  for (const width of [1360,320]) {
    await fit(width);
    await copy.locator(".orch-note").evaluate(el=>el.scrollIntoView({block:"center"}));
    await snap((width===320?"mobile-":"")+"workflow-held-draft");
  }
  await fit(1360);
  await parallel(copy).check();
  assert.ok(await renamed.isChecked());
  assert.equal(await renamed.getAttribute("aria-invalid"),"true");
  // Clearing a stale edge removes its option from the rebuilt list.
  await renamed.click();
  assert.equal(await renamed.count(),0);
  await parallel(copy).uncheck();

  // Restoring a held dependency must revalidate its stage. Edits to the
  // copy must never change the source or another card's retained values.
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
  // A confirmed full import replaces even same-name cards. Discard must
  // also remove draft values from the four fixed slots.
  await retries(main).fill("");
  await parallel(first).uncheck();
  await importRoles(exported,3);
  assert.equal(await delay(main).inputValue(),"");
  await first.locator(".ag-fold").click();
  await parallel(first).check();
  assert.ok(!await gate(first).isChecked());
  await importRoles(releaseFile,5);
  assert.deepEqual(await exportRoles(),releaseFile);
  await main.locator(".ag-advanced summary").click();
  await pause(main,"11");
  await page.setViewportSize(viewport);
  await page.click("#pref-discard");
  await page.click("#pref-accept");
  assert.equal(await roles.count(),0);
  assert.equal(await delay(main).inputValue(),"");
  assert.ok(await page.isDisabled("#pref-save"));
  console.log("Copies and workflow recipes preserve held values, imports and discard clear them");
};
