// Real quota and lookup responses on a private copy of the paused live
// fixture. The original planner receipt predates this controller and its quota.
"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");
const path=require("node:path");

module.exports=async ({page,url,data,headers,plans,receipt,input,startControl,stopControl,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  const source=path.join(data,"live.json"), original=fs.readFileSync(source);
  const seed=JSON.parse(original),{repo,title,description}=input;
  assert.ok(seed.mode==="live" && seed.paused && !seed.inflight_calls && !seed.pending);
  assert.equal(seed.goal_plans.length,1);
  assert.equal(plans.length,1);
  const dir=fs.mkdtempSync(path.join(data,"quota-")), volume=path.join(dir,"live.json");
  fs.writeFileSync(volume,original,{flag:"wx"});
  const api=async (name,body)=>{
    const res=await fetch(url+"/api/v1/"+name,{headers,redirect:"error",
      ...(body?{method:"POST",body:JSON.stringify(body)}:{})});
    assert.equal(res.status,200,name);
    return res.json();
  };
  // Let a pending UTC reset finish before reserving the last daily slot.
  const untilReset=86400000-Date.now()%86400000;
  if (untilReset<20000) await new Promise(resolve=>setTimeout(resolve,untilReset+50));
  await startControl(dir);
  const before=await api("state"), settings=await api("settings");
  assert.ok(before.paused && before.running===0 && before.tasks.every(t=>!t.attempt));
  await api("settings",{revision:settings.revision,values:{daily_tasks:before.today_tasks+1}});
  assert.equal((await api("goals")).remaining,1);
  const schedules=await api("schedules");
  assert.equal(schedules.remaining,1);
  assert.match(schedules.quota_day,/^\d{4}-\d{2}-\d{2}$/);
  await api("tasks",{repo,title:"占用最后一个任务名额"});
  const full=await api("state");
  assert.equal(full.today_tasks,before.today_tasks+1);
  assert.equal(full.tasks.length,before.tasks.length+1);
  assert.ok(full.paused && full.tasks.every(t=>!t.attempt));
  await stopControl();
  await startControl(dir);

  const posts=[], track=req=>{
    if (req.method()==="POST" && req.url().startsWith(url+"/api/")) posts.push(req.url());
  };
  page.on("request",track);
  const size=page.viewportSize();
  try {
    const quota=page.locator("#schedule-quota");
    await page.goto(url+"/#/schedules");
    await quota.waitFor();
    assert.equal(await quota.innerText(),"全局任务名额 · "+schedules.quota_day+" UTC · 名额已用完，定时计划会跳过扫描。");
    assert.equal((await api("schedules")).remaining,0);
    assert.match(await page.innerText("#schedule-note"),/调度已暂停/);
    for (const [width,height,name] of [[1360,880,"schedule-quota"],[320,740,"mobile-schedule-quota"]]) {
      await page.setViewportSize({width,height});
      await quota.scrollIntoViewIfNeeded();
      assert.ok(await quota.evaluate(el=>el.scrollWidth<=el.clientWidth+1 && el.getBoundingClientRect().right<=innerWidth));
      await snap(name);
    }
    await page.setViewportSize(size);
    await page.goto("about:blank");
    console.log("Real exhausted daily schedule quota after restart at 1360px and 320px verified");
    const board=page.waitForResponse(r=>r.url()===url+"/api/goals?view=summary" && r.request().method()==="GET");
    await page.goto(url+"/#/goals");
    const goals=await (await board).json();
    assert.ok(goals.paused && goals.remaining===0);
    await page.waitForSelector("#goal-recover");
    assert.ok(await page.isDisabled("#goal-new"));
    await page.click("#goal-recover");
    await page.waitForSelector("#goal-recover-note");
    assert.equal(await page.inputValue("#goal-repo"),repo);
    await page.fill("#goal-title",title);
    await page.fill("#goal-description",description);
    const lookup=url+"/api/goals/plan/lookup";
    const pending=page.waitForResponse(r=>r.url()===lookup && r.request().method()==="POST");
    await page.click("#goal-plan-lookup");
    const response=await pending;
    assert.equal(response.status(),200);
    assert.deepEqual(response.request().postDataJSON(),{repo,title,description});
    assert.deepEqual(await response.json(),{...receipt,replayed:true,remaining:0});
    await page.waitForSelector("#goal-plan-results");
    assert.equal(await page.locator("#goal-plan-list li").count(),receipt.steps.length);
    assert.equal(await page.locator("#goal-plan-list input,[data-goal-title]").count(),0);
    for (const selector of ["#goal-plan-preview","#goal-plan-confirm","#goal-plan-apply","#goal-submit"]) {
      assert.ok(await page.isHidden(selector),selector+" available at zero quota");
    }
    assert.deepEqual(posts,[lookup]);
    const after=await api("state");
    assert.ok(after.paused && after.running===0);
    assert.equal(after.today_tasks,full.today_tasks);
    assert.equal(after.spent_usd,before.spent_usd);
    assert.deepEqual(after.tasks,full.tasks);
  } finally {
    page.off("request",track);
    await page.setViewportSize(size);
    await page.goto("about:blank");
    await stopControl();
  }
  const saved=JSON.parse(fs.readFileSync(volume));
  assert.deepEqual(saved.goal_plans,seed.goal_plans);
  assert.deepEqual(saved.goals,seed.goals);
  assert.equal(plans.length,1);
  assert.ok(original.equals(fs.readFileSync(source)),"quota test changed the original volume");
  console.log("Real last slot consumed, read-only planning recovery verified after restart without new charges");
};
