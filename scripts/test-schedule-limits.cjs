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
  let concurrent=false,projectedRun,offline=false;
  const intercept=async route=>{
    const req=route.request();
    if (offline && req.method()==="GET") return route.fulfill({status:503,json:{error:"同步失败"}});
    if (concurrent && req.method()==="POST") {
      concurrent=false;
      const {id,revision}=req.postDataJSON();
      await api({action:"limit",id,revision,max_new_tasks:1,confirm_live:true});
    }
    if (projectedRun && req.method()==="GET") {
      const res=await route.fetch({maxRedirects:0}),json=await res.json();
      json.scan_limit=0;
      Object.assign(json.schedules[0],{enabled:true,effective_limit:0,...projectedRun});
      return route.fulfill({response:res,json});
    }
    return route.continue();
  };
  await page.route(endpoint,intercept);
  try {
    await page.click('#nav-panel [data-nav="schedules"]');
    await page.waitForSelector("#schedule-submit:enabled");
    assert.ok(before.remaining>0);
    assert.equal(await page.innerText("#schedule-quota"),
      "全局任务名额 · "+before.quota_day+" UTC · 剩余 "+before.remaining+" 项，按实际入队扣减。");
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
    assert.equal(await page.locator(".schedule-next-group").count(),0);
    await snap("schedule-limits");
    await page.click(edit);
    assert.equal(await page.inputValue(input),"10000");
    assert.ok(await page.isDisabled(save));
    await page.fill(input,"10001");
    assert.ok(await page.isDisabled(save));
    await page.fill(input,"2");
    await confirmed("#schedule-close",/放弃/,false);
    await confirmed("#schedule-limit-cancel",/放弃/,false);
    offline=true;
    await page.click("#schedule-refresh");
    await page.waitForSelector("#schedule-error");
    assert.ok(await page.isHidden("#schedule-quota"));
    assert.equal(await page.inputValue(input),"2");
    offline=false;
    await page.click("#schedule-refresh");
    await page.waitForSelector("#schedule-refresh:enabled");
    assert.ok(await page.isVisible("#schedule-quota") && await page.isHidden("#schedule-error"));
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
    // Keep the plan and minute fixed. A change in the count evidence alone
    // must update the row, without enabling the real plan or starting a scan.
    const last=page.locator(".schedule-last-run"),last_minute=new Date().toISOString();
    const showRun=async (last_status,last_added,last_added_known,expected)=>{
      projectedRun={last_minute,last_status,last_added,last_added_known};
      await page.click("#schedule-refresh");
      await page.waitForSelector("#schedule-refresh:enabled");
      assert.ok(await page.isHidden("#schedule-error"));
      assert.equal((await last.innerText()).split(" UTC · ")[1],expected);
    };
    await showRun("running",0,undefined,"扫描中 · 新增数未核实");
    await page.waitForSelector(edit+":disabled");
    assert.ok(await page.isDisabled(edit));
    assert.match(await page.innerText(row),/无单次上限/);
    assert.equal(await page.locator(".schedule-next-group").count(),0);
    await showRun("running",1,true,"扫描中 · 新增 1 项");
    assert.ok(await page.isDisabled(edit));
    await showRun("interrupted",1,true,"服务中断 · 新增 1 项");
    assert.ok(await page.isEnabled(edit));
    await showRun("interrupted",0,true,"服务中断 · 新增 0 项");
    await showRun("interrupted",0,undefined,"服务中断 · 新增数未核实");
    await layout("#schedule-list",".schedule-last-run",".schedule-ops");
    await last.evaluate(el=>el.scrollIntoView({block:"center",behavior:"instant"}));
    await snap("mobile-schedule-interrupted");
    await showRun("interrupted",1,false,"服务中断 · 新增数未核实");
    await showRun("interrupted",1,"true","服务中断 · 新增数未核实");
    await showRun("interrupted",undefined,true,"服务中断 · 新增数未核实");
    await showRun("interrupted",null,true,"服务中断 · 新增数未核实");
    await showRun("interrupted",-1,true,"服务中断 · 新增数未核实");
    await showRun("ok",0,undefined,"完成 · 新增 0 项");
    await showRun("failed",1,undefined,"扫描失败 · 新增 1 项");
    await showRun("coalesced",0,undefined,"已合并同一时段的扫描 · 新增 0 项");
    projectedRun=undefined;
    await page.click("#schedule-refresh");
    await page.waitForSelector("#schedule-refresh:enabled");
    await page.waitForSelector(edit+":enabled");
    assert.equal(await last.innerText(),"尚未执行");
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

// The demo is already running. Both expressions first match on the first
// day of the month after next, well outside this disposable server's lifetime.
module.exports.demo=async function scheduleGroups({page,url,snap=async()=>{}}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  const api=body=>page.evaluate(command=>window.pilotAPI("schedules",command),body);
  const before=await api(),original=page.viewportSize();
  assert.equal(before.mode,"demo");
  assert.ok(!before.paused && !before.storage_fault);
  assert.deepEqual(before.schedules,[]);
  assert.ok(!before.scan_limit || before.scan_limit>=2);
  const month=(new Date().getUTCMonth()+2)%12+1;
  const ids=[],hints=page.locator(".schedule-next-group");
  const refresh=async()=>{
    await page.click("#schedule-refresh");
    await page.waitForSelector("#schedule-refresh:enabled");
    assert.ok(await page.isHidden("#schedule-error"));
  };
  const add=async (days,limit)=>{
    const {id}=await api({action:"create",repo:"demo/checkout",source:"todo",enabled:true,
      cron:"17 9 "+days+" "+month+" *",max_new_tasks:limit});
    ids.push(id);
    await refresh();
  };
  try {
    await add("1",2);
    assert.equal(await page.locator("[data-schedule-id]").count(),1);
    assert.equal(await hints.count(),0);
    await add("1,15",1);
    const {schedules}=await api();
    assert.equal(schedules.length,2);
    assert.equal(schedules[0].next_run,schedules[1].next_run);
    assert.ok(Date.parse(schedules[0].next_run)>Date.now()+86400000);
    for (const s of schedules) {
      const limit=s.id===ids[0]?2:1;
      assert.equal(s.max_new_tasks,limit);
      assert.equal(s.effective_limit,limit);
      assert.deepEqual(s.next_group,{plans:2,effective_limit:1});
      const row=page.locator('[data-schedule-id="'+s.id+'"]');
      assert.equal(await row.locator(".schedule-limit-value").innerText(),"计划上限 "+limit+" 项 · 每次最多新增 "+limit+" 项");
      assert.equal(await row.locator(".schedule-next-group").innerText(),"下次预计合并 2 条计划，合计最多新增 1 项");
    }
    for (const [width,height,name] of [[1360,880,"schedule-next-group"],[320,740,"mobile-schedule-next-group"]]) {
      await page.setViewportSize({width,height});
      await page.locator("#schedule-list").evaluate(el=>el.scrollIntoView({block:"center"}));
      assert.ok(await page.locator("html,#schedules-dialog,#schedule-list,.schedule-next-group").evaluateAll(els=>els.every(el=>{
        const rect=el.getBoundingClientRect();
        return el.clientWidth>0 && el.scrollWidth<=el.clientWidth+1 && rect.left>=-1 && rect.right<=innerWidth+1;
      })),"schedule forecast overflow at "+width);
      if (width===320) {
        assert.ok(await page.locator(".schedule-ops").evaluateAll(ops=>ops.length===2 && ops.every(group=>{
          const controls=Array.from(group.querySelectorAll("button"),b=>b.getBoundingClientRect());
          return controls.length===3 && controls.every(r=>r.width>0 && r.top===controls[0].top);
        })),"mobile actions must share one row");
      }
      await snap(name);
    }
    if (!before.scan_limit) {
      for (const {id,revision} of schedules) await api({action:"limit",id,revision,max_new_tasks:0});
      await refresh();
      assert.deepEqual(await hints.allInnerTexts(),Array(2).fill("下次预计合并 2 条计划，无单次上限"));
    }
    await page.click('[data-schedule-id="'+ids[1]+'"] [data-schedule-action="disable"]');
    await page.waitForSelector('[data-schedule-action="enable"]');
    assert.equal(await hints.count(),0);
    const after=await api();
    assert.ok(after.schedules.every(s=>!s.next_group));
    assert.ok(!after.schedules.find(s=>s.id===ids[1]).next_run);
  } finally {
    await page.setViewportSize(original);
    for (const id of ids) await api({action:"remove",id});
    await refresh();
    await page.waitForSelector("#schedule-list .schedule-empty");
    assert.deepEqual((await api()).schedules,before.schedules);
  }
  console.log("Real demo schedule overlap, separate plan limits, disable and 320px layout verified");
};
