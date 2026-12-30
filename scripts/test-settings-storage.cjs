"use strict";
const assert=require("node:assert/strict");

// The paused review fixture already has saved overrides and a rollback target.
// Intercept all settings writes, including any unexpected retry.
module.exports=async ({page,url,get,snap=async()=>{}})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  assert.ok(await page.evaluate(()=>state.paused && window.pilotIsAdmin()));
  const base=await get("/api/settings");
  assert.equal(base.config.mode,"live");
  assert.equal(base.runtime.storage_fault,false);
  assert.ok(base.overrides.length && base.versions.length);
  const endpoint=url+"/api/settings",diagnostics=url+"/api/diagnostics";
  const settingsAPI=u=>u.href===endpoint || u.href.startsWith(endpoint+"/");
  const version="/versions/"+base.versions[0].id;
  const comparison=await get("/api/settings"+version);
  const field="#pref-daily_tasks", draft=base.config.daily_tasks===1?"2":"1";
  const events=[],next=base.revision==="a".repeat(64)?"b".repeat(64):"a".repeat(64);
  const impact={revision:base.revision,review_guard:"c".repeat(64),queued_reviews:0};
  const fault={...base,runtime:{...base.runtime,storage_fault:true,ready:false}};
  const conflict={...base,revision:next,config:{...base.config,daily_tasks:3}};
  let reject,status,recheck;
  const intercept=route=>{
    const req=route.request(),path=req.url().slice(endpoint.length);
    const action=req.method()==="GET" ? path===version?"version":"read" : path==="/impact"?"impact":"write";
    events.push(action);
    if (action===reject) return route.fulfill({status,json:{error:"模拟设置操作失败"}});
    if (action==="read") return route.fulfill(recheck);
    if (action==="version") return route.fulfill({json:comparison});
    if (action==="impact") return route.fulfill({json:impact});
    return route.fulfill({status:400,json:{error:"不应发起设置写入"}});
  };
  const check=route=>route.fulfill({json:{checks:[{name:"任务存储",status:"ok",message:"旧诊断正常"}]}});
  const ready=()=>page.waitForSelector("#pref-editor:enabled");
  const rollback=page.locator("[data-rollback]").first();
  async function fail(action,code,reply={json:fault}) {
    status=code;
    recheck=reply;
    reject=action==="version" || action==="impact" ? action : "write";
    events.length=0;
    await page.click("#pref-tab-jobs");
    await page.fill(field,draft);
    if (action==="version" || action==="rollback") {
      await page.click("#pref-tab-history");
      await rollback.click();
    } else await page.click(action==="reset"?"#pref-reset":"#pref-save");
    if (action==="rollback" || action==="reset") await page.click("#pref-prompt[open] #pref-accept");
    await ready();
    assert.equal(await page.inputValue(field),draft);
    assert.match(await page.innerText("#pref-dirty"),/未保存/);
    const expected=action==="version"?["version"]:action==="impact"?["impact"]:
      action==="rollback"?["version","impact","write"]:["impact","write"];
    if (status!==403) expected.push("read");
    assert.deepEqual(events,expected);
  }
  async function locked() {
    const prior=events.slice();
    assert.ok(await page.isHidden("#pref-prompt"));
    assert.ok(await page.isDisabled("#pref-save") && await page.isDisabled("#pref-reset"));
    assert.ok(await rollback.isDisabled());
    assert.ok(await page.isEnabled("#pref-reload") && await page.isEnabled("#pref-discard"));
    await page.locator("#pref-tab-jobs").press("Control+s");
    await page.locator("#pref-form").evaluate(form=>form.requestSubmit());
    assert.ok(await page.isHidden("#pref-prompt") && await page.isEnabled("#pref-reload"));
    assert.deepEqual(events,prior);
  }
  async function reload() {
    const count=events.length;
    recheck={json:base};
    await page.click("#pref-reload");
    await page.click("#pref-prompt[open] #pref-accept");
    await ready();
    assert.deepEqual(events.slice(count),["read"]);
    assert.equal(await page.inputValue(field),String(base.config.daily_tasks));
    assert.ok(await page.isEnabled("#pref-reset") && await rollback.isEnabled());
    assert.match(await page.textContent("#pref-readiness"),/任务存储正常/);
  }
  await page.route(settingsAPI,intercept);
  await page.route(diagnostics,check);
  try {
    await page.click("#pref-tab-checks");
    await page.click("#pref-run");
    await page.getByText("旧诊断正常",{exact:true}).waitFor();
    for (const [action,code] of [["impact",409],["write",503],["reset",409],["rollback",412],["version",409]]) {
      const changed=action==="version";
      await fail(action,code,{json:changed?{...fault,revision:next}:fault});
      const text=await page.innerText("#pref-message");
      assert.match(text,/存储异常.*草稿已保留.*核对服务端状态/);
      if (changed) assert.match(text,/版本.*变化/);
      await page.click("#pref-tab-checks");
      assert.match(await page.textContent("#pref-readiness"),/任务存储写入失败/);
      assert.equal(await page.textContent("#pref-results"),"");
      if (action==="impact") {
        await snap("settings-storage-fault");
        const desktop=page.viewportSize();
        try {
          await page.setViewportSize({width:320,height:640});
          for (const sel of ["body","#pref-message","#pref-readiness"]) {
            assert.ok(await page.locator(sel).evaluate(el=>el.scrollWidth<=el.clientWidth+1),sel+" overflow");
          }
          await page.locator("#pref-message").scrollIntoViewIfNeeded();
          await snap("mobile-settings-storage-fault");
        } finally {
          await page.setViewportSize(desktop);
        }
        await page.click("#pref-reload");
        await page.click("#pref-prompt[open] #pref-back");
        assert.equal(await page.inputValue(field),draft);
      }
      await page.click("#pref-tab-jobs");
      await page.fill(field,base.config.daily_tasks===4?"5":"4");
      assert.match(await page.innerText("#pref-message"),/存储异常/);
      await locked();
      await reload();
    }
    // A healthy newer revision must still offer the original manual merge.
    await fail("write",412,{json:conflict});
    assert.match(await page.innerText("#pref-prompt-title"),/更新冲突/);
    await page.click("#pref-accept");
    assert.equal(await page.inputValue(field),draft);
    assert.ok(await page.isEnabled("#pref-save"));
    await reload();
    for (const code of [403,409]) {
      await fail("impact",code,{status:403,json:{error:"无权限"}});
      assert.match(await page.innerText("#pref-message"),/无权/);
      await locked();
      await reload();
    }
    await page.click("#pref-tab-history");
  } finally {
    await page.unroute(diagnostics,check);
    await page.unroute(settingsAPI,intercept);
  }
  assert.equal((await get("/api/settings")).revision,base.revision);
  console.log("Settings storage lock, draft retention, access denial and healthy merge verified");
};
