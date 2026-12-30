// Run directly with node. No browser, test server or external packages.
"use strict";
const assert = require("node:assert/strict");
global.window = {};
require("../internal/web/static/report-data.js");
const {snapshotOf,malformed,day,date,usd,pullKey} = window.ForgeReportData;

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
const plan = {repo:"Sample/App",estimated:true,estimate_usd:99,
  call:{...call,stage:"goal",status:"interrupted",cost_usd:.125,usage:empty}};

assert.equal(date(day(at)),"2028-03-01");
assert.equal(usd(.00000004),"＜$0.000001");
assert.equal(usd(.125),"$0.125");
assert.equal(usd(0),"$0.00");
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
