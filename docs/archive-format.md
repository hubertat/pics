# Pictures archive: durable format

Status: initial specification draft, 2026-11-01. See [overview](overview.md) for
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

Use TOML with a small documented application schema. Schema examples below propose
field names for format version 1; the spelling is draft until implementation review.
The selected format and rating semantics are agreed.

A collection's `.pics`:

```toml
version = 1
title = "Kampinos"
description = "Weekend trip"
```

A day directory's `.pics`:

```toml
version = 1
date = 2026-10-31
title = "Kampinos"
description = "Afternoon walk"

[ratings]
DSC_0123 = 2
DSC_0124 = 0

[tags]
DSC_0123 = ["forest", "family"]
DSC_0125 = ["birds"]
```

`.pics` holds only what a person writes. Checksums and other facts that the program
records have their own files, so this one stays short and easy to edit.

- `version` identifies the application metadata schema, not the TOML version.
- `date` describes the directory's day. Its derivation is still TODO below.
- `title` and `description` are optional descriptive text.
- `[ratings]` maps capture keys to integers `0`, `1`, or `2`. Other values are invalid.
- `[tags]` maps capture keys to lists of tag strings, independently of ratings.

In this example, `DSC_0125` has a tag and no rating. No missing field may synthesize
a zero rating. Empty sections may be omitted. Filename keys containing dots or
other TOML punctuation must be quoted so they remain single keys.

## Capture grouping and file identity

Normally, `DSC_0123.JPG` and `DSC_0123.NEF` form capture `DSC_0123` within their
directory. JPEG-only and RAW-only captures are valid. Ratings and tags apply to
the capture; checksums apply independently to each file.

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

Explicit pairing overrides are required for exceptions; ambiguous groupings must
be surfaced rather than silently assigning metadata to an uncertain pair.

**TODO — pairing override schema:** recommendation: a `[captures]` section mapping
an explicit capture key to a list of filenames. Alternative: explicit JPEG-to-RAW
pair mappings. Define interaction with inferred groups, case handling, multiple
JPEGs, missing members, and recognized extensions before implementing pairing.

**TODO — individual moves/renames:** recommendation: application-managed moves
update affected `.pics` entries; external changes produce reconciliation proposals
using stored checksums. Do not automatically transfer ratings solely by filename.
Define duplicate-content ambiguity and cross-directory moves before implementation.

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
in a day directory, or `shasum -a 256 -c SHA256SUMS` on macOS. List every archived file
except `.pics`, `SHA256SUMS`, and other files that `pics` writes. Update the file under
the [writer lock](#writer-lock) with the same atomic replacement as `.pics`. Report
malformed lines and leave the file untouched.

Retained import provenance belongs in durable text metadata. It must be possible to
rebuild the index without losing the recorded source-to-destination relationship
or historical verification results. Historical verification is distinct from a
fresh check of current destination contents.

Keep import provenance and verification records as text in the day directory, but not in
`.pics`. Avoid receipt directories and a durable job journal. Recovery compares the
source with the current archive and retries files that did not complete; already
committed files remain usable.

**TODO — provenance schema:** recommendation: one TOML file, `.pics-imports`, with one
entry per import that names the source directory, the device when available, the time,
and the files added. Digests stay in `SHA256SUMS`. Decide whether later verification
times are recorded. Keep file-level completion distinguishable within a partial JPEG/RAW
capture. Full job history and resuming partway through an individual upload are
deferred.

## Editing and recovery

Preserve comments and formatting where possible and leave unrelated entries
untouched. Avoid decoding and re-encoding the entire document if that destroys
unrelated content. The concrete TOML editing approach is **TODO**.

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

**TODO — temporary-file recovery:** define names and cleanup of interrupted uploads,
and recovery when image finalization succeeds but metadata persistence fails.
Recommendation: restart incomplete files from the beginning and verify finalized
files against source digests on retry before repairing their metadata.

**TODO — compatibility policy:** recommendation: report unsupported schema versions
and leave their files untouched. Define unknown-field preservation and any future
migration process. A parser may validate syntax without understanding every field.

## Derived data boundary

SQLite holds a replaceable projection: hierarchy, searchable metadata, ratings,
tags, checksums, extracted EXIF, and derivative references. Missing ratings remain
missing in that projection. No user-authored fact may be stored only in SQLite.

Thumbnails and previews are disposable and never replace originals. Prefer the
JPEG for browsing; RAW remains accessible. RAW-only preview extraction is future
implementation work.

Keep SQLite on the storage server's local filesystem; the laptop does not maintain
or synchronize an index. Default to `.pics-index.sqlite` in the library root, with
an `--index` path override on the server. Exclude the configured database, its
SQLite companion files, `.pics-lock`, metadata files, and application temporary files
when scanning for photos and other files.
The database persists across sessions and can be deleted and rebuilt.

Do not require a thumbnail cache or precompute derivatives for the entire archive.
Generate previews on demand if needed. **TODO — derivatives:** choose initial
preview sizes and whether to retain generated files; any retained previews remain
disposable. The archive must remain usable without them.

**TODO — directory roles and dates:** define how library, collection, organizational,
and day directories are identified. Recommendation: explicit directory roles in
`.pics`; alternative: infer from hierarchy/content. For dates, prefer camera capture
metadata with user confirmation and override; define mixed dates, missing EXIF,
incorrect camera clocks, and unknown timezones without renaming source directories.

