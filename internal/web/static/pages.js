"use strict";
// Main workspace sections stay in document flow. Only short, transient
// interactions (a confirmation, task details, an editor) use native dialogs.
(() => {
  const by = id => document.getElementById(id);
  const host = by("page-workspace"), board = by("task-workspace");
  let current = null;
  const registered = new WeakSet();
  function register(node) {
    if (registered.has(node)) return node;
    if (node.tagName !== "SECTION") throw new Error("Pages require a section");
    registered.add(node);
    node.classList.add("workspace-page");
    node.tabIndex = -1;
    node.hidden = true;
    Object.defineProperty(node, "open", {get:()=>current===node});
    node.close = () => close(node);
    host.append(node);
    return node;
  }
  function open(node) {
    register(node);
    if (current === node) return;
    if (current) throw new Error("Leave the current page before opening another");
    current = node;
    board.hidden = true;
    host.hidden = node.hidden = false;
    node.setAttribute("open","");
    const back = node.querySelector(':scope > header :is([id$="-close"],[data-close])');
    if (back) {
      back.removeAttribute("autofocus");
      back.className = "plain page-back";
      back.textContent = "返回";
      back.setAttribute("aria-label","返回任务列表");
    }
    const heading = node.querySelector(":scope > header h2");
    if (heading) {
      heading.setAttribute("role","heading");
      heading.setAttribute("aria-level","1");
      heading.tabIndex=-1;
    }
    (heading || node).focus({preventScroll:true});
    window.scrollTo(0,0);
  }
  function close(node) {
    if (!node || current !== node) return;
    current = null;
    host.hidden = node.hidden = true;
    node.removeAttribute("open");
    board.hidden = false;
    node.dispatchEvent(new Event("close"));
    window.dispatchEvent(new CustomEvent("forgepilot:page-close",{detail:node}));
  }
  // A page can defer navigation for an unsaved-change confirmation. The
  // continuation is valid only while the same page is still active.
  function leave(then) {
    const page = current;
    if (!page) return then();
    if (page.beforeLeave) {
      page.beforeLeave(() => { if (current===page) then(); });
      return;
    }
    const cancel = new Event("cancel",{cancelable:true});
    const accepted = page.dispatchEvent(cancel);
    if (!current || accepted) then();
  }
  function reset() { close(current); }
  window.ForgePages = {register,open,leave,reset,get current(){return current;}};
  register(by("settings"));
  register(by("system"));
})();
