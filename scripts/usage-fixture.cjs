"use strict";

// Build the wire format independently of the browser decoder. Existing
// fixtures also feed the full report; never mutate those shared objects.
module.exports=function usageFixture(report) {
  if(report?.view!=="report") return report;
  const labels=[], index=new Map();
  function call(c) {
    const {stage="",name="",provider="",model="",time,status,cost_usd,usage,
      estimated,fallback,review_rejected}=c;
    const item={stage,name,provider,model};
    const key=JSON.stringify(item);
    if(!index.has(key)) index.set(key,labels.push(item)-1);
    return {label:index.get(key),time,status,cost_usd,
      input:usage?.prompt_tokens,output:usage?.completion_tokens,
      read:usage?.cache_read_tokens,write:usage?.cache_write_tokens,
      estimated,fallback,review_rejected};
  }
  const {mode,day,spent_usd,repositories,repo_limits={},planning_at_cap,tasks,planning_calls}=report;
  const result={view:"usage",mode,day,spent_usd,repositories,repo_limits,labels,planning_at_cap,
    tasks:tasks.map(({id,repo,created_at,status,cost_usd,agent_calls=[]})=>({
      id,repo,created_at,status,cost_usd,agent_calls:agent_calls.map(call)
    }))};
  if(planning_calls!==undefined) result.planning_calls=planning_calls.map(p=>({
    repo:p.repo,estimated:p.estimated,call:call(p.call)
  }));
  return result;
};
