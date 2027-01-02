"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");
const usageFixture=require("./usage-fixture.cjs");

// Seven model groups and eight receipts in the top group span both pagers.
// Labels here contain no delimiters. test-token-data.cjs covers CSV quoting.
const day="2027-01-15",repo="market/checkout",other="market/private";
const taskID=i=>"c"+String(i).padStart(15,"0");
const call=(i,extra={})=>({
  time:day+"T10:"+String(i).padStart(2,"0")+":00Z",stage:"code",name:"支付开发",provider:"aurora",
  model:"atlas-2",status:"ok",cost_usd:.125,usage:{prompt_tokens:1000+i,completion_tokens:100},...extra
});
function fixture() {
  const calls=[
    call(0,{status:"failed",estimated:true,cost_usd:1.25,usage:{prompt_tokens:0,completion_tokens:0}}),
    call(1,{usage:{prompt_tokens:1200,completion_tokens:0,cache_read_tokens:0,cache_write_tokens:0}}),
    ...Array.from({length:6},(_,i)=>call(i+2)),
    call(8,{model:"exclude-date",time:"2027-01-14T23:59:59Z"}),
    call(9,{provider:"secondary",model:"exclude-provider"})
  ];
  const task=(i,repo,agent_calls)=>({id:taskID(i),repo,status:"merged",created_at:"2027-01-14T12:00:00Z",
    cost_usd:agent_calls.reduce((n,c)=>n+c.cost_usd,0),agent_calls});
  return usageFixture({view:"report",mode:"live",day,repositories:[repo,other],spent_usd:3.25,
    tasks:[task(0,repo,calls),...Array.from({length:6},(_,i)=>task(i+1,repo,[call(i+10,{
      model:"model-"+(i+1),stage:"review",name:"独立复核",review_rejected:i===0,
      usage:{prompt_tokens:500,completion_tokens:50,cache_read_tokens:300,cache_write_tokens:25}
    })])),task(7,other,[call(16,{model:"exclude-repo"})])],
    planning_calls:[{repo,estimated:false,call:call(17,{stage:"goal",name:"规划",model:"exclude-planning"})}]
  });
}

async function verifyFile(file) {
  assert.equal(file.suggestedFilename(),"forgepilot-token-calls-"+day+"-"+day+".csv");
  const bytes=fs.readFileSync(await file.path());
  assert.deepEqual([...bytes.subarray(0,3)],[0xef,0xbb,0xbf]);
  const text=bytes.subarray(3).toString("utf8");
  assert.doesNotMatch(text,/exclude-|market\/private|secondary|2027-01-14|\uFFFD/);
  const lines=text.split("\r\n");
  assert.equal(lines.pop(),"");
  const columns=lines.shift().split(",");
  assert.ok(columns.every(k=>/^[a-z_]+$/.test(k)));
  assert.equal(new Set(columns).size,columns.length);
  const rows=lines.map(line=>{
    assert.doesNotMatch(line,/[\r\n]/);
    const values=line.split(",");
    assert.equal(values.length,columns.length);
    return Object.fromEntries(columns.map((k,i)=>[k,values[i]]));
  });
  assert.equal(rows.length,14);
  assert.deepEqual(rows.map(r=>r.time).sort(),Array.from({length:16},(_,i)=>call(i).time).filter((_,i)=>i!==8 && i!==9));
  assert.ok(rows.every(r=>r.day_utc===day && r.repo===repo && r.provider==="aurora" && r.source==="task"));
  const counts=r=>[r.input_tokens,r.output_tokens,r.total_tokens,r.cache_read_tokens,r.cache_write_tokens];
  const failed=rows[0];
  assert.deepEqual([failed.task_id,failed.stage,failed.agent,failed.model,failed.status,failed.estimated,failed.cost_usd],
    [taskID(0),"code","支付开发","atlas-2","failed","true","1.25"]);
  assert.deepEqual(counts(failed),["","","","",""]);
  assert.deepEqual(counts(rows.find(r=>r.time===call(1).time)),["1200","0","1200","0","0"]);
  assert.deepEqual(counts(rows.find(r=>r.time===call(2).time)),["1002","100","1102","",""]);
  for(let i=1;i<=6;i++) {
    const review=rows.find(r=>r.task_id===taskID(i));
    assert.equal(review.model,"model-"+i);
    assert.deepEqual(counts(review),["500","50","550","300","25"]);
  }
}

module.exports=async ({page,url,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  const saved=page.viewportSize(),endpoint=url+"/api/state?view=usage";
  const el=id=>page.locator("#tokens-"+id),csv=el("csv"),note=el("csv-note");
  const wire=fixture(),etag='"usage.csv.fixture"';
  const headers={ETag:etag,"X-State-Tag":'"csv-state"',"Cache-Control":"no-store"};
  const unchanged={status:304,headers},initial={status:200,headers,json:wire};
  const downloads=[],unexpected=[];
  const record=file=>downloads.push(file.suggestedFilename());
  let pending;
  const guard=async route=>{
    const req=route.request(),address=new URL(req.url());
    if(req.method()==="GET" && address.origin===url) {
      if(req.url()===endpoint && pending) {
        const {reply,hold}=pending;
        pending=undefined;
        if(hold) await hold;
        return route.fulfill(reply);
      }
      if(!/^\/api\/(?:v1\/)?(?:state|tokens|tasks)\b/.test(address.pathname) ||
          ["/api/state?view=summary","/api/state?view=token_today"].includes(address.pathname+address.search)) return route.fallback();
    }
    unexpected.push(req.method()+" "+address.pathname);
    return route.abort();
  };
  const read=async (action,reply,prior)=>{
    pending={reply};
    const [response]=await Promise.all([page.waitForResponse(endpoint),action==="open"?
      page.evaluate(()=>window.ForgeNavigation.open("tokens")):el(action).click()]);
    assert.equal(response.status(),reply.status);
    assert.equal(response.request().headers()["if-none-match"],prior);
    assert.equal(pending,undefined);
    assert.deepEqual(unexpected,[]);
  };
  const shot=async(name,width,height)=>{
    await page.setViewportSize({width,height});
    await csv.evaluate(async el=>{
      await document.fonts.ready;
      el.scrollIntoView({block:"center",behavior:"instant"});
      await new Promise(requestAnimationFrame);
    });
    for(const sel of ["html","#tokens-page","#tokens-content","#tokens-csv","#tokens-csv-note"]) {
      assert.ok(await page.locator(sel).evaluate(el=>el.clientWidth>0 && el.scrollWidth<=el.clientWidth+1),sel+" overflow");
    }
    await snap(name);
  };
  page.on("download",record);
  await page.route("**/*",guard);
  try {
    await page.setViewportSize({width:1360,height:880});
    await read("open",initial);
    await el("period").selectOption("today");
    await el("repo").selectOption(":"+repo);
    await el("kind").selectOption("task");
    await el("advanced").click();
    await el("provider").selectOption(":aurora");
    await el("sort").selectOption("cost");
    assert.match(await csv.innerText(),/14 条/);
    await el("call-pager").getByText("下页").click();
    assert.equal(await el("calls").locator("li").count(),2);
    await el("group-pager").getByText("下页").click();
    assert.equal(await el("groups").locator("button").count(),1);
    const [file]=await Promise.all([page.waitForEvent("download"),read("csv",unchanged,etag)]);
    await verifyFile(file);
    assert.match(await note.innerText(),/已生成 14 条留存调用/);
    await shot("token-csv",1360,880);
    await shot("mobile-token-csv",320,760);
    await page.setViewportSize(saved);

    // Changing the range of calls must cancel an in-flight authorization.
    let release;
    pending={reply:unchanged,hold:new Promise(resolve=>{release=resolve;})};
    try {
      const [request]=await Promise.all([page.waitForRequest(endpoint),csv.click()]);
      assert.equal(request.headers()["if-none-match"],etag);
      assert.ok(await csv.isDisabled());
      const aborted=page.waitForEvent("requestfailed",r=>r.url()===endpoint);
      await el("kind").selectOption("failed");
      await aborted;
      assert.match(await csv.innerText(),/1 条/);
      assert.ok(await note.isHidden());
    } finally {
      release();
    }

    for(const [reply,message] of [
      [{status:403,json:{error:"Access revoked"}},/已取消导出/],
      [{...initial,headers:{...headers,ETag:'"usage.csv.changed"'}},/可见范围已变化/]
    ]) {
      await read("csv",reply,etag);
      await el("error").filter({hasText:message}).waitFor();
      assert.ok(await el("content").isHidden());
      assert.ok(await csv.isDisabled() && await el("export").isDisabled());
      assert.doesNotMatch(await el("page").textContent(),/market\/|支付开发|aurora|atlas-2|独立复核/);
      await read("refresh",initial);
      await page.waitForSelector("#tokens-csv:enabled");
      assert.equal(await el("kind").inputValue(),"failed");
      assert.match(await csv.innerText(),/1 条/);
      assert.deepEqual(downloads,[file.suggestedFilename()]);
    }
    await read("refresh",{status:200,json:wire},etag);
    await note.filter({hasText:"ETag"}).waitFor();
    assert.ok(await csv.isDisabled() && await el("export").isEnabled());
    assert.deepEqual(downloads,[file.suggestedFilename()]);
    assert.deepEqual(unexpected,[]);
  } finally {
    page.off("download",record);
    await page.unroute("**/*",guard);
    await page.setViewportSize(saved);
    if(await el("close").isVisible()) await el("close").click();
    await page.waitForSelector("#task-workspace");
  }
  console.log("Filtered receipt CSV, validation, cancellation and permission changes verified");
};
