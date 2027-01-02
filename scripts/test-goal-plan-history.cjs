"use strict";
const assert=require("node:assert/strict");

// Run after applying a real local plan. Only replace the history GET, never
// the draft, quote, submission or accounting endpoints.
module.exports=async ({page,url,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  const endpoint=url+"/api/goals/plan/history", viewport=page.viewportSize();
  const history=page.locator("#goal-plan-history"), list=page.locator("#goal-plan-history-list");
  const toggle=page.locator("#goal-plan-history-toggle"), refresh=page.locator("#goal-plan-history-refresh");
  const rows=list.locator("li"), hints=list.locator(".goal-plan-rejection");
  const draft=()=>page.locator("[data-goal-title],[data-goal-dependency]").evaluateAll(
    fields=>fields.map(el=>el.type==="checkbox"?el.checked:el.value));
  const original=await draft();
  const usage={prompt_tokens:0,completion_tokens:0};
  const plan=(rejection,call={},extra={})=>({
    repo:"demo/checkout",estimate_usd:0.08,estimated:false,rejection,...extra,
    call:{name:"规划",stage:"goal",attempt:1,time:"2026-10-01T12:00:00Z",duration_ms:120,
      model:"planner",provider:"cloud",status:"failed",cost_usd:0,usage,...call}
  });
  const valid=[
    plan("binding",{model:"planner@"+"ab".repeat(32)}),
    plan("request",{estimated:false,cache_read_usd:0,cache_write_usd:0,
      usage:{...usage,cache_read_tokens:0,cache_write_tokens:0}}),
    plan("unavailable")
  ];
  const sentinel="private-gateway-detail";
  const other=[
    plan(undefined), // Old zero-cost failures have no reason code.
    plan("request",{cost_usd:0.03,usage:{...usage,prompt_tokens:10}}),
    plan("unavailable",{cost_usd:0.08},{estimated:true}),
    plan("request",{status:"running"}),
    plan("request",{status:"interrupted",duration_ms:0,cost_usd:0.08},{estimated:true}),
    plan("request",{status:"ok"}),
    plan(undefined,{usage:{...usage,completion_tokens:9},duration_ms:undefined}),
    plan(undefined,{usage:{...usage,prompt_tokens:7}},{estimated:true}),
    ...[sentinel,"__proto__","constructor",["request"],{reason:sentinel},null].map(code=>plan(code)),
    ...[true,undefined,null,"false"].map(estimated=>plan("binding",{},{estimated})),
    ...[{estimated:true},{cost_usd:"0"},{cost_usd:0.01},{cache_read_usd:0.01},{cache_write_usd:0.01},
      {usage:undefined},{usage:null},{usage:{}},{usage:{...usage,prompt_tokens:"0"}},
      {usage:{...usage,completion_tokens:sentinel}},{usage:{...usage,unknown:0}}]
      .map(call=>plan("request",call)),
    ...["prompt_tokens","completion_tokens","cache_read_tokens","cache_write_tokens"]
      .map(key=>plan("unavailable",{usage:{...usage,[key]:1}}))
  ];
  let plans=valid;
  const posts=[];
  const record=req=>{
    if(req.method()==="POST" && req.url().startsWith(url+"/api/")) posts.push(new URL(req.url()).pathname);
  };
  const handler=route=>route.request().method()!=="GET" ? route.fallback() :
    plans ? route.fulfill({json:{plans}}) : route.fulfill({status:503,json:{error:sentinel}});
  page.on("request",record);
  await page.route(endpoint,handler);
  try {
    await toggle.click();
    assert.ok(await history.isHidden());
    assert.equal(await rows.count(),0);
    for (const [name,width,height] of [["goal-plan-history",1360,880],["mobile-goal-plan-history",320,740]]) {
      await page.setViewportSize({width,height});
      if (await history.isHidden()) await toggle.click();
      else await refresh.click();
      await hints.nth(2).waitFor();
      assert.equal(await toggle.getAttribute("aria-expanded"),"true");
      assert.equal(await rows.count(),3);
      for(const row of await rows.all()) {
        assert.match(await row.innerText(),/未执行 · 未计费/);
        assert.doesNotMatch(await row.locator("small").innerText(),/输入|输出|用量|耗时|秒/);
      }
      assert.match(await hints.nth(0).innerText(),/绑定已失效.*重新读取目录.*单价/);
      assert.match(await hints.nth(1).innerText(),/网关拒绝了请求.*凭据.*请求参数/);
      assert.match(await hints.nth(2).innerText(),/网关暂不可用.*恢复后.*新请求/);
      for(const el of [page.locator("#goals-dialog"),history,list,...await rows.all()]) {
        assert.ok(await el.evaluate(node=>node.clientWidth>0 && node.scrollWidth<=node.clientWidth+1),
          "planning history overflow at "+width);
      }
      await history.evaluate(el=>el.scrollIntoView({block:"center"}));
      await snap(name);
    }
    plans=other;
    await refresh.click();
    await rows.nth(other.length-1).waitFor();
    assert.equal(await hints.count(),0);
    const text=await list.innerText();
    assert.doesNotMatch(text,/未执行|未计费|private-gateway-detail|__proto__|constructor/);
    const expected=["失败 · $0.00","失败 · $0.03","失败 · 按估算记账 $0.08","进行中 · 预估 $0.08",
      "已中断 · 按估算记账 $0.08","成功 · $0.00"];
    for(const [i,label] of expected.entries()) assert.equal(await rows.nth(i).locator("span").innerText(),label);
    const meta=i=>rows.nth(i).locator("small").innerText();
    assert.match(await meta(0),/用量未记录 · 0\.12 秒$/);
    assert.match(await meta(1),/10 输入 \/ 0 输出 · 0\.12 秒$/);
    assert.match(await meta(2),/用量未记录 · 耗时未知$/);
    assert.doesNotMatch(await meta(3),/输入|输出|用量|耗时|秒/);
    assert.match(await meta(4),/用量未记录 · 耗时未知$/);
    assert.match(await meta(6),/0 输入 \/ 9 输出 · 耗时未知$/);
    assert.match(await meta(7),/7 输入 \/ 0 输出 · 0\.12 秒$/);
    assert.doesNotMatch(text,/\b0 输入 \/ 0 输出|NaN 秒/);
    plans=null;
    await refresh.click();
    await history.getByText("暂时无法读取调用记录，请刷新重试。",{exact:true}).waitFor();
    assert.equal(await rows.count(),0);
    assert.ok(!(await history.innerText()).includes(sentinel));
    assert.ok(await refresh.isEnabled());
  } finally {
    await page.unroute(endpoint,handler);
    page.off("request",record);
    await page.setViewportSize(viewport);
  }
  await refresh.click();
  await list.getByText(/planner-v1/).first().waitFor();
  assert.equal(await hints.count(),0);
  assert.deepEqual(posts,[]);
  assert.deepEqual(await draft(),original);
};
