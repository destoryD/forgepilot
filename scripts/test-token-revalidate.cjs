"use strict";
const usageFixture=require("./usage-fixture.cjs");
const assert=require("node:assert/strict");

// Keep the browser's real fetch, session checks and page lifecycle. Only the
// two report responses come from fixtures, including actual empty HTTP 304s.
module.exports=async function(page) {
  const {origin}=new URL(page.url());
  assert.match(origin,/^http:\/\/127\.0\.0\.1:\d+$/);
  const detail=origin+"/api/state?view=usage", history=origin+"/api/tokens/history";
  const api=origin+"/api/**", isReport=url=>url===detail || url===history;
  const el=id=>page.locator("#tokens-"+id);
  const open=id=>page.evaluate(id=>window.ForgeNavigation.open(id),id);
  const day="2027-01-01", time=day+"T12:00:00Z";
  const shop="market/checkout", removed="market/retired";
  const task=(repo,model,input)=>({
    id:(repo===shop?"a":"b").repeat(16),repo,source:"manual",status:"merged",
    created_at:time,updated_at:time,cost_usd:.1,agent_calls:[{
      time,stage:"code",provider:"fixture",name:"开发",model,status:"ok",cost_usd:.1,
      usage:{prompt_tokens:input,completion_tokens:5}
    }]
  });
  const report=(input,wide=false)=>{
    const tasks=[task(shop,"shop-model",input)];
    if(wide) tasks.push(task(removed,"retired-model",20));
    return {view:"report",mode:"live",day,spent_usd:tasks.length*.1,
      repositories:tasks.map(t=>t.repo),tasks};
  };
  const row=(repo,input)=>({day,repo,kind:"task",calls:1,archived:0,estimated:0,
    failed:0,missing:0,input,output:5,read:0,write:0,cost_usd:.1});
  const trend={view:"token_history",mode:"live",day,from:"2026-01-01",partial:false,
    planning:false,rows:[row(shop,100),row("market/ledger",200)]};

  let next;
  const unexpected=[];
  const guard=async route=>{
    const req=route.request();
    if(req.method()==="GET") {
      if(!isReport(req.url())) return route.fallback();
      if(req.url()===next?.url) {
        const {hold,reply}=next;
        next=undefined;
        if(hold) await hold;
        return route.fulfill(reply);
      }
    }
    unexpected.push(req.method()+" "+new URL(req.url()).pathname);
    return route.fulfill({status:409,json:{error:"意外请求"}});
  };
  const cleared=async()=>{
    assert.ok(await el("content").isHidden());
    assert.ok(await el("history").isHidden());
    assert.ok(await el("export").isDisabled());
    assert.doesNotMatch(await el("page").textContent(),/market\/|retired-model|shop-model/);
  };
  const read=async(url,{action="refresh",status=200,json,etag,prior,pending=false})=>{
    const headers={"Cache-Control":"no-store","X-State-Tag":'"same-state"'};
    if(etag) headers.ETag=etag;
    let release;
    const hold=pending && new Promise(resolve=>{release=resolve;});
    next={url,hold,reply:status===304?{status,headers}:{status,headers,json:usageFixture(json)}};
    const trigger=async()=>{
      try {
        if(action==="open") await open("tokens");
        else await el(action).click();
        if(pending) {
          await el("loading").waitFor();
          await cleared();
        }
      } finally {
        release?.();
      }
    };
    const [response]=await Promise.all([page.waitForResponse(r=>isReport(r.url())),trigger()]);
    assert.equal(response.url(),url);
    assert.equal(response.request().headers()["if-none-match"],prior,action+" "+url);
    assert.equal(response.status(),status);
    assert.equal(next,undefined);
    await page.locator("#tokens-refresh:enabled").waitFor();
    assert.deepEqual(unexpected,[]);
  };
  const total=async(value,id="total")=>{
    await el(id).waitFor();
    assert.equal(await el(id).innerText(),String(value));
    assert.ok(await el("export").isEnabled());
  };

  const first='"report.first"', narrow='"report.narrow"', retry='"report.retry"';
  const updated='"report.updated"', annual='"tokens.annual"';
  await page.route(api,guard);
  try {
    await read(detail,{action:"open",etag:first,json:report(10,true)});
    await total(40);
    await el("repo").selectOption({label:removed});
    const selection=await el("repo").inputValue();
    await total(25);
    await read(detail,{prior:first,status:304,etag:first,pending:true});
    assert.equal(await el("repo").inputValue(),selection);
    await total(25);

    await read(detail,{prior:first,etag:narrow,json:report(15)});
    await el("error").waitFor();
    assert.equal(await el("repo").inputValue(),"!");
    assert.doesNotMatch(await el("page").textContent(),/retired/);
    assert.ok(await el("export").isDisabled());
    await el("reset").click();
    await total(20);
    await read(detail,{prior:narrow,status:403,json:{error:"无权读取"},pending:true});
    await el("error").waitFor();
    await cleared();

    // A denied request drops the validator. A subsequent legacy response
    // without an ETag also replaces any previously validated snapshot.
    await read(detail,{etag:retry,json:report(25)});
    await total(30);
    await read(detail,{prior:retry,json:report(35)});
    await total(40);
    await read(detail,{etag:updated,json:report(45)});
    await total(50);

    await read(history,{action:"tab-history",etag:annual,json:trend});
    await total(310,"history-total");
    await el("history-repo").selectOption(shop);
    await total(105,"history-total");
    await read(history,{prior:annual,status:304,etag:annual,pending:true});
    assert.equal(await el("history-repo").inputValue(),shop);
    await total(105,"history-total");
    await read(detail,{action:"tab-detail",etag:updated,json:report(45)});
    await total(50);
    await read(history,{action:"tab-history",etag:annual,json:trend});
    await total(105,"history-total");
    // Never send the trend validator to the details endpoint. While a
    // conditional read is pending, the trace label must clear as well.
    await read(detail,{action:"history-peak-detail",etag:updated,json:report(100),pending:true});
    await total(105);
    assert.match(await el("trace-title").innerText(),/market\/checkout/);
    await read(detail,{status:304,prior:updated,etag:updated,pending:true});
    await total(105);
    assert.equal(await el("repo").inputValue(),":"+shop);
    await read(detail,{status:403,prior:updated,json:{error:"无权读取"},pending:true});
    await cleared();
    await read(history,{action:"trace-back",etag:annual,json:trend,pending:true});
    await total(105,"history-total");
    assert.equal(await el("history-repo").inputValue(),shop);
    // A stale label index must never resolve against the last dictionary.
    const broken=usageFixture(report(100));
    broken.tasks[0].agent_calls[0].label=broken.labels.length;
    await read(detail,{action:"history-peak-detail",etag:first,json:broken,pending:true});
    assert.match(await el("error").innerText(),/数据不完整/);
    await cleared();
    await read(detail,{etag:updated,json:report(100),pending:true});
    await total(105);
  } finally {
    try {
      await open("tasks");
      await page.locator("#task-workspace").waitFor();
    } finally {
      await page.unroute(api,guard);
    }
  }
  assert.deepEqual(unexpected,[]);
  assert.equal(new URL(page.url()).hash,"#/tasks");
};
