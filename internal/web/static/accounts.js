"use strict";
(() => {
  const by=id=>document.getElementById(id);
  const login=by("login"), password=by("password-dialog");
  const forms={token:by("login-form"),account:by("login-account-form"),activate:by("login-activate-form")};
  function message(id,value="") {
    const node=by(id);
    node.textContent=value;
    node.hidden=!value;
  }
  function notice(text="",bad=false) {
    message("login-error",bad?text:"");
    message("login-message",bad?"":text);
  }
  function clearInputs(parent) {
    for (const el of parent.querySelectorAll("input")) el.value="";
  }
  function checkPassword(value,confirmation) {
    const length=Array.from(value).length;
    if (length<15 || length>128) return "密码长度须为 15 至 128 个字符。";
    if (value!==confirmation) return "两次输入的密码不一致。";
    return "";
  }

  // Login and activation are public endpoints. Never forward a dashboard
  // credential, treat a rejected password as a session expiry, or retry a POST.
  async function anonymous(path,body) {
    const res=await fetch("/api/auth/"+path,{
      method:"POST",credentials:"omit",cache:"no-store",redirect:"error",
      headers:{Accept:"application/json","Content-Type":"application/json"},
      signal:AbortSignal.timeout(30000),body:JSON.stringify(body)
    });
    const data=await res.json().catch(()=>null);
    if (!res.ok) {
      if (res.status===429) throw new Error("请求过于频繁，请稍后再试。");
      if (res.status===401) throw new Error(path==="activate"?"邀请码无效或已过期，请联系管理员。":"用户名或密码不正确，或账户不可用。");
      throw new Error(data?.error || "请求失败，状态码 "+res.status);
    }
    if (!data || path==="login" && (typeof data.session!=="string" || !data.session))
      throw new Error("服务返回的登录信息不完整。");
    return data;
  }
  // A successful password check may be followed by a failed dashboard load.
  // Release an unused session without touching the active browser identity.
  async function release(value) {
    try {
      await fetch("/api/auth/logout",{method:"POST",credentials:"omit",cache:"no-store",redirect:"error",
        headers:{Authorization:"Bearer "+value,"Content-Type":"application/json"},
        body:JSON.stringify({all:false}),signal:AbortSignal.timeout(10000)});
    } catch { /* The server expiry still bounds an unreachable session. */ }
  }

  function mount({api,connect,lock}) {
    let epoch=0, active=false, pending=false, mode="token";
    function busy(value) {
      pending=value;
      for (const el of login.querySelectorAll("button,input")) el.disabled=value;
      for (const el of password.querySelectorAll("button,input")) el.disabled=value;
      for (const id of ["account-password-open","logout","logout-all","logout-all-confirm","logout-all-cancel"])
        by(id).disabled=value;
      for (const node of [login,password,by("account-session")]) node.setAttribute("aria-busy",String(value));
    }
    function select(name) {
      mode=name;
      clearInputs(login);
      notice();
      for (const [k,form] of Object.entries(forms)) {
        form.hidden=k!==mode;
        by("login-"+k+"-tab").setAttribute("aria-pressed",String(k===mode));
      }
      if (login.open) forms[mode].querySelector("input").focus();
    }
    function identity(who) {
      active=who?.session===true;
      by("account-username").textContent=active?who.username:"";
      by("account-session").hidden=!active;
      by("logout").textContent=active?"退出当前会话":"退出并清除令牌";
      by("logout-all-prompt").hidden=true;
    }
    function reset(text="",bad=false) {
      epoch++;
      const next=active || mode==="account" ? "account":"token";
      busy(false);
      clearInputs(password);
      message("password-error");
      identity(null);
      select(next);
      notice(text,bad);
    }

    async function submit(event) {
      event.preventDefault();
      if (pending || !login.open || event.target!==forms[mode]) return;
      const id=++epoch, kind=mode;
      let session="";
      if (kind==="activate") {
        const error=checkPassword(by("activate-password").value,by("activate-confirm").value);
        if (error) {notice(error,true);return;}
      }
      busy(true);
      notice(kind==="activate"?"正在激活账户…":"正在登录…");
      try {
        if (kind==="activate") {
          const request=anonymous("activate",{invite_code:by("activate-code").value.trim(),password:by("activate-password").value});
          clearInputs(login);
          await request;
          if (epoch!==id || !login.open) return;
          busy(false);
          select("account");
          notice("账户已激活。请使用管理员提供的用户名和刚设置的密码登录。");
          return;
        }
        if (kind==="account") {
          const request=anonymous("login",{username:by("login-username").value.trim(),password:by("login-password").value});
          by("login-password").value="";
          session=(await request).session;
          if (epoch!==id || !login.open) {void release(session);return;}
        }
        const credential=session || by("token").value.trim();
        by("token").value="";
        if (!credential) throw new Error("请填写访问令牌。");
        notice();
        const connected=await connect(credential);
        if (!connected && session) void release(session);
      } catch (err) {
        if (id===epoch && login.open) notice(err instanceof TypeError || err.name==="TimeoutError" ?
          kind==="activate"?"未能确认激活结果，请尝试登录或联系管理员。":"无法连接登录服务，请稍后重试。":err.message,true);
      } finally {
        if (id===epoch) {
          busy(false);
          if (login.open && kind==="account") by("login-password").focus();
        }
      }
    }
    for (const [name,form] of Object.entries(forms)) {
      form.onsubmit=submit;
      by("login-"+name+"-tab").onclick=()=>{if (!pending) select(name);};
    }
    login.oncancel=event=>event.preventDefault();
    login.onclose=()=>{if (!login.open) {clearInputs(login);notice();}};
    by("system").addEventListener("close",()=>{by("logout-all-prompt").hidden=true;});
    by("logout-all").onclick=()=>{
      if (!active || pending) return;
      by("logout-all-prompt").hidden=false;
      by("logout-all-cancel").focus();
    };
    by("logout-all-cancel").onclick=()=>{
      by("logout-all-prompt").hidden=true;
      by("logout-all").focus();
    };
    async function logout(all) {
      if (pending) return;
      if (!active) return lock();
      const id=++epoch;
      busy(true);
      try {
        await api("auth/logout",{all},AbortSignal.timeout(15000));
        if (epoch===id) lock(all?"已退出全部会话。":"已退出当前会话。");
      } catch {
        if (epoch===id) lock("本标签页的登录信息已清除，无法确认服务端是否已退出。请重新登录后退出全部会话。",true);
      }
    }
    by("logout").onclick=()=>logout(false);
    by("logout-all-confirm").onclick=()=>logout(true);

    by("account-password-open").onclick=()=>{
      if (!active || pending) return;
      by("logout-all-prompt").hidden=true;
      clearInputs(password);
      message("password-error");
      password.showModal();
    };
    password.oncancel=event=>{if (pending) event.preventDefault();};
    password.onclose=()=>{if (!password.open) {clearInputs(password);message("password-error");}};
    by("password-cancel").onclick=()=>password.close();
    by("password-form").onsubmit=async event=>{
      event.preventDefault();
      if (pending || !active || !password.open) return;
      const error=checkPassword(by("password-new").value,by("password-confirm").value);
      if (error) return message("password-error",error);
      const id=++epoch;
      busy(true);
      message("password-error");
      try {
        const request=api("auth/password",{current_password:by("password-current").value,password:by("password-new").value},
          AbortSignal.timeout(30000));
        clearInputs(password);
        await request;
        if (epoch===id) lock("密码已更新。请使用新密码重新登录。");
      } catch (err) {
        if (epoch===id) {
          busy(false);
          message("password-error",err.status ? err.message : "无法确认修改结果。若当前会话已失效，请使用新密码登录。");
          by("password-current").focus();
        }
      }
    };
    window.addEventListener("pagehide",()=>{clearInputs(login);clearInputs(password);});
    return {identity,reset};
  }
  window.ForgeAccounts={mount};
})();
