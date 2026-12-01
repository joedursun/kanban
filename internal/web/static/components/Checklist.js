// A checklist in the task panel. Structure changes send the full list with
// PUT /api/checklists/{id}. Each change is a function of the list that the
// save before it returned, so quick changes do not undo each other.
// Checkboxes use the done endpoint.
import { useState } from 'preact/hooks';
import { html } from '../html.js';
import { Icon } from '../icons.js';
import { inline } from '../format.js';
import { draggable, dropZone, moveInList } from '../dnd.js';
import { saveChecklist, deleteChecklist, setItemDone } from '../store.js';
import { Editable } from './Editable.js';

// itemType limits item drops to one checklist.
const itemType = (id) => `application/x-kanban-item-${id}`;

// saveItems saves the item list that fn returns for the current list.
const saveItems = (cl, fn) => saveChecklist(cl, (cur) => ({ items: fn(cur.items) }));

function ChecklistItem({ item, index, checklist, blocker, onMove }) {
  const tip = item.blocked && blocker ? `Finish "${blocker.text}" first` : null;
  const onKeyDown = (e) => {
    if (!e.altKey || (e.key !== 'ArrowUp' && e.key !== 'ArrowDown')) return;
    e.preventDefault();
    onMove(item.id, e.key === 'ArrowUp' ? -1 : 1);
  };
  return html`<li class=${`item ${item.done ? 'done' : ''} ${item.blocked ? 'blocked' : ''}`} data-id=${item.id} title=${tip}
    tabindex="0" onKeyDown=${onKeyDown}>
    <span class="grip" title="Drag to reorder, or Alt+Up and Alt+Down" ...${draggable(itemType(checklist.id), item.id)}><${Icon} name="grip" /></span>
    ${checklist.ordered && html`<span class="num">${index + 1}.</span>`}
    <input type="checkbox" checked=${item.done} disabled=${item.blocked} title=${tip}
      onChange=${(e) => setItemDone(item, e.currentTarget.checked)} />
    <${Editable} class="item-text" value=${item.text} render=${inline}
      onSave=${(text) => saveItems(checklist, (items) => items.map((it) => (it.id === item.id ? { ...it, text } : it)))} />
    <button class="icon-btn item-x" title="Delete item" onClick=${() => saveItems(checklist, (items) => items.filter((it) => it.id !== item.id))}>
      <${Icon} name="x" size=${11} />
    </button>
  </li>`;
}

export function Checklist({ checklist: cl }) {
  const [text, setText] = useState('');
  const done = cl.items.filter((it) => it.done).length;
  const blocker = cl.items.find((it) => it.id === cl.next_item_id);

  // reorder saves the items in the order that fn returns for their ids.
  const reorder = (fn) =>
    saveItems(cl, (items) => {
      const byId = new Map(items.map((it) => [it.id, it]));
      return fn([...byId.keys()])
        .map((id) => byId.get(id))
        .filter(Boolean);
    });
  const onMove = (id, step) => {
    if (!cl.items[cl.items.findIndex((it) => it.id === id) + step]) return;
    reorder((ids) => {
      const from = ids.indexOf(id);
      const to = from + step;
      if (to >= 0 && to < ids.length) [ids[from], ids[to]] = [ids[to], ids[from]];
      return ids;
    }).then(() => document.querySelector(`.item[data-id="${id}"]`)?.focus());
  };
  const zone = dropZone({
    type: itemType(cl.id),
    selector: '.item',
    containerKey: cl.id,
    onDrop: ({ id, beforeId, afterId }) => reorder((ids) => moveInList(ids, id, beforeId, afterId)),
  });
  const add = (e) => {
    if (e.key !== 'Enter' || !text.trim()) return;
    const item = { text: text.trim() };
    saveItems(cl, (items) => [...items, item]);
    setText('');
  };
  const remove = () => confirm(`Delete the checklist "${cl.title || 'Checklist'}" and its ${cl.items.length} items?`) && deleteChecklist(cl);

  return html`<section class=${`checklist ${cl.ordered ? 'ordered' : ''}`}>
    <header class="checklist-head">
      <${Editable} class="checklist-title" value=${cl.title} placeholder="Checklist" allowEmpty onSave=${(title) => saveChecklist(cl, { title })} />
      <span class="count">${done}/${cl.items.length}</span>
      <span class="spacer" />
      <label class="toggle" title="Items must be done from the top down">
        <input type="checkbox" checked=${cl.ordered} onChange=${(e) => saveChecklist(cl, { ordered: e.currentTarget.checked })} />
        <span class="toggle-track" /> ordered
      </label>
      <button class="icon-btn" title="Delete checklist" onClick=${remove}><${Icon} name="trash" /></button>
    </header>
    <ul class="items" ...${zone}>
      ${cl.items.map((it, i) => html`<${ChecklistItem} key=${it.id} item=${it} index=${i} checklist=${cl} blocker=${blocker} onMove=${onMove} />`)}
    </ul>
    <input class="field-input add-item" placeholder="Add item, then Enter" value=${text}
      onInput=${(e) => setText(e.currentTarget.value)} onKeyDown=${add} />
  </section>`;
}
