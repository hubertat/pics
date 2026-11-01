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
    │   ├── DSC_0123.JPG
    │   └── DSC_0123.NEF
    └── ORIGINAL_DAY_B/
        ├── .pics
        └── DSC_0201.JPG
```

Optional organizational directories, such as a year, may sit above collections.
`.pics` is a regular file, never an application directory. All paths in a day
directory's metadata refer to that directory unless a later schema explicitly
states otherwise. Moving a complete collection or day directory with its `.pics`
preserves its local metadata.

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

[checksums]
"DSC_0123.JPG" = "sha256:..."
"DSC_0123.NEF" = "sha256:..."
```

The checksum values here are placeholders; actual values contain complete digests.

- `version` identifies the application metadata schema, not the TOML version.
- `date` describes the directory's day. Its derivation is still TODO below.
- `title` and `description` are optional descriptive text.
- `[ratings]` maps capture keys to integers `0`, `1`, or `2`. Other values are invalid.
- `[tags]` maps capture keys to lists of tag strings, independently of ratings.
- `[checksums]` maps complete filenames to algorithm-qualified digests.

In this example, `DSC_0125` has a tag and no rating. No missing field may synthesize
a zero rating. Empty sections may be omitted. Filename keys containing dots or
other TOML punctuation must be quoted so they remain single keys.

## Capture grouping and file identity

Normally, `DSC_0123.JPG` and `DSC_0123.NEF` form capture `DSC_0123` within their
directory. JPEG-only and RAW-only captures are valid. Ratings and tags apply to
the capture; checksums apply independently to each file.

Keys in different directories do not identify the same capture. Original filenames
are preserved. Filename equality is insufficient evidence of duplicate content.

Explicit pairing overrides are required for exceptions; ambiguous groupings must
be surfaced rather than silently assigning metadata to an uncertain pair.

**TODO — pairing override schema:** recommendation: a `[captures]` section mapping
an explicit capture key to a list of filenames. Alternative: explicit JPEG-to-RAW
pair mappings. Define interaction with inferred groups, case handling, multiple
JPEGs, missing members, and supported extensions before implementing pairing.

**TODO — individual moves/renames:** recommendation: application-managed moves
update affected `.pics` entries; external changes produce reconciliation proposals
using stored checksums. Do not automatically transfer ratings solely by filename.
Define duplicate-content ambiguity and cross-directory moves before implementation.

## Checksums and provenance

SHA-256 is the selected import checksum. Each copied file is hashed while copying,
then the destination is reread and hashed before it is reported as verified.
JPEG/RAW captures retain one checksum per file.

Retained import provenance belongs in durable text metadata. It must be possible to
rebuild the index without losing the recorded source-to-destination relationship
or historical verification results. Historical verification is distinct from a
fresh check of current destination contents.

**TODO — import receipt and recovery schema:** recommendation: per-operation TOML
receipts in a separately named archive metadata directory, with operation ID,
source/device information when available, relative paths, byte counts, digests,
verification times, and completion states. Alternative: records within collection
`.pics` files. Choose the location and schema, including interrupted operations,
before implementing resumable import. Do not turn `.pics` into a directory.

## Editing and recovery

Preserve comments and formatting where possible and leave unrelated entries
untouched. Avoid decoding and re-encoding the entire document if that destroys
unrelated content. The concrete TOML editing approach is **TODO**.

Use safe atomic replacement for metadata updates and coordinate writers across
CLI, TUI, and web processes. Reject malformed metadata visibly; never replace it
with empty defaults. Reading or reindexing does not rewrite authoritative metadata.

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

**TODO — cache placement:** recommendation: host-local application cache outside the
archive; alternative: a separate archive cache directory. Decide database and
thumbnail paths, library identification, and regeneration rules.

**TODO — directory roles and dates:** define how library, collection, organizational,
and day directories are identified. Recommendation: explicit directory roles in
`.pics`; alternative: infer from hierarchy/content. For dates, prefer camera capture
metadata with user confirmation and override; define mixed dates, missing EXIF,
incorrect camera clocks, and unknown timezones without renaming source directories.

