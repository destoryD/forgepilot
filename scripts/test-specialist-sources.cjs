"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");

// Only edit the demo draft. A preview selection is never part of the settings.
module.exports=async function specialistSources({page,snap}) {
  const viewport=page.viewportSize(),root=page.locator("#pref-agents");
  const preview=root.locator("[data-route-source]");
  const cards=root.locator('[data-role="specialist"]'),parent=cards.nth(0),child=cards.nth(1);
  const scope=card=>card.locator(".orch-sources");
  const source=(card,id)=>card.locator('[data-orch="source"][value="'+id+'"]');
  const values=locator=>locator.evaluateAll(nodes=>nodes.map(n=>n.value));
  const checked=card=>values(card.locator('[data-orch="source"]:checked'));
  const expected=["manual","goal","issue","ci","todo","fixme","missing_doc","duplicate","missing_test"];
  const routes=async(first,repair)=>{
    for (const [phase,ids] of [["first",first],["repair",repair]]) {
      const roles=root.locator('[data-route-phase="'+phase+'"] [data-route-role="specialist"]');
      assert.deepEqual(await roles.evaluateAll(nodes=>nodes.map(n=>Number(n.dataset.roleIndex))),ids,phase);
    }
  };
  const download=async()=>{
    const button=root.locator('[data-rl="export"]');
    if(await button.isHidden()) await root.locator(".role-library > summary").click();
    page.once("dialog",dialog=>dialog.accept());
    const [result]=await Promise.all([page.waitForEvent("download"),button.click()]);
    return JSON.parse(fs.readFileSync(await result.path(),"utf8"));
  };
  const notice=root.locator('[data-rl="notice"]');
  const upload=async file=>{
    // Repeated invalid files can have the same message. Wait for this read
    // to replace the previous text, even if the previous notice was an error.
    const old=await notice.evaluateHandle(el=>el.firstChild);
    await root.locator('[data-rl="import"]').setInputFiles({
      name:"sources.json",mimeType:"application/json",buffer:Buffer.from(JSON.stringify(file))
    });
    await page.waitForFunction(node=>!node.isConnected,old);
    await old.dispose();
  };
  assert.equal(await cards.count(),0);
  assert.equal(await preview.inputValue(),"manual");
  assert.deepEqual(await values(preview.locator("option")),expected);
  await page.setViewportSize({width:1360,height:880});
  await preview.selectOption("issue");
  assert.match(await root.locator(".orch-guide").innerText(),/GitHub Issue/);
  assert.ok(await page.isDisabled("#pref-discard"));
  await root.locator('[data-action="add"]').click();
  await parent.locator('[data-key="name"]').fill("改动复核");
  await routes([0],[0]);
  await scope(parent).locator("summary").click();
  assert.deepEqual(await values(parent.locator('[data-orch="source"]')),expected);
  await source(parent,"manual").check();
  await source(parent,"ci").check();
  await routes([],[]);
  await preview.selectOption("ci");
  await routes([0],[0]);
  await root.locator('[data-route-view="review"]').click();
  await routes([],[]); // Planning is skipped by a review-only run.
  await parent.locator('[data-key="stage"]').selectOption("review");
  await routes([0],[0]);

  await parent.locator('[data-rl="duplicate"]').click();
  assert.deepEqual(await checked(child),["manual","ci"]);
  assert.ok(!await child.locator('[data-key="enabled"]').isChecked());
  await child.locator('[data-key="enabled"]').check();
  await scope(child).locator("summary").click();
  await source(child,"manual").uncheck();
  await child.locator('[data-orch="when"]').selectOption("repair");
  await child.locator('[data-orch="parallel"]').check();
  const edge=child.locator('[data-orch="depends"][value="改动复核"]');
  await edge.check();
  await routes([0],[0,1]);
  await preview.selectOption("manual");
  await routes([0],[0]);
  await root.locator('[data-route-view="full"]').click();
  await preview.selectOption("ci");
  await routes([0],[0,1]);

  await source(parent,"ci").uncheck();
  assert.equal(await edge.getAttribute("aria-invalid"),"true");
  assert.match(await child.locator(".ag-error").innerText(),/任务来源/);
  await source(parent,"ci").check();
  assert.equal(await edge.getAttribute("aria-invalid"),null);
  await child.locator('[data-orch="all-sources"]').click();
  assert.deepEqual(await checked(child),[]);
  assert.equal(await edge.getAttribute("aria-invalid"),"true");
  await edge.uncheck();
  assert.ok(await edge.isDisabled());
  await source(child,"ci").check();
  await edge.check();
  assert.equal(await edge.getAttribute("aria-invalid"),null);
  assert.deepEqual(await checked(parent),["manual","ci"]);
  for(const width of [1360,320]) {
    await page.setViewportSize({width,height:width===320?720:880});
    for(const panel of [root,root.locator(".orch-filters"),scope(parent),scope(child)]) {
      assert.ok(await panel.evaluate(el=>el.clientWidth>0 && el.scrollWidth<=el.clientWidth+1),"source controls overflow at "+width);
    }
    await scope(parent).evaluate(el=>el.scrollIntoView({block:"center"}));
    await snap((width===320?"mobile-":"")+"specialist-sources");
  }

  await page.setViewportSize({width:1360,height:880});
  const exported=await download();
  const [a,b]=exported.agents.specialists;
  assert.deepEqual(a.sources,["manual","ci"]);
  assert.deepEqual(b.sources,["ci"]);
  assert.equal(b.when,"repair");
  assert.deepEqual(b.depends_on,["改动复核"]);
  for (const sources of [null,[],["ci","ci"],["CI"],["other"],[123],"ci",["issue"],undefined]) {
    const file=structuredClone(exported);
    file.agents.specialists[1].sources=sources;
    await upload(file);
    assert.match(await notice.innerText(),/任务来源/);
    assert.deepEqual(await checked(child),["ci"]);
  }
  // Preserve a valid file's exact source order, even when every known
  // source is listed explicitly. Omitting sources is a separate choice.
  a.sources=expected.slice().reverse();
  page.once("dialog",dialog=>dialog.accept());
  await upload(exported);
  assert.match(await notice.innerText(),/已导入全部角色/);
  assert.deepEqual(await download(),exported);
  await parent.locator(".ag-fold").click();
  await scope(parent).locator("summary").click();
  await parent.locator('[data-orch="all-sources"]').click();
  assert.ok(!Object.hasOwn((await download()).agents.specialists[0],"sources"));
  await preview.selectOption("manual");
  await page.setViewportSize(viewport);
  await page.click("#pref-discard");
  await page.click("#pref-accept");
  assert.equal(await cards.count(),0);
  assert.ok(await page.isDisabled("#pref-save"));
  console.log("Specialist source filters, previews, dependency coverage and role file round trips passed");
};
