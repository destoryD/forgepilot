"use strict";
const assert=require("node:assert/strict");

// Hold the local dashboard's repository list and intercept all writes.
module.exports=async function bulkRecovery({page,url}) {
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  const {summary,tag}=await page.evaluate(()=>({summary:state,tag:stateTag}));
  assert.ok(summary.paused && summary.repositories.length);
  const repo=summary.repositories[0], other="team/another", api=url+"/api/**";
  const row='#bulk-rows [data-bulk="repo"]', title='#bulk-rows [data-bulk="title"]';
  const commits=[],checks=[],unexpected=[];
  let repositories=[repo],reads=0,release;
  const limits={...summary.repo_limits,[other]:summary.repo_limits[repo]};
  const conflict=new Promise(resolve=>{release=resolve;});
  const routeAPI=async route=>{
    const req=route.request(), path=req.url().slice(url.length);
    if (req.method()==="GET") {
      if (path!=="/api/state?view=summary") return route.fallback();
      return route.fulfill({headers:{"X-State-Tag":tag,ETag:'"bulk-'+(++reads)+'"'},json:{...summary,repositories,repo_limits:limits}});
    }
    if (req.method()==="POST" && path==="/api/tasks/bulk") {
      commits.push(req.postData());
      if (commits.length!==3) return route.abort("failed");
      await conflict;
      return route.fulfill({status:409,json:{error:"仓库已变化"}});
    }
    if (req.method()==="POST" && path==="/api/tasks/bulk/preview") {
      if (req.postDataJSON().preview_id) {
        checks.push(req.postData());
        if (checks.length===1) return route.fulfill({json:{
          replayed:true,ready:true,created:1,skipped:0,batch_id:"aa".repeat(12),
          items:[{index:1,status:"created",task_id:"ab".repeat(8)}]
        }});
        if (checks.length===3) return route.fulfill({status:403,json:{error:"无权核对"}});
      }
      return route.fulfill({json:{ready:true,preview_id:"a".repeat(64),created:0,creatable:1,
        skipped:0,remaining:20,replayed:false,items:[{index:1,status:"ready"}]}});
    }
    unexpected.push(path);
    return route.abort();
  };
  const refresh=async list=>{
    repositories=list;
    await page.evaluate(()=>window.refreshPilot());
    assert.deepEqual(await page.evaluate(()=>state.repositories),list);
  };
  const submit=async()=>{
    await page.click("#bulk-preview");
    await page.click("#bulk-submit:enabled");
  };
  const lost=async()=>{
    await submit();
    await page.waitForSelector('#bulk-submit:enabled:has-text("用原请求重试")');
    await refresh([]);
    assert.equal(await page.innerText("#bulk-submit"),"仅核对原批次");
    assert.equal(await page.innerText("#bulk-title"),"核对批量结果");
    assert.ok(await page.isHidden("#bulk-tools"));
    assert.ok(await page.isHidden("#bulk-reset"));
    assert.ok(await page.isDisabled("#bulk-reset"));
    assert.ok(await page.isDisabled(title));
  };
  await page.route(api,routeAPI);
  try {
    await refresh([repo]);
    await page.click("#new");
    await page.click("#bulk-open");
    await page.fill(title,"核对已提交批次");
    await lost();
    await page.click("#bulk-back");
    assert.ok(await page.isEnabled("#bulk-open"));
    await page.click("#create footer [data-close]");
    assert.ok(await page.isDisabled("#new"));
    assert.ok(await page.isHidden("#new"));
    assert.ok(await page.evaluate(()=>{
      const b=document.getElementById("bulk-recover").getBoundingClientRect();
      return b.width>0 && b.left>=0 && b.right<=innerWidth && document.documentElement.scrollWidth<=innerWidth;
    }));
    await page.click("#bulk-recover");
    await page.click("#bulk-submit");
    await page.waitForSelector("#bulk-done");
    assert.match(await page.innerText("#bulk-summary"),/已核对原批次/);
    assert.equal(await page.innerText("#bulk-title"),"批量任务回执");
    assert.equal(await page.locator("#bulk-rows [data-task]").count(),1);
    assert.ok(await page.isDisabled("#bulk-reset"));
    await page.click("#bulk-done");
    assert.ok(await page.isHidden("#bulk-recover"));
    delete limits[repo];
    await refresh([]);
    assert.equal(await page.locator("#bulk-rows [data-task]").count(),0);
    assert.equal(await page.locator("#bulk-dialog").textContent(),"");
    limits[repo]=summary.repo_limits[repo];

    // An enabled destination and a valid fresh quote must not convert the
    // pending check into a new write, even if no receipt ever existed.
    await refresh([repo]);
    await page.click("#new");
    await page.click("#bulk-open");
    await page.fill(title,"未送达的批次");
    await lost();
    await refresh([repo]);
    await page.click("#bulk-submit");
    await page.waitForSelector('#bulk-error:has-text("未查到")');
    assert.ok(await page.isDisabled("#bulk-submit"));
    assert.equal(commits.length,2);
    assert.deepEqual(checks,commits);

    // A 409 after a repository change must unlock fresh options, without
    // silently moving the user's draft to a different target.
    const sending=page.waitForRequest(url+"/api/tasks/bulk");
    await submit();
    await sending;
    await refresh([other]);
    release();
    await page.waitForSelector("#bulk-preview:visible");
    assert.equal(await page.inputValue(row),"");
    assert.deepEqual(await page.locator(row+" option").evaluateAll(xs=>xs.map(x=>x.value)),["",other]);
    assert.equal(await page.inputValue(title),"未送达的批次");
    assert.ok(await page.isDisabled("#bulk-preview"));
    await page.selectOption(row,other);
    await lost();
    await page.click("#bulk-submit");
    await page.waitForSelector('#bulk-error:has-text("当前权限")');
    assert.equal(await page.locator("#bulk-rows .bu-row").count(),0);
    assert.ok(await page.isHidden("#bulk-recover"));
    assert.equal(commits.length,4);
    assert.deepEqual(checks,[commits[0],commits[1],commits[3]]);
    assert.deepEqual(unexpected,[]);
    console.log("Read-only batch recovery, changing repositories and revoked access verified");
  } finally {
    release();
    await page.unroute(api,routeAPI);
    await page.reload();
    await page.waitForSelector("#rows .task-link");
  }
};
