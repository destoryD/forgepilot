"use strict";
const assert=require("node:assert/strict");

// One planning receipt has rolled off the 64-entry detail window. The
// second repo has three dated calls, but no archived charges to allocate.
const day="2027-06-17", plans="market/checkout", tasks="market/shipping";
const one={input:50,output:20,cost_usd:.00009};
const charges=[["2027-05-26",.5],["2027-06-03",.25],[day,.125]];
const usage={
  view:"usage",mode:"live",day,repositories:[plans,tasks],spent_usd:.13085,
  repo_limits:{[plans]:{spent_usd:.00585},[tasks]:{spent_usd:.125}},
  labels:[
    {stage:"code",name:"开发",provider:"harbor",model:"atlas"},
    {stage:"goal",name:"规划",provider:"aurora",model:"outliner"}
  ],
  tasks:[{id:"a".repeat(16),repo:tasks,status:"failed",created_at:"2027-05-26T12:00:00Z",cost_usd:.875,
    agent_calls:charges.map(([date,cost_usd])=>({
      label:0,time:date+"T12:00:00Z",status:date===day?"failed":"ok",input:300,output:50,cost_usd
    }))}],
  planning_at_cap:true,planning_calls:Array.from({length:64},(_,i)=>({
    repo:plans,estimated:false,call:{label:1,status:"ok",time:new Date(Date.parse(day)+(i+1)*60000).toISOString(),...one}
  }))
};
const history={
  view:"token_history",mode:"live",day,from:"2027-01-01",planning:true,partial:false,
  rows:[
    ...charges.map(([date,cost_usd])=>({day:date,repo:tasks,kind:"task",calls:1,archived:0,
      failed:date===day?1:0,missing:0,estimated:0,input:300,output:50,read:0,write:0,cost_usd})),
    {day,repo:plans,kind:"planning",calls:65,archived:1,failed:0,missing:0,estimated:0,
      input:3250,output:1300,read:0,write:0,cost_usd:.00585,archived_usage:one}
  ]
};

module.exports=async ({page,url,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  const original=page.viewportSize(), el=id=>page.locator("#costs-"+id);
  const api=url+"/api/**",details=url+"/api/state?view=usage",archive=url+"/api/tokens/history";
  const tag='"cost-a"',unexpected=[];
  let next,reads=0;
  const guard=route=>{
    const req=route.request();
    if(req.method()==="GET") {
      if(![details,archive,url+"/api/state?view=report"].includes(req.url())) return route.fallback();
      if(req.url()===next?.endpoint) {
        const {reply}=next;
        next=undefined;
        reads++;
        return route.fulfill(reply);
      }
    }
    unexpected.push(req.method()+" "+req.url());
    return route.fulfill({status:409,json:{error:"Unexpected cost reconciliation request"}});
  };
  const read=async (action,json,status=200,stateTag=tag)=>{
    const endpoint=action==="reconcile"?archive:details;
    const usageTag=json===usage?'"usage.cost"':'"usage.cost.large"';
    const headers={"Cache-Control":"no-store","X-State-Tag":stateTag,
      ETag:endpoint===details?usageTag:'"history.cost.'+reads+'"'};
    next={endpoint,reply:status===304?{status,headers}:{status,headers,json}};
    const [res]=await Promise.all([
      page.waitForResponse(r=>r.url()===endpoint),
      action==="open"?page.evaluate(()=>window.ForgeNavigation.open("costs")):el(action).click()
    ]);
    assert.equal(res.status(),status);
    assert.equal(next,undefined);
    assert.deepEqual(unexpected,[]);
    if(status===304) assert.equal(res.request().headers()["if-none-match"],headers.ETag);
  };
  const empty=async()=>{
    assert.ok(await el("breakdown").isHidden());
    assert.equal(await el("reconcile").getAttribute("aria-expanded")==="true",await el("reconcile-note").isVisible());
    assert.doesNotMatch(await el("breakdown").textContent(),/\$\d|\d+ 次调用/);
  };
  const load=async (action,status=200)=>{
    await read(action,usage,status);
    await el("reconcile").waitFor();
    assert.equal(await el("period").inputValue(),"month");
    assert.equal(await el("total").textContent(),"$0.38076");
    assert.ok(await el("reconcile-note").isHidden());
    await empty();
  };
  const check=async (period,retained,archived="$0.00009")=>{
    await el("breakdown").waitFor();
    assert.equal(await el("reconcile").getAttribute("aria-expanded"),"true");
    assert.match(await el("reconcile-note").textContent(),/归档.*留存/);
    for(const [id,value] of Object.entries({period,retained,archived}))
      assert.equal(await el(id+"-sum").textContent(),value,id+" cost");
    assert.equal(await el("total").textContent(),retained);
  };
  const excluded=async (id,value,retained)=>{
    await el(id).selectOption(value);
    await empty();
    assert.ok(await el("reconcile").isHidden());
    assert.equal(await el("reconcile-note").textContent(),"");
    assert.equal(await el("total").textContent(),retained);
  };
  const screenshot=async (name,width,height)=>{
    await page.setViewportSize({width,height});
    await el("breakdown").evaluate(async node=>{
      await document.fonts.ready;
      node.scrollIntoView({block:"center",behavior:"instant"});
      await new Promise(requestAnimationFrame);
    });
    for(const selector of ["html","#costs-page","#costs-breakdown","#costs-reconcile-note"]) {
      assert.ok(await page.locator(selector).evaluate(node=>{
        const {left,right}=node.getBoundingClientRect();
        return node.clientWidth>0 && left>=-1 && right<=innerWidth+1 && node.scrollWidth<=node.clientWidth+1;
      }),selector+" overflow at "+width);
    }
    await snap(name);
  };
  await page.route(api,guard);
  try {
    await load("open");
    await read("reconcile",history);
    await check("$0.38085","$0.38076");
    assert.match(await el("period-count").textContent(),/^67 次调用.*5,250/);
    assert.match(await el("retained-count").textContent(),/^66 次调用.*5,180/);
    assert.match(await el("archived-count").textContent(),/^1 次调用.*70/);
    await screenshot("cost-reconcile",1360,880);
    await screenshot("mobile-cost-reconcile",320,760);
    await page.setViewportSize(original);

    await el("repo").selectOption(plans);
    await check("$0.00585","$0.00576");
    const rank=el("groups").locator("[data-cost-group]");
    assert.equal(await rank.count(),1);
    assert.match(await rank.textContent(),/aurora.*\$0\.00576.*64 次调用/);
    assert.equal(await el("list").locator("[data-cost-call]").count(),8);
    await el("call-pager").getByText("下页").click();
    assert.match(await el("call-pager").textContent(),/2 \/ 8/);
    await check("$0.00585","$0.00576");
    await el("repo").selectOption(tasks);
    await check("$0.375","$0.375","$0.00");
    await el("repo").selectOption("");
    await el("period").selectOption("today");
    await check("$0.13085","$0.13076");
    assert.match(await el("ledger").textContent(),/\$0\.13085.*比留存费用多 \$0\.00009/);
    await el("period").selectOption("week");
    await check("$0.13085","$0.13076");
    await el("period").selectOption("30");
    await check("$0.88085","$0.88076");
    await excluded("period","all","$0.88076");
    await el("reset").click();
    await check("$0.38085","$0.38076");
    await excluded("kind","failed","$0.125");
    await el("reset").click();
    await el("advanced").click();
    await excluded("provider","p:aurora","$0.00576");
    await el("reset").click();
    await el("reconcile").click();
    await empty();
    await el("reconcile").click();
    await check("$0.38085","$0.38076");
    assert.equal(reads,2);
    assert.deepEqual(unexpected,[]);

    // Revalidating the detail report alone must never reauthorize the
    // previous history response. Incomplete rows cannot supply a difference.
    const legacy=structuredClone(history);
    delete legacy.rows.at(-1).archived_usage;
    for(const sample of [{...history,partial:true},legacy]) {
      await load("refresh",304);
      await read("reconcile",sample);
      await el("reconcile-note").filter({hasText:/不推算/}).waitFor();
      await empty();
      assert.equal(await el("total").textContent(),"$0.38076");
      assert.match(await el("groups").textContent(),/aurora/);
    }
    // Missing archive data for checkout does not affect shipping.
    await el("repo").selectOption(tasks);
    await check("$0.375","$0.375","$0.00");
    await el("reset").click();
    await empty();
    for(const [sample,status,stateTag,message] of [
      [history,200,'"cost-b"',/刷新/],
      [{...history,day:"2027-06-18"},200,tag,/刷新/],
      [{error:"access denied"},403,tag,/无权.*刷新/]
    ]) {
      await load("refresh");
      await read("reconcile",sample,status,stateTag);
      await el("error").filter({hasText:message}).waitFor();
      assert.ok(await el("content").isHidden());
      await empty();
      for(const id of ["total","groups","list","repo","provider","model","agent"])
        assert.equal(await el(id).textContent(),"",id+" exposes a prior snapshot");
    }
    await load("refresh");
    await read("reconcile",history);
    await check("$0.38085","$0.38076");

    // All 903 receipts are retained. The two repository totals and the
    // per-call sum represent the same charge despite different low bits.
    const large=require("./usage-sum-fixture.cjs").large(day),largeTag='"cost-903"';
    await read("refresh",large.usage,200,largeTag);
    await page.waitForSelector("#costs-refresh:enabled");
    await el("period").selectOption("today");
    assert.equal(await el("total").innerText(),"$90.300452");
    assert.equal(await el("unmarked").innerText(),"$90.300452");
    assert.match(await el("ledger").innerText(),/\$90\.300452.*与留存费用一致/);
    assert.match(await rank.innerText(),/\$90\.300452[\s\S]*903 次调用/);
    await read("reconcile",{...history,rows:large.rows},200,largeTag);
    await check("$90.300452","$90.300452","$0.00");
    for(const id of ["period-count","retained-count"]) {
      assert.match(await el(id).innerText(),/^903 次调用.*17,684,352 Token/);
    }
    for(const [i,amount] of ["$45.300227","$45.000225"].entries()) {
      await el("repo").selectOption(large.rows[i].repo);
      await check(amount,amount,"$0.00");
      assert.match(await el("ledger").innerText(),/与留存费用一致/);
    }
    assert.deepEqual(unexpected,[]);
  } finally {
    await page.unroute(api,guard);
    await page.setViewportSize(original);
    if(await el("close").isVisible()) await el("close").click();
  }
  await page.locator("#task-workspace").waitFor();
  console.log("Cost reconciliation verified across periods, archives, scoped filters and permission changes");
};
