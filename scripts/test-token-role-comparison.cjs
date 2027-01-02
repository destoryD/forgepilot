"use strict";

const assert=require("node:assert/strict");
const fixture=require("./usage-fixture.cjs");

function report() {
  const day="2026-07-03", old="2026-06-26";
  const receipt=(time,name,n,cost_usd,extra={})=>({
    name,stage:"code",model:"worker",provider:"local",time:time+"T08:00:00Z",status:"ok",cost_usd,
    usage:{prompt_tokens:Math.floor(n*.8),completion_tokens:n-Math.floor(n*.8)},...extra
  });
  const task=(id,repo,agent_calls)=>({
    id,repo,agent_calls,status:"merged",created_at:old+"T00:00:00Z",
    cost_usd:agent_calls.reduce((n,r)=>n+r.cost_usd,0)
  });
  const a="market/checkout", b="market/catalog";
  return fixture({view:"report",mode:"live",day,spent_usd:1.5,repositories:[a,b],planning_calls:[],tasks:[
    task("abcdef0123456789",a,[
      receipt(old,"订单服务",9000,.30),receipt(day,"订单服务",24150,.74),
      receipt(day,"契约检查",3750,.21,{stage:"review"}),
      receipt(day,"兼容性",0,.16,{stage:"review",status:"failed"}),
      receipt(old,"接口设计",1600,.05,{stage:"plan"}),
      receipt(day,"恢复分析",680,.03,{stage:"plan",estimated:true}),
    ]),
    task("bcdef0123456789a",b,[
      receipt(old,"订单服务",11000,.35,{stage:"review"}),
      receipt(day,"订单服务",3000,.13,{stage:"review"}),
      receipt(day,"索引维护",130,.02),
      receipt(old,"索引维护",60,.01)
    ])
  ]});
}

module.exports=async ({page,url,snap})=>{
  assert.match(url,/^http:\/\/127\.0\.0\.1:\d+$/);
  assert.equal(new URL(page.url()).origin,url);
  const size=page.viewportSize(),endpoint=url+"/api/state?view=usage";
  const el=id=>page.locator("#tokens-"+id);
  const panel=el("roles"),rows=el("roles-rows").locator("tr");
  const metric=id=>el("roles-metric").selectOption(id);
  const cells=async name=>rows.filter({hasText:name}).locator("td").allTextContents();
  let data=report(),reads=0;
  const serve=route=>{
    assert.equal(route.request().method(),"GET");
    reads++;
    return route.fulfill(data?{json:data}:{status:403,json:{error:"permission changed"}});
  };
  await page.route(endpoint,serve);
  try {
    await page.setViewportSize({width:1360,height:880});
    await page.evaluate(()=>window.ForgeNavigation.open("tokens"));
    const toggle=el("roles-toggle");
    await toggle.waitFor();
    assert.ok(await panel.isHidden());
    await el("group").selectOption("agent");
    const review=el("groups").locator("button").filter({hasText:"审查 / 订单服务"});
    await review.click();
    for(const expanded of [true,false]) {
      await toggle.click();
      assert.equal(await panel.isVisible(),expanded);
      assert.equal(await review.getAttribute("aria-pressed"),"true");
      assert.equal(await el("name").innerText(),"审查 / 订单服务");
    }
    await toggle.click();
    await panel.waitFor();
    assert.equal(await toggle.getAttribute("aria-expanded"),"true");
    assert.match(await el("roles-range").innerText(),/2026-06-20 至 2026-06-26.*2026-06-27 至 2026-07-03.*UTC/);
    assert.equal(await rows.count(),6);
    assert.deepEqual(await cells("编码 / 订单服务"),["9,000","24,150","+15,150"]);
    assert.deepEqual(await cells("审查 / 订单服务"),["11,000","3,000","−8,000"]);
    assert.deepEqual(await cells("契约检查"),["无调用","3,750","+3,750"]);
    assert.deepEqual(await cells("接口设计"),["1,600","无调用","−1,600"]);
    await panel.evaluate(n=>n.scrollIntoView({block:"center",behavior:"instant"}));
    await snap("token-role-comparison");
    await el("roles-pager").getByText("下页").click();
    assert.equal(await rows.count(),1);
    assert.deepEqual(await cells("兼容性"),["无调用","—","—"]);
    await metric("cost");
    assert.deepEqual(await cells("兼容性"),["无调用","$0.16","+$0.16"]);
    assert.deepEqual(await cells("审查 / 订单服务"),["$0.35","$0.13","−$0.22"]);
    await el("repo").selectOption(":market/checkout");
    assert.equal(await rows.count(),5);
    assert.deepEqual(await cells("恢复分析"),["无调用","$0.03","—"]);
    assert.deepEqual(await cells("审查 / 订单服务"),[]);
    await metric("calls");
    assert.deepEqual(await cells("恢复分析"),["无调用","1","+1"]);
    await metric("total");
    await page.setViewportSize({width:320,height:740});
    await panel.evaluate(n=>n.scrollIntoView({block:"start",behavior:"instant"}));
    for(const item of [panel,el("page"),el("roles-rows")]) {
      assert.ok(await item.evaluate(n=>n.clientWidth>0 && n.scrollWidth<=n.clientWidth+1));
    }
    await snap("mobile-token-role-comparison");
    await el("advanced").click();
    await el("agent").selectOption(':' + JSON.stringify(["plan","接口设计"]));
    assert.equal(await rows.count(),1);
    assert.ok(await el("empty").isVisible());
    assert.deepEqual(await cells("接口设计"),["1,600","无调用","−1,600"]);
    await el("period").selectOption("all");
    assert.ok(await toggle.isHidden());
    assert.equal(await rows.count(),0);
    await el("reset").click();
    assert.equal(reads,1);
    assert.ok(await panel.isHidden());
    data.tasks[0].cost_usd+=1;
    await el("refresh").click();
    await toggle.waitFor();
    await toggle.click();
    assert.match(await el("roles-note").innerText(),/不计算差额/);
    assert.deepEqual(await cells("编码 / 订单服务"),["9,000","24,150","—"]);
    await metric("cost");
    assert.deepEqual(await cells("编码 / 订单服务"),["$0.30","$0.74","—"]);
    data=null;
    await el("refresh").click();
    await el("error").waitFor();
    assert.ok(await panel.isHidden());
    assert.equal(await rows.count(),0);
    assert.equal(await el("roles-range").textContent(),"");
    assert.equal(reads,3);
    await el("close").click();
    await page.locator("#task-workspace").waitFor();
  } finally {
    await page.unroute(endpoint,serve);
    await page.setViewportSize(size);
  }
  console.log("Role comparisons verified across UTC boundaries, missing usage, estimates, filters, permissions and narrow layouts");
};
