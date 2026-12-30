"use strict";

const assert=require("node:assert/strict");
const fs=require("node:fs");
const path=require("node:path");
const {randomBytes}=require("node:crypto");
const {spawn}=require("node:child_process");
const {setTimeout:delay}=require("node:timers/promises");

// Exercise the real submit route only against a fresh, paused demo.
module.exports=async ({page,data,localAddress,snap,stop})=>{
  const addr=await localAddress(),url="http://"+addr,viewport=page.viewportSize();
  assert.match(addr,/^127\.0\.0\.1:\d+$/);
  const dir=fs.mkdtempSync(path.join(data,"preview-")),token=randomBytes(32).toString("hex");
  const env=process.env,headers={Authorization:"Bearer "+token,"Content-Type":"application/json"};
  const server=spawn(path.resolve(env.PILOT_BIN),["-listen",addr,"-data",dir],{
    env:{...env,FORGEPILOT_TOKEN:token,FORGEPILOT_TOKEN_FILE:""},windowsHide:true,stdio:"inherit"
  });
  const api=async (route,post)=>{
    const res=await fetch(url+"/api/v1/"+route,{headers,redirect:"error",
      ...(post?{method:"POST",body:JSON.stringify(post)}:{})});
    assert.equal(res.status,200,route);
    return res.json();
  };
  const onSubmit=req=>new URL(req.url()).origin===url && /^\/api\/(?:v1\/)?scan$/.test(new URL(req.url()).pathname);
  const submitted=[],track=req=>{if(onSubmit(req))submitted.push(req.postDataJSON());};
  const scope={repo:"demo/checkout",source:"duplicate"};
  const prepare=async ()=>{
    await page.waitForSelector("#discovery-preview:enabled");
    await page.selectOption("#discovery-repo",scope.repo);
    await page.selectOption("#discovery-source",scope.source);
  };
  const match=url+"/api/**/preview";
  try {
    for(let i=0;i<50;i++){
      try {if((await fetch(url+"/readyz")).ok)break;}catch{}
      await delay(100);
    }
    const before=await api("state");
    assert.equal(before.mode,"demo");
    assert.equal(before.tasks?.length||0,0);
    await api("pause",{paused:true});
    assert.ok((await api("state")).paused);
    page.on("request",track);
    await page.setViewportSize({width:1360,height:880});
    await page.goto(url+"/#/discovery");
    await page.fill("#token",token);
    await page.click("#login-form .primary");
    await prepare();
    // Retry after a transient read failure. A superseded request must
    // never enable submitting the wrong source, even if it arrives late.
    await page.route(match,r=>r.fulfill({status:429,json:{error:"Rate limited"}}),{times:1});
    await page.click("#discovery-preview");
    await page.waitForSelector("#discovery-status.error");
    assert.match(await page.innerText("#discovery-status"),/受限/);
    assert.ok(await page.isDisabled("#discovery-submit"));
    const old=await api("scan/preview",scope);
    assert.equal(old.eligible,1);
    let finish,done;
    const held=new Promise(resolve=>{finish=resolve;});
    const responded=new Promise(resolve=>{done=resolve;});
    await page.route(match,async route=>{
      await held;
      try{await route.fulfill({json:old});}finally{done();}
    },{times:1});
    const request=page.waitForRequest(match);
    await page.click("#discovery-preview");
    await request;
    await page.selectOption("#discovery-source","todo");
    finish();
    await responded;
    await page.waitForSelector("#discovery-preview:enabled");
    assert.ok(!await page.isVisible("#discovery-result"));
    assert.ok(await page.isDisabled("#discovery-submit"));
    await prepare();
    await page.click("#discovery-preview");
    await page.waitForSelector("#discovery-submit:enabled");
    await page.selectOption("#discovery-filter","duplicate");
    await page.waitForSelector("#discovery-empty");
    assert.ok(await page.isEnabled("#discovery-submit"));
    await page.selectOption("#discovery-filter","");
    await page.click("#discovery-submit");
    await page.waitForSelector("#confirm[open] #confirm-action");
    assert.ok((await page.innerText("#confirm-copy")).includes(scope.repo));
    assert.ok(!await page.isVisible("#scan-preview-link"));
    assert.deepEqual(submitted,[]);
    const response=page.waitForResponse(r=>onSubmit(r.request()));
    await page.click("#confirm-action");
    assert.equal((await response).status(),200);
    await page.waitForURL(url+"/#/tasks");
    const queued=await api("state");
    assert.ok(queued.paused);
    assert.equal(queued.tasks.length,1);
    assert.equal(queued.tasks[0].repo,scope.repo);
    assert.equal(queued.tasks[0].source,scope.source);
    assert.equal(queued.tasks[0].status,"queued");
    if(await page.getAttribute("html","data-theme")!=="dark")await page.click("#nav-theme");
    await page.click('#nav-panel [data-nav="discovery"]');
    await prepare();
    await page.click("#discovery-preview");
    await page.waitForSelector('#discovery-list [data-discovery-status="duplicate"]');
    assert.ok(await page.isDisabled("#discovery-submit"));
    assert.equal(await page.getAttribute("html","data-theme"),"dark");
    await snap("dark-discovery");
    await api("pause",{paused:false});
    const deadline=Date.now()+12000;
    let state;
    do{
      await delay(150);
      state=await api("state");
    }while(state.tasks[0].status!=="pr_open" && Date.now()<deadline);
    assert.equal(state.tasks.length,1);
    assert.equal(state.tasks[0].status,"pr_open");
    assert.equal(state.tasks[0].id,queued.tasks[0].id);
    assert.equal(state.today_tasks,1);
    assert.deepEqual(submitted,[scope]);
    console.log("Discovery retry, stale request, scoped submission, duplicate and simulated draft verified");
  }finally{
    page.off("request",track);
    await page.unroute(match);
    await page.goto("about:blank");
    await page.setViewportSize(viewport);
    await stop(server);
  }
};
