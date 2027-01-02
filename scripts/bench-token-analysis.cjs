// node scripts/bench-token-analysis.cjs
// Synthetic, authorized snapshots. No network, DOM, parsing or time limits.
"use strict";
const assert=require("node:assert/strict");
const {performance}=require("node:perf_hooks");
global.window={};
for(const file of ["report-data","token-data","token-history"]) require("../internal/web/static/"+file+".js");
const {day,date}=window.ForgeReportData;
const {analyze,roleTotals}=window.ForgeTokenData;
const {snapshot,rankedSummary}=window.ForgeTokenHistoryData;
const end=day("2028-12-31"),repos=Array.from({length:100},(_,i)=>"org/repo-"+i);
const keys=Array.from({length:8},(_,i)=>JSON.stringify([i%2?"review":"plan","agent-"+i]));
const calls=Array.from({length:100000},(_,i)=>({
  day:end-(i%14),repo:repos[i%100],agent:keys[Math.floor(i/14)%8],task:"task-"+Math.floor(i/10),
  status:"ok",input:700,output:100,cost_usd:.125,read:0,write:0
}));
const detail={end,agents:new Map(keys.map(key=>[key,key])),calls,issues:[],planningAtCap:false};
const options={start:end-6,end,group:"agent"};
const rows=[];
for(let d=0;d<366;d++) for(const [i,repo] of repos.entries()) {
  const input=i+1,output=50,cost_usd=.125;
  rows.push({day:date(end-d),repo,kind:"task",calls:1,missing:0,estimated:0,failed:0,read:0,write:0,
    input,output,cost_usd,archived:1,archived_usage:{input,output,cost_usd}});
}
const history=snapshot({view:"token_history",mode:"live",from:date(end-365),day:date(end),
  planning:false,partial:false,rows});
const filters={period:"366",repo:"",kind:"all",unit:"day"};
function measure(label,run,check) {
  const samples=[];
  for(let i=0;i<12;i++) {
    const start=performance.now(),value=run(),elapsed=performance.now()-start;
    check(value);
    if(i>=3) samples.push(elapsed);
  }
  console.log(label,samples.sort((a,b)=>a-b)[4].toFixed(2),"ms (median of 9)");
}
function verify(roles) {
  assert.equal(roles.length,keys.length);
  for(const side of ["current","previous"]) {
    assert.equal(roles.reduce((n,r)=>n+r[side].calls,0),side==="current"?50001:49999);
    for(const r of roles) assert.equal(r[side].total,r[side].calls*800);
  }
}
measure("100k calls, open comparison",()=>roleTotals(detail,options),verify);
measure("100k calls, grouped report and comparison",()=>analyze(detail,{...options,compareRoles:true}),r=>verify(r.roles));
const assertOrder=(ranked,days)=>{
  assert.equal(ranked.length,repos.length);
  assert.equal(ranked[0].repo,"org/repo-99");
  assert.equal(ranked[0].value,150*days);
  assert.equal(ranked.reduce((n,r)=>n+r.value,0),10050*days);
};
measure("100 repositories x 366 days, aggregate and rank",()=>rankedSummary(history,filters).rank("tokens"),r=>assertOrder(r,366));
const {report,rank}=rankedSummary(history,filters);
assert.equal(report.total.archived,36600);
measure("Selected day, rank from existing report",()=>rank("tokens",report.series[77]),r=>assertOrder(r,1));
