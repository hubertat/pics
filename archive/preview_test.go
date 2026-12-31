package archive

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"runtime"
	"testing"

	"github.com/hubertat/pics"
)

var (
	red, green, blue = color.RGBA{220, 20, 20, 255}, color.RGBA{20, 200, 20, 255}, color.RGBA{20, 20, 220, 255}
	white            = color.RGBA{240, 240, 240, 255}
)

func encodeJPEG(img image.Image) []byte {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 100}); err != nil {
		panic(err)
	}
	return b.Bytes()
}

func solid(w, h int, c color.Color) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
	return encodeJPEG(img)
}

// Three JPEGs of one "photo", told apart by size and color.
var small, medium, large = solid(160, 107, red), solid(640, 427, green), solid(1200, 800, blue)

// truncated has a good header and lacks the end of its image data.
var truncated = medium[:len(medium)-100]

func withOrientation(o int, jpg []byte) []byte {
	le := binary.LittleEndian
	return jpegFile(exifSegment(oneIFDSample(le, []sampleEntry{numE(le, tagOrientation, typeSHORT, uint32(o))})), jpg[2:])
}

// rawFile is a TIFF with a JPEG strip in IFD0, one in IFD1 and one in the second of two SubIFDs.
func rawFile(order binary.ByteOrder, compression uint32, strip, thumb, sub []byte) []byte {
	const tail = 8 + 66 + 30 + 6 + 30 // header and the four IFDs
	long := func(tag uint16, v int) sampleEntry { return numE(order, tag, typeLONG, uint32(v)) }
	offs := make([]byte, 8)
	order.PutUint32(offs, 104)
	order.PutUint32(offs[4:], 110)
	b := buildSample(order, [][]sampleEntry{
		{numE(order, tagCompression, typeSHORT, compression), long(tagStripOffsets, tail), long(tagStripLengths, len(strip)),
			numE(order, tagOrientation, typeSHORT, 1), rawE(tagSubIFDs, typeLONG, 2, offs)},
		{long(tagThumbOffset, tail+len(strip)), long(tagThumbLength, len(thumb))},
		{},
		{long(tagThumbOffset, tail+len(strip)+len(thumb)), long(tagThumbLength, len(sub))},
	}, bytes.Join([][]byte{strip, thumb, sub}, nil))
	// Cut the chain after IFD1, so that the others are reached through SubIFDs only.
	order.PutUint32(b[100:], 0)
	order.PutUint32(b[106:], 0)
	return b
}

type mpImage struct {
	typ  uint32
	data []byte
}

// mpfFile adds an MPF segment to the JPEG main, after the segments in app1, and appends the images.
func mpfFile(order binary.ByteOrder, app1, main []byte, images ...mpImage) []byte {
	n := len(images) + 1
	mp := buildSample(order, [][]sampleEntry{{rawE(tagMPEntry, 7, uint32(16*n), make([]byte, 16*n))}}, nil)
	entries := mp[len(mp)-16*n:]
	header := 2 + len(app1) + 8 // where the MP endian field will be
	pos := 2 + len(app1) + 8 + len(mp) + len(main) - 2
	order.PutUint32(entries, 0x030000)
	var appended []byte
	for i, im := range images {
		e := entries[16*(i+1):]
		order.PutUint32(e, im.typ)
		order.PutUint32(e[4:], uint32(len(im.data)))
		order.PutUint32(e[8:], uint32(pos+len(appended)-header))
		appended = append(appended, im.data...)
	}
	return jpegFile(app1, jpegSegment(0xE2, append([]byte("MPF\x00"), mp...)), main[2:], appended)
}

func app1Thumb(order binary.ByteOrder, thumb []byte) []byte {
	return exifSegment(ifd1Sample(order, []sampleEntry{refE(tagThumbOffset, refTail), numE(order, tagThumbLength, typeLONG, uint32(len(thumb)))}, thumb))
}

func preview(data []byte, max int) ([]byte, error) {
	return Preview(bytes.NewReader(data), int64(len(data)), max)
}

func decoded(t *testing.T, data []byte, max int) image.Image {
	t.Helper()
	b, err := preview(data, max)
	if err != nil {
		t.Fatalf("Preview(max %d): %v", max, err)
	}
	img, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("Preview(max %d) is not a JPEG: %v", max, err)
	}
	return img
}

func near(a, b color.Color) bool {
	ar, ag, ab, _ := a.RGBA()
	br, bg, bb, _ := b.RGBA()
	for _, d := range []int{int(ar) - int(br), int(ag) - int(bg), int(ab) - int(bb)} {
		if d < -12<<8 || d > 12<<8 {
			return false
		}
	}
	return true
}

// shows checks that the preview was made from the JPEG of the given color.
func shows(t *testing.T, name string, data []byte, max int, want color.Color) {
	t.Helper()
	img := decoded(t, data, max)
	b := img.Bounds()
	if got := img.At(b.Dx()/2, b.Dy()/2); !near(got, want) {
		t.Errorf("%s, max %d: color %v of %v, want %v", name, max, got, b.Size(), want)
	}
}

func TestUprightForAllOrientations(t *testing.T) {
	// The stored corners are A B on top and C D below; these are the upright ones, in the same order.
	corners := []string{"ABCD", "BADC", "DCBA", "CDAB", "ACBD", "CADB", "DBCA", "BDAC"}
	quadrants := func(img draw.Image, c ...color.Color) []byte {
		w, h := img.Bounds().Dx(), img.Bounds().Dy()
		for i, r := range []image.Rectangle{image.Rect(0, 0, w/2, h/2), image.Rect(w/2, 0, w, h/2), image.Rect(0, h/2, w/2, h), image.Rect(w/2, h/2, w, h)} {
			draw.Draw(img, r, image.NewUniform(c[i]), image.Point{}, draw.Src)
		}
		return encodeJPEG(img)
	}
	rect := image.Rect(0, 0, 161, 97) // odd: the chroma planes are rounded up
	ycc := quadrants(image.NewRGBA(rect), red, green, blue, white)
	gray := quadrants(image.NewGray(rect), color.Gray{20}, color.Gray{90}, color.Gray{170}, color.Gray{240})
	// An Adobe marker with transform 0 makes the three components RGB.
	rgb := jpegFile(jpegSegment(0xEE, []byte("Adobe\x00\x64\x00\x00\x00\x00\x00")), ycc[2:])
	at := func(img image.Image, corner int) color.Color {
		b := img.Bounds()
		return img.At(b.Dx()*(1+corner%2*2)/4, b.Dy()*(1+corner/2*2)/4)
	}
	for name, src := range map[string][]byte{"color": ycc, "gray": gray, "rgb": rgb} {
		stored, err := jpeg.Decode(bytes.NewReader(src))
		if err != nil {
			t.Fatal(err)
		}
		for o := 1; o <= 8; o++ {
			for max, size := range map[int]image.Point{80: {80, 48}, 200: {161, 97}} {
				if o >= 5 {
					size = image.Pt(size.Y, size.X)
				}
				got := decoded(t, withOrientation(o, src), max)
				if got.Bounds().Size() != size {
					t.Errorf("%s, orientation %d, max %d: size %v, want %v", name, o, max, got.Bounds().Size(), size)
				}
				for i, c := range corners[o-1] {
					if want := at(stored, int(c-'A')); !near(at(got, i), want) {
						t.Errorf("%s, orientation %d, max %d: corner %d is %v, want %v", name, o, max, i, at(got, i), want)
					}
				}
			}
		}
	}
}

func TestFitsMax(t *testing.T) {
	cases := []struct {
		w, h, max int
		want      image.Point
	}{
		{481, 300, 480, image.Pt(480, 299)},
		{5000, 100, 4096, image.Pt(4096, 82)},
		{100, 200, 64, image.Pt(32, 64)},
		{3000, 2, 64, image.Pt(64, 1)},
	}
	for _, c := range cases {
		if got := decoded(t, solid(c.w, c.h, red), c.max).Bounds().Size(); got != c.want {
			t.Errorf("%dx%d at %d: %v, want %v", c.w, c.h, c.max, got, c.want)
		}
	}
	// Every source pixel counts: a checkerboard becomes its mean, not black or white.
	board := image.NewGray(image.Rect(0, 0, 256, 128))
	for i := range board.Pix {
		board.Pix[i] = byte((i + i/256) % 2 * 255)
	}
	if got := decoded(t, encodeJPEG(board), 64).At(31, 17); !near(got, color.Gray{128}) {
		t.Errorf("checkerboard scaled to %v, want mid gray", got)
	}
}

func TestPrefersEmbedded(t *testing.T) {
	le, be := binary.LittleEndian, binary.BigEndian
	files := map[string][]byte{
		"MPF, little-endian":  mpfFile(le, app1Thumb(le, small), large, mpImage{0x010002, medium}),
		"MPF, big-endian":     mpfFile(be, app1Thumb(be, small), large, mpImage{0x010001, medium}),
		"TIFF, little-endian": rawFile(le, 6, large, small, medium),
		"TIFF, big-endian":    rawFile(be, 7, large, small, medium),
	}
	for name, data := range files {
		shows(t, name, data, 200, red)   // 160 is just large enough: 0.8*200
		shows(t, name, data, 480, green) // the thumbnail is too small
		shows(t, name, data, 800, green) // 640 = 0.8*800
		shows(t, name, data, 802, blue)  // 640 is not enough any more
		shows(t, name, data, 4096, blue) // nothing is large enough: the largest
	}
	shows(t, "single SubIFD", subIFDFile(medium), 480, green)
	shows(t, "SubIFD in the APP1 of a JPEG", jpegFile(exifSegment(subIFDFile(medium)), large[2:]), 480, green)
}

// subIFDFile is a TIFF whose only JPEG is in a SubIFD, stored in the entry itself.
func subIFDFile(jpg []byte) []byte {
	le := binary.LittleEndian
	b := buildSample(le, [][]sampleEntry{{refE(tagSubIFDs, 1)},
		{refE(tagThumbOffset, refTail), numE(le, tagThumbLength, typeLONG, uint32(len(jpg)))}}, jpg)
	le.PutUint32(b[22:], 0) // no next IFD
	return b
}

func TestSkipsOtherMPFImages(t *testing.T) {
	le := binary.LittleEndian
	// Undefined (gain maps), panorama, disparity, multi-angle, primary.
	for _, typ := range []uint32{0, 0x020001, 0x020002, 0x020003, 0x030000} {
		data := mpfFile(le, nil, large, mpImage{typ, medium})
		shows(t, fmt.Sprintf("MPF type %#x", typ), data, 480, blue)
	}
}

func TestFallsBackToOriginal(t *testing.T) {
	le := binary.LittleEndian
	whole := mpfFile(le, nil, large, mpImage{0x010002, medium})
	cases := map[string][]byte{
		"thumbnail too small":            mpfFile(le, app1Thumb(le, small), large),
		"truncated embedded JPEG":        mpfFile(le, nil, large, mpImage{0x010002, truncated}),
		"embedded JPEG past the end":     whole[:len(whole)-10],
		"embedded data that is no JPEG":  mpfFile(le, nil, large, mpImage{0x010002, []byte("not a JPEG")}),
		"TIFF with a truncated smallest": rawFile(le, 6, large, nil, truncated),
	}
	// An offset past the APP1 segment, at a good JPEG in the segment that follows.
	past := func(at int) []byte {
		le := binary.LittleEndian
		return exifSegment(ifd1Sample(le, []sampleEntry{numE(le, tagThumbOffset, typeLONG, uint32(at)),
			numE(le, tagThumbLength, typeLONG, uint32(len(medium)))}, nil))
	}
	at := len(past(0)) - 10 + 4 // the TIFF data starts after 10 bytes, the comment after 4 more
	cases["thumbnail outside APP1"] = jpegFile(past(at), jpegSegment(0xFE, medium), large[2:])
	for name, data := range cases {
		shows(t, name, data, 480, blue)
	}
}

// padded returns a JPEG followed by zeros, n bytes in all.
func padded(jpg []byte, n int) []byte { return append(bytes.Clone(jpg), make([]byte, n-len(jpg))...) }

func TestSkipsOtherProportions(t *testing.T) {
	le := binary.LittleEndian
	bars := solid(160, 120, red) // 4:3 beside 3:2
	shows(t, "thumbnail of a JPEG", mpfFile(le, app1Thumb(le, bars), large), 100, blue)
	shows(t, "thumbnail of a RAW", rawFile(le, 6, large, bars, nil), 100, blue)
}

func TestOrientationOfBrokenExif(t *testing.T) {
	le := binary.LittleEndian
	app1 := exifSegment(oneIFDSample(le, []sampleEntry{numE(le, tagOrientation, typeSHORT, 6), numE(le, tagExifIFD, typeLONG, 0xFFFFFF)}))
	data := jpegFile(app1, medium[2:])
	if x, err := ReadExif(bytes.NewReader(data)); err == nil || x.Orientation != 6 {
		t.Errorf("ReadExif: orientation %d, %v, want 6 and an error", x.Orientation, err)
	}
	if got := decoded(t, data, 640).Bounds().Size(); got != image.Pt(427, 640) {
		t.Errorf("size %v, want upright 427x640", got)
	}
}

// Go's encoder writes 4:2:0 only, so the other samplings are checked without a file.
func TestTransformChromaSampling(t *testing.T) {
	for _, ratio := range []image.YCbCrSubsampleRatio{image.YCbCrSubsampleRatio444, image.YCbCrSubsampleRatio422,
		image.YCbCrSubsampleRatio420, image.YCbCrSubsampleRatio440} {
		src := image.NewYCbCr(image.Rect(0, 0, 7, 5), ratio)
		for i := range src.Y {
			src.Y[i] = byte(i)
		}
		for i := range src.Cb {
			src.Cb[i], src.Cr[i] = byte(50+i), byte(200-i)
		}
		got := transform(src, 64, 1)
		for y := range 5 {
			for x := range 7 {
				if c := got.(*image.YCbCr).YCbCrAt(x, y); c != src.YCbCrAt(x, y) {
					t.Errorf("%v at %d,%d: %v, want %v", ratio, x, y, c, src.YCbCrAt(x, y))
				}
			}
		}
	}
}

func TestPassesUprightBytesThrough(t *testing.T) {
	cases := []struct {
		name       string
		data, want []byte // want nil: a new JPEG
		max        int
	}{
		{"JPEG that just fits", medium, medium, 640},
		{"orientation 1", withOrientation(1, medium), withOrientation(1, medium), 4096},
		{"embedded in a RAW", rawFile(binary.LittleEndian, 6, nil, medium, nil), medium, 640},
		{"needs a turn", withOrientation(3, medium), nil, 4096},
		{"too large", medium, nil, 639},
		{"16 MiB", padded(medium, 16<<20), padded(medium, 16<<20), 640},
		{"over 16 MiB", padded(medium, 16<<20+1), nil, 640},
	}
	for _, c := range cases {
		got, err := preview(c.data, c.max)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if c.want != nil && !bytes.Equal(got, c.want) {
			t.Errorf("%s: %d bytes, want the %d unchanged", c.name, len(got), len(c.want))
		}
		if c.want == nil && bytes.Equal(got, c.data) {
			t.Errorf("%s: bytes unchanged", c.name)
		}
	}
}

func TestRawWithoutPreview(t *testing.T) {
	le := binary.LittleEndian
	// Lossless JPEG (SOF3) is how CR2 and DNG hold sensor data: not a picture.
	lossless := []byte{0xFF, 0xD8, 0xFF, 0xC3, 0, 11, 8, 0, 8, 0, 8, 1, 1, 0x11, 0, 0xFF, 0xD9}
	cases := map[string][]byte{
		"TIFF without JPEG":      rawFile(le, 1, nil, nil, nil),
		"uncompressed strip":     rawFile(le, 1, medium, nil, nil),
		"lossless sensor data":   rawFile(le, 7, lossless, nil, nil),
		"RAF":                    append([]byte("FUJIFILMCCD-RAW 0201"), medium...),
		"CR3":                    append([]byte("\x00\x00\x00\x18ftypcrx \x00\x00\x00\x01"), medium...),
		"ORF":                    append([]byte("IIRO\x08\x00\x00\x00"), medium...),
		"RW2":                    append([]byte("IIU\x00\x08\x00\x00\x00"), medium...),
		"JPEG inside other data": append([]byte("data"), medium...),
	}
	for name, data := range cases {
		if _, err := preview(data, 480); !errors.Is(err, pics.ErrNotFound) {
			t.Errorf("%s: %v, want ErrNotFound", name, err)
		}
	}
}

// declared returns a copy of a JPEG whose header claims another size.
func declared(jpg []byte, w, h int) []byte {
	b := bytes.Clone(jpg)
	sof := bytes.Index(b, []byte{0xFF, 0xC0})
	binary.BigEndian.PutUint16(b[sof+5:], uint16(h))
	binary.BigEndian.PutUint16(b[sof+7:], uint16(w))
	return b
}

func TestImpossibleDimensions(t *testing.T) {
	// A progressive frame and a scan header: the decoder allocates all coefficients for it.
	progressive := []byte{0xFF, 0xD8, 0xFF, 0xC2, 0, 11, 8, 0x27, 0x10, 0x27, 0x10, 1, 1, 0x11, 0,
		0xFF, 0xDA, 0, 8, 1, 1, 0, 0, 0, 0, 0xFF, 0xD9}
	cases := map[string][]byte{
		"60000x60000":                declared(small, 60000, 60000),
		"over 100 megapixels":        padded(declared(small, 10001, 10000), 256<<10),
		"too few bytes for its size": progressive, // 10000x10000
		"no pixels":                  declared(small, 64, 0),
	}
	for name, bad := range cases {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, err := preview(bad, 480)
		runtime.ReadMemStats(&after)
		// Decoding would fail too, but only after the pixels are allocated.
		if got := after.TotalAlloc - before.TotalAlloc; got > 10<<20 || !errors.Is(err, pics.ErrNotFound) {
			t.Errorf("%s: %d bytes allocated, %v", name, got, err)
		}
		shows(t, name+" in a strip", rawFile(binary.LittleEndian, 6, bad, small, nil), 480, red)
	}
}

func TestEmbeddedAndDirectoryLimits(t *testing.T) {
	le := binary.LittleEndian
	chain := func(dirs int) []byte {
		ifds := make([][]sampleEntry, dirs)
		ifds[dirs-1] = []sampleEntry{refE(tagThumbOffset, refTail), numE(le, tagThumbLength, typeLONG, uint32(len(small)))}
		return buildSample(le, ifds, small)
	}
	cases := []struct {
		name  string
		data  []byte
		found bool
	}{
		{"embedded JPEG of 32 MiB", rawFile(le, 6, padded(small, 32<<20), nil, nil), true},
		{"embedded JPEG over 32 MiB", rawFile(le, 6, padded(small, 32<<20+1), nil, nil), false},
		{"16th directory", chain(16), true},
		{"17th directory", chain(17), false},
	}
	for _, c := range cases {
		if _, err := preview(c.data, 480); c.found != (err == nil) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestPreviewSize(t *testing.T) {
	for _, max := range []int{-1, 0, 63, 4097} {
		if _, err := preview(medium, max); !errors.Is(err, pics.ErrInvalid) {
			t.Errorf("max %d: %v, want ErrInvalid", max, err)
		}
	}
}

func TestBrokenInput(t *testing.T) {
	le := binary.LittleEndian
	loop := rawFile(le, 6, nil, nil, nil)
	le.PutUint32(loop[100:], 8) // IFD1 goes back to IFD0
	far := buildSample(le, [][]sampleEntry{{numE(le, tagCompression, typeSHORT, 6),
		numE(le, tagStripOffsets, typeLONG, 0xFFFFFFF0), numE(le, tagStripLengths, typeLONG, 0x1000000),
		rawE(tagSubIFDs, typeLONG, 0xFFFFFFFF, []byte{0xF0, 0xFF, 0xFF, 0xFF})}}, nil)
	mpf := jpegFile(jpegSegment(0xE2, append([]byte("MPF\x00"),
		oneIFDSample(le, []sampleEntry{rawE(tagMPEntry, 7, 0xFFFFFFFF, []byte{0xF0, 0xFF, 0xFF, 0xFF})})...)), eoi)
	raw := rawFile(le, 6, medium, nil, nil)
	cases := map[string][]byte{
		"empty":                nil,
		"SOI only":             {0xFF, 0xD8},
		"truncated JPEG":       truncated,
		"truncated TIFF":       raw[:len(raw)-len(medium)/2],
		"TIFF header only":     []byte("II*\x00\x08\x00\x00\x00"),
		"loop":                 loop,
		"offsets past the end": far,
		"huge MPF counts":      mpf,
	}
	for name, data := range cases {
		if _, err := preview(data, 480); !errors.Is(err, pics.ErrNotFound) {
			t.Errorf("%s: %v, want ErrNotFound", name, err)
		}
	}
	// The given size is the end of the file, whatever the reader holds behind it.
	if _, err := Preview(bytes.NewReader(medium), int64(len(truncated)), 480); !errors.Is(err, pics.ErrNotFound) {
		t.Errorf("size before the end: %v, want ErrNotFound", err)
	}
}

func FuzzPreview(f *testing.F) {
	le := binary.LittleEndian
	tiny := solid(16, 8, red)
	f.Add(mpfFile(le, app1Thumb(le, tiny), tiny, mpImage{0x010001, tiny}))
	f.Add(rawFile(binary.BigEndian, 6, tiny, tiny, tiny))
	f.Fuzz(func(t *testing.T, data []byte) {
		b, err := preview(data, 64) // must not panic
		if err != nil {
			return
		}
		c, err := jpeg.DecodeConfig(bytes.NewReader(b))
		if err != nil || c.Width > 64 || c.Height > 64 {
			t.Fatalf("preview of %dx%d, %v", c.Width, c.Height, err)
		}
	})
}
