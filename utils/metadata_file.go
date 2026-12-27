package utils

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"io"
	"math"
	"os"

	"github.com/disintegration/imaging"
)

// Index the metadata, then splice the original compressed image into the result.
// Reading the EXIF of a large photo never needs a full-resolution pixel buffer.
type metadataFile struct {
	*os.File
	format  string
	config  image.Config
	size    int64
	insert  int64
	exif    []byte
	regions []metadataRegion
}

type metadataRegion struct {
	start, end int64
	isExif     bool
}

func openMetadata(path string) (*metadataFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	m := &metadataFile{File: f}
	if err := m.index(); err != nil {
		f.Close()
		return nil, err
	}
	return m, nil
}

func (m *metadataFile) index() error {
	stat, err := m.Stat()
	if err != nil {
		return err
	}
	m.size = stat.Size()
	m.config, m.format, err = image.DecodeConfig(m)
	if err != nil {
		return fmt.Errorf("无法读取图片: %w", err)
	}
	switch m.format {
	case "jpeg":
		return m.indexJPEG()
	case "png":
		return m.indexPNG()
	default:
		return errors.New("仅支持 JPEG 和 PNG 照片")
	}
}

const jpegExifHeader = "Exif\x00\x00"

func (m *metadataFile) addRegion(start, end, dataStart, dataEnd int64) error {
	isExif := dataStart != 0
	m.regions = append(m.regions, metadataRegion{start, end, isExif})
	if isExif && m.exif == nil {
		if dataEnd-dataStart > 16<<20 {
			return errors.New("EXIF 数据过大")
		}
		m.exif = make([]byte, dataEnd-dataStart)
		_, err := m.ReadAt(m.exif, dataStart)
		return err
	}
	return nil
}

func (m *metadataFile) indexJPEG() error {
	m.insert = 2 // after SOI or a leading JFIF header
	for pos := m.insert; pos < m.size; {
		var header [4]byte
		if _, err := m.ReadAt(header[:], pos); err != nil {
			return err
		}
		if header[0] != 0xff {
			return errors.New("JPEG 标记损坏")
		}
		marker := header[1]
		if marker == 0xff { // marker padding
			pos++
			continue
		}
		length := int64(binary.BigEndian.Uint16(header[2:]))
		end := pos + 2 + length
		if length < 2 || end > m.size {
			return errors.New("JPEG 段长度错误")
		}
		switch marker {
		case 0xda: // SOS. The remaining entropy-coded scans are copied verbatim.
			return nil
		case 0xe0:
			if pos == 2 {
				m.insert = end
			}
		case 0xe1, 0xed, 0xfe: // EXIF/XMP, IPTC, comments
			var start int64
			if marker == 0xe1 && length >= 2+int64(len(jpegExifHeader)) {
				var prefix [len(jpegExifHeader)]byte
				if _, err := m.ReadAt(prefix[:], pos+4); err != nil {
					return err
				}
				if string(prefix[:]) == jpegExifHeader {
					start = pos + 4 + int64(len(prefix))
				}
			}
			if err := m.addRegion(pos, end, start, end); err != nil {
				return err
			}
		}
		pos = end
	}
	return io.ErrUnexpectedEOF
}

func (m *metadataFile) indexPNG() error {
	for pos := int64(8); pos < m.size; {
		var header [8]byte
		if _, err := m.ReadAt(header[:], pos); err != nil {
			return err
		}
		end := pos + 12 + int64(binary.BigEndian.Uint32(header[:4]))
		if end > m.size {
			return io.ErrUnexpectedEOF
		}
		kind := string(header[4:])
		switch kind {
		case "IHDR":
			m.insert = end
		case "eXIf", "iTXt", "tEXt", "zTXt", "tIME":
			var start int64
			if kind == "eXIf" {
				start = pos + 8
			}
			if err := m.addRegion(pos, end, start, end-4); err != nil {
				return err
			}
		case "IEND":
			return nil
		}
		pos = end
	}
	return io.ErrUnexpectedEOF
}

func (m *metadataFile) wrapExif(data []byte) ([]byte, error) {
	if m.format == "jpeg" {
		n := 2 + len(jpegExifHeader) + len(data)
		if n > math.MaxUint16 {
			return nil, errors.New("写入后 EXIF 超出 JPEG 段长度限制")
		}
		header := binary.BigEndian.AppendUint16([]byte{0xff, 0xe1}, uint16(n))
		return append(append(header, jpegExifHeader...), data...), nil
	}
	block := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
	block = append(append(block, "eXIf"...), data...)
	return binary.BigEndian.AppendUint32(block, crc32.ChecksumIEEE(block[4:])), nil
}

// A nil replacement strips EXIF and accompanying text metadata. Edits keep
// unrelated APP segments, color profiles, and all pixel data unchanged.
func (m *metadataFile) write(output string, replacement []byte) error {
	return writeMetadataFile(output, func(out io.Writer) error {
		next := int64(0)
		copyTo := func(end int64) error {
			_, err := io.CopyN(out, io.NewSectionReader(m, next, end-next), end-next)
			next = end
			return err
		}
		if replacement != nil {
			if err := copyTo(m.insert); err != nil {
				return err
			}
			if _, err := out.Write(replacement); err != nil {
				return err
			}
		}
		for _, r := range m.regions {
			if !r.isExif && replacement != nil {
				continue
			}
			if err := copyTo(r.start); err != nil {
				return err
			}
			next = r.end
		}
		return copyTo(m.size)
	})
}

func writeMetadataFile(path string, write func(io.Writer) error) (err error) {
	out, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	return write(out)
}

// OrientImage applies all eight EXIF orientations, including mirrored scans.
func OrientImage(img image.Image, orientation string) image.Image {
	switch orientation {
	case "2":
		return imaging.FlipH(img)
	case "3":
		return imaging.Rotate180(img)
	case "4":
		return imaging.FlipV(img)
	case "5":
		return imaging.Transpose(img)
	case "6":
		return imaging.Rotate270(img)
	case "7":
		return imaging.Transverse(img)
	case "8":
		return imaging.Rotate90(img)
	default:
		return img
	}
}
