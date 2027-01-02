"use strict";
const assert=require("node:assert/strict");

// Use the paused, two-repository control plane after the prompt library test.
// Preview real unsaved edits. A bad reply must never replace that draft.
module.exports=async ({page,url,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  const viewport=page.viewportSize(),desktop={width:1360,height:880};
  const endpoint=url+"/api/workflows/preview",api=url+"/api/**",unexpected=[];
  const guard=route=>{
    const req=route.request();
    if(req.method()==="GET" || req.method()==="POST" && req.url()===endpoint) return route.fallback();
    unexpected.push(req.method()+" "+req.url());
    return route.fulfill({status:409,json:{error:"意外写入"}});
  };
  const wt=id=>page.locator("#wt-"+id),apply=wt("apply");
  const template="dependencies",names=["依赖维护 · 分析","依赖维护 · 复核"];
  const cleared=async()=>{
    assert.ok(await wt("result").isHidden() && await apply.isHidden());
    for(const id of ["changes","graph","json"]) assert.equal(await wt(id).textContent(),"");
  };
  const trial=async(repo,scope,source="issue",status=200)=>{
    const [response]=await Promise.all([page.waitForResponse(endpoint),wt("preview").click()]);
    const req=response.request(),body=req.postDataJSON();
    assert.equal(req.method(),"POST");
    assert.deepEqual([body.repo,body.source,body.template,body.template_scope],
      [repo,source,scope?template:"",scope]);
    assert.equal(response.status(),status==="invalid"?200:status);
    const result=await response.json();
    if(status!==200) {
      await page.waitForSelector("#wt-status.wt-warn");
      assert.match(await wt("status").innerText(),status==="invalid"?/服务端版本/:/仓库/);
      await cleared();
      return;
    }
    for(const key of ["revision","repo","source","template","template_scope"]) assert.equal(result[key],body[key],key);
    await wt("result").waitFor();
    return result;
  };
  const phases=(result,active)=>{
    for(const id of ["first","repair","review_first","review_repair"]) {
      const found=result[id].waves.flatMap(w=>w.roles.map(r=>r.name)).filter(name=>names.includes(name));
      assert.deepEqual(found,!active?[]:id.startsWith("review_")?[names[1]]:names,id);
    }
  };
  const scope=async()=>{
    await wt("repo-only").check();
    await wt("source-only").check();
  };
  await page.route(api,guard);
  try {
    await page.setViewportSize(desktop);
    await page.click("#settings-open");
    await page.click("#pref-tab-workflow");
    await page.waitForSelector("#wt-preview:enabled");
    const [one,two]=await wt("repo").locator("option").evaluateAll(xs=>xs.map(x=>x.value));
    assert.ok(one && two && one!==two);
    await wt("source").selectOption("issue");
    const original=await trial(one);
    assert.equal(original.mode,"live");
    assert.ok(original.agents.main.prompt_template);
    const base=original.agents.specialists;
    const checkTeam=(res,sources)=>{
      const added=res.agents.specialists.slice(base.length);
      assert.deepEqual(res.agents,{...original.agents,specialists:[...base,...added]});
      assert.deepEqual(added.map(s=>[s.name,s.stage,s.enabled,s.repositories,s.sources]),
        names.map((name,i)=>[name,i?"review":"plan",true,[res.repo],sources]));
      for(const s of added) assert.ok(s.prompt.includes("[ForgePilot/dependencies/"+s.stage+"]"));
      phases(res,true);
    };
    await wt("template").selectOption(template);
    await wt("repo-only").check();
    checkTeam(await trial(one,"repo"));
    await wt("source-only").check();
    await cleared();
    const first=await trial(one,"repo_source");
    checkTeam(first,["issue"]);
    await wt("repo").selectOption(two);
    await cleared();
    const second=await trial(two,"repo_source");
    checkTeam(second,["issue"]);
    for(const id of ["scope-note","changes"]) {
      const text=await wt(id).innerText();
      assert.ok(text.includes(two) && text.includes("GitHub Issue") && !text.includes(one));
    }
    for(const width of [1360,320]) {
      await page.setViewportSize({width,height:width===320?740:880});
      await wt("scope").evaluate(n=>n.scrollIntoView({block:"center",behavior:"instant"}));
      for(const css of ["#pref-editor","#pref-templates","#wt-scope","#wt-changes","#wt-result","#wt-graph"]) {
        assert.ok(await page.locator(css).evaluate(n=>n.clientWidth>0 && n.scrollWidth<=n.clientWidth+1),
          css+" overflow at "+width);
      }
      await snap((width===320?"mobile-":"")+"workflow-repositories");
    }
    await page.setViewportSize(desktop);

    // Switching away and back invalidates the in-flight quotation even if
    // the same inputs are once again visible when the response arrives.
    let release;
    const held=new Promise(resolve=>{release=resolve;});
    const delayed=async route=>{await held;await route.fulfill({json:second});};
    await page.route(endpoint,delayed);
    try {
      const arrived=page.waitForResponse(endpoint);
      await Promise.all([page.waitForRequest(endpoint),wt("preview").click()]);
      assert.ok(await wt("preview").isDisabled());
      await wt("repo").selectOption(one);
      await wt("repo").selectOption(two);
      release();
      await (await arrived).finished();
      await page.evaluate(()=>new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))));
      await cleared();
      assert.ok(await wt("preview").isEnabled());
    } finally {release();await page.unroute(endpoint,delayed);}

    // Check metadata independently of the actual restrictions. Even a
    // correct echo cannot make an unscoped or broadened role safe to apply.
    const changed=edit=>{
      const copy=structuredClone(second);
      edit(copy.agents.specialists.at(-1),copy.agents);
      return copy;
    };
    for(const json of [
      {...second,template_scope:undefined},{...second,revision:"old"},{...second,repo:one},
      {...second,source:"manual"},{...second,template:"release"},
      changed(role=>delete role.repositories),changed(role=>delete role.sources),
      changed(role=>role.repositories.push(one)),changed(role=>role.sources.push("manual")),
      changed((_,agents)=>{agents.main.prompt="不应替换固定指令";})
    ]) {
      const wrong=route=>route.fulfill({json});
      await page.route(endpoint,wrong);
      try {await trial(two,"repo_source","issue","invalid");}
      finally {await page.unroute(endpoint,wrong);}
      assert.ok(await page.isDisabled("#pref-save"));
    }
    const combined=await trial(two,"repo_source");
    assert.deepEqual(combined.agents,second.agents);
    await apply.click();
    const copy=await page.innerText("#pref-prompt-copy");
    assert.ok(copy.includes(two) && copy.includes("GitHub Issue") && !copy.includes(one));
    await page.click("#pref-back");
    assert.ok(await page.isDisabled("#pref-save"));
    await apply.click();
    await page.click("#pref-accept");
    await cleared();
    for(const key of ["repo-only","source-only"]) assert.ok(await wt(key).isHidden() && !await wt(key).isChecked());
    assert.ok(await page.isEnabled("#pref-save"));
    for(const [repo,source] of [[two,"issue"],[two,"manual"],[one,"issue"]]) {
      await wt("repo").selectOption(repo);
      await wt("source").selectOption(source);
      const draft=await trial(repo,undefined,source);
      assert.deepEqual(draft.agents,combined.agents);
      phases(draft,repo===two && source==="issue");
    }
    await wt("template").selectOption(template);
    await scope();
    await trial(one,"repo_source","issue",409);
    await wt("repo").selectOption(two);
    const again=await trial(two,"repo_source");
    assert.deepEqual(again.changes,[]);
    assert.deepEqual(again.agents,combined.agents);
    assert.ok(await apply.isHidden());

    // The same marked role can be re-enabled without appending duplicates
    // or disturbing existing prompt template references.
    await page.click("#pref-tab-agents");
    const enabled=page.locator('#pref-agents [data-role="specialist"] [data-key="enabled"]').nth(base.length);
    await enabled.uncheck();
    await page.click("#pref-tab-workflow");
    await cleared();
    const reactivated=await trial(two,"repo_source");
    assert.equal(reactivated.changes.length,1);
    assert.ok(reactivated.changes[0].includes(names[0]));
    assert.deepEqual(reactivated.agents,combined.agents);
    await apply.click();
    await page.click("#pref-accept");
    assert.ok(await enabled.isChecked());
    assert.deepEqual((await trial(two)).agents,combined.agents);
    await page.click("#pref-discard");
    await page.click("#pref-accept");
    await page.waitForSelector("#wt-preview:enabled");
    assert.ok(await page.isDisabled("#pref-save"));
    assert.deepEqual((await trial(one,undefined,"manual")).agents,original.agents);
    await page.click("#pref-close");
    await page.waitForSelector("#task-workspace");
  } finally {
    await page.unroute(api,guard);
    await page.setViewportSize(viewport);
  }
  assert.deepEqual(unexpected,[]);
  console.log("Workflow repository scopes, combined filters, mismatched previews and draft-only application verified");
};
