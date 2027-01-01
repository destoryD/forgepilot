"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");
const path=require("node:path");

// Keep the real editor open across a live config change. Dispatch remains
// paused on a disposable volume with a loopback model and no runner.
module.exports=async ({page,url,headers,data,config,startControl,stopControl,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(config.model_endpoint).hostname,"127.0.0.1");
  assert.equal(config.scan_minutes,0);
  const dir=fs.mkdtempSync(path.join(data,"base-")),file=path.join(dir,"config.json");
  const cfg=structuredClone(config),repo=cfg.repositories[0].name,old=cfg.repositories[0].base;
  const fresh="release/next",title="确认分支升级后的任务",step="回归现有流程";
  assert.notEqual(old,fresh);
  const start=async base=>{
    cfg.repositories[0].base=base;
    fs.writeFileSync(file,JSON.stringify(cfg));
    await startControl(dir,file);
  };
  const api=async (name,body)=>{
    const res=await fetch(url+"/api/v1/"+name,{headers,redirect:"error",
      ...(body?{method:"POST",body:JSON.stringify(body)}:{})});
    assert.equal(res.status,200,name);
    return res.json();
  };
  const submit=async (base,status)=>{
    let message="";
    page.once("dialog",d=>{message=d.message();return d.accept();});
    const [res]=await Promise.all([
      page.waitForResponse(r=>r.url()===url+"/api/goals" && r.request().method()==="POST"),
      page.click("#goal-submit")
    ]);
    assert.equal(res.status(),status);
    assert.ok(message.includes(repo) && message.includes(base));
    assert.equal(res.request().postDataJSON().expected_base,base);
    return res.json();
  };
  try {
    await start(old);
    await api("pause",{paused:true});
    assert.ok((await api("state")).paused);
    await page.goto(url+"/#/goals");
    await page.click("#goal-new");
    assert.equal(await page.inputValue("#goal-repo"),repo);
    await page.fill("#goal-title",title);
    await page.fill("[data-goal-title]",step);
    const original=await api("goals",{repo,expected_base:old,title,steps:[{title:step}]});
    assert.ok(original.created);
    await stopControl();
    await start(fresh);
    const before=await api("state");
    assert.ok(before.paused && before.tasks.length===1 && before.running===0);
    assert.match((await submit(old,409)).error,/基准分支/);
    await page.locator("#goal-error").waitFor();
    await page.locator("#goal-base-refresh:enabled").waitFor();
    const after=await api("state");
    assert.equal(after.today_tasks,before.today_tasks);
    assert.deepEqual(after.tasks,before.tasks);
    assert.equal((await api("goals")).goals.length,1);
    await snap("goal-base-conflict");
    page.once("dialog",d=>d.accept());
    await page.click("#goal-base-refresh");
    await page.locator("#goal-base").filter({hasText:fresh}).waitFor();
    assert.equal(await page.inputValue("#goal-title"),title);
    assert.equal(await page.inputValue("[data-goal-title]"),step);
    assert.equal((await api("goals")).goals.length,1);
    const result=await submit(fresh,200);
    assert.ok(result.created && result.id!==original.id);
    await page.locator('[data-goal-id="'+result.id+'"]').waitFor();
    await page.goto("about:blank");
    await stopControl();
    await start(fresh);
    const board=await api("goals"),state=await api("state");
    assert.ok(state.paused && !state.running && state.tasks.length===2 && !state.spent_usd);
    assert.deepEqual(board.goals.map(g=>g.id),[result.id,original.id]);
    assert.equal(board.goals[0].base,fresh);
    assert.ok(board.goals[1].disabled);
    console.log("Live branch conflict, explicit retarget and both paused goals verified across restart");
  } finally {
    await stopControl();
  }
};
