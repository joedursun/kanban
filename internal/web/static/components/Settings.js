// The settings page at #/settings. Each setting group is one section.
import { useEffect, useRef, useState } from 'preact/hooks';
import { html } from '../html.js';
import { inline, shortDateTime } from '../format.js';
import { useStore, saveSettings, showToast, archiveBroken } from '../store.js';
import { Icon } from '../icons.js';
import { RoleDialog } from './RoleDialog.js';

const MAX_DAYS = 3650;

function size(bytes) {
  return bytes < 1e6 ? `${Math.ceil(bytes / 1e3)} KB` : `${(bytes / 1e6).toFixed(1)} MB`;
}

function stateText(status) {
  if (status.state === 'ok') return 'OK';
  if (status.state === 'none') return 'No archive yet';
  return inline(status.message);
}

// Conflicts lists the keys that are on the board and in the archive, with links to the archived copies.
const Conflicts = ({ keys }) =>
  html`On the board and in the archive: ${keys.map((k, i) => html`${i ? ', ' : ''}<a href=${`#/task/${k}?view=archive`}>${k}</a>`)}.
    Delete the archived one if you do not need it.`;

const Row = ({ name, children }) => html`<div class="setting-row"><dt>${name}</dt><dd>${children}</dd></div>`;

// AutoArchive saves on blur and on Enter. A draft stays while the input has focus, so a live update does not replace it.
function AutoArchive({ days }) {
  const stored = String(days);
  const [draft, setDraft] = useState(stored);
  const [saved, setSaved] = useState(false);
  const ref = useRef();
  // sent is the value of the last save, so Enter and then blur save once.
  const sent = useRef(stored);
  useEffect(() => {
    sent.current = stored;
    if (document.activeElement !== ref.current) setDraft(stored);
  }, [stored]);
  useEffect(() => {
    if (!saved) return;
    const t = setTimeout(() => setSaved(false), 2000);
    return () => clearTimeout(t);
  }, [saved]);
  const save = async () => {
    if (draft === stored || draft === sent.current) return;
    const n = Number(draft);
    if (draft.trim() === '' || !Number.isInteger(n)) {
      showToast(`Enter a whole number of days from 0 to ${MAX_DAYS}`);
      return setDraft(stored);
    }
    sent.current = draft;
    const res = await saveSettings({ auto_archive_days: n });
    if (!res) sent.current = stored;
    if (res) setSaved(true);
    setDraft(res ? String(res.auto_archive_days) : stored);
  };
  return html`<div class="setting-field">
    <label>Archive Done tickets after
      <input type="number" ref=${ref} min="0" max=${MAX_DAYS} value=${draft} onInput=${(e) => setDraft(e.currentTarget.value)}
        onBlur=${save} onKeyDown=${(e) => e.key === 'Enter' && save()} /> days</label>
    <p class="muted">0 turns it off. Kanban checks each hour. A restored ticket gets a new period from its restore date.</p>
    <p class="muted saved" aria-live="polite">${saved ? 'Saved' : ''}</p>
  </div>`;
}

// Roles lists each role on one row with the start of its instructions. A row opens the role in a dialog.
function Roles({ roles, limits }) {
  // open is the role in the dialog. A new role has id 0.
  const [open, setOpen] = useState(null);
  const addButton = useRef();
  return html`<section class="settings-group">
    <div class="settings-head">
      <h2>Roles</h2>
      <button class="pill" ref=${addButton} onClick=${() => setOpen({ id: 0, name: '', instructions: '' })}><${Icon} name="plus" /> New role</button>
    </div>
    <p class="muted">A role tells the agent that does a ticket how to work. It is guidance, not a permission.</p>
    ${roles.length > 0 &&
    html`<ul class="role-list">
      ${roles.map(
        (r) => html`<li key=${r.id}>
          <button class="role-row" onClick=${() => setOpen(r)}>
            <span class="role-name">${r.name}</span>
            <span class="role-preview">${r.instructions || 'No instructions'}</span>
          </button>
        </li>`,
      )}
    </ul>`}
    ${open && html`<${RoleDialog} role=${open} limits=${limits} onClose=${() => setOpen(null)} fallback=${() => addButton.current} />`}
  </section>`;
}

export function Settings() {
  const settings = useStore((s) => s.settings);
  const status = useStore((s) => s.archiveStatus);
  const roles = useStore((s) => s.roles);
  const limits = useStore((s) => s.meta?.limits);
  return html`<main class="settings">
    <h1>Settings</h1>
    <section class="settings-group">
      <h2>Archive</h2>
      ${settings && html`<${AutoArchive} days=${settings.auto_archive_days} />`}
      ${status &&
      html`<dl class="setting-list">
        <${Row} name="Archive file"><code>${status.path}</code> <span class=${archiveBroken(status) ? 'error-text' : 'muted'}>${stateText(status)}</span><//>
        ${!archiveBroken(status) && html`<${Row} name="Tickets">${status.tasks.toLocaleString('en-US')}, ${size(status.bytes)}<//>`}
        <${Row} name="Last copy">${status.copy_at ? shortDateTime(status.copy_at) : 'None'}<//>
        ${status.conflicts.length > 0 && html`<${Row} name="Duplicates"><${Conflicts} keys=${status.conflicts} /><//>`}
      </dl>`}
    </section>
    <${Roles} roles=${roles} limits=${limits} />
  </main>`;
}
