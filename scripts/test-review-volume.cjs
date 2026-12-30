"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");
const path=require("node:path");
const {createHash}=require("node:crypto");
const digest=v=>createHash("sha256").update(JSON.stringify(v)).digest("hex");

// A separate temporary copy of a stopped controller. It stays paused and
// has no runner. All API responses and the restart come from real Go code.
module.exports=async function reviewVolume({page,url,repo,data,headers,snap,startControl,stopControl}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  const original=fs.readFileSync(path.join(data,"live.json"));
  const state=JSON.parse(original);
  assert.ok(state.mode==="live" && state.schema_version===10 && state.paused &&
    !state.restore_review && !state.pending && !state.review_candidates && !state.inflight_calls);
  const id="ba5e000000001121",filename="internal/payment_test.go",when=new Date().toISOString();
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
  state.tasks.unshift(task);
  state.review_candidates={[id]:c};
  // Only this disposable volume has a fully spent review slot.
  state.spent_usd+=2;
  state.role_spend_usd={...state.role_spend_usd,reviewer:(state.role_spend_usd?.reviewer||0)+2};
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
    fs.writeFileSync(volume,JSON.stringify(state),{flag:"wx"});
    fs.writeFileSync(cooldown,JSON.stringify(until)+"\n",{flag:"wx",mode:0o600});
    await startControl(dir);
    const before=await get("/api/state");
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
    const saving=page.waitForResponse(r=>r.url()===url+"/api/settings" && r.request().method()==="POST");
    await page.click("#pref-save");
    assert.equal((await saving).status(),200);
    await page.waitForFunction(()=>!document.getElementById("pref-editor").disabled);
    await page.click("#pref-close");
    const current=(await get(detail)).review_retry;
    assert.equal(current.wait_until,until);
    assert.match(current.revision,/^[0-9a-f]{64}$/);
    assert.notEqual(current.revision,prior.revision);
    assert.equal((await submit(prior.revision)).status,409);
    await open();
    assert.equal(await page.locator("#dispatch-plan").count(),0);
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
    console.log("Real review retry confirmation, stale revision, atomic audit and queued restart verified without dispatch");
  } finally {
    await page.goto("about:blank").catch(()=>{});
    await stopControl();
    assert.equal(path.dirname(dir),path.resolve(data));
    fs.rmSync(dir,{recursive:true,force:true});
    assert.ok(fs.readFileSync(path.join(data,"live.json")).equals(original));
  }
};
