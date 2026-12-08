package play

import (
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func img(t *testing.T, path string, w, h int) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	f, _ := os.Create(path)
	png.Encode(f, image.NewNRGBA64(image.Rect(0, 0, w, h))) // 16-bit, alpha
	f.Close()
}

func TestListing(t *testing.T) {
	dir := t.TempDir()
	lang := filepath.Join(dir, "listing", "en-US")
	os.MkdirAll(lang, 0o755)
	os.WriteFile(filepath.Join(lang, "title.txt"), []byte("My App\n"), 0o644)
	os.WriteFile(filepath.Join(lang, "short-description.txt"), []byte("Short."), 0o644)
	os.WriteFile(filepath.Join(lang, "full-description.txt"), []byte("Long."), 0o644)
	if _, err := ReadText(dir, "en-US"); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(lang, "title.txt"), []byte(strings.Repeat("x", 31)), 0o644)
	if _, err := ReadText(dir, "en-US"); err == nil {
		t.Fatal("a 31-character title passed")
	}

	img(t, filepath.Join(dir, "icon-512.png"), 512, 512)
	img(t, filepath.Join(dir, "feature-graphic.png"), 1024, 500)
	img(t, filepath.Join(dir, "phone", "01.png"), 1080, 1920)
	if _, err := ReadImages(dir); err == nil {
		t.Fatal("one phone screenshot passed; Play wants two")
	}
	img(t, filepath.Join(dir, "phone", "02.png"), 1080, 1920)
	sets, err := ReadImages(dir)
	if err != nil || len(sets) != 3 {
		t.Fatalf("%v %v", sets, err)
	}
	for _, s := range sets {
		for _, f := range s.Files {
			if f.Data[24] != 8 || f.Data[25] != 2 {
				t.Errorf("%s not 8-bit RGB", f.Path)
			}
		}
	}
	img(t, filepath.Join(dir, "phone", "03.png"), 1080, 2500) // too long
	if _, err := ReadImages(dir); err == nil {
		t.Fatal("a screenshot more than twice as long as wide passed")
	}
}

// A staged rollout needs its share of users, refused before any call.
func TestStagedRolloutNeedsFraction(t *testing.T) {
	for _, f := range []float64{0, 1, 1.5} {
		err := (&Client{}).Release(context.Background(), "edit", "production", Release{Status: "inProgress", Fraction: f})
		if !errors.Is(err, ErrNoFraction) {
			t.Errorf("fraction %v: %v", f, err)
		}
	}
}
