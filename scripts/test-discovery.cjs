"use strict";
const assert = require("node:assert/strict");

// Run in the signed-in demo before its first scan. Keep the real submit route
// blocked even if opening the preview or cancelling a dialog regresses.
module.exports = async ({page,url,headers,snap}) => {
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  const snapshot = async () => {
    const res = await fetch(url+"/api/v1/state",{headers,redirect:"error"});
    assert.equal(res.status,200);
    const state = await res.json();
    assert.equal(state.mode,"demo");
    assert.equal(state.tasks?.length ?? 0,0);
    assert.equal(state.today_tasks,0);
    return Object.fromEntries(["repositories","today_tasks","today_prs","daily_limit","pr_limit",
      "budget_usd","spent_usd","reserved_usd","repo_limits","last_scan","running","paused"]
      .map(k=>[k,state[k]]));
  };
  const before = await snapshot();
  const viewport = page.viewportSize();
  const blocked = [], previews = [];
  const isPreview = u => u.origin===url && /^\/api\/(?:v1\/)?scan\/preview$/.test(u.pathname);
  const match = u => u.origin!==url || u.pathname.startsWith("/api/");
  let expected = null;
  const guard = async route => {
    const req = route.request(), u = new URL(req.url());
    if (u.origin===url && !isPreview(u) && ["GET","HEAD"].includes(req.method())) return route.fallback();
    if (isPreview(u) && req.method()==="POST" && !u.search && expected) {
      const {repo,source,fixture} = expected;
      expected = null;
      let body;
      try { body=req.postDataJSON(); } catch { /* Reject invalid requests below. */ }
      if (body?.repo===repo && body?.source===source && Object.keys(body).length===2) {
        if (fixture) return route.fulfill({json:fixture});
        previews.push(body);
        return route.fallback();
      }
    }
    blocked.push(req.method()+" "+(u.origin===url ? u.pathname : "external"));
    return route.fulfill({status:409,json:{error:"Unexpected request during preview test"}});
  };
  const visible = selector => page.locator(selector).waitFor({state:"visible"});
  const click = selector => page.locator(selector).click();
  const discovery = async () => {
    await page.waitForFunction(()=>location.hash==="#/discovery" && document.documentElement.dataset.route==="discovery");
    await visible("#discovery-page[open]");
    await visible('#nav-panel [data-nav="discovery"][aria-current="page"]');
    await visible("#discovery-preview:enabled");
    assert.ok(!await page.isVisible("#task-workspace"));
    assert.ok(!await page.isVisible("#confirm"));
    assert.deepEqual(blocked,[]);
  };
  const tasks = async () => {
    await page.waitForFunction(()=>location.hash==="#/tasks" && document.documentElement.dataset.route==="tasks");
    await visible("#task-workspace #scan:enabled");
    assert.ok(!await page.isVisible("#discovery-page"));
  };
  const empty = async () => {
    await page.locator("#discovery-result").waitFor({state:"hidden"});
    assert.ok(!await page.isVisible("#discovery-submit:enabled"));
  };
  const rows = page.locator("#discovery-list [data-discovery-status]");
  const preview = async (repo,source,fixture=null) => {
    expected={repo,source,fixture};
    const [res] = await Promise.all([
      page.waitForResponse(r=>isPreview(new URL(r.url()))),
      click("#discovery-preview")
    ]);
    assert.deepEqual(blocked,[]);
    assert.equal(res.status(),200);
    const data = await res.json();
    assert.equal(data.mode,"demo");
    assert.equal(data.repo,repo);
    assert.equal(data.source,source);
    assert.equal(data.truncated,false);
    assert.equal(data.scan_limit,3);
    assert.equal(data.remaining,before.daily_limit-before.today_tasks);
    assert.ok(data.items.length>0);
    for (const [status,key] of [["eligible","eligible"],["duplicate","duplicates"],["limit","limited"]]) {
      assert.equal(data[key],data.items.filter(i=>i.status===status).length);
    }
    assert.equal(data.items.length,data.eligible+data.duplicates+data.limited);
    await visible("#discovery-result");
    await rows.first().waitFor();
    assert.deepEqual(await rows.evaluateAll(xs=>xs.map(x=>x.dataset.discoveryStatus).sort()),
      data.items.map(i=>i.status).sort());
    const list = await page.textContent("#discovery-list");
    for (const item of data.items) {
      assert.ok(item.title && list.includes(item.title));
      if (source) assert.equal(item.source,source);
    }
    assert.ok((await page.textContent("#discovery-status")).trim());
    assert.equal(await page.isVisible("#discovery-submit:enabled"),data.eligible>0);
    return data;
  };
  await page.route(match,guard);
  try {
    await click("#scan");
    await visible("#confirm[open] #scan-preview-link");
    await click("#scan-preview-link");
    await discovery();
    await empty();
    const repo = await page.inputValue("#discovery-repo");
    assert.ok(repo && before.repositories.includes(repo));
    assert.equal(await page.inputValue("#discovery-source"),"");
    const all = await preview(repo,"");
    assert.equal(all.eligible,3);
    await snap("discovery");
    for (const width of [375,320]) {
      await page.setViewportSize({width,height:812});
      await page.evaluate(()=>window.scrollTo(0,0));
      for (const selector of ["html","body","#discovery-page","#discovery-result","#discovery-list"]) {
        assert.ok(await page.locator(selector).evaluate(el=> {
          const box=el.getBoundingClientRect();
          return el.scrollWidth<=el.clientWidth+1 && box.left>=-1 && box.right<=innerWidth+1;
        }),selector+" overflows at "+width+"px");
      }
      if (width===375) await snap("mobile-discovery");
    }
    await page.setViewportSize(viewport);
    await click("#discovery-submit");
    await visible("#confirm[open] #confirm-action");
    await click("#confirm footer [data-close]");
    await discovery();
    await page.waitForFunction(()=>document.getElementById("confirm-action").onclick===null);
    await visible("#discovery-result");
    assert.equal(await rows.count(),all.items.length);
    const source = all.items.find(i=>i.status==="eligible").source;
    assert.ok(source);
    await page.selectOption("#discovery-source",source);
    await empty();
    const filtered = await preview(repo,source);
    assert.ok(filtered.eligible>0);
    assert.deepEqual(await snapshot(),before);

    // History and full reload must never replay a POST. Only the next
    // explicit click gets a response, served locally to exercise escaping.
    await click('#nav-panel [data-nav="tasks"]');
    await tasks();
    await page.goBack();
    await discovery();
    await page.reload({waitUntil:"domcontentloaded"});
    await discovery();
    await empty();
    assert.equal(await page.inputValue("#discovery-source"),"");
    const title = '<b data-discovery-mark>示例 & 名称</b>';
    await preview(repo,"",{...all,eligible:0,duplicates:1,limited:0,
      items:[{...all.items[0],title,status:"duplicate",selectable:false}]});
    assert.equal(await page.locator("#discovery-list [data-discovery-mark]").count(),0);
    await click("#discovery-close");
    await tasks();
    assert.deepEqual(await snapshot(),before);
    assert.deepEqual(previews,[{repo,source:""},{repo,source}]);
    assert.deepEqual(blocked,[]);
  } finally {
    await page.setViewportSize(viewport);
    await page.unroute(match,guard);
  }
  console.log("Discovery preview, isolated confirmation, history and narrow layouts verified");
};
