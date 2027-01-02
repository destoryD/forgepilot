"use strict";
(() => {
  const el=name=>document.getElementById("today-"+name);
  const panel=el("usage"),period=el("period");
  const number=n=>n.toLocaleString("zh-CN");
  const view=()=>period.value==="month"?"token_month":"token_today";
  const label=()=>period.value==="month"?"本月":"今日";
  const planningVisible=()=>accessRole==="admin" && !scopedAccess;
  let pending,cache,timer,lastRead=0;

  function visible() {
    return state && stateTag && !document.hidden && !restoring && !$("login").open &&
      $("network").hidden && !$("task-workspace").hidden && document.documentElement.dataset.route==="tasks";
  }
  function clear(note="",failed=false) {
    el("charge").hidden=true;
    el("cost").textContent="";
    el("split").hidden=true;
    el("total").textContent="—";
    el("input").textContent=el("output").textContent="";
    el("note").textContent=note;
    el("note").toggleAttribute("data-warning",failed);
    el("retry").hidden=!failed;
  }
  function discard() {
    clearTimeout(timer);
    pending?.abort();
    pending=cache=undefined;
    lastRead=0;
  }
  function close() {
    discard();
    period.value="today";
    panel.hidden=true;
    clear();
  }
  function paint(data) {
    const month=period.value==="month";
    if(data?.view!==view() || data.mode!=="live" || data.mode!==state.mode ||
      !/^\d{4}-\d{2}-\d{2}$/.test(data.day) || data.day!==state.day ||
      data.planning!==planningVisible() || typeof data.partial!=="boolean") throw new Error();
    const {calls,missing,estimated,archived,input,output,partial,planning}=data;
    const total=input+output,recorded=calls-missing;
    if([calls,missing,estimated,archived,input,output,total].some(n=>!Number.isSafeInteger(n)||n<0) ||
       missing>calls || estimated>calls || archived>calls || recorded>total || !recorded && total) throw new Error();
    const parts=[];
    if(month) {
      if(data.from!==data.day.slice(0,7)+"-01" || !Number.isFinite(data.cost_usd) ||
         data.cost_usd<0 || !calls && data.cost_usd!==0) throw new Error();
      parts.push(data.from+" 至 "+data.day+" · UTC");
    }
    if(partial) parts.push("记录不完整");
    if(!calls) parts.push(partial?"暂无可核对的调用":label()+"暂无调用");
    else {
      parts.push(number(recorded)+" / "+number(calls)+" 次有用量");
      if(missing) parts.push(number(missing)+" 次未记录");
      if(estimated) parts.push(number(estimated)+" 次估算");
      if(archived) parts.push("含 "+number(archived)+" 次归档");
      if(month && missing) parts.push("费用含未记录用量的调用");
    }
    parts.push(planning?"含独立规划":"仅授权任务");
    clear(parts.join(" · "));
    el("note").toggleAttribute("data-warning",Boolean(partial||missing||estimated));
    if(month) {
      el("cost").textContent=!calls && partial?"—":window.ForgeReportData.usd(data.cost_usd,calls);
      el("charge").hidden=false;
    }
    if(recorded || !calls && !partial) {
      el("total").textContent=number(total);
      el("input").textContent=number(input);
      el("output").textContent=number(output);
      el("split").hidden=false;
    }
  }
  async function load() {
    if(!visible() || pending) return;
    const controller=pending=new AbortController(),requested=stateTag;
    lastRead=Date.now();
    try {
      const next=await resource("state?view="+view(),undefined,controller.signal,cache);
      if(controller!==pending || !visible()) return;
      // Do not mix a newer ledger with an older task board, even for a
      // conditional response. A later board refresh will reconcile them.
      if(!next.etag || next.tag!==stateTag) throw new Error();
      paint(next.data);
      cache=next;
    } catch {
      if(controller===pending && visible() && requested===stateTag) {
        cache=undefined;
        clear(label()+"用量暂不可用",true);
      }
    } finally {
      if(controller===pending) {
        pending=undefined;
        if(requested!==stateTag && cache?.tag!==stateTag) sync();
      }
    }
  }
  function sync(force=false) {
    clearTimeout(timer);
    if(!visible()) return close();
    panel.hidden=false;
    el("link").textContent=period.value==="month"?"本月趋势":"查看用量";
    if(state.mode==="demo") {
      discard();
      return clear("演示环境的模拟调用不计入用量");
    }
    if(!cache || cache.tag!==stateTag || cache.data.view!==view() ||
       cache.data.day!==state.day || cache.data.planning!==planningVisible()) {
      cache=undefined;
      clear("正在核对"+label()+"用量…");
    }
    if(pending) return;
    // Coalesce bursts of task events. Unchanged summaries can revalidate
    // the small view periodically without scanning every call on every tick.
    const elapsed=Date.now()-lastRead;
    if(!force && cache && elapsed>=0 && elapsed<12000) return;
    if(force || elapsed<0 || elapsed>=1500) load();
    else timer=setTimeout(load,1500-elapsed);
  }
  period.value="today";
  period.onchange=()=>{discard();sync(true);};
  el("open").onclick=()=>window.ForgeNavigation.open("tokens",period.value);
  el("retry").onclick=()=>sync(true);
  window.addEventListener("forgepilot:route",()=>sync());
  window.addEventListener("forgepilot:logout",close);
  window.addEventListener("pagehide",close);
  document.addEventListener("visibilitychange",()=>{if(document.hidden) close();});
  window.ForgeToday={sync};
  if(state) sync();
})();
