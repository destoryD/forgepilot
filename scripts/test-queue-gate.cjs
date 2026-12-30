"use strict";
const assert=require("node:assert/strict");

// Run after test-pr-identity.cjs in liveCatalog's disposable paused session.
// Change only GET representations. The real queue, executor and GitHub stay idle.
module.exports=async function queueGateUI({page,url,id,snap=async()=>{}}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  assert.match(id,/^[a-f0-9]{16}$/);
  assert.ok(await page.evaluate(()=>state.mode==="live" && state.paused && window.pilotIsAdmin()));
  const original=page.viewportSize(),theme=await page.getAttribute("html","data-theme");
  const {task,summary,tag}=await page.evaluate(async id=>({
    task:await window.pilotAPI("tasks/"+id),summary:state,tag:stateTag
  }),id);
  const deadline=new Date(Date.now()+300000).toISOString().slice(0,19);
  const display=deadline.replace("T"," ")+" UTC";
  const github={queue_gate:"github",github_retry_at:deadline+".987654321Z"};
  const target="/api/tasks/"+id,unexpected=[],validators=[];
  let detail,operator=false,demo=false,unchanged=false;
  const set=(fields={})=>{
    detail={...task,status:"queued",error:"",paused:false,role_budget_slot:undefined,
      queue_gate:undefined,github_retry_at:undefined,...fields};
  };
  const match=u=>u.origin===url && u.pathname.startsWith("/api/");
  const inject=async route=>{
    const req=route.request(),path=new URL(req.url()).pathname;
    if (req.method()!=="GET") {
      unexpected.push(path);
      return route.abort();
    }
    if (path===target) {
      validators.push(req.headers()["if-none-match"]);
      const headers={"X-State-Tag":tag,ETag:'"gate-'+validators.length+'"'};
      if (unchanged) {
        unchanged=false;
        return route.fulfill({status:304,headers:{...headers,ETag:validators.at(-1)}});
      }
      return route.fulfill({headers,json:detail});
    }
    if (req.url()===url+"/api/state?view=summary") {
      const json={...summary,mode:demo?"demo":"live",
        tasks:summary.tasks.map(t=>t.id===id ? {...t,status:"queued",paused:false} : t),
        actions:{...summary.actions,[id]:["cancel"]}};
      return route.fulfill({headers:{"X-State-Tag":tag,ETag:'"queue-summary"'},json});
    }
    if (path==="/api/access/me" && operator) {
      const response=await route.fetch({maxRedirects:0});
      return route.fulfill({response,json:{...await response.json(),role:"operator"}});
    }
    return route.continue();
  };
  const reason="#queue-gate .text",reload="#queue-gate-refresh";
  const loaded=()=>page.waitForSelector("#detail[open]:not([aria-busy]) .meta");
  const open=async()=>{
    await page.evaluate(id=>window.openPilotTask(id),id);
    await loaded();
  };
  const close=async()=>{
    await page.click("#detail [data-close]");
    await page.waitForSelector("#detail-body .meta",{state:"detached"});
  };
  const login=async()=>{
    await page.reload();
    await page.waitForSelector("#rows .task-link");
  };
  const refresh=async(fields,expected)=>{
    set(fields);
    const n=validators.length;
    await page.click(reload);
    await loaded();
    assert.equal(validators.length,n+1);
    assert.ok(validators[n],"explicit refresh must revalidate the cached task");
    if (expected) assert.match(await page.innerText(reason),expected);
    else assert.equal(await page.locator("#queue-gate").count(),0);
  };
  await page.route(match,inject);
  try {
    set({...github,role_budget_slot:"reviewer"});
    await page.setViewportSize({width:1360,height:880});
    await login();
    await open();
    assert.ok((await page.innerText(reason)).includes(display));
    assert.match(await page.innerText(reason),/GitHub 限流/);
    assert.doesNotMatch(await page.innerText(reason),/调度已暂停|执行环境|今日额度/);
    assert.equal((await page.innerText("#detail-body")).split("「审查」的今日额度不足").length,2);
    await snap("queue-gate");
    await page.setViewportSize({width:320,height:720});
    await page.evaluate(()=>document.documentElement.dataset.theme="dark");
    await page.locator("#queue-gate").scrollIntoViewIfNeeded();
    for (const selector of ["#queue-gate","#detail-body","#detail"]) {
      assert.ok(await page.locator(selector).evaluate(el=>el.scrollWidth<=el.clientWidth+1),selector);
    }
    await snap("mobile-queue-gate");
    await page.setViewportSize(original);
    await page.evaluate(t=>{document.documentElement.dataset.theme=t||"light";},theme);
    unchanged=true;
    await refresh({...github,role_budget_slot:"reviewer"},/GitHub 限流/);
    assert.equal(validators.at(-1),'"gate-1"');
    set({queue_gate:"ready"});
    await page.evaluate(()=>window.refreshPilot());
    assert.match(await page.innerText(reason),/满足派发条件.*仍需等待调度/);
    // The local live fixture has no available runner. Recovery may be
    // reported solely by /readyz, without a new state tag.
    await refresh({queue_gate:"runner"},/等待执行环境恢复/);
    await page.waitForFunction(()=>readiness==="unavailable" && probing===undefined);
    const probeURL=url+"/readyz", beforeHealth=validators.length;
    const healthy=route=>route.fulfill({json:{status:"ok"}});
    set({queue_gate:"paused"});
    await page.route(probeURL,healthy);
    try {
      await page.evaluate(()=>probe(true));
      await page.locator(reason).filter({hasText:"调度已暂停"}).waitFor();
      await page.evaluate(()=>probe(true));
      assert.equal(validators.length,beforeHealth+1,"stable readiness must not trigger repeated detail reads");
    } finally {
      await page.unroute(probeURL,healthy);
    }
    set({queue_gate:"runner"});
    await page.evaluate(()=>probe(true));
    await page.locator(reason).filter({hasText:"等待执行环境恢复"}).waitFor();
    assert.equal(validators.length,beforeHealth+2);
    await refresh({queue_gate:"backoff",next_run:github.github_retry_at},/下次尝试不早于/);
    assert.ok((await page.innerText(reason)).includes(display));
    await refresh({queue_gate:"github",github_retry_at:"2020-01-01T00:00:00Z"},/时间已到.*刷新/);
    for (const raw of [undefined,"unexpected-private","2099-02-29T09:00:00Z","2099-01-01T09:00:00+08:00"]) {
      await refresh({queue_gate:"github",github_retry_at:raw},/GitHub 限流.*稍后刷新/);
      assert.doesNotMatch(await page.innerText(reason),/unexpected-private|2099|UTC/);
    }
    for (const [queue_gate,expected] of Object.entries({
      storage:/磁盘/,runner:/等待执行环境恢复/,restore:/核对还原记录/,paused:/调度已暂停/,
      workers:/执行器已占满/,task_paused:/恢复排队/,identity:/旧 PR 的数字身份/,repo_disabled:/仓库已停用/,
      finishing:/收尾/,dependencies:/前置任务/,files:/文件正被/,goal:/仓库路径范围/,pr_limit:/PR 名额已用完/,
      review:/重审授权/,route:/路由上限/,repo_workers:/仓库执行器/,repo_budget:/仓库可用预算不足/,
      budget:/全局可用预算不足/,policy:/角色指令和提示词模板/,role_budget:/角色每日额度不足/
    })) await refresh({queue_gate},expected);
    await refresh({queue_gate:"role_budget",role_budget_slot:"reviewer"},/「审查」的今日额度不足/);
    assert.equal((await page.innerText("#detail-body")).split("的今日额度不足").length,2);
    // Hold the already received JSON past a close and reopen of the same ID.
    // This exercises the request generation check even when abort comes late.
    await page.evaluate(path=>{
      const saved=window.fetch;
      window.fetch=async(...args)=>{
        const response=await saved(...args);
        if (new URL(response.url).pathname===path) {
          window.fetch=saved;
          const data=await response.json();
          response.json=()=>new Promise(resolve=>{window.releaseQueueRead=()=>resolve(data);});
        }
        return response;
      };
    },target);
    set(github);
    await page.click(reload);
    await page.waitForFunction(()=>!!window.releaseQueueRead);
    assert.equal(await page.getAttribute(reload,"aria-disabled"),"true");
    await close();
    set({queue_gate:"ready"});
    await open();
    await page.evaluate(async()=>{
      window.releaseQueueRead();
      delete window.releaseQueueRead;
      await new Promise(requestAnimationFrame);
    });
    assert.match(await page.innerText(reason),/满足派发条件/);
    await refresh({status:"running",...github});
    await close();
    for (const queue_gate of [undefined,"__proto__","unexpected-private",["github"]]) {
      set({...github,queue_gate});
      await open();
      assert.equal(await page.locator("#queue-gate").count(),0);
      const body=await page.innerText("#detail-body");
      assert.match(body,/调度已暂停|等待执行环境恢复/);
      assert.doesNotMatch(body,/GitHub 限流|unexpected-private|__proto__/);
      await close();
    }
    for (const mode of ["operator","demo"]) {
      operator=mode==="operator";
      demo=mode==="demo";
      set({...github,role_budget_slot:"reviewer"});
      await login();
      await open();
      assert.equal(await page.locator("#queue-gate").count(),0);
      assert.doesNotMatch(await page.innerText("#detail-body"),/GitHub 限流|今日额度不足/);
      await close();
    }
    assert.deepEqual(unexpected,[]);
    console.log("Queued task gates, UTC deadlines, same-tag refresh, stale reads and role boundaries verified");
  } finally {
    await page.unroute(match,inject);
    await page.setViewportSize(original);
    await login();
  }
};
