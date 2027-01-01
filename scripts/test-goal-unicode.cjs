// Use the signed-in local demo. Capture valid submissions without adding tasks
// to the shared test board. Real keystrokes must never lose half an emoji.
"use strict";
const assert = require("node:assert/strict");

module.exports = async ({page,url,snap})=>{
  assert.equal(new URL(url).hostname,"127.0.0.1");
  assert.equal(new URL(page.url()).origin,url);
  assert.equal(await page.evaluate(()=>state.mode),"demo");
  const viewport=page.viewportSize(), api=url+"/api/goals", posts=[];
  const capture=route=>{
    if (route.request().method()!=="POST") return route.fallback();
    posts.push(route.request().postDataJSON());
    return route.fulfill({json:{id:"1000000000000001"}});
  };
  const fields=[
    ["#goal-title",120],["#goal-description",800],
    ["[data-goal-title]",140],["[data-goal-milestone]",40],["[data-goal-description]",700]
  ];
  const edit=async(input,text)=>{
    await input.selectText();
    await page.keyboard.insertText(text);
    assert.equal(await input.inputValue(),text);
  };
  const hint=input=>input.evaluate(el=>document.getElementById(el.getAttribute("aria-describedby")).textContent);
  const layout=async()=>{
    for (const selector of ["html","#goal-form","#goal-steps","#goal-steps fieldset",".goal-field-head",".goal-deps"]) {
      assert.ok(await page.locator(selector).evaluateAll(els=>els.length && els.every(el=>el.scrollWidth<=el.clientWidth+1)),selector+" overflow");
    }
  };
  await page.route(api,capture);
  try {
    await page.click('#nav-panel [data-nav="goals"]');
    for (const width of [1360,320]) {
      await page.setViewportSize({width,height:width===320?640:880});
      await page.click("#goal-new");
      const repo=await page.inputValue("#goal-repo"), start=posts.length;
      const values=[];
      for (const [selector,limit] of fields) {
        const input=page.locator(selector).first();
        assert.equal(await hint(input),"0 / "+limit);
        const text="📦".repeat(limit-3)+"验e\u0301";
        values.push(text);
        await edit(input," "+text+" ");
        assert.equal(await hint(input),limit+" / "+limit);
        assert.notEqual(await input.getAttribute("aria-invalid"),"true");
      }
      await page.click("#goal-add");
      await page.locator("[data-goal-title]").last().fill("集成验收");
      await page.check("[data-goal-dependency]");
      for (const [i,[selector,limit]] of fields.entries()) {
        const input=page.locator(selector).first(), text=values[i];
        await edit(input,text+"🧪");
        assert.equal(await input.getAttribute("aria-invalid"),"true");
        assert.match(await hint(input),new RegExp("超出 1 个字符.*"+limit));
        await page.click("#goal-submit");
        assert.ok(await input.evaluate(el=>document.activeElement===el && el.getBoundingClientRect().top>=0 &&
          el.getBoundingClientRect().bottom<=innerHeight),"focus "+selector);
        assert.equal(posts.length,start);
        if (selector==="[data-goal-title]") {
          await layout();
          await snap(width===320?"mobile-goal-length":"goal-length");
        }
        // Far beyond two UTF-16 units per permitted character. Preserve all
        // text for editing and keep the previous step dependency checked.
        await edit(input,"文".repeat(3*limit)+"📦");
        assert.equal(await input.getAttribute("aria-invalid"),"true");
        await edit(input," "+text+" ");
        assert.notEqual(await input.getAttribute("aria-invalid"),"true");
        assert.equal(await hint(input),limit+" / "+limit);
        assert.ok(await page.isChecked("[data-goal-dependency]"));
      }
      await layout();
      await page.click("#goal-submit");
      await page.locator("#goal-form").waitFor({state:"hidden"});
      assert.equal(posts.length,start+1);
      assert.deepEqual(posts.at(-1),{repo,expected_base:"main",title:values[0],description:values[1],steps:[
        {title:values[2],milestone:values[3],description:values[4],priority:false,depends_on:[]},
        {title:"集成验收",milestone:"",description:"",priority:false,depends_on:[1]}
      ]});
    }
    await page.click("#goal-close");
  } finally {
    await page.unroute(api,capture);
    await page.setViewportSize(viewport);
  }
  console.log("Goal editor code point limits, error focus and draft recovery verified at 1360 and 320 px");
};
