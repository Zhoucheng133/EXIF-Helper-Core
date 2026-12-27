package utils

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/disintegration/imaging"
	xdraw "golang.org/x/image/draw"
)

func watermarkInfo() EXIFInfo {
	lat, lng := -33.85678, 151.21534
	return EXIFInfo{
		CamMake: "Independent Optics", CamModel: "Camera X", LenModel: "Prime Lens",
		Focal: "35", Fnum: "1.4", ExposureTime: "1/250", Iso: "320",
		CaptureTime: "2026:10:09 12:34:56", Latitude: &lat, Longitude: &lng,
	}
}

func mustLayer(t *testing.T, width, height int, info EXIFInfo, opts ImageOptions) *image.NRGBA {
	t.Helper()
	img, err := WatermarkLayer(width, height, info, opts)
	if err != nil {
		t.Fatalf("render %s %v: %v", opts.Mode, opts.Fields, err)
	}
	if img.Bounds().Dx() != width || img.Bounds().Dy() == 0 || (opts.Mode == "overlay" && img.Bounds().Dy() > height) {
		t.Fatalf("invalid layer bounds %v for %dx%d", img.Bounds(), width, height)
	}
	return img
}

func TestWatermarkAllFieldCombinations(t *testing.T) {
	info := watermarkInfo()
	fields := []string{"camMake", "camModel", "lenModel", "focal", "fNum", "exposureTime", "iso", "captureTime", "gps"}
	values := []string{"Independent Optics", "Camera X", "Prime Lens", "35mm", "f/1.4", "1/250s", "ISO 320", "2026.10.09 12:34:56", "33.8568° S 151.2153° E"}
	for mask := 0; mask < 1<<len(fields); mask++ {
		opts := ImageOptions{Mode: "bar", Fields: []string{}}
		var want []string
		for i, key := range fields {
			if mask&(1<<i) != 0 {
				opts.Fields = append(opts.Fields, key)
				want = append(want, values[i])
			}
		}
		// The sequence of UI taps should not change the visual reading order.
		slices.Reverse(opts.Fields)
		c := opts.caption(info)
		got := strings.Fields(strings.Join(append(c.left, c.right...), " "))
		if c.logo != nil || !slices.Equal(got, strings.Fields(strings.Join(want, " "))) {
			t.Fatalf("selection %v: got %q, want %q", opts.Fields, got, want)
		}
		if mask == 0 {
			if _, err := WatermarkLayer(480, 320, info, opts); err == nil {
				t.Fatal("empty selection must not export a blank strip")
			}
			continue
		}
		mustLayer(t, 480, 320, info, opts)
		opts.Dark = true
		mustLayer(t, 480, 320, info, opts)
		opts.Mode = "overlay"
		mustLayer(t, 480, 320, info, opts)
	}
}

func TestWatermarkMissingData(t *testing.T) {
	info := EXIFInfo{CamModel: "  Camera\n X ", LenModel: " ", Iso: "400", Latitude: new(float64)}
	opts := ImageOptions{
		Fields: []string{"camMake", "camModel", "lenModel", "focal", "fNum", "exposureTime", "iso", "iso", "captureTime", "gps", "unknown"},
		Place:  "Previous location",
	}
	c := opts.caption(info)
	if c.logo != nil || !slices.Equal(c.left, []string{"Camera X"}) || !slices.Equal(c.right, []string{"ISO 400"}) {
		t.Fatalf("missing fields or stale location shown: %+v", c)
	}
	if _, err := WatermarkLayer(480, 320, EXIFInfo{}, opts); err == nil {
		t.Fatal("empty metadata should fail")
	}
	// Only omitted fields enable legacy camera and timestamp defaults.
	legacy := ImageOptions{ShowISO: true}.caption(watermarkInfo())
	if !slices.Equal(legacy.left, []string{"Camera X"}) || !slices.Equal(legacy.right, []string{"ISO 320", "2026.10.09 12:34:56"}) {
		t.Fatalf("unexpected legacy caption: %+v", legacy)
	}
}

func TestWatermarkCaptureTime(t *testing.T) {
	opts := ImageOptions{Fields: []string{"captureTime"}}
	for _, stamp := range []string{"2026:01:02 15:04:05", "2026-01-02 15:04:05"} {
		c := opts.caption(EXIFInfo{CaptureTime: stamp})
		if !slices.Equal(c.right, []string{"2026.01.02 15:04:05"}) {
			t.Errorf("incorrect date or clock separators for %q: %v", stamp, c.right)
		}
	}
}

func TestWatermarkLocation(t *testing.T) {
	for _, test := range []struct {
		lat, lng    float64
		place, want string
	}{
		{0, 0, "", "0.0000° N 0.0000° E"},
		{37.77492, -122.41944, " ", "37.7749° N 122.4194° W"},
		{-90, -180, "", "90.0000° S 180.0000° W"},
		{31.2, 121.5, " 上海市\n 黄浦区 ", "上海市 黄浦区"},
	} {
		info := EXIFInfo{Latitude: &test.lat, Longitude: &test.lng}
		opts := ImageOptions{Fields: []string{"gps"}, Place: test.place}
		if c := opts.caption(info); len(c.left) != 0 || !slices.Equal(c.right, []string{test.want}) {
			t.Errorf("location = %v, want %q", c, test.want)
		}
	}
}

func TestWatermarkPlaceGlyphs(t *testing.T) {
	// Standalone checkouts of the Go module do not include the host's CJK faces.
	dir := filepath.Join("..", "..", "fonts")
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		t.Skip("Flutter fonts not present")
	}
	regular := metadataBytes(t, filepath.Join(dir, "PuHuiTi-3-55-Regular.ttf"))
	bold := metadataBytes(t, filepath.Join(dir, "PuHuiTi-3-85-Bold.ttf"))
	previous, err := fontSet()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		fonts.Lock()
		fonts.current = previous
		fonts.Unlock()
	})
	if err := RegisterFonts(regular, bold); err != nil {
		t.Fatal(err)
	}
	// Equal-length place names must not collapse to identical missing glyphs.
	for _, fields := range [][]string{{"gps"}, {"captureTime", "gps"}} {
		opts := ImageOptions{Fields: fields, Place: "上海"}
		a := mustLayer(t, 800, 600, watermarkInfo(), opts)
		opts.Place = "苏州"
		b := mustLayer(t, 800, 600, watermarkInfo(), opts)
		if bytes.Equal(a.Pix, b.Pix) {
			t.Fatalf("Chinese place names rendered identically for %v", fields)
		}
	}
}

func TestWatermarkBrands(t *testing.T) {
	opts := ImageOptions{Fields: []string{"camMake"}}
	for _, makeName := range []string{
		"NIKON CORPORATION", "Sony", "Apple", "Canon", "Panasonic", "Leica Camera AG",
		"FUJIFILM", "Xiaomi", "Huawei", "OPPO", "vivo", "OnePlus", "Honor", "Google",
		"Samsung", "Olympus", "OM Digital Solutions", "Hasselblad",
	} {
		info := EXIFInfo{CamMake: makeName}
		if c := opts.caption(info); c.logo == nil || c.logo.Bounds().Empty() || len(c.left)+len(c.right) != 0 {
			t.Errorf("missing or duplicated logo: %s", makeName)
		}
	}
}

func TestLogoVariants(t *testing.T) {
	for _, name := range []string{"apple", "fujifilm", "hasselblad", "honor", "panasonic", "sony", "nikon"} {
		original := loadLogo(name)
		light := loadLogo(name + "_light")
		if name == "nikon" {
			light = original
		}
		if original == nil || light == nil {
			t.Fatalf("missing logo for %s", name)
		}
		for _, opts := range []ImageOptions{{Dark: true}, {Mode: "bar"}, {Mode: "overlay"}} {
			opts.Fields = []string{"camMake"}
			want := original
			if opts.Dark || opts.Mode == "overlay" {
				want = light
			}
			if opts.caption(EXIFInfo{CamMake: name}).logo != want {
				t.Errorf("wrong logo for %s with %+v", name, opts)
			}
		}
	}
}

func TestNikonLogoKeepsOriginalColors(t *testing.T) {
	info := EXIFInfo{CamMake: "Nikon"}
	logo := brandLogo(info.CamMake, false)
	for _, opts := range []ImageOptions{{Mode: "bar"}, {Mode: "bar", Dark: true}, {Mode: "overlay"}} {
		opts.Fields = []string{"camMake"}
		layer := mustLayer(t, designWidth, 1000, info, opts)
		// Nikon's opaque logo has black lettering on a yellow background.
		want := image.NewNRGBA(image.Rect(0, 0, 88, 88))
		xdraw.CatmullRom.Scale(want, want.Bounds(), logo, logo.Bounds(), draw.Src, nil)
		start := image.Pt((designWidth-88)/2, layer.Bounds().Dy()-32-88)
		for y := 0; y < 88; y++ {
			for x := 0; x < 88; x++ {
				if layer.NRGBAAt(start.X+x, start.Y+y) != want.NRGBAAt(x, y) {
					t.Fatalf("logo recolored at %d,%d: %+v", x, y, opts)
				}
			}
		}
	}
}

func TestWatermarkStyles(t *testing.T) {
	info := watermarkInfo()
	info.CamMake = "Apple"
	for _, test := range []struct {
		mode string
		dark bool
		bg   color.NRGBA
	}{
		{"bar", false, color.NRGBA{255, 255, 255, 255}},
		{"bar", true, color.NRGBA{A: 255}},
		{"overlay", false, color.NRGBA{}},
	} {
		for _, fields := range [][]string{{"camMake"}, {"camModel"}, {"iso"}, {"camMake", "camModel", "lenModel", "iso", "captureTime", "gps"}} {
			opts := ImageOptions{Mode: test.mode, Dark: test.dark, Fields: fields}
			img := mustLayer(t, 800, 600, info, opts)
			h := img.Bounds().Dy()
			if got := img.NRGBAAt(0, 0); got != test.bg {
				t.Fatalf("%+v: background %v, want %v", opts, got, test.bg)
			}
			// Check visible ink independently of the overlay's black gradient.
			ink := image.Rectangle{}
			for y := 0; y < h; y++ {
				bg := img.NRGBAAt(0, y)
				if opts.Mode == "bar" && bg != test.bg {
					t.Fatalf("uneven bar: %+v", opts)
				}
				if opts.Mode == "overlay" && y > 0 && bg.A < img.NRGBAAt(0, y-1).A {
					t.Fatal("overlay should fade smoothly from top to bottom")
				}
				for x := 0; x < img.Bounds().Dx(); x++ {
					p := img.NRGBAAt(x, y)
					if (test.bg.R == 255 && p.R < 100) || (test.bg.R == 0 && p.R > 160 && p.A > 160) {
						ink = ink.Union(image.Rect(x, y, x+1, y+1))
					}
				}
			}
			if ink.Empty() || !ink.In(img.Bounds().Inset(5)) {
				t.Fatalf("%+v: invisible or clipped ink %v within %v", opts, ink, img.Bounds())
			}
			if len(fields) == 1 && math.Abs(float64(ink.Min.X+ink.Max.X-800)) > 20 {
				t.Fatalf("single field %v is off center: %v", fields, ink)
			}
			if a := img.NRGBAAt(0, h-1).A; opts.Mode == "overlay" && (a < 120 || a == 255) {
				t.Fatalf("overlay opacity = %d", a)
			}
		}
	}
}

func TestWatermarkTypography(t *testing.T) {
	faces, err := fontSet()
	if err != nil {
		t.Fatal(err)
	}
	short := textLines(faces, []string{"Camera", "Lens"}, 350)
	if len(short) != 2 || !short[0].bold || short[1].bold || short[0].size <= short[1].size {
		t.Fatalf("lost typographic hierarchy: %+v", short)
	}
	for _, value := range []string{strings.Repeat("Long lens name ", 100), strings.Repeat("杭州西湖", 100)} {
		lines := textLines(faces, []string{value}, 350)
		if len(lines) != 2 || !strings.HasSuffix(lines[1].text, "…") {
			t.Fatalf("unexpected wrapping: %+v", lines)
		}
		for _, l := range lines {
			if !utf8.ValidString(l.text) || l.width > 350 || l.size >= short[0].size || l.size < short[0].size*0.8 {
				t.Fatalf("invalid truncated line: %+v", l)
			}
		}
	}
	info := watermarkInfo()
	info.CamMake = "SONY"
	info.LenModel = strings.Repeat("Lens model ", 500)
	for _, mode := range []string{"bar", "overlay"} {
		opts := ImageOptions{Mode: mode, Fields: []string{"camMake", "camModel", "lenModel", "gps", "captureTime"}, Place: strings.Repeat("杭州西湖", 100)}
		preview := mustLayer(t, 800, 600, info, opts)
		full := mustLayer(t, 1600, 1200, info, opts)
		if math.Abs(float64(full.Bounds().Dy()-2*preview.Bounds().Dy())) > 1 {
			t.Fatal("preview should preserve the export's layout proportions")
		}
		mustLayer(t, 1600, 100, info, opts)
	}
}

func TestWatermarkInvalidRequests(t *testing.T) {
	for _, test := range []struct {
		width, height int
		mode          string
	}{
		{0, 100, "bar"}, {100, -1, "overlay"}, {65536, 100, "bar"}, {65535, 100, "bar"}, {800, 600, "invalid"},
	} {
		if _, err := WatermarkLayer(test.width, test.height, watermarkInfo(), ImageOptions{Mode: test.mode, Fields: []string{"iso"}}); err == nil {
			t.Errorf("accepted invalid request %+v", test)
		}
	}
}

func TestWatermarkRenderOrientationAndDraft(t *testing.T) {
	dir := t.TempDir()
	source := metadataFixture(t, dir, "png")
	for i, white := range []image.Point{{10, 10}, {69, 10}, {69, 39}, {10, 39}, {10, 10}, {39, 10}, {39, 69}, {10, 69}} {
		path := filepath.Join(dir, "rotated.png")
		if err := EditEXIF(source, path, fmt.Sprintf(`{"orientation":"%d"}`, i+1)); err != nil {
			t.Fatal(err)
		}
		draft := EXIFInfo{CamModel: "Camera X"}
		opts := ImageOptions{Fields: []string{"camModel"}, Info: &draft}
		w, h := 80, 50
		if i >= 4 {
			w, h = h, w
		}
		bar, err := Render(path, opts, 0)
		if err != nil {
			t.Fatal(err)
		}
		layer := mustLayer(t, w, h, draft, opts)
		if bar.Bounds().Size() != image.Pt(w, h+layer.Bounds().Dy()) || bar.NRGBAAt(white.X, white.Y).R != 255 || !bytes.Equal(bar.Pix[h*bar.Stride:], layer.Pix) {
			t.Fatalf("incorrect orientation, bar position or draft for EXIF orientation %d", i+1)
		}
		opts.Mode = "overlay"
		overlay, err := Render(path, opts, 0)
		if err != nil {
			t.Fatal(err)
		}
		if overlay.Bounds().Size() != image.Pt(w, h) || !bytes.Equal(bar.Pix[:w*4], overlay.Pix[:w*4]) {
			t.Fatalf("overlay changed the frame or its top row for orientation %d", i+1)
		}
	}
	// Verify an actual on-photo blend and preview fit against a plain white photo.
	if err := imaging.Save(imaging.New(960, 640, color.White), source); err != nil {
		t.Fatal(err)
	}
	opts := ImageOptions{Mode: "overlay", Fields: []string{"iso"}, Info: &EXIFInfo{Iso: "100"}}
	preview, err := Render(source, opts, 480)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Bounds().Size() != image.Pt(480, 320) || preview.NRGBAAt(0, 0).R != 255 || preview.NRGBAAt(0, 319).R >= 150 {
		t.Fatal("missing gradient or unexpected preview dimensions")
	}
}

func TestWatermarkBalancedColumns(t *testing.T) {
	faces, err := fontSet()
	if err != nil {
		t.Fatal(err)
	}
	const date = "2026.10.09 12:34:56"
	for _, tc := range []struct {
		name, makeName      string
		fields, left, right []string
	}{
		{"camera with logo", "Leica", []string{"camMake", "camModel", "iso", "captureTime", "gps"},
			[]string{"Camera X", date}, []string{"ISO 320", "Sydney"}},
		{"camera only", "", []string{"camModel", "iso", "captureTime", "gps"},
			[]string{"Camera X", date}, []string{"ISO 320", "Sydney"}},
		{"logo only on left", "Sony", []string{"camMake", "iso", "captureTime", "gps"},
			[]string{date}, []string{"ISO 320", "Sydney"}},
		{"text brand", "Studio", []string{"camMake", "camModel", "lenModel", "focal"},
			[]string{"Studio", "Camera X"}, []string{"35mm", "Prime Lens"}},
		{"already balanced", "", []string{"camModel", "lenModel", "iso", "captureTime"},
			[]string{"Camera X", "Prime Lens"}, []string{"ISO 320", date}},
		{"single centered group", "", []string{"iso", "captureTime", "gps"},
			nil, []string{"ISO 320", date, "Sydney"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := watermarkInfo()
			info.CamMake = tc.makeName
			opts := ImageOptions{Fields: tc.fields, Place: "Sydney"}
			layout := opts.caption(info).layout(faces)
			check := func(lines []line, want []string) {
				t.Helper()
				if len(lines) != len(want) {
					t.Fatalf("got %+v, want %v", lines, want)
				}
				for i, l := range lines {
					if l.text != want[i] || l.bold != (i == 0) {
						t.Fatalf("got %+v, want %v", lines, want)
					}
				}
			}
			check(layout.left, tc.left)
			check(layout.right, tc.right)
		})
	}
}

func TestWatermarkBalanceRespectsWrapping(t *testing.T) {
	faces, err := fontSet()
	if err != nil {
		t.Fatal(err)
	}
	// A long name already occupies two rows. Moving the timestamp would
	// merely move the taller column to the other side.
	c := caption{
		left:  []string{strings.Repeat("Camera ", 30)},
		right: []string{"35mm", "2026.10.09 12:34:56", "Sydney"},
	}
	got := c.layout(faces)
	if len(got.left) != 2 || len(got.right) != 3 || got.right[1].text != c.right[1] {
		t.Fatalf("wrapped model should keep its own column: %+v", got)
	}
}
