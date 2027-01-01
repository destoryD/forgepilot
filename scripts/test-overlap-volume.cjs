"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");
const path=require("node:path");
const {createHash}=require("node:crypto");
const digest=v=>createHash("sha256").update(JSON.stringify(v)).digest("hex");

// Three independently reviewed patches share a single path. Another approver
// rejects one while the browser is reading the first. All requests go to the
// paused controller on a disposable copy, with no runner or publication.
module.exports=async function overlapVolume({page,url,repo,data,headers,snap,startControl,stopControl}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  const original=fs.readFileSync(path.join(data,"live.json")),state=JSON.parse(original);
  assert.ok(state.mode==="live" && state.schema_version===10 && state.paused &&
    !state.restore_review && !state.inflight_calls && !state.pending && !state.publication_proofs);
  const when=new Date().toISOString().replace(/\.\d{3}Z$/,"Z");
  const {daily_prs}=JSON.parse(fs.readFileSync(path.join(data,"live-config.json"),"utf8"));
  assert.ok(Number.isSafeInteger(daily_prs) && daily_prs>0);
  state.day=when.slice(0,10);
  state.today_prs=daily_prs;
  const filename="internal/payment_test.go",scope=digest([repo.name,repo.base,repo.paths,repo.exclude_paths]);
  const ids=["ba5e000000012301","ba5e000000012302","ba5e000000012303"];
  const [first,second,third]=ids;
  state.pending={};
  for (const [i,id] of ids.entries()) {
    assert.ok(!state.tasks.some(t=>t.id===id));
    const title=["补充支付成功回归测试","验证重复付款处理","检查撤销付款状态"][i];
    const branch="forgepilot/"+id,line=["// Confirm completed payments.","// Ignore duplicate payments.","// Check cancelled payments."][i];
    const pub={Repo:repo.name,Base:repo.base,BaseSHA:"a".repeat(40),Branch:branch,Title:title,Body:"nonpublic-overlap-fixture",
      ExpectedHead:"",ExpectedPR:0,PreparedAt:when,Original:{[filename]:"// TODO\n"},Changes:{[filename]:line+"\n"}};
    state.pending[id]=pub;
    state.tasks.unshift({id,repo:repo.name,base:repo.base,branch,source:"manual",key:digest([id]),title,files:[filename],
      status:"awaiting_approval",attempt:1,max_attempts:2,created_at:when,updated_at:when,path_info:{scope},
      journal_digest:digest(pub),approval_id:digest(["approved-patch",id]),
      diff:"--- a/"+filename+"\n+++ b/"+filename+"\n@@ -1,1 +1,1 @@\n-// TODO\n+"+line+"\n"});
  }
  const folder=fs.mkdtempSync(path.join(data,"overlap-")),volume=path.join(folder,"live.json");
  const get=async route=>{
    const res=await fetch(url+"/api/"+route,{headers,redirect:"error"});
    assert.equal(res.status,200);
    const json=await res.json();
    assert.ok(!JSON.stringify(json).includes("nonpublic-overlap-fixture"));
    return json;
  };
  const detail=id=>get("tasks/"+id);
  const approve=task=>({id:task.id,approval_id:task.approval_id,decision:"approve",feedback:"",
    overlap_confirmed:true,overlap_revision:task.publication_overlap.revision});
  const decide=async(body,code)=>{
    const res=await fetch(url+"/api/decide",{headers:{...headers,"Content-Type":"application/json"},
      method:"POST",body:JSON.stringify(body),redirect:"error"});
    assert.equal(res.status,code);
  };
  const open=async id=>{
    await page.goto(url);
    await page.waitForSelector("#rows .task-link");
    await page.evaluate(id=>window.openPilotTask(id),id);
    await page.waitForSelector("#publication-overlap");
    assert.ok(await page.evaluate(()=>state.paused && state.mode==="live"));
  };
  const clickDecision=async body=>{
    const posted=page.waitForResponse(r=>r.url()===url+"/api/decide" && r.request().method()==="POST");
    await page.click("#confirm-action");
    const response=await posted;
    assert.equal(response.status(),200);
    assert.deepEqual(response.request().postDataJSON(),body);
  };
  const button=name=>page.locator("#detail-actions").getByRole("button",{name,exact:true});
  const check="#overlap-checked",ack="#overlap-ack",panel="#publication-overlap";
  const quota="#approval-quota",waiting=/新 PR 名额已用完.*仍可批准.*等待期间保留补丁.*不会重新生成.*UTC 零点重置或名额恢复.*基准提交已变.*计费/;
  const approveButton=button("批准发布"),rejectButton=button("退回修改");
  const verifyGate=async()=>{
    await approveButton.click();
    await page.waitForSelector(ack);
    assert.match(await page.innerText("#confirm-copy"),waiting);
    assert.ok(!await page.isChecked(check) && await page.isDisabled("#confirm-action"));
    await page.check(check);
    await page.waitForSelector("#confirm-action:enabled");
  };
  try {
    fs.writeFileSync(volume,JSON.stringify(state),{flag:"wx"});
    await startControl(folder);
    const before=await get("state");
    assert.ok(before.paused && !before.pending && !before.publication_proofs);
    assert.equal(before.pr_limit,daily_prs);
    assert.equal(before.today_prs,daily_prs);
    const a=await detail(first),b=await detail(second),c=await detail(third);
    assert.equal(a.publication_overlap.total,2);
    assert.match(a.publication_overlap.revision,/^[0-9a-f]{64}$/);
    assert.equal(b.publication_overlap.blocked,false);
    await decide({id:first,approval_id:a.approval_id,decision:"approve"},409);
    await open(first);
    assert.equal(await page.locator(panel+" li").count(),2);
    assert.match(await page.innerText(quota),waiting);
    await page.locator(quota).scrollIntoViewIfNeeded();
    await snap("approval-quota");
    await verifyGate();
    // The first approval ID stays valid, but its checked list is stale.
    await decide({id:third,approval_id:c.approval_id,decision:"reject",feedback:"请单独提交撤销用例"},200);
    await page.waitForSelector("#confirm[open]",{state:"detached"});
    await page.waitForFunction(()=>document.querySelectorAll("#publication-overlap li").length===1);
    const updated=await detail(first),peer=await detail(second);
    assert.equal(updated.approval_id,a.approval_id);
    assert.notEqual(updated.publication_overlap.revision,a.publication_overlap.revision);
    assert.equal(updated.publication_overlap.items[0].task_id,second);
    await decide(approve(a),409);
    await verifyGate();
    assert.ok((await page.innerText(ack)).includes(filename));
    assert.ok(!(await page.innerText(ack)).includes(third));
    await page.waitForSelector("#toast:visible",{state:"hidden",timeout:5000});
    await snap("overlap-volume-confirm");
    await clickDecision(approve(updated));
    await page.waitForSelector(panel,{state:"detached"});
    await decide(approve(updated),409);
    await decide(approve(peer),409);
    await page.goto("about:blank");
    await stopControl();
    const saved=JSON.parse(fs.readFileSync(volume,"utf8"));
    assert.ok(saved.paused && !saved.inflight_calls && !saved.pending[third]);
    assert.deepEqual(saved.pending[first],state.pending[first]);
    assert.deepEqual(saved.pending[second],state.pending[second]);
    assert.deepEqual(Object.keys(saved.publication_proofs),[first]);
    assert.equal(saved.publication_proofs[first].stage,"ready");
    const records=saved.access.audit.filter(e=>e.action==="publication.overlap");
    assert.equal(records.length,1);
    assert.equal(records[0].target_id,digest(first).slice(0,24));

    await startControl(folder);
    const after=await get("state?view=summary"),queued=await detail(first),blocked=await detail(second);
    assert.ok(after.paused && !after.pending && !after.publication_proofs);
    assert.equal(after.spent_usd,before.spent_usd);
    assert.equal(after.today_prs,before.today_prs);
    assert.equal(queued.status,"queued");
    assert.equal(queued.reserved_pr,false);
    assert.equal(queued.diff,a.diff);
    assert.equal(queued.attempt,1);
    assert.ok(!queued.approval_id && !queued.publication_overlap);
    assert.equal(blocked.approval_id,b.approval_id);
    assert.deepEqual(blocked.publication_overlap,{total:1,blocked:true,
      items:[{task_id:first,kind:"publishing",shared:1,paths:[filename]}]});
    await decide(approve(peer),409);
    await open(second);
    assert.match(await page.innerText(panel),/暂不可批准/);
    assert.equal(await page.locator(quota).count(),0);
    assert.equal(await approveButton.count(),0);
    await page.locator(panel).scrollIntoViewIfNeeded();
    await snap("overlap-volume-blocked");
    await rejectButton.click();
    assert.doesNotMatch(await page.innerText("#confirm-copy"),/名额/);
    assert.ok(await page.isHidden(ack));
    const end="请在已批准的补丁发布后同步修改。";
    const feedback="🟢".repeat(1000-[...end].length-2)+"\n\t"+end;
    const field=page.locator("#feedback"),hint=page.locator("#feedback-hint");
    const size=page.viewportSize();
    assert.equal(await field.getAttribute("aria-describedby"),"feedback-hint");
    await field.fill("  \n\t ");
    assert.ok(await page.isDisabled("#confirm-action"));
    await field.fill("需要修改\u0007此处");
    assert.match(await hint.textContent(),/无效字符/);
    assert.ok(await page.isDisabled("#confirm-action"));
    await field.fill(feedback+"尾");
    assert.equal(await field.inputValue(),feedback+"尾");
    assert.match(await hint.textContent(),/超出 1 个字符/);
    assert.equal(await field.getAttribute("aria-invalid"),"true");
    assert.ok(await page.isDisabled("#confirm-action"));
    for (const width of [1360,320]) {
      await page.setViewportSize({width,height:width===320?740:880});
      await field.evaluate(el=>el.scrollTop=el.scrollHeight);
      await page.waitForSelector("#feedback-hint");
      assert.ok(await page.locator("#confirm,#reject-reason,#feedback,#feedback-hint").evaluateAll(nodes=>
        nodes.length===4 && nodes.every(el=>el.clientWidth && el.scrollWidth<=el.clientWidth+1 &&
          el.getBoundingClientRect().right<=innerWidth+1)));
      await snap((width===320?"mobile-":"")+"approval-feedback");
    }
    await field.fill("\u0085"+feedback+"\u3000");
    assert.equal(await hint.textContent(),"1000 / 1000");
    assert.equal(await field.getAttribute("aria-invalid"),null);
    assert.ok(await page.isEnabled("#confirm-action"));
    await clickDecision({id:second,approval_id:b.approval_id,decision:"reject",feedback});
    await page.setViewportSize(size);
    assert.equal(await field.inputValue(),"");
    assert.equal((await detail(second)).status,"failed");
    assert.equal((await detail(first)).status,"queued");
    console.log("Real overlap approvals, live invalidation, one-shot audit and publishing block survived restart without dispatch");
  } finally {
    await page.goto("about:blank").catch(()=>{});
    await stopControl();
    assert.equal(path.dirname(folder),path.resolve(data));
    fs.rmSync(folder,{recursive:true,force:true});
    assert.ok(fs.readFileSync(path.join(data,"live.json")).equals(original));
  }
};
