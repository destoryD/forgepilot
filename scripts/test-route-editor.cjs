"use strict";
const assert=require("node:assert/strict");

// Start on the clean demo Agent panel and leave the same settings in place.
module.exports=async function routeEditor({page,snap}) {
  const size=page.viewportSize(),root=page.locator("#pref-agents"),route=root.locator(".ag-route");
  const row=phase=>route.locator('[data-route-phase="'+phase+'"]');
  const extras=root.locator('.ag-card[data-role="specialist"]');
  const card=id=>typeof id==="number" ? extras.nth(id) : root.locator('.ag-card[data-role="'+id+'"]');
  const field=(id,key)=>card(id).locator('[data-key="'+key+'"]');
  const button=id=>typeof id==="number" ? 'button[data-route-role="specialist"][data-role-index="'+id+'"]' :
    'button[data-route-role="'+id+'"]';
  const node=(phase,id)=>row(phase).locator(button(id));
  const order=async(phase,expected)=>{
    const got=await row(phase).locator("button[data-route-role]").evaluateAll(buttons=>buttons.map(b=>
      b.dataset.routeRole==="specialist" ? Number(b.dataset.roleIndex) : b.dataset.routeRole));
    assert.deepEqual(got,expected,phase+" route");
  };
  const view=async mode=>{
    const choice=root.locator('[data-route-view="'+mode+'"]');
    await choice.click();
    assert.equal(await choice.getAttribute("aria-pressed"),"true");
    assert.equal(await root.locator('[data-route-view][aria-pressed=true]').count(),1);
    for (const phase of ["first","repair"]) {
      assert.equal(await row(phase).locator(".orch-test").innerText(),mode==="full" ? "测试" : "复测");
    }
  };
  const capture=async name=>{
    await route.evaluate(el=>el.scrollIntoView({block:"center"}));
    await snap(name);
  };
  const clean=async()=>{
    assert.equal(await extras.count(),0);
    for (const id of ["planner","repair"]) assert.ok(!await field(id,"enabled").isChecked());
    for (const phase of ["first","repair"]) await order(phase,["main","reviewer"]);
    for (const selector of ["#pref-save","#pref-discard"]) assert.ok(await page.isDisabled(selector));
  };
  const fit=async width=>{
    await page.setViewportSize({width,height:width===320?720:880});
    for (const panel of [root,route,row("first"),row("repair")]) {
      assert.ok(await panel.evaluate(el=>el.clientWidth>0 && el.scrollWidth<=el.clientWidth+1),"route overflow at "+width);
    }
  };
  const expand=async(id,open)=>{
    const fold=card(id).locator(".ag-fold");
    if (await fold.getAttribute("aria-expanded")!==String(open)) await fold.click();
  };
  const jump=async(phase,id,keyboard=false)=>{
    await expand(id,false);
    const target=node(phase,id);
    if (keyboard) await target.press("Enter");
    else await target.click();
    await card(id).locator(".ag-fold:focus").waitFor();
    assert.equal(await card(id).locator(".ag-fold").getAttribute("aria-expanded"),"true");
    assert.ok(await card(id).locator(".ag-body").isVisible());
    const back=card(id).locator("[data-route-back]");
    assert.ok(await back.isVisible());
    if (keyboard) await back.press("Space");
    else await back.click();
    await row(phase).locator(button(id)+":focus").waitFor();
  };
  const add=async(id,name)=>{
    await root.locator('[data-action="add"]').click();
    await field(id,"name").fill(name);
    await field(id,"stage").selectOption("review");
    await card(id).locator('[data-orch="parallel"]').check();
  };
  const writes=[];
  const record=req=>{if (req.method()==="POST" && new URL(req.url()).pathname.startsWith("/api/settings")) writes.push(req.url());};
  page.on("request",record);
  try {
    await clean();
    await fit(1360);
    assert.match(await root.locator(".ag-preview").innerText(),/单次重审仅供预览/);
    await jump("first","main");
    await jump("repair","reviewer",true);
    await view("review");
    for (const phase of ["first","repair"]) await order(phase,["reviewer"]);
    assert.match(await root.locator(".orch-guide").innerText(),/基准.*复测.*人工批准/);
    await jump("first","reviewer",true);
    await view("full");
    await clean();
    for (const id of ["planner","repair"]) await field(id,"enabled").check();
    await jump("first","planner",true);
    await jump("repair","repair");

    // The first card is disabled. Visible roles still use their actual card
    // indices, even across different waves and different execution phases.
    await add(0,"备用检查");
    await field(0,"enabled").uncheck();
    await add(1,"接口复核");
    await add(2,"回归验收");
    await card(2).locator('[data-orch="when"]').selectOption("first");
    await card(2).locator('[data-orch="depends"][value="接口复核"]').check();
    await order("first",["planner","main","reviewer",1,2]);
    await order("repair",["planner","repair","reviewer",1]);
    assert.match((await row("first").textContent()).replace(/\s+/g,""),/审查\+接口复核→回归验收/);
    assert.match(await root.locator(".orch-guide").innerText(),/并行.*名额/);
    await capture("agent-routes");
    await view("review");
    await order("first",["reviewer",1,2]);
    await order("repair",["reviewer",1]);
    await jump("first",2);
    await view("full");
    await jump("repair",1,true);
    await expand(1,true);
    await card(1).locator('[data-action="up"]').click();
    const renamed="回归验收-"+"x".repeat(42);
    await field(2,"name").fill(renamed);
    await card(2).locator('[data-action="up"]').click();
    await order("first",["planner","main","reviewer",0,1]);
    await order("repair",["planner","repair","reviewer",0]);
    assert.equal(await field(1,"name").inputValue(),renamed);
    assert.ok((await node("first",1).textContent()).includes(renamed));
    await fit(320);
    await capture("agent-routes-mobile");
    await jump("first",1);
    await view("review");
    await order("first",["reviewer",0,1]);
    await order("repair",["reviewer",0]);
    await capture("agent-recheck-mobile");
    await node("first",1).click();
    await field(1,"name").fill("仅返修复核");
    await card(1).locator('[data-orch="when"]').selectOption("repair");
    await card(1).locator("[data-route-back]").click();
    await row("repair").locator(button(1)+":focus").waitFor();
    assert.equal(await node("repair",1).innerText(),"仅返修复核");
    await view("full");
    await order("first",["planner","main","reviewer",0]);
    await order("repair",["planner","repair","reviewer",0,1]);
    await jump("repair",1,true);
    await field(1,"enabled").uncheck();
    await card(1).locator("[data-route-back]").click();
    assert.ok(await route.evaluate(el=>el===document.activeElement));
    await order("repair",["planner","repair","reviewer",0]);
    assert.equal(await root.locator("[aria-invalid=true]").count(),0);
    await page.click("#pref-discard");
    await page.click("#pref-accept");
    await clean();
    assert.deepEqual(writes,[]);
    console.log("Agent route focus, dependencies, phase filters and reordered cards verified");
  } finally {
    page.off("request",record);
    await page.setViewportSize(size);
  }
};
