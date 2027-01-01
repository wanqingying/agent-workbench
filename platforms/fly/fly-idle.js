(() => {
  const key = 'fly-return';
  if (location.pathname === '/fly-idle.html') {
    document.querySelector('button').onclick = () => {
      const url = new URL(sessionStorage.getItem(key) || '/', location.origin);
      location.replace(url.origin === location.origin ? url.href : '/');
    };
    return;
  }
  const timeout = IDLE_MS;
  let timer, last = 0, input = Date.now(), pending = false, authenticated = false;
  function pause() {
    if (!authenticated) return;
    sessionStorage.setItem(key, location.href);
    location.replace('/fly-idle.html');
  }
  async function activity(event, noticeOnly = false) {
    if (event && !event.isTrusted) return;
    const now = Date.now();
    if (!noticeOnly) {
      input = now;
      clearTimeout(timer);
      timer = setTimeout(pause, timeout);
    }
    if (pending || now - last < (authenticated ? 10000 : 1000)) return;
    pending = true;
    last = now;
    try {
      const res = await fetch(noticeOnly ? '/fly-activity?notice=1' : '/fly-activity', {
        method: 'POST', headers: {'X-Fly-Activity': '1'}, cache: 'no-store'
      });
      if (!res.ok) return;
      authenticated = true;
      const {state, at, sent} = await res.json();
      const labels = {
        warning: '任务数据库读取异常，自动关机可能中断 AI 任务。',
        stopping: '上次关机时无法读取任务数据库，请检查 AI 任务是否完成。',
        recovered: '任务数据库读取已恢复。',
        waiting: '有待处理的审批或问答。仍在执行的会话将继续保活，请返回会话处理。',
        expired: '上次关机时仍有待处理的交互，请检查会话。'
      };
      if (!Object.hasOwn(labels, state) || !Number.isFinite(at) ||
          localStorage.getItem('fly-notice') === String(at)) return;
      document.getElementById('fly-notice')?.remove();
      const box = document.createElement('aside');
      box.id = 'fly-notice';
      box.setAttribute('role', 'alert');
      box.style.cssText = 'position:fixed;top:1rem;left:50%;transform:translateX(-50%);z-index:2147483647;width:min(90vw,32rem);padding:1rem;background:#fff3cd;color:#422006;border-radius:.6rem;box-shadow:0 3px 15px #0003';
      box.textContent = `${new Date(at).toLocaleString()} · ${labels[state]}${sent === false ? ' 飞书未送达。' : ''}`;
      const dismiss = document.createElement('button');
      dismiss.textContent = '知道了';
      dismiss.style.cssText = 'display:block;margin-top:.5rem;text-decoration:underline';
      dismiss.onclick = () => { localStorage.setItem('fly-notice', String(at)); box.remove(); };
      box.append(dismiss);
      document.body.append(box);
    } catch { /* Retry only on user activity, never wake a stopped VM by polling. */ }
    finally { pending = false; }
  }
  setInterval(() => {
    if (authenticated && !document.hidden && Date.now() - input < timeout) activity(null, true);
  }, 20000);
  for (const type of ['pointerdown', 'keydown', 'wheel', 'touchstart', 'focus']) {
    window.addEventListener(type, activity, {passive: true});
  }
  // Login can complete without a full navigation.
  new PerformanceObserver(list => {
    if (!authenticated && list.getEntries().some(e => new URL(e.name).pathname === '/auth/session')) {
      setTimeout(activity, 1100);
    }
  }).observe({type: 'resource', buffered: true});
  activity();
})();
