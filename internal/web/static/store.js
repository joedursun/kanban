// App state, the hash router, and the actions that call the API.
import { useEffect, useRef, useState } from 'preact/hooks';
import { api, listen, onApiError } from './api.js';
import { moveInList } from './dnd.js';
import { ACTORS, plural } from './format.js';

let state = {
  meta: null,
  tasks: [],
  projects: [],
  labels: [],
  roles: [],
  route: parseHash(location.hash),
  openTask: null,
  manage: false,
  projectPanel: null, // id of the project whose description and notes show in a dialog
  notes: [], // notes of projectPanel
  toast: null, // {text, kind: 'error' or 'info', undo}
  archive: { key: '', tasks: [], total: 0, next: '' }, // loaded pages of the archive view; key is the filter
  selected: [], // ids of the selected archive rows
  openArchived: null, // archived task in the read-only panel
  dialog: null, // {kind: 'archive', status} or {kind: 'delete', ids}
  settings: null,
  archiveStatus: null,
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
// The archive view adds date (archived or created), from and to. The settings page is "#/settings".

function parseHash(hash) {
  const [path, qs = ''] = hash.replace(/^#/, '').split('?');
  const p = new URLSearchParams(qs);
  const m = path.match(/^\/task\/([^/]+)$/);
  return {
    page: path === '/settings' ? 'settings' : 'board',
    task: m ? decodeURIComponent(m[1]) : null,
    view: p.get('view') || 'active',
    assignee: Object.hasOwn(ACTORS, p.get('assignee')) ? p.get('assignee') : '',
    project: p.get('project') || '',
    labels: p.getAll('label'),
    q: p.get('q') || '',
    date: p.get('date') === 'created' ? 'created' : 'archived',
    from: p.get('from') || '',
    to: p.get('to') || '',
  };
}

function formatHash(r) {
  if (r.page === 'settings') return '#/settings';
  const p = new URLSearchParams();
  if (r.view !== 'active') p.set('view', r.view);
  if (r.assignee) p.set('assignee', r.assignee);
  if (r.project) p.set('project', r.project);
  r.labels.forEach((l) => p.append('label', l));
  if (r.q) p.set('q', r.q);
  if (r.date !== 'archived') p.set('date', r.date);
  if (r.from) p.set('from', r.from);
  if (r.to) p.set('to', r.to);
  const qs = p.toString();
  return '#/' + (r.task ? `task/${r.task}` : '') + (qs ? '?' + qs : '');
}

// NO_FILTERS clears every filter of the board and the archive.
export const NO_FILTERS = { assignee: '', project: '', labels: [], q: '', from: '', to: '' };

// navigate changes the route through the hash. onRoute then loads data. A patch with no page goes to the board.
export function navigate(patch) {
  location.hash = formatHash({ ...state.route, page: 'board', ...patch });
}

export const isArchive = (r) => r.page === 'board' && r.view === 'archive';

const filterOf = (r) => ({ view: r.view, assignee: r.assignee, project: r.project, label: r.labels, q: r.q });

// localMidnight returns the RFC3339 instant of local midnight on the date "YYYY-MM-DD", plus days.
function localMidnight(date, days = 0) {
  const [y, m, d] = date.split('-').map(Number);
  return new Date(y, m - 1, d + days).toISOString();
}

// archiveFilterOf is the query of GET /api/archive. "to" is inclusive in the UI and exclusive in the API.
function archiveFilterOf(r) {
  const f = { q: r.q, project: r.project, label: r.labels };
  if (r.from) f[`${r.date}_from`] = localMidnight(r.from);
  if (r.to) f[`${r.date}_to`] = localMidnight(r.to, 1);
  return f;
}

// dataKey changes when the main area must load other data.
function dataKey(r) {
  if (r.page === 'settings') return 'settings';
  return JSON.stringify(isArchive(r) ? ['archive', archiveFilterOf(r)] : filterOf(r));
}

function onRoute() {
  const prev = state.route;
  const route = parseHash(location.hash);
  const sameTask = route.task === prev.task && isArchive(route) === isArchive(prev);
  setState({ route, openTask: sameTask ? state.openTask : null, openArchived: sameTask ? state.openArchived : null });
  // A dialog counts the tasks of one filter, so a new filter closes it.
  if (dataKey(route) !== dataKey(prev)) {
    setState({ dialog: null });
    loadView(false);
  }
  if (!sameTask) loadOpenTask(false);
}

// Loads. A sequence number drops responses that a newer request replaced.
// A failed reload of the same filter keeps the data on the screen, and the toast shows the error.

let taskSeq = 0;
let tasksKey = '';
async function loadTasks() {
  const seq = ++taskSeq;
  const key = dataKey(state.route);
  try {
    const { tasks } = await api.tasks(filterOf(state.route));
    if (seq === taskSeq) setState({ tasks });
    tasksKey = key;
  } catch {
    if (seq === taskSeq && key !== tasksKey) setState({ tasks: [] });
  }
}

// loadOpenTask loads the task of the panel. On the first open, a key that is not on the
// board but is in the archive opens the archived task, so links to archived tasks still work.
// On a refresh of a panel that shows the task, a task that left the board closes the panel and keeps the filters.
let openSeq = 0;
async function loadOpenTask(refresh) {
  const route = state.route;
  const key = route.task;
  const seq = ++openSeq;
  if (!key) return setState({ openTask: null, openArchived: null });
  const archived = isArchive(route);
  const shown = refresh && (archived ? state.openArchived : state.openTask)?.key === key;
  try {
    const task = await (archived ? api.archivedTask(key) : api.task(key));
    if (seq === openSeq) setState(archived ? { openArchived: task } : { openTask: task });
  } catch (err) {
    if (seq !== openSeq || !['not_found', 'unavailable'].includes(err.code)) return;
    let found = false;
    let why = err;
    if (!archived && err.code === 'not_found') {
      try {
        found = !!(await api.archivedTask(key));
      } catch (e) {
        if (e.code !== 'not_found') why = e;
      }
    }
    if (seq !== openSeq) return;
    if (found && !shown) return navigate({ ...NO_FILTERS, view: 'archive', task: key });
    navigate({ task: null });
    if (found) showInfo(`${key} was archived`);
    else if (!archived || why.code !== 'unavailable') showToast(why.message);
  }
}

// ARCHIVE_PAGE is the size of the first page and of each "Show more".
export const ARCHIVE_PAGE = 50;
const BAD_STATES = ['missing', 'damaged', 'too_new', 'foreign'];
export const archiveBroken = (status) => BAD_STATES.includes(status?.state);

// loadArchive loads the archive view. With keep and the same filter, it loads as many
// rows as are shown and keeps the selection of rows that are still there.
// In a bad archive state it loads no rows, and the view shows the status message.
let archiveSeq = 0;
async function loadArchive(keep) {
  const r = state.route;
  const key = dataKey(r);
  const seq = ++archiveSeq;
  const same = keep && key === state.archive.key;
  if (!same) setState({ selected: [] });
  const want = same ? Math.max(ARCHIVE_PAGE, state.archive.tasks.length) : ARCHIVE_PAGE;
  const max = state.meta?.limits.archive_page || 200;
  try {
    const status = await api.archiveStatus();
    if (seq !== archiveSeq) return;
    if (archiveBroken(status)) return setState({ archiveStatus: status, archive: { key, tasks: [], total: 0, next: '' }, selected: [] });
    const tasks = [];
    let page = { next_cursor: '' };
    do {
      page = await api.archiveList({ ...archiveFilterOf(r), limit: Math.min(max, want - tasks.length), cursor: page.next_cursor });
      tasks.push(...page.tasks);
    } while (page.next_cursor && tasks.length < want && seq === archiveSeq);
    if (seq !== archiveSeq) return;
    const ids = new Set(tasks.map((t) => t.id));
    setState((s) => ({
      archiveStatus: status,
      archive: { key, tasks, total: page.total, next: page.next_cursor },
      selected: s.selected.filter((id) => ids.has(id)),
    }));
  } catch {
    if (seq === archiveSeq && !same) setState({ archive: { key, tasks: [], total: 0, next: '', failed: true }, selected: [] });
  }
}

// moreArchive adds the next page. A reload that starts meanwhile drops it.
let moreBusy = false;
export async function moreArchive() {
  const { archive } = state;
  if (moreBusy || !archive.next) return;
  const seq = archiveSeq;
  moreBusy = true;
  try {
    const page = await api.archiveList({ ...archiveFilterOf(state.route), limit: ARCHIVE_PAGE, cursor: archive.next });
    if (seq !== archiveSeq) return;
    const have = new Set(archive.tasks.map((t) => t.id));
    setState({ archive: { ...archive, tasks: [...archive.tasks, ...page.tasks.filter((t) => !have.has(t.id))], total: page.total, next: page.next_cursor } });
  } catch {
    // The toast shows the error.
  } finally {
    moreBusy = false;
  }
}

// loadArchiveStatus loads the archive state for a view that needs it.
export const loadArchiveStatus = () => api.archiveStatus().then((archiveStatus) => setState({ archiveStatus }), () => {});

async function loadSettings() {
  const [settings, archiveStatus] = await Promise.all([api.settings(), api.archiveStatus()]);
  setState({ settings, archiveStatus });
}

// loadView loads the data of the main area: the board, the archive, or the settings.
function loadView(keep) {
  const r = state.route;
  if (r.page === 'settings') return loadSettings().catch(() => {});
  if (isArchive(r)) return Promise.all([loadArchive(keep), api.settings().then((settings) => setState({ settings }), () => {})]);
  return loadTasks();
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

// loadCatalog loads projects, labels and roles, closes the project dialog of a deleted
// project, and drops filters that point to deleted ones.
async function loadCatalog() {
  const [{ projects }, { labels }, { roles }] = await Promise.all([api.projects(), api.labels(), api.roles()]);
  setState({ projects, labels, roles });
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
  Promise.all([loadMeta().catch(() => {}), loadView(true), loadOpenTask(true), loadCatalog().catch(() => {}).then(loadNotes)]);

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

// Toast. An error stays 4 s. An info toast stays 8 s and can have an Undo button.

let toastTimer;
function setToast(toast, ms) {
  clearTimeout(toastTimer);
  setState({ toast });
  toastTimer = setTimeout(() => setState({ toast: null }), ms);
}
export const showToast = (text) => setToast({ text, kind: 'error' }, 4000);
export const showInfo = (text, undo) => setToast({ text, kind: 'info', undo }, 8000);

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
export const openSettings = () => navigate({ page: 'settings', task: null });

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

// Projects, labels and roles. kind is "project", "label" or "role".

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

// Archive.

// statusName returns the display name of a status.
export const statusName = (id) => state.meta?.statuses.find((s) => s.id === id)?.name || id;

// idOf returns the id in a key such as "K-12".
const idOf = (key) => Number(key.slice(key.lastIndexOf('-') + 1));

// report shows the result of a bulk call: "K-12 archived", or "3 tickets archived, 1 skipped because they moved".
function report(res, done, undo) {
  if (!res.keys.length) return showToast(res.skipped[0]?.message || `Nothing was ${done}`);
  const skips = res.skipped;
  const moved = skips.length && skips.every((s) => s.code === 'conflict') ? ' because they moved' : '';
  const text = res.keys.length === 1 && !skips.length ? `${res.keys[0]} ${done}` : `${plural(res.keys.length, 'ticket')} ${done}`;
  showInfo(text + (skips.length ? `, ${skips.length} skipped${moved}` : ''), undo);
}

// archiveAct runs one archive, restore, or delete at a time, so a double click sends one request.
let archiveBusy = false;
function archiveAct(fn) {
  if (archiveBusy) return Promise.resolve();
  archiveBusy = true;
  return act(fn).finally(() => (archiveBusy = false));
}

export const openDialog = (dialog) => setState({ dialog });
export const closeDialog = () => setState({ dialog: null });

// previewArchive returns the tasks of a column that a bulk archive takes, with the board filters.
export function previewArchive(status, olderThanDays) {
  const { view, ...filter } = filterOf(state.route);
  return api.archivePreview({ status, older_than_days: olderThanDays || '', ...filter });
}

// archiveTasks archives the tasks, removes their cards, and shows a toast with Undo.
// status limits a bulk archive to the tasks that are still in that column.
export const archiveTasks = (ids, status) =>
  archiveAct(async () => {
    const res = await api.archive(ids, status);
    const done = new Set(res.keys.map(idOf));
    setState((s) => ({ tasks: s.tasks.filter((t) => !done.has(t.id)), dialog: null }));
    if (state.route.task && res.keys.includes(state.route.task)) {
      openSeq++;
      closeTask();
    }
    report(res, 'archived', () => restoreTasks([...done]));
    return res;
  });

// restoreTasks restores archived tasks and stays on the current view.
export const restoreTasks = (ids) =>
  archiveAct(async () => {
    const res = await api.restore(ids);
    setState({ selected: [] });
    report(res, 'restored');
    return res;
  });

// restoreOne restores one task, then opens it on the board in the view of its status.
export const restoreOne = (key) =>
  archiveAct(async () => {
    const task = await api.restoreOne(key);
    navigate({ ...NO_FILTERS, view: task.status === 'backlog' ? 'backlog' : 'active', task: task.key });
    showInfo(`${task.key} restored to ${statusName(task.status)}`);
    return task;
  });

// deleteArchived deletes archived tasks for good.
export const deleteArchived = (ids) =>
  archiveAct(async () => {
    const res = await api.deleteArchived(ids);
    setState({ selected: [], dialog: null });
    if (state.route.task && res.keys.includes(state.route.task)) closeTask();
    report(res, 'deleted');
    return res;
  });

export const setSelected = (selected) => setState({ selected });

// saveSettings returns the stored settings, or undefined on an error.
export const saveSettings = (patch) =>
  act(async () => {
    const settings = await api.saveSettings(patch);
    setState({ settings });
    return settings;
  });
