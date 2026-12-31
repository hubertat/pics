# Pictures archive: durable format

Status: format version 1, as implemented, 2026-12-31. See [overview](overview.md) for
terminology and [commands](commands.md) for operations.

## Directory arrangement

Collections contain original camera day directories. The following source names
are placeholders, not a required camera naming convention:

```text
photos/
├── .pics
└── 2026-10-kampinos/
    ├── .pics
    ├── ORIGINAL_DAY_A/
    │   ├── .pics
    │   ├── SHA256SUMS
    │   ├── DSC_0123.JPG
    │   └── DSC_0123.NEF
    └── ORIGINAL_DAY_B/
        ├── .pics
        ├── SHA256SUMS
        └── DSC_0201.JPG
```

A real source name is `14950121`. It fits Sony's date form: folder number `149`, last
digit of the year `5`, month `01`, day `21`, so 21 January 2025. With these names, one
directory is one day. The name holds only the last digit of the year, so take the full
date from the photos.

Optional organizational directories, such as a year, may sit above collections.
`.pics` is a regular file, never an application directory. All paths in a day
directory's metadata refer to that directory unless a later schema explicitly states
otherwise. Moving a complete collection or day directory with its `.pics` and
`SHA256SUMS` files preserves its local metadata.

Dates, titles, and descriptions can give original directory names a meaningful
display label without renaming them. The normal unit is one source directory per
day; import preserves source boundaries rather than repartitioning files by EXIF.

## TOML schema

Use TOML with a small documented application schema, format version 1.

The library `.pics` is written by hand; these two lines create a library:

```toml
version = 1
role = "library"
```

A collection's `.pics`:

```toml
version = 1
role = "collection"
title = "Kampinos"
description = "Weekend trip"
```

A day directory's `.pics`:

```toml
version = 1
role = "day"
date = 2025-01-21
title = "Kampinos"
description = "Afternoon walk"

[ratings]
DSC_0123 = 2
DSC_0124 = 0

[tags]
DSC_0123 = ["forest", "family"]
DSC_0125 = ["birds"]

[captures]
"DSC_0125-b" = ["DSC_0125.DNG"]
```

`.pics` holds only what a person writes. Checksums and other facts that the program
records have their own files, so this one stays short and easy to edit.

- `version` identifies the application metadata schema, not the TOML version.
- `role` is required: `library`, `collection`, or `day`.
- `date` describes the directory's day; see [dates](#directory-roles-and-dates).
- `title` and `description` are optional descriptive text.
- `[ratings]` maps capture keys to integers `0`, `1`, or `2`. Other values are invalid.
- `[tags]` maps capture keys to lists of tag strings, independently of ratings. A tag
  is 1–100 bytes without commas or control characters.
- `[captures]` overrides pairing; see below.

In this example, `DSC_0125` has a tag and no rating. No missing field may synthesize
a zero rating. Empty sections may be omitted. Filename keys containing dots or
other TOML punctuation must be quoted so they remain single keys.

## Capture grouping and file identity

Normally, `DSC_0123.JPG` and `DSC_0123.NEF` form capture `DSC_0123` within their
directory. JPEG-only and RAW-only captures are valid. Ratings and tags apply to
the capture; checksums apply independently to each file. The key is the filename
without its last extension, compared exactly. Extensions are compared without case:
JPEG is `.jpg .jpeg`; RAW is `.arw .cr2 .cr3 .dng .nef .nrw .orf .pef .raf .rw2 .srw`.

Keys in different directories do not identify the same capture. Original filenames
are preserved. Filename equality is insufficient evidence of duplicate content.

### Other files

Every file in a day directory that is not a recognized JPEG or RAW is an *other file*:
video, audio notes, sidecars such as XMP, or a RAW type that `pics` does not know yet.
It keeps its original name and directory, has a line in `SHA256SUMS`, and is
verified like a photo. It has no rating or tags and never joins a capture, even when
it shares a filename stem with one.

The recognized extensions are one short list in the code. Everything else is an other
file, so an unknown format is never skipped silently. Adding an extension later makes
the file part of a capture without changing `.pics`.

### Pairing overrides and problems

The optional `[captures]` table maps a capture key to a list of filenames, at most one
JPEG and one RAW. Those files leave the inferred groups. `pics` reads the table; edit
it by hand. A capture has a *problem* if it has two JPEGs or two RAWs, a faulty entry
(a file missing, listed twice, or not JPEG or RAW), an entry key equal to an inferred
group that still has files, or a key that is not a valid name. It is shown with its
files, but cannot be rated, tagged, or imported. To import one, add `[captures]` to the
archived day, then import again; listed files that are not yet archived do not block it.

**Moves and renames:** deferred, no command moves files. `reindex` reports ratings and
tags whose capture no longer exists, and keeps them.

### Names

`SHA256SUMS` and every name starting with `.pics` are reserved, without case. System
files such as `.DS_Store`, `._*`, `Thumbs.db`, `.zfs`, and `lost+found` are ignored.
Names are UTF-8, at most 255 bytes, without `/`, `\`, or control characters. Symlinks are
reported and never followed.

## Checksums and provenance

SHA-256 is the selected import checksum. Each copied file is hashed while copying,
then the destination is reread and hashed before it is reported as verified.
JPEG/RAW captures retain one checksum per file.

Each day directory keeps its checksums in a `SHA256SUMS` file, in the format that
`sha256sum` writes: the lowercase hex digest, two spaces, and the filename, one line per
file, sorted by filename.

```text
<64 hex digits>  DSC_0123.JPG
<64 hex digits>  DSC_0123.NEF
```

The archive can therefore be checked without `pics`, by running `sha256sum -c SHA256SUMS`
in a day directory, or `shasum -a 256 -c SHA256SUMS` on macOS. It lists every archived file
except `.pics`, `SHA256SUMS`, and other files that `pics` writes. It is updated under
the [writer lock](#writer-lock) with the same atomic replacement as `.pics`. Reading also
accepts uppercase hex, and a space and `*` instead of two spaces. Any other line, a blank
line, an invalid name, or a duplicate makes the file malformed: it is reported with its
line number, left untouched, and blocks writes to that day.

Retained import provenance belongs in durable text metadata. It must be possible to
rebuild the index without losing the recorded source-to-destination relationship
or historical verification results. Historical verification is distinct from a
fresh check of current destination contents.

Each day directory keeps it in `.pics-imports`, with one entry per import and source
directory:

```toml
version = 1

[[import]]
time = 2026-10-31T18:04:05Z
source = 'DCIM/14950121'
device = 'SONY ILCE-7M4'
files = ['DSC_0123.JPG', 'DSC_0123.NEF']
```

`time` is the start of the import in UTC, and `device` is omitted when unknown. A
filename is in at most one entry, and an entry counts only for files that `SHA256SUMS`
lists. Later `verify` runs are not recorded. The program rewrites the whole file, so
unknown fields make it malformed. There is no job journal: recovery compares the source
with the archive again and retries files that did not complete.

## Editing and recovery

Preserve comments and formatting where possible and leave unrelated entries
untouched. Avoid decoding and re-encoding the entire document if that destroys
unrelated content. `pics` replaces only the bytes of the changed entry, then decodes the
result and refuses to save it unless it means what was intended; some inline or dotted
tables must therefore be edited by hand. Changing a tag list drops comments inside it.

Use safe atomic replacement for metadata updates. Reject malformed metadata visibly;
never replace it with empty defaults. Reading or reindexing does not rewrite
authoritative metadata.

### Writer lock

CLI, TUI, and web processes coordinate through one file, `.pics-lock`, in the library
root. Every change to the archive takes the same short steps:

1. Open `.pics-lock` and take an exclusive `flock`.
2. Read the current metadata file again.
3. Apply only the requested change and replace the file atomically.
4. Close `.pics-lock`, which releases the lock.

Finalizing an uploaded file and recording its metadata happen under one lock.
Streaming and hashing happen outside it, so an upload does not block a rating.
`pics reindex` holds the lock for its whole run. A writer that cannot get the lock
within a few seconds reports that another process is writing and changes nothing.

The operating system releases the lock when a process ends, including after a crash,
so there are no stale locks. Leave the empty file in place; do not delete it. `flock`
is reliable here because only the storage host writes, on its local filesystem.

A text editor does not take the lock. Step 2 keeps changes that an editor has already
saved. An editor that still shows an older version can overwrite newer ratings when it
saves; `pics` cannot prevent that.

### Uploads

For laptop operations, the running server performs all archive mutations. Upload
one file at a time initially, streaming into a temporary file in its destination
directory. Flush, reread, and verify it before finalizing. Incomplete temporary
files are excluded from browsing and indexing. No complete-day staging directory
or client-side photo spool is required.

Temporary files, also those of metadata replacement, are named `.pics-tmp-` plus 26
random characters, in the destination directory. An upload holds a `flock` on its file;
every import that writes to a day first deletes the ones there that nobody locks. An
interrupted file restarts from the beginning. A verified file is finalized with a hard
link, which never replaces an existing file, so the archive file system must support
hard links (ZFS, ext4, and APFS do). Then `.pics-imports` and, last, `SHA256SUMS` are
written. An archived file without a digest is hashed on retry and recorded if it matches
the source; if it differs, that is a conflict.

**Compatibility:** a `.pics` whose `version` is missing or not `1` is reported and never
written. Unknown fields in `.pics` are ignored and survive edits. There is no migration code.

### Known limits

- The reread before finalizing may come from the cache; a later `pics verify` or ZFS
  scrub reads the disk.
- A crash after linking a restored file keeps its old import entry.
- After a crashed import, a repeated import that finds nothing to copy does not flush
  to disk again.

## Derived data boundary

SQLite holds a replaceable projection: hierarchy, searchable metadata, ratings,
tags, checksums, and extracted EXIF. Missing ratings remain
missing in that projection. No user-authored fact may be stored only in SQLite.

Thumbnails and previews are disposable and never replace originals. Prefer the
JPEG for browsing; RAW remains accessible. RAW-only preview extraction is deferred.

Keep SQLite on the storage server's local filesystem; the laptop does not maintain
or synchronize an index. Default to `.pics-index.sqlite` in the library root, with
an `--index` path override on the server. Exclude the configured database, its
SQLite companion files, `.pics-lock`, metadata files, and application temporary files
when scanning for photos and other files.
The database persists across sessions and can be deleted and rebuilt.

**Derivatives:** none are stored. The web grid shows the thumbnail inside the JPEG's
EXIF, or the original if there is none; a RAW-only capture is a text tile. Larger
previews are deferred. The archive must remain usable without them.

### Directory roles and dates

The `role` in `.pics` identifies a library, collection, or day. A directory without
`.pics` is organizational. Collections are not nested, and a day is listed only inside
a collection.

The `date` of a new day is the most common EXIF `DateTimeOriginal` date among its
photos, the earlier one on a tie, in camera local time. Without EXIF it is omitted;
CR3, RAF, RW2, and ORF dates are not read. An existing `date` is never changed, so
correct a wrong camera clock by editing `.pics`.
