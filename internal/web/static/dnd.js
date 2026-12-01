// Native drag and drop for cards and checklist items.
// The drag type names the list kind, so a card never drops into a checklist.
// dataTransfer data is not readable during dragover, so the dragged element keeps a class.

let line;

function showLine(rect, y) {
  if (!line) {
    line = document.createElement('div');
    line.className = 'drop-line';
    document.body.append(line);
  }
  Object.assign(line.style, { display: 'block', left: rect.left + 'px', width: rect.width + 'px', top: y - 1 + 'px' });
}

function hideLine() {
  if (line) line.style.display = 'none';
}

// draggable returns the props for an element that starts a drag. The dragged
// item is the closest element with data-id, so a handle inside a row works.
export function draggable(type, id) {
  return {
    draggable: true,
    onDragStart: (e) => {
      e.stopPropagation();
      const el = e.currentTarget.closest('[data-id]');
      e.dataTransfer.setData(type, String(id));
      e.dataTransfer.effectAllowed = 'move';
      if (el !== e.currentTarget) e.dataTransfer.setDragImage(el, 12, 12);
      el.classList.add('dragging');
    },
    onDragEnd: (e) => {
      e.currentTarget.closest('[data-id]').classList.remove('dragging');
      document.querySelectorAll('.drop-over').forEach((el) => el.classList.remove('drop-over'));
      hideLine();
    },
  };
}

// slot finds the drop point from the pointer Y and the midpoint of each item.
function slot(container, selector, y) {
  const items = [...container.querySelectorAll(selector)].filter((el) => !el.classList.contains('dragging'));
  const i = items.findIndex((el) => {
    const r = el.getBoundingClientRect();
    return y < r.top + r.height / 2;
  });
  const before = i < 0 ? null : items[i];
  const after = i < 0 ? items.at(-1) : items[i - 1];
  return { before, after };
}

const idOf = (el) => (el ? Number(el.dataset.id) : null);

// dropZone returns the props for a list that accepts drops.
// onDrop gets {id, beforeId, afterId, containerKey}. With noLine the zone shows no line.
export function dropZone({ type, selector, containerKey, noLine, onDrop }) {
  const accepts = (e) => e.dataTransfer.types.includes(type);
  const leave = (e) => {
    if (e.currentTarget.contains(e.relatedTarget)) return;
    e.currentTarget.classList.remove('drop-over');
    hideLine();
  };
  return {
    onDragOver: (e) => {
      if (!accepts(e)) return;
      e.preventDefault();
      e.dataTransfer.dropEffect = 'move';
      const zone = e.currentTarget;
      zone.classList.add('drop-over');
      if (noLine) return hideLine();
      const { before, after } = slot(zone, selector, e.clientY);
      const ref = before || after;
      if (!ref) return showLine(zone.getBoundingClientRect(), zone.getBoundingClientRect().top + 4);
      const r = ref.getBoundingClientRect();
      showLine(r, before ? r.top - 3 : r.bottom + 3);
    },
    onDragLeave: leave,
    onDrop: (e) => {
      if (!accepts(e)) return;
      e.preventDefault();
      e.currentTarget.classList.remove('drop-over');
      hideLine();
      const { before, after } = slot(e.currentTarget, selector, e.clientY);
      onDrop({ id: Number(e.dataTransfer.getData(type)), beforeId: idOf(before), afterId: idOf(after), containerKey });
    },
  };
}

// moveInList returns ids with id placed before beforeId, or after afterId, or at the end.
export function moveInList(ids, id, beforeId, afterId) {
  const rest = ids.filter((x) => x !== id);
  const at = beforeId ? rest.indexOf(beforeId) : afterId ? rest.indexOf(afterId) + 1 : rest.length;
  rest.splice(at < 0 ? rest.length : at, 0, id);
  return rest;
}
