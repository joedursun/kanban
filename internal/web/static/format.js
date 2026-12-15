// Text and date formatting. Only inline code spans, URLs and attachment references render, not Markdown.
import { html } from './html.js';
import { Icon } from './icons.js';

// ACTORS maps an author or assignee id to its display name.
export const ACTORS = { user: 'You', agent: 'Agent' };

const URL_RE = /(https?:\/\/[^\s<>"']+[^\s<>"'.,;:!?)\]])/g;
// stop keeps a click from reaching the row or card around it.
export const stop = (e) => e.stopPropagation();

function links(text) {
  return text.split(URL_RE).map((part, i) =>
    i % 2 ? html`<a href=${part} target="_blank" rel="noopener noreferrer" onClick=${stop}>${part}</a>` : part,
  );
}

// ATT_RE matches ![name](/api/attachments/N) for an image and [name](/api/attachments/N) for a file.
const ATT_RE = /(!?)\[([^\]\n]*)\]\(\/api\/attachments\/(\d+)\)/g;

function attachment(image, name, id) {
  const url = `/api/attachments/${id}`;
  return image
    ? html`<a href=${url} target="_blank" rel="noopener" onClick=${stop}><img class="attachment-img" src=${url} alt=${name} loading="lazy" /></a>`
    : html`<a class="attachment-link" href=${url} target="_blank" rel="noopener" onClick=${stop}><${Icon} name="file" />${name}</a>`;
}

// refs renders attachment references and links. split gives text and the three groups of each match.
function refs(text) {
  const parts = text.split(ATT_RE);
  const out = [];
  for (let i = 0; i < parts.length; i += 4) {
    out.push(links(parts[i]));
    if (i + 3 < parts.length) out.push(attachment(parts[i + 1], parts[i + 2], parts[i + 3]));
  }
  return out;
}

// inline renders `code` spans in monospace. With autolink, attachment references and URLs outside code render too.
export function inline(text, autolink = false) {
  return text.split(/`([^`\n]+)`/g).map((part, i) => (i % 2 ? html`<code>${part}</code>` : autolink ? refs(part) : part));
}

// rich renders text with line breaks, code spans, attachments, and links.
export function rich(text) {
  return text.split('\n').map((line, i) => html`${i ? html`<br />` : ''}${inline(line, true)}`);
}

// dateOpts returns the month and day options, with the year when d is not in the current year.
function dateOpts(d) {
  const opts = { month: 'short', day: 'numeric' };
  if (d.getFullYear() !== new Date().getFullYear()) opts.year = 'numeric';
  return opts;
}

// shortDate returns "Jul 24", with the year when it is not the current year.
export function shortDate(iso) {
  const d = new Date(iso);
  return d.toLocaleDateString('en-US', dateOpts(d));
}

// shortDateTime returns "Jul 24, 3:04 PM", with the year when it is not the current year.
export function shortDateTime(iso) {
  const d = new Date(iso);
  return d.toLocaleString('en-US', { ...dateOpts(d), hour: 'numeric', minute: '2-digit' });
}

// plural returns "1 ticket" or "1,000 tickets".
export const plural = (n, word) => `${n.toLocaleString('en-US')} ${word}${n === 1 ? '' : 's'}`;
