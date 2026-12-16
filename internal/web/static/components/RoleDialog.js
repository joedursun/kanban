// Dialog to add, edit, and delete one role.
import { useEffect, useState } from 'preact/hooks';
import { html } from '../html.js';
import { useStore, saveEntity, deleteEntity } from '../store.js';
import { Dialog } from './Dialog.js';

const STEPS_HINT = 'Reproduce the bug first, test the empty and error states, and list what you did not test';

// RoleDialog keeps a draft until Save, so a live update does not replace typed text.
// A close with unsaved changes asks first. A failed save keeps the dialog open.
export function RoleDialog({ role, limits, onClose, fallback }) {
  const [name, setName] = useState(role.name);
  const [instructions, setInstructions] = useState(role.instructions);
  const [busy, setBusy] = useState(false);
  const [deleted, setDeleted] = useState(false);
  const listed = useStore((s) => s.roles.some((r) => r.id === role.id));
  // The dialog closes after the row of a deleted role is gone, so focus goes to the fallback.
  useEffect(() => {
    if (deleted && !listed) onClose();
  }, [deleted, listed]);
  // changes has only the edited fields, so a save does not undo a change that the CLI made to the other field.
  const changes = {};
  if (name.trim() !== role.name) changes.name = name.trim();
  if (instructions.trim() !== role.instructions) changes.instructions = instructions.trim();
  const dirty = Object.keys(changes).length > 0;
  const canSave = dirty && name.trim() !== '' && !busy;

  const close = () => (!dirty || confirm('Discard the unsaved changes to this role?')) && onClose();
  const save = async (e) => {
    e.preventDefault();
    if (!canSave) return;
    setBusy(true);
    if (await saveEntity('role', role.id, changes)) onClose();
    else setBusy(false);
  };
  const remove = async () => {
    if (!confirm(`Delete role "${role.name}"? It is removed from each ticket that has it. This cannot be undone.`)) return;
    setBusy(true);
    // A failed delete returns undefined.
    if ((await deleteEntity('role', role.id)) === undefined) setBusy(false);
    else setDeleted(true);
  };
  return html`<${Dialog} title=${role.id ? 'Edit role' : 'New role'} onClose=${close} closeFromField fallback=${fallback}>
    <form class="role-form" onSubmit=${save} onKeyDown=${(e) => e.key === 'Enter' && (e.metaKey || e.ctrlKey) && save(e)}>
      <label for="role-name">Name</label>
      <input id="role-name" class="field-input" data-autofocus=${role.id ? null : true} maxLength=${limits?.role_name} value=${name}
        onInput=${(e) => setName(e.currentTarget.value)} />
      <div class="role-label">
        <label for="role-instructions">Instructions</label>
        <span class="count">${instructions.length}${limits && ` / ${limits.role_instructions}`}</span>
      </div>
      <textarea id="role-instructions" class="field-input comment-input role-text" maxLength=${limits?.role_instructions}
        placeholder=${STEPS_HINT} value=${instructions} onInput=${(e) => setInstructions(e.currentTarget.value)} />
      <div class="confirm-actions">
        ${role.id > 0 && html`<button type="button" class="pill danger" disabled=${busy} onClick=${remove}>Delete</button>`}
        <span class="spacer" />
        <button type="button" class="pill" onClick=${close}>Cancel</button>
        <button type="submit" class="pill primary" disabled=${!canSave}>${role.id ? 'Save' : 'Add role'}</button>
      </div>
    </form>
  <//>`;
}
