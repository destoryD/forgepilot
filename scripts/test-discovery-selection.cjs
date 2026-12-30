"use strict";

const assert=require("node:assert/strict");
const fs=require("node:fs");
const path=require("node:path");
const {randomBytes}=require("node:crypto");
const {spawn}=require("node:child_process");
const {setTimeout:delay}=require("node:timers/promises");

// Exercise selective admission on a separate paused demo volume. Only the
// two refusal responses are simulated. Both the admission and its replay
// reach the real controller, including the request whose response is lost.
module.exports=async ({page,data,localAddress,snap,stop})=>{
  const addr=await localAddress(),url="http://"+addr,viewport=page.viewportSize();
  assert.match(addr,/^127\.0\.0\.1:\d+$/);
  const dir=fs.mkdtempSync(path.join(path.resolve(data),"selection-"));
  const token=randomBytes(32).toString("hex");
  const headers={Authorization:"Bearer "+token,"Content-Type":"application/json"};
  const env=Object.fromEntries(Object.entries(process.env).filter(([k])=>!/^FORGEPILOT_/i.test(k)));
  const server=spawn(path.resolve(env.PILOT_BIN),["-listen",addr,"-data",dir],{
    env:{...env,FORGEPILOT_TOKEN:token},windowsHide:true,stdio:"inherit"
  });
  const api=async (name,body)=>{
    const res=await fetch(url+"/api/v1/"+name,{headers,redirect:"error",
      ...(body?{method:"POST",body:JSON.stringify(body)}:{})});
    assert.equal(res.status,200,name);
    return res.json();
  };
  const scope={repo:"demo/checkout",source:""};
  const endpoint=(req,name)=>{
    const u=new URL(req.url());
    return req.method()==="POST" && u.origin===url && !u.search &&
      (u.pathname==="/api/scan/"+name || u.pathname==="/api/v1/scan/"+name);
  };
  const visible=s=>page.locator(s).waitFor();
  const click=s=>page.locator(s).click();
  const row=i=>page.locator('input[type="checkbox"][data-discovery-index="'+i+'"]');
  const checked=async indices=>assert.deepEqual(await page.locator("#discovery-list input[data-discovery-index]:checked")
    .evaluateAll(items=>items.map(el=>Number(el.dataset.discoveryIndex))),indices);
  const sent=[],unexpected=[];
  let next="",accepted;
  const guard=async route=>{
    const req=route.request(), u=new URL(req.url());
    if(u.origin===url && ["GET","HEAD"].includes(req.method()))return route.fallback();
    if(endpoint(req,"preview") && next==="preview"){
      next="";
      return route.fallback();
    }
    if(endpoint(req,"selected") && ["stale","limited","lose","replay"].includes(next)){
      const action=next;
      next="";
      sent.push(req.postDataJSON());
      if(action==="stale")return route.fulfill({status:409,json:{code:"conflict",error:"扫描内容变化，请重新预览"}});
      if(action==="limited")return route.fulfill({status:429,headers:{"Retry-After":"1"},json:{code:"rate_limited",error:"请稍后重试"}});
      if(action==="lose"){
        const res=await route.fetch({maxRedirects:0});
        accepted={status:res.status(),body:await res.json()};
        return route.abort("failed");
      }
      return route.fallback();
    }
    unexpected.push(req.method()+" "+(u.origin===url?u.pathname:"external"));
    return route.abort("blockedbyclient");
  };
  const preview=async ()=>{
    await visible("#discovery-preview:enabled");
    next="preview";
    const [response]=await Promise.all([
      page.waitForResponse(r=>endpoint(r.request(),"preview")),click("#discovery-preview")
    ]);
    assert.equal(response.status(),200);
    assert.deepEqual(response.request().postDataJSON(),scope);
    const result=await response.json();
    assert.equal(result.mode,"demo");
    assert.match(result.preview_id,/^[0-9a-f]{64}$/);
    assert.equal(result.items.length,3);
    assert.equal(new Set(result.items.map(x=>x.title)).size,3);
    await visible("#discovery-result");
    await visible("#discovery-submit:enabled");
    await checked([]);
    assert.ok(await page.isDisabled("#discovery-selected"));
    return result;
  };
  const choose=async ()=>{
    // Click in reverse order. The request must still use discovery order.
    await row(3).check();
    await row(1).check();
    await checked([1,3]);
    await visible("#discovery-selected:enabled");
  };
  const confirm=async quote=>{
    await click("#discovery-selected");
    await visible("#confirm[open] #confirm-action:enabled");
    const text=await page.innerText("#confirm-copy");
    for(const [i,item] of quote.items.entries())assert.equal(text.includes(item.title),i!==1);
    assert.ok(!await page.isVisible("#scan-preview-link"));
  };
  const send=async (action,quote,status)=>{
    await confirm(quote);
    const count=sent.length;
    next=action;
    const [event]=await Promise.all([
      action==="lose"?page.waitForEvent("requestfailed",req=>endpoint(req,"selected")):
        page.waitForResponse(r=>endpoint(r.request(),"selected")),
      click("#confirm-action")
    ]);
    assert.equal(sent.length,count+1);
    const body=sent[count];
    assert.match(body.idempotency_key,/^[a-zA-Z0-9_-]{16,80}$/);
    assert.deepEqual(body,{...scope,preview_id:quote.preview_id,indices:[1,3],idempotency_key:body.idempotency_key});
    if(action!=="lose")assert.equal(event.status(),status);
    if(action==="replay")return event.json();
    await visible("#discovery-status.error");
    if(action!=="stale"){
      await visible("#discovery-selected:enabled");
      await checked([1,3]);
    }
  };
  try {
    for(let i=0;i<60;i++){
      if(server.exitCode!==null)throw new Error("Demo controller exited before readiness");
      try {if((await fetch(url+"/readyz",{redirect:"error"})).ok)break;}catch{}
      await delay(100);
    }
    const initial=await api("state");
    assert.equal(initial.mode,"demo");
    assert.equal(initial.tasks?.length||0,0);
    await api("pause",{paused:true});
    assert.ok((await api("state")).paused);
    await page.route("**/*",guard);
    await page.setViewportSize({width:1360,height:880});
    await page.goto(url+"/#/discovery");
    await page.fill("#token",token);
    await click("#login-form .primary");
    await visible("#discovery-page[open]");
    const first=await preview();
    assert.equal(first.eligible,3);
    await click("#discovery-select-page");
    await checked([1,2,3]);
    await click("#discovery-clear");
    await checked([]);
    await choose();
    await page.selectOption("#discovery-filter","duplicate");
    await visible("#discovery-empty");
    await page.selectOption("#discovery-filter","");
    await checked([1,3]);
    await snap("discovery-selected");
    for(const width of [375,320]){
      await page.setViewportSize({width,height:812});
      await page.locator("#discovery-selected").scrollIntoViewIfNeeded();
      for(const selector of ["html","body","#discovery-page","#discovery-list","#discovery-selected"]){
        assert.ok(await page.locator(selector).evaluate(el=>{
          const b=el.getBoundingClientRect();
          return el.scrollWidth<=el.clientWidth+1 && b.left>=-1 && b.right<=innerWidth+1;
        }),selector+" overflows at "+width+"px");
      }
      if(width===375)await snap("mobile-discovery-selected");
    }
    await confirm(first);
    assert.ok(await page.locator("#confirm").evaluate(el=>el.scrollWidth<=el.clientWidth+1));
    await click("#confirm footer [data-close]");
    await checked([1,3]);
    assert.deepEqual(sent,[]);
    assert.deepEqual(unexpected,[]);

    await send("stale",first,409);
    await page.locator("#discovery-result").waitFor({state:"hidden"});
    assert.equal(await page.locator("#discovery-list input[data-discovery-index]").count(),0);
    const fresh=await preview();
    await choose();
    await send("limited",fresh,429);
    assert.equal((await api("state")).today_tasks,0);
    await send("lose",fresh);
    assert.equal(accepted.status,200);
    assert.equal(accepted.body.created,2);
    assert.ok(!accepted.body.replayed);
    assert.equal((await api("state")).today_tasks,2);
    const replay=await send("replay",fresh,200);
    assert.equal(sent.length,4);
    assert.deepEqual(sent[2],sent[3]);
    assert.equal(replay.replayed,true);
    assert.equal(replay.created,2);
    assert.match(replay.batch_id,/^[0-9a-f]{24}$/);
    assert.equal(replay.batch_id,accepted.body.batch_id);
    assert.deepEqual(replay.task_ids,accepted.body.task_ids);
    await page.waitForURL(url+"/#/tasks");
    await visible("#task-workspace");
    await page.waitForFunction(()=>document.querySelectorAll("#rows tr[data-id]").length===2);
    const queued=await api("state");
    assert.ok(queued.paused);
    assert.equal(queued.today_tasks,2);
    assert.equal(queued.tasks.length,2);
    assert.equal(queued.spent_usd,0);
    assert.equal(queued.scan_receipts,undefined);
    assert.equal(replay.task_ids.length,2);
    for(const [i,index] of [0,2].entries()){
      const task=queued.tasks.find(t=>t.id===replay.task_ids[i]), item=fresh.items[index];
      assert.equal(task?.repo,scope.repo);
      assert.equal(task.source,item.source);
      assert.equal(task.title,item.title);
      assert.equal(task.status,"queued");
    }
    await page.setViewportSize({width:1360,height:880});
    await click('#nav-panel [data-nav="discovery"]');
    const again=await preview();
    assert.equal(again.duplicates,2);
    assert.equal(again.eligible,1);
    assert.deepEqual(again.items.map(item=>item.status),["duplicate","eligible","duplicate"]);
    assert.equal(again.items[1].title,fresh.items[1].title);
    await page.selectOption("#discovery-filter","eligible");
    await click("#discovery-select-page");
    await checked([2]);
    await page.selectOption("#discovery-filter","duplicate");
    assert.equal(await page.locator("#discovery-list input[data-discovery-index]:enabled").count(),0);
    await page.selectOption("#discovery-filter","");
    await checked([2]);
    await click("#discovery-clear");
    await checked([]);
    assert.deepEqual(unexpected,[]);
    console.log("Selected discovery admission, mobile confirmation, stale previews and replay after response loss verified");
  } finally {
    try {
      await page.unroute("**/*",guard);
      await page.goto("about:blank");
      await page.setViewportSize(viewport);
    } finally {
      await stop(server);
      if(path.dirname(dir)===path.resolve(data) && path.basename(dir).startsWith("selection-"))
        fs.rmSync(dir,{recursive:true,force:true,maxRetries:3});
    }
  }
};
