"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");
const usageFixture=require("./usage-fixture.cjs");

// One paused fixture, with the same settled calls on every read surface.
module.exports=async ({page,url,id,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  assert.ok(await page.evaluate(()=>state.mode==="live" && state.paused && window.pilotIsAdmin()));
  const {task,summary,tag}=await page.evaluate(async id=>({
    task:await window.pilotAPI("tasks/"+id),summary:state,tag:stateTag
  }),id);
  const {repo}=task, day="2026-06-17", original=page.viewportSize();
  const stamp=(attempt,s)=>day+"T10:0"+attempt+":"+s+"Z";
  const call=(attempt,stage,name,model,input,output,cost_usd,cache={},extra={})=>({
    attempt,stage,name,provider:"primary",model,time:stamp(attempt,"10"),status:"ok",cost_usd,duration_ms:120,
    usage:{prompt_tokens:input,completion_tokens:output,...cache},...extra
  });
  const rounds=[
    [call(1,"code","编码","writer",0,0,.125,{},{status:"failed",estimated:true,duration_ms:0})],
    [call(2,"code","备用编码","legacy",0,0,0,{},{status:"failed",duration_ms:503})],
    [call(3,"plan","规划","planner",40,8,.25,{cache_read_tokens:12,cache_write_tokens:2},
      {cache_read_usd:.03125,cache_write_usd:.015625}),
    call(3,"code","编码","writer",43,10,.125,{},{time:stamp(3,"15")}),
    call(3,"review","审查","critic",20,5,.125,{cache_read_tokens:0},{time:stamp(3,"20"),review_rejected:true})]
  ];
  const sum=calls=>calls.reduce((n,c)=>n+c.cost_usd,0);
  const attempts=rounds.map((agent_calls,i)=>({attempt:i+1,started_at:stamp(i+1,"00"),finished_at:stamp(i+1,"30"),
    status:"failed",calls:agent_calls.length,estimated:i===0,cost_usd:sum(agent_calls),agent_calls})).reverse();
  const records=rounds.flat(),row={...summary.tasks.find(t=>t.id===id),attempt:3,max_attempts:3,status:"failed",
    created_at:stamp(1,"00"),updated_at:stamp(3,"30"),title:"核对结算页金额舍入",cost_usd:sum(records)};
  assert.equal(row.id,id);
  const plan=call(1,"goal","规划","outliner",0,0,.25,{},{status:"interrupted",duration_ms:0});
  const report={view:"report",mode:"live",day,spent_usd:.875,repositories:[repo],
    tasks:[{...row,agent_calls:records}],planning_calls:[{repo,estimated:true,estimate_usd:.25,call:plan}]};
  let currentReport=report;
  const api=url+"/api/**",blocked=[];
  const inject=route=>{
    const req=route.request(),path=req.url().slice(url.length);
    if(req.method()!=="GET") {
      blocked.push(req.method()+" "+new URL(req.url()).pathname);
      return route.abort();
    }
    const send=(json,name)=>route.fulfill({json,headers:{"X-State-Tag":tag,ETag:'"coverage-'+name+'"'}});
    if(path==="/api/state?view=summary") return send({...summary,tasks:[row],actions:{},task_estimates:{}},"board");
    if(path==="/api/tasks/"+id) return send({...task,...row,logs:[],agent_calls:records},"task");
    if(path==="/api/attempts?id="+id) return route.fulfill({json:{attempts}});
    if(path==="/api/state?view=report") return send(currentReport,currentReport===report?"report":"report-903");
    if(path==="/api/state?view=usage") return send(usageFixture(currentReport),"usage");
    return route.fallback();
  };
  const open=id=>page.evaluate(id=>window.ForgeNavigation.open(id),id);
  const checkCalls=async rows=>{
    const text=model=>rows.filter({hasText:model}).innerText();
    const missing=await text("legacy");
    assert.match(missing,/用量未记录/);
    assert.doesNotMatch(missing,/0 输入|0 输出|估算/);
    assert.match(missing,/503 毫秒/);
    assert.match(missing,/\$0\.00/);
    assert.match(await text("critic"),/缓存读取 0、写入 0/);
    assert.match(await text("planner"),/缓存读取 12、写入 2/);
    const writer=rows.filter({hasText:"writer"});
    assert.equal(await writer.filter({hasText:/用量未知/}).count(),1);
    assert.equal(await writer.filter({hasText:/缓存拆分未记录/}).count(),1);
  };
  const field=key=>page.locator("#report-"+key);
  const exact=async values=>{
    for(const [key,value] of Object.entries(values)) assert.equal(await field(key).innerText(),value,key);
  };
  const choose=model=>field("model").selectOption(model?JSON.stringify(["primary",model]):"");
  const download=async ()=>{
    const [file]=await Promise.all([page.waitForEvent("download"),field("export").click()]);
    const text=fs.readFileSync(await file.path(),"utf8");
    assert.doesNotMatch(text,/writer|legacy|outliner|agent_calls|primary/);
    return JSON.parse(text);
  };
  const shot=async name=>{
    await field("body").locator(".rp-stats").first().evaluate(el=>{
      el.scrollIntoView({block:"start",behavior:"instant"});
      // Leave the desktop toolbar clear of the first row of metrics.
      if(innerWidth>=960 && el.getBoundingClientRect().top<76) window.scrollBy({top:-76,behavior:"instant"});
    });
    for(const selector of ["html","#pilot-report","#report-body .rp-stats","#report-body .rp-scroll li"]) {
      assert.ok(await page.locator(selector).evaluateAll(rows=>rows.length>0 &&
        rows.every(el=>el.scrollWidth<=el.clientWidth+1)),selector+" overflow");
    }
    await snap(name);
  };
  await page.route(api,inject);
  try {
    await page.reload();
    await page.locator('#rows tr[data-id="'+id+'"] .task-link').click();
    await checkCalls(page.locator("#detail-body .agent-log li"));
    await page.click("#attempts-open");
    for(const n of [3,2,1]) await page.click('[data-attempt-number="'+n+'"] details.attempt-calls > summary');
    await checkCalls(page.locator("#attempts-list .attempt-call"));
    await page.click("#attempts-close");
    await page.click("#detail [data-close]");
    await page.waitForSelector("#detail-body .meta",{state:"detached"});

    await open("reports");
    await field("usage").click();
    await exact({tokens:"103 / 23","cache-tokens":"12 / 2","cache-cost":"$0.046875",cost:"$0.875",errors:"40.0%",
      "token-coverage":"用量已记录 3 / 6 次","cache-coverage":"拆分已上报 2 / 3 次"});
    const {metrics:m,coverage}=await download();
    assert.equal(coverage.daily_mismatch,false);
    assert.deepEqual([m.usage_calls,m.cache_reported_calls,m.no_tokens,m.failed,m.planning_interrupted],[3,2,3,2,1]);
    assert.deepEqual([m.input_tokens,m.output_tokens,m.cache_read_tokens,m.cache_write_tokens,m.cost_usd],[103,23,12,2,.875]);
    for(const [key,name] of [["model","writer"],["agent","编码 / 编码"]]) {
      const group=field("by-"+key).locator("li").filter({hasText:name});
      assert.match(await group.innerText(),/用量 1 \/ 2 · 缓存拆分 0 \/ 1/);
      assert.equal(await group.locator('[data-label="输入 / 输出"]').innerText(),"43 / 10");
    }
    const empty=field("by-model").locator("li").filter({hasText:"outliner"});
    assert.equal(await empty.locator('[data-label="输入 / 输出"]').innerText(),"—");
    await shot("report-coverage");
    await page.setViewportSize({width:320,height:740});
    await shot("mobile-report-coverage");
    await choose("writer");
    await exact({tokens:"43 / 10","token-coverage":"用量已记录 1 / 2 次","cache-coverage":"拆分已上报 0 / 1 次",
      "cache-tokens":"—","cache-cost":"—","cache-read":"—","cache-write":"—",cost:"$0.25"});
    await choose("critic");
    await exact({"cache-tokens":"0 / 0","cache-coverage":"拆分已上报 1 / 1 次","cache-cost":"$0.00",cost:"$0.125"});
    await choose("outliner");
    await exact({tokens:"—","token-coverage":"用量已记录 0 / 1 次","cache-tokens":"—",cost:"$0.25",errors:"—"});
    const {metrics:lost}=await download();
    assert.deepEqual([lost.input_tokens,lost.output_tokens,lost.usage_calls,lost.cache_reported_calls,lost.no_tokens,
      lost.planning_estimated_usd,lost.cost_usd],[0,0,0,0,1,.25,.25]);
    await field("close").click();
    await page.waitForSelector("#task-workspace");
    await open("tokens");
    await page.waitForSelector("#tokens-content");
    assert.equal(await page.innerText("#tokens-total"),"126");
    assert.match(await page.innerText("#tokens-coverage"),/3 \/ 6/);
    assert.match(await page.innerText("#tokens-cache-note"),/2 \/ 3/);
    await page.click("#tokens-close");
    await page.waitForSelector("#task-workspace");
    // A tiny unassigned charge changes the displayed daily amount. The
    // reports and cost breakdown must agree even across a rounding tie.
    const retained=50.000000499, billed=50.000000501;
    records[1].cost_usd=retained-.875;
    report.tasks[0].cost_usd=sum(records);
    report.spent_usd=billed;
    await open("reports");
    await field("usage").click();
    await exact({today:"$50.00"});
    assert.match(await field("coverage").innerText(),/当日调度计费存在差额/);
    const exported=await download();
    assert.equal(exported.coverage.daily_mismatch,true);
    assert.equal(exported.period.daily_ledger_usd,billed);
    assert.equal(exported.period.today_usd,retained);
    await field("close").click();
    await page.waitForSelector("#task-workspace");
    await open("costs");
    await page.selectOption("#costs-period","today");
    await page.waitForSelector("#costs-ledger");
    assert.match(await page.innerText("#costs-ledger"),/\$50\.000001 · 比留存费用多 ＜\$0\.000001/);
    await page.click("#costs-close");
    await page.waitForSelector("#task-workspace");
    // Subtracting close amounts loses digits relative to the difference.
    // Keep an exact microdollar distinct from a smaller, real charge.
    for(const [booked,delta] of [[.010001,"$0.000001"],[.0100009,"＜$0.000001"],[.0100015,"$0.000002"]]) {
      currentReport={...report,spent_usd:booked,planning_calls:[],tasks:[{...row,cost_usd:.01,
        agent_calls:[call(1,"code","编码","writer",10000,0,.01)]}]};
      await open("costs");
      await page.selectOption("#costs-period","today");
      await page.waitForSelector("#costs-ledger");
      assert.ok((await page.innerText("#costs-ledger")).includes("比留存费用多 "+delta+"。"));
      await page.click("#costs-close");
      await page.waitForSelector("#task-workspace");
    }

    // The same 903 receipts used by the compact expense and trace tests,
    // expanded to the full report wire format. No task crossed its call cap.
    const {usage,charge}=require("./usage-sum-fixture.cjs").large(day);
    const {labels,tasks,...state}=usage;
    currentReport={...state,view:"report",tasks:tasks.map(t=>({...t,
      agent_calls:t.agent_calls.map(({label,input,output,...c})=>({...c,...labels[label],
        usage:{prompt_tokens:input,completion_tokens:output}}))
    }))};
    await open("reports");
    await field("usage").click();
    await exact({cost:"$90.300452",today:"$90.300452",month:"$90.300452"});
    assert.doesNotMatch(await field("coverage").innerText(),/当日调度计费存在差额/);
    assert.match(await field("body").locator(".rp-cost .rp-column").last().getAttribute("aria-label"),
      /903 次，费用 \$90\.300452/);
    const large=await download();
    assert.equal(large.coverage.daily_mismatch,false);
    assert.equal(large.metrics.usage_calls,903);
    for(const amount of [large.metrics.cost_usd,large.period.today_usd,large.period.month_usd,
      large.period.daily_ledger_usd,large.trend.at(-1).cost_usd]) assert.equal(amount,charge*903);
    await field("close").click();
    assert.deepEqual(blocked,[]);
  } finally {
    await page.unroute(api,inject);
    await page.setViewportSize(original);
    // A failed assertion can leave #/reports open. Reloading that fragment
    // would hide the board and replace the original error with a timeout.
    await page.goto(url);
    await page.waitForSelector("#rows .task-link");
  }
  console.log("Missing usage, explicit zero and partial cache coverage verified across task, attempt, report and Token views");
};
