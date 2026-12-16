// The read-only panel of an archived task at #/task/K-12?view=archive.
import { useRef } from 'preact/hooks';
import { html } from '../html.js';
import { Icon, StatusIcon } from '../icons.js';
import { ACTORS, inline, rich, shortDate, shortDateTime } from '../format.js';
import { useStore, closeTask, restoreOne, openDialog, statusName } from '../store.js';
import { LabelChip, LinkChip, ProjectChip } from './Board.js';
import { OnBoardChip, firstRow } from './Archive.js';
import { Field } from './TaskPanel.js';
import { usePanelClose } from './Dialog.js';

function ReadChecklist({ checklist: cl }) {
  const done = cl.items.filter((it) => it.done).length;
  return html`<section class="checklist">
    <header class="checklist-head"><span class="checklist-title">${cl.title || 'Checklist'}</span><span class="count">${done}/${cl.items.length}</span></header>
    <ul class="items">
      ${cl.items.map(
        (it, i) => html`<li class=${`item ${it.done ? 'done' : ''}`} key=${it.id}>
          ${cl.ordered && html`<span class="num">${i + 1}.</span>`}
          <input type="checkbox" checked=${it.done} disabled aria-label=${it.text} /><span class="item-text">${inline(it.text)}</span>
        </li>`,
      )}
    </ul>
  </section>`;
}

function ReadComment({ comment: c }) {
  return html`<div class="comment">
    <div class="comment-head">
      <span class="comment-author">${ACTORS[c.author] || c.author}</span>
      <span class="muted">${shortDateTime(c.created_at)}</span>
      ${c.edited_at && html`<span class="muted">edited</span>`}
    </div>
    <div class="comment-body">${rich(c.body)}</div>
  </div>`;
}

export function ArchivedPanel() {
  const task = useStore((s) => s.openArchived);
  const meta = useStore((s) => s.meta);
  const ref = useRef();
  const id = useRef();
  id.current = task?.id;
  usePanelClose(ref, closeTask, !!(task && meta), () => document.querySelector(`.archive-table tr[data-id="${id.current}"] .row-title`) || firstRow());

  if (!task || !meta) return html`<aside class="panel loading" ref=${ref} tabindex="-1">Loading...</aside>`;
  return html`<aside class="panel" ref=${ref} tabindex="-1" role="dialog" aria-label=${`${task.key} ${task.title}`}>
    <div class="panel-head">
      <span class="key">${task.key}</span>
      <span class="muted">Created ${shortDate(task.created_at)}</span>
      <span class="spacer" />
      <button class="icon-btn" title="Close (Esc)" aria-label="Close" onClick=${closeTask}><${Icon} name="x" size=${14} /></button>
    </div>
    <div class="archived-bar">
      <${Icon} name="archive" size=${14} />
      <span>Archived ${shortDate(task.archived_at)}. Restore it to make changes.</span>
      ${task.on_board && html`<${OnBoardChip} />`}
      <span class="spacer" />
      <button class="pill primary" onClick=${() => restoreOne(task.key)}><${Icon} name="restore" /> Restore</button>
    </div>
    <h2 class="read-title">${inline(task.title)}</h2>
    <div class="description">${task.description ? rich(task.description) : html`<span class="muted">No description.</span>`}</div>
    <div class="fields">
      <${Field} name="Status"><span class="value"><${StatusIcon} status=${task.status} /> ${statusName(task.status)}</span><//>
      <${Field} name="Assignee">
        <span class="value"><${Icon} name=${task.assignee} size=${14} /> ${ACTORS[task.assignee] || task.assignee}</span>
        ${task.assignee_name && html`<span class="muted" title="Worker agent">${task.assignee_name}</span>`}
      <//>
      ${task.role && html`<${Field} name="Role"><span class="value">${task.role.name}</span><//>`}
      <${Field} name="Project">${task.project ? html`<${ProjectChip} project=${task.project} />` : html`<span class="value muted">No project</span>`}<//>
      ${task.labels.length > 0 && html`<${Field} name="Labels"><div class="chips">${task.labels.map((l) => html`<${LabelChip} key=${l.name} label=${l} />`)}</div><//>`}
      ${task.links.length > 0 && html`<${Field} name="Links"><div class="chips">${task.links.map((l, i) => html`<${LinkChip} key=${i} link=${l} />`)}</div><//>`}
      ${task.attachments.length > 0 &&
      html`<${Field} name="Files"><div class="chips">
        ${task.attachments.map((a) => html`<a class="attachment-link" key=${a.id} href=${a.url} target="_blank" rel="noopener"><${Icon} name="file" />${a.name}</a>`)}
      </div><//>`}
    </div>
    ${task.checklists.map((cl) => html`<${ReadChecklist} key=${cl.id} checklist=${cl} />`)}
    <section class="comments">
      <header class="checklist-head"><span class="checklist-title">Comments</span><span class="count">${task.comment_count}</span></header>
      ${task.comments.length === 0 && html`<div class="muted">No comments.</div>`}
      ${task.comments.map(
        (th) => html`<div class="thread" key=${th.id}>
          <${ReadComment} comment=${th} />
          ${th.replies.length > 0 && html`<div class="replies">${th.replies.map((r) => html`<${ReadComment} key=${r.id} comment=${r} />`)}</div>`}
        </div>`,
      )}
    </section>
    <div class="panel-actions">
      <span class="spacer" />
      <button class="pill danger" onClick=${() => openDialog({ kind: 'delete', ids: [task.id] })}><${Icon} name="trash" /> Delete for good</button>
    </div>
  </aside>`;
}
