// Text and date formatting. Only inline code spans and URLs render, not Markdown.
import { html } from './html.js';

const URL_RE = /(https?:\/\/[^\s<>"']+[^\s<>"'.,;:!?)\]])/g;
const stop = (e) => e.stopPropagation();

function links(text) {
  return text.split(URL_RE).map((part, i) =>
    i % 2 ? html`<a href=${part} target="_blank" rel="noopener noreferrer" onClick=${stop}>${part}</a>` : part,
  );
}

// inline renders `code` spans in monospace. With autolink, URLs outside code become links.
export function inline(text, autolink = false) {
  return text.split(/`([^`\n]+)`/g).map((part, i) => (i % 2 ? html`<code>${part}</code>` : autolink ? links(part) : part));
}

// rich renders text with line breaks, code spans, and links.
export function rich(text) {
  return text.split('\n').map((line, i) => html`${i ? html`<br />` : ''}${inline(line, true)}`);
}

// shortDate returns "Jul 24", with the year when it is not the current year.
export function shortDate(iso) {
  const d = new Date(iso);
  const opts = { month: 'short', day: 'numeric' };
  if (d.getFullYear() !== new Date().getFullYear()) opts.year = 'numeric';
  return d.toLocaleDateString('en-US', opts);
}
