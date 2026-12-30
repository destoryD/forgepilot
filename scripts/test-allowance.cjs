// Native liveCatalog, immediately after test-plan-index-volume.cjs. Its
// disposable controller has two settled plans and no usable runner.
"use strict";
const assert=require("node:assert/strict");

module.exports=async ({page,url,headers,snap})=>{
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  const endpoint=url+"/api/allowance",api=url+"/api/**";
  const desktop=page.viewportSize(),theme=await page.getAttribute("html","data-theme");
  const panel="#pref-panel-models #allowance-panel";
  const planner="#allowance-roles [data-slot='planner']";
  const github="#allowance-github",when=github+" time";
  const totals=["spent","reserved","available"];
  const getLedger=async()=>{
    const response=await fetch(url+"/api/v1/allowance",{headers,redirect:"error"});
    assert.equal(response.status,200);
    return response.json();
  };
  const saved=await getLedger();
  assert.deepEqual(await page.evaluate(()=>{
    const {insufficient,label}=window.ForgeAllowance;
    return [insufficient(.54,.06+.06,.06,.72),insufficient(.54,.06+.06,.06,.719999),
      insufficient(.72,0,1e-20,.72),label("specialist:6"),label("specialist:7"),label("constructor")];
  }),[false,true,true,"自定义 6","",""]);
  assert.equal(saved.mode,"live");
  assert.equal(saved.queue_status,"runner");
  assert.ok(!Object.hasOwn(saved,"github_retry_at"));
  assert.equal(saved.blocked,0);
  assert.equal(saved.reserved_usd,0);
  assert.ok(saved.spent_usd>0);
  assert.ok(Math.abs(saved.roles.find(r=>r.slot==="planner").spent_usd-saved.spent_usd)<1e-10);
  const writes=[];
  let reply,reads=0;
  const guard=route=>{
    const request=route.request();
    if (!["GET","HEAD"].includes(request.method())) {
      writes.push(request.method()+" "+new URL(request.url()).pathname);
      return route.fulfill({status:409,json:{error:"Unexpected write during allowance checks"}});
    }
    if (request.url()!==endpoint) return route.fallback();
    reads++;
    if (!reply) return route.fallback();
    const once=reply;
    reply=null;
    return route.fulfill(typeof once==="function" ? once() : once);
  };
  const read=async(selector,mock)=>{
    reply=mock;
    const [response]=await Promise.all([
      page.waitForResponse(r=>r.url()===endpoint && r.request().method()==="GET"),
      page.click(selector)
    ]);
    assert.equal(response.status(),mock?.status??200);
    assert.ok(!reply);
    if (!mock) assert.deepEqual(await response.json(),saved);
    await page.waitForSelector("#allowance-refresh:enabled");
  };
  const figures=async ledger=>{
    await page.waitForSelector(planner);
    for (const key of totals) {
      const raw=await page.innerText("#allowance-"+key);
      const amount=raw.replaceAll(",","").match(/\d+(?:\.\d+)?/);
      if (ledger[key+"_usd"]>0) assert.match(raw,/\$/);
      assert.ok(amount && Math.abs(Number(amount[0])-ledger[key+"_usd"])<1e-7,key+" "+raw);
    }
    const row=await page.innerText(planner);
    assert.match(row,/规划/);
    assert.match(row,/\$/);
    const paid=ledger.roles.find(r=>r.slot==="planner").spent_usd;
    assert.ok(row.replaceAll(",","").match(/\d+(?:\.\d+)?/g)?.some(n=>Math.abs(Number(n)-paid)<1e-7),row);
    return row;
  };
  const layout=async()=>{
    const extra=await page.isVisible(github)?[github]:[];
    for (const selector of ["html","#pref-panel-models",panel,planner,"#allowance-refresh",...extra]) {
      const ok=await page.locator(selector).evaluate(el=>{
        const rect=el.getBoundingClientRect();
        return el.clientWidth>0 && el.scrollWidth<=el.clientWidth+1 && rect.left>=-1 && rect.right<=innerWidth+1;
      });
      assert.ok(ok,selector+" overflow at "+page.viewportSize().width);
    }
  };
  const focus=()=>page.locator(panel).evaluate(el=>el.scrollIntoView({block:"start"}));
  const deadline=new Date(Date.now()+3600000).toISOString().slice(0,19)+".123456789Z";
  const cooldown=(queue_status,github_retry_at)=>({json:{...saved,queue_status,github_retry_at}});
  const verifyTime=async()=>{
    assert.match(await page.innerText("#allowance-time"),/UTC 账本 · \d\d:\d\d:\d\d UTC 读取/);
    assert.equal(await page.getAttribute(when,"datetime"),deadline);
    assert.equal(await page.innerText(when),deadline.slice(0,19).replace("T"," ")+" UTC");
    assert.match(await page.innerText(github),/GitHub.*等待至/);
    await layout();
  };
  await page.route(api,guard);
  try {
    await read('#nav-panel [data-nav="models"]');
    await page.waitForURL("**/#/models");
    await page.waitForSelector(panel);
    await figures(saved);
    assert.match(await page.innerText("#allowance-status"),/执行器/);
    assert.ok(await page.isHidden(github));
    await layout();
    await focus();
    await snap("allowance");

    await read("#allowance-refresh",cooldown("paused",deadline));
    assert.match(await page.innerText("#allowance-status"),/暂停/);
    await verifyTime();
    await figures(saved);
    await focus();
    await snap("allowance-github");
    for (const invalid of [undefined,null,"",123,"private-url","2099-02-31T23:59:59Z","2099-01-01T24:00:00Z"]) {
      await read("#allowance-refresh",cooldown("github",invalid));
      assert.match(await page.innerText("#allowance-status"),/GitHub/);
      assert.ok(await page.isHidden(github));
      assert.equal(await page.textContent(github),"");
      await figures(saved);
    }
    await read("#allowance-refresh",cooldown("paused","2020-01-01T00:00:00Z"));
    assert.match(await page.innerText("#allowance-status"),/暂停/);
    assert.match(await page.innerText(github),/刷新额度.*核实/);
    assert.equal(await page.locator(when).count(),0);
    // Start this short deadline at interception, not before scrolling to
    // the refresh control. Expiry must not initiate another network read.
    await read("#allowance-refresh",()=>cooldown("github",new Date(Date.now()+2000).toISOString()));
    const atRead=reads;
    await page.waitForSelector(when);
    await page.waitForFunction(()=>document.querySelector("#allowance-github").textContent.includes("重新核实"));
    assert.match(await page.innerText("#allowance-status"),/待核实/);
    assert.equal(await page.locator(when).count(),0);
    assert.equal(reads,atRead);

    // An unsaved daily budget must never change the live balance.
    const draft=String(saved.daily_usd+1);
    await page.fill("#pref-daily_usd",draft);
    await page.waitForSelector("#pref-discard:enabled");
    await figures(saved);
    const limited=structuredClone(saved);
    Object.assign(limited,{queue_status:"checked",blocked:2,workers:3,running:1,active_calls:1,
      daily_usd:10,spent_usd:1.75,reserved_usd:.25,available_usd:8});
    Object.assign(limited.roles.find(r=>r.slot==="planner"),{daily_usd:2,spent_usd:1.75,
      reserved_usd:.25,available_usd:0,blocked:2,max_concurrency:3,effective_concurrency:1,active_calls:1});
    await read("#allowance-refresh",{status:200,json:limited});
    assert.ok(await page.isHidden(github));
    await page.waitForSelector("#allowance-warning");
    const row=await figures(limited);
    assert.match(row,/1\s*\/\s*1/);
    assert.match(await page.innerText("#allowance-warning"),/2/);
    assert.equal(await page.inputValue("#pref-daily_usd"),draft);
    if (theme!=="dark") await page.click("#nav-theme");
    assert.equal(await page.getAttribute("html","data-theme"),"dark");
    for (const width of [375,320]) {
      await page.setViewportSize({width,height:812});
      await focus();
      await layout();
      if (width===375) await snap("mobile-dark-allowance");
    }

    await read("#allowance-refresh",cooldown("github",deadline));
    assert.match(await page.innerText("#allowance-status"),/调度器正在等待 GitHub/);
    for (const width of [375,320]) {
      await page.setViewportSize({width,height:812});
      await focus();
      await verifyTime();
      if (width===375) await snap("mobile-dark-allowance-github");
    }

    await read("#allowance-refresh",{status:503,json:{error:"预算读取失败"}});
    assert.ok(await page.isHidden(github));
    assert.equal(await page.textContent(github),"");
    await page.waitForFunction(()=>/失败|不可用|无法|重试/.test(document.querySelector("#allowance-status")?.textContent));
    assert.equal(await page.isVisible(planner),false);
    for (const key of [...totals,"warning"]) {
      const selector="#allowance-"+key;
      if (await page.isVisible(selector)) assert.doesNotMatch(await page.innerText(selector),/\d/);
    }
    await read("#allowance-refresh");
    await figures(saved);
    assert.match(await page.innerText("#allowance-status"),/执行器/);
    await layout();
    assert.equal(await page.inputValue("#pref-daily_usd"),draft);
    assert.deepEqual(await getLedger(),saved);
    await page.setViewportSize(desktop);
    await page.click("#pref-close");
    await page.click("#pref-prompt[open] #pref-accept");
    await page.waitForSelector("#settings",{state:"hidden"});
    assert.deepEqual(writes,[]);
  } finally {
    await page.unroute(api,guard);
    await page.setViewportSize(desktop);
    if (await page.getAttribute("html","data-theme")!==theme) await page.click("#nav-theme");
  }
  console.log("Saved UTC allowances, concurrent limits, read-only refresh and error recovery verified");
};
