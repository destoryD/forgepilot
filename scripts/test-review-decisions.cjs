"use strict";
const assert=require("node:assert/strict");
const usageFixture=require("./usage-fixture.cjs");

// Reuse liveCatalog's paused local controller and its real signed-in session.
// Replace only GET responses. Never dispatch work or alter the ledger.
module.exports=async function reviewDecisionsUI({page,url,id,snap=async()=>{}}) {
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  assert.match(id,/^[a-f0-9]{16}$/);
  assert.ok(await page.evaluate(()=>state.mode==="live" && state.paused && window.pilotIsAdmin()));
  const desktop=page.viewportSize(), mobile={width:320,height:740};
  const {task,summary,tag}=await page.evaluate(async id=>({
    task:await window.pilotAPI("tasks/"+id),summary:state,tag:stateTag
  }),id);
  const day="2026-06-17";
  const stamp=(attempt,second)=>day+"T10:0"+attempt+":"+String(second).padStart(2,"0")+"Z";
  const call=(attempt,second,name,cost_usd,extra={})=>({
    attempt,time:stamp(attempt,second),name,provider:"primary",model:"review-v2",stage:"review",
    status:"ok",duration_ms:420,usage:{prompt_tokens:500,completion_tokens:120},cost_usd,...extra
  });
  // A legacy successful response says nothing about the review verdict.
  // Contradictory flags exercise defensive rendering across all three views.
  const legacy=call(2,5,"兼容性检查",.12);
  const refusal=call(3,23,"回归检查",.25,{review_rejected:true});
  const errors=[
    call(2,15,"接口检查",.05,{status:"failed"}),
    call(2,20,"边界检查",.02,{status:"failed",review_rejected:true})
  ];
  const rounds=[
    [call(1,6,"本地评估",0,{status:"simulated",review_rejected:true})],
    [legacy,call(2,10,"规范检查",.13,{review_rejected:false}),...errors],
    [call(3,8,"编写补丁",.17,{stage:"code",model:"writer-v1",review_rejected:true}),
      call(3,13,"类型检查",.08,{review_rejected:"true"}),refusal]
  ];
  const sum=rows=>rows.reduce((n,r)=>n+r.cost_usd,0);
  const records=rounds.flat();
  const attempts=rounds.map((agent_calls,i)=>({
    attempt:i+1,started_at:stamp(i+1,0),finished_at:stamp(i+1,30),status:i===2?"failed":"retry",
    calls:agent_calls.length,cost_usd:sum(agent_calls),simulated:i===0,agent_calls
  })).reverse();
  const row={...summary.tasks.find(t=>t.id===id),status:"failed",attempt:3,max_attempts:3,
    title:"检查重复扣款的回归用例",created_at:stamp(1,0),updated_at:stamp(3,30),cost_usd:sum(records)};
  assert.equal(row.id,id);
  const report={view:"report",mode:"live",day,spent_usd:row.cost_usd,repositories:[task.repo],
    tasks:[{...row,agent_calls:records}],planning_calls:[]};
  const blocked=[],views=[],api=url+"/api/**";
  const inject=route=>{
    const req=route.request(), path=req.url().slice(url.length);
    if (req.method()!=="GET") {
      blocked.push(req.method()+" "+new URL(req.url()).pathname);
      return route.abort();
    }
    const send=(json,name)=>route.fulfill({json,headers:{"X-State-Tag":tag,ETag:'"decision-'+name+'"'}});
    if (path==="/api/state?view=summary") return send({...summary,tasks:[row],actions:{},task_estimates:{}},"board");
    if (path==="/api/tasks/"+id) return send({...task,...row,logs:[],error:"",agent_calls:records},"task");
    if (path==="/api/attempts?id="+id) return route.fulfill({json:{attempts}});
    if (path==="/api/state?view=usage" || path==="/api/state?view=report") {
      const json=path.endsWith("=usage")?usageFixture(report):report;
      views.push(json.view);
      return route.fulfill({json});
    }
    if (path.startsWith("/api/logs?")) {
      const events=[refusal,errors[0],legacy].map(c=>({
        task:id,repo:task.repo,title:row.title,agent:c.name,kind:"call",time:c.time,status:c.status,
        cost_usd:c.cost_usd,review_rejected:c.review_rejected,message:"第 "+c.attempt+" 轮 · 审查"
      }));
      return route.fulfill({json:{events,total:events.length,limit:25,next_cursor:""}});
    }
    return route.fallback();
  };
  const check=async(rows,expected)=>{
    await rows.first().waitFor();
    assert.equal(await rows.count(),expected.length);
    for (const record of expected) {
      const entry=rows.filter({hasText:record.name});
      assert.equal(await entry.count(),1,record.name);
      const text=await entry.innerText();
      assert.equal(text.includes("要求修改"),record===refusal,text);
      if (record.status==="failed") assert.match(text,/失败/);
      if (record.status==="simulated") assert.match(text,/模拟/);
      if (record===legacy || record===refusal) assert.doesNotMatch(text,/通过|失败/);
    }
  };
  const layout=async selectors=>{
    for (const selector of selectors) {
      const fits=await page.locator(selector).evaluateAll(nodes=>
        nodes.length>0 && nodes.every(n=>n.clientWidth>0 && n.scrollWidth<=n.clientWidth+1));
      assert.ok(fits,"mobile overflow in "+selector);
    }
  };
  const log=page.locator("#detail-body .agent-log li");
  const costs=page.locator("#costs-list [data-cost-call]");
  await page.route(api,inject);
  try {
    await page.reload();
    await page.locator('#rows tr[data-id="'+id+'"] .task-link').click();
    await check(log,records);
    await log.filter({hasText:refusal.name}).scrollIntoViewIfNeeded();
    await snap("review-decisions");
    await page.setViewportSize(mobile);
    await layout(["#detail","#detail-body",".agent-log",".agent-log li"]);

    await page.click("#attempts-open");
    const cards=page.locator("#attempts-list [data-attempt-number]");
    await cards.first().waitFor();
    assert.deepEqual(await cards.evaluateAll(nodes=>nodes.map(n=>n.dataset.attemptNumber)),["3","2","1"]);
    for (const attempt of attempts) {
      const card=page.locator('#attempts-list [data-attempt-number="'+attempt.attempt+'"]');
      await card.locator("details.attempt-calls > summary").click();
      await check(card.locator(".attempt-call"),attempt.agent_calls);
    }
    await layout(["#attempts-dialog",".attempt-card",".attempt-call"]);
    await page.locator(".attempt-call").filter({hasText:refusal.name}).evaluate(n=>n.scrollIntoView({block:"center"}));
    await snap("mobile-review-decisions");
    await page.click("#attempts-close");
    await page.click("#detail [data-close]");
    await page.waitForSelector("#detail-body .meta",{state:"detached"});

    await page.setViewportSize(desktop);
    await page.evaluate(()=>window.ForgeNavigation.open("costs"));
    await check(costs,records);
    const amount=async(key,value)=>assert.equal(await page.innerText("#costs-"+key),value);
    await amount("total","$0.82");
    await amount("failed","$0.07");
    await page.selectOption("#costs-kind","rejected");
    await check(costs,[refusal]);
    await amount("total","$0.25");
    await amount("failed","$0.00");
    await snap("review-decision-costs");
    await page.setViewportSize(mobile);
    await layout(["html","#costs-page","#costs-detail","#costs-list","[data-cost-call]"]);
    await page.selectOption("#costs-kind","failed");
    await check(costs,errors);
    await amount("total","$0.07");
    await amount("failed","$0.07");
    await page.click("#costs-close");
    await page.waitForSelector("#task-workspace");
    await page.setViewportSize(desktop);
    await page.evaluate(()=>window.ForgeNavigation.open("reports"));
    await page.click("#report-usage");
    await page.waitForSelector("#report-errors");
    assert.equal(await page.innerText("#report-errors"),"28.6%");
    assert.match(await page.innerText("#report-body"),/审查要求修改共 1 次/);
    assert.deepEqual(views,["usage","report"]);
    await page.click("#report-close");
    await page.waitForSelector("#task-workspace");
    await page.evaluate(()=>window.ForgeLogs.open());
    await page.waitForSelector("#logs-dialog .lg-type");
    assert.deepEqual(await page.locator("#logs-dialog .lg-type").allTextContents(),["要求修改","调用失败","调用成功"]);
    await page.click("#logs-close");
    await page.waitForSelector("#task-workspace");
    assert.deepEqual(blocked,[]);
    console.log("Review decisions, multi-attempt history, mobile layout and separate failure costs verified");
  } finally {
    await page.unroute(api,inject);
    await page.setViewportSize(desktop);
    await page.reload();
    await page.waitForSelector("#rows .task-link");
  }
};
