(() => {
  'use strict';

  const theme = window.arbeternTheme;
  const byId = (id: string) => {
    const el = document.getElementById(id);
    if (!el) throw new Error(`The guide has no element with the id "${id}".`);
    return el;
  };
  const table = byId('colour-table');
  const probes = ['light', 'dark'].map(mode => {
    const probe = document.createElement('i');
    probe.hidden = true;
    probe.dataset.mode = mode;
    document.body.append(probe);
    return probe;
  });

  const luminance = (hex: string) => {
    const n = parseInt(hex.slice(1), 16);
    const channel = (v: number) => (v / 255 <= 0.03928 ? v / 255 / 12.92 : ((v / 255 + 0.055) / 1.055) ** 2.4);
    return 0.2126 * channel(n >> 16) + 0.7152 * channel((n >> 8) & 255) + 0.0722 * channel(n & 255);
  };
  const contrast = (a: string, b: string) => {
    const [high = 0, low = 0] = [luminance(a), luminance(b)].sort((x, y) => y - x);
    return (high + 0.05) / (low + 0.05);
  };

  const showColours = () => {
    const sets = probes.map(probe => {
      probe.dataset.theme = theme.theme;
      const style = getComputedStyle(probe);
      return (token: string) => style.getPropertyValue('--' + token).trim();
    });
    table.querySelectorAll<HTMLElement>('tr[data-token]').forEach(row => {
      const token = row.dataset.token ?? '';
      row.querySelectorAll('.swatch-cell').forEach((cell, i) => {
        const value = sets[i]?.(token) ?? '';
        const swatch = cell.querySelector<HTMLElement>('.colour-swatch');
        const code = cell.querySelector('.mono');
        if (swatch) swatch.style.backgroundColor = value;
        if (code) code.textContent = value;
      });
      const surfaces = row.dataset.on;
      if (!surfaces) return;
      const need = Number(row.dataset.need);
      const lowest = sets.map(colour => Math.min(...surfaces.split(' ').map(surface => contrast(colour(token), colour(surface)))));
      const text = lowest.map(ratio => (Math.floor(ratio * 10) / 10).toFixed(1)).join(' and ');
      const part = row.querySelector('[data-part="contrast"]');
      if (part) part.textContent = lowest.every(ratio => ratio >= need) ? text : `${text}, below ${need}`;
    });
    const name = document.querySelector(`input[data-pick="theme"][value="${theme.theme}"]`)?.closest('label')?.textContent?.trim() ?? '';
    byId('colour-theme').textContent = `In ${name}`;
    byId('quick-theme-name').textContent = name;
  };
  theme.onChange(showColours);
  showColours();

  // A size is read from the element that has it, or from the stylesheet's own name for it, so the table cannot fall behind.
  const px = (values: string[]) => values.map(value => value.replace(/px$/, '')).join(' / ') + ' px';
  const showSizes = () => {
    const root = getComputedStyle(document.documentElement);
    document.querySelectorAll<HTMLElement>('#size-table tbody tr').forEach(row => {
      const sized = row.dataset.of ? document.querySelector(row.dataset.of) : null;
      const style = sized ? getComputedStyle(sized) : null;
      const values = row.dataset.size ? [root.getPropertyValue(row.dataset.size).trim()] : (row.dataset.read ?? '').split(' ').map(name => style?.getPropertyValue(name) ?? '');
      const cell = row.querySelector('[data-part="size"]');
      if (cell) cell.textContent = values.every(Boolean) ? px(values) : '';
    });
  };
  window.addEventListener('resize', showSizes);
  showSizes();

  const links = [...document.querySelectorAll<HTMLAnchorElement>('#guide-sections a')];
  const sections = links.map(link => byId(link.hash.slice(1)));
  let queued = false;
  const showPlace = () => {
    queued = false;
    const tops = sections.map(section => section.getBoundingClientRect().top);
    const jumped = sections.findIndex(section => '#' + section.id === window.location.hash);
    const reached = tops.filter(top => top <= 96);
    let at = -1;
    if (reached.length) {
      const top = Math.max(...reached);
      at = jumped >= 0 && tops[jumped] === top ? jumped : tops.indexOf(top);
    }
    // The last sections are too short to reach the top of the window, so at the end of the page the link that was followed decides.
    if (window.innerHeight + window.scrollY >= document.documentElement.scrollHeight - 2) at = jumped >= 0 && jumped >= at ? jumped : sections.length - 1;
    links.forEach((link, i) => {
      if (i === at) link.setAttribute('aria-current', 'location');
      else link.removeAttribute('aria-current');
    });
  };
  const queue = () => {
    if (queued) return;
    queued = true;
    requestAnimationFrame(showPlace);
  };
  window.addEventListener('scroll', queue, { passive: true });
  window.addEventListener('resize', queue);
  window.addEventListener('hashchange', queue);
  showPlace();

  // The page parts, the charts and the pages are modules, which a browser refuses to load for a page opened from a file.
  if (window.location.protocol !== 'file:') {
    for (const src of ['parts.js', 'charts.js', 'pages.js']) {
      const examples = document.createElement('script');
      examples.type = 'module';
      examples.src = src;
      document.head.append(examples);
    }
  }
})();
