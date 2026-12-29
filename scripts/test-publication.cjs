"use strict";
const assert=require("node:assert/strict");

// Exercise the real detail dialog against the paused local fixture. Only
// decorate successful GET responses. Retain the actual role, actions and tag.
module.exports=async function publicationUI({page,url,id,snap}) {
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  assert.match(id,/^[a-f0-9]{16}$/);
  const detail=url+"/api/tasks/"+id,history=url+"/api/attempts?id="+id;
  const size=page.viewportSize();
  let stage;
  const inject=async route=>{
    const req=route.request();
    if (req.method()!=="GET") return route.abort();
    const response=await route.fetch({maxRedirects:0});
    if (response.status()!==200) return route.fulfill({response});
    const json=await response.json();
    if (req.url()===detail) {
      json.publication_stage=stage;
    } else {
      const time=new Date().toISOString();
      json.attempts=["merged","closed"].map((status,i)=>({
        status,replay:true,attempt:2-i,pr_number:701-i,calls:0,cost_usd:0,started_at:time,finished_at:time
      }));
    }
    await route.fulfill({response,json});
  };
  const note=page.locator("#publication-note");
  const actions=()=>page.locator("#detail button").allTextContents();
  const layout=async selector=>assert.ok(await page.locator(selector).evaluate(el=>el.scrollWidth<=el.clientWidth+1),"overflow "+selector);
  await page.route(detail,inject);
  await page.route(history,inject);
  try {
    let original;
    for (const [value,meaning] of [
      [undefined],["ref",/提交已固定.*仍可能推送任务分支、创建或更新 PR/],
      ["create",/创建 PR 的请求可能已经发出.*只会查询.*不会重发创建请求/],
      ["patch",/更新 PR 的请求可能已经发出.*只会查询.*不会重发更新请求/],
      ["legacy",/旧版记录.*自动重放已锁定.*人工核对/],
      ["ready"],["constructor"],[undefined]
    ]) {
      if (value==="patch") await page.setViewportSize({width:320,height:720});
      stage=value;
      await page.evaluate(id=>window.openPilotTask(id),id);
      await page.waitForSelector("#detail[open] .meta");
      original??=await actions();
      assert.deepEqual(await actions(),original);
      assert.equal(await note.count(),meaning?1:0);
      if (meaning) {
        const text=await note.innerText();
        assert.match(text,/GitHub 发布待核对/);
        assert.match(text,meaning);
        assert.match(text,/任务分支.*已关闭.*已合并.*目标分支.*最新提交/);
        assert.equal(await note.locator("button,a").count(),0);
        await layout("#publication-note");
        await layout("#detail-body");
        if (stage==="patch" || stage==="ref") await snap(stage==="patch"?"mobile-publication":"publication");
        if (stage!=="legacy") {
          await page.click('#detail-actions [data-action="retry"]');
          const copy=await page.innerText("#confirm-copy");
          assert.match(copy,/重新执行/);
          assert.ok(text.includes(copy.slice(copy.indexOf("重新执行"))));
          await page.click("#confirm footer [data-close]");
        }
      }
      if (stage==="patch") {
        await page.click("#attempts-open");
        for (const [status,label,num] of [["closed","已关闭",700],["merged","已合并",701]]) {
          const card=page.locator('.attempt-card:has([data-outcome="'+status+'"])');
          assert.equal(await card.locator(".attempt-status").innerText(),label);
          const text=await card.innerText();
          assert.ok(text.includes("PR #"+num) && text.includes("核对时发现 PR "+label));
        }
        await layout("#attempts-dialog .body");
        await page.click("#attempts-close");
      }
      await page.click("#detail [data-close]");
      await page.waitForSelector("#detail-body .meta",{state:"detached"});
    }
    console.log("Pending publication guidance, retry wording and resolved PR history verified on local GET fixtures");
  } finally {
    await page.unroute(detail,inject);
    await page.unroute(history,inject);
    await page.setViewportSize(size);
  }
};
