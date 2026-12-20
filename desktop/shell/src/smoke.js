(async () => {
  if (window.__arbeternSmoke) return;
  window.__arbeternSmoke = true;
  const out = {};
  const wait = ms => new Promise(resolve => setTimeout(resolve, ms));
  const step = async (name, fn) => {
    try { out[name] = await fn(); } catch (e) { out[name] = { error: String((e && e.message) || e) }; }
  };
  const within = (ms, promise) => Promise.race([promise, wait(ms).then(() => ({ timeout_ms: ms }))]);
  const frame = topic => new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('no frame within 8 s')), 8000);
    const off = window.arbetern.desktop.subscribe(topic, 0, f => {
      if (f.event === 'status') return;
      clearTimeout(timer);
      Promise.resolve().then(off);
      resolve(f);
    });
  });
  const invoke = (command, args) => {
    const internals = window.__TAURI_INTERNALS__;
    if (!internals || typeof internals.invoke !== 'function') return { absent: true };
    return within(4000, internals.invoke(command, args || {}).then(value => ({ resolved: value }), e => ({ rejected: String((e && e.message) || e) })));
  };

  for (let i = 0; i < 60 && !document.querySelector('.nav-item.active'); i++) await wait(100);

  const focusedId = () => (document.activeElement && document.activeElement.id) || null;
  await step('ask_focus', async () => {
    for (let i = 0; i < 50 && focusedId() !== 'composer-text'; i++) await wait(100);
    const focused = focusedId();
    await wait(700);
    return { path: location.pathname, focused, still_focused: focusedId() === 'composer-text' };
  });
  await step('location', () => location.href);
  await step('title', () => document.title);
  await step('nav_items', () => document.querySelectorAll('.nav-item').length);
  await step('page_rendered', () => (document.querySelector('.page-title') || {}).textContent || null);
  await step('shell', () => document.documentElement.dataset.shell || null);
  await step('theme', () => document.documentElement.dataset.theme || null);
  await step('get', async () => {
    const r = await fetch('/api/echo?kind=get&n=1');
    return { status: r.status, content_type: r.headers.get('content-type'), body: await r.json() };
  });
  await step('post', async () => {
    const r = await fetch('/api/echo?kind=post', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ hello: 'wörld', n: 42 }) });
    return { status: r.status, body: await r.json() };
  });
  await step('put', async () => {
    const r = await fetch('/api/echo', { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ list: [1, 2, 3] }) });
    return { status: r.status, body: await r.json() };
  });
  await step('delete', async () => {
    const r = await fetch('/api/echo/thing', { method: 'DELETE' });
    return { status: r.status, body: await r.json() };
  });
  await step('outside_origin', async () => {
    const r = await fetch('/elsewhere');
    return { status: r.status };
  });
  await step('local_storage', () => {
    localStorage.setItem('arbetern-smoke', 'kept');
    const value = localStorage.getItem('arbetern-smoke');
    localStorage.removeItem('arbetern-smoke');
    return value;
  });
  await step('bridge', () => ({ version: window.arbetern.desktop.version, members: Object.keys(window.arbetern.desktop).sort() }));
  await step('info', () => window.arbetern.desktop.info());
  await step('subscribe_session', () => frame('session:arb_00000000000000000000000000000001'));
  await step('subscribe_me', () => frame('me'));
  await step('stream_status', async () => {
    const { openStream } = await import('/ui/js/lib/live.js');
    const statuses = [];
    const events = [];
    let stream = null;
    await within(8000, new Promise(resolve => {
      stream = openStream('/api/sessions/arb_00000000000000000000000000000002/stream', {
        onFrame: f => {
          events.push(f.event === 'events' ? 'events ' + f.data.events.map(e => e.seq).join(',') : f.event);
          if (f.event === 'events' && statuses.includes('retrying')) resolve();
        },
        onStatus: s => statuses.push(s),
      });
    }));
    if (stream) stream.close();
    return { statuses, events };
  });
  await step('copy', async () => { await window.arbetern.desktop.copy('arbetern smoke ' + location.host); return 'resolved'; });
  await step('csp', async () => {
    const r = await fetch(location.pathname);
    window.__arbeternSmokeInline = false;
    const s = document.createElement('script');
    s.textContent = 'window.__arbeternSmokeInline = true;';
    document.head.appendChild(s);
    s.remove();
    return { header: r.headers.get('content-security-policy'), inline_script_ran: window.__arbeternSmokeInline === true };
  });
  await step('asset_twice', async () => {
    const first = await fetch('/ui/app.css');
    const a = (await first.text()).length;
    const second = await fetch('/ui/app.css');
    const b = (await second.text()).length;
    return { first: first.status, second: second.status, same_length: a === b && a > 1000 };
  });
  await step('stream_not_proxied', async () => (await fetch('/api/me/stream')).status);
  await step('open_external', async () => {
    window.arbetern.desktop.openExternal('https://example.com/from-bridge');
    const refused = await fetch('/__desktop/open-external', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ url: 'file:///etc/hosts' }) });
    return { other_scheme_status: refused.status };
  });
  await step('open_window', async () => {
    const bad = await fetch('/__desktop/open-window', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ path: '//example.com/ui/' }) });
    window.arbetern.desktop.openWindow('/ui/session/arb_00000000000000000000000000000001?window=session');
    return { outside_console_status: bad.status };
  });
  await step('navigation_guard', async () => {
    const before = location.href;
    window.open('https://example.com/new-window');
    const a = document.createElement('a');
    a.href = 'arbetern-console://other.example.com/ui/';
    document.body.appendChild(a);
    a.click();
    a.remove();
    await wait(300);
    location.assign('https://example.com/top-level');
    await wait(600);
    return { stayed: location.href === before, still_alive: document.querySelectorAll('.nav-item').length };
  });
  await step('tauri_global', () => typeof window.__TAURI__);
  await step('ipc_app_command', () => invoke('connect_state'));
  await step('ipc_core_command', () => invoke('plugin:app|version'));
  await step('ipc_plugin_command', () => invoke('plugin:opener|open_url', { url: 'https://example.com/' }));
  await step('ipc_clipboard_command', () => invoke('plugin:clipboard-manager|read_text'));

  await fetch('/__desktop/smoke', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(out) });
})();
