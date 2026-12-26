// Marks, in a guide's menu, the link of the section that is on screen. Both guides load it.
(() => {
  'use strict';

  const links = [...document.querySelectorAll<HTMLAnchorElement>('#guide-sections a')];
  const sections = links.map(link => {
    const section = document.getElementById(link.hash.slice(1));
    if (!section) throw new Error(`The guide has no section with the id "${link.hash.slice(1)}".`);
    return section;
  });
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
})();
