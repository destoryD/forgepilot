"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");

// Use the disposable demo. Only the draft is edited, including failed saves.
module.exports=async function roleBudgetInput({page,snap}) {
  const size=page.viewportSize(),root=page.locator("#pref-agents");
  const main=root.locator('[data-role="main"]'),extra=root.locator('[data-role="specialist"]');
  const field=(card,key)=>card.locator('[data-key="'+key+'"]');
  const daily=field(main,"daily_usd"),attempt=field(main,"attempt_usd");
  const notice=root.locator('[data-rl="notice"]'),download=root.locator('[data-rl="export"]');
  const exported=async()=>{
    page.once("dialog",dialog=>dialog.accept());
    const [file]=await Promise.all([page.waitForEvent("download"),download.click()]);
    return JSON.parse(fs.readFileSync(await file.path(),"utf8"));
  };
  const upload=async text=>{
    // Consecutive failures may share identical text. Wait for this file.
    const old=await notice.evaluateHandle(el=>el.firstChild);
    await root.locator('[data-rl="import"]').setInputFiles({
      name:"limits.json",mimeType:"application/json",buffer:Buffer.from(text)
    });
    await page.waitForFunction(node=>!node.isConnected,old);
    await old.dispose();
  };
  const writes=[];
  const record=req=>{
    if(req.method()==="POST" && new URL(req.url()).pathname.startsWith("/api/settings")) writes.push(req.url());
  };
  page.on("request",record);
  try {
    assert.ok(await page.isDisabled("#pref-discard"));
    assert.equal(await extra.count(),0);
    await page.setViewportSize({width:1360,height:880});
    if(await daily.isHidden()) await main.locator(".ag-advanced summary").click();
    if(await download.isHidden()) await root.locator(".role-library > summary").click();
    await daily.fill("");
    await daily.pressSequentially("1e-999");
    await daily.blur();
    assert.equal(await daily.getAttribute("aria-invalid"),"true");
    assert.match(await main.locator(".ag-error").innerText(),/每日预算过小/);
    await page.click("#pref-save");
    assert.ok(await daily.evaluate(el=>el===document.activeElement));
    await download.click();
    assert.match(await notice.innerText(),/每日预算过小/);
    await daily.fill("0e+999");
    assert.equal(await daily.getAttribute("aria-invalid"),null);
    for (const raw of ["0."+"0".repeat(330)+"1","-1E-400","1e-324"]) {
      await attempt.fill(raw);
      assert.equal(await attempt.getAttribute("aria-invalid"),"true");
      assert.match(await main.locator(".ag-error").innerText(),/单次预算过小/);
    }
    for (const width of [1360,320]) {
      await page.setViewportSize({width,height:width===320?720:880});
      const error=main.locator(".ag-error");
      await error.evaluate(el=>el.scrollIntoView({block:"center",behavior:"instant"}));
      assert.ok(await error.evaluate(el=>{
        const box=el.getBoundingClientRect();
        return el.clientWidth>=el.scrollWidth-1 && box.top>=0 && box.bottom<=innerHeight &&
          el.contains(document.elementFromPoint(box.left+box.width/2,box.top+box.height/2));
      }),"budget error clipped or obscured");
      await snap((width===320?"mobile-":"")+"role-budget-input");
    }
    await page.setViewportSize({width:1360,height:880});
    await attempt.fill("0.00e-400");
    await root.locator('[data-action="add"]').click();
    await field(extra,"name").fill("预算复核");
    await extra.locator(".ag-advanced summary").click();
    await field(extra,"prompt").fill('示例 {"daily_usd":1e-999} 只是一段文字');
    const cap=field(extra,"attempt_usd");
    await cap.fill("1e-324");
    await extra.locator('[data-rl="duplicate"]').click();
    assert.match(await notice.innerText(),/单次预算过小/);
    assert.equal(await extra.count(),1);
    await cap.fill("5e-324");
    assert.equal(await root.locator("[aria-invalid=true]").count(),0);
    const file=await exported(),text=JSON.stringify(file);
    assert.equal(file.agents.main.daily_usd,0);
    assert.equal(file.agents.main.attempt_usd,0);
    assert.equal(file.agents.specialists[0].attempt_usd,Number.MIN_VALUE);
    assert.ok(!Object.hasOwn(file.agents.specialists[0],"daily_usd"));

    await daily.fill("3");
    for(const [before,key] of [['"daily_usd":0','"daily\\u005fusd"'],['"attempt_usd":5e-324','"attempt_usd"']]) {
      for(const literal of ["1e-324","-2E-400","null",'""','"0"',"false"]) {
        const bad=text.replace(before,key+":"+literal);
        assert.notEqual(bad,text);
        await upload(bad);
        assert.match(await notice.innerText(),/角色预算(过小|须为数字)/);
        assert.equal(await daily.inputValue(),"3");
      }
    }
    page.once("dialog",dialog=>dialog.accept());
    await upload(text.replace('"daily_usd":0','"daily_usd":-0.0e-999'));
    assert.match(await notice.innerText(),/已导入全部角色/);
    assert.equal(await daily.inputValue(),"0");
    assert.deepEqual(await exported(),file);
    assert.deepEqual(writes,[]);
    await page.click("#pref-discard");
    await page.click("#pref-accept");
    assert.ok(await page.isDisabled("#pref-save"));
    assert.equal(await extra.count(),0);
    console.log("Role budgets reject underflow and null, preserve zero, omitted limits and the smallest nonzero amount");
  } finally {
    page.off("request",record);
    await page.setViewportSize(size);
  }
};
