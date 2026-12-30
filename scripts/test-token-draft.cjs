"use strict";
const assert=require("node:assert/strict");

// The caller enters from the environment page on the isolated demo.
module.exports=async ({page})=>{
  const unload=()=>page.evaluate(()=>!dispatchEvent(new Event("beforeunload",{cancelable:true})));
  const access=async()=>{
    await page.waitForSelector("#access-form #access-mint:enabled");
    await page.waitForSelector('#access-title[aria-level="1"]');
    assert.equal(await page.innerText("#access-close"),"返回");
    assert.equal(await page.getAttribute("#access-close","aria-label"),"返回运行环境");
  };
  await access();
  assert.ok(!await unload());
  await page.selectOption("#access-role","approver");
  assert.ok(await unload());
  await page.selectOption("#access-role","viewer");
  assert.ok(!await unload());
  await page.fill("#access-days","6");
  assert.ok(await unload());
  await page.fill("#access-days","30");
  assert.ok(!await unload());
  await page.check('#access-repos input[value="demo/checkout"]');
  assert.ok(await unload());
  await page.fill("#access-name","值班交接");
  await page.click("#access-audit-tab");
  let prompts=[];
  const answer=async dialog=>{
    prompts.push(dialog.message());
    if (prompts.length<3) await dialog.dismiss();
    else await dialog.accept();
  };
  page.on("dialog",answer);
  try {
    await page.goBack();
    await page.waitForURL("**/#/access");
    await page.click("#access-tokens-tab");
    await page.click('#nav-panel [data-nav="inbox"]');
    await access();
    assert.equal(await page.inputValue("#access-name"),"值班交接");
    assert.ok(await page.isChecked('#access-repos input[value="demo/checkout"]'));
    await page.click("#access-close");
    await page.waitForSelector("#system[open]");
    assert.equal(prompts.length,3);
    assert.ok(prompts.every(text=>text.includes("尚未创建")));
    await page.click("#access-open");
    await access();
    assert.ok(!await unload());
    assert.equal(await page.inputValue("#access-name"),"");
    assert.ok(!await page.isChecked('#access-repos input[value="demo/checkout"]'));
  } finally { page.off("dialog",answer); }
  console.log("Token draft, safe navigation, return to environment and reset verified");
};
