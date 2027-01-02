"use strict";
const assert=require("node:assert/strict");

// Run on the paused local controller. Only the board and detail GETs
// provide fixtures; the summary must not request any broader reports.
module.exports=async ({page,url,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  const {summary,tag}=await page.evaluate(()=>({summary:state,tag:stateTag}));
  assert.ok(summary.paused && summary.mode==="live" && summary.tasks.length);
  const saved=page.viewportSize(),theme=await page.getAttribute("html","data-theme");
  const day="2026-06-17",time=day+"T10:00:00Z",repo=summary.tasks[0].repo;
  const call=(name,stage,input,output,cost_usd,split={},extra={})=>({
    name,stage,provider:"primary",model:stage+"-v2",status:"ok",attempt:2,duration_ms:1350,time,cost_usd,
    usage:{prompt_tokens:input,completion_tokens:output,...split},...extra
  });
  const lost=call("编码","code",0,0,.125,{},{attempt:1,status:"failed",estimated:true,duration_ms:0});
  const plan=call("任务规划","plan",3500,500,.125,{cache_read_tokens:2000,cache_write_tokens:300});
  const writer=call("编码","code",5000,1500,.25);
  const review=call("独立审查","review",1500,500,.125,{cache_read_tokens:0},{review_rejected:true});
  const tasks=[],details=new Map();
  function fixture(title,cost_usd,agent_calls) {
    const id="ac0000000000000"+tasks.length;
    const row={id,repo,title,status:"failed",source:"manual",attempt:2,max_attempts:2,cost_usd,
      created_at:time,updated_at:time};
    tasks.push(row);
    details.set("/api/tasks/"+id,{...row,base:"main",branch:"forgepilot/"+id,agent_calls});
    return id;
  }
  const mixed=fixture("核对订单退款与税额舍入规则",.75,[lost,plan,writer,review]);
  const zero=fixture("核对缓存明细",.125,[review]);
  const unknown=fixture("核对旧版调用",.25,[writer]);
  const missing=fixture("恢复中断调用",.125,[lost]);
  const old=fixture("核对历史累计费用",.25);
  const simulated=fixture("演示检查",0,[{...writer,status:"simulated",cost_usd:0}]);
  const api=url+"/api/**",unexpected=[];
  const inject=route=>{
    const req=route.request(),path=req.url().slice(url.length);
    if(req.method()!=="GET" || /^\/api\/(attempts|tokens\/history|state\?view=(usage|report))/.test(path)) {
      unexpected.push(path);
      return route.abort();
    }
    const send=(json,key)=>route.fulfill({json,headers:{"X-State-Tag":tag,ETag:'"task-usage-'+key+'"'}});
    if(path==="/api/state?view=summary") return send({...summary,day,tasks,actions:{},task_estimates:{}},"board");
    const task=details.get(path);
    return task?send(task,task.id):route.fallback();
  };
  const box=page.locator("#task-usage");
  const open=async id=>{
    await page.click('#rows tr[data-id="'+id+'"] .task-link');
    await page.waitForSelector("#detail:modal #detail-body .meta");
    assert.equal(await page.innerText("#detail-body .ref"),id);
  };
  const close=async()=>{
    await page.click("#detail [data-close]");
    await page.waitForSelector("#detail-body .meta",{state:"detached"});
  };
  const values=async expected=>assert.deepEqual(await box.locator("dd").allInnerTexts(),expected);
  const check=async()=>{
    await values(["12,500","10,000","2,500","2,000 / 300"]);
    const text=await box.innerText();
    assert.match(text,/用量已记录 3 \/ 4 次 · 缓存拆分 2 \/ 3 次 · 缓存已计入输入/);
    assert.match(text,/留存费用 \$0\.625 · 1 次用量未记录 · 1 次含估算/);
    assert.match(text,/累计费用 \$0\.75，比留存费用多 \$0\.125/);
    assert.match(await page.innerText("#detail-body .meta"),/\$0\.75 · 含估算/);
    assert.equal(await page.locator("#detail-body .agent-log li").count(),4);
  };
  const shot=async(name,width,height,theme)=>{
    await page.setViewportSize({width,height});
    await box.evaluate(async (el,theme)=>{
      document.documentElement.dataset.theme=theme;
      el.scrollIntoView({block:"center",behavior:"instant"});
      await new Promise(requestAnimationFrame);
      await Promise.allSettled(document.getAnimations().filter(a=>a instanceof CSSTransition).map(a=>a.finished));
    },theme);
    await check();
    assert.ok(await page.locator("html,#detail-body,#task-usage,#task-usage dd").evaluateAll(
      nodes=>nodes.every(el=>el.scrollWidth<=el.clientWidth+1)),"task usage overflow");
    await snap(name);
  };
  await page.route(api,inject);
  try {
    await page.reload();
    await open(mixed);
    await check();
    await page.click("#detail-page-open");
    await page.waitForSelector("#task-detail-page[open] #task-usage");
    await shot("task-usage",1360,880,"light");
    await shot("mobile-task-usage",320,740,"dark");
    await page.click("#task-page-back");
    await page.waitForSelector("#task-workspace");
    for(const [id,expected] of [[zero,["2,000","1,500","500","0 / 0"]],
      [unknown,["6,500","5,000","1,500","—"]],[missing,["—","—","—","—"]]]) {
      await open(id);
      await values(expected);
      if(id===missing) assert.match(await box.innerText(),/留存费用 \$0\.125 · 1 次用量未记录/);
      await close();
    }
    await open(old);
    assert.match(await box.innerText(),/累计费用 \$0\.25。无留存调用。无法还原 Token 用量/);
    await values([]);
    await close();
    await open(simulated);
    assert.equal(await box.count(),0);
    assert.match(await page.innerText("#detail-body .agent-log"),/离线演示/);
    await close();
    assert.deepEqual(unexpected,[]);
  } finally {
    await page.unroute(api,inject);
    await page.setViewportSize(saved);
    await page.evaluate(()=>history.replaceState(history.state,"","#/tasks"));
    await page.reload();
    await page.waitForSelector("#rows .task-link");
    await page.evaluate(t=>{
      if(t===null) delete document.documentElement.dataset.theme;
      else document.documentElement.dataset.theme=t;
    },theme);
  }
  console.log("Task usage, retained charges, missing calls and cache coverage verified in both detail layouts");
};
