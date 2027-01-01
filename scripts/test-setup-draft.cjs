"use strict";
const assert = require("node:assert/strict");
const fs = require("node:fs");

// Run on the disposable demo's Deployment tab, before the existing end-to-end
// configuration download. Stub only the local validation endpoint.
module.exports = async function setupDraft({page, url, snap}) {
  assert.equal(new URL(url).hostname, "127.0.0.1");
  assert.equal(new URL(page.url()).origin, url);
  const endpoint = url + "/api/config/validate";
  const name = '.setup-repo [name="name"]';
  const close = () => page.click("#setup-close");
  const escape = () => page.keyboard.press("Escape");
  const next = () => page.click("#setup-next");
  const guarded = () => page.evaluate(() => !dispatchEvent(new Event("beforeunload", {cancelable:true})));
  const gone = async () => {
    await page.waitForSelector("#setup-wizard", {state:"detached"});
    assert.equal(await guarded(), false, "wizard left a stale unload guard");
  };
  const open = async () => {
    await page.click("#pref-wizard");
    await page.waitForSelector(name);
    assert.equal(await page.inputValue(name), "");
    assert.equal(await guarded(), false, "untouched wizard asked to discard changes");
  };
  let accept = false, dialogs = 0, handled;
  const handle = d => {
    dialogs++;
    handled = accept ? d.accept() : d.dismiss();
    return handled;
  };
  const prompt = async (action, yes = false, type = "confirm") => {
    const before = dialogs;
    accept = yes;
    const [d] = await Promise.all([page.waitForEvent("dialog"), action()]);
    // The dialog event fires before the browser acknowledges the native
    // response. Wait for the renderer to resume before the next gesture.
    await handled;
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => resolve())));
    accept = false;
    assert.equal(d.type(), type);
    if (type === "confirm") assert.match(d.message(), /尚未导出.*放弃/);
    assert.equal(dialogs, before + 1, "duplicate wizard confirmation");
  };
  let validation = "failed", validated, requests = 0;
  const intercept = async route => {
    assert.equal(route.request().method(), "POST");
    requests++;
    validated = route.request().postDataJSON();
    if (validation === "failed") return route.fulfill({status:409, json:{error:"本地校验未通过"}});
    if (validation === "forbidden") return route.fulfill({status:403, json:{error:"权限已失效"}});
    if (validation === "changed") {
      // A delayed editor import can finish after a validation has started.
      await page.locator("#setup-issue_label").evaluate(el => { el.value += "-changed"; });
    }
    return route.fulfill({json:{message:"校验通过"}});
  };
  const install = async local => {
    const flags = local ? "--prebuilt --secrets" : "--secrets";
    assert.equal(await page.getAttribute("#setup-build","aria-pressed"),String(!local));
    assert.equal(await page.getAttribute("#setup-prebuilt","aria-pressed"),String(local));
    for (const action of ["doctor","up","upgrade"]) {
      assert.equal(await page.textContent("#setup-"+action),"sh scripts/deploy.sh live "+action+" "+flags);
    }
    assert.equal(await page.textContent("#setup-reload"),"sh scripts/deploy.sh live reload --secrets");
    assert.match(await page.textContent("#setup-upgrade-hint"),local ? /原项目名.*预检并切换/ : /发布版本.*构建并预检/);
    const [status,health,ready,...extra] = (await page.textContent("#setup-verify")).split("\n");
    assert.equal(status,"sh scripts/deploy.sh live status --secrets");
    assert.deepEqual(extra,[]);
    for (const [line,path] of [[health,"healthz"],[ready,"readyz"]]) {
      assert.equal(line,"curl -q --noproxy '*' -fsS -w 'HTTP %{http_code}\\n' http://127.0.0.1:8080/"+path);
    }
    const hint = await page.innerText("#setup-source-hint");
    if (local) {
      assert.match(hint,/!reset/);
      assert.match(hint,/已有部署沿用原项目名.*新装示例标签/);
      assert.match(hint,/fp-prod-forgepilot:latest.*fp-prod-runner:latest/);
      assert.match(hint,/不会构建或拉取服务镜像/);
      assert.doesNotMatch(await page.innerText(".setup-guide"),/docker pull/);
    } else assert.match(hint,/BuildKit/);
  };
  const configure = async () => {
    await page.fill(name, "demo/draft");
    await page.fill('.setup-repo [name="paths"]', "src/");
    await next();
    await page.fill("#setup-model_endpoint", "https://model.invalid/v1");
    await page.fill("#setup-model", "draft-model");
    await page.fill("#setup-input_per_million_usd", "1");
    await page.fill("#setup-output_per_million_usd", "2");
    await next();
    await page.waitForSelector("#setup-require_approval");
  };
  page.on("dialog", handle);
  await page.route(endpoint, intercept);
  // Keep the local dashboard's background polling independent of this check.
  const external = target => /^https?:$/.test(target.protocol) && target.origin !== url;
  let externalRequests = 0;
  const blockExternal = route => {
    externalRequests++;
    return route.abort();
  };
  await page.route(external, blockExternal);
  try {
    const maintenance=async selector=>{
      await page.locator(selector+" > summary").press("Enter");
      const guide=page.locator(selector);
      const text=await guide.innerText();
      assert.match(text,/原项目名.*\.env.*COMPOSE_PROJECT_NAME.*终端导出的同名变量优先/);
      assert.match(text,/暂停调度.*等待.*备份/);
      assert.match(text,/保留原容器运行.*未挂载密钥目录.*省略 --secrets/);
      assert.match(text,/离线升级.*同版本的脚本和 Compose 文件.*控制服务和执行器.*原项目名/);
      assert.match(text,/upgrade --prebuilt --secrets/);
      assert.match(text,/reload --secrets/);
      assert.match(text,/回滚成功后，服务已启动/);
      assert.match(text,/doctor --prebuilt.*up --prebuilt.*reload.*沿用回滚镜像.*普通 up.*当前源码/);
      assert.match(text,/doctor --prebuilt 只预检回滚镜像.*项目标签.*upgrade --prebuilt/);
      assert.match(text,/已停止的容器.*up --prebuilt 会拒绝启动.*容器已移除.*调度已暂停/);
      assert.match(text,/只停了服务.*原 Compose 配置执行 start/);
      assert.ok(await guide.evaluate(el=>el.scrollWidth<=el.clientWidth+1),selector+" overflow");
      await guide.evaluate(el=>el.scrollIntoView({block:el.id==="setup-maintenance"?"start":"center"}));
    };
    await maintenance("#pref-maintenance");
    await snap("deployment-maintenance");
    await page.click("#pref-maintenance > summary");
    assert.equal(await guarded(),false);
    await open();
    await page.click("#setup-add-repo");
    assert.equal(await guarded(), true);
    await page.locator(".setup-repo .setup-remove").last().click();
    await page.fill(name, "partial");
    await page.fill(name, "");
    assert.equal(await guarded(), false, "reverted inputs were treated as edits");
    await escape();
    await gone();
    assert.equal(dialogs, 0);

    await open();
    await page.fill(name, "incomplete");
    await prompt(escape);
    assert.equal(await page.inputValue(name), "incomplete");
    assert.equal(await guarded(), true, "escape dismissal lost the draft");
    await page.hover("#setup-close");
    await prompt(close);
    // Keep the draft and ensure Chromium has observed a gesture in this
    // document after two dismissed confirmations, before requesting reload.
    await page.click(name);
    assert.equal(await guarded(), true, "dirty wizard lost its unload guard");
    assert.equal(await page.evaluate(() => navigator.userActivation.hasBeenActive), true);
    await prompt(() => page.evaluate(() => location.reload()), false, "beforeunload");
    assert.equal(await page.inputValue(name), "incomplete");
    await configure();
    await page.click("#setup-back");
    assert.equal(await page.inputValue("#setup-model"), "draft-model");
    await page.click("#setup-wizard nav button:first-child");
    assert.equal(await page.inputValue(name), "demo/draft");
    const budget=page.locator('.setup-repo [name="repo_budget"]');
    assert.equal(await budget.inputValue(),"");
    for(const raw of ["-1e-999","1e-324"]) {
      await budget.fill(raw);
      await next();
      assert.ok(await budget.evaluate(el=>el===document.activeElement));
      assert.equal(await budget.getAttribute("aria-invalid"),"true");
      // Chromium may reject a negative literal at the native min=0 check.
      const message=await page.innerText("#setup-error");
      assert.match(message,/仓库每日预算/);
      if (!raw.startsWith("-")) assert.match(message,/过小.*共享全局预算/);
      assert.equal(requests,0);
    }
    const originalSize=page.viewportSize();
    try {
      for (const width of [1360,320]) {
        await page.setViewportSize({width,height:width===320?640:880});
        await budget.fill("1e-324");
        await next();
        assert.ok(await budget.evaluate(el=>{
          const box=el.getBoundingClientRect(), body=el.closest(".body").getBoundingClientRect();
          return el===document.activeElement && box.top>=body.top && box.bottom<=body.bottom &&
            box.bottom<=document.getElementById("setup-error").getBoundingClientRect().top;
        }),"budget input obscured at "+width);
        await snap((width===320?"mobile-":"")+"setup-repo-budget-input");
      }
    } finally { await page.setViewportSize(originalSize); }
    await budget.fill("0.00e-999");
    assert.equal(await budget.getAttribute("aria-invalid"),null);
    await next();
    const invalidPrice=async (input,raw,expected)=>{
      await input.fill(raw);
      await next();
      assert.equal(await input.getAttribute("aria-invalid"),"true");
      assert.ok(await input.evaluate(el=>el===document.activeElement));
      assert.match(await page.innerText("#setup-error"),expected);
      assert.equal(requests,0,"invalid price reached the server");
    };
    for (const id of ["input_per_million_usd","output_per_million_usd"]) {
      const input=page.locator("#setup-"+id);
      const previous=await input.inputValue();
      await invalidPrice(input,"1e-999",/单价.*过小.*读作 0/);
      await input.fill(previous);
    }
    await page.click("#setup-agents-panel > summary");
    const main=page.locator('#setup-agents [data-role="main"]');
    await main.locator(".ag-advanced summary").click();
    const rate=main.locator('[data-key="output_per_million_usd"]');
    await invalidPrice(rate,"1e-324",/输出单价过小/);
    await rate.fill("0e-999");
    await page.click("#setup-routes-panel > summary");
    const route=page.locator("#setup-routes");
    const rules=literal=>'{"schema":"forgepilot.model_routes.v1","model_routes":[{"source":"manual",'+
      '"main":{"model":"pilot-writer","cache\\u005fread_per_million_usd":'+literal+'}}]}';
    await invalidPrice(route,rules("1e-999"),/金额过小/);
    await invalidPrice(route,rules("null"),/单价须为/);
    await route.fill(rules("0e-999"));
    await next();
    await next();
    await page.waitForSelector("#setup-error:not([hidden])");
    assert.match(await page.innerText("#setup-error"), /本地校验未通过/);
    assert.equal(await guarded(), true);
    validation = "changed";
    await next();
    await page.waitForFunction(() => document.querySelector("#setup-error")?.textContent.includes("校验期间配置已变化"));
    assert.equal(await page.isVisible("#setup-preview"), false);
    validation = "ok";
    await next();
    await page.waitForSelector("#setup-preview");
    assert.equal(await guarded(), true, "preview discarded the draft guard");
    const checked = requests, json = await page.textContent("#setup-preview");
    assert.deepEqual(JSON.parse(json),validated);
    assert.ok(!Object.hasOwn(validated.repositories[0],"daily_usd"),"explicit zero must inherit the global budget");
    assert.equal(validated.agents.main.output_per_million_usd,0);
    assert.equal(validated.model_routes[0].main.cache_read_per_million_usd,0);
    console.log("Setup price input and imported route prices validated before preview");
    assert.doesNotMatch(json,/prebuilt|COMPOSE_PROJECT_NAME|FORGEPILOT_PORT|fp-prod/);
    assert.match(await page.innerText("#setup-new-project"),/仅全新安装.*COMPOSE_PROJECT_NAME=.*FORGEPILOT_PORT=/);
    assert.match(await page.innerText("#setup-new-project"),/终端导出的同名变量优先/);
    assert.match(await page.innerText("#setup-secrets"),/dashboard-token.*至少 24 个随机可打印 ASCII 字符.*首尾不能有空格/);
    assert.match(await page.innerText("#setup-model-secret"),/无需密钥且未配置默认备用密钥.*移除 FORGEPILOT_MODEL_KEY 和 FORGEPILOT_MODEL_KEY_FILE.*省略/);
    assert.match(await page.textContent("#setup-env"),/^FORGEPILOT_MODEL_KEY_FILE=\/run\/secrets\/forgepilot\/model-key$/m);
    assert.doesNotMatch(await page.textContent("#setup-env"),/COMPOSE_PROJECT_NAME|FORGEPILOT_PORT/);
    assert.equal(await page.textContent("#setup-prepare"),validated.repositories[0].test_image);
    await install(false);
    assert.equal(await page.isHidden("#setup-upgrade"),true);
    await page.locator("#setup-install").evaluate(el=>el.scrollIntoView({block:"start"}));
    await snap("setup-build");
    const viewport=page.viewportSize();
    const version = "#setup-ghcr-version";
    const stable = "1.93.0", preview = "1.97.0-preview-b688a5c01f5d";
    const pull = "docker pull ghcr.io/destoryd/forgepilot-server:1.93.0 &&\n"+
      "docker pull ghcr.io/destoryd/forgepilot-runner:1.93.0";
    const tag = `(
  server=$(docker image inspect -f '{{.Id}}' ghcr.io/destoryd/forgepilot-server:1.93.0) || exit 1
  runner=$(docker image inspect -f '{{.Id}}' ghcr.io/destoryd/forgepilot-runner:1.93.0) || exit 1
  [ -n "$server" ] && [ -n "$runner" ] || exit 1
  for target in fp-prod-forgepilot:latest fp-prod-runner:latest; do
    present=$(docker image ls -q "$target") || exit 1
    if [ -n "$present" ]; then
      echo "标签已占用，停止新装 $target" >&2
      exit 1
    fi
  done
  docker image tag "$server" fp-prod-forgepilot:latest &&
  docker image tag "$runner" fp-prod-runner:latest
)`;
    const checkGHCR = async (imageTag, expectedJSON = json, expectedRequests = checked) => {
      const valid = !!imageTag;
      const commands = [pull,tag].map(command=>valid ? command.replaceAll(stable,imageTag) : "");
      for (const id of ["ghcr","build","prebuilt"]) {
        assert.equal(await page.getAttribute("#setup-"+id,"aria-pressed"),String(id==="ghcr"));
      }
      assert.equal(await page.isVisible("#setup-ghcr-commands"),valid);
      assert.equal(await page.textContent("#setup-ghcr-pull"),commands[0]);
      assert.equal(await page.textContent("#setup-ghcr-tag"),commands[1]);
      if (valid) {
        assert.equal(await page.getAttribute(version,"aria-invalid"),null);
        const hint = await page.innerText("#setup-ghcr-hint");
        if (imageTag===preview) assert.match(hint,/预览.*b688a5c01f5d.*生产环境.*正式版/);
        else assert.doesNotMatch(hint,/预览|b688a5c01f5d/);
      }
      for (const id of ["doctor","up","upgrade"]) {
        assert.equal(await page.textContent("#setup-"+id),valid ? "sh scripts/deploy.sh live "+id+" --prebuilt --secrets" : "");
      }
      assert.equal(await page.textContent("#setup-preview"),expectedJSON);
      assert.equal(requests,expectedRequests,"deployment version triggered revalidation");
      assert.equal(externalRequests,0,"deployment guide contacted an external service");
      return commands;
    };
    await page.locator("#setup-ghcr").press("Enter");
    assert.equal(await page.inputValue(version),"");
    await checkGHCR("");
    await page.fill(version,"v1.93.0");
    await checkGHCR(stable);
    await page.locator("#setup-ghcr-panel").evaluate(el=>el.scrollIntoView({block:"center"}));
    await snap("setup-ghcr");
    // Capture writes inside the test page only. Never touch the host clipboard.
    await page.evaluate(() => {
      const prior=Object.getOwnPropertyDescriptor(navigator,"clipboard");
      window.releaseCopies=[];
      window.restoreClipboard=()=>{
        if (prior) Object.defineProperty(navigator,"clipboard",prior);
        else delete navigator.clipboard;
        delete window.releaseCopies;
        delete window.restoreClipboard;
      };
      Object.defineProperty(navigator,"clipboard",{configurable:true,value:{writeText:async text=>{
        if(window.releaseCopies.length===2) throw new Error("not available");
        window.releaseCopies.push(text);
      }}});
    });
    const checkCopies = async imageTag => {
      const expected = await checkGHCR(imageTag);
      await page.click("#setup-copy-pull");
      assert.equal(await page.textContent("#setup-copy-status:has(+ #setup-ghcr-pull)"),"已复制拉取命令。");
      await page.click("#setup-copy-tag");
      assert.equal(await page.textContent("#setup-copy-status:has(+ #setup-ghcr-tag)"),"已复制新装标签命令。");
      assert.deepEqual(await page.evaluate(()=>window.releaseCopies),expected);
      await page.click("#setup-copy-pull");
      await page.waitForFunction(()=>document.querySelector("#setup-copy-status").textContent.includes("手动复制"));
      assert.equal(await page.evaluate(()=>getSelection().toString()),expected[0]);
      await page.evaluate(()=>{window.releaseCopies.length=0;});
    };
    try {
      await checkCopies(stable);
      await page.fill(version,preview);
      assert.equal(await page.textContent("#setup-copy-status"),"");
      await page.locator("#setup-ghcr-panel").evaluate(el=>el.scrollIntoView({block:"start"}));
      await snap("setup-ghcr-preview");
      await checkCopies(preview);
    } finally { await page.evaluate(()=>window.restoreClipboard()); }
    for (const bad of [
      "latest","01.93.0","1.93","1.93.0-rc.1","v1.93.0 ","1.93.0\n","1.93.0 && extra","１.93.0","1".repeat(125)+".2.3",
      "v"+preview,"0"+preview,preview.slice(0,-1),preview+"a",preview.replace("b688","B688"),
      preview.replace("b688","g688"),preview+"\n",preview+"\nextra",preview+" && extra","1".repeat(104)+".2.3-preview-b688a5c01f5d"
    ]) {
      await page.fill(version,bad);
      await checkGHCR("");
      assert.equal(await page.getAttribute(version,"aria-invalid"),"true");
      assert.equal(await page.textContent("#setup-copy-status"),"");
    }
    const mobileLayout = async () => {
      for (const selector of ["#setup-wizard .body","#setup-install","#setup-ghcr-panel",version,"#setup-ghcr-hint","#setup-ghcr-pull","#setup-ghcr-tag"]) {
        assert.ok(await page.locator(selector).evaluate(el=>el.scrollWidth<=el.clientWidth+1),selector+" overflow");
      }
      assert.ok(await page.locator("#setup-ghcr-tag").evaluate(el=>el.scrollHeight<=el.clientHeight+1));
    };
    await page.fill(version,stable);
    await checkGHCR(stable);
    try {
      await page.setViewportSize({width:320,height:640});
      await page.locator("#setup-ghcr-commands").evaluate(el=>el.scrollIntoView({block:"start"}));
      await mobileLayout();
      await snap("mobile-setup-ghcr");
      await page.locator("#setup-ghcr-tag").evaluate(el=>el.scrollIntoView({block:"end"}));
      await snap("mobile-setup-ghcr-labels");
      await page.fill(version,preview);
      await checkGHCR(preview);
      await mobileLayout();
      await page.locator("#setup-ghcr-panel").evaluate(el=>el.scrollIntoView({block:"start"}));
      await snap("mobile-setup-ghcr-preview");
      await page.locator("#setup-prebuilt").press("Enter");
      assert.equal(await page.isVisible("#setup-ghcr-panel"),false);
      assert.equal(await page.textContent("#setup-ghcr-pull"),"");
      assert.equal(await page.textContent("#setup-ghcr-tag"),"");
      await install(true);
      await maintenance("#setup-maintenance");
      const heading=page.locator("#setup-maintenance > summary");
      const bounds=await page.locator("#setup-wizard .body").boundingBox();
      const title=await heading.boundingBox();
      assert.ok(title.y>=bounds.y-1 && title.y+title.height<=bounds.y+bounds.height+1,"maintenance heading clipped");
      await snap("mobile-setup-maintenance");
      await page.locator("#setup-maintenance").evaluate(el=>el.scrollIntoView({block:"end"}));
      await snap("mobile-setup-maintenance-end");
      for (const selector of ["#setup-wizard .body","#setup-install",".setup-guide","#setup-verify"]) {
        assert.ok(await page.locator(selector).evaluate(el=>el.scrollWidth<=el.clientWidth+1),selector+" overflow");
      }
      await page.click("#setup-maintenance > summary");
      await page.locator("#setup-doctor").scrollIntoViewIfNeeded();
      await snap("mobile-setup-prebuilt");
    } finally { await page.setViewportSize(viewport); }
    await page.click("#setup-ghcr");
    assert.equal(await page.inputValue(version),preview);
    await checkGHCR(preview);
    assert.equal(await page.textContent("#setup-preview"),json);
    assert.equal(await guarded(),true);
    await prompt(close);
    const [file] = await Promise.all([page.waitForEvent("download"), next()]);
    assert.equal(file.suggestedFilename(), "config.json");
    assert.equal(fs.readFileSync(await file.path(),"utf8"),json+"\n");
    await file.delete();
    assert.equal(await guarded(), false, "exported version still prompts");
    await page.click("#setup-build");
    await install(false);
    assert.equal(requests,checked,"switching installation guidance requested revalidation");
    assert.equal(await guarded(),false,"installation choice changed the deployment draft");
    await page.click("#setup-ghcr");
    await checkGHCR(preview);
    await page.fill(version,stable);
    await checkGHCR(stable);
    assert.equal(await guarded(),false,"GHCR selection changed exported configuration");
    await page.click("#setup-back");
    for (const key of ["preview","prepare","env","provider-files","doctor","up","upgrade-hint","upgrade","ghcr-pull","ghcr-tag","copy-status"]) {
      assert.equal(await page.textContent("#setup-"+key), "");
    }
    await page.click("#setup-workflow-panel > summary");
    const field = '#setup-workflow [data-work="branch_group"]';
    const original = await page.inputValue(field);
    await page.fill(field, "new-draft");
    assert.equal(await guarded(), true, "embedded editor ignored");
    await next();
    await page.waitForSelector("#setup-preview");
    assert.equal(requests,checked+1);
    assert.deepEqual(JSON.parse(await page.textContent("#setup-preview")),validated);
    assert.match(await page.textContent("#setup-preview"), /"branch_group":\s*"new-draft"/);
    await checkGHCR(stable,JSON.stringify(validated,null,2),checked+1);
    assert.equal(await guarded(), true);
    await page.click("#setup-back");
    await page.fill(field, original);
    assert.equal(await guarded(), false);
    await page.click("#setup-wizard nav button:first-child");
    await page.selectOption("#setup-auth", "token");
    await close();
    await gone();
    assert.equal(dialogs, 4, "step changes, deployment guide or download prompted");

    await open();
    await page.fill(name, "discard-me");
    await prompt(escape, true);
    await gone();
    await open();
    await configure();
    validation = "forbidden";
    await next();
    await gone();
    await open();
    await page.fill(name, "previous-session");
    await page.evaluate(() => {
      document.getElementById("setup-wizard").append(document.getElementById("toast"));
      dispatchEvent(new Event("forgepilot:logout"));
    });
    await gone();
    assert.equal(await page.locator("body > #toast").count(), 1);
    assert.equal(dialogs, 5, "revocation or logout asked for confirmation");
  } finally {
    page.off("dialog", handle);
    await page.unroute(external, blockExternal);
    await page.unroute(endpoint, intercept);
  }
  // Restore the parent demo with its existing test login and saved settings.
  await page.reload();
  await page.click('#nav-panel [data-nav="deploy"]');
  await page.waitForSelector("#pref-wizard");
  assert.equal(await guarded(), false);
  console.log("Setup wizard draft, download, stale validation and session cleanup verified");
};
