import { html, svg, render, nothing, ref, createRef } from '../js/view.js';
import { fold } from '../js/parts/layout.js';
import { BOXES, CHAPTERS, EDGES, FRAMES, VIEW } from './tour-data.js';
import type { Chapter } from './tour-data.js';

const CAMERA_MS = 1100;
const DOT_SPEED = 0.32;
const DOT_REST_MS = 500;
const DOT_RUNS = 3;
const LABEL = 'How arbetern is built: Slack and the console send requests to the server, which checks the person against the access policy, opens a session, asks the planner and starts a pod. The pod reaches the model and the integrations only through the gateway, which writes what happens to the audit log in the state bucket.';

const still = () => matchMedia('(prefers-reduced-motion: reduce)').matches;

/** Draws the tour into host: one drawing of the whole system that a camera walks through, chapter by chapter. */
export function drawTour(host: HTMLElement) {
  const s = { at: 0, script: false };
  const drawing = createRef<SVGSVGElement>();
  const dot = createRef<SVGCircleElement>();
  const back = createRef<HTMLButtonElement>();
  const next = createRef<HTMLButtonElement>();
  let box = [0, 0, VIEW.width, VIEW.height];
  let cameraFrame = 0;
  let dotFrame = 0;

  const chapter = () => CHAPTERS[s.at] ?? CHAPTERS[0];
  const last = () => s.at === CHAPTERS.length - 1;

  function look([x, y, width]: Chapter['view']) {
    cancelAnimationFrame(cameraFrame);
    const from = box.slice();
    const to = [x - width / 2, y - width / 4, width, width / 2];
    const began = performance.now();
    const lasts = still() ? 0 : CAMERA_MS;
    const step = (now: number) => {
      const done = lasts ? Math.min(1, (now - began) / lasts) : 1;
      const eased = done < 0.5 ? 2 * done * done : 1 - (-2 * done + 2) ** 2 / 2;
      box = from.map((value, i) => value + ((to[i] ?? value) - value) * eased);
      drawing.value?.setAttribute('viewBox', box.join(' '));
      if (done < 1) cameraFrame = requestAnimationFrame(step);
    };
    cameraFrame = requestAnimationFrame(step);
  }

  function runDot(edges: string[]) {
    cancelAnimationFrame(dotFrame);
    const mark = dot.value;
    if (!mark) return;
    mark.setAttribute('visibility', 'hidden');
    const legs = edges.flatMap(id => {
      const path = drawing.value?.querySelector<SVGPathElement>(`#tour-edge-${id.replace(/^-/, '')}`);
      return path ? [{ path, back: id.startsWith('-'), length: path.getTotalLength() }] : [];
    });
    if (!legs.length || still()) return;
    const whole = legs.reduce((sum, leg) => sum + leg.length, 0);
    const lap = whole + DOT_REST_MS * DOT_SPEED;
    const began = performance.now();
    const step = (now: number) => {
      const gone = (now - began) * DOT_SPEED;
      if (gone >= lap * DOT_RUNS) {
        mark.setAttribute('visibility', 'hidden');
        return;
      }
      let along = gone % lap;
      mark.setAttribute('visibility', along > whole ? 'hidden' : 'visible');
      for (const leg of legs) {
        if (along <= leg.length) {
          const point = leg.path.getPointAtLength(leg.back ? leg.length - along : along);
          mark.setAttribute('cx', String(point.x));
          mark.setAttribute('cy', String(point.y));
          break;
        }
        along -= leg.length;
      }
      dotFrame = requestAnimationFrame(step);
    };
    dotFrame = requestAnimationFrame(step);
  }

  function show(at: number) {
    const onBack = document.activeElement === back.value;
    s.at = Math.max(0, Math.min(CHAPTERS.length - 1, at));
    draw();
    // Back is disabled on the first chapter, and a disabled button no longer hears the keys.
    if (onBack && s.at === 0) next.value?.focus();
    look(chapter().view);
    runDot(chapter().edges);
  }

  const on = {
    back: () => show(s.at - 1),
    next: () => show(last() ? 0 : s.at + 1),
    script() { s.script = !s.script; draw() },
    keys(event: KeyboardEvent) {
      if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return;
      event.preventDefault();
      show(s.at + (event.key === 'ArrowRight' ? 1 : -1));
    },
  };

  const frames = () => FRAMES.map(f => svg`<g class="tour-frame">
    <rect x=${f.x} y=${f.y} width=${f.width} height=${f.height} rx="12"></rect>
    <text x=${f.x + 12} y=${f.y + 18}>${f.label}</text>
  </g>`);

  const edges = (now: Chapter) => {
    const running = now.edges.map(id => id.replace(/^-/, ''));
    return EDGES.map(e => {
      const runs = running.includes(e.id);
      return svg`<g class="tour-edge ${runs ? 'on' : now.boxes === 'all' ? '' : 'faint'}">
        <path id="tour-edge-${e.id}" d=${e.d} marker-end=${runs ? 'url(#tour-arrow-on)' : 'url(#tour-arrow)'}></path>
        ${e.label ? svg`<text x=${e.label.x} y=${e.label.y} text-anchor=${e.label.anchor}>${e.label.text}</text>` : nothing}
      </g>`;
    });
  };

  const boxes = (now: Chapter) => BOXES.map(b => {
    const about = now.boxes !== 'all' && now.boxes.includes(b.id);
    const state = now.absent?.includes(b.id) ? 'absent' : about ? 'on' : now.boxes === 'all' ? '' : 'faint';
    return svg`<g class="tour-box ${state}">
      <rect x=${b.x} y=${b.y} width=${b.width} height=${b.height} rx="8"></rect>
      <text class="tour-box-title" x=${b.x + 12} y=${b.y + 23}>${b.title}</text>
      ${b.lines.map((line, i) => svg`<text class="tour-box-line" x=${b.x + 12} y=${b.y + 40 + i * 15}>${line}</text>`)}
    </g>`;
  });

  function draw() {
    const now = chapter();
    render(html`<div class="tour" @keydown=${on.keys}>
      <div class="tour-screen">
        <svg ${ref(drawing)} viewBox="0 0 1200 600" role="img" aria-label=${LABEL}>
          <defs>
            <marker id="tour-arrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M0 0L10 5L0 10z"></path></marker>
            <marker id="tour-arrow-on" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse"><path d="M0 0L10 5L0 10z"></path></marker>
          </defs>
          ${frames()}${edges(now)}${boxes(now)}
          <circle class="tour-dot" r="7" cx="-20" cy="-20" visibility="hidden" ${ref(dot)}></circle>
        </svg>
        <p class="tour-where">${s.at + 1} of ${CHAPTERS.length} · ${now.title}</p>
      </div>
      <div class="tour-chapters" role="group" aria-label="Chapters">${CHAPTERS.map((c, i) => html`<button type="button" class=${i < s.at ? 'done' : nothing}
        aria-current=${i === s.at ? 'step' : nothing} aria-label="Chapter ${i + 1}: ${c.title}" title=${c.title} @click=${() => show(i)}></button>`)}</div>
      <p class="tour-says" aria-live="polite">${now.says}</p>
      <div class="actions">
        <button type="button" class="button" ?disabled=${s.at === 0} @click=${on.back} ${ref(back)}>Back</button>
        <button type="button" class="button primary" @click=${on.next} ${ref(next)}>${last() ? 'Start again' : 'Next'}</button>
      </div>
      ${fold({ open: s.script, text: s.script ? 'Hide the script' : 'Show the script', controls: 'tour-script', onToggle: on.script })}
      <ol class="tour-script" id="tour-script" ?hidden=${!s.script}>${CHAPTERS.map(c => html`<li><strong>${c.title}.</strong> ${c.says}</li>`)}</ol>
    </div>`, host);
  }

  show(0);
}
