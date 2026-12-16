// Mounts the app. store.js owns the hash router and the live updates.
import { render } from 'preact';
import { useEffect } from 'preact/hooks';
import { html } from './html.js';
import { useStore, start } from './store.js';
import { hasFiles } from './attach.js';
import { TopBar } from './components/TopBar.js';
import { Board } from './components/Board.js';
import { TaskPanel } from './components/TaskPanel.js';
import { Manage } from './components/Manage.js';
import { ProjectPanel } from './components/ProjectPanel.js';
import { Toast } from './components/Toast.js';

// The tab title names the project that the board filters on.
function useTitle() {
  const name = useStore((s) => s.projects.find((p) => String(p.id) === s.route.project)?.name);
  useEffect(() => {
    document.title = name ? `Kanban · ${name}` : 'Kanban';
  }, [name]);
}

function App() {
  useTitle();
  const task = useStore((s) => s.route.task);
  const manage = useStore((s) => s.manage);
  const projectPanel = useStore((s) => s.projectPanel);
  return html`<${TopBar} /><${Board} />${task && html`<${TaskPanel} />`}${manage && html`<${Manage} />`}${projectPanel && html`<${ProjectPanel} />`}<${Toast} />`;
}

// A file dropped outside a drop target does not open in the page.
for (const type of ['dragover', 'drop']) window.addEventListener(type, (e) => hasFiles(e) && e.preventDefault());

render(html`<${App} />`, document.getElementById('app'));
start();
