// Toast shows the last error message for a few seconds.
import { html } from '../html.js';
import { useStore, setState } from '../store.js';

export function Toast() {
  const text = useStore((s) => s.toast);
  if (!text) return null;
  return html`<div class="toast" role="alert" onClick=${() => setState({ toast: null })}>${text}</div>`;
}
