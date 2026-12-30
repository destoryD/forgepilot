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
  // The goal poll can contain steps that have not reached the summary yet.
  // Delay the first summary only. Its completion must not open a second
  // dialog or replace the task chosen while that request was in flight.
  const delayedGoal = async search=>{
    await page.evaluate(()=>window.refreshPilot());
    const baseline = await page.evaluate(()=>state);
    const goal = await page.getAttribute("#goal-content [data-goal-id][aria-pressed=true]","data-goal-id");
    const buttons = page.locator("#goal-selected [data-goal-task]");
    const tasks = (await buttons.evaluateAll(bs=>bs.map(b=>b.dataset.goalTask))).map((id,i)=>({
      id,repo,goal_id:goal,source:"goal",status:"queued",title:"步骤 "+(i+1),prioritized:false,
      archived:false,attempt:0,max_attempts:3,pr_number:0,pr_url:"",created_at:time,updated_at:time,
      cost_usd:0,next_run:time
    }));
    assert.ok(tasks.length>=2 && !baseline.tasks.some(t=>tasks.some(step=>step.id===t.id)));
    const tag = '"goal-'+goal+'"';
    let release,first = true;
    const hold = new Promise(resolve=>{release=resolve;});
    const summary = req=>new URL(req.url()).pathname==="/api/state" && new URL(req.url()).searchParams.get("view")==="summary";
    const local = async route=>{
      const req = route.request();
      if (req.method()!=="GET") return route.fallback();
      const send = (json,name)=>route.fulfill({json,headers:{"X-State-Tag":tag,"ETag":'"'+name+'"'}});
      if (summary(req)) {
        if (first) {first=false;await hold;}
        return send({...baseline,tasks},"summary-"+goal);
      }
      const task = tasks.find(t=>new URL(req.url()).pathname==="/api/tasks/"+t.id);
      if (task) return send({...task,base:"main",branch:"",description:"",logs:[]},task.id);
      return route.fallback();
    };
    await page.route(api,local);
    // Observe completion of the original refresh, including response parsing,
    // without changing its result or relying on network timing or a sleep.
    const observer = await page.evaluateHandle(()=>{
      const observed = {original:window.refreshPilot};
      window.refreshPilot = ()=>{
        window.refreshPilot=observed.original;
        return observed.pending=window.refreshPilot();
      };
      return observed;
    });
    try {
      const pending = page.waitForRequest(summary);
      await buttons.first().click();
      await pending;
      if (search) {
        await page.keyboard.press("Control+k");
        await page.locator("#nav-launcher[open] #nav-command").waitFor();
      } else {
        await buttons.nth(1).click();
        await page.locator("#detail[open] #detail-body .ref").waitFor();
        assert.equal(await page.innerText("#detail-body .ref"),tasks[1].id);
      }
      release();
      assert.ok(await observer.evaluate(async observed=>{await observed.pending;return !!observed.pending;}));
      assert.deepEqual(await page.locator("dialog[open]").evaluateAll(ds=>ds.map(d=>d.id)),[search?"nav-launcher":"detail"]);
      if (search) assert.ok(await page.locator("#nav-command").evaluate(el=>el===document.activeElement));
      else assert.equal(await page.innerText("#detail-body .ref"),tasks[1].id);
      await page.keyboard.press("Escape");
      await page.locator("dialog[open]").waitFor({state:"detached"});
      assert.equal(new URL(page.url()).hash,"#/goals");
    } finally {
      release();
      await observer.evaluate(observed=>{window.refreshPilot=observed.original;});
      await observer.dispose();
      await page.unroute(api,local);
      await page.evaluate(()=>window.refreshPilot());
    }
  };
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
      await delayedGoal(viewport.width<=710);
    }
    assert.deepEqual(writes,[]);
  } finally {
    await open("tasks");
    await page.unroute(api,fixtures);
    await page.setViewportSize(saved);
  }
  console.log("Workspace pagination, goal selection and background focus verified");
};
