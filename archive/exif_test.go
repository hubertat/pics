package archive

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
	"time"

	"github.com/hubertat/pics"
)

// testThumb is a minimal JPEG thumbnail: SOI, an APP0 segment, EOI.
var testThumb = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x04, 'J', 'F', 'I', 'F', 0x00, 0xFF, 0xD9}

const testDate = "2025:01:21 14:03:02"

// Sample builder. Layout: 8-byte TIFF header, the IFDs in order (each one's next
// offset points to the following IFD), the tail, then the data area (values over 4 bytes).
type sampleEntry struct {
	tag, typ uint16
	count    uint32
	val      []byte
	ref      int // IFD index whose offset is the value; refNone: val; refTail: tail offset
}

const refNone, refTail = -1, -2

func rawE(tag, typ uint16, count uint32, val []byte) sampleEntry {
	return sampleEntry{tag: tag, typ: typ, count: count, val: val, ref: refNone}
}

func asciiE(tag uint16, s string) sampleEntry {
	return rawE(tag, typeASCII, uint32(len(s)+1), append([]byte(s), 0))
}

func numE(order binary.ByteOrder, tag, typ uint16, v uint32) sampleEntry {
	e := rawE(tag, typ, 1, make([]byte, 4))
	if typ == typeSHORT {
		order.PutUint16(e.val, uint16(v))
	} else {
		order.PutUint32(e.val, v)
	}
	return e
}

func refE(tag uint16, ref int) sampleEntry {
	return sampleEntry{tag: tag, typ: typeLONG, count: 1, ref: ref}
}

func buildSample(order binary.ByteOrder, ifds [][]sampleEntry, tail []byte) []byte {
	off := make([]int, len(ifds))
	pos := 8
	for i, f := range ifds {
		off[i] = pos
		pos += 2 + 12*len(f) + 4
	}
	buf := make([]byte, pos+len(tail))
	copy(buf, "II")
	if order == binary.BigEndian {
		copy(buf, "MM")
	}
	order.PutUint16(buf[2:4], 42)
	order.PutUint32(buf[4:8], uint32(off[0]))
	copy(buf[pos:], tail)
	for i, f := range ifds {
		p := off[i]
		order.PutUint16(buf[p:p+2], uint16(len(f)))
		p += 2
		for _, e := range f {
			order.PutUint16(buf[p:p+2], e.tag)
			order.PutUint16(buf[p+2:p+4], e.typ)
			order.PutUint32(buf[p+4:p+8], e.count)
			switch {
			case e.ref >= 0:
				order.PutUint32(buf[p+8:p+12], uint32(off[e.ref]))
			case e.ref == refTail:
				order.PutUint32(buf[p+8:p+12], uint32(pos))
			case len(e.val) > 4:
				order.PutUint32(buf[p+8:p+12], uint32(len(buf)))
				buf = append(buf, e.val...)
			default:
				copy(buf[p+8:p+12], e.val)
			}
			p += 12
		}
		if i+1 < len(ifds) {
			order.PutUint32(buf[p:p+4], uint32(off[i+1]))
		}
	}
	return buf
}

// fullSample: IFD0 (Make, Model, Orientation, Exif IFD pointer), IFD1 (thumbnail tags), Exif IFD (date); thumbnail is the tail.
func fullSample(order binary.ByteOrder, date string, thumb []byte) []byte {
	return buildSample(order, [][]sampleEntry{
		{asciiE(tagMake, "TestMake"), asciiE(tagModel, "TestModel"), numE(order, tagOrientation, typeSHORT, 6), refE(tagExifIFD, 2)},
		{refE(tagThumbOffset, refTail), numE(order, tagThumbLength, typeLONG, uint32(len(thumb)))},
		{asciiE(tagDateOriginal, date)},
	}, thumb)
}

// ifd1Sample: IFD0 (one Make entry), then IFD1 holding the given entries.
func ifd1Sample(order binary.ByteOrder, ifd1 []sampleEntry, tail []byte) []byte {
	return buildSample(order, [][]sampleEntry{{asciiE(tagMake, "TestMake")}, ifd1}, tail)
}

// oneIFDSample: a single IFD with the given entries.
func oneIFDSample(order binary.ByteOrder, entries []sampleEntry) []byte {
	return buildSample(order, [][]sampleEntry{entries}, nil)
}

// brokenIFD1Sample is fullSample with IFD0's next offset patched beyond the end.
func brokenIFD1Sample(order binary.ByteOrder, date string) []byte {
	buf := fullSample(order, date, nil)
	order.PutUint32(buf[58:], 0xFFFFFF) // IFD0 next offset (4 entries)
	return buf
}

func jpegSegment(marker byte, payload []byte) []byte {
	n := len(payload) + 2
	return append([]byte{0xFF, marker, byte(n >> 8), byte(n)}, payload...)
}

func exifSegment(tiff []byte) []byte {
	return jpegSegment(0xE1, append([]byte("Exif\x00\x00"), tiff...))
}

func jpegFile(parts ...[]byte) []byte {
	return append([]byte{0xFF, 0xD8}, bytes.Join(parts, nil)...)
}

var eoi = []byte{0xFF, 0xD9}

// maxReader records the largest buffer passed to ReadAt; it has no Size method.
type maxReader struct {
	r   *bytes.Reader
	max int
}

func (m *maxReader) ReadAt(p []byte, off int64) (int, error) {
	m.max = max(m.max, len(p))
	return m.r.ReadAt(p, off)
}

type exifCase struct {
	name string
	data []byte
	want *pics.Exif // nil: expect an error
}

func checkExif(t *testing.T, cases []exifCase) {
	t.Helper()
	for _, c := range cases {
		got, err := ReadExif(bytes.NewReader(c.data))
		if c.want == nil && err == nil {
			t.Errorf("%s: ReadExif() error = nil, want an error", c.name)
		}
		if c.want != nil && (err != nil || got != *c.want) {
			t.Errorf("%s: ReadExif() = %+v, %v, want %+v", c.name, got, err, *c.want)
		}
	}
}

func TestReadExif(t *testing.T) {
	want := &pics.Exif{Taken: time.Date(2025, 1, 21, 14, 3, 2, 0, time.UTC), Make: "TestMake", Model: "TestModel", Orientation: 6}
	le, be := binary.LittleEndian, binary.BigEndian
	app0, xmp := jpegSegment(0xE0, []byte("JFIF\x00\x01\x01")), jpegSegment(0xE1, []byte("http://ns.adobe.com/xap/1.0/\x00"))
	m0 := oneIFDSample(le, []sampleEntry{rawE(tagMake, typeASCII, 9, make([]byte, 4))})
	makePast := jpegFile(exifSegment(oneIFDSample(le, []sampleEntry{rawE(tagMake, typeASCII, 9, []byte{byte(len(m0) + 4), 0, 0, 0})})), jpegSegment(0xFE, []byte("Evildoer\x00")), eoi)
	checkExif(t, []exifCase{
		{"little-endian TIFF", fullSample(le, testDate, testThumb), want},
		{"big-endian TIFF", fullSample(be, testDate, testThumb), want},
		{"little-endian JPEG", jpegFile(exifSegment(fullSample(le, testDate, testThumb)), eoi), want},
		{"big-endian JPEG", jpegFile(exifSegment(fullSample(be, testDate, testThumb)), eoi), want},
		{"JPEG with APP0, XMP and fill bytes", jpegFile(app0, xmp, []byte{0xFF, 0xFF}, exifSegment(fullSample(le, testDate, testThumb)), eoi), want},
		{"invalid UTF-8, spaces, data after NUL", oneIFDSample(le, []sampleEntry{rawE(tagMake, typeASCII, uint32(len(" Test\xFFake \x00IGNORED")), []byte(" Test\xFFake \x00IGNORED"))}), &pics.Exif{Make: "Test\uFFFDake"}},
		{"zero date", fullSample(le, "0000:00:00 00:00:00", testThumb), &pics.Exif{Make: "TestMake", Model: "TestModel", Orientation: 6}},
		{"blank date with colons", fullSample(be, "    :  :     :  :  ", testThumb), &pics.Exif{Make: "TestMake", Model: "TestModel", Orientation: 6}},
		{"Make with wrong type", oneIFDSample(le, []sampleEntry{rawE(tagMake, typeLONG, 1, []byte{6, 0, 0, 0}), asciiE(tagModel, "TestModel")}), &pics.Exif{Model: "TestModel"}},
		{"Make offset past the APP1 segment", makePast, &pics.Exif{}},
		{"broken IFD1", brokenIFD1Sample(le, testDate), want},
	})
	checkExif(t, []exifCase{
		{"empty", nil, &pics.Exif{}},
		{"RW2 magic", []byte("IIU\x00\x08\x00\x00\x00"), &pics.Exif{}},
		{"JPEG with XMP APP1 only", jpegFile(jpegSegment(0xE1, []byte("http://ns.adobe.com/xap/1.0/\x00")), eoi), &pics.Exif{}},
		{"JPEG with scan data", jpegFile(jpegSegment(0xE0, []byte("JFIF\x00")), []byte{0xFF, 0xDA, 0x00, 0x08}, []byte{1, 2, 3}), &pics.Exif{}},
		{"TIFF without tags", oneIFDSample(le, nil), &pics.Exif{}},
	})
	checkExif(t, []exifCase{
		{"truncated TIFF header", []byte("II*\x00"), nil},
		{"bad byte order in APP1", jpegFile(exifSegment([]byte("ZZ*\x00\x08\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00")), eoi), nil},
		{"bad TIFF magic in APP1", jpegFile(exifSegment([]byte("II+\x00\x08\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00")), eoi), nil},
		{"IFD0 beyond end of file", []byte("II*\x00\xFF\xFF\xFF\x00\x00\x00"), nil},
		{"huge IFD entry count", []byte("II*\x00\x08\x00\x00\x00\xFF\xFF"), nil},
		{"truncated IFD", []byte("II*\x00\x08\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00"), nil},
		{"Exif IFD beyond end of file", oneIFDSample(le, []sampleEntry{numE(le, tagExifIFD, typeLONG, 0xFFFFFF)}), nil},
		{"truncated JPEG marker", jpegFile([]byte{0xFF, 0xE1, 0x00}), nil},
		{"bad JPEG marker", jpegFile([]byte{0x00, 0x00, 0x00, 0x02}, eoi), nil},
		{"stuffed byte outside scan data", jpegFile([]byte{0xFF, 0x00, 0x00, 0x02}, eoi), nil},
	})
}

func TestThumbnail(t *testing.T) {
	le, be := binary.LittleEndian, binary.BigEndian
	errBroken := errors.New("broken")
	// Past-segment thumbnail: offset and length land on the FF D8 bytes of the following COM segment, past the APP1 payload.
	t0 := ifd1Sample(le, []sampleEntry{numE(le, tagThumbOffset, typeLONG, 0), numE(le, tagThumbLength, typeLONG, 4)}, nil)
	past := ifd1Sample(le, []sampleEntry{numE(le, tagThumbOffset, typeLONG, uint32(len(t0)+4)), numE(le, tagThumbLength, typeLONG, 4)}, nil)
	cases := []struct {
		name string
		data []byte
		want []byte
		err  error
	}{
		{"little-endian TIFF", fullSample(le, testDate, testThumb), testThumb, nil},
		{"big-endian TIFF", fullSample(be, testDate, testThumb), testThumb, nil},
		{"little-endian JPEG", jpegFile(exifSegment(fullSample(le, testDate, testThumb)), eoi), testThumb, nil},
		{"big-endian JPEG", jpegFile(exifSegment(fullSample(be, testDate, testThumb)), eoi), testThumb, nil},
		{"unknown container", []byte("\x89PNG\r\n\x1a\n"), nil, pics.ErrNotFound},
		{"TIFF without IFD1", oneIFDSample(le, []sampleEntry{asciiE(tagMake, "TestMake")}), nil, pics.ErrNotFound},
		{"IFD1 without thumbnail tags", ifd1Sample(le, []sampleEntry{numE(le, 0x0100, typeLONG, 100)}, nil), nil, pics.ErrNotFound},
		{"thumbnail length zero", fullSample(le, testDate, nil), nil, pics.ErrNotFound},
		{"thumbnail is not a JPEG", fullSample(le, testDate, []byte("NOTAJPEGNOTAJPEG")), nil, errBroken},
		{"thumbnail shorter than FF D8", fullSample(le, testDate, []byte{0xFF}), nil, errBroken},
		{"thumbnail range past its APP1 segment", jpegFile(exifSegment(past), jpegSegment(0xFE, testThumb), eoi), nil, errBroken},
		{"thumbnail beyond end of file", ifd1Sample(le, []sampleEntry{numE(le, tagThumbOffset, typeLONG, 0xFFFFFF), numE(le, tagThumbLength, typeLONG, 10)}, nil), nil, errBroken},
		{"thumbnail length over the limit", ifd1Sample(le, []sampleEntry{refE(tagThumbOffset, refTail), numE(le, tagThumbLength, typeLONG, 8<<20)}, testThumb), nil, errBroken},
		{"IFD1 unreadable", brokenIFD1Sample(le, testDate), nil, errBroken},
	}
	for _, c := range cases {
		got, err := Thumbnail(bytes.NewReader(c.data))
		switch {
		case c.want != nil && (err != nil || !bytes.Equal(got, c.want)):
			t.Errorf("%s: Thumbnail() = %x, %v, want %x", c.name, got, err, c.want)
		case c.err == pics.ErrNotFound && !errors.Is(err, pics.ErrNotFound):
			t.Errorf("%s: Thumbnail() error = %v, want pics.ErrNotFound", c.name, err)
		case c.err == errBroken && (err == nil || errors.Is(err, pics.ErrNotFound)):
			t.Errorf("%s: Thumbnail() error = %v, want a broken-EXIF error", c.name, err)
		}
	}
}

func TestLimits(t *testing.T) {
	le := binary.LittleEndian
	cases := []struct {
		name   string
		data   []byte
		maxBuf int
	}{
		{"IFD entries", []byte("II*\x00\x08\x00\x00\x00\xFF\xFF"), 12*maxIFDEntries + 4},
		{"string bytes", oneIFDSample(le, []sampleEntry{rawE(tagMake, typeASCII, 0xFFFF, []byte{20, 0, 0, 0}), numE(le, tagExifIFD, typeLONG, 0xFFFFFF)}), maxStringBytes},
		{"thumbnail bytes", ifd1Sample(le, []sampleEntry{refE(tagThumbOffset, refTail), numE(le, tagThumbLength, typeLONG, 8<<20)}, testThumb), maxThumbBytes},
	}
	for _, c := range cases {
		m := &maxReader{r: bytes.NewReader(c.data)}
		ReadExif(m)
		Thumbnail(m)
		if m.max > c.maxBuf {
			t.Errorf("%s: largest ReadAt buffer = %d, want at most %d", c.name, m.max, c.maxBuf)
		}
	}
}

func FuzzExif(f *testing.F) {
	le := binary.LittleEndian
	f.Add(fullSample(le, testDate, testThumb))
	f.Add(jpegFile(exifSegment(fullSample(le, testDate, testThumb)), eoi))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		ReadExif(bytes.NewReader(data)) // must not panic
		thumb, err := Thumbnail(bytes.NewReader(data))
		if err == nil && (len(thumb) > len(data) || len(thumb) < 2 || thumb[0] != 0xFF || thumb[1] != 0xD8) {
			t.Fatalf("bad thumbnail %x from %d input bytes", thumb, len(data))
		}
	})
}
