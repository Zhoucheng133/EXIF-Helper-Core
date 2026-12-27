package utils

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/disintegration/imaging"
)

func metadataFixture(t *testing.T, dir, ext string) string {
	t.Helper()
	path := filepath.Join(dir, "original."+ext)
	img := imaging.New(80, 50, color.Black)
	for y := 0; y < 25; y++ {
		for x := 0; x < 40; x++ {
			img.Set(x, y, color.White)
		}
	}
	if err := imaging.Save(img, path); err != nil {
		t.Fatal(err)
	}
	return path
}

func metadataBytes(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func readMetadata(t *testing.T, path string) EXIFInfo {
	t.Helper()
	info, err := GetEXIF(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func TestMetadataRoundTrip(t *testing.T) {
	for _, ext := range []string{"jpg", "png"} {
		t.Run(ext, func(t *testing.T) {
			dir := t.TempDir()
			src := metadataFixture(t, dir, ext)
			out := filepath.Join(dir, "edited."+ext)
			next := filepath.Join(dir, "partial."+ext)
			clean := filepath.Join(dir, "clean."+ext)
			if info := readMetadata(t, src); info != (EXIFInfo{}) {
				t.Fatalf("unexpected metadata: %+v", info)
			}
			if err := EditEXIF(src, out, `{
				"camMake":"NIKON CORPORATION","camModel":"Z 30",
				"lenMake":"NIKKOR","lenModel":"镜头 \"DX\"",
				"captureTime":"2026-01-02 15:04:05","iso":"320","exposureTime":"1/250",
				"fNum":"2.8","focal":"28.5","focal35":"42","orientation":"1",
				"latitude":-33.856784,"longitude":-122.419415,"altitude":-123.45
			}`); err != nil {
				t.Fatal(err)
			}
			got := readMetadata(t, out)
			if got.CamMake != "NIKON CORPORATION" || got.CamModel != "Z 30" || got.LenMake != "NIKKOR" || got.LenModel != `镜头 "DX"` || got.CaptureTime != "2026:01:02 15:04:05" || got.Iso != "320" || got.ExposureTime != "1/250" || got.Fnum != "2.8" || got.Focal != "28.5" || got.Focal35 != "42" || got.Orientation != "1" {
				t.Fatalf("bad round trip: %+v", got)
			}
			if got.Latitude == nil || got.Longitude == nil || got.Altitude == nil || math.Abs(*got.Latitude+33.856784) > 1e-8 || math.Abs(*got.Longitude+122.419415) > 1e-8 || *got.Altitude != -123.45 {
				t.Fatalf("bad GPS round trip: %+v", got)
			}
			if err := EditEXIF(out, next, `{"camMake":null,"lenModel":"","exposureTime":"2/3","latitude":null,"longitude":null,"altitude":""}`); err != nil {
				t.Fatal(err)
			}
			got = readMetadata(t, next)
			if got.CamMake != "" || got.LenModel != "" || got.Latitude != nil || got.Longitude != nil || got.Altitude != nil || got.ExposureTime != "2/3" || got.CamModel != "Z 30" || got.Fnum != "2.8" || got.Iso != "320" {
				t.Fatalf("bad partial update: %+v", got)
			}
			if err := RemoveExif(next, clean); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(metadataBytes(t, src), metadataBytes(t, clean)) {
				t.Error("compressed image changed after edit/remove cycle")
			}
		})
	}
}

func TestMetadataPartial(t *testing.T) {
	dir := t.TempDir()
	path := metadataFixture(t, dir, "jpg")
	add := filepath.Join(dir, "gps.jpg")
	if err := EditEXIF(path, add, `{"latitude":0,"longitude":0,"altitude":0}`); err != nil {
		t.Fatal(err)
	}
	info := readMetadata(t, add)
	if info.Latitude == nil || info.Longitude == nil || info.Altitude == nil || *info.Latitude != 0 || *info.Longitude != 0 || *info.Altitude != 0 {
		t.Fatalf("zero coordinates lost: %+v", info)
	}
	onlyISO := filepath.Join(dir, "iso.jpg")
	if err := EditEXIF(path, onlyISO, `{"iso":"100"}`); err != nil {
		t.Fatal(err)
	}
	if got := readMetadata(t, onlyISO); got != (EXIFInfo{Iso: "100"}) {
		t.Fatalf("unexpected metadata: %+v", got)
	}
	cleared := filepath.Join(dir, "empty.jpg")
	if err := EditEXIF(onlyISO, cleared, `{"iso":""}`); err != nil {
		t.Fatal(err)
	}
	if got := readMetadata(t, cleared); got != (EXIFInfo{}) {
		t.Fatalf("unexpected metadata: %+v", got)
	}
}

func TestRemovePreservesOrientation(t *testing.T) {
	for _, ext := range []string{"jpg", "png"} {
		dir := t.TempDir()
		src := metadataFixture(t, dir, ext)
		for orient, pixel := range []image.Point{{10, 10}, {69, 10}, {69, 39}, {10, 39}, {10, 10}, {39, 10}, {39, 69}, {10, 69}} {
			rot := filepath.Join(dir, "orientation."+ext)
			clean := filepath.Join(dir, "clean."+ext)
			if err := EditEXIF(src, rot, fmt.Sprintf(`{"orientation":"%d"}`, orient+1)); err != nil {
				t.Fatal(err)
			}
			if err := RemoveExif(rot, clean); err != nil {
				t.Fatal(err)
			}
			img, err := imaging.Open(clean)
			if err != nil {
				t.Fatal(err)
			}
			want := image.Pt(80, 50)
			if orient >= 4 {
				want = image.Pt(50, 80)
			}
			r, _, _, _ := img.At(pixel.X, pixel.Y).RGBA()
			if img.Bounds().Size() != want || r < 60000 || readMetadata(t, clean).Orientation != "" {
				t.Fatalf("%s orientation %d got size=%v white sample=%d", ext, orient+1, img.Bounds().Size(), r)
			}
		}
	}
}

func TestMetadataValidation(t *testing.T) {
	dir := t.TempDir()
	src := metadataFixture(t, dir, "jpg")
	out := filepath.Join(dir, "out.jpg")
	for _, patch := range []string{
		"null", "{}", `{"unexpected":"value"}`, `{"iso":"0"}`, `{"iso":"65536"}`, `{"orientation":"9"}`,
		`{"exposureTime":"1/0"}`, `{"exposureTime":"0/1"}`, `{"fNum":"NaN"}`, `{"focal":"-2"}`, `{"focal":"1e20"}`,
		`{"captureTime":"2026-02-29 00:00:00"}`, `{"latitude":10}`, `{"latitude":91,"longitude":30}`,
		`{"latitude":1,"longitude":-180.2}`, `{"latitude":null,"longitude":20}`, `{"altitude":"0"}`,
	} {
		if err := EditEXIF(src, out, patch); err == nil {
			t.Errorf("accepted invalid patch %s", patch)
		}
	}
	if err := EditEXIF(src, src, `{"fNum":"4"}`); err == nil {
		t.Error("in-place write accepted")
	}
	if err := RemoveExif(src, src); err == nil {
		t.Error("in-place removal accepted")
	}
}

func TestMetadataRemovalStripsCommentsAndDuplicateEXIF(t *testing.T) {
	dir := t.TempDir()
	src := metadataFixture(t, dir, "jpg")
	in := filepath.Join(dir, "private.jpg")
	out := filepath.Join(dir, "clean.jpg")
	b := metadataBytes(t, src)
	app1 := []byte("\xff\xe1\x00\x0bExif\x00\x00bad")
	blocks := bytes.Join([][]byte{b[:2], app1, app1, []byte("\xff\xe1\x00\x05XMP\xff\xed\x00\x06IPTC\xff\xfe\x00\x05GPS"), b[2:]}, nil)
	if err := os.WriteFile(in, blocks, 0600); err != nil {
		t.Fatal(err)
	}
	if err := EditEXIF(in, out, `{"camMake":"Apple"}`); err == nil {
		t.Error("corrupt EXIF silently replaced")
	}
	if err := RemoveExif(in, out); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b, metadataBytes(t, out)) {
		t.Error("metadata left after removal")
	}
}

func TestMetadataVendorTagsAndGPS(t *testing.T) {
	for _, order := range []tiffByteOrder{binary.LittleEndian, binary.BigEndian} {
		t.Run(order.String(), func(t *testing.T) {
			dir := t.TempDir()
			src := metadataFixture(t, dir, "jpg")
			tagged := filepath.Join(dir, "tagged.jpg")
			out := filepath.Join(dir, "edited.jpg")
			f, err := openMetadata(src)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			root := newDirectory(order)
			root.child(gpsIFD).text(0x12, "GPSMapDatum")
			exif := root.child(exifIFD)
			exif.tags[0xc634] = tiffEntry{kind: 7, data: []byte("private data")}
			root.next = newDirectory(order)
			thumb := []byte("\xff\xd8thumbnail\xff\xd9")
			root.next.tags[thumbOffset] = tiffEntry{kind: 4, data: make([]byte, 4)}
			root.next.tags[thumbSize] = tiffEntry{kind: 4, data: order.AppendUint32(nil, uint32(len(thumb)))}
			root.next.thumbnail = thumb
			block, err := f.wrapExif(root.encode())
			if err != nil {
				t.Fatal(err)
			}
			if err := f.write(tagged, block); err != nil {
				t.Fatal(err)
			}
			if err := EditEXIF(tagged, out, `{"iso":"100","latitude":null,"longitude":null,"altitude":null}`); err != nil {
				t.Fatal(err)
			}
			result, err := openMetadata(out)
			if err != nil {
				t.Fatal(err)
			}
			defer result.Close()
			got, err := parseDirectories(result.exif)
			if err != nil {
				t.Fatal(err)
			}
			if got.order != order || got.next == nil || !bytes.Equal(got.next.thumbnail, thumb) {
				t.Error("thumbnail or byte order changed")
			}
			if got.tags[exifIFD].child == nil || string(got.tags[exifIFD].child.tags[0xc634].data) != "private data" {
				t.Error("private EXIF tag lost")
			}
			if _, exists := got.tags[gpsIFD]; exists || bytes.Contains(result.exif, []byte("GPSMapDatum")) {
				t.Error("residual GPS data")
			}
			if info := readMetadata(t, out); info.Iso != "100" {
				t.Errorf("ISO = %q", info.Iso)
			}
		})
	}
}

func TestMetadataRejectsDamagedDirectories(t *testing.T) {
	for _, raw := range [][]byte{
		{},
		[]byte("II*\x00\xff\xff\xff\xff"),
		[]byte("II*\x00\x08\x00\x00\x00\x00\x00\x08\x00\x00\x00"), // directory cycle
		[]byte("II*\x00\x08\x00\x00\x00\xff\xff\x00\x00\x00\x00"), // truncated tag table
	} {
		if _, err := decodeMetadata(raw); err == nil {
			t.Errorf("accepted invalid EXIF %x", raw)
		}
	}
}
