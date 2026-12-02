// Mounts the app. store.js owns the hash router and the live updates.
import { render } from 'preact';
import { html } from './html.js';
import { useStore, start } from './store.js';
import { TopBar } from './components/TopBar.js';
import { Board } from './components/Board.js';
import { TaskPanel } from './components/TaskPanel.js';
import { Manage } from './components/Manage.js';
import { ProjectPanel } from './components/ProjectPanel.js';
import { Toast } from './components/Toast.js';

function App() {
  const task = useStore((s) => s.route.task);
  const manage = useStore((s) => s.manage);
  const projectPanel = useStore((s) => s.projectPanel);
  return html`<${TopBar} /><${Board} />${task && html`<${TaskPanel} />`}${manage && html`<${Manage} />`}${projectPanel && html`<${ProjectPanel} />`}<${Toast} />`;
}

render(html`<${App} />`, document.getElementById('app'));
start();
