"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");

module.exports=async function adviceSources({page,url,saved,snap}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  const original=page.viewportSize(), root=page.locator("#pref-agents");
  const load=()=>page.evaluate(()=>window.pilotAPI("settings"));
  const before=await load();
  assert.equal(before.config.mode,"demo");
  assert.ok(!before.overrides?.length);
  const cards=root.locator('[data-role="specialist"]');
  const mode=card=>card.locator('[data-orch="advice-mode"]');
  const input=(card,name)=>card.locator('[data-orch="advice-source"][value="'+name+'"]');
  const add=async name=>{
    await root.locator('[data-action="add"]').click();
    const card=cards.nth(await cards.count()-1);
    await card.locator('[data-key="name"]').fill(name);
    return card;
  };
  const a=await add("需求分析"), b=await add("接口检查");
  await mode(b).selectOption("selected");
  assert.equal(await mode(b).getAttribute("aria-invalid"),"true");
  await page.click("#pref-save");
  assert.equal((await load()).revision,before.revision);
  const source=input(b,"需求分析");
  await source.check();
  assert.equal(await mode(b).getAttribute("aria-invalid"),null);
  await b.locator('[data-action="up"]').click();
  assert.equal(await input(a,"需求分析").getAttribute("aria-invalid"),"true");
  await a.locator('[data-action="down"]').click();
  assert.equal(await source.getAttribute("aria-invalid"),null);
  await b.locator('[data-orch="parallel"]').check();
  assert.equal(await source.getAttribute("aria-invalid"),"true");
  await b.locator('[data-orch="depends"][value="需求分析"]').check();
  assert.equal(await source.getAttribute("aria-invalid"),null);
  await a.locator('[data-key="name"]').fill("需求梳理");
  assert.equal(await source.getAttribute("aria-invalid"),"true");
  await a.locator('[data-key="name"]').fill("需求分析");
  assert.equal(await source.getAttribute("aria-invalid"),null);
  await mode(b).selectOption("none");
  await mode(b).selectOption("selected");
  assert.ok(await source.isChecked());
  await b.locator('[data-rl="duplicate"]').click();
  const c=cards.nth(2);
  assert.ok(await input(c,"需求分析").isChecked());
  await c.locator('[data-orch="parallel"]').uncheck();
  await c.locator('[data-key="name"]').fill("独立复核");
  await c.locator('[data-key="stage"]').selectOption("review");
  await c.locator('[data-key="enabled"]').check();
  await mode(c).selectOption("none");
  const selected=root.locator('[data-route-phase="first"] [data-role-index="1"] small');
  assert.equal(await selected.innerText(),"1 个建议来源");
  await root.locator('[data-route-view="review"]').click();
  assert.equal(await root.locator(".orch-node small").count(),0);
  await root.locator('[data-route-view="full"]').click();
  for (const width of [1360,320]) {
    await page.setViewportSize({width,height:width===320?720:880});
    const box=b.locator(".orch-advice");
    await box.evaluate(el=>el.scrollIntoView({block:"center"}));
    for (const el of [box,b,root]) {
      assert.ok(await el.evaluate(n=>n.clientWidth>0 && n.scrollWidth<=n.clientWidth+1),"advice controls overflow at "+width);
    }
    await snap((width===320?"mobile-":"")+"advice-sources");
  }
  await page.setViewportSize(original);
  await page.selectOption("#pref-mobile","workflow");
  await page.selectOption("#wt-template","");
  const quote=page.waitForResponse(r=>r.url()===url+"/api/workflows/preview" && r.request().method()==="POST");
  await page.click("#wt-preview");
  const response=await quote;
  assert.equal(response.status(),200);
  assert.deepEqual((await response.json()).first.waves.flatMap(w=>w.roles.map(r=>r.advice_from)),
    [[],["需求分析"],["需求分析","接口检查"],["需求分析","接口检查"],[]]);
  await page.waitForSelector("#wt-graph .wt-advice");
  assert.deepEqual(await page.locator("#wt-graph .wt-advice").allTextContents(),
    ["规划建议来自 需求分析","规划建议来自 需求分析、接口检查","规划建议来自 需求分析、接口检查","不接收规划建议"]);
  await page.selectOption("#pref-mobile","agents");
  await saved();
  await page.waitForSelector("#pref-editor:enabled");
  const team=(await load()).config.agents;
  assert.deepEqual(team.specialists.map(s=>s.advice_from),[undefined,["需求分析"],[]]);
  assert.equal(await mode(c).inputValue(),"none");
  const button=root.locator('[data-rl="export"]');
  if (await button.isHidden()) await root.locator(".role-library > summary").click();
  page.once("dialog",dialog=>dialog.accept());
  const download=page.waitForEvent("download");
  await button.click();
  const file=JSON.parse(fs.readFileSync(await (await download).path(),"utf8"));
  assert.deepEqual(file.agents,team);
  const upload=async content=>{
    const notice=root.locator('[data-rl="notice"]');
    const old=await notice.evaluateHandle(el=>el.firstChild);
    await root.locator('[data-rl="import"]').setInputFiles({
      name:"advice.json",mimeType:"application/json",buffer:Buffer.from(JSON.stringify(content))
    });
    await page.waitForFunction(node=>!node.isConnected,old);
    await old.dispose();
    return notice.innerText();
  };
  for (const invalid of [null,["需求分析","需求分析"],["已删除"],["审查"]]) {
    const bad=structuredClone(file);
    bad.agents.specialists[1].advice_from=invalid;
    assert.match(await upload(bad),/建议/);
    assert.equal(await mode(b).inputValue(),"selected");
  }
  if (await mode(c).isHidden()) await c.locator(".ag-fold").click();
  await mode(c).selectOption("all");
  page.once("dialog",dialog=>dialog.accept());
  assert.match(await upload(file),/已导入全部角色/);
  assert.equal(await mode(c).inputValue(),"none");
  assert.ok(await input(b,"需求分析").isChecked());
  assert.ok(await page.isDisabled("#pref-save"));
  await page.selectOption("#pref-mobile","history");
  await page.click("#pref-reset");
  const reset=page.waitForResponse(r=>r.url()===url+"/api/settings" && r.request().method()==="POST");
  await page.click("#pref-accept");
  assert.equal((await reset).status(),200);
  await page.waitForSelector("#pref-editor:enabled");
  assert.deepEqual((await load()).config,before.config);
  await page.selectOption("#pref-mobile","agents");
  console.log("Advice sources, dependencies, preview, copy, save and role file round trips passed");
};
