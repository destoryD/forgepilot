"use strict";
const assert=require("node:assert/strict");
const fs=require("node:fs");
const http=require("node:http");
const path=require("node:path");
const {once}=require("node:events");

// Exercise the actual SDK catalog decoder, provider check and browser.
// The gateway exposes one read-only route and never accepts a model run.
module.exports=async ({page,url,headers,data,config,startControl,stopControl,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(config.mode,"live");
  assert.equal(config.scan_minutes,0);
  const dir=fs.mkdtempSync(path.join(data,"provider-sdk-output-"));
  const file=path.join(dir,"config.json"),size=page.viewportSize();
  const writer="writer-v2",backup="writer-backup",planner="planner-v1",standby="planner-backup";
  const models=[
    {id:writer,max_output_tokens:8192},
    {id:backup,max_output_tokens:4096},
    {id:planner,max_output_tokens:3072},
    {id:standby},
    {id:"unbound-private-alias",max_output_tokens:64}
  ];
  const requests=[];
  let release;
  const secondRead=new Promise(resolve=>{release=resolve;});
  const gateway=http.createServer(async (req,res)=>{
    requests.push(req.method+" "+req.url);
    if(req.method!=="GET" || req.url!=="/models" || req.headers.authorization!=="Bearer fake-model") {
      res.writeHead(403).end();
      return;
    }
    if(requests.length===2) await secondRead;
    res.setHeader("Content-Type","application/json");
    res.end(JSON.stringify({data:models}));
  });
  const read=async name=>{
    const response=await fetch(url+"/api/v1/"+name,{headers,redirect:"error"});
    assert.equal(response.status,200,name);
    return response.json();
  };
  const expected=[
    ["code",writer,false,8192,8192],
    ["code",backup,true,8192,4096],
    ["plan",planner,false,2048,3072],
    ["plan",standby,true,2048,undefined],
    ["goal",planner,false,4096,3072]
  ];
  const rows=page.locator("#provider-bindings li");
  const verify=async (p,checked,newLimit)=>{
    assert.equal(p.id,"default");
    assert.equal(p.protocol,"agent_sdk");
    assert.equal(p.usage.calls,0);
    assert.doesNotMatch(JSON.stringify(p),/unbound-private-alias|fake-model/);
    assert.equal(p.bindings.length,expected.length);
    assert.equal(await rows.count(),expected.length);
    for(const [stage,model,fallback,requested,cap] of expected) {
      const i=p.bindings.findIndex(b=>b.model===model && b.stage===stage && b.fallback===fallback);
      assert.ok(i>=0,stage+" "+model);
      const b=p.bindings[i],li=rows.nth(i),max=checked?(newLimit??cap):undefined;
      assert.equal(b.requested_output_tokens,requested);
      assert.equal(b.max_output_tokens,max);
      assert.equal(b.matched,checked?true:undefined);
      assert.equal(await li.locator("code").textContent(),model);
      assert.ok((await li.innerText()).includes(fallback?"备用":"主选"));
      assert.equal((await li.innerText()).includes("目标拆解"),stage==="goal");
      const amount=await li.locator(".pv-output-limit").innerText();
      const text="请求 "+requested.toLocaleString("zh-CN");
      if(max) assert.equal(amount,text+" · 网关上限 "+max.toLocaleString("zh-CN")+" Token");
      else if(checked) assert.equal(amount,text+" Token · 网关未声明上限");
      else assert.equal(amount,text+" Token");
      const badge=li.locator(".pv-badge");
      if(max && requested>max) {
        assert.equal(await badge.getAttribute("data-tone"),"warn");
        assert.equal(await badge.innerText(),"输出超限");
      } else assert.equal(await badge.innerText(),checked?"已列出":"未确认");
    }
  };
  const shot=async name=>{
    await page.evaluate(()=>document.fonts.ready);
    await rows.last().evaluate(el=>el.scrollIntoView({block:"end",behavior:"instant"}));
    for(const id of ["providers-dialog","provider-detail","provider-bindings"]) {
      assert.ok(await page.locator("#"+id).evaluate(el=>{
        const box=el.getBoundingClientRect();
        return el.clientWidth>0 && el.scrollWidth<=el.clientWidth+1 && box.left>=-1 && box.right<=innerWidth+1;
      }),name+" overflow "+id);
    }
    assert.ok(await rows.locator(".pv-output-limit").evaluateAll(items=>items.length===5 &&
      items.every(el=>el.clientWidth>0 && el.scrollWidth<=el.clientWidth+1)));
    await snap(name);
  };
  gateway.listen(0,"127.0.0.1");
  await once(gateway,"listening");
  try {
    const origin="http://127.0.0.1:"+gateway.address().port;
    const cfg={...structuredClone(config),model_protocol:"agent_sdk",model_endpoint:origin,
      model:writer,review_model:"reviewer-v1",model_routes:[],
      model_providers:[{id:"secondary",endpoint:origin+"/direct",protocol:"anthropic"}],
      agents:{main:{model:writer,fallback:{model:backup}},
        planner:{enabled:true,model:planner,fallback:{model:standby}},
        reviewer:{model:"reviewer-v1",provider:"secondary"}}};
    fs.writeFileSync(file,JSON.stringify(cfg));
    await startControl(dir,file);
    const [primary,secondary]=(await read("providers")).providers;
    assert.ok(!primary.last_check);
    assert.equal(secondary.id,"secondary");
    assert.equal(secondary.bindings.length,1);
    assert.ok(!Object.hasOwn(secondary.bindings[0],"requested_output_tokens"));
    assert.ok(!Object.hasOwn(secondary.bindings[0],"max_output_tokens"));
    await page.setViewportSize({width:1360,height:880});
    await page.goto(url+"/#/providers");
    await page.waitForSelector("#provider-check:enabled");
    await verify(primary,false);
    assert.deepEqual(requests,[]);

    const response=page.waitForResponse(r=>r.url()===url+"/api/providers/check");
    await page.click("#provider-check");
    const result=await response;
    assert.equal(result.status(),200);
    assert.deepEqual(result.request().postDataJSON(),{provider:"default"});
    const checked=await result.json();
    assert.equal(checked.last_check.status,"ok");
    assert.equal(checked.last_check.model_count,models.length);
    await page.locator("#provider-check-result").filter({hasText:"已更新"}).waitFor();
    await verify(checked,true);
    assert.match(await page.innerText("#provider-check-info"),/2 项绑定输出超限/);
    assert.deepEqual((await read("providers")).providers[0].bindings,checked.bindings);
    await shot("provider-sdk-output");
    await page.click('#providers-list [data-provider="secondary"]');
    assert.equal(await rows.count(),1);
    assert.equal(await rows.locator(".pv-output-limit").count(),0);
    await page.click('#providers-list [data-provider="default"]');
    await verify(checked,true);
    await page.setViewportSize({width:320,height:760});
    await shot("mobile-provider-sdk-output");

    // Use the live cooldown and the same controller for both checks.
    await page.setViewportSize({width:1360,height:880});
    await page.waitForSelector("#provider-check:enabled",{timeout:45000});
    await verify(checked,true);
    assert.match(await page.innerText("#provider-check-info"),/2 项绑定输出超限/);
    assert.deepEqual(requests,["GET /models"]);

    for(const model of models) model.max_output_tokens=16384;
    await Promise.all([once(gateway,"request",{signal:AbortSignal.timeout(8000)}),page.click("#provider-check")]);
    assert.ok(await page.isDisabled("#provider-check"));
    const badge='#providers-list [data-provider="default"] .pv-badge';
    for(const selector of ["#provider-check-status",badge]) assert.equal(await page.innerText(selector),"正在检查");
    assert.equal(await page.textContent("#provider-check-info"),"");
    assert.doesNotMatch(await page.innerText("#provider-detail"),/网关上限|输出超限/);
    const pending=(await read("providers")).providers[0];
    assert.ok(pending.checking && pending.bindings.every(b=>b.max_output_tokens===undefined && b.matched===undefined));
    const recheck=page.waitForResponse(r=>r.url()===url+"/api/providers/check");
    release();
    const updated=await recheck;
    assert.equal(updated.status(),200);
    assert.deepEqual(updated.request().postDataJSON(),{provider:"default"});
    await page.locator("#provider-check-result").filter({hasText:"已更新"}).waitFor();
    await verify(await updated.json(),true,16384);
    for(const selector of ["#provider-check-status",badge]) assert.equal(await page.innerText(selector),"已读取目录");
    assert.doesNotMatch(await page.innerText("#provider-check-info"),/输出超限/);
    const state=await read("state");
    assert.equal(state.tasks?.length||0,0);
    assert.equal(state.spent_usd,0);
    assert.deepEqual(requests,["GET /models","GET /models"]);
  } finally {
    release();
    try {
      await page.goto("about:blank");
      await page.setViewportSize(size);
    } finally {
      try { await stopControl(); }
      finally { gateway.close(); }
    }
  }
};
