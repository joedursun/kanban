// Editable shows text, and an input on click. While it edits, it keeps its own
// draft, so a refetch does not replace text that the user is typing.
import { useEffect, useRef, useState } from 'preact/hooks';
import { html } from '../html.js';
import { useAttach } from '../attach.js';

// useFocus returns a ref that focuses its element on mount when on is true.
export function useFocus(on = true) {
  const ref = useRef();
  useEffect(() => {
    if (on) ref.current?.focus();
  }, []);
  return ref;
}

// inTextField reports whether a key event comes from a field that takes text.
// Escape there belongs to the field, not to a panel or dialog around it.
export const inTextField = (e) => e.target.matches?.('input:not([type=checkbox]), textarea');

// Enter saves (Cmd or Ctrl+Enter when multiline), blur saves, and Escape cancels.
// Empty text is not saved unless allowEmpty is set. rows is the textarea height when multiline.
// maxLength limits the text length of the input or textarea.
// attach is a task key. With it, a file drop or paste uploads the file and starts the edit.
// A save during an upload waits for the last upload, so no placeholder text is saved.
export function Editable({ value, onSave, multiline, rows = 6, allowEmpty, maxLength, placeholder = '', render, attach, class: cls = '' }) {
  const [draft, setDraft] = useState(null);
  const ref = useRef();
  // session is the edit in progress: its latest text, and value and onSave from its start.
  // A save after an unmount uses it, so the save goes to the task that the edit started on.
  const session = useRef(null);
  const saveAfter = useRef(false);
  const atEnd = useRef(false);
  const put = (text) => {
    session.current.text = text;
    setDraft(text);
  };
  const uploads = useAttach({
    taskKey: attach,
    ref,
    setText: (fn) => session.current && put(fn(session.current.text)),
    onStart: () => session.current || begin(true),
  });
  const attachProps = attach ? uploads.props : {};

  // A click selects all text. An edit that a drop or paste starts puts the cursor at the end.
  useEffect(() => {
    const el = ref.current;
    if (draft !== null && document.activeElement !== el) {
      el.focus();
      if (atEnd.current) el.setSelectionRange(el.value.length, el.value.length);
      else el.select?.();
    }
  }, [draft !== null]);

  const begin = (end = false) => {
    atEnd.current = end;
    session.current = { value, onSave, text: value };
    setDraft(value);
  };
  // save calls onSave of session s when its text changed.
  const save = (s) => {
    const text = multiline ? s.text : s.text.trim();
    if (text !== s.value && (allowEmpty || text.trim())) s.onSave(text);
  };
  const end = (ok) => {
    const s = session.current;
    if (!s) return;
    if (ok && uploads.pending) {
      saveAfter.current = true;
      return;
    }
    session.current = null;
    saveAfter.current = false;
    setDraft(null);
    if (ok) save(s);
  };
  useEffect(() => {
    if (!uploads.pending && saveAfter.current) end(true);
  }, [uploads.pending]);
  // An unmount during a waiting save, such as a close of the panel, saves after the uploads end.
  useEffect(
    () => () => {
      const s = session.current;
      if (s && saveAfter.current) uploads.idle().then(() => save(s));
    },
    [],
  );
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
    return html`<div class=${`editable ${cls} ${empty ? 'placeholder' : ''}`} tabindex="0" onClick=${() => begin()} ...${attachProps}
      onKeyDown=${(e) => e.key === 'Enter' && (e.preventDefault(), begin())}>${empty ? placeholder : render ? render(value) : value}</div>`;
  }
  const props = {
    ...attachProps,
    ref,
    class: `editing ${cls}`,
    value: draft,
    onInput: (e) => put(e.currentTarget.value),
    onFocus: () => (saveAfter.current = false),
    onBlur: () => end(true),
    onKeyDown,
  };
  if (maxLength) props.maxLength = maxLength;
  return multiline ? html`<textarea rows=${rows} ...${props} />` : html`<input ...${props} />`;
}
