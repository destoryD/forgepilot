"use strict";
const assert=require("node:assert/strict");

// Called after the real, paused publication volume has been restored.
// Never follow the GitHub links or permit a write during this exercise.
module.exports=async function issues({page,url,headers,snap=async()=>{}}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  assert.ok(await page.evaluate(()=>state.mode==="live" && state.paused));
  const response=await fetch(url+"/api/v1/issues",{headers,redirect:"error"});
  assert.equal(response.status,200);
  const local=await response.json();
  const task=local.issues.find(t=>t.issue_number===101);
  assert.ok(task && task.status==="queued" && task.issue_guard==="preflight");
  const {repo,id}=task, original=page.viewportSize();
  const root="section#issues-dialog", rows="#issues-results", nav='#nav-panel [data-nav="issues"]';
  const target=`[data-issue-task="${id}"]`, group=k=>`[data-issue-group="${k}"]`;
  const ready=()=>page.waitForSelector(root+'[data-phase="ready"]');
  const click=async sel=>{await page.click(sel);await ready();};
  const noOverflow=async()=>{
    for (const sel of ["body",root,"#issues-groups","#issues-search",rows]) {
      assert.ok(await page.locator(sel).evaluate(el=>el.scrollWidth<=el.clientWidth+1),"overflow "+sel);
    }
  };
  const issueURL=n=>"https://github.com/"+repo+"/issues/"+n;
  const prURL=n=>"https://github.com/"+repo+"/pull/"+n;
  const statuses=[
    ["queued","active","确认结账重试提示"],["awaiting_approval","approval","复核退款说明"],
    ["cancelled","cancelled","已取消的旧任务"],["merged","linked","合并支付边界测试"],
    ["failed","failed","修复陈旧的部署脚本"],["closed","linked","处理异常输入"],
    ["reviewing","active","审查报告输出"],["pr_open","linked","修改重试顺序"]
  ];
  const sample=Array.from({length:27},(_,i)=>{
    const [status,category,title]=statuses[i] || ["running","active","本地任务 "+i];
    return {id:i===0?id:(i+200).toString(16).padStart(16,"0"),source:"issue",repo,title,status,
      group:category,issue_number:i===2?101:101+i,archived:i===26,paused:i===0,
      updated_at:new Date(Date.now()-1000*i).toISOString()};
  });
  Object.assign(sample[0],{issue_guard:"preflight",issue_url:"https://example.invalid/wrong"});
  Object.assign(sample[3],{pr_number:42,pr_url:prURL(42),pr_identity:"verified"});
  Object.assign(sample[4],{pr_number:43,pr_url:prURL(43)+"?secret=wrong",pr_identity:"legacy"});
  sample[6].title="<b>本地记录</b> "+"VeryLongTitle".repeat(18);
  sample[7].id="legacy-number";
  const calls=[],unexpected=[];
  let project=false,viewer=false,stale=false,fail=0,hold=false,release;
  const gate=new Promise(resolve=>{release=resolve;});
  const match=u=>u.origin!==url || u.pathname.startsWith("/api/");
  const intercept=async route=>{
    const req=route.request(), u=new URL(req.url());
    if (u.origin!==url || req.method()!=="GET") {
      unexpected.push(req.method()+" "+u.pathname);
      return route.abort();
    }
    if (viewer && u.pathname==="/api/access/me") {
      const res=await route.fetch({maxRedirects:0});
      return route.fulfill({response:res,json:{...await res.json(),role:"viewer",name:"只读测试"}});
    }
    if (!project || u.pathname!=="/api/issues") return route.continue();
    const params=Object.fromEntries(u.searchParams);
    calls.push(params);
    if (hold) {hold=false;await gate;return route.abort();}
    if (fail || (stale && params.cursor)) {
      const code=fail || 409;
      stale=false;
      fail=0;
      return route.fulfill({status:code,json:{error:"test response"}});
    }
    const {repo,status="all",archived="false",q="",cursor=""}=params;
    const matched=sample.filter(t=>(!repo || repo===t.repo) && (archived==="all" || archived===String(t.archived)) &&
      [t.title,t.id,t.repo,"#"+t.issue_number,t.pr_number?"#"+t.pr_number:""].some(v=>v.includes(q)));
    const counts={all:matched.length,active:0,approval:0,linked:0,failed:0,cancelled:0};
    for (const t of matched) counts[t.group]++;
    const selected=matched.filter(t=>status==="all" || status===t.group);
    const total=selected.length,limit=25,offset=cursor==="page2"?25:0;
    return route.fulfill({json:{mode:"live",total,counts,limit,issues:selected.slice(offset,offset+limit),
      next_cursor:total>offset+limit?"page2":""}});
  };

  await page.route(match,intercept);
  try {
    await page.keyboard.press("Control+k");
    await page.fill("#nav-command","Issues");
    await page.keyboard.press("Enter");
    await ready();
    assert.equal(new URL(page.url()).hash,"#/issues");
    assert.equal(await page.getAttribute(nav,"aria-current"),"page");
    assert.equal(await page.inputValue("#issues-archived"),"false");
    assert.equal(await page.getAttribute(rows+" a.is-ref","href"),issueURL(101));
    assert.match(await page.innerText(root),/本地关联任务.*不会访问 GitHub/);
    assert.doesNotMatch(await page.innerText(root),/preflight|来源预检|已核对|已验证|付费模型/);
    await page.fill("#issues-q","#101");
    await page.press("#issues-q","Enter");
    await ready();
    await page.click(target);
    await page.waitForSelector("#issue-source-heading");
    assert.equal(await page.getAttribute("#issue-source a","href"),issueURL(101));
    await page.click("#detail [data-close]");
    await page.waitForSelector("#detail-body .meta",{state:"detached"});
    assert.equal(await page.inputValue("#issues-q"),"#101");
    assert.equal(new URL(page.url()).hash,"#/issues");
    await page.click('#nav-panel [data-nav="tasks"]');
    await page.waitForSelector(root,{state:"hidden"});
    await page.waitForSelector("#rows .task-link");

    // The remaining local GET fixtures exercise long pages and stale cursors.
    project=true;
    await click(nav);
    await page.reload();
    await ready();
    assert.equal(new URL(page.url()).hash,"#/issues");
    assert.equal(await page.locator(rows+" li").count(),25);
    assert.equal(calls.at(-1).limit,"25");
    assert.equal(calls.at(-1).archived,"false");
    assert.equal(await page.innerText(group("all")+" span"),"26");
    assert.match(await page.innerText(rows),/排队已暂停/);
    assert.match(await page.innerText(rows),/PR 已合并/);
    assert.match(await page.innerText(rows),/PR 身份待核对/);
    assert.match(await page.innerText(rows),/旧编号，详情不可用/);
    assert.equal(await page.locator(rows+" b").count(),0);
    assert.match(await page.innerText(rows),/<b>本地记录<\/b>/);
    const links=await page.locator(rows+" a").evaluateAll(nodes=>nodes.map(a=>[a.href,a.target,a.rel,a.referrerPolicy]));
    const expected=sample.slice(0,25).flatMap((t,i)=>[issueURL(t.issue_number),...(i===3?[prURL(42)]:[])]);
    assert.deepEqual(links,expected.map(href=>[href,"_blank","noopener noreferrer","no-referrer"]));
    const bad=await page.evaluate(t=>[
      {repo:"demo/.."},{repo:"demo/a?redirect"},{source:"manual"},{issue_number:0},
      {issue_number:-1},{issue_number:"2"},{issue_number:3.5},{issue_number:Number.MAX_SAFE_INTEGER+1}
    ].map(patch=>window.ForgeIssues.url({...t,...patch})),sample[0]);
    assert.ok(bad.every(v=>!v));
    await noOverflow();
    await snap("issues");
    await click("#issues-next");
    assert.equal(await page.innerText("#issues-count"),"26–26 / 26 条任务");
    assert.ok(await page.isDisabled("#issues-next"));
    await click("#issues-prev");
    stale=true;
    const prior=calls.length;
    await click("#issues-next");
    assert.deepEqual(calls.slice(prior).map(c=>c.cursor),["page2",undefined]);
    assert.match(await page.innerText("#issues-status"),/返回最新第一页/);
    await click(group("approval"));
    assert.equal(await page.locator(rows+" li").count(),1);
    assert.equal(await page.innerText(group("all")+" span"),"26");
    await page.selectOption("#issues-repo",repo);
    await ready();
    assert.equal(calls.at(-1).repo,repo);
    await page.selectOption("#issues-archived","true");
    await ready();
    assert.match(await page.innerText("#issues-empty"),/未找到/);
    await click(group("active"));
    assert.match(await page.innerText(rows),/已归档/);
    await click("#issues-reset");
    const count=calls.length;
    await page.fill("#issues-q","界".repeat(161));
    await page.press("#issues-q","Enter");
    assert.equal(await page.getAttribute("#issues-q","aria-invalid"),"true");
    assert.equal(calls.length,count);
    await page.fill("#issues-q","  #101  ");
    assert.equal(await page.locator(rows+" li").count(),0);
    await page.press("#issues-q","Enter");
    await ready();
    assert.equal(calls.at(-1).q,"#101");
    assert.equal(await page.locator(rows+" li").count(),2);
    fail=403;
    await page.click("#issues-refresh");
    await page.waitForSelector(root+'[data-phase="error"]');
    assert.match(await page.innerText("#issues-status"),/无权/);
    assert.equal(await page.locator(rows+" li").count(),0);
    await click("#issues-refresh");
    assert.equal(await page.locator(rows+" li").count(),2);

    viewer=true;
    await page.reload();
    await ready();
    assert.ok(await page.evaluate(()=>accessRole==="viewer" && !window.pilotCanOperate()));
    await page.setViewportSize({width:320,height:700});
    await noOverflow();
    await page.setViewportSize({width:375,height:812});
    await page.evaluate(async()=>{
      document.documentElement.dataset.theme="dark";
      await new Promise(requestAnimationFrame);
      await Promise.allSettled(document.getAnimations().filter(a=>a instanceof CSSTransition).map(a=>a.finished));
    });
    await noOverflow();
    await snap("mobile-issues");
    hold=true;
    const pending=page.waitForRequest(r=>new URL(r.url()).pathname==="/api/issues");
    await page.click("#issues-refresh");
    await pending;
    await page.waitForSelector(root+'[data-phase="loading"]');
    await page.evaluate(()=>window.dispatchEvent(new Event("forgepilot:logout")));
    release();
    await page.waitForSelector(root,{state:"detached"});
    assert.deepEqual(unexpected,[]);
    console.log("Issue page, restored local task, safe links, read-only filters, pagination and logout verified");
  } finally {
    release();
    await page.unroute(match,intercept);
    await page.setViewportSize(original);
    await page.goto("about:blank");
    await page.goto(url);
    await page.waitForSelector("#rows .task-link");
  }
};
