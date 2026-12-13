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

// caretOffset maps the caret that a click puts in the rendered text of el to an index in value.
// The rendered text has no code marks and no attachment paths, so the match is by line, then by character.
function caretOffset(el, value) {
  const sel = getSelection();
  if (!sel.rangeCount || !el.contains(sel.focusNode)) return value.length;
  const range = document.createRange();
  range.selectNodeContents(el);
  range.setEnd(sel.focusNode, sel.focusOffset);
  const breaks = [...el.querySelectorAll('br')].filter((br) => range.intersectsNode(br));
  if (breaks.length) range.setStartAfter(breaks.at(-1));
  let at = value.split('\n').slice(0, breaks.length).reduce((n, line) => n + line.length + 1, 0);
  const lineEnd = (value.indexOf('\n', at) + 1 || value.length + 1) - 1;
  for (const c of range.toString()) {
    const i = value.indexOf(c, at);
    if (i < 0 || i >= lineEnd) return lineEnd;
    at = i + 1;
  }
  return at;
}

// keepScroll reads the scroll position of each ancestor of el. The returned function restores them.
function keepScroll(el) {
  const tops = [];
  for (let p = el.parentElement; p; p = p.parentElement) tops.push([p, p.scrollTop]);
  return () => tops.forEach(([p, top]) => p.scrollTop !== top && (p.scrollTop = top));
}

// A click starts the edit with the cursor at the click position. A drag selects the shown text and starts no edit.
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
  // caret is the cursor index at the start of the edit. null selects all text.
  const caret = useRef(null);
  // view is the element that shows the text. restoreScroll holds the scroll positions at the start of the edit.
  const view = useRef();
  const restoreScroll = useRef(null);
  const put = (text) => {
    session.current.text = text;
    setDraft(text);
  };
  const uploads = useAttach({
    taskKey: attach,
    ref,
    setText: (fn) => session.current && put(fn(session.current.text)),
    onStart: () => session.current || begin(value.length),
  });
  const attachProps = attach ? uploads.props : {};

  useEffect(() => {
    const el = ref.current;
    if (draft !== null && document.activeElement !== el) {
      el.focus();
      if (caret.current === null) el.select();
      else el.setSelectionRange(caret.current, caret.current);
    }
  }, [draft !== null]);
  // The textarea is as high as its text, so the cursor is in view and the text does not scroll.
  // The measurement makes the textarea short for a moment, and the focus can scroll the page.
  // Thus the ancestors get their scroll positions back.
  useEffect(() => {
    const el = ref.current;
    if (draft === null) return;
    const restore = restoreScroll.current ?? keepScroll(el);
    restoreScroll.current = null;
    if (multiline) {
      el.style.height = 'auto';
      el.style.height = `${el.scrollHeight + el.offsetHeight - el.clientHeight}px`;
    }
    restore();
  }, [draft]);

  const begin = (at = null) => {
    caret.current = at;
    restoreScroll.current = view.current && keepScroll(view.current);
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
    return html`<div class=${`editable ${cls} ${empty ? 'placeholder' : ''}`} tabindex="0" ref=${view} ...${attachProps}
      onClick=${(e) => getSelection().isCollapsed && begin(caretOffset(e.currentTarget, value))}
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
