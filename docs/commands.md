# Pictures archive: commands and workflows

Status: initial specification draft, 2026-11-01. Durable data is defined in
[archive format](archive-format.md); scope and terminology are in
[overview](overview.md).

The command names are agreed. `pics` is the working executable name. Flags and
argument positions below are illustrative proposals, not a finalized CLI contract.
The server defaults to port `8787`. A `--server` value names the host as for `ssh`,
including `user@host` and configured aliases, with an optional port of the `pics`
server on that host; an omitted port means `8787`. An SSH port belongs in the SSH
configuration. Connections go through SSH as described under
[access control](overview.md#access-control). Remote operations require a running
`pics` server.

## Import

```sh
pics import /Volumes/CAMERA --server photos --collection 2026-10-kampinos --plan
```

The user selects a named collection for a trip, event, or batch. Import preserves
original camera day-directory names and original image filenames within it.
Users can select complete day directories or individual captures. Selecting a
capture normally includes its available JPEG and RAW representations. Selecting a day
directory also includes its [other files](archive-format.md#other-files), such as
video. Selecting individual captures leaves them out.
The server's library root is configured on the server, not supplied as an arbitrary
destination filesystem path by the client. `--plan` compares and reports without
uploading files or changing authoritative metadata. Transferring follows an
explicit user selection; exact selection flags and prompts remain TODO.

The intended workflow:

1. Scan the selected source. Present original directory names, dates when known,
   capture/file counts, JPEG/RAW availability, other files, and transfer sizes.
2. Ask the server for archive inventory and recorded digests, including matches
   outside the selected collection. Show comparison results before any transfer.
3. Select day directories or captures and a collection; provide day descriptions
   as desired. Show conflicts, existing locations, and planned destination paths.
4. Supply each selected file's expected digest from comparison with its HTTP
   upload. Stream the bytes while hashing on the laptop; the server writes a
   temporary file beside the destination and hashes received bytes.
5. The server flushes writes, rereads the destination temporary file, and checks
   its digest against the expected source digest before finalization.
6. The server finalizes matching files safely, records their digests in `SHA256SUMS`,
   then refreshes its index. Return per-file completion results.
7. Print the [import summary](#import-summary).

Retain source digests in memory for the session. Comparison reads files before
transfer, so this design normally reads uploaded card files twice. Hash transmitted
bytes too and reject a changed source. No persistent laptop checksum cache or
local photo spool is needed. Prefer a single upload request per file with its
expected digest supplied up front over a multi-step upload protocol.

A successful copy alone is not a verified transfer. A capture with one verified
file and one failed file remains partially imported. Retry an interrupted import
by comparing again, retaining completed files and retransmitting incomplete ones.
There is no initial requirement for a durable job queue or byte-offset resume.

Re-import must not overwrite different content sharing the same name. Previously
recorded hashes assist matching, but a new source digest requires reading the
source. A missing destination is not successfully archived merely because history
says it was imported. Distinguish previously verified data from data verified now.

### Compare before transfer

Cover every file under the source path, including files that `pics` does not recognize
and folders outside the day directories. Ignore only a short fixed list of operating
system files, such as `.DS_Store` and `._*`. Present file-level results and summarize
them per capture and day. Other files use the same states, except Partial capture:

| State | Meaning |
| --- | --- |
| Card only | No corresponding archive file or content match was found. |
| Present at target | Matching SHA-256 recorded for an existing destination file of the expected size. |
| Present elsewhere | Matching content exists in another collection/path; show the location. |
| Partial capture | Some JPEG/RAW members are present; others are missing or conflicting. |
| Conflict | Intended destination name exists with different content. |
| Unknown | Candidate lacks sufficient checksum evidence, is unreadable, or has inconsistent metadata. |

Names and sizes provide candidates, not proof of equality. Compute card digests
to establish checksum matches; this requires reading the source and should show
progress. For records used as matches, the server checks current file presence
and size. Recorded digests establish a historical match, not a fresh integrity
check of remote bytes. Use `verify` for current integrity checking.

Skip files already present at the intended destination. A match elsewhere is reported
separately and must not silently redirect the import or discard an intentional second
copy. A conflict holds back the whole capture, as described under [existing day
directories](#existing-day-directories). Recheck the destination under the writer lock
before finalizing; a prior plan does not authorize overwriting a file that appeared or
changed since comparison. Comparison itself never deletes files on either side.

### Import summary

End each import, and each `--plan`, with one account of the whole source path:

```text
418 files on the card
  300 copied and verified now
  112 already in the archive, matched by recorded checksum
    6 not in the archive:
      PRIVATE/M4ROOT/CLIP/C0001.MP4
      ...
```

The counts add up to the total. Files that were not selected, failed, conflict, are
unknown, or cannot be read count as not in the archive. Never suggest that a card is
complete while that number is above zero.

**TODO — files outside day directories:** some cameras keep video in a separate folder
tree. Recommendation: list these files as not in the archive at first, then allow such
a folder to be selected as another source directory.

**TODO — comparison detail:** define sorting, directory summaries, progress, and
on-demand remote hashing for unknown candidates. Recommendation: keep the first
comparison read-only with respect to archive metadata; verification/explicit repair handles
missing or inconsistent expected digests.

### Existing day directories

When the collection already has a day directory with the same name, add to it. This
happens with a second card from the same day and with a repeated import. Compare file by
file:

- Same name and same content: skip it.
- New name: add it. If it would join a capture that is already in the archive, say so in
  the plan, so that two different photos are not paired by accident.
- Same name and different content: conflict. Hold back the whole capture, not only the
  file, so that a RAW never joins another photo's JPEG. Everything else continues.

Never overwrite or rename a file to resolve a conflict. The user can import the captures
that were held back into another collection.

**TODO — selection and prompts:** define interactive versus unattended behavior,
source discovery, dry-run syntax, free-space checks, cancellation, and the selection
mechanism. Recommendation: explicit source path initially; automatic card detection
later. The remote server must remain available for comparison and transfer;
neither side needs to run outside active sessions.

## Verify

```sh
pics verify /tank/photos
# From the laptop, ask the server to verify its configured library:
pics verify --server photos
```

Read the expected checksums from `SHA256SUMS` and hash the current destination files. Report
matches, changed/corrupt files, missing files, and files without an expected digest.
An absent checksum is not a verified result. Do not silently establish a new
baseline for changed or unrecorded files.

Local verification on the storage host can run with the server stopped. Remote
verification runs in the server process: archive bytes stay on the server and
results return to the client. Distinguish read failures from checksum mismatches.
Verification must not modify original image bytes or replace expected checksums
with observed values.

**TODO — scope and reporting:** recommendation: accept a library, collection, or day
path and offer a machine-readable report alongside terminal output. Define filters,
progress, exit codes, and whether successful verification timestamps are persisted.
Alternative: verification is read-only apart from disposable index updates.

## Reindex

```sh
pics reindex /tank/photos
```

Rebuild the central index from the directory tree, archive metadata, and information
extractable from originals. It must work with the previous database deleted and
must not rewrite archive metadata, assign missing ratings, or infer missing authoritative
import history.
Run this on the storage host. Laptop import clients do not rebuild or download
the database; completed remote imports update the server's index in place.

Keep SQL and index-specific behavior behind a small indexing boundary so another
index implementation can replace SQLite. CLI/TUI/web application operations should
not depend on SQLite-specific row shapes.

**TODO — rebuild behavior:** recommendation: a full rebuild initially, publishing the
replacement only after success and keeping an existing usable index if rebuilding
fails. Rebuild in one SQLite transaction, so a running server keeps the old index until
the new one is complete. The [writer lock](archive-format.md#writer-lock) covers
concurrent writes. Define handling of malformed metadata and unavailable originals.
Incremental refresh can follow; it is not a substitute for full rebuild.

## Web

```sh
pics web /tank/photos
# Optional explicit address/port and index path:
pics web /tank/photos --listen 127.0.0.1:9000 --index /var/cache/pics/photos.sqlite
```

Start one server for both the browser UI and laptop comparison/import requests, and run
until stopped. Default listen address: `127.0.0.1:8787`; `--listen` overrides it. Only
the storage host itself can connect directly; other computers come in through SSH, as
described under [access control](overview.md#access-control). Print the configured
address and actual bound port on startup, and fail clearly if the requested port is
occupied. A laptop can use `--server photos` or, for example, `--server photos:9000`
when the server uses a custom port.

Default index location is `.pics-index.sqlite` in the library root; `--index`
overrides it. No second server daemon or separate API listener is required. Keep
the HTTP client and endpoints small, using Go's standard library.

This command replaces the earlier proposed name `browse`. Capabilities include
navigating the hierarchy, browsing captures, rating them, tagging them, and
inspecting metadata.
Display JPEG/RAW pairs as one capture and retain access to the underlying RAW. List
other files by name and size, without previews.
Serve embedded templates and browser assets locally so the interface works offline.

Rating controls must distinguish no rating from `0`, `1`, and `2`, and permit
clearing a rating. Save changes to `.pics` before reporting durable success, then
refresh the index. An index failure must not discard successfully saved metadata.

**TODO — startup and interaction:** define optional browser opening, keyboard
navigation, on-demand previews, sorting, and unrated filters. Comparison should
also be usable without starting a browser. Remote TUI operation is TODO; the
initial required laptop client is the import/compare command.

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

Persist metadata before updating derived indexes. Every writer uses the [writer
lock](archive-format.md#writer-lock); failed operations must not truncate `.pics` or
silently lose unrelated edits. Report what completed, what failed, and what remains
recoverable. Laptop and browser changes go through the server. Commands on the storage
host write directly, also while the server runs. The server accepts only destinations
within its configured library root. Wire paths are archive-relative and must be
validated.

**TODO — HTTP contract:** define inventory/comparison requests, streamed uploads,
expected-digest fields, finalization, per-file results, disconnect behavior, and
client/server compatibility. A lost response is not proof of a failed commit:
compare again before retrying. No custom RPC framework or remote shell is required.

**TODO — CLI contract:** finalize arguments, defaults, output/report formats,
exit codes, and cancellation/resumption semantics before implementing commands.

**TODO — export/sync:** future work. Define selection, destination behavior,
JPEG/RAW inclusion, metadata transfer, and conflict/deletion policy before adding
commands or TUI actions. No destructive synchronization is implied by this draft.

**TODO — ZFS integration:** later optional snapshot creation/viewing after a completed
import. Define dataset boundaries, privileges, and retention separately. Report
snapshot failure separately from successful copy verification.
