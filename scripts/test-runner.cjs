"use strict";
// Run against a signed-in demo and a disposable live controller with an
// intentionally absent socket. Only supplementary failure fixtures use routes.
const assert = require("node:assert/strict");

module.exports = async ({page,url,snap,live=false}) => {
  const endpoint=url+"/api/v1/runner";
  const nav=id=>page.locator('#nav-panel [data-nav="'+id+'"]');
  const click=id=>page.locator(id).click();
  const wait=async (phase="ready")=>page.locator('#runner-page[data-phase="'+phase+'"]').waitFor();
  const field=id=>page.innerText("#runner-"+id);
  const poll=async action=>{
    const pending=page.waitForResponse(r=>r.url()===endpoint);
    await action();
    const res=await pending;
    assert.equal(res.request().method(),"GET");
    assert.equal(res.status(),200);
    await wait();
    return res.json();
  };
  const refresh=()=>click("#runner-refresh");
  const fixture=async (data,phase="ready",status=200)=>{
    await page.route(endpoint,r=>r.fulfill({status,json:data}),{times:1});
    await refresh();
    await wait(phase);
  };
  const layout=async()=>{
    assert.ok(await page.evaluate(()=>["html","#runner-page","#runner-overview","#runner-capacity","#runner-probes","#runner-resources"]
      .every(sel=>{const el=document.querySelector(sel);return !el || el.scrollWidth<=el.clientWidth+1;})),"runner page overflow");
  };
  let observation=await poll(()=>nav("runner").click());
  assert.equal(await page.locator("dialog[open]").count(),0);
  assert.equal(new URL(page.url()).hash,"#/runner");
  assert.ok(await page.isChecked("#runner-auto"));
  await page.uncheck("#runner-auto");
  assert.equal(await field("workers"),String(observation.workers));
  for (const id of ["active","queued","held","testing"]) assert.equal(await field(id),String(observation[id]));
  if (live) {
    if (observation.status==="pending") observation=await poll(refresh);
    assert.equal(observation.status,"unavailable");
    assert.equal(observation.kind,"sidecar");
    assert.equal(observation.reason,"unreachable");
    assert.equal(observation.ready,false);
    assert.ok(observation.checks>=1 && observation.failed_checks===observation.checks);
    assert.match(await field("guide"),/无法连接执行器/);
    assert.equal(await field("ready"),"未就绪");
    assert.equal(await field("consecutive"),String(observation.checks));
    assert.equal(await field("slots"),String(observation.slots));
    assert.equal(await field("latency"),observation.latency_ms+" ms");
    assert.equal(await field("cpu"),observation.cpu+" 核");
    assert.equal(await field("memory"),observation.memory_mib+" MiB");
    assert.ok(!/absent\.sock|fake-model|fake-github/.test(await field("content")));
    await layout();
    await snap("runner");
    await click("#nav-theme");
    await page.setViewportSize({width:375,height:800});
    await layout();
    await snap("mobile-runner");
    await page.setViewportSize({width:320,height:640});
    await layout();
    await page.setViewportSize({width:1360,height:880});
    await click("#nav-theme");
    for (const [reason,pattern] of [["daemon",/守护进程/],["cpu",/配额/],["image",/测试镜像/],["timeout",/超时/],["private-diagnostic",/未通过/]]) {
      await fixture({...observation,reason});
      assert.match(await field("guide"),pattern);
      assert.doesNotMatch(await field("content"),/private-diagnostic/);
    }
    await fixture({...observation,kind:"local",status:"ready",ready:true,reason:undefined,
      checks:observation.checks+1,consecutive_failures:0});
    assert.equal(await field("kind"),"本机 Docker");
    assert.equal(await field("health"),"已就绪");
    assert.equal(await field("consecutive"),"0");
  } else {
    assert.equal(observation.kind,"demo");
    assert.equal(observation.status,"demo");
    assert.equal(observation.checks,0);
    assert.equal(await page.locator("#runner-probes,#runner-resources").count(),0);
    assert.equal(await field("health"),"离线演示");
    await snap("runner-demo");
    await fixture({...observation,active:"invalid"},"error");
    assert.equal(await page.locator("#runner-overview").count(),0);
    await fixture({error:"private-diagnostic"},"error",403);
    assert.match(await field("message"),/无权/);
    assert.doesNotMatch(await field("message"),/private-diagnostic/);
    assert.ok(await page.isDisabled("#runner-auto"));
    await poll(refresh);
    assert.ok(await page.isEnabled("#runner-auto"));
    // Hold a request across navigation and ensure the old monitor is gone.
    let release,entered,finished;
    const gate=new Promise(resolve=>release=resolve);
    const started=new Promise(resolve=>entered=resolve);
    const done=new Promise(resolve=>finished=resolve);
    await page.route(endpoint,async r=>{
      entered();
      await gate;
      try { await r.fulfill({json:{...observation,workers:91}}); }
      finally { finished(); }
    },{times:1});
    const aborted=page.waitForEvent("requestfailed",{predicate:r=>r.url()===endpoint});
    await refresh();
    await started;
    try {
      await wait("loading");
      await nav("goals").click();
      await aborted;
    } finally { release(); }
    await done;
    assert.equal(await page.locator("#runner-page").count(),0);
    assert.ok(await page.isVisible("#goals-dialog"));
    await poll(()=>nav("runner").click());
    assert.equal(await field("workers"),String(observation.workers));
  }
  await nav("tasks").click();
  assert.equal(await page.locator("#runner-page").count(),0);
  console.log("Runner page verified for "+observation.mode);
};
