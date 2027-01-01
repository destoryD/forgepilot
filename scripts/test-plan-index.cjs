// Called by liveCatalog on the disposable controller before the original
// no-index planning flow. No model, index rebuild or goal creation is allowed.
"use strict";
const assert = require("node:assert/strict");

module.exports = async ({page,url,snap=async()=>{}}) => {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  assert.ok(await page.evaluate(()=>state.mode==="live" && window.pilotIsAdmin() && !state.restore_required));
  await page.waitForFunction(()=>state.paused || !document.querySelector("#runner-warning").hidden);
  const viewport=page.viewportSize(), theme=await page.getAttribute("html","data-theme");
  const files=Array.from({length:13},(_,i)=>"internal/checkout/status_"+String(i).padStart(2,"0")+".go");
  files[12]="internal/settlement/"+ "billing_".repeat(8)+"reconciliation_test.go";
  const indexed_at="2026-10-05T11:00:00Z", pricing={provider:"default",model:"planner-v1",remaining:12};
  const reads=[], previews=[], lookups=[], paid=[], unexpected=[];
  const revision=()=>previews.length.toString(16).padStart(64,"a");
  const routeHandler=async route=>{
    const req=route.request(), target=new URL(req.url()), path=target.pathname;
    const reply=(json,status=200)=>route.fulfill({status,json});
    if(target.origin===url && req.method()==="GET") {
      if(path!=="/api/knowledge") return route.fallback();
      const params=target.searchParams, repo=params.get("repo"), q=params.get("q")||"";
      const number=Number(params.get("page")||1);
      reads.push({repo,q,kind:params.get("kind"),number});
      const matches=files.filter(p=>p.includes(q));
      const rows=matches.slice(12*(number-1),12*number).map(path=>({
        path,language:"Go",symbols:[{name:"CheckPayment",line:12}]
      }));
      return reply({repo,base:"main",indexed:true,sha:"b".repeat(40),indexed_at,truncated:true,
        languages:{Go:files.length},file_count:files.length,symbol_count:files.length,files:rows,
        file_matches:matches.length,history:[],history_matches:0,page:number,pages:Math.max(1,Math.ceil(matches.length/12))});
    }
    if(target.origin===url && req.method()==="POST" && !target.search) {
      if(path==="/api/goals/plan/preview") {
        const input=req.postDataJSON();
        previews.push(input);
        const extra=input.context_paths?{context_paths:[...input.context_paths].sort(),indexed_at,truncated:true,prompt_bytes:3276}:{};
        return reply({...pricing,revision:revision(),estimate_usd:0.04,...extra});
      }
      if(path==="/api/goals/plan/lookup") {
        lookups.push(req.postDataJSON());
        return reply({error:"没有匹配的草稿"},404);
      }
      if(path==="/api/goals/plan") {
        paid.push(req.postDataJSON());
        if(paid.length===1) return reply({error:"报价已过期，请重新预览"},409);
        return reply({...pricing,replayed:false,cost_usd:0.025,steps:[{title:"核对结算状态"}]});
      }
    }
    unexpected.push(req.method()+" "+path);
    return route.abort("blockedbyclient");
  };
  const box=path=>page.locator('#goal-index-results input[type=checkbox][value="'+path+'"]');
  const remove=path=>page.locator('#goal-index-picked [data-remove-path="'+path+'"]');
  const quote="#goal-plan-offer", consent="#goal-index-confirm", send="#goal-plan-confirm";
  const submit=async (button,action,status=200)=>{
    const pending=page.waitForResponse(r=>r.url()===url+"/api/goals/plan"+action && r.request().method()==="POST");
    await page.click(button);
    assert.equal((await pending).status(),status);
    await page.waitForFunction(()=>document.querySelector("#goal-plan").getAttribute("aria-busy")==="false");
  };
  const preview=async()=>{
    await submit("#goal-plan-preview","/preview");
    await page.locator(quote).waitFor();
  };
  const layout=async()=>{
    for(const id of ["html","#goals-dialog","#goal-form","#goal-plan","#goal-index-results","#goal-index-picked","#goal-index-quote"]) {
      const dimensions=await page.locator(id).evaluate(el=>{
        const {left,right}=el.getBoundingClientRect();
        return [el.clientWidth,el.scrollWidth,left,right,innerWidth];
      });
      const [width,content,left,right,screen]=dimensions;
      assert.ok(width>0 && content<=width+1 && left>=-1 && right<=screen+1,id+" overflow "+dimensions);
    }
  };
  await page.route("**/*",routeHandler);
  try {
    await page.click("#goals-open");
    await page.click("#goal-new");
    const input={repo:await page.inputValue("#goal-repo"),title:"梳理账单结算",description:"核对结算边界并补充测试。"};
    assert.ok(input.repo);
    await page.fill("#goal-title",input.title);
    await page.fill("#goal-description",input.description);
    await page.locator("[data-goal-title]").first().fill("人工验收项");
    await page.click("#goal-plan summary");
    assert.equal(await page.isChecked("#goal-index-enable"),false);
    await preview();
    assert.deepEqual(previews,[input]);
    assert.equal(reads.length,0);
    assert.ok(await page.isHidden(consent));
    assert.ok(await page.isEnabled(send));

    await page.check("#goal-index-enable");
    await box(files[0]).waitFor();
    assert.ok(await page.isHidden(quote));
    assert.ok(await page.isVisible("#goal-index-note"));
    assert.ok(await page.isDisabled("#goal-plan-preview"));
    assert.ok(await page.isDisabled("#goal-index-prev"));
    await page.click("#goal-index-next");
    await box(files[12]).check();
    assert.ok(await page.isDisabled("#goal-index-next"));
    await page.click("#goal-index-prev");
    for(const path of files.slice(0,7)) await box(path).check();
    const picked="#goal-index-picked [data-remove-path]";
    assert.equal(await page.locator(picked).count(),8);
    assert.ok(await box(files[7]).isDisabled());
    await remove(files[0]).click();
    assert.ok(await box(files[7]).isEnabled());
    assert.equal(await box(files[0]).isChecked(),false);
    await page.fill("#goal-index-q","status_09");
    await page.click("#goal-index-search");
    await page.locator("#goal-index-results input[type=checkbox]").nth(1).waitFor({state:"detached"});
    await box(files[9]).check();
    assert.deepEqual(reads.map(r=>r.number),[1,2,1,1]);
    assert.equal(reads.at(-1).q,"status_09");
    assert.ok(reads.every(r=>r.repo===input.repo && r.kind==="files"));
    const selected=[...files.slice(1,7),files[9],files[12]];
    const checkInput=(actual,paths)=>{
      assert.deepEqual({...actual,context_paths:[...actual.context_paths].sort()},{...input,context_paths:paths});
    };
    await preview();
    checkInput(previews.at(-1),selected);
    const list=await page.innerText("#goal-index-quote");
    let previous=-1;
    for(const path of selected) {
      const index=list.indexOf(path);
      assert.ok(index>previous,"missing or unsorted quoted path "+path);
      previous=index;
    }
    assert.ok(!list.includes(files[0]));
    assert.ok(await page.isDisabled(send));
    assert.equal(await page.isChecked(consent),false);
    await page.locator("#goal-index-quote").scrollIntoViewIfNeeded();
    await layout();
    await snap("plan-index");
    if(theme!=="dark") await page.click("#nav-theme");
    assert.equal(await page.getAttribute("html","data-theme"),"dark");
    for(const width of [375,320]) {
      await page.setViewportSize({width,height:812});
      await page.locator("#goal-index-quote").scrollIntoViewIfNeeded();
      await layout();
      await snap("plan-index-dark-"+width);
    }
    await page.check(consent);
    assert.ok(await page.isEnabled(send));
    await remove(files[1]).click();
    assert.ok(await page.isHidden(quote));
    assert.equal(await page.isChecked(consent),false);
    const remaining=selected.slice(1);
    await submit("#goal-plan-lookup","/lookup",404);
    assert.equal(lookups.length,1);
    checkInput(lookups[0],remaining);
    assert.equal(paid.length,0);
    for(const status of [409,200]) {
      await preview();
      checkInput(previews.at(-1),remaining);
      assert.equal(await page.isChecked(consent),false);
      assert.ok(await page.isDisabled(send));
      await page.check(consent);
      if(status===200) {
        // This fixture has no window identifier, even on the new quote.
        assert.ok(await page.isDisabled(send));
        assert.equal(await page.isChecked("#goal-plan-again"),false);
        await page.check("#goal-plan-again");
      }
      await submit(send,"",status);
      const {idempotency_key,revision:sent,context_confirmed,confirm,...actual}=paid.at(-1);
      assert.match(idempotency_key,/^[0-9a-f-]{36}$/);
      assert.equal(sent,revision());
      assert.equal(context_confirmed,true);
      assert.equal(confirm,true);
      checkInput(actual,remaining);
      if(status===409) {
        assert.ok(await page.isHidden(quote));
        assert.ok(await page.isVisible("#goal-plan-status"));
      }
    }
    await page.locator("#goal-plan-results").waitFor();
    assert.equal(await page.locator("#goal-plan-list li").count(),1);
    assert.equal(await page.locator("[data-goal-title]").first().inputValue(),"人工验收项");
    assert.equal(paid.length,2);
    assert.equal(previews.length,4);
    await page.setViewportSize(viewport);
    page.once("dialog",d=>d.accept());
    await page.click("#goal-close");
    await page.locator("#task-workspace").waitFor();
    assert.deepEqual(unexpected,[]);
  } finally {
    try {
      await page.setViewportSize(viewport);
      if(await page.getAttribute("html","data-theme")!==theme) await page.click("#nav-theme");
    } finally {
      await page.unroute("**/*",routeHandler);
    }
  }
  console.log("Opt-in planning paths, scoped lookup, quote expiry, explicit consent and mobile layouts verified");
};
