package archive

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"io"
	"slices"

	"github.com/hubertat/pics"
)

const (
	maxDirectories, maxMPImages                      = 16, 16
	maxEmbeddedBytes, maxPixels                      = 32 << 20, 100_000_000
	maxUnchangedBytes                                = 16 << 20 // what the client reads at most
	typeIFD                                          = 13
	tagCompression, tagStripOffsets, tagStripLengths = 0x0103, 0x0111, 0x0117
	tagSubIFDs, tagMPEntry                           = 0x014A, 0xB002
)

// Preview returns an upright JPEG of a photo whose long side is at most max (64-4096),
// made from the smallest JPEG in the file that is large enough; pics.ErrNotFound means none is usable.
func Preview(r io.ReaderAt, size int64, max int) ([]byte, error) {
	if max < 64 || max > 4096 {
		return nil, fmt.Errorf("%w preview size %d", pics.ErrInvalid, max)
	}
	file := io.NewSectionReader(r, 0, size)
	x, _ := ReadExif(file) // of broken EXIF, what could be read

	// The smallest that is at least 0.8*max comes first, then the larger ones, then the rest from the largest.
	rank := func(c candidate) int {
		if c.long*5 >= max*4 {
			return c.long
		}
		return 1<<30 - c.long
	}
	all := candidates(file)
	slices.SortStableFunc(all, func(a, b candidate) int { return cmp.Compare(rank(a), rank(b)) })
	for _, c := range all {
		if b, err := render(c.data, max, x.Orientation); err == nil {
			return b, nil
		}
	}
	return nil, fmt.Errorf("preview: %w", pics.ErrNotFound)
}

// candidate is one JPEG of a file with its size in pixels.
type candidate struct {
	data       *io.SectionReader
	long, w, h int
}

// candidates lists the JPEGs of a photo that have a readable header and an allowed size.
func candidates(file *io.SectionReader) []candidate {
	var all []candidate
	add := func(data *io.SectionReader) {
		c, err := jpeg.DecodeConfig(io.NewSectionReader(data, 0, data.Size()))
		// Every 8x8 block takes a bit at least: fewer bytes would only make the decoder allocate.
		if n := int64(c.Width * c.Height); err == nil && n > 0 && n <= min(maxPixels, 512*data.Size()) {
			all = append(all, candidate{data, max(c.Width, c.Height), c.Width, c.Height})
		}
	}
	embedded := func(r *io.SectionReader, off, n int64) {
		if n > 0 && n <= maxEmbeddedBytes && off <= r.Size()-n {
			add(io.NewSectionReader(r, off, n))
		}
	}

	var soi [2]byte
	file.ReadAt(soi[:], 0)
	isJPEG := soi == [2]byte{0xFF, 0xD8}
	// The directories of a TIFF, or of the APP1 of a JPEG: offsets stay inside that reader.
	if sr, order, ifd0, _ := findTIFF(file); sr != nil {
		if !isJPEG {
			sr = file // findTIFF does not know where the file ends
		}
		queue, seen := []int64{ifd0}, map[int64]bool{}
		for len(queue) > 0 && len(seen) < maxDirectories {
			off := queue[0]
			queue = queue[1:]
			if off == 0 || seen[off] {
				continue
			}
			seen[off] = true
			d, next, err := readIFD(sr, order, off)
			if err != nil {
				continue
			}
			queue = append(queue, next)
			queue = append(queue, subIFDs(sr, order, d[tagSubIFDs])...)

			at, okAt := number(order, d[tagThumbOffset])
			n, okN := number(order, d[tagThumbLength])
			if !okAt || !okN {
				if c, _ := number(order, d[tagCompression]); c != 6 && c != 7 {
					continue
				}
				// number accepts one value only, so these are images in a single strip.
				at, okAt = number(order, d[tagStripOffsets])
				n, okN = number(order, d[tagStripLengths])
			}
			if okAt && okN {
				embedded(sr, int64(at), int64(n))
			}
		}
	}
	if isJPEG {
		mpImages(file, func(off, n int64) { embedded(file, off, n) })
		add(file)
	}
	if len(all) == 0 {
		return nil
	}
	// Other proportions than those of the largest mean black bars or a crop.
	ref := slices.MaxFunc(all, func(a, b candidate) int { return cmp.Compare(a.w*a.h, b.w*b.h) })
	return slices.DeleteFunc(all, func(c candidate) bool {
		p := float64(c.w*ref.h) / float64(c.h*ref.w)
		return p < 0.98 || p > 1.02
	})
}

func subIFDs(r io.ReaderAt, order binary.ByteOrder, e entry) []int64 {
	if e.typ != typeLONG && e.typ != typeIFD {
		return nil
	}
	if e.count == 1 {
		return []int64{int64(order.Uint32(e.val[:]))}
	}
	var offs []int64
	var b [4]byte
	for i := range min(int64(e.count), maxDirectories) {
		if _, err := r.ReadAt(b[:], int64(order.Uint32(e.val[:]))+4*i); err != nil {
			break
		}
		offs = append(offs, int64(order.Uint32(b[:])))
	}
	return offs
}

// mpImages reports the large thumbnails that the MPF segment (APP2) of a JPEG lists.
func mpImages(file *io.SectionReader, found func(off, n int64)) {
	start, size, err := jpegSegmentData(file, 0xE2, "MPF\x00")
	if err != nil || start < 0 {
		return
	}
	// Offsets are relative to this TIFF-like header.
	sr := io.NewSectionReader(file, start, size)
	var head [8]byte
	if _, err := sr.ReadAt(head[:], 0); err != nil {
		return
	}
	order, ifd, err := tiffHeader(head)
	if err != nil {
		return
	}
	d, _, err := readIFD(sr, order, ifd)
	if err != nil {
		return
	}
	e := d[tagMPEntry]
	var b [16]byte
	for i := range min(int64(e.count)/16, maxMPImages) {
		if _, err := sr.ReadAt(b[:], int64(order.Uint32(e.val[:]))+16*i); err != nil {
			return
		}
		// Only the large thumbnails show this shot: others are gain maps, depth or further views.
		if t := order.Uint32(b[:4]) & 0xFFFFFF; t == 0x010001 || t == 0x010002 {
			found(start+int64(order.Uint32(b[8:12])), int64(order.Uint32(b[4:8])))
		}
	}
}

// render makes the preview from one JPEG; an error means that it is broken.
func render(data *io.SectionReader, limit, orientation int) ([]byte, error) {
	// Decoded even when the bytes are passed on, so that a damaged JPEG is not.
	img, err := jpeg.Decode(io.NewSectionReader(data, 0, data.Size()))
	if err != nil {
		return nil, err
	}
	upright := orientation < 2 || orientation > 8
	fits := max(img.Bounds().Dx(), img.Bounds().Dy()) <= limit
	if upright && fits && data.Size() <= maxUnchangedBytes {
		b := make([]byte, data.Size())
		_, err := io.ReadFull(io.NewSectionReader(data, 0, data.Size()), b)
		return b, err
	}
	var out bytes.Buffer
	err = jpeg.Encode(&out, transform(img, limit, orientation), &jpeg.Options{Quality: 85})
	return out.Bytes(), err
}

// transform scales img down to a long side of limit, if it is longer, and turns it upright.
func transform(img image.Image, limit, orientation int) image.Image {
	r := img.Bounds()
	sw, sh := r.Dx(), r.Dy()
	w, h := sw, sh
	if long := max(sw, sh); long > limit {
		w, h = max(1, (sw*limit+long/2)/long), max(1, (sh*limit+long/2)/long)
	}

	// Source pixel (x, y) of the scaled image goes to base + x*dx + y*dy of the result.
	out := image.Rect(0, 0, w, h)
	base, dx, dy := 0, 1, w
	if orientation >= 5 && orientation <= 8 {
		out = image.Rect(0, 0, h, w)
		dx, dy = h, 1
	}
	switch orientation {
	case 2, 3, 7, 8:
		base, dx = base+(w-1)*dx, -dx
	}
	switch orientation {
	case 3, 4, 6, 7:
		base, dy = base+(h-1)*dy, -dy
	}

	// plane averages one channel: sstep and dstep are the bytes from one pixel to the next.
	plane := func(dst []byte, dstep int, src []byte, stride, sstep, sw, sh int) {
		// The source pixels of target pixel i of n are from i*s/n up to (i+1)*s/n, at least one.
		span := func(i, n, s int) (int, int) { return i * s / n, max((i+1)*s/n, i*s/n+1) }
		sums := make([]uint32, w)
		for y := range h {
			y0, y1 := span(y, h, sh)
			clear(sums)
			for sy := y0; sy < y1; sy++ {
				row := src[sy*stride:]
				for x := range w {
					x0, x1 := span(x, w, sw)
					sum := uint32(0)
					for i := x0 * sstep; i < x1*sstep; i += sstep {
						sum += uint32(row[i])
					}
					sums[x] += sum
				}
			}
			for x, sum := range sums {
				x0, x1 := span(x, w, sw)
				n := uint32((x1 - x0) * (y1 - y0))
				dst[(base+x*dx+y*dy)*dstep] = byte((sum + n/2) / n)
			}
		}
	}

	switch src := img.(type) {
	case *image.YCbCr:
		// Plane by plane, without color conversion. Full chroma keeps odd sizes exact when turned.
		dst := image.NewYCbCr(out, image.YCbCrSubsampleRatio444)
		cw, ch := src.COffset(sw-1, 0)+1, src.COffset(0, sh-1)/src.CStride+1
		plane(dst.Y, 1, src.Y, src.YStride, 1, sw, sh)
		plane(dst.Cb, 1, src.Cb, src.CStride, 1, cw, ch)
		plane(dst.Cr, 1, src.Cr, src.CStride, 1, cw, ch)
		return dst
	case *image.Gray:
		dst := image.NewGray(out)
		plane(dst.Pix, 1, src.Pix, src.Stride, 1, sw, sh)
		return dst
	default: // RGB and CMYK JPEGs
		rgba := image.NewRGBA(r)
		draw.Draw(rgba, r, img, r.Min, draw.Src)
		dst := image.NewRGBA(out)
		for c := range 4 {
			plane(dst.Pix[c:], 4, rgba.Pix[c:], rgba.Stride, 4, sw, sh)
		}
		return dst
	}
}
