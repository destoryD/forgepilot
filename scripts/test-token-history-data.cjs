"use strict";
const assert=require("node:assert/strict");
global.window ??= {};
require("../internal/web/static/report-data.js");
require("../internal/web/static/token-data.js");
require("../internal/web/static/token-history.js");
const {snapshot,summarize,traceScope,trend}=window.ForgeTokenHistoryData;
const reject=fn=>assert.throws(fn,e=>e===window.ForgeReportData.malformed);

const repo="demo/checkout",from="2028-02-28",day="2028-03-02";
const usage=(input,output,cost_usd)=>({input,output,cost_usd});
const base={repo,kind:"task",calls:1,missing:0,estimated:0,failed:0,read:0,write:0,archived:1};
const all={...base,day:from,...usage(16,4,.125),archived_usage:usage(16,4,.125)};
const mixed={...base,day:"2028-02-29",calls:3,archived:2,missing:1,estimated:1,failed:1,
  ...usage(21,9,.75),archived_usage:usage(5,3,.25)};
const kept={...base,day:"2028-03-01",archived:0,...usage(11,2,.25)};
const paid={...base,day:kept.day,kind:"planning",missing:1,estimated:1,failed:1,
  ...usage(0,0,.5),archived_usage:usage(0,0,.5)};
const zero={...base,day,repo:"demo/cart",missing:1,failed:1,...usage(0,0,0),archived_usage:usage(0,0,0)};
const raw={view:"token_history",mode:"live",day,from,planning:true,partial:false,rows:[all,mixed,kept,paid,zero]};
const original=structuredClone(raw);

{
  const {costPeriod}=window.ForgeTokenHistoryData;
  const {day:utc}=window.ForgeReportData;
  const tag="same-state",key=repo.toUpperCase();
  const s={demo:false,end:utc(day),planning:true,repos:new Map([[repo,key],[zero.repo,zero.repo]]),
    calls:[{...kept,repo:key,day:utc(kept.day),status:"ok"},{day:utc(day),status:"simulated",repo:key},
      {day:utc(from),status:"failed",cost_usd:1,repo:key}]};
  const current={data:s,tag},history={data:snapshot(raw),tag};
  const result=costPeriod(current,history,"month","");
  assert.deepEqual(result,{
    period:{calls:3,...usage(11,2,.75)},retained:{calls:1,...usage(11,2,.25)},archived:{calls:2,...usage(0,0,.5)}
  });
  assert.equal(costPeriod(current,history,"month",key).period.calls,2);
  assert.equal(costPeriod(current,history,"1",key).period.cost_usd,0);
  assert.equal(costPeriod(current,history,"1",zero.repo).archived.calls,1);
  assert.equal(costPeriod(current,history,"7",key),undefined,"clipped history");
  for(const data of [{...raw,partial:true},{...raw,rows:[{...kept,cost_usd:.5}]},
    {...raw,rows:[{...kept,input:12}]},{...raw,rows:[kept,paid].map(({archived_usage,...r})=>r)}]) {
    assert.equal(costPeriod(current,{data:snapshot(data),tag},"month",key),undefined);
  }
  for(const d of [{...s,demo:true},{...s,planning:false},{...s,end:s.end-1}]) {
    reject(()=>costPeriod({data:d,tag},history,"month",""));
  }
  for(const scope of ["","other"]) reject(()=>costPeriod({data:s,tag:scope},history,"month",""));
  reject(()=>costPeriod(current,history,"all",""));
  reject(()=>costPeriod(current,history,"month","unavailable/repo"));
}
const summarizeRows=(rows,options={},partial=false)=>summarize(snapshot({...raw,rows,partial}),
  {period:"30",unit:"month",kind:"all",repo:"",...options});

const monthly=summarizeRows(raw.rows);
assert.deepEqual(monthly.total.archived_usage,usage(21,7,.875));
assert.deepEqual([monthly.total.calls,monthly.total.archived,monthly.total.total,monthly.total.cost_usd],[7,5,63,1.625]);
assert.deepEqual(monthly.series.map(b=>b.archived_usage),[usage(21,7,.375),usage(0,0,.5)]);
monthly.metric="cost_usd";
const trace=traceScope(monthly,monthly.series[0]);
assert.deepEqual(trace,{from,to:mixed.day,repo:"",kind:"all",archived:3,calls:4,planning:true,
  metric:"cost_usd",partial:false,missing:1,estimated:1,...usage(37,13,.875),archived_usage:usage(21,7,.375)});
trace.archived_usage.input++;
assert.equal(monthly.series[0].archived_usage.input,21);

const daily=summarizeRows(raw.rows,{unit:"day"},true);
{
  const report=rows=>summarizeRows(rows,{unit:"day"});
  const zeroSplit={...kept,cache_coverage:{known:1,reported:1}};
  const read={...zeroSplit,read:3};
  const old={...kept,day:from,write:5};
  const r=report([old,read,{...read,day}]);
  const original=structuredClone(r);
  assert.equal(trend(r,"write").peak.from,from);
  assert.equal(trend(r,"read").peak.from,kept.day,"keep the first positive tie");
  assert.equal(trend(report([old]),"read").metric,"tokens");
  assert.deepEqual(trend(report([zeroSplit]),"write"),{metric:"write",key:"write",peak:null});
  assert.equal(trend(report([{...kept,output:0}]),"output").peak,null);
  assert.equal(trend(report([paid]),"output").metric,"cost_usd");
  assert.equal(trend(report([zero]),"read").metric,null);
  assert.deepEqual(r,original,"selection must not rewrite history");
}
assert.equal(traceScope(daily,daily.series[1]).partial,true);
assert.deepEqual(daily.series.map(b=>b.archived_usage),[all.archived_usage,mixed.archived_usage,paid.archived_usage,zero.archived_usage]);
assert.deepEqual(summarizeRows(raw.rows,{kind:"task",repo}).total.archived_usage,usage(21,7,.375));
const retained=summarizeRows(raw.rows,{period:"month",kind:"task",repo});
for(const b of [retained.total,...retained.series,traceScope(retained,retained.series[0])]) {
  assert.ok(!Object.hasOwn(b,"archived_usage"));
}
assert.deepEqual(raw,original,"summaries must not mutate the authenticated snapshot");

{
  // At $0.50/$1.25 per million, 69 equal planning charges land on a
  // half-microdollar. History starts with the five evicted receipts, while
  // the detail view adds those five after summing the 64 retained calls.
  const {usageSnapshotOf,usd}=window.ForgeReportData;
  const {retained,traceTotals}=window.ForgeTokenData;
  const tag="same-snapshot",kind="planning",charge=(340*.5+82*1.25)/1e6;
  assert.equal(charge,.0002725);
  const sum=n=>usage(n*340,n*82,Array(n).fill(charge).reduce((a,b)=>a+b,0));
  const row={...base,kind,day,calls:69,archived:5,...sum(69),archived_usage:sum(5)};
  const history=summarizeRows([row],{unit:"day",repo,kind});
  history.metric="cost_usd";
  const scope={...traceScope(history,history.series.at(-1)),tag};
  const report=usageSnapshotOf({view:"usage",mode:"live",day,spent_usd:row.cost_usd,
    repo_limits:{},repositories:[repo],tasks:[],planning_at_cap:true,
    labels:[{stage:"goal",name:"规划",provider:"default",model:"planner-v1"}],
    planning_calls:Array.from({length:64},()=>({repo,estimated:false,
      call:{label:0,time:day+"T12:00:00Z",status:"ok",...sum(1)}}))});
  const slice=retained(report,scope);
  assert.deepEqual([scope.calls,scope.input,scope.output,slice.calls.length],[69,23460,5658,64]);
  const combined=sum(64).cost_usd+row.archived_usage.cost_usd;
  assert.notEqual(scope.cost_usd,combined,"fixture must exercise different summation orders");
  assert.deepEqual(traceTotals(slice,scope,tag),{
    period:{calls:69,...sum(69)},retained:{calls:64,...sum(64)},archived:{calls:5,...sum(5)}
  });
  assert.equal(usd(scope.cost_usd),"$0.018803");
  assert.equal(usd(combined),"$0.018803");
  // A genuine charge below the rounding boundary still cannot reconcile.
  const lower=.01880249999;
  assert.equal(usd(lower),"$0.018802");
  assert.equal(traceTotals(slice,{...scope,cost_usd:lower},tag),undefined);
  assert.equal(traceTotals(slice,{...scope,input:scope.input-1,output:scope.output+1},tag),undefined);
  assert.equal(traceTotals(slice,scope,"new-snapshot"),undefined);
}

{
  // No eviction: each of 187 tasks has one plan, one writer and one review.
  // History adds two daily rows (282 + 279), while usage sums all 561 calls.
  const {usageSnapshotOf,usd}=window.ForgeReportData;
  const {analyze,bounds,retained,traceTotals}=window.ForgeTokenData;
  const tag="both-repos",kind="task";
  const {rows,usage:wire}=require("./usage-sum-fixture.cjs")(day);
  const history=summarizeRows(rows,{unit:"day",kind});
  history.metric="cost_usd";
  const scope={...traceScope(history,history.series.at(-1)),tag};
  const report=usageSnapshotOf(wire);
  const slice=retained(report,scope);
  const {total,incomplete}=analyze(slice,{...bounds(slice,"today"),kind,sort:"cost"});
  assert.deepEqual([total.calls,total.input,total.output,total.missing,incomplete],[561,190740,46002,0,false]);
  assert.notEqual(total.cost,scope.cost_usd,"fixture must exercise different summation orders");
  assert.equal(usd(scope.cost_usd,scope.calls),"$0.105188");
  assert.equal(usd(total.cost,total.calls),"$0.105188");
  assert.equal(usd(total.cost,1),"$0.105187","a single receipt does not get the multi-call tolerance");
  assert.deepEqual(traceTotals(slice,scope,tag),{
    period:{calls:561,...usage(190740,46002,scope.cost_usd)},
    retained:{calls:561,...usage(190740,46002,total.cost)},
    archived:{calls:0,...usage(0,0,0)}
  });
  const lower=.10518749999;
  assert.equal(usd(lower,scope.calls),"$0.105187");
  assert.equal(usd(lower,1000000),"$0.105187","the tolerance cap also applies to large aggregates");
  assert.equal(traceTotals(slice,{...scope,cost_usd:lower},tag),undefined);
}

// A missing split at either end of a month leaves its subtotal unknown.
// Other months and filtered views still have their own independent evidence.
for(const index of [0,1]) {
  const legacy=structuredClone(raw.rows);
  delete legacy[index].archived_usage;
  const report=summarizeRows(legacy);
  for(const b of [report.total,report.series[0],traceScope(report,report.series[0])]) {
    assert.ok(!Object.hasOwn(b,"archived_usage"));
  }
  assert.equal(report.total.cost_usd,monthly.total.cost_usd);
  assert.deepEqual(report.series[1],monthly.series[1]);
  assert.deepEqual(summarizeRows(legacy,{kind:"planning"}).total.archived_usage,paid.archived_usage);
}

const invalid=row=>reject(()=>snapshot({...raw,rows:[row]}));
invalid({...kept,archived_usage:usage(0,0,0)});
for(const value of [null,undefined,[],false,"0",{...mixed.archived_usage,total:8}]) {
  invalid({...mixed,archived_usage:value});
}
for(const key of ["input","output","cost_usd"]) {
  const partial={...mixed.archived_usage};
  delete partial[key];
  invalid({...mixed,archived_usage:partial});
  for(const value of [null,"1",false,-1,NaN,Infinity,mixed[key]+1]) {
    invalid({...mixed,archived_usage:{...mixed.archived_usage,[key]:value}});
  }
  if(key!=="cost_usd") {
    for(const value of [.5,Number.MAX_SAFE_INTEGER+1]) invalid({...mixed,archived_usage:{...mixed.archived_usage,[key]:value}});
  }
  invalid({...all,archived_usage:{...all.archived_usage,[key]:0}});
}
for(const edge of [usage(Number.MAX_SAFE_INTEGER,0,0),usage(0,1,Number.MAX_VALUE)]) {
  const row={...all,...edge,archived_usage:edge};
  reject(()=>summarizeRows([row,{...row,day}]));
}
console.log("Token history archive splits, old rows, filtered UTC periods and trace payloads verified");
