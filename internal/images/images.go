// Package images makes store images the way both stores take them: PNG,
// 8 bits a channel, RGB, no alpha. Images from design tools and
// ImageMagick are often 16-bit or carry an alpha channel, which Google
// Play refuses and App Store Connect may.
package images

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"slices"
)

// File is an image ready to upload.
type File struct {
	Path          string
	Data          []byte // 8-bit RGB PNG
	Width, Height int
}

// Load reads a PNG and re-encodes it as 8-bit RGB on black. The encoding
// is the same every time, so a store that already has an image is known
// by its checksum and needn't get it again.
func Load(path string) (File, error) {
	f, err := os.Open(path)
	if err != nil {
		return File{}, err
	}
	defer f.Close()
	src, err := png.Decode(f)
	if err != nil {
		return File{}, fmt.Errorf("%s: %w", path, err)
	}
	b := src.Bounds()
	rgba := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(rgba, rgba.Bounds(), image.Black, image.Point{}, draw.Src)
	draw.Draw(rgba, rgba.Bounds(), src, b.Min, draw.Over)
	var out bytes.Buffer
	if err := png.Encode(&out, rgba); err != nil {
		return File{}, err
	}
	return File{Path: path, Data: out.Bytes(), Width: b.Dx(), Height: b.Dy()}, nil
}

// Dir is every PNG in dir, in name order; none when dir doesn't exist.
func Dir(dir string) ([]File, error) {
	paths, _ := filepath.Glob(filepath.Join(dir, "*.png"))
	slices.Sort(paths)
	var out []File
	for _, p := range paths {
		f, err := Load(p)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}
