"use strict";
const fs=require("node:fs");
const assert=require("node:assert/strict");
const {createHash}=require("node:crypto");
const digest=value=>createHash("sha256").update(JSON.stringify(value)).digest("hex");

// An isolated paused state file, consumed by the real controller. The control
// service and browser never receive a fake GET response in this exercise.
module.exports=async function publicationVolume({page,url,repo,volume,headers,snap,startControl}) {
  const state=JSON.parse(fs.readFileSync(volume,"utf8"));
  assert.ok(state.paused && state.mode==="live" && state.schema_version===6);
  assert.ok(!state.pending && !state.publication_proofs);
  const when=new Date().toISOString().replace(/\.\d{3}Z$/,"Z");
  const scope=digest([repo.name,repo.base,repo.paths,repo.exclude_paths]);
  const filename="internal/summary.txt",files=[filename];
  const stages=["ref","create","patch","legacy"];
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
  fs.writeFileSync(volume,JSON.stringify(state));
  await startControl();
  const response=await fetch(url+"/api/state",{headers});
  assert.equal(response.status,200);
  const body=await response.json();
  assert.ok(!body.pending && !body.publication_proofs && body.paused);
  await page.goto(url);
  await page.waitForSelector("#rows .task-link");
  for(const [i,id] of ids.entries()){
    const stage=stages[i];
    const detail=await (await fetch(url+"/api/tasks/"+id,{headers})).json();
    assert.equal(detail.publication_stage,stage);
    assert.ok(!JSON.stringify(detail).includes("f".repeat(64)));
    if (stage==="patch") await page.setViewportSize({width:360,height:760});
    await page.evaluate(id=>window.openPilotTask(id),id);
    await page.waitForSelector("#publication-note");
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
  await page.evaluate(id=>window.openPilotTask(id),recheck);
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
  assert.equal((await (await fetch(url+"/api/tasks/"+recheck,{headers})).json()).manual_repair,true);
  await page.click("#detail [data-close]");
  await page.setViewportSize({width:1360,height:880});
  console.log("PR status checks and one-shot manual repair authorization verified");
};
