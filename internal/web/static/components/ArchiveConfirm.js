// The confirm dialogs of a bulk archive and of a delete from the archive.
import { useEffect, useState } from 'preact/hooks';
import { html } from '../html.js';
import { ACTORS, inline, plural, shortDate } from '../format.js';
import { useStore, closeDialog, previewArchive, archiveTasks, deleteArchived, statusName, loadArchiveStatus, archiveBroken } from '../store.js';
import { Dialog } from './Dialog.js';
import { firstRow } from './Archive.js';

const ASSIGNEE_NAMES = { user: 'Mine', agent: ACTORS.agent };

// scopeText names the board filters that limit a bulk archive.
function scopeText(route, projects, labels) {
  const project = route.project === '0' ? 'No project' : projects.find((p) => String(p.id) === route.project)?.name;
  const on = [
    project,
    ...labels.filter((l) => route.labels.includes(String(l.id))).map((l) => l.name),
    ASSIGNEE_NAMES[route.assignee],
    route.q && `"${route.q}"`,
  ].filter(Boolean);
  return on.length ? `Board filters apply: ${on.join(', ')}` : 'All projects. No board filters are on.';
}

// noteText says what confirm does, or why it is off.
function noteText(preview, badAge, status) {
  if (archiveBroken(status)) return inline(status.message);
  if (badAge) return 'Enter a number of days, 1 or more, or clear the box.';
  const rest = preview?.truncated ? ` Archives the oldest ${preview.ids.length.toLocaleString('en-US')}. Run it again for the rest.` : '';
  return `The tickets leave the board. You can find and restore them in the Archive.${rest}`;
}

// ArchiveConfirm shows the counts of a bulk archive of one column. The counts follow the
// board filters and the age limit. Confirm is off while new counts load, so it always sends
// the ids of the counts on the screen.
function ArchiveConfirm({ status }) {
  const route = useStore((s) => s.route);
  const projects = useStore((s) => s.projects);
  const labels = useStore((s) => s.labels);
  const archiveStatus = useStore((s) => s.archiveStatus);
  const [ageOn, setAgeOn] = useState(false);
  const [age, setAge] = useState('7');
  const [preview, setPreview] = useState(null);
  const [loading, setLoading] = useState(true);
  const n = Number(age);
  const badAge = ageOn && !(age.trim() && Number.isInteger(n) && n >= 1);
  const days = ageOn && !badAge ? n : 0;

  useEffect(() => {
    loadArchiveStatus();
  }, []);
  useEffect(() => {
    if (badAge) return;
    // A response for an older age is dropped.
    let current = true;
    setLoading(true);
    const t = setTimeout(
      () =>
        previewArchive(status, days)
          .then((p) => current && setPreview(p), () => current && setPreview(null))
          .finally(() => current && setLoading(false)),
      preview ? 200 : 0,
    );
    return () => {
      current = false;
      clearTimeout(t);
    };
  }, [days, badAge]);

  const done = status === 'done';
  const ids = preview?.ids || [];
  const count = preview && (preview.truncated ? `${ids.length.toLocaleString('en-US')} of ` : '') + plural(preview.count, 'ticket');
  const off = loading || badAge || !ids.length || archiveBroken(archiveStatus);
  return html`<${Dialog} title=${`Archive ${statusName(status)} tickets`} class="confirm" onClose=${closeDialog}
    fallback=${(opener) => opener?.parentElement?.querySelector('button:not(:disabled)')}>
    <div class="confirm-count">${count || ' '}</div>
    <div class="muted">${scopeText(route, projects, labels)}</div>
    <dl class="stats">
      <dt>${done ? 'Completed' : 'Last changed'}</dt>
      <dd>${preview?.from ? `${shortDate(preview.from)} to ${shortDate(preview.to)}` : 'None'}</dd>
      <dt>Projects</dt><dd>${preview?.projects ?? 0}</dd>
      <dt>Comments</dt><dd>${preview?.comments ?? 0}</dd>
      <dt>Attachments</dt><dd>${preview?.attachments ?? 0}</dd>
    </dl>
    <div class="age">
      <label><input type="checkbox" checked=${ageOn} onChange=${(e) => setAgeOn(e.currentTarget.checked)} />
        ${done ? 'Only if completed more than' : 'Only if last changed more than'}</label>
      <input type="number" min="1" max="3650" aria-label="Days" value=${age}
        onInput=${(e) => (setAge(e.currentTarget.value), setAgeOn(true))} /> days ago
    </div>
    <p class=${`confirm-note ${archiveBroken(archiveStatus) ? 'error-text' : ''}`}>${noteText(preview, badAge, archiveStatus)}</p>
    <div class="confirm-actions">
      <button class="pill" data-autofocus onClick=${closeDialog}>Cancel</button>
      <button class="pill primary" disabled=${off} onClick=${() => archiveTasks(ids, status)}>
        ${!preview ? 'Archive' : ids.length ? `Archive ${plural(ids.length, 'ticket')}` : 'Nothing to archive'}
      </button>
    </div>
  <//>`;
}

function DeleteConfirm({ ids }) {
  const count = plural(ids.length, 'ticket');
  return html`<${Dialog} title="Delete archived tickets" class="confirm" onClose=${closeDialog} fallback=${firstRow}>
    <div class="confirm-count">${count}</div>
    <p class="confirm-note">This deletes the tickets, their comments and their attachments for good. You cannot undo it.</p>
    <div class="confirm-actions">
      <button class="pill" data-autofocus onClick=${closeDialog}>Cancel</button>
      <button class="pill danger" onClick=${() => deleteArchived(ids)}>Delete ${count}</button>
    </div>
  <//>`;
}

// ConfirmDialog shows the open confirm dialog, if any.
export function ConfirmDialog() {
  const dialog = useStore((s) => s.dialog);
  if (dialog?.kind === 'archive') return html`<${ArchiveConfirm} status=${dialog.status} />`;
  if (dialog?.kind === 'delete') return html`<${DeleteConfirm} ids=${dialog.ids} />`;
  return null;
}
