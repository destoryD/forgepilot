"use strict";
const usageFixture=require("./usage-fixture.cjs");
const assert=require("node:assert/strict");
const fs=require("node:fs");

// The first period of this 366-day window is half a month. Its highest
// expense still has two retained task calls, but the token peak has none.
const day="2027-01-15", from="2026-01-15", to="2026-01-31", repo="demo/checkout", other="demo/cart";
const row=(day,input,extra={})=>({day,repo,kind:"task",calls:1,missing:0,failed:0,estimated:0,
  archived:0,input,output:0,read:0,write:0,cost_usd:.125,...extra});
const history={view:"token_history",mode:"live",day,from,planning:true,partial:false,rows:[
  row(from,1600,{calls:2,archived:1,failed:1,cost_usd:.625,
    archived_usage:{input:200,output:0,cost_usd:.5}}),row(to,900),
  row(from,600,{kind:"planning",failed:1}),row(from,5000,{repo:other,failed:1}),
  row("2026-02-01",400),
  ...Array.from({length:9},(_,i)=>row("2026-"+String(i+3).padStart(2,"0")+"-08",i?100:4800,{archived:1})),
  row(day,300)
]};
function call(date,input,status="ok",stage="code") {
  return {time:date+"T08:00:00Z",stage,status,name:stage==="goal"?"目标规划":"研发",provider:"local",
    model:stage==="goal"?"planner":"writer",cost_usd:.125,usage:{prompt_tokens:input,completion_tokens:0}};
}
function task(id,repo,...agent_calls) {
  return {id:id.repeat(16),repo,status:"merged",created_at:agent_calls[0].time,cost_usd:.125*agent_calls.length,agent_calls};
}
const report={view:"report",mode:"live",day,spent_usd:.125,repositories:[repo,other],
  planning_calls:[{repo,estimated:false,call:call(from,600,"failed","goal")}],
  tasks:[task("a",repo,call("2026-01-14",700,"failed"),call(from,1400,"failed"),call(to,900),
    call("2026-02-01",400),call(day,300)),task("b",other,call(from,5000,"failed"))]};

// The failed model would be on page two by tokens. Among equal charges
// the most recent paid writer has the fewest tokens.
const freeDay="2027-01-14";
const splitDay="2027-01-13";
const expenseHistory={...history,rows:[
  row(splitDay,300,{calls:3,cost_usd:12.000125}),
  row(freeDay,30000,{cost_usd:0}),
  row(day,21000,{calls:7,missing:1,failed:1,estimated:1,cost_usd:12.75})
]};
const expenseReport={...report,spent_usd:12.75,planning_calls:[],tasks:[
  ...Array.from({length:6},(_,i)=>({...call(day,(6-i)*1000),model:"writer-"+(6-i),
    time:day+"T"+(10+i)+":00:00Z"})),
  {...call(day,0,"failed"),model:"retry",estimated:true,cost_usd:12},
  {...call(freeDay,30000),model:"free",cost_usd:0},
  ...[12,.000125,0].map((cost_usd,i)=>({...call(splitDay,100),model:"partial-"+i,cost_usd}))
].map((c,i)=>({...task((i+1).toString(16),repo,c),cost_usd:c.cost_usd,status:c.status==="failed"?"failed":"merged"}))};

module.exports=async ({page,url,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  const open=id=>page.evaluate(id=>window.ForgeNavigation.open(id),id);
  const el=id=>page.locator("#tokens-"+id), h=id=>el("history-"+id);
  const bin=date=>h("rows").locator('li[data-history-from="'+date+'"]');
  const detail=date=>bin(date).locator("button[data-history-detail]");
  const api=url+"/api/**", calls=url+"/api/state?view=usage", trend=url+"/api/tokens/history";
  const unexpected=[];
  let next;
  const guard=async route=>{
    const req=route.request();
    if(req.method()==="GET") {
      if(![calls,trend].includes(req.url())) return route.fallback();
      if(req.url()===next?.endpoint) {
        const {json,tag,status}=next;
        next=null;
        return route.fulfill({status,json:usageFixture(json),headers:{"X-State-Tag":tag}});
      }
    }
    unexpected.push(req.method()+" "+req.url());
    return route.fulfill({status:409,json:{error:"意外请求"}});
  };
  async function load(button,json=report,tag='"trace-fixture"',status=200) {
    const endpoint=json.view==="token_history"?trend:calls;
    next={endpoint,json:status===200?json:{error:"暂时无法读取"},tag,status};
    const [response]=await Promise.all([page.waitForResponse(endpoint),button?button.click():open("tokens")]);
    assert.equal(response.status(),status);
    await page.locator("#tokens-refresh:enabled").waitFor();
    assert.equal(next,null);
    assert.deepEqual(unexpected,[]);
  }
  const selected=async (get,fields)=>{
    for(const [id,value] of Object.entries(fields)) assert.equal(await get(id).inputValue(),value,id);
  };
  const download=async()=>{
    const [file]=await Promise.all([page.waitForEvent("download"),el("export").click()]);
    return JSON.parse(fs.readFileSync(await file.path(),"utf8"));
  };
  const traced=async (kind,total)=>{
    assert.ok(await el("trace").isVisible());
    await selected(el,{period:"custom",from,to,repo:":"+repo,kind});
    assert.equal(await el("total").innerText(),total);
  };
  const denied=async narrowed=>{
    await load(el("refresh"),narrowed,'"restricted"');
    assert.ok(await el("error").isVisible());
    assert.ok(await el("export").isDisabled());
    for(const id of ["groups","calls","total","trace-ledger","trace-note"]) assert.equal(await el(id).textContent(),"");
    assert.ok(await el("trace-ledger").isHidden());
  };
  const filters={period:"366",unit:"month",repo,kind:"task",metric:"cost_usd"};
  await page.route(api,guard);
  try {
    await load();
    await load(el("tab-history"),history);
    for(const [id,value] of Object.entries(filters)) if(id!=="metric") await h(id).selectOption(value);
    assert.ok(await h("peak-detail").isHidden());
    await h("next").click();
    const archived=bin("2026-03-01");
    assert.match(await archived.innerText(),/已全部归档/);
    assert.equal(await archived.locator("button").count(),0);
    await h("metric").selectOption("cost_usd");
    assert.match(await h("peak").innerText(),/2026-01-15.*2026-01-31/);
    assert.equal(await h("page").innerText(),"2 / 2");
    await h("peak-detail").scrollIntoViewIfNeeded();
    await snap("token-trace-peak");
    await load(h("peak-detail"));
    await traced("task","2,300");
    await selected(el,{sort:"cost"});
    assert.match(await el("trace-note").innerText(),/2 次调用.*1 次已归档/);
    const ledger=el("trace-ledger");
    const expected={
      period:{calls:3,input:2500,output:0,cost_usd:.75},
      retained:{calls:2,input:2300,output:0,cost_usd:.25},
      archived:{calls:1,input:200,output:0,cost_usd:.5}
    };
    const checkLedger=async()=>{
      assert.ok(await ledger.isVisible());
      assert.deepEqual(await ledger.locator("dt").allTextContents(),["整期 · 3 次","留存明细 · 2 次","已归档 · 1 次"]);
      assert.deepEqual(await ledger.locator("dd").allTextContents(),["2,500 Token","$0.75","2,300 Token","$0.25","200 Token","$0.50"]);
      assert.ok(await ledger.evaluate(n=>n.clientWidth>0 && n.scrollWidth<=n.clientWidth+1));
    };
    await checkLedger();
    const lastDay=el("chart").locator("button").last();
    await lastDay.press("Enter");
    assert.equal(await el("total").innerText(),"900");
    await checkLedger();
    await el("return").press("Enter");
    await traced("task","2,300");
    assert.ok(await lastDay.evaluate(b=>document.activeElement===b));
    await el("kind").selectOption("failed");
    await traced("failed","1,400");
    assert.equal(await el("calls").locator("li").count(),1);
    const data=await download();
    assert.deepEqual(data.trace,{from,to,kind:"task",repo});
    assert.deepEqual(data.trace_totals,expected);
    assert.match(data.trace_note,/追加筛选前.*2 次调用.*1 次已归档.*筛选后的留存调用/);
    assert.equal(data.metrics.cost,.125);
    assert.deepEqual([data.kind,data.metrics.calls,data.metrics.failed,data.metrics.total],["failed",1,1,1400]);
    await el("reset").click();
    await traced("task","2,300");
    await el("trace").evaluate(n=>n.scrollIntoView({block:"start",behavior:"instant"}));
    await snap("token-trace");
    const previousSize=page.viewportSize();
    try {
      await page.setViewportSize({width:320,height:760});
      await el("trace").evaluate(n=>n.scrollIntoView({block:"start",behavior:"instant"}));
      await checkLedger();
      const positions=await Promise.all(["advanced","reset"].map(id=>el(id).boundingBox()));
      assert.ok(Math.abs(positions[0].y-positions[1].y)<2);
      await snap("mobile-token-trace");
    } finally {
      await page.setViewportSize(previousSize);
    }
    await load(el("trace-back"),history,'"retry"',503);
    assert.ok(await el("error").isVisible());
    assert.ok(await el("export").isDisabled());
    await load(el("refresh"),history);
    await selected(h,filters);
    assert.equal(await page.evaluate(()=>document.activeElement.id),"tokens-history-peak-detail");
    assert.equal(await h("page").innerText(),"2 / 2");
    // Matching totals do not prove that an earlier archive count is current.
    await load(detail(from),report,'"newer"');
    await traced("task","2,300");
    await selected(el,{sort:"cost"});
    assert.doesNotMatch(await el("trace-note").innerText(),/1 次已归档/);
    const changed=await download();
    assert.doesNotMatch(changed.trace_note,/1 次已归档/);
    assert.ok(!Object.hasOwn(changed,"trace_totals") && await ledger.isHidden());
    assert.match(changed.trace_note,/归档数量请返回趋势核对/);
    await denied({...report,repositories:[other],planning_calls:[],tasks:[report.tasks[1]]});

    await load(el("trace-back"),history);
    assert.equal(await page.evaluate(()=>document.activeElement.dataset.historyDetail),from);
    await h("kind").selectOption("planning");
    await load(detail(from));
    await traced("planning","600");
    assert.ok(await ledger.isVisible());
    assert.deepEqual((await download()).trace_totals.archived,{calls:0,input:0,output:0,cost_usd:0});
    const {planning_calls,...tasksOnly}=report;
    await denied(tasksOnly);
    await load(el("trace-back"),history);
    await h("kind").selectOption("all");
    await load(h("peak-detail"));
    await traced("all","2,900");
    await load(el("trace-clear"));
    assert.ok(await el("trace").isHidden());
    assert.ok(await el("content").isVisible());
    await selected(el,{period:"week",repo:"",kind:"all"});
    await el("period").selectOption("today");
    assert.equal(await el("total").innerText(),"300");
    // Valid history rows can still refer to an older protocol, a partial
    // interval or differently metered receipts with the same call count.
    const {archived_usage,...legacy}=history.rows[0];
    for(const [first,partial,note] of [
      [legacy,false,/缺少归档/],
      [history.rows[0],true,/不完整/],
      [{...legacy,archived_usage:{...archived_usage,input:201}},false,/未能对上/],
      [{...legacy,archived_usage:{...archived_usage,cost_usd:.49}},false,/未能对上/]
    ]) {
      await load(el("tab-history"),{...history,partial,rows:[first,...history.rows.slice(1)]});
      for(const [id,value] of Object.entries(filters)) await h(id).selectOption(value);
      await load(h("peak-detail"));
      await traced("task","2,300");
      assert.ok(await ledger.isHidden());
      assert.equal(await ledger.textContent(),"");
      assert.match(await el("trace-note").innerText(),note);
      const local=await download();
      assert.equal(local.metrics.cost,.25);
      assert.ok(!Object.hasOwn(local,"trace_totals"));
      await load(el("trace-clear"));
    }
    console.log("Archive split, retained amounts, partial periods and incompatible receipts verified");

    const groups=el("groups").locator("button[data-token-group]"),items=el("calls").locator("li");
    const mostExpensive=async()=>{
      await selected(el,{period:"custom",from:day,to:day,repo:":"+repo,kind:"task",group:"model",sort:"cost"});
      assert.equal(await el("sort").locator("option:checked").innerText(),"记账费用");
      assert.equal(await el("rank").innerText(),"费用排行");
      assert.match(await el("cost-basis").innerText(),/留存费用 \$12\.75.*占比.*1 次估算/);
      assert.equal(await groups.count(),6);
      assert.match(await groups.first().innerText(),/local \/ retry[\s\S]*\$12\.00[\s\S]*94\.1%/);
      assert.match(await groups.first().innerText(),/用量未记录.*含估算/);
      assert.equal(await groups.first().locator("meter").getAttribute("aria-valuetext"),"94.1%");
      assert.match(await groups.nth(1).innerText(),/\$0\.125/);
      assert.match(await el("detail-summary").innerText(),/用量未记录.*\$12\.00.*按费用降序/);
      assert.match(await items.first().innerText(),/失败/);
      assert.match(await el("cost").innerText(),/\$12\.75/);
    };
    await load(el("tab-history"),expenseHistory);
    for(const [id,value] of Object.entries({...filters,period:"30",unit:"day"})) await h(id).selectOption(value);
    assert.match(await h("peak").innerText(),/\$12\.75.*2027-01-15/);
    await load(h("peak-detail"),expenseReport);
    await mostExpensive();
    try {
      for(const width of [1360,320]) {
        await page.setViewportSize({width,height:width===320?760:880});
        await el("breakdown").evaluate(node=>{
          node.scrollIntoView({block:"start",behavior:"instant"});
          window.scrollBy({top:-84,behavior:"instant"});
        });
        for(const css of ["html","#tokens-breakdown","#tokens-groups","#tokens-detail","#tokens-calls"]) {
          assert.ok(await page.locator(css).evaluate(n=>n.clientWidth>0 && n.scrollWidth<=n.clientWidth+1),
            css+" overflow at "+width);
        }
        await snap((width===320?"mobile-":"")+"token-trace-cost");
      }
    } finally {await page.setViewportSize(previousSize);}
    const paid=await download();
    assert.equal(paid.trace_totals.period.cost_usd,12.75);
    assert.match(paid.trace_note,/1 次费用估算.*1 次未记录用量/);
    assert.deepEqual(paid.trace,{from:day,to:day,repo,kind:"task"});
    assert.deepEqual([paid.sort,paid.metrics.calls,paid.metrics.total,paid.metrics.cost],["cost",7,21000,12.75]);
    assert.deepEqual(paid.groups.map(g=>g.cost),[12,...Array(6).fill(.125)]);
    const top=paid.groups[0];
    assert.deepEqual([top.name,top.missing,top.failed,top.estimated],["local / retry",1,1,1]);

    await el("group").selectOption("repo");
    assert.match(await el("detail-summary").innerText(),/7 次调用.*\$12\.75.*按费用降序/);
    assert.match(await items.first().innerText(),/local \/ retry/);
    assert.match(await items.nth(1).innerText(),/local \/ writer-1/);
    assert.match(await items.nth(2).innerText(),/local \/ writer-2/);
    await el("sort").selectOption("total");
    assert.ok(await el("cost-basis").isHidden());
    assert.match(await items.first().innerText(),/local \/ writer-6/);
    await el("group").selectOption("model");
    assert.match(await groups.first().innerText(),/local \/ writer-6/);
    assert.doesNotMatch(await el("groups").innerText(),/local \/ retry/);
    await el("reset").click();
    await mostExpensive();
    await load(el("trace-back"),expenseHistory);
    await load(detail(day),expenseReport);
    await mostExpensive();
    await load(el("trace-back"),expenseHistory);
    await load(detail(freeDay),expenseReport);
    await selected(el,{from:freeDay,to:freeDay,sort:"cost"});
    assert.match(await groups.first().innerText(),/local \/ free[\s\S]*\$0\.00/);
    assert.doesNotMatch(await groups.first().innerText(),/NaN|Infinity|%/);
    assert.match(await el("cost-basis").innerText(),/合计为零.*无费用占比/);
    assert.ok(await groups.first().locator("meter").isHidden());
    const free=await download();
    assert.deepEqual([free.sort,free.metrics.cost,free.groups[0].cost],["cost",0,0]);
    await load(el("trace-back"),expenseHistory);
    await load(detail(splitDay),expenseReport);
    for(const [i,label] of ["＞99.9%","＜0.1%","0.0%"].entries()) {
      assert.ok((await groups.nth(i).innerText()).includes(label));
      assert.equal(await groups.nth(i).locator("meter").getAttribute("aria-valuetext"),label);
    }
    await el("group").selectOption("repo");
    assert.equal(await groups.first().locator("meter").getAttribute("aria-valuetext"),"100.0%");
    await load(el("trace-clear"),expenseReport);
    await selected(el,{period:"week",kind:"all",sort:"total"});
    assert.ok(await el("cost-basis").isHidden());
    assert.ok(!Object.hasOwn(await download(),"trace_note"));
    assert.ok(!Object.hasOwn(await download(),"trace_totals"));
    console.log("Token expense peak and date traces, zero fees and ranked detail exports verified");

    const usageSum=require("./usage-sum-fixture.cjs"),sample=usageSum(day);
    assert.equal(sample.sequential.toFixed(6),"0.105187");
    assert.notEqual(sample.sequential,sample.usage.spent_usd);
    await load(el("tab-history"),{...history,rows:sample.rows});
    await h("reset").click();
    await h("metric").selectOption("cost_usd");
    assert.equal(await h("cost").innerText(),"$0.105188");
    assert.match(await h("peak").innerText(),/\$0\.105188/);
    await load(h("peak-detail"),sample.usage);
    assert.ok(await el("trace-ledger").isVisible());
    assert.equal((await el("trace-ledger").innerText()).match(/\$0\.105188/g)?.length,2);
    for(const id of ["cost","cost-basis","groups","detail-summary"]) {
      assert.match(await el(id).innerText(),/\$0\.105188/,id);
    }
    const combined=await download();
    assert.equal(combined.trace_totals.period.calls,561);
    assert.equal(combined.trace_totals.retained.cost_usd,sample.usage.spent_usd);
    assert.equal(combined.metrics.cost,561*sample.charge);
    assert.notEqual(combined.trace_totals.period.cost_usd,combined.trace_totals.retained.cost_usd);
    console.log("Cross-repository 561-call rounding and unrounded export verified");

    // With 903 calls, naive accumulation misses the half-microdollar tie
    // by more than the display tolerance and used to hide the whole ledger.
    const large=usageSum.large(day),full=903*large.charge;
    assert.equal(large.charge,.1000005);
    assert.equal(large.sequential.toFixed(6),"90.300451");
    assert.equal(full.toFixed(6),"90.300452");
    await load(el("trace-back"),{...history,rows:large.rows});
    await h("reset").click();
    await h("metric").selectOption("cost_usd");
    assert.equal(await h("cost").innerText(),"$90.300452");
    assert.match(await h("peak").innerText(),/\$90\.300452/);
    assert.deepEqual(await h("rank-rows").locator(".tu-rank-value").allTextContents(),["$45.300227","$45.000225"]);
    await load(h("peak-detail"),large.usage);
    assert.ok(await ledger.isVisible());
    assert.equal((await ledger.innerText()).match(/\$90\.300452/g)?.length,2);
    assert.doesNotMatch(await el("trace-note").innerText(),/未能对上/);
    for(const id of ["cost","cost-basis","groups","detail-summary"]) {
      assert.match(await el(id).innerText(),/\$90\.300452/,id);
    }
    const reconciled=await download();
    assert.deepEqual(reconciled.trace_totals.retained,{calls:903,input:16254903,output:1429449,cost_usd:full});
    assert.equal(reconciled.trace_totals.period.cost_usd,large.rows[0].cost_usd+large.rows[1].cost_usd);
    assert.deepEqual(reconciled.trace_totals.archived,{calls:0,input:0,output:0,cost_usd:0});
    assert.equal(reconciled.metrics.cost,full);
    assert.equal(reconciled.trend[0].cost,full);
    assert.equal(reconciled.groups[0].cost,full);
    console.log("Cross-repository 903-call expense trace, ranking and exact detail export verified");

    // Four different leaders over two dates. On either date the first
    // receipt failed, with an absent split on one and a real zero on the other.
    const components={...history,rows:[
      row(freeDay,220,{calls:2,failed:1,output:46,read:75,write:2,cost_usd:.25,cache_coverage:{known:2,reported:1}}),
      row(day,115,{calls:2,failed:1,output:120,read:4,write:80,cost_usd:.25,cache_coverage:{known:2,reported:2}})
    ]};
    const receipts={...report,spent_usd:.25,repositories:[repo],planning_calls:[],tasks:[
      [freeDay,"prompt",120,1], [freeDay,"hit",100,45,75,2],
      [day,"answer",15,100,4,0], [day,"fill",100,20,0,80]
    ].map(([date,model,input,output,read,write],i)=>{
      const c={...call(date,input,i%2?"ok":"failed"),model,usage:{prompt_tokens:input,completion_tokens:output,
        cache_read_tokens:read,cache_write_tokens:write}};
      return {...task(String(i+1),repo,c),status:i%2?"merged":"failed"};
    })};
    await load(el("trace-back"),components);
    const scope={period:"90",unit:"day",repo,kind:"task"};
    for(const [id,value] of Object.entries(scope)) await h(id).selectOption(value);
    for(const [metric,date,peak,model,amount] of [
      ["input",freeDay,220,"prompt",120],["output",day,120,"answer",100],
      ["read",freeDay,75,"hit",75],["write",day,80,"fill",80]
    ]) {
      await h("metric").selectOption(metric);
      assert.ok((await h("peak").innerText()).includes(peak+" Token · "+date));
      await load(h("peak-detail"),receipts);
      const ranking={period:"custom",from:date,to:date,repo:":"+repo,kind:"task",group:"model",sort:metric};
      const leader=async()=>{
        await selected(el,ranking);
        assert.equal(await groups.first().locator("strong").innerText(),"local / "+model);
        assert.equal(await groups.first().locator("b").innerText(),String(amount));
        assert.equal(await el("name").innerText(),"local / "+model);
      };
      await leader();
      await el("kind").selectOption("failed");
      await selected(el,{...ranking,kind:"failed"});
      assert.equal(await groups.count(),1);
      if(metric==="read" || metric==="write") {
        assert.equal(await groups.first().locator("b").innerText(),metric==="read"?"—":"0");
      }
      await el("group").selectOption("repo");
      await el("sort").selectOption("calls");
      await el("reset").click();
      await leader();
      const out=await download();
      assert.deepEqual(out.trace,{from:date,to:date,repo,kind:"task"});
      assert.deepEqual(out.trace_totals.retained,out.trace_totals.period);
      assert.deepEqual([out.sort,out.group,out.metrics.calls,out.metrics[metric],out.groups[0].name,out.groups[0][metric]],
        [metric,"model",2,peak,"local / "+model,amount]);
      await load(el("trace-back"),components);
      await selected(h,{...scope,metric});
      assert.equal(await page.evaluate(()=>document.activeElement.id),"tokens-history-peak-detail");
    }
    console.log("Input, output, cache read and write peaks retain their ranking across trace resets and exports");
    // Select a non-peak point. Only an explicitly opened detail may fetch.
    await h("earlier").click();
    assert.match(await h("peak").innerText(),/2027-01-14.*缓存写入 2 Token/);
    await load(h("point-detail"),receipts);
    await selected(el,{from:freeDay,to:freeDay,sort:"write",repo:":"+repo});
    assert.equal(await el("name").innerText(),"local / hit");
    await load(el("trace-back"),components);
    assert.equal(await page.evaluate(()=>document.activeElement.id),"tokens-history-point-detail");
    assert.match(await h("peak").innerText(),/2027-01-14.*缓存写入 2 Token/);
    await load(h("point-detail"),receipts);
    await load(el("trace-back"),{...components,rows:[components.rows[1]]});
    assert.equal(await h("point-detail").count(),0);
    assert.match(await h("peak").innerText(),/80 Token · 2027-01-15/);
    assert.equal(await page.evaluate(()=>document.activeElement.id),"tokens-history-peak-detail");
    console.log("Non-peak chart selection, authorization refresh and focus restoration verified");
  } finally {
    try { await open("tasks"); }
    finally { await page.unroute(api,guard); }
  }
  assert.deepEqual(unexpected,[]);
  assert.equal(new URL(page.url()).hash,"#/tasks");
  console.log("Token trace verified across clipped, archived and restricted periods");
};
