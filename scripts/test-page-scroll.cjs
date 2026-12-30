// Run from test-pages.cjs in its signed-in, disposable admin demo.
"use strict";
const assert = require("node:assert/strict");

module.exports = async ({page,url}) => {
  const origin = new URL(url).origin;
  assert.equal(new URL(origin).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,origin);
  assert.equal(await page.evaluate(()=>state.mode),"demo");
  const saved = page.viewportSize(), writes = [];
  const time = "2026-12-12T01:02:03Z", repo = "demo/checkout";
  const rows = (n,fn)=>Array.from({length:n},(_,i)=>fn(i+1));
  const id = n=>n.toString(16).padStart(16,"0");
  let revision = 0;
  const fixtures = route=>{
    const req = route.request(), u = new URL(req.url());
    if (!["GET","HEAD"].includes(req.method())) {
      writes.push(req.method()+" "+u.pathname);
      return route.fulfill({status:409,json:{error:"Unexpected write during paging"}});
    }
    const resource = u.pathname.replace(/^\/api\/(?:v1\/)?/,"");
    const send = json=>route.fulfill({json});
    const second = u.searchParams.has("cursor");
    const paging = {limit:25,total:50,next_cursor:second?"":"second"};
    const list = rows(25,i=>{
      const num = (second?25:0)+i;
      return {repo,title:"模拟记录 "+num,id:id(num)};
    });
    if (resource==="pulls") return send({...paging,mode:"demo",
      counts:{all:50,tracking:50,attention:0,merged:0,closed:0},
      pulls:list.map(item=>({...item,source:"manual",group:"tracking",status:"pr_open",updated_at:time}))});
    if (resource==="logs") return send({...paging,
      events:list.map(({id:task,repo,title})=>({time,kind:"log",task,repo,title,message:"分页演练"}))});
    if (resource==="knowledge") {
      const number = Number(u.searchParams.get("page"));
      return send({page:number,pages:2,indexed:true,indexed_at:time,base:"main",sha:"1".repeat(40),
        languages:{Go:50},file_count:50,symbol_count:50,file_matches:50,history_matches:0,history:[],
        files:rows(25,i=>({path:"src/p"+number+"-"+i+".go",language:"Go",symbols:[{name:"Example",line:2}]}))});
    }
    if (resource==="goals") {
      revision++;
      return send({mode:"demo",remaining:10,repositories:[repo],goals:rows(18,n=>({
        repo,id:id(n),title:"目标 "+n,base:"main",completed:0,blocked:0,waiting:0,cost_usd:0,
        created_at:time,description:"刷新批次 "+revision,
        steps:rows(18,i=>({id:id(n*100+i),title:"步骤 "+i,status:"queued"}))
      }))});
    }
    return route.fallback();
  };
  const open = id=>page.evaluate(id=>window.ForgeNavigation.open(id),id);
  const checkStart = async (region,first)=>{
    const bounds = await page.locator(first).first().evaluate((node,region)=>{
      const {top} = node.getBoundingClientRect();
      return {top,header:parseFloat(getComputedStyle(node).getPropertyValue("--page-top")),
        height:innerHeight,focused:document.activeElement===document.querySelector(region)};
    },region);
    assert.ok(bounds.focused && bounds.top>=bounds.header && bounds.top<bounds.height,
      "New page should focus "+region+" with first result visible "+JSON.stringify(bounds));
  };
  const api = origin+"/api/**";
  await page.route(api,fixtures);
  try {
    await page.bringToFront();
    for (const viewport of [{width:1360,height:880},{width:320,height:640}]) {
      await page.setViewportSize(viewport);
      for (const [nav,prefix,region] of [
        ["knowledge","knowledge","#knowledge .kn-scroll"],
        ["prs","pulls","#pulls-scroll"],["logs","logs","#logs-scroll"]
      ]) {
        await open(nav);
        const key = "#"+prefix+"-";
        const at = n=>page.waitForFunction(({key,n})=>
          document.querySelector(key+"page")?.textContent===n+" / 2",{key,n});
        await at(1);
        for (const [button,n] of [["next",2],["prev",1]]) {
          const pager = page.locator(key+button);
          await pager.scrollIntoViewIfNeeded();
          assert.ok(await page.evaluate(()=>scrollY>100),prefix+" must scroll the document");
          if (n===2) {await pager.focus();await page.keyboard.press("Enter");}
          else await pager.click();
          await at(n);
          await checkStart(region,key+"results li");
        }
      }
      await open("goals");
      const goal = page.locator("#goal-content [data-goal-id]").nth(viewport.width>710?17:1);
      await goal.scrollIntoViewIfNeeded();
      await goal.focus();
      await page.keyboard.press("Enter");
      await page.locator("#goal-selected-title").waitFor();
      assert.equal(await goal.getAttribute("aria-pressed"),"true");
      await checkStart("#goal-selected","#goal-selected-title");
      // Force a real poll with changed content after the user has scrolled away.
      const before = await page.evaluate(()=>{
        window.scrollTo(0,document.documentElement.scrollHeight);
        return {y:scrollY,text:document.querySelector(".goal-description").textContent};
      });
      await page.waitForFunction(text=>document.querySelector(".goal-description")?.textContent!==text,
        before.text,{timeout:8000});
      assert.ok(await page.evaluate(y=>document.activeElement.id==="goal-selected" && Math.abs(scrollY-y)<2,before.y),
        "Background goal refresh moved focus or the reading position");
    }
    assert.deepEqual(writes,[]);
  } finally {
    await open("tasks");
    await page.unroute(api,fixtures);
    await page.setViewportSize(saved);
  }
  console.log("Workspace pagination, goal selection and background focus verified");
};
