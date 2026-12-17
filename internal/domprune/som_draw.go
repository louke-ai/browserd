package domprune

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	_ "image/png"
	"math"
	"strconv"
	"strings"
)

// VisualMark represents a single visible, interactive element annotated on a Set-of-Mark (SoM) screenshot.
type VisualMark struct {
	ID            int     `json:"id"`
	Tag           string  `json:"tag"`
	Role          string  `json:"role,omitempty"`
	Text          string  `json:"text,omitempty"`
	Placeholder   string  `json:"placeholder,omitempty"`
	Selector      string  `json:"selector,omitempty"`
	Frame         string  `json:"frame,omitempty"`
	Checked       bool    `json:"checked,omitempty"`
	Disabled      bool    `json:"disabled,omitempty"`
	InModal       bool    `json:"in_modal,omitempty"`
	X             float64 `json:"x"`
	Y             float64 `json:"y"`
	W             float64 `json:"w"`
	H             float64 `json:"h"`
	BackendNodeID int64   `json:"backend_node_id,omitempty"`
}

// High-contrast palette for Set-of-Mark bounding boxes and badges.
var somPalette = []color.RGBA{
	{R: 220, G: 38, B: 38, A: 255},  // Red
	{R: 37, G: 99, B: 235, A: 255},  // Blue
	{R: 22, G: 163, B: 74, A: 255},  // Green
	{R: 234, G: 88, B: 12, A: 255},  // Orange
	{R: 147, G: 51, B: 234, A: 255}, // Purple
	{R: 13, G: 148, B: 136, A: 255}, // Teal
	{R: 219, G: 39, B: 119, A: 255}, // Magenta
	{R: 180, G: 83, B: 9, A: 255},   // Amber
}

// 5x7 bitmap font for digits '0'-'9' (each uint8 row uses lower 5 bits, MSB on left).
var digitFont5x7 = [10][7]uint8{
	{0x0E, 0x11, 0x13, 0x15, 0x19, 0x11, 0x0E}, // 0
	{0x04, 0x0C, 0x04, 0x04, 0x04, 0x04, 0x0E}, // 1
	{0x0E, 0x11, 0x01, 0x02, 0x04, 0x08, 0x1F}, // 2
	{0x1F, 0x02, 0x04, 0x02, 0x01, 0x11, 0x0E}, // 3
	{0x02, 0x06, 0x0A, 0x12, 0x1F, 0x02, 0x02}, // 4
	{0x1F, 0x10, 0x1E, 0x01, 0x01, 0x11, 0x0E}, // 5
	{0x06, 0x08, 0x10, 0x1E, 0x11, 0x11, 0x0E}, // 6
	{0x1F, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08}, // 7
	{0x0E, 0x11, 0x11, 0x0E, 0x11, 0x11, 0x0E}, // 8
	{0x0E, 0x11, 0x11, 0x0F, 0x01, 0x02, 0x0C}, // 9
}

// DrawMarksOnJPEG renders numbered bounding boxes and corner badges onto a base64-encoded
// JPEG or PNG screenshot using pure Go stdlib, returning a base64-encoded JPEG.
func DrawMarksOnJPEG(base64Img string, marks []VisualMark, viewportW, viewportH float64, quality int) (string, error) {
	raw := strings.TrimSpace(base64Img)
	if idx := strings.Index(raw, ","); idx > 0 && strings.HasPrefix(raw[:idx], "data:image/") {
		raw = raw[idx+1:]
	}
	imgBytes, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return "", fmt.Errorf("decode base64 screenshot: %w", err)
	}
	src, _, err := image.Decode(bytes.NewReader(imgBytes))
	if err != nil {
		return "", fmt.Errorf("decode image: %w", err)
	}

	bounds := src.Bounds()
	imgW := bounds.Dx()
	imgH := bounds.Dy()
	if imgW <= 0 || imgH <= 0 {
		return "", fmt.Errorf("invalid image dimensions %dx%d", imgW, imgH)
	}

	rgba := image.NewRGBA(image.Rect(0, 0, imgW, imgH))
	draw.Draw(rgba, rgba.Bounds(), src, bounds.Min, draw.Src)

	scaleX := 1.0
	scaleY := 1.0
	if viewportW > 0 {
		scaleX = float64(imgW) / viewportW
	}
	if viewportH > 0 {
		scaleY = float64(imgH) / viewportH
	}

	glyphScale := 2
	if imgW < 640 {
		glyphScale = 1
	}
	borderThick := 2

	for i, m := range marks {
		x0 := clampInt(int(math.Round(m.X*scaleX)), 0, imgW-1)
		y0 := clampInt(int(math.Round(m.Y*scaleY)), 0, imgH-1)
		x1 := clampInt(int(math.Round((m.X+m.W)*scaleX)), 0, imgW-1)
		y1 := clampInt(int(math.Round((m.Y+m.H)*scaleY)), 0, imgH-1)
		if x1 <= x0 || y1 <= y0 {
			continue
		}

		cIdx := i
		if m.ID > 0 {
			cIdx = m.ID - 1
		}
		col := somPalette[cIdx%len(somPalette)]

		drawRectOutline(rgba, x0, y0, x1, y1, borderThick, col)
		drawNumberBadge(rgba, x0, y0, m.ID, glyphScale, col)
	}

	if quality <= 0 || quality > 100 {
		quality = 75
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, rgba, &jpeg.Options{Quality: quality}); err != nil {
		return "", fmt.Errorf("encode annotated jpeg: %w", err)
	}
	return base64.StdEncoding.EncodeToString(out.Bytes()), nil
}

// FormatMarksIndex formats a concise textual index matching the numbered badges drawn on the screenshot.
// When an active modal/dialog is detected (any mark has InModal=true), modal controls are listed
// first under [Active Modal/Dialog Controls] so dense background pages never obscure dialog actions.
func FormatMarksIndex(marks []VisualMark) string {
	if len(marks) == 0 {
		return "(no visible interactive marks found)"
	}
	var modalMarks, bgMarks []VisualMark
	for _, m := range marks {
		if m.InModal {
			modalMarks = append(modalMarks, m)
		} else {
			bgMarks = append(bgMarks, m)
		}
	}
	var sb strings.Builder
	writeMark := func(m VisualMark) {
		label := m.Tag
		if m.Role != "" && m.Role != m.Tag {
			label = m.Role
		}
		if label == "" {
			label = "el"
		}
		sb.WriteString(fmt.Sprintf("[%d] <%s>", m.ID, label))
		if m.Text != "" {
			sb.WriteString(fmt.Sprintf(" %q", truncateRunes(m.Text, 50)))
		}
		if m.Placeholder != "" {
			sb.WriteString(fmt.Sprintf(" placeholder=%q", truncateRunes(m.Placeholder, 40)))
		}
		var states []string
		if m.InModal {
			states = append(states, "in modal")
		}
		if m.Checked {
			states = append(states, "checked")
		}
		if m.Disabled {
			states = append(states, "disabled")
		}
		if m.Frame != "" {
			states = append(states, "in iframe")
		}
		if len(states) > 0 {
			sb.WriteString(" (" + strings.Join(states, ", ") + ")")
		}
		sb.WriteByte('\n')
	}
	if len(modalMarks) > 0 {
		sb.WriteString("[Active Modal/Dialog Controls]\n")
		for _, m := range modalMarks {
			writeMark(m)
		}
		if len(bgMarks) > 0 {
			sb.WriteString("[Background Page Controls]\n")
			for _, m := range bgMarks {
				writeMark(m)
			}
		}
		return sb.String()
	}
	for _, m := range marks {
		writeMark(m)
	}
	return sb.String()
}

func drawRectOutline(img *image.RGBA, x0, y0, x1, y1, thickness int, col color.RGBA) {
	b := img.Bounds()
	for t := 0; t < thickness; t++ {
		// Top & bottom edges
		for x := x0; x <= x1; x++ {
			if y0+t < b.Max.Y {
				img.SetRGBA(x, y0+t, col)
			}
			if y1-t >= b.Min.Y {
				img.SetRGBA(x, y1-t, col)
			}
		}
		// Left & right edges
		for y := y0; y <= y1; y++ {
			if x0+t < b.Max.X {
				img.SetRGBA(x0+t, y, col)
			}
			if x1-t >= b.Min.X {
				img.SetRGBA(x1-t, y, col)
			}
		}
	}
}

func drawNumberBadge(img *image.RGBA, anchorX, anchorY, num, scale int, bg color.RGBA) {
	label := strconv.Itoa(num)
	charW := 5 * scale
	charH := 7 * scale
	gap := scale
	padX := 3 * scale
	padY := 2 * scale

	badgeW := padX*2 + len(label)*charW + (len(label)-1)*gap
	badgeH := padY*2 + charH

	b := img.Bounds()
	bx := anchorX
	by := anchorY - badgeH
	if by < b.Min.Y {
		by = anchorY
	}
	if bx+badgeW > b.Max.X {
		bx = b.Max.X - badgeW
	}
	if bx < b.Min.X {
		bx = b.Min.X
	}
	if by+badgeH > b.Max.Y {
		by = b.Max.Y - badgeH
	}
	if by < b.Min.Y {
		by = b.Min.Y
	}

	// Solid background pill with 1px white outer outline for separation
	fillRect(img, bx, by, bx+badgeW, by+badgeH, bg)

	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	curX := bx + padX
	curY := by + padY
	for _, ch := range label {
		if ch < '0' || ch > '9' {
			continue
		}
		glyph := digitFont5x7[ch-'0']
		for row := 0; row < 7; row++ {
			bits := glyph[row]
			for col := 0; col < 5; col++ {
				if (bits & (1 << uint(4-col))) != 0 {
					px := curX + col*scale
					py := curY + row*scale
					fillRect(img, px, py, px+scale, py+scale, white)
				}
			}
		}
		curX += charW + gap
	}
}

func fillRect(img *image.RGBA, x0, y0, x1, y1 int, col color.RGBA) {
	b := img.Bounds()
	x0 = clampInt(x0, b.Min.X, b.Max.X)
	y0 = clampInt(y0, b.Min.Y, b.Max.Y)
	x1 = clampInt(x1, b.Min.X, b.Max.X)
	y1 = clampInt(y1, b.Min.Y, b.Max.Y)
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			img.SetRGBA(x, y, col)
		}
	}
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func truncateRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max-1]) + "…"
}
