"use strict";
const assert=require("node:assert/strict");

// Run after test-agent-sdk in the disposable live controller. Keep its real
// editor, but never persist a change or send a request to a model provider.
module.exports=async function sdkLimits({page,url,snap=async()=>{}}) {
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  const settings=await page.evaluate(()=>window.pilotAPI("settings"));
  const {config}=settings;
  assert.equal(config.mode,"live");
  const alias="Writer@"+"a".repeat(64);
  const other="Writer@"+"a".repeat(20)+"b"+"a".repeat(43);
  Object.assign(config,{
    model_protocol:"agent_sdk",model:alias,review_model:"",model_routes:[],
    model_providers:[{id:"secondary",protocol:"agent_sdk"},{id:"direct",protocol:"openai"}],
    agents:{main:{},reviewer:{},repair:{enabled:true},planner:{enabled:true},
      specialists:[{name:"接口核查",stage:"plan",enabled:true}]}
  });
  const models=[alias,other,"minimum","tooLarge","zero","fraction","string","missing"];
  const primary={models,output_limits:{[alias]:3072,[other]:65536,minimum:1,zero:0,
    tooLarge:65537,fraction:1.25,string:"123",unlisted:200}};
  let reply=primary,reads=0;
  const unexpected=[], api=url+"/api/**";
  const inject=async route=>{
    const req=route.request(),path=req.url().slice(url.length);
    if(req.method()==="GET") return path==="/api/settings"?route.fulfill({json:settings}):route.fallback();
    if(req.method()==="POST" && path==="/api/models") {
      reads++;
      const {provider}=req.postDataJSON();
      if(provider==="secondary") return route.fulfill({json:{models:[alias],output_limits:{[alias]:2048}}});
      if(reply===null) return route.fulfill({status:503,json:{error:"目录暂不可用"}});
      return route.fulfill({json:reply});
    }
    unexpected.push(path);
    return route.abort();
  };
  const card=role=>page.locator('#pref-agents .ag-card[data-role="'+role+'"]');
  const field=(root,key)=>root.locator('[data-key="'+key+'"]');
  const box=(root,side="primary")=>root.locator('[data-ag-catalog="'+side+'"]');
  const note=(root,side)=>box(root,side).locator("[data-ag-limit]");
  const open=async()=>{
    await page.evaluate(()=>window.ForgeNavigation.open("agents"));
    await card("main").locator(".ag-body").waitFor();
  };
  const read=async(root,side)=>{
    const fold=root.locator(".ag-fold");
    if(await fold.getAttribute("aria-expanded")==="false") await fold.click();
    const catalog=box(root,side);
    await catalog.locator("button").click();
    await catalog.locator("button:enabled").waitFor();
    return catalog.locator("select");
  };
  const blank=async node=>{
    assert.ok(await node.isHidden());
    assert.equal(await node.textContent(),"");
  };
  const size=page.viewportSize();
  await page.route(api,inject);
  try {
    await open();
    const main=card("main"),model=field(main,"model"),tokens=field(main,"max_tokens");
    const select=await read(main);
    assert.equal(await model.inputValue(),"");
    assert.match(await note(main).innerText(),/继承别名.*最大输出 3072 Token.*任务 8192 Token（超限）/);
    // These pins have the same shortened label. Only the full ID can match.
    await select.selectOption(other);
    assert.match(await note(main).innerText(),/最大输出 65536 Token/);
    assert.equal(await model.inputValue(),other);
    for(const id of ["tooLarge","zero","fraction","string","missing","unlisted","Writer"]) {
      await model.fill(id);
      await blank(note(main));
    }
    await select.selectOption(alias);
    await main.locator(".ag-advanced summary").click();
    await main.locator('[data-fb="provider"]').selectOption("secondary");
    await (await read(main,"backup")).selectOption(alias);
    const backup=note(main,"backup"), warning=main.locator(".ag-limit-warning");
    assert.match(await backup.innerText(),/备用模型网关最大输出 2048 Token.*任务 8192 Token（超限）/);
    await tokens.fill("3072");
    assert.doesNotMatch(await note(main).innerText(),/超限/);
    assert.match(await warning.innerText(),/备用模型 2048 Token/);
    assert.ok(await main.locator(".ag-error").isHidden());
    assert.equal(await tokens.inputValue(),"3072");
    assert.ok(await page.locator("#pref-save").isEnabled());
    await tokens.fill("2048");
    await blank(warning);
    await select.selectOption("minimum");
    assert.match(await note(main).innerText(),/最大输出 1 Token.*超限/);
    await tokens.fill("1");
    await blank(warning);
    await tokens.fill("65537");
    assert.equal(await tokens.getAttribute("aria-invalid"),"true");
    await tokens.fill("");
    await select.selectOption(alias);
    assert.equal(reads,2);

    // Refresh and provider changes invalidate just that side's metadata.
    reply={models};
    await read(main);
    await blank(note(main));
    assert.match(await backup.innerText(),/2048 Token/);
    reply=primary;
    await read(main);
    assert.match(await note(main).innerText(),/3072 Token/);
    reply=null;
    await read(main);
    await blank(note(main));
    assert.match(await box(main).locator("output").innerText(),/目录暂不可用/);
    reply=primary;
    await field(main,"provider").selectOption("direct");
    await read(main);
    await blank(note(main));
    await field(main,"provider").selectOption("");
    await blank(note(main));
    await read(main);
    assert.match(await note(main).innerText(),/3072 Token/);
    await main.locator('[data-fb="provider"]').selectOption("direct");
    await blank(backup);
    await main.locator('[data-fb="provider"]').selectOption("secondary");
    await blank(backup);

    const planner=card("planner"),max=field(planner,"max_tokens");
    await read(planner);
    await planner.locator(".ag-advanced summary").click();
    await planner.locator('[data-fb="provider"]').selectOption("secondary");
    await (await read(planner,"backup")).selectOption(alias);
    assert.match(await note(planner).innerText(),/任务 2048 Token · 独立拆解 4096 Token（超限）/);
    assert.doesNotMatch(await note(planner,"backup").innerText(),/独立拆解|超限/);
    await max.fill("8192");
    assert.match(await note(planner).innerText(),/任务 8192 Token（超限） · 独立拆解 4096 Token（超限）/);
    assert.match(await note(planner,"backup").innerText(),/任务 8192 Token（超限）/);
    await max.fill("2048");
    assert.match(await note(planner).innerText(),/任务 2048 Token · 独立拆解 2048 Token$/);
    await blank(planner.locator(".ag-limit-warning"));
    await max.fill("0");
    assert.match(await note(planner).innerText(),/独立拆解 4096 Token（超限）/);
    assert.match(await planner.locator(".ag-limit-warning").innerText(),/独立拆解使用的主模型 3072 Token/);
    assert.equal(await max.inputValue(),"0");
    await note(planner).evaluate(el=>el.scrollIntoView({block:"center"}));
    await snap("sdk-limits");
    await page.setViewportSize({width:320,height:760});
    await note(planner).evaluate(el=>el.scrollIntoView({block:"center"}));
    for(const node of [planner,box(planner),note(planner),planner.locator(".ag-limit-warning")]) {
      assert.ok(await node.evaluate(el=>el.clientWidth>0 && el.scrollWidth<=el.clientWidth+1));
    }
    await snap("mobile-sdk-limits");
    await page.setViewportSize(size);
    for(const [role,n] of [["reviewer",1536],["repair",8192],["specialist",2048]]) {
      await read(card(role));
      const text=await note(card(role)).innerText();
      assert.ok(text.includes("任务 "+n+" Token"));
      assert.doesNotMatch(text,/独立拆解/);
    }
    await field(card("specialist"),"stage").selectOption("review");
    assert.match(await note(card("specialist")).innerText(),/任务 1536 Token/);
    await page.click("#pref-close");
    await page.click("#pref-accept");
    await page.locator("#settings").waitFor({state:"hidden"});
    await open();
    await blank(note(main));
    assert.ok(await box(main).locator("select").isHidden());
    assert.equal(await model.inputValue(),"");
    await page.click("#pref-close");
    await page.locator("#settings").waitFor({state:"hidden"});
  } finally {
    await page.setViewportSize(size);
    await page.unroute(api,inject);
  }
  assert.deepEqual(unexpected,[]);
};
