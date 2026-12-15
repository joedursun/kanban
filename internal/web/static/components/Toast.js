// Toast shows the last error, or an info message with an optional Undo, for a few seconds.
import { html } from '../html.js';
import { Icon } from '../icons.js';
import { inline } from '../format.js';
import { useStore, setState } from '../store.js';

export function Toast() {
  const toast = useStore((s) => s.toast);
  if (!toast) return null;
  const dismiss = () => setState({ toast: null });
  if (toast.kind !== 'info') return html`<div class="toast" role="alert" onClick=${dismiss}>${inline(toast.text)}</div>`;
  const undo = () => (dismiss(), toast.undo());
  return html`<div class="toast info" role="status">
    <span>${inline(toast.text)}</span>
    ${toast.undo && html`<button class="pill" onClick=${undo}>Undo</button>`}
    <button class="icon-btn" title="Dismiss" aria-label="Dismiss" onClick=${dismiss}><${Icon} name="x" size=${14} /></button>
  </div>`;
}
