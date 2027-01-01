"use strict";
const assert=require("node:assert/strict");

// Start on the disposable demo's task list. All writes are intercepted.
module.exports=async ({page,url,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  assert.equal(await page.evaluate(()=>state?.mode),"demo");
  assert.ok(await page.isVisible("#task-workspace"));
  const api=url+"/api/**",board=url+"/api/goals",summary=url+"/api/state?view=summary";
  const pageRoot=page.locator("#goals-dialog"),form=page.locator("#goal-form");
  const saved={json:{id:"0123456789abcdef",created:true}};
  const refused={status:409,json:{error:"保留这份目标草稿"}};
  const writes=[],pending=[];
  let rejectSummary=false,summaryFailures=0;
  const guard=async route=>{
    const req=route.request();
    if (req.method()==="GET" && req.url()===summary && rejectSummary) {
      summaryFailures++;
      return route.fulfill({status:503,json:{error:"演示摘要暂不可用"}});
    }
    if (["GET","HEAD"].includes(req.method())) return route.fallback();
    if (req.method()==="POST" && req.url()===board) {
      const ticket=pending[writes.length];
      writes.push(req.postDataJSON().title);
      return route.fulfill(ticket ? await ticket.reply : refused);
    }
    writes.push(req.method()+" "+req.url());
    return route.fulfill(refused);
  };
  // Wait for the real handler's finally, not just delivery of the response.
  // The handle keeps this observer out of the dashboard's global state.
  const observer=await page.evaluateHandle(()=>{
    const form=document.querySelector("#goal-form"),submit=form.onsubmit;
    const refresh=window.refreshPilot,calls=[];
    form.onsubmit=function(event) {
      const result=submit.call(this,event);
      calls.push(result);
      return result;
    };
    return {
      calls,
      rejectRefresh(){window.refreshPilot=async()=>{throw new Error("演示刷新异常");};},
      async retry(){
        const n=calls.length;
        form.requestSubmit();
        await calls[n];
      },
      restore(){form.onsubmit=submit;window.refreshPilot=refresh;}
    };
  });
  const reset=()=>pageRoot.evaluate(el=>el.close());
  const draft=async title=>{
    await page.click("#goals-open");
    await page.click("#goal-new");
    await page.fill("#goal-title",title);
    await page.fill("[data-goal-title]","验证 "+title);
  };
  const locked=()=>form.evaluate(el=>el.querySelector(".body").inert &&
    ["goal-close","goal-submit","goal-back"].every(id=>document.getElementById(id).disabled));
  const submit=async()=>{
    const ticket={};
    ticket.reply=new Promise(resolve=>{ticket.release=resolve;});
    pending.push(ticket);
    const n=await observer.evaluate(s=>s.calls.length);
    await Promise.all([page.waitForRequest(r=>r.method()==="POST" && r.url()===board),page.click("#goal-submit")]);
    assert.ok(await locked(),"a pending goal must lock its controls");
    return async reply=>{
      ticket.release(reply);
      await observer.evaluate((s,i)=>s.calls[i],n);
    };
  };
  await page.route(api,guard);
  try {
    await draft("原目标");
    const finishOld=await submit();
    // Invoke the workspace's synchronous close/reset without logging out.
    await reset();
    await draft("新目标");
    const finishNew=await submit();
    await finishOld(saved);
    const stillLocked=await locked();
    assert.equal(await page.inputValue("#goal-title"),"新目标");
    await snap("goal-stale-submit");
    await finishNew(refused);
    assert.match(await page.innerText("#goal-error"),/保留这份目标草稿/);
    assert.ok(await page.isEnabled("#goal-submit"));

    // A genuine HTTP failure is caught by the dashboard refresh routine.
    // The accepted POST is definitive even when its summary cannot load.
    const retry=await submit();
    rejectSummary=true;
    const response=page.waitForResponse(r=>r.url()===summary && r.status()===503);
    await Promise.all([retry(saved),response]);
    rejectSummary=false;
    assert.ok(summaryFailures>0);
    const closedOnHTTPFailure=await form.isHidden();
    await observer.evaluate(s=>s.retry());
    await snap("goal-saved-summary-error");
    await reset();
    await page.evaluate(()=>window.refreshPilot());

    // Independently exercise rejection of the refresh helper itself. This
    // models an exception outside the normal HTTP error handling path.
    await draft("确认保存后刷新异常");
    const finish=await submit();
    await observer.evaluate(s=>s.rejectRefresh());
    await finish(saved);
    const closedOnException=await form.isHidden();
    await observer.evaluate(s=>s.retry());
    assert.deepEqual({stillLocked,closedOnHTTPFailure,closedOnException,writes},{
      stillLocked:true,closedOnHTTPFailure:true,closedOnException:true,
      writes:["原目标","新目标","新目标","确认保存后刷新异常"]
    });
    console.log("Goal saves stay locked across stale replies and cannot be repeated after a refresh failure");
  } finally {
    rejectSummary=false;
    if(await pageRoot.isVisible()) await reset();
    for (const ticket of pending) ticket.release(refused);
    await observer.evaluate(async s=>{s.restore();await Promise.allSettled(s.calls);});
    await observer.dispose();
    await page.unroute(api,guard);
    if (summaryFailures) await page.evaluate(()=>window.refreshPilot());
  }
};
