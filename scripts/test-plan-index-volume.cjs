// Exercise the real controller, disk state and local model adapter together.
// No intercepted API responses. Only the disposable index is seeded and evicted.
"use strict";
const assert=require("node:assert/strict");
const {createHash}=require("node:crypto");
const fs=require("node:fs");
const os=require("node:os");
const path=require("node:path");

module.exports=async ({page,url,repo,volume,headers,plans,startControl,stopControl,snap})=>{
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(plans.length,1);
  assert.deepEqual(repo.paths,["internal/"]);
  const selected=["internal/billing/fees.go","internal/orders/status.go"];
  const symbol="AccountInternalMarker", omit="internal/other.go";
  const hash=source=>createHash("sha256").update(JSON.stringify(source)).digest("hex");
  const scope=hash([repo.name,repo.base,repo.paths,repo.exclude_paths]);
  const index={scope,sha:"c".repeat(40),indexed_at:new Date().toISOString(),truncated:false,
    files:[...selected,omit].sort().map(path=>({path,language:"Go",symbols:[{name:symbol,line:1}]}))};
  const title="核对手续费的归档逻辑",description="先核对订单，再补充计费回归。";
  const reload=async mode=>{
    await page.goto("about:blank");
    await stopControl();
    // liveCatalog creates this nested temporary copy, never edit its parent.
    const relative=path.relative(fs.realpathSync(os.tmpdir()),fs.realpathSync(volume));
    assert.match(relative.split(path.sep).join("/"),/^forgepilot-ui-[a-zA-Z0-9]{6}\/index-[a-zA-Z0-9]{6}\/live\.json$/);
    const stat=fs.lstatSync(volume);
    assert.ok(stat.isFile() && stat.nlink===1);
    const state=JSON.parse(fs.readFileSync(volume,"utf8"));
    assert.equal(state.mode,"live");
    assert.equal(state.tasks?.length||0,0);
    if (mode==="seed") {
      assert.ok(!state.knowledge);
      state.knowledge={[repo.name]:index};
      fs.writeFileSync(volume,JSON.stringify(state));
    } else {
      assert.equal(state.goal_plans.length,2);
      const receipts=JSON.stringify(state.goal_plans);
      for (const field of [...selected,title,description,symbol,omit]) assert.ok(!receipts.includes(field));
      if (mode==="evict") {
        assert.deepEqual(Object.keys(state.knowledge),[repo.name]);
        assert.equal(state.knowledge[repo.name].scope,scope);
        assert.equal(state.knowledge[repo.name].sha,index.sha);
        delete state.knowledge[repo.name];
        fs.writeFileSync(volume,JSON.stringify(state));
      }
    }
    await startControl();
    await page.goto(url+"/#/goals");
    await page.click("#goal-new");
    assert.equal(await page.inputValue("#goal-repo"),repo.name);
    await page.fill("#goal-title",title);
    await page.fill("#goal-description",description);
    await page.click("#goal-plan summary");
    if (mode==="evict") return;
    await page.check("#goal-index-enable");
    await page.waitForSelector("#goal-index-results input");
    for (const file of mode==="seed"?[...selected].reverse():selected) {
      await page.check('#goal-index-results input[value="'+file+'"]');
    }
  };
  await reload("seed");
  const quote=page.waitForResponse(r=>r.url()===url+"/api/goals/plan/preview");
  await page.click("#goal-plan-preview");
  const data=await (await quote).json();
  assert.deepEqual(data.context_paths,selected);
  assert.ok(data.prompt_bytes>0 && data.prompt_bytes<=8192);
  await page.waitForSelector("#goal-index-quote");
  assert.ok(await page.isDisabled("#goal-plan-confirm"));
  assert.equal(plans.length,1);
  await page.locator("#goal-index-enable").evaluate(box=>box.closest("#goal-index-picker").scrollIntoView({block:"center"}));
  await snap("plan-picker");
  await page.check("#goal-index-confirm");
  const paid=page.waitForResponse(r=>r.url()===url+"/api/goals/plan");
  await page.click("#goal-plan-confirm");
  const receipt=await (await paid).json();
  assert.equal(receipt.replayed,false);
  assert.ok(receipt.cost_usd>0);
  await page.waitForSelector("#goal-plan-results");
  assert.equal(plans.length,2);
  const {messages}=plans[1];
  assert.deepEqual(messages.map(m=>m.role),["system","user"]);
  assert.deepEqual(JSON.parse(messages[1].content),{title,description,context_paths:selected});
  assert.equal(messages.reduce((n,m)=>n+Buffer.byteLength(m.content),0),data.prompt_bytes);
  for (const field of [symbol,omit,repo.name,index.sha,index.indexed_at]) assert.ok(!JSON.stringify(plans[1]).includes(field));
  const current=async()=>(await (await fetch(url+"/api/state",{headers})).json()).spent_usd;
  const total=await current();
  assert.ok(total>=receipt.cost_usd);
  page.once("dialog",dialog=>dialog.accept());
  await page.click("#goal-close");
  await reload("restart");
  const read=page.waitForResponse(r=>r.url()===url+"/api/goals/plan/lookup");
  await page.click("#goal-plan-lookup");
  const draft=await (await read).json();
  assert.ok(draft.replayed);
  assert.deepEqual(draft.steps,receipt.steps);
  await page.waitForSelector("#goal-plan-results");
  assert.equal(plans.length,2);
  assert.equal(await current(),total);
  const catalog=await (await fetch(url+"/api/v1/providers",{headers})).json();
  const usage=catalog.providers.find(p=>p.id==="default").usage;
  assert.equal(usage.calls,2);
  assert.equal(usage.planning_calls,2);
  assert.ok(Math.abs(usage.cost_usd-total)<1e-10);
  page.once("dialog",dialog=>dialog.accept());
  await page.click("#goal-close");
  console.log("Real local index, exact planner payload, single charge and read-only restart recovery verified");

  await reload("evict");
  const knowledge=await fetch(url+"/api/knowledge?"+new URLSearchParams({repo:repo.name,kind:"files"}),{headers});
  assert.equal(knowledge.status,200);
  assert.equal((await knowledge.json()).indexed,false);
  const lookup=url+"/api/goals/plan/lookup", input={repo:repo.name,title,description,context_paths:selected};
  const anonymous=await fetch(lookup,{method:"POST",headers:{"Content-Type":"application/json"},
    body:JSON.stringify(input),redirect:"error"});
  assert.equal(anonymous.status,401);
  const denied=await anonymous.text();
  for (const value of [...selected,...receipt.steps.map(s=>s.title)]) assert.ok(!denied.includes(value));

  const posts=[];
  const track=req=>{
    if (req.method()==="POST" && req.url().startsWith(url+"/api/")) posts.push(req.url());
  };
  const noBilling=async()=>{
    for (const button of ["#goal-plan-preview","#goal-plan-confirm"]) {
      assert.ok(await page.isHidden(button) || await page.isDisabled(button),button+" is available for manual paths");
    }
  };
  const recover=async(paths,status)=>{
    await page.fill("#goal-original-paths",paths.join("\n"));
    await noBilling();
    const response=page.waitForResponse(r=>r.url()===lookup && r.request().method()==="POST");
    await page.click("#goal-plan-lookup");
    const result=await response;
    assert.equal(result.status(),status);
    const body=result.request().postDataJSON();
    assert.deepEqual({...body,context_paths:[...body.context_paths].sort()},{...input,context_paths:[...paths].sort()});
    await page.waitForSelector('#goal-plan[aria-busy="false"]');
    await noBilling();
    return result.json();
  };
  page.on("request",track);
  try {
    await page.check("#goal-original-enable");
    assert.ok(await page.isDisabled("#goal-plan-lookup"));
    const wrong=[selected[0],omit];
    const missed=await recover(wrong,404);
    assert.ok(!missed.steps);
    await page.waitForSelector("#goal-plan-status.problem");
    assert.ok(await page.isHidden("#goal-plan-results"));
    assert.equal(await page.inputValue("#goal-original-paths"),wrong.join("\n"));
    assert.match(await page.innerText("#goal-plan summary"),/不调用模型/);
    const message=await page.locator("#goal-plan-status").boundingBox();
    const footer=await page.locator("#goal-form footer").boundingBox();
    assert.ok(message.y>=0 && message.y+message.height<=footer.y+1,"Lookup error obscured by task editor");
    await snap("goal-recovery-paths");
    const found=await recover([...selected].reverse(),200);
    assert.ok(found.replayed && found.remaining>0);
    assert.deepEqual(found.steps,receipt.steps);
    assert.equal(found.cost_usd,receipt.cost_usd);
    await page.waitForSelector("#goal-plan-results");
    const list=await page.innerText("#goal-plan-list");
    for (const step of receipt.steps) assert.ok(list.includes(step.title));
    assert.deepEqual(posts,[lookup,lookup]);
    assert.equal(plans.length,2);
    assert.equal(await current(),total);
  } finally {
    page.off("request",track);
  }
  page.once("dialog",dialog=>dialog.accept());
  await page.click("#goal-close");
  await page.waitForSelector("#task-workspace");
  console.log("Original paths recover the authorized draft after index eviction without another quote or charge");
};
