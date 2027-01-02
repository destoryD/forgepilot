"use strict";

// Keep both naive summation orders for tracing rounding regressions. The
// ledger uses the identical per-call charge multiplied by the exact count.
function fixture(day,count,input,output,inputPrice,outputPrice) {
  const repositories=["demo/a","demo/b"];
  const charge=(input*inputPrice+output*outputPrice)/1e6;
  const sum=n=>Array(n).fill(charge).reduce((a,b)=>a+b,0);
  const rows=repositories.map((repo,i)=>{
    const calls=Math.ceil((count-i)/2)*3;
    return {repo,day,calls,kind:"task",archived:0,missing:0,estimated:0,failed:0,
      input:input*calls,output:output*calls,read:0,write:0,cost_usd:sum(calls),cache_coverage:{known:calls,reported:0}};
  });
  const labels=["plan","code","review"].map(stage=>({stage,name:stage,provider:"default",model:"model-v1"}));
  const tasks=Array.from({length:count},(_,i)=>({id:String(i+1).padStart(16,"0"),repo:repositories[i%2],
    created_at:day+"T10:00:00Z",status:"merged",cost_usd:sum(3),
    agent_calls:labels.map((_,label)=>({label,time:day+"T11:0"+label+":00Z",status:"ok",input,output,cost_usd:charge}))}));
  const calls=count*3;
  const usage={view:"usage",mode:"live",day,repositories,spent_usd:charge*calls,
    repo_limits:Object.fromEntries(rows.map(r=>[r.repo,{spent_usd:charge*r.calls}])),labels,tasks,planning_calls:[]};
  return {rows,usage,charge,sequential:sum(calls)};
}

module.exports=day=>fixture(day,187,340,82,.25,1.25);
module.exports.large=day=>fixture(day,301,18001,1583,4.5,12);
