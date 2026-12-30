// Run from test-pages.cjs on its signed-in demo, under the no-writes guard.
"use strict";
const assert = require("node:assert/strict");

module.exports = async ({page,url,snap}) => {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  assert.ok(await page.evaluate(()=>state.mode==="demo" && accessRole==="admin" && location.hash==="#/tasks"));
  const viewport = page.viewportSize();
  const prefs = await page.evaluate(()=>["groups","collapsed","theme"].map(name=>{
    const key="forgepilot-ui-"+name;
    return [key,localStorage.getItem(key)];
  }));
  const group = key=>page.locator('[data-nav-group="'+key+'"]');
  const nav = id=>page.locator('#nav-panel [data-nav="'+id+'"]');
  const toggles = page.locator("#nav-panel [data-nav-group]:visible");
  const expanded = async keys=>{
    const open = await toggles.evaluateAll(buttons=>buttons.filter(button=>{
      const list = document.getElementById(button.getAttribute("aria-controls"));
      if (!list || String(!list.hidden)!==button.getAttribute("aria-expanded")) throw Error("Disclosure mismatch");
      return !list.hidden;
    }).map(b=>b.dataset.navGroup));
    assert.deepEqual(open,keys);
  };
  const active = async id=>{
    await page.waitForFunction(id=>location.hash==="#/"+id && document.documentElement.dataset.route===id,id);
    // Don't let Playwright scroll the target before testing automatic reveal.
    assert.deepEqual(await page.locator("#nav-panel [aria-current]").evaluateAll(bs=>bs.map(b=>b.dataset.nav)),[id]);
    assert.ok(await nav(id).evaluate(button=>{
      const row=button.getBoundingClientRect(), box=button.closest(".nav-scroll").getBoundingClientRect();
      return row.height && row.top>=box.top-1 && row.bottom<=box.bottom+1 &&
        row.left>=0 && row.right<=innerWidth && row.bottom<=innerHeight;
    }),"sidebar must reveal "+id);
  };
  const search = async term=>{
    await page.keyboard.press("Control+k");
    await page.fill("#nav-command",term);
    await page.keyboard.press("Enter");
    await page.locator("#nav-launcher[open]").waitFor({state:"detached"});
  };
  const groups = ["workspace","insights","development","operations"];
  try {
    await page.setViewportSize({width:1280,height:680});
    await page.emulateMedia({reducedMotion:"reduce"});
    await active("tasks");
    await expanded(groups);
    assert.equal(await page.locator("#nav-panel [data-nav]:visible").count(),23);
    assert.ok(await page.isVisible("#nav-search kbd"));
    for (const area of [".nav-tools","#nav-search","#nav-sections"]) {
      assert.ok(await page.locator("#nav-panel "+area).evaluate(n=>n.scrollWidth<=n.clientWidth+1),area+" overflow");
    }
    const operations = group("operations");
    await operations.scrollIntoViewIfNeeded();
    await operations.press("Space");
    await expanded(groups.slice(0,3));
    assert.ok(await operations.evaluate(el=>el===document.activeElement));
    await operations.press("ArrowRight");
    await expanded(groups);
    await operations.press("ArrowLeft");
    await page.reload({waitUntil:"domcontentloaded"});
    await active("tasks");
    await expanded(groups.slice(0,3));

    // A launcher result and a deep link reveal the same folded group without
    // overwriting its preference. Returning leaves that group folded again.
    await search("运维管理 定时扫描");
    await active("schedules");
    assert.equal(await page.evaluate(()=>document.activeElement.id),"schedule-title");
    await expanded(groups);
    await page.reload({waitUntil:"domcontentloaded"});
    await active("schedules");
    await snap("sidebar-short");
    await page.goBack();
    await active("tasks");
    await expanded(groups.slice(0,3));
    await page.click("#nav-groups");
    await expanded([]);
    assert.ok(await toggles.evaluateAll(buttons=>buttons.length===4 &&
      buttons.every(b=>b.getBoundingClientRect().bottom<=innerHeight)));
    await group("workspace").press("Tab");
    assert.ok(await group("insights").evaluate(el=>el===document.activeElement));
    await snap("sidebar-groups");

    // Icon mode must never inherit hidden destinations from text mode.
    await page.click("#nav-toggle");
    assert.equal(await toggles.count(),0);
    assert.equal(await page.locator("#nav-panel [data-nav]:visible").count(),23);
    await nav("providers").click();
    await active("providers");
    await page.click("#nav-toggle");
    await active("providers");
    await expanded(["development"]);
    await page.click("#providers-routes");
    await page.locator("#pref-panel-routes").waitFor();
    assert.equal(await page.locator("#nav-panel [aria-current]").count(),0);
    await page.click("#pref-tab-deploy");
    await active("deploy");
    await expanded(["operations"]);

    await page.setViewportSize({width:320,height:640});
    await search("费用分析");
    await page.click("#nav-toggle");
    await page.locator("#nav-drawer[open] #nav-panel").waitFor();
    await active("costs");
    await expanded(["insights"]);
    await page.click("#nav-groups");
    await expanded([]);
    await page.click("#nav-groups");
    await expanded(groups);
    await page.click("#nav-theme");
    await nav("runner").click();
    await page.locator("#nav-drawer[open]").waitFor({state:"detached"});
    await page.click("#nav-toggle");
    await active("runner");
    assert.ok(await page.locator("#nav-drawer").evaluate(el=>el.scrollWidth<=el.clientWidth+1));
    await snap("mobile-sidebar-groups");
    await page.click("#nav-theme");
    await nav("tasks").click();
    await page.setViewportSize(viewport);
    await page.locator("main.wrap:visible").waitFor();
    await nav("tasks").waitFor();
    await active("tasks");

    // Project only a reduced role into the navigation. Never modify the
    // authenticated identity or the demo permissions on the server.
    await page.keyboard.press("Control+k");
    await page.fill("#nav-command","权限与审计");
    await page.locator("#nav-results [role=option]").waitFor();
    assert.equal(await page.locator("#nav-results [role=option] small").innerText(),"运维管理");
    await page.fill("#nav-command","运维管理");
    assert.ok(await page.locator("#nav-results [role=option]").count()>=4);
    const viewer = await page.evaluate(()=>{
      try {
        window.ForgeNavigation.refresh({state,role:"viewer"});
        return {
          groups:[...document.querySelectorAll("#nav-panel section:not([hidden]) [data-nav-group]")].map(b=>b.dataset.navGroup),
          restricted:[...document.querySelectorAll("#nav-panel [data-nav]:not([hidden])")].map(b=>b.dataset.nav)
            .filter(id=>["knowledge","discovery","logs","providers","agents","access","runner"].includes(id)),
          results:document.querySelectorAll("#nav-results [role=option]").length
        };
      } finally {window.ForgeNavigation.refresh({state,role:accessRole});}
    });
    assert.deepEqual(viewer,{groups:["workspace","insights"],restricted:[],results:0});
    await page.keyboard.press("Escape");
  } finally {
    await page.setViewportSize(viewport);
    await page.emulateMedia({reducedMotion:null});
    await page.evaluate(prefs=>{
      for (const [key,value] of prefs) {
        if (value===null) localStorage.removeItem(key);
        else localStorage.setItem(key,value);
      }
    },prefs);
    await page.goto(url+"/#/tasks",{waitUntil:"domcontentloaded"});
    await page.locator("#empty-action").waitFor();
  }
  console.log("Sidebar disclosures, persisted groups, role filtering, deep links and mobile reveal verified");
};
