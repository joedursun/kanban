// REST calls and the SSE stream. Each call returns the decoded JSON body.

let onError = () => {};

// onApiError sets the function that shows a failed call to the user.
export function onApiError(fn) {
  onError = fn;
}

// quiet lists error codes that the caller shows by itself.
async function request(method, path, body, quiet = []) {
  const opts = { method, headers: {} };
  // A Blob, such as a File, goes as the raw body.
  if (body instanceof Blob) {
    opts.body = body;
  } else if (body !== undefined) {
    opts.headers['Content-Type'] = 'application/json';
    opts.body = JSON.stringify(body);
  }
  let res;
  try {
    res = await fetch('/api' + path, opts);
  } catch (err) {
    onError('Cannot reach the server');
    throw err;
  }
  if (res.status === 204) return null;
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    const msg = data.error?.message || `${method} ${path} failed with ${res.status}`;
    if (!quiet.includes(data.error?.code)) onError(msg);
    const err = new Error(msg);
    err.code = data.error?.code;
    throw err;
  }
  return data;
}

// query builds "?a=1&b=2" from an object. Array values repeat the key. Empty values are left out.
function query(params) {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    for (const x of [].concat(v ?? [])) if (x !== '') q.append(k, x);
  }
  const s = q.toString();
  return s ? '?' + s : '';
}

// entity returns save and remove calls for /api/projects, /api/labels or /api/roles.
function entity(path) {
  return {
    save: (id, body) => (id ? request('PATCH', `${path}/${id}`, body) : request('POST', path, body)),
    remove: (id) => request('DELETE', `${path}/${id}`),
  };
}

export const api = {
  meta: () => request('GET', '/meta'),
  tasks: (filter) => request('GET', '/tasks' + query(filter)),
  task: (key) => request('GET', `/tasks/${key}`, undefined, ['not_found']),
  createTask: (body) => request('POST', '/tasks', body),
  updateTask: (key, body) => request('PATCH', `/tasks/${key}`, body),
  moveTask: (key, body) => request('POST', `/tasks/${key}/move`, body),
  deleteTask: (key) => request('DELETE', `/tasks/${key}`),
  createChecklist: (key, body) => request('POST', `/tasks/${key}/checklists`, body),
  saveChecklist: (id, body) => request('PUT', `/checklists/${id}`, body),
  deleteChecklist: (id) => request('DELETE', `/checklists/${id}`),
  setItemsDone: (ids, done) => request('POST', '/checklist-items/done', { item_ids: ids, done }),
  addComment: (key, body) => request('POST', `/tasks/${key}/comments`, body),
  editComment: (id, body) => request('PATCH', `/comments/${id}`, body),
  deleteComment: (id) => request('DELETE', `/comments/${id}`),
  uploadAttachment: (key, file) => request('POST', `/tasks/${key}/attachments` + query({ name: file.name }), file),
  projects: () => request('GET', '/projects'),
  labels: () => request('GET', '/labels'),
  project: entity('/projects'),
  notes: (pid) => request('GET', `/projects/${pid}/notes`),
  createNote: (pid, body) => request('POST', `/projects/${pid}/notes`, body),
  saveNote: (id, body) => request('PATCH', `/notes/${id}`, body),
  deleteNote: (id) => request('DELETE', `/notes/${id}`),
  label: entity('/labels'),
  roles: () => request('GET', '/roles'),
  role: entity('/roles'),
  settings: () => request('GET', '/settings'),
  saveSettings: (body) => request('PATCH', '/settings', body),
  archiveStatus: () => request('GET', '/archive/status'),
  archivePreview: (params) => request('GET', '/archive/preview' + query(params)),
  // status limits the archive to tasks that are still in that column. A single task sends none.
  archive: (ids, status) => request('POST', '/archive', { ids, status }),
  archiveList: (filter) => request('GET', '/archive' + query(filter)),
  archivedTask: (key) => request('GET', `/archive/${key}`, undefined, ['not_found', 'unavailable']),
  restore: (ids) => request('POST', '/archive/restore', { ids }),
  restoreOne: (key) => request('POST', `/archive/${key}/restore`),
  deleteArchived: (ids) => request('POST', '/archive/delete', { ids }),
};

// listen calls onChange after each server change and after each (re)connect.
// EventSource retries by itself. A stream that the browser closed is opened again.
// A hidden page closes its stream, so a page in the back/forward cache does not
// hold one of the browser's few connections to the server.
export function listen(onChange) {
  let es;
  const open = () => {
    es = new EventSource('/api/events');
    es.addEventListener('open', onChange);
    es.addEventListener('change', onChange);
    es.addEventListener('error', () => {
      if (es.readyState === EventSource.CLOSED) setTimeout(open, 2000);
    });
  };
  window.addEventListener('pagehide', () => es.close());
  window.addEventListener('pageshow', (e) => e.persisted && open());
  open();
}
