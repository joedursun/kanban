// The archive view: a table of archived tasks with search hits, a row selector, and paging.
import { useEffect, useRef } from 'preact/hooks';
import { html } from '../html.js';
import { Icon, StatusIcon } from '../icons.js';
import { inline, plural, shortDate, stop } from '../format.js';
import { useStore, openTask, moreArchive, restoreOne, restoreTasks, openDialog, setSelected, archiveBroken, ARCHIVE_PAGE } from '../store.js';
import { Chip, LabelChip, ProjectChip } from './Board.js';

const FIELD_NAMES = { description: 'Description', comment: 'Comment', checklist: 'Checklist', link: 'Link' };

// firstRow returns the first row title, or the search when no row is left. Focus goes there after a bulk action.
export const firstRow = () => document.querySelector('.archive-table .row-title') || document.querySelector('.search');

// OnBoardChip marks an archived task whose key is also on the board.
export const OnBoardChip = () => html`<${Chip} title="A ticket with this key is on the board">Also on the board<//>`;

// autoText states the auto-archive setting.
export function autoText(settings) {
  const days = settings?.auto_archive_days;
  if (days === undefined) return '';
  return days ? `Done tickets move here ${plural(days, 'day')} after completion` : 'Auto-archive is off';
}

function Row({ task: t, checked, onCheck }) {
  const open = () => openTask(t.key);
  const m = t.match;
  return html`<tr data-id=${t.id} onClick=${open}>
    <td class="select-col" onClick=${stop}><input type="checkbox" aria-label=${`Select ${t.key}`} checked=${checked} onChange=${onCheck} /></td>
    <td><span class="key">${t.key}</span></td>
    <td class="title">
      <button class="row-title" onClick=${(e) => (stop(e), open())}><${StatusIcon} status=${t.status} /><span>${inline(t.title)}</span></button>
      ${m && html`<div class="snippet">${FIELD_NAMES[m.field] || m.field}: ${m.before}<mark>${m.hit}</mark>${m.after}</div>`}
    </td>
    <td>${t.project && html`<${ProjectChip} project=${t.project} />`}</td>
    <td>
      ${t.labels[0] && html`<${LabelChip} label=${t.labels[0]} />`}
      ${t.labels.length > 1 && html`<span class="muted" title=${t.labels.map((l) => l.name).join(', ')}> +${t.labels.length - 1}</span>`}
    </td>
    <td>${shortDate(t.created_at)}</td>
    <td>${shortDate(t.archived_at)}</td>
    <td><div class="row-actions">
      <button class="pill" onClick=${(e) => (stop(e), restoreOne(t.key))}><${Icon} name="restore" /> Restore</button>
      ${t.on_board && html`<${OnBoardChip} />`}
    </div></td>
  </tr>`;
}

// SelectAll selects all loaded rows. It shows a mixed state when some are selected.
function SelectAll({ ids, selected }) {
  const ref = useRef();
  const some = selected.length > 0 && selected.length < ids.length;
  useEffect(() => {
    ref.current.indeterminate = some;
  });
  return html`<input type="checkbox" ref=${ref} aria-label="Select all shown tickets" checked=${ids.length > 0 && selected.length === ids.length}
    onChange=${() => setSelected(selected.length ? [] : ids)} />`;
}

export function Archive() {
  const archive = useStore((s) => s.archive);
  const selected = useStore((s) => s.selected);
  const status = useStore((s) => s.archiveStatus);
  const settings = useStore((s) => s.settings);
  const route = useStore((s) => s.route);
  if (archiveBroken(status)) {
    return html`<main class="archive"><div class="banner" role="alert"><strong>The archive is not available.</strong> ${inline(status.message)}</div></main>`;
  }
  const ids = archive.tasks.map((t) => t.id);
  const on = new Set(selected);
  const toggle = (id) => setSelected(on.has(id) ? selected.filter((x) => x !== id) : [...selected, id]);
  const filtered = route.q || route.project || route.labels.length || route.from || route.to;
  return html`<main class="archive">
    <div class="archive-summary">
      ${selected.length
        ? html`<div class="selection-bar">
            <strong>${selected.length} selected</strong>
            <button class="pill" onClick=${() => restoreTasks(selected).then(() => firstRow()?.focus())}><${Icon} name="restore" /> Restore</button>
            <button class="pill danger" onClick=${() => openDialog({ kind: 'delete', ids: selected })}><${Icon} name="trash" /> Delete...</button>
            <button class="pill ghost" onClick=${() => setSelected([])}>Clear selection</button>
          </div>`
        : !archive.failed && html`<strong>${plural(archive.total, 'archived ticket')}</strong><span>Newest archived first</span>`}
      <span class="spacer" />
      <span>${autoText(settings)}</span>
    </div>
    ${archive.tasks.length > 0 &&
    html`<table class="archive-table">
      <thead><tr>
        <th scope="col" class="select-col"><${SelectAll} ids=${ids} selected=${selected} /></th>
        <th scope="col">Key</th><th scope="col">Title</th><th scope="col">Project</th>
        <th scope="col">Label</th><th scope="col">Created</th><th scope="col">Archived</th>
        <th scope="col"><span class="sr-only">Actions</span></th>
      </tr></thead>
      <tbody>${archive.tasks.map((t) => html`<${Row} key=${t.id} task=${t} checked=${on.has(t.id)} onCheck=${() => toggle(t.id)} />`)}</tbody>
    </table>`}
    ${archive.next && html`<div class="more"><button class="pill" onClick=${moreArchive}>Show ${ARCHIVE_PAGE} more</button></div>`}
    ${archive.key && !archive.tasks.length &&
    html`<div class="empty">
      ${archive.failed
        ? 'The archive could not load. Try again in a moment.'
        : filtered
          ? html`No archived tickets match these filters.<br />Search finds whole words and the start of words.`
          : 'No archived tickets yet.'}
    </div>`}
  </main>`;
}
