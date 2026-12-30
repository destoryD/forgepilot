"use strict";
const assert=require("node:assert/strict");

// Intercept all writes and replace only the authorized local projections.
// Never submit a decision to the actual controller or contact GitHub.
module.exports=async function publicationOverlapUI({page,url,id,token,snap=async()=>{}}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  assert.match(id,/^[0-9a-f]{16}$/);
  assert.ok(await page.evaluate(()=>state.mode==="live" && state.paused && window.pilotIsAdmin()));
  const endpoint=url+"/api/tasks/"+id,board=url+"/api/state?view=summary",who=url+"/api/access/me";
  const panel="#publication-overlap",check="#overlap-checked",confirm="#confirm-action",ack="#overlap-ack";
  const quota="#approval-quota",copy="#confirm-copy",full={today_prs:835,pr_limit:835};
  const waiting=/新 PR 名额已用完.*仍可批准.*等待期间保留补丁.*不会重新生成.*UTC 零点重置或名额恢复.*核验.*基准提交已变.*计费/;
  const button=name=>page.locator("#detail-actions").getByRole("button",{name,exact:true});
  const approve=button("批准发布"),reject=button("退回修改"),original=page.viewportSize();
  const cases=[],unexpected=[],observed=[];
  const first={task_id:"b".repeat(16),kind:"approval",shared:2,paths:["internal/payment.go","internal/payment_test.go"]};
  const second={task_id:"c".repeat(16),kind:"pull",pr_number:123,shared:1,paths:["internal/payment.go"]};
  const offer={total:2,blocked:false,revision:"1".repeat(64),items:[first,second]};
  const blocked={total:1,blocked:true,items:[{...first,same_patch:true}]};
  const body={id,approval_id:"e".repeat(64),decision:"approve",feedback:""};
  const accepted=revision=>({...body,overlap_confirmed:true,overlap_revision:revision});
  let role="operator",status="awaiting_approval",overlap,restore=false,extra={},version=1,usage=full;
  const match=u=>u.origin===url && u.pathname.startsWith("/api/");
  const inject=async route=>{
    const req=route.request(),path=req.url();
    if (req.method()==="POST" && path===url+"/api/decide" && cases.length) {
      const item=cases.shift();
      observed.push(req.postDataJSON());
      overlap=item.next;
      if (item.status===200) status=item.result;
      return route.fulfill({status:item.status,json:item.status===200 ? {message:"审批已记录"} : {error:"审批状态已变化"}});
    }
    if (req.method()!=="GET") {
      unexpected.push(path);
      return route.abort();
    }
    if (![board,who,endpoint].includes(path)) return route.continue();
    const headers={...req.headers()};
    delete headers["if-none-match"];
    const response=await route.fetch({headers,maxRedirects:0});
    if (response.status()!==200) return route.fulfill({response});
    const json=await response.json();
    if (path===who) {
      json.role=role;
      if (role==="approver") json.scope="selected";
    }
    if (path===board) {
      Object.assign(json,usage);
      json.restore_required=restore;
      json.actions[id]=[];
      json.tasks.find(t=>t.id===id).status=status;
    }
    if (path===endpoint) Object.assign(json,{status,approval_id:body.approval_id,pr_number:0,pr_url:"",reserved_pr:false,
      publication_overlap:restore?undefined:overlap,title:"避免重复记录付款状态",agent_calls:[],error:"",logs:[],
      diff:"@@ -11 +11 @@\n-return false\n+return paid",summary:"更新付款状态校验"},extra);
    await route.fulfill({response,json,headers:{...response.headers(),"x-state-tag":"overlap-"+version}});
  };
  const reload=async name=>{
    role=name;
    await page.reload();
    await page.waitForSelector("#rows .task-link");
  };
  const open=async value=>{
    status="awaiting_approval";
    overlap=value;
    await page.evaluate(id=>window.openPilotTask(id),id);
    await page.waitForSelector("#detail-body .meta");
  };
  const close=async()=>{
    await page.click("#detail [data-close]");
    await page.waitForSelector("#detail-body .meta",{state:"detached"});
  };
  const layout=async selector=>assert.ok(await page.locator(selector).evaluate(el=>el.scrollWidth<=el.clientWidth+1),"overflow "+selector);
  const refresh=async()=>{
    version++;
    await page.evaluate(()=>window.refreshPilot());
    await page.waitForSelector("#detail:not([aria-busy]) .meta");
  };
  async function submit(response,expected) {
    const before=observed.length;
    cases.push(response);
    // A conflict can leave both the summary and approval ID unchanged.
    const result=page.waitForResponse(r=>r.url()===url+"/api/decide");
    const read=response.status===401 ? null : page.waitForResponse(r=>r.url()===endpoint);
    await page.locator(confirm).evaluate(el=>{el.click();el.click();});
    assert.equal((await result).status(),response.status);
    if (read) {
      assert.equal((await read).request().headers()["if-none-match"],undefined);
      await page.waitForSelector("#detail:not([aria-busy]) .meta");
    }
    assert.equal(observed.length,before+1);
    assert.deepEqual(observed.at(-1),expected);
    assert.equal(await page.isChecked(check),false);
  }
  await page.route(match,inject);
  try {
    for (const name of ["operator","viewer"]) {
      await reload(name);
      await open({...offer,revision:undefined});
      assert.match(await page.innerText(panel),/需额外确认/);
      assert.equal(await page.locator(quota).count(),0);
      assert.equal(await approve.count()+await reject.count(),0);
      await close();
    }
    await reload("admin");
    for (const invalid of [null,{...offer,total:3},{...offer,revision:undefined},{...offer,revision:"INVALID"},
      {...offer,items:[first,first]},{...offer,items:[first,{...second,kind:"unknown"}]},
      {...offer,items:[first,{...second,pr_number:-1}]},{...offer,items:[first,{...second,paths:[]}]},
      {...offer,hidden:true},{...offer,items:[first,{...second,kind:"publishing"}]},
      {...offer,items:[{...first,same_patch:true},second]},{...blocked,revision:offer.revision},
      {...offer,items:[{...first,tree_conflict:true},second]}]) {
      await open(invalid);
      assert.match(await page.innerText(panel),/不完整/);
      assert.equal(await page.locator(quota).count(),0);
      assert.equal(await page.locator(panel+" li").count(),0);
      assert.equal(await approve.count(),0);
      await close();
    }
    for (const patch of [{diff:"",base:"",branch:""},{repo:"hidden/repository"},{status:"failed"}]) {
      extra=patch;
      await open(offer);
      assert.equal(await page.locator(panel).count(),0);
      assert.equal(await page.locator(quota).count(),0);
      assert.equal(await approve.count(),0);
      await close();
    }
    for (const patch of [{reserved_pr:true},{reserved_pr:undefined},{pr_number:73,pr_identity:"verified"},{pr_number:undefined}]) {
      extra=patch;
      await open(undefined);
      assert.equal(await page.locator(quota).count(),0);
      await approve.click();
      assert.doesNotMatch(await page.innerText(copy),/名额/);
      await page.keyboard.press("Escape");
      await close();
    }
    extra={};
    // A new state tag can change only usage. The patch and its approval ID
    // stay unchanged while the confirmation is open.
    await open(undefined);
    assert.match(await page.innerText(quota),waiting);
    assert.equal(await approve.getAttribute("aria-describedby"),"approval-quota");
    await approve.click();
    assert.match(await page.innerText(copy),waiting);
    assert.doesNotMatch(await page.innerText(copy),/835/);
    for (const patch of [{today_prs:undefined},{pr_limit:undefined},{today_prs:null},{pr_limit:0},
      {today_prs:"835"},{pr_limit:834.5},{today_prs:-1}]) {
      usage={...full,...patch};
      await refresh();
      assert.ok(await page.isHidden("#pr-progress"));
      assert.equal(await page.locator(quota).count(),0);
      assert.doesNotMatch(await page.innerText(copy),/名额/);
      assert.ok(await page.isEnabled(confirm));
    }
    usage={...full,today_prs:834};
    await refresh();
    assert.ok(!await page.isHidden("#pr-progress"));
    assert.equal(await page.locator(quota).count(),0);
    assert.doesNotMatch(await page.innerText(copy),/名额/);
    usage={...full,today_prs:836};
    await refresh();
    assert.match(await page.innerText(quota),waiting);
    assert.match(await page.innerText(copy),waiting);
    assert.doesNotMatch(await page.innerText(copy),/835|836/);
    await page.keyboard.press("Escape");
    await close();
    usage=full;
    await open({hidden:true,total:0,items:[],blocked:true});
    assert.match(await page.innerText(panel),/不可见/);
    assert.equal(await page.locator(quota).count(),0);
    assert.doesNotMatch(await page.innerText(panel),/0 项|internal|PR #/);
    assert.equal(await approve.count(),0);
    await close();
    await open({total:1,items:[{...first,tree_conflict:true}],blocked:true});
    assert.match(await page.innerText(panel),/文件与目录冲突/);
    assert.equal(await approve.count(),0);
    await close();
    const paths=[...first.paths,"internal/<b>test</b>.go","internal/"+"long-".repeat(32)+"test.go","internal/order.go"];
    const items=Array.from({length:8},(_,n)=>({...first,task_id:n.toString(16).repeat(16),kind:n?"approval":"publishing"}));
    Object.assign(items[0],{paths,shared:11});
    await open({total:10,items,blocked:true,hidden:true});
    assert.match(await page.innerText(panel),/仅列出前 8 项.*待核对/);
    assert.match(await page.innerText(panel),/另有 6 个/);
    assert.equal(await page.locator(panel+" li").count(),8);
    assert.equal(await page.locator(panel+" bdi b").count(),0);
    assert.equal(await approve.count(),0);
    await page.setViewportSize({width:375,height:812});
    await page.focus(panel+" ol");
    await layout(panel+" ol");
    await close();
    await page.setViewportSize(original);
    await open(blocked);
    assert.equal(await approve.count(),0);
    assert.equal(await page.locator(quota).count(),0);
    assert.match(await page.innerText(panel),/相同补丁/);
    await snap("blocked-publication-overlap");
    await reject.click();
    assert.doesNotMatch(await page.innerText(copy),/名额/);
    assert.ok(await page.isHidden(ack) && await page.isDisabled(confirm));
    await page.fill("#feedback","  请合并相同改动  ");
    await submit({status:200,result:"failed"},{...body,decision:"reject",feedback:"请合并相同改动"});
    await close();
    await reload("approver");
    await page.waitForSelector("#scope-notice");
    await open(undefined);
    assert.equal(await page.locator(panel).count(),0);
    assert.match(await page.innerText(quota),waiting);
    assert.doesNotMatch(await page.innerText(quota),/835/);
    await approve.click();
    assert.ok(await page.isHidden(ack) && await page.isEnabled(confirm));
    await submit({status:409,next:offer},body);
    assert.match(await page.innerText(panel),/PR #123/);
    assert.equal(await page.locator(panel+" a").count(),0);
    assert.ok(!(await page.innerText(panel)).includes(offer.revision));
    await page.locator(panel).scrollIntoViewIfNeeded();
    await page.waitForSelector("#toast",{state:"hidden"});
    await snap("publication-overlap");
    await page.setViewportSize({width:375,height:812});
    await page.locator(panel).scrollIntoViewIfNeeded();
    await layout("#detail-body");
    await layout(panel);
    await layout(quota);
    await snap("mobile-publication-overlap");
    await approve.click();
    assert.ok(await page.isDisabled(confirm) && !await page.isChecked(check));
    assert.match(await page.innerText(copy),waiting);
    await layout("#confirm");
    await snap("mobile-approval-quota");
    usage={...full,pr_limit:836};
    await refresh();
    assert.doesNotMatch(await page.innerText(copy),/名额/);
    assert.ok(await page.isDisabled(confirm) && !await page.isChecked(check));
    usage=full;
    await refresh();
    assert.match(await page.innerText(copy),waiting);
    assert.ok(await page.isDisabled(confirm) && !await page.isChecked(check));
    await page.check(check);
    await page.keyboard.press("Escape");
    await approve.click();
    assert.ok(await page.isDisabled(confirm) && !await page.isChecked(check));
    await page.check(check);
    restore=true;
    await refresh();
    await page.waitForSelector("#confirm[open]",{state:"detached"});
    assert.ok(await approve.isDisabled());
    assert.equal(await page.locator(quota).count(),0);
    restore=false;
    await refresh();
    await approve.click();
    await page.check(check);
    overlap={...offer,revision:"2".repeat(64)};
    await refresh();
    await page.waitForSelector("#confirm[open]",{state:"detached"});
    await approve.click();
    assert.ok(await page.isDisabled(confirm) && !await page.isChecked(check));
    await page.focus(check);
    await page.keyboard.press("Space");
    assert.ok(await page.isEnabled(confirm));
    await page.evaluate(async()=>{
      document.documentElement.dataset.theme="dark";
      await new Promise(requestAnimationFrame);
      await Promise.allSettled(document.getAnimations().filter(a=>a instanceof CSSTransition).map(a=>a.finished));
    });
    await layout("#confirm");
    await layout(ack+" ol");
    await snap("dark-publication-overlap");
    await submit({status:409,next:offer},accepted("2".repeat(64)));
    await approve.click();
    assert.ok(await page.isDisabled(confirm) && !await page.isChecked(check));
    await page.check(check);
    await submit({status:200,result:"queued"},accepted(offer.revision));
    assert.equal(await approve.count(),0);
    assert.equal(await page.locator(quota).count(),0);
    await close();
    await open(offer);
    await approve.click();
    await page.check(check);
    await submit({status:401},accepted(offer.revision));
    await page.waitForSelector("#login[open]");
    assert.equal(await page.locator(panel).count(),0);
    assert.ok(!await page.innerText("#overlap-check-list"));
    assert.deepEqual(unexpected,[]);
    assert.equal(observed.length,5);
    console.log("Publication overlap visibility, hard stops, extra consent, stale revisions, 401 and one-shot decisions verified");
  } finally {
    await page.unroute(match,inject);
    await page.setViewportSize(original);
    await page.reload();
    if (await page.evaluate(()=>!sessionStorage.getItem("forgepilot-token"))) {
      await page.fill("#token",token);
      await page.click("#login-form .primary");
    }
    await page.waitForSelector("#rows .task-link");
  }
};
