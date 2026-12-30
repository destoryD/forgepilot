"use strict";

// The drawer and the routed page share one renderer, one set of controls
// and a single active request. Native dialog close events arrive later.
function detailHost() {
  return document.getElementById("detail-body").parentElement;
}
(() => {
  const by = id => document.getElementById(id);
  const page = window.ForgePages.register(by("task-detail-page"));
  const drawer = by("detail"), body = by("detail-body"), actions = by("detail-actions");
  const expand = by("detail-page-open"), link = by("detail-page-link"), copy = by("detail-copy-link");
  function taskURL(id) {
    if (typeof id!=="string" || !/^[0-9a-f]{16}$/.test(id)) return "";
    return location.origin + location.pathname + "#/tasks/" + id;
  }
  function links(id) {
    const url = taskURL(id);
    expand.hidden = link.hidden = !url || page.open;
    copy.hidden = !url || !page.open;
    if (link.hidden) link.removeAttribute("href");
    else link.href = url;
  }
  function release(event) {
    const owner = event.currentTarget;
    if (owner.open || owner !== detailHost()) return;
    clearDetail();
    selected = undefined;
    if (owner === page) drawer.append(body,actions);
  }
  drawer.addEventListener("close",release);
  page.addEventListener("close",release);
  function open(id) {
    clearDetail();
    selected = id;
    page.append(body,actions);
    window.ForgePages.open(page);
    body.scrollTop = 0;
    showDetail();
    updateButtons();
  }
  function board() {
    window.ForgeNavigation.open("tasks");
  }
  by("task-page-back").onclick = board;
  expand.onclick = () => {
    if (!drawer.open || !detailReady() || !taskURL(selected)) return;
    const id = selected;
    drawer.close();
    window.ForgeNavigation.open("tasks/"+id);
  };
  copy.onclick = async () => {
    if (!page.open || !detailReady()) return;
    const id = selected, session = sessionID;
    const url = taskURL(id);
    if (!url) return;
    const current = () => page.open && session===sessionID && selected===id && detailReady();
    try {
      await navigator.clipboard.writeText(url);
      if (current()) notify("已复制任务链接，访问者仍需有仓库权限。");
    } catch {
      if (current()) {
        // HTTP-only deployments may not have Clipboard API access.
        let field = by("task-link-text");
        if (!field) {
          field=document.createElement("input");
          field.id="task-link-text";
          field.readOnly=true;
          field.setAttribute("aria-label","手动复制任务链接");
          body.prepend(field);
        }
        field.value=url;
        field.focus();
        field.select();
        notify("浏览器无法写入剪贴板，请手动复制选中的链接。");
      }
    }
  };
  // Keep one copy of the detail content for both hosts. A narrow page
  // places repository information just below the title.
  function arrange() {
    if (!page.open) return;
    const aside=document.createElement("aside");
    aside.className="task-facts";
    aside.setAttribute("aria-label","任务信息与工具");
    aside.append(body.querySelector(".meta"));
    const tools=body.querySelector(".task-tools");
    if (tools) aside.append(tools);
    const heading=body.querySelector("h3");
    (body.querySelector(":scope > .task-chips") || heading).after(aside);
    const content=document.createElement("div");
    content.className="task-content";
    while (aside.nextElementSibling) content.append(aside.nextElementSibling);
    body.append(content);
  }
  window.ForgeTaskPage = {open,links,board,arrange,taskURL};
})();
