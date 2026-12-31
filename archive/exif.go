package archive

import (
	"encoding/binary"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/hubertat/pics"
)

const (
	maxIFDEntries, maxStringBytes                   = 1024, 256
	maxThumbBytes, maxJPEGSegments                  = 4 << 20, 512
	typeASCII, typeSHORT, typeLONG                  = 2, 3, 4
	tagMake, tagModel, tagOrientation, tagExifIFD   = 0x010F, 0x0110, 0x0112, 0x8769
	tagDateOriginal, tagThumbOffset, tagThumbLength = 0x9003, 0x0201, 0x0202
)

// ReadExif reads EXIF metadata from a JPEG (APP1) or plain TIFF (ARW, NEF, CR2, DNG); an unknown container or missing EXIF yields a zero Exif and nil, broken EXIF an error and the fields that could be read.
func ReadExif(r io.ReaderAt) (pics.Exif, error) {
	sr, order, ifd0, err := findTIFF(r)
	if sr == nil {
		return pics.Exif{}, err
	}
	d0, _, err := readIFD(sr, order, ifd0)
	if err != nil {
		return pics.Exif{}, err
	}
	x := pics.Exif{Make: text(sr, order, d0[tagMake]), Model: text(sr, order, d0[tagModel])}
	if n, ok := number(order, d0[tagOrientation]); ok {
		x.Orientation = int(n)
	}
	if off, ok := number(order, d0[tagExifIFD]); ok {
		d, _, err := readIFD(sr, order, int64(off))
		if err != nil {
			return x, err
		}
		x.Taken, _ = time.Parse("2006:01:02 15:04:05", text(sr, order, d[tagDateOriginal])) // an unreadable date is unknown
	}
	return x, nil
}

// Thumbnail returns the EXIF thumbnail JPEG of a photo or pics.ErrNotFound when there is none.
func Thumbnail(r io.ReaderAt) ([]byte, error) {
	sr, order, ifd0, err := findTIFF(r)
	if sr == nil {
		if err == nil {
			err = fmt.Errorf("exif: %w", pics.ErrNotFound)
		}
		return nil, err
	}
	var d1 map[uint16]entry
	_, next, err := readIFD(sr, order, ifd0)
	if err == nil && next != 0 {
		d1, _, err = readIFD(sr, order, next)
	}
	if err != nil {
		return nil, err
	}
	off, okOff := number(order, d1[tagThumbOffset])
	ln, okLen := number(order, d1[tagThumbLength])
	if !okOff || !okLen || ln == 0 {
		return nil, fmt.Errorf("exif: %w", pics.ErrNotFound)
	}
	if ln > maxThumbBytes {
		return nil, fmt.Errorf("exif: thumbnail of %d bytes exceeds the limit", ln)
	}
	buf := make([]byte, ln)
	if _, err := sr.ReadAt(buf, int64(off)); err != nil {
		return nil, fmt.Errorf("exif: truncated thumbnail: %w", err)
	}
	if len(buf) < 2 || buf[0] != 0xFF || buf[1] != 0xD8 {
		return nil, fmt.Errorf("exif: thumbnail does not start with FF D8")
	}
	return buf, nil
}

// findTIFF returns a SectionReader over the TIFF data — the APP1 payload after "Exif\0\0"
// for a JPEG, the whole file for a plain TIFF — with byte order and IFD0 offset; nil means no EXIF.
func findTIFF(r io.ReaderAt) (*io.SectionReader, binary.ByteOrder, int64, error) {
	var sr *io.SectionReader
	var head [8]byte
	n, _ := r.ReadAt(head[:], 0)
	switch {
	case n >= 2 && head[0] == 0xFF && head[1] == 0xD8:
		off, size, err := jpegSegmentData(r, 0xE1, "Exif\x00\x00")
		if err != nil || off < 0 {
			return nil, nil, 0, err
		}
		sr = io.NewSectionReader(r, off, size)
		if _, err := sr.ReadAt(head[:], 0); err != nil {
			return nil, nil, 0, fmt.Errorf("exif: truncated TIFF header: %w", err)
		}
	case n >= 4 && head[0] == head[1] && (head[0] == 'I' && head[2] == 0x2A && head[3] == 0 || head[0] == 'M' && head[2] == 0 && head[3] == 0x2A):
		sr = io.NewSectionReader(r, 0, 1<<62)
	default:
		return nil, nil, 0, nil
	}
	order, ifd0, err := tiffHeader(head)
	if err != nil {
		return nil, nil, 0, err
	}
	return sr, order, ifd0, nil
}

// tiffHeader returns the byte order and the IFD0 offset of a TIFF header.
func tiffHeader(head [8]byte) (binary.ByteOrder, int64, error) {
	order := binary.ByteOrder(binary.LittleEndian)
	if head[0] == 'M' && head[1] == 'M' {
		order = binary.BigEndian
	} else if head[0] != 'I' || head[1] != 'I' {
		return nil, 0, fmt.Errorf("exif: bad TIFF byte order %q", head[:2])
	}
	if v := order.Uint16(head[2:4]); v != 42 {
		return nil, 0, fmt.Errorf("exif: bad TIFF magic %d", v)
	}
	return order, int64(order.Uint32(head[4:8])), nil
}

// jpegSegmentData scans the JPEG segments of r for a marker segment that starts with id and returns the offset and size of the data after it, or -1 when there is none.
func jpegSegmentData(r io.ReaderAt, marker byte, id string) (int64, int64, error) {
	var b [6]byte   // holds the longest id
	off := int64(2) // past the SOI marker
	for range maxJPEGSegments {
		if _, err := r.ReadAt(b[:2], off); err != nil {
			return -1, 0, fmt.Errorf("exif: truncated JPEG marker at %d: %w", off, err)
		}
		if b[0] != 0xFF || b[1] == 0x00 {
			return -1, 0, fmt.Errorf("exif: bad JPEG marker at %d", off)
		}
		if b[1] == 0xFF { // fill byte before a marker
			off++
			continue
		}
		off += 2
		if b[1] == 0xD9 || b[1] == 0xDA { // EOI or SOS: no metadata after this
			return -1, 0, nil
		}
		if _, err := r.ReadAt(b[2:4], off); err != nil {
			return -1, 0, fmt.Errorf("exif: truncated JPEG segment at %d: %w", off, err)
		}
		n := int64(binary.BigEndian.Uint16(b[2:4]))
		if b[1] == marker && n >= int64(2+len(id)) {
			if _, err := r.ReadAt(b[:len(id)], off+2); err != nil {
				return -1, 0, fmt.Errorf("exif: truncated APP segment at %d: %w", off, err)
			}
			if string(b[:len(id)]) == id {
				return off + 2 + int64(len(id)), n - 2 - int64(len(id)), nil
			}
		}
		off += n
	}
	return -1, 0, fmt.Errorf("exif: more than %d JPEG segments", maxJPEGSegments)
}

type entry struct {
	typ   uint16
	count uint32
	val   [4]byte // value, or its offset when it does not fit inline
}

func readIFD(r *io.SectionReader, order binary.ByteOrder, off int64) (map[uint16]entry, int64, error) {
	var b [2]byte
	if _, err := r.ReadAt(b[:], off); err != nil {
		return nil, 0, fmt.Errorf("exif: truncated IFD at %d: %w", off, err)
	}
	n := int(order.Uint16(b[:]))
	if n > maxIFDEntries {
		return nil, 0, fmt.Errorf("exif: IFD at %d has %d entries", off, n)
	}
	buf := make([]byte, n*12+4)
	if _, err := r.ReadAt(buf, off+2); err != nil {
		return nil, 0, fmt.Errorf("exif: truncated IFD at %d: %w", off, err)
	}
	entries := make(map[uint16]entry, n)
	for i := range n {
		e := buf[i*12:]
		v := entry{typ: order.Uint16(e[2:4]), count: order.Uint32(e[4:8]), val: [4]byte(e[8:12])}
		entries[order.Uint16(e)] = v
	}
	return entries, int64(order.Uint32(buf[n*12:])), nil
}

func text(r *io.SectionReader, order binary.ByteOrder, e entry) string {
	if e.typ != typeASCII || e.count == 0 || e.count > maxStringBytes {
		return ""
	}
	b := make([]byte, e.count)
	if e.count > 4 {
		if _, err := r.ReadAt(b, int64(order.Uint32(e.val[:]))); err != nil {
			return ""
		}
	} else {
		copy(b, e.val[:])
	}
	return strings.TrimSpace(strings.ToValidUTF8(strings.SplitN(string(b), "\x00", 2)[0], "\uFFFD"))
}

func number(order binary.ByteOrder, e entry) (uint32, bool) {
	if e.count == 1 && e.typ == typeSHORT {
		return uint32(order.Uint16(e.val[:2])), true
	}
	if e.count == 1 && e.typ == typeLONG {
		return order.Uint32(e.val[:4]), true
	}
	return 0, false
}
