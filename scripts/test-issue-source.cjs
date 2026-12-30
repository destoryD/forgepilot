"use strict";
const assert=require("node:assert/strict");

// Project only local GET responses. Never follow the rendered GitHub link.
module.exports=async function issueSource({page,url,id,snap=async()=>{}}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  assert.match(id,/^[0-9a-f]{16}$/);
  assert.ok(await page.evaluate(()=>state.paused && state.mode==="live"));
  await page.click("#settings-open");
  await page.click("#pref-tab-scan");
  const label="#pref-issue_label";
  const prior=await page.inputValue(label);
  await page.fill(label,"label,other");
  await page.waitForSelector('#pref-issue_label[aria-invalid="true"]');
  assert.match(await page.innerText("#pref-error-issue_label"),/单个 Issue 标签/);
  await page.fill(label,prior);
  await page.waitForSelector('#pref-issue_label[aria-invalid="false"]');
  await page.keyboard.press("Escape");
  await page.waitForSelector("#settings[open]",{state:"detached"});
  const original=page.viewportSize(),panel="#issue-source",link=panel+" a",unexpected=[];
  const projection={source:"issue",issue_guard:"preflight",issue_number:317,
    title:"为结账超时补充重试提示",repo:"demo/sample",pr_number:0,pr_url:"",
    issue_url:"https://example.invalid/other",publication_stage:"",journal_digest:""};
  const endpoint=url+"/api/tasks/"+id,identity=url+"/api/access/me";
  let extra={},viewer=false;
  const match=u=>u.origin!==url || u.pathname.startsWith("/api/");
  const inject=async route=>{
    const req=route.request();
    if (new URL(req.url()).origin!==url || req.method()!=="GET") {
      unexpected.push(req.url());
      return route.abort();
    }
    if (req.url()!==endpoint && !(viewer && req.url()===identity)) return route.continue();
    const headers={...req.headers()};
    delete headers["if-none-match"];
    const response=await route.fetch({headers,maxRedirects:0});
    if (response.status()!==200) return route.fulfill({response});
    const json=await response.json();
    if (req.url()===endpoint) Object.assign(json,projection,extra);
    else Object.assign(json,{role:"viewer",name:"只读测试"});
    await route.fulfill({response,json});
  };
  const open=async(patch={})=>{
    extra=patch;
    await page.evaluate(id=>window.openPilotTask(id),id);
    await page.waitForSelector("#detail-body .meta");
  };
  const close=async()=>{
    await page.click("#detail [data-close]");
    await page.waitForSelector("#detail-body .meta",{state:"detached"});
  };
  const layout=async()=>{
    for (const selector of ["#detail-body",panel,panel+">div"]) {
      assert.ok(await page.locator(selector).evaluate(el=>el.scrollWidth<=el.clientWidth+1),"overflow "+selector);
    }
  };
  await page.route(match,inject);
  try {
    for (const patch of [{issue_guard:undefined},{issue_guard:"unknown"},{source:"manual"},
      {issue_number:0},{issue_number:-1},{issue_number:"317"},{issue_number:1.5},{issue_number:Number.MAX_SAFE_INTEGER+1},
      {repo:"demo/.."},{repo:"demo/other?x"},{repo:"demo/<b>"},{pr_number:99},{publication_stage:"ready"},{journal_digest:"saved"}]) {
      await open(patch);
      assert.equal(await page.locator(panel).count(),0);
      await close();
    }
    for (const stage of ["ref","create","patch"]) {
      await open({publication_stage:stage,journal_digest:"saved",issue_guard:undefined});
      const note=await page.innerText("#publication-note");
      if (stage==="ref") assert.match(note,/推送分支.*创建或更新 PR.*复核 Issue 授权.*不会自动撤回/);
      else {
        assert.match(note,/只会查询.*不会重发/);
        assert.doesNotMatch(note,/复核 Issue 授权/);
      }
      assert.equal(await page.locator(panel).count(),0);
      await close();
    }
    await open();
    await page.waitForSelector("#detail-body .meta + "+panel);
    assert.equal(await page.getAttribute(link,"href"),"https://github.com/demo/sample/issues/317");
    assert.equal(await page.getAttribute(link,"target"),"_blank");
    assert.equal(await page.getAttribute(link,"rel"),"noopener noreferrer");
    assert.equal(await page.getAttribute(link,"referrerpolicy"),"no-referrer");
    const text=await page.innerText(panel);
    assert.match(text,/Issue #317/);
    assert.match(text,/付费模型前.*原任务标题.*截取的正文.*当前要求的标签/);
    assert.match(text,/关闭.*标签被移除.*内容有变.*停止自动执行/);
    assert.match(text,/推送分支.*创建或更新 PR.*分别复核来源/);
    assert.match(text,/不会访问 GitHub/);
    assert.doesNotMatch(text,/已核对|已复查|已验证|状态正常/);
    await page.focus(link);
    await layout();
    await snap("issue-source");
    await close();
    // Project the read-only role in the client without changing any grant.
    viewer=true;
    await page.reload();
    await page.waitForSelector("#rows .task-link");
    assert.ok(await page.evaluate(()=>accessRole==="viewer" && !window.pilotCanOperate()));
    await page.setViewportSize({width:320,height:700});
    await open({issue_number:Number.MAX_SAFE_INTEGER});
    assert.equal(await page.getAttribute(link,"href"),"https://github.com/demo/sample/issues/9007199254740991");
    await layout();
    await close();
    await page.setViewportSize({width:375,height:812});
    await open();
    await page.evaluate(async()=>{
      document.documentElement.dataset.theme="dark";
      await new Promise(requestAnimationFrame);
      await Promise.all(document.getAnimations().filter(a=>a instanceof CSSTransition).map(a=>a.finished.catch(()=>{})));
    });
    await page.locator(panel).scrollIntoViewIfNeeded();
    await layout();
    await snap("mobile-issue-source");
    await close();
    assert.deepEqual(unexpected,[]);
    console.log("Issue fee preflight notice, missing projections, safe link, viewer and narrow dark layout verified");
  } finally {
    await page.unroute(match,inject);
    await page.setViewportSize(original);
    await page.reload();
    await page.waitForSelector("#rows .task-link");
  }
};
