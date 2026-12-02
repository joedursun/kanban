// Editable shows text, and an input on click. While it edits, it keeps its own
// draft, so a refetch does not replace text that the user is typing.
import { useEffect, useRef, useState } from 'preact/hooks';
import { html } from '../html.js';

// useFocus returns a ref that focuses its element on mount.
export function useFocus() {
  const ref = useRef();
  useEffect(() => ref.current?.focus(), []);
  return ref;
}

// inTextField reports whether a key event comes from a field that takes text.
// Escape there belongs to the field, not to a panel or dialog around it.
export const inTextField = (e) => e.target.matches?.('input:not([type=checkbox]), textarea');

// Enter saves (Cmd or Ctrl+Enter when multiline), blur saves, and Escape cancels.
// Empty text is not saved unless allowEmpty is set. rows is the textarea height when multiline.
// maxLength limits the text length of the input or textarea.
export function Editable({ value, onSave, multiline, rows = 6, allowEmpty, maxLength, placeholder = '', render, class: cls = '' }) {
  const [draft, setDraft] = useState(null);
  const ref = useRef();
  const editing = useRef(false);

  useEffect(() => {
    if (draft !== null && document.activeElement !== ref.current) {
      ref.current.focus();
      ref.current.select?.();
    }
  }, [draft !== null]);

  const begin = () => {
    editing.current = true;
    setDraft(value);
  };
  const end = (save) => {
    if (!editing.current) return;
    editing.current = false;
    const text = multiline ? draft : draft.trim();
    setDraft(null);
    if (save && text !== value && (allowEmpty || text.trim())) onSave(text);
  };
  const onKeyDown = (e) => {
    e.stopPropagation();
    if (e.key === 'Escape') end(false);
    else if (e.key === 'Enter' && (!multiline || e.metaKey || e.ctrlKey)) {
      e.preventDefault();
      end(true);
    }
  };

  if (draft === null) {
    const empty = !value;
    return html`<div class=${`editable ${cls} ${empty ? 'placeholder' : ''}`} tabindex="0" onClick=${begin}
      onKeyDown=${(e) => e.key === 'Enter' && (e.preventDefault(), begin())}>${empty ? placeholder : render ? render(value) : value}</div>`;
  }
  const props = { ref, class: `editing ${cls}`, value: draft, onInput: (e) => setDraft(e.currentTarget.value), onBlur: () => end(true), onKeyDown };
  if (maxLength) props.maxLength = maxLength;
  return multiline ? html`<textarea rows=${rows} ...${props} />` : html`<input ...${props} />`;
}
