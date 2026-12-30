"use strict";
const assert=require("node:assert/strict");

// Called with a paused, disposable controller and no actual GitHub access.
// Read its real empty board first, then project local GET responses only.
module.exports=async function pulls({page,url,headers,snap=async()=>{}}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  const actual=await fetch(url+"/api/v1/pulls",{headers,redirect:"error"});
  assert.equal(actual.status,200);
  const empty=await actual.json();
  assert.equal(empty.mode,"live");
  assert.deepEqual(empty.pulls,[]);
  assert.deepEqual(empty.counts,{all:0,tracking:0,attention:0,merged:0,closed:0});
  const original=page.viewportSize();
  const dialog="#pulls-dialog",nav='#nav-panel [data-nav="prs"]',rows="#pulls-results",status="#pulls-status";
  const ready=()=>page.waitForSelector(dialog+'[data-phase="ready"]');
  const group=key=>`[data-pull-group="${key}"]`;
  const click=async selector=>{await page.click(selector);await ready();};
  const layout=async()=>{
    for (const selector of [dialog,"#pulls-search","#pulls-groups","#pulls-scroll",rows]) {
      assert.ok(await page.locator(selector).evaluate(el=>el.scrollWidth<=el.clientWidth+1),"overflow "+selector);
    }
  };
  await page.keyboard.press("Control+k");
  await page.fill("#nav-command","pull requests");
  await page.keyboard.press("Enter");
  await ready();
  assert.equal(new URL(page.url()).hash,"#/prs");
  assert.match(await page.innerText("#pulls-empty"),/暂无关联/);
  assert.ok(await page.isDisabled("#pulls-next"));
  await page.evaluate(()=>document.getElementById("pulls-dialog").append(document.getElementById("toast")));
  await page.keyboard.press("Escape");
  await page.waitForSelector(dialog,{state:"detached"});
  assert.equal(await page.locator("body > #toast").count(),1);
  const task=await page.evaluate(()=>{
    const t=state.tasks.find(t=>state.repositories.includes(t.repo));
    return {id:t.id,repo:t.repo,title:t.title};
  });
  const {repo}=task;
  const makeURL=n=>"https://github.com/"+repo+"/pull/"+n;
  const samples=[
    ["限制结账请求的重复提交","tracking","pr_open"],
    ["修复 CI 环境缺失的时区配置","attention","awaiting_approval"],
    ["补充折扣码过期边界测试","merged","merged"],
    ["同步部署文档中的端口配置","closed","closed"],
    [task.title,"attention","cancelled"],
    ["按仓库聚合模型调用费用","tracking","pr_open"]
  ];
  const pulls=Array.from({length:26},(_,i)=>{
    const [title,group,status]=samples[i]||["维护任务 "+(i+1),"tracking","pr_open"];
    const pr_number=350-i;
    return {id:i===4?task.id:(i+1).toString(16).padStart(16,"0"),repo,title,group,status,pr_number,
      updated_at:new Date(Date.now()-i*3720000).toISOString(),source:i===1?"issue":"manual",issue_number:i===1?99:0,
      archived:i===3,pr_identity:i===4?"legacy":"verified",pr_url:makeURL(pr_number)};
  });
  for (const [i,link] of [makeURL(901),"https://github.com/other/other/pull/343",makeURL(342)+"?next=x",
    "https://github.com@example.invalid/"+repo+"/pull/341","javascript:void(0)",makeURL(339)+"#fragment"].entries()) {
    pulls[i+6].pr_url=link;
  }
  pulls[12].title="<b>保持原样</b> "+"LongTitle".repeat(25);
  pulls[13].id="legacy-task";
  pulls[13].title="";
  pulls[14].id="ABCDEF0123456789";
  const targets=await page.evaluate(list=>list.map(p=>window.ForgePulls.url(p)),[
    pulls[0],...pulls.slice(6,12),{repo:"demo/..",pr_number:1,pr_url:"https://github.com/demo/../pull/1"},
    {...pulls[0],pr_number:"350"},{...pulls[0],pr_url:makeURL(350)+"/"},null
  ]);
  assert.deepEqual(targets,[makeURL(350),...Array(10).fill("")]);
  let fail=0,expired=false,hold=false,release;
  const gate=new Promise(resolve=>{release=resolve;});
  const calls=[],unexpected=[];
  const match=u=>u.origin===url && u.pathname==="/api/pulls";
  const intercept=async route=>{
    const req=route.request();
    if (req.method()!=="GET") {
      unexpected.push(req.method());
      return route.abort();
    }
    const params=Object.fromEntries(new URL(req.url()).searchParams);
    calls.push(params);
    if (hold) {
      hold=false;
      await gate;
    }
    if (fail || expired && params.cursor) {
      const code=fail || 409;
      expired=false;
      fail=0;
      return route.fulfill({status:code,json:{error:"test response"}});
    }
    const {status="all",archived="all",q="",cursor=""}=params;
    const filtered=pulls.filter(p=>(!params.repo || params.repo===p.repo) &&
      (archived==="all" || archived===String(p.archived)) && p.title.includes(q));
    const counts={all:filtered.length,tracking:0,attention:0,merged:0,closed:0};
    for (const p of filtered) counts[p.group]++;
    const selected=filtered.filter(p=>status==="all" || p.group===status);
    const total=selected.length,limit=25,offset=cursor==="page2"?limit:0;
    return route.fulfill({json:{mode:"live",limit,total,counts,pulls:selected.slice(offset,offset+limit),
      next_cursor:total>offset+limit?"page2":""}});
  };
  await page.route(match,intercept);
  try {
    hold=true;
    await page.click(nav);
    await page.waitForSelector(dialog+'[data-phase="loading"]');
    assert.ok(await page.isDisabled("#pulls-next"));
    release();
    await ready();
    assert.equal(calls.at(-1).limit,"25");
    assert.equal(await page.locator(rows+" li").count(),25);
    assert.equal(await page.innerText(group("all")+" span"),"26");
    assert.equal(await page.innerText(group("attention")+" span"),"2");
    assert.match(await page.innerText(rows),/身份待核对/);
    assert.match(await page.innerText(rows),/Issue #99/);
    assert.match(await page.innerText(rows),/未命名任务/);
    for (const index of [13,14]) {
      const item=page.locator(rows+" li").nth(index);
      assert.equal(await item.locator("button").count(),0);
      assert.match(await item.innerText(),/旧编号，详情不可用/);
    }
    assert.equal(await page.locator(rows+" b").count(),0);
    assert.match(await page.innerText(rows),/<b>保持原样<\/b>/);
    const links=await page.locator(rows+" a").evaluateAll(nodes=>nodes.map(a=>[a.href,a.target,a.rel]));
    assert.deepEqual(links,pulls.slice(0,25).filter((_,i)=>i<6 || i>=12).map(p=>[makeURL(p.pr_number),"_blank","noopener noreferrer"]));
    await layout();
    await snap("pulls");
    await click("#pulls-next");
    assert.equal(calls.at(-1).cursor,"page2");
    assert.equal(await page.innerText("#pulls-count"),"26–26 / 26 条");
    assert.ok(await page.isDisabled("#pulls-next"));
    await click("#pulls-prev");
    expired=true;
    const start=calls.length;
    await click("#pulls-next");
    assert.deepEqual(calls.slice(start).map(c=>c.cursor),["page2",undefined]);
    assert.match(await page.innerText(status),/返回最新第一页/);
    assert.ok(await page.isDisabled("#pulls-prev"));
    await click(group("attention"));
    assert.equal(await page.locator(rows+" li").count(),2);
    assert.equal(await page.innerText(group("all")+" span"),"26");
    await page.selectOption("#pulls-repo",repo);
    await ready();
    await page.selectOption("#pulls-archived","true");
    await ready();
    assert.equal(calls.at(-1).repo,repo);
    assert.equal(calls.at(-1).archived,"true");
    assert.equal(await page.innerText(group("closed")+" span"),"1");
    assert.match(await page.innerText("#pulls-empty"),/没有匹配/);
    await click(group("closed"));
    assert.match(await page.innerText(rows),/已归档/);
    await click("#pulls-reset");
    const prior=calls.length;
    await page.fill("#pulls-q","界".repeat(161));
    await page.press("#pulls-q","Enter");
    assert.equal(await page.getAttribute("#pulls-q","aria-invalid"),"true");
    assert.equal(calls.length,prior);
    await page.fill("#pulls-q","  保持原样  ");
    assert.equal(await page.locator(rows+" li").count(),0);
    await page.press("#pulls-q","Enter");
    await ready();
    assert.equal(calls.at(-1).q,"保持原样");
    assert.equal(await page.locator(rows+" li").count(),1);
    await page.setViewportSize({width:320,height:700});
    await layout();
    await page.setViewportSize({width:375,height:812});
    await page.evaluate(async()=>{
      document.documentElement.dataset.theme="dark";
      await new Promise(requestAnimationFrame);
      await Promise.all(document.getAnimations().filter(a=>a instanceof CSSTransition).map(a=>a.finished.catch(()=>{})));
    });
    await click("#pulls-reset");
    await layout();
    await snap("mobile-pulls");
    fail=403;
    await page.click("#pulls-refresh");
    await page.waitForSelector(dialog+'[data-phase="error"]');
    assert.match(await page.innerText(status),/无权/);
    assert.equal(await page.locator(rows+" li").count(),0);
    await click("#pulls-refresh");
    await page.click(`[data-pull-task="${task.id}"]`);
    await page.waitForSelector("#detail-body .meta");
    assert.ok(await page.locator("section"+dialog+"[open]").count()===1);
    assert.equal(new URL(page.url()).hash,"#/prs");
    await page.click("#detail [data-close]");
    await ready();
    assert.ok(await page.isVisible(`[data-pull-task="${task.id}"]`));
    await page.click("#pulls-close");
    await page.waitForSelector(dialog,{state:"detached"});
    assert.deepEqual(unexpected,[]);
    console.log("Pull center, local scope, safe links, filters, stale cursor recovery, mobile layout and detail navigation verified");
  } finally {
    release();
    await page.unroute(match,intercept);
    await page.setViewportSize(original);
    await page.reload();
    await page.waitForSelector("#rows .task-link");
  }
};
