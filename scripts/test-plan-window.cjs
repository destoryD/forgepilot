// Native live fixture, after test-plan-index. Only page-local routes may
// handle planning and knowledge requests. No model, goal or index writes.
"use strict";
const assert = require("node:assert/strict");
const {randomUUID} = require("node:crypto");

module.exports = async ({page,url,snap=async()=>{}}) => {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  assert.ok(await page.evaluate(()=>state.mode==="live" && window.pilotIsAdmin() && !state.restore_required));
  await page.waitForFunction(()=>state.paused || !document.querySelector("#runner-warning").hidden);
  const viewport=page.viewportSize(), pricing={provider:"default",model:"planner-v1",remaining:12};
  const path="internal/billing/refund.go", indexed_at="2026-10-05T11:00:00Z";
  const result={...pricing,replayed:true,cost_usd:.025,steps:[{title:"核对退款记录"}]};
  const previews=[], paid=[], exact=[], latest=[], unexpected=[];
  const revision=()=>previews.length.toString(16).padStart(64,"0");
  let receiptWindow="a".repeat(64), allowReplay=false, response="lost", release, entered;
  const held=new Promise(resolve=>{release=resolve;});
  const started=new Promise(resolve=>{entered=resolve;});
  const handle=async route=>{
    const req=route.request(), target=new URL(req.url());
    const reply=(json,status=200)=>route.fulfill({status,json});
    if(target.origin===url && req.method()==="GET") {
      if(target.pathname!=="/api/knowledge") return route.fallback();
      return reply({repo:target.searchParams.get("repo"),base:"main",indexed:true,sha:"b".repeat(40),
        indexed_at,truncated:false,files:[{path,language:"Go",symbols:[]}],file_matches:1,page:1,pages:1});
    }
    if(target.origin===url && req.method()==="POST" && !target.search) {
      switch(target.pathname) {
        case "/api/goals/plan/preview": {
          const input=req.postDataJSON();
          previews.push(input);
          const extra=input.context_paths?{context_paths:[path],indexed_at,truncated:false,prompt_bytes:430}:{};
          return reply({...pricing,estimate_usd:.04,revision:revision(),receipt_window:receiptWindow,...extra});
        }
        case "/api/goals/plan/replay":
          exact.push(req.postDataJSON());
          return allowReplay?reply(result):reply({error:"原请求未命中"},404);
        case "/api/goals/plan/lookup":
          latest.push(req.postDataJSON());
          return reply({...result,steps:[{title:"另一请求的草稿"}]});
        case "/api/goals/plan":
          paid.push(req.postDataJSON());
          if(response==="held") {entered(); await held; return route.abort("aborted");}
          if(response==="lost") return route.abort("failed");
          if(response==="expired") return reply({error:"原报价已失效"},409);
          return reply(result);
      }
    }
    unexpected.push(req.method()+" "+target.pathname);
    return route.abort("blockedbyclient");
  };
  const original="#goal-plan-original", warning="#goal-plan-window", agree="#goal-plan-again";
  const confirm="#goal-plan-confirm", paths="#goal-index-confirm", offer="#goal-plan-offer";
  const idle=()=>page.locator('#goal-plan[aria-busy="false"]').waitFor();
  const submit=async(button,suffix,status=200)=>{
    const pending=page.waitForResponse(r=>r.url()===url+"/api/goals/plan"+suffix && r.request().method()==="POST");
    await page.click(button);
    assert.equal((await pending).status(),status);
    await idle();
  };
  const preview=async again=>{
    await submit("#goal-plan-preview","/preview");
    assert.ok(await page.isVisible(offer));
    assert.equal(await page.isVisible(warning),again);
    assert.equal(await page.isChecked(agree),false);
    assert.equal(await page.isChecked(paths),false);
    assert.equal(await page.isDisabled(confirm),again || await page.isVisible(paths));
  };
  const loseResponse=async()=>{
    const count=paid.length;
    await page.click(confirm);
    await idle();
    assert.equal(paid.length,count+1);
    assert.match(await page.innerText("#goal-plan-status"),/可能已计费/);
    assert.match(await page.innerText(confirm),/重试原请求/);
    assert.ok(await page.isEnabled(confirm));
    assert.ok(await page.isVisible(original));
  };
  const shot=async(width,height,name)=>{
    await page.setViewportSize({width,height});
    await page.locator(warning).evaluate(el=>el.scrollIntoView({block:"center"}));
    for(const id of ["html","#goals-dialog","#goal-form","#goal-plan","#goal-plan-tools",offer,warning]) {
      const size=await page.locator(id).evaluate(el=>{
        const {left,right}=el.getBoundingClientRect();
        return [el.clientWidth,el.scrollWidth,left,right,innerWidth];
      });
      const [box,content,left,right,screen]=size;
      assert.ok(box>0 && content<=box+1 && left>=-1 && right<=screen+1,id+" overflow "+size);
    }
    await snap(name);
  };
  await page.route("**/*",handle);
  try {
    await page.click("#goals-open");
    await page.click("#goal-new");
    const input={repo:await page.inputValue("#goal-repo"),title:"核对退款流程 "+randomUUID().slice(0,8),
      description:"检查重复退款和异常重试。",context_paths:[path]};
    assert.ok(input.repo);
    await page.fill("#goal-title",input.title);
    await page.fill("#goal-description",input.description);
    await page.locator("[data-goal-title]").first().fill("保留人工验收项");
    await page.click("#goal-plan summary");
    await page.check("#goal-index-enable");
    await page.check("#goal-index-results input");
    assert.ok(await page.isHidden(original));
    await preview(false);
    assert.deepEqual(previews,[input]);
    await page.check(paths);
    await loseResponse();
    const key=paid[0].idempotency_key, byKey={...input,idempotency_key:key};
    assert.match(key,/^[0-9a-f-]{36}$/);
    assert.deepEqual(paid,[{...byKey,revision:revision(),confirm:true,context_confirmed:true}]);

    // Recovery is read-only even when a different matching draft exists.
    receiptWindow="b".repeat(64);
    await submit(original,"/replay",404);
    assert.match(await page.innerText("#goal-plan-status"),/未找到原请求.*可能已计费/);
    assert.deepEqual(exact,[byKey]);
    assert.ok(await page.isHidden("#goal-plan-results"));
    assert.ok(await page.isChecked(paths));
    assert.ok(await page.isEnabled(confirm));
    await preview(true);
    await shot(1360,880,"plan-window");
    await shot(320,720,"mobile-plan-window");
    await page.setViewportSize(viewport);
    await page.check(paths);
    assert.ok(await page.isDisabled(confirm));
    await page.check(agree);
    assert.ok(await page.isEnabled(confirm));
    await preview(true);
    await page.check(agree);
    assert.ok(await page.isDisabled(confirm));
    await page.fill("#goal-title",input.title+"（修改）");
    assert.ok(await page.isHidden(original));
    assert.ok(await page.isHidden(offer));
    assert.equal(await page.isChecked(agree),false);
    await page.fill("#goal-title",input.title);
    assert.ok(await page.isVisible(original));

    // A one-sided downgrade cannot silently authorize a fresh request.
    receiptWindow=undefined;
    await preview(true);
    receiptWindow="b".repeat(64);
    await preview(true);
    assert.equal(paid.length,1);
    assert.deepEqual(latest,[]);
    await page.check(agree);
    await page.check(paths);
    await loseResponse();
    assert.deepEqual(paid[1],{...byKey,revision:revision(),confirm:true,context_confirmed:true});
    assert.ok(await page.isChecked(agree));
    assert.ok(await page.isChecked(paths));
    response="replay";
    await submit(confirm,"");
    assert.deepEqual(paid[2],paid[1]);
    assert.match(await page.innerText("#goal-plan-list"),/核对退款记录/);
    assert.match(await page.innerText("#goal-plan-status"),/未重复调用/);

    const restoreInput=async()=>{
      await page.fill("#goal-title",input.title+"（暂存）");
      await page.fill("#goal-title",input.title);
      assert.ok(await page.isVisible(original));
    };
    await restoreInput();
    allowReplay=true;
    await submit(original,"/replay");
    assert.deepEqual(exact,[byKey,byKey]);
    assert.match(await page.innerText("#goal-plan-list"),/核对退款记录/);
    assert.deepEqual(latest,[]);
    await restoreInput();
    await submit("#goal-plan-lookup","/lookup");
    assert.deepEqual(latest,[input]);
    assert.match(await page.innerText("#goal-plan-list"),/另一请求的草稿/);
    assert.equal(paid.length,3);

    // Editing while the first legacy request is in flight must retain
    // its key. Without a window ID even a legacy re-quote needs consent.
    await restoreInput();
    await page.uncheck("#goal-index-enable");
    assert.ok(await page.isHidden(original));
    receiptWindow=undefined;
    await preview(false);
    response="held";
    await page.click(confirm);
    let timer;
    try {
      await Promise.race([started,new Promise((_,reject)=>{
        timer=setTimeout(()=>reject(new Error("No pending planning request")),10000);
      })]);
    } finally {
      clearTimeout(timer);
    }
    await page.fill("#goal-title",input.title+"（放弃等待）");
    release();
    await idle();
    assert.ok(await page.isHidden(original));
    await page.fill("#goal-title",input.title);
    assert.ok(await page.isVisible(original));
    assert.equal(paid.length,4);
    assert.notEqual(paid[3].idempotency_key,key);
    await preview(true);
    await page.check(agree);
    response="lost";
    await page.click(confirm);
    await idle();
    assert.match(await page.innerText("#goal-plan-status"),/可能已计费/);
    assert.ok(await page.isVisible(warning));
    assert.equal(await page.isChecked(agree),false);
    assert.ok(await page.isDisabled(confirm));
    assert.equal(paid.length,5);
    assert.equal(paid[4].idempotency_key,paid[3].idempotency_key);
    receiptWindow="c".repeat(64);
    await preview(true);
    await page.check(agree);
    response="expired";
    await submit(confirm,"",409);
    assert.ok(await page.isHidden(offer));
    assert.equal(await page.isChecked(agree),false);
    await preview(true);
    assert.equal(paid.length,6);
    assert.equal(paid[5].idempotency_key,paid[3].idempotency_key);
    assert.equal(await page.locator("[data-goal-title]").count(),1);
    assert.equal(await page.locator("[data-goal-title]").first().inputValue(),"保留人工验收项");
    page.once("dialog",d=>d.accept());
    await page.click("#goal-close");
    await page.locator("#task-workspace").waitFor();
    assert.deepEqual(unexpected,[]);
  } finally {
    release();
    await page.unroute("**/*",handle);
    await page.setViewportSize(viewport);
  }
  console.log("Exact plan recovery, uncertain requests, receipt window changes and mobile consent verified");
};
