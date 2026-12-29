"use strict";
const assert=require("node:assert/strict");

// Call after test-publication.cjs on the disposable paused live controller.
// The restore endpoints are synthetic. Never submit a real confirmation,
// create a model request or contact a repository from this fixture.
module.exports=async function restoreReviewUI({page,url,id,snap=async()=>{}}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  assert.ok(await page.evaluate(()=>state.mode==="live" && state.paused && !state.restore_required && window.pilotIsAdmin()));
  const record={required:true,id:"1".repeat(32),source_sha256:"a1".repeat(32),restored_at:"2026-01-02T03:04:05Z",
    queued:11,approvals:5,publications:3,webhooks:2,interrupted_calls:1,spent_usd:0.00945};
  const view=page.viewportSize(),posts=[],unexpected=[];
  const review=url+"/api/restore-review",detail=url+"/api/tasks/"+id;
  let reads=0,required=true,stage="";
  const match=u=>u.origin===url && u.pathname.startsWith("/api/");
  const inject=async route=>{
    const req=route.request(),path=req.url();
    if (path===review && req.method()==="GET") {
      reads++;
      if (reads===1) return route.fulfill({status:503,json:{error:"读取超时"}});
      if (reads===2) return route.fulfill({json:{...record,source_sha256:"incomplete"}});
      return route.fulfill({json:record});
    }
    if (path===review && req.method()==="POST") {
      posts.push(req.postDataJSON());
      if (posts.length===1) {
        record.id="2".repeat(32);
        return route.fulfill({status:409,json:{error:"记录已变更"}});
      }
      if (posts.length===2) return route.fulfill({status:503,json:{error:"提交暂不可用"}});
      required=false;
      return route.fulfill({json:{message:"已核对"}});
    }
    if (path===url+"/api/goals/plan/preview") return route.fulfill({json:{
      provider:"local",model:"planner",estimate_usd:0.01,remaining:3,revision:"preview"}});
    if (req.method()!=="GET") {
      unexpected.push(path);
      return route.abort();
    }
    if (path!==url+"/api/state?view=summary" && path!==detail) return route.continue();
    const headers={...req.headers()};
    delete headers["if-none-match"];
    const response=await route.fetch({headers,maxRedirects:0});
    if (response.status()!==200) return route.fulfill({response});
    const json=await response.json();
    if (path!==detail) {
      if (required) json.restore_required=true;
      if (stage==="queued") json.actions[id]=["cancel"];
    } else if (stage) {
      Object.assign(json,{status:stage,pr_number:stage==="pr_open"?9:0,approval_id:"mock",diff:"+line"});
    }
    await route.fulfill({response,json});
  };
  const refresh=()=>page.evaluate(()=>window.refreshPilot());
  const check=async()=>{
    for (const key of ["github","billing","queue"]) {
      assert.ok(await page.isDisabled("#restore-confirm"));
      assert.ok(!await page.isChecked("#restore-"+key));
      await page.check("#restore-"+key);
    }
    assert.ok(await page.isEnabled("#restore-confirm"));
  };
  const fits=async sel=>assert.ok(await page.locator(sel).evaluate(el=>el.scrollWidth<=el.clientWidth+1),"overflow "+sel);
  await page.route(match,inject);
  try {
    await refresh();
    await page.waitForSelector("#restore-open");
    assert.equal(reads,0);
    assert.ok(await page.isDisabled("#pause") && await page.isDisabled("#scan") && await page.isEnabled("#new"));
    await page.click("#toggle-batch");
    await page.check('#rows tr[data-id="'+id+'"] .pick');
    assert.ok(await page.isDisabled('#batch-actions [data-action="retry"]'));
    await page.click("#batch-exit");
    for (stage of ["","pr_open","awaiting_approval","queued"]) {
      await refresh();
      await page.evaluate(id=>window.openPilotTask(id),id);
      await page.waitForSelector("#detail[open] .meta");
      const action=page.locator("#detail-actions").getByRole("button",{name:({
        "":"重新执行",pr_open:"同步 PR",awaiting_approval:"批准发布",queued:"取消任务"
      })[stage],exact:true});
      assert.equal(await action.isEnabled(),stage==="queued");
      await page.click("#detail [data-close]");
      await page.waitForSelector("#detail-body .meta",{state:"detached"});
    }
    stage="";
    await refresh();
    await page.click("#goals-open");
    await page.click("#goal-new");
    await page.fill("#goal-title","本地恢复核对测试");
    await page.click("#goal-plan summary");
    await page.click("#goal-plan-preview");
    await page.waitForSelector("#goal-plan-restore");
    assert.ok(await page.isDisabled("#goal-plan-confirm"));
    page.once("dialog",d=>d.accept());
    await page.click("#goal-close");
    await page.click("#restore-open");
    await page.waitForSelector("#restore-reload");
    assert.match(await page.innerText("#restore-status"),/读取超时/);
    await page.click("#restore-reload");
    await page.waitForSelector("#restore-reload");
    assert.match(await page.innerText("#restore-status"),/不完整/);
    await page.click("#restore-reload");
    await page.waitForSelector("#restore-record");
    assert.equal(await page.innerText("#restore-source"),record.source_sha256);
    assert.match(await page.innerText("#restore-time"),/03:04:05 UTC/);
    assert.match(await page.innerText("#restore-spent"),/0\.00945/);
    for (const key of ["queued","approvals","publications","webhooks","interrupted_calls"]) {
      assert.equal(await page.innerText("#restore-"+key),String(record[key]));
    }
    await page.check("#restore-github");
    await page.keyboard.press("Escape");
    await page.waitForSelector("#restore-source:empty",{state:"attached"});
    await page.click("#restore-open");
    await page.waitForSelector("#restore-record");
    await fits("#restore-review .body");
    await snap("restore-review");
    await check();
    await page.click("#restore-confirm");
    await page.waitForSelector("#restore-reload");
    assert.match(await page.innerText("#restore-status"),/变更/);
    assert.equal(posts.length,1);
    await page.setViewportSize({width:320,height:720});
    await page.click("#restore-reload");
    await page.waitForSelector("#restore-record");
    await fits("#restore-review .body");
    await fits("#restore-review");
    await snap("mobile-restore-review");
    await check();
    await page.click("#restore-confirm");
    await page.waitForSelector("#restore-reload");
    assert.match(await page.innerText("#restore-status"),/未确认/);
    assert.equal(posts.length,2);
    await page.click("#restore-reload");
    await page.waitForSelector("#restore-record");
    await check();
    await page.click("#restore-confirm");
    await page.waitForSelector("#restore-notice",{state:"hidden"});
    await page.waitForSelector("#restore-review[open]",{state:"detached"});
    assert.deepEqual(posts,["1","2","2"].map(n=>({id:n.repeat(32),github_checked:true,billing_checked:true,queue_checked:true})));
    assert.ok(await page.isEnabled("#pause"));
    assert.equal(await page.innerText("#pause-label"),"恢复调度");
    assert.ok(await page.evaluate(()=>state.paused && !state.restore_required));
    assert.deepEqual(unexpected,[]);
    console.log("Restore review guards, approval checks, stale record, retry and separate resume verified on local fixtures");
  } finally {
    await page.unroute(match,inject);
    await page.setViewportSize(view);
  }
};

// Optional focused run with PILOT_BIN and CHROME_BIN, like test-ui.cjs.
if (require.main===module) (async()=>{
  const {chromium}=require("playwright-core"),{spawn}=require("node:child_process");
  const {once}=require("node:events"),{randomBytes}=require("node:crypto");
  const fs=require("node:fs"),net=require("node:net"),os=require("node:os"),path=require("node:path");
  const env=process.env, listener=net.createServer();
  listener.listen(0,"127.0.0.1");
  await once(listener,"listening");
  const addr="127.0.0.1:"+listener.address().port,url="http://"+addr;
  listener.close();
  await once(listener,"close");
  const root=fs.mkdtempSync(path.join(os.tmpdir(),"forgepilot-restore-ui-"));
  const config=path.join(root,"config.json"),repo="demo/checkout",token=randomBytes(32).toString("hex");
  fs.writeFileSync(config,JSON.stringify({
    mode:"live",model_endpoint:url+"/unreachable",model:"local",scan_minutes:0,
    input_per_million_usd:1,output_per_million_usd:1,repositories:[
      {name:repo,base:"main",paths:["src/"],test_image:"demo",test_command:["check"]}
    ]
  }));
  const server=spawn(path.resolve(env.PILOT_BIN),["-config",config,"-listen",addr,"-data",root,"-runner-socket",path.join(root,"absent.sock")],{
    windowsHide:true,stdio:["ignore","ignore","pipe"],env:{PATH:env.PATH,SYSTEMROOT:env.SYSTEMROOT,TEMP:env.TEMP,
      FORGEPILOT_TOKEN:token,FORGEPILOT_MODEL_KEY:"fake-model",FORGEPILOT_GITHUB_TOKEN:"fake-github"}
  });
  server.stderr.on("data",chunk=>{
    if (String(chunk).includes("level=ERROR") && !String(chunk).includes("route=/readyz")) process.stderr.write(chunk);
  });
  let browser;
  try {
    for (let i=0;i<80;i++) {
      try {if ((await fetch(url+"/healthz")).ok) break;} catch {}
      if (server.exitCode!==null) throw new Error("Test controller failed to start");
      await new Promise(r=>setTimeout(r,100));
    }
    const api=async(path,body)=>{
      const response=await fetch(url+"/api/"+path,{headers:{Authorization:"Bearer "+token,"Content-Type":"application/json"},
        ...(body?{method:"POST",body:JSON.stringify(body)}:{})});
      assert.ok(response.ok,path+" HTTP "+response.status);
      return response.json();
    };
    await api("pause",{paused:true});
    await api("tasks",{repo,title:"恢复核对测试"});
    const {id}=(await api("state")).tasks[0];
    await api("batch",{ids:[id],action:"cancel"});
    browser=await chromium.launch({headless:true,executablePath:env.CHROME_BIN});
    const page=await browser.newPage({viewport:{width:1360,height:880}});
    page.setDefaultTimeout(6000);
    const errors=[];
    page.on("pageerror",err=>errors.push(err.message));
    await page.route("**/*",r=>new URL(r.request().url()).origin===url?r.continue():r.abort());
    await page.goto(url);
    await page.fill("#token",token);
    await page.click("#login-form .primary");
    await page.waitForSelector("#rows .task-link");
    for (const theme of ["light","dark"]) {
      if (theme==="dark") await page.click("#nav-theme");
      await module.exports({page,url,id,snap:async name=>{
        if (env.UI_SHOTS) await page.screenshot({path:path.join(env.UI_SHOTS,name+"-"+theme+".png")});
      }});
    }
    const viewer=await api("access/tokens",{role:"viewer",name:"Read only",days:1});
    await page.evaluate(key=>sessionStorage.setItem("forgepilot-token",key),viewer.token);
    page.on("request",req=>{if (req.url()===url+"/api/restore-review") errors.push("Viewer requested restore details");});
    await page.route(url+"/api/state?view=summary",async r=>{
      const response=await r.fetch({maxRedirects:0});
      if (response.status()!==200) return r.fulfill({response});
      await r.fulfill({response,json:{...await response.json(),restore_required:true}});
    });
    await page.reload();
    await page.waitForSelector("#restore-notice");
    assert.ok(await page.isHidden("#restore-open") && await page.isHidden("#pause"));
    assert.deepEqual(errors,[]);
    assert.ok((await api("state")).paused);
    console.log("Light, dark and viewer role verified against a disposable paused control plane");
  } finally {
    if (browser) await browser.close();
    if (server.exitCode===null && server.signalCode===null) {
      const ended=once(server,"exit"); server.kill(); await ended;
    }
    if (path.dirname(root)===path.resolve(os.tmpdir()) && path.basename(root).startsWith("forgepilot-restore-ui-")) {
      fs.rmSync(root,{recursive:true,force:true});
    }
  }
})().catch(e=>{console.error(e);process.exitCode=1});
