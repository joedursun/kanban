# kanban

A personal task board that you and your coding agent both work from. It is one Go binary with the web UI embedded, one SQLite file for storage, and an MCP server that gives an agent such as Claude Code its own queue of tasks.

![The board with Todo, In Progress, Blocked, In Review, and Done columns. Cards show labels, projects, checklist progress, pull request chips, and the assignee.](screenshots/default-view.png)

![A task open in the side panel. The description has an inline image and a file link. Below it are the status, assignee, project, labels, links, an ordered checklist, and the comments.](screenshots/details-view.png)

## Why

I wanted a board for one person and the agent that works next to them. Hosted trackers are built for teams, and an agent's own todo list disappears when the session ends. Here the two of you share one board. You order the Todo column, the agent takes the top task, and when it finishes or gets stuck the task comes back to you with a comment.

Everything runs on your machine. The server listens on `127.0.0.1` only, there are no accounts, and all your data is in one file at `~/.kanban/kanban.db`.

## Quick start

You need Go 1.26 or later.

```sh
go install github.com/joedursun/kanban@latest
kanban serve
```

Or build from a clone:

```sh
git clone https://github.com/joedursun/kanban.git
cd kanban
go build -o bin/kanban .
./bin/kanban serve
```

`serve` logs one line with the URL, the database path, and the command that connects Claude Code:

```
level=INFO msg="kanban is running" url=http://127.0.0.1:4747 db=/Users/you/.kanban/kanban.db mcp="claude mcp add --transport http --scope user kanban http://127.0.0.1:4747/mcp"
```

Open http://127.0.0.1:4747 in a browser, or start with `kanban serve --open` and the browser opens for you. Use `--port` if 4747 is taken.

### Connect Claude Code

With the server running, register its MCP endpoint:

```sh
claude mcp add --transport http --scope user kanban http://127.0.0.1:4747/mcp
```

If you would rather not keep a server running, Claude Code can start the MCP server itself over stdio. It has the same 22 tools and reads the same database file.

```sh
claude mcp add --scope user kanban -- kanban mcp
```

MCP writes record the agent name `agent`. To use a different name, start the stdio server with `kanban mcp --actor NAME` or set `KANBAN_ACTOR`. Over HTTP, send the header `Kanban-Actor` with the value `NAME`, `agent` or `agent:NAME`. A write tool also takes an optional `actor` argument that replaces the name for one call.

Then assign a task to the agent in the UI and ask Claude Code to work its kanban queue.

## What is on the board

A task has a key such as `K-12`, a title, a description, a status, an assignee with an optional worker name, an optional role, an optional project, labels, links, checklists, and comments.

The board has six columns: Backlog, Todo, In Progress, Blocked, In Review, and Done. The Active view shows all columns except Backlog. The Backlog and All views show the rest. A Done task stays on the board until it goes to the [archive](#archive).

- **Cards.** Drag a card to move it between columns or to reorder it in a column. The `+` in a column header adds a task. Type a title, press Enter, and type the next one.
- **Assignee.** Each task belongs to you or to the agent. When a coordinator assigns a task to a worker agent, the chip also shows the worker name, for example `Agent · worker-k31`. Click the chip on a card to switch. A card of the agent has an accent line on its left edge, and the Everyone, Mine, and Agent tabs filter the board.
- **Filters.** Filter by project, by one or more labels, or by text. The filters live in the URL hash, so you can bookmark a filtered board.
- **Links.** Paste a GitHub pull request URL and the task gets a `#238` chip. A ticket ID such as `PRO-1256` becomes a ticket chip. A search for `PRO-1256` finds every task linked to that ticket.
- **Checklists.** A task can have several. In an ordered checklist, the checkbox of an item stays disabled until every item above it is done. Reorder items by drag, or with Alt+Up and Alt+Down.
- **Comments.** Each comment can have replies, one level deep. Cmd+Enter or Ctrl+Enter sends. You can edit and delete any comment. The agent can edit and delete only its own comments.
- **Attachments.** Drop or paste an image or a file into a description or a comment. Images show inline and other files show as links. The limit is 10 MB per file. The file is stored in the database, and its type comes from its bytes, not from its name.
- **Roles.** A role has a name and instructions of up to 4000 characters, such as "Reproduce the bug first, test the empty and error states, and list what you did not test". Add, edit and delete roles in Settings. A task has one role or none. The agent that does the task gets the instructions from `get_task` and follows them. The task description and your comments override the role. The role stays when the status or the assignee changes. A delete removes the role from each task that has it. Agents can set or remove the role of a task, but only you can add, edit or delete a role. A role is guidance, not a permission. It does not limit the tools of an agent, and a worker that does not call `get_task` does not see it. Put a longer procedure in a repo file or a skill, and name it in the role.
- **Projects.** A project has a description of up to 2000 characters and a list of notes. A note is one fact that many tasks depend on, such as "Postgres 15 is the minimum version". When the agent reads a task, it gets the project description and the pinned notes with it, so you write that context once.

Text is plain. The UI renders line breaks, `code` spans in backticks, URLs, and attachment references. It does not render Markdown.

The board updates live. The server checks the database for new commits every 250 ms and pushes a signal to each open tab, so a change that the agent or the CLI makes shows up without a reload.

## How the agent works its queue

The MCP server sends the agent its instructions when it connects, so you do not need to put the rules in a prompt. They come to this:

1. The queue of the agent is the agent tasks with no worker name, in board order. A worker agent has its own queue, the tasks with its name. See [Assign a task to a worker](#assign-a-task-to-a-worker).
2. A task that is In Progress comes first.
3. Next is a task in Blocked or In Review that you assigned back to the agent. It reads your new comments, moves the task to In Progress, and continues.
4. Otherwise it takes the top task in Todo. You control the order of that column.
5. When the work is finished, the agent moves the task to In Review. If it needs you, it adds a comment and moves the task to Blocked.

A move to Blocked, In Review, or Done assigns the task back to you. Your side of the loop is short. Read the comment, reply, and click the assignee chip to send the task back, or drag it to Done.

`list_tasks` returns summaries: id, key, title, status, assignee, assignee name, position, project, role and label names, links, checklist progress, comment count and completion time. It omits the description, so the agent reads a task with `get_task`.

A write tool returns a short result, not the task. The result has the id, key, title, status, assignee and assignee name, position, checklist progress and comment count of the task. It also has the ids that the next call needs. `create_task` gives the id of each new checklist and its item ids. `save_checklist` and `check_items` give the changed checklists, with the id, done state and blocked state of each item and the next item id. `add_comment` and `edit_comment` give the comment id and the thread id. `move_task` gives the keys of the tasks above and below it in the column. `delete_checklist` and `delete_comment` give the deleted entry. No write result has the description, comment bodies, checklist item text or project context. To read them, the agent calls `get_task`.

The agent can also create tasks, split a ticket into several tasks, check off checklist items, and write project notes when a decision closes. The tool descriptions in [internal/mcpserver/tools.go](internal/mcpserver/tools.go) are the full reference.

## Coordinator agents

A coordinator is an agent that watches the board and gives tasks to worker agents. It does not poll `list_tasks`. It calls `wait_for_events`, which returns the changes after a cursor. Each write appends one event to a log in the database, in the same transaction as the change.

### Connect a coordinator

Use stdio for a coordinator. This entry in `.mcp.json` starts `kanban mcp` with the agent name `agent`:

```json
{
  "mcpServers": {
    "kanban": {
      "command": "kanban",
      "args": ["mcp", "--actor", "agent"]
    }
  }
}
```

`agent` is the default name. Keep it when subagents share the connection, as the actor rules below explain.

Over HTTP, Claude Code stops a call that sends no byte in 60 seconds, unless the server entry has a longer `timeout`. `/mcp` sends no byte until the call returns. For this reason, `/mcp` caps a wait at 50 seconds by default. For longer waits, set `timeout` in milliseconds and start the server with `kanban serve --mcp-max-wait 4m`. Keep the cap at least one minute below the `timeout`.

```json
{
  "mcpServers": {
    "kanban": {
      "type": "http",
      "url": "http://127.0.0.1:4747/mcp",
      "timeout": 300000,
      "headers": {"Kanban-Actor": "agent"}
    }
  }
}
```

### Wait for events

The input of `wait_for_events`:

```json
{
  "cursor": "2de26ec6.40",
  "project": "1",
  "names": ["task.assigned", "task.moved", "comment.added"],
  "exclude_actors": ["coord"],
  "timeout_ms": 240000,
  "limit": 50
}
```

| Field | Meaning |
| --- | --- |
| `cursor` | Return the events after this cursor. Omit it to start at the head, which means from now. `"0"` reads from the oldest event in the log. |
| `task` | A task key or id. Only the events of this task. |
| `project` | A project name or id. Only the events of tasks that are in this project or that moved out of it, and of the project and its notes. |
| `names` | The event names to include. A name that ends in `*` matches by prefix, so `checklist.item_*` matches all item events. An unknown name gives an invalid argument error. |
| `exclude_actors` | The actor names to drop. |
| `timeout_ms` | How long to wait when no event matches. `0` returns at once. |
| `limit` | The maximum number of events. The default is 50 and the maximum is 200. |

With no `task` and no `project`, the scope is the full board. `task` and `project` together give an invalid argument error.

The timeout depends on the transport:

| Transport | Default `timeout_ms` | Cap |
| --- | --- | --- |
| stdio, `kanban mcp` | 240 s | 25 min |
| HTTP, `/mcp` | 50 s | 50 s, or the value of `serve --mcp-max-wait` |

The server lowers a higher `timeout_ms` to the cap. A stdio call that runs longer than 2 minutes in the main conversation moves to the background in Claude Code. The result then comes back as a task notification.

The output:

```json
{
  "events": [
    {
      "seq": 41,
      "event_id": "2de26ec6.41",
      "name": "task.moved",
      "timestamp": "2026-12-08T03:14:17Z",
      "tx": 41,
      "actor": {"kind": "user", "name": "user"},
      "task": {"id": 31, "key": "K-31", "title": "Use the new search API"},
      "project_id": 1,
      "prev_project_id": null,
      "data": {"from": {"position": 4, "status": "backlog"}, "to": {"position": 0, "status": "todo"}}
    }
  ],
  "scope": {"project_id": 1},
  "cursor": "2de26ec6.41",
  "head": "2de26ec6.41",
  "truncated": false,
  "has_more": false
}
```

- `scope` is `{"task_id": N}`, `{"project_id": N}` or `{"board": true}`. The tool resolves a name once. Pass the id on later calls, because a name can change.
- `tx` is the `seq` of the first event of the same transaction. A move of an agent task to In Review writes `task.moved` and `task.assigned` with one `tx`.
- `data` holds the fields of the change. Its fields depend on the event name.
- `has_more` is true when more events match than `limit`. Call again at once from the returned `cursor`.

The events by group:

| Group | Names |
| --- | --- |
| Task | `task.created`, `task.updated`, `task.assigned`, `task.moved`, `task.reordered`, `task.deleted`, `task.labels_changed`, `task.links_changed` |
| Comment | `comment.added`, `comment.edited`, `comment.deleted` |
| Checklist | `checklist.added`, `checklist.updated`, `checklist.deleted`, `checklist.item_added`, `checklist.item_removed`, `checklist.item_text_changed`, `checklist.item_order_changed`, `checklist.item_checked`, `checklist.item_unchecked` |
| Project | `project.created`, `project.updated`, `project.deleted` |
| Note | `note.created`, `note.updated`, `note.deleted` |
| Attachment | `attachment.added` |
| Label | `label.created`, `label.updated`, `label.deleted` |
| Role | `role.created`, `role.updated`, `role.deleted` |

Label and role events have no task and no project, so only the board scope returns them.

A client that supports MCP resource subscriptions can subscribe to `kanban://events`, `kanban://projects/{id}/events` or `kanban://tasks/{key}/events`. The update notification has no payload, so the client then calls `wait_for_events`.

### Cursor rules

A cursor is `<epoch>.<seq>`. Treat it as an opaque string.

- Pass the returned `cursor` to the next call. A call that ends with no match returns the head as its cursor.
- `seq` follows the commit order of all processes on the database file. A reader never sees `seq` N+1 without N.
- A call from an older cursor returns the same events again. Remove duplicates with `event_id`.
- The coordinator keeps its cursor. A file in its working directory is enough. The server keeps no state for a client.
- To start, call `wait_for_events` with `timeout_ms` 0 and no `cursor`. Then call `list_tasks` once to learn the board, and save the returned cursor.
- After a restart, read the saved cursor and call with `timeout_ms` 0. The result has the events that came while the coordinator was down.

The log keeps events for 30 days. `kanban serve` and `kanban mcp` delete older events at start and then each hour. `--event-retention` on both commands changes the limit. It takes whole days such as `7d` or a Go duration such as `12h`. `0` keeps all events. CLI commands do not delete events.

A result with `truncated: true` tells you that events after your cursor are gone. The result then starts at the oldest event in the log. This occurs when the cursor is older than the log, when it is after the head, or when its epoch is not the epoch of the database file. A new database file has a new epoch. On `truncated: true`, call `list_tasks` once to learn the board, and continue from the returned cursor.

### Actor rules

Each event has an actor with a kind, `user` or `agent`, and a name. A name matches `^[a-z0-9][a-z0-9._-]{0,63}$`. The name `user` belongs only to kind `user`.

The actor name tells who wrote a change. The task field `assignee_name` tells which worker owns a task. They are separate fields. A coordinator writes with its actor name, for example `coord`, and puts the worker name in `assignee_name`, never its own name. Only a worker uses one value for both.

| Writer | Actor |
| --- | --- |
| Web UI and REST API | Always `user`. |
| CLI | `--as` or `KANBAN_ACTOR`, then `user`. The value is `user`, `agent`, `agent:NAME` or `NAME`. |
| `kanban mcp` | `--actor`, then `--as`, then `KANBAN_ACTOR`, then `agent`. The value is `agent`, `agent:NAME` or `NAME`. |
| `/mcp` | The `Kanban-Actor` header, then `agent`. The value is `agent`, `agent:NAME` or `NAME`. |
| A write tool call | The optional `actor` argument replaces the connection name for that call. It takes the same values. |

An MCP writer cannot be `user`. The value `user` gives an invalid argument error. A shell with `KANBAN_ACTOR=user` stops `kanban mcp` from starting, because MCP writes as an agent. The `--actor` flag overrides the variable. `kanban serve --as` is an error, because REST writes as `user` and `/mcp` takes the name from the header.

An agent that runs the CLI in a shell must set `KANBAN_ACTOR`, for example `KANBAN_ACTOR=agent:worker-1`. Without it, its writes show as `user`.

Subagents in Claude Code can share the connection of their parent. Then they share its name, and only the `actor` argument tells them apart. Follow these rules:

- Keep the connection name generic, such as `agent`.
- The coordinator passes `actor` on its own writes, for example `coord`. It puts only that name in `exclude_actors`.
- Each worker passes its own `actor`, for example `worker-k31`. A worker that forgets it writes as `agent`, and the coordinator still sees the event.
- The coordinator must never exclude the connection name. If it does, it misses the events of each worker that forgets its `actor`.
- Assign each task of a worker to the worker name. A worker takes only the tasks with its name, so two workers do not take the same task. The agent tasks with no name are the queue of the coordinator.
- Also give each worker a task key in its prompt. The server instructions tell an agent with a task key to work only on that task.

### Assign a task to a worker

A coordinator gives a task to a worker with `update_task`:

```json
{"task": "K-31", "actor": "coord", "assignee": "agent", "assignee_name": "worker-k31"}
```

`list_tasks` filters by the worker name:

| `assignee_name` | Result |
| --- | --- |
| empty or omitted | No filter on the name. `assignee: agent` lists all agent tasks, with and without a name. |
| `none` | The agent tasks with no name. |
| a worker name | The tasks of that worker. |

A change of the assignee or of the name writes one `task.assigned` event with both names. `""` means no name:

```json
{"from": "agent", "to": "agent", "from_name": "", "to_name": "worker-k31", "reason": "set"}
```

- A name needs `assignee: agent`. An assignment to the user clears the name.
- A move to Blocked, In Review, or Done clears the name. A task that you send back to the agent has no name, so it goes to the coordinator.
- A name follows the actor name rules. `user`, `agent` and `none` are reserved and are not valid names. Give `worker-k31`, not `agent:worker-k31`.
- The name is a label. Each writer can set, change or clear it.

### Cost and known weaknesses

Each empty return costs the coordinator one model turn. An idle hour costs:

| Transport and wait | Turns per idle hour |
| --- | --- |
| HTTP, 50 s cap | 72 |
| HTTP, `--mcp-max-wait 4m` | 15 |
| stdio, 240 s default | 15 |
| stdio, 25 min cap | 2.4 |

- A wait is a blocked tool call, not a push. Only a call in the main conversation moves to the background. A subagent that waits stays blocked until an event or the timeout.
- The actor name is self-reported. Any agent can write as `coord` or as any other name. The name is a label for filters, not a security control.
- When agents share a connection, the names depend on each agent to pass `actor`. The rules above turn a missed name into extra events, not lost events.
- A lost cursor means one `list_tasks` call to resync. No work is lost.
- Other MCP clients can have shorter request timeouts. If a call times out, pass a lower `timeout_ms`.

## Command line

The same binary reads and writes the board from a shell. Add `--json` to a command to get JSON.

```sh
kanban project add "Website" --description "Relaunch of the marketing site"
kanban task add "Draft the pricing page" -p Website -l copy -a agent
kanban task list -a agent
kanban task assign K-1 agent --assignee-name worker-k31
kanban role add QA -i "Reproduce the bug first, test the empty and error states, and list what you did not test"
kanban task role K-1 QA
kanban task list --assignee-name none
kanban task move K-1 in_progress
kanban task show K-1
kanban note add Website "Postgres 15 is the minimum version" --pinned
```

By default, CLI writes show as `user`. An agent that runs the CLI sets `KANBAN_ACTOR` or `--as`, as [Actor rules](#actor-rules) describes.

`kanban --help` lists the commands, and each one has its own `--help`.

## Archive

A Done task goes to the archive 14 days after you complete it. An archived task keeps its key, description, links, checklists, comments, and attachments. It is not on the board, and `list_tasks` does not show it. Open the Archive tab to search the archive, read a task, restore it, or delete it for good. A restored task gets its key back, and its 14 days start again from the restore.

An archived task shows the current name of its role. A restored task gets its role back with the current name and instructions. If you deleted the role, the archived task has no role, and a restore does not add the role again. A new role with the same name does not attach to the archived task.

`kanban serve` and `kanban mcp` archive old Done tasks when they start and then each hour. To change the 14 days, open Settings in the UI or run `kanban settings --auto-archive-days 30`. The value `0` stops the automatic archive. To archive tasks yourself, use the archive button in the header of the Done and Backlog columns, "Archive task" in the task panel, or `kanban archive add`.

Agents can only read the archive. The MCP tools `search_archive` and `get_archived_task` find and read archived tasks, and `get_task` on an archived key tells the agent to use them. Archive, restore, and delete are for the user only, so the CLI refuses them when `KANBAN_ACTOR` names an agent.

The archive is in the folder `archive` next to the board file:

| File | Content |
| --- | --- |
| `archive/archive.db` | The archived tasks and their attachments. |
| `archive/archive-copy.db` | A rolling copy of `archive.db`. Kanban makes a new one after each delete, and after other changes at most every 6 hours. |

The archive belongs to one board file. A new board file in the same directory does not take it.

```sh
kanban archive add K-12 K-13      # move tasks to the archive
kanban archive list -q postg      # search; -p, -l, --archived-from and --created-from filter
kanban archive show K-12
kanban archive restore K-12
kanban archive rm K-12 --yes      # delete for good, with comments and attachments
kanban archive status
kanban archive verify             # full check; exit 1 when the archive is not clean
kanban archive recover
kanban settings --auto-archive-days 30
```

### Back up or move a board

Stop all kanban processes first. These are `kanban serve`, `kanban mcp`, and CLI commands. Then copy the board file and its `archive` folder together, for example the full directory:

```sh
cp -Rp ~/.kanban /path/to/backup
```

Do not copy the files while kanban runs. A task that moves between the board and the archive during the copy can be missing from the backup. To restore, stop kanban and copy both back. The next start removes the archive copy of each task that is also on the board. When the archive copy is newer, it keeps both, and `kanban archive status` lists the task as a conflict.

To move a board, move the board file and its `archive` folder together and keep the file name. With a different file name, `kanban archive status` shows the state `foreign`.

### A damaged archive

When `kanban archive status` shows `damaged` or `missing`, the board still works, and the archive calls fail. Stop the other kanban processes, then run:

```sh
kanban archive recover
kanban archive verify
```

`recover` builds a new `archive.db` from `archive-copy.db`. Then it adds each readable task of the damaged files that the copy does not have. The report lists these tasks, the tasks that it could not read, and a note for each file that it could not read in full. It renames the damaged files to `archive.db.damaged-<time>` and does not delete them. A copy from before a delete brings the deleted task back. If the copy is missing or damaged too, `kanban archive recover --empty` starts with an empty archive and still adds the readable tasks.

To clean up, delete the `archive.db.damaged-*` files when `verify` is clean and the archive has the tasks that you expect. To make the archive smaller, delete tasks for good with `kanban archive rm`.

### Known limits of the search

The search matches the start of a word and ignores accents, so `postg` finds `Postgres` and `gres` does not. In Chinese, Japanese, or Korean text, the search finds a word only at the start of a run of these characters.

## Data, backups, and upgrades

The database is `~/.kanban/kanban.db`. Set `KANBAN_DB` or pass `--db` to use a different file. `kanban` creates the directory with mode 0700 and the file with mode 0600. SQLite runs in WAL mode, so `kanban.db-wal` and `kanban.db-shm` can appear next to it. To copy the database by hand, stop all kanban processes first, and copy the `archive` folder with it. See [Back up or move a board](#back-up-or-move-a-board).

A new binary upgrades the schema when it opens the database. Before it changes a database that has data, it writes a full copy next to it, for example `kanban.db.v4-20260724T150405Z-4242.bak`. If the copy fails, no migration runs. If a migration fails, the binary rolls it back and the error names the file and the backup.

An old binary refuses to open a database from a newer one. After an upgrade, restart `kanban serve` and rebuild a binary that an MCP config points at.

[internal/kanban/migrations/README.md](internal/kanban/migrations/README.md) has the restore steps and the rules for a new migration.

## Security

This is a tool for one machine and one user. It has no login, so the protections are about who can reach it.

- The server binds `127.0.0.1` and has no flag to change that.
- It rejects a request whose `Host` header is not `127.0.0.1`, `localhost`, or `::1`. This stops DNS rebinding.
- It rejects a write from another origin with a 403, so a web page you visit cannot change your board.
- It serves attachments with `nosniff` and a `default-src 'none'` content security policy. Images, PDFs, and plain text open in the browser. Every other type, HTML and SVG included, comes back as a download, so an uploaded file cannot run script in the origin of the board.

Any process that runs as your user can read the database file and call the API. Do not put the server behind a public proxy.

## Development

```sh
go build -o bin/kanban .
go test ./...
go vet ./...
gofmt -l .
staticcheck ./...
```

`gofmt -l .` prints nothing when the format is correct. `staticcheck` is a separate install from [staticcheck.dev](https://staticcheck.dev).

The frontend is Preact and htm as plain ES modules. It has no build step and no `node_modules`. Run `go run . serve --dev` from the repo root to serve `internal/web/static` from disk, then edit a file and reload the page. `./scripts/vendor.sh` downloads the three vendor files again and checks each one against its pinned SHA-256.

To put a version in the binary:

```sh
go build -ldflags "-X github.com/joedursun/kanban/internal/kanban.Version=1.2.3" -o bin/kanban .
```

The layout:

- `main.go` calls the CLI.
- `internal/cli` has the Cobra commands.
- `internal/kanban` has all task logic and all SQL. The other packages are thin callers of it.
- `internal/kanban/migrations` has the numbered schema files. `internal/kanban/archive_migrations` has the schema files of the archive.
- `internal/httpapi` has the REST API, the event stream, and the security checks.
- `internal/mcpserver` has the MCP tools and the agent instructions.
- `internal/web/static` has the UI.

## Contributing

I built this for my own work, so it has one user and one agent by design. Team accounts and hosted sync are not goals.

Bug reports and small pull requests are welcome. For a larger change, open an issue first so we can agree on the shape before you write the code. Run the five commands above before you send a pull request. A schema change needs a new migration file and a test, as the migrations README describes.

## License

MIT. See [LICENSE](LICENSE).
