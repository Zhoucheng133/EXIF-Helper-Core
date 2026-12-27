package utils

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"os"

	"github.com/disintegration/imaging"
	rwexif "github.com/rwcarlsen/goexif/exif"
)

type EXIFInfo struct {
	CamMake      string   `json:"camMake"`
	CamModel     string   `json:"camModel"`
	LenMake      string   `json:"lenMake"`
	LenModel     string   `json:"lenModel"`
	CaptureTime  string   `json:"captureTime"`
	ExposureTime string   `json:"exposureTime"`
	Fnum         string   `json:"fNum"`
	Iso          string   `json:"iso"`
	Focal        string   `json:"focal"`
	Focal35      string   `json:"focal35"`
	Orientation  string   `json:"orientation"`
	Latitude     *float64 `json:"latitude"`
	Longitude    *float64 `json:"longitude"`
	Altitude     *float64 `json:"altitude"`
}

// GetEXIF succeeds for a valid photo with missing or partial EXIF.
func GetEXIF(path string) (EXIFInfo, error) {
	m, err := openMetadata(path)
	if err != nil {
		return EXIFInfo{}, err
	}
	defer m.Close()
	return decodeMetadata(m.exif)
}

func decodeMetadata(raw []byte) (EXIFInfo, error) {
	if raw == nil {
		return EXIFInfo{}, nil
	}
	if _, err := parseDirectories(raw); err != nil {
		return EXIFInfo{}, err
	}
	data, err := rwexif.Decode(bytes.NewReader(raw))
	if err != nil && (data == nil || rwexif.IsCriticalError(err)) {
		return EXIFInfo{}, fmt.Errorf("读取 EXIF 失败: %w", err)
	}
	return formatExif(data), nil
}

func checkDestination(m *metadataFile, path string) error {
	if out, err := os.Stat(path); err == nil {
		in, err := m.Stat()
		if err != nil {
			return err
		}
		if os.SameFile(in, out) {
			return errors.New("输出文件不能覆盖原图")
		}
	}
	return nil
}

func RemoveExif(inputPath, outputPath string) error {
	m, err := openMetadata(inputPath)
	if err != nil {
		return err
	}
	defer m.Close()
	if err := checkDestination(m, outputPath); err != nil {
		return err
	}
	// A broken EXIF block can still be removed. Unless orientation needs to
	// be baked into the pixels, preserve the compressed image byte-for-byte.
	info, _ := decodeMetadata(m.exif)
	if info.Orientation < "2" || info.Orientation > "8" || len(info.Orientation) != 1 {
		return m.write(outputPath, nil)
	}
	if int64(m.config.Width)*int64(m.config.Height) > 100_000_000 {
		return errors.New("图片像素过大，无法旋转")
	}
	img, _, err := image.Decode(io.NewSectionReader(m, 0, m.size))
	if err != nil {
		return err
	}
	img = OrientImage(img, info.Orientation)
	return writeMetadataFile(outputPath, func(out io.Writer) error {
		if m.format == "png" {
			return imaging.Encode(out, img, imaging.PNG)
		}
		return imaging.Encode(out, img, imaging.JPEG, imaging.JPEGQuality(96))
	})
}

// EditEXIF applies a JSON patch. Omitted keys keep their original tags,
// while explicit null or empty values delete only the named fields.
func EditEXIF(inputPath, outputPath, exifJSON string) error {
	var patch map[string]any
	if err := json.Unmarshal([]byte(exifJSON), &patch); err != nil || len(patch) == 0 {
		return errors.New("EXIF 修改内容必须是非空 JSON 对象")
	}
	m, err := openMetadata(inputPath)
	if err != nil {
		return err
	}
	defer m.Close()
	if err := checkDestination(m, outputPath); err != nil {
		return err
	}
	root, err := parseDirectories(m.exif)
	if err != nil {
		return err
	}
	if err := applyMetadataPatch(root, patch); err != nil {
		return err
	}
	if m.format == "jpeg" {
		root.jpegDefaults(m.config)
	}
	block, err := m.wrapExif(root.encode())
	if err != nil {
		return err
	}
	return m.write(outputPath, block)
}

// Supply required structural tags when creating JPEG EXIF from scratch.
// Never replace a camera's own values or assume an untagged image is sRGB.
func (root *tiffDirectory) jpegDefaults(cfg image.Config) {
	if _, ok := root.tags[0x0213]; !ok && len(root.tags) > 0 {
		root.tags[0x0213] = tiffEntry{kind: 3, data: root.order.AppendUint16(nil, 1)}
	}
	if exif := root.tags[exifIFD].child; exif != nil {
		defaults := map[uint16]tiffEntry{
			0x9000: {kind: 7, data: []byte("0230")},
			0x9101: {kind: 7, data: []byte{1, 2, 3, 0}},
			0xa001: {kind: 3, data: []byte{0xff, 0xff}},
			0xa002: {kind: 4, data: root.order.AppendUint32(nil, uint32(cfg.Width))},
			0xa003: {kind: 4, data: root.order.AppendUint32(nil, uint32(cfg.Height))},
		}
		for id, entry := range defaults {
			if _, ok := exif.tags[id]; !ok {
				exif.tags[id] = entry
			}
		}
	}
}
