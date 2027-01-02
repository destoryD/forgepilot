"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");

// Keep multi-repository fixtures in the browser. Only the isolated demo's
// own repository is used for the save, scope change and reset.
module.exports=async ({page,url,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  const viewport=page.viewportSize(),desktop={width:1360,height:880};
  const root=page.locator("#pref-agents"),wizard=page.locator("#setup-agents");
  const repo="demo/checkout",other="demo/inventory",added="demo/storefront",renamed="demo/inventory-v2";
  const custom=editor=>editor.locator('[data-role="specialist"]');
  const mode=card=>card.locator('[data-orch="repo-mode"]');
  const find=(card,name)=>card.locator('[data-orch="repo"][value="'+name+'"]');
  const route=editor=>editor.locator("[data-route-repo]");
  const phases=async (editor,expected)=>{
    for(const phase of ["first","repair"]) {
      const nodes=editor.locator('[data-route-phase="'+phase+'"] [data-route-role="specialist"]');
      assert.deepEqual(await nodes.evaluateAll(xs=>xs.map(n=>+n.dataset.roleIndex)),expected,phase);
    }
  };
  const add=async (editor,name)=>{
    await editor.locator('[data-action="add"]').click();
    const card=custom(editor).last();
    await card.locator('[data-key="name"]').fill(name);
  };
  const download=async editor=>{
    const button=editor.locator('[data-rl="export"]');
    if(await button.isHidden()) await editor.locator(".role-library > summary").click();
    page.once("dialog",d=>d.accept());
    const [file]=await Promise.all([page.waitForEvent("download"),button.click()]);
    return JSON.parse(fs.readFileSync(await file.path(),"utf8"));
  };
  const upload=async (editor,data)=>{
    const note=editor.locator('[data-rl="notice"]');
    const old=await note.evaluateHandle(n=>n.firstChild);
    await editor.locator('[data-rl="import"]').setInputFiles({
      name:"repos.json",mimeType:"application/json",buffer:Buffer.from(JSON.stringify(data))
    });
    await page.waitForFunction(n=>!n.isConnected,old);
    await old.dispose();
    return note.textContent();
  };
  const endpoint=url+"/api/workflows/preview";
  const trial=async status=>{
    const [r]=await Promise.all([page.waitForResponse(endpoint),page.click("#wt-preview")]);
    assert.equal(r.status(),status);
    assert.deepEqual(r.request().postDataJSON().values.agents.specialists[0].repositories,[repo]);
    return r.json();
  };
  const writes=[];
  const guard=r=>{if(r.method()==="POST" && r.url()!==endpoint) writes.push(new URL(r.url()).pathname);};
  page.on("request",guard);
  try {
    await page.setViewportSize(desktop);
    assert.equal(await custom(root).count(),0);
    assert.equal(await route(root).inputValue(),repo);
    assert.ok(await page.isDisabled("#pref-discard"));
    await add(root,"范围分析");
    const parent=custom(root).first(),child=custom(root).nth(1);
    await mode(parent).selectOption("selected");
    assert.equal(await mode(parent).getAttribute("aria-invalid"),"true");
    await find(parent,repo).check();
    await parent.locator(".orch-sources summary").click();
    await parent.locator('[data-orch="source"][value="issue"]').check();
    await phases(root,[]);
    await root.locator("[data-route-source]").selectOption("issue");
    await phases(root,[0]);
    await parent.locator('[data-rl="duplicate"]').click();
    assert.ok(await find(child,repo).isChecked());
    await child.locator('[data-key="enabled"]').check();
    await child.locator('[data-orch="parallel"]').check();
    const edge=child.locator('[data-orch="depends"][value="范围分析"]');
    const advice=child.locator('[data-orch="advice-source"][value="范围分析"]');
    await edge.check();
    await child.locator('[data-orch="advice-mode"]').selectOption("selected");
    await advice.check();
    await phases(root,[0,1]);
    // Explicitly selecting every current repo is narrower than unrestricted.
    await mode(child).selectOption("all");
    for(const input of [edge,advice]) assert.equal(await input.getAttribute("aria-invalid"),"true");
    assert.match(await child.locator(".ag-error").innerText(),/仓库/);
    await mode(child).selectOption("selected");
    for(const input of [edge,advice]) assert.equal(await input.getAttribute("aria-invalid"),null);
    const file=await download(root);
    assert.deepEqual(file.agents.specialists.map(s=>s.repositories),[[repo],[repo]]);
    for(const repositories of [null,[],[repo,repo],[repo.toUpperCase()],[other],repo,undefined]) {
      const invalid=structuredClone(file);
      invalid.agents.specialists[1].repositories=repositories;
      assert.match(await upload(root,invalid),/仓库/);
      assert.ok(await find(child,repo).isChecked());
    }
    page.once("dialog",d=>d.accept());
    assert.match(await upload(root,file),/已导入/);
    assert.deepEqual(await download(root),file);

    await page.click("#pref-tab-workflow");
    await page.selectOption("#wt-template","dependencies");
    await page.selectOption("#wt-source","issue");
    const result=await trial(200);
    await page.waitForSelector("#wt-result");
    const legacy=structuredClone(result);
    delete legacy.agents.specialists[0].repositories;
    const drop=intercept=>intercept.fulfill({json:legacy});
    await page.route(endpoint,drop);
    try {
      await trial(200);
      await page.locator("#wt-status").filter({hasText:/仓库/}).waitFor();
      assert.ok(await page.isHidden("#wt-apply"));
    } finally {await page.unroute(endpoint,drop);}
    await trial(200);
    await page.click("#wt-apply");
    await page.click("#pref-accept");
    await page.click("#pref-tab-agents");
    assert.deepEqual((await download(root)).agents.specialists.map(s=>s.repositories),[[repo],[repo],undefined,undefined]);
    const marked=custom(root).nth(2);
    await marked.locator(".ag-fold").click();
    await mode(marked).selectOption("selected");
    await find(marked,repo).check();
    await page.click("#pref-tab-workflow");
    await page.selectOption("#wt-template","dependencies");
    assert.match((await trial(409)).error,/仓库/);
    assert.ok(await page.isHidden("#wt-apply"));
    await page.click("#pref-discard");
    await page.click("#pref-accept");

    await page.click("#pref-tab-deploy");
    await page.click("#pref-wizard");
    const rows=page.locator(".setup-repo");
    const fillRepo=async name=>{
      if(name!==repo) await page.click("#setup-add-repo");
      await rows.last().locator('[name="name"]').fill(name);
      await rows.last().locator('[name="paths"]').fill("internal/");
    };
    await fillRepo(repo);
    await fillRepo(other);
    await page.click("#setup-next");
    await page.click("#setup-agents-panel > summary");
    await add(wizard,"库存复核");
    const role=custom(wizard).first(),search=role.locator('[data-orch="repo-search"]');
    await role.locator('[data-key="stage"]').selectOption("review");
    await mode(role).selectOption("selected");
    await search.fill("INVENT");
    assert.equal(await find(role,repo).count(),0);
    await find(role,other).check();
    await phases(wizard,[]);
    await route(wizard).selectOption(other);
    await phases(wizard,[0]);
    await wizard.locator('[data-route-view="review"]').click();
    await phases(wizard,[0]);
    await search.fill("");
    await find(role,repo).check();
    const multi=await download(wizard);
    assert.deepEqual(multi.agents.specialists[0].repositories,[other,repo]);
    page.once("dialog",d=>d.accept());
    assert.match(await upload(wizard,multi),/已导入/);
    assert.deepEqual(await download(wizard),multi);
    await role.locator(".ag-fold").click();
    await page.click("#setup-back");
    await fillRepo(added);
    await page.click("#setup-next");
    await route(wizard).selectOption(added);
    await phases(wizard,[]);
    assert.ok(!await find(role,added).isChecked());
    await page.click("#setup-back");
    await rows.nth(1).locator('[name="name"]').fill(renamed);
    await page.click("#setup-next");
    assert.equal(await mode(role).getAttribute("aria-invalid"),"true");
    assert.ok(await find(role,other).isChecked());
    assert.ok(!await find(role,renamed).isChecked());
    // The stale option is removed immediately, so no unchecked DOM node remains.
    await find(role,other).click();
    assert.equal(await find(role,other).count(),0);
    assert.equal(await mode(role).getAttribute("aria-invalid"),null);
    assert.ok(await find(role,repo).isChecked());
    await find(role,renamed).check();
    assert.equal(await mode(role).getAttribute("aria-invalid"),null);
    assert.deepEqual((await download(wizard)).agents.specialists[0].repositories,[repo,renamed]);
    for(const width of [1360,320]) {
      await page.setViewportSize({width,height:width===320?740:880});
      await role.locator(".orch-repos").evaluate(n=>n.scrollIntoView({block:"center",behavior:"instant"}));
      for(const panel of [wizard,role,role.locator(".orch-repos"),wizard.locator(".orch-filters")])
        assert.ok(await panel.evaluate(n=>n.clientWidth>0 && n.scrollWidth<=n.clientWidth+1),"overflow at "+width);
      await snap((width===320?"mobile-":"")+"specialist-repositories");
    }
    page.once("dialog",d=>d.accept());
    await page.click("#setup-close");
    await page.waitForSelector("#setup-wizard",{state:"detached"});
    await page.setViewportSize(desktop);
    await page.click("#pref-tab-agents");
    assert.equal(await custom(root).count(),0);
    assert.ok(await page.isDisabled("#pref-save"));
    assert.deepEqual(writes,[]);

    // Put an exact match after two full windows of similar names. Mount the
    // real editor separately so these names cannot enter the settings draft.
    const exact="sample/review",picked=["sample/review-03","sample/review-64",exact];
    await root.evaluate((node,exact)=>{
      const box=document.createElement("div");
      box.id="test-many-repos";
      box.addEventListener("input",e=>e.stopPropagation());
      node.before(box);
      const repositories=Array.from({length:85},(_,i)=>({name:exact+"-"+String(i).padStart(2,"0")}));
      repositories.push({name:exact});
      window.ForgeAgents.mount(box,{},()=>{},{config:()=>({mode:"demo",repositories})});
    },exact);
    const many=page.locator("#test-many-repos");
    try {
      await add(many,"多仓核对");
      const card=custom(many).first(),query=card.locator('[data-orch="repo-search"]');
      const more=card.locator('[data-orch="repo-more"]'),options=card.locator('[data-orch="repo"]');
      await mode(card).selectOption("selected");
      assert.equal(await options.count(),40);
      assert.equal(await find(card,exact).count(),0);
      await find(card,picked[0]).check();
      await more.click();
      assert.ok(await find(card,picked[0]).isChecked());
      await find(card,picked[1]).check();
      await more.click();
      assert.equal(await options.count(),86);
      assert.ok(await more.isHidden());
      await query.fill(exact.toUpperCase());
      assert.ok(await more.isVisible());
      assert.equal(await options.first().inputValue(),exact);
      await find(card,exact).check();
      await query.fill("absent");
      assert.equal(await options.count(),0);
      assert.deepEqual((await download(many)).agents.specialists[0].repositories,picked);
      await query.fill("");
      await card.locator('[data-orch="repo-only"]').check();
      assert.deepEqual(await options.evaluateAll(xs=>xs.map(x=>x.checked && x.value)),picked);
    } finally {await many.evaluate(n=>n.remove());}
    assert.ok(await page.isDisabled("#pref-save"));
    assert.deepEqual(writes,[]);

    const load=()=>page.evaluate(()=>window.pilotAPI("settings"));
    const before=await load();
    assert.equal(before.config.mode,"demo");
    assert.ok(!before.overrides?.length);
    const saveCount=()=>writes.filter(path=>path==="/api/settings").length;
    const settings=async (button,method="POST",suffix="")=>{
      const [res]=await Promise.all([
        page.waitForResponse(r=>r.url()===url+"/api/settings"+suffix && r.request().method()===method),
        page.click(button)
      ]);
      assert.equal(res.status(),200);
      await page.waitForSelector("#pref-editor:enabled");
      return res;
    };
    await add(root,"单仓核对");
    const scoped=custom(root).first();
    await mode(scoped).selectOption("selected");
    await find(scoped,repo).check();
    await settings("#pref-save");
    const stored=await (await settings("#pref-reload","GET")).json();
    assert.equal(stored.config.agents.specialists.length,1);
    assert.deepEqual(stored.config.agents.specialists[0].repositories,[repo]);
    if(await mode(scoped).isHidden()) await scoped.locator(".ag-fold").click();
    assert.equal(await mode(scoped).inputValue(),"selected");
    assert.ok(await find(scoped,repo).isChecked());
    await mode(scoped).selectOption("all");
    const unrestricted=structuredClone(stored.config.agents);
    delete unrestricted.specialists[0].repositories;
    const review=async ()=>{
      const response=await settings("#pref-save","POST","/impact");
      const impact=await response.json(),draft=response.request().postDataJSON();
      assert.deepEqual(draft,{revision:stored.revision,values:{agents:unrestricted}});
      assert.equal(impact.role_scope_changes,1);
      assert.match(impact.review_guard,/^[0-9a-f]{64}$/);
      const warning=page.locator("#pref-prompt[open] #pref-role-scope-impact");
      await warning.waitFor();
      assert.match(await warning.innerText(),/1 个已限定仓库的子 Agent/);
      assert.match(await warning.innerText(),/新增的仓库/);
      assert.equal(saveCount(),1);
      return {...draft,confirm_role_scopes:true,review_guard:impact.review_guard};
    };
    await review();
    await page.click("#pref-back");
    await page.waitForSelector("#pref-prompt",{state:"hidden"});
    const canceled=await load();
    assert.equal(canceled.revision,stored.revision);
    assert.deepEqual(canceled.config,stored.config);
    assert.equal(saveCount(),1);
    assert.equal(await mode(scoped).inputValue(),"all");
    const expected=await review();
    const confirmed=await settings("#pref-accept");
    assert.deepEqual(confirmed.request().postDataJSON(),expected);
    assert.equal(saveCount(),2);
    assert.deepEqual((await load()).config.agents,unrestricted);

    await page.click("#pref-tab-history");
    await page.click("#pref-reset");
    await settings("#pref-accept");
    const restored=await load();
    assert.deepEqual(restored.config,before.config);
    assert.ok(!restored.overrides?.length);
    await page.click("#pref-tab-agents");
    assert.equal(await custom(root).count(),0);
    assert.ok(await page.isDisabled("#pref-save"));
  } finally {
    page.off("request",guard);
    await page.setViewportSize(viewport);
  }
  console.log("Specialist repository search, links, templates, deployment edits and confirmed scope changes verified");
};
