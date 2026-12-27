package utils

import (
	_ "embed"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"sync"
)

// The Flutter host supplies its existing multilingual fonts once at startup.
// Standalone clients can use the bundled Latin face without initialization.
//
//go:embed assets/inter.ttf
var inter []byte

type typefaces struct {
	regular, bold *opentype.Font
}

var fonts struct {
	sync.Mutex
	current *typefaces
}

func RegisterFonts(regular, bold []byte) error {
	r, err := opentype.Parse(regular)
	if err != nil {
		return err
	}
	b, err := opentype.Parse(bold)
	if err != nil {
		return err
	}
	fonts.Lock()
	fonts.current = &typefaces{r, b}
	fonts.Unlock()
	return nil
}

func fontSet() (*typefaces, error) {
	fonts.Lock()
	defer fonts.Unlock()
	if fonts.current == nil {
		f, err := opentype.Parse(inter)
		if err != nil {
			return nil, err
		}
		fonts.current = &typefaces{f, f}
	}
	return fonts.current, nil
}

func (t *typefaces) face(size float64, bold bool) font.Face {
	face := t.regular
	if bold {
		face = t.bold
	}
	f, _ := opentype.NewFace(face, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingNone})
	return f
}
