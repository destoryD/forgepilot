// Invoke in test-ui.cjs before revoking the disposable scoped viewer token.
// Playwright may disable BFCache, so deliver its persisted transitions explicitly.
"use strict";
const assert=require("node:assert/strict");

module.exports=async ({browser,url,token,viewerToken})=>{
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.ok(token && viewerToken && token!==viewerToken);
  const page=await browser.newPage({viewport:{width:1360,height:880}});
  page.setDefaultTimeout(12000);
  let stale="", mode="", release;
  const held=new Promise(resolve=>{release=resolve;});
  const faults=[];
  page.on("pageerror",()=>faults.push("page error"));
  const me=url+"/api/access/me";
  await page.route("**/*",async route=>{
    const req=route.request();
    if(new URL(req.url()).origin!==url || req.method()!=="GET" ||
        stale && req.headers().authorization==="Bearer "+stale) {
      faults.push("unexpected request or stale credential");
      return route.abort("blockedbyclient");
    }
    if(req.url()===me) {
      if(mode==="expired") return route.fulfill({status:401,json:{error:"session expired"}});
      if(mode==="hold") await held;
    }
    return route.continue();
  });
  const hide=async()=>{
    assert.ok(await page.evaluate(()=>{
      dispatchEvent(new PageTransitionEvent("pagehide",{persisted:true}));
      return document.documentElement.hidden && !eventStream;
    }),"cached workspace was not shielded");
  };
  const show=()=>page.evaluate(()=>{dispatchEvent(new PageTransitionEvent("pageshow",{persisted:true}));});
  const signIn=async()=>{
    await page.fill("#token",token);
    await page.click("#login-form .primary");
    await page.waitForFunction(()=>window.pilotIsAdmin() && eventStream?.active);
    await page.click("#settings-open");
    await page.waitForSelector("#pref-workers:enabled");
  };
  const replaceCredential=async next=>{
    await page.evaluate(value=>{
      if(value) sessionStorage.setItem("forgepilot-token",value);
      else sessionStorage.removeItem("forgepilot-token");
      // Visibility may change before pageshow on a history traversal.
      document.dispatchEvent(new Event("visibilitychange"));
    },next);
    await Promise.all([page.waitForEvent("domcontentloaded"),show()]);
  };
  try {
    await page.goto(url);
    await signIn();
    const draft=await page.inputValue("#pref-workers")==="3"?"4":"3";
    await page.fill("#pref-workers",draft);
    await page.waitForSelector("#pref-save:enabled");
    await hide();
    mode="hold";
    const verification=page.waitForRequest(me);
    await show();
    await verification;
    assert.ok(await page.isHidden("#settings"));
    assert.ok(await page.evaluate(()=>document.documentElement.hidden && !eventStream));
    mode="";
    release();
    await page.waitForSelector("#pref-save:enabled");
    assert.equal(await page.inputValue("#pref-workers"),draft);
    await page.waitForFunction(()=>eventStream?.active);

    // A different document in this tab replaced the privileged login.
    await hide();
    stale=token;
    await replaceCredential(viewerToken);
    await page.waitForFunction(()=>accessRole==="viewer" && eventStream?.active && location.hash==="#/tasks");
    assert.ok(await page.evaluate(key=>sessionStorage.getItem("forgepilot-token")===key,viewerToken));
    assert.equal(await page.locator("#settings [id^=pref-]").count(),0);
    assert.ok(await page.isHidden('[data-nav="agents"]'));
    await page.evaluate(()=>{location.hash="#/agents";});
    await page.waitForURL("**/#/tasks");
    assert.ok(await page.isHidden("#settings"));

    // Logout in the newer document must not resurrect the previous bearer.
    await hide();
    stale=viewerToken;
    await replaceCredential("");
    await page.waitForSelector("#login[open]");
    assert.equal(await page.locator(".workspace-page[open],#rows .task-link").count(),0);
    assert.ok(await page.evaluate(()=>!sessionStorage.getItem("forgepilot-token")));

    // An unchanged storage key can still have expired on the server.
    stale="";
    await signIn();
    await hide();
    mode="expired";
    await show();
    await page.waitForSelector("#login[open]");
    assert.ok(await page.evaluate(()=>!sessionStorage.getItem("forgepilot-token") && !window.pilotIsAdmin()));
    assert.equal(await page.locator("#settings [id^=pref-]").count(),0);
    assert.deepEqual(faults,[]);
  } finally {
    release();
    await page.close();
  }
  console.log("Cached page masking, session revalidation, role changes and logout verified");
};
