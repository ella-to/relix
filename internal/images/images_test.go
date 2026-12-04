package images

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// A 16-bit image with alpha comes out 8-bit RGB, the same bytes each time.
func TestLoad(t *testing.T) {
	src := image.NewNRGBA64(image.Rect(0, 0, 40, 30))
	for i := range src.Pix {
		src.Pix[i] = 0x7f
	}
	dir := t.TempDir()
	f, _ := os.Create(filepath.Join(dir, "b.png"))
	png.Encode(f, src)
	f.Close()
	a, err := Load(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	// IHDR: bit depth at 24, colour type at 25 (2: RGB).
	if a.Data[24] != 8 || a.Data[25] != 2 || a.Width != 40 || a.Height != 30 {
		t.Fatalf("depth %d type %d size %dx%d", a.Data[24], a.Data[25], a.Width, a.Height)
	}
	b, _ := Load(f.Name())
	if string(a.Data) != string(b.Data) {
		t.Fatal("two loads differ")
	}
	files, err := Dir(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("%v %v", files, err)
	}
}
