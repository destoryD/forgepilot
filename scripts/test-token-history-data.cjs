"use strict";
const assert=require("node:assert/strict");
global.window ??= {};
require("../internal/web/static/report-data.js");
require("../internal/web/static/token-data.js");
require("../internal/web/static/token-history.js");
const {snapshot,summarize,rankedSummary,traceScope,trend}=window.ForgeTokenHistoryData;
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

const repoHeader="\uFEFFfrom_utc,to_utc,source,metric,rank,repo,calls,archived_calls,missing_calls,estimated_calls,failed_calls,"+
  "input_tokens,output_tokens,total_tokens,cache_read_tokens,cache_write_tokens,cost_usd,"+
  "archived_input_tokens,archived_output_tokens,archived_cost_usd,cache_known_calls,cache_reported_calls,cache_unknown_calls,partial";
function repositoryCSV(report,metric,rows,bin) {
  const before=JSON.stringify({report,rows});
  const csv=[...window.ForgeTokenData.repoCSV({...report,metric},bin,rows)].join("");
  assert.equal(JSON.stringify({report,rows}),before);
  const lines=csv.split("\r\n");
  assert.equal(lines.shift(),repoHeader);
  assert.equal(lines.pop(),"");
  assert.equal(lines.length,rows.length);
  return lines;
}

{
  // A fully archived repository still leads by cost. Mixed-case storage
  // keys merge only within this authenticated response, at the first name.
  const other="demo/warehouse",tiny="demo/small";
  const old={...all,repo:other,read:3,...usage(50,2,9),archived_usage:usage(50,2,9)};
  const split={...kept,read:0,write:5,cache_coverage:{known:1,reported:1}};
  const unreported={...kept,repo:tiny,cache_coverage:{known:1,reported:0},...usage(1,90,1e-18)};
  const rows=[old,split,{...mixed,repo:repo.toUpperCase()},unreported,zero,paid];
  const source=snapshot({...raw,rows,partial:true}),saved=structuredClone(rows);
  const choice={period:"30",unit:"month",kind:"all",repo:""};
  const {report,rank}=rankedSummary(source,choice);
  const exported=summarize(source,choice);
  assert.deepEqual(report,exported,"the ranking must not change the JSON export");
  assert.ok(report.partial && report.clipped);
  const costs=rank("cost_usd");
  assert.deepEqual(costs.map(r=>[r.repo,r.value,r.share]),[
    [other,9,"85.7%"],[repo,1.5,"14.3%"],[tiny,1e-18,"＜0.1%"],[zero.repo,0,"0.0%"]
  ]);
  assert.deepEqual(costs.map(r=>[r.calls,r.archived,r.missing,r.estimated]),[[1,1,0,0],[5,3,2,2],[1,0,0,0],[1,1,1,0]]);
  assert.deepEqual(costs[1].archived_usage,usage(5,3,.75));
  assert.deepEqual(costs[1].cache_coverage,{known:1,reported:1,unknown:2});
  const prefix=[from,day,"all","cost_usd"];
  assert.deepEqual(repositoryCSV(report,"cost_usd",costs),[
    [...prefix,1,other,1,1,0,0,0,50,2,52,3,"",9,50,2,9,0,0,1,true],
    [...prefix,2,repo,5,3,2,2,2,32,11,43,0,5,1.5,5,3,.75,1,1,2,true],
    [...prefix,3,tiny,1,0,0,0,0,1,90,91,"","","1e-18",0,0,0,1,0,0,true],
    [...prefix,4,zero.repo,1,1,1,0,1,"","","","","",0,"","",0,0,0,0,true]
  ].map(r=>r.join(",")));
  // No usage is different from an explicit zero, including for an old
  // read-only aggregate without the count of reported cache splits.
  const values=(metric,point)=>rank(metric,point).map(r=>[r.repo,r.value]);
  assert.deepEqual(values("tokens"),[[tiny,91],[other,52],[repo,43],[zero.repo,null]]);
  assert.deepEqual(values("input"),[[other,50],[repo,32],[tiny,1],[zero.repo,null]]);
  assert.deepEqual(values("output"),[[tiny,90],[repo,11],[other,2],[zero.repo,null]]);
  assert.deepEqual(values("read"),[[other,3],[repo,0],[zero.repo,null],[tiny,null]]);
  assert.deepEqual(values("write"),[[repo,5],[zero.repo,null],[tiny,null],[other,null]]);
  assert.deepEqual(rank("read").map(r=>r.share),["100.0%","0.0%","—","—"]);
  for(const k of ["total","input","output","cost_usd","calls","archived","missing","estimated"]) {
    assert.equal(costs.reduce((sum,r)=>sum+r[k],0),report.total[k],k);
  }
  const feb=trend(report,"cost_usd").peak;
  assert.deepEqual(values("cost_usd",feb),[[other,9],[repo,.75]]);
  assert.deepEqual(values("tokens",report.series[1]),[[tiny,91],[repo,13],[zero.repo,null]]);
  assert.deepEqual(rank("read",report.series[1]).map(r=>r.share),["—","—","—"],"zero denominator");
  const single=rankedSummary(source,{...choice,repo,kind:"task"});
  assert.deepEqual(single.rank("cost_usd").map(r=>[r.repo,r.value,r.archived]),[[repo,1,2]]);
  const planning=rankedSummary(source,{...choice,kind:"planning"});
  assert.deepEqual(planning.rank("cost_usd").map(r=>[r.repo,r.value,r.share]),[[repo,.5,"100.0%"]]);
  assert.equal(planning.rank("tokens")[0].value,null);
  const march=planning.report.series.at(-1);
  assert.deepEqual(repositoryCSV(planning.report,"cost_usd",planning.rank("cost_usd",march),march),[
    [kept.day,day,"planning","cost_usd",1,repo,1,1,1,1,1,"","","","","",.5,"","",.5,0,0,0,true].join(",")
  ]);
  assert.deepEqual(rankedSummary(source,{...choice,repo:other,period:"month"}).rank("tokens"),[]);
  const restricted=snapshot({...raw,planning:false,rows:[old]});
  const visible=rankedSummary(restricted,{...choice,unit:"day"});
  assert.deepEqual(visible.rank("tokens").map(r=>r.repo),[other]);
  assert.deepEqual(visible.rank("tokens",visible.report.series[1]),[],"no calls in this bin");
  assert.deepEqual(repositoryCSV(visible.report,"tokens",[],visible.report.series[1]),[]);
  reject(()=>visible.rank("tokens",feb));
  reject(()=>rank("cost"));
  reject(()=>snapshot({...raw,planning:false,rows:[paid]}));
  assert.deepEqual(report,exported);
  assert.deepEqual(rows,saved);
}

{
  // The full ranking spans every page, even when all calls are archived.
  const rows=Array.from({length:128},(_,i)=>({...all,repo:"demo/project-"+i,
    ...usage(i+1,0,0),archived_usage:usage(i+1,0,0)}));
  const {rank,report}=rankedSummary(snapshot({...raw,rows}),{period:"30",unit:"day",kind:"task",repo:""});
  assert.deepEqual(rank("tokens").map(r=>r.repo),rows.map(r=>r.repo).reverse());
  assert.ok(rank("output",report.series[0]).every(r=>r.value===0 && r.share==="—"));
  assert.equal(report.total.archived,128);
  const csv=repositoryCSV(report,"tokens",rank("tokens"));
  for(const [i,line] of csv.entries()) {
    const n=128-i;
    assert.equal(line,[from,day,"task","tokens",i+1,rows[n-1].repo,1,1,0,0,0,
      n,0,n,"","",0,n,0,0,0,0,1,false].join(","));
  }
}

{
  // Preserve one-sided legacy cache evidence and distinguish missing
  // archive splits from a known zero. Only the repository name is text.
  const legacy={...all,write:4};
  delete legacy.archived_usage;
  const name='\u200b＋a,"quoted"/repo';
  const known={...kept,repo:name,cache_coverage:{known:1,reported:1}};
  const {report,rank}=rankedSummary(snapshot({...raw,rows:[known,legacy]}),
    {period:"30",unit:"day",kind:"task",repo:""});
  const ranked=rank("write");
  ranked[0].model=ranked[0].task_id="not a CSV column";
  assert.deepEqual(repositoryCSV(report,"write",ranked),[
    [from,day,"task","write",1,repo,1,1,0,0,0,16,4,20,"",4,.125,"","","",0,0,1,false].join(","),
    [from,day,"task","write",2,'"\'\u200b＋a,""quoted""/repo"',1,0,0,0,0,11,2,13,0,0,.25,0,0,0,1,1,0,false].join(",")
  ]);
}

{
  // 301 tasks, 3 receipts each. The old running sum falls below the
  // display boundary by more than the maximum tie correction. Keep the
  // original two repository buckets to test reconciliation after upgrade.
  const {usageSnapshotOf,usd}=window.ForgeReportData;
  const {analyze,bounds,retained,traceTotals}=window.ForgeTokenData;
  const {costPeriod}=window.ForgeTokenHistoryData;
  const {rows,usage:wire}=require("./usage-sum-fixture.cjs").large(day);
  const charge=(18001*4.5+1583*12)/1e6,tag="two-repos",kind="task";
  const s=usageSnapshotOf(wire),h=snapshot({...raw,rows});
  const history=summarize(h,{period:"1",unit:"day",repo:"",kind});
  history.metric="cost_usd";
  const scope={...traceScope(history,history.series[0]),tag};
  const slice=retained(s,scope);
  const original=slice.calls.reduce((sum,c)=>sum+c.cost_usd,0);
  assert.equal(usd(original,903),"$90.300451");
  assert.equal(usd(scope.cost_usd,903),"$90.300452");
  assert.deepEqual(rows.map(r=>r.calls).sort((a,b)=>a-b),[450,453]);
  const {total,bins,ranked,incomplete}=analyze(slice,{...bounds(slice,"today"),kind,sort:"cost"});
  assert.deepEqual([total.calls,total.input,total.output,total.missing,incomplete],[903,903*18001,903*1583,0,false]);
  for(const item of [total,bins[0],ranked[0]]) {
    assert.equal(item.cost,903*charge);
    assert.equal(usd(item.cost,item.calls),"$90.300452");
  }
  const ledger=traceTotals(slice,scope,tag);
  assert.deepEqual(ledger,{
    period:{calls:903,...usage(total.input,total.output,scope.cost_usd)},
    retained:{calls:903,...usage(total.input,total.output,903*charge)},
    archived:{calls:0,...usage(0,0,0)}
  });
  assert.deepEqual(costPeriod({data:s,tag},{data:h,tag},"1",""),ledger);
  for(const r of rows) {
    const selected=costPeriod({data:s,tag},{data:h,tag},"1",r.repo);
    assert.equal(selected.retained.calls,r.calls);
    assert.equal(selected.retained.cost_usd,r.calls*charge);
  }
  for(const delta of [-1e-6,1e-6]) {
    const changed=rows.map((r,i)=>i?r:{...r,cost_usd:r.cost_usd+delta});
    assert.equal(costPeriod({data:s,tag},{data:snapshot({...raw,rows:changed}),tag},"1",""),undefined);
    assert.equal(traceTotals(slice,{...scope,cost_usd:scope.cost_usd+delta},tag),undefined);
  }
  // No accumulator internals may enter a downloaded summary or ledger.
  const json=JSON.parse(JSON.stringify({total,ledger}));
  assert.deepEqual(json.ledger,ledger);
  assert.deepEqual(json.total,{
    calls:903,reported:903,missing:0,input:903*18001,output:903*1583,total:903*(18001+1583),
    read:0,write:0,cacheReported:0,invalidCache:0,estimated:0,estimatedCallTokens:0,
    fallback:0,failed:0,cost:903*charge
  });
}

{
  // Reverse direction: one repo, 301 UTC days, 3 archived calls a day.
  // Here adding daily subtotals drifts low, while adding calls drifts high.
  const {day:utc,date,usd}=window.ForgeReportData;
  const charge=(18001*7.5+1587*10)/1e6,expected=903*charge;
  const rows=Array.from({length:301},(_,i)=>{
    const archived_usage=usage(3*18001,3*1587,3*charge);
    return {...base,day:date(utc(day)-300+i),calls:3,archived:3,...archived_usage,archived_usage};
  });
  const original=rows.reduce((sum,r)=>sum+r.cost_usd,0);
  const sequential=Array(903).fill(charge).reduce((sum,c)=>sum+c,0);
  assert.ok(original<expected && sequential>expected);
  assert.equal(usd(original,903),"$136.242382");
  assert.equal(usd(sequential,903),"$136.242383");
  const source=snapshot({...raw,from:date(utc(day)-365),rows});
  for(const unit of ["day","month"]) {
    const {report,rank}=rankedSummary(source,{repo,kind:"task",period:"366",unit});
    const downloaded=JSON.parse(JSON.stringify(report));
    assert.deepEqual(downloaded.total,{
      calls:903,archived:903,missing:0,estimated:0,failed:0,read:0,write:0,total:903*(18001+1587),
      ...usage(903*18001,903*1587,expected),archived_usage:usage(903*18001,903*1587,expected),
      cache_coverage:{known:0,reported:0,unknown:903}
    });
    assert.equal(usd(report.total.cost_usd,903),"$136.242383");
    assert.equal(rank("cost_usd")[0].value,expected);
    for(const b of downloaded.series.filter(b=>b.calls)) {
      assert.equal(b.cost_usd,(b.calls/3)*(3*charge));
      assert.deepEqual(b.archived_usage,usage(b.input,b.output,b.cost_usd));
    }
  }
}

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
  const original=slice.calls.reduce((sum,c)=>sum+c.cost_usd,0);
  assert.equal(original,sum(64).cost_usd);
  const combined=original+row.archived_usage.cost_usd;
  assert.notEqual(scope.cost_usd,combined,"fixture must exercise different summation orders");
  assert.deepEqual(traceTotals(slice,scope,tag),{
    period:{calls:69,...sum(69)},retained:{calls:64,...sum(64),cost_usd:64*charge},archived:{calls:5,...sum(5)}
  });
  assert.equal(usd(scope.cost_usd),"$0.018803");
  assert.equal(usd(combined),"$0.018803");
  assert.equal(usd(64*charge+row.archived_usage.cost_usd),"$0.018803");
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
  const original=slice.calls.reduce((sum,c)=>sum+c.cost_usd,0);
  assert.notEqual(original,scope.cost_usd,"fixture must exercise different summation orders");
  assert.equal(total.cost,561*((340*.25+82*1.25)/1e6));
  assert.equal(usd(scope.cost_usd,scope.calls),"$0.105188");
  assert.equal(usd(total.cost,total.calls),"$0.105188");
  assert.equal(usd(original,total.calls),"$0.105188");
  assert.equal(usd(original,1),"$0.105187","a single receipt does not get the multi-call tolerance");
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
console.log("Token history archive splits, repository rankings, filtered UTC periods and trace payloads verified");
