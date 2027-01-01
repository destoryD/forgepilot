"use strict";
const assert=require("node:assert/strict");

// Reproduce a retained task in a disabled repository on liveCatalog's
// paused controller. No write (including a scan or preview) reaches it.
module.exports=async function taskScope({page,url,id,snap=async()=>{}}) {
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  assert.ok(await page.evaluate(()=>state.mode==="live" && state.paused && window.pilotIsAdmin()));
  const {summary,task,actor,tag}=await page.evaluate(async id=>({
    summary:state,task:await window.pilotAPI("tasks/"+id),actor:await window.pilotAPI("access/me"),tag:stateTag
  }),id);
  const old=summary.tasks.find(t=>t.id===id).repo, b="team/checkout", c="team/catalog";
  const desktop=page.viewportSize(), api=url+"/api/**";
  const scans=[],tasks=[],previews=[],discovery=[],labelChanges=[],unexpected=[];
  let repositories=[b,c],scanners=["todo","missing_test"],restricted=false,demo=false,reads=0;
  let changeDuringScan, listFixture;
  const inject=async route=>{
    const req=route.request(), path=req.url().slice(url.length);
    if (req.method()==="GET") {
      if (path==="/api/tasks/"+id) {
        return route.fulfill({headers:{"X-State-Tag":tag,ETag:'"scope-detail-'+(listFixture?.at(-1)?.status || "real")+'"'},
          json:listFixture?.length?{...task,...listFixture.at(-1)}:task});
      }
      if (path==="/api/state?view=summary") {
        return route.fulfill({headers:{"X-State-Tag":tag,ETag:'"scope-'+(++reads)+'"'},
          json:{...summary,tasks:listFixture || summary.tasks,repositories,scanners,mode:demo?"demo":"live"}});
      }
      if (path==="/api/access/me" && restricted) {
        return route.fulfill({json:{...actor,role:"operator",scope:"selected",repositories:[old,b,c]}});
      }
      return route.fallback();
    }
    if (req.method()==="POST" && path==="/api/tasks/"+id+"/labels" && listFixture?.at(-1)?.id===id) {
      const {labels}=req.postDataJSON();
      labelChanges.push(labels);
      listFixture.at(-1).labels=labels;
      return route.fulfill({json:{message:"标签已保存"}});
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
  const board=()=>page.waitForFunction(()=>location.hash==="#/tasks" &&
    document.documentElement.dataset.route==="tasks" && !document.getElementById("task-workspace").hidden &&
    !document.querySelector("#task-detail-page[open],#detail[open]"));
  const roundTrip=async back=>{
    const row='#rows tr[data-id="'+id+'"]';
    if (back==="browser") {
      await page.click(row+" .task-id-link");
    } else {
      await page.click(row+" .task-link");
      await page.click("#detail:modal #detail-page-open");
    }
    await page.waitForFunction(id=>location.hash==="#/tasks/"+id &&
      document.documentElement.dataset.route==="tasks/"+id &&
      document.querySelector("#task-detail-page[open] #detail-body .ref")?.textContent===id,id);
    if (back==="browser") await page.goBack();
    else await page.click("#task-page-back");
    // A history traversal changes the address before the list is restored.
    await board();
    await page.waitForSelector(row+" .task-link");
    assert.equal(await page.inputValue("#repo-filter"),old,back+" lost the task's repository filter");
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
  const missing=async (kind,name)=>{
    const selector="#"+kind+"-filter";
    await page.waitForSelector("#task-filter-reselect:focus");
    assert.ok(await page.isHidden("#filters"));
    assert.equal(await page.innerText("#task-filter-warning"),"原"+name+"不可用，请重新选择");
    assert.equal(await page.getAttribute("#task-filter-reselect","aria-describedby"),"task-filter-warning");
    assert.equal(await page.inputValue(selector),"?");
    assert.equal(await page.locator(selector+" option:checked:disabled").count(),1);
    assert.equal(await page.locator("#rows .task-link").count(),0);
    assert.ok(await page.locator("#rows").evaluate(el=>el.scrollWidth<=el.clientWidth+1));
    await page.locator("#task-filter-warning").evaluate(el=>el.scrollIntoView({block:"center"}));
    await snap(kind==="label"?"mobile-task-filter-warning":"task-filter-warning");
    await page.locator("#task-filter-reselect").press("Enter");
    assert.equal(await page.getAttribute("#toggle-filters","aria-expanded"),"true");
    assert.ok(await page.locator(selector).evaluate(el=>el===document.activeElement));
  };
  const labelReturn=async(sample,row)=>{
    const status="failed", query="保留标签范围";
    repositories=[b,old,c];
    listFixture=[
      {...sample,status,title:query+" 对照",id:"f".repeat(16),labels:["Other"]},
      {...sample,status,title:query+" 待审",labels:["Release"]},
    ];
    await refresh();
    await page.evaluate(()=>window.ForgeNavigation.open("failed"));
    await filter(old);
    await page.fill("#query",query);
    await page.selectOption("#label-filter","Release");
    await page.click("#toggle-filters");
    const edit=async text=>{
      await page.click(row);
      await page.click("#task-labels-edit");
      await page.fill("#task-labels-input",text);
      await page.click("#task-labels-save");
      await page.waitForSelector("#task-labels-dialog",{state:"hidden"});
      await page.waitForFunction(expected=>state.tasks.at(-1).labels[0]===expected,text || undefined);
      await page.click("#task-page-back");
      await page.waitForSelector("#task-workspace");
    };
    await edit("release");
    assert.equal(await page.inputValue("#label-filter"),"release");
    assert.equal(await page.locator("#rows .task-link").count(),1);
    await page.setViewportSize({width:320,height:740});
    await edit("");
    assert.deepEqual(labelChanges,[["release"],[]]);
    await missing("label","标签");
    await snap("mobile-task-label-reselect");
    await refresh();
    assert.equal(await page.inputValue("#label-filter"),"?");
    assert.equal(await page.inputValue("#repo-filter"),old);
    assert.equal(await page.inputValue("#query"),query);
    await page.selectOption("#label-filter","Other");
    assert.equal(await page.locator("#label-filter option:disabled").count(),0);
    assert.equal(await page.locator("#rows .task-link").count(),1);
    assert.equal(await page.innerText("#rows .task-link"),query+" 对照");
    listFixture[0].labels=[];
    await refresh();
    await page.click("#empty-action");
    assert.ok(await page.isHidden("#task-filter-warning"));
    assert.equal(await page.inputValue("#label-filter"),"");
    assert.equal(await page.locator("#rows .task-link").count(),2);
    assert.ok(await page.locator("#toggle-filters").evaluate(el=>el===document.activeElement));
    assert.equal(await page.evaluate(()=>location.hash),"#/failed");
    await page.setViewportSize(desktop);
    repositories=[b,c];
  };
  const listReturn=async()=>{
    const sample=summary.tasks.find(t=>t.id===id);
    const query="核对列表位置", row='#rows tr[data-id="'+id+'"] .task-id-link';
    // Put a real, readable task on page two. The other rows never receive
    // a detail request. No search or repository text goes into history.
    for (const [route,status,label] of [["approvals","awaiting_approval","待审批"],["failed","failed","失败任务"]]) {
      listFixture=Array.from({length:11},(_,i)=>({...sample,title:query+" "+i,status,
        id:i===10?id:"f".repeat(15)+i.toString(16)}));
      await refresh();
      await page.evaluate(route=>window.ForgeNavigation.open(route),route);
      await page.waitForURL(url+"/#/"+route);
      await filter(old);
      await page.fill("#query",query);
      await page.click("#next");
      assert.equal(await page.innerText("#page"),"2 / 2");
      if (route==="failed") await page.setViewportSize({width:320,height:740});
      await page.click(row);
      await page.waitForSelector("#task-detail-page[open] .meta");
      assert.equal(await page.innerText("#task-page-back"),"返回"+label);
      await snap(route==="failed"?"mobile-task-return-failed":"task-return-approval");
      assert.ok(await page.evaluate(()=>{
        const back=document.getElementById("task-page-back").getBoundingClientRect();
        const copy=document.getElementById("detail-copy-link").getBoundingClientRect();
        return document.documentElement.scrollWidth<=innerWidth &&
          [back,copy].every(r=>r.left>=0 && r.width>0 && r.right<=innerWidth && r.height>0) &&
          (copy.right<=back.left || back.right<=copy.left || back.bottom<=copy.top || copy.bottom<=back.top);
      }),"Task navigation must fit without overlap at "+route);
      if (route==="approvals") {
        await page.click("#task-open-logs");
        await page.waitForSelector("#logs-dialog[open]");
        assert.equal(await page.inputValue("#logs-task"),id);
        await page.goBack();
        await page.waitForSelector("#task-detail-page[open] .meta");
        assert.equal(await page.innerText("#task-page-back"),"返回"+label,"Lost list after visiting task logs");
        await page.click("#task-page-back");
      } else await page.goBack();
      await page.waitForFunction(route=>document.documentElement.dataset.route===route &&
        location.hash==="#/"+route && !document.getElementById("task-workspace").hidden,route);
      assert.equal(await page.inputValue("#query"),query);
      assert.equal(await page.inputValue("#repo-filter"),old);
      assert.equal(await page.innerText("#page"),"2 / 2");
      assert.ok(await page.locator(row).evaluate(el=>document.activeElement===el));
      const history=await page.evaluate(()=>JSON.stringify(window.history.state));
      assert.ok(!history.includes(query) && !history.includes(old));
      if (route==="failed") {
        await page.goForward();
        await page.waitForSelector("#task-detail-page[open] .meta");
        assert.equal(await page.innerText("#task-page-back"),"返回"+label);
        await page.click("#task-page-back");
        await page.waitForFunction(()=>document.documentElement.dataset.route==="failed");
        assert.equal(await page.inputValue("#repo-filter"),old);
        assert.equal(await page.innerText("#page"),"2 / 2");
        await page.setViewportSize(desktop);
      }
    }
    await labelReturn(sample,row);
    // Choosing another menu intentionally opens its own list.
    await page.evaluate(()=>window.ForgeNavigation.open("tasks"));
    await board();
    assert.equal(await page.inputValue("#query"),"");
    assert.equal(await page.inputValue("#repo-filter"),"");
    listFixture=undefined;
    await refresh();
    await filter(old);
    await page.click("#toggle-filters");
    await page.click(row);
    await page.waitForSelector("#task-detail-page[open] .meta");
    listFixture=[];
    await refresh();
    await page.click("#task-page-back");
    await board();
    await missing("repo","仓库");
    assert.equal(await page.locator("#repo-filter option:checked:disabled").count(),1);
    assert.ok(!(await page.innerText("#repo-filter")).includes(old));
    await page.click("#scan");
    await held();
    await page.click("#confirm footer [data-close]");
    await page.click("#new");
    assert.equal(await page.inputValue("#repo"),"");
    await page.click("#bulk-open");
    assert.equal(await page.inputValue('#bulk-rows [data-bulk="repo"]'),"");
    assert.ok(await page.isDisabled("#bulk-preview"));
    await page.click("#bulk-back");
    await page.click("#create footer [data-close]");
    await page.click("#reset");
    assert.equal(await page.inputValue("#repo-filter"),"");
    assert.equal(await page.locator("#repo-filter option:disabled").count(),0);
    listFixture=undefined;
    await refresh();
    console.log("Task return preserved pagination, status, focus and filters, including removal while reading");
  };
  const rejected=async()=>{
    await page.waitForFunction(()=>!mutating && !document.getElementById("scan").disabled);
    assert.match(await page.innerText("#toast"),/范围已变化.*未启动扫描.*刷新.*重新选择/);
    assert.deepEqual(await page.evaluate(()=>[state.repositories,state.scanners]),[repositories,scanners]);
  };
  await page.route(api,inject);
  try {
    await reload();
    await board();
    await listReturn();
    await filter(old);
    await roundTrip("browser");
    await page.click("#scan");
    await held();
    await page.click("#confirm footer [data-close]");

    // The same retained task can be viewed before and after re-enabling
    // its repository. Neither return path should silently select all.
    repositories=[b,old,c];
    await refresh();
    for (const back of ["browser","button"]) {
      await roundTrip(back);
      await page.click("#scan");
      assert.equal(await page.inputValue("#scan-repo"),old);
      assert.ok(await page.isEnabled("#confirm-action"));
      await page.click("#confirm footer [data-close]");
    }
    repositories=[b,c];
    await refresh();
    await roundTrip("button");
    await page.click("#scan");
    await held();
    assert.deepEqual([scans,discovery,tasks],[[],[],[]]);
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
    assert.equal(await page.inputValue("#repo-filter"),"","Ordinary creation should still reset the list");

    // A copy submitted from the routed page must clear the form only.
    repositories=[b,old,c];
    await refresh();
    // The full recovery scenario supplies a cancelled task, and the
    // isolated intake check uses one still waiting in the queue.
    assert.ok(["queued","cancelled"].includes(task.status));
    const sourceTab=task.status==="queued" ? "queue" : "ended";
    await page.evaluate(tab=>window.ForgeNavigation.open(tab),sourceTab);
    await page.waitForURL(url+"/#/"+sourceTab);
    await filter(old);
    await page.fill("#query",id);
    await page.click('#rows tr[data-id="'+id+'"] .task-id-link');
    await page.click("#task-copy");
    await page.fill("#title","分开处理任务");
    await page.fill("#description","仅验证列表");
    await page.click("#submit");
    await page.waitForSelector("#create",{state:"hidden"});
    await page.waitForFunction(()=>!mutating);
    assert.deepEqual(tasks,[{repo:c,title,description:""},{repo:old,title:"分开处理任务",description:"仅验证列表"}]);
    await page.click("#detail-actions button:last-child");
    await page.waitForFunction(tab=>document.documentElement.dataset.route===tab,sourceTab);
    assert.equal(await page.inputValue("#repo-filter"),old,"Copying a task cleared the repository filter");
    assert.equal(await page.inputValue("#query"),id);
    assert.equal(await page.locator('#tabs [aria-pressed="true"]').evaluate(tab=>tab.firstChild.textContent),
      sourceTab==="queue"?"排队中":"已结束");
    await page.click("#scan");
    assert.equal(await page.inputValue("#scan-repo"),old);
    await page.click("#confirm footer [data-close]");
    // A quick-view copy closes its drawer before submitting. It must keep
    // the same list, including non-default sorting and a later page.
    const sample=summary.tasks.find(t=>t.id===id), query="速览保留位置";
    listFixture=Array.from({length:11},(_,i)=>({...sample,title:query+" "+i,labels:["QA"],
      id:i===10?id:"e".repeat(15)+i.toString(16)}));
    await refresh();
    await page.fill("#query",query);
    await page.selectOption("#sort","updated_at");
    await page.selectOption("#label-filter","QA");
    await page.click("#next");
    await page.click('#rows tr[data-id="'+id+'"] .task-link');
    await page.click("#detail:modal #task-copy");
    await page.fill("#title","速览独立副本");
    await page.fill("#description","仅核对筛选");
    await page.click("#submit");
    await page.waitForSelector("#create",{state:"hidden"});
    await page.waitForSelector("#new:enabled");
    assert.equal(tasks.length,3);
    assert.deepEqual(tasks.at(-1),{repo:old,title:"速览独立副本",description:"仅核对筛选"});
    assert.equal(await page.inputValue("#query"),query);
    assert.equal(await page.inputValue("#sort"),"updated_at");
    assert.equal(await page.inputValue("#label-filter"),"QA");
    assert.equal(await page.inputValue("#repo-filter"),old);
    assert.equal(await page.innerText("#page"),"2 / 2");
    assert.equal(await page.evaluate(()=>location.hash),"#/"+sourceTab);
    await page.click("#scan");
    assert.equal(await page.inputValue("#scan-repo"),old);
    await page.click("#confirm footer [data-close]");
    listFixture=undefined;
    await page.evaluate(()=>window.ForgeNavigation.open("tasks"));
    await board();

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
