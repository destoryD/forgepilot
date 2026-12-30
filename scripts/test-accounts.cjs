// Runs against the same disposable, local demo as test-ui.cjs. Users and
// credentials live only for this test. Never print a response or credential.
"use strict";
const assert=require("node:assert/strict");
const {randomBytes}=require("node:crypto");
const path=require("node:path");

async function cancelReload(page) {
  // An actual reload tests the browser's native prompt, including dismissal.
  const prompt=page.waitForEvent("dialog").then(async dialog=>{
    const kind=dialog.type();
    await dialog.dismiss();
    assert.equal(kind,"beforeunload");
  });
  await Promise.all([prompt,page.evaluate(()=>location.reload())]);
  assert.ok(await page.isVisible("#access[open]"));
}

// Playwright can disable BFCache. Exercise the persisted transitions explicitly
// without navigating away from the disposable local origin.
async function hideAccess(page) {
  const cleared=await page.evaluate(()=>{
    dispatchEvent(new PageTransitionEvent("pagehide",{persisted:true}));
    const empty=id=>!document.getElementById(id).value;
    return ["access-token","access-name","user-invite-code","user-name","user-username","user-search"].every(empty) &&
      ["access-issued","user-issued","user-form"].every(id=>document.getElementById(id).hidden) &&
      !document.querySelector("#user-list li,#access-list li,#access-audit li") &&
      dispatchEvent(new Event("beforeunload",{cancelable:true}));
  });
  assert.ok(cleared,"access data survived pagehide");
}

async function restoreAccess(page,url,endpoint) {
  const loaded=page.waitForResponse(r=>r.url()===url+"/api/"+endpoint && r.request().method()==="GET");
  await page.evaluate(()=>dispatchEvent(new PageTransitionEvent("pageshow",{persisted:true})));
  assert.equal((await loaded).status(),200);
  await page.waitForSelector(endpoint==="users"?"#user-add:enabled":"#access-mint:enabled");
  assert.ok(!(await page.inputValue("#user-invite-code")) && !(await page.inputValue("#access-token")));
}

async function tokenLifetime(page,url) {
  const endpoint=url+"/api/access/tokens";
  let posts=0;
  const intercept=route=>{
    posts++;
    return route.fulfill({json:{token:"fp1_test_only"}});
  };
  await page.route(endpoint,intercept);
  try {
    await page.click("#access-tokens-tab");
    await page.fill("#access-name","页面离开验证");
    await page.check('#access-repos input[value="demo/checkout"]');
    await page.click("#access-mint");
    await page.waitForSelector("#access-dismiss:enabled");
    await cancelReload(page);
    assert.ok(await page.inputValue("#access-token"));
    await hideAccess(page);
    await restoreAccess(page,url,"access");
    assert.equal(posts,1,"restoring a page must not issue another token");
  } finally {
    await page.unroute(endpoint,intercept);
  }
}

async function interruptedInvite(page,url) {
  // Simulate a transport delivering a late result despite client cancellation.
  // Intercept this one invitation only; the existing lifecycle test below
  // still creates and activates an account on the real local controller.
  await page.click("#user-add");
  await page.fill("#user-username","never.submitted");
  await page.fill("#user-name","中断的邀请");
  await page.check('#user-repos input[value="demo/checkout"]');
  await page.evaluate(()=>{
    const original=window.pilotAPI;
    window.pilotAPI=(path,body,signal)=>{
      if (path!=="users" || !body) return original(path,body,signal);
      window.pilotAPI=original;
      return new Promise(resolve=>{
        window.finishTestInvite=()=>{
          delete window.finishTestInvite;
          resolve({user:{username:"never.submitted"},invite_code:"late-test-only"});
          return signal?.aborted;
        };
      });
    };
  });
  await page.click("#user-save");
  await page.waitForFunction(()=>!!window.finishTestInvite);
  await hideAccess(page);
  await restoreAccess(page,url,"users");
  assert.ok(await page.evaluate(()=>window.finishTestInvite()),"invite request not aborted");
  assert.ok(await page.isHidden("#user-issued") && !(await page.inputValue("#user-invite-code")));
}

module.exports=async function accounts({browser,page,url,snap,layout,contrast,errors}) {
  const username="release.qa", name="发布验证组";
  const password="  离线演练 "+randomBytes(13).toString("base64url")+" ";
  const next="🌙 归档测试 "+randomBytes(18).toString("base64url");
  const member=await browser.newPage({viewport:{width:375,height:800},locale:"zh-CN"});
  member.on("pageerror",()=>errors.push("account page script error"));
  member.setDefaultTimeout(12000);
  const signIn=async passwd=>{
    await member.waitForSelector("#login[open]");
    await member.click("#login-account-tab");
    await member.fill("#login-username",username);
    await member.fill("#login-password",passwd);
    await member.click("#login-account-submit");
    await member.locator("#login").waitFor({state:"hidden"});
    await member.waitForFunction(()=>eventStream?.active);
    assert.ok(!(await member.inputValue("#login-password")));
    const credential=await member.evaluate(()=>sessionStorage.getItem("forgepilot-token"));
    assert.ok(credential?.startsWith("fp1_"));
    return credential;
  };
  const expired=async credential=>{
    await member.waitForSelector("#login[open]",{timeout:16000});
    assert.ok(!(await member.evaluate(()=>sessionStorage.getItem("forgepilot-token"))));
    assert.equal((await fetch(url+"/api/access/me",{headers:{Authorization:"Bearer "+credential}})).status,401);
    assert.equal(await member.locator("#rows tr").count(),0);
  };
  async function shot(sel,name) {
    assert.ok(await member.locator(sel).evaluate(el=>el.scrollWidth<=el.clientWidth+1 && el.getBoundingClientRect().right<=innerWidth+1));
    if(process.env.UI_SHOTS) await member.screenshot({path:path.join(process.env.UI_SHOTS,name+".png")});
  }
  const persisted=(p,secrets)=>p.evaluate(list=>list.some(x=>JSON.stringify([localStorage,sessionStorage]).includes(x)),secrets);
  try {
    await page.setViewportSize({width:1360,height:880});
    await tokenLifetime(page,url);
    await page.click("#access-users-tab");
    await interruptedInvite(page,url);
    await page.click("#user-add");
    assert.equal(await page.inputValue("#user-scope"),"selected");
    await page.fill("#user-username","admin");
    await page.fill("#user-name",name);
    await page.click("#user-save");
    assert.match(await page.innerText("#user-message"),/root/);
    await page.fill("#user-username",username);
    await cancelReload(page);
    assert.equal(await page.inputValue("#user-username"),username);
    await page.click("#user-save");
    assert.match(await page.innerText("#user-message"),/仓库/);
    await page.check('#user-repos input[value="demo/checkout"]');
    await page.selectOption("#user-role","operator");
    await page.click("#user-save");
    await page.waitForSelector("#user-dismiss:enabled");
    const code=await page.inputValue("#user-invite-code");
    assert.ok(code.startsWith("fp1_") && !(await persisted(page,[code])));
    await cancelReload(page);
    assert.ok((await page.inputValue("#user-invite-code"))===code);
    await page.click("#user-dismiss");
    assert.ok(!(await page.inputValue("#user-invite-code")));
    await page.click("[data-user-reset]");
    await member.goto(url);
    await member.click("#login-activate-tab");
    await shot("#login","mobile-activate");
    await member.fill("#activate-code",code);
    await member.fill("#activate-password",password);
    await member.fill("#activate-confirm",password.trim());
    await member.click("#activate-submit");
    assert.match(await member.innerText("#login-error"),/不一致/);
    await member.fill("#activate-confirm",password);
    await member.click("#activate-submit");
    await member.waitForSelector("#login-account-form");
    assert.ok(!(await member.inputValue("#activate-code")));
    await shot("#login","mobile-sign-in");
    await page.click("#user-confirm");
    await page.waitForFunction(()=>document.querySelector("#user-message").textContent.includes("已变化"));
    await page.waitForSelector("[data-user-status=active]");
    await page.fill("#user-search","nobody");
    assert.equal(await page.locator("[data-user-edit]").count(),0);
    await page.fill("#user-search","QA");
    await page.waitForSelector("[data-user-edit]");
    await page.fill("#user-search","");
    const first=await signIn(password);
    assert.ok(!(await persisted(member,[code,password])));
    await member.reload();
    await member.waitForSelector("#scope-notice");
    await member.click("#environment");
    assert.ok(await member.isHidden("#access-open"));
    assert.equal(await member.innerText("#account-username"),username);
    await member.click("#account-password-open");
    await shot("#password-dialog","mobile-password");
    const change=async current=>{
      await member.fill("#password-current",current);
      await member.fill("#password-new",next);
      await member.fill("#password-confirm",next);
      await member.click("#password-submit");
    };
    await change(password.trim());
    await member.waitForSelector("#password-error");
    assert.ok(!(await member.inputValue("#password-current")));
    await change(password);
    await expired(first);
    const second=await signIn(next);
    await page.click("#access-refresh");
    await page.waitForFunction(()=>document.querySelector("#user-list").textContent.includes("1 个有效会话"));
    await layout("#access");
    await contrast(["#user-list .ua-status","#user-list .access-danger","#access-users .muted"]);
    await snap("users");
    await page.click("#user-list [data-user-edit]");
    assert.ok(await page.locator("#user-username").evaluate(el=>el.readOnly));
    await page.selectOption("#user-role","viewer");
    await page.selectOption("#user-scope","all");
    await snap("edit-user");
    await page.click("#user-save");
    await page.waitForFunction(()=>document.querySelector("#user-list").textContent.includes("全部仓库"));
    await expired(second);
    const third=await signIn(next);
    assert.ok(await member.isHidden("#new"));
    assert.ok(await member.isHidden("#scope-notice"));
    await member.click("#environment");
    await member.click("#logout");
    await expired(third);
    const fourth=await signIn(next);
    await member.click("#environment");
    await member.click("#logout-all");
    await member.click("#logout-all-confirm");
    await expired(fourth);
    const fifth=await signIn(next);
    assert.ok(!(await persisted(member,[code,password,next])));
    await page.setViewportSize({width:375,height:800});
    await page.click("#access-refresh");
    await page.waitForFunction(()=>document.querySelector("#user-list").textContent.includes("1 个有效会话"));
    await layout("#access");
    await snap("mobile-users");
    await page.click("[data-user-disable]");
    await page.click("#user-confirm");
    await page.waitForSelector("[data-user-status=disabled]");
    await expired(fifth);
    assert.equal(await page.locator("[data-user-edit]").count(),0);
    await page.click("[data-user-reset]");
    await page.click("#user-confirm");
    await page.waitForSelector("#user-dismiss:enabled");
    const fresh=await page.inputValue("#user-invite-code");
    assert.ok(fresh.startsWith("fp1_") && fresh!==code);
    await hideAccess(page);
    await restoreAccess(page,url,"users");
    await page.waitForSelector("[data-user-status=invited]");
    await page.click("#access-audit-tab");
    await page.waitForFunction(()=>document.querySelector("#access-audit").textContent.includes("重新邀请"));
    console.log("Invitation, activation, stale edits, scoped session, password, logout, revocation and audit verified");
  } finally {
    await member.close();
  }
};
