import { initSheet } from '../js/lib/sheet.js';

let ready = false;

/** Makes sure the document has the sheet's dialog, wired once; the preview of a single part has none of its own. */
export function readySheet() {
  if (ready) return;
  ready = true;
  if (!document.getElementById('sheet')) {
    const sheet = document.createElement('dialog');
    sheet.id = 'sheet';
    sheet.className = 'sheet';
    sheet.setAttribute('aria-labelledby', 'sheet-title');
    document.body.append(sheet);
  }
  initSheet();
}
