// Dialog to add, rename, recolor, and delete projects and labels, and the dialog shell that other dialogs use.
import { useEffect, useState } from 'preact/hooks';
import { html } from '../html.js';
import { Icon } from '../icons.js';
import { useStore, setState, saveEntity, deleteEntity, countTasks, openProject } from '../store.js';
import { Editable, inTextField } from './Editable.js';

function Row({ kind, item }) {
  const palette = useStore((s) => s.meta?.palette || []);
  const remove = async () => {
    const n = await countTasks(kind, item.id);
    const effect = kind === 'project' ? 'They stay on the board with no project. Its notes are deleted.' : 'The label is removed from them.';
    if (confirm(`Delete ${kind} "${item.name}"? It is used by ${n} task${n === 1 ? '' : 's'}. ${effect}`)) deleteEntity(kind, item.id);
  };
  return html`<li class="manage-row">
    <span class="dot" style=${{ background: item.color }} />
    <${Editable} class="manage-name" value=${item.name} onSave=${(name) => saveEntity(kind, item.id, { name })} />
    <span class="swatches">
      ${palette.map(
        (c) => html`<button key=${c} class=${`swatch ${c === item.color.toLowerCase() ? 'on' : ''}`} style=${{ background: c }}
          title=${c} onClick=${() => saveEntity(kind, item.id, { color: c })} />`,
      )}
    </span>
    ${kind === 'project' &&
    html`<button class="pill ghost" title="Description and notes" onClick=${() => openProject(item.id)}>Notes</button>`}
    <button class="icon-btn" title=${`Delete ${kind}`} onClick=${remove}><${Icon} name="trash" /></button>
  </li>`;
}

function Section({ kind, title, items }) {
  const [name, setName] = useState('');
  const add = async (e) => {
    e.preventDefault();
    if (name.trim() && (await saveEntity(kind, 0, { name: name.trim(), color: '' }))) setName('');
  };
  return html`<section class="manage-section">
    <h3>${title}</h3>
    <ul>${items.map((it) => html`<${Row} key=${it.id} kind=${kind} item=${it} />`)}</ul>
    <form class="manage-add" onSubmit=${add}>
      <input class="field-input" placeholder=${`New ${kind} name`} value=${name} onInput=${(e) => setName(e.currentTarget.value)} />
      <button class="pill" type="submit"><${Icon} name="plus" /> Add</button>
    </form>
  </section>`;
}

// Dialog is a modal with a head and a close button. Escape closes it.
export function Dialog({ title, onClose, children }) {
  useEffect(() => {
    // Capture runs first. Escape closes only the dialog, and in a text field it
    // belongs to the field. Either way it does not reach the task panel.
    const onKey = (e) => {
      if (e.key !== 'Escape') return;
      e.preventDefault();
      if (!inTextField(e)) onClose();
    };
    window.addEventListener('keydown', onKey, true);
    return () => window.removeEventListener('keydown', onKey, true);
  }, []);
  return html`<div class="overlay" onMouseDown=${(e) => e.target === e.currentTarget && onClose()}>
    <div class="dialog" role="dialog" aria-label=${title}>
      <div class="panel-head"><strong>${title}</strong><span class="spacer" />
        <button class="icon-btn" title="Close (Esc)" onClick=${onClose}><${Icon} name="x" size=${14} /></button>
      </div>
      ${children}
    </div>
  </div>`;
}

export function Manage() {
  const projects = useStore((s) => s.projects);
  const labels = useStore((s) => s.labels);
  return html`<${Dialog} title="Projects and labels" onClose=${() => setState({ manage: false })}>
    <${Section} kind="project" title="Projects" items=${projects} />
    <${Section} kind="label" title="Labels" items=${labels} />
  <//>`;
}
