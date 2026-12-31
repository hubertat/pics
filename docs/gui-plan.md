# Implementation plan: native desktop client `pics-gui`

Status: implemented, 2026-12-31. Adds to [plan.md](plan.md). "Checked": tried in small programs, without a window.

## 1. Decisions
| # | Decision | Reason |
| --- | --- | --- |
| U1 | go-gui v0.102.0, pinned, in **its own module** `cmd/pics-gui` (`package main`) with `replace github.com/hubertat/pics => ../..`. No `go.work`. | Checked: `./...` in the root skips it, so the server gets no GUI modules and no newer `x/sys`; vet for Linux passes inside it. Price: vet and test run in two directories. |
| U2 | `pics-gui [DIR [--index FILE] \| --server HOST[:PORT]]`. Without arguments: the last source that opened, else the start screen. | An app started from Finder has no arguments. |
| U3 | Remember only the source with its `--index`, the last card folder, the last collection and "next after rating", with `gui.SaveSettings`. It needs `WindowCfg.AppInfo.ID`. | Everything else belongs to the archive. |
| U4 | Browsing uses **one ssh connection with HTTP/2 without TLS**. Import and verify open their own, with the existing HTTP/1.1 `app.Dial`. | Checked through a child process: a small request during four 40 MB downloads took 17 ms at most, and cancelling one keeps the connection. But after a cancelled HTTP/2 upload Go can still read the body, which breaks a rule of `Client.Put`. |
| U5 | One preview function for both sources returns an **upright JPEG** that fits `max` pixels, scaled in proportion. | One path to test, standard library only. The GUI only decodes. |
| U6 | Prefer a JPEG that the camera embedded; decode the original only if none is large enough. | Measured on an M6: 14 ms from a 1616×1080 preview, 240 ms from a 33 MP original. A storage server is slower. |
| U7 | Two sizes: 480 (grid) and 1920 (photo and neighbours). A third only if a trial on a Retina display shows the need. | The next photo is there at once. A third request would slow a fast walk. |
| U8 | `SetMemImageBudget(256 MiB)`, `MaxTextureBytes` 128 MiB. Nothing on disk. | About 150 MB at worst: 154 grid images (2560×1440 window) at 0.6 MB, five at 10 MB. The default of 32 MiB would evict visible images and load them forever. |
| U9 | Previews: JPEG, ARW, NEF, CR2, DNG and other plain TIFF. CR3, RAF, ORF, RW2 and files without a JPEG inside show a tile with the file type. | It comes with U6. No RAW decoder, no further containers. |
| U10 | A rating shows at once, marked as unsaved, until the archive confirms it. One queue sends the changes in order; their number is always visible. | Fast and honest. Checked: a save takes 19 ms in a day of 500 pairs on this Mac; expect more on a server. |
| U11 | Only a **definite refusal because of the lock** is sent again. A change whose answer was lost is "not confirmed": read the capture again, never repeat the change. | Another client may have changed the value since; a repeat would undo that. |
| U12 | No polling. After a lost connection: "reconnect" (`r` or a button), and one automatic try when the user next does something. | Nothing happens behind the user's back. |
| U13 | A rating does not move on. `n` switches "next after rating" on and off. | Default as in web and TUI; 500 instead of 999 keys for 500 photos when it is on. |
| U14 | Import also works into a local library. Import or verify: one job at a time. | `*app.App` already is an `app.Target`. |

## 2. Contracts
### 2.1 Server and `app` (tasks G1, G2; `app/source.go` is G3's)
All new endpoints are under `/api/v1/`, with the errors and checks of plan.md 2.4, 507 included.

| Request | Success | Errors besides 403 and 500 |
| --- | --- | --- |
| `GET collections`, `GET tags` | 200, `[CollectionInfo]`, `[TagCount]` | |
| `GET days?collection=P` | 200, `[DayInfo]` | |
| `GET days/{path...}` | 200, `Day` | 400, 404 |
| `GET captures?collection=&tag=&rating=&limit=&offset=` | 200, `[Hit]`; `rating=none` is unrated; `limit` 1–1000, default 200 | 400 |
| `PUT rating/{path...}` (day + `/` + key) with `{"rating":"2"}`, `""` clears | 200, `Saved` | 400 (also: no `rating` field), 404, 409, 503, 507 |
| `POST tags/{path...}` with `{"add":["forest"],"remove":[]}` | 200, `Saved` | as for rating |
| `GET preview/{path...}?max=480` | 200, `image/jpeg`, `Cache-Control: no-store` | 400 (`max` not 64–4096), 404 no file or no preview |
```text
Day:     {"path","date","title","description","captures":[Capture],"others":[File],"problems":["…"],"read_only":false}
Capture: {"key":"DSC_0123","files":[File],"rating":"2","tags":["forest"],"problem":""}        rating "" is unrated
File:    {"name","size","digest","exif":{"taken":"2025-01-21T10:04:05Z","make","model","orientation":6}}
CollectionInfo: {"path","title","description","first","last","days","captures","unrated"}
DayInfo: {"path","date","title","captures","unrated","others","problems"}   TagCount: {"tag","count"}
Hit:   {"day":"…","capture":Capture}      Saved: {"capture":Capture,"warning":"saved, index not updated: …"}
```
- The root types get these JSON tags: the lowercase Go name (`digest`, not `sha256`), because `index` decodes `pics.File` from
  `'Name'`, `'Digest'`, and only a difference in case still matches (checked).
- Limits: request bodies 1 MiB; the client reads at most 64 MiB of JSON and 16 MiB of a preview. `pics web` sets
  `http.Server.Protocols` to HTTP/1 and unencrypted HTTP/2; browsers and import keep HTTP/1.1.
```go
// archive/preview.go
func Preview(r io.ReaderAt, size int64, max int) ([]byte, error) // unchanged bytes if it fits and is upright; ErrNotFound: none
func (a *App) Preview(ctx context.Context, path string, max int) ([]byte, error) // at most min(4, NumCPU) at once
// app/source.go: written first, by G3. The existing methods are as on *App.
type Source interface { Collections, Days, Day, Captures, Tags, SetRating, EditTags, Preview
	Original(ctx context.Context, path string) (io.ReadCloser, error) }
type Importer interface { Target; Verify(ctx context.Context, path string, report func(pics.Check) error) error }
var ErrOffline error // no usable answer from the server; not used when the caller's context ended
func SaveCopy(ctx context.Context, s Source, day string, f pics.File, dir string) (string, error) // never overwrites
// app/client.go, app/import.go
func DialShared(server string) (*Client, error) // HTTP/2 for browsing; pings after 5 s, gives up after 15 s more: an ssh login may wait for the user
func (f PlanFile) Status() string // now in cmd/pics: "new", "already there", "only elsewhere", "missing there", "unknown", "conflict"
```
- **Preview candidates:** the JPEGs in IFD0, the IFDs chained to it and the SubIFDs, of a TIFF or of the APP1 of a JPEG
  (`0x0201/0x0202`, or one strip with compression 6 or 7); MPF entries (APP2) of the type "large thumbnail" that belong to the
  primary image, offsets counted from the MPF byte-order mark; the original if it is a JPEG. Take the smallest with a long
  side of at least 0.8·max, else the largest; after a broken one, the next. Orientation comes from the main file. **Limits
  before each allocation:** offset and length inside the file, few directories and entries, 32 MiB per embedded JPEG,
  `jpeg.DecodeConfig` first, 100 megapixels.
- `*Client` and `*App` both are `Source` and `Importer`; `Original` is `GET /file/` or `OpenFile`. A `warning` becomes an
  error that wraps `ErrIndex`, next to the saved capture; an empty key there means that it could not be read back. `SaveCopy`
  creates `DSC_0123.ARW`, else `DSC_0123 (2).ARW`, checks the size, and removes an incomplete copy.
- **ssh child:** `sshConn` keeps the last 4 KiB of stderr. When ssh ends, `Read` reaps it and returns `ssh failed (exit status
  255): <stderr>` (checked with both protocols); `Close` kills and reaps it. `Cmd.WaitDelay` is 1 s: an ssh master process can
  hold stderr open. `Client.do` no longer kills "the last connection". `-oServerAliveInterval=15` ends a dead import. If the
  error contains "looked like an HTTP/1.1 header" (checked), say "the pics server is too old for this app".
- **Import:** `Client.EnsureDay` reads `warning` too. For both targets, `Transfer` puts an `EnsureDay` error that wraps
  `ErrIndex` into `Plan.Problems` and goes on. After `ErrLost`, the file's `Err` starts with "not confirmed, compare again: ".
  `Plan.Select(nil, …)` means everything, an empty non-nil list nothing (today everything).

### 2.2 GUI state and messages (task G3; `library.go` first)
```go
type settings struct { Dir, Index, Server, Card, Collection string; Next bool }
type library struct { app.Source; dial func() (app.Importer, func() error, error); close func() error }
type opener func(ctx context.Context, s settings) (*library, error) // the real one is in main.go, tests give a fake
type screen interface { title() string; view(*state, *gui.Window) gui.View; key(*state, *gui.Window, *gui.Event) bool; help() string }
type id struct{ day, key string }
type state struct { // the window's State; touched only on the main thread, so there are no locks
	*session; set settings; open opener; screens []screen; message string; closing sync.WaitGroup }
type session struct { // one opened library
	*library; ctx context.Context; cancel context.CancelFunc; n, gen int; confirmed map[id]confirmed; readOnly map[string]bool; edits []edit; images images; paused error; job *job }
type confirmed struct { pics.Capture; at time.Time } // at: when the read began, or the save was answered
type edit struct { id; rating *pics.Rating; add, remove []string; sent, lost bool; tries int }
type job struct { screen; phase string; done, total int64; cancel func(); ended bool } // import or verify
```
- **Flow:** key or click → change `state` → goroutine calls the source with the session's context → `w.QueueCommand`
  applies the result to the `*session` it was started for, whichever screen is open. Screens number their requests and drop
  all answers but the newest. A browse answer never replaces a capture that was saved after the request started.
  A session is retired by another library or quit: its context ends, the library closes off the main thread (`closing`;
  `main.go` waits at most 3 s).
- **Two layers:** `confirmed` holds what the archive said, `edits` what the user wants. Screens keep `[]id` and draw
  `confirmed` with the edits of that capture applied, so all screens agree and an older answer cannot hide a newer key.
- **Edits:** one request at a time, 15 s each (the server waits 5 s for the lock). A new rating replaces the last edit of the
  same capture if that is a rating and not sent; otherwise it goes to the end. Results:

| Result | Queue | On screen |
| --- | --- | --- |
| saved | next one | filled badge with the value that the archive returned (unrated: none) |
| `ErrIndex` (saved) | next one; with an empty key read the day again | the same (empty key: the wanted value), and the warning |
| `ErrLocked` | same one again after 2 s, at most 3 times, then paused | outlined badge; "archive is busy, 12 changes not saved [try again]" |
| `ErrInvalid`, `ErrNotFound`, `ErrConflict` | drop it, next one | the archive's value and a red `!`; "Not saved: DSC_0123: reason" until dismissed |
| all others: `ErrOffline`, timeout, 500, 507 | `lost`: never sent again; read the day, drop it, next one; unread (not `ErrNotFound`): keep it, pause | badge `?`, then the archive's value; "Not confirmed: rating 2 for DSC_0123. The archive has 1." until dismissed |

- **Paused** (`ErrOffline` from any call, a busy archive, an unread lost edit): nothing is sent, new edits wait; offline,
  reads get the pause error without a call. `r`, the button or, once, the
  next user action calls `Tags`; then a lost edit is read back first and the queue goes on. Offline stops images too.
- **`r`** otherwise raises `gen` and reads the screen again; waiting edits stay. The header always counts them.
- **Closing** and opening another library: at once if no edit waits and no job runs. Otherwise `OnCloseRequest` returns
  directly and a dialog names what is open; `w.Close()` follows when the queue is empty and the job has ended ("Stop the
  import" cancels it), or after "Quit anyway". Work that appears while the other library opens is asked about again.
- **Keys:** `WindowCfg.OnEvent` passes the event, with its modifiers (`g`, `G`), to the top screen. It ignores keys while a
  dialog is open or `w.FocusID()` is one of our text fields (checked: digits typed there arrive too); a field handles its own
  `Enter`, `Esc`, `Tab`. The **screen owns the selection**: every `VirtualList` and rating button has `FocusDisabled` (a
  focused list takes the arrows, a focused button the next `Enter`), and the screen scrolls to the selected row.

### 2.3 Image loader (task G3)
- Key: `session:gen:path@digest:max`, or the size without a digest: go-gui's global registry keeps old pixels for a known key.
- Every view build makes the wanted list again, in order: current photo 480, 1920; neighbours +1, +2, −1, +3 in the direction
  of the last move, 1920; visible tiles; tiles just outside. What is no longer wanted is cancelled before it starts.
- The list gets its height from the window size, else its first build has 64 rows. At most 4 requests run, each to its end.
- Goroutine: `Preview`, `jpeg.DecodeConfig` (at most 4096 pixels), `jpeg.Decode`, `draw.Draw` into RGBA (opaque, so equal to
  NRGBA). On the main thread, if session and `gen` are still the same: `gui.UseImage`, `w.InvalidateLayout`.
- The photo view draws the largest size that `gui.HasImage` knows, so a fast walk shows 480 first. A failure is remembered per
  key and shown on the tile until `r`; being offline is not such a failure.

## 3. Screens
Common: breadcrumbs and the save state on top; one line at the bottom, the message, else the key help. Colours and the 2-pixel radius come
from `web/static/app.css`, font Menlo 13. Set every colour field of `ThemeCfg`; unset ones stay grey.
`FollowSystemAppearance(light, dark)`. Loading shows "loading…" after 200 ms and never moves the layout. Keys everywhere:
arrows or `hjkl`, `PgUp PgDn`, `Home End` or `g G`, `Enter` open, `Esc` back, `r` reload or reconnect, `f` find, `i` import,
`v` verify. With a capture: `0 1 2` rate (number pad too), `x` clear, `t` tag, `n` next after rating.

**Start** — two ways in, centred under "pics", each with a sentence; `Esc` on the collections leads back here.
```text
                     pics
 [ photos            ] [connect]
         [open a library folder…]
 no answer from the server: ssh failed (exit status 255): photos: Permission denied (publickey).
```
The field holds the last server and has the focus. Loading: "connecting to photos…" or "building the index…". Error: its text in
red; input kept.

**Collections and days** — one list each; double-click or `Enter` opens, `h` and `←` do not go back. Counts are read again after ratings.
```text
 pics                                                                              all saved
 > Kampinos      2025-01-21 – 2025-01-23    3 days    812 captures   640 unrated
```
Days show date, name, title, counts, `! 2 problems`. Empty: "No collections yet. Press i to import a card." Error: its text.

**Grid** (a day) — `VirtualList` of rows; tiles 200 wide, columns from the window width.
```text
 pics / Kampinos / 14950121      rating [any|unrated|0|1|2]  tag [        ]   164 of 271      3 unsaved
 ! rating for "DSC_0999": no such capture
 ┌─────────┐ ┌─────────┐ ┏━━━━━━━━━┓ ┌─────────┐ │ DSC_0125   JPG+RAW
 │  photo  │ │  photo  │ ┃  photo  ┃ │ ARW     │ │ rating [0][1][2][×]
 │DSC_0123 ■2│DSC_0124   ┃DSC_0125 □1┃ │DSC_0126 !│ │ forest ×  family ×  [add tag]
 └─────────┘ └─────────┘ ┗━━━━━━━━━┛ └─────────┘ │ DSC_0125.ARW 34.1 MB ab12…  [save a copy]
 other files: C0001.MP4  1.2 GB [save a copy]     │ EXIF, problem        n next after rating: off
```
- Badges: filled when saved, outlined while not, none when unrated; `!` refused or a problem, `?` not confirmed.
- A move up or down keeps the column and stays if there is no row. A new filter selects the next match; in find, the next match on the first page, else its last capture.
- Click selects, double-click or `Enter` opens the photo, wheel scrolls. `/` goes to the tag filter. The filter acts when it
  changes: a capture that no longer matches after a rating stays until then.
- `t` goes to the tag field: matching tags appear below, `Up Down` choose, `Tab` completes, `Enter` adds, `-name` removes,
  `Esc` leaves. Problem captures and read-only days say why they cannot be changed. Empty: "No captures match the filter" with
  "show all", or "This day has no JPEG or RAW files". "Save a copy" writes into `~/Downloads` and names the new file.

**Find** ("find in all days"; the panel names the day) — the same grid over all days, with `collection [any ▾]` before the rating. It asks for 201 captures and shows 200;
the 201st means "more", which loads when the selection passes the end or by a button. Rating the unrated ones shortens the
list in the archive, so the next request waits for an empty queue, its offset counts only the loaded captures that still
match, and known ones are skipped. An answer that a saved rating made stale is asked for again, and until the next page is there
a key past the end rates and tags nothing, and neither do the buttons. A reload adds to the list; only a new filter drops captures. A hit does not say whether its
day is read-only: the days of the selected hit and its
neighbours are loaded, and until then the rating is disabled with "loading the day…".

**Photo** — the photo on black, the same panel; `h l` previous and next, `p` hides the panel (the badge moves onto the photo),
`Esc` back to the tile.
```text
 pics / Kampinos / 14950121 / DSC_0125 · 3 of 164                                  1 unsaved
 ┌───────────────────────────────────────────┐ │ rating [0][■1][2][×]   saving…
 │                  photo                    │ │ tags, files, EXIF as above
```
Loading: the 480 image, enlarged. Error or no preview: file type and reason in the frame; rating still works.

**Import** — one screen, four steps. `Esc` leaves it running; the header then shows "importing 43 %", `i` returns.
```text
 1  card [/Volumes/CAMERA      ] [choose…]   collection [new collection… ▾]  path [2025-01-kampinos]  title [Kampinos]  [compare]
 2  comparing  12.1 of 34.0 GB  ▓▓▓▓░░░░  14950121/DSC_0144.ARW                                  [cancel]
 3  [x] 14950121  2025-01-21  new day   296 files: 290 new, 6 already there         [description      ]
    [-] 14950122  2025-01-22            122 files: 11 new, 106 already there, 4 only elsewhere, 1 conflict
        [ ] DSC_0302  JPG+RAW  conflict: another photo has this name; the whole capture stays on the card
        [x] DSC_0303  RAW      joins a JPEG that is in the archive: check that it is the same shot
    418 files on the card: 300 to copy, 7.9 GB · 112 already there · 4 only elsewhere · 2 will NOT be copied  [copy]
 4  All 418 files on the card are in the archive.                         [open imported photos] [compare again]
    or  2 of 418 files are NOT confirmed in the archive: (list with reasons)
```
- The chooser lists the collections, then "new collection…", which shows path and title. Labels: scanning the card, reading
  the inventory, comparing (bytes), sending (bytes), and "verifying on the server" when a file is sent.
- `Space` ticks a day or capture, `Enter` unfolds a day, `a` ticks all. Conflicts, joins and problems are unfolded from the
  start. A partly ticked day leaves out its other files and says so. An option copies what is only elsewhere. Numbers:
  `Plan.Preview` and `Plan.Bytes` after each tick. "Copy" needs a non-empty `Plan.Pending("")`, not bytes.
- While `Compare` or `Transfer` runs, its goroutine owns the `*Plan`; the screen has none and shows copied values, sent at
  most ten times a second. Plan and error come back together, also to a hidden screen.
- "All files" depends only on `Summary`: `NotInArchive` and `Unread` are empty, also after a cancel. Files only elsewhere,
  partial captures, an incomplete scan and new `Plan.Problems` are named. It never says that a card can be erased.
- `w.KeepAwake` works only while the window is visible. After sleep or a lost connection the import ends with this account,
  and "compare again" copies the rest. "Open imported photos" loads the lists again and opens the first day with a copied
  file. Empty: "No files on this card". Error in a step: its text beside the button, all input kept.

**Verify** — for what the screen shows: the library (also from find), the collection or the day. `Esc` leaves it running, as for import.
```text
 verify 2025-01-kampinos     1204 checked · 1203 ok · 1 changed     14950121/DSC_0144.ARW   [cancel]
   changed   14950121/DSC_0131.JPG
```
The end says "complete", or "INCOMPLETE" with the reason. No findings: "all files match". No files is an error.

## 4. Tasks
Every task includes its tests and passes `gofmt`, `go vet` and `go test -race`. Line counts are targets without tests. GUI
tests use `gui.NewTestWindow`, a fake source and `PumpFrame`. G4 and G5 also render each screen in dark and light with
`soft.RenderToPNG` to `$TMPDIR` for the reviewer; no golden files. Order: G1 and G3; G2 after G1; G4 after G3; then G5, G6.

| Id | Task and files | Needs | Lines | Acceptance tests: what must hold |
| --- | --- | --- | --- | --- |
| G1 | Preview: `archive/preview.go`, `app/preview.go`, tests | — | 250 | `UprightForAllOrientations` (1–8, by corner colours). `ScalesInProportion`: 481 at 480, 5000 at 4096. `PrefersEmbedded`: from APP1, MPF, IFD0, SubIFD and strip, in both byte orders, the smallest that is large enough. `SkipsOtherMPFImages`. `NextAfterBroken`, `FallsBackToOriginal`. `PassesUprightBytesThrough`. `NoPreview` (CR3, RAF, RAW without JPEG) is `ErrNotFound`. `LimitsMemory`: a tiny file that declares huge sizes, offsets or loops gives an error (short fuzz). `LimitsDecodes`; a cancelled wait returns. |
| G2 | API and client: tags in root `capture.go`, `collection.go`, `day.go`; `app/client.go`, `app/browse.go` (new methods), `app/import.go` (2.1), `web/api.go`, `web/server.go`, `cmd/pics/main.go` (protocols), `cmd/pics/import.go` (use `Status`), tests | G1, `app/source.go` | 330 | `SameAnswers`: each `Source` method gives the same through `Client` and `App`, with unrated, `0`, a problem and a name with `ó ? %`. Each status of 2.1; no `rating` field changes nothing. `IndexFailureReturnsSaved`. With the protocols of `pics web`: `SharedConnection`: a rating is answered while previews are blocked, with one ssh start; a cancelled request leaves it alive; a frozen child gives `ErrOffline` in about 20 s, and the next call starts a new ssh. `SshTextInError`, `NoChildStays`, `OldServerIsNamed`. HTTP/1.1 import passes all old tests. `DayWarningGoesOn` and `RatingDuringUpload` for both targets. `LostAnswerIsNotConfirmed`. `SelectNothing`. Otherwise the CLI output is unchanged. |
| G3 | **First** `app/source.go` and `library.go` (all types of 2.2), then the core in `cmd/pics-gui/`: `go.mod`, `go.sum`, `state.go`, `edits.go`, `images.go`, `theme.go`, `fake_test.go`, tests | — | 520 | `RatingShowsUnsavedThenSaved`. `RefusedRatingShowsOldValue`. `LostAnswerIsReadNotRepeated`: another client's value survives. `LockedThreeTimesThenPaused`. `OfflineKeepsUnsentInOrder`, `OneAutomaticTry`. `MergesOnlyLastUnsentRating`. `OldAnswerKeepsNewerKey`, `AnswerAfterEsc`. `CloseWaitsForEditsAndJob`. `DigitsInTextFieldDoNotRate`. `NeighboursFirst`: the order of 2.3. `SkippedPhotosAreNotLoaded`. `FourAtMost`. `EvictedImageIsLoadedAgain`. `OtherLibrarySamePath` and `ReloadShowsNewPixels`. `LoadingSettles`: a 2560×1440 grid stops making requests. `SaveCopyKeepsExisting`. |
| G4 | `lists.go` (start, collections, days), `grid.go` (also find), `photo.go`, `panel.go`, tests | G3 | 1,400 with `widgets.go` | `EnterAndEscKeepPosition` through all levels. `KeysOfSection3` with arrows, pages, `g`/`G`, number pad, `Esc` from a field. `RateFiveHundred` against a source that answers late: `2`, `l` 500 times, and with `n` only `2`; each key changes the screen in the same frame, all ratings arrive, "all saved" appears. It logs the time to the first 1920 image. `FilterKeepsRatedCapture`. `FindPagesAfterRating`: nothing skipped, nothing twice. `FindLoadsDayBeforeChange`, `ReadOnlyRefusesKeys`. `PortraitIsNotStretched`. `TagSuggestions`. `ProblemsAndOthersVisible`. Empty, loading and error state of each screen. |
| G5 | `import.go`, `import_plan.go`, `verify.go`, tests | G2, G3 | 1,040 | (with `*app.App` as target) `PlanShowsNewPresentConflict`. `NewCollection`. `PhasesInOrder`. `PartialDayLeavesOtherFiles`. `NothingTickedCopiesNothing`. `RecordsWithoutBytes`. `CompleteOnlyBySummary`: not with a conflict, a missing unticked file or an unreadable directory; yes after a cancel when all files were there. `BrowseWhileImporting` under `-race`, with the screen hidden. `LostConnection` lists the file as not confirmed. `OpenImported`. `VerifyIncomplete`, `VerifyNoFiles`. |
| G6 | `main.go` with the real opener, `appinfo.toml`, `e2e_test.go`; `.gitignore`, `README.md`, `docs/commands.md`, `docs/overview.md`. A local library opens as in `cmd/pics`: `archive.Open`, `CheckIndex` before SQLite, `index.Open`, `EnsureIndex` | G4, G5 | 170 | `EndToEnd` with the protocols of `pics web` and a fake `ssh` (`nc`): open, import a card, rate, tag, close, open again, all there; no ssh child stays. `RemembersSource` with `--index`, only after it opened, through the real settings file in a temporary `HOME` (test windows do not share settings). `IndexCheckedBeforeOpen`. Wrong arguments exit with 2. The root `go list ./...` shows no GUI package. README explains building, starting and both test commands. |

## 5. Left out, and risks
Left out: zoom to 100 % and full-size view, marking several captures, previews of CR3, RAF, ORF and RW2, card detection,
editing titles of existing days, reindex, web, the window size, previews stored on the server, other systems, notarization.

Tried in a real window (generated photos, this Mac): a grid of 1,000 scrolls at about 120 frames a second while images load,
at most 29 ms for one step; a 1920 image is on screen 2 ms after `UseImage`, its decode takes 21 ms. The program used 0.8 GB.

`Cmd-Q` with a change that is not saved, in a real window: the app asks, and closes once the change is saved.

Still to check:
- **Sharpness**: a 1920 image over the whole window of a Retina display; without mipmaps a small window may flicker. If 1920
  is too soft, add 3200. Memory after a long walk; if it is much above 0.8 GB, lower the budget of U8.
- Folder dialog, permission for removable volumes, dark/light switch while running. Quit from the Dock and logout: go-gui
  may notice them only at the next event of the window. Started from Finder,
  `ssh` has no terminal: keys must be in the agent and the host must be known. Say so in the error.
- With the real camera: **U6 depends on it**, and no real file was available. Do JPEGs and RAWs embed about 1600 pixels,
  without black bars, and are portraits upright? If not, every tile costs a full decode on the server.
- With the real server: decode time and memory (about 70 MB for each of 4 decodes of 33 MP), saving speed on ZFS, and a laptop
  that sleeps or changes network during rating and import. go-gui changes often: upgrade only on purpose.
