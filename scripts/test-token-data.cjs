// Run directly with Node or from test-report-data.cjs. Use the same report
// projection as the browser, including its UTC and call-retention checks.
"use strict";
const assert=require("node:assert/strict");
global.window ??= {};
require("../internal/web/static/report-data.js");
require("../internal/web/static/token-data.js");
const {snapshotOf,day,date,malformed}=window.ForgeReportData;
const {analyze,bounds,dimensions,hasMetric,callMetric,callOrder,retained}=window.ForgeTokenData;

{
  const {traceTotals}=window.ForgeTokenData;
  const tag="snapshot-a", cost_usd=1e-18;
  const small={input:2,output:1,cost_usd};
  const large={input:5,output:3,cost_usd:12};
  const snapshot={planning:true,calls:[large]};
  const trace={input:7,output:4,cost_usd:12,calls:2,archived:1,archived_usage:small,
    tag,planning:true,partial:false};
  // Subtracting the two displayed charges would erase this receipt.
  assert.equal(trace.cost_usd-large.cost_usd,0);
  assert.deepEqual(traceTotals(snapshot,trace,tag),{
    period:{calls:2,input:7,output:4,cost_usd:12},
    retained:{calls:1,...large},archived:{calls:1,...small}
  });
  assert.equal(traceTotals({planning:true,calls:[small]},{...trace,archived_usage:large},tag).retained.cost_usd,cost_usd);
  for(const change of [{partial:true},{planning:false},{tag:"other"},{calls:3},{input:6,output:5},
    {cost_usd:11},{archived_usage:undefined}]) {
    assert.equal(traceTotals(snapshot,{...trace,...change},tag),undefined);
  }
  assert.equal(traceTotals(snapshot,{...trace,tag:""},""),undefined);
  assert.deepEqual(traceTotals(snapshot,{...large,tag,planning:true,partial:false,calls:1,archived:0},tag).archived,
    {calls:0,input:0,output:0,cost_usd:0});
}

const shop="Shop/App",lib="Sample/Lib",end="2028-03-02";
const report={view:"report",mode:"live",day:end,spent_usd:47,repositories:[shop,lib],tasks:[]};
const call=(time,input,output,cost,options={},cache={})=>({
  time,provider:"north",model:"shared",stage:"code",name:"A",status:"ok",cost_usd:cost,
  usage:{prompt_tokens:input,completion_tokens:output,...cache},...options
});
const task=(id,repo,...calls)=>({
  id,repo,created_at:"2028-01-01",updated_at:end,status:"failed",archived:true,attempt:2,
  cost_usd:calls.reduce((n,c)=>n+(c.status==="simulated"?0:c.cost_usd),0),agent_calls:calls
});
const plan=(c,estimated=false)=>({repo:shop,estimated,estimate_usd:99,call:{...c,stage:"goal",model:"planner"}});
const first="2028-03-01",south={provider:"south"};
const tasks=[
  task("one","shop/app",
    call("2028-02-29T20:00:00-04:00",120,30,.5,{stage:"plan"},{cache_read_tokens:40,cache_write_tokens:5}),
    call("2028-03-02T23:59:59.999999999Z",20,0,.25,{stage:"review",fallback:true,status:"failed"},{cache_read_tokens:0}),
    call("2028-03-03T00:10:00+02:00",0,0,.125,{estimated:true,status:"failed"}),
    call(first,999,100,.125,{status:"simulated",model:"fake"}),
    call("2028-03-01T00:30:00+01:00",8,2,.25,{fallback:true,status:"failed"}),
    call("2028-02-28T00:00:00Z",80,20,.5),
    call("2028-02-27T23:59:59Z",1000,25,.125)),
  task("two",lib,
    call(end,20,80,.25,south,{cache_read_tokens:15,cache_write_tokens:5}),
    call(first,0,15,.125,{...south,stage:"review"},{cache_read_tokens:1}),
    call(end,3,2,.125,{...south,stage:"review",fallback:true},{cache_read_tokens:2,cache_write_tokens:2}))
];
const planning_calls=[
  plan(call(first,60,40,.25,{},{cache_read_tokens:20,cache_write_tokens:20})),
  plan(call(end,0,0,.125,{status:"interrupted"}),true),
  plan(call("2028-02-29",0,8,.125)),
  plan(call(end,500,200,2,{status:"running"}))
];
const raw={...report,tasks,planning_calls},before=JSON.stringify(raw);
const s=snapshotOf(raw);
const month=bounds(s,"month");
const select=(snapshot,options)=>analyze(snapshot,{...month,...options});
const query=options=>select(s,options);
const reject=fn=>assert.throws(fn,error=>error===malformed);

const csv=(snapshot,options={})=>{
  const result=select(snapshot,options);
  const text=[...window.ForgeTokenData.callCSV(snapshot,result,options.sort || "total")].join("");
  assert.equal(text[0],"\uFEFF");
  const lines=text.slice(1).split("\r\n");
  assert.equal(lines.pop(),"");
  const headers=lines.shift().split(",");
  assert.equal(lines.length,result.total.calls);
  // The labels in this helper contain no CSV delimiters. Check quoted
  // labels separately against their exact encoded bytes below.
  return lines.map(line=>{
    const fields=line.split(",");
    assert.equal(fields.length,headers.length);
    return Object.fromEntries(headers.map((k,i)=>[k,fields[i]]));
  });
};
{
  const stamps=["03:00:01.1+01:00","02:00:01.100111111Z","02:00:01.100888888Z","01:00:01.1002-01:00"];
  const sample=snapshotOf({...report,tasks:[task("order",shop,...stamps.map(t=>call(end+"T"+t,4,1,.1)))]});
  const original=JSON.stringify(sample.calls);
  for(const sort of ["calls","input","cost","total"]) {
    assert.deepEqual(csv(sample,{sort}).map(c=>c.time),[2,3,1,0].map(i=>end+"T"+stamps[i]));
  }
  assert.equal(JSON.stringify(sample.calls),original);
  const rows=csv(s,{filters:{repo:shop},kind:"task",sort:"calls"});
  assert.equal(rows.length,3);
  assert.deepEqual(rows.map(c=>[c.task_id,c.day_utc,c.usage_reported,c.input_tokens,c.output_tokens,c.total_tokens,
    c.cache_status,c.cache_read_tokens,c.cache_write_tokens,c.cost_usd]),[
    ["one",end,"true","20","0","20","reported","0","0","0.25"],
    ["one",end,"false","","","","unknown","","","0.125"],
    ["one",first,"true","120","30","150","reported","40","5","0.5"]
  ]);
  assert.equal(rows[1].estimated,"true");
  const plans=csv(s,{kind:"planning"});
  assert.ok(plans.every(c=>c.source==="planning" && !c.task_id && !c.step));
  assert.equal(plans.find(c=>c.status==="interrupted").usage_reported,"false");
  assert.deepEqual(csv(s,{filters:{provider:"not-visible"}}),[]);
  assert.deepEqual(csv(snapshotOf({...raw,mode:"demo"})),[]);
  const dangerous=snapshotOf({...report,tasks:[task("csv",shop,call(end,2,0,1e-14,
    {name:'\u200b  =1+2,"A"\nB',stage:"+1",model:"＠x",provider:"\t-x",notes:"OMIT-ME"},
    {cache_read_tokens:3}))]});
  const encoded=[...window.ForgeTokenData.callCSV(dangerous,select(dangerous),"total")].join("");
  assert.ok(encoded.includes(",'+1,\"'\u200b  =1+2,\"\"A\"\"\nB\",'\t-x,'＠x,ok,task,"));
  assert.ok(encoded.endsWith(",invalid,,,1e-14\r\n"));
  assert.ok(!encoded.includes("OMIT-ME"));
  const many=snapshotOf({...report,tasks:Array.from({length:9},(_,i)=>task("t"+i,shop,...Array(90).fill(call(end,1,2,.1))))});
  assert.equal(csv(many).length,810);
}

// A detail is one task, even when the dashboard knows about other tasks,
// attempts and independent plans. Use the same receipts as the Token page.
{
  const {taskTotals}=window.ForgeTokenData;
  const detail={...tasks[0],pending_calls:[{estimate_usd:99}]};
  const {retained:m,capped,omitted,mismatch}=taskTotals(detail,raw);
  assert.deepEqual(m,analyze(s,{...bounds(s,"all"),filters:{task:detail.id}}).total);
  assert.deepEqual([m.calls,m.reported,m.missing,m.estimated,m.failed,m.cacheReported,m.cost],[6,5,1,1,3,2,1.75]);
  assert.deepEqual([capped,omitted,mismatch],[false,0,false]);
  assert.equal(taskTotals(detail,{...raw,mode:"demo"}),undefined);
  assert.equal(taskTotals(task("sim",shop,call(end,10,20,1,{status:"simulated"})),raw),undefined);
  const empty={...task("old",shop),agent_calls:undefined};
  assert.equal(taskTotals(empty,raw),undefined);
  const old=taskTotals({...empty,cost_usd:1e-12},raw);
  assert.deepEqual([old.retained.calls,old.retained.total,old.retained.cost,old.mismatch],[0,0,0,true]);
  const hidden=call(first,200,0,.1,{stage:"",provider:"内容已隐藏",name:"内容已隐藏",model:"内容已隐藏"});
  const full=taskTotals({...task("full",shop,...Array(100).fill(hidden)),cost_usd:10},raw);
  assert.deepEqual([full.capped,full.mismatch,full.retained.input,full.retained.cacheReported],[true,false,20000,0]);
  const later=task("later",shop,hidden,call("2028-03-03",10,1,.2),call("",7,2,.1));
  const partial=taskTotals(later,raw);
  assert.deepEqual([partial.omitted,partial.mismatch,partial.retained.cost],[2,true,.1]);
  assert.equal(taskTotals(later,{...raw,day:"2028-03-03"}).omitted,1);
  reject(()=>taskTotals(task("bad",shop,call(first,-1,2,0)),raw));
  reject(()=>taskTotals(task("overflow",shop,hidden,call(first,Number.MAX_SAFE_INTEGER,0,0)),raw));
}

// Compare both public projections using the same receipts, including an
// explicit zero cache read, an invalid split and an interrupted plan.
{
  const {usageSnapshotOf}=window.ForgeReportData;
  const fixture=require("./usage-fixture.cjs");
  const wire=JSON.parse(JSON.stringify(fixture(raw)));
  const compact=usageSnapshotOf(wire);
  for (const key of ["end","month","demo","planning","planningAtCap","repos","providers","models",
                     "agents","ledger","calls","issues"]) assert.deepEqual(compact[key],s[key],key);
  for (const group of [...dimensions,"task"]) {
    for (const kind of ["all","task","planning","missing","fallback","failed"]) {
      assert.deepEqual(select(compact,{group,kind}),query({group,kind}));
    }
  }
  const zero=wire.tasks[0].agent_calls[1];
  assert.equal(zero.read,0);
  assert.ok(!Object.hasOwn(zero,"write"));
  assert.equal(usageSnapshotOf(fixture(report)).planning,false);
  assert.equal(usageSnapshotOf(fixture({...report,planning_calls:[]})).planning,true);
  reject(()=>snapshotOf(wire));
  reject(()=>usageSnapshotOf(raw));
  for (const mutate of [
    r=>delete r.labels, r=>delete r.labels[0].stage, r=>r.labels[0].model=null,
    r=>delete r.repo_limits, r=>delete r.tasks[0].agent_calls, r=>delete r.tasks[0].created_at,
    r=>r.planning_calls[0].call.label=0, r=>delete r.planning_calls[0].call.label,
    r=>delete r.tasks[0].agent_calls[0].input, r=>r.tasks[0].agent_calls[0].output=-1,
    ...[-1,.3,"0",null,wire.labels.length].map(index=>r=>r.tasks[0].agent_calls[0].label=index)
  ]) {
    const bad=structuredClone(wire);
    mutate(bad);
    reject(()=>usageSnapshotOf(bad));
  }
}

// The control plane's accounting day anchors every range. Calls use the
// completion timestamp, independently of the archived task's creation date.
for (const [period,start] of [["today",end],["week","2028-02-25"],["month",first],
  ["30","2028-02-02"],["all","2028-02-27"]]) {
  assert.deepEqual(bounds(s,period),{start:day(start),end:day(end)});
}
assert.deepEqual(bounds(s,"custom","2028-02-29",first),{start:day(first)-1,end:day(first)});
assert.deepEqual(bounds(s,"custom",end,end),bounds(s,"today"));
assert.deepEqual(bounds(snapshotOf(report),"all"),bounds(s,"today"));
for (const [from,to] of [["",end],["2028-02-30",end],["2027-02-29",end],[end,first],
  [first,"2028-03-03"],[first,"not-a-date"],[first,end+"T00:00:00Z"]]) {
  assert.equal(bounds(s,"custom",from,to),null);
}
assert.equal(bounds(s,"unknown"),null);

const result=query();
assert.deepEqual(result.total,{
  calls:8,reported:6,missing:2,input:223,output:167,total:390,read:75,write:30,
  cacheReported:4,invalidCache:2,estimated:2,estimatedCallTokens:0,fallback:2,failed:3,cost:1.75
});
assert.deepEqual(result.previous,{
  calls:3,reported:3,missing:0,input:88,output:30,total:118,read:0,write:0,
  cacheReported:0,invalidCache:0,estimated:0,estimatedCallTokens:0,fallback:1,failed:1,cost:.875
});
assert.deepEqual([result.simulated,result.incomplete,result.span,result.width],[1,false,2,1]);
assert.deepEqual(result.bins.map(b=>[date(b.start),date(b.end),b.total]),[[first,first,265],[end,end,125]]);
assert.equal(query(bounds(s,"today")).previous.total,265);
assert.equal(query(bounds(s,"all")).previous.calls,0);
assert.equal(query(bounds(s,"custom","2028-02-29","2028-02-29")).total.total,18);
// Compare Mar 1–2 with Feb 28–29 UTC. The same name belongs to four
// different stages, including an independently retained planning stream.
{
  assert.ok(!Object.hasOwn(result,"roles"));
  const {roles,...unchanged}=query({compareRoles:true});
  assert.deepEqual(unchanged,result);
  assert.deepEqual(window.ForgeTokenData.roleTotals(s,month),roles);
  for(const kind of ["failed","planning","missing","task"]) {
    const filtered={...month,kind,meter:"measured",filters:{repo:tasks[0].repo}};
    assert.deepEqual(window.ForgeTokenData.roleTotals(s,filtered),query({...filtered,compareRoles:true}).roles);
  }
  assert.throws(()=>window.ForgeTokenData.roleTotals(s,{...month,kind:"unknown"}));
  const key=stage=>JSON.stringify([stage,"A"]);
  const byStage=stage=>roles.find(r=>r.key===key(stage));
  assert.equal(roles.length,4);
  for (const [stage,name] of [["plan","规划"],["review","审查"],["code","编码"],["goal","目标规划"]]) {
    const role=byStage(stage);
    assert.equal(role.name,name+" / A");
    assert.deepEqual(Object.keys(role).sort(),["current","key","name","previous"]);
    for (const side of [role.current,role.previous]) assert.deepEqual(Object.keys(side).sort(),Object.keys(result.total).sort());
  }
  for (const field of Object.keys(result.total)) {
    assert.equal(roles.reduce((n,r)=>n+r.current[field],0),result.total[field],field);
    assert.equal(roles.reduce((n,r)=>n+r.previous[field],0),result.previous[field],field);
  }
  const compare=options=>query({...options,compareRoles:true}).roles;
  const goal=byStage("goal");
  assert.deepEqual(compare({kind:"planning"}),[goal]);
  assert.deepEqual([goal.current.total,goal.current.missing,goal.current.estimated,goal.current.cost,
    goal.previous.total,goal.previous.cost],[100,1,1,.375,8,.125]);
  const tasksOnly=compare({kind:"task",meter:"measured",filters:{repo:shop,provider:"north"}});
  const empty=select(snapshotOf(report)).total;
  assert.equal(tasksOnly.length,3);
  assert.deepEqual(tasksOnly.find(r=>r.key===key("plan")).previous,empty);
  const code=tasksOnly.find(r=>r.key===key("code"));
  assert.deepEqual(code.current,empty);
  assert.deepEqual([code.previous.total,code.previous.cost,code.previous.fallback],[110,.75,1]);
  const filtered=compare({kind:"failed",meter:"estimated",filters:{agent:key("code")}});
  assert.equal(filtered.length,1);
  const [missing]=filtered;
  assert.deepEqual([missing.current.total,missing.current.missing,missing.current.cost],[0,1,.125]);
  assert.deepEqual(select(snapshotOf({...raw,mode:"demo"}),{compareRoles:true}).roles,[]);
  const partial=snapshotOf({...raw,planning_at_cap:true});
  const capped=select(partial,{compareRoles:true});
  assert.ok(capped.incomplete);
  assert.deepEqual(capped.roles,roles);
  assert.equal(select(partial,{compareRoles:true,kind:"task"}).incomplete,false);
  const omitted=snapshotOf({...raw,tasks:[...tasks,task("undated",lib,call("",500,100,3))]});
  const valid=select(omitted,{compareRoles:true});
  assert.ok(valid.incomplete);
  assert.deepEqual(valid.roles,roles);
  assert.equal(select(omitted,{compareRoles:true,filters:{repo:shop}}).incomplete,false);
}
// Valid cache counters are already included in input. Invalid cache detail
// must not erase reported input/output, or be counted as cache coverage.
for (const rows of [result.ranked,result.bins]) {
  for (const key of Object.keys(result.total)) {
    assert.equal(rows.reduce((n,row)=>n+row[key],0),result.total[key],key);
  }
}
const long=query({start:s.end-63});
assert.deepEqual([long.span,long.width,long.bins.length],[64,3,22]);
assert.equal(long.bins[0].start,long.start);
assert.equal(long.bins[0].calls,0);
assert.equal(long.bins.at(-1).start,s.end);
assert.equal(long.bins.at(-1).end,s.end);
assert.equal(long.bins.at(-1).total,125);
assert.equal(long.bins.reduce((sum,row)=>sum+row.total,0),1533);
for (let i=1;i<long.bins.length;i++) assert.equal(long.bins[i].start,long.bins[i-1].end+1);

assert.deepEqual(dimensions,["repo","provider","model","agent"]);
const rows=(group,sort)=>query({group,sort}).ranked;
const models=sort=>rows("model",sort).map(r=>r.name);
const northModel="north / shared",southModel="south / shared",planner="north / planner";
assert.deepEqual(models("total"),[northModel,southModel,planner]);
assert.deepEqual(models("calls"),[northModel,southModel,planner]);
assert.deepEqual(models("input"),[northModel,planner,southModel]);
assert.deepEqual(models("read"),[northModel,planner,southModel]);
assert.deepEqual(models("output"),[southModel,planner,northModel]);
// A large unmetered cache split must not outrank a confirmed zero.
// Keep the old total/calls tie-breakers within the unavailable group.
const cacheGaps=snapshotOf({...report,tasks:[task("ranking",shop,
  call(end,2000,5,.2,{model:"unreported"}),
  call(end,20,5,.1,{model:"positive"},{cache_read_tokens:10}),
  call(end,20,5,.1,{model:"zero"},{cache_read_tokens:0}),
  call(end,500,5,.1,{model:"invalid"},{cache_read_tokens:999}),
  call(end,0,0,.1,{model:"unknown"}),call(end,0,0,.1,{model:"unknown"}),
  call(end,0,5,.1,{model:"output-only"})
)]});
const namesBy=sort=>analyze(cacheGaps,{...bounds(cacheGaps,"today"),sort}).ranked.map(r=>JSON.parse(r.key)[1]);
assert.deepEqual(namesBy("read"),["positive","zero","unreported","invalid","output-only","unknown"]);
assert.equal(namesBy("total")[0],"unreported");
assert.equal(namesBy("calls")[0],"unknown");
assert.equal(namesBy("input").at(-2),"output-only");
assert.equal(namesBy("input").at(-1),"unknown");
{
  const mix=snapshotOf({...report,tasks:[task("metrics",shop,
    call(end+"T09:00:00Z",100,1,.25,{name:"large"}),
    call(end+"T08:00:00Z",20,0,.50,{name:"read"},{cache_read_tokens:15,cache_write_tokens:0}),
    call(end+"T07:00:00Z",20,30,.50,{name:"write"},{cache_read_tokens:0,cache_write_tokens:12}),
    call(end+"T10:00:00Z",0,0,1,{name:"missing",estimated:true,status:"failed"}),
    call(end+"T11:00:00Z",0,15,0,{name:"only-output"}),
    call(end+"T06:00:00Z",40,5,.125,{name:"invalid"},{cache_write_tokens:41})
  )]});
  const list=sort=>analyze(mix,{...bounds(mix,"today"),group:"agent",sort}).ranked;
  const writes=list("write");
  assert.deepEqual(writes.slice(0,2).map(r=>r.write),[12,0]);
  assert.deepEqual(writes.map(r=>hasMetric(r,"write")),[true,true,false,false,false,false]);
  const single=analyze(mix,{...bounds(mix,"today"),group:"model",sort:"write"}).ranked[0];
  const names=rows=>rows.map(c=>JSON.parse(c.agent)[1]);
  const order=field=>names(single.rows.sort(callOrder(field)));
  assert.deepEqual(order("write"),["write","read","only-output","missing","large","invalid"]);
  assert.deepEqual(single.rows.map(c=>callMetric(c,"write")),[12,0,null,null,null,null]);
  assert.deepEqual(order("read").slice(0,2),["read","write"]);
  assert.deepEqual(order("input"),["large","invalid","read","write","only-output","missing"]);
  assert.deepEqual(order("output"),["write","only-output","invalid","large","read","missing"]);
  assert.deepEqual(order("calls"),["only-output","missing","large","read","write","invalid"]);
  assert.deepEqual(order("cost"),["missing","read","write","large","invalid","only-output"]);
  assert.deepEqual(order("total"),["large","write","invalid","read","only-output","missing"]);
  assert.deepEqual(names(mix.calls),["large","read","write","missing","only-output","invalid"]);
}
// Match Usage.CacheReported even if an older report explicitly includes
// a zero alongside output only. A split requires positive input.
const outputOnly=snapshotOf({...report,tasks:[task("output",shop,
  call(end,0,5,.1,{},{cache_read_tokens:0,cache_write_tokens:0})
)]});
const outputTotals=analyze(outputOnly,bounds(outputOnly,"today")).total;
assert.deepEqual([outputTotals.total,outputTotals.reported,outputTotals.cacheReported],[5,1,0]);
assert.deepEqual(rows("provider").map(r=>[r.name,r.total]),[["north",270],["south",120]]);
assert.deepEqual(rows("repo").map(r=>[r.key,r.total]),[[shop,270],[lib,120]]);
assert.deepEqual(rows("task").map(r=>[r.key,r.total]),[["one",170],["two",120],[null,100]]);
assert.deepEqual(JSON.parse(rows("agent","calls")[0].key),["review","A"]);
assert.deepEqual(Object.fromEntries(rows("agent").map(r=>[JSON.parse(r.key)[0],r.total])),
  {plan:150,code:100,goal:100,review:40});
for (const group of [...dimensions,"task"]) {
  for (const row of rows(group)) {
    assert.equal(row.rows.length,row.calls);
    assert.ok(row.rows.every(c=>c[group]===row.key && c.day>=month.start && c.status!=="simulated"));
  }
}
const filtered=query({filters:{repo:shop,provider:"north",model:JSON.stringify(["north","shared"]),agent:JSON.stringify(["review","A"])}});
assert.deepEqual([filtered.total.calls,filtered.total.total,filtered.total.cacheReported,filtered.previous.calls],[1,20,1,0]);
assert.equal(query({filters:{repo:shop,provider:"south"}}).ranked.length,0);
assert.equal(query({filters:{repo:lib}}).previous.calls,0);
for (const [kind,calls,total,previous] of [
  ["task",6,290,110],["planning",2,100,8],["failed",3,20,10],["fallback",2,25,10],["missing",2,0,0]
]) {
  const q=query({kind});
  assert.deepEqual([q.total.calls,q.total.total,q.previous.total,q.simulated],[calls,total,previous,0],kind);
}
assert.equal(query({kind:"missing"}).total.cost,.25);
assert.equal(query({kind:"planning"}).total.cost,.375);
assert.equal(JSON.stringify(raw),before);

// Planning visibility comes from the report envelope, never a task's
// planning stage. Only settled receipts are counted, without their quote.
const limited=snapshotOf({...report,tasks});
assert.equal(limited.planning,false);
assert.equal(select(limited,{kind:"planning"}).total.calls,0);
assert.equal(select(limited).total.total,290);
assert.ok(snapshotOf({...report,planning_calls:[]}).planning);
const demo=snapshotOf({...raw,mode:"demo"});
// A reauthorized trend drill-down can only narrow the retained snapshot.
// March 2 includes two failed task calls and one interrupted plan here.
const scope={from:end,to:end,repo:"shop/APP",kind:"task",planning:true};
const traced=retained(s,scope);
assert.deepEqual([...traced.repos.values()],[shop]);
assert.deepEqual([...traced.models.values()],[northModel]);
assert.deepEqual([...traced.providers.keys()],["north"]);
assert.equal(traced.calls.length,2);
assert.equal(select(traced,{kind:"failed"}).total.calls,2);
assert.equal(select(traced,{kind:"missing"}).total.calls,1);
assert.equal(select(traced,{kind:"planning"}).total.calls,0);
assert.equal(select(traced).previous.calls,0);
const justPlans=retained(s,{...scope,kind:"planning"});
assert.equal(select(justPlans,{kind:"failed"}).total.cost,.125);
assert.equal(select(justPlans,{kind:"task"}).total.calls,0);
// The cost peak may come from a failed call with no token counts. Keep it
// visible ahead of the six token-bearing models on the first ranking page.
{
  const work=Array.from({length:6},(_,i)=>task("work-"+i,shop,
    call(end,(i+1)*1000,40,.125,{model:"writer-"+i,cache_read_usd:.01},{cache_read_tokens:500})));
  const paid=call(end,0,0,12,{model:"lost",status:"failed",estimated:true});
  const source={...report,tasks:[...work,task("lost",shop,paid),task("other",lib,paid)],
    planning_calls:[plan({...paid,status:"interrupted"},true)]};
  const compact=window.ForgeReportData.usageSnapshotOf(require("./usage-fixture.cjs")(source));
  const scoped=retained(compact,scope);
  const byCost=select(scoped,{sort:"cost"});
  // Only the full report carries cache charge components. They are already
  // included in each receipt's cost and must not change the ranked totals.
  const groups=result=>result.ranked.map(({rows,...metrics})=>metrics);
  assert.deepEqual(groups(byCost),groups(select(retained(snapshotOf(source),scope),{sort:"cost"})));
  assert.deepEqual(byCost.total,select(scoped).total);
  assert.deepEqual([byCost.total.calls,byCost.total.total,byCost.total.cost],[7,21240,12.75]);
  assert.deepEqual(byCost.ranked.map(r=>JSON.parse(r.key)[1]),
    ["lost","writer-5","writer-4","writer-3","writer-2","writer-1","writer-0"]);
  const top=byCost.ranked[0];
  assert.deepEqual([top.cost,top.missing,top.estimated,top.failed],[12,1,1,1]);
  assert.ok(hasMetric(top,"cost") && !hasMetric(top,"total"));
  assert.equal(select(scoped).ranked[6].key,top.key);
  assert.equal(select(scoped,{sort:"cost",meter:"measured"}).total.cost,.75);
  assert.equal(select(scoped,{sort:"cost",kind:"failed"}).total.cost,12);
  assert.equal(select(retained(compact,{...scope,kind:"planning"}),{sort:"cost"}).total.cost,12);

  // A settled zero is a valid cost, including an unmetered rejection.
  const zero=snapshotOf({...report,tasks:[task("free",shop,call(end,10,5,0))],
    planning_calls:[plan(call(end,0,0,0,{status:"failed"}))]});
  const free=select(zero,{sort:"cost",group:"task"});
  assert.deepEqual(free.ranked.map(r=>[r.key,r.cost,hasMetric(r,"cost")]),[["free",0,true],[null,0,true]]);
  assert.equal(free.total.cost,0);
}
assert.equal(retained(s,{...scope,kind:"all",repo:""}).calls.length,5);
assert.equal(retained(s,{...scope,from:first,to:first}).calls.length,1);
assert.equal(retained(s,{...scope,from:"2028-02-29",to:"2028-02-29"}).calls.length,1);
assert.equal(retained(limited,scope).calls.length,2);
for(const bad of [{repo:"other/repo"},{kind:"unknown"},{to:"2028-03-03"},{from:"2028-02-31"},{to:first}])
  assert.equal(retained(s,{...scope,...bad}),null);
assert.equal(retained(demo,scope),null);
assert.equal(retained(limited,{...scope,kind:"planning"}),null);
assert.equal(retained(limited,{...scope,kind:"all"}),null);
assert.equal(retained(s,{...scope,kind:"all",planning:false}),null);
assert.equal(query({kind:"failed"}).total.calls,3);
assert.equal(JSON.stringify(raw),before);
assert.equal(demo.planning,false);
assert.deepEqual([select(demo).simulated,select(demo).total.calls,select(demo).previous.calls],[7,0,0]);
assert.equal(select(demo).ranked.length,0);
const basic=call(end,1,2,0);
const estimates=snapshotOf({...report,tasks:[task("actual",shop,basic)],
  planning_calls:[plan(call(first,10848,4096,.4),true),plan(call(first,0,0,.2),true)]});
assert.equal(select(estimates).total.estimatedCallTokens,14944);
assert.equal(select(estimates,{meter:"measured"}).total.total,3);
assert.equal(select(estimates,{meter:"measured",kind:"planning"}).total.calls,0);
assert.equal(select(estimates,{meter:"estimated"}).total.calls,2);
assert.equal(select(estimates,{meter:"estimated"}).total.total,14944);
assert.equal(select(estimates,{meter:"estimated",kind:"missing"}).total.calls,1);
reject(()=>select(estimates,{meter:"unknown"}));
const runningAtCap=snapshotOf({...report,planning_at_cap:true,planning_calls:Array(63).fill(plan(basic))});
assert.equal(select(runningAtCap).incomplete,true);
assert.equal(select(runningAtCap,{kind:"fallback"}).incomplete,false);
assert.equal(select(snapshotOf({...report,planning_at_cap:true})).incomplete,false);
reject(()=>snapshotOf({...report,planning_at_cap:"true"}));
for (const count of [99,100]) {
  const sample=snapshotOf({...report,tasks:[task("cap",shop,...Array(count).fill(basic))]});
  assert.equal(select(sample).total.total,count*3);
  assert.equal(select(sample).incomplete,count===100);
  assert.equal(select(sample,{kind:"planning"}).incomplete,false);
  assert.equal(select(sample,{filters:{repo:lib}}).incomplete,false);
}
for (const count of [63,64]) {
  const sample=snapshotOf({...report,planning_calls:Array(count).fill(plan(basic))});
  assert.equal(select(sample).total.calls,count);
  assert.equal(select(sample).incomplete,count===64);
  assert.equal(select(sample,{kind:"task"}).incomplete,false);
}
const incompletePlan=snapshotOf({...report,tasks:[],planning_calls:[plan({...basic,time:"2028-03-03"})]});
assert.equal(select(incompletePlan,{kind:"task"}).incomplete,false);
assert.equal(select(incompletePlan,{kind:"planning"}).incomplete,true);

// Independent goal planning and the task planner can share the same name.
// A role filter limits which history can affect the two periods compared.
const roles={code:"开发",plan:"规划",review:"审查",goal:"规划"};
const pair=stage=>[call(first,80,20,.125,{stage,name:roles[stage]}),
  call(end,160,40,.25,{stage,name:roles[stage]})];
const taskStages=["code","plan","review"], workCalls=taskStages.flatMap(pair);
const drafts=pair("goal").map(c=>plan(c));
const byRole=(s,stage,repo=shop,kind="all")=>analyze(s,{...bounds(s,"today"),kind,
  filters:{repo,agent:JSON.stringify([stage,roles[stage]])}});
const fullPlans=snapshotOf({...report,tasks:[task("work",shop,...workCalls)],
  planning_calls:Array(32).fill(drafts).flat()});
assert.equal(select(fullPlans).incomplete,true);
assert.equal(byRole(fullPlans,"goal").incomplete,true);
for(const stage of taskStages) {
  const a=byRole(fullPlans,stage);
  assert.deepEqual([a.previous.total,a.total.total,a.total.cost],[100,200,.25]);
  assert.equal(a.incomplete,false,"unrelated goal history suppressed comparison for "+stage);
  assert.deepEqual(a,byRole(fullPlans,stage,shop,"task"));
}
const fullTask=snapshotOf({...report,tasks:[task("full",shop,...Array(50).fill(pair("plan")).flat())],
  planning_calls:drafts});
assert.equal(byRole(fullTask,"plan").incomplete,true);
assert.equal(byRole(fullTask,"goal").incomplete,false);
assert.deepEqual(byRole(fullTask,"goal"),byRole(fullTask,"goal",shop,"planning"));

// Omit a zero-cost entry in each source, in opposite repositories. There
// is no cost mismatch to mask an incorrect source or repository check.
const omitted={...basic,time:"2028-03-03",name:roles.code};
const gaps=snapshotOf({...report,tasks:[task("shop",shop,...workCalls),task("lib",lib,...workCalls,omitted)],
  planning_calls:[...drafts,...drafts.map(p=>({...p,repo:lib})),plan({...omitted,name:roles.goal})]});
for(const [repo,taskGap,goalGap] of [[shop,false,true],[lib,true,false]]) {
  assert.equal(select(gaps,{filters:{repo}}).incomplete,true);
  assert.equal(byRole(gaps,"code",repo).incomplete,taskGap,repo+" task coverage");
  assert.equal(byRole(gaps,"goal",repo).incomplete,goalGap,repo+" goal coverage");
}
assert.equal(byRole(gaps,"code",shop,"planning").incomplete,false);
assert.equal(byRole(gaps,"goal",lib,"task").incomplete,false);
for (const partial of [
  task("gap",shop,basic,{...basic,time:first+"T11:00:00"}),
  task("future",shop,basic,{...basic,time:"2028-03-03"}),
  {...task("cost",shop,basic),cost_usd:1}
]) {
  const sample=select(snapshotOf({...report,tasks:[partial]}));
  assert.deepEqual([sample.incomplete,sample.total.reported,sample.total.missing],[true,1,0]);
}
for (const options of [{group:"stage"},{kind:"unknown"},{sort:"cost_usd"},{sort:"unknown"},{start:s.end+1},
  {end:s.end+1},{start:NaN},{end:1.5}]) reject(()=>query(options));
for (const invalid of [call(end,-1,0,0),call(end,2.5,1,0),call(end,1,Number.MAX_SAFE_INTEGER+1,0)]) {
  reject(()=>snapshotOf({...report,tasks:[task("invalid",shop,invalid)]}));
}
const overflow=snapshotOf({...report,tasks:[task("overflow",shop,call(end,Number.MAX_SAFE_INTEGER,0,0),basic)]});
reject(()=>select(overflow));
console.log("Token totals, UTC comparisons, cache coverage, filters, ranking and retention limits verified");
require("./test-token-history-data.cjs");

// A goal is a lifetime projection of ordered tasks, not a filtered daily
// ledger. A step can have no calls or cost more than its retained tail.
async function checkGoalUsage() {
  const {goalUsageSnapshotOf,usageSnapshotOf,readGoalUsage,readUsage}=window.ForgeReportData;
  const id="abcdef0123456789", other="0123456789abcdef";
  const ids=["ff00000000000001","1100000000000002","9900000000000003"];
  const wire=require("./usage-fixture.cjs")({...report,repositories:[shop],tasks:[
    task(ids[0],shop,call(end,6,4,.1,{stage:"plan"},{cache_read_tokens:0})),
    {...task(ids[1],shop),status:"queued"},
    {...task(ids[2],shop,call(first,9,2,.05,{stage:"review",review_rejected:true})),cost_usd:.2}
  ]});
  const goal={view:"goal_usage",goal_id:id,mode:"live",day:end,repo:shop,step_count:3,cost_usd:.1+.2,
    labels:wire.labels,tasks:wire.tasks};
  const original=structuredClone(goal), scope=goalUsageSnapshotOf(goal,id);
  const receipts=csv(scope,{group:"task",sort:"calls"}).sort((a,b)=>a.step-b.step);
  assert.deepEqual(receipts.map(c=>[c.goal_id,c.task_id,c.step,c.review_rejection_recorded]),
    [[id,ids[0],"1","false"],[id,ids[2],"3","true"]]);
  assert.deepEqual(scope.goal,{id,repo:shop,step_count:3,cost_usd:.1+.2});
  assert.deepEqual([...scope.steps],ids.map((key,i)=>[key,i+1]));
  const ledger=window.ForgeTokenData.goalTotals(scope);
  assert.deepEqual(ledger.steps.map(({step,task,cost_usd,retained:m})=>[step,task,cost_usd,m.calls,m.cost,m.total]),
    [[1,ids[0],.1,1,.1,10],[2,ids[1],0,0,0,0],[3,ids[2],.2,1,.05,11]]);
  assert.deepEqual([ledger.retained.calls,ledger.retained.total,ledger.retained.cost],[2,21,.1+.05]);
  assert.deepEqual(scope.repos,new Map([[shop.toLowerCase(),shop]]));
  assert.deepEqual(scope.ledger,new Map());
  assert.deepEqual([scope.planning,scope.planningAtCap],[false,false]);
  assert.deepEqual(scope.calls,usageSnapshotOf(wire).calls);
  assert.equal(scope.calls[0].cacheReported,true);
  assert.equal(scope.calls[1].rejected,true);
  assert.equal(select(scope,{group:"task"}).incomplete,true);
  // The third step lost receipts. Keep its warning on the whole goal and
  // when selected, but do not suppress the first step's comparisons.
  for(const [i,task] of ids.entries()) {
    const filters={task}, result=select(scope,{filters,compareRoles:true});
    assert.equal(result.incomplete,i===2);
    assert.equal(result.total.total,[10,0,11][i]);
    assert.equal(result.total.cost,[.1,0,.05][i]);
    assert.deepEqual(result.roles,window.ForgeTokenData.roleTotals(scope,{...month,filters}));
    assert.deepEqual(csv(scope,{filters}).map(c=>[c.task_id,c.step]),i===1?[]:[[task,String(i+1)]]);
  }
  for(const task of [null,undefined,"",id,other,1]) {
    reject(()=>select(scope,{filters:{task}}));
    reject(()=>window.ForgeTokenData.roleTotals(scope,{...month,filters:{task}}));
  }
  const named=structuredClone(goal);
  named.tasks[0].milestone=named.tasks[2].milestone="__proto__";
  named.tasks[1].milestone="茶".repeat(40);
  const milestoneView=goalUsageSnapshotOf(named,id);
  const milestoneTotals=window.ForgeTokenData.goalTotals(milestoneView);
  assert.deepEqual(milestoneTotals.milestones.map(({name,steps,cost_usd,retained:m})=>
    [name,steps,cost_usd,m.calls,m.total,m.cost]),[
    ["__proto__",[1,3],.1+.2,2,21,.1+.05],["茶".repeat(40),[2],0,0,0,0]
  ]);
  assert.deepEqual(milestoneTotals.steps,ledger.steps);
  const group={milestone:"__proto__"};
  assert.equal(select(milestoneView,{filters:group}).incomplete,true);
  assert.equal(select(milestoneView,{filters:{milestone:named.tasks[1].milestone}}).incomplete,false);
  assert.deepEqual(csv(milestoneView,{filters:group,group:"task",sort:"calls"}).sort((a,b)=>a.step-b.step),receipts);
  assert.equal(select(milestoneView,{filters:group,meter:"measured",kind:"failed"}).total.calls,0);
  assert.deepEqual(select(milestoneView,{filters:{...group,agent:scope.calls[0].agent}}).total,ledger.steps[0].retained);
  assert.deepEqual(select(milestoneView,{filters:group,compareRoles:true}).roles,
    window.ForgeTokenData.roleTotals(milestoneView,{...month,filters:group}));
  for(const filters of [ {milestone:""}, {milestone:"missing"}, {milestone:null}, {...group,task:ids[0]} ]) {
    reject(()=>select(milestoneView,{filters}));
    reject(()=>window.ForgeTokenData.roleTotals(milestoneView,{...month,filters}));
  }
  reject(()=>select(scope,{filters:group}));
  for(const invalid of [null,0,[],{},true,"","   ","label\ntext","🎯".repeat(41)]) {
    const bad=structuredClone(named);
    bad.tasks[0].milestone=invalid;
    reject(()=>goalUsageSnapshotOf(bad,id));
  }
  const older={...named,tasks:named.tasks.map(t=>({...t,agent_calls:[]}))};
  const noCalls=window.ForgeTokenData.goalTotals(goalUsageSnapshotOf(older,id));
  assert.equal(noCalls.milestones[0].cost_usd,.1+.2);
  assert.equal(noCalls.milestones[0].retained.calls,0);
  // Model prices per million, each step has three settled calls. Direct
  // addition at the goal level changes the sixth decimal of the display.
  const charge=(48001*400.5+1860*1201.5)/1e6;
  const many=Array.from({length:23},(_,i)=>task(i.toString(16).padStart(16,"0"),shop,
    ...["plan","code","review"].map(stage=>call(end,48001,1860,charge,{stage}))));
  const compact=require("./usage-fixture.cjs")({...report,repositories:[shop],tasks:many});
  const oldSum=many.reduce((sum,t)=>sum+t.cost_usd,0);
  const corrected=1480.6841444999998;
  const long={...goal,step_count:many.length,cost_usd:oldSum,labels:compact.labels,tasks:compact.tasks};
  const {usd,costMismatch}=window.ForgeReportData;
  assert.equal(usd(oldSum,69),"$1,480.684144");
  for(const snapshot of [long,{...long,settled_cost_usd:corrected}]) {
    const data=goalUsageSnapshotOf(snapshot,id), {retained}=window.ForgeTokenData.goalTotals(data);
    assert.deepEqual(data.issues,[]);
    assert.equal(retained.calls,69);
    assert.equal(data.goal.cost_usd,corrected);
    assert.equal(usd(retained.cost,69),"$1,480.684145");
    assert.equal(costMismatch(data.goal.cost_usd,retained.cost,69),false);
  }
  for(const n of [null,"",oldSum,corrected+1e-6,corrected-1e-6]) {
    reject(()=>goalUsageSnapshotOf({...long,settled_cost_usd:n},id));
  }
  reject(()=>goalUsageSnapshotOf({...long,settled_cost_usd:corrected,cost_usd:corrected},id));
  assert.deepEqual(goal,original);
  const idle={...goal,mode:"demo",tasks:[goal.tasks[1]],labels:[],step_count:1,cost_usd:0};
  assert.equal(goalUsageSnapshotOf(idle,id).steps.get(ids[1]),1);
  reject(()=>usageSnapshotOf(goal));
  reject(()=>goalUsageSnapshotOf(wire,id));
  reject(()=>goalUsageSnapshotOf(goal,other));
  for (const mutate of [
    r=>r.view="usage", r=>r.step_count=2, r=>r.step_count="3", r=>r.cost_usd=.3, r=>r.cost_usd=null,
    r=>{r.tasks=[]; r.step_count=0; r.cost_usd=0;}, r=>r.tasks[0].id=ids[1], r=>r.tasks[1].id="bad",
    r=>r.tasks[2].repo=lib, r=>r.tasks[1].repo=shop.toLowerCase(), r=>r.tasks[0].agent_calls[0].label=5,
    r=>r.labels[0].stage="goal", r=>r.planning_calls=[], r=>r.planning_at_cap=false,
    r=>r.spent_usd=0, r=>r.repo_limits={}, r=>r.repositories=[shop]
  ]) {
    const bad=structuredClone(goal);
    mutate(bad);
    reject(()=>goalUsageSnapshotOf(bad,id));
  }

  // Simulate resource returning the exact cached object only on a 304.
  const signal=new AbortController().signal, originalResource=global.resource;
  const path="state?view=usage&goal="+id, requests=[];
  let response={data:goal,etag:"goal-a",tag:"state-a"};
  global.resource=async (...args)=>{requests.push(args); return response;};
  try {
    for (const bad of [undefined,null,123,[id],"",id.toUpperCase(),id.slice(1),id+"0",id+"&goal="+other]) {
      reject(()=>goalUsageSnapshotOf({...goal,goal_id:bad},bad));
      await assert.rejects(readGoalUsage(bad,signal),e=>e===malformed);
    }
    assert.equal(requests.length,0);
    const first=await readGoalUsage(id,signal);
    assert.deepEqual(requests.pop(),[path,undefined,signal,undefined]);
    assert.deepEqual([first.etag,first.tag,first.data.goal],["goal-a","state-a",scope.goal]);
    const prior={...first,path};
    response=first;
    assert.equal((await readGoalUsage(id,signal,prior)).data,first.data);
    assert.deepEqual(requests.pop(),[path,undefined,signal,prior]);
    await assert.rejects(readGoalUsage(other,signal,prior),e=>e===malformed);
    assert.deepEqual(requests.pop(),["state?view=usage&goal="+other,undefined,signal,undefined]);
    await assert.rejects(readUsage(signal,prior),e=>e===malformed);
    assert.deepEqual(requests.pop(),["state?view=usage",undefined,signal,undefined]);
    for (const wrong of [{...prior,path:"state?view=usage"},{...prior,etag:"wrong"}]) {
      await assert.rejects(readGoalUsage(id,signal,wrong),e=>e===malformed);
      assert.equal(requests.pop()[3],undefined);
    }
    response={...first,etag:"wrong"};
    await assert.rejects(readGoalUsage(id,signal,prior),e=>e===malformed);
    response={data:{...goal,goal_id:other},etag:"goal-b",tag:"state-b"};
    assert.equal((await readGoalUsage(other,signal,prior)).data.goal.id,other);
    assert.equal(requests.pop()[3],undefined);
  } finally {
    if (originalResource===undefined) delete global.resource;
    else global.resource=originalResource;
  }
  console.log("Goal usage step order, lifetime spend, repository scope and conditional reads verified");
}
checkGoalUsage().catch(error=>{console.error(error); process.exitCode=1;});
