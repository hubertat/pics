# Pictures archive: commands and workflows

Status: as implemented, 2026-12-31. Durable data is defined in
[archive format](archive-format.md); scope and terminology are in
[overview](overview.md).

`pics help COMMAND` shows the arguments of a command. Flags may stand before or after
the other arguments; after `--` nothing is a flag. The server defaults to port `8787`. A `--server` value names the host as for `ssh`,
including `user@host` and configured aliases, with an optional port of the `pics`
server on that host; an omitted port means `8787`. An SSH port belongs in the SSH
configuration. Connections go through SSH as described under
[access control](overview.md#access-control). Remote operations require a running
`pics` server.

## Import

```text
pics import SOURCE --server HOST[:PORT] --collection PATH
            [--title TEXT] [--only DAY[/CAPTURE]]... [--copy-existing] [--plan] [--yes]
```

```sh
pics import /Volumes/CAMERA --server photos --collection 2026-10-kampinos --plan
```

| Flag | Meaning |
| --- | --- |
| `--server` | The `pics` server, reached through SSH. Required. |
| `--collection` | Collection path in the library. Required. |
| `--title` | Title of a new collection. |
| `--only` | Copy only this day or capture; may be repeated. |
| `--copy-existing` | Copy also captures that are already elsewhere in the archive. |
| `--plan` | Compare and report, copy nothing. |
| `--yes` | Copy without questions. |

The user selects a named collection for a trip, event, or batch. Import preserves
original camera day-directory names and original image filenames within it. A day
directory is a card directory that directly contains a JPEG or RAW; two with the same
name are refused. Selecting a capture includes its JPEG and RAW. Selecting a day
also includes its [other files](archive-format.md#other-files), such as
video. Selecting individual captures leaves them out.
The server's library root is configured on the server, not supplied as an arbitrary
destination filesystem path by the client.

In a terminal, `import` shows the plan, asks which days to copy (default all), asks a
description for each new day, and asks for confirmation. `--only` skips the day
question and `--yes` skips all questions. Without a terminal, `--yes` or `--plan` is
required.

The workflow:

1. Scan the selected source. Present original directory names, dates when known,
   capture/file counts, JPEG/RAW availability, other files, and transfer sizes.
2. Ask the server for archive inventory and recorded digests, including matches
   outside the selected collection. Show comparison results before any transfer.
3. Select day directories or captures and a collection; provide day descriptions
   as desired. Show conflicts and existing locations.
4. Supply each selected file's expected digest with its HTTP upload. Stream the bytes
   while hashing on the laptop; the server writes a temporary file beside the
   destination and hashes received bytes.
5. The server flushes writes, rereads the destination temporary file, and checks
   its digest against the expected source digest before finalization.
6. The server finalizes matching files safely, records their digests in `SHA256SUMS`,
   then refreshes its index. Return per-file completion results.
7. Print the [import summary](#import-summary).

Retain source digests in memory for the session. Comparison reads files before
transfer, so this design normally reads uploaded card files twice. Hash transmitted
bytes too and reject a changed source. No persistent laptop checksum cache or
local photo spool is needed.

A successful copy alone is not a verified transfer. A capture with one verified
file and one failed file remains partially imported. Retry an interrupted import
by comparing again, retaining completed files and retransmitting incomplete ones.
There is no durable job queue or byte-offset resume. A full disk is reported per file.
Ctrl-C ends the import with the summary.

Re-import must not overwrite different content sharing the same name. Previously
recorded hashes assist matching, but a new source digest requires reading the
source. A missing destination is not successfully archived merely because history
says it was imported. Distinguish previously verified data from data verified now.

### Compare before transfer

Cover every file under the source path, including files that `pics` does not recognize
and folders outside the day directories. Ignore only a short fixed list of operating
system files, such as `.DS_Store` and `._*`. Each day line counts its JPEG, RAW, and
other files and their states, printed as `new`, `already there`, `only elsewhere`,
`unknown`, and `conflict`, plus `missing there` for a recorded file that is gone and will
be restored. A partial capture is listed after a transfer. Other files use the same
states, except Partial capture:

| State | Meaning |
| --- | --- |
| Card only | No corresponding archive file or content match was found. |
| Present at target | Matching SHA-256 recorded for an existing destination file of the expected size. |
| Present elsewhere | Matching content exists in another collection/path; show the location. |
| Partial capture | Some JPEG/RAW members are present; others are missing or conflicting. |
| Conflict | Intended destination name exists with different content. |
| Unknown | Candidate lacks sufficient checksum evidence, is unreadable, or has inconsistent metadata. |

Names and sizes provide candidates, not proof of equality. Compute card digests
to establish checksum matches; only files that have a record at the destination, or whose
size occurs in the archive, are read for this, with progress in bytes. For records used as matches, the server checks current file presence
and size. Recorded digests establish a historical match, not a fresh integrity
check of remote bytes. Use `verify` for current integrity checking.

Skip files already present at the intended destination. A match elsewhere is reported
separately and does not redirect the import. A capture whose files are all in the
archive, here or elsewhere, is skipped unless `--copy-existing` is given. A conflict holds back the whole capture, as described under [existing day
directories](#existing-day-directories). Recheck the destination under the writer lock
before finalizing; a prior plan does not authorize overwriting a file that appeared or
changed since comparison. Comparison itself never deletes files on either side.

### Import summary

End each import, and each `--plan`, with one account of the whole source path:

```text
5 files on the card
      4  copied and verified now
      1  NOT in the archive:
         PRIVATE/C0001.MP4: outside day directories

NOT all files on the card are in the archive.
```

The other rows are `already there, verified now and recorded`, `already in the archive,
matched by recorded checksum`, and `already in the archive, only elsewhere`; a row of
zero is left out. The last line is that one or `All files on the card are in the
archive.` Before copying, and with `--plan`, the rows say what is `to copy`, `to verify
and record`, and what `will NOT be copied`, with unselected files as one count.

The counts add up to the total. Files that were not selected, failed, conflict, are
unknown, or cannot be read count as not in the archive. Never suggest that a card is
complete while that number is above zero.

**Files outside day directories**, such as video that some cameras keep in a separate
tree, are compared and listed as not in the archive. Selecting such a folder is deferred.

**Comparison detail:** days and files are sorted by path, and comparison is read-only.
There is no remote hashing request: an archived file without a digest is `unknown`, and
its upload settles it, as recorded or as a conflict.

A card directory that cannot be read makes the summary say that the scan is incomplete.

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
that were held back into another collection. If a later file of a capture fails, the
capture stays partial and the summary lists it. A directory that has files but no `.pics`
is not taken over.

**Selection and prompts:** the source path is explicit; automatic card detection is
deferred. There is no free-space check in advance. The server must be running for
comparison and transfer.

## Verify

```text
pics verify DIR [--json]
pics verify --server HOST[:PORT] [PATH] [--json]
```

```sh
pics verify /tank/photos
# From the laptop, ask the server to verify its library, or one path in it:
pics verify --server photos
pics verify --server photos 2026-10-kampinos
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

**Scope and reporting:** `DIR` is a library, collection, day, or any directory; it needs
no library above it. There are no filters, and nothing is persisted. The output lists
findings and then counts; progress goes to a terminal only. The statuses are `ok`,
`changed`, `missing`, `unrecorded`, `malformed` (a `SHA256SUMS` file), and `unreadable`.
`--json` prints one object per file, then `{"done":true}` if everything was checked:

```json
{"path":"2026-10-kampinos/14950121/DSC_0123.JPG","status":"ok"}
{"done":true}
```

Finding no files at all is a failure, since the archive may not be mounted.

## Reindex

```text
pics reindex DIR [--index FILE]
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

**Rebuild behavior:** a full rebuild in one SQLite transaction under the [writer
lock](archive-format.md#writer-lock), so a running server keeps the old index until the
new one is complete. A malformed day is indexed with its files, without ratings, and
reported. A directory that cannot be listed aborts and keeps the old index. `web` and
`tui` rebuild only a missing index or one with another schema version. Incremental
refresh of anything but the day just changed is deferred.

## Web

```text
pics web DIR [--listen ADDRESS:PORT] [--index FILE]
```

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
overrides it, and inside the library the name must start with `.pics-index`. No second server daemon or separate API listener is required. Keep
the HTTP client and endpoints small, using Go's standard library.

Capabilities include
navigating the hierarchy, browsing captures, rating them, tagging them, and
inspecting metadata.
Display JPEG/RAW pairs as one capture and retain access to the underlying RAW. List
other files by name and size, without previews.
Serve embedded templates and browser assets locally so the interface works offline.

Rating controls must distinguish no rating from `0`, `1`, and `2`, and permit
clearing a rating. Save changes to `.pics` before reporting durable success, then
refresh the index. An index failure must not discard successfully saved metadata.

**Startup and interaction:** no browser is opened. Lists are sorted by name; a day
filters by rating and tag, and `find` searches the library by rating (including
unrated), tag, and collection. Comparison is done by `import --plan`; a remote TUI is
deferred. Following a link waits for running saves, a failed save stays visible until it
is dismissed, and previous, next, and `Esc` keep the filter.

| Key | Action |
| --- | --- |
| Arrows or `h j k l` | Move; on a capture page, left and right go to the previous and next capture |
| `Enter`, `Esc` | Open, go up (`Esc` also leaves a text field) |
| `0` `1` `2`, `x` | Rate, clear the rating |
| `t` | Tag |

## TUI

```text
pics tui DIR [--index FILE]
```

Start an interactive interface built with Charm/Bubble Tea and suitable companion
components, on the storage host. Capabilities include browsing, rating, tagging, and
metadata inspection. It uses the same archive rules and operations as the other
interfaces.

It has text lists of collections, days, and captures. A capture row shows the key,
`JPG+RAW`, the rating (`-` for none), and tags; `!` marks a problem. A details pane with
files, sizes, digests, EXIF, and problems stands beside the list from 72 columns; `Tab`
shows it over the whole width, also in a narrower window.

| Key | Action |
| --- | --- |
| Arrows or `j k`; `PgUp PgDn`; `g G` | Move, page, first and last |
| `Enter`, `Esc` | Open, go back; `Esc` first clears a filter, and quits from collections |
| `/` | Filter by substring, without case: names, titles, dates, or tags |
| `0` `1` `2`, `x` | Rate, clear the rating (captures) |
| `t` | Tag: `name` adds, `-name` removes, `Tab` completes |
| `Tab`, `r` | Details over the whole width, reload (captures) |
| `q`, `Ctrl-C` | Quit; `Ctrl-C` also while typing |

Bulk actions and terminal images are deferred.

## Desktop client

```text
pics-gui [DIR [--index FILE] | --server HOST[:PORT]]
```

A native window on the same library, built with go-gui. Without arguments it opens the
source that opened last, else the start screen. `DIR` is a library on this machine, and
`--index` its index file. `--server` reaches a `pics web` server through SSH, as
`pics import` does, and browsing shares one connection. Wrong arguments print one line
of usage and exit with status 2.

Screens:

- **Start:** the server or the library folder to open. A failed try shows its error.
- **Collections and days:** lists with counts. `Enter` opens.
- **Grid:** the thumbnails of a day, with the selected capture's rating, tags, files and
  EXIF beside them. `f` finds across all days. `Enter` shows the photo large. "Save a
  copy" writes into `~/Downloads`.
- **Import (`i`):** choose a card and a collection, compare, tick days or captures, copy,
  then open the imported photos. `Esc` leaves it running; the header shows its progress.
- **Verify (`v`):** check what the screen shows against its checksums: the library, a
  collection or a day.

| Key | Action |
| --- | --- |
| Arrows or `h j k l`; `PgUp PgDn`; `Home End` or `g G` | Move, page, first and last |
| `Enter`, `Esc` | Open, go back |
| `0` `1` `2`, `x` | Rate, clear the rating (number pad too) |
| `t` | Tag: a name adds it, `-name` removes it |
| `p` | Photo: hide or show the panel |
| `n` | Next after rating, on or off: when on, a rating moves to the next capture |
| `/` | Filter the day by tag |
| `f`, `i`, `v` | Find, import, verify |
| `Space`, `a`, `c` | Import plan: tick, tick all, copy |
| `r` | Reload; after a lost connection, reconnect |

Changes show at once, marked as unsaved, and are sent in order. The header counts those
still waiting. Closing the window, or opening another library, asks first while changes
wait, or an import or a verification runs.

If the connection to the server is lost, nothing is sent. The window shows the error,
and changes wait in order. `r` or "try again" reconnects; the next action after the loss
also makes one try on its own. Nothing is polled in the background. A change whose
answer was lost is read back and is never sent again, so a value that another client
saved since is not overwritten. It shows as "not confirmed" until dismissed. A busy
archive that refuses a change is tried again a few times before it waits.

## Shared behavior and later work

Persist metadata before updating derived indexes. Every writer uses the [writer
lock](archive-format.md#writer-lock); failed operations must not truncate `.pics` or
silently lose unrelated edits. Report what completed, what failed, and what remains
recoverable. Laptop and browser changes go through the server. Commands on the storage
host write directly, also while the server runs. The server accepts only destinations
within its configured library root. Wire paths are archive-relative and must be
validated.

## Exit status

| Code | Meaning |
| --- | --- |
| 0 | Done. For `import`, all card files are archived; for `verify`, all are `ok`. |
| 1 | Could not finish: connection, lock, or I/O. |
| 2 | Wrong arguments. |
| 3 | Findings: unarchived card files or an incomplete card scan (also with `--plan`), verify findings, or reindex problems. |
| 130 | Interrupted. Run an import again to copy the rest; there is no resume within a file. |

Stopping `web` with Ctrl-C is exit 0.

## HTTP API

Bodies are JSON; errors are `{"error":"text"}`. No custom RPC framework or remote shell is
used.

| Request | Success |
| --- | --- |
| `GET /api/v1/inventory` | 200: `files`, `days` with their `[captures]`, and `problems`, read from the archive |
| `POST /api/v1/days` | 201 created, 200 existed |
| `PUT /api/v1/files/{path}` | 201 stored; 200 present or recorded |
| `POST /api/v1/verify?path=P` | 200, the lines of `verify --json`; omit `path` for the library |

```text
POST /api/v1/days
{"collection":"2026-10-kampinos","collection_title":"Kampinos","name":"14950121",
 "date":"2025-01-21","title":"","description":"Afternoon walk"}
→ {"path":"2026-10-kampinos/14950121"}

PUT /api/v1/files/2026-10-kampinos/14950121/DSC_0123.JPG
    ?sha256=…&import=2026-10-31T18:04:05Z&source=DCIM%2F14950121&device=SONY+ILCE-7M4
    &seen=DSC_0123.NEF
Content-Length: 8123456
→ {"result":"stored"}, plus "warning" if the index was not updated
```

`seen`, repeated, names the archived files of the same capture that the client knows;
the server refuses the upload if that has changed. Errors are 400 invalid input, 403
wrong `Host` or cross-origin, 404 no such day, 409 conflict, 411 no `Content-Length`,
422 size or digest mismatch, 500 I/O error or malformed metadata, 503 lock timeout, and
507 disk full. A lost response is not proof of a failed commit: import again, which
compares first.

## Later work

**Export/sync:** deferred. No destructive synchronization is implied.

**ZFS integration:** deferred: optional snapshot creation and viewing after a completed
import.
