// Exercise the real controller, disk state and local model adapter together.
// No intercepted API responses. Only the disposable index is pre-seeded.
"use strict";
const assert=require("node:assert/strict");
const {createHash}=require("node:crypto");
const fs=require("node:fs");

module.exports=async ({page,url,repo,volume,headers,plans,startControl,stopControl,snap})=>{
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(plans.length,1);
  assert.deepEqual(repo.paths,["internal/"]);
  const selected=["internal/billing/fees.go","internal/orders/status.go"];
  const symbol="AccountInternalMarker", omit="internal/other.go";
  const hash=source=>createHash("sha256").update(JSON.stringify(source)).digest("hex");
  const scope=hash([repo.name,repo.base,repo.paths,repo.exclude_paths]);
  const index={scope,sha:"c".repeat(40),indexed_at:new Date().toISOString(),truncated:false,
    files:[...selected,omit].sort().map(path=>({path,language:"Go",symbols:[{name:symbol,line:1}]}))};
  const title="核对手续费的归档逻辑",description="先核对订单，再补充计费回归。";
  const reload=async seed=>{
    await page.goto("about:blank");
    await stopControl();
    const state=JSON.parse(fs.readFileSync(volume,"utf8"));
    assert.equal(state.mode,"live");
    assert.equal(state.tasks?.length||0,0);
    if (seed) {
      assert.ok(!state.knowledge);
      state.knowledge={[repo.name]:index};
      fs.writeFileSync(volume,JSON.stringify(state));
    } else {
      assert.equal(state.goal_plans.length,2);
      const receipts=JSON.stringify(state.goal_plans);
      for (const field of [...selected,title,description,symbol,omit]) assert.ok(!receipts.includes(field));
    }
    await startControl();
    await page.goto(url+"/#/goals");
    await page.click("#goal-new");
    assert.equal(await page.inputValue("#goal-repo"),repo.name);
    await page.fill("#goal-title",title);
    await page.fill("#goal-description",description);
    await page.click("#goal-plan summary");
    await page.check("#goal-index-enable");
    await page.waitForSelector("#goal-index-results input");
    for (const path of seed?[...selected].reverse():selected) {
      await page.check('#goal-index-results input[value="'+path+'"]');
    }
  };
  await reload(true);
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
  await reload(false);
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
};
