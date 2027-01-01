"use strict";
const assert=require("node:assert/strict");

// Start and end at the demo task list. Neither goal submission reaches
// the controller, even if the browser sends an unexpected payload.
module.exports=async ({page,url,snap=async()=>{}})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  assert.ok(await page.evaluate(()=>state?.mode==="demo" && window.pilotIsAdmin()));
  assert.ok(await page.isVisible("#task-workspace"));
  const viewport=page.viewportSize(),board=url+"/api/goals";
  const repo="demo/sample",other="demo/checkout";
  const longBase="release/checkout-payment-reconciliation-and-refund-compatibility-tests";
  const conflict="仓库的基准分支已变更，请重新核对后再创建目标";
  const writes=[],unexpected=[];
  let base="main";
  const guard=async route=>{
    const req=route.request(),target=new URL(req.url());
    if (target.origin===url && req.method()==="GET") {
      if (!/^\/api\/(?:v1\/)?goals$/.test(target.pathname)) return route.fallback();
      return route.fulfill({json:{mode:"demo",paused:true,storage_fault:false,remaining:12,max_tasks:24,
        repositories:[repo,other],repository_bases:{[repo]:base,[other]:longBase},goals:[]}});
    }
    if (req.method()==="POST" && req.url()===board) {
      const body=req.postDataJSON();
      writes.push(body);
      if (body.repo!==repo || body.expected_base!==base) {
        return route.fulfill({status:409,json:{error:conflict}});
      }
      return route.fulfill({json:{created:true,id:"0123456789abcdef"}});
    }
    unexpected.push(req.method()+" "+target.pathname);
    return route.abort("blockedbyclient");
  };
  const readBoard=async action=>{
    const [response]=await Promise.all([
      page.waitForResponse(r=>{
        const target=new URL(r.url());
        return target.origin+target.pathname===board && target.searchParams.get("view")==="summary" &&
          r.request().method()==="GET";
      }),action()
    ]);
    assert.equal(response.status(),200);
    assert.deepEqual((await response.json()).repository_bases,{[repo]:base,[other]:longBase});
    await page.locator("#goal-new:enabled").waitFor();
  };
  const checkBase=async (repository,branch)=>{
    assert.equal(await page.inputValue("#goal-repo"),repository);
    assert.ok(await page.isVisible("#goal-base"));
    const text=await page.innerText("#goal-base");
    assert.ok(text.includes(branch),"expected "+branch+" in "+text);
    for (const old of ["main","stable",longBase]) if (old!==branch) assert.ok(!text.includes(old),text);
  };
  const layout=async()=>{
    for (const id of ["html","#goals-dialog","#goal-form","#goal-form .body","#goal-base"]) {
      const size=await page.locator(id).evaluate(el=>{
        const {width,left,right}=el.getBoundingClientRect();
        return [width,left,right,innerWidth,el.clientWidth,el.scrollWidth];
      });
      const [width,left,right,screen,box,content]=size;
      assert.ok(width>0 && left>=-1 && right<=screen+1 && content<=box+1,id+" overflow "+size);
    }
  };
  const values=()=>page.locator("#goal-title,#goal-description,#goal-repo,#goal-steps :is(input,textarea)")
    .evaluateAll(fields=>fields.map(f=>f.type==="checkbox"?f.checked:f.value));
  const submit=async status=>{
    const [response]=await Promise.all([
      page.waitForResponse(r=>r.url()===board && r.request().method()==="POST"),page.click("#goal-submit")
    ]);
    assert.equal(response.status(),status);
    return response.json();
  };
  await page.route("**/*",guard);
  try {
    await page.setViewportSize({width:1360,height:880});
    await readBoard(()=>page.click("#goals-open"));
    await page.click("#goal-new");
    await checkBase(repo,"main");
    await page.selectOption("#goal-repo",other);
    await checkBase(other,longBase);
    await page.setViewportSize({width:320,height:720});
    await layout();
    await snap("mobile-goal-base");
    await page.selectOption("#goal-repo",repo);
    await checkBase(repo,"main");
    await page.setViewportSize({width:1360,height:880});

    const title="核对退款流程",description="保留现有支付入口，补齐退款验收。";
    await page.fill("#goal-title",title);
    await page.fill("#goal-description",description);
    await page.fill("[data-goal-title]","确认异常分支");
    await page.fill("[data-goal-milestone]","范围确认");
    await page.fill("[data-goal-description]","核对重复申请。");
    await page.check("[data-goal-priority]");
    await page.click("#goal-add");
    await page.locator("[data-goal-title]").last().fill("复测退款");
    await page.check("[data-goal-dependency]");
    const original=await values();

    // Only the simulated server moves. The open editor must not follow it.
    base="stable";
    assert.deepEqual(await submit(409),{error:conflict});
    await page.locator("#goal-error").waitFor();
    assert.match(await page.innerText("#goal-error"),/分支/);
    const message=await page.locator("#goal-error").boundingBox();
    const footer=await page.locator("#goal-form footer").boundingBox();
    assert.ok(message.y>=0 && message.y+message.height<=footer.y+1,"Branch conflict obscured by editor");
    assert.ok(await page.isVisible("#goal-form"));
    assert.ok(await page.isEnabled("#goal-back"));
    await checkBase(repo,"main");
    assert.deepEqual(await values(),original);
    assert.deepEqual(writes,[{repo,title,description,expected_base:"main",steps:[
      {title:"确认异常分支",milestone:"范围确认",description:"核对重复申请。",priority:true,depends_on:[]},
      {title:"复测退款",milestone:"",description:"",priority:false,depends_on:[1]}
    ]}]);
    await page.locator("#goal-base").scrollIntoViewIfNeeded();
    await snap("goal-base");
    await page.setViewportSize({width:320,height:720});
    await layout();
    await checkBase(repo,"main");

    const check=async accept=>{
      const dialog=page.waitForEvent("dialog");
      const click=page.click("#goal-base-refresh");
      const prompt=await dialog;
      const msg=prompt.message();
      if(accept) await prompt.accept(); else await prompt.dismiss();
      await click;
      await page.locator("#goal-base-refresh:enabled").waitFor();
      assert.match(msg,/main.*stable/);
      await checkBase(repo,accept?"stable":"main");
      assert.deepEqual(await values(),original);
      assert.equal(writes.length,1);
    };
    await check(false);
    await check(true);
    assert.ok(await page.isHidden("#goal-error"));
    page.once("dialog",d=>d.accept());
    await readBoard(()=>page.click("#goal-back"));
    assert.equal(writes.length,1,"the conflict must not trigger a second submission");
    await page.click("#goal-new");
    await checkBase(repo,"stable");
    assert.equal(await page.inputValue("#goal-title"),"");
    assert.ok(await page.isHidden("#goal-error"));
    await page.fill("#goal-title","新分支验收");
    await page.fill("[data-goal-title]","运行验收用例");
    assert.equal((await submit(200)).created,true);
    await page.locator("#goal-new:enabled").waitFor();
    assert.equal(writes.length,2);
    assert.deepEqual(writes[1],{repo,expected_base:"stable",title:"新分支验收",description:"",
      steps:[{title:"运行验收用例",milestone:"",description:"",priority:false,depends_on:[]}]});
    await page.click("#goal-close");
    await page.locator("#task-workspace").waitFor();
    assert.deepEqual(unexpected,[]);
  } finally {
    await page.unroute("**/*",guard);
    await page.setViewportSize(viewport);
  }
  console.log("Goal base selection, conflict recovery, fresh submission and narrow layout verified");
};
