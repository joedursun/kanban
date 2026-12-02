// App state, the hash router, and the actions that call the API.
import { useEffect, useRef, useState } from 'preact/hooks';
import { api, listen, onApiError } from './api.js';
import { moveInList } from './dnd.js';
import { ACTORS } from './format.js';

let state = {
  meta: null,
  tasks: [],
  projects: [],
  labels: [],
  route: parseHash(location.hash),
  openTask: null,
  manage: false,
  projectPanel: null, // id of the project whose description and notes show in a dialog
  notes: [], // notes of projectPanel
  toast: null,
};
const subs = new Set();

export const getState = () => state;

export function setState(patch) {
  state = { ...state, ...(typeof patch === 'function' ? patch(state) : patch) };
  subs.forEach((fn) => fn());
}

// useStore re-renders the component when the selected value changes.
export function useStore(select) {
  const value = select(state);
  const [, force] = useState(0);
  const last = useRef(value);
  last.current = value;
  useEffect(() => {
    // A change between render and this effect must also re-render.
    const fn = () => !Object.is(select(state), last.current) && force((n) => n + 1);
    subs.add(fn);
    fn();
    return () => subs.delete(fn);
  }, []);
  return value;
}

// Router. The hash is "#/?view=..&assignee=..&project=..&label=..&q=.." or "#/task/K-12?...".

function parseHash(hash) {
  const [path, qs = ''] = hash.replace(/^#/, '').split('?');
  const p = new URLSearchParams(qs);
  const m = path.match(/^\/task\/([^/]+)$/);
  return {
    task: m ? decodeURIComponent(m[1]) : null,
    view: p.get('view') || 'active',
    assignee: Object.hasOwn(ACTORS, p.get('assignee')) ? p.get('assignee') : '',
    project: p.get('project') || '',
    labels: p.getAll('label'),
    q: p.get('q') || '',
  };
}

function formatHash(r) {
  const p = new URLSearchParams();
  if (r.view !== 'active') p.set('view', r.view);
  if (r.assignee) p.set('assignee', r.assignee);
  if (r.project) p.set('project', r.project);
  r.labels.forEach((l) => p.append('label', l));
  if (r.q) p.set('q', r.q);
  const qs = p.toString();
  return '#/' + (r.task ? `task/${r.task}` : '') + (qs ? '?' + qs : '');
}

// navigate changes the route through the hash. onRoute then loads data.
export function navigate(patch) {
  location.hash = formatHash({ ...state.route, ...patch });
}

const filterOf = (r) => ({ view: r.view, assignee: r.assignee, project: r.project, label: r.labels, q: r.q });
const filterKey = (r) => JSON.stringify(filterOf(r));

function onRoute() {
  const prev = state.route;
  const route = parseHash(location.hash);
  setState({ route, openTask: route.task === prev.task ? state.openTask : null });
  if (filterKey(route) !== filterKey(prev)) loadTasks();
  if (route.task !== prev.task) loadOpenTask();
}

// Loads. A sequence number drops responses that a newer request replaced.

let taskSeq = 0;
async function loadTasks() {
  const seq = ++taskSeq;
  try {
    const { tasks } = await api.tasks(filterOf(state.route));
    if (seq === taskSeq) setState({ tasks });
  } catch {
    if (seq === taskSeq) setState({ tasks: [] });
  }
}

let openSeq = 0;
async function loadOpenTask() {
  const key = state.route.task;
  const seq = ++openSeq;
  if (!key) return setState({ openTask: null });
  try {
    const task = await api.task(key);
    if (seq === openSeq) setState({ openTask: task });
  } catch (err) {
    if (seq === openSeq && err.code === 'not_found') navigate({ task: null });
  }
}

let notesSeq = 0;
async function loadNotes() {
  const id = state.projectPanel;
  const seq = ++notesSeq;
  if (!id) return;
  try {
    const { notes } = await api.notes(id);
    if (seq === notesSeq) setState({ notes });
  } catch {
    // The toast shows the error.
  }
}

// loadCatalog loads projects and labels, closes the project dialog of a deleted
// project, and drops filters that point to deleted ones.
async function loadCatalog() {
  const [{ projects }, { labels }] = await Promise.all([api.projects(), api.labels()]);
  setState({ projects, labels });
  if (state.projectPanel && !projects.some((p) => p.id === state.projectPanel)) closeProject();
  const r = state.route;
  const ids = (xs) => xs.map((x) => String(x.id));
  const project = r.project && r.project !== '0' && !ids(projects).includes(r.project) ? '' : r.project;
  const keep = r.labels.filter((l) => ids(labels).includes(l));
  if (project !== r.project || keep.length !== r.labels.length) navigate({ project, labels: keep });
}

// loadMeta loads the board metadata once. The board shows nothing until it loads.
async function loadMeta() {
  if (!state.meta) setState({ meta: await api.meta() });
}

// Notes load after the catalog, so a deleted project closes its dialog before a load of its notes.
const refetchAll = () =>
  Promise.all([loadMeta().catch(() => {}), loadTasks(), loadOpenTask(), loadCatalog().catch(() => {}).then(loadNotes)]);

// refresh merges calls within 50 ms into one refetch.
let refreshTimer;
export function refresh() {
  clearTimeout(refreshTimer);
  refreshTimer = setTimeout(refetchAll, 50);
}

// start loads the board. When the server is down, each reconnect of the
// event stream loads it again, so the page recovers when the server is back.
export function start() {
  onApiError(showToast);
  window.addEventListener('hashchange', onRoute);
  refetchAll();
  listen(refresh);
}

// Toast.

let toastTimer;
export function showToast(text) {
  clearTimeout(toastTimer);
  setState({ toast: text });
  toastTimer = setTimeout(() => setState({ toast: null }), 4000);
}

// Actions. Each one ends with a refresh, which also runs after an error so the
// screen returns to the server state.

async function act(fn) {
  try {
    return await fn();
  } catch {
    return undefined;
  } finally {
    refresh();
  }
}

// putTask stores a task returned by the API in the list and in the panel.
function putTask(task) {
  setState((s) => ({
    tasks: s.tasks.map((t) => (t.id === task.id ? { ...task, checklists: undefined, comments: undefined } : t)),
    openTask: s.openTask?.id === task.id ? task : s.openTask,
  }));
  return task;
}

export const openTask = (key) => navigate({ task: key });
export const closeTask = () => navigate({ task: null });

export function createTask(status, title) {
  const { route, labels } = state;
  const project = route.project && route.project !== '0' ? route.project : '';
  const names = labels.filter((l) => route.labels.includes(String(l.id))).map((l) => l.name);
  return act(async () => {
    const task = await api.createTask({ title, status, assignee: route.assignee, project, labels: names });
    setState((s) => ({ tasks: [...s.tasks, task] }));
  });
}

export const updateTask = (task, patch) => act(async () => putTask(await api.updateTask(task.key, patch)));

// moveTask updates the board first, then calls the API with one anchor.
// Done has no manual order, so a card that enters it goes to the top.
export function moveTask(id, status, beforeId, afterId) {
  const card = state.tasks.find((t) => t.id === id);
  const task = card || state.openTask;
  const done = status === 'done';
  let tasks = state.tasks;
  if (card) {
    const byId = new Map(tasks.map((t) => [t.id, t]));
    byId.set(id, { ...card, status, completed_at: done ? card.completed_at || new Date().toISOString() : null });
    const firstDone = tasks.find((t) => t.status === 'done' && t.id !== id);
    const ids = done ? moveInList([...byId.keys()], id, firstDone?.id) : moveInList([...byId.keys()], id, beforeId, afterId);
    tasks = ids.map((x) => byId.get(x));
  }
  setState((s) => ({ tasks, openTask: s.openTask?.id === id ? { ...s.openTask, status } : s.openTask }));
  const body = { status };
  if (!done && beforeId) body.before_id = beforeId;
  else if (!done && afterId) body.after_id = afterId;
  return act(async () => putTask(await api.moveTask(task.key, body)));
}

export const deleteTask = (task) =>
  act(async () => {
    await api.deleteTask(task.key);
    setState((s) => ({ tasks: s.tasks.filter((t) => t.id !== task.id) }));
    closeTask();
  });

// Checklists. Each call returns the full task.

export const addChecklist = (task) => act(async () => putTask(await api.createChecklist(task.key, { title: 'Checklist', ordered: false, items: [] })));

// checklistSaves holds, per checklist id, the last queued save. It resolves to the checklist after that save.
const checklistSaves = new Map();

// saveChecklist queues a save per checklist. change is a patch of title,
// ordered, or items ([{id?, text}]), or a function that returns the patch for
// the checklist as the save before it left it. Fields that the patch omits keep
// the stored value.
export function saveChecklist(cl, change) {
  const next = (checklistSaves.get(cl.id) || Promise.resolve(cl)).then(async (cur) => {
    const patch = typeof change === 'function' ? change(cur) : change;
    const body = patch.items ? { ...patch, items: patch.items.map(({ id, text }) => ({ id, text })) } : patch;
    const task = await act(async () => putTask(await api.saveChecklist(cl.id, body)));
    return task?.checklists.find((c) => c.id === cl.id) || cur;
  });
  checklistSaves.set(cl.id, next);
  next.then(() => checklistSaves.get(cl.id) === next && checklistSaves.delete(cl.id));
  return next;
}

export const deleteChecklist = (cl) => act(async () => putTask(await api.deleteChecklist(cl.id)));

// setItemDone checks the box first, then calls the API.
export function setItemDone(item, done) {
  setState((s) => ({
    openTask: s.openTask && {
      ...s.openTask,
      checklists: s.openTask.checklists.map((cl) => ({ ...cl, items: cl.items.map((it) => (it.id === item.id ? { ...it, done } : it)) })),
    },
  }));
  return act(async () => putTask(await api.setItemsDone([item.id], done)));
}

// Comments. Each call returns the full task. The server sets the author.

export const addComment = (task, body, parentId) => act(async () => putTask(await api.addComment(task.key, { body, parent_id: parentId })));
export const editComment = (c, body) => act(async () => putTask(await api.editComment(c.id, { body })));
export const deleteComment = (c) => act(async () => putTask(await api.deleteComment(c.id)));

// Projects and labels. kind is "project" or "label".

export const saveEntity = (kind, id, body) => act(() => api[kind].save(id, body));
export const deleteEntity = (kind, id) => act(() => api[kind].remove(id));

// Project notes. The dialog reloads the notes on the refresh after each action.

export function openProject(id) {
  setState({ manage: false, projectPanel: id, notes: [] });
  loadNotes();
}
// closeProject also drops the response of a notes load in flight.
export function closeProject() {
  notesSeq++;
  setState({ projectPanel: null, notes: [] });
}

export const addNote = (pid, body) => act(() => api.createNote(pid, body));
export const saveNote = (id, patch) => act(() => api.saveNote(id, patch));
export const deleteNote = (id) => act(() => api.deleteNote(id));

// countTasks returns how many tasks in all views use a project or label.
export async function countTasks(kind, id) {
  const { tasks } = await api.tasks({ view: 'all', [kind]: String(id) });
  return tasks.length;
}
