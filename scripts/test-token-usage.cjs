"use strict";
const usageFixture=require("./usage-fixture.cjs");
const assert = require("node:assert/strict");
const fs = require("node:fs");

// The report's UTC day is deliberately independent of the browser clock.
// Reads and writes are subsets of prompt_tokens, not additional input.
function usageReport() {
  const day="2026-06-17", checkout="market/checkout", catalog="market/catalog";
  const call=(date,provider,input,output,read,write,extra={})=>({
    time:date+"T12:30:00Z",attempt:1,status:"ok",provider,model:"atlas-2",
    stage:"code",name:"支付开发",duration_ms:1150,cost_usd:.1,
    usage:{prompt_tokens:input,completion_tokens:output,cache_read_tokens:read,cache_write_tokens:write},
    ...extra
  });
  const code=(date,...usage)=>call(date,"aurora",...usage);
  const review=(date,input,output,read,write,extra)=>call(date,"harbor",input,output,read,write,
    {stage:"review",name:"兼容性评审",...extra});
  const task=(id,repo,agent_calls,archived=false)=>({
    id,repo,source:"manual",status:"merged",archived,attempt:1,pr_number:0,
    created_at:agent_calls[0].time,updated_at:agent_calls.at(-1).time,agent_calls,
    cost_usd:agent_calls.reduce((n,c)=>n+c.cost_usd,0)
  });
  return {
    view:"report",mode:"live",day,spent_usd:.4,repositories:[checkout,catalog],
    tasks:[
      task("ab12".repeat(4),checkout,[
        code("2026-05-02",5000,500,1500,200),
        code("2026-05-25",3000,300,1000,100),
        code("2026-06-10",800,200,300,80),
        code("2026-06-11",7000,700,1200,400),
        code("2026-06-13",11000,900,2500,600),
        code("2026-06-16",7000,800,2400,300),
        code(day,6000,400,2300,200)
      ]),
      task("cd34".repeat(4),catalog,[
        review("2026-06-12",4000,1200,2800,100),
        review("2026-06-14",6000,1700,4200,300),
        review("2026-06-15",2200,1100,1800,0,{status:"failed"}),
        review(day,0,0,0,0,{status:"failed",estimated:true,duration_ms:0}),
        review(day,3500,1500,2100,200,{fallback:true,time:day+"T12:31:00Z"})
      ],true)
    ],
    planning_calls:[{repo:checkout,estimated:false,estimate_usd:.5,
      call:code(day,3200,1400,1700,100,{stage:"goal",name:"里程碑拆解",model:"compass-1",attempt:0})}]
  };
}

module.exports = async ({page,url,snap}) => {
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  const saved=page.viewportSize(), desktop={width:1360,height:880};
  const initial=await page.getAttribute("html","data-theme");
  const open=id=>page.evaluate(id=>window.ForgeNavigation.open(id),id);
  const el=id=>page.locator("#tokens-"+id);
  const groups=el("groups").locator("button[data-token-group]"), calls=el("calls").locator("li");
  const endpoint=url+"/api/state?view=usage", api=url+"/api/**";
  const unexpected=[];
  let next,reads=0;
  const guard=async route=>{
    const req=route.request();
    if (req.method()==="GET") {
      if (req.url()!==endpoint) return route.fallback();
      if (next) {
        const {json,status,hold}=next;
        next=null;
        reads++;
        if (hold) await hold;
        return route.fulfill({json:usageFixture(json),status});
      }
    }
    unexpected.push(req.method()+" "+new URL(req.url()).pathname);
    return route.fulfill({status:409,json:{error:"意外请求"}});
  };
  const load=async (json,{first=false,status=200,pending}={})=>{
    let release;
    next={json,status,hold:pending && new Promise(resolve=>{release=resolve;})};
    const response=page.waitForResponse(r=>r.url()===endpoint);
    try {
      await Promise.all([page.waitForRequest(endpoint),first?open("tokens"):el("refresh").click()]);
      if (pending) await pending();
    } finally {
      release?.();
    }
    assert.equal((await response).status(),status);
    assert.equal(next,null);
    await page.locator("#tokens-refresh:enabled").waitFor();
    assert.deepEqual(unexpected,[]);
  };
  const theme=async name=>{
    if (await page.getAttribute("html","data-theme")!==name) await page.click("#nav-theme");
    assert.equal(await page.getAttribute("html","data-theme"),name);
  };
  const stat=async (id,n)=>{
    const expected=n===null?"—":n.toLocaleString("en-US");
    await el(id).waitFor();
    assert.equal((await el(id).innerText()).trim(),expected,id);
  };
  const total=n=>stat("total",n);
  const choose=async (id,value,n)=>{
    if (await el(id).isHidden()) await el("advanced").click();
    await el(id).selectOption(value);
    if (typeof value==="string") assert.equal(await el(id).inputValue(),value);
    await total(n);
  };
  const reset=async ()=>{
    await el("reset").click();
    assert.equal(await el("period").inputValue(),"week");
    await total(59600);
  };
  const layout=async name=>{
    await page.evaluate(async()=>{
      window.scrollTo(0,0);
      await document.fonts.ready;
      await new Promise(resolve=>requestAnimationFrame(resolve));
      await Promise.allSettled(document.getAnimations().filter(a=>a instanceof CSSTransition).map(a=>a.finished));
    });
    for (const selector of ["html","body","#tokens-page","#tokens-content","#tokens-chart","#tokens-groups","#tokens-calls"]) {
      const box=await page.locator(selector).evaluate(node=>{
        const {left,right}=node.getBoundingClientRect();
        return {left,right,width:node.clientWidth,content:node.scrollWidth,viewport:innerWidth};
      });
      assert.ok(box.width>0 && box.left>=-1 && box.right<=box.viewport+1 && box.content<=box.width+1,
        selector+" overflows "+JSON.stringify(box));
    }
    if (name) await snap(name);
  };
  const cleared=async ()=>{
    assert.equal(await groups.count(),0);
    assert.equal(await calls.count(),0);
    assert.ok(!await el("content").isVisible());
    assert.ok(await el("export").isDisabled());
    assert.doesNotMatch(await el("page").textContent(),/market\/|harbor|aurora|atlas-2|里程碑拆解/);
  };
  const report=usageReport();
  await page.route(api,guard);
  try {
    await page.setViewportSize(desktop);
    await theme("light");
    await load(report,{first:true});
    await el("content").waitFor();
    assert.equal(new URL(page.url()).hash,"#/tokens");
    assert.equal(await page.locator("dialog[open]").count(),0);
    assert.ok(!await page.isVisible("#task-workspace"));
    assert.equal(await el("period").inputValue(),"week");
    assert.equal(await el("kind").inputValue(),"all");
    assert.equal(await el("group").inputValue(),"model");
    await total(59600);
    await require("./test-token-filter.cjs")(page);
    await stat("input",49900);
    await stat("output",9700);
    await stat("read",21000);
    await stat("write",2200);
    assert.match(await el("coverage").innerText(),/未记录\D*1\b|\b1\D*未记录/);
    assert.equal(await groups.count(),3);
    assert.equal(await calls.count(),4);
    for (const provider of ["aurora","harbor"]) {
      assert.equal(await groups.filter({hasText:provider+" / atlas-2"}).count(),1);
    }
    await layout("tokens");
    await el("breakdown").evaluate(n=>n.scrollIntoView({block:"start"}));
    await snap("tokens-detail");
    await theme("dark");
    await layout();
    await theme("light");
    await page.setViewportSize({width:320,height:720});
    await layout("mobile-tokens");
    await el("trend").evaluate(n=>n.scrollIntoView({block:"center"}));
    await snap("mobile-tokens-chart");
    await el("advanced").click();
    await el("provider").waitFor();
    await layout();
    await choose("provider",{label:"aurora"},38400);
    await choose("model",{label:"aurora / compass-1"},4600);
    await choose("agent",{label:"目标规划 / 里程碑拆解"},4600);
    await el("advanced").click();
    await total(4600);
    await reset();
    await page.setViewportSize(desktop);

    const bars=el("chart").locator("button");
    assert.equal(await bars.count(),7);
    assert.match(await bars.nth(2).getAttribute("aria-label"),/2026-06-13.*11,900/);
    await bars.nth(2).click();
    await total(11900);
    assert.equal(await el("period").inputValue(),"custom");
    for (const id of ["from","to"]) assert.equal(await el(id).inputValue(),"2026-06-13");
    await el("return").click();
    await total(59600);
    assert.equal(await el("period").inputValue(),"week");

    await groups.filter({hasText:"harbor"}).click();
    assert.equal(await calls.count(),5);
    await groups.filter({hasText:"compass-1"}).click();
    assert.equal(await calls.count(),1);
    const rank=async (sort,top)=>{
      await choose("sort",sort,59600);
      assert.ok((await groups.first().innerText()).includes(top+" / atlas-2"),sort);
    };
    const details=async (order,values)=>{
      assert.ok((await el("detail-summary").innerText()).includes(order),order);
      assert.deepEqual(await calls.locator("b").allTextContents(),values,order);
    };
    for(const mobile of [false,true]) {
      if(mobile) await page.setViewportSize({width:320,height:720});
      await rank("input","aurora");
      await details("按输入降序",["输入 11,000","输入 7,000","输入 7,000","输入 6,000"]);
      // Equal inputs use the more recent receipt, not the fixture order.
      assert.match(await calls.nth(1).innerText(),/2026-06-16/);
      assert.match(await calls.nth(2).innerText(),/2026-06-11/);
      await rank("read","harbor");
      await details("按缓存读取降序",["缓存读取 4,200","缓存读取 2,800","缓存读取 2,100","缓存读取 1,800","缓存读取 —"]);
      await rank("output","harbor");
      await details("按输出降序",["输出 1,700","输出 1,500","输出 1,200","输出 1,100","输出 —"]);
      await rank("calls","harbor");
      await details("按时间倒序",["5,000 Token","用量未记录","3,300 Token","7,700 Token","5,200 Token"]);
      await rank("write","aurora");
      await groups.filter({hasText:"harbor"}).click();
      // The newer missing receipt must rank below a measured cache miss.
      await details("按缓存写入降序",["缓存写入 300","缓存写入 200","缓存写入 100","缓存写入 0","缓存写入 —"]);
      assert.match(await calls.first().innerText(),/harbor \/ atlas-2.*market\/catalog.*7,700 Token/s);
      await layout();
      await el(mobile?"detail":"breakdown").evaluate(n=>n.scrollIntoView({block:"start"}));
      await snap(mobile?"mobile-tokens-cache-write":"tokens-cache-write");
      const [file]=await Promise.all([page.waitForEvent("download"),el("export").click()]);
      const data=JSON.parse(fs.readFileSync(await file.path(),"utf8"));
      assert.equal(data.sort,"write");
      assert.equal(data.metrics.write,2200);
      assert.deepEqual(data.groups.map(g=>[g.name,g.write]),[
        ["aurora / atlas-2",1500],["harbor / atlas-2",600],["aurora / compass-1",100]
      ]);
    }
    await page.setViewportSize(desktop);
    await rank("total","aurora");
    for (const [group,size] of [["agent",3],["repo",2],["provider",2],["task",3]]) {
      await choose("group",group,59600);
      assert.equal(await groups.count(),size,group);
    }
    await groups.filter({hasText:"独立目标规划"}).click();
    assert.equal(await calls.count(),1);
    await choose("group","model",59600);
    for (const [kind,n] of [["task",55000],["planning",4600],["fallback",5000],["failed",3300],["missing",null],["all",59600]]) {
      await choose("kind",kind,n);
      if (kind==="missing") {
        assert.equal(await calls.count(),1);
        for (const id of ["input","output","read","write"]) await stat(id,null);
      }
    }
    for (const [period,n] of [["all",69400],["30",63900],["month",60600],["today",16000]]) {
      await choose("period",period,n);
      await layout();
    }
    await el("period").selectOption("custom");
    await el("from").fill("2026-06-12");
    await el("to").fill("2026-06-14");
    await el("to").press("Tab");
    await total(24800);
    await el("from").fill("2026-06-15");
    await el("from").press("Tab");
    await el("error").waitFor();
    assert.ok(await el("export").isDisabled());
    assert.ok(!await el("total").isVisible());
    await el("from").fill("2026-06-08");
    await el("to").fill("2026-06-09");
    await el("to").press("Tab");
    await el("empty").waitFor();
    await total(null);
    assert.equal(await calls.count(),0);
    assert.equal(await groups.count(),0);
    assert.ok(await el("export").isDisabled());
    await reset();
    await choose("repo",{label:"market/catalog"},21200);
    const [download]=await Promise.all([page.waitForEvent("download"),el("export").click()]);
    const raw=fs.readFileSync(await download.path(),"utf8"), exported=JSON.parse(raw);
    assert.equal(exported.from,"2026-06-11");
    assert.equal(exported.to,"2026-06-17");
    assert.equal(exported.timezone,"UTC");
    assert.deepEqual(exported.filters,{repo:"market/catalog"});
    assert.equal(exported.metrics.total,21200);
    assert.equal(exported.metrics.missing,1);
    assert.equal(exported.metrics.calls,5);
    assert.equal(exported.metrics.read,10900);
    assert.equal(exported.metrics.write,600);
    assert.equal(exported.trend.length,7);
    assert.equal(exported.trend.reduce((n,d)=>n+d.total,0),exported.metrics.total);
    assert.equal(exported.groups.length,1);
    assert.equal(exported.groups[0].name,"harbor / atlas-2");
    assert.doesNotMatch(raw,/checkout|aurora|里程碑拆解|cd34cd34|agent_calls|"rows"/);
    assert.equal(reads,1,"local filters must reuse the same report");

    // Keep the previous filter while the grant shrinks. A removed repo
    // must not silently become "all" or leave old labels in the page.
    const scoped=usageReport();
    scoped.tasks=scoped.tasks.slice(0,1);
    scoped.repositories=scoped.repositories.slice(0,1);
    scoped.spent_usd=.1;
    delete scoped.planning_calls;
    scoped.tasks[0].title="private-task-title";
    scoped.tasks[0].description="private-task-body";
    scoped.tasks[0].agent_calls.at(-1).model="<b data-token-marker>支付</b>";
    await load(scoped,{pending:cleared});
    await el("error").waitFor();
    assert.match(await el("error").innerText(),/不可用/);
    assert.equal(await groups.count(),0);
    assert.equal(await calls.count(),0);
    assert.ok(await el("export").isDisabled());
    assert.doesNotMatch(await el("page").textContent(),/catalog|harbor|兼容性评审|里程碑拆解/);
    await el("reset").click();
    await total(33800);
    await el("warning").waitFor();
    assert.equal(await el("page").locator("[data-token-marker]").count(),0);
    assert.doesNotMatch(await el("page").textContent(),/private-task-(title|body)|catalog|harbor/);

    await load({error:"无权读取"},{status:403});
    await el("error").waitFor();
    await cleared();
    await load(report);
    await total(59600);
    await load({...report,view:"summary"});
    await el("error").waitFor();
    await cleared();
    await load({...report,mode:"demo",planning_calls:[]});
    await el("empty").waitFor();
    assert.match(await el("empty").innerText(),/模拟/);
    await total(null);
    assert.ok(await el("export").isDisabled());
    await load(report);
    await total(59600);
    assert.equal(reads,7);
    const many=usageReport();
    const base=many.tasks[0];
    for(let i=1;i<=10;i++) {
      const row={...base.agent_calls.at(-1),model:"team-"+i};
      many.tasks.push({...base,id:String(i).padStart(16,"0"),agent_calls:[row],cost_usd:row.cost_usd});
    }
    await load(many);
    await total(123600);
    assert.equal(await groups.count(),6);
    await el("group-pager").getByText("下页").click();
    assert.match(await el("group-pager").textContent(),/2 \/ 3/);
    assert.equal(await el("name").innerText(),await groups.first().locator("strong").innerText());
    await choose("group","repo",123600);
    await el("call-pager").getByText("下页").click();
    await el("call-pager").getByText("下页").click();
    assert.equal(await calls.count(),3);
    assert.ok(await el("call-pager").getByText("下页").isDisabled());
    const compare=usageReport();
    compare.tasks=compare.tasks.slice(0,1);
    compare.planning_calls=[];
    await load(compare);
    await total(33800);
    assert.match(await el("compare").innerText(),/\+3280\.0%/);
    compare.planning_calls=[{...report.planning_calls[0],estimated:true,
      call:{...report.planning_calls[0].call,time:"2026-06-10T14:00:00Z"}}];
    await load(compare);
    await total(33800);
    assert.match(await el("compare").innerText(),/上期含估算/);
    compare.planning_calls[0].call.time="2026-06-11T14:00:00Z";
    await load(compare);
    await total(38400);
    assert.match(await el("warning").innerText(),/含估算.*4,600/);
    assert.doesNotMatch(await el("compare").innerText(),/%/);
    await choose("meter","measured",33800);
    assert.match(await el("compare").innerText(),/\+3280\.0%/);
    await choose("meter","estimated",4600);
    await choose("kind","planning",4600);
    await el("reset").click();
    assert.equal(await el("meter").inputValue(),"all");
    assert.equal(reads,11);
    const capped=usageReport();
    capped.tasks=capped.tasks.slice(0,1);
    const prior=capped.planning_calls[0];
    capped.planning_calls=Array.from({length:64},(_,i)=>({...prior,
      call:{...prior.call,time:i===0?prior.call.time:"2026-05-11T01:00:00Z"}}));
    await load(capped);
    await total(38400);
    assert.match(await el("warning").innerText(),/部分历史记录可能缺失/);
    assert.doesNotMatch(await el("compare").innerText(),/%/);
    await choose("agent",{label:"编码 / 支付开发"},33800);
    assert.match(await el("compare").innerText(),/\+3280\.0%/);
    assert.doesNotMatch(await el("warning").innerText(),/部分历史记录可能缺失/);
    await choose("agent",{label:"目标规划 / 里程碑拆解"},4600);
    assert.match(await el("warning").innerText(),/部分历史记录可能缺失/);
    assert.equal(reads,12);
    assert.ok(!await el("error").isVisible());

    // An explicit zero describes a measured cache miss. An omitted split
    // must not count towards coverage or turn into a measured zero.
    await el("reset").click();
    const cache=usageReport(), sample=cache.tasks[0], seed=sample.agent_calls.at(-1);
    const agent_calls=[
      ["明确零",{cache_read_tokens:0,cache_write_tokens:0}],
      ["未提供",{}],
      ["命中",{cache_read_tokens:10}]
    ].map(([name,split],i)=>({...seed,name,time:cache.day+"T12:3"+i+":00Z",
      usage:{prompt_tokens:20,completion_tokens:5,...split}}));
    cache.repositories=[sample.repo];
    cache.planning_calls=[];
    cache.spent_usd=agent_calls.reduce((sum,c)=>sum+c.cost_usd,0);
    cache.tasks=[{...sample,agent_calls,cost_usd:cache.spent_usd,updated_at:agent_calls.at(-1).time}];
    await load(cache);
    await total(75);
    await stat("input",60);
    await stat("output",15);
    await stat("read",10);
    await stat("write",0);
    assert.equal(await el("share").innerText(),"16.7%");
    assert.match(await el("cache-note").innerText(),/2\s*\/\s*3/);
    await choose("agent",{label:"编码 / 明确零"},25);
    await stat("read",0);
    await stat("write",0);
    assert.match(await el("share").innerText(),/^0(?:\.0)?%$/);
    assert.match(await el("cache-note").innerText(),/1\s*\/\s*1/);
    assert.match(await calls.first().innerText(),/缓存读\s*\/\s*写\s*0\s*\/\s*0/);
    await choose("agent",{label:"编码 / 未提供"},25);
    for(const id of ["read","write","share"]) await stat(id,null);
    assert.match(await el("cache-note").innerText(),/没有可用的缓存拆分/);
    assert.doesNotMatch(await calls.first().innerText(),/缓存读\s*\/\s*写\s*0/);
    await choose("agent",{label:"编码 / 命中"},25);
    await stat("read",10);
    assert.equal(await el("share").innerText(),"50.0%");
    assert.equal(reads,13);

    // The two largest calls have no usable cache split. Neither may rank
    // ahead of a measured zero when sorting by cache reads.
    await el("reset").click();
    const ranked=[
      ["hit",20,{cache_read_tokens:10}],
      ["zero",20,{cache_read_tokens:0,cache_write_tokens:0}],
      ["unknown",2000,{}],
      ["invalid",500,{cache_read_tokens:500,cache_write_tokens:1}]
    ].map(([model,input,split],i)=>({...seed,model,time:cache.day+"T13:0"+i+":00Z",
      status:i?"failed":"ok",usage:{prompt_tokens:input,completion_tokens:5,...split}}));
    const spent=ranked.reduce((sum,c)=>sum+c.cost_usd,0);
    await load({...cache,spent_usd:spent,tasks:[{...sample,agent_calls:ranked,cost_usd:spent,updated_at:ranked.at(-1).time}]});
    const checkRanks=async (failedOnly,shot)=>{
      const labels=["hit","zero","unknown","invalid"].slice(+failedOnly).map(id=>"aurora / "+id);
      assert.deepEqual(await groups.locator("strong").allTextContents(),labels);
      assert.deepEqual(await groups.locator("b").allTextContents(),["10","0","—","—"].slice(+failedOnly));
      assert.equal(await groups.first().getAttribute("aria-pressed"),"true");
      assert.equal(await el("name").innerText(),labels[0]);
      assert.equal(await calls.count(),1);
      assert.ok((await calls.first().innerText()).includes(labels[0]));
      assert.match(await el("warning").innerText(),/1 次缓存拆分无效/);
      if(failedOnly) {
        await stat("read",0);
        assert.match(await calls.first().innerText(),/缓存读\s*\/\s*写\s*0\s*\/\s*0/);
      }
      await layout();
      if(!shot) return;
      await el("breakdown").evaluate(n=>n.scrollIntoView({block:"start"}));
      await snap(shot);
      const [file]=await Promise.all([page.waitForEvent("download"),el("export").click()]);
      const data=JSON.parse(fs.readFileSync(await file.path(),"utf8"));
      assert.equal(data.sort,"read");
      assert.equal(data.group,"model");
      assert.equal(data.kind,failedOnly?"failed":"all");
      assert.equal(data.metrics.total,failedOnly?2535:2560);
      assert.equal(data.metrics.cacheReported,failedOnly?1:2);
      assert.deepEqual(data.groups.map(g=>g.name),labels);
      assert.deepEqual(data.groups.map(g=>[g.read,g.cacheReported,g.invalidCache]),
        [[10,1,0],[0,1,0],[0,0,0],[0,0,1]].slice(+failedOnly));
    };
    await choose("sort","read",2560);
    await checkRanks(false,"tokens-cache-rank");
    await choose("kind","failed",2535);
    await checkRanks(true);
    await page.setViewportSize({width:320,height:720});
    await choose("kind","all",2560);
    await checkRanks(false);
    await choose("kind","failed",2535);
    await checkRanks(true,"mobile-tokens-cache-rank");
    await page.setViewportSize(desktop);
    await el("reset").click();
    await total(2560);
    assert.equal(await el("sort").inputValue(),"total");
    assert.equal(await el("name").innerText(),"aurora / unknown");
    assert.equal(reads,14,"ranking, filters and JSON downloads must reuse the same snapshot");

    await el("close").click();
    await page.locator("#task-workspace").waitFor();
    assert.equal(new URL(page.url()).hash,"#/tasks");
  } finally {
    try {
      await page.setViewportSize(desktop);
      await open("tasks");
      await theme(initial);
    } finally {
      await page.unroute(api,guard);
      await page.setViewportSize(saved);
    }
  }
  await page.locator("#task-workspace").waitFor();
  assert.equal(new URL(page.url()).hash,"#/tasks");
  assert.ok(!await el("page").isVisible());
  assert.deepEqual(unexpected,[]);
  console.log("Token usage verified for UTC periods, filtered calls, cache, exports and scope changes");
};
