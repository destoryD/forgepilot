"use strict";

// 187 tasks, no evictions. The same charges round differently if we
// blindly format the sum of 561 calls and the sum of two repository rows.
module.exports=function usageSumFixture(day) {
  const repositories=["demo/a","demo/b"];
  const charge=(340*.25+82*1.25)/1e6;
  const sum=n=>Array(n).fill(charge).reduce((a,b)=>a+b,0);
  const rows=repositories.map((repo,i)=>{
    const calls=(94-i)*3;
    return {repo,day,calls,kind:"task",archived:0,missing:0,estimated:0,failed:0,
      input:340*calls,output:82*calls,read:0,write:0,cost_usd:sum(calls),cache_coverage:{known:calls,reported:0}};
  });
  const labels=["plan","code","review"].map(stage=>({stage,name:stage,provider:"default",model:"model-v1"}));
  const tasks=Array.from({length:187},(_,i)=>({id:String(i+1).padStart(16,"0"),repo:repositories[i%2],
    created_at:day+"T10:00:00Z",status:"merged",cost_usd:sum(3),
    agent_calls:labels.map((_,label)=>({label,time:day+"T11:0"+label+":00Z",status:"ok",input:340,output:82,cost_usd:charge}))}));
  const usage={view:"usage",mode:"live",day,repositories,spent_usd:sum(561),
    repo_limits:Object.fromEntries(rows.map(r=>[r.repo,{spent_usd:r.cost_usd}])),labels,tasks,planning_calls:[]};
  return {rows,usage};
};
