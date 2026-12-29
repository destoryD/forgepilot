// Run against a disposable local demo, never an operator's server.
// Requires playwright-core, a Chromium executable and a built ForgePilot binary.
"use strict";
const {chromium} = require("playwright-core");
const {spawn} = require("node:child_process");
const {randomBytes} = require("node:crypto");
const fs = require("node:fs");
const net = require("node:net");
const http = require("node:http");
const os = require("node:os");
const path = require("node:path");
const {once} = require("node:events");
const assert = require("node:assert/strict");
const delay = n => new Promise(resolve=>setTimeout(resolve,n));
const env = process.env;

async function localAddress() {
  const listener=net.createServer();
  listener.listen(0,"127.0.0.1");
  await once(listener,"listening");
  const address="127.0.0.1:"+listener.address().port;
  listener.close();
  await once(listener,"close");
  return address;
}

async function stop(child) {
  if(child && child.exitCode===null && child.signalCode===null) {
    const closed=once(child,"exit");
    child.kill();
    await closed;
  }
}

// Start a live-mode control plane with disposable credentials and an isolated
// local catalog. There is no runner and no job, so no code is ever published.
async function liveCatalog(page,config,data,token,snap) {
  const requests=[];
  const providerKey=randomBytes(25).toString("hex");
  const standbyKey=randomBytes(25).toString("hex");
  const native=config.model_providers[0].protocol==="anthropic";
  const catalogPath=native?"/secondary/models?limit=100":"/secondary/models";
  const catalog=http.createServer((req,res)=>{
    requests.push(req.url);
    const matches=key=>native ? req.headers['x-api-key']===key && !req.headers.authorization : req.headers.authorization==="Bearer "+key;
    if(matches(providerKey) && requests.length===1){
      res.writeHead(401).end();
      return;
    }
    const validKey=matches(standbyKey);
    if(req.method!=="GET"||req.url!==catalogPath||!validKey){
      res.writeHead(403).end();
      return;
    }
    res.setHeader("Content-Type","application/json");
    res.end(JSON.stringify({data:[{id:"reviewer-v2"},{id:"reviewer-v1"}]}));
  });
  catalog.listen(0,"127.0.0.1");
  await once(catalog,"listening");
  let live;
  try {
    const root="http://127.0.0.1:"+catalog.address().port;
    config.model_endpoint=root+"/primary";
    config.model_providers[0].endpoint=root+"/secondary";
    config.scan_minutes=0;
    const file=path.join(data,"live-config.json");
    fs.writeFileSync(file,JSON.stringify(config));
    const addr=await localAddress(),url="http://"+addr;
    live=spawn(path.resolve(env.PILOT_BIN),["-config",file,"-listen",addr,"-data",data,"-runner-socket",path.join(data,"absent.sock")],{
      env:{...env,FORGEPILOT_TOKEN:token,FORGEPILOT_TOKEN_FILE:"",FORGEPILOT_GITHUB_TOKEN:"fake-github",
        FORGEPILOT_GITHUB_TOKEN_FILE:"",FORGEPILOT_MODEL_KEY:"fake-model",FORGEPILOT_MODEL_KEY_FILE:"",
        FORGEPILOT_PROVIDER_SECONDARY_KEY:providerKey,FORGEPILOT_PROVIDER_SECONDARY_KEY_FILE:"",
        FORGEPILOT_WEBHOOK_SECRET:"",FORGEPILOT_WEBHOOK_SECRET_FILE:"",
        FORGEPILOT_MODEL_KEY_2:randomBytes(25).toString("hex"),FORGEPILOT_MODEL_KEY_2_FILE:"",
        FORGEPILOT_PROVIDER_SECONDARY_KEY_2:standbyKey,FORGEPILOT_PROVIDER_SECONDARY_KEY_2_FILE:""},
      windowsHide:true,stdio:"inherit"
    });
    for(let i=0;i<80;i++){
      try{if((await fetch(url+"/healthz")).ok)break}catch{}
      await delay(100);
    }
    await page.setViewportSize({width:1360,height:880});
    await page.goto(url);
    await page.fill("#token",token);
    await page.click("#login-form .primary");
    await page.click("#settings-open");
    await page.click("#pref-tab-agents");
    const reviewer=page.locator('#pref-agents [data-role="reviewer"]');
    await reviewer.locator(".ag-fold").click();
    assert.equal(await reviewer.locator('[data-key="provider"]').inputValue(),"secondary");
    await reviewer.locator('[data-action="models"]').click();
    await reviewer.locator(".ag-catalog select").selectOption("reviewer-v2");
    await snap("catalog");
    const response=page.waitForResponse(r=>r.url()===url+"/api/settings" && r.request().method()==="POST");
    await page.click("#pref-save");
    assert.equal((await response).status(),200);
    const settings=await (await fetch(url+"/api/settings",{headers:{Authorization:"Bearer "+token}})).json();
    assert.equal(settings.config.agents.reviewer.model,"reviewer-v2");
    assert.equal(settings.config.agents.main.model,"writer-v2");
    assert.ok(!JSON.stringify(settings).includes(providerKey));
    assert.ok(!JSON.stringify(settings).includes(standbyKey));
    assert.deepEqual(requests,[catalogPath,catalogPath]);
    console.log("Live configuration round trip, provider isolation and catalog switching verified");
  } finally {
    await stop(live);
    catalog.close();
  }
}

async function main() {
  const data=fs.mkdtempSync(path.join(os.tmpdir(),"forgepilot-ui-"));
  const token=randomBytes(32).toString("hex");
  const address=await localAddress();
  const url="http://"+address;
  const server=spawn(path.resolve(env.PILOT_BIN),["-listen",address,"-data",data],{
    env:{...env,FORGEPILOT_TOKEN:token,FORGEPILOT_TOKEN_FILE:""},windowsHide:true,stdio:"inherit"
  });
  let browser,page;
  const snap=async name=>{
    if (env.UI_SHOTS && page) await page.screenshot({path:path.join(env.UI_SHOTS,name+".png")});
  };
  try {
    browser=await chromium.launch({executablePath:env.CHROME_BIN,headless:true});
    page=await browser.newPage({viewport:{width:1360,height:880},locale:"zh-CN"});
    const errors=[];
    page.on("pageerror",e=>{errors.push(e.message);console.error(e.message)});
    page.setDefaultTimeout(12000);
    for(let i=0;i<50;i++){
      try{if((await fetch(url+"/readyz")).ok)break}catch{}
      await delay(100);
    }
    const click=s=>page.locator(s).click();
    const button=(root,name)=>page.locator(root).getByRole("button",{name,exact:true}).click();
    const visible=s=>page.locator(s).first().waitFor();
    const gone=s=>page.locator(s).waitFor({state:"hidden"});
    const fill=(s,v)=>page.locator(s).fill(v);
    const layout=async sel=>assert.ok(await page.locator(sel).evaluate(el=>el.scrollWidth<=el.clientWidth+1),"overflow "+sel);
    const contrast=async sels=>{
      await page.evaluate(async()=>{
        await new Promise(resolve=>requestAnimationFrame(resolve));
        await Promise.allSettled(document.getAnimations().filter(a=>a instanceof CSSTransition).map(a=>a.finished));
      });
      for(const sel of sels){
        const ratio=await page.locator(sel).first().evaluate(el=>{
          const lum=color=>{
            const [r,g,b]=color.match(/[\d.]+/g).map(x=>Number(x)/255).map(x=>x<=0.04045?x/12.92:Math.pow((x+0.055)/1.055,2.4));
            return r*0.2126+g*0.7152+b*0.0722;
          };
          let parent=el;
          while(parent.parentElement && getComputedStyle(parent).backgroundColor==="rgba(0, 0, 0, 0)")parent=parent.parentElement;
          const fg=lum(getComputedStyle(el).color),bg=lum(getComputedStyle(parent).backgroundColor);
          return (Math.max(fg,bg)+0.05)/(Math.min(fg,bg)+0.05);
        });
        assert.ok(ratio>=4.5,sel+" contrast "+ratio);
      }
    };
    const saved=async () => {
      const res=page.waitForResponse(r=>r.url()===url+"/api/settings" && r.request().method()==="POST");
      await click("#pref-save");
      assert.equal((await res).status(),200);
      await page.waitForFunction(()=>document.querySelector("#pref-save")?.disabled);
    };
    await page.goto(url);
    await visible("#login[open]");
    await fill("#token",token);
    await click("#login-form .primary");
    await gone("#login");
    await visible('#nav-panel [data-nav="tasks"]');
    await layout("body");
    await snap("console");
    await click("#nav-theme");
    await page.waitForFunction(()=>document.documentElement.dataset.theme==="dark");
    await page.reload();
    await visible("#nav-theme");
    assert.equal(await page.getAttribute("html","data-theme"),"dark");
    await page.keyboard.press("Control+k");
    await visible("#nav-launcher[open]");
    await fill("#nav-command","长期目标");
    await snap("launcher");
    await page.keyboard.press("Escape");
    await gone("#nav-launcher");
    await click("#nav-theme");
    await click("#nav-toggle");
    await layout("body");
    await click("#nav-toggle");
    await click("#settings-open");
    await visible("#pref-workers");
    await snap("settings");
    await fill("#pref-workers","4");
    await saved();
    await click("#pref-tab-history");
    await click("[data-rollback]");
    await visible("#pref-prompt[open]");
    assert.match(await page.locator("#pref-prompt-copy").innerText(),/并行执行器\s+4\s+2/);
    await snap("rollback");
    await page.setViewportSize({width:390,height:844});
    await layout("#pref-prompt-copy");
    await snap("mobile-rollback");
    await click("#pref-back");
    await layout("#pref-panel-history");
    await snap("mobile-history");
    await click("[data-rollback]");
    await click("#pref-accept");
    await page.waitForFunction(()=>document.querySelectorAll("[data-rollback]").length===2);
    await page.setViewportSize({width:1360,height:880});
    await snap("history");
    await click("#pref-tab-jobs");
    assert.equal(await page.inputValue("#pref-workers"),"2");
    await fill("#pref-workers","3");
    await fill("#pref-model_concurrency","2");
    await click("#pref-tab-agents");
    const card=role=>'#pref-agents [data-role="'+role+'"]';
    const field=(role,key)=>card(role)+' [data-key="'+key+'"]';
    await fill(field("main","model"),"writer-v2");
    await click(card("main")+" .ag-advanced summary");
    await fill(field("main","temperature"),"0");
    await fill(field("main","max_tokens"),"4096");
    await fill(field("main","max_concurrency"),"1");
    await fill(field("main","daily_usd"),"5");
    await fill(field("main","attempt_usd"),"1");
    await fill(card("main")+' [data-fb="model"]',"standby-v1");
    await fill(card("main")+' [data-fb="input_per_million_usd"]',"2.5");
    await page.selectOption(field("main","reasoning_effort"),"low");
    await fill(field("main","prompt"),"请优先考虑向后兼容。");
    await page.locator(field("planner","enabled")).check();
    await fill(field("planner","model"),"planner-v1");
    await page.locator(field("repair","enabled")).check();
    await fill(field("repair","model"),"repair-v3");
    await click(card("reviewer")+" .ag-fold");
    await fill(field("reviewer","model"),"reviewer-v1");
    await click('#pref-agents [data-action="add"]');
    await fill(field("specialist","name"),"接口兼容性");
    await fill(field("specialist","model"),"check-v1");
    await page.selectOption(field("specialist","stage"),"review");
    await click("#pref-tab-workflow");
    await fill('#pref-workflow [data-work="branch_group"]',"maintenance");
    await fill('#pref-workflow [data-work="scan_limit"]',"3");
    await snap("workflow");
    await click("#pref-tab-policy");
    await page.locator('[name="require_approval"]').check();
    await saved();
    await click("#pref-tab-agents");
    assert.equal(await page.locator(field("main","model")).inputValue(),"writer-v2");
    assert.equal(await page.locator(field("main","temperature")).inputValue(),"0");
    await snap("agents");
    await click(card("main")+" .ag-advanced summary");
    await snap("advanced");
    await click("#pref-tab-checks");
    await click("#pref-run");
    await page.getByText("任务存储",{exact:true}).first().waitFor();
    await snap("checks");
    await click("#pref-tab-deploy");
    await click("#pref-wizard");
    await fill('.setup-repo [name="name"]',"demo/sample");
    await fill('.setup-repo [name="paths"]',"internal/");
    await fill('.setup-repo [name="repo_workers"]',"1");
    await fill('.setup-repo [name="repo_budget"]',"3");
    await snap("repo-limits");
    await click("#setup-next");
    await fill("#setup-model_endpoint","https://model.invalid/v1");
    await fill("#setup-model_keys","FORGEPILOT_MODEL_KEY_2");
    await fill("#setup-model","writer");
    await fill("#setup-input_per_million_usd","1");
    await fill("#setup-output_per_million_usd","2");
    await click("#setup-add-provider");
    await fill('.setup-provider [name="provider_id"]',"secondary");
    await fill('.setup-provider [name="provider_keys"]',"FORGEPILOT_PROVIDER_SECONDARY_KEY_2");
    await fill('.setup-provider [name="provider_endpoint"]',"https://secondary.invalid/v1");
    await page.selectOption('.setup-provider [name="provider_protocol"]',"anthropic");
    await click("#setup-agents-panel > summary");
    await click('#setup-agents [data-role="reviewer"] .ag-fold');
    await page.selectOption('#setup-agents [data-role="reviewer"] [data-key="provider"]',"secondary");
    const reviewCard = page.locator('#setup-agents [data-role="reviewer"]');
    await reviewCard.locator('summary').click();
    await reviewCard.locator('[data-key="temperature"]').scrollIntoViewIfNeeded();
    assert.equal(await reviewCard.locator('[data-key="temperature"]').getAttribute("max"),"1");
    assert.equal(await reviewCard.locator('[data-key="token_field"]').isVisible(),false);
    await snap("native");
    await click("#setup-next");
    await visible("#setup-require_approval");
    await click("#setup-deployment-panel > summary");
    await fill("#setup-sandbox-cpu","1.5");
    await fill("#setup-sandbox-slots","2");
    await click("#setup-next");
    await visible("#setup-preview");
    await snap("setup");
    const download=page.waitForEvent("download");
    await click("#setup-next");
    const config=JSON.parse(fs.readFileSync(await (await download).path(),"utf8"));
    assert.equal(config.repositories[0].name,"demo/sample");
    assert.equal(config.repositories[0].workers,1);
    assert.equal(config.repositories[0].daily_usd,3);
    assert.equal(config.mode,"live");
    assert.equal(config.agents.main.model,"writer-v2");
    assert.equal(config.model_concurrency,2);
    assert.equal(config.agents.main.max_concurrency,1);
    assert.equal(config.agents.main.daily_usd,5);
    assert.equal(config.agents.main.attempt_usd,1);
    assert.equal(config.agents.main.temperature,0);
    assert.equal(config.agents.reviewer.provider,"secondary");
    assert.equal(config.model_providers[0].id,"secondary");
    assert.deepEqual(config.model_key_envs,{default:["FORGEPILOT_MODEL_KEY_2"],secondary:["FORGEPILOT_PROVIDER_SECONDARY_KEY_2"]});
    assert.equal(config.model_providers[0].protocol,"anthropic");
    assert.equal(config.agents.main.fallback.model,"standby-v1");
    assert.equal(config.agents.main.fallback.input_per_million_usd,2.5);
    assert.ok(!JSON.stringify(config).includes("api_key"));
    assert.equal(config.agents.specialists[0].stage,"review");
    assert.equal(config.agents.planner.enabled,true);
    assert.equal(config.workflow.branch_group,"maintenance");
    assert.equal(config.sandbox.cpu,1.5);
    assert.equal(config.sandbox.slots,2);
    assert.ok(!JSON.stringify(config).includes(token));
    await click("#setup-close");
    if(await page.locator("#settings").isVisible()) await click("#pref-close");
    await page.reload();
    await page.waitForFunction(()=>document.querySelector("#workers").textContent==="/ 3");
    console.log("Settings, diagnostics and configuration download verified");
    await click("#scan");
    await click("#confirm-action");
    await page.waitForFunction(()=>document.querySelectorAll("#rows .awaiting_approval").length===3);
    await snap("approvals");
    await click("#review-filter");
    await page.locator(".task-link").first().click();
    const route=await page.locator(".agent-log").innerText();
    for(const model of ["planner-v1","writer-v2","reviewer-v1","check-v1"]) assert.ok(route.includes(model),model);
    assert.ok(!route.includes("repair-v3"));
    assert.ok((await page.locator("#detail-body").innerText()).includes("forgepilot/maintenance/"));
    await button("#detail-actions","退回修改");
    assert.ok(await page.locator("#confirm-action").isDisabled());
    await fill("#feedback","请重新检查边界。");
    await click("#confirm-action");
    await visible("#detail .failed");
    await button("#detail-actions","重新执行");
    await click("#confirm-action");
    await visible("#detail .awaiting_approval");
    assert.ok((await page.locator(".agent-log").innerText()).includes("repair-v3"));
    await page.locator(".agent-log").scrollIntoViewIfNeeded();
    await snap("calls");
    await button("#detail-actions","批准发布");
    await click("#confirm-action");
    await visible("#detail .pr_open");
    await button("#detail-actions","关闭");
    await page.locator("#tabs .tab").first().click();
    await click("#toggle-batch");
    await click("#batch-all");
    await button("#batch-actions","归档");
    await click("#confirm-action");
    await gone("#rows .pr_open");
    await page.locator("#tabs .tab").last().click();
    await visible("#rows .pr_open");
    await click("#batch-all");
    await button("#batch-actions","恢复");
    await click("#confirm-action");
    await gone("#rows .pr_open");
    await click("#batch-exit");
    await page.locator("#tabs .tab").first().click();
    await visible("#rows .pr_open");
    console.log("Review, rejection, retry, draft, archive and restore verified");
    await snap("dashboard");
    await click("#nav-theme");
    await contrast(["#scan","#toggle-batch","#toggle-filters",'#nav-panel [data-nav="goals"]']);
    await snap("dark-dashboard");
    await click("#nav-theme");
    await click("#report-open");
    await page.selectOption("#report-range","all");
    await page.selectOption("#report-repo","demo/checkout");
    await snap("report");
    const summary=page.waitForEvent("download");
    await click("#report-export");
    const report=JSON.parse(fs.readFileSync(await (await summary).path(),"utf8"));
    assert.equal(report.tasks.length,3);
    for (const task of report.tasks) {
      for(const field of ["title","description","logs","diff","feedback","error"]) assert.ok(!(field in task));
    }
    await visible("#report-repositories");
    await visible("#report-merge-rate");
    await click("#report-usage");
    await visible("#report-calls");
    const chooseLabel=async (selector,fragment)=>{
      const label=(await page.locator(selector+" option").allTextContents()).find(x=>x.includes(fragment));
      assert.ok(label,"no filter matching "+fragment);
      await page.selectOption(selector,{label});
    };
    await chooseLabel("#report-model","check-v1");
    await chooseLabel("#report-agent","返修");
    assert.equal(await page.isDisabled("#report-export"),true);
    await chooseLabel("#report-agent","接口兼容性");
    assert.equal(await page.isEnabled("#report-export"),true);
    await visible("#report-coverage");
    await snap("report-usage");
    const [usageFile]=await Promise.all([page.waitForEvent("download"),click("#report-export")]);
    const callSummary=JSON.parse(fs.readFileSync(await usageFile.path(),"utf8"));
    assert.equal(callSummary.basis,"retained_call_completion");
    assert.ok(callSummary.metrics.calls>0);
    assert.equal(callSummary.metrics.calls,callSummary.metrics.simulated);
    assert.equal(callSummary.period.today_usd,0);
    assert.ok(!/writer-v2|reviewer-v2|agent_calls|description|feedback/.test(JSON.stringify(callSummary)));
    await page.setViewportSize({width:375,height:800});
    await layout("#pilot-report");
    await snap("mobile-report-usage");
    await click("#report-overview");
    await click("#report-close");
    console.log("Report filters and redacted download verified");
    await page.setViewportSize({width:375,height:800});
    await layout("body");
    await layout(".mast-inner");
    assert.ok(await page.locator(".c-repo .clip").first().evaluate(el=>el.scrollWidth<=el.clientWidth),"repository name unnecessarily truncated");
    await snap("mobile");
    await click("#nav-toggle");
    await visible("#nav-drawer[open]");
    await layout("#nav-drawer");
    await snap("mobile-navigation");
    await click("#nav-close");
    await click("#report-open");
    await layout("#pilot-report");
    await snap("mobile-report");
    await click("#report-close");
    await page.setViewportSize({width:320,height:720});
    await layout("body");
    await layout(".mast-inner");
    await page.setViewportSize({width:375,height:800});
    await click("#settings-open");
    await visible("#pref-mobile");
    await layout("#settings");
    await snap("mobile-settings");
    await page.selectOption("#pref-mobile","agents");
    await layout("#pref-agents");
    await snap("mobile-agents");
    await page.selectOption("#pref-mobile","workflow");
    await layout("#pref-workflow");
    await page.selectOption("#pref-mobile","history");
    await click("#pref-reset");
    await click("#pref-accept");
    await page.waitForFunction(()=>document.querySelector("#workers").textContent==="/ 2");
    await page.selectOption("#pref-mobile","agents");
    assert.equal(await page.locator(field("main","model")).inputValue(),"");
    const roleAction=key=>'#pref-agents [data-rl="'+key+'"]';
    await click("#pref-agents .role-library > summary");
    assert.equal(await page.locator(roleAction("preset")+" option").count(),15);
    await page.selectOption(roleAction("preset"),"security");
    await snap("mobile-roles");
    await click(roleAction("apply"));
    assert.equal(await page.inputValue(field("specialist","stage")),"review");
    const orchestration = key=>card("specialist")+' [data-orch="'+key+'"]';
    await page.selectOption(orchestration("when"),"first");
    await page.locator(orchestration("parallel")).check();
    await visible("#pref-agents .orch-parallel");
    await page.locator(orchestration("depends")+'[value="审查"]').check();
    await layout("#pref-agents");
    await snap("mobile-orchestration");
    await page.setViewportSize({width:1360,height:880});
    await page.locator(roleAction("preset")).scrollIntoViewIfNeeded();
    await snap("roles");
    await page.locator(orchestration("when")).scrollIntoViewIfNeeded();
    await snap("orchestration");
    page.once("dialog",dialog=>dialog.accept());
    const exported=page.waitForEvent("download",{timeout:6000});
    await click(roleAction("export"));
    const rolePath=await (await exported).path();
    const roleData=JSON.parse(fs.readFileSync(rolePath,"utf8"));
    assert.equal(roleData.schema,"forgepilot.roles.v1");
    assert.ok(!JSON.stringify(roleData).includes(token));
    await click(roleAction("duplicate"));
    assert.equal(await page.locator(card("specialist")).count(),2);
    assert.equal(await page.locator(field("specialist","enabled")).last().isChecked(),false);
    page.once("dialog",dialog=>dialog.accept());
    await page.setInputFiles(roleAction("import"),{name:"roles.json",mimeType:"application/json",buffer:fs.readFileSync(rolePath)});
    await page.waitForFunction(()=>document.querySelectorAll('#pref-agents [data-role="specialist"]').length===1);
    await click("#pref-tab-scan");
    for (const key of ["fixme","missing_doc"]) await page.locator('[name="scanners"][value="'+key+'"]').check();
    await saved();
    const currentSettings=await (await fetch(url+"/api/settings",{headers:{Authorization:"Bearer "+token}})).json();
    assert.equal(currentSettings.config.agents.specialists[0].name,"安全合规审查");
    assert.equal(currentSettings.config.agents.specialists[0].when,"first");
    assert.equal(currentSettings.config.agents.specialists[0].parallel,true);
    assert.deepEqual(currentSettings.config.agents.specialists[0].depends_on,["审查"]);
    for (const key of ["fixme","missing_doc"]) assert.ok(currentSettings.config.scanners.includes(key));
    await click("#pref-close");
    await page.setViewportSize({width:375,height:800});
    await click("#knowledge-open");
    await click("#knowledge-index");
    await visible("#knowledge-results .kn-file, #knowledge-results section");
    await fill("#knowledge-query","Paid");
    await page.press("#knowledge-query","Enter");
    await page.waitForFunction(()=>document.querySelector("#knowledge-count").textContent.includes("1 个文件"));
    assert.match(await page.innerText("#knowledge-results"),/checkout\/status.go/);
    await layout("#knowledge");
    await snap("mobile-knowledge");
    await page.setViewportSize({width:1360,height:880});
    await snap("knowledge");
    await click("#knowledge-close");
    await click("#goals-open");
    await click("#goal-new");
    await fill("#goal-title","结算回归检查");
    await fill("#goal-description","先确认结算边界，再补充测试");
    await fill("[data-goal-title]","核对支付判断");
    await fill("[data-goal-milestone]","基础逻辑");
    await click("#goal-add");
    await page.locator("[data-goal-title]").last().fill("验证异常金额");
    await page.locator("[data-goal-dependency]").check();
    await snap("goal-create");
    await page.setViewportSize({width:375,height:800});
    await layout("#goals-dialog");
    await snap("mobile-goal-create");
    await click("#goal-submit");
    await visible("[data-goal-id]");
    await layout("#goals-dialog");
    await snap("mobile-goals");
    await page.setViewportSize({width:1360,height:880});
    await snap("goals");
    await page.waitForFunction(()=>document.querySelectorAll("[data-goal-task]").length===2);
    await page.locator("[data-goal-task]").first().click();
    await visible("#detail[open]");
    assert.match(await page.innerText("#detail"),/核对支付判断/);
    await click("#detail [data-close]");
    const plans='#nav-panel [data-nav="schedules"]';
    await click(plans);
    await visible("#schedules-dialog[open]");
    await page.selectOption("#schedule-repo","demo/checkout");
    await page.selectOption("#schedule-source","fixme");
    await fill("#schedule-cron","27 14 29 2 *");
    await click("#schedule-submit");
    await visible('[data-schedule-action="disable"]');
    await snap("schedules");
    await click('[data-schedule-action="disable"]');
    await visible('[data-schedule-action="enable"]');
    await click("#schedule-close");
    await click(plans);
    await visible('[data-schedule-action="enable"]');
    await page.setViewportSize({width:375,height:800});
    await layout("#schedules-dialog");
    await snap("mobile-schedules");
    await click('[data-schedule-action="enable"]');
    await visible('[data-schedule-action="disable"]');
    page.once("dialog",dialog=>dialog.accept());
    await click('[data-schedule-action="remove"]');
    await gone("[data-schedule-id]");
    await click("#schedule-close");
    await page.setViewportSize({width:1360,height:880});
    await click("#environment");
    await click("#access-open");
    await fill("#access-name","审计查看演示");
    await page.selectOption("#access-role","viewer");
    await click("#access-mint");
    await visible("#access-token");
    const viewerToken=await page.inputValue("#access-token");
    assert.ok(viewerToken.startsWith("fp1_"));
    await click("#access-dismiss");
    assert.equal(await page.inputValue("#access-token"),"");
    await visible("#access-list [data-revoke]");
    await snap("access");
    const viewer=await browser.newPage({viewport:{width:375,height:800}});
    try {
      await viewer.goto(url);
      await viewer.fill("#token",viewerToken);
      await viewer.click("#login-form .primary");
      await viewer.locator("#login").waitFor({state:"hidden"});
      for(const id of ["#new","#scan","#pause","#settings-open","#toggle-batch","#knowledge-open","#schedules-open",'[data-nav="schedules"]'])
        assert.equal(await viewer.locator(id).isVisible(),false,id);
      await viewer.click("#goals-open");
      await viewer.locator("[data-goal-id]").waitFor();
      assert.equal(await viewer.locator("#goal-new").isVisible(),false);
      const headers={Authorization:"Bearer "+viewerToken,"Content-Type":"application/json"};
      assert.equal((await fetch(url+"/api/schedules",{headers})).status,403);
      assert.equal((await fetch(url+"/api/pause",{headers,method:"POST",body:'{"paused":true}'})).status,403);
      await page.setViewportSize({width:375,height:800});
      await layout("#access");
      await snap("mobile-access");
      await click("#access-list [data-revoke]");
      const revoked=page.waitForResponse(r=>r.url().endsWith("/revoke"));
      await click("#access-confirm");
      assert.equal((await revoked).status(),200);
      assert.equal((await fetch(url+"/api/state",{headers})).status,401);
      await viewer.reload();
      await viewer.locator("#login[open]").waitFor();
    } finally { await viewer.close(); }
    await click("#access-audit-tab");
    await visible("#access-audit");
    await snap("mobile-audit");
    await click("#access-close");
    await click("#logout");
    await visible("#login[open]");
    assert.equal(await page.locator("#rows tr").count(),0);
    console.log("Mobile layout, reset and logout verified");
    await liveCatalog(page,structuredClone(config),data,token,name=>snap("native-"+name));
    const compatible=structuredClone(config);
    delete compatible.model_providers[0].protocol;
    const compatData=path.join(data,"compatible");
    fs.mkdirSync(compatData);
    await liveCatalog(page,compatible,compatData,token,snap);
    assert.deepEqual(errors,[]);
  } catch(e) {
    await snap("failure").catch(()=>{});
    if(page)console.error((await page.locator("dialog[open]").allTextContents()).join(" ").slice(-460));
    throw e;
  } finally {
    if(browser)await browser.close();
    await stop(server);
    fs.rmSync(data,{recursive:true,force:true});
  }
}
main().catch(err=>{console.error(err);process.exitCode=1});
