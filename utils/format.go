package utils

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/rwcarlsen/goexif/exif"
	"github.com/rwcarlsen/goexif/tiff"
)

// Read typed values: Tag.String() JSON-escapes names and can turn corrupt
// rationals into strings that look like real camera settings.
func getTagString(data *exif.Exif, field exif.FieldName) string {
	tag, err := data.Get(field)
	if err != nil || tag.Count == 0 {
		return ""
	}
	switch tag.Format() {
	case tiff.StringVal:
		s, _ := tag.StringVal()
		return strings.TrimSpace(s)
	case tiff.IntVal:
		n, err := tag.Int64(0)
		if err == nil && n > 0 {
			return strconv.FormatInt(n, 10)
		}
	case tiff.RatVal:
		n, d, err := tag.Rat2(0)
		if err != nil || n <= 0 || d <= 0 {
			return ""
		}
		// Preserve fractional shutter times such as 2/3 rather than
		// approximating every subsecond exposure as 1/N.
		if field == exif.ExposureTime && n < d {
			if d%n == 0 {
				return fmt.Sprintf("1/%d", d/n)
			}
			return fmt.Sprintf("%d/%d", n, d)
		}
		return strconv.FormatFloat(float64(n)/float64(d), 'f', -1, 64)
	}
	return ""
}

func safeLatLong(data *exif.Exif) (*float64, *float64) {
	for _, name := range []exif.FieldName{exif.GPSLatitude, exif.GPSLongitude} {
		tag, err := data.Get(name)
		if err != nil || (tag.Format() == tiff.RatVal && tag.Count < 3) {
			return nil, nil
		}
	}
	lat, lon, err := data.LatLong()
	if err != nil || math.IsNaN(lat) || math.IsNaN(lon) || math.Abs(lat) > 90 || math.Abs(lon) > 180 {
		return nil, nil
	}
	return &lat, &lon
}

func safeAltitude(data *exif.Exif) *float64 {
	tag, err := data.Get(exif.GPSAltitude)
	if err != nil || tag.Count == 0 {
		return nil
	}
	n, d, err := tag.Rat2(0)
	if err != nil || d == 0 {
		return nil
	}
	// Rational.Float64's boolean indicates exactness, not success. Values
	// such as 12.3 m cannot be represented exactly in binary.
	val := float64(n) / float64(d)
	if ref, err := data.Get(exif.GPSAltitudeRef); err == nil && ref.Count > 0 {
		if sign, err := ref.Int(0); err == nil && sign == 1 {
			val = -val
		}
	}
	return &val
}

func formatExif(data *exif.Exif) EXIFInfo {
	lat, lon := safeLatLong(data)
	return EXIFInfo{
		CamMake:      getTagString(data, exif.Make),
		CamModel:     getTagString(data, exif.Model),
		LenMake:      getTagString(data, exif.LensMake),
		LenModel:     getTagString(data, exif.LensModel),
		CaptureTime:  getTagString(data, exif.DateTimeOriginal),
		ExposureTime: getTagString(data, exif.ExposureTime),
		Fnum:         getTagString(data, exif.FNumber),
		Iso:          getTagString(data, exif.ISOSpeedRatings),
		Focal:        getTagString(data, exif.FocalLength),
		Focal35:      getTagString(data, exif.FocalLengthIn35mmFilm),
		Orientation:  getTagString(data, exif.Orientation),
		Latitude:     lat,
		Longitude:    lon,
		Altitude:     safeAltitude(data),
	}
}
