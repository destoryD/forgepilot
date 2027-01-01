"use strict";
const assert=require("node:assert/strict");

// Two local GET projections on liveCatalog's paused controller. A disclosure
// must never fetch a workflow preview, contact a provider or submit a job.
module.exports=async function dispatchPlanUI({page,url,id,snap=async()=>{}}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  assert.match(id,/^[a-f0-9]{16}$/);
  assert.ok(await page.evaluate(()=>state.mode==="live" && state.paused && window.pilotIsAdmin()));
  const original=page.viewportSize(),theme=await page.getAttribute("html","data-theme");
  const {task,summary,tag}=await page.evaluate(async id=>({
    task:await window.pilotAPI("tasks/"+id),summary:state,tag:stateTag
  }),id);
  const other=id==="b147000000000002"?"b147000000000003":"b147000000000002";
  const quote={route:0,complexity:"standard",attempt_usd:.04};
  const role=(name,model,reserved_usd)=>({name,provider:"default",model,reserved_usd,
    timeout_seconds:180,rate_limit_retries:0,retry_delay_seconds:0});
  // The seed has a previous writer-v2 call. A future plan must be
  // distinguishable from that historical record when a preview vanishes.
  const writer={...role("实现","plan-writer-v2",.018),rate_limit_retries:2,retry_delay_seconds:4,
    fallback:{...role(undefined,"writer-backup",.006),provider:"standby",timeout_seconds:90}};
  const first={stage:"plan",wave:1,roles:[role("任务拆解","plan-v1",.006),role("风险检查","risk-v1",.004)]};
  const code={stage:"code",wave:1,roles:[writer]};
  const review={stage:"review",wave:1,roles:[role("独立审查","review-v1",.007)]};
  const last={stage:"review",wave:2,roles:[role("回归检查","qa-v1",.005)]};
  const base={...quote,reserved_usd:.04,repair:false,review_only:false,approval:"required",
    test_timeout_seconds:300,waves:[first,{...code,roles:[{...writer,advice_from:["任务拆解","风险检查"]}]},
      {...review,roles:[{...review.roles[0],advice_from:["任务拆解"]}]},
      {...last,roles:[{...last.roles[0],advice_from:[]}]}]};
  const row=summary.tasks.find(t=>t.id===id);
  const tasks=[id,other].map(key=>({...row,id:key,paused:false,status:"queued",
    title:key===id?"为已付款订单补充重复扣款检查":"核对订单取消后的退款状态"}));
  const diff="--- a/checkout.go\n+++ b/checkout.go\n@@ -1 +1 @@\n-return false\n+return paid";
  const unexpected=[];
  let detailReads=0,plan=base,extra={},operator=false,demo=false;
  const match=u=>u.origin===url && u.pathname.startsWith("/api/");
  const inject=async route=>{
    const req=route.request(),path=new URL(req.url()).pathname;
    if (req.method()!=="GET") {
      unexpected.push(path);
      return route.abort();
    }
    const item=tasks.find(t=>path==="/api/tasks/"+t.id);
    if (item) {
      const json={...task,...item,branch:"forgepilot/"+item.id,diff,error:"",queue_gate:"paused",
        dispatch_plan:plan,...extra};
      return route.fulfill({headers:{"X-State-Tag":tag,ETag:'"dispatch-'+(++detailReads)+'"'},json});
    }
    if (req.url()===url+"/api/state?view=summary") {
      const json={...summary,mode:demo?"demo":"live",tasks,
        actions:{[id]:["pause","cancel"],[other]:["pause","cancel"]},task_estimates:{[id]:quote,[other]:quote}};
      return route.fulfill({headers:{"X-State-Tag":tag,ETag:'"dispatch-summary"'},json});
    }
    if (path==="/api/access/me" && operator) {
      const response=await route.fetch({maxRedirects:0});
      return route.fulfill({response,json:{...await response.json(),role:"operator"}});
    }
    if (path.startsWith("/api/tasks/") || path.startsWith("/api/workflows/") || path.startsWith("/api/providers")) {
      unexpected.push(path);
      return route.abort();
    }
    return route.continue();
  };
  const panel=page.locator("details#dispatch-plan"),toggle=panel.locator("summary#dispatch-plan-summary");
  const warning=toggle.locator(".dp-context-warning");
  const changes=page.locator("#task-diff"),stage=s=>panel.locator('li[data-stage="'+s+'"]');
  const loaded=()=>page.waitForSelector("#detail[open]:not([aria-busy]) .meta");
  const login=async()=>{
    await page.reload();
    await page.waitForSelector("#rows .task-link");
  };
  const open=async(key=id)=>{
    await page.click('#rows tr[data-id="'+key+'"] .task-link');
    await loaded();
    assert.equal(await page.innerText("#detail-body h3"),tasks.find(t=>t.id===key).title);
  };
  const close=async()=>{
    await page.click("#detail [data-close]");
    await page.waitForSelector("#detail-body .meta",{state:"detached"});
  };
  const disclosure=async(a,b)=>{
    assert.equal(await panel.evaluate(el=>el.open),a);
    assert.equal(await changes.evaluate(el=>el.open),b);
  };
  const refresh=async next=>{
    plan=next;
    const before=detailReads;
    await page.click("#queue-gate-refresh");
    await loaded();
    assert.equal(detailReads,before+1);
  };
  const ordinary=async()=>{
    assert.equal(await page.locator("#dispatch-plan").count(),0);
    const text=await page.innerText("#detail-body");
    assert.doesNotMatch(text,/上下文不足|首次调用模型前/);
    assert.match(text,/模型路由与预留/);
    assert.ok(text.includes("预计预留 $0.04"));
    assert.doesNotMatch(text,/plan-writer-v2|writer-backup|risk-v1/);
    assert.match(text,/default \/ writer-v2/);
  };
  await page.route(match,inject);
  try {
    await page.setViewportSize({width:1360,height:880});
    await login();
    await open();
    await disclosure(false,true);
    assert.equal(await warning.count(),0);
    assert.ok((await toggle.innerText()).includes("预计预留 $0.04"));
    assert.equal(await page.locator("#detail-body h4").filter({hasText:"模型路由与预留"}).count(),0);
    const before=detailReads;
    await toggle.focus();
    await page.keyboard.press("Enter");
    await disclosure(true,true);
    assert.deepEqual(await panel.locator("li[data-stage]").evaluateAll(rows=>rows.map(r=>r.dataset.stage)),
      ["plan","code","test","review","review","approval"]);
    assert.equal(await stage("plan").locator(".dp-role").count(),2);
    assert.match(await stage("plan").innerText(),/2 个角色可并行，受可用名额限制/);
    assert.match(await stage("review").nth(1).innerText(),/第 2 组[\s\S]*回归检查/);
    assert.match(await stage("test").innerText(),/300 秒/);
    assert.match(await stage("approval").innerText(),/人工审批/);
    assert.match(await stage("code").innerText(),/180 秒.*429.*重试 2 次/);
    assert.match(await stage("code").innerText(),/plan-writer-v2/);
    assert.deepEqual(await panel.locator(".dp-advice").allInnerTexts(),
      ["规划建议来自 任务拆解、风险检查","规划建议来自 任务拆解","不接收规划建议"]);
    assert.equal(await stage("code").locator(".dp-cost").innerText(),"$0.018");
    const backup=await stage("code").locator(".dp-fallback").innerText();
    assert.ok(backup.includes("standby / writer-backup") && backup.includes("90 秒") && backup.includes("已含 $0.006"));
    assert.match(await panel.innerText(),/角色金额已含备用模型/);
    assert.ok(!(await panel.innerText()).includes("$0.046"));
    await panel.evaluate(el=>el.scrollIntoView({block:"start"}));
    await snap("dispatch-plan");
    await page.setViewportSize({width:320,height:720});
    await page.evaluate(()=>document.documentElement.dataset.theme="dark");
    await panel.evaluate(el=>el.scrollIntoView({block:"start"}));
    for (const selector of ["#dispatch-plan","#detail-body","#detail"]) {
      assert.ok(await page.locator(selector).evaluate(el=>el.scrollWidth<=el.clientWidth+1),"overflow "+selector);
    }
    await snap("mobile-dispatch-plan");
    await page.setViewportSize(original);
    await page.evaluate(t=>{document.documentElement.dataset.theme=t||"light";},theme);
    await changes.locator("summary").click();
    await disclosure(true,false);
    assert.equal(detailReads,before,"disclosure unexpectedly reloaded the task");
    await refresh({...base,approval:"conditional",test_timeout_seconds:420});
    await disclosure(true,false);
    assert.match(await stage("approval").innerText(),/按条件审批/);
    assert.match(await stage("test").innerText(),/420 秒/);
    await toggle.click();
    await disclosure(false,false);
    await changes.locator("summary").click();
    await refresh(base);
    await disclosure(false,true);
    await toggle.click();
    await close();
    await open(other);
    await disclosure(false,true);
    await toggle.click();
    await close();
    await open();
    await disclosure(false,true);
    // A later reviewer can prevent even the first paid model call. Keep the
    // warning visible in the closed summary without changing the gate or quote.
    extra={queue_gate:"ready"};
    for (const [key,name] of [["plan","规划"],["code","编码"],["review","审查"]]) {
      await refresh({...base,context_limit_stage:key});
      await disclosure(false,true);
      assert.ok(await warning.isVisible());
      assert.equal(await warning.locator("b").innerText(),name+"阶段的上下文不足");
      assert.match(await warning.innerText(),/仅任务内容.*派发后.*首次调用模型前停止.*本轮不产生模型费用.*角色的上下文上限.*精简内容后新建任务/);
      assert.equal(await toggle.locator(".dp-cost").innerText(),"预计预留 $0.04");
      assert.match(await page.innerText("#queue-gate"),/当前满足派发条件.*上下文不足.*暂停排队/);
    }
    await page.setViewportSize({width:320,height:640});
    for (const mode of ["light","dark"]) {
      await page.evaluate(t=>document.documentElement.dataset.theme=t,mode);
      await toggle.evaluate(el=>el.scrollIntoView({block:"center"}));
      for (const el of [warning,toggle,panel,page.locator("#detail-body")]) {
        assert.ok(await el.evaluate(e=>e.scrollWidth<=e.clientWidth+1),"context warning overflow in "+mode);
      }
      await page.evaluate(async()=>{
        // The button fill transitions after the theme switch.
        await new Promise(resolve=>requestAnimationFrame(resolve));
        await Promise.all(document.getAnimations().filter(a=>a instanceof CSSTransition).map(a=>a.finished.catch(()=>{})));
      });
      await snap("mobile-dispatch-context-"+mode);
    }
    await page.setViewportSize(original);
    await page.evaluate(t=>document.documentElement.dataset.theme=t||"light",theme);
    await toggle.click();
    assert.equal(await stage("code").locator(".dp-cost").innerText(),"$0.018");
    await toggle.click();
    // The reviewed patch can come from either phase, regardless of the number of earlier attempts.
    extra={review_source_attempt:1,review_retry:{queued:true}};
    for (const repair of [true,false]) {
      await refresh({...base,review_only:true,repair,waves:[review,last],attempt_usd:.012,reserved_usd:.012});
      assert.ok((await toggle.innerText()).includes("单次重审 · "+(repair?"返修补丁":"首次补丁")));
      assert.deepEqual(await panel.locator("li[data-stage]").evaluateAll(rows=>rows.map(row=>row.dataset.stage)),
        ["test","review","review","approval"]);
    }
    extra={};
    await refresh({...base,context_limit_stage:"plan",waves:[code,review,last],attempt_usd:.03,reserved_usd:.03});
    assert.equal(await warning.count(),0);
    assert.equal(await toggle.locator(".dp-cost").innerText(),"预计预留 $0.03");
    for (const value of ["<b data-dp-injection>untrusted-stage</b>","__proto__",["review"],null]) {
      await refresh({...base,context_limit_stage:value});
      assert.equal(await warning.count(),0);
      assert.equal(await panel.locator("[data-dp-injection]").count(),0);
      assert.doesNotMatch(await toggle.innerText(),/untrusted-stage|__proto__/);
    }
    // Untrusted role and model labels must not become nodes or executable markup.
    const marker="<script>window.dispatchLabelRan=true</script>";
    const names={...writer,name:marker,model:'</code><b data-dp-injection>writer</b>'};
    await refresh({...base,waves:[first,{...code,roles:[names]},review,last]});
    assert.equal(await page.locator("#detail-body script,#detail-body [data-dp-injection]").count(),0);
    assert.equal(await page.evaluate(()=>window.dispatchLabelRan),undefined);
    if (await panel.count()) {
      await toggle.click();
      assert.ok((await panel.innerText()).includes(marker));
    } else await ordinary();
    for (const invalid of [undefined,null,{...base,complexity:"unexpected"},{...base,complexity:["standard"]},
      {...base,waves:[first,{...code,roles:[{...writer,advice_from:["不存在"]}]},review,last]},
      {...base,waves:[first,{...code,roles:[{...writer,advice_from:null}]},review,last]},
      {...base,approval:"unexpected"},{...base,test_timeout_seconds:0},
      {...base,waves:[code,first,review,last]},{...base,waves:[first,code,review]},
      {...base,attempt_usd:.046,reserved_usd:.046},{...base,review_only:true},
      {...base,waves:[first,{...code,roles:[{...writer,name:"\u200b\u0300"}]},review,last]},
      {...base,waves:[first,{...code,roles:[{...writer,timeout_seconds:"180"}]},review,last]}]) {
      await refresh(invalid);
      await ordinary();
    }
    extra={status:"running"};
    await refresh({...base,context_limit_stage:"review"});
    await ordinary();
    await close();
    extra={};
    for (const mode of ["operator","demo"]) {
      operator=mode==="operator";
      demo=mode==="demo";
      await login();
      await open();
      await ordinary();
      await close();
    }
    assert.deepEqual(unexpected,[]);
    console.log("Read-only dispatch plan, role estimates, disclosure state and safe legacy fallback verified");
  } finally {
    await page.unroute(match,inject);
    await page.setViewportSize(original);
    await login();
  }
};
