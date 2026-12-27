package utils

import (
	"encoding/binary"
	"errors"
	"maps"
	"slices"
)

// TIFF directories are rebuilt from the original encoded values. Camera
// makers frequently add private, undefined or non-standard tags. Decoding
// and re-encoding only the tags a library recognizes silently discards them.
const (
	exifIFD     = 0x8769
	gpsIFD      = 0x8825
	interopIFD  = 0xa005
	thumbOffset = 0x0201
	thumbSize   = 0x0202
)

type tiffByteOrder interface {
	binary.ByteOrder
	binary.AppendByteOrder
}

type tiffEntry struct {
	kind  uint16
	data  []byte
	child *tiffDirectory
}

type tiffDirectory struct {
	order     tiffByteOrder
	tags      map[uint16]tiffEntry
	next      *tiffDirectory
	thumbnail []byte
}

// TIFF primitive sizes indexed by type number. Types 1–12 cover both EXIF
// primitives and the additional TIFF types used by some cameras.
var tiffSize = [...]uint32{0, 1, 1, 2, 4, 8, 1, 1, 2, 4, 8, 4, 8}

func newDirectory(order tiffByteOrder) *tiffDirectory {
	return &tiffDirectory{order: order, tags: make(map[uint16]tiffEntry)}
}

func (d *tiffDirectory) child(id uint16) *tiffDirectory {
	if child := d.tags[id].child; child != nil {
		return child
	}
	child := newDirectory(d.order)
	d.tags[id] = tiffEntry{kind: 4, child: child}
	return child
}

var errBadDirectory = errors.New("EXIF 目录损坏")

func parseDirectories(raw []byte) (*tiffDirectory, error) {
	if raw == nil {
		return newDirectory(binary.LittleEndian), nil
	}
	if len(raw) < 8 {
		return nil, errBadDirectory
	}
	var order tiffByteOrder
	switch string(raw[:4]) {
	case "II*\x00":
		order = binary.LittleEndian
	case "MM\x00*":
		order = binary.BigEndian
	default:
		return nil, errBadDirectory
	}
	p := directoryParser{raw: raw, order: order, seen: make(map[uint32]bool), remaining: 2 * len(raw)}
	return p.read(order.Uint32(raw[4:]), true)
}

type directoryParser struct {
	raw       []byte
	order     tiffByteOrder
	seen      map[uint32]bool
	remaining int // bounds expansion when tag values share an offset
}

func (p *directoryParser) read(offset uint32, root bool) (*tiffDirectory, error) {
	if offset < 8 || offset > uint32(len(p.raw)-6) || p.seen[offset] || len(p.seen) >= 64 {
		return nil, errBadDirectory
	}
	p.seen[offset] = true
	buf := p.raw[offset:]
	o := p.order
	count := int(o.Uint16(buf))
	if count > 32750 || len(buf) < 6+count*12 {
		return nil, errBadDirectory
	}
	d := newDirectory(o)
	for i := 0; i < count; i++ {
		tag := buf[2+i*12:]
		id, kind, n := o.Uint16(tag), o.Uint16(tag[2:]), o.Uint32(tag[4:])
		if kind == 0 || int(kind) >= len(tiffSize) || n > uint32(len(p.raw))/tiffSize[kind] {
			return nil, errBadDirectory
		}
		size := n * tiffSize[kind]
		p.remaining -= int(size) + 12
		if p.remaining < 0 {
			return nil, errBadDirectory
		}
		value := tag[8:12]
		if size > 4 {
			pos := o.Uint32(value)
			if pos > uint32(len(p.raw))-size {
				return nil, errBadDirectory
			}
			value = p.raw[pos:]
		}
		entry := tiffEntry{kind: kind, data: value[:size]}
		if id == exifIFD || id == gpsIFD || id == interopIFD {
			if kind != 4 || n != 1 {
				return nil, errBadDirectory
			}
			start := o.Uint32(value)
			if start == 0 {
				continue
			}
			child, err := p.read(start, false)
			if err != nil {
				return nil, err
			}
			entry.child = child
		}
		d.tags[id] = entry
	}
	if root {
		if pos, size := d.tags[thumbOffset].data, d.tags[thumbSize].data; len(pos) == 4 && len(size) == 4 {
			start, n := o.Uint32(pos), o.Uint32(size)
			if n > uint32(len(p.raw)) || start > uint32(len(p.raw))-n {
				return nil, errBadDirectory
			}
			p.remaining -= int(n)
			if p.remaining < 0 {
				return nil, errBadDirectory
			}
			d.thumbnail = p.raw[start : start+n]
		}
		// Only primary IFDs have siblings. Some cameras omit the final
		// four zero bytes on child IFDs and start the next block there.
		if next := o.Uint32(buf[2+12*count:]); next != 0 {
			child, err := p.read(next, true)
			if err != nil {
				return nil, err
			}
			d.next = child
		}
	}
	return d, nil
}

func (d *tiffDirectory) encode() []byte {
	header := []byte("II*\x00\x08\x00\x00\x00")
	if d.order == binary.BigEndian {
		header = []byte("MM\x00*\x00\x00\x00\x08")
	}
	return d.appendTo(header)
}

// Reserve the directory table before writing out-of-line data. Use indices
// rather than retained slices because append may move the backing array.
func (d *tiffDirectory) appendTo(dst []byte) []byte {
	o := d.order
	dst = o.AppendUint16(dst, uint16(len(d.tags)))
	start := len(dst)
	size := 12 * len(d.tags)
	dst = append(dst, make([]byte, size+4)...)
	for i, id := range slices.Sorted(maps.Keys(d.tags)) {
		t := d.tags[id]
		pos := start + 12*i
		o.PutUint16(dst[pos:], id)
		o.PutUint16(dst[pos+2:], t.kind)
		count := uint32(len(t.data)) / tiffSize[t.kind]
		if t.child != nil {
			count = 1
		}
		o.PutUint32(dst[pos+4:], count)
		thumbnail := id == thumbOffset && d.thumbnail != nil
		if t.child == nil && !thumbnail && len(t.data) <= 4 {
			copy(dst[pos+8:], t.data)
			continue
		}
		o.PutUint32(dst[pos+8:], uint32(len(dst)))
		switch {
		case t.child != nil:
			dst = t.child.appendTo(dst)
		case thumbnail:
			dst = append(dst, d.thumbnail...)
		default:
			dst = append(dst, t.data...)
		}
		if len(dst)%2 != 0 {
			dst = append(dst, 0)
		}
	}
	if d.next != nil {
		o.PutUint32(dst[start+size:], uint32(len(dst)))
		dst = d.next.appendTo(dst)
	}
	return dst
}
