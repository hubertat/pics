# Pictures archive: overview

Status: initial specification draft, 2026-11-01.

This document describes the product and agreed direction. [Archive format](archive-format.md)
defines durable data; [commands](commands.md) defines user workflows. Items marked
**TODO** remain undecided. Recommendations attached to TODOs are proposals, not requirements.

## Purpose

Build a personal photo management application that is interesting to develop and
pleasant to use. It manages camera imports, archive verification, browsing, ratings,
and tags while preserving an understandable filesystem archive.

The application is written in Go. It provides ordinary commands, an interactive
Charm/Bubble Tea TUI, and a minimal web interface started on demand. No component
needs to run continuously. Both interactive interfaces use the same application
operations as the CLI; ordinary commands do not require an HTTP server.

## Archive and storage principles

- The filesystem hierarchy is the physical arrangement of the photographs.
- A physical collection/set is a user-named trip, event, or batch selected during import.
- Each collection contains day directories with their original camera/device names.
- Each managed directory has a `.pics` text file using TOML.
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
| File | An individual JPEG, RAW, or another explicitly supported representation. |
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
choosing existing tags. More elaborate tag management remains open.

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

The TUI uses the Charm ecosystem, including Bubble Tea. Intended capabilities
include browsing, tagging, and metadata inspection; detailed interactions are TODO.

Recommended first delivery: import and verify a day, rebuild its index, browse and
rate its captures, stop the application, and reopen with metadata intact.

Export/sync and ZFS snapshot creation/viewing are future work. ZFS is an expected
storage target, but the basic archive must work without it.

## Open product decisions

- **TODO — deployment:** determine whether storage is local to the application or
  reached over SMB/NFS. Recommendation: run SQLite on a local filesystem, either
  on the storage host or as a local index on the client.
- **TODO — tag semantics:** decide case sensitivity, normalization, and whether
  directory tags provide inherited context. Recommendation: keep capture tags
  explicit and expose directory context separately; alternative: inherited tags.
- **TODO — naming and organization:** choose collection naming conventions and
  optional year/month containers. Preserve source day-directory names either way.

