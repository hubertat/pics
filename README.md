# pics

A personal photo archive and management application written in Go, built around
ordinary directories and portable text metadata.

The command line, web interface, terminal interface, and desktop client described here
work. They have not yet been tried with a real camera or a real storage server.

## Development constraints for contributors and agents

These are project requirements. Apply them to implementation, code generation,
dependency choices, and proposed architecture.

- **Keep the project minimal and simple.** Implement the smallest complete change
  needed for the current task. Avoid generating large amounts of code, speculative
  features, unused scaffolding, or abstractions for hypothetical future needs.
- **Strongly prefer the Go standard library.** Use it whenever it handles the task
  clearly. Add dependencies only for concrete needs that the standard library does
  not address adequately, such as TOML editing, SQLite, and the Charm-based TUI.
- **Keep DDD lightweight.** Domain objects live in the root package; supporting
  packages use top-level directories. Create interfaces and layers only when they
  serve an actual workflow. The intended layout is a guide, not a scaffolding list.
- **Use `net/http`, `html/template`, and HTMX 4 for the web interface.** Render HTML
  on the server, use HTMX for partial updates, and keep custom JavaScript small and
  focused on interactions that need it. Use minimal custom CSS.
- **Embed web files in the executable.** Use `embed` / `//go:embed` for templates,
  CSS, HTMX, and other browser assets. Serve them locally so normal use works
  offline without a CDN or separately installed frontend files.

## Purpose

Import photos from camera memory cards, verify their contents, and browse, rate,
and tag them through a command line, a Charm/Bubble Tea TUI, or a minimal web
interface. Start the remote application when needed; it must be running during
remote comparison and import. It can stop between sessions.

Collections represent user-named trips, events, or batches. Inside a collection,
preserve the camera's original day-directory names and image filenames. A JPEG
and its RAW counterpart form one logical capture, with access to both files. Other
files on the card, such as video, are archived and checksummed too, but not rated
or tagged.

## Storage principles

- Keep the filesystem hierarchy as the physical organization of the archive.
- Store what people write in a TOML `.pics` file in each managed directory, and file
  checksums in a standard `SHA256SUMS` file in each day directory.
- Preserve comments and formatting where possible when editing metadata.
- Keep ratings, tags, descriptions, checksums, and retained import provenance
  recoverable without a database.
- Use SQLite as a central, replaceable index that can be rebuilt from the archive.
- Treat thumbnails and previews as disposable derivatives; leave originals unchanged.

Ratings are optional. An absent rating means no rating has been assigned; explicit
values are `0` (not interesting), `1` (return to later), and `2` (a strong selection).
Ratings and tags belong to captures; checksums belong to individual files.

Imports calculate SHA-256 while copying, then reread and hash the destination
before reporting it as verified.

## Build

```sh
go build ./cmd/pics                             # for this machine
GOOS=linux GOARCH=amd64 go build ./cmd/pics     # for a Linux storage server
```

The result is one executable, `pics`. The storage server and the laptop both need it.

The desktop client has its own module in `cmd/pics-gui`, so the commands above leave it
out. Build it in its directory; on macOS it builds for Apple silicon only:

```sh
cd cmd/pics-gui && go build .    # the result is pics-gui
```

## First use

1. On the storage server, create a library. Its `.pics` is written by hand:

   ```sh
   mkdir -p /tank/photos
   printf 'version = 1\nrole = "library"\n' > /tank/photos/.pics
   ```

2. On the server, start `pics web /tank/photos` and leave it running during imports.
3. On the laptop, compare the card with the archive, then import it:

   ```sh
   pics import /Volumes/CAMERA --server photos --collection 2026-10-kampinos --plan
   pics import /Volumes/CAMERA --server photos --collection 2026-10-kampinos
   ```

4. Check the archived files: `pics verify --server photos`.
5. Browse, rate, and tag: keep a tunnel open and visit `http://localhost:8787`.

   ```sh
   ssh -N -L 8787:127.0.0.1:8787 photos
   ```

`pics tui /tank/photos` does the same browsing in a terminal on the server.

## Deployment

The recommended setup is the default: `pics web` listens on `127.0.0.1:8787`, and
everything reaches it through SSH. `--server` names the host as you would for `ssh`,
with an optional `pics` port that defaults to `8787`.

**There are no logins or tokens.** SSH is the access control. With a `--listen` address
that is not loopback, everyone who can reach the port can see, change, and add to the
library.

See [access control](docs/overview.md#access-control). SCP, rsync, and direct SMB
writes are outside the managed-transfer workflow.

Comparison covers every file on the card. It shows card-only files, matching files on
both sides, files that would join an archived JPEG/RAW pair, conflicts, and matches in
other collections. Each import ends by listing the card files that are not in the
archive. The user can inspect the plan without transferring, then select day
directories or individual captures. Filename/size matches alone do not establish
identical content.

The server owns metadata updates, verification, and its local SQLite index. The
laptop needs no persistent index, photo cache, or local copy of uploaded files.
Uploads stream to temporary files beside their destinations and are finalized
after verification.

## Desktop client

```sh
pics-gui                              # the source that opened last, else the start screen
pics-gui /tank/photos [--index FILE]  # a library on this machine
pics-gui --server photos              # a server, reached through ssh
```

`pics-gui` remembers the source that opened last. A source that does not open shows its
error on the start screen, with the server in the field. Wrong arguments print one line
of usage and exit with status 2. Keys and screens are in
[commands](docs/commands.md#desktop-client).

## Commands

| Command | Purpose |
| --- | --- |
| `pics import` | Compare the card with the server, select data, and transfer verified files into a collection. |
| `pics verify` | Check archived files against recorded checksums. |
| `pics reindex` | Rebuild the central index from the archive. |
| `pics web` | Start the server for laptop operations and web browsing, rating, and tagging. |
| `pics tui` | Start the interactive Charm-based interface. |

Arguments, keys, and exit codes are in [commands](docs/commands.md).

Run `pics reindex /tank/photos` after editing `.pics` files or moving, adding, or
removing files by hand, after a crash, and after an "index not updated" warning. A day
page reads the archive directly; lists, counts, and search read the index.

Deferred:

- import from a local directory without a server on the command line; the desktop client can
- import of videos and other files outside day directories
- export/sync and ZFS snapshot integration
- stored previews and other derivatives
- a remote TUI

EXIF dates and thumbnails have not yet been checked with files from the owner's camera.

## Tests

```sh
go test ./...
go test -race ./...
go vet ./... && gofmt -l .
```

The desktop client is tested in its own module. Its end-to-end test needs `nc` on the
`PATH`:

```sh
cd cmd/pics-gui && go test ./... && go test -race ./...
```

## Project layout

A small domain-driven design with domain objects in the root `pics` package
and supporting packages in top-level directories. There is no `internal/` layer.

```text
pics/
├── README.md
├── go.mod
├── capture.go             # Logical capture and its file representations
├── rating.go              # Rating values and validation
├── day.go                 # Day directory, grouping, and capture metadata
├── collection.go          # Collections, listings, and queries
├── checksum.go            # Digest, inventory, and verification results
├── names.go               # Valid names, file kinds, tags, shared errors
│
├── cmd/pics/              # CLI entry point, prompts, and dependency wiring
├── cmd/pics-gui/          # Native desktop client; own module, go-gui
├── app/                   # Import, receive, reindex, browse, rate, tag; HTTP client
├── archive/               # Safe filesystem writes, .pics, SHA256SUMS, verify, EXIF
├── index/                 # Derived SQLite search index
├── web/                   # Browser UI and laptop HTTP endpoints
├── tui/                   # Bubble Tea interface
└── docs/
```

Keep tests alongside the code they exercise.

The root domain package defines archive concepts and rules without depending on
TOML, SQLite, HTTP, or terminal UI libraries. A day is the initial aggregate
boundary: its ratings, tags, and descriptions are persisted together in one `.pics` file.

`app` coordinates workflows and defines the small interfaces it needs for the index
and the import target. CLI, web, and TUI call application operations; `cmd/pics` wires
the implementations together.

Metadata changes are saved to `.pics` first, then reflected in the index. Keeping
SQLite behind the indexing boundary allows it to be replaced without changing the
archive format or domain objects.

## Specification

- [Overview](docs/overview.md): concepts, scope, and agreed decisions.
- [Archive format](docs/archive-format.md): directory arrangement and durable metadata.
- [Commands](docs/commands.md): workflows, flags, exit codes, keys, and the HTTP API.
