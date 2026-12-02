// The comment threads of a task in the task panel. A thread is a comment and its replies, one level deep.
// Drafts live in component state, so a refetch does not replace text that the user is typing.
import { useRef, useState } from 'preact/hooks';
import { html } from '../html.js';
import { Icon } from '../icons.js';
import { ACTORS, rich, shortDateTime } from '../format.js';
import { addComment, editComment, deleteComment } from '../store.js';
import { Editable, useFocus } from './Editable.js';
import { useAttach } from '../attach.js';

// fullDate uses the same locale as shortDateTime.
const fullDate = (iso) => new Date(iso).toLocaleString('en-US');

// Composer adds a comment, or a reply to parent. Cmd or Ctrl+Enter submits. Escape closes an empty reply.
// One request runs at a time, so a second submit cannot post the comment twice.
// The textarea is read-only while the request runs, so the clear after it loses no typed text.
// Submit waits for file uploads, so the comment has no placeholder text.
function Composer({ task, parent, onClose }) {
  const [text, setText] = useState('');
  const [busy, setBusy] = useState(false);
  // The ref blocks a second submit before the next render sees busy.
  const inFlight = useRef(false);
  const ref = useFocus(!!parent);
  const uploads = useAttach({ taskKey: task.key, ref, setText });
  const submit = async () => {
    if (inFlight.current || uploads.pending || !text.trim()) return;
    inFlight.current = true;
    setBusy(true);
    const ok = await addComment(task, text, parent?.id);
    inFlight.current = false;
    setBusy(false);
    if (!ok) return;
    setText('');
    onClose?.();
  };
  const onKeyDown = (e) => {
    if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
      e.preventDefault();
      submit();
    } else if (e.key === 'Escape' && parent && !text) {
      e.preventDefault();
      onClose();
    }
  };
  return html`<div class="composer">
    <textarea class="field-input comment-input" rows="2" ref=${ref} readOnly=${busy} placeholder=${parent ? 'Reply...' : 'Add a comment...'}
      value=${text} onInput=${(e) => setText(e.currentTarget.value)} onKeyDown=${onKeyDown} ...${uploads.props} />
    <div class="composer-actions">
      <button class="pill" title="Cmd or Ctrl+Enter" disabled=${busy || uploads.pending > 0 || !text.trim()} onClick=${submit}>${parent ? 'Reply' : 'Comment'}</button>
    </div>
  </div>`;
}

// CommentItem shows one comment. A click on the body edits it. replies is the reply count of a top-level comment.
function CommentItem({ taskKey, comment: c, replies = 0 }) {
  const what = replies ? `this comment and its ${replies} ${replies === 1 ? 'reply' : 'replies'}` : 'this comment';
  const remove = () => confirm(`Delete ${what}?`) && deleteComment(c);
  return html`<div class="comment">
    <div class="comment-head">
      <span class="comment-author">${ACTORS[c.author] || c.author}</span>
      <span class="muted" title=${fullDate(c.created_at)}>${shortDateTime(c.created_at)}</span>
      ${c.edited_at && html`<span class="muted" title=${`Edited ${fullDate(c.edited_at)}`}>edited</span>`}
      <span class="spacer" />
      <button class="icon-btn item-x" title="Delete comment" onClick=${remove}><${Icon} name="trash" size=${11} /></button>
    </div>
    <${Editable} class="comment-body" multiline rows=${3} attach=${taskKey} value=${c.body} render=${rich} onSave=${(body) => editComment(c, body)} />
  </div>`;
}

function Thread({ task, thread, replying, onReply, onClose }) {
  return html`<div class="thread">
    <${CommentItem} taskKey=${task.key} comment=${thread} replies=${thread.replies.length} />
    ${(thread.replies.length > 0 || replying) &&
    html`<div class="replies">
      ${thread.replies.map((r) => html`<${CommentItem} key=${r.id} taskKey=${task.key} comment=${r} />`)}
      ${replying && html`<${Composer} task=${task} parent=${thread} onClose=${onClose} />`}
    </div>`}
    ${!replying && html`<button class="pill ghost reply-btn" onClick=${onReply}>Reply</button>`}
  </div>`;
}

export function Comments({ task }) {
  // replyTo is the id of the one thread with an open reply box.
  const [replyTo, setReplyTo] = useState(null);
  return html`<section class="comments">
    <header class="checklist-head">
      <span class="checklist-title">Comments</span>
      <span class="count">${task.comment_count}</span>
    </header>
    ${task.comments.length === 0 && html`<div class="muted">No comments yet.</div>`}
    ${task.comments.map(
      (th) => html`<${Thread} key=${th.id} task=${task} thread=${th} replying=${replyTo === th.id}
        onReply=${() => setReplyTo(th.id)} onClose=${() => setReplyTo(null)} />`,
    )}
    <${Composer} task=${task} />
  </section>`;
}
