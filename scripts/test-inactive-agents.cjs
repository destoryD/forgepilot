"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");

// Exercise the shared editor in the wizard while its secondary provider is
// Gemini. An invalid explicit ID is still an error, even on an inactive card.
exports.wizard=async page=>{
  const main=page.locator('#setup-agents [data-role="main"] [data-key="model"]');
  const card=page.locator('#setup-agents [data-role="planner"]');
  const model=card.locator('[data-key="model"]'), provider=card.locator('[data-key="provider"]');
  const enabled=card.locator('[data-key="enabled"]');
  const original=await main.inputValue(), saved=await model.inputValue();
  assert.ok(await enabled.isChecked());
  assert.equal(await provider.inputValue(),"");
  await card.locator(".ag-fold").click();
  await main.fill("org/writer");
  await enabled.uncheck();
  await model.fill("");
  await provider.selectOption("secondary");
  assert.equal(await model.getAttribute("aria-invalid"),null);
  await enabled.check();
  assert.equal(await model.getAttribute("aria-invalid"),"true");
  // Changing deployment defaults must refresh the validation state now,
  // without another edit to the profile or a click on Next.
  const global=page.locator("#setup-model"), protocol=page.locator("#setup-model_protocol");
  const review=page.locator("#setup-review_model");
  const reviewer=page.locator('#setup-agents [data-role="reviewer"] [data-key="model"]');
  const codeBase=await global.inputValue(), reviewBase=await review.inputValue();
  const protocolBase=await protocol.inputValue(), reviewerModel=await reviewer.inputValue();
  await main.fill("");
  await global.fill("org/writer");
  assert.equal(await model.getAttribute("aria-invalid"),"true","global model must invalidate inherited Gemini ID");
  await global.fill("writer");
  assert.equal(await model.getAttribute("aria-invalid"),null);
  await reviewer.fill("");
  await review.fill("org/reviewer");
  assert.equal(await reviewer.getAttribute("aria-invalid"),"true");
  await review.fill("reviewer");
  assert.equal(await reviewer.getAttribute("aria-invalid"),null);
  await reviewer.fill(reviewerModel);
  await review.fill(reviewBase);
  await model.fill("org/explicit");
  await provider.selectOption("");
  assert.equal(await model.getAttribute("aria-invalid"),null);
  await protocol.selectOption("gemini");
  assert.equal(await model.getAttribute("aria-invalid"),"true");
  await protocol.selectOption(protocolBase);
  assert.equal(await model.getAttribute("aria-invalid"),null);
  await global.fill(codeBase);
  await provider.selectOption("secondary");
  await enabled.uncheck();
  await model.fill("org/explicit");
  assert.equal(await model.getAttribute("aria-invalid"),"true");
  await model.fill(saved);
  await provider.selectOption("");
  await enabled.check();
  await main.fill(original);
  assert.ok(await card.locator(".ag-error").isHidden());
  await card.locator(".ag-fold").click();
};

// Called immediately after the demo has reset to deployment defaults.
exports.demo=async ({page,url,saved})=>{
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  const load=()=>page.evaluate(()=>window.pilotAPI("settings"));
  const ready=()=>page.waitForSelector("#pref-editor:enabled");
  await ready();
  const before=await load();
  assert.equal(before.config.mode,"demo");
  assert.ok(!before.overrides?.length);
  const root=page.locator("#pref-agents"), card=name=>root.locator('[data-role="'+name+'"]');
  const model=name=>card(name).locator('[data-key="model"]');
  const toggle=name=>card(name).locator('[data-key="enabled"]');
  const backup=name=>card(name).locator('[data-fb="model"]');
  const optional=["planner","repair","specialist"];
  await model("main").fill("writer-a");
  await root.locator('[data-action="add"]').click();
  await card("specialist").locator('[data-key="name"]').fill("独立复核");
  await card("specialist").locator('[data-key="stage"]').selectOption("review");
  await toggle("specialist").uncheck();
  for (const name of optional) {
    if (await card(name).locator(".ag-body").isHidden()) await card(name).locator(".ag-fold").click();
    await card(name).locator(".ag-advanced summary").click();
    await backup(name).fill("writer\tb");
    assert.equal(await backup(name).getAttribute("aria-invalid"),"true");
    await backup(name).fill("writer-b");
    assert.equal(await backup(name).getAttribute("aria-invalid"),null);
  }
  await model("main").fill("writer-b");
  assert.equal(await root.locator("[aria-invalid=true]").count(),0);
  await saved();
  await ready();
  const team=(await load()).config.agents;
  for (const p of [team.planner,team.repair,team.specialists[0]]) {
    assert.equal(p.enabled,false);
    assert.ok(!p.model);
    assert.deepEqual(p.fallback,{provider:"",model:"writer-b"});
  }
  // A fresh editor loaded from the real server must allow unrelated saves.
  await page.selectOption("#pref-mobile","jobs");
  await page.fill("#pref-workers","3");
  await saved();
  await ready();
  const updated=(await load()).config;
  assert.equal(updated.workers,3);
  assert.deepEqual(updated.agents,team);
  await page.selectOption("#pref-mobile","agents");
  await root.locator(".role-library > summary").click();
  page.once("dialog",dialog=>dialog.accept());
  const download=page.waitForEvent("download");
  await root.locator('[data-rl="export"]').click();
  const buffer=fs.readFileSync(await (await download).path());
  assert.deepEqual(JSON.parse(buffer.toString("utf8")).agents,team);
  await model("main").fill("writer-c");
  page.once("dialog",dialog=>dialog.accept());
  await root.locator('[data-rl="import"]').setInputFiles({name:"inactive.json",mimeType:"application/json",buffer});
  await root.getByText("已导入全部角色",{exact:false}).waitFor();
  assert.equal(await model("main").inputValue(),"writer-b");
  assert.ok(await page.isDisabled("#pref-save"));
  for (const name of optional) {
    await toggle(name).check();
    assert.equal(await backup(name).getAttribute("aria-invalid"),"true");
    await page.click("#pref-save");
    assert.match(await page.innerText("#pref-message"),/备用模型与主模型重复/);
    await toggle(name).uncheck();
    assert.equal(await backup(name).getAttribute("aria-invalid"),null);
    await model(name).fill("writer-b");
    assert.equal(await backup(name).getAttribute("aria-invalid"),"true");
    await model(name).fill("");
    assert.equal(await backup(name).getAttribute("aria-invalid"),null);
  }
  assert.ok(await page.isDisabled("#pref-save"));
  await page.selectOption("#pref-mobile","history");
  await page.click("#pref-reset");
  const reset=page.waitForResponse(r=>r.url()===url+"/api/settings" && r.request().method()==="POST");
  await page.click("#pref-accept");
  assert.equal((await reset).status(),200);
  await ready();
  assert.deepEqual((await load()).config,before.config);
  await page.selectOption("#pref-mobile","agents");
  console.log("Inactive model inheritance, unrelated save, role export/import and reactivation verified");
};
