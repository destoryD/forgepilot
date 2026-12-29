"use strict";
const assert=require("node:assert/strict");

// Use only the disposable, paused controller. The plan never gets enabled.
module.exports=async function scheduleLimits({page,url,headers,snap=async()=>{}}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  const endpoint=url+"/api/schedules",original=page.viewportSize();
  const api=async body=>{
    const res=await fetch(endpoint,{headers,redirect:"error",...(body?{method:"POST",body:JSON.stringify(body)}:{})});
    assert.equal(res.status,200);
    return res.json();
  };
  const before=await api();
  assert.equal(before.mode,"live");
  assert.ok(before.paused && !before.storage_fault);
  assert.deepEqual(before.schedules,[]);
  assert.ok(before.scan_limit>1 && before.scan_limit<10000);
  const create="#schedule-max-new",save="#schedule-limit-save",input="#schedule-limit-input";
  const edit='[data-schedule-action="limit"]',row=".schedule-limit-value",conflict="#schedule-limit-conflict";
  const confirmed=async (selector,pattern,ok=true)=>{
    const dialog=page.waitForEvent("dialog").then(async d=>{
      const text=d.message();
      if (ok) await d.accept(); else await d.dismiss();
      assert.match(text,pattern);
    });
    await Promise.all([dialog,page.click(selector)]);
  };
  const post=async (selector,status=200)=>{
    const sent=page.waitForResponse(r=>r.url()===endpoint && r.request().method()==="POST");
    await confirmed(selector,selector===save || selector==="#schedule-submit" ? /模型费用/ : /移除/);
    const res=await sent;
    assert.equal(res.status(),status);
    await page.waitForSelector("#schedule-refresh:enabled");
    return res.request().postDataJSON();
  };
  const layout=async (...selectors)=>{
    for (const selector of selectors) {
      assert.ok(await page.locator(selector).evaluate(el=>el.scrollWidth<=el.clientWidth+1),"overflow "+selector);
    }
  };
  // A second administrator commits while the browser's first save is in flight.
  // This avoids depending on the timing of the board's background refresh.
  let concurrent=false,projectRunning=false;
  const intercept=async route=>{
    const req=route.request();
    if (concurrent && req.method()==="POST") {
      concurrent=false;
      const {id,revision}=req.postDataJSON();
      await api({action:"limit",id,revision,max_new_tasks:1,confirm_live:true});
    }
    if (projectRunning && req.method()==="GET") {
      const res=await route.fetch({maxRedirects:0}),json=await res.json();
      json.scan_limit=0;
      Object.assign(json.schedules[0],{enabled:true,last_status:"running",last_minute:new Date().toISOString(),effective_limit:0});
      return route.fulfill({response:res,json});
    }
    return route.continue();
  };
  await page.route(endpoint,intercept);
  try {
    await page.click('#nav-panel [data-nav="schedules"]');
    await page.waitForSelector("#schedule-submit:enabled");
    await page.fill("#schedule-cron","19 14 29 2 *");
    await page.uncheck("#schedule-enabled");
    for (const raw of ["","-1","1.5","1e2","10001","100000"]) {
      await page.fill(create,raw);
      assert.ok(await page.isDisabled("#schedule-submit"));
      assert.equal(await page.getAttribute(create,"aria-invalid"),"true");
    }
    await page.fill(create,"10000");
    const effective="每次最多新增 "+before.scan_limit+" 项";
    assert.ok((await page.innerText("#schedule-max-help")).includes(effective));
    await confirmed("#schedule-submit",/模型费用/,false);
    assert.deepEqual((await api()).schedules,[]);
    const created=await post("#schedule-submit");
    assert.equal(created.max_new_tasks,10000);
    assert.equal(created.enabled,false);
    assert.equal(created.confirm_live,true);
    const [plan]=(await api()).schedules;
    assert.match(plan.revision,/^[a-f0-9]{64}$/);
    assert.equal(plan.effective_limit,before.scan_limit);
    assert.equal(await page.innerText(row),"计划上限 10000 项 · "+effective);
    await snap("schedule-limits");
    await page.click(edit);
    assert.equal(await page.inputValue(input),"10000");
    assert.ok(await page.isDisabled(save));
    await page.fill(input,"10001");
    assert.ok(await page.isDisabled(save));
    await page.fill(input,"2");
    await confirmed("#schedule-close",/放弃/,false);
    await confirmed("#schedule-limit-cancel",/放弃/,false);
    await page.click("#schedule-refresh");
    await page.waitForSelector("#schedule-refresh:enabled");
    assert.equal(await page.inputValue(input),"2");
    await confirmed(save,/模型费用/,false);
    assert.equal((await api()).schedules[0].revision,plan.revision);
    concurrent=true;
    const stale=await post(save,409);
    assert.equal(stale.revision,plan.revision);
    await page.waitForSelector(conflict);
    assert.ok(await page.isDisabled(save));
    assert.equal(await page.inputValue(input),"2");
    await page.click("#schedule-refresh");
    await page.waitForSelector("#schedule-refresh:enabled");
    assert.equal(await page.innerText(row),"计划上限 1 项 · 每次最多新增 1 项");
    assert.ok(await page.isDisabled(save));
    assert.equal(await page.inputValue(input),"2");
    await confirmed("#schedule-limit-reload",/放弃/,false);
    assert.equal(await page.inputValue(input),"2");
    await confirmed("#schedule-limit-reload",/放弃/);
    await page.waitForSelector(conflict,{state:"hidden"});
    assert.equal(await page.inputValue(input),"1");
    const current=(await api()).schedules[0];
    assert.notEqual(current.revision,plan.revision);
    await page.fill(input,"0");
    assert.ok((await page.innerText("#schedule-limit-help")).includes(effective));
    await page.setViewportSize({width:375,height:812});
    await page.evaluate(async()=>{
      document.documentElement.dataset.theme="dark";
      await new Promise(requestAnimationFrame);
      await Promise.all(document.getAnimations().filter(a=>a instanceof CSSTransition).map(a=>a.finished.catch(()=>{})));
    });
    await layout("#schedules-dialog","#schedules-dialog .body","#schedule-limit-editor","#schedule-list",".schedule-ops");
    await snap("mobile-schedule-limits");
    assert.deepEqual(await post(save),{action:"limit",id:plan.id,revision:current.revision,max_new_tasks:0,confirm_live:true});
    assert.equal(await page.innerText(row),"继承全局上限 · "+effective);
    const [saved]=(await api()).schedules;
    assert.equal(saved.enabled,false);
    assert.equal(saved.max_new_tasks??0,0);
    assert.equal(saved.effective_limit,before.scan_limit);
    await page.setViewportSize({width:320,height:700});
    await layout("#schedules-dialog .body","#schedule-form","#schedule-list",".schedule-ops");
    // Project the busy/unlimited presentation without actually starting a scan.
    projectRunning=true;
    await page.click("#schedule-refresh");
    await page.waitForSelector(edit+":disabled");
    await page.waitForSelector("#schedule-refresh:enabled");
    assert.ok(await page.isDisabled(edit));
    assert.match(await page.innerText(row),/无单次上限/);
    projectRunning=false;
    await page.click("#schedule-refresh");
    await page.waitForSelector(edit+":enabled");
    await post('[data-schedule-action="remove"]');
    await page.click("#schedule-close");
    assert.deepEqual((await api()).schedules,[]);
    console.log("Schedule caps, live confirmation, concurrent edits, reload, busy lock and mobile layouts verified");
  } finally {
    await page.unroute(endpoint,intercept);
    await page.setViewportSize(original);
    await page.reload();
    await page.waitForSelector("#rows .task-link");
  }
};
