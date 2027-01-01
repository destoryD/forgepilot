// Run inside test-ui.cjs's signed-in, disposable demo before it edits settings.
"use strict";
const assert = require("node:assert/strict");

module.exports = async ({page,url,snap}) => {
  const desktop = {width:1360,height:880};
  const taskTabs = {tasks:"全部",approvals:"待审批",failed:"失败"};
  const sections = {
    discovery:"discovery-page",costs:"costs-page",tokens:"tokens-page",goals:"goals-dialog",prs:"pulls-dialog",knowledge:"knowledge",logs:"logs-dialog",
    issues:"issues-dialog",reports:"pilot-report",providers:"providers-dialog",runner:"runner-page",
    schedules:"schedules-dialog",access:"access",system:"system",inbox:"inbox-dialog"
  };
  const settings = new Set(["jobs","agents","prompts","workflow","repos","repo-policies","models","routes","deploy","scan","policy","checks","history"]);
  const opened = "#page-workspace > section.workspace-page[open]";
  const nav = id => page.locator('#nav-panel [data-nav="'+id+'"]');
  const visible = selector => page.locator(selector).waitFor();
  const click = selector => page.locator(selector).click();
  const layout = async selector => {
    const size = await page.locator(selector).evaluate(el=>{
      const {left,right} = el.getBoundingClientRect();
      return {left,right,viewport:innerWidth,content:el.scrollWidth,width:el.clientWidth};
    });
    assert.ok(size.width>0 && size.content<=size.width+1 && size.left>=-1 && size.right<=size.viewport+1,
      selector+" overflow on "+page.url()+" "+JSON.stringify(size));
  };
  const check = async id => {
    await page.waitForFunction(id=>location.hash==="#/"+id && document.documentElement.dataset.route===id,id);
    if (Object.hasOwn(taskTabs,id)) {
      await visible("#task-workspace");
      assert.equal(await page.locator(opened).count(),0,id+" left a workspace page open");
      const active = page.locator('#tabs [aria-pressed="true"]');
      assert.equal(await active.evaluate(b=>b.firstChild.textContent.trim()),taskTabs[id]);
      if (id!=="tasks") {
        assert.equal(await page.innerText("#task-page-title"),id==="approvals"?"待审批":"失败任务");
        assert.equal(await page.isVisible("#task-overview-stats"),false);
        assert.equal(await page.isVisible("#task-page-context"),true);
      }
    } else {
      const target = settings.has(id) ? "settings" : sections[id];
      await visible(target ? opened+"#"+target : opened);
      assert.equal(await page.locator(opened).count(),1,id+" must own one workspace page");
      assert.equal(await page.isVisible("#task-workspace"),false);
      if (settings.has(id)) {
        await visible("#pref-panel-"+id);
        assert.equal(await page.getAttribute("#pref-tab-"+id,"aria-selected"),"true");
      }
    }
    assert.deepEqual(await page.locator("dialog[open]").evaluateAll(ds=>ds.map(d=>d.id)),[],id+" opened a dialog");
    if (await nav(id).count()) {
      assert.deepEqual(await page.locator('#nav-panel [aria-current="page"]').evaluateAll(bs=>bs.map(b=>b.dataset.nav)),[id]);
    }
    await layout("html");
    await layout("body");
    await layout(Object.hasOwn(taskTabs,id) ? "#task-workspace" : opened);
  };
  const visit = async id => {
    await nav(id).click();
    await check(id);
  };
  const drawer = async () => {
    await click("#nav-toggle");
    await visible("#nav-drawer[open] #nav-panel");
    await layout("#nav-drawer");
  };
  // Fail closed if a navigation triggers a write. Leave previously installed
  // handlers intact and remove only this guard before normal tests resume.
  const writes = [];
  const guard = route => {
    const request = route.request();
    if (["GET","HEAD"].includes(request.method())) return route.fallback();
    writes.push(request.method()+" "+new URL(request.url()).pathname);
    return route.fulfill({status:409,json:{error:"Unexpected write during page navigation"}});
  };
  const api = url+"/api/**";
  await page.route(api,guard);
  try {
    await visible('#nav-panel [data-nav="tasks"]');
    const ids = await page.locator("#nav-panel [data-nav]:visible").evaluateAll(bs=>bs.map(b=>b.dataset.nav));
    assert.equal(new Set(ids).size,ids.length);
    for (const id of [...Object.keys(taskTabs),...Object.keys(sections),"agents","workflow","prompts","repos","models","deploy"]) {
      assert.ok(ids.includes(id),"missing administrator navigation "+id);
    }
    for (const id of ids) {
      await visit(id);
      if (["goals","approvals","failed","system","agents","issues","prs","reports","workflow","logs","inbox","discovery","costs"].includes(id)) await snap("page-"+id);
    }

    await visit("tasks");
    for (const id of ["issues","logs","prs"]) {
      await visit(id);
      const box=page.locator("#"+(id==="prs"?"pulls":id)+"-q");
      await box.fill("keep-page");
      await box.press("Escape");
      await check(id);
      assert.equal(await box.inputValue(),"");
      assert.ok(await box.evaluate(node=>node===document.activeElement));
      await box.press("Escape");
      await check("tasks");
    }
    await visit("goals");
    await page.keyboard.press("Control+k");
    await visible("#nav-launcher[open]");
    await page.fill("#nav-command","模型服务商");
    await page.keyboard.press("Enter");
    await check("providers");
    await page.goBack();
    await check("goals");
    await page.goForward();
    await check("providers");
    await click("#nav-theme");
    await page.reload({waitUntil:"domcontentloaded"});
    await check("providers");
    await visible("#providers-demo");
    assert.equal(await page.getAttribute("html","data-theme"),"dark");
    await snap("pages-dark-providers");
    await click("#nav-theme");
    await click("#providers-routes");
    await check("routes");
    await page.goBack();
    await check("providers");
    await visible("#providers-demo");
    await page.keyboard.press("Control+k");
    await visible("#nav-launcher[open]");
    await page.goBack();
    await page.waitForURL("**/#/providers");
    await visible("#nav-launcher[open]");
    await page.keyboard.press("Escape");
    await page.goBack();
    await check("goals");
    await page.goForward();
    await check("providers");

    await visit("agents");
    await click("#pref-tab-jobs");
    await check("jobs");
    const original = await page.inputValue("#pref-workers");
    const draft = original==="3" ? "4" : "3";
    await page.fill("#pref-workers",draft);
    await visible("#pref-save:enabled");
    await visit("workflow");
    await click("#pref-tab-jobs");
    await check("jobs");
    assert.equal(await page.inputValue("#pref-workers"),draft);
    await nav("goals").click();
    await visible("#pref-prompt[open]");
    assert.match(await page.innerText("#pref-prompt-title"),/未保存|放弃/);
    await click("#pref-back");
    await check("jobs");
    assert.equal(await page.inputValue("#pref-workers"),draft);
    assert.ok(await page.isEnabled("#pref-save"));
    await page.goBack();
    await check("workflow");
    await page.goForward();
    await check("jobs");
    assert.equal(await page.inputValue("#pref-workers"),draft);
    await nav("goals").click();
    await visible("#pref-prompt[open]");
    await click("#pref-accept");
    await check("goals");
    // Cancelling Back must preserve the destination and the next Forward.
    await click("#settings-open");
    await check("jobs");
    await page.fill("#pref-workers",draft);
    await visible("#pref-save:enabled");
    await page.goBack();
    await visible("#pref-prompt[open]");
    await click("#pref-back");
    await check("jobs");
    assert.equal(await page.inputValue("#pref-workers"),draft);
    await page.goBack();
    await visible("#pref-prompt[open]");
    await page.evaluate(()=>notify("提醒"));
    await visible("#pref-prompt #toast");
    await click("#pref-accept");
    await check("goals");
    await visible("body > #toast");
    await page.goForward();
    await check("jobs");
    assert.equal(await page.inputValue("#pref-workers"),original);
    await visit("agents");
    await click("#pref-tab-jobs");
    await check("jobs");
    assert.equal(await page.inputValue("#pref-workers"),original);
    assert.ok(await page.isDisabled("#pref-save"));
    await visit("approvals");
    await page.reload({waitUntil:"domcontentloaded"});
    await check("approvals");
    await visit("agents");
    await click("#pref-tab-jobs");
    await check("jobs");

    await page.setViewportSize({width:375,height:800});
    await visible("#pref-mobile");
    await page.selectOption("#pref-mobile","workflow");
    await check("workflow");
    await layout("#pref-editor");
    await snap("pages-mobile-workflow");
    await page.setViewportSize({width:320,height:640});
    await check("workflow");
    await layout("#pref-editor");
    // A long form must scroll either in its own pane or in the document.
    assert.ok(await page.locator("#pref-panel-workflow").evaluate(panel=>{
      for (let el=panel;el;el=el.parentElement) {
        if (el!==document.scrollingElement && !/auto|scroll/.test(getComputedStyle(el).overflowY)) continue;
        if (el.scrollHeight<=el.clientHeight+1) continue;
        const before = el.scrollTop;
        el.scrollTo({top:el.scrollHeight,behavior:"instant"});
        const reached = el.scrollTop+el.clientHeight>=el.scrollHeight-1;
        el.scrollTo({top:before,behavior:"instant"});
        if (reached) return true;
      }
      return false;
    }),"narrow settings page has no usable scroll container");
    await drawer();
    await visit("goals");
    // A phone's first Back dismisses the drawer without changing pages.
    // The previous and next workspace entries must remain reachable.
    await drawer();
    await page.evaluate(()=>history.back());
    await page.waitForFunction(()=>!document.querySelector("dialog[open]") && location.hash==="#/goals");
    await check("goals");
    await page.evaluate(()=>history.back());
    await check("workflow");
    await page.evaluate(()=>history.forward());
    await check("goals");
    await drawer();
    await visit("tasks");
    await drawer();
    await visit("inbox");
    await click("#inbox-subscriptions");
    await layout("#inbox-options");
    await page.reload({waitUntil:"domcontentloaded"});
    await check("inbox");
    await visible("#inbox-all[aria-pressed=true]");
    await click("#inbox-close");
    await check("tasks");
    assert.ok(await page.evaluate(()=>{
      const button=document.activeElement, r=button.getBoundingClientRect();
      return button.matches('#nav-toggle,#tabs [aria-pressed="true"]') && r.height && r.top>=0 && r.bottom<=innerHeight;
    }),"mobile return focus must be visible outside the drawer");
    await page.keyboard.press("Tab");
    assert.ok(await page.evaluate(()=>document.activeElement!==document.body &&
      !document.activeElement.closest("dialog,#page-workspace")),"Tab must stay in the visible dashboard");
    await page.setViewportSize(desktop);
    await visible('#nav-panel [data-nav="tasks"]');
    if (await page.getAttribute("#nav-toggle","aria-expanded")==="false") await click("#nav-toggle");
    await check("tasks");
    assert.equal(await page.getAttribute("#nav-toggle","aria-expanded"),"true");
    assert.equal(await page.getAttribute("html","data-theme"),"light");
    await visible("#empty-action");
    await require("./test-runner.cjs")({page,url,snap});
    await require("./test-page-scroll.cjs")({page,url});
    await require("./test-goal-dependencies.cjs")({page,url,snap});
    await require("./test-goal-unicode.cjs")({page,url,snap});
    await require("./test-goal-filters.cjs")({page,url,snap});
    await require("./test-report-paging.cjs")({page,url});
    await require("./test-sidebar.cjs")({page,url,snap});
    assert.deepEqual(writes,[],"page navigation attempted to modify demo data");
  } finally {
    await page.unroute(api,guard);
    await page.setViewportSize(desktop);
  }
  console.log("Workspace pages, history, draft protection and narrow navigation verified");
};
