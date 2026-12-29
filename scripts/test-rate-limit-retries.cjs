"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");

// Exercise draft, import, preview, save and rollback on the disposable paused
// controller. Only the task's call history is synthetic; never invoke a model.
module.exports=async function rateLimitUI({page,url,id,snap=async()=>{}}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  assert.match(id,/^[a-f0-9]{16}$/);
  assert.ok(await page.evaluate(()=>state.paused && state.mode==="live" && window.pilotIsAdmin()));
  const original=page.viewportSize(), mobile={width:375,height:812};
  const card=role=>page.locator('#pref-agents [data-role="'+role+'"]').first();
  const main=card("main"),custom=card("specialist");
  const count='[data-key="rate_limit_retries"]',delay='[data-key="retry_delay_seconds"]';
  const layout=async el=>assert.ok(await el.evaluate(e=>e.scrollWidth<=e.clientWidth+1),"retry layout overflow");
  const save=async(button="#pref-save")=>{
    const posted=page.waitForResponse(r=>r.url()===url+"/api/settings" && r.request().method()==="POST");
    await page.click(button);
    assert.equal((await posted).status(),200);
    await page.waitForFunction(()=>!document.querySelector("#pref-editor").disabled);
    return page.evaluate(async()=> (await window.pilotAPI("/api/settings")).config.agents);
  };
  const before=await page.evaluate(async()=> (await window.pilotAPI("/api/settings")).config.agents);
  assert.equal(before.main.rate_limit_retries,undefined);
  try {
    await page.setViewportSize({width:1360,height:880});
    await page.click("#settings-open");
    await page.click("#pref-tab-agents");
    await main.locator(".ag-advanced summary").click();
    const n=main.locator(count),seconds=main.locator(delay);
    assert.ok(await seconds.isDisabled());
    for (const value of ["3","1.5","-1","1e-999"]) {
      await n.fill(value);
      assert.equal(await n.getAttribute("aria-invalid"),"true");
    }
    await n.fill("2");
    assert.match(await main.locator(".ag-retry-plan").innerText(),/2 秒.*4 秒.*180 秒/);
    for (const value of ["61","0.25"]) {
      await seconds.fill(value);
      assert.equal(await seconds.getAttribute("aria-invalid"),"true");
    }
    await seconds.fill("5");
    await n.fill("0");
    assert.ok(await seconds.isDisabled());
    await n.fill("2");
    assert.equal(await seconds.inputValue(),"5");
    await main.locator('[data-key="timeout_seconds"]').fill("5");
    assert.match(await main.locator(".ag-retry-plan").innerText(),/无法重试/);
    await main.locator('[data-key="timeout_seconds"]').fill("15");
    assert.match(await main.locator(".ag-retry-plan").innerText(),/最多能重试 1 次/);
    await main.locator('[data-key="timeout_seconds"]').fill("90");
    assert.match(await main.locator(".ag-retry-plan").innerText(),/5 秒.*10 秒.*90 秒/);
    await main.locator(".ag-retry").scrollIntoViewIfNeeded();
    await layout(main.locator(".ag-retry"));
    await snap("retry-role-desktop");
    await page.setViewportSize(mobile);
    await main.locator(".ag-retry").scrollIntoViewIfNeeded();
    await layout(main);
    await layout(main.locator(".ag-retry"));
    await snap("retry-role-mobile");
    const theme=await page.getAttribute("html","data-theme");
    await page.evaluate(async()=>{
      document.documentElement.dataset.theme="dark";
      await new Promise(requestAnimationFrame);
      await Promise.all(document.getAnimations().filter(a=>a instanceof CSSTransition).map(a=>a.finished.catch(()=>{})));
    });
    await layout(main.locator(".ag-retry"));
    await snap("retry-role-mobile-dark");
    await page.evaluate(value=>{
      if(value===null) delete document.documentElement.dataset.theme;
      else document.documentElement.dataset.theme=value;
    },theme);
    await page.setViewportSize(original);
    await custom.locator(".ag-fold").click();
    await custom.locator(".ag-advanced summary").click();
    await custom.locator(count).fill("1");
    await custom.locator(delay).fill("0");
    await page.click("#pref-agents .role-library > summary");
    const library=k=>'#pref-agents [data-rl="'+k+'"]';
    const download=page.waitForEvent("download");
    page.once("dialog",d=>d.accept());
    await page.click(library("export"));
    const roles=JSON.parse(fs.readFileSync(await (await download).path(),"utf8"));
    assert.equal(roles.agents.main.rate_limit_retries,2);
    assert.equal(roles.agents.main.retry_delay_seconds,5);
    assert.equal(roles.agents.specialists[0].rate_limit_retries,1);
    const upload=profile=>page.setInputFiles(library("import"),{name:"roles.json",mimeType:"application/json",
      buffer:Buffer.from(JSON.stringify({...roles,agents:{...roles.agents,main:profile}}))});
    await upload({...roles.agents.main,rate_limit_retries:0});
    await page.waitForSelector(library("notice")+".rl-error");
    assert.match(await page.innerText(library("notice")),/请先启用限流重试/);
    await page.setInputFiles(library("import"),{name:"roles.json",mimeType:"application/json",
      buffer:Buffer.from(JSON.stringify(roles).replace('"rate_limit_retries":2','"rate_limit_retries":2.00000000000000001'))});
    await page.locator(library("notice")).filter({hasText:"须为整数"}).waitFor();
    assert.equal(await n.inputValue(),"2");
    await n.fill("0");
    page.once("dialog",d=>d.accept());
    await upload(roles.agents.main);
    await page.waitForFunction(()=>document.querySelector('#pref-agents [data-role="main"] [data-key="rate_limit_retries"]').value==="2");
    assert.equal(await seconds.inputValue(),"5");
    await page.click("#pref-tab-workflow");
    const response=page.waitForResponse(r=>r.url()===url+"/api/workflows/preview");
    await page.click("#wt-preview");
    const graph=await (await response).json();
    const writer=graph.first.waves.find(w=>w.stage==="code").roles[0];
    assert.equal(writer.timeout_seconds,90);
    assert.equal(writer.fallback.timeout_seconds,90);
    assert.equal(writer.rate_limit_retries,2);
    assert.equal(writer.retry_delay_seconds,5);
    await page.waitForSelector("#wt-result");
    const line=page.locator("#wt-graph .wt-role").filter({hasText:"主 Agent"});
    assert.match(await line.innerText(),/90 秒.*重试 2 次.*5 秒.*10 秒/);
    assert.match(await line.innerText(),/含备用.*90 秒/);
    await page.setViewportSize(mobile);
    await line.scrollIntoViewIfNeeded();
    await layout(page.locator("#wt-graph"));
    await snap("retry-preview-mobile");
    await page.click("#wt-repair");
    assert.doesNotMatch(await page.innerText("#wt-graph"),/主 Agent/);
    await page.setViewportSize(original);
    const saved=await save();
    assert.equal(saved.main.rate_limit_retries,2);
    assert.equal(saved.main.retry_delay_seconds,5);
    assert.equal(saved.specialists[0].rate_limit_retries,1);
    await page.click("#pref-tab-agents");
    await main.locator(".ag-advanced summary").click();
    await n.fill("0");
    const disabled=await save();
    assert.equal(disabled.main.retry_delay_seconds,undefined);
    assert.equal(disabled.main.rate_limit_retries,undefined);
    for(const expected of [saved,before]) {
      await page.click("#pref-tab-history");
      await page.locator("[data-rollback]").nth(expected===saved?0:2).click();
      await page.waitForSelector("#pref-prompt[open]");
      assert.deepEqual(await save("#pref-accept"),expected);
    }
    await page.click("#pref-close");
    const endpoint=url+"/api/tasks/"+id;
    const inject=async route=>{
      const headers={...route.request().headers()};
      delete headers["if-none-match"];
      const response=await route.fetch({headers,maxRedirects:0}), json=await response.json();
      const record={name:"审查",stage:"review",provider:"default",model:"reviewer",attempt:1,
        cost_usd:0.003,duration_ms:8100,status:"ok",usage:{prompt_tokens:200,completion_tokens:50}};
      json.agent_calls=[{...record,name:"主 Agent",stage:"code"},{...record,rate_limit_retries:2}];
      await route.fulfill({response,json});
    };
    await page.route(endpoint,inject);
    try {
      await page.evaluate(id=>window.openPilotTask(id),id);
      const log=page.locator("#detail .agent-log");
      await log.waitFor();
      assert.equal(await log.getByText(/限流重试 2 次/).count(),1);
      await log.scrollIntoViewIfNeeded();
      await layout(log);
      await snap("retry-history");
      await page.click("#detail [data-close]");
    } finally { await page.unroute(endpoint,inject); }
    console.log("Role 429 retries, import, workflow preview, responsive settings, rollback and call history verified");
  } finally { await page.setViewportSize(original); }
};
