"use strict";
const assert = require("node:assert/strict");
const usageFixture = require("./usage-fixture.cjs");

// The controller's UTC day, not the browser clock, anchors every period.
// Calls outside June distinguish month-to-date, rolling 30 days and all time.
function liveReport() {
  const checkout="market/checkout", catalog="market/catalog", day="2026-06-17";
  const call=(time,provider,cost_usd,extra={})=>({
    time:time+"T12:00:00Z", attempt:1, stage:"code", name:"开发", status:"ok",
    provider, model:"atlas", cost_usd, duration_ms:1230,
    usage:{prompt_tokens:2000,completion_tokens:300}, ...extra
  });
  const task=(id,repo,agent_calls,extra={})=>({
    id,repo,source:"manual",status:"failed",archived:false,attempt:1,pr_number:0,
    created_at:agent_calls[0].time,updated_at:agent_calls.at(-1).time,agent_calls,
    cost_usd:agent_calls.reduce((sum,c)=>sum+c.cost_usd,0), ...extra
  });
  const review={stage:"review",name:"审查"};
  const unknown={duration_ms:0,usage:{prompt_tokens:0,completion_tokens:0}};
  return {
    view:"report",mode:"live",day,repositories:[checkout,catalog],spent_usd:7.25,
    repo_limits:{[checkout]:{spent_usd:4.25},[catalog]:{spent_usd:3}},
    tasks:[
      task("a".repeat(16),checkout,[
        call("2026-05-03","harbor",5.5),
        call("2026-05-26","harbor",4.5),
        call("2026-06-04","aurora",1.5,review),
        call("2026-06-16","aurora",1),
        // These cache amounts are already included in cost_usd.
        call(day,"aurora",3,{usage:{prompt_tokens:3000,completion_tokens:550,
          cache_read_tokens:450,cache_write_tokens:90},cache_read_usd:.15,cache_write_usd:.1}),
        call(day,"harbor",.75,{status:"failed",fallback:true})
      ]),
      task("b".repeat(16),catalog,[
        call("2026-06-16","harbor",.25,{...unknown,estimated:true,status:"failed"}),
        call(day,"harbor",2.25,review),
        call(day,"harbor",.25,{...review,fallback:true})
      ],{archived:true}),
      task("c".repeat(16),catalog,[
        call(day,"内容已隐藏",.5,{stage:"",name:"内容已隐藏",model:"内容已隐藏"})
      ])
    ],
    planning_calls:[{repo:checkout,estimate_usd:.5,estimated:true,
      call:call(day,"aurora",.5,{...unknown,attempt:0,stage:"goal",name:"规划",status:"interrupted"})}]
  };
}

module.exports = async ({page,url,snap}) => {
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  const desktop=page.viewportSize(), usage=url+"/api/state?view=usage", full=url+"/api/state?view=report";
  const nav=id=>page.locator('#nav-panel [data-nav="'+id+'"]');
  const el=id=>page.locator("#costs-"+id);
  const groups=page.locator("#costs-groups [data-cost-group]");
  const calls=page.locator("#costs-list [data-cost-call]");
  const initial=await page.getAttribute("html","data-theme");
  const theme=async value=>{
    if (await page.getAttribute("html","data-theme")!==value) await page.click("#nav-theme");
    assert.equal(await page.getAttribute("html","data-theme"),value);
  };
  const amount=async (key,value)=>{
    const expected="$"+value.toFixed(2);
    await page.waitForFunction(({key,expected})=>
      document.getElementById("costs-"+key)?.textContent.trim()===expected,{key,expected});
    assert.ok(await el(key).isVisible());
  };
  const total=value=>amount("total",value);
  const select=async (id,value,expected)=>{
    await el(id).selectOption(value);
    assert.equal(await el(id).inputValue(),value);
    await total(expected);
  };
  const screenshot=async name=>{
    await page.evaluate(async()=>{
      window.scrollTo(0,0);
      await new Promise(resolve=>requestAnimationFrame(resolve));
      await Promise.allSettled(document.getAnimations().filter(a=>a instanceof CSSTransition).map(a=>a.finished));
    });
    for (const selector of ["html","body","#costs-page","#costs-groups","#costs-detail","#costs-list"]) {
      const box=await page.locator(selector).evaluate(node=>{
        const {left,right}=node.getBoundingClientRect();
        return {left,right,viewport:innerWidth,width:node.clientWidth,content:node.scrollWidth};
      });
      assert.ok(box.width>0 && box.left>=-1 && box.right<=box.viewport+1 && box.content<=box.width+1,
        selector+" overflows "+JSON.stringify(box));
    }
    if (name) await snap(name);
  };

  const blocked=[];
  let reads=0, next=null, endpoint=usage;
  const api=url+"/api/**";
  const guard=route=>{
    const req=route.request();
    if (req.method()==="GET" && ![usage,full].includes(req.url())) return route.fallback(); // dashboard polling
    if (req.method()==="GET" && req.url()===endpoint) {
      if (++reads===1) return route.fallback(); // the real signed-in demo
      if (next) {
        const reply=next;
        next=null;
        return route.fulfill(reply);
      }
    }
    blocked.push(req.method()+" "+new URL(req.url()).pathname);
    return route.fulfill({status:409,json:{error:"Unexpected request in cost test"}});
  };
  const read=async (action,status=200)=>{
    const [res]=await Promise.all([page.waitForResponse(r=>r.url()===endpoint),action()]);
    assert.equal(res.request().method(),"GET");
    assert.equal(res.status(),status);
    assert.deepEqual(blocked,[]);
    return res.json();
  };
  const refresh=async (json,status=200)=>{
    next={json:status===200?usageFixture(json):json,status};
    await read(()=>el("refresh").click(),status);
    assert.equal(next,null);
    await page.locator("#costs-refresh:enabled").waitFor();
  };
  await page.route(api,guard);
  try {
    const demo=await read(()=>nav("costs").click());
    assert.equal(demo.view,"usage");
    assert.equal(demo.mode,"demo");
    await page.locator("#costs-page[open]").waitFor();
    await page.locator("#costs-refresh:enabled").waitFor();
    assert.equal(new URL(page.url()).hash,"#/costs");
    assert.equal(await nav("costs").getAttribute("aria-current"),"page");
    assert.equal(await page.locator("dialog[open]").count(),0);
    assert.ok(!await page.isVisible("#task-workspace"));
    assert.ok(!await el("error").isVisible());

    const report=liveReport();
    await refresh(report);
    await total(10);
    assert.equal(await el("period").inputValue(),"month");
    assert.equal(await el("group").inputValue(),"provider");
    assert.equal(await el("kind").inputValue(),"all");
    const allRepos=await el("repo").inputValue();
    await amount("estimated",.75);
    await amount("fallback",1);
    assert.ok(!await el("ledger").isVisible());
    assert.equal(await groups.count(),3);
    assert.match(await groups.first().innerText(),/aurora/);
    await el("detail").waitFor();
    assert.equal(await calls.count(),4);
    await theme("light");
    await screenshot("costs");
    await theme("dark");
    await screenshot("dark-costs");
    await theme("light");
    await page.setViewportSize({width:375,height:812});
    await screenshot("mobile-costs");
    await page.setViewportSize({width:320,height:680});
    await screenshot();
    await el("advanced").click();
    await el("extra").waitFor();
    await screenshot();
    await select("provider","p:aurora",6);
    await select("model",JSON.stringify(["aurora","atlas"]),6);
    // Both providers offer atlas. A provider change must invalidate the old
    // selection and clear its charges until a new model is explicitly chosen.
    const modelChoices=()=>el("model").locator("option").evaluateAll(options=>
      options.filter(o=>o.value && !o.disabled).map(o=>o.value));
    const aurora=JSON.stringify(["aurora","atlas"]),harbor=JSON.stringify(["harbor","atlas"]);
    assert.deepEqual(await modelChoices(),[aurora]);
    await el("provider").selectOption("p:harbor");
    assert.deepEqual(await modelChoices(),[harbor]);
    assert.equal(await el("model").inputValue(),"!");
    assert.equal(await el("model").locator('option[value="!"]:disabled').count(),1);
    assert.match(await el("warning").innerText(),/模型.*服务商.*重新选择/);
    for(const id of ["total","unmarked","estimated","fallback","failed"]) {
      assert.equal(await el(id).innerText(),"—",id);
    }
    assert.equal(await groups.count(),0);
    assert.equal(await calls.count(),0);
    assert.ok(await el("detail").isHidden());
    assert.equal(await el("summary").textContent(),"");
    await select("model",harbor,3.5);
    assert.ok(await el("warning").isHidden());
    assert.equal(await el("name").innerText(),"harbor");
    assert.equal(await calls.count(),4);
    await el("reset").click();
    await total(10);
    assert.equal(await el("provider").inputValue(),"");
    assert.equal(await el("model").inputValue(),"");
    assert.equal((await modelChoices()).length,3);
    assert.equal(await el("model").locator('option[value="!"]').count(),0);
    await el("advanced").click();
    await select("provider","p:aurora",6);
    await select("model",aurora,6);
    await select("agent",JSON.stringify(["goal","规划"]),.5);
    await el("advanced").click();
    await el("extra").waitFor({state:"hidden"});
    await total(.5);
    await el("reset").click();
    await total(10);
    await page.setViewportSize(desktop);

    await groups.last().click();
    assert.equal(await calls.count(),1);
    await groups.first().click();
    assert.equal(await calls.count(),4);
    await select("group","model",10);
    // Two providers with an identically named model must stay distinct.
    assert.equal(await groups.count(),3);
    for (const provider of ["aurora","harbor"]) {
      const group=groups.filter({hasText:provider});
      assert.equal(await group.count(),1);
      assert.match(await group.innerText(),/atlas/);
    }
    await select("group","agent",10);
    assert.equal(await groups.count(),4);
    await select("group","repo",10);
    assert.equal(await groups.count(),2);
    await groups.filter({hasText:"market/catalog"}).click();
    assert.equal(await calls.count(),4);

    await select("period","all",20);
    await select("period","30",14.5);
    await select("period","week",8.5);
    await select("period","today",7.25);
    await el("ledger").waitFor();
    await select("repo","market/catalog",3);
    await el("ledger").waitFor();
    await select("repo","market/checkout",4.25);
    await select("kind","estimated",.5);
    assert.ok(!await el("ledger").isVisible());
    await select("repo",allRepos,.5);
    await select("period","month",.75);
    await select("kind","fallback",1);
    await select("kind","failed",1.5);
    await select("kind","all",10);
    await select("group","provider",10);
    assert.equal(reads,2,"local filtering must not refetch the report");

    // A restricted report omits planning and the other repository entirely.
    // Its retained call total is authoritative even if the task total is larger.
    const scoped=liveReport();
    delete scoped.planning_calls;
    scoped.repositories=["market/checkout"];
    delete scoped.repo_limits["market/catalog"];
    scoped.spent_usd=4.25;
    scoped.tasks=scoped.tasks.slice(0,1);
    scoped.tasks[0].cost_usd+=9;
    const markup='<b data-cost-marker>未转义</b>';
    scoped.tasks[0].agent_calls.at(-2).model=markup;
    scoped.tasks[0].title=markup+"private-task-title";
    scoped.tasks[0].description="private-task-body";
    await refresh(scoped);
    await total(6.25);
    await el("warning").waitFor();
    assert.ok((await el("warning").innerText()).trim());
    await select("group","model",6.25);
    assert.equal(await el("page").locator("[data-cost-marker]").count(),0);
    assert.doesNotMatch(await el("page").textContent(),/private-task-(title|body)|market\/catalog/);

    await refresh({error:"service unavailable"},503);
    await el("error").waitFor();
    assert.equal(await groups.count(),0);
    assert.equal(await calls.count(),0);
    assert.ok(!await el("total").isVisible());
    await refresh(report);
    await total(10);
    assert.ok(!await el("error").isVisible());
    assert.equal(reads,5);
    const expanded=liveReport();
    const [task]=expanded.tasks;
    const more=Array.from({length:20},(_,i)=>({...task.agent_calls[4],provider:i<10?"aurora":"extra"+i,cost_usd:1}));
    task.agent_calls.push(...more);
    task.cost_usd+=more.length;
    await refresh(expanded);
    await total(30);
    await select("group","provider",30);
    assert.equal(await groups.count(),8);
    assert.equal(await calls.count(),8);
    await page.click("#costs-call-pager button:last-child");
    assert.equal(await calls.count(),6);
    await el("advanced").click();
    await el("advanced").click();
    assert.equal(await calls.count(),6,"collapsing filters must keep the selected page");
    await page.click("#costs-rank-pager button:last-child");
    assert.equal(await groups.count(),5);
    assert.equal(await calls.count(),1);
    await page.click("#costs-rank-pager button:first-child");
    await el("advanced").click();
    await select("provider","p:extra10",1);
    const unknownProvider=liveReport();
    delete unknownProvider.tasks[0].agent_calls.at(-1).provider;
    // A separate May role keeps the existing month and request counts intact.
    const past=unknownProvider.tasks[0];
    past.agent_calls.unshift(...[1.5,.000504,0].map((cost_usd,i)=>({
      ...past.agent_calls[0],provider:["aurora","harbor",""][i],name:"对账",cost_usd,
      status:i===1?"ok":"failed",fallback:i===2
    })));
    past.cost_usd+=1.500504;
    await refresh(unknownProvider);
    await el("warning").waitFor();
    assert.equal(await groups.count(),0,"an unavailable filter must not broaden the scope");
    assert.equal(await calls.count(),0,"unavailable provider must not match unknown providers");
    assert.equal(await page.locator("#costs-call-pager button").count(),0);
    assert.equal(await el("total").innerText(),"—");
    await el("reset").click();
    await total(10);
    await el("advanced").click();
    await el("agent").selectOption(JSON.stringify(["code","对账"]));
    await el("period").selectOption("all");
    const shares=async (kind,expected)=>{
      await el("kind").selectOption(kind);
      assert.deepEqual(await groups.locator(".cs-line:last-child > span:last-child").allInnerTexts(),expected);
      const accessible=await groups.locator("meter:visible").evaluateAll(nodes=>nodes.map(n=>n.getAttribute("aria-valuetext")));
      assert.deepEqual(accessible,kind==="fallback"?[]:expected);
    };
    for(const viewport of [desktop,{width:320,height:680}]) {
      await page.setViewportSize(viewport);
      await shares("all",["＞99.9%","＜0.1%","0.0%"]);
      await screenshot();
      await shares("failed",["100.0%","0.0%"]);
      await shares("fallback",["—"]);
    }
    await page.setViewportSize(desktop);
    await el("reset").click();
    await total(10);
    await refresh({...report,view:"summary"});
    await el("error").waitFor();
    assert.equal(await groups.count(),0);
    assert.equal(await calls.count(),0);
    await refresh(report);
    await total(10);
    assert.equal(reads,9);
    assert.deepEqual(blocked,[]);
    // A historical task without calls uses [] on the usage wire, while
    // the full report omits agent_calls as it did before the compact view.
    const old={view:"report",mode:demo.mode,day:demo.day,spent_usd:demo.spent_usd,
      repositories:demo.repositories,repo_limits:demo.repo_limits,
      tasks:[{repo:demo.repositories[0],id:"b".repeat(16),source:"manual",
      status:"pr_open",created_at:demo.day+"T10:20:59Z",attempt:1,pr_number:0,cost_usd:0}]};
    await refresh(old);
    await total(0);
    assert.match(await el("empty").innerText(),/1 个任务生成过模拟 PR，但未保存调用明细/);
    assert.equal(await calls.count(),0);
    await page.evaluate(async()=>{await Promise.allSettled(document.getAnimations().filter(a=>a instanceof CSSTransition).map(a=>a.finished));});
    await snap("costs-legacy");
    await page.setViewportSize({width:320,height:640});
    await el("empty").scrollIntoViewIfNeeded();
    await snap("mobile-costs-legacy");
    endpoint=full;
    next={json:old,status:200};
    await read(()=>page.locator("#costs-empty button").click());
    await page.waitForFunction(()=>location.hash==="#/reports");
    await page.locator("#pilot-report[data-phase=ready]").waitFor();
    assert.equal(await page.locator("dialog[open]").count(),0);
    assert.equal(reads,11);
    assert.deepEqual(blocked,[]);
    await page.click("#report-close");
    await page.locator("#task-workspace").waitFor();
  } finally {
    try {
      await page.setViewportSize(desktop);
      await theme(initial);
      if (await nav("tasks").isVisible()) await nav("tasks").click();
    } finally {
      await page.unroute(api,guard);
    }
  }
  await page.locator("#task-workspace").waitFor();
  assert.equal(new URL(page.url()).hash,"#/tasks");
  assert.ok(!await el("page").isVisible());
  assert.deepEqual(blocked,[]);
  console.log("Costs verified for real demo, estimated, fallback, hidden and scoped calls");
};
