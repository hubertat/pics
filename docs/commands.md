# Pictures archive: commands and workflows

Status: initial specification draft, 2026-11-01. Durable data is defined in
[archive format](archive-format.md); scope and terminology are in
[overview](overview.md).

The command names are agreed. `pics` is the working executable name. Flags and
argument positions below are illustrative proposals, not a finalized CLI contract.

## Import

```sh
pics import /media/CAMERA --to /tank/photos --collection 2026-10-kampinos
```

The user selects a named collection for a trip, event, or batch. Import preserves
original camera day-directory names and original image filenames within it.
Users can select complete day directories or individual captures. Selecting a
capture normally includes its available JPEG and RAW representations.

The intended workflow:

1. Scan the selected source. Present original directory names, dates when known,
   capture/file counts, JPEG/RAW availability, and transfer sizes.
2. Select data and a collection; provide titles or descriptions for days as desired.
3. Show a transfer plan, identifying existing data, naming conflicts, and destination
   paths before copying.
4. Copy selected files into temporary destination files while calculating SHA-256.
5. Flush writes, reread each destination, and compare its SHA-256 with the digest
   computed from source bytes during copying.
6. Finalize matching files safely and persist their checksums and verification
   results in durable metadata. Report failures and partial completion separately.

A successful copy alone is not a verified transfer. A capture with one verified
file and one failed file remains partially imported. Interrupted work must be
recoverable without overwriting unrelated files; the durable recovery format is
TODO in the archive specification.

Re-import must not overwrite different content sharing the same name. Previously
recorded hashes assist matching, but a new source digest requires reading the
source. A missing destination is not successfully archived merely because history
says it was imported. Distinguish previously verified data from data verified now.

**TODO — repeated-import policy:** recommendation: match source content and existing
destination records, skip known matches when present, and label their verification
as historical unless checked again. Alternative: freshly verify every matching
destination on every import. Define the fast-skip trust policy explicitly.

**TODO — folder collisions:** recommendation: stop the affected operation and request
another collection/device namespace when identical source directory names represent
different data. Alternatives: an explicit device level or user-approved renaming.
Never merge conflicting directories merely because names match.

**TODO — selection and prompts:** define interactive versus unattended behavior,
source discovery, dry-run syntax, free-space checks, cancellation, and the selection
mechanism. Recommendation: explicit source path initially; automatic card detection
later. Import itself does not require a persistent background service.

## Verify

```sh
pics verify /tank/photos
```

Read durable expected checksums and hash the current destination files. Report
matches, changed/corrupt files, missing files, and files without an expected digest.
An absent checksum is not a verified result. Do not silently establish a new
baseline for changed or unrecorded files.

Verification can run while the web interface is stopped. It must distinguish a
read failure from a checksum mismatch. Its main result is a report; it must not
modify original image bytes or replace expected checksums with observed values.

**TODO — scope and reporting:** recommendation: accept a library, collection, or day
path and offer a machine-readable report alongside terminal output. Define filters,
progress, exit codes, and whether successful verification timestamps are persisted.
Alternative: verification is read-only apart from disposable index updates.

## Reindex

```sh
pics reindex /tank/photos
```

Rebuild the central index from the directory tree, `.pics` metadata, and information
extractable from originals. It must work with the previous database deleted and
must not rewrite `.pics`, assign missing ratings, or infer missing authoritative
import history.

Keep SQL and index-specific behavior behind a small indexing boundary so another
index implementation can replace SQLite. CLI/TUI/web application operations should
not depend on SQLite-specific row shapes.

**TODO — rebuild behavior:** recommendation: a full rebuild initially, publishing the
replacement only after success and keeping an existing usable index if rebuilding
fails. Define handling of malformed metadata, unavailable originals, and concurrent
writes. Incremental refresh can follow; it is not a substitute for full rebuild.

## Web

```sh
pics web /tank/photos
```

Start the web interface on demand and run until stopped. This command replaces
the earlier proposed name `browse`. Intended capabilities are navigating the
hierarchy, browsing captures, rating them, tagging them, and inspecting metadata.
Display JPEG/RAW pairs as one capture and retain access to the underlying RAW.
Serve embedded templates and browser assets locally so the interface works offline.

Rating controls must distinguish no rating from `0`, `1`, and `2`, and permit
clearing a rating. Save changes to `.pics` before reporting durable success, then
refresh the index. An index failure must not discard successfully saved metadata.

**TODO — startup and interaction:** recommendation: loopback-only binding, browser
opening, and keyboard navigation. Define port
selection, browser-opening control, thumbnail/previews, sorting, and unrated filters.
Any network-accessible mode requires a separate access design.

## TUI

```sh
pics tui /tank/photos
```

Start an interactive interface built with Charm/Bubble Tea and suitable companion
components. Intended capabilities include browsing, tagging, and metadata inspection.
It uses the same archive rules and operations as the other interfaces.

**TODO — interaction design:** define the initial screens, navigation, rating support,
bulk actions, keyboard bindings, and whether browsing includes terminal images or a
text-based capture list. Recommendation: begin with collection/day/capture lists,
metadata, and tagging; image protocols can be added later.

## Shared behavior and later work

Persist metadata before updating derived indexes. Coordinate concurrent writers;
failed operations must not truncate `.pics` or silently lose unrelated edits.
Report what completed, what failed, and what remains recoverable.

**TODO — CLI contract:** finalize arguments, defaults, output/report formats,
exit codes, and cancellation/resumption semantics before implementing commands.

**TODO — export/sync:** future work. Define selection, destination behavior,
JPEG/RAW inclusion, metadata transfer, and conflict/deletion policy before adding
commands or TUI actions. No destructive synchronization is implied by this draft.

**TODO — ZFS integration:** later optional snapshot creation/viewing after a completed
import. Define dataset boundaries, privileges, and retention separately. Report
snapshot failure separately from successful copy verification.
