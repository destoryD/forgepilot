"use strict";
const assert=require("node:assert/strict");

// Runs inside test-token-usage's report fixture. Both providers have a model
// named atlas-2. Changing the provider must never silently substitute it.
module.exports=async function tokenFilter(page) {
  const el=id=>page.locator("#tokens-"+id);
  const provider=el("provider"),model=el("model");
  const groups=el("groups").locator("button[data-token-group]");
  const options=async (...names)=>{
    const labels=await model.locator('option:not([value=""]):not([value="!"])').allTextContents();
    assert.deepEqual(labels.sort(),names.sort());
  };
  const total=async n=>{
    assert.ok(await el("error").isHidden());
    assert.equal(await el("total").innerText(),n.toLocaleString("en-US"));
    assert.ok(await el("export").isEnabled());
  };
  const blocked=async ()=>{
    assert.equal(await model.inputValue(),"!");
    assert.match(await el("error").innerText(),/模型.*服务商.*重新选择/);
    assert.ok(await el("export").isDisabled());
    assert.ok(await el("results").isHidden());
    assert.equal(await groups.count(),0);
    assert.equal(await el("calls").locator("li").count(),0);
    assert.equal(await el("chart").locator("button").count(),0);
  };
  const a="aurora / atlas-2",plan="aurora / compass-1",b="harbor / atlas-2";
  if(await provider.isHidden()) await el("advanced").click();
  await options(a,plan,b);
  await provider.selectOption({label:"aurora"});
  await options(a,plan);
  await total(38400);
  await groups.filter({hasText:plan}).click();
  assert.equal(await el("name").innerText(),plan);
  assert.equal(await el("calls").locator("li").count(),1);
  await model.selectOption({label:a});
  await total(33800);
  const selected=await model.inputValue();
  await el("chart").locator("button").nth(2).click();
  await total(11900);
  assert.equal(await model.inputValue(),selected);
  assert.equal(await el("name").innerText(),a);
  await el("return").click();
  await total(33800);

  await provider.selectOption({label:"harbor"});
  await options(b);
  await blocked();
  await provider.selectOption({label:"aurora"});
  await blocked();
  await provider.selectOption({label:"harbor"});
  await model.selectOption({label:b});
  await total(21200);
  assert.equal(await el("calls").locator("li").count(),5);
  const harbor=await model.inputValue();
  await provider.selectOption("");
  await options(a,plan,b);
  assert.equal(await model.inputValue(),harbor);
  await total(21200);
  await provider.selectOption({label:"aurora"});
  await blocked();
  await el("reset").click();
  assert.equal(await model.inputValue(),"");
  assert.equal(await provider.inputValue(),"");
  assert.equal(await model.locator('option[value="!"]').count(),0);
  await options(a,plan,b);
  await total(59600);
};
