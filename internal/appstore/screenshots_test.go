package appstore

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func shot(t *testing.T, dir string, name string, w, h int) {
	t.Helper()
	os.MkdirAll(dir, 0o755)
	f, _ := os.Create(filepath.Join(dir, name))
	png.Encode(f, image.NewRGBA(image.Rect(0, 0, w, h)))
	f.Close()
}

// A folder's screenshots must be a size its display takes, portrait or
// landscape, and at most ten.
func TestReadShots(t *testing.T) {
	dir := t.TempDir()
	d := Displays[0] // iphone-6.9
	shot(t, dir, "01.png", 1320, 2868)
	shot(t, dir, "02.png", 2868, 1320)
	got, err := ReadShots(dir, d)
	if err != nil || len(got) != 2 || got[0].MD5 == "" || got[0].MD5 == got[1].MD5 {
		t.Fatalf("%v %v", got, err)
	}
	shot(t, dir, "03.png", 1206, 2622) // a 6.3" shot in the 6.9" folder
	if _, err := ReadShots(dir, d); err == nil {
		t.Fatal("a wrong size passed")
	}
	if got, err := ReadShots(filepath.Join(dir, "none"), d); err != nil || len(got) != 0 {
		t.Fatal("a missing folder should be no screenshots")
	}
}

// A 409 is "already done" only when Apple says so: it also means invalid data.
func TestAlready(t *testing.T) {
	cases := map[error]bool{
		apiError(409, []byte(`{"errors":[{"title":"The request entity already exists.","detail":"An attribute value has already been used."}]}`)):        true,
		apiError(409, []byte(`{"errors":[{"title":"The provided entity is invalid.","detail":"Beta App Description is required to submit a build."}]}`)): false,
		apiError(404, []byte(`{"errors":[{"title":"already"}]}`)):                                                                                        false,
		nil: false,
	}
	for err, want := range cases {
		if got := Already(err); got != want {
			t.Errorf("Already(%v) = %v", err, got)
		}
	}
}
