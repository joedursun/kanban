// View tabs, the filter bar, and the button that opens the Manage dialog.
import { useEffect, useRef, useState } from 'preact/hooks';
import { html } from '../html.js';
import { Icon } from '../icons.js';
import { useStore, navigate, setState } from '../store.js';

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

function Search() {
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
  return html`<input class="search" ref=${ref} type="search" placeholder="Search title, key, or ticket" value=${text}
    onInput=${(e) => setText(e.currentTarget.value)} />`;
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
  const filtered = route.project || route.labels.length || route.q;
  return html`<header class="topbar">
    <div class="tabs">
      ${(meta?.views || []).map(
        (v) => html`<${Tab} key=${v} active=${route.view === v} onClick=${() => navigate({ view: v })}>${VIEW_NAMES[v] || v}<//>`,
      )}
      <span class="spacer" />
      <button class="pill" onClick=${() => setState({ manage: true })}>Projects and labels</button>
    </div>
    <div class="filters">
      <div class="seg">
        ${ASSIGNEES.map(([v, name]) => html`<${Tab} key=${v} active=${route.assignee === v} onClick=${() => navigate({ assignee: v })}>${name}<//>`)}
      </div>
      <select class="pill" value=${route.project} onChange=${(e) => navigate({ project: e.currentTarget.value })}>
        <option value="">All projects</option>
        <option value="0">No project</option>
        ${projects.map((p) => html`<option key=${p.id} value=${String(p.id)}>${p.name}</option>`)}
      </select>
      <${LabelMenu} labels=${labels} isOn=${(l) => on.has(String(l.id))} onToggle=${toggle}>
        ${selected.length ? selected.map((l) => html`<span class="dot" key=${l.id} style=${{ background: l.color }} />`) : html`<${Icon} name="tag" />`}
        ${selected.length ? selected.map((l) => l.name).join(', ') : 'Labels'}
      <//>
      <${Search} />
      ${filtered && html`<button class="pill ghost" onClick=${() => navigate({ project: '', labels: [], q: '' })}>Clear</button>`}
    </div>
  </header>`;
}
