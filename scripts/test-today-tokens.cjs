"use strict";
const assert=require("node:assert/strict");

// Use the paused controller's own identity, UTC day and board revision.
// The dashboard must not read the full report or the call details.
module.exports=async ({page,url,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  const saved=page.viewportSize();
  const {day,task,tag,boardETag,planning}=await page.evaluate(()=>({
    day:state.day,task:state.mode==="live" && state.paused && state.tasks[0],tag:stateTag,
    boardETag:summaryTag,planning:accessRole==="admin" && !scopedAccess
  }));
  assert.ok(tag && boardETag && day && task);
  const {id,repo}=task;
  const previous=new Date(Date.parse(day)-86400000).toISOString().slice(0,10);
  const today={view:"token_today",mode:"live",day,planning,partial:false,
    calls:3,missing:1,estimated:1,archived:1,input:11000,output:1500};
  const empty={...today,calls:0,missing:0,estimated:0,archived:0,input:0,output:0};
  const row={repo,day,kind:"task",calls:1,missing:0,estimated:0,failed:0,input:100,output:20,
    read:0,write:0,cost_usd:.125,archived:0};
  const archived_usage={input:1000,output:500,cost_usd:.125};
  const tasks={...row,calls:2,missing:1,estimated:1,failed:1,input:10000,output:1000,cost_usd:.25};
  const rows=[{...row,day:previous},tasks];
  if(planning) rows.push({...row,kind:"planning",...archived_usage,archived:1,archived_usage});
  else Object.assign(tasks,{calls:3,input:11000,output:1500,cost_usd:.375,archived:1,archived_usage});
  const history={view:"token_history",mode:"live",day,from:previous,planning,partial:false,rows};
  const endpoint=url+"/api/state?view=token_today", historyURL=url+"/api/tokens/history";
  const etag='"token_today.fixture"', unexpected=[], reads=[];
  assert.notEqual(etag,boardETag);
  let reply={json:today},trends=0;
  const guard=route=>{
    const req=route.request(),address=req.url(),location=new URL(address);
    if(location.origin===url && req.method()==="GET") {
      if(address===endpoint) {
        reads.push(req.headers()["if-none-match"]);
        const key=reply.json===today || reply.status===304?etag:'"token_today.'+reads.length+'"';
        return route.fulfill({headers:{ETag:key,"X-State-Tag":tag},...reply});
      }
      if(address===historyURL) {
        trends++;
        return route.fulfill({json:history,headers:{ETag:'"history.fixture"',"X-State-Tag":tag}});
      }
      if(location.pathname!=="/api/state" || location.search==="?view=summary") return route.fallback();
    }
    unexpected.push(req.method()+" "+location.pathname);
    return route.abort();
  };
  const box=page.locator("#today-usage"),note=page.locator("#today-note");
  const values=async prefix=>{
    for(const [key,value] of [["total","12,500"],["input","11,000"],["output","1,500"]]) {
      const field=page.locator("#"+prefix+"-"+key);
      await field.filter({hasText:value}).waitFor();
      assert.equal(await field.innerText(),value,key);
    }
  };
  const unavailable=async expected=>{
    await note.filter({hasText:expected}).waitFor();
    assert.equal(await page.innerText("#today-total"),"—");
    assert.ok(await page.isHidden("#today-split"));
    for(const key of ["input","output"]) assert.equal(await page.textContent("#today-"+key),"");
  };
  const shot=async (name,width,height)=>{
    await page.setViewportSize({width,height});
    await box.evaluate(async el=>{
      await document.fonts.ready;
      el.scrollIntoView({block:"center",behavior:"instant"});
      await new Promise(requestAnimationFrame);
    });
    for(const selector of ["html","#today-usage","#today-split","#today-note"]) {
      assert.ok(await page.locator(selector).evaluate(el=>el.clientWidth>0 && el.scrollWidth<=el.clientWidth+1),
        selector+" overflow at "+width);
    }
    await snap(name);
  };
  const refresh=async (next,status=200)=>{
    reply=next;
    const [res]=await Promise.all([page.waitForResponse(endpoint),page.evaluate(()=>window.ForgeToday.sync(true))]);
    assert.equal(res.status(),status);
    await res.finished();
  };
  await page.route("**/*",guard);
  try {
    await page.reload();
    await page.waitForSelector("#rows .task-link");
    assert.equal(new URL(page.url()).hash,"#/tasks");
    await values("today");
    assert.deepEqual(reads,[undefined]);
    assert.equal(trends,0);
    assert.equal(await page.evaluate(()=>stateTag),tag);
    assert.match(await note.innerText(),/2 \/ 3 次有用量.*1 次未记录.*1 次估算.*含 1 次归档/);
    assert.match(await note.innerText(),planning?/含独立规划/:/仅授权任务/);
    await shot("today-tokens",1360,880);
    await shot("mobile-today-tokens",320,760);
    await page.setViewportSize(saved);
    await refresh({status:304},304);
    assert.equal(reads.at(-1),etag);
    await values("today");
    await page.fill("#query",id);
    await page.waitForSelector('#rows tr[data-id="'+id+'"]');
    await values("today");
    await page.click("#today-open");
    await page.waitForSelector("#tokens-history-results");
    assert.equal(new URL(page.url()).hash,"#/tokens");
    assert.equal(await page.getAttribute("#tokens-tab-history","aria-pressed"),"true");
    assert.equal(await page.inputValue("#tokens-history-period"),"1");
    assert.equal(await page.innerText("#tokens-history-range"),day+" 至 "+day+" · UTC");
    await values("tokens-history");
    assert.equal(await page.innerText("#tokens-history-archived"),"1");
    assert.equal(await page.innerText("#tokens-history-missing"),"1");
    assert.ok(await box.isHidden());
    assert.equal(await page.textContent("#today-total"),"—");
    await page.selectOption("#tokens-history-kind","task");
    assert.equal(await page.innerText("#tokens-history-total"),planning?"11,000":"12,500");
    await page.selectOption("#tokens-history-period","30");
    assert.equal(await page.innerText("#tokens-history-total"),planning?"11,120":"12,620");
    assert.equal(trends,1);

    reply={json:{...empty,calls:1,missing:1}};
    await page.click("#tokens-close");
    await unavailable(/0 \/ 1 次有用量.*1 次未记录/);
    assert.equal(new URL(page.url()).hash,"#/tasks");
    assert.equal(await page.inputValue("#query"),id);
    assert.equal(reads.at(-1),undefined,"return must discard the earlier validator");
    await refresh({json:{...empty,partial:true}});
    await unavailable(/记录不完整.*暂无可核对/);
    await refresh({json:empty});
    await note.filter({hasText:"今日暂无调用"}).waitFor();
    assert.equal(await page.innerText("#today-total"),"0");

    await refresh({json:today,headers:{ETag:etag,"X-State-Tag":"different-revision"}});
    await unavailable(/暂不可用/);
    await page.waitForSelector("#today-retry");
    await refresh({json:{...today,planning:!planning}});
    await unavailable(/暂不可用/);
    for(const invalid of [
      {day:previous},{missing:4},{archived:4},{estimated:4},{output:-1},
      {input:Number.MAX_SAFE_INTEGER},{input:0,output:0},{view:"usage"}
    ]) {
      await refresh({json:{...today,...invalid}});
      await unavailable(/暂不可用/);
    }
    reply={status:503,json:{error:"temporary failure"}};
    const [failed]=await Promise.all([page.waitForResponse(endpoint),page.click("#today-retry")]);
    assert.equal(failed.status(),503);
    await unavailable(/暂不可用/);
    reply={json:today};
    await page.click("#today-retry");
    await values("today");
    assert.equal(reads.at(-1),undefined);
    assert.ok(await page.isHidden("#today-retry"));
    assert.deepEqual(unexpected,[]);
  } finally {
    await page.unroute("**/*",guard);
    await page.setViewportSize(saved);
    await page.reload();
    await page.waitForSelector("#rows .task-link");
  }
  console.log("Today's scoped token totals, history filters, cache validation and retry verified");
};
