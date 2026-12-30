"use strict";
const assert=require("node:assert/strict");

// Reproduce a retained task in a disabled repository on liveCatalog's
// paused controller. No write (including a scan or preview) reaches it.
module.exports=async function taskScope({page,url,id,snap=async()=>{}}) {
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  assert.ok(await page.evaluate(()=>state.mode==="live" && state.paused && window.pilotIsAdmin()));
  const {summary,actor,tag}=await page.evaluate(async()=>({
    summary:state,actor:await window.pilotAPI("access/me"),tag:stateTag
  }));
  const old=summary.tasks.find(t=>t.id===id).repo, b="team/checkout", c="team/catalog";
  const desktop=page.viewportSize(), api=url+"/api/**";
  const scans=[],tasks=[],previews=[],discovery=[],unexpected=[];
  let repositories=[b,c],scanners=["todo","missing_test"],restricted=false,demo=false,reads=0;
  let changeDuringScan;
  const inject=async route=>{
    const req=route.request(), path=req.url().slice(url.length);
    if (req.method()==="GET") {
      if (path==="/api/state?view=summary") {
        return route.fulfill({headers:{"X-State-Tag":tag,ETag:'"scope-'+(++reads)+'"'},
          json:{...summary,repositories,scanners,mode:demo?"demo":"live"}});
      }
      if (path==="/api/access/me" && restricted) {
        return route.fulfill({json:{...actor,role:"operator",scope:"selected",repositories:[old,b,c]}});
      }
      return route.fallback();
    }
    if (req.method()==="POST" && (path==="/api/scan" || path==="/api/tasks")) {
      (path==="/api/scan" ? scans : tasks).push(req.postDataJSON());
      if (path==="/api/scan" && changeDuringScan) {
        changeDuringScan();
        changeDuringScan=undefined;
        // Match a stable reason even if a future server localizes its message.
        return route.fulfill({status:409,headers:{"X-Scan-Scope":"changed"},json:{code:"conflict",error:"Scan scope changed"}});
      }
      return route.fulfill({json:{message:"已核对目标仓库"}});
    }
    if (req.method()==="POST" && path==="/api/scan/preview") {
      const scope=req.postDataJSON();
      discovery.push(scope);
      return route.fulfill({json:{...scope,mode:"live",preview_id:"a".repeat(64),eligible:1,duplicates:0,
        limited:0,remaining:20,scan_limit:10,truncated:false,
        items:[{source:"todo",status:"eligible",title:"补充结算校验",selectable:true}]}});
    }
    if (req.method()==="POST" && path==="/api/tasks/bulk/preview") {
      previews.push(req.postDataJSON().items);
      return route.fulfill({status:409,json:{error:"仅验证预览范围"}});
    }
    unexpected.push(path);
    return route.abort();
  };
  const reload=async()=>{
    await page.reload();
    await page.waitForSelector("#rows .task-link");
  };
  const filter=async repo=>{
    if (await page.isHidden("#repo-filter")) await page.click("#toggle-filters");
    await page.selectOption("#repo-filter",repo);
  };
  const refresh=async()=>{
    await page.evaluate(()=>window.refreshPilot());
    assert.deepEqual(await page.evaluate(()=>[state.repositories,state.scanners]),[repositories,scanners]);
  };
  const held=async()=>{
    assert.ok(await page.isVisible("#confirm[open] #scan-warning"));
    for (const key of ["confirm-action","scan-preview-link"]) {
      assert.ok(await page.isDisabled("#"+key));
      await page.evaluate(key=>document.getElementById(key).onclick(),key);
      assert.ok(await page.isVisible("#confirm[open]"));
    }
  };
  const confirm=async(repo,source)=>{
    assert.equal(await page.inputValue("#scan-repo"),repo);
    assert.equal(await page.inputValue("#scan-source"),source);
    const before=scans.length;
    const expected={repo,source};
    if (!demo) expected.expected_scope={repositories:repo?[repo]:repositories,sources:source?[source]:scanners};
    await page.click("#confirm-action");
    await page.waitForSelector("#scan:enabled");
    assert.deepEqual(scans.slice(before),[expected]);
  };
  const rejected=async()=>{
    await page.waitForFunction(()=>!mutating && !document.getElementById("scan").disabled);
    assert.match(await page.innerText("#toast"),/范围已变化.*未启动扫描.*刷新.*重新选择/);
    assert.deepEqual(await page.evaluate(()=>[state.repositories,state.scanners]),[repositories,scanners]);
  };
  await page.route(api,inject);
  try {
    await reload();
    await filter(old);
    await page.click("#scan");
    await held();
    await snap("scan-reselect");
    await page.selectOption("#scan-repo",b);
    await page.selectOption("#scan-source","todo");
    await page.click("#scan-preview-link");
    await page.waitForSelector("#discovery-page[open]");
    assert.equal(await page.inputValue("#discovery-repo"),b);
    assert.equal(await page.inputValue("#discovery-source"),"todo");
    await page.click("#discovery-preview");
    await page.waitForSelector("#discovery-submit:enabled");
    assert.deepEqual(discovery,[{repo:b,source:"todo"}]);
    await page.click("#discovery-submit");
    changeDuringScan=()=>{repositories=[c];scanners=["missing_test"];};
    await page.click("#confirm-action");
    await rejected();
    assert.deepEqual(scans,[{repo:b,source:"todo",expected_scope:{repositories:[b],sources:["todo"]}}]);
    assert.ok(await page.isHidden("#discovery-result"));
    assert.ok(await page.isDisabled("#discovery-preview"));
    await page.selectOption("#discovery-repo",c);
    assert.ok(await page.isDisabled("#discovery-preview"));
    await page.selectOption("#discovery-source","missing_test");
    assert.ok(await page.isEnabled("#discovery-preview"));
    await page.click("#discovery-close");
    await page.waitForSelector("#task-workspace");

    // A valid explicit target survives unrelated changes. Removing that
    // choice must never turn it into an implicit all-repository scan.
    repositories=[b,c];
    scanners=["todo","missing_test"];
    await refresh();
    await filter(b);
    await page.click("#scan");
    assert.equal(await page.inputValue("#scan-repo"),b);
    await page.selectOption("#scan-source","todo");
    repositories=[b];
    scanners=["todo"];
    await refresh();
    assert.ok(await page.isEnabled("#confirm-action"));
    assert.equal(await page.inputValue("#scan-repo"),b);
    assert.equal(await page.inputValue("#scan-source"),"todo");
    repositories=[c];
    await refresh();
    await held();
    await page.selectOption("#scan-repo",c);
    scanners=["missing_test"];
    await refresh();
    await held();
    await page.selectOption("#scan-source","missing_test");
    assert.equal(scans.length,1);
    await confirm(c,"missing_test");

    // The empty filter still defaults to all. Adding new targets or
    // sources to an open confirmation requires an explicit choice again.
    await filter("");
    await page.click("#scan");
    await refresh();
    assert.equal(await page.inputValue("#scan-repo"),"");
    assert.equal(await page.inputValue("#scan-source"),"");
    assert.ok(await page.isEnabled("#confirm-action"));
    repositories=[b,c];
    scanners=["todo","missing_test"];
    await refresh();
    await held();
    await page.selectOption("#scan-repo","");
    await held();
    await page.selectOption("#scan-source","");
    // A change after the last refresh must be rejected server-side. The
    // refreshed choices need a new confirmation, without an automatic retry.
    changeDuringScan=()=>{repositories=[b,c,"team/shipping"];scanners=["todo","missing_test","fixme"];};
    await confirm("","");
    await rejected();
    await page.click("#scan");
    await held();
    await page.selectOption("#scan-repo","");
    await held();
    await page.selectOption("#scan-source","");
    await confirm("","");

    // A pristine batch opened earlier under a different filter must not
    // seed a newly untargeted form. Edited drafts keep their own choices.
    await filter(b);
    await page.click("#new");
    assert.equal(await page.inputValue("#repo"),b);
    await page.click("#bulk-open");
    const row='#bulk-rows [data-bulk="repo"]';
    assert.equal(await page.inputValue(row),b);
    await page.click("#bulk-back");
    await page.click("#create footer [data-close]");
    await filter(old);
    await page.click("#new");
    const title="核对结算流程";
    await page.fill("#title",title);
    assert.equal(await page.inputValue("#repo"),"");
    assert.ok(await page.isDisabled("#submit"));
    await page.click("#bulk-open");
    assert.equal(await page.inputValue(row),"");
    assert.ok(await page.isDisabled("#bulk-preview"));
    await page.selectOption(row,c);
    await page.click("#bulk-back");
    await page.click("#bulk-open");
    assert.equal(await page.inputValue(row),c);
    await page.fill('#bulk-rows [data-bulk="title"]',"复核价格");
    await page.click("#bulk-preview");
    await page.waitForSelector("#bulk-error");
    assert.deepEqual(previews,[[{repo:c,title:"复核价格"}]]);
    await page.click("#bulk-back");
    assert.equal(await page.inputValue("#title"),title);
    assert.equal(await page.inputValue("#repo"),"");
    await page.selectOption("#repo",b);
    await page.click("#create footer [data-close]");
    await filter(c);
    await page.click("#new");
    assert.equal(await page.inputValue("#repo"),b);
    await page.click("#bulk-open");
    assert.equal(await page.inputValue(row),c);
    repositories=[c];
    await refresh();
    await page.click("#bulk-back");
    assert.equal(await page.inputValue("#repo"),"");
    assert.ok(await page.isDisabled("#submit"));
    await page.selectOption("#repo",c);
    await page.click("#submit");
    await page.waitForSelector("#create",{state:"hidden"});
    await page.waitForSelector("#new:enabled");
    assert.deepEqual(tasks,[{repo:c,title,description:""}]);

    repositories=[b,c];
    restricted=true;
    await reload();
    await filter(old);
    await page.setViewportSize({width:320,height:740});
    await page.evaluate(()=>document.documentElement.dataset.theme="dark");
    await page.click("#scan");
    await held();
    assert.equal(await page.locator('#scan-repo option[value=""]:enabled').count(),0);
    assert.ok(await page.locator("#confirm .body").evaluate(el=>el.scrollWidth<=el.clientWidth+1));
    await snap("mobile-dark-scan-reselect");
    await page.selectOption("#scan-repo",b);
    await confirm(b,"");
    await page.click("#scan");
    assert.equal(await page.inputValue("#scan-repo"),b);
    await page.click("#confirm footer [data-close]");
    await page.setViewportSize(desktop);
    restricted=false;
    demo=true;
    await reload();
    await page.click("#scan");
    assert.ok(await page.isHidden("#scan-repos"));
    assert.ok(await page.isEnabled("#confirm-action"));
    await confirm("","");
    assert.equal(scans.length,6);
    assert.deepEqual(unexpected,[]);
    console.log("Inactive filters, live scan scope changes, scoped operators and task drafts verified");
  } finally {
    await page.unroute(api,inject);
    await page.setViewportSize(desktop);
    await page.goto(url+"/#/tasks");
    await reload();
  }
};
