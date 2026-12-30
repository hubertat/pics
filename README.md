# pics

A personal photo archive and management application written in Go, built around
ordinary directories and portable text metadata.

The project is currently in the specification stage. The commands and source
layout below describe the intended implementation.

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

## Deployment

Run `pics web /tank/photos` on the storage server. This starts both the browser UI
and the small HTTP interface used by laptop commands, listening on
`127.0.0.1:8787` by default; `--listen` overrides the address and port.

On the laptop, point import at the card and the server, for example:

```sh
pics import /Volumes/CAMERA --server photos --collection 2026-10-kampinos --plan
```

`--server` names the host as you would for `ssh`, with an optional `pics` port that
defaults to `8787`. SSH is the access control: laptop commands reach the server
through the system `ssh` command, and `pics` has no logins or tokens of its own. For
the browser UI, open a tunnel and visit `http://localhost:8787`:

```sh
ssh -N -L 8787:127.0.0.1:8787 photos
```

See [access control](docs/overview.md#access-control). SCP, rsync, and direct SMB
writes are outside the initial managed-transfer workflow.

Comparison covers every file on the card. It shows card-only files, matching files on
both sides, incomplete JPEG/RAW pairs, conflicts, and matches in other collections.
Each import ends by listing the card files that are not in the archive. The user can inspect
the plan without transferring, then select day directories or individual captures.
Filename/size matches alone do not establish identical content.

The server owns metadata updates, verification, and its local SQLite index. The
laptop needs no persistent index, photo cache, or local copy of uploaded files.
Keep only an index on the server initially; additional preview caching is optional.
Uploads stream to temporary files beside their destinations and are finalized
after verification. Avoid separate staging trees and durable job queues.

## Planned commands

| Command | Purpose |
| --- | --- |
| `pics import` | Compare the card with the server, select data, and transfer verified files into a collection. |
| `pics verify` | Check archived files against recorded checksums. |
| `pics reindex` | Rebuild the central index from the archive. |
| `pics web` | Start the server for laptop operations and web browsing, rating, and tagging. |
| `pics tui` | Start the interactive Charm-based interface. |

Exact arguments and interface interactions remain part of the specification work.
The intended web style is minimal and retro, inspired by
[Omarchy](https://omarchy.org/themes/). Go-rendered HTML, HTMX 4, and custom CSS
are the intended frontend stack, with files embedded in the executable.

## Intended project layout

Use a small domain-driven design with domain objects in the root `pics` package
and supporting packages in top-level directories. There is no `internal/` layer.

```text
pics/
├── README.md
├── go.mod
├── capture.go             # Logical capture and its file representations
├── rating.go              # Rating values and validation
├── day.go                 # Day directory and capture metadata
├── collection.go          # Named collection of days
├── checksum.go            # Checksum algorithm and digest
│
├── cmd/
│   └── pics/
│       └── main.go        # CLI entry point and dependency wiring
│
├── app/
│   ├── import.go          # Import workflow
│   ├── verify.go          # Archive verification
│   ├── reindex.go         # Index rebuild
│   └── catalog.go         # Browse, rate, and tag operations
│
├── archive/
│   ├── filesystem.go      # Filesystem operations and safe writes
│   ├── metadata.go        # Read and edit .pics TOML
│   └── checksums.go       # Read and write SHA256SUMS
│
├── index/
│   └── sqlite.go          # Derived search index
│
├── web/
│   ├── server.go          # Browser UI and laptop HTTP endpoints
│   ├── templates/
│   └── static/
│
├── tui/
│   └── model.go           # Bubble Tea interface
│
└── docs/
    ├── overview.md
    ├── archive-format.md
    └── commands.md
```

Create packages and files as functionality needs them. Keep tests alongside the
code they exercise.

The root domain package defines archive concepts and rules without depending on
TOML, SQLite, HTTP, or terminal UI libraries. A day is the initial aggregate
boundary: its ratings, tags, and descriptions are persisted together in one `.pics` file.

`app` coordinates workflows and defines the small storage/query interfaces it
needs. `archive` and `index` implement those capabilities. CLI, web, and TUI call
application operations; `cmd/pics` wires the implementations together.
Keep the laptop HTTP client small; add its code under `app` initially rather than
creating a generic transport framework.

Metadata changes are saved to `.pics` first, then reflected in the index. Keeping
SQLite behind the indexing boundary allows it to be replaced without changing the
archive format or domain objects.

## Specification

- [Overview](docs/overview.md): concepts, scope, and agreed decisions.
- [Archive format](docs/archive-format.md): directory arrangement and durable metadata.
- [Commands](docs/commands.md): workflows, behavior, and unresolved interface details.

Unresolved decisions are marked **TODO** in those documents. Export/sync and ZFS
snapshot integration are future work.
