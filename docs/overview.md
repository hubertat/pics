# Pictures archive: overview

Status: matches the implementation, 2026-12-31.

This document describes the product and agreed direction. [Archive format](archive-format.md)
defines durable data; [commands](commands.md) defines user workflows.

## Purpose

Build a personal photo management application that is interesting to develop and
pleasant to use. It manages camera imports, archive verification, browsing, ratings,
and tags while preserving an understandable filesystem archive.

The application is written in Go. It provides ordinary commands, an interactive
Charm/Bubble Tea TUI, and a minimal web interface started on demand. Both
interactive interfaces use the same application operations as the CLI. A remote
server process is required during laptop comparison and import, but can stop
between sessions. `verify`, `reindex`, and `tui` on the storage host need no HTTP
server; import without one is deferred.

## Archive and storage principles

- The filesystem hierarchy is the physical arrangement of the photographs.
- A physical collection/set is a user-named trip, event, or batch selected during import.
- Each collection contains day directories with their original camera/device names.
- Each managed directory has a `.pics` text file using TOML, for what people write.
- Each day directory has a standard `SHA256SUMS` file for its checksums.
- Original photographs and durable metadata are authoritative. SQLite is a central,
  disposable index that can be rebuilt and eventually replaced.
- Ratings, tags, descriptions, checksums, and retained import provenance must never
  exist exclusively in SQLite.
- Application edits preserve `.pics` comments and formatting where possible and
  leave unrelated entries untouched.

Original image files remain unchanged during metadata editing. Thumbnails,
previews, extracted metadata caches, and database indexes are derived data.

## Vocabulary

| Term | Meaning |
| --- | --- |
| Library | An archive root containing collections, directly or through organizational folders. |
| Collection / set | A physical folder for a user-named trip, event, or batch. These terms are synonyms for now. |
| Day directory | An original camera directory, normally corresponding to one day. |
| Capture | One logical photograph, potentially represented by both JPEG and RAW. |
| File | An individual file from the card: JPEG, RAW, or other. |
| Other file | A file that is not a recognized JPEG or RAW, such as video, audio, or a sidecar. Archived and checksummed, but not part of a capture. |
| Import | A transfer operation, which may add to an existing collection or day directory. |

A capture is identified by its filename stem within its day directory. Explicit
pairing overrides handle exceptions. This key is not a library-wide identity.

## Ratings and tags

A capture has either no rating or an explicit rating of `0`, `1`, or `2`:

- No rating: no rating has been assigned.
- `0`: not interesting.
- `1`: revisit, consider sharing, or investigate later.
- `2`: a strong selection, suitable for prominent display.

Missing ratings must stay missing through reads, edits, indexing, and filtering.
Neither absence nor a rating implies a separate reviewed state.

Tags attach to captures. The intended workflow supports adding tags on the fly and
choosing existing tags. More elaborate tag management is deferred.

## Interfaces and delivery scope

The command surface is `import`, `verify`, `reindex`, `web`, and `tui`.

The web interface focuses on browsing, ratings, and tagging. The agreed visual
direction is a restrained retro/terminal style inspired by
[Omarchy themes](https://omarchy.org/themes/) and
[Omarchy plugins](https://plugins.omarchy.org/).

The web interface uses Go's `net/http` and `html/template`, HTMX 4, and minimal
custom CSS. Embed templates and browser assets, including HTMX, with `//go:embed`
and serve them locally for offline use. Keep custom JavaScript small and focused.

Implementation must stay minimal, strongly prefer the Go standard library, and
avoid speculative features, generated scaffolding, and unnecessary abstractions.
See the [README development constraints](../README.md#development-constraints-for-contributors-and-agents)
for the contributor and agent requirements.

The desktop client, `cmd/pics-gui`, is a native window for browsing, rating, tagging, importing and verifying.
It is a separate Go module, so the server and the CLI build without its dependencies.

The TUI uses the Charm ecosystem, including Bubble Tea. Capabilities include browsing, rating,
tagging, and metadata inspection with text lists; bulk actions and images are deferred.

Export/sync and ZFS snapshot creation/viewing are future work. ZFS is an expected
storage target, but the basic archive must work without it.

## Deployment and ownership

The designated archive lives on a remote storage server. The laptop reads a memory
card and talks to the `pics` server over HTTP, carried by SSH. SCP, rsync, and direct
SMB writes are outside the initial managed workflow.

`pics web` starts a single process serving both browser pages and the laptop's
HTTP requests. It binds to `127.0.0.1:8787` by default, configurable with `--listen`.
The server is configured with one library root; clients identify collections and
relative archive paths within that root.

The server owns destination writes, metadata editing, checksum verification, and
SQLite access on its local filesystem for all laptop and browser work. Commands on the
storage host may write at the same time; every writer uses the same
[lock](archive-format.md#writer-lock).
The laptop uses in-memory scan/comparison results and needs no persistent database
or photo cache. It does not write metadata onto the memory card.

Comparison is a first-class part of import: show what is only on the card, what is
already present remotely, files that would join a JPEG/RAW pair, conflicting contents, and matches
elsewhere in the library. It must be possible to inspect without transferring and
then select day directories or individual captures.

Minimize derived storage: keep one persistent, rebuildable server index and add
preview caching only when useful. Stream uploads through temporary files beside
their final destinations; avoid separate staging trees, local photo spools, and
durable job queues. Retry interrupted imports by comparing again; byte-offset
upload resumption is deferred.

### Access control

SSH is the access control. `pics` has no accounts, passwords, tokens, or certificates:
whoever can log in to the storage server through SSH can use the archive.

- The server listens only on the loopback address, so the network cannot reach it.
- Laptop commands run the system `ssh -W 127.0.0.1:8787 HOST` and send HTTP through its
  standard input and output. Keys, host checks, and aliases come from the user's SSH
  configuration. Do not add an SSH library.
- A browser on another computer uses an ordinary tunnel:
  `ssh -N -L 8787:127.0.0.1:8787 HOST`, then `http://localhost:8787`.
- The SSH server must allow TCP forwarding. Some storage systems turn it off.

While a tunnel is open, other web pages in the same browser can send requests to
`localhost`. Reject cross-origin changes with Go's `http.CrossOriginProtection`, and
reject requests whose `Host` is not a loopback name or address or the `--listen` host.
With a wildcard `--listen` address, any IP address is accepted as `Host`, but no other name.

`--listen` with any other address gives up this protection: everyone who can reach the
address can see and change the archive. Print a warning when it is used. It is meant
for a private network such as WireGuard or Tailscale, for example to browse on a phone.
Use a wildcard such as `0.0.0.0:8787` there, and keep the port closed to other networks:
laptop commands connect to `127.0.0.1` on the server, which a single other address does
not serve.

## Product decisions

- **HTTP contract:** four endpoints under `/api/v1/` using Go's standard library, one
  request per file; see [HTTP API](commands.md#http-api). Another version is a 404,
  which the client reports as a version mismatch.
- **Tag semantics:** tags are stored as typed after trimming, case-sensitive, without
  Unicode normalization. Directory tags and inheritance do not exist.
- **Naming and organization:** any valid relative path is a collection name, so
  `2026/kampinos` works and no pattern is enforced. Source day-directory names are preserved.
