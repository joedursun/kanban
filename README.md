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

If you would rather not keep a server running, Claude Code can start the MCP server itself over stdio. It has the same 20 tools and reads the same database file.

```sh
claude mcp add --scope user kanban -- kanban mcp
```

MCP writes record the agent name `agent`. To use a different name, start the stdio server with `kanban mcp --actor NAME` or set `KANBAN_ACTOR`. Over HTTP, send the header `Kanban-Actor: NAME`. A write tool also takes an optional `actor` argument that replaces the name for one call.

Then assign a task to the agent in the UI and ask Claude Code to work its kanban queue.

## What is on the board

A task has a key such as `K-12`, a title, a description, a status, an assignee, an optional project, labels, links, checklists, and comments.

The board has six columns: Backlog, Todo, In Progress, Blocked, In Review, and Done. The Active view hides Backlog and shows Done tasks for 14 days after you complete them. The Backlog and All views show the rest.

- **Cards.** Drag a card to move it between columns or to reorder it in a column. The `+` in a column header adds a task. Type a title, press Enter, and type the next one.
- **Assignee.** Each task belongs to you or to the agent. Click the chip on a card to switch. A card of the agent has an accent line on its left edge, and the Everyone, Mine, and Agent tabs filter the board.
- **Filters.** Filter by project, by one or more labels, or by text. The filters live in the URL hash, so you can bookmark a filtered board.
- **Links.** Paste a GitHub pull request URL and the task gets a `#238` chip. A ticket ID such as `PRO-1256` becomes a ticket chip. A search for `PRO-1256` finds every task linked to that ticket.
- **Checklists.** A task can have several. In an ordered checklist, the checkbox of an item stays disabled until every item above it is done. Reorder items by drag, or with Alt+Up and Alt+Down.
- **Comments.** Each comment can have replies, one level deep. Cmd+Enter or Ctrl+Enter sends. You can edit and delete any comment. The agent can edit and delete only its own comments.
- **Attachments.** Drop or paste an image or a file into a description or a comment. Images show inline and other files show as links. The limit is 10 MB per file. The file is stored in the database, and its type comes from its bytes, not from its name.
- **Projects.** A project has a description of up to 2000 characters and a list of notes. A note is one fact that many tasks depend on, such as "Postgres 15 is the minimum version". When the agent reads a task, it gets the project description and the pinned notes with it, so you write that context once.

Text is plain. The UI renders line breaks, `code` spans in backticks, URLs, and attachment references. It does not render Markdown.

The board updates live. The server checks the database for new commits every 250 ms and pushes a signal to each open tab, so a change that the agent or the CLI makes shows up without a reload.

## How the agent works its queue

The MCP server sends the agent its instructions when it connects, so you do not need to put the rules in a prompt. They come to this:

1. The queue of the agent is every task assigned to it, in board order.
2. A task that is In Progress comes first.
3. Next is a task in Blocked or In Review that you assigned back to the agent. It reads your new comments, moves the task to In Progress, and continues.
4. Otherwise it takes the top task in Todo. You control the order of that column.
5. When the work is finished, the agent moves the task to In Review. If it needs you, it adds a comment and moves the task to Blocked.

A move to Blocked, In Review, or Done assigns the task back to you. Your side of the loop is short. Read the comment, reply, and click the assignee chip to send the task back, or drag it to Done.

The agent can also create tasks, split a ticket into several tasks, check off checklist items, and write project notes when a decision closes. The tool descriptions in [internal/mcpserver/tools.go](internal/mcpserver/tools.go) are the full reference.

A client that supports MCP resource subscriptions can subscribe to `kanban://events`, `kanban://projects/{id}/events` or `kanban://tasks/{key}/events`. The update notification has no payload, so the client then calls `wait_for_events`.

## Command line

The same binary reads and writes the board from a shell. Add `--json` to a command to get JSON.

```sh
kanban project add "Website" --description "Relaunch of the marketing site"
kanban task add "Draft the pricing page" -p Website -l copy -a agent
kanban task list -a agent
kanban task move K-1 in_progress
kanban task show K-1
kanban note add Website "Postgres 15 is the minimum version" --pinned
```

`kanban --help` lists the commands, and each one has its own `--help`.

## Data, backups, and upgrades

The database is `~/.kanban/kanban.db`. Set `KANBAN_DB` or pass `--db` to use a different file. `kanban` creates the directory with mode 0700 and the file with mode 0600. SQLite runs in WAL mode, so `kanban.db-wal` and `kanban.db-shm` can appear next to it. To copy the database by hand, stop all kanban processes first.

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
- `internal/kanban/migrations` has the numbered schema files.
- `internal/httpapi` has the REST API, the event stream, and the security checks.
- `internal/mcpserver` has the MCP tools and the agent instructions.
- `internal/web/static` has the UI.

## Contributing

I built this for my own work, so it has one user and one agent by design. Team accounts and hosted sync are not goals.

Bug reports and small pull requests are welcome. For a larger change, open an issue first so we can agree on the shape before you write the code. Run the five commands above before you send a pull request. A schema change needs a new migration file and a test, as the migrations README describes.

## License

MIT. See [LICENSE](LICENSE).
