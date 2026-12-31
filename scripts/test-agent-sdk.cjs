"use strict";
const assert=require("node:assert/strict");

// Reuse the disposable live controller's configuration and real validator.
// Only simulate the deployed protocols and directory responses. No settings
// are persisted, and the browser never contacts a model gateway.
module.exports=async function agentSDK({page,url,snap}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  const [settings,summary]=await page.evaluate(()=>Promise.all(["settings","providers"].map(p=>window.pilotAPI(p))));
  const {config}=settings;
  const original=page.viewportSize();
  const mobile=async (target,name)=>{
    await page.setViewportSize({width:320,height:720});
    await target.evaluate(el=>el.scrollIntoView({block:"center"}));
    assert.ok(await target.evaluate(el=>el.clientWidth>0 && el.scrollWidth<=el.clientWidth+1),"overflow "+name);
    await snap(name);
    await page.setViewportSize(original);
  };
  assert.equal(config.mode,"live");
  config.model_protocol=config.model_providers[0].protocol="agent_sdk";
  delete config.agents.main.reasoning_effort;
  const [primary,secondary]=summary.providers;
  primary.protocol=secondary.protocol="agent_sdk";
  const requests=[],routes=[];
  async function stub(path,handler) {
    const endpoint=url+"/api/"+path;
    const respond=route=>route.fulfill({json:handler(route.request())});
    routes.push([endpoint,respond]);
    await page.route(endpoint,respond);
  }
  const invalid=async field=>assert.equal(await field.getAttribute("aria-invalid"),"true");
  const valid=async field=>assert.notEqual(await field.getAttribute("aria-invalid"),"true");
  const click=selector=>page.click(selector);
  const sdk="云端 Agent SDK";
  try {
    await stub("settings",request=>{
      assert.equal(request.method(),"GET");
      return settings;
    });
    await stub("providers",()=>summary);
    await stub("providers/check",request=>{
      requests.push(request.postDataJSON());
      return {...primary,last_check:{...secondary.last_check,key_number:primary.keys.preferred}};
    });
    await stub("models",request=>{
      const body=request.postDataJSON();
      requests.push(body);
      return {models:[body.provider ? "Review.1" : "Writer_v3","org/not-an-alias","x".repeat(65)]};
    });
    await page.keyboard.press("Control+k");
    await page.fill("#nav-command","模型服务商");
    await page.keyboard.press("Enter");
    await page.waitForSelector("#provider-check:enabled");
    assert.equal(await page.innerText("#provider-protocol"),sdk);
    assert.match(await page.innerText("#provider-check-hint"),/GET \/models/);
    await click("#provider-check");
    await page.locator("#provider-check-result").filter({hasText:"已更新"}).waitFor();
    assert.deepEqual(requests,[{provider:"default"}]);
    await click('#providers-list [data-provider="secondary"]');
    assert.equal(await page.innerText("#provider-protocol"),sdk);
    await click("#providers-deploy");
    await page.waitForSelector("#pref-wizard");
    assert.equal((await page.innerText("#pref-panel-deploy")).split(sdk).length-1,2);

    await click("#pref-wizard");
    const next=()=>click("#setup-next");
    await page.waitForSelector("#setup-next:enabled");
    await next();
    const protocol=page.locator("#setup-model_protocol"),provider=page.locator('.setup-provider [name="provider_protocol"]');
    const anon=page.locator('.setup-provider [name="provider_anonymous"]');
    assert.equal(await protocol.inputValue(),"agent_sdk");
    assert.equal(await provider.inputValue(),"agent_sdk");
    assert.match(await page.innerText("#setup-sdk-hint"),/OpenAI Agents.*Pydantic AI.*POST \/runs.*GET \/models.*Bearer/);
    assert.ok(await anon.isDisabled());
    await provider.selectOption("");
    await anon.check();
    await provider.selectOption("agent_sdk");
    assert.ok(await anon.isDisabled() && !await anon.isChecked());
    await page.fill("#setup-model_endpoint","http://agents.invalid/v1");
    await next();
    assert.match(await page.innerText("#setup-error"),/HTTPS/);
    await page.fill("#setup-model_endpoint","http://localhost:9090");
    await page.fill('.setup-provider [name="provider_endpoint"]',"https://agents.invalid/v1");
    await page.fill("#setup-model","org/writer");
    await next();
    await invalid(page.locator("#setup-model"));
    await page.fill("#setup-model","A".repeat(64));
    await page.fill("#setup-review_model","A".repeat(65));
    await next();
    await invalid(page.locator("#setup-review_model"));
    await valid(page.locator("#setup-model"));
    await page.fill("#setup-review_model","reviewer-1");
    await page.fill("#setup-model","writer");
    assert.ok(await page.isHidden("#setup-error"));
    await page.locator("#setup-model_protocol").scrollIntoViewIfNeeded();
    await snap("agent-sdk-wizard");
    await mobile(page.locator("#setup-sdk-hint").locator(".."),"mobile-agent-sdk-wizard");

    // Switch only the fallback to the SDK. Nonempty, incompatible fields
    // must stay editable until explicitly cleared, including numeric zero.
    await protocol.selectOption("");
    await click("#setup-agents-panel > summary");
    const main=page.locator('#setup-agents [data-role="main"]');
    const key=k=>main.locator('[data-key="'+k+'"]');
    const backup=k=>main.locator('[data-fb="'+k+'"]');
    await main.locator(".ag-advanced summary").click();
    await key("reasoning_effort").selectOption("low");
    await key("token_field").selectOption("max_tokens");
    await key("response_format").selectOption("json_object");
    await key("temperature").fill("0");
    await key("top_p").fill("0");
    await backup("model").fill("org/review");
    await backup("provider").selectOption("secondary");
    assert.match(await main.locator(".ag-protocol").innerText(),/云端 Agent SDK.*主备/);
    for (const k of ["reasoning_effort","token_field","response_format","temperature"]) await invalid(key(k));
    await invalid(backup("model"));
    await backup("model").fill("Review.1");
    await valid(backup("model"));
    for (const k of ["reasoning_effort","token_field"]) {
      await key(k).selectOption("");
      assert.ok(await key(k).isHidden());
    }
    await key("response_format").selectOption("text");
    const jsonOption=key("response_format").locator('option[value="json_object"]');
    assert.deepEqual(await jsonOption.evaluate(o=>[o.disabled,o.matches(":disabled"),o.selected]),[true,true,false]);
    await key("top_p").fill("");
    assert.ok(await key("top_p").isDisabled());
    await key("temperature").fill("1.01");
    await invalid(key("temperature"));
    await key("temperature").fill("1");
    await valid(key("temperature"));
    await protocol.selectOption("agent_sdk");
    await next();
    await page.waitForSelector("#setup-require_approval");
    const validated=page.waitForResponse(r=>r.url()===url+"/api/config/validate");
    await next();
    assert.equal((await validated).status(),200);
    await page.waitForSelector("#setup-preview");
    const preview=JSON.parse(await page.textContent("#setup-preview"));
    assert.equal(preview.model_protocol,"agent_sdk");
    assert.equal(preview.model_providers[0].protocol,"agent_sdk");
    assert.ok(!preview.model_providers[0].anonymous);
    assert.match(await page.textContent("#setup-provider-files"),/secrets\/provider-secondary/);
    assert.equal(preview.agents.main.fallback.provider,"secondary");
    assert.equal(preview.agents.main.fallback.model,"Review.1");
    page.once("dialog",dialog=>dialog.accept());
    await click("#setup-close");

    await click("#pref-tab-models");
    await page.fill("#pref-model","_writer");
    await page.fill("#pref-review_model","org/reviewer");
    for (const k of ["model","review_model"]) {
      await invalid(page.locator("#pref-"+k));
      await page.fill("#pref-"+k,config[k] || "");
      await valid(page.locator("#pref-"+k));
    }
    await click("#pref-tab-agents");
    const card=page.locator('#pref-agents [data-role="main"]');
    await card.locator('[data-action="models"]').click();
    const catalog=card.locator(".ag-catalog select");
    await catalog.selectOption("Writer_v3");
    assert.equal(await catalog.locator("option").count(),2);
    await card.locator(".ag-advanced summary").click();
    await card.locator('[data-fb="provider"]').selectOption("secondary");
    await card.locator('[data-action="backup-models"]').click();
    await card.locator('[data-ag-catalog="backup"] select').selectOption("Review.1");
    assert.equal(await card.locator('[data-key="model"]').inputValue(),"Writer_v3");
    assert.equal(await card.locator('[data-fb="model"]').inputValue(),"Review.1");
    assert.deepEqual(requests,[{provider:"default"},{provider:""},{provider:"secondary"}]);
    await snap("agent-sdk-catalog");
    await mobile(card.locator('[data-ag-catalog="backup"]'),"mobile-agent-sdk-catalog");
    await click("#pref-tab-routes");
    const rule=page.locator('.mr-rule [data-route-role="main"]');
    const target=rule.locator('[data-route="model"]');
    await target.fill("org/writer");
    await invalid(target);
    await rule.locator('[data-route="provider"]').selectOption("secondary");
    await invalid(target);
    await target.fill("writer-latest");
    await valid(target);
    await click("#pref-close");
    await click("#pref-accept");
    console.log("Agent SDK wizard, credentials, aliases, primary/fallback catalogs, sampling and routes verified");
  } finally {
    await page.setViewportSize(original);
    for (const [endpoint,handler] of routes) await page.unroute(endpoint,handler);
  }
};
