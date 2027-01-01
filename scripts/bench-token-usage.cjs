// node scripts/bench-token-usage.cjs [path/to/report-data.js]
// Synthetic usage responses only. No network, rendering or performance gate.
"use strict";
const assert=require("node:assert/strict");
const path=require("node:path");
const {performance}=require("node:perf_hooks");
const decoder=process.argv[2]?path.resolve(process.argv[2]):path.join(__dirname,"../internal/web/static/report-data.js");
global.window={};
require(decoder);
const {usageSnapshotOf}=window.ForgeReportData;
const warmups=3, rounds=9, perTask=8;
const repositories=Array.from({length:100},(_,i)=>"org/repo-"+i);
const labels=[
  {stage:"code",name:"writer",provider:"north",model:"shared"},
  {stage:"review",name:"qa",provider:"south",model:"shared"},
  {stage:"plan",name:"planner",provider:"north",model:"fast"},
  {stage:"review",name:"check",provider:"south",model:"reviewer"}
];

function fixture(count,width) {
  const day="2027-01-14", start=Date.parse(day+"T00:00:00Z");
  const repo_limits=Object.fromEntries(repositories.map(repo=>[repo,{spent_usd:count*.001/repositories.length}]));
  const tasks=Array.from({length:count/perTask},(_,i)=>{
    const agent_calls=Array.from({length:perTask},(_,j)=>({
      label:j%width,time:new Date(start+(i*perTask+j)*1000).toISOString(),status:"ok",cost_usd:.001,
      input:800+i,output:120+j,read:j%2?undefined:50*j
    }));
    return {id:i.toString(16).padStart(16,"0"),repo:repositories[i%repositories.length],
      created_at:agent_calls[0].time,status:"merged",cost_usd:perTask*.001,agent_calls};
  });
  return JSON.stringify({view:"usage",mode:"live",day,spent_usd:count*.001,repositories,repo_limits,
    labels:labels.slice(0,width),tasks});
}

// Decode a fresh parse on each pass. Keep fixtures, checks and any explicit
// garbage collection outside both timings, and retain only elapsed times.
function sample(wire,count,width) {
  global.gc?.();
  const start=performance.now();
  const raw=JSON.parse(wire);
  const parsed=performance.now();
  const s=usageSnapshotOf(raw);
  const decoded=performance.now();
  assert.equal(s.repos.size,repositories.length);
  assert.equal(s.calls.length,count);
  assert.equal(s.issues.length,0);
  assert.equal(s.models.size,width);
  assert.equal(s.agents.size,width);
  assert.equal(s.calls[0].cacheReported,true);
  assert.equal(s.calls[0].read,0);
  assert.equal(s.calls[1].cacheReported,false);
  const last=s.calls.at(-1), label=labels[width-1];
  assert.equal(last.model,JSON.stringify([label.provider,label.model]));
  assert.equal(last.agent,JSON.stringify([label.stage,label.name]));
  assert.equal(last.at,Date.parse(raw.tasks.at(-1).agent_calls.at(-1).time));
  return [parsed-start,decoded-parsed];
}
const median=times=>times.sort((a,b)=>a-b)[Math.floor(times.length/2)].toFixed(2);
console.log(`Node ${process.version} | ${path.basename(decoder)} | ${repositories.length} repos | ${perTask} calls/task | ${warmups} warmups | median of ${rounds} | explicit GC: ${!!global.gc}`);
console.log("calls\tlabels\tbytes\tJSON.parse (ms)\tusageSnapshotOf (ms)");
for(const count of [8000,40000]) for(const width of [1,labels.length]) {
  const wire=fixture(count,width), parse=[], decode=[];
  for(let i=-warmups;i<rounds;i++) {
    const [p,d]=sample(wire,count,width);
    if(i>=0) { parse.push(p); decode.push(d); }
  }
  console.log([count,width,Buffer.byteLength(wire),median(parse),median(decode)].join("\t"));
}
