// The task detail side panel at #/task/K-12.
import { useRef, useState } from 'preact/hooks';
import { html } from '../html.js';
import { Icon, StatusIcon } from '../icons.js';
import { ACTORS, inline, rich, shortDate } from '../format.js';
import { useStore, closeTask, updateTask, moveTask, deleteTask, addChecklist, openProject, archiveTasks } from '../store.js';
import { Editable } from './Editable.js';
import { usePanelClose } from './Dialog.js';
import { LabelChip, LinkChip } from './Board.js';
import { LabelMenu } from './TopBar.js';
import { Checklist } from './Checklist.js';
import { Comments } from './Comments.js';

// linkRef is the string that the API parses back into the same link.
const linkRef = (l) => l.url || l.label;

function Links({ task }) {
  const [text, setText] = useState('');
  const refs = task.links.map(linkRef);
  const add = async (e) => {
    if (e.key !== 'Enter' || !text.trim()) return;
    const ok = await updateTask(task, { links: [...refs, text.trim()] });
    if (ok) setText('');
  };
  return html`<div class="chips">
      ${task.links.map((l, i) => html`<${LinkChip} key=${i} link=${l} onRemove=${() => updateTask(task, { links: refs.filter((_, j) => j !== i) })} />`)}
    </div>
    <input class="field-input" placeholder="Add a pull request URL, ticket ID, or URL" value=${text}
      onInput=${(e) => setText(e.currentTarget.value)} onKeyDown=${add} />`;
}

function Labels({ task }) {
  const all = useStore((s) => s.labels);
  const names = task.labels.map((l) => l.name);
  const set = (list) => updateTask(task, { labels: list });
  const toggle = (l) => set(names.includes(l.name) ? names.filter((n) => n !== l.name) : [...names, l.name]);
  return html`<div class="chips">
    ${task.labels.map((l) => html`<${LabelChip} key=${l.id} label=${l} onRemove=${() => toggle(l)} />`)}
    <${LabelMenu} labels=${all} isOn=${(l) => names.includes(l.name)} onToggle=${toggle} onCreate=${(name) => set([...names, name])}>
      <${Icon} name="plus" /> Label
    <//>
  </div>`;
}

export const Field = ({ name, children }) => html`<div class="field"><div class="field-name">${name}</div><div class="field-value">${children}</div></div>`;

// RefSelect picks one of items, or none. It keeps an option for the current value when items does not have it,
// because the items and the task load separately and a select with no matching option shows nothing.
function RefSelect({ name, value, items, onPick }) {
  const all = !value || items.some((x) => x.id === value.id) ? items : [...items, value];
  return html`<select aria-label=${name} value=${value ? String(value.id) : ''} onChange=${(e) => onPick(e.currentTarget.value)}>
    <option value="">No ${name.toLowerCase()}</option>
    ${all.map((x) => html`<option key=${x.id} value=${String(x.id)}>${x.name}</option>`)}
  </select>`;
}

export function TaskPanel() {
  const task = useStore((s) => s.openTask);
  const meta = useStore((s) => s.meta);
  const projects = useStore((s) => s.projects);
  const roles = useStore((s) => s.roles);

  const ref = useRef();
  const last = useRef();
  last.current = task || last.current;
  // When the card is gone, focus goes to the first card of its column, or to the column's add button.
  usePanelClose(ref, closeTask, !!task, () => {
    const col = `.column[data-status="${last.current?.status}"]`;
    return document.querySelector(`.card[data-id="${last.current?.id}"]`) || document.querySelector(`${col} .card`) || document.querySelector(`${col} .add`);
  });

  if (!task) return html`<aside class="panel loading" ref=${ref} tabindex="-1">Loading...</aside>`;
  const remove = () => confirm(`Delete ${task.key} "${task.title}"? This cannot be undone.`) && deleteTask(task);
  return html`<aside class="panel" ref=${ref} tabindex="-1" role="dialog" aria-label=${`${task.key} ${task.title}`}>
    <div class="panel-head">
      <span class="key">${task.key}</span>
      <span class="muted">Created ${shortDate(task.created_at)}</span>
      <span class="spacer" />
      <button class="icon-btn" title="Close (Esc)" aria-label="Close" onClick=${closeTask}><${Icon} name="x" size=${14} /></button>
    </div>
    <${Editable} class="panel-title" value=${task.title} render=${inline} onSave=${(title) => updateTask(task, { title })} />
    <${Editable} class="description" multiline allowEmpty attach=${task.key} value=${task.description} placeholder="Add a description..."
      render=${rich} onSave=${(description) => updateTask(task, { description })} />
    <div class="fields">
      <${Field} name="Status">
        <span class="select-icon"><${StatusIcon} status=${task.status} /></span>
        <select value=${task.status} onChange=${(e) => moveTask(task.id, e.currentTarget.value)}>
          ${meta.statuses.map((s) => html`<option key=${s.id} value=${s.id}>${s.name}</option>`)}
        </select>
      <//>
      <${Field} name="Assignee">
        <span class="select-icon"><${Icon} name=${task.assignee} size=${14} /></span>
        <select value=${task.assignee} onChange=${(e) => updateTask(task, { assignee: e.currentTarget.value })}>
          ${Object.entries(ACTORS).map(([id, name]) => html`<option key=${id} value=${id}>${name}</option>`)}
        </select>
        ${task.assignee_name && html`<span class="muted" title="Worker agent">${task.assignee_name}</span>`}
      <//>
      <${Field} name="Role">
        <${RefSelect} name="Role" value=${task.role} items=${roles} onPick=${(role) => updateTask(task, { role })} />
      <//>
      <${Field} name="Project">
        <${RefSelect} name="Project" value=${task.project} items=${projects} onPick=${(project) => updateTask(task, { project })} />
        ${task.project &&
        html`<button class="pill" title="Project description and notes" onClick=${() => openProject(task.project.id)}>Notes</button>`}
      <//>
      <${Field} name="Labels"><${Labels} task=${task} /><//>
      <${Field} name="Links"><${Links} task=${task} /><//>
    </div>
    ${task.checklists.map((cl) => html`<${Checklist} key=${cl.id} checklist=${cl} />`)}
    <div class="panel-actions">
      <button class="pill" onClick=${() => addChecklist(task)}><${Icon} name="checklist" /> Add checklist</button>
    </div>
    <${Comments} key=${task.id} task=${task} />
    <div class="panel-actions">
      <span class="spacer" />
      <button class="pill" onClick=${() => archiveTasks([task.id])}><${Icon} name="archive" /> Archive task</button>
      <button class="pill danger" onClick=${remove}><${Icon} name="trash" /> Delete task</button>
    </div>
  </aside>`;
}
