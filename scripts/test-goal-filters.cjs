// Exercise only the visible goal projection in the isolated, signed-in demo.
"use strict";
const assert = require("node:assert/strict");

module.exports = async ({page,url,snap})=>{
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  assert.equal(await page.evaluate(()=>state.mode),"demo");
  const viewport=page.viewportSize(), api=url+"/api/**", writes=[];
  const shop="demo/checkout", ledger="demo/ledger", old="demo/retired";
  const id=n=>n.toString(16).padStart(16,"0");
  const step=(n,title,status,milestone)=>({
    id:id(n),title,status,milestone,completed:status==="pr_open",waiting:false,
    blocked:status==="failed",blocked_by:status==="failed"?[1]:undefined,archived:false,prioritized:false
  });
  const goal=(n,repo,title,steps)=>({
    id:id(100+n),repo,title,base:"main",disabled:repo===old,created_at:"2026-12-01T12:00:00Z",
    completed:steps.filter(s=>s.completed).length,blocked:steps.filter(s=>s.blocked).length,
    waiting:0,cost_usd:0,steps
  });
  const checkout=goal(1,shop,"结算流程验收",[step(1,"更新入口","pr_open"),step(2,"核对折扣","queued")]);
  const blocked=goal(2,ledger,"月末对账",[step(3,"补齐退款明细","failed","联调 📦")]);
  const done=goal(3,shop,"收据归档",[step(4,"验证打印","pr_open","联调 📦")]);
  // A visible historical repository is not necessarily available for creation.
  const retired=goal(4,old,"旧版迁移",[step(5,"导出快照","pr_open")]);
  const goals=[checkout,blocked,done,retired];
  const many=Array.from({length:43},(_,i)=>goal(i+7,shop,"验收任务 "+(i+1),[step(i+15,"步骤 "+(i+1),"queued")]));
  let hidden=false, failed=false, source=goals;
  const boardURL=url+"/api/goals?view=summary";
  let hold;
  const fixtures=async route=>{
    const request=route.request(), path=new URL(request.url()).pathname;
    if (!["GET","HEAD"].includes(request.method())) {
      writes.push(request.method()+" "+path);
      return route.fulfill({status:409,json:{error:"Unexpected write during goal filtering"}});
    }
    if (!/^\/api\/(?:v1\/)?goals$/.test(path)) return route.fallback();
    const focus=new URL(request.url()).searchParams.get("focus");
    assert.equal(request.url(),boardURL+(focus?"&focus="+focus:""));
    if (failed) return route.fulfill({status:503,json:{error:"正在恢复"}});
    const etag='"board-'+(source===goals?"basic":source.length)+"-"+hidden+"-"+focus+'"';
    const headers={"ETag":etag,"X-State-Tag":"goal-filter-fixture"};
    if (request.headers()["if-none-match"]===etag) return route.fulfill({status:304,headers});
    const projected=source.map(g=>hidden && g===blocked ? {...g,disabled:true,base:"",
      title:"旧目标 · 路径范围已变更",steps:[step(3,"历史任务已隐藏","failed")]} : g);
    const current=projected.find(g=>g.id===focus) || projected[0];
    const cards=projected.map(g=>projected.length<=20 || g===current ? g : {
      id:g.id,repo:g.repo,title:g.title,completed:g.completed,blocked:g.blocked,summary:true,
      steps:g.steps.map(({title,milestone})=>({title,milestone}))
    });
    if (hold?.id===focus) await hold.ready;
    return route.fulfill({headers,json:{mode:"demo",remaining:7,max_tasks:24,paused:false,storage_fault:false,
      repositories:[shop,ledger],goals:cards}});
  };
  const query=page.locator("#goal-filter-query"), repo=page.locator("#goal-filter-repo");
  const status=page.locator("#goal-filter-state"), count=page.locator("#goal-filter-count");
  const results=async(...expected)=>{
    const ids=expected.map(g=>g.id).sort();
    await page.waitForFunction(ids=>{
      const rows=[...document.querySelectorAll("[data-goal-id]")].filter(b=>b.getClientRects().length);
      return rows.length===ids.length && rows.every(b=>ids.includes(b.dataset.goalId));
    },ids);
    assert.deepEqual(await page.locator("[data-goal-id]:visible").evaluateAll(rows=>rows.map(b=>b.dataset.goalId).sort()),ids);
    assert.ok((await count.innerText()).match(/\d+/g)?.includes(String(ids.length)),"incorrect goal match count");
    if (!ids.length) return assert.ok(await page.isHidden("#goal-selected"));
    const selected=await page.locator('[data-goal-id][aria-pressed="true"]:visible').getAttribute("data-goal-id");
    assert.equal(await page.innerText("#goal-selected-title"),expected.find(g=>g.id===selected)?.title);
  };
  const layout=async()=>{
    for (const selector of ["html","#goals-dialog","#goal-filters","#goal-filter-reset","#goal-filter-count"]) {
      assert.ok(await page.locator(selector).evaluate(el=>{
        const box=el.getBoundingClientRect();
        return box.width>0 && box.left>=-1 && box.right<=innerWidth+1 && el.scrollWidth<=el.clientWidth+1;
      }),selector+" overflow");
    }
  };
  const reset=async()=>{
    await page.click("#goal-filter-reset");
    await results(...goals);
    for (const field of [query,repo,status]) assert.equal(await field.inputValue(),"");
  };
  await page.route(api,fixtures);
  try {
    await page.setViewportSize({width:1360,height:880});
    await page.click('#nav-panel [data-nav="goals"]');
    await page.locator("#goal-filters").waitFor();
    await results(...goals);
    await query.fill("流程验收");
    await results(checkout);
    await query.fill("demo/ledger");
    await results(blocked);
    await query.fill("退款明细");
    await results(blocked);
    // A refresh may withdraw task details. Do not retain an old search hit.
    hidden=true;
    await page.click("#goal-refresh");
    await results();
    assert.equal(await query.inputValue(),"退款明细");
    hidden=false;
    await page.click("#goal-refresh");
    await results(blocked);
    await query.fill("联调 📦");
    await results(blocked,done);
    const selected=await page.locator("#goal-selected").elementHandle();
    await page.waitForResponse(r=>r.url()===boardURL && r.status()===304,{timeout:10000});
    await page.locator("#goal-refresh:enabled").waitFor();
    assert.ok(await selected.evaluate(el=>el.isConnected),"unchanged poll replaced the goal");
    await selected.dispose();
    assert.ok(await query.evaluate(el=>document.activeElement===el),"poll took focus");
    await layout();
    await snap("goal-filters");
    await query.fill("");
    await status.selectOption("active");
    await results(checkout,blocked);
    await status.selectOption("blocked");
    await results(blocked);
    await status.selectOption("done");
    await results(done,retired);
    await repo.selectOption(old);
    await results(retired);
    await reset();
    await page.setViewportSize({width:320,height:640});
    await query.fill("联调");
    await repo.selectOption(shop);
    await status.selectOption("done");
    await results(done);
    await status.selectOption("blocked");
    await results();
    await layout();
    await snap("mobile-goal-filter-empty");
    await reset();
    await repo.selectOption(ledger);
    await results(blocked);
    await page.click("#goal-new");
    await page.fill("#goal-title","待核对的人工草稿");
    await page.fill("[data-goal-title]","检查分录");
    assert.ok(await page.isHidden("#goal-filters"));
    assert.deepEqual(await page.locator("#goal-repo option").evaluateAll(options=>options.map(o=>o.value).sort()),[shop,ledger]);
    page.once("dialog",dialog=>dialog.dismiss());
    await page.click("#goal-back");
    assert.equal(await page.inputValue("#goal-title"),"待核对的人工草稿");
    assert.equal(await page.inputValue("[data-goal-title]"),"检查分录");
    page.once("dialog",dialog=>dialog.accept());
    await page.click("#goal-back");
    await page.locator("#goal-filters").waitFor();
    await results(blocked);
    assert.equal(await repo.inputValue(),ledger);
    const refresh=async()=>{
      const response=page.waitForResponse(r=>r.url().startsWith(boardURL) && !r.request().headers()["if-none-match"]);
      await page.click("#goal-refresh");
      await response;
      await page.locator("#goal-refresh:enabled").waitFor();
    };
    source=many;
    await refresh();
    assert.equal(await repo.inputValue(),"unavailable","a removed repository broadened the selection");
    assert.doesNotMatch(await repo.innerText(),/ledger/);
    await results();
    await page.click("#goal-filter-reset");
    const ids=()=>page.locator("[data-goal-id]").evaluateAll(rows=>rows.map(b=>b.dataset.goalId));
    assert.deepEqual(await ids(),many.slice(0,20).map(g=>g.id));
    await layout();
    // Hold the first detail request, then choose a different goal. Neither
    // its stale response nor its error may replace the later selection.
    hold={id:many[1].id};
    const started=page.waitForRequest(r=>r.url()===boardURL+"&focus="+hold.id);
    hold.ready=new Promise(done=>hold.release=done);
    const choose=g=>page.locator('[data-goal-id="'+g.id+'"]').click();
    await choose(many[1]);
    await page.locator('#goal-selected[aria-busy="true"]').waitFor();
    await started;
    assert.equal(await page.locator("[data-goal-task]").count(),0);
    await choose(many[2]);
    const chosen=page.locator('[data-goal-task="'+many[2].steps[0].id+'"]');
    await chosen.waitFor();
    hold.release();
    await refresh();
    assert.ok(await chosen.isVisible());
    assert.equal(await page.innerText("#goal-selected-title"),many[2].title);
    await page.click("#goal-page-next");
    assert.deepEqual(await ids(),many.slice(20,40).map(g=>g.id));
    assert.ok(await page.locator("[data-goal-id]").first().evaluate(el=>el===document.activeElement));
    await page.click("#goal-page-next");
    assert.deepEqual(await ids(),many.slice(40).map(g=>g.id));
    assert.ok(await page.isDisabled("#goal-page-next"));
    await page.click("#goal-page-prev");
    const current=await page.innerText("#goal-selected-title");
    source=[checkout,...many];
    await refresh();
    assert.equal(await page.innerText("#goal-selected-title"),current);
    await query.fill("验收任务 43");
    await results(many[42]);
    failed=true;
    await refresh();
    assert.ok(await page.isDisabled("#goal-new"));
    assert.ok(await page.isHidden("#goal-recover"));
    assert.ok(await page.isHidden("#goal-filters"));
    assert.deepEqual(await ids(),[]);
    assert.match(await page.innerText("#goal-error"),/同步失败/);
    failed=false;
    source=goals;
    await refresh();
    await results(...goals);
    assert.ok(await page.isEnabled("#goal-new"));
    await page.click("#goal-close");
    assert.deepEqual(writes,[]);
  } finally {
    hold?.release();
    await page.unroute(api,fixtures);
    await page.setViewportSize(viewport);
  }
  console.log("Goal search, status and repository filters, refresh, reset and draft protection verified");
};
