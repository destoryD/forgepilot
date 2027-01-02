"use strict";
const usageFixture=require("./usage-fixture.cjs");
const assert=require("node:assert/strict");
const fs=require("node:fs");
const path=require("node:path");
const {randomUUID}=require("node:crypto");

// Use a fresh, isolated control plane and the actual authenticated API.
// The only allowed model is liveCatalog's loopback OpenAI fixture.
module.exports=async ({page,url,headers,data,config,plans,startControl,stopControl,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.match(config.model_endpoint,/^http:\/\/127\.0\.0\.1:\d+\/primary$/);
  assert.equal(config.scan_minutes,0);
  const dir=fs.mkdtempSync(path.join(data,"token-history-")),before=plans.length;
  const brief={repo:config.repositories[0].name,title:"独立规划留存边界复测"};
  const request=async (name,body)=>{
    const response=await fetch(url+"/api/v1/"+name,{headers,redirect:"error",
      ...(body?{method:"POST",body:JSON.stringify(body)}:{})});
    return {status:response.status,result:await response.json()};
  };
  const api=async (name,body,expected=200)=>{
    const {status,result}=await request(name,body);
    assert.equal(status,expected,name+" "+(result.error||""));
    return result;
  };
  const start=()=>startControl(dir);
  // The local planner uses the wizard's $1/$2 input/output prices per million.
  const single={input:340,output:82,cost_usd:(340+82*2)/1e6};
  const checkUsage=(item,calls)=>{
    assert.equal(item.calls,calls);
    assert.equal(item.input,calls*single.input);
    assert.equal(item.output,calls*single.output);
    if(calls) assert.ok(Math.abs(item.cost_usd-calls*single.cost_usd)<1e-12);
    else assert.equal(item.cost_usd,0);
  };
  const checkArchive=(item,count)=>{
    assert.equal(item.archived,count);
    if(count) assert.deepEqual(item.archived_usage,single);
    else assert.ok(!Object.hasOwn(item,"archived_usage"));
  };
  const exportJSON=async ()=>{
    const [file]=await Promise.all([page.waitForEvent("download"),page.click("#tokens-export")]);
    return JSON.parse(fs.readFileSync(await file.path(),"utf8"));
  };
  const checkLedger=async (detail,calls,archived)=>{
    const ledger=page.locator("#tokens-trace-ledger");
    assert.ok(await ledger.isVisible());
    const totals=detail.trace_totals;
    assert.deepEqual(Object.keys(totals).sort(),["archived","period","retained"]);
    const cells=[];
    for(const [key,title,n] of [["period","整期",calls],["retained","留存明细",calls-archived],["archived","已归档",archived]]) {
      const part=totals[key];
      assert.deepEqual(Object.keys(part).sort(),["calls","cost_usd","input","output"]);
      checkUsage(part,n);
      cells.push(title+" · "+n+" 次",(n*422).toLocaleString("zh-CN")+" Token",
        "$"+(n*single.cost_usd).toLocaleString("en-US",{minimumFractionDigits:2,maximumFractionDigits:6}));
    }
    assert.deepEqual(await ledger.locator("dt, dd").allTextContents(),cells);
  };
  let first,last,firstDay,cost=0;
  try {
    await start();
    const initial=await api("state");
    assert.equal(initial.mode,"live");
    assert.equal(initial.tasks?.length||0,0);
    // The same brief, UTC day and receipt window have one stable quote.
    // Each independent test authorization below still has its own key.
    let day=initial.day,quote=await api("goals/plan/preview",brief);
    assert.equal(quote.provider,"default");
    for(let n=0;n<65;n++) {
      const full=n===64?await api("goals/plan/preview",brief):null;
      last={...brief,revision:quote.revision,idempotency_key:randomUUID(),confirm:true};
      if(!n) first=last;
      let {status,result}=await request("goals/plan",last);
      if(status===409) {
        // Only a confirmed UTC rollover can renew this unused authorization.
        assert.equal(result.error,"需求、进程、日期、配置或规划记录范围已变化，请先核对原请求和费用，再重新预览估价");
        const today=(await api("state")).day;
        assert.ok(today>day,"unexpected quote conflict on the same UTC day");
        assert.equal(plans.length,before+n);
        const next=await api("goals/plan/preview",brief);
        assert.notEqual(next.revision,quote.revision);
        assert.deepEqual(next,{...quote,revision:next.revision});
        // Midnight can fall immediately before or after the full-window check.
        if(full && full.revision!==quote.revision) assert.deepEqual(full,next);
        day=today;
        quote=next;
        last.revision=quote.revision;
        result=await api("goals/plan",last);
      } else {
        assert.equal(status,200,result.error);
        if(full) assert.equal(full.revision,quote.revision);
      }
      if(full) assert.equal(full.receipt_window,quote.receipt_window);
      assert.ok(!result.replayed && !result.estimated && result.cost_usd>0);
      assert.equal(result.cost_usd,single.cost_usd);
      cost+=result.cost_usd;
      if(!n) {
        // Use the first receipt's actual UTC date, even if the quote was
        // issued just before midnight. It is the only receipt later evicted.
        const {planning_calls}=await api("state?view=report");
        assert.equal(planning_calls.length,1);
        firstDay=new Date(planning_calls[0].call.time).toISOString().slice(0,10);
        const {rows}=await api("tokens/history");
        assert.equal(rows.length,1);
        assert.equal(rows[0].day,firstDay);
        checkUsage(rows[0],1);
        checkArchive(rows[0],0);
        await page.goto(url+"/#/tokens");
        await page.waitForSelector("#tokens-content");
        await page.click("#tokens-tab-history");
        await page.selectOption("#tokens-history-metric","cost_usd");
        const initialExport=await exportJSON();
        checkArchive(initialExport.total,0);
        for(const bin of initialExport.series) checkArchive(bin,0);
        await page.click("#tokens-history-peak-detail");
        await page.waitForSelector("#tokens-trace");
        await checkLedger(await exportJSON(),1,0);
        await page.goto("about:blank");
      }
    }
    const rotated=await api("goals/plan/preview",brief);
    assert.notEqual(rotated.receipt_window,quote.receipt_window);
    assert.notEqual(rotated.revision,quote.revision);
    await api("goals/plan",first,409);
    assert.ok((await api("goals/plan",last)).replayed);
    const details=await api("state?view=report");
    assert.ok(details.planning_at_cap && details.planning_calls.length===64);
    assert.equal(details.tasks.length,0);
    const history=await api("tokens/history");
    assert.ok(history.planning && !history.partial);
    assert.equal(history.rows.reduce((sum,row)=>sum+row.archived,0),1);
    assert.equal(history.rows.reduce((sum,row)=>sum+row.calls,0),65);
    // These model receipts report input and output but no cache fields.
    // Evicting the first call must not make it uncheckable after restart.
    for(const row of history.rows) {
      const kept=details.planning_calls.filter(p=>new Date(p.call.time).toISOString().slice(0,10)===row.day);
      const archived=Number(row.day===firstDay);
      checkUsage(row,kept.length+archived);
      checkArchive(row,archived);
      assert.deepEqual(row.cache_coverage,{known:row.calls,reported:0});
    }
    assert.ok(Math.abs(history.rows.reduce((sum,r)=>sum+r.cost_usd,0)-cost)<1e-9);
    await stopControl();
    await start();
    assert.deepEqual((await api("tokens/history")).rows,history.rows);
    await page.goto(url+"/#/tokens");
    await page.waitForSelector("#tokens-content");
    await page.selectOption("#tokens-period","all");
    assert.equal(await page.innerText("#tokens-total"),(64*422).toLocaleString("zh-CN"));
    await page.click("#tokens-tab-history");
    await page.waitForSelector("#tokens-history-rows li");
    for(const [key,value] of Object.entries({calls:65,input:65*340,output:65*82,total:65*422,archived:1,missing:0,estimated:0})) {
      assert.equal(await page.innerText("#tokens-history-"+key),value.toLocaleString("zh-CN"),key);
    }
    assert.equal(await page.innerText("#tokens-history-cache-coverage"),"0 / 65（0%）");
    assert.equal(await page.innerText("#tokens-history-cache-unreported"),"65");
    assert.equal(await page.innerText("#tokens-history-cache-unknown"),"0");
    assert.equal(await page.innerText("#tokens-history-cache"),"—");
    const [file]=await Promise.all([page.waitForEvent("download"),page.click("#tokens-export")]);
    const raw=fs.readFileSync(await file.path(),"utf8");
    assert.ok(!/独立规划留存边界复测|核对归档与恢复|idempotency_key|planner-v1|fake-model|fake-github/.test(raw));
    const exported=JSON.parse(raw);
    assert.equal(exported.metric,"tokens");
    assert.equal(exported.total.total,27430);
    checkUsage(exported.total,65);
    checkArchive(exported.total,1);
    const firstBin=exported.series.find(b=>b.from===firstDay);
    assert.ok(firstBin);
    for(const bin of exported.series) {
      const row=history.rows.find(r=>r.day===bin.from);
      checkUsage(bin,row?.calls||0);
      checkArchive(bin,Number(bin.from===firstDay));
    }
    assert.deepEqual(exported.total.cache_coverage,{known:65,reported:0,unknown:0});
    assert.ok(Math.abs(exported.total.cost_usd-cost)<1e-9);
    await snap("token-history-volume");
    // After an actual restart, the same authorized API must confirm the
    // summary with a conditional GET before the browser writes the file.
    const [verified,download]=await Promise.all([
      page.waitForResponse(url+"/api/tokens/history"),page.waitForEvent("download"),
      page.click("#tokens-history-rank-csv")
    ]);
    assert.equal(verified.status(),304);
    const validator=verified.headers().etag;
    assert.ok(validator);
    assert.equal(verified.request().headers()["if-none-match"],validator);
    assert.equal(download.suggestedFilename(),"forgepilot-token-repositories-"+exported.from+"-"+exported.to+".csv");
    const csv=fs.readFileSync(await download.path(),"utf8");
    assert.equal(csv.charCodeAt(0),0xfeff);
    assert.doesNotMatch(csv,/独立规划留存边界复测|核对归档与恢复|idempotency_key|planner-v1|fake-model|fake-github/);
    const [head,record,...tail]=csv.slice(1).split("\r\n");
    assert.deepEqual(tail,[""]);
    const values=record.split(","),names=head.split(",");
    assert.equal(names.length,values.length);
    const entry=Object.fromEntries(names.map((key,i)=>[key,values[i]]));
    assert.deepEqual(entry,{
      from_utc:exported.from,to_utc:exported.to,source:"all",metric:"tokens",rank:"1",repo:brief.repo,
      calls:"65",archived_calls:"1",missing_calls:"0",estimated_calls:"0",failed_calls:"0",
      input_tokens:"22100",output_tokens:"5330",total_tokens:"27430",cache_read_tokens:"",cache_write_tokens:"",
      cost_usd:String(exported.total.cost_usd),archived_input_tokens:"340",archived_output_tokens:"82",
      archived_cost_usd:String(single.cost_usd),cache_known_calls:"65",cache_reported_calls:"0",cache_unknown_calls:"0",partial:"false"
    });
    console.log("Repository CSV on the authenticated history API verified after restart");
    // Keep the same authorized daily totals when changing the chart, even
    // if the test receipts span more than one UTC day.
    await page.selectOption("#tokens-history-metric","cost_usd");
    const amounts=exported.series.filter(b=>b.cost_usd>0);
    const peak=amounts.reduce((p,b)=>p.cost_usd>=b.cost_usd?p:b);
    const caption=await page.innerText("#tokens-history-peak");
    assert.ok(caption.includes(peak.from) && caption.includes("$"+peak.cost_usd.toLocaleString("en-US",{
      minimumFractionDigits:2,maximumFractionDigits:6
    })));
    const heights=await page.locator("#tokens-history-chart rect").evaluateAll(nodes=>nodes.map(n=>Number(n.getAttribute("height"))));
    assert.equal(heights.length,amounts.length);
    for(const [i,height] of heights.entries()) assert.ok(Math.abs(height-amounts[i].cost_usd/peak.cost_usd*100)<1e-8);
    assert.deepEqual(await exportJSON(),{...exported,metric:"cost_usd"});

    // Follow the fee peak through a fresh, independently authorized report.
    // If midnight isolated the evicted call, select a period with retained calls.
    const period=peak.calls>peak.archived?peak:exported.series.findLast(b=>b.calls>b.archived);
    assert.ok(period);
    const {from,to}=period,retained=period.calls-period.archived;
    const trace={from,to,kind:"planning",repo:brief.repo};
    const link=period===peak?"#tokens-history-peak-detail":
      '#tokens-history-rows li[data-history-from="'+from+'"] button[data-history-detail]';
    const reportURL=url+"/api/state?view=usage",historyURL=url+"/api/tokens/history";
    const reads=[],viewport=page.viewportSize();
    const observe=req=>{
      if([reportURL,historyURL].includes(req.url()) || req.url().startsWith(url+"/api/goals/plan")) {
        reads.push(req.method()+" "+req.url());
      }
    };
    const follow=async (selector,endpoint)=>{
      const [res]=await Promise.all([page.waitForResponse(endpoint),page.click(selector)]);
      assert.equal(res.status(),200);
      await page.waitForSelector("#tokens-refresh:enabled");
      return res.json();
    };
    const checkHistory=async ()=>{
      for(const [id,value] of Object.entries({kind:trace.kind,repo:trace.repo,metric:"cost_usd",unit:"day",period:"30"})) {
        assert.equal(await page.inputValue("#tokens-history-"+id),value,id);
      }
      assert.equal(await page.innerText("#tokens-history-calls"),"65");
      assert.equal(await page.innerText("#tokens-history-archived"),"1");
      assert.equal(await page.innerText("#tokens-history-peak"),caption);
    };
    page.on("request",observe);
    try {
      await page.selectOption("#tokens-history-kind",trace.kind);
      await page.selectOption("#tokens-history-repo",trace.repo);
      await checkHistory();
      const report=await follow(link,reportURL);
      await page.waitForSelector("#tokens-trace");
      assert.ok(report.planning_at_cap && report.planning_calls.length===64);
      assert.equal(report.view,"usage");
      const reference=JSON.parse(JSON.stringify(usageFixture(details)));
      assert.deepEqual(report.labels,reference.labels);
      assert.deepEqual(report.planning_calls,reference.planning_calls);
      const receipts=report.planning_calls.filter(p=>{
        const date=new Date(p.call.time).toISOString().slice(0,10);
        return p.repo===trace.repo && from<=date && date<=to;
      });
      assert.equal(receipts.length,retained);
      for(const [id,value] of Object.entries({period:"custom",from,to,repo:":"+trace.repo,kind:trace.kind,sort:"cost"})) {
        assert.equal(await page.inputValue("#tokens-"+id),value,id);
      }
      assert.equal(await page.innerText("#tokens-total"),(retained*422).toLocaleString("zh-CN"));
      const detail=await exportJSON();
      assert.deepEqual(detail.trace,trace);
      await checkLedger(detail,period.calls,period.archived);
      assert.equal(detail.sort,"cost");
      assert.match(await page.innerText("#tokens-detail-summary"),/按费用降序/);
      assert.ok(Math.abs(detail.groups.reduce((sum,g)=>sum+g.cost,0)-detail.metrics.cost)<1e-9);
      assert.deepEqual([detail.from,detail.to,detail.kind,detail.filters.repo],[from,to,trace.kind,trace.repo]);
      assert.equal(detail.metrics.calls,retained);
      assert.equal(detail.metrics.total,retained*422);
      assert.ok(Math.abs(detail.metrics.cost-receipts.reduce((sum,p)=>sum+p.call.cost_usd,0))<1e-9);
      console.log("Planning cost ranking reconciled against retained receipts only");
      for(const [width,height,name] of [[1360,880,"token-history-volume-trace"],[320,760,"mobile-token-history-volume-trace"]]) {
        await page.setViewportSize({width,height});
        await page.locator("#tokens-trace").evaluate(async node=>{
          await document.fonts.ready;
          node.scrollIntoView({block:"center",behavior:"instant"});
          await new Promise(resolve=>requestAnimationFrame(resolve));
        });
        for(const id of ["page","content","trace","trace-ledger","trace-back"]) {
          assert.ok(await page.locator("#tokens-"+id).evaluate(node=>{
            const r=node.getBoundingClientRect();
            return r.width>0 && r.left>=-1 && r.right<=innerWidth+1 && node.scrollWidth<=node.clientWidth+1;
          }),name+" overflow "+id);
        }
        assert.ok(await page.locator("#tokens-trace-back").evaluate(node=>{
          const r=node.getBoundingClientRect();
          return r.top>=0 && r.bottom<=innerHeight+1;
        }),name+" back button outside viewport");
        await snap(name);
      }
      const fresh=await follow("#tokens-trace-back",historyURL);
      assert.deepEqual(fresh.rows,history.rows);
      await page.waitForSelector("#tokens-history-rows li");
      await checkHistory();
      assert.ok(await page.isHidden("#tokens-trace"));
      assert.deepEqual(reads,["GET "+reportURL,"GET "+historyURL]);
      // A rollover can put the fee peak on a different day from the
      // archived receipt. Reconcile its own row if any receipts remain.
      if(firstDay!==from) {
        const row='#tokens-history-rows li[data-history-from="'+firstDay+'"]';
        if(firstBin.calls===1) {
          assert.match(await page.innerText(row),/已全部归档/);
          assert.equal(await page.locator(row+" button[data-history-detail]").count(),0);
        } else {
          await follow(row+" button[data-history-detail]",reportURL);
          await checkLedger(await exportJSON(),firstBin.calls,1);
          await follow("#tokens-trace-back",historyURL);
          await checkHistory();
        }
      }
    } finally {
      page.off("request",observe);
      await page.setViewportSize(viewport);
    }
    assert.equal(plans.length-before,65);
    console.log("Live history preserved 65 plans, 27,430 tokens, retained window and billed cost across restart");
  } finally {
    await page.goto("about:blank");
    await stopControl();
  }
};
