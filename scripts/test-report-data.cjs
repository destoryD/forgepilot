// Run directly with node. No browser, test server or external packages.
"use strict";
const assert = require("node:assert/strict");
global.window = {};
require("../internal/web/static/report-data.js");
const {snapshotOf,malformed,day,date,usd,pullKey} = window.ForgeReportData;

{
  const {addCost}=window.ForgeReportData;
  // The sum of the small entries is representable, though adding any one
  // of them to the larger entry would round it away. Interleave fields.
  const tiny=2**-56;
  for(const items of [[1,...Array(16).fill(tiny)],[...Array(16).fill(tiny),1]]) {
    const row={total:0,subset:0},other={total:1};
    for(const amount of items) {
      addCost(row,"total",amount);
      addCost(row,"subset",amount===1?0:amount);
      addCost(other,"total",amount===1?0:amount);
    }
    const expected={total:1+Number.EPSILON,subset:Number.EPSILON};
    assert.deepEqual(row,expected);
    assert.deepEqual(JSON.parse(JSON.stringify(row)),expected);
    assert.deepEqual(Reflect.ownKeys(row),["total","subset"]);
    assert.equal(other.total,row.total);
  }
}

const at = "2028-03-01T00:17:21.987654321Z";
const call = {time:at,name:"规划",stage:"plan",provider:"first",model:"one",status:"ok",
  usage:{prompt_tokens:120,completion_tokens:50,cache_read_tokens:20,cache_write_tokens:30},
  cost_usd:.25,cache_read_usd:.01,cache_write_usd:.02,duration_ms:125};
const empty = {prompt_tokens:0,completion_tokens:0};
const task = {id:"abc",repo:"sample/app",source:"goal",status:"pr_open",archived:true,attempt:2,
  created_at:"2028-02-29T10:00:00Z",updated_at:at,pr_number:5,cost_usd:.25};
const data = {view:"report",mode:"live",day:"2028-03-01",spent_usd:.8,
  repositories:["Sample/App"],repo_limits:{"sample/app":{spent_usd:.7}},tasks:[]};
const withCalls = (...calls) => ({...data,tasks:[{...task,agent_calls:calls}]});
{
  // A small change can move a total across a display boundary.
  const retained=50.000000499, billed=50.000000501;
  const snapshot=withCalls({...call,cost_usd:retained});
  snapshot.tasks[0].cost_usd=billed;
  assert.equal(usd(billed),"$50.000001");
  assert.equal(usd(retained),"$50.00");
  assert.equal(snapshotOf(snapshot).issues.some(i=>i.mismatch),true);
  const {costMismatch}=window.ForgeReportData;
  for (const [a,b,different] of [[retained,billed,true],[0,1e-12,true],[.1+.2,.3,false],
    [50,50+1e-12,false],[.1,.1+1e-9,true],[0,0,false],[1e-8,1e-8+1e-12,false]]) {
    assert.equal(costMismatch(a,b),different);
    assert.equal(costMismatch(b,a),different);
  }
}
const plan = {repo:"Sample/App",estimated:true,estimate_usd:99,
  call:{...call,stage:"goal",status:"interrupted",cost_usd:.125,usage:empty}};

assert.equal(date(day(at)),"2028-03-01");
assert.equal(usd(.00000004),"＜$0.000001");
assert.equal(usd(.125),"$0.125");
assert.equal(usd(0),"$0.00");
// The same three charges arrive in call order or in two daily subtotals.
const detailSum=.0600005+.01+.01, groupedSum=.02+.0600005;
assert.notEqual(detailSum,groupedSum);
for(const amount of [detailSum,groupedSum,.08000050000001]) assert.equal(usd(amount),"$0.080001");
assert.equal(usd(.08000049999999),"$0.08");
assert.equal(usd(12345.1234564999),"$12,345.123456");
assert.equal(usd(.0000009999999999),"＜$0.000001");
{
  const {costChange}=window.ForgeReportData;
  for(const [a,b,expected] of [[.010001,.01,"$0.000001"],[.0100015,.01,"$0.000002"],
    [.0100009,.01,"＜$0.000001"],[.01000000001,.01,"＜$0.000001"],[.3,.1+.2,"$0.00"],
    [.010001499999,.01,"$0.000001"],[.0000009999999999,0,"＜$0.000001"]]) {
    assert.equal(usd(Math.abs(costChange(a,b,2)),2),expected);
    assert.equal(usd(Math.abs(costChange(b,a,2)),2),expected);
  }
}
assert.equal(usd(-0),"$0.00");
for(const amount of [null,undefined,-1,NaN,Infinity]) assert.equal(usd(amount),"—");
{
  const rejected={...call,stage:"review",review_rejected:true};
  const s=snapshotOf(withCalls(rejected,{...rejected,status:"failed"},{...rejected,stage:"code"},
    {...rejected,review_rejected:"true"},{...rejected,review_rejected:undefined},{...rejected,status:"simulated"}));
  assert.deepEqual(s.calls.map(r=>r.rejected),[true,false,false,false,false,false]);
  assert.equal(s.calls[0].cost_usd,.25);
  assert.equal(s.calls[0].status,"ok");
  assert.equal(snapshotOf({...withCalls(rejected),mode:"demo"}).calls[0].rejected,false);
}
{
  const earlier="2028-03-01T00:10:00+01:00";
  const retry={...call,provider:"second",time:earlier,estimated:true,fallback:true,status:"failed",usage:empty,cost_usd:.5};
  const state={...data,tasks:[{...task,title:"omitted",diff:"omitted",cost_usd:.75,agent_calls:[call,retry]}],
    planning_calls:[plan,{...plan,call:{...plan.call,status:"running",provider:"busy"}}]};
  const before=JSON.stringify(state);
  const s=snapshotOf(state);
  assert.equal(JSON.stringify(state),before);
  assert.equal(s.end,s.month);
  assert.equal(s.history[0].day,s.end-1);
  assert.equal(s.calls[0].day,s.end);
  assert.equal(s.calls[1].day,s.end-1);
  assert.deepEqual(s.calls.map(c=>c.time),[at,earlier,at]);
  assert.deepEqual([...s.repos.values()],["Sample/App"]);
  assert.deepEqual([...s.ledger],[["",.8],["Sample/App",.7]]);
  assert.deepEqual([...s.providers],[["first","first"],["second","second"]]);
  assert.equal(s.models.size,2);
  assert.equal(s.agents.size,2);
  assert.deepEqual(s.calls.map(c=>JSON.parse(c.model)),[["first","one"],["second","one"],["first","one"]]);
  assert.deepEqual(s.calls.map(c=>JSON.parse(c.agent)),[["plan","规划"],["plan","规划"],["goal","规划"]]);
  assert.deepEqual(s.calls.map(c=>c.task),["abc","abc",null]);
  assert.deepEqual(s.calls.map(c=>c.estimated),[false,true,true]);
  assert.deepEqual(s.calls.map(c=>c.fallback),[false,true,false]);
  assert.deepEqual(s.calls.map(c=>c.ms),[125,null,null]);
  assert.equal(s.calls.reduce((total,c)=>total+c.cost_usd,0),.875);
  assert.deepEqual([s.calls[0].input,s.calls[0].read,s.calls[0].write,s.calls[0].readUSD,s.calls[0].writeUSD],
    [120,20,30,.01,.02]);
  assert.deepEqual(s.issues,[]);
  assert.ok(s.planning && !s.planningAtCap);
  // The overview exports only summary. A new field on a call or the API
  // envelope must not add labels, activity details or source to that shape.
  assert.deepEqual(s.history[0].summary,{...task,cost_usd:.75});
  assert.equal(s.latest.get(pullKey(task)).status,"pr_open");
}

{
  // Label numbers belong to one response. Only dimensions are shared,
  // even when a task and a standalone plan refer to the same number.
  const {usageSnapshotOf}=window.ForgeReportData;
  const receipt={label:0,time:at,status:"ok",input:12,output:1,cost_usd:.125};
  const first={stage:"goal",name:"拆解",provider:"first",model:"one"};
  const second={stage:"goal",name:"分解",provider:"second",model:"two"};
  const other={stage:"plan",name:"拆解",provider:"third",model:"one"};
  const ignored={stage:"review",name:"跳过",provider:"omitted",model:"unused"};
  const read=label=>usageSnapshotOf({...data,view:"usage",labels:[label,other,ignored],
    tasks:[{...task,agent_calls:[{...receipt,label:2,time:"2028-02-30T00:00:00Z"},
      {...receipt,time:"2028-03-01T00:15:00+01:00"},{...receipt,label:1},
      {...receipt,label:2,time:"2028-03-01T23:30:00-01:00"}]}],
    planning_calls:[{repo:task.repo,estimated:true,call:{...receipt,status:"interrupted"}}]});
  const a=read(first), b=read(second), again=read(first);
  for (const [s,l] of [[a,first],[b,second],[again,first]]) {
    const model=JSON.stringify([l.provider,l.model]), agent=JSON.stringify([l.stage,l.name]);
    assert.deepEqual([...s.providers],[[l.provider,l.provider],["third","third"]]);
    assert.deepEqual([...s.models],[[model,l.provider+" / "+l.model],['["third","one"]',"third / one"]]);
    assert.deepEqual([...s.agents],[[agent,"目标规划 / "+l.name],['["plan","拆解"]',"规划 / 拆解"]]);
    assert.deepEqual(s.calls.map(c=>[c.task,c.day,c.at,c.model,c.agent,c.estimated]),[
      [task.id,s.end-1,Date.UTC(2028,1,29,23,15),model,agent,false],
      [task.id,s.end,Date.parse(at),'["third","one"]','["plan","拆解"]',false],
      [null,s.end,Date.parse(at),model,agent,true]
    ]);
    assert.deepEqual(s.issues,[{repo:"Sample/App",omitted:2,capped:false,mismatch:false}]);
  }
}

{
  const legacy={time:at,status:"ok",usage:empty,cost_usd:0};
  const hidden={...call,stage:"",provider:"内容已隐藏",model:"内容已隐藏",name:"内容已隐藏"};
  const s=snapshotOf(withCalls(legacy,hidden));
  assert.equal(s.planning,false);
  assert.equal(s.calls[0].provider,"");
  assert.equal(s.providers.get(""),"未知服务商");
  assert.equal(s.providers.get(hidden.provider),hidden.provider);
  assert.equal(s.models.get(s.calls[0].model),"未知服务商 / 未知模型");
  assert.equal(s.calls[0].ms,null);
  const partial=snapshotOf(withCalls({...call,usage:{...call.usage,cache_read_tokens:100}})).calls[0];
  assert.deepEqual([partial.input,partial.read,partial.write,partial.readUSD,partial.writeUSD],[120,0,0,0,0]);
  const demo=snapshotOf({...withCalls({...call,status:"simulated"}),mode:"demo"});
  assert.ok(demo.demo && !demo.planning);
  assert.equal(demo.calls[0].cost_usd,0);
  assert.equal(demo.calls[0].status,"simulated");
  assert.equal(snapshotOf({...data,planning_calls:[]}).planning,true);
  const older=snapshotOf({...data,planning_calls:[{...plan,estimated:false,call:{...plan.call,status:"failed",estimated:true}}]});
  assert.ok(older.calls[0].estimated);
  assert.equal(older.calls[0].ms,null);
  assert.ok(snapshotOf({...data,planning_calls:Array(64).fill(plan)}).planningAtCap);
}

{
  const stale=[{time:"0001-01-01T00:00:00Z"},{time:"2028-03-02T00:00:00Z"},{time:"invalid"},
    {time:"2028-03-01T00:10:00"},{time:"2028-02-30T00:00:00Z"},{time:"2028-02-29T24:00:00Z"},
    {status:"unrecognized"}];
  const s=snapshotOf(withCalls(call,...stale.map(x=>({...call,provider:"omitted",...x}))));
  assert.equal(s.calls.length,1);
  assert.equal(s.providers.has("omitted"),false);
  assert.deepEqual(s.issues,[{repo:"Sample/App",omitted:stale.length,capped:false,mismatch:false}]);
  const capped=snapshotOf(withCalls(...Array(100).fill(call)));
  assert.ok(capped.issues[0].capped && capped.issues[0].mismatch);
  const old=snapshotOf({...data,tasks:[task,{...task,id:"second",status:"merged",created_at:""}]});
  assert.equal(old.latest.get(pullKey(task)).status,"unknown");
  assert.equal(old.history.length,1);
  assert.ok(old.issues.some(i=>i.noDate) && old.issues.some(i=>i.mismatch));
}

function reject(value) {
  assert.throws(()=>snapshotOf(value),err=>err===malformed);
}
for (const bad of [{view:"summary"},{mode:"other"},{day:"2028-02-30"},{spent_usd:NaN},
  {tasks:null},{tasks:[task,task]},{repositories:[false]},{repo_limits:[]},{repo_limits:{"a/b":{spent_usd:-1}}},
  {planning_calls:null},{planning_calls:[{...plan,estimated:1}]},{planning_calls:[{...plan,call}]}]) {
  reject({...data,...bad});
}
for (const bad of [{repo:" "},{id:12},{source:{}},{archived:"false"},{agent_calls:{}},
  {pr_number:-1},{created_at:{}},{attempt:1.5},{cost_usd:Infinity}]) {
  reject({...data,tasks:[{...task,...bad}]});
}
reject(withCalls(null));
for (const bad of [{usage:null},{usage:{...empty,prompt_tokens:-1}},{usage:{...empty,completion_tokens:.25}},
  {cost_usd:null},{cost_usd:-1},{cache_read_usd:NaN},{provider:{}},{name:4},{model:[]},{estimated:"yes"},{fallback:1}]) {
  reject(withCalls({...call,...bad}));
}
console.log("Report and cost snapshots, UTC dates, coverage, planning, labels and invalid responses verified");

// Exercise the same quote function used by the route editor, including its
// cached default team. A price override makes the preferred team too costly.
require("../internal/web/static/agents.js");
require("../internal/web/static/routes.js");
{
  const cap=.115904, main={context_kib:48,max_tokens:4096,attempt_usd:cap,daily_usd:cap,
    fallback:{model:"backup",input_per_million_usd:1,output_per_million_usd:1}};
  const cfg={mode:"live",model:"base",input_per_million_usd:1,output_per_million_usd:2,agents:{main}};
  const rules=[{source:"issue",main:{model:"routed"}}];
  const {projected,exceedsCostCeiling}=window.ForgeAgents;
  const validate=()=>window.ForgeRoutes.validateValue(rules,cfg);
  assert.ok(projected({...cfg,model_routes:rules},1).main.cost>cap);
  assert.equal(validate(),"");
  for (const key of ["attempt_usd","daily_usd"]) {
    main[key]=.115903;
    assert.match(validate(),/主备预留/);
    main[key]=cap;
  }
  assert.equal(exceedsCostCeiling(1+2*Number.EPSILON,1),false);
  assert.equal(exceedsCostCeiling(1+3*Number.EPSILON,1),true);
}
{
  const {routeEstimate}=window.ForgeAgents;
  // Pin these terms so changing the deployment example cannot change this boundary.
  const cfg={mode:"live",model:"writer-a",review_model:"reviewer",
    input_per_million_usd:2,output_per_million_usd:10,
    agents:{main:{max_tokens:4096,context_kib:48},reviewer:{max_tokens:1536,context_kib:64}}};
  const repo="demo/checkout";
  const raw=.144576+.151744;
  const step=2**-54; // Adjacent binary64 prices between $0.25 and $0.50.
  assert.equal(raw-step,.29632);
  // Daily settings validate the default team before any route can clamp it.
  for (const scope of [undefined,repo]) {
    const {required}=window.ForgeAgents.budget(cfg,scope);
    assert.equal(required,raw);
    for (const limit of [.29632,raw-2*step,raw-3*step,.296319]) {
      assert.equal(window.ForgeAgents.exceedsCostCeiling(required,limit),limit<raw-2*step);
    }
  }
  for (const phase of ["first","repair","review_first","review_repair"]) {
    const review=phase.startsWith("review_");
    // In a standalone review the specialist replaces the writer's share.
    cfg.agents.specialists=review ? [{name:"second",enabled:true,stage:"review",context_kib:48,max_tokens:4096}] : [];
    const role=review ? "reviewer" : "main";
    const rule={source:"manual",[role]:{model:review?"judge-b":"writer-b"}};
    cfg.model_routes=[rule];
    const cache=new Map();
    const quote=cap=>{
      rule.max_attempt_usd=cap;
      return routeEstimate(cfg,repo,"manual","standard",phase,cache);
    };
    assert.equal(quote(0).attempt_usd,raw);
    for (const cap of [raw,.29632,raw-2*step]) {
      const q=quote(cap);
      assert.deepEqual([q.route,q.matched_route,q.blocked,q.attempt_usd],[1,0,false,cap],phase);
      assert.equal(q.plan[role].model,rule[role].model);
    }
    assert.equal(quote(raw+step).attempt_usd,raw);
    assert.equal(quote(raw-3*step).blocked,true,phase);
    rule[role].input_per_million_usd=3;
    cache.clear();
    for (const cap of [.29632,raw-2*step]) {
      const q=quote(cap);
      assert.deepEqual([q.route,q.matched_route,q.blocked,q.attempt_usd],[0,1,false,cap],phase);
      assert.ok(q.matched_usd>raw);
    }
    for (const cap of [raw-3*step,.29]) {
      const q=quote(cap);
      assert.deepEqual([q.route,q.matched_route,q.blocked,q.attempt_usd],[0,1,true,raw],phase);
    }
  }
  // A fixed absolute tolerance that passes the cases above would let a real
  // overrun through at smaller prices.
  cfg.input_per_million_usd/=1024;
  cfg.output_per_million_usd/=1024;
  cfg.agents.specialists=[];
  cfg.model_routes=[{source:"manual",main:{model:"writer-b"},max_attempt_usd:(raw-3*step)/1024}];
  assert.equal(routeEstimate(cfg,repo,"manual","standard","first").blocked,true);
}
console.log("Route caps verified for execution and review, including default prices and rounding boundaries");

{
  const {routeEstimate,budget}=window.ForgeAgents;
  const cap=.29632, raw=.144576+.151744;
  const low={name:"demo/one",daily_usd:.25}, high={name:"demo/two",daily_usd:cap};
  const rule={source:"manual",main:{model:"writer-b",input_per_million_usd:2},max_attempt_usd:cap};
  const cfg={mode:"live",model:"writer",input_per_million_usd:2,output_per_million_usd:10,
    agents:{main:{max_tokens:4096,input_per_million_usd:1}},model_routes:[rule],repositories:[low,high],
    daily_usd:.25,spent_usd:.25,repo_limits:{[high.name]:{spent_usd:cap}}};
  const quote=(repo,phase="first")=>routeEstimate(cfg,repo.name,"manual","standard",phase);
  for (const phase of ["first","repair"]) {
    const q=quote(high,phase);
    assert.deepEqual([q.route,q.matched_route,q.blocked,q.attempt_usd,q.matched_usd],[0,1,false,.244512,raw]);
    const description=window.ForgeAgents.describeRoute(q,String);
    assert.match(description,/超出已设每日预算.*改用角色默认模型/);
    assert.doesNotMatch(description,/超出本轮上限/);
  }
  assert.equal(budget(cfg).required,.244512);
  // Only a quote above the route cap can change the original decision.
  rule.max_attempt_usd=raw;
  assert.equal(quote(high).route,1);
  rule.max_attempt_usd=cap;
  cfg.daily_usd=cap-2**-54; // Even one step below the cap is a smaller configured budget.
  assert.equal(quote(high).route,0);
  cfg.daily_usd=cap;
  assert.equal(quote(low).route,0);
  assert.equal(quote(high).route,1); // Available balances never enter the quote.
  assert.equal(budget(cfg,low.name).required,.244512);
  assert.equal(budget(cfg,high.name).required,cap);
  assert.equal(budget(cfg).required,cap);
  cfg.repositories=[low];
  assert.equal(budget(cfg).required,.244512);

  // The same generic rule must yield separate review decisions without a
  // spurious warning on the lower-budget repository, in either input order.
  cfg.agents={main:{input_per_million_usd:.01,output_per_million_usd:.01},
    reviewer:{input_per_million_usd:1},
    specialists:[{name:"second",enabled:true,stage:"review",context_kib:48,max_tokens:4096}]};
  cfg.model_routes=[{source:"manual",reviewer:{model:"judge-b",input_per_million_usd:2},max_attempt_usd:cap}];
  for (const repositories of [[low,high],[high,low]]) {
    cfg.repositories=repositories;
    for (const phase of ["review_first","review_repair"]) {
      assert.equal(quote(low,phase).route,0);
      assert.equal(quote(high,phase).route,1);
    }
    const all=budget(cfg);
    assert.equal(all.review,cap);
    assert.equal(all.warning,"");
    assert.ok(budget(cfg,low.name).review<low.daily_usd);
  }
}
{
  const {routeEstimate}=window.ForgeAgents;
  const cap=.892416, step=2**-53;
  const rule={source:"manual",main:{model:"writer-b"}};
  const cfg={mode:"live",model:"writer",input_per_million_usd:2,output_per_million_usd:10,
    agents:{planner:{enabled:true},specialists:Array.from({length:5},(_,i)=>({
      name:"review-"+i,enabled:true,stage:"review",context_kib:32}))},model_routes:[rule]};
  for (const phase of ["first","repair"]) {
    const quote=limit=>{
      rule.max_attempt_usd=limit;
      return routeEstimate(cfg,"demo/checkout","manual","standard",phase);
    };
    delete rule.main.input_per_million_usd;
    assert.equal(quote(0).attempt_usd,cap+3*step);
    assert.equal(quote(cap).route,1);
    assert.equal(quote(cap).attempt_usd,cap);
    assert.equal(quote(cap-4*step).blocked,true);
    rule.main.input_per_million_usd=3;
    const fallback=quote(cap);
    assert.deepEqual([fallback.route,fallback.matched_route,fallback.blocked,fallback.attempt_usd],[0,1,false,cap]);
  }
}
console.log("Fixed daily limits, shared repository routes and compensated team prices verified");

{
  const {routeEstimate,budget}=window.ForgeAgents;
  const repo="demo/checkout", cache=new Map();
  const cfg={mode:"live",model:"writer",input_per_million_usd:2,output_per_million_usd:10,
    repositories:[{name:repo}],agents:{specialists:[
      {enabled:true,name:"Scope",stage:"plan",sources:["issue","ci"],when:"first"},
      {enabled:true,name:"Audit",stage:"review",sources:["goal"],input_per_million_usd:4}
    ]}};
  const quote=(source,phase="first")=>routeEstimate(cfg,repo,source,"standard",phase,cache);
  const bare=quote("manual").attempt_usd;
  const issue=quote("issue").attempt_usd, goal=quote("goal").attempt_usd;
  assert.ok(bare<issue && issue<goal);
  assert.equal(quote("issue","repair").attempt_usd,bare);
  assert.equal(quote("ci").attempt_usd,issue);
  assert.equal(quote("goal","repair").attempt_usd,goal);
  assert.equal(quote("unknown").attempt_usd,bare);
  assert.equal(quote("manual").attempt_usd,bare);
  assert.equal(quote("issue","review_first").attempt_usd,quote("manual","review_first").attempt_usd);
  assert.ok(quote("goal","review_repair").attempt_usd>quote("manual","review_repair").attempt_usd);
  assert.equal(budget(cfg).required,goal);
  assert.equal(budget(cfg,repo,"manual").required,bare);
  assert.equal(budget(cfg,repo,"issue").required,issue);
  cfg.model_routes=[{repo,main:{model:"writer-b"},max_attempt_usd:issue}];
  cache.clear();
  assert.equal(quote("goal").blocked,true);
  assert.equal(quote("issue").blocked,false);
  assert.equal(quote("manual").blocked,false);
  assert.equal(budget(cfg).required,goal);
}
console.log("Source-specific role reservations, shared routes, review and caps verified");
{
  const {budget,routeEstimate}=window.ForgeAgents;
  const a="team/checkout", b="team/catalog", c="team/stock";
  const cfg={mode:"live",model:"base",input_per_million_usd:2,output_per_million_usd:10,
    repositories:[{name:a},{name:b},{name:c}],agents:{specialists:[
      {enabled:true,stage:"review",repositories:[a,b],sources:["issue"],when:"first"},
      {enabled:true,stage:"plan",repositories:[b],sources:["goal"],when:"repair",input_per_million_usd:8}
    ]}};
  const cache=new Map();
  const quote=(repo,source="issue",phase="first")=>routeEstimate(cfg,repo,source,"standard",phase,cache);
  const base=quote(c).attempt_usd, audit=quote(a).attempt_usd, plan=quote(b,"goal","repair").attempt_usd;
  assert.ok(base<audit && audit<plan);
  assert.equal(quote(b).attempt_usd,audit);
  assert.equal(quote(c).attempt_usd,base);
  assert.equal(quote("team/new").attempt_usd,base);
  assert.equal(quote(a,"issue","repair").attempt_usd,base);
  assert.equal(quote(b,"goal").attempt_usd,base);
  assert.equal(quote(b,"legacy").attempt_usd,base);
  assert.equal(cache.size,3);
  assert.equal(budget(cfg).required,plan);
  assert.equal(budget(cfg,a).required,audit);
  assert.equal(budget(cfg,c).required,base);
  assert.equal(budget(cfg,b,"issue").required,audit);
  assert.equal(budget(cfg,b,"manual").required,base);
  const rule={source:"issue",reviewer:{model:"premium",input_per_million_usd:3},max_attempt_usd:audit};
  cfg.model_routes=[rule];
  cache.clear();
  for(const order of [[a,b,c],[c,b,a]]) {
    cfg.repositories=order.map(name=>({name}));
    assert.equal(quote(c).route,1);
    assert.equal(quote(a).matched_route,1);
    assert.equal(quote(a).route,0);
    assert.equal(quote(b).attempt_usd,audit);
    assert.equal(quote(c).route,1);
    assert.equal(budget(cfg).required,plan);
    assert.equal(budget(cfg,undefined,"issue").required,audit);
    assert.ok(budget(cfg,c).review<budget(cfg,b).review);
    assert.equal(budget(cfg).review,budget(cfg,a).review);
  }
  // Six slots have at most 64 price combinations per route, even when
  // many repositories share a role and additional sources are unknown.
  const names=Array.from({length:256},(_,i)=>"group/r"+i);
  cfg.repositories=names.map(name=>({name}));
  cfg.agents.specialists=Array.from({length:6},(_,i)=>({enabled:true,stage:"review",
    repositories:names.filter((_,j)=>j & (1<<i)),sources:i%2 ? ["issue","ci"] : undefined}));
  delete cfg.model_routes;
  cache.clear();
  for (const repo of names) for (const source of ["issue","ci","unknown"]) quote(repo,source);
  assert.equal(cache.size,64);
  assert.equal(budget(cfg).required,quote(names[63]).attempt_usd);
  assert.equal(budget(cfg,names[0]).required,base);
}
console.log("Repository-specific prices, shared routes and bounded team cache verified");
require("./test-token-data.cjs");
