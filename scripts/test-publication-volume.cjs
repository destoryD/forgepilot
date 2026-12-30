"use strict";
const fs=require("node:fs");
const {spawnSync}=require("node:child_process");
const assert=require("node:assert/strict");
const {createHash,randomBytes}=require("node:crypto");
const digest=value=>createHash("sha256").update(JSON.stringify(value)).digest("hex");

// Exercise the actual restore barrier before any publication retry. Do not
// resume scheduling after confirmation; the remaining fixture must stay idle.
async function reviewRestore({page,url,headers,snap,source,body}) {
  const endpoint=url+"/api/restore-review";
  const get=async path=>{
    const response=await fetch(path,{headers,redirect:"error"});
    assert.equal(response.status,200);
    return response.json();
  };
  const post=(path,data)=>fetch(path,{method:"POST",headers:{...headers,"Content-Type":"application/json"},
    body:JSON.stringify(data),redirect:"error"});
  const review=await get(endpoint);
  assert.equal(review.required,true);
  assert.match(review.id,/^[0-9a-f]{32}$/);
  assert.equal(review.source_sha256,source.source_sha256);
  assert.equal(review.restored_at,source.restored_at);
  assert.equal(review.queued,body.tasks.filter(t=>t.status==="queued").length);
  assert.equal(review.approvals,body.tasks.filter(t=>t.status==="awaiting_approval").length);
  assert.equal(review.publications,4);
  for (const field of ["webhooks","interrupted_calls","spent_usd"]) assert.equal(review[field],0);
  const checks={github_checked:true,billing_checked:true,queue_checked:true};
  const stale=(review.id[0]==="0"?"1":"0")+review.id.slice(1);
  assert.equal((await post(endpoint,{id:stale,...checks})).status,409);
  assert.equal((await post(url+"/api/pause",{paused:false})).status,409);
  const summary=await get(url+"/api/state?view=summary");
  for (const view of [body,summary]) {
    assert.ok(view.paused && view.restore_required===true && !view.restore_review);
    assert.ok(!JSON.stringify(view).includes(source.source_sha256));
  }
  await page.waitForSelector("#restore-open");
  assert.ok(await page.isDisabled("#pause") && await page.isDisabled("#scan"));
  const read=page.waitForResponse(r=>r.url()===endpoint && r.request().method()==="GET");
  await page.click("#restore-open");
  const loaded=await (await read).json();
  assert.equal(loaded.id,review.id);
  await page.waitForSelector("#restore-record");
  assert.equal(await page.innerText("#restore-source"),review.source_sha256);
  assert.equal(await page.innerText("#restore-publications"),String(review.publications));
  await snap("restore-volume");
  for (const key of ["github","billing","queue"]) {
    assert.ok(await page.isDisabled("#restore-confirm"));
    assert.ok(!await page.isChecked("#restore-"+key));
    await page.check("#restore-"+key);
  }
  const sent=page.waitForResponse(r=>r.url()===endpoint && r.request().method()==="POST");
  await page.click("#restore-confirm");
  const accepted=await sent;
  assert.deepEqual(accepted.request().postDataJSON(),{id:loaded.id,...checks});
  assert.equal(accepted.status(),200);
  await page.waitForSelector("#restore-review[open]",{state:"detached"});
  await page.waitForSelector("#restore-notice",{state:"hidden"});
  await page.waitForSelector("#pause:not(:disabled)");
  assert.equal(await page.innerText("#pause-label"),"恢复调度");
  assert.equal((await get(endpoint)).required,false);
  const after=await get(url+"/api/state");
  assert.ok(after.paused && !after.restore_required && !after.restore_review);
  await page.click('[data-nav="access"]');
  await page.click("#access-audit-tab");
  await page.waitForFunction(()=>document.querySelector("#access-audit").textContent.includes("确认实仓还原记录"));
  await page.click("#access-close");
  await page.waitForSelector("#access[open]",{state:"detached"});
  console.log("Persisted restore review, stale ID rejection and independent scheduler pause verified");
}

// An isolated paused state file, consumed by the real controller. The control
// service and browser never receive a fake GET response in this exercise.
module.exports=async function publicationVolume({page,url,repo,volume,headers,snap,startControl}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  const state=JSON.parse(fs.readFileSync(volume,"utf8"));
  assert.ok(state.paused && state.mode==="live" && state.schema_version===10 && !state.restore_review);
  assert.ok(!state.pending && !state.publication_proofs);
  // The repository editor now persists a workflow override. Its review
  // and goal fields were introduced in v9, so a v8 source cannot contain
  // them, even in a previous settings version. Verify both boundaries.
  const check=(candidate,status,flag="-check-restore-review")=>{
    const result=spawnSync(process.env.PILOT_BIN,[flag,"live"],{
      input:JSON.stringify(candidate),windowsHide:true,timeout:20000});
    assert.ifError(result.error);
    assert.equal(result.status,status);
  };
  check(state,0,"-check-state");
  const currentWorkflow=structuredClone(state.settings.values.workflow);
  assert.equal(currentWorkflow.pause_review_failure,true);
  assert.equal(currentWorkflow.goal_context_files,8);
  for(const snapshot of [state.settings,...state.settings.history]){
    const values=snapshot.values;
    if(values?.workflow){
      delete values.workflow.pause_review_failure;
      delete values.workflow.goal_context_files;
      delete values.workflow.manual_unexplained_ci;
    }
    for(const row of values?.repo_policies||[]) delete row.manual_unexplained_ci;
  }
  const when=new Date().toISOString().replace(/\.\d{3}Z$/,"Z");
  const scope=digest([repo.name,repo.base,repo.paths,repo.exclude_paths]);
  const filename="internal/summary.txt",files=[filename];
  const stages=["ref","create","patch","legacy"];
  const issue="ba5e00000000a101";
  state.tasks.push({id:issue,repo:repo.name,base:repo.base,branch:"forgepilot/"+issue,source:"issue",
    issue_number:101,key:digest([issue]),title:"#101 确认结账重试提示",status:"queued",max_attempts:2,
    created_at:when,updated_at:when});
  const ids=[];
  state.pending={};
  state.publication_proofs={};
  for (const [i,stage] of stages.entries()) {
    const id="ba5e00000000000"+i,branch="forgepilot/"+id;
    const title=["完善任务执行摘要","补充并发测试结果","更新 PR 验收清单","核对升级前的提交"][i];
    const repair=stage==="patch",number=repair?17:0,head=repair?"b".repeat(40):"";
    const pub={Repo:repo.name,Base:repo.base,BaseSHA:"a".repeat(40),Branch:branch,Title:title,Body:"Isolated publication fixture",
      ExpectedHead:head,ExpectedPR:number,PreparedAt:when,Original:{},Changes:{[filename]:"summary\n"}};
    const hash=digest(pub);
    state.pending[id]=pub;
    const proof={stage,publication_digest:hash};
    if (stage!=="legacy") Object.assign(proof,{repo_id:35,author_id:17,author_type:"User",head_sha:"c".repeat(40),tree_sha:"d".repeat(40)});
    if (stage==="create" || repair) proof.marker="f".repeat(64);
    if (repair) proof.pr_id=123;
    state.publication_proofs[id]=proof;
    state.tasks.unshift({id,repo:repo.name,base:repo.base,branch,source:"manual",key:digest([id]),title,files,
      path_info:{scope,...(repair?{published:files}:{})},journal_digest:hash,pr_number:number,head,
      pr_url:repair?"https://github.com/"+repo.name+"/pull/"+number:"",
      diff:"--- a/"+filename+"\n+++ b/"+filename+"\n@@ -1,0 +1,1 @@\n+summary\n",status:"failed",
      attempt:2,max_attempts:2,error:stage==="legacy"?"旧版发布进度无法确认":"发布结果未确认，请核对后重试",created_at:when,updated_at:when});
    ids.push(id);
  }
  const recheck="ba5e000000001117";
  state.tasks.push({id:recheck,repo:repo.name,base:repo.base,branch:"forgepilot/"+recheck,source:"manual",
    key:digest([recheck]),title:"核对原 PR 的测试状态",files,path_info:{scope,published:files},
    pr_number:18,head:"9".repeat(40),pr_url:"https://github.com/"+repo.name+"/pull/18",
    status:"failed",attempt:2,max_attempts:3,error:"工作流设置要求人工处理",created_at:when,updated_at:when});
  state.history[recheck]=[{attempt:2,started_at:when,finished_at:when,status:"pr_open",pr_number:18,pr_rechecked:true,cost_usd:0,calls:0}];
  state.pr_bindings={[recheck]:{repo_id:35,pr_id:124}};
  const unbound="ba5e000000001119";
  state.tasks.push({...state.tasks.at(-1),id:unbound,key:digest([unbound]),title:"旧版 PR 的数字身份",
    branch:"forgepilot/"+unbound,pr_number:19,pr_url:"https://github.com/"+repo.name+"/pull/19"});
  state.restore_review={id:randomBytes(16).toString("hex"),source_sha256:digest(state),restored_at:when,
    webhooks:0,interrupted_calls:0,spent_usd:0};
  state.restore_source_schema=8;
  const mixed=structuredClone(state);
  mixed.settings.values.workflow=currentWorkflow;
  check(mixed,1);
  check(state,0);
  fs.writeFileSync(volume,JSON.stringify(state));
  await startControl();
  const migrated=JSON.parse(fs.readFileSync(volume,"utf8"));
  assert.ok(migrated.schema_version===10 && !Object.hasOwn(migrated,"restore_source_schema") && migrated.restore_review);
  assert.deepEqual(migrated.pr_bindings[ids[2]],{repo_id:35,pr_id:123});
  const response=await fetch(url+"/api/state",{headers});
  assert.equal(response.status,200);
  const body=await response.json();
  assert.ok(!body.pending && !body.publication_proofs && !body.pr_bindings && body.paused);
  await page.goto(url);
  await page.waitForSelector("#rows .task-link");
  const failedDetail=async()=> (await fetch(url+"/api/tasks/"+recheck,{headers})).json();
  assert.equal((await failedDetail()).can_check_failed_pr,undefined);
  await reviewRestore({page,url,headers,snap,source:state.restore_review,body});
  assert.equal((await failedDetail()).can_check_failed_pr,true);
  await page.evaluate(id=>window.openPilotTask(id),issue);
  await page.waitForSelector("#issue-source-heading");
  assert.equal(await page.getAttribute("#issue-source a","href"),"https://github.com/"+repo.name+"/issues/101");
  await page.click("#detail [data-close]");
  await page.waitForSelector("#detail-body .meta",{state:"detached"});
  await page.evaluate(id=>window.openPilotTask(id),unbound);
  await page.waitForSelector("#pr-identity-open");
  assert.equal(await page.locator("#failed-pr-check").count(),0);
  assert.equal(await page.locator('#detail-actions [data-action="retry"]').count(),0);
  await page.click("#detail [data-close]");
  await page.waitForSelector("#detail-body .meta",{state:"detached"});
  for(const [i,id] of ids.entries()){
    const stage=stages[i];
    const detail=await (await fetch(url+"/api/tasks/"+id,{headers})).json();
    assert.equal(detail.publication_stage,stage);
    assert.ok(!JSON.stringify(detail).includes("f".repeat(64)));
    if (stage==="patch") await page.setViewportSize({width:360,height:760});
    await page.evaluate(id=>window.openPilotTask(id),id);
    await page.waitForSelector("#publication-note");
    assert.equal(await page.locator("#failed-pr-check").count(),0);
    await page.waitForSelector("#toast:visible",{state:"hidden",timeout:5000});
    assert.equal(await page.isDisabled("#task-copy"),true);
    assert.ok(await page.locator("#detail-body > .error").evaluate(el=>
      el.clientHeight >= 36 && el.scrollHeight<=el.clientHeight+1 && el.scrollWidth<=el.clientWidth+1
    ),"publication failure text is clipped");
    assert.equal(await page.locator('#detail-actions [data-action="retry"]').count(),stage==="legacy"?0:1);
    assert.equal(await page.locator('#detail-actions [data-action="archive"]').count(),0);
    if (stage==="ref" || stage==="patch") await snap(stage==="ref"?"publication":"mobile-publication");
    if (stage==="create"){
      await page.click('#detail-actions [data-action="retry"]');
      assert.match(await page.innerText("#confirm-copy"),/不会重发创建请求/);
      const done=page.waitForResponse(r=>r.url()===url+"/api/batch");
      await page.click("#confirm-action");
      assert.equal((await done).status(),200);
      await page.waitForSelector('#detail-actions [data-action="pause"]');
      const queued=await (await fetch(url+"/api/tasks/"+id,{headers})).json();
      assert.equal(queued.status,"queued");
      assert.equal(queued.publication_stage,stage);
      assert.equal(queued.cost_usd,0);
    }
    await page.click("#detail [data-close]");
    await page.waitForSelector("#detail-body .meta",{state:"detached"});
  }
  await page.setViewportSize({width:1360,height:880});
  console.log("Persisted publication stages, restricted actions and queued reconciliation verified");
  await page.click('#nav-panel [data-nav="prs"]');
  await page.waitForSelector('#pulls-dialog[data-phase="ready"]');
  await page.click('[data-pull-group="attention"]');
  await page.waitForSelector('#pulls-dialog[data-phase="ready"]');
  const result=page.locator('[data-pull-task="'+recheck+'"]');
  await result.waitFor();
  assert.match(await result.innerText(),/核对原 PR 的测试状态/);
  await result.click();
  await page.waitForSelector("#pr-identity-verified");
  await page.waitForSelector("#failed-pr-check:not(:disabled)");
  await snap("failed-pr");
  // Only intercept the sync POST. The board, detail and permission checks
  // use real authenticated reads. Go tests exercise the actual POST handler.
  const path=url+"/api/sync", requests=[];
  let release;
  const hold=new Promise(resolve=>{release=resolve;});
  const intercept=async route=>{
    requests.push(route.request().postDataJSON());
    await hold;
    return requests.length===1 ? route.fulfill({status:409,json:{error:"核对期间状态已变化"}}) :
      route.fulfill({status:200,json:{message:"原 PR 仍开放，已保留任务失败状态和原因，未触发返修"}});
  };
  await page.route(path,intercept);
  try {
    const sent=page.waitForRequest(r=>r.url()===path);
    await page.click("#failed-pr-check");
    await sent;
    assert.ok(await page.isDisabled("#failed-pr-check"));
    release();
    await page.waitForSelector("#detail #toast.bad:visible");
    assert.match(await page.innerText("#toast"),/核对期间状态已变化/);
    await page.setViewportSize({width:360,height:760});
    await page.waitForSelector("#failed-pr-check:not(:disabled)");
    await page.waitForSelector("#toast:visible",{state:"hidden",timeout:5500});
    assert.ok(await page.locator("#detail-actions").evaluate(el=>el.scrollWidth<=el.clientWidth+1));
    await snap("mobile-failed-pr");
    await page.click("#failed-pr-check");
    await page.waitForSelector("#detail #toast:not(.bad):visible");
    assert.match(await page.innerText("#toast"),/原 PR 仍开放/);
    assert.deepEqual(requests,[1,2].map(()=>({id:recheck,check_failed:true})));
    assert.equal((await failedDetail()).status,"failed");
  } finally {
    release();
    await page.unroute(path,intercept);
    await page.setViewportSize({width:1360,height:880});
  }
  await page.click("#attempts-open");
  const card=page.locator("#attempts-dialog .attempt-card").first();
  await card.waitFor();
  assert.match(await card.innerText(),/继续跟踪/);
  assert.match(await card.innerText(),/未调用模型，也未写入仓库/);
  await snap("repair-check");
  await page.setViewportSize({width:360,height:760});
  assert.ok(await card.evaluate(el=>el.scrollWidth<=el.clientWidth+1));
  await snap("mobile-repair-check");
  await page.click("#attempts-close");
  await page.click('#detail-actions [data-action="retry"]');
  assert.match(await page.innerText("#confirm-copy"),/手动返修.*模型.*费用/);
  const retry=page.waitForResponse(r=>r.url()===url+"/api/batch");
  await page.click("#confirm-action");
  assert.equal((await retry).status(),200);
  await page.waitForSelector('#detail-actions [data-action="pause"]');
  assert.match(await page.innerText("#detail-body"),/手动返修.*|本次派发会先核对原 PR/);
  assert.equal(await page.locator("#failed-pr-check").count(),0);
  assert.equal((await (await fetch(url+"/api/tasks/"+recheck,{headers})).json()).manual_repair,true);
  await page.click("#detail [data-close]");
  await page.waitForSelector('[data-pull-group="attention"][aria-pressed=true]');
  await page.click("#pulls-close");
  await page.setViewportSize({width:1360,height:880});
  console.log("PR status checks and one-shot manual repair authorization verified");
};
