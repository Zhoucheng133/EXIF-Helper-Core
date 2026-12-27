package utils

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

var editableTags = map[string]uint16{
	"camMake":      0x010f,
	"camModel":     0x0110,
	"orientation":  0x0112,
	"exposureTime": 0x829a,
	"fNum":         0x829d,
	"iso":          0x8827,
	"captureTime":  0x9003,
	"focal":        0x920a,
	"focal35":      0xa405,
	"lenMake":      0xa433,
	"lenModel":     0xa434,
}

func applyMetadataPatch(root *tiffDirectory, patch map[string]any) error {
	for key, raw := range patch {
		if key == "latitude" || key == "longitude" || key == "altitude" {
			continue
		}
		id, ok := editableTags[key]
		if !ok {
			return fmt.Errorf("未知 EXIF 字段 %s", key)
		}
		s, ok := raw.(string)
		if !ok && raw != nil {
			return fmt.Errorf("%s: 应为字符串", key)
		}
		// Some phones put Make and Model in the Exif child instead of
		// IFD0. Remove stale duplicates before writing the canonical tag.
		delete(root.tags, id)
		if exif := root.tags[exifIFD].child; exif != nil {
			delete(exif.tags, id)
		}
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		dir := root
		if id >= 0x8000 {
			dir = root.child(exifIFD)
		}
		if err := dir.setField(key, id, s); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
	}
	if child := root.tags[exifIFD].child; child != nil && len(child.tags) == 0 {
		delete(root.tags, exifIFD)
	}
	return applyGPS(root, patch)
}

func (d *tiffDirectory) text(id uint16, s string) {
	d.tags[id] = tiffEntry{kind: 2, data: append([]byte(s), 0)}
}

func (d *tiffDirectory) rationals(id uint16, values ...rational) {
	var data []byte
	for _, r := range values {
		data = d.order.AppendUint32(data, r.num)
		data = d.order.AppendUint32(data, r.den)
	}
	d.tags[id] = tiffEntry{kind: 5, data: data}
}

func (d *tiffDirectory) setField(key string, id uint16, s string) error {
	switch key {
	case "iso", "orientation", "focal35":
		n, err := strconv.ParseUint(s, 10, 16)
		if err != nil || n == 0 {
			return errors.New("请输入 1 至 65535 之间的整数")
		}
		if key == "orientation" && n > 8 {
			return errors.New("方向必须为 1 至 8")
		}
		d.tags[id] = tiffEntry{kind: 3, data: d.order.AppendUint16(nil, uint16(n))}
	case "exposureTime", "fNum", "focal":
		r, err := parseRational(s)
		if err != nil {
			return err
		}
		d.rationals(id, r)
	case "captureTime":
		const exifLayout = "2006:01:02 15:04:05"
		for _, layout := range []string{exifLayout, "2006-01-02 15:04:05", "2006-01-02T15:04:05", time.RFC3339} {
			if t, err := time.Parse(layout, s); err == nil && t.Year() > 0 {
				d.text(id, t.Format(exifLayout))
				return nil
			}
		}
		return errors.New("请输入有效的拍摄时间 YYYY-MM-DD HH:MM:SS")
	default:
		if len(s) > 1024 || strings.ContainsRune(s, 0) {
			return errors.New("文字过长或含无效字符")
		}
		d.text(id, s)
		if (key == "lenModel" || key == "lenMake") && string(d.tags[0x9000].data) < "0230" {
			d.tags[0x9000] = tiffEntry{kind: 7, data: []byte("0230")}
		}
	}
	return nil
}

type rational struct{ num, den uint32 }

func parseRational(s string) (rational, error) {
	invalid := errors.New("请输入正数或分数，例如 1/250")
	if a, b, ok := strings.Cut(s, "/"); ok {
		n, errN := strconv.ParseUint(strings.TrimSpace(a), 10, 32)
		d, errD := strconv.ParseUint(strings.TrimSpace(b), 10, 32)
		if errN != nil || errD != nil || n == 0 || d == 0 {
			return rational{}, invalid
		}
		return rational{uint32(n), uint32(d)}, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || f <= 0 || f > math.MaxUint32 {
		return rational{}, invalid
	}
	den := uint32(1_000_000)
	for f*float64(den) > math.MaxUint32 {
		den /= 10
	}
	num := uint32(math.Round(f * float64(den)))
	if num == 0 {
		return rational{}, invalid
	}
	a, b := num, den
	for b != 0 {
		a, b = b, a%b
	}
	return rational{num / a, den / a}, nil
}

func parseGPS(value any, limit float64) (*float64, error) {
	if value == nil || value == "" {
		return nil, nil
	}
	n, ok := value.(float64)
	if !ok || math.Abs(n) > limit {
		return nil, fmt.Errorf("请输入 -%g 至 %g 之间的数值", limit, limit)
	}
	return &n, nil
}

func applyGPS(root *tiffDirectory, patch map[string]any) error {
	latRaw, hasLat := patch["latitude"]
	lonRaw, hasLon := patch["longitude"]
	altRaw, hasAlt := patch["altitude"]
	if !hasLat && !hasLon && !hasAlt {
		return nil
	}
	lat, err := parseGPS(latRaw, 90)
	if err != nil {
		return fmt.Errorf("latitude: %w", err)
	}
	lon, err := parseGPS(lonRaw, 180)
	if err != nil {
		return fmt.Errorf("longitude: %w", err)
	}
	if hasLat != hasLon || (lat == nil) != (lon == nil) {
		return errors.New("请同时填写或清空经度和纬度")
	}
	alt, err := parseGPS(altRaw, math.MaxUint32/100.0)
	if err != nil {
		return fmt.Errorf("altitude: %w", err)
	}
	if hasLat && lat == nil && hasAlt && alt == nil {
		// Clear the entire GPS directory, including timestamps, destination
		// coordinates and other tags outside the set exposed by the editor.
		delete(root.tags, gpsIFD)
		return nil
	}
	gps := root.child(gpsIFD)
	if hasLat {
		gps.setCoordinate(1, lat, "N", "S")
		gps.setCoordinate(3, lon, "E", "W")
	}
	if hasAlt {
		delete(gps.tags, 5)
		delete(gps.tags, 6)
		if alt != nil {
			sign := byte(0)
			if *alt < 0 {
				sign = 1
			}
			gps.tags[5] = tiffEntry{kind: 1, data: []byte{sign}}
			gps.rationals(6, rational{uint32(math.Round(math.Abs(*alt) * 100)), 100})
		}
	}
	_, hasVersion := gps.tags[0]
	if len(gps.tags) == 0 || (len(gps.tags) == 1 && hasVersion) {
		delete(root.tags, gpsIFD)
	} else if !hasVersion {
		gps.tags[0] = tiffEntry{kind: 1, data: []byte{2, 3, 0, 0}}
	}
	return nil
}

func (gps *tiffDirectory) setCoordinate(id uint16, coord *float64, positive, negative string) {
	if coord == nil {
		delete(gps.tags, id)
		delete(gps.tags, id+1)
		return
	}
	ref := positive
	if *coord < 0 {
		ref = negative
	}
	gps.text(id, ref)
	// Round once before splitting to avoid storing an invalid 60 seconds.
	const scale = 1_000_000
	units := uint64(math.Round(math.Abs(*coord) * 3600 * scale))
	gps.rationals(id+1,
		rational{uint32(units / (3600 * scale)), 1},
		rational{uint32(units / (60 * scale) % 60), 1},
		rational{uint32(units % (60 * scale)), scale},
	)
}
