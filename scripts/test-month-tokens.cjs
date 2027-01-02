"use strict";
const assert=require("node:assert/strict");

// Pin only the board's UTC day. The real paused session determines both
// repository visibility and whether independent planning can be counted.
module.exports=async ({page,url,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  const saved=page.viewportSize();
  const {board,tag,planning}=await page.evaluate(()=>({
    board:state,tag:stateTag,planning:accessRole==="admin" && !scopedAccess
  }));
  assert.ok(tag && board.mode==="live" && board.paused && board.tasks.length);
  const repo=board.tasks[0].repo,day="2027-06-17",from="2027-06-01",previous="2027-05-31";
  const today={view:"token_today",mode:"live",day,planning,partial:false,
    calls:3,missing:1,estimated:1,archived:0,input:11000,output:1500};
  const month={...today,view:"token_month",from,calls:8,missing:2,archived:2,
    input:60000,output:7500,cost_usd:2.1305};
  const row={repo,kind:"task",calls:1,missing:0,estimated:0,failed:0,read:0,write:0,archived:0};
  const archived_usage={input:26000,output:2500,cost_usd:.2555};
  const history={view:"token_history",mode:"live",day,from:previous,planning,partial:false,rows:[
    // Visible in a rolling 30-day window, excluded by month-to-date.
    {...row,day:previous,input:90000,output:10000,cost_usd:90},
    {...row,day:from,kind:planning?"planning":"task",calls:2,archived:2,...archived_usage,archived_usage},
    {...row,day:"2027-06-08",calls:3,missing:1,input:23000,output:3500,cost_usd:1.5},
    {...row,day,calls:3,missing:1,estimated:1,input:11000,output:1500,cost_usd:.375}
  ]};
  const stateURL=url+"/api/state?view=",endpoint=stateURL+"token_month";
  const etag='"token_month.fixture"',unexpected=[],reads=[],daily=[];
  const headers=ETag=>({ETag,"X-State-Tag":tag,"Cache-Control":"no-store"});
  const normal={json:month,headers:headers(etag)},unchanged={status:304,headers:headers(etag)};
  let reply=normal,trends=0;
  const guard=async route=>{
    const req=route.request(),address=req.url(),target=new URL(address);
    if(target.origin===url && req.method()==="GET") {
      if(address===stateURL+"summary")
        return route.fulfill({json:{...board,day},headers:headers('"summary.month"')});
      if(address===stateURL+"token_today") {
        daily.push(req.headers()["if-none-match"]);
        return route.fulfill({json:today,headers:headers('"token_today.month"')});
      }
      if(address===endpoint) {
        reads.push(req.headers()["if-none-match"]);
        const {hold,...response}=reply;
        if(hold) await hold;
        return route.fulfill(response);
      }
      if(address===url+"/api/tokens/history") {
        trends++;
        return route.fulfill({json:history,headers:headers('"history.month"')});
      }
      if(target.pathname!=="/api/state") return route.fallback();
    }
    unexpected.push(req.method()+" "+target.pathname+target.search);
    return route.abort("blockedbyclient");
  };
  const el=id=>page.locator("#today-"+id),period=el("period");
  const field=async (selector,text)=>{
    const node=page.locator(selector);
    await node.filter({hasText:text}).waitFor();
    assert.equal(await node.innerText(),text,selector);
  };
  const monthValues=async prefix=>{
    for(const [id,value] of [["total","67,500"],["input","60,000"],["output","7,500"],["cost","$2.1305"]])
      await field("#"+prefix+"-"+id,value);
  };
  const noCost=async()=>{
    assert.ok(await el("charge").isHidden());
    assert.equal(await el("cost").textContent(),"");
    assert.doesNotMatch(await el("usage").textContent(),/\$2\.1305/);
  };
  const dayValues=async()=>{
    await field("#today-total","12,500");
    assert.equal(await period.inputValue(),"today");
    await noCost();
  };
  const read=async (next,action=()=>page.evaluate(()=>window.ForgeToday.sync(true)))=>{
    reply=next;
    const [res]=await Promise.all([page.waitForResponse(endpoint),action()]);
    assert.equal(res.status(),next.status||200);
    await res.finished();
    assert.deepEqual(unexpected,[]);
    return res.request().headers()["if-none-match"];
  };
  const failed=async()=>{
    await el("retry").waitFor();
    assert.match(await el("note").innerText(),/暂不可用/);
    assert.equal(await period.inputValue(),"month");
    assert.equal(await el("total").innerText(),"—");
    assert.ok(await el("split").isHidden());
    for(const key of ["input","output"]) assert.equal(await el(key).textContent(),"");
    await noCost();
  };
  const retry=async()=>{
    assert.equal(await read(normal,()=>el("retry").click()),undefined);
    await monthValues("today");
    assert.ok(await el("retry").isHidden());
  };
  const shot=async(name,width,height)=>{
    await page.setViewportSize({width,height});
    await el("usage").evaluate(async node=>{
      await document.fonts.ready;
      node.scrollIntoView({block:"center",behavior:"instant"});
      await new Promise(requestAnimationFrame);
    });
    for(const selector of ["html","#today-usage","#today-charge","#today-split","#today-note"]) {
      assert.ok(await page.locator(selector).evaluate(node=>{
        const {left,right}=node.getBoundingClientRect();
        return left>=-1 && right<=innerWidth+1 && node.clientWidth>0 && node.scrollWidth<=node.clientWidth+1;
      }),selector+" overflow at "+width);
    }
    await snap(name);
  };
  await page.route("**/*",guard);
  try {
    await page.reload();
    await page.waitForSelector("#rows .task-link");
    await dayValues();
    assert.ok(daily.length);
    assert.equal(reads.length,0);
    assert.equal(trends,0);
    assert.equal(await read(normal,()=>period.selectOption("month")),undefined);
    await monthValues("today");
    assert.ok((await el("note").innerText()).includes(from+" 至 "+day+" · UTC"));
    assert.match(await el("note").innerText(),/6 \/ 8 次有用量.*2 次未记录.*1 次估算.*含 2 次归档/);
    assert.match(await el("note").innerText(),planning?/含独立规划/:/仅授权任务/);
    assert.equal(trends,0);
    assert.equal(await read(unchanged),etag);
    await monthValues("today");
    reply=normal;
    await shot("month-tokens",1360,880);
    await shot("mobile-month-tokens",320,760);
    await page.setViewportSize(saved);

    await el("open").click();
    await page.waitForSelector("#tokens-history-results");
    assert.equal(new URL(page.url()).hash,"#/tokens");
    assert.equal(await page.inputValue("#tokens-history-period"),"month");
    assert.equal(await page.innerText("#tokens-history-range"),from+" 至 "+day+" · UTC");
    await monthValues("tokens-history");
    assert.equal(await page.innerText("#tokens-history-archived"),"2");
    assert.equal(await page.innerText("#tokens-history-calls"),"8");
    assert.ok(await el("usage").isHidden());
    await noCost();
    const before=reads.length;
    await page.click("#tokens-close");
    await dayValues();
    assert.equal(new URL(page.url()).hash,"#/tasks");
    assert.equal(reads.length,before);
    assert.equal(daily.at(-1),undefined);

    // Leaving a pending monthly request must not overwrite today's data.
    let release;
    reply={...normal,hold:new Promise(resolve=>{release=resolve;})};
    try {
      const [req]=await Promise.all([page.waitForRequest(endpoint),period.selectOption("month")]);
      assert.equal(req.headers()["if-none-match"],undefined);
      const aborted=page.waitForEvent("requestfailed",r=>r===req);
      await period.selectOption("today");
      await aborted;
      await dayValues();
    } finally {
      release();
    }
    assert.equal(await read(normal,()=>period.selectOption("month")),undefined);
    await monthValues("today");

    // Even a 304 must belong to the board's current authorization scope.
    assert.equal(await read({...unchanged,headers:{...headers(etag),"X-State-Tag":"other-board"}}),etag);
    await failed();
    await retry();
    for(const invalid of [{planning:!planning},{view:"token_today"},{day:previous},
      {from:"2027-06-02"},{cost_usd:undefined},{cost_usd:null},{cost_usd:-1}]) {
      await read({json:{...month,...invalid},headers:headers('"token_month.invalid"')});
      await failed();
    }
    await retry();
    for(const status of [503,403]) {
      await read({status,json:{error:"Monthly usage unavailable"}});
      await failed();
      await retry();
    }
    // A missing token count does not erase an independently booked charge.
    await read({json:{...month,calls:1,missing:1,archived:0,input:0,output:0,cost_usd:.125},
      headers:headers('"token_month.missing"')});
    await field("#today-cost","$0.125");
    assert.equal(await el("total").innerText(),"—");
    assert.ok(await el("split").isHidden());
    assert.match(await el("note").innerText(),/0 \/ 1 次有用量/);
    const empty={...month,calls:0,missing:0,estimated:0,archived:0,input:0,output:0,cost_usd:0};
    await read({json:{...empty,partial:true},headers:headers('"token_month.partial"')});
    await field("#today-cost","—");
    assert.match(await el("note").innerText(),/记录不完整/);
    await read({json:empty,headers:headers('"token_month.empty"')});
    await field("#today-cost","$0.00");
    assert.equal(await el("total").innerText(),"0");
    assert.equal(trends,1);
    assert.deepEqual(unexpected,[]);
  } finally {
    await page.unroute("**/*",guard);
    await page.setViewportSize(saved);
    await page.reload();
    await page.waitForSelector("#rows .task-link");
  }
  console.log("Month-to-date tokens, archived costs, history navigation, stale replies and recovery verified");
};
