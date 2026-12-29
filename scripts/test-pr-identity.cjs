"use strict";
const assert=require("node:assert/strict");

// Decorate a single task on the disposable paused controller. Neither
// identity endpoint ever reaches the server or an external provider.
module.exports=async function prIdentityUI({page,url,id,snap=async()=>{}}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  assert.match(id,/^[a-f0-9]{16}$/);
  const repo=await page.evaluate(id=>state.paused && state.mode==="live" && window.pilotIsAdmin() &&
    state.tasks.find(t=>t.id===id)?.repo,id);
  assert.ok(repo);
  const original=page.viewportSize(), task=url+"/api/tasks/"+id, identity=task+"/identity";
  const pull={repo,pr_number:119,branch:"forgepilot/feature/"+id,base:"main",head:"1a".repeat(20)};
  // These two IDs would collapse to the same JS Number.
  const ids={repo_id:"9007199254740992",pr_id:"9007199254740993"};
  const previewBodies=[],confirmBodies=[],unexpected=[];
  let legacy=true,operator=false,restore=false,status="failed";
  const match=u=>u.origin===url && u.pathname.startsWith("/api/");
  const inject=async route=>{
    const req=route.request(),path=req.url();
    if (req.method()==="POST" && path===identity+"/preview") {
      previewBodies.push(req.postDataJSON());
      const n=previewBodies.length, json={...pull,...ids,state:"open",revision:String(n).repeat(64)};
      if (n===1) json.repo_id=9007199254740992;
      if (n===2) json.head="b".repeat(40);
      if (n===3) json.state="closed";
      if (n===4) return route.fulfill({status:503,json:{error:"暂不可用"}});
      if (n===5) json.state="merged";
      return route.fulfill({json});
    }
    if (req.method()==="POST" && path===identity) {
      confirmBodies.push(req.postDataJSON());
      if (confirmBodies.length===1) return route.fulfill({status:409,json:{error:"记录已变化"}});
      legacy=false;
      return route.fulfill({json:{message:"已保存身份"}});
    }
    if (req.method()!=="GET" || path.startsWith(identity)) {
      unexpected.push(path);
      return route.abort();
    }
    if (![task,url+"/api/state?view=summary",url+"/api/access/me"].includes(path)) return route.continue();
    const headers={...req.headers()};
    delete headers["if-none-match"];
    const response=await route.fetch({headers,maxRedirects:0});
    if (response.status()!==200) return route.fulfill({response});
    const json=await response.json();
    if (path===task) Object.assign(json,pull,{pr_identity:legacy?"legacy":"verified",status,
      pr_url:"https://github.com/"+repo+"/pull/119",approval_id:"mock",diff:"+line"});
    else if (path.endsWith("/access/me")) {
      if (operator) json.role="operator";
    } else if (restore) json.restore_required=true;
    await route.fulfill({response,json});
  };
  const refresh=()=>page.evaluate(()=>window.refreshPilot());
  const open=async()=>{
    await page.evaluate(id=>window.openPilotTask(id),id);
    await page.waitForSelector("#pr-identity-note");
  };
  const close=async()=>{
    await page.click("#detail [data-close]");
    await page.waitForSelector("#detail-body .meta",{state:"detached"});
  };
  const layout=async sel=>assert.ok(await page.locator(sel).evaluate(el=>el.scrollWidth<=el.clientWidth+1),"overflow "+sel);
  const verify=async(expected)=>{
    await page.waitForSelector("#pr-identity-preview");
    assert.equal(await page.innerText("#pr-identity-state"),expected);
    assert.equal(await page.innerText("#pr-identity-repo"),repo+" #119");
    assert.equal(await page.innerText("#pr-identity-repo-id"),ids.repo_id);
    assert.equal(await page.innerText("#pr-identity-pr-id"),ids.pr_id);
    for (const k of ["branch","base","head"]) assert.equal(await page.innerText("#pr-identity-"+k),pull[k]);
    assert.ok(!await page.isChecked("#pr-identity-checked") && await page.isDisabled("#pr-identity-confirm"));
    await layout("#pr-identity-dialog .body");
    await layout("#pr-identity-dialog");
  };
  await page.route(match,inject);
  try {
    operator=true;
    await page.reload();
    await page.waitForSelector("#rows .task-link");
    await open();
    assert.match(await page.innerText("#pr-identity-note"),/部署管理员/);
    assert.ok(await page.isHidden("#pr-identity-open"));
    await close();
    operator=false;
    await page.reload();
    await page.waitForSelector("#rows .task-link");
    for (status of ["pr_open","awaiting_approval","queued","failed"]) {
      await open();
      assert.equal(await page.locator("#detail-actions").getByRole("button",{name:/同步 PR|重新执行|批准发布/}).count(),0);
      if (status==="queued") assert.match(await page.innerText("#detail-body"),/等待部署管理员核对/);
      if (status!=="failed") await close();
    }
    assert.equal(previewBodies.length,0);
    await snap("pr-identity-note");
    await page.click("#pr-identity-open");
    for (let i=1;i<=2;i++) {
      await page.waitForSelector("#pr-identity-reload");
      assert.equal(previewBodies.length,i);
      assert.match(await page.innerText("#pr-identity-status"),/不完整|不一致/);
      assert.ok(await page.isHidden("#pr-identity-preview"));
      await page.click("#pr-identity-reload");
    }
    await verify("已关闭");
    await page.check("#pr-identity-checked");
    restore=true;
    await refresh();
    await page.waitForSelector("#pr-identity-dialog[open]",{state:"detached"});
    assert.ok(await page.isHidden("#pr-identity-open"));
    assert.equal(confirmBodies.length,0);
    restore=false;
    await refresh();
    await page.click("#pr-identity-open");
    await page.waitForSelector("#pr-identity-reload");
    assert.match(await page.innerText("#pr-identity-status"),/无法读取/);
    assert.equal(previewBodies.length,4);
    await page.click("#pr-identity-reload");
    await verify("已合并");
    await snap("pr-identity");
    await page.check("#pr-identity-checked");
    await page.click("#pr-identity-confirm");
    await page.waitForSelector("#pr-identity-reload");
    assert.match(await page.innerText("#pr-identity-status"),/变化.*重新预览/);
    assert.ok(await page.isHidden("#pr-identity-preview"));
    assert.equal(previewBodies.length,5);
    assert.deepEqual(confirmBodies,[{revision:"5".repeat(64),confirmed:true}]);
    await page.setViewportSize({width:320,height:720});
    await page.click("#pr-identity-reload");
    await verify("开放中");
    await snap("mobile-pr-identity");
    await page.check("#pr-identity-checked");
    await page.click("#pr-identity-confirm");
    await page.waitForSelector("#pr-identity-verified");
    await layout("#detail-body");
    assert.equal(await page.locator("#pr-identity-open,#pr-identity-note").count(),0);
    assert.equal(await page.locator('#detail-actions [data-action="retry"]').count(),1);
    assert.deepEqual(previewBodies,[{},{},{},{},{},{}]);
    assert.deepEqual(confirmBodies,["5","6"].map(n=>({revision:n.repeat(64),confirmed:true})));
    assert.deepEqual(unexpected,[]);
    await close();
    console.log("Legacy PR identity, exact decimal IDs, admin and restore restrictions, revision conflict and fresh detail verified");
  } finally {
    await page.unroute(match,inject);
    await page.setViewportSize(original);
  }
};
