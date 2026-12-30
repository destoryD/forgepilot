"use strict";
const assert=require("node:assert/strict");

// Use a real task for the detail link. Project local knowledge reads only,
// with no repository index or model requests during history searches.
module.exports=async function knowledgeLessons({page,url,id,snap=async()=>{}}) {
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  assert.match(id,/^[a-f0-9]{16}$/);
  assert.ok(await page.evaluate(()=>state.mode==="live" && state.paused && window.pilotIsAdmin()));
  const original=page.viewportSize();
  const {summary,tag,actor}=await page.evaluate(async()=>({
    summary:state,tag:stateTag,actor:await window.pilotAPI("access/me")
  }));
  const source=summary.tasks.find(t=>t.id===id),repo=source.repo;
  const reviewed_at="2026-05-21T08:09:10.123456789Z";
  const raw="<b data-kn-raw>raw-service-error</b>";
  const entry={id,title:source.title,status:source.status,updated_at:source.updated_at,
    files:["checkout/payment.go","checkout/payment_test.go"],failure:raw,
    lesson:{category:"测试失败",failed_attempt:3,reviewed_attempt:1,reviewed_at,extra:raw}};
  const key=n=>"aa153"+String(n).padStart(11,"0");
  const review={...entry,id:key(1),title:"核对订单取消后的退款状态",status:"pr_open",
    pr_number:48,pr_url:"https://github.com/"+repo+"/pull/48",updated_at:"2026-05-22T09:00:00Z",
    files:["checkout/"+"a".repeat(144)+".go","checkout/parse.go","checkout/pay.go","checkout/refund.go"],
    lesson:{category:"审查未通过",failed_attempt:2,reviewed_attempt:2,reviewed_at}};
  const history=[entry,review,...Array.from({length:11},(_,i)=>({
    ...entry,id:key(i+2),title:"核对结算金额 "+(i+1),status:"awaiting_approval"
  }))];
  const malformed=[{category:raw},{failed_attempt:0},{reviewed_attempt:"2"},{reviewed_at:"2025-02-30T00:00:00Z"}]
    .map((patch,i)=>({...entry,id:key(100+i),title:"无效记录",lesson:{...entry.lesson,...patch}}));
  let role="admin",mode="live";
  const reads=[],unexpected=[],api=url+"/api/**";
  const inject=async route=>{
    const req=route.request(),u=new URL(req.url());
    if (req.method()!=="GET") {unexpected.push(u.pathname);return route.abort();}
    if (u.pathname==="/api/access/me") return route.fulfill({json:{...actor,role}});
    if (u.pathname==="/api/state" && u.searchParams.get("view")==="summary") {
      return route.fulfill({headers:{"X-State-Tag":tag,ETag:'"lessons-summary"'},
        json:{...summary,mode,repositories:[repo]}});
    }
    if (u.pathname!=="/api/knowledge") return route.fallback();
    const params=Object.fromEntries(u.searchParams);
    reads.push(params);
    const number=Number(params.page);
    const rows=params.kind!=="lessons" ? [{...entry,status:"failed",failure:"执行超时"},{...review,status:"failed"}] :
      params.q==="" ? history : params.q==="#48" ? [review] : params.q==="边界" ? [entry,...malformed] : [];
    return route.fulfill({json:{repo,base:"main",indexed:false,languages:{},file_count:0,symbol_count:0,
      files:[],file_matches:0,history:rows.slice((number-1)*12,number*12),history_matches:rows.length,
      page:number,pages:Math.max(1,Math.ceil(rows.length/12))}});
  };
  const idle=()=>page.waitForSelector('#knowledge[open] #knowledge-results[aria-busy="false"]');
  const choose=async kind=>{await page.selectOption("#knowledge-filter",kind);await idle();};
  const search=async text=>{
    await page.fill("#knowledge-query",text);
    await page.press("#knowledge-query","Enter");
    await idle();
    assert.deepEqual(reads.at(-1),{repo,kind:"lessons",q:text,page:"1"});
  };
  const reload=async()=>{
    await page.reload();
    await page.waitForSelector("#rows .task-link");
  };
  const open=async()=>{
    await page.click("#knowledge-open");
    await idle();
    assert.equal(new URL(page.url()).hash,"#/knowledge");
    assert.equal(await page.locator("dialog[open]").count(),0);
  };
  const close=async()=>{
    await page.click("#knowledge-close");
    await page.waitForSelector("#knowledge",{state:"detached"});
  };
  const results=page.locator("#knowledge-results"), rows=results.locator("li");
  await page.route(api,inject);
  try {
    await page.setViewportSize({width:1360,height:880});
    await reload();
    await open();
    assert.equal(await page.innerText('#knowledge-filter option[value="lessons"]'),"返修记录");
    assert.equal(await results.locator(".kn-steps").count(),0);
    assert.doesNotMatch(await results.innerText(),/raw-service-error/);
    await choose("lessons");
    assert.deepEqual(reads.at(-1),{repo,kind:"lessons",q:"",page:"1"});
    assert.equal(await page.innerText("#knowledge-count"),"13 条返修记录");
    assert.ok(await page.isHidden("#knowledge-index"));
    assert.match(await page.innerText("#knowledge-meta"),/手动重试可能复用轮次编号/);
    assert.equal(await rows.count(),12);
    assert.deepEqual(await rows.first().locator(".kn-steps strong").allTextContents(),
      ["第 3 轮 · 测试失败","随后第 1 轮 · 独立审查通过"]);
    assert.deepEqual(await rows.nth(1).locator(".kn-steps strong").allTextContents(),
      ["第 2 轮 · 审查未通过","随后第 2 轮 · 独立审查通过"]);
    const when=rows.first().locator("time");
    assert.equal(await when.getAttribute("datetime"),reviewed_at);
    assert.equal(await when.innerText(),await page.evaluate(value=>timestamp(value),reviewed_at));
    assert.match(await rows.nth(1).innerText(),/当前状态 · 已提 PR/);
    assert.equal(await rows.nth(1).locator("a").getAttribute("href"),review.pr_url);
    assert.deepEqual(await rows.first().locator(".kn-files code").allTextContents(),entry.files);
    assert.doesNotMatch(await results.innerText(),/raw-service-error|已合并|已解决|已修复/);
    await snap("knowledge-lessons");
    await rows.first().locator("[data-task]").click();
    await page.waitForSelector("#detail[open] .meta");
    assert.equal(await page.innerText("#detail-body h3"),source.title);
    await page.click("#detail [data-close]");
    assert.equal(await page.inputValue("#knowledge-filter"),"lessons");
    await page.click("#knowledge-next");
    await idle();
    assert.deepEqual(reads.at(-1),{repo,kind:"lessons",q:"",page:"2"});
    assert.equal(await page.innerText("#knowledge-page"),"2 / 2");
    assert.equal(await rows.count(),1);
    await search("#48");
    assert.equal(await page.innerText("#knowledge-page"),"1 / 1");
    assert.equal(await rows.count(),1);
    assert.equal(await rows.first().locator("[data-task]").innerText(),review.title);
    await page.setViewportSize({width:320,height:740});
    await page.evaluate(()=>document.documentElement.dataset.theme="dark");
    await results.locator(".kn-files summary").click();
    assert.deepEqual(await results.locator(".kn-files code").allTextContents(),review.files);
    for (const selector of ["html","#knowledge","#knowledge-results",".kn-steps",".kn-files"]) {
      assert.ok(await page.locator(selector).evaluate(el=>el.scrollWidth<=el.clientWidth+1),"overflow "+selector);
    }
    await snap("mobile-knowledge-lessons");
    await search("边界");
    assert.equal(await rows.count(),1);
    assert.match(await page.innerText("#knowledge-message"),/4 条记录信息不完整/);
    assert.equal(await page.locator("[data-kn-raw]").count(),0);
    assert.doesNotMatch(await results.textContent(),/无效记录|raw-service-error/);
    await search("空结果");
    assert.equal(await rows.count(),0);
    assert.match(await results.innerText(),/未找到可核实的返修记录/);
    await choose("failures");
    assert.equal(await results.locator(".kn-steps").count(),0);
    assert.match(await results.innerText(),/执行超时/);
    assert.doesNotMatch(await results.textContent(),/raw-service-error/);
    assert.ok(await page.isVisible("#knowledge-index"));
    await close();

    await page.setViewportSize(original);
    role="operator";
    await reload();
    await open();
    assert.ok(await page.isHidden("#knowledge-index"));
    await choose("lessons");
    assert.equal(await results.locator(".kn-steps").count(),12);
    await close();
    mode="demo";
    role="admin";
    await reload();
    await open();
    assert.equal(await page.locator('#knowledge-filter option[value="lessons"]').count(),0);
    await close();
    mode="live";
    role="viewer";
    await reload();
    await page.evaluate(()=>window.ForgeNavigation.open("knowledge"));
    assert.ok(await page.isHidden("#knowledge-open"));
    assert.equal(await page.locator("#knowledge").count(),0);
    assert.deepEqual(unexpected,[]);
    console.log("Knowledge lessons, retained attempt order, paging, privacy, role and mode checks verified");
  } finally {
    await page.unroute(api,inject);
    await page.setViewportSize(original);
    await reload();
  }
};
