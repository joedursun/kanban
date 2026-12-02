// Dialog to edit the description and the notes of one project.
import { useState } from 'preact/hooks';
import { html } from '../html.js';
import { Icon } from '../icons.js';
import { rich } from '../format.js';
import { useStore, closeProject, saveEntity, addNote, saveNote, deleteNote } from '../store.js';
import { Editable } from './Editable.js';
import { Dialog } from './Manage.js';

function NoteRow({ note, limits }) {
  const remove = () => confirm(`Delete note "${note.title}"? This cannot be undone.`) && deleteNote(note.id);
  return html`<li class=${`note-row ${note.pinned ? 'pinned' : ''}`}>
    <div class="note-head">
      <button class=${`icon-btn pin ${note.pinned ? 'on' : ''}`} title=${note.pinned ? 'Unpin' : 'Pin'} aria-pressed=${note.pinned}
        onClick=${() => saveNote(note.id, { pinned: !note.pinned })}><${Icon} name="pin" /></button>
      <${Editable} class="note-title" value=${note.title} maxLength=${limits.note_title} onSave=${(title) => saveNote(note.id, { title })} />
      <button class="icon-btn" title="Delete note" onClick=${remove}><${Icon} name="trash" /></button>
    </div>
    <${Editable} class="description note-body" multiline rows=${3} allowEmpty maxLength=${limits.note_body} value=${note.body}
      placeholder="Add the detail and the source link..." render=${rich} onSave=${(body) => saveNote(note.id, { body })} />
  </li>`;
}

export function ProjectPanel() {
  const id = useStore((s) => s.projectPanel);
  const projects = useStore((s) => s.projects);
  const notes = useStore((s) => s.notes);
  const limits = useStore((s) => s.meta?.limits);
  const [title, setTitle] = useState('');
  const project = projects.find((p) => p.id === id);
  if (!project || !limits) return null;

  const pinned = notes.filter((n) => n.pinned).length;
  const add = async (e) => {
    e.preventDefault();
    if (title.trim() && (await addNote(id, { title: title.trim() }))) setTitle('');
  };
  return html`<${Dialog} title=${project.name} onClose=${closeProject}>
    <section class="manage-section">
      <h3>Description</h3>
      <${Editable} class="description" multiline allowEmpty maxLength=${limits.project_description} value=${project.description}
        placeholder="Add the motivation and scope..." render=${rich}
        onSave=${(description) => saveEntity('project', id, { description })} />
    </section>
    <section class="manage-section">
      <h3>Notes <span class="note-count">${pinned}/${limits.pinned_notes} pinned</span></h3>
      <ul>${notes.map((n) => html`<${NoteRow} key=${n.id} note=${n} limits=${limits} />`)}</ul>
      <form class="manage-add" onSubmit=${add}>
        <input class="field-input" placeholder="New note: one line that states the fact" maxLength=${limits.note_title} value=${title}
          onInput=${(e) => setTitle(e.currentTarget.value)} />
        <button class="pill" type="submit"><${Icon} name="plus" /> Add</button>
      </form>
    </section>
  <//>`;
}
