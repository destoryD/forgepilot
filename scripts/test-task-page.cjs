"use strict";
const assert=require("node:assert/strict");

// Run on the signed-in demo after task review and before reading the inbox.
module.exports=async function taskPageUI({page,url,token,snap=async()=>{}}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  const saved=page.viewportSize(),theme=await page.getAttribute("html","data-theme");
  const unread=await page.innerText("#inbox-count");
  const tasks=await page.evaluate(()=>state.mode==="demo" && state.tasks.filter(t=>!t.archived)
    .map(({id,title,status})=>({id,title,status})));
  assert.ok(tasks.length>=2);
  const first=tasks.find(t=>t.status==="pr_open"),second=tasks.find(t=>t.id!==first.id);
  const missing="dead000000000148";
  assert.ok(!tasks.some(t=>t.id===missing));
  const href=id=>url+"/#/tasks/"+id;
  const section="section#task-detail-page[open]";
  const writes=[],api=url+"/api/**";
  let holdDetail=false, holdHistory=false, release, releaseHistory;
  const pending=new Promise(done=>{release=done;});
  const loadingHistory=new Promise(done=>{releaseHistory=done;});
  let redirect=false,missingStatus;
  // Model a stale summary for one existing row. Obtain the 404 from the
  // same disposable controller, without modifying or deleting a real task.
  const guard=async route=>{
    const req=route.request();
    if (!["GET","HEAD"].includes(req.method())) {
      writes.push(new URL(req.url()).pathname);
      return route.fulfill({status:409,json:{error:"Unexpected write while viewing tasks"}});
    }
    if (holdDetail && req.url()===url+"/api/tasks/"+first.id) {
      holdDetail=false;
      await pending;
      return route.abort();
    }
    if (holdHistory && req.url()===url+"/api/attempts?id="+first.id) {
      holdHistory=false;
      await loadingHistory;
      return route.abort();
    }
    if (redirect && req.url()===url+"/api/tasks/"+first.id) {
      const response=await route.fetch({url:url+"/api/tasks/"+missing,maxRedirects:0});
      missingStatus=response.status();
      return route.fulfill({response});
    }
    return route.fallback();
  };
  const visible=selector=>page.locator(selector).first().waitFor();
  const modal=async task=>{
    await page.click('#rows tr[data-id="'+task.id+'"] .task-link');
    await visible("#detail:modal #detail-body .meta");
    assert.equal(await page.innerText("#detail-body .ref"),task.id);
    assert.equal(await page.innerText("#detail-body h3"),task.title);
    assert.equal(await page.locator(section).count(),0);
  };
  const close=async()=>{
    await page.click("#detail [data-close]");
    await page.waitForSelector("#detail-body .meta",{state:"detached"});
  };
  const check=async task=>{
    await visible(section);
    await page.waitForFunction(id=>location.hash==="#/tasks/"+id &&
      document.querySelector("#task-detail-page #detail-body .ref")?.textContent===id,task.id);
    await visible(section+" #detail-actions");
    assert.equal(await page.innerText("#detail-body h3"),task.title);
    assert.equal(await page.locator("dialog[open]").count(),0);
    assert.equal(await page.locator("#detail-body").count(),1);
    assert.equal(await page.locator("#detail-actions").count(),1);
    assert.equal(await page.isVisible("#task-workspace"),false);
    assert.equal(await page.getAttribute('#nav-panel [data-nav="tasks"]',"aria-current"),"page");
  };
  const failed=async id=>{
    await page.waitForFunction(id=>location.hash==="#/tasks/"+id,id);
    await visible(section+" #task-page-error:visible,"+section+" #detail-body [role=alert]:visible");
    assert.equal(await page.locator("dialog[open],#attempts-dialog,#detail-body .ref,#detail-body .meta,"+
      "#detail-body pre,#detail-body .agent-log,#detail-actions [data-mutate],#attempts-open").count(),0);
    const body=await page.innerText(section);
    assert.ok(!body.includes(second.id) && !body.includes(second.title) && !body.includes(first.title));
  };
  const layout=async()=>{
    for (const selector of ["html",section,"#detail-body","#detail-actions"]) {
      const fits=await page.locator(selector).evaluate(el=>{
        const rect=el.getBoundingClientRect();
        return el.clientWidth>0 && el.scrollWidth<=el.clientWidth+1 && rect.left>=-1 && rect.right<=innerWidth+1;
      });
      assert.ok(fits,"task page overflow in "+selector);
    }
  };
  await page.route(api,guard);
  try {
    await page.setViewportSize({width:1360,height:880});
    await modal(first);
    const link=page.locator("#detail:modal a#detail-page-link");
    assert.match(first.id,/^[0-9a-f]{16}$/);
    assert.ok(await link.evaluate(a=>a.href)===href(first.id),"task link should contain only the canonical task path");
    assert.equal(await link.getAttribute("target"),"_blank");
    assert.deepEqual((await link.getAttribute("rel")).trim().split(/\s+/).sort(),["noopener","noreferrer"]);
    const [tab]=await Promise.all([page.context().waitForEvent("page"),link.click()]);
    try {
      await tab.waitForURL(href(first.id));
      await tab.waitForSelector("#login[open]");
      assert.ok(await tab.evaluate(()=>window.opener===null && !document.referrer && !sessionStorage.getItem("forgepilot-token")));
      await tab.fill("#token",token);
      await tab.click("#login-form button");
      await tab.waitForSelector(section+" #detail-body .meta");
      assert.equal(await tab.innerText("#detail-body .ref"),first.id);
      assert.ok(tab.url()===href(first.id),"login lost the canonical task link");
    } finally {
      await tab.close();
      await page.bringToFront();
    }
    // Expanding in this tab is synchronous. A delayed native close event
    // must not clear the shared body once the new page owns it.
    await page.click("#detail-page-open");
    await check(first);
    await page.click("#task-page-back");
    await visible("#task-workspace");
    // A cache restoration revalidates the login in the same document.
    // Hold the old request across that boundary and keep the same task tag.
    holdDetail=true;
    const started=page.waitForRequest(url+"/api/tasks/"+first.id);
    await page.click('#rows tr[data-id="'+first.id+'"] .task-id-link');
    await started;
    await visible("#task-detail-page[aria-busy=true]");
    await page.waitForFunction(()=>document.getElementById("task-detail-page").open);
    const originalTag=await page.evaluate(()=>{
      dispatchEvent(new PageTransitionEvent("pagehide",{persisted:true}));
      return stateTag;
    });
    assert.ok(await page.evaluate(()=>document.documentElement.hidden && !detailRequest && !detailCache));
    const fresh=page.waitForResponse(url+"/api/tasks/"+first.id);
    await page.evaluate(()=>dispatchEvent(new PageTransitionEvent("pageshow",{persisted:true})));
    assert.equal((await fresh).status(),200);
    release();
    await check(first);
    assert.ok(await page.evaluate(tag=>tag===stateTag && detailReady() && !detailFailure,originalTag));
    holdHistory=true;
    const beganHistory=page.waitForRequest(url+"/api/attempts?id="+first.id);
    await page.click("#attempts-open");
    await beganHistory;
    await page.evaluate(()=>dispatchEvent(new PageTransitionEvent("pagehide",{persisted:true})));
    assert.equal(await page.locator("#attempts-dialog").count(),0);
    await page.evaluate(()=>dispatchEvent(new PageTransitionEvent("pageshow",{persisted:true})));
    await page.waitForFunction(()=>!document.documentElement.hidden && detailReady() && eventStream?.active);
    releaseHistory();
    await check(first);
    await page.click("#attempts-open");
    await visible("#attempts-list .attempt-card");
    await page.keyboard.press("Escape");
    await check(first);
    await page.click("#task-page-back");
    await visible("#task-workspace");
    // A command arriving before the first route restoration must not be
    // dismissed or leave the address bar and workspace out of sync.
    await page.evaluate(async id=>{
      history.replaceState(null,"","#/tasks/"+id);
      window.ForgeNavigation.refresh({});
      window.ForgeNavigation.refresh({state,role:accessRole});
      document.getElementById("nav-search").click();
      await new Promise(requestAnimationFrame);
    },first.id);
    assert.ok(await page.isVisible("#nav-launcher[open]"));
    await page.keyboard.press("Escape");
    await check(first);
    await page.click("#task-page-back");
    await visible("#task-workspace");
    const direct=page.locator('#rows tr[data-id="'+second.id+'"] .task-id-link');
    assert.equal(await direct.getAttribute("href"),href(second.id));
    await direct.click();
    await check(second);
    await page.click("#nav-search");
    await page.fill("#nav-command",first.id);
    await page.keyboard.press("Enter");
    await check(first);
    await page.click("#task-open-logs");
    await page.waitForURL(url+"/#/logs");
    await visible("#logs-dialog[open]");
    assert.equal(await page.inputValue("#logs-task"),first.id);
    await page.goBack();
    await check(first);
    await page.click("#task-page-back");
    await visible("#task-workspace");

    // Only the current tab is authenticated. Never read or overwrite the
    // system clipboard; capture the text passed to writeText in this document.
    await page.goto(url+"/?from=task-page-test#/tasks/"+first.id);
    await check(first);
    const capture=await page.evaluateHandle(()=>{
      const prior=Object.getOwnPropertyDescriptor(navigator,"clipboard"),values=[];
      Object.defineProperty(navigator,"clipboard",{configurable:true,value:{writeText:async v=>{values.push(v);}}});
      return {values,restore(){
        if (prior) Object.defineProperty(navigator,"clipboard",prior);
        else delete navigator.clipboard;
      }};
    });
    try {
      await page.click("#detail-copy-link");
      await page.waitForFunction(c=>c.values.length>0,capture);
      assert.ok(await capture.evaluate((c,expected)=>c.values.length===1 && c.values[0]===expected,href(first.id)),
        "copied task link must drop query parameters");
      await page.evaluate(()=>{navigator.clipboard.writeText=async()=>{throw new Error("Unavailable")};});
      await page.click("#detail-copy-link");
      await visible("#task-link-text:focus");
      assert.ok(await page.locator("#task-link-text").evaluate((el,expected)=>el.readOnly && el.value===expected &&
        el.selectionStart===0 && el.selectionEnd===expected.length,href(first.id)));
    } finally {
      await capture.evaluate(c=>c.restore());
      await capture.dispose();
    }
    await page.evaluate(()=>history.replaceState(history.state,"",location.pathname+location.hash));
    await page.reload({waitUntil:"domcontentloaded"});
    await check(first);
    await layout();
    await snap("task-page");
    await page.click("#attempts-open");
    await visible(section+" #attempts-list .attempt-card");
    assert.equal(await page.locator("dialog[open]").count(),0);
    assert.match(await page.innerText("#attempts-list"),/人工已批准/);
    await page.click("#attempts-close");
    await check(first);

    await page.goto(href(second.id));
    await check(second);
    await page.goBack();
    await check(first);
    await page.goForward();
    await check(second);
    await page.setViewportSize({width:320,height:740});
    await page.evaluate(async()=>{
      document.documentElement.dataset.theme="dark";
      window.scrollTo(0,0);
      await new Promise(requestAnimationFrame);
      await Promise.allSettled(document.getAnimations().filter(a=>a instanceof CSSTransition).map(a=>a.finished));
    });
    await layout();
    await snap("mobile-task-page");

    redirect=true;
    await page.goto(href(first.id));
    await failed(first.id);
    assert.equal(missingStatus,404);
    redirect=false;
    await page.goBack();
    await check(second);
    await page.goto(href(missing));
    await failed(missing);
    await page.click("#task-page-back");
    await page.waitForURL(url+"/#/tasks");
    await visible("#task-workspace");
    await modal(first);
    await close();
    assert.deepEqual(writes,[]);
    console.log("Standalone task links, copy, history, refresh, stale 404, mobile layout and modal return verified");
  } finally {
    release();
    releaseHistory();
    await page.unroute(api,guard);
    await page.setViewportSize(saved);
    await page.evaluate(t=>{
      if (t===null) delete document.documentElement.dataset.theme;
      else document.documentElement.dataset.theme=t;
    },theme);
  }
  await page.waitForFunction(n=>document.querySelector("#inbox-count")?.textContent===n,unread);
};
