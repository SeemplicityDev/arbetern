(() => {
  if (window.__arbeternDesktop || location.protocol !== 'arbetern-console:') return;

  const handlers = new Map();
  let subscriptions = 0;
  let onNavigate = null;
  let waitingPath = null;

  async function call(name, body) {
    const init = body === undefined
      ? { cache: 'no-store' }
      : { method: 'POST', cache: 'no-store', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) };
    const response = await fetch('/__desktop/' + name, init);
    if (!response.ok) throw new Error('The desktop app refused "' + name + '" (' + response.status + ').');
    return response.status === 204 ? undefined : response.json();
  }
  const send = (name, body) => { call(name, body).catch(() => {}); };

  const desktop = Object.freeze({
    version: 1,
    info: () => call('info'),
    subscribe(topic, after, onFrame) {
      const seat = { topic: String(topic), id: ++subscriptions, fn: onFrame };
      let seats = handlers.get(seat.topic);
      if (!seats) handlers.set(seat.topic, seats = new Set());
      seats.add(seat);
      const from = Number(after);
      send('subscribe', { topic: seat.topic, after: Number.isFinite(from) ? Math.trunc(from) : 0, sub: seat.id });
      return () => {
        if (!seats.delete(seat) || seats.size) return undefined;
        if (handlers.get(seat.topic) === seats) handlers.delete(seat.topic);
        return call('unsubscribe', { topic: seat.topic, sub: seat.id }).catch(() => {});
      };
    },
    viewing: session => send('viewing', { session: session || null }),
    theme: name => send('theme', { theme: name === 'light' ? 'light' : 'dark' }),
    openWindow: path => send('open-window', { path: String(path) }),
    openExternal: url => send('open-external', { url: String(url) }),
    copy: text => call('copy', { text: String(text) }).then(() => undefined),
    onNavigate(fn) {
      onNavigate = typeof fn === 'function' ? fn : null;
      if (onNavigate && waitingPath) {
        const path = waitingPath;
        waitingPath = null;
        onNavigate(path);
      }
    },
  });

  window.arbetern = Object.assign(window.arbetern || {}, { desktop });

  function navigate(path) {
    if (typeof path !== 'string') return;
    if (onNavigate) onNavigate(path); else waitingPath = path;
  }

  window.__arbeternDesktop = Object.freeze({
    emit(topic, frame) {
      const seats = handlers.get(topic);
      if (!seats) return;
      for (const seat of [...seats]) {
        try { seat.fn(frame); } catch (e) { /* one listener must not stop the others */ }
      }
    },
    navigate,
    ask() {
      // A window opened for this is already on Sessions and the console's boot routes it; routing it again
      // would replace the composer after it was focused.
      if (location.pathname !== '/ui/sessions') navigate('/ui/sessions');
      let tries = 0;
      const timer = setInterval(() => {
        const box = document.getElementById('composer-text');
        if (box) box.focus();
        if (box || ++tries > 200) clearInterval(timer);
      }, 75);
    },
  });

  const mark = () => {
    if (!document.documentElement) return false;
    document.documentElement.dataset.shell = 'desktop';
    return true;
  };
  if (!mark()) {
    const watcher = new MutationObserver(() => { if (mark()) watcher.disconnect(); });
    watcher.observe(document, { childList: true });
  }

  // The console's top bar is the window's title bar: it drags the window and a double click zooms it.
  const CONTROLS = 'a, button, input, textarea, select, label, [data-action], [contenteditable]';
  const onBar = e => e.button === 0 && e.target instanceof Element && e.target.closest('.topbar') && !e.target.closest(CONTROLS);
  window.addEventListener('mousedown', e => { if (onBar(e) && e.detail < 2) send('drag', {}); }, true);
  window.addEventListener('dblclick', e => { if (onBar(e)) send('zoom', {}); }, true);
})();
