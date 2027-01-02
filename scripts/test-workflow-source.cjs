"use strict";
const assert=require("node:assert/strict");

// Start in the saved demo workflow with the existing security reviewer.
// Use the real preview endpoint except for an old server ignoring the scope.
module.exports=async function workflowSource({page,url,snap}) {
  const endpoint=url+"/api/workflows/preview",size=page.viewportSize();
  const template="dependencies",names=["依赖维护 · 分析","依赖维护 · 复核"];
  const only=page.locator("#wt-source-only"),apply=page.locator("#wt-apply");
  const repoOnly=page.locator("#wt-repo-only");
  const result=page.locator("#wt-result"),note=page.locator("#wt-scope-note");
  const writes=[];
  const record=req=>{
    if(req.method()==="POST" && req.url()!==endpoint) writes.push(req.url());
  };
  const cleared=async()=>{
    assert.ok(await result.isHidden() && await apply.isHidden());
    assert.equal(await page.textContent("#wt-json"),"");
  };
  const trial=async(id,source,scope,outcome=200)=>{
    const pending=page.waitForResponse(r=>r.url()===endpoint && r.request().method()==="POST");
    await page.click("#wt-preview");
    const response=await pending,request=response.request().postDataJSON();
    assert.equal(request.template,id);
    assert.equal(request.source,source);
    assert.equal(request.repo,await page.inputValue("#wt-repo"));
    assert.equal(request.template_scope,scope);
    assert.equal(response.status(),outcome==="legacy"?200:outcome);
    const data=await response.json();
    if(outcome!==200) {
      await page.waitForSelector("#wt-status.wt-warn");
      await cleared();
      return data;
    }
    assert.equal(data.template_scope,request.template_scope);
    assert.equal(data.revision,request.revision);
    assert.equal(data.template,id);
    assert.equal(data.source,source);
    assert.equal(data.repo,request.repo);
    await result.waitFor();
    return data;
  };
  const checkRoles=(data,expected)=>{
    for(const phase of [data.first,data.repair]) {
      const list=phase.waves.flatMap(w=>w.roles.map(r=>r.name));
      assert.deepEqual(list.filter(n=>names.includes(n)),expected);
    }
  };
  page.on("request",record);
  try {
    assert.ok(await page.isDisabled("#pref-save"));
    await page.selectOption("#wt-template","");
    await page.selectOption("#wt-source","issue");
    assert.ok(await only.isHidden());
    assert.ok(await repoOnly.isHidden());
    const original=await trial("","issue");
    assert.ok(await apply.isHidden());
    checkRoles(original,[]);
    const existing=original.agents.specialists;
    assert.ok(existing.some(s=>s.name==="安全合规审查"));

    await page.selectOption("#wt-template",template);
    await cleared();
    assert.ok(await only.isVisible() && !await only.isChecked());
    assert.ok(await repoOnly.isVisible() && !await repoOnly.isChecked());
    const global=await trial(template,"issue");
    assert.equal(global.template_scope,undefined);
    assert.match(global.agents.main.prompt,/\[ForgePilot\/dependencies\/writer\]/);
    assert.match(global.agents.reviewer.prompt,/\[ForgePilot\/dependencies\/reviewer\]/);
    assert.deepEqual(global.agents.specialists.slice(existing.length).map(s=>[s.name,s.sources,s.repositories]),
      names.map(n=>[n,undefined,undefined]));
    assert.ok(await apply.isVisible());
    await only.check();
    await cleared();
    for(const phrase of ["所有仓库","GitHub Issue","不改动固定角色"]) assert.ok((await note.innerText()).includes(phrase));

    // A 200 response containing the global team cannot authorize a scoped
    // edit, even if the server echoes the requested scope.
    for(const reply of [global,{...global,template_scope:"source"}]) {
      const legacy=route=>route.fulfill({json:reply});
      await page.route(endpoint,legacy);
      try {
        assert.deepEqual(await trial(template,"issue","source","legacy"),reply);
        assert.match(await page.innerText("#wt-status"),/服务端版本/);
        assert.ok(await page.isDisabled("#pref-save"));
      } finally {await page.unroute(endpoint,legacy);}
    }

    const scoped=await trial(template,"issue","source");
    assert.equal(scoped.template_scope,"source");
    const added=scoped.agents.specialists.slice(existing.length);
    assert.deepEqual(added.map(s=>[s.name,s.stage,s.enabled,s.sources]),[
      [names[0],"plan",true,["issue"]],[names[1],"review",true,["issue"]]
    ]);
    assert.ok(added.every(s=>!Object.hasOwn(s,"repositories")));
    assert.deepEqual(scoped.agents,{...original.agents,specialists:[...existing,...added]});
    assert.deepEqual(JSON.parse(await page.textContent("#wt-json")),scoped.agents);
    checkRoles(scoped,names);
    assert.ok(await apply.isVisible() && await page.isDisabled("#pref-save"));
    for(const width of [1360,320]) {
      await page.setViewportSize({width,height:width===320?720:880});
      await note.evaluate(el=>el.scrollIntoView({block:"center"}));
      assert.ok(await page.locator("#wt-source").evaluate(el=>el.clientWidth>=145),
        "source label must fit GitHub Issue at "+width);
      for(const css of ["html","#pref-editor","#pref-templates","#wt-result","#wt-graph"]) {
        assert.ok(await page.locator(css).evaluate(el=>el.clientWidth>0 && el.scrollWidth<=el.clientWidth+1),
          css+" overflow at "+width);
      }
      await snap((width===320?"mobile-":"")+"workflow-source");
    }
    await page.setViewportSize(size);
    await page.selectOption("#wt-source","manual");
    await cleared();
    await page.selectOption("#wt-source","issue");
    await only.check();
    await trial(template,"issue","source");
    // Reverting an edit in a different settings tab must not reactivate
    // the previous quote, even if its inputs now look identical.
    await page.click("#pref-tab-policy");
    const approval=page.locator('[name="require_approval"]');
    await approval.check();
    await approval.uncheck();
    await page.click("#pref-tab-workflow");
    await cleared();
    assert.ok(await page.isDisabled("#pref-save"));
    await trial(template,"issue","source");
    await apply.click();
    const copy=await page.innerText("#pref-prompt-copy");
    for(const phrase of ["所有仓库","GitHub Issue","不改动固定角色"]) assert.ok(copy.includes(phrase));
    await page.click("#pref-accept");
    await cleared();
    assert.ok(await only.isHidden() && !await only.isChecked());
    assert.ok(await page.isEnabled("#pref-save"));
    const draft=await trial("","issue");
    assert.deepEqual(draft.agents,scoped.agents);
    checkRoles(draft,names);
    await page.selectOption("#wt-source","manual");
    const manual=await trial("","manual");
    checkRoles(manual,[]);
    assert.match(await page.innerText("#wt-graph"),/安全合规审查/);

    // A different source must not silently broaden an existing template.
    await page.selectOption("#wt-template",template);
    await only.check();
    await trial(template,"manual","source",409);
    assert.match(await page.innerText("#wt-status"),/来源/);
    await page.selectOption("#wt-source","issue");
    await only.check();
    const repeat=await trial(template,"issue","source");
    assert.deepEqual(repeat.changes,[]);
    assert.deepEqual(repeat.agents,scoped.agents);
    assert.ok(await apply.isHidden());
    await page.click("#pref-discard");
    await page.click("#pref-accept");
    await page.waitForSelector("#wt-preview:enabled");
    assert.ok(await page.isDisabled("#pref-save"));
    assert.deepEqual((await trial("","manual")).agents,original.agents);
    // A single deployed repository is still an explicit scope. A release
    // adds only its reviewer and applies across sources within that repo.
    await page.selectOption("#wt-template","release");
    await repoOnly.check();
    const release=await trial("release","manual","repo");
    const reviewer=release.agents.specialists.at(-1);
    assert.deepEqual(release.agents,{...original.agents,specialists:[...existing,reviewer]});
    assert.deepEqual([reviewer.name,reviewer.stage,reviewer.enabled,reviewer.repositories,reviewer.sources],
      ["发布前独立补丁复核","review",true,[original.repo],undefined]);
    assert.match(reviewer.prompt,/\[ForgePilot\/release\/review\]/);
    await apply.click();
    assert.ok((await page.innerText("#pref-prompt-copy")).includes(original.repo));
    await page.click("#pref-accept");
    await cleared();
    assert.ok(await repoOnly.isHidden() && !await repoOnly.isChecked());
    await page.selectOption("#wt-source","issue");
    const across=await trial("","issue");
    assert.deepEqual(across.agents,release.agents);
    for(const phase of [across.first,across.repair]) {
      assert.ok(phase.waves.some(w=>w.roles.some(r=>r.name===reviewer.name)));
    }
    await page.click("#pref-discard");
    await page.click("#pref-accept");
    await page.waitForSelector("#wt-preview:enabled");
    assert.ok(await page.isDisabled("#pref-save"));
    assert.deepEqual((await trial("","manual")).agents,original.agents);
    assert.deepEqual(writes,[]);
    console.log("Workflow source scope, legacy response, draft isolation and conflicting reapplication verified");
  } finally {
    page.off("request",record);
    await page.setViewportSize(size);
  }
};
