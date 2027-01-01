"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");
const path=require("node:path");
const {createHash}=require("node:crypto");
const digest=v=>createHash("sha256").update(JSON.stringify(v)).digest("hex");

// Restart only a disposable scenario whose accounting day changed while it
// was running. An assertion failure or an unconfirmed clock shift must fail.
const midnight=Symbol("UTC midnight");
module.exports=async function reviewVolume(options) {
  try {return await checkReviewVolume(options);}
  catch (err) {if (err!==midnight) throw err;}
  console.log("Controller and test host crossed UTC midnight, rebuilding the paused review fixture");
  await checkReviewVolume(options);
};

// A separate temporary copy of a stopped controller. It stays paused and
// has no runner. Malformed and stale previews and the dedicated settings
// failure scenarios are simulated. Queue and restart use the real controller.
async function checkReviewVolume({page,url,repo,data,headers,snap,startControl,stopControl}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  const original=fs.readFileSync(path.join(data,"live.json"));
  let state=JSON.parse(original);
  assert.ok(state.mode==="live" && state.schema_version===10 && state.paused &&
    !state.restore_review && !state.pending && !state.review_candidates && !state.inflight_calls);
  const id="ba5e000000001121",filename="internal/payment_test.go",when=new Date().toISOString();
  const day=when.slice(0,10);
  const checkDay=observed=>{
    if (observed>day && observed===new Date().toISOString().slice(0,10)) throw midnight;
    assert.equal(observed,day);
  };
  const file="package internal\n\n// Check paid orders in the local sandbox.\n";
  const task={id,repo:repo.name,base:repo.base,branch:"forgepilot/"+id,source:"manual",key:digest([id]),
    title:"补充支付状态回归测试",description:"核对已付款订单的处理逻辑。",summary:"增加已付款状态的回归用例",
    status:"failed",attempt:1,max_attempts:3,files:[filename],created_at:when,updated_at:when,
    path_info:{scope:digest([repo.name,repo.base,repo.paths,repo.exclude_paths])},
    error:"独立审查服务暂不可用，已保留通过测试的补丁。",
    diff:"--- a/"+filename+"\n+++ b/"+filename+"\n@@ -1,0 +1,3 @@\n+package internal\n+\n+// Check paid orders in the local sandbox.\n"};
  const c={source_attempt:1,base_sha:"a1".repeat(20),changes:{[filename]:file}};
  // Match reviewCandidate.checksum's exact tuple, including nil dependencies.
  c.digest=digest([1,c.base_sha,c.changes,id,task.key,repo.name,repo.base,task.branch,task.source,0,
    task.title,task.description,"",task.files,task.diff,task.summary,"",null,task.path_info]);
  const dir=fs.mkdtempSync(path.join(data,"review-"));
  const volume=path.join(dir,"live.json");
  // Only this fresh, paused copy has a cooldown. Use Go's canonical
  // RFC3339Nano representation (no trailing fractional zeroes).
  const cooldown=path.join(dir,"live.github-cooldown");
  const until=new Date(Date.now()+900000).toISOString().slice(0,19)+"Z";
  const wait="#review-retry-wait",display=until.slice(0,19).replace("T"," ")+" UTC";
  const detail="/api/tasks/"+id, endpoint=detail+"/review-retry";
  const get=async route=>{
    const res=await fetch(url+route,{headers,redirect:"error"});
    assert.equal(res.status,200);
    const body=await res.json();
    if (route.startsWith("/api/state")) checkDay(body.day);
    assert.ok(!JSON.stringify(body).includes(c.digest));
    return body;
  };
  const submit=revision=>fetch(url+endpoint,{headers:{...headers,"Content-Type":"application/json"},
    method:"POST",body:JSON.stringify({revision,confirmed:true}),redirect:"error"});
  const open=async()=>{
    await page.goto(url);
    await page.waitForSelector("#rows .task-link");
    await page.evaluate(id=>window.openPilotTask(id),id);
    await page.waitForSelector("#review-retry");
  };
  try {
    const older=state.day<day;
    if (older) {
      // Let the controller roll its own ledger before we seed today's charge.
      // A new date alone would incorrectly carry old spend and reservations.
      fs.writeFileSync(volume,original,{flag:"wx"});
      await startControl(dir);
      await stopControl();
      const next=JSON.parse(fs.readFileSync(volume,"utf8"));
      checkDay(next.day);
      assert.deepEqual([next.today_tasks,next.today_prs,next.spent_usd],[0,0,0]);
      assert.ok(!next.role_spend_usd && !next.repo_spend);
      assert.deepEqual(next.tasks,state.tasks.map(t=>({...t,reserved_pr:false})));
      assert.deepEqual(next.history,state.history);
      assert.deepEqual(next.goal_plans,state.goal_plans);
      state=next;
    }
    checkDay(state.day);
    state.tasks.unshift(task);
    state.review_candidates={[id]:c};
    // Only this disposable volume has a fully spent review slot.
    state.spent_usd+=2;
    state.role_spend_usd={...state.role_spend_usd,reviewer:(state.role_spend_usd?.reviewer||0)+2};
    fs.writeFileSync(volume,JSON.stringify(state),{flag:older?"w":"wx"});
    fs.writeFileSync(cooldown,JSON.stringify(until)+"\n",{flag:"wx",mode:0o600});
    await startControl(dir);
    const before=await get("/api/state");
    assert.equal(before.spent_usd,state.spent_usd);
    assert.deepEqual(before.role_spend_usd,state.role_spend_usd);
    assert.ok(before.paused && !before.review_candidates && !before.tasks.find(t=>t.id===id).review_retry);
    const candidate=await get(detail),prior=candidate.review_retry;
    assert.equal(prior.wait_until,until);
    assert.equal(Object.hasOwn(candidate,"dispatch_plan"),false);
    assert.equal(Object.hasOwn(candidate,"github_retry_at"),false);
    assert.equal(Object.hasOwn(candidate,"queue_gate"),false);
    assert.equal((await get("/api/v1/tasks/"+id)).review_retry.wait_until,until);
    assert.equal(prior.base_sha,c.base_sha);
    assert.equal(prior.source_attempt,1);
    assert.ok(!prior.queued && prior.estimate_usd>0);
    await page.goto(url);
    await page.click("#settings-open");
    await page.click("#pref-tab-agents");
    const reviewer='#pref-agents [data-role="reviewer"]';
    await page.click(reviewer+" .ag-fold");
    await page.click(reviewer+" .ag-advanced summary");
    await page.fill(reviewer+' [data-key="daily_usd"]',"2");
    const standby="review-standby-v1";
    await page.fill(reviewer+' [data-fb="model"]',standby);
    await page.click("#pref-tab-workflow");
    const pause='#pref-workflow [data-work="pause_review_failure"]';
    assert.ok(await page.isChecked(pause));
    await page.uncheck(pause);
    const previewing=page.waitForResponse(r=>r.url()===url+"/api/settings/impact" && r.request().method()==="POST");
    const saving=page.waitForResponse(r=>r.url()===url+"/api/settings" && r.request().method()==="POST");
    await slowSave(page,url,pause,saving);
    assert.equal((await saving).status(),200);
    const preview=await previewing,empty=await preview.json();
    assert.equal(empty.queued_reviews,0);
    assert.match(empty.review_guard,/^[a-f0-9]{64}$/);
    assert.deepEqual((await saving).request().postDataJSON(),{...preview.request().postDataJSON(),review_guard:empty.review_guard});
    await page.waitForFunction(()=>!document.getElementById("pref-editor").disabled);
    await require("./test-workflow-role-budget.cjs")({page,url,repo:repo.name,snap,checkDay});
    await page.click("#pref-close");
    const current=(await get(detail)).review_retry;
    assert.equal(current.wait_until,until);
    assert.ok(current.plan.review_only && current.plan.approval==="required");
    assert.equal(current.plan.reserved_usd,current.estimate_usd);
    assert.ok(current.plan.waves.every(w=>w.stage==="review"));
    assert.ok(current.plan.waves.some(w=>w.roles.some(r=>r.fallback?.model===standby)));
    assert.ok(!JSON.stringify(prior.plan).includes(standby));
    assert.match(current.revision,/^[0-9a-f]{64}$/);
    assert.notEqual(current.revision,prior.revision);
    assert.equal((await submit(prior.revision)).status,409);
    await open();
    assert.equal(await page.locator("#dispatch-plan").count(),0);
    const previewPlan=page.locator("#review-quote-plan");
    const previewToggle=previewPlan.locator("summary");
    assert.match(await previewToggle.innerText(),/核对审查角色与费用.*单次重审/s);
    await previewToggle.focus();
    await page.keyboard.press("Enter");
    assert.ok(await previewPlan.evaluate(el=>el.open));
    assert.deepEqual(await previewPlan.locator("li[data-stage]").evaluateAll(rows=>rows.map(row=>row.dataset.stage)),
      ["test",...current.plan.waves.map(()=>"review"),"approval"]);
    assert.ok((await previewPlan.innerText()).includes(standby));
    assert.equal(await previewPlan.locator(".dp-role").count(),current.plan.waves.flatMap(w=>w.roles).length);
    assert.ok(!await page.isChecked("#review-retry-checked") && await page.isDisabled("#review-retry-submit"));
    const viewport=page.viewportSize();
    for (const size of [viewport,{width:320,height:740}]) {
      await page.setViewportSize(size);
      await previewToggle.evaluate(el=>el.scrollIntoView({block:"start"}));
      for (const sel of ["#review-quote-plan","#review-retry","#detail-body"]) {
        assert.ok(await page.locator(sel).evaluate(el=>el.scrollWidth<=el.clientWidth+1),"overflow "+sel);
      }
      await snap((size===viewport?"":"mobile-")+"review-quote-plan");
    }
    await page.setViewportSize(viewport);
    await previewToggle.click();
    assert.equal((await get(detail)).review_retry.revision,current.revision);
    assert.equal(await page.innerText(wait+" time"),display);
    assert.match(await page.innerText(wait),/提交后先排队/);
    await page.check("#review-retry-checked");
    assert.ok(await page.isEnabled("#review-retry-submit"));
    await snap("review-volume-confirm");
    const posted=page.waitForResponse(r=>r.url()===url+endpoint && r.request().method()==="POST");
    await page.click("#review-retry-submit");
    const sent=await posted;
    assert.equal(sent.status(),200);
    assert.deepEqual(sent.request().postDataJSON(),{revision:current.revision,confirmed:true});
    await page.locator("#review-retry").filter({hasText:"单次重审已排队"}).waitFor();
    assert.equal(await page.locator("#review-quote-plan").count(),0);
    assert.equal(await page.innerText(wait+" time"),display);
    assert.match(await page.innerText(wait),/已排队.*到期后.*检查派发条件/);
    assert.equal((await submit(current.revision)).status,409);
    await page.goto("about:blank");
    await stopControl();
    const queued=JSON.parse(fs.readFileSync(volume,"utf8"));
    assert.equal(JSON.parse(fs.readFileSync(cooldown,"utf8")),until);
    assert.equal(Object.hasOwn(queued.review_candidates[id],"wait_until"),false);
    assert.ok(queued.paused && !queued.inflight_calls && !queued.pending && !queued.publication_proofs);
    assert.equal(queued.review_candidates[id].digest,c.digest);
    assert.match(queued.review_candidates[id].authorized_revision,/^[0-9a-f]{64}$/);
    const records=queued.access.audit.filter(e=>e.action==="tasks.review-retry");
    assert.equal(records.length,1);
    assert.equal(records[0].target_id,digest(id).slice(0,24));
    await startControl(dir);
    const after=await get("/api/state?view=summary"),t=await get(detail);
    assert.ok(after.paused && !after.review_candidates && t.review_retry.queued);
    assert.equal(t.status,"queued");
    assert.equal(t.role_budget_slot,"reviewer");
    const allowance=await get("/api/allowance");
    assert.equal(allowance.blocked,0);
    assert.equal(allowance.github_retry_at,until);
    assert.equal(t.review_retry.wait_until,until);
    assert.ok(["runner","paused"].includes(t.queue_gate));
    assert.equal(t.queue_gate,allowance.queue_status);
    assert.equal(Object.hasOwn(t,"github_retry_at"),false);
    assert.equal(Object.hasOwn(after.tasks.find(item=>item.id===id),"queue_gate"),false);
    assert.equal(Object.hasOwn(after.tasks.find(item=>item.id===id),"review_retry"),false);
    assert.equal(Object.hasOwn(after.tasks.find(item=>item.id===id),"dispatch_plan"),false);
    const plan=t.dispatch_plan;
    assert.deepEqual(plan,current.plan);
    assert.equal(Object.hasOwn(t.review_retry,"plan"),false);
    assert.equal(plan.review_only,true);
    assert.equal(plan.approval,"required");
    assert.equal(plan.attempt_usd,current.estimate_usd);
    assert.equal(plan.reserved_usd,current.estimate_usd);
    assert.ok(plan.test_timeout_seconds>0);
    assert.ok(plan.waves.length>0 && plan.waves.every(w=>w.stage==="review" && w.roles.length>0));
    const roles=plan.waves.flatMap(w=>w.roles);
    const backed=roles.find(r=>r.fallback?.model===standby);
    assert.ok(backed && backed.reserved_usd>backed.fallback.reserved_usd && backed.fallback.reserved_usd>0);
    assert.ok(Math.abs(roles.reduce((n,r)=>n+r.reserved_usd,0)-plan.reserved_usd)<1e-10);
    assert.equal(t.review_source_attempt,1);
    assert.equal(t.attempt,1);
    assert.equal(t.max_attempts,2);
    assert.equal(after.spent_usd,before.spent_usd);
    assert.equal(after.task_estimates[id].attempt_usd,current.estimate_usd);
    assert.ok(!(await get("/api/settings")).config.workflow.pause_review_failure);
    await open();
    assert.match(await page.innerText("#review-retry-title"),/单次重审已排队/);
    assert.equal(await page.locator("#review-retry-submit").count(),0);
    assert.equal(await page.getAttribute(wait+" time","datetime"),until);
    const schedule=page.locator("details#dispatch-plan");
    assert.equal(await schedule.evaluate(el=>el.open),false);
    await page.click("#dispatch-plan-summary");
    assert.deepEqual(await schedule.locator("li[data-stage]").evaluateAll(rows=>rows.map(row=>row.dataset.stage)),
      ["test",...plan.waves.map(()=>"review"),"approval"]);
    assert.equal(await schedule.locator(".dp-role").count(),roles.length);
    const fallback=schedule.locator(".dp-role").nth(roles.indexOf(backed)).locator(".dp-fallback");
    assert.ok((await fallback.innerText()).includes(standby));
    assert.match(await fallback.innerText(),/已含/);
    const retest=await schedule.locator('[data-stage="test"]').innerText();
    assert.match(retest,/复测/);
    assert.ok(retest.includes(plan.test_timeout_seconds+" 秒"));
    assert.match(await schedule.locator('[data-stage="approval"]').innerText(),/人工审批/);
    const body=await page.innerText("#detail-body");
    assert.match(body,/调度已暂停|等待执行环境恢复/);
    const reason=t.queue_gate==="runner" ? /等待执行环境恢复/ : /调度已暂停/;
    assert.match(await page.innerText("#queue-gate .text"),reason);
    const [refresh]=await Promise.all([
      page.waitForResponse(r=>r.url()===url+detail && r.request().method()==="GET"),
      page.click("#queue-gate-refresh")
    ]);
    assert.equal(refresh.status(),304);
    await page.waitForSelector("#detail:not([aria-busy]) #queue-gate-refresh");
    assert.equal(await schedule.evaluate(el=>el.open),true);
    assert.match(await page.innerText("#queue-gate .text"),reason);
    assert.equal(await page.innerText(wait+" time"),display);
    const checked=await get(detail);
    assert.equal(checked.attempt,t.attempt);
    assert.equal(checked.review_retry.queued,true);
    assert.equal(checked.review_retry.wait_until,until);
    assert.deepEqual(checked.dispatch_plan,plan);
    assert.equal((await get("/api/state?view=summary")).spent_usd,after.spent_usd);
    assert.match(body,/「审查」的今日额度不足/);
    assert.equal(body.split("的今日额度不足").length,2);
    await snap("review-volume-queued");
    await page.click("#detail-page-open");
    await page.waitForSelector("#task-detail-page[open] #dispatch-plan-summary");
    await page.click("#dispatch-plan-summary");
    assert.equal(await schedule.locator(".dp-role").count(),roles.length);
    assert.match(await page.innerText("#review-retry-title"),/单次重审已排队/);
    const [reread]=await Promise.all([
      page.waitForResponse(r=>r.url()===url+detail && r.request().method()==="GET"),
      page.click("#queue-gate-refresh")
    ]);
    assert.equal(reread.status(),304);
    await page.waitForSelector("#task-detail-page:not([aria-busy]) #queue-gate-refresh");
    assert.equal(await schedule.evaluate(el=>el.open),true);
    assert.equal((await get("/api/state?view=summary")).spent_usd,after.spent_usd);
    await settingsImpact({page,url,get,detail,snap});
    await require("./test-settings-storage.cjs")({page,url,get,snap});
    const revoked=await get(detail);
    assert.equal(revoked.status,"failed");
    assert.equal(revoked.attempt,t.attempt);
    assert.equal(revoked.review_retry.queued,false);
    assert.equal(revoked.review_retry.base_sha,c.base_sha);
    assert.equal(revoked.review_retry.source_attempt,1);
    assert.match(revoked.review_retry.revision,/^[a-f0-9]{64}$/);
    assert.equal((await get("/api/state?view=summary")).spent_usd,after.spent_usd);
    const saved=JSON.parse(fs.readFileSync(volume,"utf8"));
    assert.ok(saved.paused && !saved.review_candidates[id].authorized_revision);
    assert.equal(saved.review_candidates[id].digest,c.digest);
    assert.deepEqual(saved.review_candidates[id].changes,c.changes);
    console.log("Real review retry confirmation, stale revision, atomic audit and queued restart verified without dispatch");

    // Reopen a stopped, disposable volume with the saturated review input
    // size. No source excerpts are stored and the original digest remains
    // covered by the legacy flow above.
    await page.goto("about:blank");
    await stopControl();
    const retained=saved.review_candidates[id];
    retained.review_input_bytes=262145;
    retained.digest=digest(["review-input-v1",c.digest,retained.review_input_bytes]);
    fs.writeFileSync(volume,JSON.stringify(saved));
    await startControl(dir);
    const blocked=await get(detail),quote=blocked.review_retry;
    assert.equal(blocked.status,"failed");
    assert.ok(quote.context_blocked && !quote.queued);
    assert.match(quote.blocked_reason,/上下文上限.*拆分任务.*缩小补丁/);
    for (const key of ["revision","plan","wait_until"]) assert.equal(Object.hasOwn(quote,key),false);
    assert.ok(!JSON.stringify(blocked).includes(retained.digest));
    assert.equal((await submit(revoked.review_retry.revision)).status,409);
    const writes=[];
    const record=req=>{if (req.method()==="POST" && req.url().startsWith(url+detail)) writes.push(req.url());};
    page.on("request",record);
    try {
      await page.goto(url+"/#/tasks/"+id);
      for (const size of [viewport,{width:320,height:740}]) {
        await page.setViewportSize(size);
        if (size!==viewport) await page.reload();
        await page.waitForSelector("#task-detail-page[open] #review-retry-limit");
        assert.match(await page.innerText("#review-retry-title"),/单次重审超出上下文/);
        const limit=await page.innerText("#review-retry-limit");
        assert.ok(limit.includes(quote.blocked_reason));
        assert.match(limit,/不会发起复测或模型调用.*原补丁仍保留.*未获得发布授权/);
        assert.doesNotMatch(await page.innerText("#review-retry"),/超出预算|当日尚未消费|增大上下文/);
        assert.equal(await page.locator("#review-retry-checked,#review-retry-submit,#review-retry-wait,#review-quote-plan,#dispatch-plan").count(),0);
        for (const sel of ["#review-retry-limit","#review-retry","#detail-body","html"]) {
          assert.ok(await page.locator(sel).evaluate(el=>el.scrollWidth<=el.clientWidth+1),"overflow "+sel);
        }
        await page.locator("#review-retry").evaluate(el=>el.scrollIntoView({block:"center"}));
        await snap((size===viewport?"":"mobile-")+"review-context-limit");
      }
      assert.deepEqual(writes,[]);
    } finally {
      page.off("request",record);
      await page.setViewportSize(viewport);
    }
    assert.deepEqual((await get(detail)).review_retry,quote);
    assert.equal((await get("/api/state?view=summary")).spent_usd,after.spent_usd);
    const unchanged=JSON.parse(fs.readFileSync(volume,"utf8"));
    assert.deepEqual(unchanged.review_candidates[id],retained);
    assert.equal(unchanged.access.audit.filter(e=>e.action==="tasks.review-retry").length,1);
    console.log("Review input overflow blocks consent across desktop and mobile reload without changing the saved patch");

    // A separate fixture represents a settled first pass with no saved
    // candidate, journal or surviving attempt history. Never start a runner.
    await page.goto("about:blank");
    await stopControl();
    const stop="所有复核角色均已通过，执行在发布登记前中断。补丁尚未发布，请核对变更和费用后手动重试。";
    const calls=["code","review"].map((stage,i)=>({
      time:when,attempt:1,stage,name:i?"审查":"主 Agent",model:"fixture",provider:"default",
      status:"ok",duration_ms:450,cost_usd:.125,usage:{prompt_tokens:500,completion_tokens:120}
    }));
    const interrupted={...task,error:stop,feedback:"",cost_usd:.25,agent_calls:calls};
    const seed={mode:"live",schema_version:10,paused:true,day,spent_usd:.25,tasks:[interrupted]};
    fs.writeFileSync(volume,JSON.stringify(seed));
    await startControl(dir);
    await page.goto(url+"/#/tasks/"+id);
    const retryButton='#task-detail-page[open] #detail-actions [data-action="retry"]';
    await page.waitForSelector(retryButton);
    assert.ok((await page.innerText("#detail-body")).includes(stop));
    assert.equal(await page.locator("#review-retry-submit").count(),0);
    await page.click(retryButton);
    assert.match(await page.innerText("#confirm-copy"),/模型费用/);
    assert.equal((await get(detail)).status,"failed");
    const retryResponse=page.waitForResponse(r=>r.url()===url+"/api/batch" && r.request().method()==="POST");
    await page.click("#confirm-action");
    assert.equal((await retryResponse).status(),200);
    await page.waitForSelector("#dispatch-plan-summary");
    const queuedPlan=(await get(detail)).dispatch_plan;
    assert.equal(queuedPlan.repair,false);
    assert.equal(queuedPlan.review_only,false);
    assert.ok(queuedPlan.waves.some(w=>w.stage==="code") && queuedPlan.waves.some(w=>w.stage==="review"));
    await page.goto("about:blank");
    await stopControl();
    await startControl(dir);
    const restored=await get("/api/v1/tasks/"+id);
    assert.equal(restored.status,"queued");
    assert.equal(restored.attempt,1);
    assert.equal(restored.cost_usd,.25);
    assert.deepEqual(restored.dispatch_plan,queuedPlan);
    const disk=JSON.parse(fs.readFileSync(volume,"utf8"));
    assert.ok(disk.paused && !disk.pending && !disk.inflight_calls);
    assert.equal(disk.tasks[0].feedback,"");
    assert.equal(disk.tasks[0].agent_calls.length,2);
    assert.equal((await get("/api/state?view=summary")).spent_usd,.25);
    try {
      for (const size of [viewport,{width:320,height:740}]) {
        await page.setViewportSize(size);
        await page.goto(url+"/#/tasks/"+id);
        if (size!==viewport) await page.reload();
        await page.waitForSelector("#task-detail-page[open] #dispatch-plan-summary");
        assert.match(await page.innerText("#dispatch-plan-summary"),/完整流程/);
        const panel=page.locator("#dispatch-plan");
        if (!await panel.evaluate(el=>el.open)) await page.click("#dispatch-plan-summary");
        assert.ok(await panel.evaluate(el=>el.scrollWidth<=el.clientWidth+1));
        await panel.evaluate(el=>el.scrollIntoView({block:"start"}));
        await snap((size===viewport?"":"mobile-")+"review-post-stop");
      }
    } finally { await page.setViewportSize(viewport); }
    console.log("Manual retry after settled reviews kept first-pass dispatch and costs across restart");
  } finally {
    await page.goto("about:blank").catch(()=>{});
    await stopControl();
    assert.equal(path.dirname(dir),path.resolve(data));
    fs.rmSync(dir,{recursive:true,force:true});
    assert.ok(fs.readFileSync(path.join(data,"live.json")).equals(original));
  }
}

// Let the real zero-impact write finish on the paused controller, but keep
// its response in transit while exercising both alternate submit paths.
async function slowSave(page,url,pause,saving) {
  const endpoint=url+"/api/settings",posts=[];
  const record=req=>{
    if (req.method()==="POST" && [endpoint,endpoint+"/impact"].includes(req.url())) posts.push(req.url());
  };
  // Pause delivery to the page only after the real server has answered.
  // Avoid replaying a request through a second client or intercepting the stream.
  await page.evaluate(() => {
    const api=window.pilotAPI;
    let release;
    const gate=new Promise(resolve=>{release=resolve;});
    window.pilotAPI=async (path,body,signal)=>{
      const result=await api(path,body,signal);
      if (path==="/api/settings" && body) await gate;
      return result;
    };
    window.finishSettingsWrite=()=>{
      window.pilotAPI=api;
      delete window.finishSettingsWrite;
      release();
    };
  });
  page.on("request",record);
  try {
    await page.click("#pref-save");
    assert.equal((await saving).status(),200);
    assert.equal(await page.innerText("#pref-message"),"正在保存设置…");
    const controls=["#pref-editor",pause,"#pref-save","#pref-discard","#pref-reset","#pref-reload","#pref-close"];
    for (const selector of controls) {
      assert.ok(await page.locator(selector).evaluate(el=>el.matches(":disabled")),selector+" unlocked during save");
    }
    await page.locator("#pref-tab-workflow").press("Control+s");
    await page.locator("#pref-form").evaluate(form=>form.requestSubmit());
    assert.ok(await page.isDisabled("#pref-save"));
    assert.ok(await page.isHidden("#pref-prompt"));
    await page.evaluate(()=>window.finishSettingsWrite());
    await page.waitForSelector("#pref-editor:enabled");
    assert.deepEqual(posts,[endpoint+"/impact",endpoint]);
    assert.ok(await page.isEnabled(pause));
    assert.equal(await page.isChecked(pause),false);
    assert.ok(await page.isEnabled("#pref-close") && await page.isEnabled("#pref-reload"));
    assert.ok(await page.isDisabled("#pref-save") && await page.isDisabled("#pref-discard"));
    assert.equal(await page.textContent("#pref-dirty"),"");
  } finally {
    page.off("request",record);
    await page.evaluate(()=>window.finishSettingsWrite?.());
  }
}

async function settingsImpact({page,url,get,detail,snap}) {
  const settings=url+"/api/settings",impact=settings+"/impact";
  const before=await get("/api/settings"),original=page.viewportSize();
  const next=before.config.daily_tasks===1000000?999999:before.config.daily_tasks+1;
  const field="#pref-daily_tasks",warning="#pref-prompt[open] #pref-review-impact";
  const patch={revision:before.revision,values:{daily_tasks:next}};
  const writes=[];
  const record=r=>{if (r.url()===settings && r.method()==="POST") writes.push(r.postDataJSON());};
  const post=path=>page.waitForResponse(r=>r.url()===path && r.request().method()==="POST");
  const ready=()=>page.waitForFunction(()=>!document.getElementById("pref-editor")?.disabled);
  async function check(button,body) {
    const [response]=await Promise.all([post(impact),page.click(button)]);
    assert.equal(response.status(),200);
    assert.deepEqual(response.request().postDataJSON(),body);
    const quote=await response.json();
    assert.equal(quote.revision,before.revision);
    assert.equal(quote.queued_reviews,1);
    assert.match(quote.review_guard,/^[0-9a-f]{64}$/);
    await page.waitForSelector(warning);
    assert.match(await page.innerText(warning),/撤销 1 项排队中的单次重审授权/);
    assert.match(await page.innerText(warning),/补丁.*保留.*失败.*重新核价确认/);
    return quote;
  }
  await page.goto(url);
  await page.click("#settings-open");
  await page.click("#pref-tab-jobs");
  await page.fill(field,String(next));
  page.on("request",record);
  try {
    // Reset and rollback must explain the same side effect in their existing
    // confirmation, without first losing the draft or bypassing approval.
    await check("#pref-reset",{revision:before.revision,reset:true});
    const reset=await page.innerText("#pref-prompt-copy");
    assert.match(reset,/当前未保存的修改/);
    assert.match(reset,/取消发布前人工审批/);
    await page.click("#pref-back");
    await page.click("#pref-tab-history");
    await check("[data-rollback]",{revision:before.revision,rollback:before.versions[0].id});
    assert.match(await page.innerText("#pref-prompt-copy"),/未保存的编辑将被丢弃/);
    await page.keyboard.press("Escape");
    await page.click("#pref-tab-jobs");
    assert.equal(await page.inputValue(field),String(next));
    const quote=await check("#pref-save",patch);
    await snap("settings-review-impact");
    await page.setViewportSize({width:320,height:640});
    for(const q of ["#pref-prompt","#pref-prompt-copy",warning]) {
      assert.ok(await page.locator(q).evaluate(el=>el.scrollWidth<=el.clientWidth+1),q+" overflow");
    }
    await snap("mobile-settings-review-impact");
    await page.click("#pref-back");
    await page.setViewportSize(original);
    assert.ok((await get(detail)).review_retry.queued);
    assert.equal((await get("/api/settings")).revision,before.revision);

    // Never treat a missing or malformed preview as an empty queue.
    async function simulate(handler) {
      await page.route(impact,handler);
      try {
        await Promise.all([post(impact),page.click("#pref-save")]);
        await ready();
      } finally {await page.unroute(impact,handler);}
    }
    for (const json of [null,{...quote,revision:"stale"},{...quote,queued_reviews:-1},
      {...quote,queued_reviews:"0"},{...quote,queued_reviews:0,review_guard:"invalid"}]) {
      await simulate(route=>route.fulfill({body:JSON.stringify(json),contentType:"application/json"}));
      assert.match(await page.innerText("#pref-message"),/无法核实/);
      assert.ok(await page.isHidden("#pref-prompt"));
    }
    await simulate(route=>route.fulfill({status:503,json:{error:"影响预览暂不可用"}}));
    assert.equal(await page.innerText("#pref-message"),"影响预览暂不可用");
    // A delayed change from an editor must invalidate even a zero-impact preview.
    const changed=next===5?"6":"5";
    await simulate(async route=>{
      assert.ok(await page.isDisabled(field));
      await page.locator(field).evaluate((el,v)=>{el.value=v;},changed);
      await route.fulfill({json:{...quote,queued_reviews:0}});
    });
    assert.match(await page.innerText("#pref-message"),/草稿已变化/);
    assert.equal(await page.inputValue(field),changed);
    assert.deepEqual(writes,[]);
    await page.fill(field,String(next));

    // A syntactically valid but stale guard is rejected by the real server.
    const stale={...quote,review_guard:"0".repeat(64)};
    await simulate(route=>route.fulfill({json:stale}));
    await page.waitForSelector(warning);
    const [conflict]=await Promise.all([post(settings),page.click("#pref-accept")]);
    assert.equal(conflict.status(),409);
    await ready();
    assert.equal(await page.innerText("#pref-message"),(await conflict.json()).error);
    assert.equal(await page.inputValue(field),String(next));
    assert.ok(await page.isEnabled("#pref-save"));
    assert.ok((await get(detail)).review_retry.queued);
    assert.equal((await get("/api/settings")).revision,before.revision);

    const fresh=await check("#pref-save",patch);
    const [result]=await Promise.all([post(settings),page.click("#pref-accept")]);
    assert.equal(result.status(),200);
    assert.deepEqual(writes,[{...patch,review_guard:stale.review_guard},{...patch,review_guard:fresh.review_guard}]);
    await ready();
    const message=(await result.json()).message;
    assert.match(message,/已撤销 1 项.*重审.*补丁已保留.*重新核价确认/);
    assert.equal(await page.innerText("#pref-message"),message);
    const latest=await get("/api/settings");
    assert.notEqual(latest.revision,before.revision);
    assert.equal(latest.config.daily_tasks,next);
    assert.match(latest.changes[0].message,/撤销.*1/);
    await page.click("#pref-tab-history");
    assert.ok((await page.innerText("#pref-panel-history")).includes(latest.changes[0].message));
  } finally {
    page.off("request",record);
    await page.setViewportSize(original);
  }
}
