package utils

import (
	"embed"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"strings"
	"sync"

	"github.com/disintegration/imaging"
	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

// ImageOptions is shared between the live layer and the full resolution export.
// Fields uses the EXIF JSON keys plus "gps"; a non-nil Info is a draft.
type ImageOptions struct {
	Mode   string    `json:"mode"`
	Dark   bool      `json:"dark"`
	Fields []string  `json:"fields"`
	Place  string    `json:"place"`
	Info   *EXIFInfo `json:"info"`

	// Compatibility with clients of the original ImagePreview and ImageSave ABI.
	ShowLogo         bool `json:"showLogo"`
	ShowF            bool `json:"showF"`
	ShowExposureTime bool `json:"showExposureTime"`
	ShowISO          bool `json:"showISO"`
	ShowFocal        bool `json:"showFocal"`
	ShowLenModel     bool `json:"showLenModel"`
}

//go:embed assets/*.png
var logos embed.FS
var logoCache sync.Map

func brandLogo(makeName string) image.Image {
	lower := strings.ToLower(makeName)
	if strings.Contains(lower, "om digital") {
		lower = "olympus"
	}
	for _, name := range []string{"nikon", "sony", "apple", "canon", "panasonic", "leica", "fujifilm",
		"xiaomi", "huawei", "oppo", "vivo", "oneplus", "honor", "google", "samsung", "olympus", "hasselblad"} {
		if !strings.Contains(lower, name) {
			continue
		}
		if cached, ok := logoCache.Load(name); ok {
			return cached.(image.Image)
		}
		file, err := logos.Open("assets/" + name + ".png")
		if err != nil {
			break
		}
		defer file.Close()
		img, err := png.Decode(file)
		if err != nil {
			break
		}
		if img.Bounds().Dx() > 1400 {
			img = imaging.Resize(img, 1400, 0, imaging.Linear)
		}
		logoCache.Store(name, img)
		return img
	}
	return nil
}

func coordinate(value float64, negative, positive string) string {
	dir := positive
	if value < 0 {
		dir = negative
	}
	return fmt.Sprintf("%.4f° %s", math.Abs(value), dir)
}

type caption struct {
	logo        image.Image
	left, right []string
}

func (o ImageOptions) caption(info EXIFInfo) caption {
	selected := map[string]bool{}
	if o.Fields == nil {
		selected = map[string]bool{"camModel": true, "captureTime": true, "camMake": o.ShowLogo,
			"lenModel": o.ShowLenModel, "fNum": o.ShowF, "exposureTime": o.ShowExposureTime, "iso": o.ShowISO, "focal": o.ShowFocal}
	} else {
		for _, field := range o.Fields {
			selected[field] = true
		}
	}
	var c caption
	add := func(dst *[]string, key, value, format string) {
		value = strings.Join(strings.Fields(value), " ")
		if selected[key] && value != "" {
			*dst = append(*dst, fmt.Sprintf(format, value))
		}
	}
	if selected["camMake"] {
		c.logo = brandLogo(info.CamMake)
		if c.logo == nil {
			add(&c.left, "camMake", info.CamMake, "%s")
		}
	}
	add(&c.left, "camModel", info.CamModel, "%s")
	add(&c.left, "lenModel", info.LenModel, "%s")
	var exposure []string
	add(&exposure, "focal", info.Focal, "%smm")
	add(&exposure, "fNum", info.Fnum, "f/%s")
	add(&exposure, "exposureTime", info.ExposureTime, "%ss")
	add(&exposure, "iso", info.Iso, "ISO %s")
	if len(exposure) > 0 {
		c.right = append(c.right, strings.Join(exposure, "    "))
	}
	taken := info.CaptureTime
	if len(taken) >= 10 && (taken[4] == ':' || taken[4] == '-') && taken[7] == taken[4] {
		taken = taken[:4] + "." + taken[5:7] + "." + taken[8:]
	}
	add(&c.right, "captureTime", taken, "%s")
	if selected["gps"] && info.Latitude != nil && info.Longitude != nil {
		place := strings.TrimSpace(o.Place)
		if place == "" {
			place = coordinate(*info.Latitude, "S", "N") + "    " + coordinate(*info.Longitude, "W", "E")
		}
		add(&c.right, "gps", place, "%s")
	}
	return c
}

// Lay out at a fixed design width. Glyph measurements and line breaks are
// independent of the preview resolution. Empty groups never reserve space.
const designWidth = 1600

type line struct {
	text        string
	size, width float64
	bold        bool
}

func textLines(fonts *typefaces, values []string, maxWidth float64) []line {
	var lines []line
	for i, s := range values {
		size := 29.0
		if i == 0 {
			size = 39
		}
		face := fonts.face(size, i == 0)
		measure := func(s string) float64 { return float64(font.MeasureString(face, s)) / 64 }
		w := measure(s)
		// Slightly condense longer lines, wrap at words/CJK boundaries and
		// ellipsize only exceptionally long, untrusted camera metadata.
		scale := min(1.0, maxWidth/max(w, 1))
		if scale < 0.82 {
			scale = 0.82
			tail := []rune(s)
			for j := 0; j < 2 && len(tail) > 0; j++ {
				n, last := 0, 0
				for n < len(tail) && measure(string(tail[:n+1]))*scale <= maxWidth {
					if tail[n] == ' ' {
						last = n
					}
					n++
				}
				if n < len(tail) && j == 0 && last > n/2 {
					n = last
				}
				head := strings.TrimSpace(string(tail[:n]))
				if j == 1 && n < len(tail) {
					for n > 0 && measure(string(tail[:n])+"…")*scale > maxWidth {
						n--
					}
					head = strings.TrimSpace(string(tail[:n])) + "…"
				}
				if head != "" {
					lines = append(lines, line{head, size * scale, measure(head) * scale, i == 0})
				}
				tail = []rune(strings.TrimSpace(string(tail[n:])))
			}
		} else {
			lines = append(lines, line{s, size * scale, w * scale, i == 0})
		}
		face.Close()
	}
	return lines
}

func lineBounds(lines []line) (w, h float64) {
	for _, l := range lines {
		w = max(w, l.width)
		h += l.size * 1.38
	}
	return
}

const captionMargin = 56.0

type captionLayout struct {
	left, right        []line
	logoW, logoH, lead float64
}

func (l captionLayout) rows() int {
	return max(len(l.left), len(l.right))
}

func (l captionLayout) imbalance() int {
	return l.rows() - min(len(l.left), len(l.right))
}

// Preserve the primary headings and centered single groups. Try moving a
// secondary line only when the actual wrapped columns are visibly uneven.
func (c caption) layout(faces *typefaces) captionLayout {
	initial := c.columns(faces)
	if initial.imbalance() < 2 {
		return initial
	}
	switch {
	case len(initial.right) > len(initial.left) && len(c.right) >= 2 && (len(c.left) > 0 || c.logo != nil):
		// With exposure, time and location, put time under the camera.
		c.left = append(c.left, c.right[1])
		c.right = append([]string{c.right[0]}, c.right[2:]...)
	case len(initial.left) > len(initial.right) && len(c.left) >= 2 && len(c.right) > 0:
		// Keep a text-only brand with its model and move the lens.
		last := len(c.left) - 1
		c.right = append(c.right, c.left[last])
		c.left = c.left[:last]
	default:
		return initial
	}
	candidate := c.columns(faces)
	if candidate.rows() < initial.rows() && candidate.imbalance() < initial.imbalance() {
		return candidate
	}
	return initial
}

func (c caption) columns(faces *typefaces) captionLayout {
	const gap = 32.0
	var logoW, logoH, lead float64
	const available = designWidth - 2*captionMargin
	if c.logo != nil {
		ratio := float64(c.logo.Bounds().Dx()) / float64(c.logo.Bounds().Dy())
		logoH = min(88.0, 225.0/ratio)
		logoW = logoH * ratio
		lead = logoW
		if len(c.left) > 0 {
			lead += gap
		}
	}
	leftMax, rightMax := available-lead, available
	if len(c.right) > 0 && (lead > 0 || len(c.left) > 0) {
		if len(c.left) == 0 {
			rightMax -= lead + gap
		} else {
			leftMax = (available - lead - gap) * 0.50
			rightMax = available - lead - gap - leftMax
			// Let a short group cede its unused space to the other column.
			naturalLeft, _ := lineBounds(textLines(faces, c.left, available))
			naturalRight, _ := lineBounds(textLines(faces, c.right, available))
			if naturalLeft < leftMax {
				rightMax += leftMax - naturalLeft
			} else if naturalRight < rightMax {
				leftMax += rightMax - naturalRight
			}
		}
	}
	left := textLines(faces, c.left, leftMax)
	right := textLines(faces, c.right, rightMax)
	return captionLayout{left, right, logoW, logoH, lead}
}

func WatermarkLayer(width, height int, info EXIFInfo, o ImageOptions) (*image.NRGBA, error) {
	if width < 1 || height < 1 || width > 65535 {
		return nil, errors.New("invalid image dimensions")
	}
	if o.Mode != "" && o.Mode != "bar" && o.Mode != "overlay" {
		return nil, errors.New("invalid watermark mode")
	}
	c := o.caption(info)
	if len(c.left)+len(c.right) == 0 && c.logo == nil {
		return nil, errors.New("no selected EXIF values")
	}
	faces, err := fontSet()
	if err != nil {
		return nil, err
	}
	overlay := o.Mode == "overlay"
	layout := c.layout(faces)
	left, right := layout.left, layout.right
	logoW, logoH, lead := layout.logoW, layout.logoH, layout.lead
	lw, lh := lineBounds(left)
	_, rh := lineBounds(right)
	content := max(logoH, lh, rh)
	band := content + 64
	if overlay {
		band += 86
	}
	scale := float64(width) / designWidth
	if overlay {
		scale = min(scale, float64(height)/band)
	}
	px := func(v float64) int { return int(math.Round(v * scale)) }
	h := max(1, px(band))
	if int64(h)*int64(width) > 48_000_000 {
		return nil, errors.New("watermark too large")
	}
	dst := image.NewNRGBA(image.Rect(0, 0, width, h))
	fg, sub, bg := color.NRGBA{22, 24, 27, 255}, color.NRGBA{95, 99, 106, 255}, color.White
	if o.Dark || overlay {
		fg, sub, bg = color.NRGBA{255, 255, 255, 255}, color.NRGBA{201, 205, 211, 255}, color.Black
	}
	if overlay {
		sub = color.NRGBA{246, 246, 246, 255}
		for y := 0; y < h; y++ {
			t := min(1.0, float64(y)/float64(h)*band/116)
			a := uint8(172*t*t*(3-2*t) + 32*float64(y)/float64(h))
			draw.Draw(dst, image.Rect(0, y, width, y+1), image.NewUniform(color.NRGBA{A: a}), image.Point{}, draw.Src)
		}
	} else {
		draw.Draw(dst, dst.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	}
	centerY := band - 32 - content/2
	origin := (width - px(designWidth)) / 2
	x0 := origin + px(captionMargin)
	if len(right) == 0 {
		x0 = (width - px(lead+lw)) / 2
	}
	if c.logo != nil {
		rect := image.Rect(x0, px(centerY-logoH/2), x0+max(1, px(logoW)), px(centerY+logoH/2))
		// Lift dark logo pixels on dark backgrounds while retaining brand colours.
		scaled := image.NewNRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
		xdraw.CatmullRom.Scale(scaled, scaled.Bounds(), c.logo, c.logo.Bounds(), draw.Src, nil)
		if o.Dark || overlay {
			for i := 0; i < len(scaled.Pix); i += 4 {
				p := scaled.Pix[i : i+4]
				if max(p[0], p[1], p[2]) < 105 {
					p[0], p[1], p[2] = 255, 255, 255
				}
			}
		}
		draw.Draw(dst, rect, scaled, image.Point{}, draw.Over)
	}
	drawGroup := func(lines []line, groupH float64, isRight bool) {
		y := centerY - groupH/2
		for _, l := range lines {
			face := faces.face(max(1.0, l.size*scale), l.bold)
			x := x0 + px(lead)
			if isRight {
				x = width - origin - px(captionMargin+l.width)
				if len(left) == 0 && lead == 0 {
					x = (width - px(l.width)) / 2
				}
			} else if len(right) == 0 && lead == 0 {
				x = (width - px(l.width)) / 2
			}
			metrics := face.Metrics()
			baseline := px(y+l.size*0.69) + (metrics.Ascent-metrics.Descent).Round()/2
			ink := fg
			if !l.bold {
				ink = sub
			}
			d := font.Drawer{Dst: dst, Face: face, Dot: fixed.P(x, baseline)}
			if overlay {
				d.Src = image.NewUniform(color.NRGBA{A: 190})
				d.Dot.Y += fixed.I(max(1, px(2)))
				d.DrawString(l.text)
			}
			d.Src = image.NewUniform(ink)
			d.Dot = fixed.P(x, baseline)
			d.DrawString(l.text)
			face.Close()
			y += l.size * 1.38
		}
	}
	drawGroup(left, lh, false)
	drawGroup(right, rh, true)
	return dst, nil
}

func Render(path string, options ImageOptions, maxDim int) (*image.NRGBA, error) {
	info, err := GetEXIF(path)
	if err != nil {
		return nil, err
	}
	img, err := imaging.Open(path)
	if err != nil {
		return nil, err
	}
	img = OrientImage(img, info.Orientation)
	if maxDim > 0 && max(img.Bounds().Dx(), img.Bounds().Dy()) > maxDim {
		img = imaging.Fit(img, maxDim, maxDim, imaging.Lanczos)
	}
	if options.Info != nil {
		info = *options.Info
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	layer, err := WatermarkLayer(w, h, info, options)
	if err != nil {
		return nil, err
	}
	if options.Mode != "overlay" {
		h += layer.Bounds().Dy()
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, img.Bounds(), img, image.Point{}, draw.Src)
	draw.Draw(dst, image.Rect(0, h-layer.Bounds().Dy(), w, h), layer, image.Point{}, draw.Over)
	return dst, nil
}
