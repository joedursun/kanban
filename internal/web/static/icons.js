// Status icons and small chip icons as inline SVG.
import { html } from './html.js';

// Status icons are rings. fill is the part of the inner pie that is filled.
const STATUS = {
  backlog: { color: 'var(--st-backlog)', dashed: true },
  todo: { color: 'var(--st-todo)' },
  in_progress: { color: 'var(--st-progress)', fill: 0.5 },
  blocked: { color: 'var(--st-blocked)', fill: 0.25 },
  in_review: { color: 'var(--st-review)', fill: 0.75 },
  done: { color: 'var(--st-done)', check: true },
};

export function StatusIcon({ status, size = 14 }) {
  const s = STATUS[status] || STATUS.todo;
  if (s.check) {
    return html`<svg class="status-icon" width=${size} height=${size} viewBox="0 0 14 14" aria-label=${status}>
      <circle cx="7" cy="7" r="6.5" fill=${s.color} />
      <path d="M4.2 7.2l1.9 1.9 3.8-4" fill="none" stroke="var(--bg)" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" />
    </svg>`;
  }
  // A circle of radius 2 with stroke width 4 draws a pie. Its length is 2 * PI * 2.
  const pie = 4 * Math.PI;
  return html`<svg class="status-icon" width=${size} height=${size} viewBox="0 0 14 14" aria-label=${status}>
    <circle cx="7" cy="7" r="6" fill="none" stroke=${s.color} stroke-width="1.5" stroke-dasharray=${s.dashed ? '1.4 1.6' : null} />
    ${s.fill &&
    html`<circle cx="7" cy="7" r="2" fill="none" stroke=${s.color} stroke-width="4"
      stroke-dasharray=${`${pie * s.fill} ${pie}`} transform="rotate(-90 7 7)" />`}
  </svg>`;
}

const PATHS = {
  plus: 'M7 2.5v9M2.5 7h9',
  x: 'M3.5 3.5l7 7M10.5 3.5l-7 7',
  project: 'M7 1.8l4.6 2.6v5.2L7 12.2 2.4 9.6V4.4zM2.4 4.4L7 7l4.6-2.6M7 7v5.2',
  checklist: 'M2.5 3.5l1 1 2-2M2.5 9.5l1 1 2-2M7.5 3.5h4M7.5 9.5h4',
  pr: 'M4 2.5v9M4 2.5a1.2 1.2 0 100 .1M4 11.5a1.2 1.2 0 100 .1M10 11.5a1.2 1.2 0 100 .1M10 10.3V6a2 2 0 00-2-2H6.5M7.5 2.5L6 4l1.5 1.5',
  ticket: 'M2 4.5h10v1.6a1.2 1.2 0 000 2.4v1.6H2V8.5a1.2 1.2 0 000-2.4z',
  url: 'M6 8a2.5 2.5 0 003.5 0l2-2a2.5 2.5 0 00-3.5-3.5l-.7.7M8 6a2.5 2.5 0 00-3.5 0l-2 2A2.5 2.5 0 006 11.5l.7-.7',
  grip: 'M5 3h.01M9 3h.01M5 7h.01M9 7h.01M5 11h.01M9 11h.01',
  trash: 'M2.5 4h9M5.5 4V2.5h3V4M3.5 4l.6 7.5h5.8l.6-7.5',
  tag: 'M2 2h5l5 5-5 5-5-5zM4.6 4.6h.01',
  comment: 'M3.5 2.5h7A1.5 1.5 0 0112 4v4.5a1.5 1.5 0 01-1.5 1.5H6.5L4 12v-2h-.5A1.5 1.5 0 012 8.5V4a1.5 1.5 0 011.5-1.5z',
  pin: 'M5 1.8h4L8.4 6l2.1 2.2h-7L5.6 6zM7 8.2v4',
  user: 'M7 7a2.3 2.3 0 100-4.6A2.3 2.3 0 007 7zM2.8 11.8c.5-2 2.2-3 4.2-3s3.7 1 4.2 3',
  file: 'M3.5 1.5h4.5l2.5 2.5v8.5h-7zM8 1.5V4h2.5',
  archive: 'M2 2.5h10v2.6H2zM3 5.1v6.4h8V5.1M5.6 7.6h2.8',
  restore: 'M2.6 5.2h5.6a3.2 3.2 0 010 6.4H5M5 2.8L2.6 5.2 5 7.6',
  gear: 'M11.1 6.2L12.6 6.5L12.6 7.5L11.1 7.8L10.5 9.3L11.3 10.6L10.6 11.3L9.3 10.5L7.8 11.1L7.5 12.6L6.5 12.6L6.2 11.1L4.7 10.5L3.4 11.3L2.7 10.6L3.5 9.3L2.9 7.8L1.4 7.5L1.4 6.5L2.9 6.2L3.5 4.7L2.7 3.4L3.4 2.7L4.7 3.5L6.2 2.9L6.5 1.4L7.5 1.4L7.8 2.9L9.3 3.5L10.6 2.7L11.3 3.4L10.5 4.7zM7 5.2a1.8 1.8 0 100 3.6 1.8 1.8 0 000-3.6z',
  agent: 'M4 5h6a1.5 1.5 0 011.5 1.5v4A1.5 1.5 0 0110 12H4a1.5 1.5 0 01-1.5-1.5v-4A1.5 1.5 0 014 5zM7 5V3.2M7 1.4a.7.7 0 110 1.4.7.7 0 110-1.4zM5.3 7.8v1.2M8.7 7.8v1.2',
};

// Icon draws one stroke icon from PATHS.
export function Icon({ name, size = 12, color }) {
  const grip = name === 'grip';
  return html`<svg class="icon" width=${size} height=${size} viewBox="0 0 14 14" fill="none" stroke=${color || 'currentColor'}
    stroke-width=${grip ? 2.4 : 1.3} stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d=${PATHS[name]} /></svg>`;
}
