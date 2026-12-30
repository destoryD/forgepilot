"use strict";
const assert=require("node:assert/strict");

// Run on the signed-in demo board before test-ui.cjs marks notifications
// read. Hold one *read* until details open, then let the real reply rebuild
// the list, detaching the element to which a native dialog restores focus.
module.exports=async ({page,url,snap})=>{
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  const desktop=page.viewportSize(),start=page.url(),api=url+"/api/**";
  const writes=[],rows=page.locator("#inbox-list [data-inbox-task]");
  const unread=await page.innerText("#inbox-count");
  assert.ok(Number(unread)>0);
  const link=page.locator('#nav-panel [data-nav="inbox"]');
  const visible=selector=>page.locator(selector).waitFor();
  const verify=async(overlays=[])=>{
    await visible('html[data-route="inbox"] #page-workspace > #inbox-dialog[open]');
    assert.equal(new URL(page.url()).hash,"#/inbox");
    assert.equal(await link.getAttribute("aria-current"),"page");
    assert.equal(await page.isVisible("#task-workspace"),false);
    assert.deepEqual(await page.locator("dialog[open]").evaluateAll(ds=>ds.map(d=>d.id)),overlays);
  };
  const returned=async id=>{
    await page.waitForFunction(id=>!document.querySelector("dialog[open]") &&
      document.activeElement?.dataset.inboxTask===id,id).catch(async err=>{
      console.error("Inbox focus after close",await page.evaluate(()=>({
        route:location.hash,open:[...document.querySelectorAll("dialog[open]")].map(d=>d.id),
        tag:document.activeElement?.nodeName,focus:document.activeElement?.id,
        inbox:document.querySelector("#inbox-dialog").open,rows:document.querySelectorAll("#inbox-list [data-inbox-task]").length
      })));
      throw err;
    });
    await verify();
    assert.equal(await page.getAttribute("#inbox-unread","aria-pressed"),"true");
    assert.equal(await page.innerText("#inbox-count"),unread);
  };
  let resume,pending=false;
  const held=new Promise(resolve=>{resume=resolve;});
  const guard=async route=>{
    const req=route.request();
    if (!["GET","HEAD"].includes(req.method())) {
      writes.push(req.method()+" "+new URL(req.url()).pathname);
      return route.fulfill({status:409,json:{error:"Unexpected write during inbox navigation"}});
    }
    if (pending && req.url()===url+"/api/inbox") {
      pending=false;
      await held;
    }
    return route.fallback();
  };
  await page.route(api,guard);
  try {
    await link.click();
    await verify();
    await page.click("#inbox-unread");
    await rows.first().waitFor();
    const position=await page.evaluate(()=>history.length);
    pending=true;
    const request=page.waitForRequest(r=>r.url()===url+"/api/inbox" && r.method()==="GET");
    await page.click("#inbox-refresh");
    await request;
    await visible("#inbox-refresh:disabled");
    const id=await rows.first().getAttribute("data-inbox-task");
    await rows.first().click();
    await visible("#detail[open] #attempts-open");
    await verify(["detail"]);
    resume();
    await page.waitForFunction(()=>!document.querySelector("#inbox-refresh").disabled);
    await page.click("#attempts-open");
    await visible("#detail:modal > #attempts-dialog .attempt-card:first-child");
    await verify(["detail"]);
    assert.ok(!await page.isVisible("#detail-body"));
    await page.click("#attempts-close");
    await visible("#detail[open] #task-open-logs");
    await page.click("#detail [data-close]");
    await returned(id);
    assert.equal(await page.evaluate(()=>history.length),position);

    await page.setViewportSize({width:320,height:740});
    await rows.last().focus();
    const mobileID=await rows.last().getAttribute("data-inbox-task");
    await page.keyboard.press("Enter");
    await visible("#detail[open] #task-open-logs");
    await verify(["detail"]);
    await page.keyboard.press("Escape");
    await returned(mobileID);
    assert.ok(await page.locator("#inbox-dialog").evaluate(el=>el.scrollWidth<=el.clientWidth+1));
    await snap("mobile-inbox-return");

    // An explicit page change must dispose of the inbox normally, without
    // a spurious trip through the board or a delayed focus jump from details.
    await page.keyboard.press("Enter");
    await visible("#detail[open] #task-open-logs");
    await page.click("#task-open-logs");
    await visible('html[data-route="logs"] #logs-dialog[open][data-phase="ready"]');
    assert.equal(await page.inputValue("#logs-task"),mobileID);
    assert.equal(await page.locator("dialog[open]").count(),0);
    await page.goBack();
    await verify();
    await page.goBack();
    await page.waitForURL(start);
    await visible("#task-workspace");
    await page.goForward();
    await verify();
    await page.reload({waitUntil:"domcontentloaded"});
    await verify();
    await rows.first().waitFor();
    await page.waitForFunction(n=>document.getElementById("inbox-count").textContent===n,unread);
    await page.click("#inbox-close");
    await page.waitForURL(start);
    await visible("#task-workspace");
    assert.deepEqual(writes,[]);
    console.log("Inbox filters, focus after redraw, task history, mobile log navigation and Back verified");
  } finally {
    resume();
    await page.unroute(api,guard);
    await page.setViewportSize(desktop);
  }
};
