# Implementation plan: CLI, server, web, TUI

Status: implemented, 2026-12-31. Based on the three spec documents. The GUI has its own [plan](gui-plan.md).
Where this plan adds to the specs, task T12 updates the specs. D1–D21 cover every TODO in the specs;
D22–D27 are not asked for there, but the code needs them.

## 1. Decisions

| # | TODO | Decision | Reason |
| --- | --- | --- | --- |
| D1 | Pairing override | Optional `[captures]` table in the day `.pics`: key → list of filenames. Read it; edit it by hand only. Rules in 2.1. | Spec recommendation. Without it an ambiguous pair has no way out. |
| D2 | Moves and renames | **Deferred.** Reindex reports ratings and tags whose capture no longer exists, and keeps them. | No command moves files. |
| D3 | Provenance | `.pics-imports` (TOML), one `[[import]]` per import and source directory. A filename is in at most one entry of its day; adding it moves it. An entry counts only for files that `SHA256SUMS` lists. Later `verify` runs are not recorded. | Spec recommendation. A counted entry is the historical verification; a crash cannot leave a second claim. |
| D4 | TOML editing | Find byte ranges with go-toml's `unstable.Parser`, splice bytes, then decode the result and compare it with the intended value before writing. | Checked in v2.4.3 (section 4). The second decode means a wrong splice is refused, never saved. |
| D5 | Temporary files | Restart from zero. A temporary file is `flock`ed while in use; every import that writes to a day first deletes the ones there that nobody locks. An archived file without a digest is hashed and recorded on retry. | Spec recommendation. The lock tells live from stale without guessing by age. |
| D6 | Compatibility | `version` missing or not `1`: report it, never write that file. Unknown fields are ignored and survive edits. No migration code. | Spec recommendation. |
| D7 | Derivatives | None stored. The grid shows the EXIF thumbnail inside the JPEG, or the original if there is none. The capture page shows the original JPEG. RAW-only captures show a text tile. | No decoder, cache or image dependency. Larger previews **deferred**. |
| D8 | Directory roles | Explicit `role = "library"`, `"collection"` or `"day"` in `.pics`. A directory without `.pics` is organizational. The library `.pics` is written by hand. | Spec recommendation. It also stops two processes from using different roots, and so different locks. |
| D9 | Dates | The most common `DateTimeOriginal` calendar date among the day's photos; a tie takes the earlier. Camera local time, no zone conversion. No EXIF: omit `date`. The plan shows it, the user confirms by continuing, and an existing `date` is never changed. | Correct a wrong clock by editing `.pics`. |
| D10 | Files outside day directories | Compare them and list them as not in the archive. Selecting such a folder: **deferred**. | Spec recommendation. |
| D11 | Comparison detail | Sort by path. Progress in bytes. Read-only. Hash a card file during comparison if its target has a checksum record, or if the archive holds a file of that size; hash the rest just before upload. No remote hashing request: an upload request settles an Unknown file (2.4). | Different size proves different content, so `--plan` on a new card is fast. |
| D12 | Selection and prompts | Explicit source path. Terminal: choose days, then confirm. `--only` and `--yes` for unattended use. A full disk is reported per file (507). Ctrl-C finishes with the summary. Card detection **deferred**. | Spec recommendation. |
| D13 | Verify scope | Library, collection, day or any directory below the root. `--json`. No filters. Read-only, nothing persisted. | Spec recommendation. |
| D14 | Rebuild | One SQLite transaction in WAL mode under the writer lock. A malformed day is indexed with its files, no ratings, and a problem text. A directory that cannot be listed aborts and keeps the old index. `user_version` checks the schema only: after a crash or an index warning, run `pics reindex`. Incremental refresh **deferred**, except the day just changed. | Checked: a second connection reads the old rows until commit. |
| D15 | Web interaction | No browser opening. Keys in 2.6. Sort by name. Filters: rating (including unrated), tag, collection. | Smallest useful set. |
| D16 | TUI interaction | Text lists for collections, days and captures, with a details pane, rating and tagging. Bulk actions and images **deferred**. | Spec recommendation. |
| D17 | HTTP contract | Four endpoints under `/api/v1/` (2.4). Another version is a 404, which the client reports as a version mismatch. | One request per file, no negotiation. |
| D18 | CLI contract | Section 2.5. | |
| D19 | Tags | Stored as typed after trimming; case-sensitive; no inheritance. Interfaces offer existing tags. No Unicode normalization. | Spec recommendation; completion prevents most variants. |
| D20 | Naming, organization | Any valid relative path is a collection name, so `2026/kampinos` works. No enforced pattern. | The hierarchy belongs to the user. |
| D21 | Export/sync, ZFS | **Deferred.** | Marked as future work. |
| D22 | Finalize | Hard link, not `rename`. | `rename` replaces an existing file; a hard link fails with "exists", even against programs that ignore the lock. The archive file system must support hard links (ZFS, ext4, APFS do). |
| D23 | Import target | A `Target` interface, implemented by the HTTP client and by a fake in tests. Local import is **deferred**. | Import logic is tested without a network. |
| D24 | EXIF | Own reader in `archive/exif.go`: TIFF header, IFD0, Exif IFD, IFD1. CR3, RAF, RW2 and ORF use other containers: archived normally, date unknown. | A prototype read date, make, model and orientation from GoPro and Canon JPEG, Sony ARW, Nikon NEF and Canon CR2 samples. `goexif` has had no release since 2019; `imagemeta` v1.1.0 is 46,000 lines with 7 direct dependencies. |
| D25 | Read path | Pages for one day read the archive; library-wide lists read the index. | A hand-edited `.pics` is right at once on its day page, and in searches after `reindex`. |
| D26 | Rating type | A string type: `""`, `"0"`, `"1"`, `"2"`. | The Go zero value means unrated and can never become a real rating of 0. |
| D27 | `Host` check | Ignore the port. Always accept `localhost`, `127.0.0.0/8` and `::1`; also the `--listen` host; on a wildcard address, any IP literal. | DNS rebinding needs a name, and a phone must be able to use the address. |

## 2. Contracts

### 2.1 Names, roles and grouping

- Reserved, compared without case: `SHA256SUMS` and every name starting with `.pics`.
- Ignored system files, on card and archive: `.DS_Store`, `._*`, `.Spotlight-V100`, `.Trashes`,
  `.fseventsd`, `.TemporaryItems`, `System Volume Information`, `Thumbs.db`, `desktop.ini`, `.zfs`,
  `lost+found`.
- A valid name is UTF-8, 1–255 bytes, without `/`, `\` or control characters, and is not `.`, `..`,
  reserved or ignored. A card file with an invalid name is Unknown, with the reason.
- A valid path passes `fs.ValidPath`, is not `.`, and has only valid names. This is required:
  `ServeMux` decodes `a%2F..%2Fb` to `a/../b`. Use `os.Root` for all access; it follows symlinks
  inside the root, so `Lstat` every component first and refuse symlinks. Scans report symlinks and
  irregular files, never follow them. Local users swapping directories mid-upload are out of scope.
- A new name that equals an existing entry only without case is a conflict. So is "exists" from the
  file system without an identical entry (Unicode forms on APFS).
- Extensions, without case. JPEG: `.jpg .jpeg`. RAW: `.arw .cr2 .cr3 .dng .nef .nrw .orf .pef .raf
  .rw2 .srw`. Everything else is an other file.
- The capture key is the filename without its last extension, compared exactly. `[captures]` entries
  take their files out of the inferred groups. They hold at most one JPEG and one RAW. A file that
  is listed twice, missing, or not JPEG or RAW is a problem of that entry (uploads: 2.3).
- A capture has a **problem** if it has more than one JPEG or RAW, a faulty override, an override
  key equal to an inferred group that still has files, or a key that is not a valid name (`.jpg` has
  an empty key). It is shown with its files and stored rating, but cannot be rated, tagged or
  imported. To import one, add `[captures]` to the archived day, then import again.
- A source day directory is a card directory that directly contains a JPEG or RAW; the source path
  itself can be one. Two with the same base name: refuse and name both.

### 2.2 Metadata files

`.pics` (mode 0644, UTF-8 without BOM). Fields by role:

```toml
version = 1               # required
role = "day"              # required: library, collection, day
date = 2025-01-21         # day only, optional, TOML local date
title = "Kampinos"        # optional
description = "Walk"      # optional
[ratings]                 # day only; integers 0, 1, 2
DSC_0123 = 2
[tags]                    # day only; arrays of strings
DSC_0123 = ["forest", "family"]
[captures]                # day only; see 2.1
"DSC_0125-b" = ["DSC_0125.DNG"]
```

A new library needs a `.pics` with two lines, written by hand: `version = 1` and `role = "library"`.

- A wrong type, rating or tag makes the file malformed: reported, never written.
- Set a value: replace only the value bytes. New key: append after the last entry of its table. New
  table: append at the end of the file.
- Clear a value: remove the entry; a comment on the same line stays as its own line. Clearing the
  last tag removes the key. An empty table header stays.
- Changing a tag array loses the comments inside it. Inline `ratings = {…}` and dotted `ratings.X =
  1` are readable; an edit that would give an invalid document fails with "edit this file by hand".
- A tag is trimmed, 1–100 bytes, without control characters or commas. Adding a present tag or
  removing an absent one writes nothing.

`SHA256SUMS`: 64 lowercase hex digits, **two** spaces, the name, `\n`; sorted by name bytes. Reading
also accepts uppercase hex, and a space and `*` instead of two spaces. Malformed: any other line, a
blank line, an invalid name, a duplicate. A malformed file is reported with its line number and
blocks writes to that day.

`.pics-imports` is written only by the program, so it is re-encoded as a whole:

```toml
version = 1
[[import]]
time = 2026-10-31T18:04:05Z       # start of the import, UTC; with source, identifies it
source = "DCIM/14950121"
device = "SONY ILCE-7M4"          # omitted when unknown
files = ["DSC_0123.JPG", "DSC_0123.NEF"]
```

Temporary files are `.pics-tmp-<26 random characters>` in the destination directory. Replacing
metadata, under the lock: write temporary, fsync, rename, fsync directory; keep the mode.

### 2.3 Write sequences

Lock: `.pics-lock` in the library root, `flock(LOCK_EX|LOCK_NB)` every 50 ms for 5 s, then
`ErrLocked`. A changed day is indexed inside the same lock, so an older view cannot replace a newer
one. A failure is reported as "saved, index not updated" and never undoes the save.

Receiving one file:
1. Validate. If the destination exists, go to *existing*. Take the lock, run the *check*, create the
   temporary file and `flock` it, so cleanup never finds it unlocked. Release the lock, stream while
   hashing, fsync, reopen, reread and hash. A size or digest mismatch deletes it.
2. Take the lock and run the same *check* again.
3. Link the temporary file, checked to be still the open one, to the final name; "exists" is a
   conflict. Remove the temporary name, fsync the directory.
4. Update `.pics-imports`, then `SHA256SUMS`. The digest line, last, marks the file as complete.
5. Update the index. Release the lock.

*Check*: malformed `.pics`, `SHA256SUMS` or `.pics-imports` stops. Repeat the path checks. Conflict
if a record for this name has another digest, even if the file is missing; if `seen` (2.4) differs;
or if the resulting capture has a problem. For this, `[captures]` members not yet archived count as
there, so they never block an upload.

*Existing*: a recorded digest and size equal to the expected ones is `present`; different is a
conflict. Without a record, hash the archived file and keep it open; different is a conflict. If
equal, take the lock, check that the path is still that file (`os.SameFile`) with the same size and
time as before, and parse all three metadata files; malformed stops. If a record has
appeared, an equal one is `present` and provenance stays, another is a conflict. Otherwise steps 4
and 5: `recorded`. The archived file is never touched. `seen` is not compared: no pair is created.

Creating a day, under the lock: always delete stale temporary files in it first. Create missing
parents, then the collection and the day, each synced into its parent before its `.pics` is written.
Before every success, fsync each directory from the root to the day, the day included. A directory
without `.pics` is accepted only if empty after cleanup, so a retry works. Collections cannot be
nested. Existing metadata is never changed.

### 2.4 HTTP API

JSON bodies; errors are `{"error":"text"}`. Checks: `Host`, `http.CrossOriginProtection`, route.

| Request | Success | Errors |
| --- | --- | --- |
| `GET /api/v1/inventory` | 200 | 500 |
| `POST /api/v1/days` | 201 created, 200 existed | 400, 409, 500, 503 |
| `PUT /api/v1/files/{path...}` | 201 stored, 200 present or recorded | 400, 404 no such day, 409, 411, 422, 500, 503, 507 |
| `POST /api/v1/verify?path=P` | 200, NDJSON stream | 400, 404 |

400 invalid input · 403 wrong Host or cross-origin · 409 conflict · 411 no `Content-Length` · 422
size or digest mismatch · 500 I/O error or malformed metadata · 503 lock timeout · 507 disk full.

```text
GET /api/v1/inventory                       (reads the archive, not the index)
{"files": [{"path":"2025-01-kampinos/14950121/DSC_0123.JPG","size":8123456,"sha256":"…"},
           {"path":"…/DSC_0124.JPG","size":8000000},            no recorded digest
           {"path":"…/DSC_0125.JPG","sha256":"…","missing":true}],
 "days": [{"path":"2025-01-kampinos/14950121","captures":{"DSC_0125-b":["DSC_0125.DNG"]}}],
 "problems": [{"path":"…/14950122/SHA256SUMS","text":"line 3: malformed"}]}
POST /api/v1/days
{"collection":"2025-01-kampinos","collection_title":"Kampinos","name":"14950121",
 "date":"2025-01-21","title":"","description":"Afternoon walk"}
→ {"path":"2025-01-kampinos/14950121"}
PUT /api/v1/files/2025-01-kampinos/14950121/DSC_0123.JPG
    ?sha256=…&import=2026-10-31T18:04:05Z&source=DCIM%2F14950121&device=SONY+ILCE-7M4
    &seen=DSC_0123.ARW                      repeated
Content-Length: 8123456
Expect: 100-continue
→ {"result":"stored"}   or "present", "recorded"; plus "warning":"…" if the index failed
POST /api/v1/verify?path=2025-01-kampinos           (omit path for the whole library)
{"path":"2025-01-kampinos/14950121/DSC_0123.JPG","status":"ok"}
{"path":"…","status":"changed"}
{"done":true}                               the whole path was traversed
```

- `days` lists every managed day, also empty ones, with its `[captures]`. The client groups archived
  and new files with the same `pics.NewDay` as the server, which gives it new days and joins.
- `seen` names the archived files of the same capture that the client knows, itself included if it
  exists; for an other file, only itself. For a new name the server's set must be equal, otherwise
  409, so an unknown file that has vanished is refused. After each success the client adds the file.
- The server rejects known conflicts before it reads the body. `Expect: 100-continue` then only
  saves the transfer: when `ExpectContinueTimeout` (1 minute) expires first, the client sends the
  body and gets the status or a broken connection.
- A broken connection or lost response proves nothing: the client stops and says to import again. On
  a disconnect the server deletes the temporary file. Its only timeout is `ReadHeaderTimeout`.
- A file of 0 bytes is sent with `http.NoBody`; other readers become chunked and would get 411.
- Verify status: `ok`, `changed`, `missing`, `unrecorded`, `malformed` (the `SHA256SUMS` file; other
  files there are `unrecorded`), `unreadable` (file or directory); the last two with `"text"`. An
  unlisted directory or a cancelled run gives no `done`, and the client fails. All regular files
  below the path are covered, also in directories without `.pics`.

Laptop transport: `http.Transport.DialContext` starts `ssh -oServerAliveInterval=15 -W
127.0.0.1:PORT -- HOST` and wraps its stdin and stdout as a `net.Conn`; if ssh fails, the last 4 KiB
of its stderr are in the error. URL host is `127.0.0.1:PORT`, `MaxConnsPerHost` is 1. `Client.Close`
closes the pipes, kills the ssh child and waits for it; every command calls it, also when cancelled. Refuse a host that is empty or starts with `-`. `--server` is
`[user@]host[:port]`, IPv6 as `[::1]:9000`.

Client states at the target: **absent**; **missing** (recorded, equal digest; an upload restores
it); **present** (recorded, equal digest and size); **unknown** (no record and same size, malformed
day, or unreadable card file); **conflict** (any other existing file or record). An equal digest
with another size is a conflict: the archived copy is damaged. **Elsewhere** lists other paths with
a present file of equal recorded digest and equal size.

Transfer rules, one file at a time:
- Call `EnsureDay` for every day before writing to it, also an existing one.
- A conflict, a capture problem, or a `[captures]` member neither on the card nor in the archive
  holds back the whole capture. Settle all its unknown files before the first publish; a 409 or a
  failure holds back the members not yet sent.
- A capture is skipped only when all its files are in the archive, here or elsewhere. If one must be
  copied, members present elsewhere are copied too, so the pair stays together. `--copy-existing`
  also copies captures that are fully present elsewhere.
- The plan marks files that would join an archived capture; confirming it, or `--yes`, copies them.
- Hash the bytes sent; if they differ from the first reading, report "source changed".

### 2.5 CLI

```text
pics import SOURCE --server HOST[:PORT] --collection PATH
            [--title TEXT] [--only DAY[/CAPTURE]]... [--copy-existing] [--plan] [--yes]
pics verify DIR [--json]
pics verify --server HOST[:PORT] [PATH] [--json]
pics reindex DIR [--index FILE]
pics web DIR [--listen 127.0.0.1:8787] [--index FILE]
pics tui DIR [--index FILE]
```

- Flags may follow positional arguments; package `flag` needs a small helper for that.
- `import` in a terminal: show the plan, ask which days (default all), ask a description for each
  new day (empty for none), confirm. `--only` skips the day question. `--yes` skips all questions.
  Without a terminal, `--yes` or `--plan` is required.
- `--title` applies to a new collection. `--only DAY` includes other files, `DAY/CAPTURE` does not.
- No command creates a library. A directory without `role = "library"` is refused, and the message
  shows the two lines of 2.2. It may be an unmounted archive's mount point.
- `--index` inside the library must have a name starting with `.pics-index`, checked before SQLite
  opens it. Such names are reserved, so scans and file routes skip the database and its companions.
- `verify DIR` accepts any directory, without a library above it. No files found is exit 1.
- `verify --json` prints the NDJSON lines of 2.4. Default output lists only findings, then counts.
  Results go to stdout; progress goes to stderr and only to a terminal.
- `web` and `tui` rebuild a missing index, or one with another schema version, at startup. `web`
  prints the bound address and warns when it is not loopback.

The import summary adds up to the total: copied and verified now; already there, verified now and
recorded; matched by recorded checksum at the target; the same, only elsewhere; not in the archive
(listed, with reasons). If a card directory is unreadable, it says that the scan is incomplete.

Exit codes: **0** done (import: all card files are archived; verify: all ok) · **1** could not
finish (connection, lock, I/O) · **2** wrong arguments · **3** findings (unarchived files or an
incomplete card scan, also with `--plan`; verify findings; reindex problems) · **130** interrupted
(`web` exits 0 when it is stopped).

### 2.6 Web

| Route | Content |
| --- | --- |
| `GET /` | Collections with date range and counts; tags |
| `GET /collection/{path...}` | Days: date, title, counts |
| `GET /day/{path...}` | Capture grid, other files, problems. `?rating=` and `?tag=` filter it |
| `GET /capture/{path...}` | Path is day + `/` + key: JPEG, rating, tags, files, EXIF, digests, previous and next |
| `GET /find?rating=&tag=&collection=` | Captures across the library; `rating=none` is unrated; 200 per page |
| `GET /file/{path...}` | Original with range support. JPEG inline, everything else as attachment |
| `GET /thumb/{path...}` | EXIF thumbnail, else redirect to `/file/` |
| `POST /rating/{path...}` | Form `rating` = `0`, `1`, `2` or empty to clear. Returns the capture's controls |
| `POST /tags/{path...}` | Form `add` or `remove`. Returns the same fragment |
| `GET /static/{file}` | Embedded `htmx.min.js`, `app.js`, `app.css` |

- htmx 4 swaps error responses too. Errors carry `HX-Retarget: #message` and a text fragment, so a
  failed save never looks saved. Status codes as in 2.4. If only the index failed, the status is 200
  with the saved value, and an `<hx-partial>` puts the warning into `#message`.
- Headers on every response: `X-Content-Type-Options: nosniff` and `Content-Security-Policy:
  default-src 'self'`. htmx evaluates `hx-on`, `js:` and trigger filters with `Function`, so use
  `app.js` instead.
- Keys, off in text fields: arrows or `hjkl`, `Enter`, `Esc` up, `0 1 2` rate, `x` clear, `t` tag.
- HTML is for the browser; the desktop client uses JSON (gui-plan.md 2.1). `/thumb` promises only some preview.
- CSS classes rotate thumbnails by EXIF orientation; browsers rotate originals themselves.

### 2.7 TUI

| Screen | Shows | `Enter` | `Esc` |
| --- | --- | --- | --- |
| Collections | title, dates, counts | days | quit |
| Days | date, name, title, counts | captures | collections |
| Captures | key, `JPG+RAW`, rating (`-` for none), tags; details pane with files, sizes, digests, EXIF, problems | — | days |
| Tag input | `name` adds, `-name` removes, `Tab` completes | save | cancel |

One small list of our own serves all screens (`bubbles/list` filters asynchronously and does not keep
to its height): arrows or `j k` move, `PgUp PgDn` page, `g G` first and last, `/` filters by substring
without case. Captures: `0 1 2` rate, `x` clear, `t` tag, `r` reload; `Tab` switches
between the list and the details over the whole width; from 72 columns both stand side by side. `q` quits, `Ctrl-C` also while typing. While the filter is being typed, all
other keys go to it; `Esc` clears it before it goes back. The cursor stays on its item after a save, a
reload and `Esc`. The last line shows the filter or tag input, "loading…", "saved", the error, the
saved value with the index warning, or the keys.

## 3. Go API

Signatures are fixed; JSON tags follow 2.4. Structs are shortened here; `gofmt` expands them.

### Package `pics` (root; standard library only)

```go
type Rating string // "", "0", "1", "2"
const Unrated Rating = ""
func ParseRating(s string) (Rating, error)
type Digest string // 64 lowercase hex characters, or "" when not recorded
func ParseDigest(s string) (Digest, error)
type Kind int
const ( Other Kind = iota; JPEG; RAW )
func KindOf(name string) Kind
func Ignored(name string) bool
func CheckName(name string) error
func CheckPath(path string) error
func CleanTag(s string) (string, error)
// Taken is camera local time stored as UTC, zero when unknown.
type Exif struct { Taken time.Time; Make, Model string; Orientation int }
type File struct { Name string; Size int64; Digest Digest; Exif Exif }
type Capture struct { // Files: JPEG first, then by name
	Key string; Files []File; Rating Rating; Tags []string
	Problem string } // not "": no rating, tagging or import
type Meta struct { // a decoded .pics; Date is "2025-01-21" or ""
	Role, Date, Title, Description string; Ratings map[string]Rating; Tags, Captures map[string][]string }
type Collection struct { Path, Title, Description string }
type Day struct { // Captures sorted by key; ReadOnly when metadata is malformed or unsupported
	Path, Date, Title, Description string; Captures []Capture; Others []File
	Problems []string; ReadOnly bool }
func NewDay(path string, m Meta, files []File) Day // grouping, overrides, orphan problems
func DayDate(files []File) string                  // D9
type Problem struct { Path, Text string }
type Entry struct { Path string; Size int64; Digest Digest; Missing bool } // inventory line
type DayState struct { Path string; Captures map[string][]string }          // inventory day
type Check struct { Path, Status, Text string }                            // verify line
type DaySpec struct { Collection, CollectionTitle, Name, Date, Title, Description string }
type Origin struct { Import time.Time; Source, Device string } // provenance of one file
type CollectionInfo struct { Collection; First, Last string; Days, Captures, Unrated int }
type DayInfo struct { Path, Date, Title string; Captures, Unrated, Others int; Problems []string }
type TagCount struct { Tag string; Count int }
type Query struct { // "" and nil mean any; a pointer to Unrated means unrated only
	Collection, Tag string; Rating *Rating; Limit, Offset int }
type Hit struct { Day string; Capture Capture }
// Every package wraps these; the HTTP layer maps them to status codes with errors.Is.
var ErrNotFound, ErrConflict, ErrMalformed, ErrLocked, ErrMismatch, ErrInvalid error
```

### Package `archive` (imports `pics`, go-toml)

```go
func Open(dir string) (*Library, error) // needs role = "library"
func (l *Library) Close() error
func (l *Library) CheckIndex(path string) error // the --index rule of 2.5
func (l *Library) Walk(ctx context.Context, day func(c pics.Collection, path string) error) ([]pics.Problem, error)
func (l *Library) Collection(path string) (pics.Collection, error)
func (l *Library) Day(path string) (pics.Day, error) // malformed: ReadOnly day, nil error; no Exif
func (l *Library) Inventory(ctx context.Context) ([]pics.Entry, []pics.DayState, []pics.Problem, error)
func (l *Library) OpenFile(path string) (*os.File, error) // archived regular files only
// Receive is step 1 of 2.3, with its own short lock.
func (l *Library) Receive(ctx context.Context, path string, size int64, want pics.Digest, seen []string, body io.Reader) (*Temp, error)
func (t *Temp) Discard() error // safe after Commit
// Existing compares an archived file with want: ErrNotFound if absent, ErrConflict if different.
func (l *Library) Existing(ctx context.Context, path string, size int64, want pics.Digest) (*Found, error)
func (f *Found) Recorded() bool // false: the file is open and needs Record
func (f *Found) Close() error
// Update holds the writer lock while fn runs. Only Tx has methods that change metadata.
func (l *Library) Update(ctx context.Context, fn func(*Tx) error) error
func (tx *Tx) EnsureDay(d pics.DaySpec) (created bool, err error)
func (tx *Tx) SetRating(day, key string, r pics.Rating) error
func (tx *Tx) EditTags(day, key string, add, remove []string) error
func (tx *Tx) Commit(t *Temp, o pics.Origin, seen []string) error
func (tx *Tx) Record(f *Found, o pics.Origin) (recorded bool, err error) // false: present, nothing changed
// Verify takes any directory, the method a library path or "". Nil means the traversal was complete.
func Verify(ctx context.Context, dir string, report func(pics.Check) error) error
func (l *Library) Verify(ctx context.Context, path string, report func(pics.Check) error) error
func ReadExif(r io.ReaderAt) (pics.Exif, error)
func Thumbnail(r io.ReaderAt) ([]byte, error) // ErrNotFound when there is none
// Unexported, but fixed: T2 writes them and T3 uses them.
func decodeMeta(b []byte) (pics.Meta, error)
func encodeMeta(m pics.Meta) ([]byte, error) // new files only
func setRating(b []byte, key string, r pics.Rating) ([]byte, error)
func setTags(b []byte, key string, tags []string) ([]byte, error)
func parseSums(b []byte) (map[string]pics.Digest, error)
func formatSums(m map[string]pics.Digest) []byte
func addImport(b []byte, o pics.Origin, name string) ([]byte, error) // b may be nil; moves name
func checkImports(b []byte) error
```

### Package `index` (imports `pics`, modernc.org/sqlite)

```go
func Open(path string) (*Index, error)
func (x *Index) Close() error
func (x *Index) SchemaOK(ctx context.Context) (bool, error) // user_version matches; says nothing about freshness
func (x *Index) Rebuild(ctx context.Context, fill func(put func(pics.Collection, pics.Day) error) error) error
func (x *Index) PutDay(ctx context.Context, c pics.Collection, d pics.Day) error
func (x *Index) Exif(ctx context.Context, day string) (map[string]pics.File, error) // by filename
func (x *Index) Collections(ctx context.Context) ([]pics.CollectionInfo, error)
func (x *Index) Days(ctx context.Context, collection string) ([]pics.DayInfo, error)
func (x *Index) Captures(ctx context.Context, q pics.Query) ([]pics.Hit, error)
func (x *Index) Tags(ctx context.Context) ([]pics.TagCount, error)
```

Tables: `collections`, `days`, `captures` (`rating` NULL when unrated), `tags`, `files` (with EXIF).
A schema change raises `user_version` and causes a rebuild. `Exif` lets a changed day skip files
whose name and size are already indexed.

### Package `app` (imports `pics`, `archive`)

```go
type Index interface { /* exactly the index methods above, without Close */ }
type Target interface { // *Client and a test fake; *App has the same methods for the API handlers
	Inventory(ctx context.Context) (Inventory, error)
	EnsureDay(ctx context.Context, d pics.DaySpec) (created bool, err error)
	Put(ctx context.Context, u Upload, body io.Reader) (PutResult, error)
}
type Inventory struct { Files []pics.Entry; Days []pics.DayState; Problems []pics.Problem }
type Upload struct { Path string; Size int64; Digest pics.Digest; Origin pics.Origin; Seen []string }
type PutResult struct { Result, Warning string } // stored, present, recorded
var ErrIndex error // the change is saved but not indexed; the returned Capture is the saved one
func New(lib *archive.Library, ix Index) *App
func (a *App) Reindex(ctx context.Context) ([]pics.Problem, error)
func (a *App) EnsureIndex(ctx context.Context) error // Reindex unless SchemaOK
func (a *App) Collection(path string) (pics.Collection, error)
// Also on *App, with the signatures of Index: Collections, Days, Captures, Tags.
func (a *App) Day(ctx context.Context, path string) (pics.Day, error) // archive, plus Exif from the index
func (a *App) SetRating(ctx context.Context, day, key string, r pics.Rating) (pics.Capture, error)
func (a *App) EditTags(ctx context.Context, day, key string, add, remove []string) (pics.Capture, error)
func (a *App) OpenFile(path string) (*os.File, error)
func (a *App) Verify(ctx context.Context, path string, report func(pics.Check) error) error
func Dial(server string) (*Client, error)            // through ssh
func NewClient(base string, hc *http.Client) *Client // tests
func (c *Client) Close() error // ends the ssh child
func (c *Client) Verify(ctx context.Context, path string, report func(pics.Check) error) error
type State string   // at the target, before transfer: absent, missing, present, unknown, conflict
type Outcome string // "" not sent, stored, present, recorded, conflict, failed, held
type PlanFile struct { // Source is relative to the card root
	Source, Name string; Size int64; Digest pics.Digest; Exif pics.Exif
	State State; Elsewhere []string; Outcome Outcome; Err string; Selected bool }
type PlanCapture struct { Key string; Files []PlanFile; Problem string; Partial, Held, Joins bool }
type PlanDay struct { // New: the day is not in the archive yet
	Source, Name, Date, Device, Description string; New bool; Captures []PlanCapture; Others []PlanFile }
type Plan struct { // Outside: files outside day directories; Unread: card directories
	Collection, Title string; Unread []string; Days []PlanDay; Outside []PlanFile; Problems []pics.Problem }
type Summary struct { // Matched: at the target by record; Elsewhere: only elsewhere
	Total, Copied, Recorded, Matched, Elsewhere int; NotInArchive, Unread []string }
type Progress func(path string, done, total int64) // bytes
func ScanCard(ctx context.Context, dir string) (*Card, error)
func Compare(ctx context.Context, card *Card, inv Inventory, collection string, p Progress) (*Plan, error)
func (p *Plan) Select(only []string, copyExisting bool) error
func (p *Plan) Pending(day string) []*PlanFile // what Transfer will send; "" for all days
func (p *Plan) Bytes() int64     // of the pending files to copy
func (p *Plan) Preview() Summary // as if every pending file succeeded
func (p *Plan) Summary() Summary // from State, Elsewhere, and Outcome, which Transfer sets
func Transfer(ctx context.Context, card *Card, t Target, p *Plan, pr Progress) error
```

Other packages: `web.Handler(a *app.App, listen string) (http.Handler, error)` (UI, API, request
checks) and `tui.Run(ctx context.Context, a *app.App) error`.

## 4. Dependencies (latest versions on 2026-12-30)

| Module | Version | Facts checked in the source or by a test program |
| --- | --- | --- |
| `github.com/pelletier/go-toml/v2` | v2.4.3 | No comment-preserving encoder. `unstable.Parser` gives byte ranges for `KeyValue` and `Key`, without the trailing comment. `Array` and `Table` nodes have an **empty** range and `InlineTable` only its `{`. Take the value from the first `=` after the end of the **last key token** (a quoted key can contain `=`) to the end of the `KeyValue`. Duplicate keys, duplicate tables, a BOM, and booleans or floats for an integer are errors. The package has no compatibility promise, so pin it. |
| `modernc.org/sqlite` | v1.64.0 | No cgo; builds for linux/amd64 from macOS. DSN `file:` URL with `_txlock=immediate&_busy_timeout=5000&_journal_mode=WAL&_foreign_keys=1`. Build it with `url.URL`: a plain filename is cut at `?`. Schema changes and `user_version` are transactional. |
| `charm.land/bubbletea/v2` | v2.4.2 | `View()` returns `tea.View` with an `AltScreen` field; keys arrive as `tea.KeyPressMsg`. |
| `charm.land/bubbles/v2` | v2.2.2 | `textinput` (has `SetSuggestions`). |
| `charm.land/lipgloss/v2` | v2.1.2 | Details pane layout. |
| htmx (vendored file) | 4.0.2 | npm tag `next`; `latest` is still 2.0.11. `dist/htmx.min.js`, 37,477 bytes, SHA-256 `fd25ba3fe5e44768756f23862a6daa4f928192199a121e825e882e719bc8aabd`. License BSD-0-Clause. |
| Go standard library | 1.27 | `os.Root.Link` reports "exists", also for a name that differs only in case on APFS; `flock` excludes two opens in one process; a cross-origin PUT gets 403 from `http.CrossOriginProtection`; `os.SameFile` detects a replaced file with equal size and time. |

## 5. Tasks

Every task includes its own tests, passes `go vet` and `gofmt`, and writes only its files. Only T12
runs `go mod tidy`. T1 runs `go get` for packages (`charm.land/bubbles/v2/list`, `…/textinput`), not
only for modules; otherwise `go.sum` lacks lines that T10 needs.

| Id | Task | Files | Needs |
| --- | --- | --- | --- |
| T1 | Module with all dependencies; domain; shared `app` types | `go.mod`, `go.sum`, root `*.go`, `app/types.go` | — |
| T2 | TOML edit, sums, imports with validator: bytes in, bytes out | `archive/metadata.go`, `checksums.go`, `imports.go` + tests | T1 |
| T3 | Library, lock, Tx, receive, inventory, verify | `archive/filesystem.go`, `write.go`, `verify.go` + tests | T1, T2 |
| T4 | EXIF and thumbnail; small generated samples | `archive/exif.go` + test, `archive/testdata/` | T1 |
| T5 | SQLite index | `index/*` | T1 |
| T6 | Local operations; `Inventory`, `EnsureDay`, `Put` for the server | `app/app.go`, `catalog.go`, `reindex.go`, `receive.go` + tests | T3, T4, T5 |
| T7 | Card scan, compare, select, transfer | `app/import.go`, `import_test.go` | T1, T4 |
| T8 | HTTP client, ssh connection, shutdown | `app/client.go`, `client_test.go` | T1 |
| T9 | API handlers, request checks, web UI | `web/*` | T6 |
| T10 | TUI | `tui/*` | T6 |
| T11 | Commands, prompts, reports, exit codes | `cmd/pics/*` | T6, T7, T8, T9, T10 |
| T12 | End-to-end tests; tidy; update README and specs | `cmd/pics/e2e_test.go`, `go.mod`, `go.sum`, `README.md`, other `docs/*.md` | T11 |

Parallel: T2, T4, T5, T8 after T1; T3 after T2, T7 after T4; then T6; T9 and T10; T11; T12.
Unfinished files break others' builds in `archive` and `app`: use separate git worktrees.

Acceptance tests, by behaviour:

| Id | Must hold |
| --- | --- |
| T1 | The zero `Rating` is unrated. JPEG and RAW with one stem form one capture; an XMP or MP4 with that stem does not join. Two RAWs, an override with two RAWs, `.jpg` and each other case of 2.1 give a capture problem; a good `[captures]` entry resolves two RAWs. `../x`, `a//b`, `.PICS`, `sha256sums`, a newline and a backslash are rejected. The date is the most common one and ignores files without EXIF. |
| T2 | Setting, changing and clearing a rating changes only the expected bytes, with comments, blank lines, CRLF, quoted keys and unknown fields around it. A key with a dot is quoted; the key `"a=b"` and a multiline CRLF array keep all other bytes. A tag array over several lines is replaced as one value. Inline and dotted tables work or fail without output. Version 2, rating 3, `true` and `1.0` are malformed. Sums survive parse and format; each malformed line is named by number. `sha256sum -c` or `shasum -c` accepts the output. `addImport` with a new time moves a name, so it is in one entry; an emptied entry goes. `checkImports` finds malformed files. |
| T3 | The risk tests in section 6. Verify reports all six statuses and changes nothing; an unlisted directory returns an error after the findings. Inventory lists an empty day and its overrides. `CheckIndex` refuses `x.sqlite` and `.pics-lock` inside the library, also through a symlinked parent. Inventory marks missing and unrecorded files. A symlink is reported, not followed. With an override for two new files, both are stored in turn. |
| T4 | Date, make, model, orientation and thumbnail from little- and big-endian samples, in JPEG and plain TIFF. Truncated input and huge counts return an error; these and looping offsets cause no panic, endless read or large allocation (short fuzz test). |
| T5 | Unrated stays distinct from 0 through write, read and filter. A failed rebuild keeps the old content. A second connection reads old rows during a rebuild. A path with `?`, `%` or a space works. `PutDay` removes captures that no longer exist. |
| T6 | A rating is in `.pics` when the call returns. A failing index returns `ErrIndex` with the saved capture. An edit of a problem, unknown or read-only capture is refused. Deleting the database and reindexing gives the same query results, and no archive file changes by a byte. |
| T7 | (with a fake Target) Each state of the comparison table. Compare hashes files with a record at the target, also a missing one, and otherwise only those whose size is in the inventory. An empty archived day is not new; an override decides joins, and one with a member neither on the card nor archived holds the capture back. A conflicting RAW holds back its JPEG; other captures continue. A new RAW that joins an archived JPEG is marked. All unknown files are settled before the first new one is sent. `Seen` grows with each success; an unknown video lists itself. `EnsureDay` runs for each day written to. A missing or other-sized file elsewhere is no match. A pair with one member elsewhere stays together. A file changed between readings is failed. Summary counts add up to the total, also after failures and cancellation; outside and unreadable files are listed; a file both in conflict and elsewhere shows both; an unreadable directory marks the scan incomplete. The card is never written. |
| T8 | Names with spaces, `ó`, `?` and `%` arrive intact. Over real HTTP, a 409 in time sends no body; after the continue timeout it is a 409 or a lost response, never a success. A 0-byte file arrives with `Content-Length: 0`. A verify stream without `done` is an error. A 404 on inventory gives the version message. With a fake `ssh` in `PATH`: exact arguments, `-oProxyCommand=x` refused as host, a failing ssh is reported, and `Close` ends a child that runs until its pipes close, also after cancellation. |
| T9 | Each status in 2.4. `Host` and origin are tested separately: loopback names pass on every bind, the listen host on its own, other IPs only on a wildcard, names never; cross-site writes get 403 and writes without browser headers pass. A 0-byte PUT commits. `a%2F..%2Fb` gets 400. A conflict is answered before the body is read. An HTML file on the card is served as attachment. Rate, clear and tag return the fragment; a failed save retargets to the message; an index failure shows the saved value and a warning. Titles and tags are escaped. All assets are embedded and no page names another host. A check in a real browser covers the keys and the Content-Security-Policy. |
| T10 | (calling `Update` with key messages) Navigation both ways. Rate, clear, add and remove a tag change `.pics`. Digits typed into the filter do not rate. A failed save shows the error and the old rating; an index failure shows the saved rating and a warning. |
| T11 | Flags before and after positionals. Each exit code. No terminal and no `--yes` exits with 2. `--plan` changes nothing in the archive. `--index` with a bad name in the library is refused before a file is created. A malformed `SHA256SUMS` exits with 3, an incomplete traversal with 1. A busy port fails clearly. Ctrl-C during an import prints the summary and leaves no temporary file and no ssh child. |
| T12 | With the built binary: import a card over HTTP, verify, stop, delete the index, start, rate, restart, rating still there; import again copies nothing and exits 0. The README shows the two-line library `.pics` and when to run `reindex`. The specs describe `role`, `[captures]`, `.pics-imports`, the API and the CLI, and their TODOs are replaced by decisions or marked deferred. |

## 6. Risks

Crash tests: a package-private hook in `archive` returns an error after a named step and skips
cleanup, as a crash would. Then a new `Library` opens the same directory and retries.

| Case | What must hold | Test (T3 unless noted) |
| --- | --- | --- |
| Crash or disconnect while streaming | No final name; the next import into the day deletes the temporary file | `CrashDuringReceive`, `BodyError` |
| Crash after link, before the temporary name is removed | Final file complete and stays; a retry that only records it also deletes the leftover name | `CrashAfterLink` |
| Crash after link or `.pics-imports`, before `SHA256SUMS` | A new file is unrecorded, never reported as ok; a retry with a new import time records it, in one entry only | `CrashBeforeSums` |
| The same, but the archived bytes are damaged | Retry is a conflict; no digest is recorded | `UnrecordedDifferent` |
| Archived file replaced between hash and record, with equal size and time | Refused, no digest | `ReplacedBeforeRecord` |
| Digest recorded by another writer between hash and record | Equal: present, provenance unchanged. Different: conflict. That record stays | `RecordRace` |
| Unknown file vanishes before it is settled, photo or video | 409, nothing stored | `UnknownVanished` |
| A JPEG appears after planning, then its RAW is sent | 409, no pair | `PairingRace` |
| Crash while creating a day, or parent not durable | Retry succeeds and syncs every directory from the root to the day | `CrashDuringEnsureDay` (also checks the sync steps) |
| Crash while replacing `.pics` | Old or new content, never empty or partial | `CrashDuringReplace` |
| Name appears between plan and commit | Conflict; the existing file keeps its bytes | `DestinationAppears` |
| Name differs only in case or Unicode form, for a file, day or collection | Conflict | `AliasCollision` (Unicode form on APFS) |
| Two uploads of one name at once | One stored, the other present or conflict | `ConcurrentReceive` |
| Two processes rate different captures | Both ratings survive | `TwoWriters` (starts a second process) |
| An editor saved `.pics` before our write | Both changes survive | `EditorSavedBefore` |
| Lock is held, for example by reindex | `ErrLocked` after 5 s, nothing changed; free again when the holder is killed | `LockTimeout`, `LockHolderKilled` |
| Cleanup runs during an upload, or just as its file is created | Cleanup waits for the lock, then leaves the file alone | `CleanupSkipsLive`, `CleanupDuringCreate` |
| Malformed or newer `.pics`, `SHA256SUMS`, `.pics-imports` | Bytes unchanged; upload and record into that day stop, before the body and before the link | `MalformedUntouched` |
| Corruption on the wire, or the card changed | 422; no final file | `DigestMismatch`; T7 `SourceChanged` |
| Recorded file is missing, card has other content of that name | Conflict before the body is read; the record is not replaced | `MissingWithOtherDigest` |
| Disk full | 507; temporary file gone; metadata intact | `WriteError` (failing writer); full disk by hand |
| Path leaves the library, or has a symlink at the end or in a parent | Refused for reads, writes and cleanup | `PathEscape`, `SymlinkParent`; T9 for encoded paths |
| Index fails, or an old view arrives late | `.pics` wins; the index has the newest day | T6 `IndexFailure`, `IndexUpdateOrder` |
| Library not mounted, empty mount point | `web`, `tui`, `reindex` and uploads refuse and create nothing; `verify` finds no files and exits with 1 | T5 `FailedRebuild`; T11 `EmptyMountWriters`, `EmptyMountVerify` |
| Conflict found by comparison or while settling unknown files | No new member of the capture is stored | T7 `ConflictHoldsCapture`, `UnknownFirst` |
| 409 after a member was stored | The rest is held back; the capture is reported as partial | T7 `LateConflict` |

Known limits, to state in the docs:
- The reread after fsync may come from the cache; a later `pics verify` or ZFS scrub reads the disk.
- A crash after linking a restored file keeps its old import entry; it was verified before the link.
- After a crashed import, a repeated import that finds nothing to copy does not fsync again.
- If a later member of a capture fails, the capture stays partial. The summary lists it.
- An editor with an old copy open can overwrite newer ratings (already in the spec).
- `--listen` with one non-loopback address breaks laptop commands through ssh; use a wildcard.
- No sample from the user's camera was available: check date and thumbnail on real files before T9.
