"use strict";
const assert=require("node:assert/strict");

// Inject one private detail projection and intercept every write. Never call a
// model, submit a real job or contact GitHub from the local browser fixture.
module.exports=async function reviewRetryUI({page,url,id,snap=async()=>{}}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  assert.match(id,/^[0-9a-f]{16}$/);
  assert.ok(await page.evaluate(()=>state.mode==="live" && state.paused && window.pilotIsAdmin()));
  const original=page.viewportSize(),endpoint=url+"/api/tasks/"+id;
  const check="#review-retry-checked",button="#review-retry-submit",panel="#review-retry";
  const wait="#review-retry-wait",stamp=new Date(Date.now()+600000).toISOString().slice(0,19);
  const until=stamp+".123456789Z",display=stamp.replace("T"," ")+" UTC";
  const posts=[],unexpected=[],sha="1a".repeat(20);
  const base={base_sha:sha,source_attempt:1,estimate_usd:.03,revision:"1".repeat(64),queued:false};
  const proposed={route:0,complexity:"standard",review_only:true,repair:false,approval:"required",
    attempt_usd:.03,reserved_usd:.03,test_timeout_seconds:60,waves:[{stage:"review",wave:1,
      roles:[{name:"独立审查",model:"review-quote-only",provider:"default",reserved_usd:.03,
        timeout_seconds:60,rate_limit_retries:0,retry_delay_seconds:0}]}]};
  let role="approver",restore=false,offer={...base,wait_until:until},status="failed",extra={};
  const match=u=>u.origin===url && u.pathname.startsWith("/api/");
  const inject=async route=>{
    const req=route.request(),path=req.url();
    if (req.method()==="POST" && path===endpoint+"/review-retry") {
      posts.push(req.postDataJSON());
      if (posts.length===1) {
        offer={...base,estimate_usd:.04,revision:"2".repeat(64)};
        return route.fulfill({status:409,json:{error:"配置已更改"}});
      }
      if (posts.length===2) return route.fulfill({status:503,json:{error:"服务未就绪"}});
      status="queued";
      offer={...offer,queued:true};
      delete offer.revision;
      return route.fulfill({json:{message:"已提交单次重审"}});
    }
    if (req.method()!=="GET") {
      unexpected.push(path);
      return route.abort();
    }
    if (path===url+"/api/attempts?id="+id) {
      const now=new Date().toISOString();
      const record={started_at:now,finished_at:now,calls:1,cost_usd:.01,status:"failed"};
      return route.fulfill({json:{attempts:[{...record,attempt:2,review_source_attempt:1},
        {...record,attempt:1}]}});
    }
    if (![url+"/api/state?view=summary",endpoint,url+"/api/access/me"].includes(path)) return route.continue();
    const headers={...req.headers()};
    delete headers["if-none-match"];
    const response=await route.fetch({headers,maxRedirects:0});
    if (response.status()!==200) return route.fulfill({response});
    const json=await response.json();
    if (path.endsWith("/access/me")) json.role=role;
    else if (path===endpoint) {
      Object.assign(json,{title:"补齐付款状态的回归测试",attempt:1,review_retry:offer,status,
        review_source_attempt:offer?.queued ? 1:undefined,files:["internal/payment_test.go"],
        error:status==="failed"?"独立审查暂不可用 · HTTP 429":"",agent_calls:[],logs:[],
        summary:"为已付款状态添加测试用例",diff:"+func TestPayment(t *testing.T) {}"},extra);
    } else {
      json.restore_required=restore;
      json.actions[id]=status==="failed"?["retry","archive"]:["pause","cancel"];
      json.tasks.find(t=>t.id===id).status=status;
    }
    return route.fulfill({response,json});
  };
  const reload=async name=>{
    role=name;
    await page.reload();
    await page.waitForSelector("#rows .task-link");
  };
  const open=async()=>{
    await page.evaluate(id=>window.openPilotTask(id),id);
    await page.waitForSelector("#detail-body .meta");
  };
  const close=async()=>{
    await page.click("#detail [data-close]");
    await page.waitForSelector("#detail-body .meta",{state:"detached"});
  };
  const layout=async sel=>assert.ok(await page.locator(sel).evaluate(el=>el.scrollWidth<=el.clientWidth+1),"overflow "+sel);
  await page.route(match,inject);
  try {
    for (const name of ["viewer","approver"]) {
      await reload(name);
      await open();
      assert.equal(await page.locator(panel).count(),0);
      await close();
    }
    await reload("admin");
    const contextReason="重审输入超出审查角色的上下文，请增大上下文上限或缩短角色指令后重新确认";
    const contextStop={...base,revision:undefined,blocked_reason:contextReason,context_blocked:true};
    for (const patch of [{archived:true},{pr_number:12},{review_retry:undefined},
      {review_retry:{...base,context_blocked:true}},{review_retry:{...base,context_blocked:"true"}},
      {review_retry:{...contextStop,revision:base.revision}},{review_retry:{...contextStop,plan:proposed}},
      {review_retry:{...base,source_attempt:2}},{review_retry:{...base,revision:"invalid"}},
      {review_retry:{...base,estimate_usd:-1}},{review_retry:{...base,base_sha:"incomplete"}}]) {
      extra=patch;
      await open();
      assert.equal(await page.locator(panel).count(),0);
      await close();
    }
    extra={};
    offer=contextStop;
    await open();
    assert.match(await page.innerText("#review-retry-title"),/单次重审超出上下文/);
    assert.ok((await page.innerText("#review-retry-limit")).includes(contextReason));
    assert.doesNotMatch(await page.innerText(panel),/超出预算|当日尚未消费|拆分任务/);
    assert.equal(await page.locator([check,button,wait,"#review-quote-plan"].join(",")).count(),0);
    await close();
    assert.deepEqual(posts,[]);
    // Do not display a mismatched plan as part of consent. The valid
    // quote and explicit confirmation remain usable on older servers.
    for (const plan of [{...proposed,approval:"conditional"},{...proposed,review_only:false},
      {...proposed,waves:[{...proposed.waves[0],stage:"code"}]},
      {...proposed,reserved_usd:.04,attempt_usd:.04}, {...proposed,waves:[]}]) {
      offer={...base,plan};
      await open();
      assert.equal(await page.locator("#review-quote-plan").count(),0);
      assert.ok(await page.isEnabled(check) && await page.isDisabled(button));
      await close();
    }
    // A deadline is an optional admin hint. Unknown, expired or malformed
    // metadata must not hide a valid offer or appear as a current limit.
    for (const wait_until of [undefined,null,0,[until],"private-invalid","2020-01-01T00:00:00Z",
      "2099-02-29T00:00:00Z","2099-01-01T00:00:00+08:00",until+"\n"]) {
      offer={...base,wait_until};
      await open();
      assert.equal(await page.locator(wait).count(),0);
      assert.doesNotMatch(await page.innerText(panel),/private-invalid|2099|预计持续至/);
      assert.ok(await page.isEnabled(check) && await page.isDisabled(button));
      await close();
    }
    offer={...base,wait_until:until};
    await open();
    assert.equal(await page.getAttribute(wait+" time","datetime"),until);
    assert.equal(await page.innerText(wait+" time"),display);
    assert.match(await page.innerText(wait),/提交后先排队.*到期后.*检查派发条件/);
    assert.match(await page.innerText(panel),/仅授权一轮完整复测和全部独立审查/);
    assert.match(await page.innerText("#review-retry-terms"),/复测前读取仓库快照.*限流.*仍符合重审条件.*保留补丁.*重新确认/);
    assert.match(await page.innerText("#review-retry-scope"),/跳过规划和编码.*首次或返修条件.*当前配置.*所有适用的审查角色/);
    const waitCost="#review-retry-wait-cost";
    assert.match(await page.innerText(waitCost),/等待并发名额超时.*30 秒.*停止本轮.*未取得名额的请求不计费.*已完成的调用照常结算/);
    for (const control of [check,button]) {
      const ids=(await page.getAttribute(control,"aria-describedby")).split(" ");
      assert.ok(ids.includes("review-retry-cost") && ids.includes(waitCost.slice(1)));
    }
    await page.check(check);
    assert.ok(await page.isEnabled(button));
    await snap("review-retry-wait");
    await close();
    // A higher-priority queue gate does not erase the review deadline.
    status="queued";
    offer={...base,queued:true,revision:undefined,wait_until:until};
    extra={queue_gate:"paused",github_retry_at:undefined};
    await page.evaluate(()=>window.refreshPilot());
    await page.setViewportSize({width:320,height:720});
    await open();
    assert.match(await page.innerText("#queue-gate .text"),/调度已暂停/);
    assert.equal(await page.innerText(wait+" time"),display);
    assert.match(await page.innerText(wait),/已排队.*重新检查/);
    assert.match(await page.innerText(waitCost),/仍符合重审条件.*重新确认费用/);
    assert.equal(await page.locator(button).count(),0);
    for (const sel of [wait,panel,"#detail-body"]) await layout(sel);
    await page.locator(wait).scrollIntoViewIfNeeded();
    await snap("mobile-review-queued-wait");
    await close();
    await page.setViewportSize(original);
    status="failed";
    extra={};
    await page.evaluate(()=>window.refreshPilot());
    offer={...base,wait_until:new Date(Date.now()+2500).toISOString()};
    await open();
    await page.waitForSelector(wait);
    await page.check(check);
    await page.waitForSelector(wait,{state:"detached"});
    assert.ok(await page.isChecked(check) && await page.isEnabled(button));
    assert.deepEqual(posts,[]);
    await close();
    offer={...base};
    await open();
    assert.equal(await page.innerText("#review-retry-base"),sha);
    assert.equal(await page.innerText("#review-retry-cost"),"$0.03");
    assert.match(await page.innerText(panel),/基准提交变化时停止.*人工审批/);
    assert.ok(await page.isDisabled(button));
    for (const action of ["retry","archive"]) {
      await page.click('#detail-actions [data-action="'+action+'"]');
      assert.match(await page.innerText("#confirm-copy"),/清除重审机会/);
      await page.keyboard.press("Escape");
    }
    await page.check(check);
    restore=true;
    await page.evaluate(()=>window.refreshPilot());
    await page.waitForSelector(button,{state:"detached"});
    restore=false;
    await page.evaluate(()=>window.refreshPilot());
    await page.waitForSelector(button);
    assert.ok(await page.isDisabled(button));
    assert.deepEqual(posts,[]);
    await layout(panel);
    await snap("review-retry");
    await close();
    offer={...base,wait_until:until,plan:proposed};
    extra={error:"独立审查等待模型并发名额超时，已保留通过测试的补丁。可确认费用后重新测试并审查"};
    await reload("operator");
    await open();
    assert.equal(await page.locator("#review-quote-plan").count(),0);
    assert.ok(!(await page.locator(panel).textContent()).includes("review-quote-only"));
    assert.equal(await page.locator(wait).count(),0);
    assert.ok(!(await page.innerText(panel)).includes(display));
    assert.match(await page.innerText("#detail-body"),/独立审查等待模型并发名额超时，已保留/);
    assert.match(await page.innerText(waitCost),/有该仓库权限的管理员或操作员须重新确认费用/);
    extra={};
    await page.setViewportSize({width:375,height:812});
    await page.focus(check);
    await page.keyboard.press("Space");
    assert.ok(await page.isEnabled(button));
    await layout(panel);
    await layout("#detail-body");
    await snap("mobile-review-retry");
    await page.evaluate(async()=>{
      document.documentElement.dataset.theme="dark";
      await new Promise(requestAnimationFrame);
      await Promise.all(document.getAnimations().filter(a=>a instanceof CSSTransition).map(a=>a.finished.catch(()=>{})));
    });
    await snap("dark-review-retry");
    await page.locator(button).evaluate(b=>{b.click();b.click();});
    await page.waitForFunction(()=>document.querySelector("#review-retry-cost")?.textContent==="$0.04");
    assert.equal(posts.length,1);
    assert.ok(await page.isDisabled(button) && !await page.isChecked(check));
    await page.check(check);
    await page.click(button);
    await page.locator("#toast").filter({hasText:"不会自动重发"}).waitFor();
    await page.waitForSelector(check+":enabled");
    assert.ok(await page.isDisabled(button) && !await page.isChecked(check));
    assert.equal(posts.length,2);
    await page.check(check);
    await page.click(button);
    await page.locator(panel).filter({hasText:"单次重审已排队"}).waitFor();
    assert.equal(await page.locator(button).count(),0);
    assert.deepEqual(posts,["1","2","2"].map(n=>({revision:n.repeat(64),confirmed:true})));
    await layout(panel);
    await snap("queued-review-retry");
    await page.click("#attempts-open");
    await page.waitForSelector(".attempt-review-source");
    assert.equal(await page.locator(".attempt-review-source").innerText(),"从第 1 次重审");
    assert.doesNotMatch(await page.innerText("#attempts-list"),/重放发布/);
    await layout("#attempts-list");
    await snap("review-retry-history");
    await page.click("#attempts-close");
    await close();
    assert.deepEqual(unexpected,[]);
    console.log("Review retry permissions, confirmation, revision conflicts, queue, history and mobile layout verified");
  } finally {
    await page.unroute(match,inject);
    await page.setViewportSize(original);
    await page.reload();
    await page.waitForSelector("#rows .task-link");
  }
};
