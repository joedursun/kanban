// Drop and paste of files into a text field. Each file uploads to the task, and a
// reference to it goes into the text at the cursor. format.js renders the reference.
import { useRef, useState } from 'preact/hooks';
import { api } from './api.js';
import { getState, showToast } from './store.js';

// hasFiles reports whether a drag event carries files.
export const hasFiles = (e) => !!e.dataTransfer?.types.includes('Files');

// attachmentText returns the reference that format.js renders as an image or a file link.
export const attachmentText = (att) => `${att.content_type.startsWith('image/') ? '!' : ''}[${att.name}](${att.url})`;

// seq makes each placeholder unique, so a finished upload replaces only its own placeholder.
let seq = 0;

// insertAt puts s into text at index at. With no index, s goes on a new line at the end.
function insertAt(text, s, at) {
  if (at == null) return text && !text.endsWith('\n') ? `${text}\n${s}` : text + s;
  return text.slice(0, at) + s + text.slice(at);
}

// useAttach returns the event props for a text field, the count of uploads in progress,
// and idle, which returns a promise that resolves when the current uploads end.
// ref is the text field. setText takes an update function. onStart runs before the text changes.
// The insert goes at the cursor when the field has focus, else at the end.
export function useAttach({ taskKey, ref, setText, onStart }) {
  const [pending, setPending] = useState(0);
  const inflight = useRef(new Set());

  const upload = async (file, placeholder) => {
    let text = '';
    try {
      text = attachmentText(await api.uploadAttachment(taskKey, file));
    } catch {
      // The toast shows the error.
    }
    setText((t) => t.replace(placeholder, () => text));
    setPending((n) => n - 1);
  };

  const add = (e, files) => {
    if (!files?.length) return;
    e.preventDefault();
    if (ref.current?.readOnly) return;
    const limit = getState().meta.limits.attachment;
    const ok = [...files].filter((f) => f.size <= limit);
    if (ok.length < files.length) showToast(`A file is larger than ${limit >> 20} MB`);
    if (!ok.length) return;
    const el = ref.current;
    const at = el && document.activeElement === el ? el.selectionEnd : null;
    const holders = ok.map((f) => `[Uploading ${f.name}… ${++seq}]()`);
    onStart?.();
    setText((t) => insertAt(t, holders.join('\n'), at));
    setPending((n) => n + ok.length);
    ok.forEach((f, i) => {
      const p = upload(f, holders[i]).finally(() => inflight.current.delete(p));
      inflight.current.add(p);
    });
  };

  const props = {
    onDragOver: (e) => {
      if (!hasFiles(e)) return;
      e.preventDefault();
      e.dataTransfer.dropEffect = 'copy';
      e.currentTarget.classList.add('file-over');
    },
    onDragLeave: (e) => {
      if (!e.currentTarget.contains(e.relatedTarget)) e.currentTarget.classList.remove('file-over');
    },
    onDrop: (e) => {
      e.currentTarget.classList.remove('file-over');
      if (hasFiles(e)) add(e, e.dataTransfer.files);
    },
    // A paste with plain text keeps the default behavior, also when it has a file, such as a copy from a spreadsheet.
    // An image copied from a web page has text/html and a file but no plain text, so it uploads.
    onPaste: (e) => {
      if (!e.clipboardData?.types.includes('text/plain')) add(e, e.clipboardData?.files);
    },
  };
  const idle = () => Promise.all(inflight.current);
  return { props, pending, idle };
}
