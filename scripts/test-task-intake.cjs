"use strict";
const assert=require("node:assert/strict");

// Use liveCatalog's real, paused local session and intercept every write.
// Simulate a rejected task, a successful retry and a rejected copy.
module.exports=async function taskIntake({page,url,id,snap=async()=>{}}) {
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  assert.match(id,/^[a-f0-9]{16}$/);
  assert.ok(await page.evaluate(()=>state.mode==="live" && state.paused && window.pilotIsAdmin()));
  const desktop=page.viewportSize(), api=url+"/api/**";
  const tasks=[], previews=[], unexpected=[];
  let release;
  const hold=new Promise(resolve=>{release=resolve;});
  const denied="标题或描述引用了仓库排除的路径";
  const routeAPI=async route=>{
    const req=route.request();
    if (req.method()==="GET") return route.fallback();
    if (req.method()==="POST" && req.url()===url+"/api/tasks") {
      tasks.push(req.postDataJSON());
      if (tasks.length===1) await hold;
      if (tasks.length===2) return route.fulfill({json:{message:"任务已加入队列"}});
      return route.fulfill({status:409,json:{error:denied+"<b>请核对</b>"}});
    }
    if (req.method()==="POST" && req.url()===url+"/api/tasks/bulk/preview") {
      previews.push(req.postDataJSON().items);
      return route.fulfill({status:409,json:{error:"预览已停止"}});
    }
    unexpected.push(req.url());
    return route.abort();
  };
  const taskTitle="🧭".repeat(159)+"验", emoji="🚀".repeat(4000), chinese="测".repeat(4000);
  const checkError=async()=>{
    await page.waitForSelector("#create[open] #create-error");
    await page.waitForSelector("#submit:enabled");
    assert.ok((await page.innerText("#create-error")).includes(denied));
    assert.equal(await page.locator("#create-error b").count(),0);
    assert.ok(await page.evaluate(()=>{
      const box=document.querySelector("#create-error").getBoundingClientRect();
      return box.top>=0 && box.bottom<=innerHeight &&
        ["#create","#create-form","#create-form .body","#create-error"].every(selector=>{
          const el=document.querySelector(selector);
          return el.scrollWidth<=el.clientWidth+1;
        });
    }),"rejection must stay visible on a narrow screen");
  };
  await page.route(api,routeAPI);
  try {
    await page.click("#new");
    const repo=await page.inputValue("#repo");
    assert.ok(repo);
    for (const invalid of ["　 ","修复\t","验收\u2028",taskTitle+"外"]) {
      await page.fill("#title",invalid);
      assert.ok(await page.isDisabled("#submit"));
      assert.equal(await page.getAttribute("#title","aria-invalid"),"true");
    }
    assert.equal(await page.innerText("#title-count"),"161 / 160");
    await page.fill("#title","　"+taskTitle+" ");
    assert.equal(await page.innerText("#title-count"),"160 / 160");
    for (const invalid of ["异常\u0081",chinese+"验",emoji+"收"]) {
      await page.fill("#description",invalid);
      assert.equal(await page.inputValue("#description"),invalid);
      assert.ok(await page.isDisabled("#submit"));
      assert.ok(await page.isVisible("#description-error"));
    }
    await page.evaluate(()=>document.querySelector("#create-form").requestSubmit());
    await page.fill("#description",emoji);
    assert.equal(await page.innerText("#description-count"),"4000 / 4000");
    assert.ok(await page.isEnabled("#submit"));
    await page.setViewportSize({width:320,height:568});
    await page.click("#submit");
    await page.waitForSelector('#create-form[aria-busy="true"]');
    await page.keyboard.press("Escape");
    assert.ok(await page.isVisible("#create[open]"));
    assert.ok(await page.isDisabled("#submit"));
    release();
    await checkError();
    assert.deepEqual(tasks,[{repo,title:taskTitle,description:emoji}]);
    assert.equal(await page.inputValue("#repo"),repo);
    assert.equal(await page.inputValue("#title"),"　"+taskTitle+" ");
    assert.equal(await page.inputValue("#description"),emoji);
    await snap("mobile-intake-error");
    await page.fill("#description",chinese);
    assert.ok(await page.isHidden("#create-error"));
    await page.click("#submit");
    await page.waitForSelector("#create",{state:"hidden"});
    await page.waitForSelector("body > #toast");
    assert.match(await page.innerText("#toast"),/任务已加入队列/);
    assert.deepEqual(tasks[1],{repo,title:taskTitle,description:chinese});
    await page.setViewportSize(desktop);

    // A bulk preview and a failed copy must leave the separate single draft alone.
    const draft=" \t保留缩进与换行\n ";
    await page.click("#new");
    await page.fill("#title","单项草稿");
    await page.fill("#description",draft);
    await page.click("#bulk-open");
    await page.fill('#bulk-rows [data-bulk="title"]',"　"+taskTitle+"　");
    await page.fill('#bulk-rows [data-bulk="description"]',emoji);
    await page.click("#bulk-preview");
    await page.waitForSelector("#bulk-error");
    assert.deepEqual(previews,[[{repo,title:taskTitle,description:emoji}]]);
    await page.click("#bulk-back");
    await page.click("#create footer [data-close]");
    await page.evaluate(id=>window.openPilotTask(id),id);
    await page.click("#task-copy");
    await page.waitForSelector("#copy-source");
    await page.fill("#title","检查导出结果");
    await page.fill("#description",emoji+"验");
    assert.ok(await page.isDisabled("#submit"));
    await page.fill("#description",draft);
    await page.click("#submit");
    await checkError();
    assert.equal(tasks[2].description,draft);
    assert.equal(await page.inputValue("#description"),draft);
    await snap("intake-copy-error");
    await page.keyboard.press("Escape");
    await page.waitForFunction(()=>document.querySelector("#copy-source").hidden);
    await page.click("#new");
    assert.equal(await page.inputValue("#title"),"单项草稿");
    assert.equal(await page.inputValue("#description"),draft);
    assert.ok(await page.isHidden("#create-error"));
    assert.equal(tasks.length,3);
    assert.deepEqual(unexpected,[]);
    console.log("Task intake Unicode limits, copy and bulk drafts, modal errors and retry verified");
  } finally {
    release();
    await page.unroute(api,routeAPI);
    await page.setViewportSize(desktop);
    await page.reload();
    await page.waitForSelector("#rows .task-link");
  }
};
