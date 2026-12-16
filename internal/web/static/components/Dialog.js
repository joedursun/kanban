// The modal dialog shell and the close behavior of the side panels.
import { useEffect, useRef } from 'preact/hooks';
import { html } from '../html.js';
import { Icon } from '../icons.js';
import { inTextField } from './Editable.js';

const FOCUSABLE = 'button, input, select, textarea, a[href], [tabindex]:not([tabindex="-1"])';

// keepsEscape reports whether Escape belongs to the field: an Editable, or a text field with typed text.
const keepsEscape = (e) => e.target.matches?.('.editing') || (inTextField(e) && e.target.type !== 'number' && e.target.value !== '');

// Dialog is a modal with a head and a close button. Escape and a press outside close it,
// and Tab stays in it. Focus starts on the element with data-autofocus, else on the dialog.
// On close, focus goes back to the opener, or to the element that fallback(opener) returns
// when the opener is gone or disabled.
// With closeFromField, Escape in a field with text also calls onClose, which must then protect the text.
export function Dialog({ title, onClose, class: cls = '', fallback, closeFromField, children }) {
  const ref = useRef();
  // The key listener lives as long as the dialog, so it reads the onClose of the last render.
  const close = useRef();
  close.current = onClose;
  useEffect(() => {
    // Capture runs first, so Escape does not reach the panel below.
    const onKey = (e) => {
      if (e.key === 'Tab') return trapTab(e, ref.current);
      if (e.key !== 'Escape') return;
      e.preventDefault();
      if (closeFromField || !keepsEscape(e)) close.current();
    };
    window.addEventListener('keydown', onKey, true);
    const opener = document.activeElement;
    (ref.current.querySelector('[data-autofocus]') || ref.current).focus();
    return () => {
      window.removeEventListener('keydown', onKey, true);
      (opener?.isConnected && !opener.disabled ? opener : fallback?.(opener))?.focus();
    };
  }, []);
  return html`<div class="overlay" onMouseDown=${(e) => e.target === e.currentTarget && onClose()}>
    <div class=${`dialog ${cls}`} ref=${ref} tabindex="-1" role="dialog" aria-modal="true" aria-label=${title}>
      <div class="panel-head"><strong>${title}</strong><span class="spacer" />
        <button class="icon-btn" title="Close (Esc)" aria-label="Close" onClick=${onClose}><${Icon} name="x" size=${14} /></button>
      </div>
      ${children}
    </div>
  </div>`;
}

// trapTab moves focus from the last element to the first, and back with Shift.
function trapTab(e, box) {
  const items = [...box.querySelectorAll(FOCUSABLE)].filter((el) => !el.disabled && el.offsetParent);
  if (!items.length) return;
  const first = items[0];
  const last = items.at(-1);
  const at = document.activeElement;
  if (!box.contains(at) || (e.shiftKey ? at === first || at === box : at === last)) {
    e.preventDefault();
    (e.shiftKey ? last : first).focus();
  }
}

// usePanelClose closes a side panel on Escape and on a press outside it. A row or card
// opens its own task instead, and a dialog or toast above the panel keeps it open.
// Focus moves into the panel when loaded becomes true. On close, focus goes back to
// the element that opened the panel, or to the element that fallback returns.
export function usePanelClose(ref, close, loaded, fallback) {
  useEffect(() => {
    // Escape in a text field keeps the panel open, so typed text stays.
    const onKey = (e) => e.key === 'Escape' && !e.defaultPrevented && !inTextField(e) && close();
    document.addEventListener('keydown', onKey);
    const onDown = (e) => {
      if (e.button !== 0 || !e.target.isConnected || ref.current?.contains(e.target)) return;
      if (e.target.closest('.card, .archive-table tbody tr, .overlay, .toast')) return;
      close();
    };
    document.addEventListener('pointerdown', onDown);
    const opener = document.activeElement;
    return () => {
      document.removeEventListener('keydown', onKey);
      document.removeEventListener('pointerdown', onDown);
      (opener?.isConnected && opener !== document.body ? opener : fallback?.())?.focus();
    };
  }, []);
  useEffect(() => {
    if (loaded && !ref.current.contains(document.activeElement)) ref.current.focus();
  }, [loaded]);
}
