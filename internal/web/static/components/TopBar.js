// View tabs, the filter bar, and the buttons that open the settings and the Manage dialog.
import { useEffect, useRef, useState } from 'preact/hooks';
import { html } from '../html.js';
import { Icon } from '../icons.js';
import { useStore, navigate, setState, isArchive, openSettings, NO_FILTERS } from '../store.js';

const VIEW_NAMES = { active: 'Active', backlog: 'Backlog', all: 'All' };
const ASSIGNEES = [['', 'Everyone'], ['user', 'Mine'], ['agent', 'Agent']];

const Tab = ({ active, onClick, children }) =>
  html`<button class=${`pill tab ${active ? 'active' : ''}`} aria-pressed=${active ? 'true' : 'false'} onClick=${onClick}>${children}</button>`;

// useOutside calls fn on a mouse down outside ref while active is true.
function useOutside(ref, active, fn) {
  useEffect(() => {
    if (!active) return;
    const h = (e) => ref.current && !ref.current.contains(e.target) && fn();
    document.addEventListener('mousedown', h);
    return () => document.removeEventListener('mousedown', h);
  }, [active]);
}

// LabelMenu is a button with a dropdown of labels to toggle. With onCreate,
// a text that matches no label shows a "Create label" row.
export function LabelMenu({ labels, isOn, onToggle, onCreate, children }) {
  const [open, setOpen] = useState(false);
  const [q, setQ] = useState('');
  const ref = useRef();
  useOutside(ref, open, () => setOpen(false));
  const text = q.trim();
  const shown = labels.filter((l) => l.name.toLowerCase().includes(text.toLowerCase()));
  const canCreate = onCreate && text && !labels.some((l) => l.name.toLowerCase() === text.toLowerCase());
  const create = () => {
    onCreate(text);
    setQ('');
  };
  const onKeyDown = (e) => {
    if (e.key === 'Escape') (e.stopPropagation(), setOpen(false));
    if (e.key !== 'Enter') return;
    if (shown.length === 1) onToggle(shown[0]);
    else if (canCreate) create();
  };
  return html`<div class="menu-wrap" ref=${ref}>
    <button class="pill" onClick=${() => setOpen(!open)}>${children}</button>
    ${open &&
    html`<div class="menu">
      <input class="menu-filter" placeholder="Filter labels" value=${q} ref=${(el) => el?.focus()}
        onInput=${(e) => setQ(e.currentTarget.value)} onKeyDown=${onKeyDown} />
      ${shown.map(
        (l) => html`<label class="menu-row" key=${l.id}>
          <input type="checkbox" checked=${isOn(l)} onChange=${() => onToggle(l)} />
          <span class="dot" style=${{ background: l.color }} />${l.name}
        </label>`,
      )}
      ${canCreate && html`<button class="menu-row create" onClick=${create}><${Icon} name="plus" /> Create label "${text}"</button>`}
      ${!shown.length && !canCreate && html`<div class="menu-empty">No labels</div>`}
    </div>`}
  </div>`;
}

function Search({ placeholder }) {
  const q = useStore((s) => s.route.q);
  const [text, setText] = useState(q);
  const ref = useRef();
  useEffect(() => {
    if (document.activeElement !== ref.current) setText(q);
  }, [q]);
  useEffect(() => {
    if (text === q) return;
    const t = setTimeout(() => navigate({ q: text }), 200);
    return () => clearTimeout(t);
  }, [text]);
  return html`<input class="search" ref=${ref} type="search" aria-label="Search" maxLength="500" placeholder=${placeholder} value=${text}
    onInput=${(e) => setText(e.currentTarget.value)} />`;
}

// DateRange filters the archive by the archived or the created date. Both ends are inclusive.
function DateRange({ route }) {
  const set = (key) => (e) => navigate({ [key]: e.currentTarget.value });
  return html`<div class="date-range">
    <select class="pill" aria-label="Date to filter by" value=${route.date} onChange=${set('date')}>
      <option value="archived">Archived</option>
      <option value="created">Created</option>
    </select>
    from <input type="date" aria-label="From date" value=${route.from} max=${route.to || null} onChange=${set('from')} />
    to <input type="date" aria-label="To date" value=${route.to} min=${route.from || null} onChange=${set('to')} />
  </div>`;
}

export function TopBar() {
  const route = useStore((s) => s.route);
  const meta = useStore((s) => s.meta);
  const projects = useStore((s) => s.projects);
  const labels = useStore((s) => s.labels);
  const on = new Set(route.labels);
  const toggle = (l) => {
    const id = String(l.id);
    navigate({ labels: on.has(id) ? route.labels.filter((x) => x !== id) : [...route.labels, id] });
  };
  const selected = labels.filter((l) => on.has(String(l.id)));
  const archive = isArchive(route);
  const board = route.page === 'board';
  const settings = route.page === 'settings';
  const filtered = route.project || route.labels.length || route.q || (archive && (route.from || route.to));
  const tab = (v, name) => html`<${Tab} key=${v} active=${board && route.view === v} onClick=${() => navigate({ view: v, task: null })}>${name}<//>`;
  return html`<header class="topbar">
    <div class="tabs">
      ${(meta?.views || []).map((v) => tab(v, VIEW_NAMES[v] || v))}
      <span class="tab-divider" aria-hidden="true" />
      ${tab('archive', html`<${Icon} name="archive" /> Archive`)}
      <span class="spacer" />
      <button class=${`icon-btn settings-btn ${settings ? 'on' : ''}`} title="Settings" aria-label="Settings" aria-pressed=${settings ? 'true' : 'false'}
        onClick=${openSettings}><${Icon} name="gear" size=${14} /></button>
      <button class="pill" onClick=${() => setState({ manage: true })}>Projects and labels</button>
    </div>
    ${board &&
    html`<div class="filters">
      ${!archive &&
      html`<div class="seg">
        ${ASSIGNEES.map(([v, name]) => html`<${Tab} key=${v} active=${route.assignee === v} onClick=${() => navigate({ assignee: v })}>${name}<//>`)}
      </div>`}
      <select class="pill" aria-label="Project" value=${route.project} onChange=${(e) => navigate({ project: e.currentTarget.value })}>
        <option value="">All projects</option>
        <option value="0">No project</option>
        ${projects.map((p) => html`<option key=${p.id} value=${String(p.id)}>${p.name}</option>`)}
      </select>
      <${LabelMenu} labels=${labels} isOn=${(l) => on.has(String(l.id))} onToggle=${toggle}>
        ${selected.length ? selected.map((l) => html`<span class="dot" key=${l.id} style=${{ background: l.color }} />`) : html`<${Icon} name="tag" />`}
        ${selected.length ? selected.map((l) => l.name).join(', ') : 'Labels'}
      <//>
      <${Search} placeholder=${archive ? 'Search titles, text, and comments' : 'Search title, key, or ticket'} />
      ${archive && html`<${DateRange} route=${route} />`}
      ${filtered && html`<button class="pill ghost" onClick=${() => navigate({ ...NO_FILTERS, assignee: route.assignee })}>Clear</button>`}
    </div>`}
  </header>`;
}
