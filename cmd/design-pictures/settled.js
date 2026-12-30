(async () => {
  const wait = ms => new Promise(done => setTimeout(done, ms));
  const view = () => document.getElementById('view');
  const drawing = () => location.protocol === 'about:' || document.readyState !== 'complete' || (view() && (!view().firstElementChild || view().querySelector('.placeholder')));
  let before = '';
  let still = 0;
  for (let i = 0; i < 150 && still < 4; i++) {
    await wait(100);
    const now = document.body?.innerHTML;
    still = now === before && !drawing() ? still + 1 : 0;
    before = now;
  }
  if (still < 4) throw new Error('the page did not finish drawing');
  const failed = view()?.querySelector('.message[role="alert"]');
  if (failed) throw new Error(`the page says: ${failed.innerText.replace(/\s+/g, ' ')}`);
  await document.fonts.ready;
  await Promise.all([...document.images].map(image => image.decode()));
  const start = document.getElementById(location.hash.slice(1));
  if (start) start.scrollIntoView();
  else window.scrollTo(0, 0);
  // A pane that scrolls by itself is only as tall as the window.
  const panes = [...document.querySelectorAll('.pane-in')].map(pane => innerHeight + pane.scrollHeight - pane.clientHeight);
  return { height: Math.max(document.documentElement.scrollHeight, ...panes), page: view()?.dataset.page ?? '' };
})()
