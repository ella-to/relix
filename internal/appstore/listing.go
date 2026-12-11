package appstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"ella.to/relix/internal/images"
)

// The store listing lives in the project, beside the screenshots, so it is
// reviewed like code and sent with a release or on its own:
//
//	<ios.screenshots>/
//	├── listing/<locale>/name.txt              30 characters at most
//	├── listing/<locale>/subtitle.txt          30
//	├── listing/<locale>/promotional-text.txt  170
//	├── listing/<locale>/description.txt       4000
//	├── listing/<locale>/keywords.txt          100, in all
//	├── listing/<locale>/whats-new.txt         4000; not for an app's first version
//	├── listing/<locale>/support-url.txt, marketing-url.txt, privacy-url.txt
//	├── header.png                             3840×1646: the product page's header
//	├── search-results.png                     3:2, 1920×1280 to 3840×2560
//	└── iphone-6.9/*.png ...                   the screenshots (screenshots.go)
//
// Every file is optional: what isn't here is left as App Store Connect has
// it, and what App Store Connect has already isn't sent again.
//
// The API can't fill in App Privacy, and the age rating, price and review
// details are set once: those stay in App Store Connect.

// field is one text of the listing: the file it is in, the API's name for
// it, and the most characters Apple takes (0: a URL).
type field struct {
	File, Attr string
	Max        int
}

// The version's texts, and the app's.
var (
	versionFields = []field{
		{"promotional-text.txt", "promotionalText", 170},
		{"description.txt", "description", 4000},
		{"keywords.txt", "keywords", 100},
		{"support-url.txt", "supportUrl", 0},
		{"marketing-url.txt", "marketingUrl", 0},
		{"whats-new.txt", "whatsNew", 4000},
	}
	appFields = []field{
		{"name.txt", "name", 30},
		{"subtitle.txt", "subtitle", 30},
		{"privacy-url.txt", "privacyPolicyUrl", 0},
	}
)

// readFields reads the texts there are, by their API name, and checks them.
func readFields(dir string, fields []field) (map[string]string, error) {
	got := map[string]string{}
	var errs []error
	for _, f := range fields {
		b, err := os.ReadFile(filepath.Join(dir, f.File))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		s := strings.TrimSpace(strings.ReplaceAll(string(b), "\r\n", "\n"))
		p := filepath.Join(dir, f.File)
		switch n := utf8.RuneCountInString(s); {
		case n == 0:
			errs = append(errs, fmt.Errorf("%s is empty: write it, or remove the file to leave the App Store's", p))
		case f.Max > 0 && n > f.Max:
			errs = append(errs, fmt.Errorf("%s is %d characters; the App Store takes %d", p, n, f.Max))
		case f.Attr == "keywords" && len(s) > f.Max:
			errs = append(errs, fmt.Errorf("%s is %d bytes; the App Store takes %d", p, len(s), f.Max))
		case f.Max == 0:
			if u, err := url.Parse(s); err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
				errs = append(errs, fmt.Errorf("%s is %q, not a web address", p, s))
			}
		}
		got[f.Attr] = s
	}
	return got, errors.Join(errs...)
}

// CheckTexts reads a language's texts and reports how many there are, and
// what Apple would refuse about them.
func CheckTexts(root, locale string) (int, error) {
	dir := filepath.Join(root, "listing", locale)
	a, e1 := readFields(dir, versionFields)
	b, e2 := readFields(dir, appFields)
	return len(a) + len(b), errors.Join(e1, e2)
}

// UpdateTexts sends the texts for loc, the editable version's localization,
// that differ from App Store Connect's. With dry it only says which.
func (a *Client) UpdateTexts(ctx context.Context, app, version, loc Resource, root string, dry bool) error {
	locale := loc.Str("locale")
	dir := filepath.Join(root, "listing", locale)
	texts, e1 := readFields(dir, versionFields)
	info, e2 := readFields(dir, appFields)
	if err := errors.Join(e1, e2); err != nil {
		return err
	}
	if len(texts)+len(info) == 0 {
		a.l.Skip("no texts in %s: left as they are", dir)
		return nil
	}
	if texts["whatsNew"] != "" {
		var versions List
		if err := a.Do(ctx, "GET", "/v1/apps/"+app.ID+"/appStoreVersions", url.Values{"filter[platform]": {"IOS"}, "limit": {"2"}}, nil, &versions); err != nil {
			return err
		}
		if len(versions.Data) < 2 {
			a.l.Skip("whats-new.txt: the App Store shows it from an app's second version on")
			delete(texts, "whatsNew")
		}
	}
	if err := a.updateFields(ctx, loc, versionFields, texts, dry); err != nil {
		return err
	}
	if len(info) == 0 {
		return nil
	}
	il, err := a.infoLocalization(ctx, app, locale)
	if err != nil {
		return err
	}
	return a.updateFields(ctx, il, appFields, info, dry)
}

// infoLocalization is the app's name, subtitle and privacy policy, in
// locale, as the next version will have them.
func (a *Client) infoLocalization(ctx context.Context, app Resource, locale string) (Resource, error) {
	var infos List
	if err := a.Do(ctx, "GET", "/v1/apps/"+app.ID+"/appInfos", nil, nil, &infos); err != nil {
		return Resource{}, err
	}
	for _, i := range infos.Data {
		state := i.Str("state")
		if state == "" {
			state = i.Str("appStoreState")
		}
		if !slices.Contains(Editable, state) {
			continue
		}
		var locs List
		if err := a.All(ctx, "/v1/appInfos/"+i.ID+"/appInfoLocalizations", nil, &locs); err != nil {
			return Resource{}, err
		}
		for _, l := range locs.Data {
			if l.Str("locale") == locale {
				return l, nil
			}
		}
		return Resource{}, fmt.Errorf("the app's name has no %q localization in App Store Connect > App Information", locale)
	}
	return Resource{}, errors.New("the app's name, subtitle and privacy policy can't be edited now: they change with a version being prepared")
}

// updateFields patches the attributes of r that differ from want.
func (a *Client) updateFields(ctx context.Context, r Resource, fields []field, want map[string]string, dry bool) error {
	change := map[string]any{}
	for _, f := range fields {
		v, ok := want[f.Attr]
		if !ok {
			continue
		}
		have := r.Str(f.Attr)
		switch {
		case have == v:
			a.l.Skip("%s: the same already", f.Attr)
			continue
		case have == "":
			a.l.Info("%s: none yet → %s", f.Attr, clip(v))
		default:
			a.l.Info("%s: %s → %s", f.Attr, clip(have), clip(v))
		}
		change[f.Attr] = v
	}
	if len(change) == 0 || dry {
		return nil
	}
	in := map[string]any{"data": map[string]any{"type": r.Type, "id": r.ID, "attributes": change}}
	if err := a.Do(ctx, "PATCH", "/v1/"+r.Type+"/"+r.ID, nil, in, nil); err != nil {
		return err
	}
	a.l.OK("%d text(s) sent", len(change))
	return nil
}

// clip is the start of a text, on one line.
func clip(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 60 {
		return fmt.Sprintf("%q… (%d characters)", string(r[:50]), len(r))
	}
	return fmt.Sprintf("%q", s)
}

// --- the header and the search results' picture ----------------------------

// Creative is a picture for a place of its own on the App Store (iOS 27
// and later), kept in the app's Asset Library.
type Creative struct {
	File      string
	Placement string // Apple's placementType
	What      string
	// Takes reports whether a size is one Apple takes; Sizes says which.
	Takes func(w, h int) bool
	Sizes string
}

// Creatives are the pictures of the product page.
var Creatives = []Creative{
	{"header.png", "PRODUCT_PAGE_HEADER_ASSET", "header",
		func(w, h int) bool { return w == 3840 && h == 1646 }, "3840x1646"},
	{"search-results.png", "APP_STORE_SEARCH_RESULTS_ASSET", "search results",
		func(w, h int) bool { return w*2 == h*3 && w >= 1920 && w <= 3840 }, "3:2, from 1920x1280 to 3840x2560"},
}

// ReadCreative reads and checks a picture; ok is false when there is none.
func ReadCreative(root string, c Creative) (f images.File, ok bool, err error) {
	p := filepath.Join(root, c.File)
	f, err = images.Load(p)
	if errors.Is(err, os.ErrNotExist) {
		return f, false, nil
	}
	if err != nil {
		return f, false, err
	}
	if !c.Takes(f.Width, f.Height) {
		return f, false, fmt.Errorf("%s is %dx%d; the App Store takes %s", p, f.Width, f.Height, c.Sizes)
	}
	return f, true, nil
}

// UpdateCreatives puts the pictures there are in their places on loc. A
// picture App Store Connect shows there already stays. With dry it only
// says what would change.
func (a *Client) UpdateCreatives(ctx context.Context, app, loc Resource, root string, dry bool) error {
	type want struct {
		Creative
		images.File
	}
	var wants []want
	for _, c := range Creatives {
		f, ok, err := ReadCreative(root, c)
		if err != nil {
			return err
		}
		if !ok {
			a.l.Skip("%s: no %s", c.What, c.File)
			continue
		}
		wants = append(wants, want{c, f})
	}
	if len(wants) == 0 {
		return nil
	}
	// What is in each place now. A placement names its picture, and
	// relix names its pictures after their contents.
	var now struct {
		Data []struct {
			ID            string                             `json:"id"`
			Attributes    map[string]any                     `json:"attributes"`
			Relationships map[string]struct{ Data Resource } `json:"relationships"`
		} `json:"data"`
		Included []Resource `json:"included"`
	}
	if err := a.Do(ctx, "GET", "/v1/appStoreVersionLocalizations/"+loc.ID+"/placements", url.Values{"include": {"image"}, "limit": {"200"}}, nil, &now); err != nil {
		return err
	}
	names := map[string]string{}
	for _, r := range now.Included {
		names[r.ID] = r.Str("referenceName")
	}
	for _, w := range wants {
		sum := sha256.Sum256(w.Data)
		name := w.What + " " + hex.EncodeToString(sum[:6])
		var old []string
		same := false
		for _, p := range now.Data {
			if p.Attributes["placementType"] == w.Placement {
				old = append(old, p.ID)
				same = same || names[p.Relationships["image"].Data.ID] == name
			}
		}
		switch {
		case same && len(old) == 1:
			a.l.Skip("%s: App Store Connect already has this picture", w.What)
			continue
		case dry:
			a.l.Info("%s: %d there now; would put %s", w.What, len(old), w.Path)
			continue
		}
		image, err := a.libraryImage(ctx, app, name, w.File)
		if err != nil {
			return fmt.Errorf("%s: %w", w.Path, err)
		}
		for _, id := range old {
			if err := a.Do(ctx, "DELETE", "/v1/appAssetLibraryPlacements/"+id, nil, nil, nil); err != nil {
				return err
			}
		}
		in := map[string]any{"data": map[string]any{
			"type":       "appAssetLibraryPlacements",
			"attributes": map[string]any{"placementType": w.Placement},
			"relationships": map[string]any{
				"image":                       map[string]any{"data": map[string]any{"type": "appAssetLibraryImages", "id": image}},
				"appStoreVersionLocalization": map[string]any{"data": map[string]any{"type": "appStoreVersionLocalizations", "id": loc.ID}},
			},
		}}
		if err := a.Do(ctx, "POST", "/v1/appAssetLibraryPlacements", nil, in, nil); err != nil {
			return err
		}
		a.l.OK("%s: %s is in place", w.What, filepath.Base(w.Path))
	}
	return nil
}

// Asset Library states in which a picture is on its way, and in which it
// is no use.
var (
	libraryWaiting = []string{"", "AWAITING_UPLOAD", "UPLOAD_COMPLETE"}
	libraryUseless = []string{"FAILED", "REJECTED", "ARCHIVED"}
)

// libraryImage is the Asset Library's picture called name, uploaded if it
// isn't there, and ready to be placed.
func (a *Client) libraryImage(ctx context.Context, app Resource, name string, f images.File) (string, error) {
	var lib struct{ Data Resource }
	if err := a.Do(ctx, "GET", "/v1/apps/"+app.ID+"/assetLibrary", nil, nil, &lib); err != nil {
		return "", err
	}
	var have List
	if err := a.Do(ctx, "GET", "/v1/appAssetLibraries/"+lib.Data.ID+"/images", url.Values{"filter[referenceName]": {name}, "limit": {"20"}}, nil, &have); err != nil {
		return "", err
	}
	for _, r := range have.Data {
		if st := r.Str("state"); r.Str("referenceName") == name && !slices.Contains(libraryWaiting, st) && !slices.Contains(libraryUseless, st) {
			a.l.Skip("%s is in the Asset Library already", filepath.Base(f.Path))
			return r.ID, nil
		}
	}
	in := map[string]any{"data": map[string]any{
		"type": "appAssetLibraryImages",
		"attributes": map[string]any{
			"category": "CREATIVE_ASSETS", "fileName": filepath.Base(f.Path), "fileSize": len(f.Data), "referenceName": name,
		},
		"relationships": map[string]any{"assetLibrary": map[string]any{"data": map[string]any{"type": "appAssetLibraries", "id": lib.Data.ID}}},
	}}
	var made struct {
		Data struct {
			ID         string `json:"id"`
			Attributes struct {
				UploadOperations []uploadOperation `json:"uploadOperations"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := a.Do(ctx, "POST", "/v1/appAssetLibraryImages", nil, in, &made); err != nil {
		return "", err
	}
	id := made.Data.ID
	if err := a.putParts(ctx, made.Data.Attributes.UploadOperations, f.Data); err != nil {
		return id, err
	}
	commit := map[string]any{"data": map[string]any{"type": "appAssetLibraryImages", "id": id, "attributes": map[string]any{"uploaded": true}}}
	if err := a.Do(ctx, "PATCH", "/v1/appAssetLibraryImages/"+id, nil, commit, nil); err != nil {
		return id, err
	}
	deadline := time.Now().Add(5 * time.Minute)
	for {
		var got struct {
			Data struct {
				Attributes struct {
					State        string                                        `json:"state"`
					StateDetails []struct{ Code, Description, Message string } `json:"stateDetails"`
				} `json:"attributes"`
			} `json:"data"`
		}
		if err := a.Do(ctx, "GET", "/v1/appAssetLibraryImages/"+id, nil, nil, &got); err != nil {
			return id, err
		}
		st := got.Data.Attributes
		switch {
		case slices.Contains(libraryUseless, st.State):
			var why []string
			for _, d := range st.StateDetails {
				why = append(why, strings.TrimSpace(d.Code+": "+d.Description+d.Message))
			}
			return id, fmt.Errorf("Apple refused it (%s): %s", st.State, strings.Join(why, "; "))
		case !slices.Contains(libraryWaiting, st.State):
			a.l.OK("%s accepted", filepath.Base(f.Path))
			return id, nil
		case time.Now().After(deadline):
			return id, fmt.Errorf("still %s after 5 minutes", st.State)
		}
		select {
		case <-ctx.Done():
			return id, ctx.Err()
		case <-time.After(a.poll):
		}
	}
}
