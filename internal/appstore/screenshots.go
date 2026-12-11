package appstore

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"ella.to/relix/internal/images"
)

// Display is a folder of screenshots and the App Store display type it
// fills, with the sizes Apple takes there (portrait or landscape).
type Display struct {
	Dir, Type string
	Sizes     [][2]int
}

// Displays are the screenshot sets a phone and tablet app needs today.
// Apple requires the 6.9" iPhone set (and 13" iPad set for iPad apps) and
// scales them down for smaller screens; the others are optional.
var Displays = []Display{
	{"iphone-6.9", "APP_IPHONE_67", [][2]int{{1320, 2868}, {1290, 2796}, {1260, 2736}}},
	{"iphone-6.5", "APP_IPHONE_65", [][2]int{{1284, 2778}, {1242, 2688}}},
	{"iphone-6.3", "APP_IPHONE_61", [][2]int{{1206, 2622}, {1179, 2556}}},
	{"ipad-13", "APP_IPAD_PRO_3GEN_129", [][2]int{{2064, 2752}, {2048, 2732}}},
}

// Shot is one screenshot ready to send.
type Shot struct {
	images.File
	MD5 string
}

// ReadShots reads a display's folder: 0 to 10 PNGs in name order, each a
// size the display takes, as 8-bit RGB.
func ReadShots(dir string, d Display) ([]Shot, error) {
	files, err := images.Dir(dir)
	if err != nil {
		return nil, err
	}
	if len(files) > 10 {
		return nil, fmt.Errorf("%s has %d screenshots; the App Store takes up to 10", dir, len(files))
	}
	var out []Shot
	for _, f := range files {
		ok := false
		for _, s := range d.Sizes {
			ok = ok || f.Width == s[0] && f.Height == s[1] || f.Width == s[1] && f.Height == s[0]
		}
		if !ok {
			return nil, fmt.Errorf("%s is %dx%d; %s takes %v", f.Path, f.Width, f.Height, d.Dir, d.Sizes)
		}
		sum := md5.Sum(f.Data)
		out = append(out, Shot{File: f, MD5: hex.EncodeToString(sum[:])})
	}
	return out, nil
}

// Editable states: a version's screenshots, build and text may change
// only while it is being prepared, or after a rejection (by App Review,
// or by the developer with Remove from Review).
var Editable = []string{"PREPARE_FOR_SUBMISSION", "DEVELOPER_REJECTED", "REJECTED", "METADATA_REJECTED", "INVALID_BINARY"}

// ErrLocked: no version can be edited now.
var ErrLocked = errors.New("no App Store version can be edited now: one waiting for review or in review is locked; remove it from review in App Store Connect, or make a new version")

// EditableVersion is the app's iOS version that can be edited now.
func (a *Client) EditableVersion(ctx context.Context, appID string) (Resource, error) {
	var versions List
	q := url.Values{"filter[platform]": {"IOS"}, "filter[appVersionState]": {strings.Join(Editable, ",")}, "limit": {"10"}}
	if err := a.Do(ctx, "GET", "/v1/apps/"+appID+"/appStoreVersions", q, nil, &versions); err != nil {
		return Resource{}, err
	}
	for _, v := range versions.Data {
		a.l.Info("version %s: %s", v.Str("versionString"), State(v))
	}
	for _, v := range versions.Data {
		if slices.Contains(Editable, State(v)) {
			return v, nil
		}
	}
	return Resource{}, ErrLocked
}

// Localization is the version's localization for locale; empty locale
// is the app's primary language, else the only one there is.
func (a *Client) Localization(ctx context.Context, app, version Resource, locale string) (Resource, error) {
	var locs List
	if err := a.All(ctx, "/v1/appStoreVersions/"+version.ID+"/appStoreVersionLocalizations", nil, &locs); err != nil {
		return Resource{}, err
	}
	asked := locale
	if locale == "" {
		locale = app.Str("primaryLocale")
	}
	var all []string
	for _, l := range locs.Data {
		all = append(all, l.Str("locale"))
		if l.Str("locale") == locale {
			return l, nil
		}
	}
	if asked == "" && len(locs.Data) == 1 {
		return locs.Data[0], nil
	}
	return Resource{}, fmt.Errorf("version %s has no %q localization; it has %s: set ios.locale to one of them",
		version.Str("versionString"), locale, strings.Join(all, ", "))
}

// ShotPlan is what UploadShots will do for one display.
type ShotPlan struct {
	Display Display
	Set     string // the set's ID; empty when it has to be made
	Shots   []Shot
	Have    int // screenshots App Store Connect has in the set now
}

// PlanShots compares each folder under root with the localization's sets:
// a set App Store Connect already has (same pictures, same order) needs
// nothing; the rest are returned to upload.
func (a *Client) PlanShots(ctx context.Context, loc Resource, root string) ([]ShotPlan, error) {
	var sets List
	if err := a.All(ctx, "/v1/appStoreVersionLocalizations/"+loc.ID+"/appScreenshotSets", nil, &sets); err != nil {
		return nil, err
	}
	have := map[string]string{}
	for _, s := range sets.Data {
		have[s.Str("screenshotDisplayType")] = s.ID
	}
	var plans []ShotPlan
	for _, d := range Displays {
		shots, err := ReadShots(filepath.Join(root, d.Dir), d)
		if err != nil {
			return nil, err
		}
		if len(shots) == 0 {
			continue
		}
		p := ShotPlan{Display: d, Set: have[d.Type], Shots: shots}
		if p.Set != "" {
			var cur struct {
				Data []struct {
					Attributes struct {
						SourceFileChecksum string `json:"sourceFileChecksum"`
					} `json:"attributes"`
				} `json:"data"`
			}
			if err := a.Do(ctx, "GET", "/v1/appScreenshotSets/"+p.Set+"/appScreenshots", nil, nil, &cur); err != nil {
				return nil, err
			}
			p.Have = len(cur.Data)
			same := len(cur.Data) == len(shots)
			for i := 0; same && i < len(shots); i++ {
				same = cur.Data[i].Attributes.SourceFileChecksum == shots[i].MD5
			}
			if same {
				a.l.Skip("%s (%s): App Store Connect already has these %d screenshots", d.Dir, d.Type, len(shots))
				continue
			}
			a.l.Info("%s (%s): %d on App Store Connect, %d here, not the same: replacing them", d.Dir, d.Type, p.Have, len(shots))
		} else {
			a.l.Info("%s (%s): none on App Store Connect yet: %d to upload", d.Dir, d.Type, len(shots))
		}
		plans = append(plans, p)
	}
	return plans, nil
}

// UploadShots carries out a plan: the set made if missing, emptied if
// not, every screenshot uploaded, and the set put in order.
func (a *Client) UploadShots(ctx context.Context, loc Resource, p ShotPlan) error {
	if p.Set == "" {
		in := map[string]any{"data": map[string]any{
			"type":       "appScreenshotSets",
			"attributes": map[string]any{"screenshotDisplayType": p.Display.Type},
			"relationships": map[string]any{"appStoreVersionLocalization": map[string]any{
				"data": map[string]any{"type": "appStoreVersionLocalizations", "id": loc.ID},
			}},
		}}
		var made struct{ Data Resource }
		if err := a.Do(ctx, "POST", "/v1/appScreenshotSets", nil, in, &made); err != nil {
			return err
		}
		p.Set = made.Data.ID
	} else {
		var cur List
		if err := a.Do(ctx, "GET", "/v1/appScreenshotSets/"+p.Set+"/appScreenshots", nil, nil, &cur); err != nil {
			return err
		}
		for _, s := range cur.Data {
			if err := a.Do(ctx, "DELETE", "/v1/appScreenshots/"+s.ID, nil, nil, nil); err != nil {
				return err
			}
		}
	}
	var ids []map[string]string
	for _, s := range p.Shots {
		id, err := a.uploadShot(ctx, p.Set, s)
		if err != nil {
			return fmt.Errorf("%s: %w", s.Path, err)
		}
		ids = append(ids, map[string]string{"type": "appScreenshots", "id": id})
	}
	return a.Do(ctx, "PATCH", "/v1/appScreenshotSets/"+p.Set+"/relationships/appScreenshots", nil, map[string]any{"data": ids}, nil)
}

// uploadOperation is one part of a file, and where Apple wants it.
type uploadOperation struct {
	Method         string `json:"method"`
	URL            string `json:"url"`
	Offset, Length int
	RequestHeaders []struct{ Name, Value string } `json:"requestHeaders"`
}

// putParts sends a reserved file's parts where Apple says.
func (a *Client) putParts(ctx context.Context, ops []uploadOperation, data []byte) error {
	for _, op := range ops {
		if op.Offset < 0 || op.Length < 0 || op.Offset > len(data) {
			return fmt.Errorf("Apple asked for a part at %d of a %d-byte file", op.Offset, len(data))
		}
		req, err := http.NewRequestWithContext(ctx, op.Method, op.URL, bytes.NewReader(data[op.Offset:min(op.Offset+op.Length, len(data))]))
		if err != nil {
			return err
		}
		for _, h := range op.RequestHeaders {
			req.Header.Set(h.Name, h.Value)
		}
		resp, err := a.http.Do(req)
		if err != nil {
			return err
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode >= 300 {
			return fmt.Errorf("uploading a part: %s", resp.Status)
		}
	}
	return nil
}

// uploadShot is Apple's three steps for one file: reserve it, send its
// parts where Apple says, and commit it with its MD5; then wait until
// Apple has accepted it.
func (a *Client) uploadShot(ctx context.Context, set string, s Shot) (string, error) {
	in := map[string]any{"data": map[string]any{
		"type":       "appScreenshots",
		"attributes": map[string]any{"fileName": filepath.Base(s.Path), "fileSize": len(s.Data)},
		"relationships": map[string]any{"appScreenshotSet": map[string]any{
			"data": map[string]any{"type": "appScreenshotSets", "id": set},
		}},
	}}
	var made struct {
		Data struct {
			ID         string `json:"id"`
			Attributes struct {
				UploadOperations []uploadOperation `json:"uploadOperations"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := a.Do(ctx, "POST", "/v1/appScreenshots", nil, in, &made); err != nil {
		return "", err
	}
	id := made.Data.ID
	if err := a.putParts(ctx, made.Data.Attributes.UploadOperations, s.Data); err != nil {
		return id, err
	}
	commit := map[string]any{"data": map[string]any{
		"type": "appScreenshots", "id": id,
		"attributes": map[string]any{"uploaded": true, "sourceFileChecksum": s.MD5},
	}}
	if err := a.Do(ctx, "PATCH", "/v1/appScreenshots/"+id, nil, commit, nil); err != nil {
		return id, err
	}
	deadline := time.Now().Add(3 * time.Minute)
	for {
		var got struct {
			Data struct {
				Attributes struct {
					AssetDeliveryState struct {
						State  string `json:"state"`
						Errors []struct {
							Code, Description string
						} `json:"errors"`
					} `json:"assetDeliveryState"`
				} `json:"attributes"`
			} `json:"data"`
		}
		if err := a.Do(ctx, "GET", "/v1/appScreenshots/"+id, nil, nil, &got); err != nil {
			return id, err
		}
		st := got.Data.Attributes.AssetDeliveryState
		switch st.State {
		case "COMPLETE":
			a.l.OK("%s accepted", filepath.Base(s.Path))
			return id, nil
		case "FAILED":
			var why []string
			for _, e := range st.Errors {
				why = append(why, strings.TrimSpace(e.Code+": "+e.Description))
			}
			return id, fmt.Errorf("Apple refused it: %s", strings.Join(why, "; "))
		}
		if time.Now().After(deadline) {
			return id, fmt.Errorf("still %s after 3 minutes", st.State)
		}
		select {
		case <-ctx.Done():
			return id, ctx.Err()
		case <-time.After(a.poll):
		}
	}
}
