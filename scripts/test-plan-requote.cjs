"use strict";
const assert=require("node:assert/strict");
const {randomUUID}=require("node:crypto");

// Run after test-plan-window in the disposable live UI. Every write must
// match a single expected request and is answered entirely in this page.
module.exports=async ({page,url,snap=async()=>{}})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  assert.ok(await page.evaluate(()=>state.mode==="live" && window.pilotIsAdmin() && !state.restore_required));
  await page.waitForFunction(()=>state.paused || !document.querySelector("#runner-warning").hidden);
  const viewport=page.viewportSize(), endpoint=url+"/api/goals/plan";
  const path="internal/orders/refund.go",indexed_at="2026-10-05T11:00:00Z";
  const pricing={provider:"default",model:"planner-v1",remaining:12};
  const calls=[],unexpected=[];
  let next,revision,quotes=0;
  const route=async intercept=>{
    const req=intercept.request(),target=new URL(req.url());
    if(target.origin===url && req.method()==="GET") {
      if(target.pathname!=="/api/knowledge") return intercept.fallback();
      return intercept.fulfill({json:{repo:target.searchParams.get("repo"),base:"main",indexed:true,
        sha:"b".repeat(40),indexed_at,truncated:false,files:[{path,language:"Go",symbols:[]}],file_matches:1,page:1,pages:1}});
    }
    if(req.method()==="POST" && req.url()===next?.url) {
      const {json,status}=next;
      next=undefined;
      if(req.url()===endpoint) calls.push(req.postDataJSON());
      return status==="lost"?intercept.abort("failed"):intercept.fulfill({json,status});
    }
    unexpected.push(req.method()+" "+target.pathname);
    return intercept.abort("blockedbyclient");
  };
  const el=id=>page.locator("#goal-plan-"+id);
  const send=async (button,suffix,json,status=200)=>{
    const target=endpoint+suffix;
    next={url:target,status,json};
    const [event]=await Promise.all([
      status==="lost"?page.waitForEvent("requestfailed",r=>r.url()===target):
        page.waitForResponse(r=>r.url()===target && r.request().method()==="POST"),
      el(button).click()
    ]);
    if(status!=="lost") assert.equal(event.status(),status);
    await page.locator('#goal-plan[aria-busy="false"]').waitFor();
    assert.equal(next,undefined);
    assert.deepEqual(unexpected,[]);
    return (status==="lost"?event:event.request()).postDataJSON();
  };
  const preview=async (input,fresh=false,button=fresh?"requote":"preview")=>{
    const count=calls.length;
    revision=(++quotes).toString(16).padStart(64,"0");
    const paths=input.context_paths?{context_paths:[path],indexed_at,truncated:false,prompt_bytes:407}:{};
    const body=await send(button,"/preview",{...pricing,...paths,revision,
      estimate_usd:fresh ? .05 : .04,receipt_window:"a".repeat(64)});
    assert.deepEqual(body,input);
    assert.equal(calls.length,count);
    assert.ok(await el("offer").isVisible());
    assert.ok(await el("requote").isHidden());
    assert.equal(await el("new-note").isVisible(),fresh);
    if(fresh) {
      assert.match(await el("new-note").innerText(),/新.*编号.*可能产生费用/);
      assert.match(await el("confirm").innerText(),/确认新请求/);
      assert.match(await el("price").innerText(),/0\.05/);
    }
    if(input.context_paths) {
      assert.ok(await el("confirm").isDisabled());
      assert.ok(!await page.isChecked("#goal-index-confirm"));
      await page.check("#goal-index-confirm");
    }
    assert.ok(await el("confirm").isEnabled());
  };
  // Deliberately use identical text for trusted and ambiguous failures.
  const conflict={code:"conflict",error:"网关拒绝请求，未执行、未计费。",request_id:"fixture"};
  const reject=async (input,json,status,allowed)=>{
    const body=await send("confirm","",json,status);
    const key=body.idempotency_key;
    assert.match(key,/^[0-9a-f-]{36}$/);
    assert.deepEqual(body,{...input,revision,confirm:true,idempotency_key:key,
      ...(input.context_paths?{context_confirmed:true}:{})});
    assert.equal(await el("requote").isVisible(),allowed);
    assert.ok(await el("offer").isHidden());
    assert.ok(await el("original").isVisible());
    return key;
  };
  const shot=async (width,height,name)=>{
    await page.setViewportSize({width,height});
    await el("rejected").evaluate(node=>node.scrollIntoView({block:"center",behavior:"instant"}));
    for(const selector of ["html","#goal-form","#goal-plan","#goal-plan-tools","#goal-plan-rejected","#goal-plan-requote"]) {
      assert.ok(await page.locator(selector).evaluate(node=>{
        const box=node.getBoundingClientRect();
        return box.width>0 && box.left>=-1 && box.right<=innerWidth+1 && node.scrollWidth<=node.clientWidth+1;
      }),selector+" overflow at "+width);
    }
    await snap(name);
  };
  await page.route("**/*",route);
  try {
    await page.click("#goals-open");
    await page.click("#goal-new");
    const input={repo:await page.inputValue("#goal-repo"),title:"核对退款 "+randomUUID().slice(0,8),description:"保留原审批流程"};
    assert.ok(input.repo);
    await page.fill("#goal-title",input.title);
    await page.fill("#goal-description",input.description);
    await page.locator("[data-goal-title]").first().fill("保留人工验收项");
    await page.click("#goal-plan summary");
    let original;
    for(const [status,json] of [[409,conflict],[409,{...conflict,rejection:"unknown"}],
      [409,{...conflict,code:"unavailable",rejection:"request"}],[404,{...conflict,rejection:"binding"}]]) {
      await preview(input);
      const key=await reject(input,json,status,false);
      original??=key;
      assert.equal(key,original);
    }
    await preview(input);
    assert.equal(await reject(input,{...conflict,rejection:"binding"},409,true),original);
    await preview(input,true);
    // An unconfirmed quote must leave exact lookup bound to the old key.
    const miss={...conflict,code:"not_found",rejection:"request"};
    assert.deepEqual(await send("original","/replay",miss,404),{...input,idempotency_key:original});
    assert.ok(await el("requote").isHidden() && await el("offer").isHidden());
    input.title+="（参数检查）";
    await page.fill("#goal-title",input.title);
    await preview(input);
    const second=await reject(input,{...conflict,rejection:"request"},409,true);
    await page.fill("#goal-title",input.title+"改");
    await page.fill("#goal-title",input.title);
    assert.ok(await el("requote").isHidden());
    assert.deepEqual(await send("original","/replay",miss,404),{...input,idempotency_key:second});

    await page.check("#goal-index-enable");
    await page.check("#goal-index-results input");
    input.context_paths=[path];
    await preview(input);
    const old=await reject(input,{...conflict,rejection:"unavailable"},409,true);
    assert.match(await el("requote-note").innerText(),/未执行.*未计费.*可能产生费用/);
    await shot(1360,880,"plan-requote");
    await shot(320,760,"mobile-plan-requote");
    const count=calls.length;
    assert.deepEqual(await send("requote","/preview",null,"lost"),input);
    assert.ok(await el("requote").isVisible() && await el("offer").isHidden());
    assert.match(await el("status").innerText(),/估价未调用模型/);
    assert.deepEqual(await send("requote","/preview",{...pricing,revision}),input);
    assert.ok(await el("requote").isVisible() && await el("offer").isHidden());
    assert.equal(calls.length,count);
    await preview(input,true);
    await preview(input,true,"preview");
    const submitted=await send("confirm","",null,"lost");
    const fresh=submitted.idempotency_key;
    assert.match(fresh,/^[0-9a-f-]{36}$/);
    assert.notEqual(fresh,old);
    assert.deepEqual(submitted,{...input,revision,confirm:true,idempotency_key:fresh,context_confirmed:true});
    assert.ok(await el("requote").isHidden() && await el("new-note").isHidden());
    assert.match(await el("confirm").innerText(),/重试原请求/);
    assert.deepEqual(await send("original","/replay",miss,404),{...input,idempotency_key:fresh});
    assert.ok(await el("requote").isHidden());
    const replay={...pricing,replayed:true,cost_usd:.025,steps:[{title:"核对退款明细"}]};
    assert.deepEqual(await send("confirm","",replay),submitted);
    assert.match(await el("status").innerText(),/未重复调用/);
    assert.equal(await page.locator("[data-goal-title]").first().inputValue(),"保留人工验收项");
    page.once("dialog",d=>d.accept());
    await page.click("#goal-close");
    await page.locator("#task-workspace").waitFor();
    assert.deepEqual(unexpected,[]);
  } finally {
    await page.unroute("**/*",route);
    await page.setViewportSize(viewport);
  }
  console.log("Explicit planning re-quote, fresh consent, key continuity and mobile layout verified");
};
