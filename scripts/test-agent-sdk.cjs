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
  const fingerprint="0123456789abcdef".repeat(4);
  const writer="Writer_v3@"+fingerprint, reviewer="Review.1@"+"b".repeat(64);
  const longest="A".repeat(64)+"@"+fingerprint;
  const invalidPins=["@"+fingerprint,"a".repeat(65)+"@"+fingerprint,"a@"+fingerprint.slice(1),
    "a@"+fingerprint+"0","a@"+fingerprint.toUpperCase(),"a@@"+fingerprint,"a@"+"g".repeat(64)];
  primary.bindings.push({name:"固定编码测试",stage:"code",model:writer,route:0,fallback:false});
  let pinnedCatalog=false;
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
      if (pinnedCatalog) return {models:[body.provider ? reviewer : writer,...invalidPins]};
      return {models:[body.provider ? "Review.1" : "Writer_v3","org/not-an-alias","x".repeat(65)]};
    });
    await page.keyboard.press("Control+k");
    await page.fill("#nav-command","模型服务商");
    await page.keyboard.press("Enter");
    await page.waitForSelector("#provider-check:enabled");
    assert.equal(await page.innerText("#provider-protocol"),sdk);
    assert.match(await page.innerText("#provider-check-hint"),/GET \/models/);
    const binding=page.locator("#provider-bindings li").filter({hasText:"固定编码测试"});
    assert.equal(await binding.locator("code").textContent(),writer);
    assert.match(await binding.innerText(),/固定别名/);
    assert.match(await page.innerText("#provider-bindings"),/重新读取目录.*单价.*预算/);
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
    assert.match(await page.innerText("#setup-sdk-hint"),/server\.py --resolve writer.*粘贴完整/);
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

    // Endpoint hints must be local, per provider and advisory. Only normal
    // dashboard polling may continue while these addresses are being edited.
    const roots=[
      [protocol,page.locator("#setup-model_endpoint"),page.locator("#setup-sdk-endpoint-warning"),
        "https://agents.invalid/team-x/v1","/models/"],
      [provider,page.locator('.setup-provider [name="provider_endpoint"]'),
        page.locator(".setup-provider .setup-sdk-endpoint-warning"),"https://other.invalid/team-y/v1","/runs/"]
    ];
    const checkHint=async ([,input,hint],show)=>{
      if(!show) {
        assert.ok(await hint.isHidden());
        assert.equal(await hint.textContent(),"");
        return;
      }
      assert.ok(await hint.isVisible());
      assert.equal(await hint.getAttribute("role"),"status");
      const ids=(await input.getAttribute("aria-describedby") || "").split(/\s+/);
      assert.ok(ids.includes(await hint.getAttribute("id")));
      const text=await hint.textContent();
      for(const token of ["/models","/runs","重复","挂载前缀"]) assert.ok(text.includes(token));
      assert.doesNotMatch(await hint.evaluate(n=>n.outerHTML),/https?:|\.invalid|team-[xy]|\/v1/);
      await valid(input);
      assert.ok(await page.isEnabled("#setup-next"));
    };
    const unexpected=[];
    const noProbe=async route=>{
      const req=route.request(),target=new URL(req.url());
      if(req.method()==="GET" && target.origin===url &&
          ["/readyz","/api/events","/api/access/me","/api/state"].includes(target.pathname)) return route.fallback();
      unexpected.push(req.method()+" "+target.pathname);
      return route.abort();
    };
    await page.route("**/*",noProbe);
    try {
      for(const row of roots) {
        const [kind,input,,base]=row;
        for(const suffix of ["","/models/v1","/runs-v2","/Models","?next=/runs","#/models"]) {
          await input.fill(base+suffix);
          await checkHint(row,false);
        }
        for(const suffix of ["/runs","/runs/","/models","/models/"]) {
          await input.fill(base+suffix);
          await checkHint(row,true);
          assert.equal(await input.inputValue(),base+suffix);
        }
        await kind.selectOption("");
        await checkHint(row,false);
        await kind.selectOption("agent_sdk");
        await checkHint(row,true);
        await input.fill(base);
        await checkHint(row,false);
      }
      for(const [,input,,base,suffix] of roots) await input.fill(base+suffix);
      for(const row of roots) await checkHint(row,true);
      await roots[0][2].evaluate(el=>el.scrollIntoView({block:"center"}));
      await snap("agent-sdk-endpoint");
      await mobile(roots[1][2],"mobile-agent-sdk-endpoint");
      assert.deepEqual(unexpected,[]);
      assert.deepEqual(requests,[{provider:"default"}]);
    } finally {
      await page.unroute("**/*",noProbe);
    }

    // Switch only the fallback to the SDK. Nonempty, incompatible fields
    // must stay editable until explicitly cleared, including numeric zero.
    await protocol.selectOption("");
    await checkHint(roots[0],false);
    await checkHint(roots[1],true);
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
    for(const row of roots) await checkHint(row,true);
    await page.fill("#setup-model",longest);
    await page.fill("#setup-review_model",reviewer);
    await key("model").fill(writer);
    assert.match(await page.innerText("#setup-pin-hint"),/编码、审查使用固定别名.*更换模型或上游地址/);
    assert.equal(await main.locator('[data-ag-pin="primary"]').getAttribute("title"),writer);
    assert.equal(await page.locator("#setup-agents [data-ag-catalog]").count(),0);
    await next();
    await page.waitForSelector("#setup-require_approval");
    const validated=page.waitForResponse(r=>r.url()===url+"/api/config/validate");
    await next();
    assert.equal((await validated).status(),200);
    await page.waitForSelector("#setup-preview");
    const preview=JSON.parse(await page.textContent("#setup-preview"));
    assert.equal(preview.model_protocol,"agent_sdk");
    assert.equal(preview.model_providers[0].protocol,"agent_sdk");
    assert.equal(preview.model_endpoint,roots[0][3]+roots[0][4]);
    assert.equal(preview.model_providers[0].endpoint,roots[1][3]+roots[1][4]);
    assert.ok(!preview.model_providers[0].anonymous);
    assert.equal(preview.model,longest);
    assert.equal(preview.review_model,reviewer);
    assert.equal(preview.agents.main.model,writer);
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
      await page.fill("#pref-"+k,writer);
      await valid(page.locator("#pref-"+k));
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

    // Editing the text field must allow choosing the same catalog entry again.
    const mainModel=card.locator('[data-key="model"]'),fallback=card.locator('[data-fb="model"]');
    const backupCatalog=card.locator('[data-ag-catalog="backup"] select');
    for (const [input,select,value] of [[mainModel,catalog,"Writer_v3"],[fallback,backupCatalog,"Review.1"]]) {
      await input.fill("Other");
      assert.equal(await select.inputValue(),"");
      await select.selectOption(value);
      assert.equal(await input.inputValue(),value);
    }
    // Return to the same provider while the first read is pending. Even a
    // transport that delivers the cancelled response cannot touch the new one.
    const race=await card.evaluate(async el=>{
      const original=window.pilotAPI, pending=[];
      window.pilotAPI=(path,body,signal)=>path==="/api/models" ?
        new Promise(resolve=>pending.push({resolve,signal})) : original(path,body,signal);
      const provider=el.querySelector('[data-key="provider"]');
      const button=el.querySelector('[data-action="models"]'),select=el.querySelector(".ag-catalog select");
      try {
        button.click();
        for (const value of ["secondary",""]) {
          provider.value=value;
          provider.dispatchEvent(new Event("input",{bubbles:true}));
          if (button.disabled || !select.hidden) throw new Error("Provider change did not reset the catalog");
        }
        button.click();
        pending[0].resolve({models:["Stale"]});
        await Promise.resolve();
        const ignored=button.disabled && select.hidden && !select.options.length;
        pending[1].resolve({models:["Fresh"]});
        await Promise.resolve();
        return [pending[0].signal.aborted,ignored,button.disabled,[...select.options].map(o=>o.value)];
      } finally {
        window.pilotAPI=original;
      }
    });
    assert.deepEqual(race,[true,true,false,["","Fresh"]]);
    assert.equal(await mainModel.inputValue(),"Writer_v3");
    assert.equal(await backupCatalog.inputValue(),"Review.1");

    pinnedCatalog=true;
    for (const [side,input,select,alias] of [["primary",mainModel,catalog,writer],["backup",fallback,backupCatalog,reviewer]]) {
      const box=card.locator('[data-ag-catalog="'+side+'"]');
      await box.locator("button").click();
      await box.locator("output").filter({hasText:"本次目录未列出当前别名"}).waitFor();
      assert.equal(await input.inputValue(),alias.split("@")[0]);
      assert.equal(await select.locator("option").count(),2);
      await select.selectOption(alias);
      assert.equal(await input.inputValue(),alias);
      assert.equal(await select.inputValue(),alias);
      assert.match(await select.locator("option:checked").textContent(),/固定别名.*@.{8}….{6}$/);
      const pin=card.locator('[data-ag-pin="'+side+'"]');
      assert.equal(await pin.getAttribute("title"),alias);
      assert.match(await pin.innerText(),/固定别名.*重新读取目录.*单价.*预算/);
      await valid(input);
      await input.fill("");
      assert.ok(await pin.isHidden());
      assert.equal(await select.inputValue(),"");
      await select.selectOption(alias);
      assert.equal(await input.inputValue(),alias);
    }
    assert.deepEqual(requests.slice(3),[{provider:""},{provider:"secondary"}]);
    await mobile(card.locator('[data-ag-catalog="backup"]'),"mobile-agent-sdk-pinned");
    await click("#pref-tab-routes");
    const rule=page.locator('.mr-rule [data-route-role="main"]');
    const target=rule.locator('[data-route="model"]');
    await target.fill("org/writer");
    await invalid(target);
    await rule.locator('[data-route="provider"]').selectOption("secondary");
    await invalid(target);
    await target.fill("writer-latest");
    await valid(target);
    for (const bad of invalidPins) {
      await target.fill(bad);
      await invalid(target);
    }
    await target.fill(writer);
    await valid(target);
    await click("#pref-close");
    await click("#pref-accept");
    console.log("Agent SDK wizard, credentials, aliases, primary/fallback catalogs, sampling and routes verified");
  } finally {
    await page.setViewportSize(original);
    for (const [endpoint,handler] of routes) await page.unroute(endpoint,handler);
  }
};
