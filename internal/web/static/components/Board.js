// The board: one column per status in the current view.
import { useState } from 'preact/hooks';
import { html } from '../html.js';
import { StatusIcon, Icon } from '../icons.js';
import { ACTORS, inline, shortDate } from '../format.js';
import { draggable, dropZone } from '../dnd.js';
import { useFocus } from './Editable.js';
import { useStore, createTask, moveTask, openTask, updateTask, openDialog } from '../store.js';

const CARD = 'application/x-kanban-card';

// VIEW_STATUSES lists the columns of each view. All other views show every status.
const VIEW_STATUSES = { active: (s) => s !== 'backlog', backlog: (s) => s === 'backlog' };

const LINK_ICONS = { pr: 'pr', ticket: 'ticket', url: 'url' };

// ARCHIVE_COLUMNS are the columns with a bulk archive button.
const ARCHIVE_COLUMNS = ['done', 'backlog'];

// Chip is a small pill. A chip with href is a link that opens in a new tab.
// onRemove adds an x button.
export function Chip({ icon, iconColor, dot, href, title, onRemove, children }) {
  const body = html`${dot && html`<span class="dot" style=${{ background: dot }} />`}${icon && html`<${Icon} name=${icon} color=${iconColor} />`}<span>${children}</span>`;
  const x = onRemove && html`<button class="chip-x" title="Remove" onClick=${(e) => (e.stopPropagation(), onRemove())}><${Icon} name="x" size=${10} /></button>`;
  if (href) {
    return html`<a class="chip" href=${href} title=${title} target="_blank" rel="noopener noreferrer" onClick=${(e) => e.stopPropagation()}>${body}${x}</a>`;
  }
  return html`<span class="chip" title=${title}>${body}${x}</span>`;
}

export const LabelChip = ({ label, onRemove }) => html`<${Chip} dot=${label.color} onRemove=${onRemove}>${label.name}<//>`;
export const ProjectChip = ({ project }) => html`<${Chip} icon="project" iconColor=${project.color}>${project.name}<//>`;
export const LinkChip = ({ link, onRemove }) =>
  html`<${Chip} icon=${LINK_ICONS[link.kind]} href=${link.url || null} title=${link.url || link.label} onRemove=${onRemove}>${link.label}<//>`;

// AssigneeChip shows the assignee and the worker name. A click assigns the task to the other actor.
export function AssigneeChip({ task }) {
  const agent = task.assignee === 'agent';
  const name = task.assignee_name;
  const owner = name ? `the agent ${name}` : 'the agent';
  const title = agent ? `Assigned to ${owner}. Click to assign to you.` : 'Assigned to you. Click to assign to the agent.';
  const text = name ? `${ACTORS[task.assignee]} · ${name}` : ACTORS[task.assignee];
  return html`<button class=${`chip assignee ${task.assignee}`} title=${title} aria-label=${title}
    onClick=${(e) => (e.stopPropagation(), updateTask(task, { assignee: agent ? 'user' : 'agent' }))}>
    <${Icon} name=${task.assignee} /><span>${text}</span>
  </button>`;
}

function Card({ task }) {
  const p = task.checklist_progress;
  const onKeyDown = (e) => {
    if (e.target !== e.currentTarget || (e.key !== 'Enter' && e.key !== ' ')) return;
    e.preventDefault();
    openTask(task.key);
  };
  return html`<div class=${`card ${task.assignee === 'agent' ? 'agent' : ''}`} data-id=${task.id} tabindex="0" aria-label=${`${task.key} ${task.title}`} ...${draggable(CARD, task.id)}
    onClick=${() => openTask(task.key)} onKeyDown=${onKeyDown}>
    <div class="card-head"><span class="key">${task.key}</span><${StatusIcon} status=${task.status} size=${13} /></div>
    <div class="card-title">${inline(task.title)}</div>
    <div class="chips">
      ${task.labels.map((l) => html`<${LabelChip} key=${l.id} label=${l} />`)}
      ${task.project && html`<${ProjectChip} project=${task.project} />`}
      ${p.total > 0 && html`<${Chip} icon="checklist">${p.done}/${p.total}<//>`}
      ${task.comment_count > 0 && html`<${Chip} icon="comment" title="Comments">${task.comment_count}<//>`}
      ${task.links.map((l, i) => html`<${LinkChip} key=${i} link=${l} />`)}
    </div>
    <div class="card-foot">
      <span class="created">Created ${shortDate(task.created_at)}</span>
      <${AssigneeChip} task=${task} />
    </div>
  </div>`;
}

function QuickAdd({ status, onClose }) {
  const [title, setTitle] = useState('');
  const ref = useFocus();
  const onKeyDown = (e) => {
    if (e.key === 'Escape') onClose();
    if (e.key === 'Enter' && title.trim()) {
      createTask(status, title.trim());
      setTitle('');
    }
  };
  return html`<input class="quick-add" ref=${ref} placeholder="Task title, then Enter" value=${title}
    onInput=${(e) => setTitle(e.currentTarget.value)} onKeyDown=${onKeyDown} onBlur=${() => !title && onClose()} />`;
}

function Column({ status, tasks }) {
  const [adding, setAdding] = useState(false);
  const zone = dropZone({
    type: CARD,
    selector: '.card',
    containerKey: status.id,
    noLine: status.id === 'done',
    onDrop: ({ id, beforeId, afterId, containerKey }) => moveTask(id, containerKey, beforeId, afterId),
  });
  return html`<section class="column" data-status=${status.id}>
    <header class="column-head">
      <${StatusIcon} status=${status.id} />
      <span class="column-name">${status.name}</span>
      <span class="count">${tasks.length}</span>
      ${ARCHIVE_COLUMNS.includes(status.id) &&
      html`<button class="icon-btn archive-col" title=${`Archive ${status.name} tickets`} aria-label=${`Archive ${status.name} tickets`}
        disabled=${!tasks.length} onClick=${() => openDialog({ kind: 'archive', status: status.id })}><${Icon} name="archive" size=${13} /></button>`}
      <button class="icon-btn add" title=${`Add a task to ${status.name}`} aria-label=${`Add a task to ${status.name}`} onClick=${() => setAdding(true)}><${Icon} name="plus" /></button>
    </header>
    <div class="cards" ...${zone}>
      ${adding && html`<${QuickAdd} status=${status.id} onClose=${() => setAdding(false)} />`}
      ${tasks.map((t) => html`<${Card} key=${t.id} task=${t} />`)}
    </div>
  </section>`;
}

export function Board() {
  const meta = useStore((s) => s.meta);
  const tasks = useStore((s) => s.tasks);
  const view = useStore((s) => s.route.view);
  if (!meta) return null;
  const show = VIEW_STATUSES[view] || (() => true);
  return html`<main class="board">
    ${meta.statuses.filter((s) => show(s.id)).map((s) => html`<${Column} key=${s.id} status=${s} tasks=${tasks.filter((t) => t.status === s.id)} />`)}
  </main>`;
}
