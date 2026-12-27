// Run against a disposable local demo, never an operator's server.
// Requires playwright-core, a Chromium executable and a built ForgePilot binary.
"use strict";
const {chromium} = require("playwright-core");
const {spawn} = require("node:child_process");
const {randomBytes} = require("node:crypto");
const fs = require("node:fs");
const net = require("node:net");
const os = require("node:os");
const path = require("node:path");
const {once} = require("node:events");
const assert = require("node:assert/strict");
const delay = n => new Promise(resolve=>setTimeout(resolve,n));
const env = process.env;

async function main() {
  const data=fs.mkdtempSync(path.join(os.tmpdir(),"forgepilot-ui-"));
  const token=randomBytes(32).toString("hex");
  const listener=net.createServer();
  listener.listen(0,"127.0.0.1");
  await once(listener,"listening");
  const address="127.0.0.1:"+listener.address().port;
  listener.close();
  await once(listener,"close");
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
    await click("#settings-open");
    await visible("#pref-workers");
    await snap("settings");
    await fill("#pref-workers","3");
    await click("#pref-tab-policy");
    await page.locator('[name="require_approval"]').check();
    await saved();
    await click("#pref-tab-checks");
    await click("#pref-run");
    await page.getByText("任务存储",{exact:true}).first().waitFor();
    await snap("checks");
    await click("#pref-tab-deploy");
    await click("#pref-wizard");
    await fill('.setup-repo [name="name"]',"demo/sample");
    await fill('.setup-repo [name="paths"]',"internal/");
    await click("#setup-next");
    await fill("#setup-model_endpoint","https://model.invalid/v1");
    await fill("#setup-model","writer");
    await fill("#setup-input_per_million_usd","1");
    await fill("#setup-output_per_million_usd","2");
    await click("#setup-next");
    await visible("#setup-require_approval");
    await click("#setup-next");
    await visible("#setup-preview");
    await snap("setup");
    const download=page.waitForEvent("download");
    await click("#setup-next");
    const config=JSON.parse(fs.readFileSync(await (await download).path(),"utf8"));
    assert.equal(config.repositories[0].name,"demo/sample");
    assert.equal(config.mode,"live");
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
    await button("#detail-actions","退回修改");
    assert.ok(await page.locator("#confirm-action").isDisabled());
    await fill("#feedback","请重新检查边界。");
    await click("#confirm-action");
    await visible("#detail .failed");
    await button("#detail-actions","重新执行");
    await click("#confirm-action");
    await visible("#detail .awaiting_approval");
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
    await click("#report-close");
    console.log("Report filters and redacted download verified");
    await page.setViewportSize({width:375,height:800});
    await layout("body");
    await layout(".mast-inner");
    assert.ok(await page.locator(".c-repo .clip").first().evaluate(el=>el.scrollWidth<=el.clientWidth),"repository name unnecessarily truncated");
    await snap("mobile");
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
    await page.selectOption("#pref-mobile","history");
    await click("#pref-reset");
    await click("#pref-accept");
    await page.waitForFunction(()=>document.querySelector("#workers").textContent==="/ 2");
    await click("#pref-close");
    await click("#environment");
    await click("#logout");
    await visible("#login[open]");
    assert.equal(await page.locator("#rows tr").count(),0);
    assert.deepEqual(errors,[]);
    console.log("Mobile layout, reset and logout verified");
  } catch(e) {
    await snap("failure").catch(()=>{});
    if(page)console.error((await page.locator("dialog[open]").allTextContents()).join(" ").slice(-460));
    throw e;
  } finally {
    if(browser)await browser.close();
    if(server.exitCode===null&&server.signalCode===null){
      const closed=once(server,"exit");
      server.kill();
      await closed;
    }
    fs.rmSync(data,{recursive:true,force:true});
  }
}
main().catch(err=>{console.error(err);process.exitCode=1});
