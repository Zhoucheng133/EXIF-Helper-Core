package main

/*
#include <stdlib.h>
*/
import "C"
import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"unsafe"

	"exif_helper/utils"
	"github.com/disintegration/imaging"
)

type request struct {
	Op      string             `json:"op"`
	Path    string             `json:"path"`
	Output  string             `json:"output"`
	Options utils.ImageOptions `json:"options"`
	Patch   json.RawMessage    `json:"patch"`
	Width   int                `json:"width"`
	Height  int                `json:"height"`
}

type result map[string]any

func dimensions(path string) (image.Config, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return image.Config{}, "", err
	}
	defer f.Close()
	cfg, format, err := image.DecodeConfig(f)
	if err != nil || (format != "jpeg" && format != "png") {
		return cfg, "", errors.New("仅支持有效的 JPEG 或 PNG 图片")
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 65535 || cfg.Height > 65535 || int64(cfg.Width)*int64(cfg.Height) > 100_000_000 {
		return cfg, "", errors.New("图片尺寸过大")
	}
	return cfg, format, nil
}

func writePhoto(r request, format string) error {
	ext := strings.ToLower(filepath.Ext(r.Output))
	if (format == "jpeg" && ext != ".jpg" && ext != ".jpeg") || (format == "png" && ext != ".png") {
		return errors.New("输出格式必须与原图一致")
	}
	src, err := os.Stat(r.Path)
	if err != nil {
		return err
	}
	if dest, e := os.Stat(r.Output); e == nil && os.SameFile(src, dest) {
		return errors.New("请另存为新文件")
	}
	tmp, err := os.CreateTemp(filepath.Dir(r.Output), ".exif-*"+ext)
	if err != nil {
		return err
	}
	path := tmp.Name()
	defer os.Remove(path)
	if err = tmp.Close(); err != nil {
		return err
	}
	switch r.Op {
	case "edit":
		err = utils.EditEXIF(r.Path, path, string(r.Patch))
	case "remove":
		err = utils.RemoveExif(r.Path, path)
	case "mark":
		defer debug.FreeOSMemory()
		var picture *image.NRGBA
		picture, err = utils.Render(r.Path, r.Options, 0)
		if err == nil {
			err = imaging.Save(picture, path, imaging.JPEGQuality(96))
		}
	default:
		return errors.New("unknown operation")
	}
	if err != nil {
		return err
	}
	return os.Rename(path, r.Output)
}

func execute(r request) (result, error) {
	if r.Op == "layer" {
		if r.Options.Info == nil || r.Width > 2048 {
			return nil, errors.New("invalid preview")
		}
		layer, err := utils.WatermarkLayer(r.Width, r.Height, *r.Options.Info, r.Options)
		if err != nil {
			return nil, err
		}
		var b bytes.Buffer
		encoder := png.Encoder{CompressionLevel: png.BestSpeed}
		if err = encoder.Encode(&b, layer); err != nil {
			return nil, err
		}
		return result{"png": b.Bytes(), "height": layer.Bounds().Dy()}, nil
	}
	cfg, format, err := dimensions(r.Path)
	if err != nil {
		return nil, err
	}
	if r.Op == "read" {
		info, err := utils.GetEXIF(r.Path)
		if err != nil {
			return nil, err
		}
		if info.Orientation >= "5" && info.Orientation <= "8" {
			cfg.Width, cfg.Height = cfg.Height, cfg.Width
		}
		return result{"info": info, "format": format, "width": cfg.Width, "height": cfg.Height}, nil
	}
	return result{}, writePhoto(r, format)
}

// Always return an owned UTF-8 JSON object. Never unwind across Dart's FFI.
func response(value result, err error) *C.char {
	if err != nil {
		value = result{"error": err.Error()}
	}
	data, err := json.Marshal(value)
	if err != nil {
		return C.CString(`{"error":"invalid response"}`)
	}
	return C.CString(string(data))
}

//export ProcessPhoto
func ProcessPhoto(raw *C.char) (out *C.char) {
	defer func() {
		if recover() != nil {
			out = response(nil, errors.New("无法处理此照片"))
		}
	}()
	var r request
	if err := json.Unmarshal([]byte(C.GoString(raw)), &r); err != nil {
		return response(nil, err)
	}
	return response(execute(r))
}

//export SetPhotoFonts
func SetPhotoFonts(regular unsafe.Pointer, n C.int, bold unsafe.Pointer, m C.int) (ok C.int) {
	defer func() {
		if recover() != nil {
			ok = 0
		}
	}()
	if regular == nil || bold == nil || n <= 0 || m <= 0 || n > 32<<20 || m > 32<<20 {
		return 0
	}
	if err := utils.RegisterFonts(C.GoBytes(regular, n), C.GoBytes(bold, m)); err != nil {
		return 0
	}
	return 1
}

//export FreeMemory
func FreeMemory(ptr unsafe.Pointer) { C.free(ptr) }

// Older desktop builds may still call the original six symbols.
//
//export GetEXIF
func GetEXIF(path *C.char) (out *C.char) {
	defer func() {
		if recover() != nil {
			out = C.CString("")
		}
	}()
	info, err := utils.GetEXIF(C.GoString(path))
	if err != nil {
		return C.CString("")
	}
	data, _ := json.Marshal(info)
	return C.CString(string(data))
}

//export ImagePreview
func ImagePreview(path *C.char, outLength *C.int, options *C.char) (out *C.uchar) {
	if outLength == nil {
		return nil
	}
	*outLength = 0
	defer func() {
		if recover() != nil {
			out = nil
			*outLength = 0
		}
	}()
	var o utils.ImageOptions
	if options != nil && json.Unmarshal([]byte(C.GoString(options)), &o) != nil {
		return nil
	}
	input := C.GoString(path)
	if _, _, err := dimensions(input); err != nil {
		return nil
	}
	img, err := utils.Render(input, o, 1200)
	if err != nil {
		return nil
	}
	var b bytes.Buffer
	if jpeg.Encode(&b, img, &jpeg.Options{Quality: 90}) != nil {
		return nil
	}
	*outLength = C.int(b.Len())
	return (*C.uchar)(C.CBytes(b.Bytes()))
}

func legacy(r request) {
	defer func() { _ = recover() }()
	_, _ = execute(r)
}

//export ImageSave
func ImageSave(input, output, options *C.char) {
	var o utils.ImageOptions
	if options != nil && json.Unmarshal([]byte(C.GoString(options)), &o) != nil {
		return
	}
	legacy(request{Op: "mark", Path: C.GoString(input), Output: C.GoString(output), Options: o})
}

//export RemoveExif
func RemoveExif(input, output *C.char) {
	legacy(request{Op: "remove", Path: C.GoString(input), Output: C.GoString(output)})
}

//export EditEXIF
func EditEXIF(input, output, patch *C.char) {
	legacy(request{Op: "edit", Path: C.GoString(input), Output: C.GoString(output), Patch: json.RawMessage(C.GoString(patch))})
}

func main() {}
