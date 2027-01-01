"use strict";
const assert=require("node:assert/strict");

// The native catalog fixture has its own temporary volume. No worker is
// attached. Check a real settings change and two credential switches.
module.exports=async function providerConditions({page,url,headers,snap,repo}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  const api=async (name,body)=>{
    const res=await fetch(url+"/api/v1/"+name,{headers,redirect:"error",
      ...(body ? {method:"POST",body:JSON.stringify(body)} : {})});
    const result=await res.json();
    assert.equal(res.status,200,name+" "+(result.error||res.status));
    return result;
  };
  await api("pause",{paused:true});
  const state=await api("state");
  assert.ok(state.mode==="live" && state.paused && !state.running);
  const size=page.viewportSize(),provider="secondary";
  const role={name:"变更复核",stage:"review",enabled:true,when:"repair",sources:["ci","issue"],
    model:"reviewer-v2",provider,fallback:{model:"standby-review",provider:""}};
  const save=async specialist=>{
    const {revision}=await api("settings");
    const agents={main:{model:"writer"},repair:{model:"repair",enabled:true},
      reviewer:{model:"reviewer-v2",provider},specialists:[specialist]};
    const model_routes=[{repo,source:"manual",complexity:"simple",main:{model:"small-writer"}}];
    await api("settings",{revision,values:{agents,model_routes}});
  };
  const refresh=async()=>{
    const done=page.waitForResponse(r=>r.url()===url+"/api/providers");
    await page.click("#providers-refresh");
    const info=await (await done).json();
    await page.waitForSelector("#providers-refresh:enabled");
    await page.waitForSelector("#providers-panel");
    assert.ok(!JSON.stringify(info).includes(repo));
    return info.providers.find(p=>p.id===provider);
  };
  const layout=async name=>{
    const box=page.locator("#provider-bindings");
    await box.evaluate(el=>el.scrollIntoView({block:"center"}));
    assert.ok(await page.locator("html,#providers-dialog,#provider-detail,#provider-bindings,.pv-conditions")
      .evaluateAll(list=>list.every(el=>el.clientWidth && el.scrollWidth<=el.clientWidth+1 &&
        el.getBoundingClientRect().right<=innerWidth+1)));
    await snap(name);
  };
  try {
    await save(role);
    await page.setViewportSize({width:1360,height:880});
    await page.goto("about:blank");
    await page.goto(url+"/#/providers");
    await page.waitForSelector("#provider-filter");
    assert.match(await page.innerText("#provider-usage"),/按服务商 ID 汇总/);
    const rows=page.locator("#provider-bindings li:visible");
    const visible=filter=>page.fill("#provider-filter",filter);
    await visible("指定仓库");
    assert.equal(await rows.count(),1);
    assert.match(await rows.innerText(),/仅首轮 · 仅指定仓库 · 手动创建 · 简单任务/);
    await visible("CI 失败");
    assert.equal(await rows.count(),1);
    assert.match(await rows.innerText(),/standby-review[\s\S]*备用[\s\S]*仅返修 · CI 失败、GitHub Issue/);
    await visible("");
    await layout("provider-conditions");
    await page.click('#providers-list [data-provider="secondary"]');
    await page.click("#provider-check");
    await page.waitForFunction(()=>document.querySelector("#provider-bindings").textContent.includes("已列出"));
    await visible("变更复核");
    assert.match(await rows.innerText(),/主选[\s\S]*仅返修 · CI 失败、GitHub Issue[\s\S]*已列出/);
    await page.setViewportSize({width:320,height:740});
    await layout("mobile-provider-conditions");
    await save({...role,when:"first",sources:["manual"]});
    const updated=await refresh();
    assert.equal(updated.keys.preferred,1);
    assert.ok(updated.bindings.some(b=>b.name==="审查" && b.matched));
    assert.ok(updated.bindings.some(b=>b.name===role.name && b.matched===undefined));
    await visible("手动创建");
    assert.match(await rows.innerText(),/仅首轮 · 手动创建[\s\S]*未确认/);
    for(const preferred of [2,1]) {
      assert.deepEqual((await api("models",{provider})).models,["new-model"]);
      const current=await refresh();
      assert.equal(current.keys.preferred,preferred);
      assert.equal(current.last_check.key_number,1);
      assert.equal(current.last_check.stale,true);
      assert.ok(current.bindings.every(b=>!Object.hasOwn(b,"matched")));
      assert.equal(await page.innerText("#provider-check-status"),"需重新核对");
      assert.match(await page.innerText("#provider-check-info"),/首选密钥已变更/);
      assert.doesNotMatch(await page.innerText("#provider-bindings"),/已列出|未列出/);
    }
    await page.locator("#provider-directory").evaluate(el=>el.scrollIntoView({block:"center"}));
    await snap("mobile-provider-stale");
    const after=await api("state");
    assert.ok(after.paused && !after.running);
    assert.equal(after.spent_usd,state.spent_usd);
    assert.equal(after.today_tasks,state.today_tasks);
    console.log("Provider conditions, changed settings and returning credential on the local catalog verified");
  } finally {
    await page.setViewportSize(size);
    await page.goto("about:blank");
  }
};
