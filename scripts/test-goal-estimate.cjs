"use strict";
const assert=require("node:assert/strict");

// Run on the paused live controller. The page receives a deterministic
// board and never sends a write to the controller, planner or repository.
module.exports=async ({page,url,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  assert.ok(await page.evaluate(()=>state.mode==="live" && state.paused && window.pilotIsAdmin()));
  const viewport=page.viewportSize(),goals=url+"/api/goals",estimate=goals+"/estimate";
  const day=await page.evaluate(()=>state.day),repo="market/checkout",base="release/checkout-v2";
  const board={mode:"live",paused:true,storage_fault:false,remaining:12,max_tasks:24,
    repositories:[repo],repository_bases:{[repo]:base},goals:[]};
  const draft={repo,expected_base:base,title:"结算流程验收",description:"两项检查完成后汇总结果。",steps:[
    {title:"核对退款状态流转",description:"补齐重复申请的边界用例，确认已退款记录不再进入队列。",milestone:"分项核对",priority:true,depends_on:[]},
    {title:"检查对账记录",description:"",milestone:"分项核对",priority:false,depends_on:[]},
    {title:"汇总验收结论",description:"",milestone:"联合验收",priority:false,depends_on:[1,2]}
  ]};
  const quote=(id,blocked=false)=>({
    mode:"live",day,base,remaining:12,existing:false,attempt_usd:.205,blocked:blocked?1:0,
    preview_id:id.repeat(64),steps:[
      {step:1,attempt_usd:.04,route:0,complexity:"standard"},
      {step:2,attempt_usd:.04,route:0,complexity:"simple",matched_route:2,
        max_attempt_usd:blocked ? .025 : .05,...(blocked?{blocked:true}:{})},
      {step:3,attempt_usd:.125,route:1,complexity:"complex",max_attempt_usd:.2}
    ]
  });
  const el=id=>page.locator("#goal-"+id),rows=el("estimate-rows").locator("li[data-goal-step]");
  const unexpected=[],prompts=[];
  let next;
  const guard=route=>{
    const req=route.request(),target=new URL(req.url());
    if(target.origin===url && req.method()==="GET") {
      if(target.origin+target.pathname===goals) return route.fulfill({json:board});
      return route.fallback();
    }
    if(req.method()==="POST" && req.url()===next?.endpoint) {
      const {status,json}=next;
      next=undefined;
      return route.fulfill({status,json});
    }
    unexpected.push(req.method()+" "+target.pathname);
    return route.abort("blockedbyclient");
  };
  const confirm=dialog=>{
    if(dialog.type()==="confirm" && next?.endpoint===goals) {
      prompts.push(dialog.message());
      return dialog.accept();
    }
    unexpected.push("dialog "+dialog.message());
    return dialog.dismiss();
  };
  const post=async (button,json,status=200,approved)=>{
    const endpoint=button==="submit"?goals:estimate,count=prompts.length;
    next={endpoint,json,status};
    const [response]=await Promise.all([
      page.waitForResponse(r=>r.url()===endpoint && r.request().method()==="POST"),el(button).click()
    ]);
    assert.equal(response.status(),status);
    assert.equal(next,undefined);
    assert.deepEqual(response.request().postDataJSON(),approved?{...draft,preview_id:approved.preview_id}:draft);
    assert.equal(prompts.length,count+(approved?1:0));
    if(approved) {
      assert.ok(prompts.at(-1).includes(repo));
      assert.ok(prompts.at(-1).includes(base));
    }
    assert.deepEqual(unexpected,[]);
  };
  const edit=async()=>{
    await el("new").click();
    assert.equal(await el("repo").inputValue(),repo);
    assert.ok((await el("base").innerText()).includes(base));
    await el("title").fill(draft.title);
    await el("description").fill(draft.description);
    for(const [i,step] of draft.steps.entries()) {
      if(i) await el("add").click();
      const field=name=>el("steps").locator("fieldset").nth(i).locator("[data-goal-"+name+"]");
      for(const name of ["title","milestone","description"]) if(step[name]) await field(name).fill(step[name]);
      if(step.priority) await field("priority").check();
      for(const dep of step.depends_on) await field("dependency").nth(dep-1).check();
    }
    assert.ok(await el("submit").isEnabled());
    assert.ok(await el("estimate-result").isHidden());
    assert.match(await el("estimate").innerText(),/试算首轮预留/);
  };
  const values=()=>page.locator("#goal-title,#goal-description,#goal-repo,#goal-steps :is(input,textarea)")
    .evaluateAll(fields=>fields.map(f=>f.type==="checkbox"?f.checked:f.value));
  const note=pattern=>el("estimate-note").filter({hasText:pattern}).waitFor();
  const locked=async()=>{
    assert.ok(await el("submit").isDisabled());
    // Enter and form submission events must respect the same stale or
    // blocked state as the button. No confirmation or POST is expected.
    await el("form").evaluate(form=>form.requestSubmit());
    assert.deepEqual(unexpected,[]);
  };
  const preview=async (result,pattern)=>{
    await post("estimate",result);
    await note(pattern);
    await page.locator("#goal-estimate:enabled").waitFor();
    assert.ok(await el("estimate-result").isVisible());
    assert.equal(await el("estimate-total").innerText(),result.existing?"$0.00":"$0.205");
    assert.equal(await el("estimate-remaining").innerText(),String(result.remaining));
    assert.equal(await el("estimate-blocked").innerText(),String(result.blocked));
    const scope=await el("estimate-scope").innerText();
    assert.ok(scope.includes(day) && scope.includes(base));
    if(result.existing) return;
    if(result.blocked) assert.match(scope,/包含超限步骤/);
    assert.deepEqual(await rows.evaluateAll(nodes=>nodes.map(n=>n.dataset.goalStep)),["1","2","3"]);
    assert.deepEqual(await rows.locator("strong").allTextContents(),draft.steps.map((s,i)=>"#"+(i+1)+" "+s.title));
    assert.deepEqual(await rows.locator("span").allTextContents(),["$0.04","$0.04","$0.125"]);
    assert.match(await rows.last().innerText(),/复杂/);
    assert.match(await rows.last().innerText(),/规则 #1/);
    assert.match(await rows.nth(1).innerText(),result.blocked?/超限/:/改用角色默认模型/);
  };
  const shot=async (width,height,name)=>{
    await page.setViewportSize({width,height});
    await el("estimate-result").evaluate(async node=>{
      await document.fonts.ready;
      node.scrollIntoView({block:"center",behavior:"instant"});
      await new Promise(requestAnimationFrame);
    });
    for(const selector of ["html","#goals-dialog","#goal-form","#goal-form .body","#goal-estimate-result",
      "#goal-estimate-rows","#goal-form footer"]) {
      assert.ok(await page.locator(selector).evaluate(node=>{
        const {left,right}=node.getBoundingClientRect();
        return left>=-1 && right<=innerWidth+1 && node.clientWidth>0 && node.scrollWidth<=node.clientWidth+1;
      }),selector+" overflow at "+width);
    }
    await snap(name);
  };
  await page.route("**/*",guard);
  page.on("dialog",confirm);
  try {
    await page.setViewportSize({width:1360,height:880});
    await page.click("#goals-open");
    await edit();
    const original=await values();
    await preview(quote("1",true),/路由超限/);
    await shot(1360,880,"goal-estimate");
    await shot(320,760,"mobile-goal-estimate");
    await locked();
    await page.setViewportSize({width:1360,height:880});
    await preview({...quote("2"),remaining:2},/名额不足/);
    await locked();

    // A plausible but inconsistent total must not authorize the draft.
    await post("estimate",{...quote("a"),attempt_usd:.165});
    await note(/结果与当前草稿不符/);
    assert.ok(await el("estimate-result").isHidden());
    await locked();
    await post("estimate",{error:"试算服务暂时不可用"},503);
    await note(/试算服务暂时不可用/);
    assert.ok(await el("estimate-result").isHidden());
    await locked();
    assert.deepEqual(await values(),original);
    await el("estimate-exit").click();
    assert.ok(await el("submit").isEnabled());
    assert.deepEqual(await values(),original);

    await preview(quote("3"),/试算完成/);
    assert.ok(await el("submit").isEnabled());
    const dependency=el("steps").locator("[data-goal-dependency]").last();
    await dependency.uncheck();
    await note(/重新试算/);
    assert.ok(await el("estimate-result").isHidden());
    await locked();
    await dependency.check();
    await locked();
    assert.deepEqual(await values(),original);

    const previous=quote("4"),fresh=quote("5"),id="1234567890abcdef";
    await preview(previous,/试算完成/);
    await post("submit",{error:"配置已变化，请重新试算"},409,previous);
    await el("error").filter({hasText:/配置已变化/}).waitFor();
    assert.ok(await el("estimate-result").isHidden());
    assert.deepEqual(await values(),original);
    await locked();
    await preview(fresh,/试算完成/);
    await post("submit",{created:true,id},200,fresh);
    await page.locator("#goal-new:enabled").waitFor();

    // Idempotent replay is permitted even after the last slot was taken.
    await edit();
    const existing={...quote("6"),existing:true,remaining:0,attempt_usd:0,steps:[]};
    await preview(existing,/目标已存在/);
    assert.ok(await el("submit").isEnabled());
    assert.equal(await rows.count(),0);
    await post("submit",{created:false,id},200,existing);
    await page.locator("#goal-new:enabled").waitFor();
    await el("close").click();
    await page.locator("#task-workspace").waitFor();
    assert.equal(prompts.length,3);
    assert.deepEqual(unexpected,[]);
  } finally {
    page.off("dialog",confirm);
    await page.unroute("**/*",guard);
    await page.setViewportSize(viewport);
  }
  console.log("Goal estimates verified for edited dependencies, blocked routes, quota, retries and duplicate confirmation");
};
