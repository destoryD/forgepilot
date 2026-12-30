// Exercise manual report paging inside the real disposable demo UI.
"use strict";
const assert=require("node:assert/strict");

module.exports=async({page,url})=>{
  const saved=page.viewportSize();
  const endpoint=url+"/api/state?view=report", repo="demo/checkout";
  const time="2026-11-10T12:34:56Z";
  const json={view:"report",mode:"demo",day:time.slice(0,10),spent_usd:0,repositories:[repo],
    tasks:[{id:"a".repeat(16),repo,status:"pr_open",created_at:time,updated_at:time,cost_usd:0,
      agent_calls:Array.from({length:21},(_,i)=>({time,name:"开发",stage:"code",status:"simulated",
        model:"sample-"+String(i+1).padStart(2,"0"),provider:"demo",cost_usd:0,
        usage:{prompt_tokens:0,completion_tokens:0}}))}]};
  const report=route=>route.request().method()==="GET" ? route.fulfill({json}) : route.fallback();
  await page.route(endpoint,report);
  const open=id=>page.evaluate(name=>window.ForgeNavigation.open(name),id);
  try {
    for (const size of [saved,{width:320,height:640}]) {
      await page.setViewportSize(size);
      await open("reports");
      await page.click("#report-usage");
      const region=page.locator("#report-by-model");
      await region.locator(".rp-pager").waitFor();
      for(const [direction,range] of [["next","11–20"],["next","21–21"],["prev","11–20"]]) {
        const button=region.locator('[data-rp-page="'+direction+'"]');
        await button.scrollIntoViewIfNeeded();
        if(direction==="prev") await button.click();
        else await button.press("Enter");
        assert.equal(await region.locator("[role=status]").innerText(),range+" / 21");
        const visible=await region.locator(".rp-scroll").evaluate(table=>{
          const first=table.querySelector("li").getBoundingClientRect();
          const header=parseFloat(getComputedStyle(table).getPropertyValue("--page-top"));
          return table===document.activeElement && first.top>=header &&
            first.bottom<=innerHeight && table.scrollTop===0;
        });
        assert.ok(visible,"first report row should be readable after "+direction+" at "+size.width);
      }
      await open("tasks");
    }
  } finally {
    await page.unroute(endpoint,report);
    await open("tasks");
    await page.setViewportSize(saved);
  }
};
