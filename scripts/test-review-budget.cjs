"use strict";
const assert=require("node:assert/strict");

// liveCatalog's paused local controller. Use the actual read-only workflow
// preview with this draft. Never commit settings, create jobs or confirm fees.
module.exports=async function reviewBudget({page,url,id,snap=async()=>{}}) {
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  assert.match(id,/^[a-f0-9]{16}$/);
  assert.ok(await page.evaluate(()=>state.mode==="live" && state.paused && window.pilotIsAdmin()));
  const desktop=page.viewportSize(), api=url+"/api/**";
  const {settings,actor,summary,task,tag}=await page.evaluate(async id=>({
    settings:await window.pilotAPI("settings"),actor:await window.pilotAPI("access/me"),
    summary:state,task:await window.pilotAPI("tasks/"+id),tag:stateTag
  }),id);
  const repo=task.repo;
  assert.equal(settings.config.repositories.find(r=>r.name===repo).daily_usd,3);
  const rule=(complexity,price,max_attempt_usd)=>({repo,complexity,max_attempt_usd,
    reviewer:{model:"review-"+complexity,input_per_million_usd:price,output_per_million_usd:price}});
  // Each expensive review fits its own cap but not when combined with the
  // $0.06 writer. Both full executions therefore use the default team.
  const draft={daily_usd:.5,input_per_million_usd:1,output_per_million_usd:1,
    require_approval:false,repo_policies:[],agents:{main:{model:"code"},reviewer:{model:"review"}},
    model_routes:[rule("simple",10,.72),rule("complex",50,3.52)]};
  const quote={base_sha:"a".repeat(40),source_attempt:1,estimate_usd:.69728,queued:false};
  const reason=scope=>"重审预留超过"+scope+"每日预算，请调整预算或审查模型配置后重新确认";
  let offer={...quote,blocked_reason:reason("全局")},role="admin",reads=0,previewRequests=0;
  const unexpected=[];
  const inject=async route=>{
    const req=route.request(),path=req.url().slice(url.length);
    if (req.method()==="POST" && path==="/api/workflows/preview") {
      previewRequests++;
      const body=req.postDataJSON();
      return route.continue({postData:JSON.stringify({...body,values:{...draft,...body.values}})});
    }
    if (req.method()!=="GET") {unexpected.push(path);return route.abort();}
    if (path==="/api/settings") return route.fulfill({json:{...settings,config:{...settings.config,...draft}}});
    if (path==="/api/access/me") return route.fulfill({json:{...actor,role,scope:role==="operator"?"selected":actor.scope}});
    const row={id,title:"复核订单退款的边界条件",status:offer.queued?"queued":"failed",attempt:1};
    const send=json=>route.fulfill({headers:{"X-State-Tag":tag,ETag:'"review-budget-'+(++reads)+'"'},json});
    if (path==="/api/state?view=summary") {
      const tasks=summary.tasks.map(t=>t.id===id?{...t,...row}:t);
      return send({...summary,tasks,budget_usd:5,spent_usd:5});
    }
    if (path==="/api/tasks/"+id) return send({...task,...row,review_retry:offer,review_source_attempt:offer.queued?1:undefined,
      diff:"+func TestRefund(t *testing.T) {}",error:"独立审查服务暂不可用",logs:[],agent_calls:[]});
    return route.fallback();
  };
  const reload=async()=>{
    await page.reload();
    await page.waitForSelector("#rows .task-link");
  };
  const theme=value=>page.evaluate(value=>document.documentElement.dataset.theme=value,value);
  const frame=async(selector,name)=>{
    await page.locator(selector).evaluate(el=>el.scrollIntoView({block:"center"}));
    for (const target of ["html",selector]) {
      assert.ok(await page.locator(target).evaluate(el=>el.scrollWidth<=el.clientWidth+1),"overflow "+target);
    }
    await snap(name);
  };
  const preview=async()=>{
    const received=page.waitForResponse(res=>res.url()===url+"/api/workflows/preview");
    await page.click("#wt-preview");
    const res=await received, data=await res.json();
    assert.equal(res.status(),200,data.error);
    await page.waitForSelector("#wt-result");
    return data;
  };
  const open=async()=>{
    await page.evaluate(id=>window.openPilotTask(id),id);
    await page.waitForSelector("#detail[open]:not([aria-busy]) .meta");
  };
  const close=async()=>{
    await page.click("#detail [data-close]");
    await page.waitForSelector("#detail-body .meta",{state:"detached"});
  };
  const blocked=async(scope,price)=>{
    await open();
    assert.equal(await page.innerText("#review-retry-cost"),price);
    assert.ok((await page.innerText("#review-retry-limit")).includes(reason(scope)));
    assert.equal(await page.locator("#review-retry-submit,#review-retry-checked").count(),0);
  };
  const phase=name=>page.locator('#route-result [data-route-phase="'+name+'"]');
  await page.route(api,inject);
  try {
    await page.setViewportSize({width:1360,height:880});
    await reload();
    await theme("light");
    await page.click("#settings-open");
    await page.click("#pref-tab-models");
    const budget=page.locator("#pref-reservation");
    assert.match(await budget.innerText(),/单次最高预留 \$3\.4864.*完整执行最高 \$0\.129728/);
    assert.match(await budget.innerText(),/超过全局每日预算/);
    for (const key of ["input_per_million_usd","output_per_million_usd"]) {
      const price=page.locator("#pref-"+key);
      const previous=await price.inputValue();
      await price.fill("1e-999");
      assert.equal(await price.getAttribute("aria-invalid"),"true");
      assert.match(await page.innerText("#pref-error-"+key),/单价过小.*读作 0/);
      assert.match(await page.textContent("#route-result"),/修正默认单价/);
      await page.click("#pref-save");
      assert.ok(await price.evaluate(el=>el===document.activeElement));
      await price.fill("0");
      assert.match(await page.innerText("#pref-error-"+key),/金额须大于 0/);
      await price.fill(previous);
      assert.equal(await price.getAttribute("aria-invalid"),"false");
    }
    await page.fill("#pref-daily_usd","0.51");
    assert.equal(await page.getAttribute("#pref-daily_usd","aria-invalid"),"false");
    assert.ok(await page.isEnabled("#pref-save"));
    await page.click("#pref-tab-routes");
    await page.selectOption("#route-test-repo",repo);
    await page.selectOption("#route-test-complexity","simple");
    for (const k of ["first","repair"]) {
      assert.match(await phase(k).innerText(),/\$0\.129728[\s\S]*改用角色默认模型/);
    }
    assert.match(await phase("review_first").innerText(),/\$0\.69728[\s\S]*review-simple[\s\S]*全局每日预算/);
    assert.match(await phase("review_repair").innerText(),/\$3\.4864[\s\S]*review-complex/);
    const reviewer=page.locator('.mr-rule').first().locator('[data-route-role="reviewer"]');
    if (await reviewer.isHidden()) await page.locator('.mr-rule').first().locator('summary').first().click();
    for (const name of ["input","output","cache_read","cache_write"]) {
      const price=reviewer.locator('[data-route="'+name+'_per_million_usd"]');
      const previous=await price.inputValue();
      await price.fill("1e-999");
      assert.equal(await price.getAttribute("aria-invalid"),"true");
      await page.click("#pref-save");
      assert.ok(await price.evaluate(el=>el===document.activeElement));
      await price.fill("0e-999");
      assert.equal(await price.getAttribute("aria-invalid"),null);
      await price.fill(previous);
    }
    assert.deepEqual(unexpected,[]);
    console.log("Global and route prices guarded before saving");
    const cap=page.locator('.mr-rule [data-route="max_attempt_usd"]').first();
    await cap.fill("0.1");
    assert.match(await phase("review_first").innerText(),/\$0\.069728[\s\S]*改用角色默认模型/);
    await cap.fill("0.72");
    await frame("#route-result","review-budget-routes");
    await page.click("#pref-tab-workflow");
    await page.waitForSelector("#wt-preview:enabled");
    await page.selectOption("#wt-repo",repo);
    await page.selectOption("#wt-complexity","simple");
    const first=await preview();
    assert.equal(first.first.route,0);
    assert.equal(first.repair.route,0);
    assert.equal(first.review_first.route,1);
    assert.equal(first.review_repair.route,2);
    assert.equal(first.review_first.reserved_usd,.69728);
    assert.equal(first.review_repair.reserved_usd,3.4864);
    const automatic=await page.innerText("#wt-policy");
    assert.match(automatic,/通过检查后自动发布草稿.*涉及文件数/);
    assert.match(await page.innerText("#wt-review-help"),/新 PR 额度用尽或补丁重叠.*人工审批/);
    assert.doesNotMatch(await page.innerText("#wt-graph"),/人工审批/);
    const approval=async () => {
      const text=await page.innerText("#wt-policy");
      assert.match(text,/单次重审.*发布前需人工审批/);
      assert.doesNotMatch(text,/自动发布草稿/);
      assert.match(await page.innerText("#wt-review-help"),/单独计费.*人工批准发布/);
      assert.ok(text.includes(automatic.slice(automatic.indexOf("涉及文件数"))),"repository limits changed");
      assert.match(await page.innerText("#wt-graph"),/人工审批/);
    };
    await page.click("#wt-review-first");
    await approval();
    assert.match(await page.innerText("#wt-cap"),/全局每日预算/);
    assert.match(await page.innerText("#wt-graph"),/核对基准并复测[\s\S]*review-simple[\s\S]*人工审批/);
    assert.doesNotMatch(await page.innerText("#wt-graph"),/规划|编写/);
    await page.click("#pref-tab-models");
    await page.fill("#pref-daily_usd","5");
    assert.match(await budget.innerText(),/仓库每日预算/);
    await page.click("#pref-tab-workflow");
    assert.ok(await page.isHidden("#wt-result"));
    const raised=await preview();
    assert.ok(!raised.review_first.blocked_reason);
    await page.click("#wt-review-first");
    await approval();
    for (const phase of ["repair","first"]) {
      await page.click("#wt-"+phase);
      assert.equal(await page.innerText("#wt-policy"),automatic);
      assert.doesNotMatch(await page.innerText("#wt-graph"),/人工审批/);
    }
    await page.click("#wt-review-repair");
    await approval();
    assert.match(await page.innerText("#wt-cap"),/仓库每日预算/);
    assert.match(await page.innerText("#wt-graph"),/review-complex/);
    await theme("dark");
    await frame("#wt-result","dark-review-budget-workflow");
    await page.setViewportSize({width:320,height:740});
    await frame("#wt-result","mobile-dark-review-budget-workflow");
    await page.setViewportSize(desktop);
    await page.click("#pref-close");
    await page.click("#pref-accept");
    await page.waitForSelector("#task-workspace");

    await blocked("全局","$0.69728");
    await close();
    // An old or partial response may still contain a revision. It must not
    // restore the authorization controls while a fixed limit is in effect.
    offer={...offer,revision:"2".repeat(64)};
    await blocked("全局","$0.69728");
    await close();
    role="operator";
    offer={...quote,estimate_usd:3.4864,blocked_reason:reason("仓库")};
    await reload();
    await page.setViewportSize({width:320,height:740});
    await theme("light");
    await blocked("仓库","$3.4864");
    await frame("#review-retry","mobile-review-budget-limit");
    await close();
    offer={...offer,queued:true};
    await blocked("仓库","$3.4864");
    await close();
    // Today's available balance is zero. A valid quote can still be queued.
    offer={...quote,revision:"1".repeat(64)};
    await open();
    assert.equal(await page.locator("#review-retry-limit").count(),0);
    await page.check("#review-retry-checked");
    assert.ok(await page.isEnabled("#review-retry-submit"));
    await close();
    role="viewer";
    offer={...quote,blocked_reason:reason("全局")};
    await reload();
    await open();
    assert.equal(await page.locator("#review-retry").count(),0);
    await close();
    // These prices add up to 0.29632000000000003 in binary64. Keep
    // browser selection, the server quote and the workflow graph together.
    role="admin";
    Object.assign(draft,{input_per_million_usd:2,output_per_million_usd:10,
      agents:{main:{model:"base-code",context_kib:48,max_tokens:4096},
        reviewer:{model:"base-review",context_kib:64,max_tokens:1536}},
      model_routes:[{repo,source:"manual",max_attempt_usd:.29632,main:{model:"writer-b"}}]});
    await page.setViewportSize(desktop);
    await reload();
    await theme("light");
    await page.click("#settings-open");
    await page.click("#pref-tab-routes");
    await page.selectOption("#route-test-repo",repo);
    await page.selectOption("#route-test-source","manual");
    for (const name of ["first","repair"]) {
      assert.match(await phase(name).innerText(),/预留 \$0\.29632[\s\S]*writer-b/);
      assert.equal(await phase(name).locator(".mr-error").count(),0);
    }
    await frame("#route-result","route-exact-cap");
    await cap.fill("0.296319");
    assert.equal(await phase("first").locator(".mr-error").count(),1);
    await cap.fill("0.29632");
    await page.click("#pref-tab-workflow");
    await page.waitForSelector("#wt-preview:enabled");
    await page.selectOption("#wt-repo",repo);
    await page.selectOption("#wt-source","manual");
    const exact=await preview();
    for (const result of [exact.first,exact.repair]) {
      assert.equal(result.route,1);
      assert.ok(!result.blocked);
      assert.equal(result.reserved_usd,.29632);
    }
    assert.match(await page.innerText("#wt-graph"),/writer-b/);
    await page.setViewportSize({width:320,height:740});
    await frame("#wt-result","mobile-route-exact-cap");
    await page.click("#pref-close");
    if (await page.isVisible("#pref-accept")) await page.click("#pref-accept");
    await page.waitForSelector("#task-workspace");
    console.log("Exact route ceiling, smaller cap and live workflow preview verified");
    // Old settings can rely on a cheaper default team to fit their daily
    // limit. Check both the browser's draft and the controller's preview.
    draft.daily_usd=.25;
    draft.agents.main.input_per_million_usd=1;
    draft.model_routes[0].main.input_per_million_usd=2;
    await page.setViewportSize(desktop);
    await reload();
    await page.click("#settings-open");
    await page.click("#pref-tab-routes");
    await page.selectOption("#route-test-repo",repo);
    await page.selectOption("#route-test-source","manual");
    for (const name of ["first","repair"]) {
      const text=await phase(name).innerText();
      assert.match(text,/预留 \$0\.244512[\s\S]*超出已设每日预算[\s\S]*改用角色默认模型[\s\S]*base-code/);
      assert.doesNotMatch(text,/超出本轮上限/);
    }
    await page.setViewportSize({width:320,height:740});
    await frame("#route-result","mobile-route-fixed-daily");
    await page.setViewportSize(desktop);
    await page.click("#pref-tab-workflow");
    await page.waitForSelector("#wt-preview:enabled");
    await page.selectOption("#wt-repo",repo);
    await page.selectOption("#wt-source","manual");
    const legacy=await preview();
    for (const result of [legacy.first,legacy.repair]) {
      assert.equal(result.route,0);
      assert.ok(!result.blocked);
      assert.ok(Math.abs(result.reserved_usd-.244512)<1e-15);
    }
    assert.match(await page.innerText("#wt-graph"),/base-code/);
    assert.doesNotMatch(await page.innerText("#wt-graph"),/writer-b/);
    await page.click("#pref-close");
    if (await page.isVisible("#pref-accept")) await page.click("#pref-accept");
    await page.waitForSelector("#task-workspace");
    console.log("Legacy daily fallback preserved in both route and workflow previews");

    // Only the routed reviewer needs $0.06 + $0.055904. The default
    // reviewer's lower output rate fits even the one-microdollar short cap.
    Object.assign(draft,{daily_usd:.5,input_per_million_usd:1,output_per_million_usd:1,
      agents:{main:{model:"base-code"},reviewer:{model:"base-review",context_kib:48,max_tokens:4096,
        fallback:{model:"backup-review",input_per_million_usd:1,output_per_million_usd:1}}},
      model_routes:[{repo,source:"manual",reviewer:{model:"routed-review",output_per_million_usd:2}}]});
    await page.setViewportSize(desktop);
    await reload();
    await page.click("#settings-open");
    await page.click("#pref-tab-agents");
    const card=page.locator('#pref-agents [data-role="reviewer"]');
    const limits=["attempt_usd","daily_usd"].map(key=>card.locator('[data-key="'+key+'"]'));
    if (await card.locator(".ag-advanced summary").isHidden()) await card.locator(".ag-fold").click();
    if (await limits[0].isHidden()) await card.locator(".ag-advanced summary").click();
    for (const field of limits) {
      await field.fill("0.115904");
      assert.ok(await field.evaluate(el=>el.validity.valid && el.valueAsNumber===.115904));
    }
    await page.click("#pref-tab-routes");
    await page.selectOption("#route-test-repo",repo);
    await page.selectOption("#route-test-source","manual");
    const reviewPhases=["review_first","review_repair"];
    for (const name of reviewPhases) {
      assert.match(await phase(name).innerText(),/预留 \$0\.115904[\s\S]*routed-review/);
      assert.equal(await phase(name).locator(".mr-error").count(),0);
    }
    await page.click("#pref-tab-workflow");
    await page.waitForSelector("#wt-preview:enabled");
    await page.selectOption("#wt-repo",repo);
    await page.selectOption("#wt-source","manual");
    const funded=await preview();
    assert.equal(funded.agents.reviewer.attempt_usd,.115904);
    assert.equal(funded.agents.reviewer.daily_usd,.115904);
    for (const name of reviewPhases) {
      const result=funded[name],button="#wt-"+name.replace("_","-");
      assert.equal(result.route,1);
      assert.ok(!result.blocked && !result.blocked_reason && !result.role_budget_slot);
      assert.ok(Math.abs(result.reserved_usd-.115904)<1e-15);
      assert.equal(result.waves[0].roles[0].fallback.reserved_usd,.055904);
      await page.click(button);
      assert.match(await page.innerText(button),/\$0\.115904/);
      assert.match(await page.innerText("#wt-graph"),/routed-review[\s\S]*backup-review/);
    }
    const beforeShort=previewRequests;
    for (const field of limits) {
      await page.click("#pref-tab-agents");
      await field.fill("0.115903");
      assert.ok(await field.evaluate(el=>el.validity.valid && el.valueAsNumber===.115903));
      await page.click("#pref-tab-routes");
      assert.match(await page.innerText("#route-result.mr-error"),/角色单次及每日预算需覆盖 \$0\.115904/);
      await page.click("#pref-tab-workflow");
      assert.ok(await page.isHidden("#wt-result"));
      await page.click("#wt-preview");
      assert.match(await page.innerText("#wt-status.wt-warn"),/角色单次及每日预算需覆盖 \$0\.115904/);
      assert.ok(await page.isHidden("#wt-result"));
      assert.equal(previewRequests,beforeShort);
      await page.click("#pref-tab-agents");
      await field.fill("0.115904");
    }
    await page.click("#pref-tab-workflow");
    assert.deepEqual((await preview()).review_first,funded.review_first);
    await page.click("#pref-close");
    await page.click("#pref-accept");
    await page.waitForSelector("#task-workspace");
    console.log("Exact role caps and one-microdollar shortfalls verified in route and workflow previews");

    // No route cap normalizes the default team's binary sum. Keep this
    // fixture local to settings and the wizard, without submitting a change.
    Object.assign(draft,{daily_usd:.29632,input_per_million_usd:2,output_per_million_usd:10,
      model:"writer",review_model:"judge",model_endpoint:"https://model.invalid/v1",model_providers:[],model_key_envs:{},
      agents:{main:{context_kib:48,max_tokens:4096},reviewer:{context_kib:64,max_tokens:1536}},
      model_routes:[],repositories:[{name:repo,base:"main",paths:["src/"],daily_usd:.296319}]});
    await reload();
    await page.click("#settings-open");
    await page.click("#pref-tab-routes");
    assert.match(await page.innerText("#route-result.mr-error"),/仓库.*每日预算不足.*\$0\.29632/);
    await page.click("#pref-close");
    await page.waitForSelector("#task-workspace");
    draft.repositories[0].daily_usd=.29632;
    await page.click("#settings-open");
    await page.click("#pref-tab-routes");
    assert.equal(await page.locator("#route-result.mr-error").count(),0);
    assert.match(await phase("first").innerText(),/预留 \$0\.29632/);
    await page.click("#pref-tab-models");
    await page.fill("#pref-daily_usd","0.296319");
    assert.match(await page.innerText("#pref-error-daily_usd"),/预算不足/);
    await page.fill("#pref-daily_usd","0.29632");
    assert.equal(await page.getAttribute("#pref-daily_usd","aria-invalid"),"false");
    await page.click("#pref-tab-deploy");
    await page.click("#pref-wizard");
    await page.click("#setup-next:enabled");
    await page.fill("#setup-daily_usd","0.296319");
    await page.click("#setup-next");
    assert.match(await page.innerText("#setup-error"),/预算不足一次尝试.*至少 \$0\.29632。/);
    await page.fill("#setup-daily_usd","0.29632");
    await page.click("#setup-next");
    await page.waitForSelector("#setup-require_approval");
    await page.click("#setup-close");
    await page.click("#pref-close");
    await page.waitForSelector("#task-workspace");
    console.log("Default team fits the exact daily budget in settings, the route editor and the wizard");
    assert.deepEqual(unexpected,[]);
    console.log("Review-only route caps, global and repository budgets, quotes and temporary balance verified");
  } finally {
    await page.unroute(api,inject);
    await page.setViewportSize(desktop);
    await page.goto(url+"/#/tasks");
    await reload();
  }
};
