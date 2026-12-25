// The guide's theme switch: the same pick as the console's profile menu, kept by ../js/theme-boot.js.
(() => {
  'use strict';

  const theme = window.arbeternTheme;

  const syncPicker = () => {
    document.querySelectorAll<HTMLInputElement>('input[data-pick="theme"]').forEach(input => { input.checked = input.value === theme.theme });
    document.querySelectorAll<HTMLInputElement>('input[data-pick="mode"]').forEach(input => { input.checked = input.value === theme.mode });
    document.querySelectorAll<HTMLElement>('label .theme-preview').forEach(preview => { preview.dataset.mode = theme.shown });
  };
  document.addEventListener('change', event => {
    const input = event.target;
    if (!(input instanceof HTMLInputElement)) return;
    if (input.dataset.pick === 'theme') theme.setTheme(input.value);
    if (input.dataset.pick === 'mode') theme.setMode(input.value);
  });
  theme.onChange(syncPicker);
  syncPicker();
})();
