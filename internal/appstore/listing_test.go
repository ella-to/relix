package appstore

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func put(t *testing.T, root, name, text string) {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func picture(t *testing.T, root, name string, w, h int) {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	put(t, root, name, b.String())
}

// asc is an App Store Connect that keeps what it is sent.
type asc struct {
	t        *testing.T
	base     string
	sent     []string                  // every call that changes something
	attrs    map[string]map[string]any // by resource id
	images   map[string]string         // library image -> referenceName
	bytes    map[string]int            // library image -> bytes received
	places   map[string][2]string      // placement -> type, image
	looks    int                       // how often an image's state was asked
	refuse   string                    // a state images end up in instead
	versions int
	infos    string // the state of the app's info
}

func newASC(t *testing.T) (*asc, *Client) {
	s := &asc{t: t, attrs: map[string]map[string]any{"loc": {"locale": "en-CA"}, "info-loc": {"locale": "en-CA", "name": "Vult"}},
		images: map[string]string{}, bytes: map[string]int{}, places: map[string][2]string{}, versions: 1, infos: "PREPARE_FOR_SUBMISSION"}
	a := testClient(t, s)
	s.base, a.poll = a.base, time.Millisecond
	return s, a
}

func (s *asc) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var in struct {
		Data struct {
			Attributes    map[string]any
			Relationships map[string]struct{ Data struct{ ID string } }
		}
	}
	json.Unmarshal(raw, &in)
	if r.Method != "GET" {
		s.sent = append(s.sent, r.Method+" "+r.URL.Path)
	}
	resource := func(typ, id string) string {
		b, _ := json.Marshal(s.attrs[id])
		return fmt.Sprintf(`{"type":%q,"id":%q,"attributes":%s}`, typ, id, b)
	}
	id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	switch p := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/v1"); {
	case p == "GET /apps/app/appStoreVersions":
		fmt.Fprintf(w, `{"data":[%s]}`, strings.TrimSuffix(strings.Repeat(`{"id":"v"},`, s.versions), ","))
	case p == "GET /apps/app/appInfos":
		fmt.Fprintf(w, `{"data":[{"id":"live","attributes":{"state":"READY_FOR_DISTRIBUTION"}},{"id":"info","attributes":{"state":%q}}]}`, s.infos)
	case p == "GET /appInfos/info/appInfoLocalizations":
		fmt.Fprintf(w, `{"data":[%s]}`, resource("appInfoLocalizations", "info-loc"))
	case p == "PATCH /appStoreVersionLocalizations/loc", p == "PATCH /appInfoLocalizations/info-loc":
		for k, v := range in.Data.Attributes {
			s.attrs[id][k] = v
		}
	case p == "GET /appStoreVersionLocalizations/loc/placements":
		var data, inc []string
		for k, v := range s.places {
			data = append(data, fmt.Sprintf(`{"type":"appAssetLibraryPlacements","id":%q,"attributes":{"placementType":%q},"relationships":{"image":{"data":{"type":"appAssetLibraryImages","id":%q}}}}`, k, v[0], v[1]))
			inc = append(inc, fmt.Sprintf(`{"type":"appAssetLibraryImages","id":%q,"attributes":{"referenceName":%q}}`, v[1], s.images[v[1]]))
		}
		fmt.Fprintf(w, `{"data":[%s],"included":[%s]}`, strings.Join(data, ","), strings.Join(inc, ","))
	case p == "GET /apps/app/assetLibrary":
		fmt.Fprint(w, `{"data":{"type":"appAssetLibraries","id":"lib"}}`)
	case p == "GET /appAssetLibraries/lib/images":
		var data []string
		for k, name := range s.images {
			if name == r.URL.Query().Get("filter[referenceName]") {
				data = append(data, fmt.Sprintf(`{"id":%q,"attributes":{"referenceName":%q,"state":"PREPARE_FOR_SUBMISSION"}}`, k, name))
			}
		}
		fmt.Fprintf(w, `{"data":[%s]}`, strings.Join(data, ","))
	case p == "POST /appAssetLibraryImages":
		if in.Data.Attributes["category"] != "CREATIVE_ASSETS" || in.Data.Relationships["assetLibrary"].Data.ID != "lib" {
			s.t.Errorf("reserved: %s", raw)
		}
		id := fmt.Sprintf("img%d", len(s.images)+1)
		s.images[id] = in.Data.Attributes["referenceName"].(string)
		n := int(in.Data.Attributes["fileSize"].(float64))
		fmt.Fprintf(w, `{"data":{"id":%q,"attributes":{"uploadOperations":[
			{"method":"PUT","url":"%s/part/%s","offset":0,"length":100,"requestHeaders":[{"name":"X-Part","value":"1"}]},
			{"method":"PUT","url":"%s/part/%s","offset":100,"length":%d,"requestHeaders":[]}]}}}`, id, s.base, id, s.base, id, n-100)
	case r.Method == "PUT":
		s.bytes[id] += len(raw)
		if r.Header.Get("Authorization") != "" {
			s.t.Error("the API's token went with an upload")
		}
	case strings.HasPrefix(p, "PATCH /appAssetLibraryImages/"):
	case strings.HasPrefix(p, "GET /appAssetLibraryImages/"):
		s.looks++
		state := "UPLOAD_COMPLETE"
		if s.looks > 2 {
			state = "PREPARE_FOR_SUBMISSION"
			if s.refuse != "" {
				state = s.refuse
			}
		}
		fmt.Fprintf(w, `{"data":{"attributes":{"state":%q,"stateDetails":[{"code":"BAD","description":"too dull"}]}}}`, state)
	case p == "POST /appAssetLibraryPlacements":
		if in.Data.Relationships["appStoreVersionLocalization"].Data.ID != "loc" {
			s.t.Errorf("placed: %s", raw)
		}
		s.places[fmt.Sprintf("place%d", len(s.sent))] = [2]string{in.Data.Attributes["placementType"].(string), in.Data.Relationships["image"].Data.ID}
	case strings.HasPrefix(p, "DELETE /appAssetLibraryPlacements/"):
		delete(s.places, id)
	default:
		s.t.Errorf("asked for %s", p)
		w.WriteHeader(404)
	}
}

var (
	testApp = Resource{ID: "app", Type: "apps"}
	testVer = Resource{ID: "v", Type: "appStoreVersions"}
)

func (s *asc) loc() Resource {
	return Resource{ID: "loc", Type: "appStoreVersionLocalizations", Attributes: s.attrs["loc"]}
}

func TestTexts(t *testing.T) {
	s, a := newASC(t)
	root, ctx := t.TempDir(), context.Background()
	send := func(dry bool) error { return a.UpdateTexts(ctx, testApp, testVer, s.loc(), root, dry) }

	// None, nothing to do.
	if err := send(false); err != nil || len(s.sent) != 0 {
		t.Fatalf("no texts: %v, sent %v", err, s.sent)
	}

	s.attrs["loc"]["keywords"] = "a,b"
	s.attrs["loc"]["marketingUrl"] = "https://left.example"
	put(t, root, "listing/en-CA/description.txt", "\nLine one.\r\n\r\nLine two.\n")
	put(t, root, "listing/en-CA/keywords.txt", "a,b\n")
	put(t, root, "listing/en-CA/support-url.txt", "https://example.com/help\n")
	put(t, root, "listing/en-CA/whats-new.txt", "Everything.")
	put(t, root, "listing/en-CA/subtitle.txt", "A subtitle")
	put(t, root, "listing/fr-FR/description.txt", "Pas celui-ci.")

	// Dry: nothing is sent.
	if err := send(true); err != nil || len(s.sent) != 0 {
		t.Fatalf("dry: %v, sent %v", err, s.sent)
	}
	if err := send(false); err != nil {
		t.Fatal(err)
	}
	if len(s.sent) != 2 {
		t.Fatalf("sent %v", s.sent)
	}
	l := s.attrs["loc"]
	if l["description"] != "Line one.\n\nLine two." || l["supportUrl"] != "https://example.com/help" || l["marketingUrl"] != "https://left.example" {
		t.Errorf("the version's texts: %v", l)
	}
	if l["whatsNew"] != nil {
		t.Error("what's new was sent for a first version, which Apple refuses")
	}
	if i := s.attrs["info-loc"]; i["subtitle"] != "A subtitle" || i["name"] != "Vult" {
		t.Errorf("the app's texts: %v", i)
	}
	// Sent already, sent no more; and what's new from the second version on.
	s.sent, s.versions = nil, 2
	if err := send(false); err != nil || len(s.sent) != 1 || s.attrs["loc"]["whatsNew"] != "Everything." {
		t.Errorf("again: %v, sent %v", err, s.sent)
	}
	// The name is locked while no version is being prepared.
	s.infos = "WAITING_FOR_REVIEW"
	if err := send(false); err == nil || !strings.Contains(err.Error(), "can't be edited") {
		t.Errorf("locked: %v", err)
	}
}

func TestTextsApplesLimits(t *testing.T) {
	for name, c := range map[string]struct{ file, text string }{
		"too long":          {"subtitle.txt", strings.Repeat("a", 31)},
		"empty":             {"description.txt", " \n"},
		"not an address":    {"support-url.txt", "help@example.com"},
		"keywords in bytes": {"keywords.txt", strings.Repeat("é", 60)},
	} {
		s, a := newASC(t)
		root := t.TempDir()
		put(t, root, "listing/en-CA/"+c.file, c.text)
		if _, err := CheckTexts(root, "en-CA"); err == nil {
			t.Errorf("%s: no error", name)
		}
		if err := a.UpdateTexts(context.Background(), testApp, testVer, s.loc(), root, false); err == nil || len(s.sent) != 0 {
			t.Errorf("%s: %v, sent %v", name, err, s.sent)
		}
	}
	// Characters, not bytes, for the rest.
	root := t.TempDir()
	put(t, root, "listing/en-CA/subtitle.txt", strings.Repeat("é", 30))
	if n, err := CheckTexts(root, "en-CA"); n != 1 || err != nil {
		t.Errorf("30 letters: %d %v", n, err)
	}
}

func TestCreatives(t *testing.T) {
	s, a := newASC(t)
	root, ctx := t.TempDir(), context.Background()
	send := func(dry bool) error { return a.UpdateCreatives(ctx, testApp, s.loc(), root, dry) }
	if err := send(false); err != nil || len(s.sent) != 0 {
		t.Fatalf("none: %v, sent %v", err, s.sent)
	}
	picture(t, root, "header.png", 3840, 1646)
	picture(t, root, "search-results.png", 1920, 1280)
	if err := send(true); err != nil || len(s.sent) != 0 {
		t.Fatalf("dry: %v, sent %v", err, s.sent)
	}
	if err := send(false); err != nil {
		t.Fatal(err)
	}
	types := map[string]bool{}
	for _, p := range s.places {
		types[p[0]] = true
	}
	if len(s.places) != 2 || !types["PRODUCT_PAGE_HEADER_ASSET"] || !types["APP_STORE_SEARCH_RESULTS_ASSET"] {
		t.Fatalf("placed: %v", s.places)
	}
	f, _, _ := ReadCreative(root, Creatives[0])
	if s.bytes["img1"] != len(f.Data) {
		t.Errorf("%d bytes arrived of %d", s.bytes["img1"], len(f.Data))
	}

	// The same pictures again: nothing.
	s.sent = nil
	if err := send(false); err != nil || len(s.sent) != 0 {
		t.Fatalf("again: %v, sent %v", err, s.sent)
	}
	// Taken out of its place by hand: put back, without another upload.
	for id, p := range s.places {
		if p[0] == "PRODUCT_PAGE_HEADER_ASSET" {
			delete(s.places, id)
		}
	}
	if err := send(false); err != nil || len(s.sent) != 1 || len(s.images) != 2 || len(s.places) != 2 {
		t.Fatalf("put back: %v, sent %v", err, s.sent)
	}
	// Another picture takes the place of the old one.
	s.sent = nil
	picture(t, root, "search-results.png", 3840, 2560)
	if err := send(false); err != nil || len(s.images) != 3 || len(s.places) != 2 {
		t.Fatalf("replaced: %v, %v", err, s.places)
	}

	// One Apple refuses leaves the old one where it is.
	s.looks, s.refuse = 0, "FAILED"
	picture(t, root, "search-results.png", 2400, 1600)
	before := fmt.Sprint(s.places)
	if err := send(false); err == nil || !strings.Contains(err.Error(), "too dull") || fmt.Sprint(s.places) != before {
		t.Errorf("refused: %v, %v", err, s.places)
	}
	// And sizes it would refuse aren't sent.
	s.sent = nil
	picture(t, root, "header.png", 3840, 1600)
	if err := send(false); err == nil || len(s.sent) != 0 {
		t.Errorf("a wrong size: %v, sent %v", err, s.sent)
	}
}

var _ http.Handler = (*asc)(nil)
