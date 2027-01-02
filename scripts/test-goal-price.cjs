"use strict";
const assert=require("node:assert/strict");

// The planner can be affordable for tasks but not for standalone goals.
// Change only a draft on the paused local controller, never save or quote.
module.exports=async ({page,url,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  assert.ok(await page.evaluate(()=>state.mode==="live" && state.paused && window.pilotIsAdmin()));
  const settings=await page.evaluate(()=>window.pilotAPI("settings"));
  const cfg={...settings.config,model:"writer",review_model:"judge",model_protocol:"openai",
    daily_usd:10,input_per_million_usd:2,output_per_million_usd:10,model_routes:[],
    agents:{main:{},reviewer:{},planner:{enabled:false,context_kib:8}},
    model_providers:[{id:"google",protocol:"gemini",endpoint:"https://example.invalid"}]};
  const viewport=page.viewportSize(),theme=await page.getAttribute("html","data-theme");
  const unexpected=[],api=url+"/api/**";
  const inject=route=>{
    const req=route.request();
    if(req.method()!=="GET") {
      unexpected.push(new URL(req.url()).pathname);
      return route.abort();
    }
    if(req.url()===url+"/api/settings") return route.fulfill({json:{...settings,config:cfg}});
    return route.fallback();
  };
  const card=page.locator('#pref-agents [data-role="planner"]');
  const prices=card.locator(".ag-plan-prices"),warning=prices.locator(".ag-plan-warning");
  const field=key=>card.locator('[data-key="'+key+'"]');
  const fill=(key,value)=>field(key).fill(value);
  const backup=(key,value)=>card.locator('[data-fb="'+key+'"]').fill(value);
  const expect=async (task,goal)=>{
    assert.ok(await prices.isVisible());
    assert.deepEqual(await prices.locator("dd").allInnerTexts(),[task,goal]);
  };
  const open=async()=>{
    await page.click("#settings-open");
    await page.click("#pref-tab-agents");
    await card.locator(".ag-fold").click();
    assert.ok(await prices.isHidden());
    await field("enabled").check();
  };
  const close=async()=>{
    await page.click("#pref-close");
    await page.click("#pref-accept");
    await page.waitForSelector("#task-workspace");
  };
  const shot=async (width,height,theme,name)=>{
    await page.setViewportSize({width,height});
    await prices.evaluate(async (el,t)=>{
      document.documentElement.dataset.theme=t;
      el.scrollIntoView({block:"center",behavior:"instant"});
      await new Promise(requestAnimationFrame);
    },theme);
    for(const el of [card,prices]) assert.ok(await el.evaluate(e=>e.scrollWidth<=e.clientWidth+1));
    await snap(name);
  };
  await page.route(api,inject);
  try {
    await page.setViewportSize({width:1360,height:880});
    await open();
    await expect("$0.042176","$0.062656");
    assert.match(await prices.innerText(),/8 KiB.*4096 Token/);
    assert.match(await prices.innerText(),/当前可用余额.*报价/);
    assert.match(await card.locator(".ag-fold small").innerText(),/writer/);
    await card.locator(".ag-advanced summary").click();
    await fill("attempt_usd","0.05");
    await fill("daily_usd","0.062655");
    assert.match(await warning.innerText(),/独立拆解需要 \$0\.062656.*角色单次预算 \$0\.05.*角色每日预算 \$0\.062655/);
    assert.ok(await page.isEnabled("#pref-save"));
    assert.equal(await card.locator(".ag-error").isHidden(),true);
    assert.match(await page.innerText("#pref-agents .ag-total"),/\$0\.379456/);
    await shot(1360,880,"light","goal-price");
    await shot(320,740,"dark","mobile-goal-price");
    await page.setViewportSize({width:1360,height:880});
    await fill("attempt_usd","0.062656");
    assert.doesNotMatch(await warning.innerText(),/角色单次/);
    await fill("daily_usd","0.062656");
    assert.ok(await warning.isHidden());
    await fill("attempt_usd","0");
    await fill("daily_usd","");

    // Fallback pricing and an expanded task context only affect tasks.
    await fill("model","planner-v2");
    await fill("context_kib","16");
    await fill("max_tokens","1024");
    await fill("input_per_million_usd","3");
    await fill("output_per_million_usd","5");
    await fill("cache_read_per_million_usd","4");
    await fill("cache_write_per_million_usd","7");
    await expect("$0.1384","$0.081056");
    await backup("model","backup");
    await backup("input_per_million_usd","8");
    await backup("output_per_million_usd","20");
    await expect("$0.3112","$0.081056");
    assert.match(await prices.innerText(),/含备用/);
    await fill("cache_write_per_million_usd","");
    await field("provider").selectOption("google");
    await fill("max_tokens","8192");
    await expect("$0.43328","$0.063872");
    assert.ok(await warning.isHidden());
    await fill("input_per_million_usd","0");
    await page.click("#pref-tab-models");
    await page.fill("#pref-input_per_million_usd","");
    await page.click("#pref-tab-agents");
    await expect("—","—");
    assert.match(await prices.innerText(),/单价/);
    await field("enabled").uncheck();
    assert.ok(await prices.isHidden());
    await close();
    cfg.mode="demo";
    await open();
    await expect("$0.00","—");
    assert.match(await prices.innerText(),/模拟.*不支持独立拆解/);
    await close();
    assert.deepEqual(unexpected,[]);
  } finally {
    await page.unroute(api,inject);
    await page.setViewportSize(viewport);
    await page.evaluate(()=>history.replaceState(history.state,"","#/tasks"));
    await page.reload();
    await page.waitForSelector("#task-workspace");
    await page.evaluate(t=>{
      if(t===null) delete document.documentElement.dataset.theme;
      else document.documentElement.dataset.theme=t;
    },theme);
  }
  console.log("Task planning and independent goal reservations, fixed limits and missing prices verified");
};
