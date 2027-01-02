"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");
const path=require("node:path");

// The current month contains 10,000 recorded tokens across seven repositories.
// Both sources contribute to checkout. Shop has a legacy archive without a
// split, while the last repository has a billed failure but no token count.
const day="2027-01-31",peak="2027-01-30",first="2027-01-01";
const checkout="market/checkout",shop="market/shop",planner="market/planner",docs="market/docs",
  cache="market/cache",config="market/config",failed="market/unmetered";
const row=(repo,input,output,cost_usd,extra={})=>({
  day,repo,kind:"task",calls:1,missing:0,estimated:0,failed:0,archived:0,input,output,
  read:0,write:0,cost_usd,cache_coverage:{known:1,reported:1},...extra
});
const history={view:"token_history",mode:"live",day,from:"2026-01-31",planning:true,partial:false,rows:[
  row("market/excluded",20000,100,10,{day:"2026-12-31"}),
  row(checkout,5000,500,1.25,{day:peak,read:200,write:10,archived:1,
    archived_usage:{input:5000,output:500,cost_usd:1.25}}),
  row(shop,1300,200,.5,{day:peak,archived:1,read:100,cache_coverage:undefined}),
  row(planner,995,5,.5,{kind:"planning"}),
  row(docs,450,50,.125,{day:peak,cache_coverage:{known:1,reported:0}}),
  row(cache,400,0,.125,{day:peak,read:300,write:10}),
  row(config,300,0,0,{day:peak}),
  row(failed,0,0,12,{day:peak,missing:1,estimated:1,failed:1,cache_coverage:undefined,archived:1,
    archived_usage:{input:0,output:0,cost_usd:12}}),
  row(checkout,300,100,.125),row(checkout,70,30,.25,{kind:"planning"}),
  row(shop,200,100,.125,{cache_coverage:undefined})
]};

async function parse(file,from,to,source,metric) {
  assert.equal(file.suggestedFilename(),"forgepilot-token-repositories-"+from+"-"+to+".csv");
  const bytes=fs.readFileSync(await file.path());
  assert.deepEqual([...bytes.subarray(0,3)],[0xef,0xbb,0xbf]);
  const lines=bytes.subarray(3).toString("utf8").split("\r\n");
  assert.equal(lines.pop(),"");
  const columns=lines.shift().split(",");
  assert.deepEqual(columns,["from_utc","to_utc","source","metric","rank","repo","calls","archived_calls",
    "missing_calls","estimated_calls","failed_calls","input_tokens","output_tokens","total_tokens",
    "cache_read_tokens","cache_write_tokens","cost_usd","archived_input_tokens","archived_output_tokens",
    "archived_cost_usd","cache_known_calls","cache_reported_calls","cache_unknown_calls","partial"]);
  // This fixture uses ordinary names without commas or quotation marks.
  return lines.map((line,index)=>{
    assert.doesNotMatch(line,/[\r\n\uFFFD]|market\/excluded/);
    const values=line.split(",");
    assert.equal(values.length,columns.length);
    const r=Object.fromEntries(columns.map((k,i)=>[k,values[i]]));
    assert.deepEqual([r.from_utc,r.to_utc,r.source,r.metric,r.rank,r.partial],
      [from,to,source,metric,String(index+1),"false"]);
    return r;
  });
}

const usage=r=>[r.input_tokens,r.output_tokens,r.total_tokens,r.cache_read_tokens,r.cache_write_tokens,r.cost_usd];
const archived=r=>[r.archived_calls,r.archived_input_tokens,r.archived_output_tokens,r.archived_cost_usd];
const coverage=r=>[r.cache_known_calls,r.cache_reported_calls,r.cache_unknown_calls];
function checkMonth(rows) {
  assert.deepEqual(rows.map(r=>r.repo),[checkout,shop,planner,docs,cache,config,failed]);
  assert.equal(rows[0].calls,"3");
  assert.deepEqual(usage(rows[0]),["5370","630","6000","200","10","1.625"]);
  assert.deepEqual(archived(rows[0]),["1","5000","500","1.25"]);
  assert.deepEqual(coverage(rows[0]),["3","3","0"]);
  assert.deepEqual(usage(rows[1]),["1500","300","1800","100","","0.625"]);
  assert.deepEqual(archived(rows[1]),["1","","",""]);
  assert.deepEqual(coverage(rows[1]),["0","0","2"]);
  assert.deepEqual(usage(rows[3]),["450","50","500","","","0.125"]);
  assert.deepEqual(coverage(rows[3]),["1","0","0"]);
  assert.deepEqual(usage(rows[5]),["300","0","300","0","0","0"]);
  assert.deepEqual(archived(rows[5]),["0","0","0","0"]);
  const last=rows.at(-1);
  assert.deepEqual([last.missing_calls,last.estimated_calls,last.failed_calls],["1","1","1"]);
  assert.deepEqual(usage(last),["","","","","","12"]);
  assert.deepEqual(archived(last),["1","","","12"]);
  assert.deepEqual(coverage(last),["0","0","0"]);
}

module.exports=async ({page,url,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  const saved=page.viewportSize(),desktop={width:1360,height:880},endpoint=url+"/api/tokens/history";
  const el=id=>page.locator("#tokens-"+id),h=id=>el("history-"+id),rank=id=>h("rank-"+id);
  const csv=rank("csv"),note=rank("csv-note"),rows=rank("rows").locator("li[data-history-repo]");
  const etag='"history.repositories.csv"',headers={ETag:etag,"X-State-Tag":'"repo-state"',"Cache-Control":"no-store"};
  const initial={status:200,headers,json:history},unchanged={status:304,headers};
  const downloads=[],unexpected=[];
  const record=file=>downloads.push(file.suggestedFilename());
  let pending;
  const guard=async route=>{
    const req=route.request(),address=new URL(req.url());
    if(req.method()==="GET" && address.origin===url) {
      if(req.url()===endpoint && pending) {
        const {reply,hold}=pending;
        pending=undefined;
        if(hold) await hold;
        return route.fulfill(reply);
      }
      if(!/^\/api\/(?:v1\/)?(?:state|tokens|tasks)\b/.test(address.pathname) ||
          ["/api/state?view=summary","/api/state?view=token_today"].includes(address.pathname+address.search)) return route.fallback();
    }
    unexpected.push(req.method()+" "+address.pathname);
    return route.abort();
  };
  const read=async (button,reply,prior)=>{
    pending={reply};
    const [response]=await Promise.all([page.waitForResponse(endpoint),button?button.click():
      page.evaluate(()=>window.ForgeNavigation.open("tokens","month"))]);
    assert.equal(response.status(),reply.status);
    assert.equal(response.request().headers()["if-none-match"],prior);
    assert.equal(pending,undefined);
    assert.deepEqual(unexpected,[]);
  };
  const exportRows=async (from,to,source="all",metric="tokens")=>{
    const [file]=await Promise.all([page.waitForEvent("download"),read(csv,unchanged,etag)]);
    const data=await parse(file,from,to,source,metric);
    assert.ok((await note.innerText()).includes("已生成 "+data.length+" 个仓库"));
    return {file,data};
  };
  const shot=async (name,size)=>{
    await page.setViewportSize(size);
    await h("ranking").evaluate(async box=>{
      await document.fonts.ready;
      box.scrollIntoView({block:"start",behavior:"instant"});
      await new Promise(requestAnimationFrame);
    });
    for(const box of [page.locator("html"),el("page"),h("ranking"),csv,note]) {
      assert.ok(await box.evaluate(n=>{
        const rect=n.getBoundingClientRect();
        return rect.width>0 && rect.left>=-1 && rect.right<=innerWidth+1 && n.scrollWidth<=n.clientWidth+1;
      }),"ranking CSV overflow at "+size.width);
    }
    await snap(name);
  };
  page.on("download",record);
  await page.route("**/*",guard);
  try {
    await page.setViewportSize(desktop);
    await read(null,initial);
    await rank("next").click();
    assert.equal(await rows.count(),1);
    assert.equal(await rows.first().getAttribute("data-history-repo"),failed);
    const {file,data}=await exportRows(first,day);
    checkMonth(data);
    if(process.env.UI_SHOTS) await file.saveAs(path.join(process.env.UI_SHOTS,"repo-usage-example.csv"));
    await rank("prev").click();
    assert.equal(await rows.count(),6);
    await shot("token-repo-csv",desktop);
    await shot("mobile-token-repo-csv",{width:320,height:760});

    // Select the non-peak day, then one repository on that day. A new
    // metric and source must describe the current selection in the file.
    await rank("scope").selectOption("point");
    assert.ok((await rank("range").innerText()).includes(peak));
    await h("chart").press("End");
    const selected=await exportRows(day,day);
    assert.deepEqual(selected.data.map(r=>r.repo),[planner,checkout,shop]);
    assert.deepEqual(usage(selected.data[1]),["370","130","500","0","0","0.375"]);
    assert.deepEqual(archived(selected.data[1]),["0","0","0","0"]);
    await rank("rows").locator('button[data-rank-repo="'+checkout+'"]').click();
    await h("kind").selectOption("planning");
    await h("metric").selectOption("cost_usd");
    const single=await exportRows(day,day,"planning","cost_usd");
    assert.deepEqual(single.data.map(r=>r.repo),[checkout]);
    assert.deepEqual(usage(single.data[0]),["70","30","100","0","0","0.25"]);
    await h("earlier").click();
    assert.ok(await rank("empty").isVisible());
    assert.ok(await csv.isDisabled());
    assert.ok(await note.isHidden());
    assert.equal(downloads.length,3);
    await page.setViewportSize(desktop);

    // A stale 304 cannot authorize an export after the source changed.
    await h("reset").click();
    let release;
    pending={reply:unchanged,hold:new Promise(resolve=>{release=resolve;})};
    try {
      const [request]=await Promise.all([page.waitForRequest(endpoint),csv.click()]);
      assert.equal(request.headers()["if-none-match"],etag);
      assert.ok(await csv.isDisabled());
      const aborted=page.waitForEvent("requestfailed",r=>r.url()===endpoint);
      await h("kind").selectOption("task");
      await aborted;
      assert.ok(await csv.isEnabled() && await note.isHidden());
    } finally {
      release();
    }
    const changed={...headers,ETag:'"history.repositories.changed"'};
    for(const [reply,message] of [
      [{status:304,headers:changed},/未能验证/],
      [{status:403,json:{error:"Access revoked"}},/已取消导出/],
      [{status:200,headers:changed,json:{...history,planning:false,rows:[row("market/new",100,20,.25)]}},/可见范围已变化/]
    ]) {
      await read(csv,reply,etag);
      await el("error").filter({hasText:message}).waitFor();
      assert.ok(await el("history").isHidden() && await el("export").isDisabled());
      assert.doesNotMatch(await el("page").textContent(),/market\//);
      await read(el("refresh"),initial);
      await page.waitForSelector("#tokens-history-rank-csv:enabled");
      assert.equal(await h("kind").inputValue(),"task");
      assert.equal(downloads.length,3);
    }
    await read(el("refresh"),{status:200,json:history},etag);
    await note.filter({hasText:"ETag"}).waitFor();
    assert.ok(await csv.isDisabled() && await el("export").isEnabled());
    assert.deepEqual(downloads,[file,selected.file,single.file].map(f=>f.suggestedFilename()));
    assert.deepEqual(unexpected,[]);
  } finally {
    page.off("download",record);
    await page.unroute("**/*",guard);
    await page.setViewportSize(saved);
    if(await el("close").isVisible()) await el("close").click();
    await page.waitForSelector("#task-workspace");
  }
  console.log("Repository CSV revalidation, pagination, archive splits and permission changes verified");
};
