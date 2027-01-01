package socks

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
)

const (
	// One sheet holds sheetCols × sheetRows waiting socks, each in a cell
	// with its number. Small enough that the whole sheet is read at full size.
	sheetCols, sheetRows = 7, 3
	cellW, cellH         = 210, 420
	labelH               = 50

	cropSide = 480 // longest side of a stored sock
)

// Box is where a sock is in the photo, as fractions of its width and height.
type Box struct {
	X0 float64 `json:"x0"`
	Y0 float64 `json:"y0"`
	X1 float64 `json:"x1"`
	Y1 float64 `json:"y1"`
}

func (b Box) valid() bool {
	return b.X0 >= 0 && b.Y0 >= 0 && b.X1 <= 1 && b.Y1 <= 1 && b.X1-b.X0 > 0.005 && b.Y1-b.Y0 > 0.005
}

func clampBox(v []float64) (Box, bool) {
	if len(v) != 4 {
		return Box{}, false
	}
	for i := range v {
		v[i] = max(0, min(1, v[i]))
	}
	b := Box{min(v[0], v[2]), min(v[1], v[3]), max(v[0], v[2]), max(v[1], v[3])}
	return b, b.valid()
}

func encodeJPEG(m image.Image) ([]byte, error) {
	var buf bytes.Buffer
	err := jpeg.Encode(&buf, m, &jpeg.Options{Quality: 85})
	return buf.Bytes(), err
}

// fit returns src scaled down to fit w × h, averaging the pixels it merges.
func fit(src image.Image, w, h int) *image.RGBA {
	b := src.Bounds()
	scale := min(1, float64(w)/float64(b.Dx()), float64(h)/float64(b.Dy()))
	dw, dh := max(1, int(float64(b.Dx())*scale)), max(1, int(float64(b.Dy())*scale))
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := range dh {
		y0, y1 := b.Min.Y+y*b.Dy()/dh, b.Min.Y+max((y+1)*b.Dy()/dh, y*b.Dy()/dh+1)
		for x := range dw {
			x0, x1 := b.Min.X+x*b.Dx()/dw, b.Min.X+max((x+1)*b.Dx()/dw, x*b.Dx()/dw+1)
			var r, g, bl, n uint32
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					cr, cg, cb, _ := src.At(sx, sy).RGBA()
					r, g, bl, n = r+cr>>8, g+cg>>8, bl+cb>>8, n+1
				}
			}
			dst.SetRGBA(x, y, color.RGBA{uint8(r / n), uint8(g / n), uint8(bl / n), 255})
		}
	}
	return dst
}

// crop cuts one sock out of the photo, with a little room around it.
func crop(photo image.Image, b Box) ([]byte, error) {
	full := photo.Bounds()
	w, h := float64(full.Dx()), float64(full.Dy())
	pad := 0.01 * max(w, h)
	r := image.Rect(int(b.X0*w-pad), int(b.Y0*h-pad), int(b.X1*w+pad), int(b.Y1*h+pad)).Add(full.Min).Intersect(full)
	cut := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(cut, cut.Bounds(), photo, r.Min, draw.Src)
	return encodeJPEG(fit(cut, cropSide, cropSide))
}

// digits are 3 × 5 dots each, row by row.
var digits = [10]string{
	"111101101101111", "010110010010111", "111001111100111", "111001111001111", "101101111001001",
	"111100111001111", "111100111101111", "111001001001001", "111101111101111", "111101111001111",
}

func drawNumber(dst draw.Image, at image.Point, n int) {
	const dot = 7
	text := []int{}
	for ; n > 0; n /= 10 {
		text = append([]int{n % 10}, text...)
	}
	for i, d := range text {
		for j, on := range digits[d] {
			if on == '1' {
				p := at.Add(image.Pt((i*4+j%3)*dot, j/3*dot))
				draw.Draw(dst, image.Rectangle{p, p.Add(image.Pt(dot, dot))}, image.Black, image.Point{}, draw.Src)
			}
		}
	}
}

// sheets lays the stored socks out with numbers, starting at 1.
func sheets(crops []image.Image) ([][]byte, error) {
	var out [][]byte
	per := sheetCols * sheetRows
	for start := 0; start < len(crops); start += per {
		part := crops[start:min(start+per, len(crops))]
		rows := (len(part) + sheetCols - 1) / sheetCols
		sheet := image.NewRGBA(image.Rect(0, 0, sheetCols*cellW, rows*cellH))
		draw.Draw(sheet, sheet.Bounds(), image.White, image.Point{}, draw.Src)
		for i, c := range part {
			cell := image.Pt(i%sheetCols*cellW, i/sheetCols*cellH)
			drawNumber(sheet, cell.Add(image.Pt(8, 8)), start+i+1)
			small := fit(c, cellW-10, cellH-labelH-10)
			at := cell.Add(image.Pt((cellW-small.Bounds().Dx())/2, labelH))
			draw.Draw(sheet, image.Rectangle{at, at.Add(small.Bounds().Size())}, small, image.Point{}, draw.Src)
		}
		raw, err := encodeJPEG(sheet)
		if err != nil {
			return nil, err
		}
		out = append(out, raw)
	}
	return out, nil
}
