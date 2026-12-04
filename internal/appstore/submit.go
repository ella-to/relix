package appstore

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
)

// Builds: a processed build for a store version and build number, or the
// newest processed one.

// FindBuild is the app's processed build number build (0: the newest
// processed one), with its version (CFBundleShortVersionString).
func (a *Client) FindBuild(ctx context.Context, appID string, build int) (Resource, string, error) {
	q := url.Values{"filter[app]": {appID}, "filter[processingState]": {"VALID"}, "sort": {"-uploadedDate"}, "limit": {"1"}, "include": {"preReleaseVersion"}}
	if build > 0 {
		q.Set("filter[version]", strconv.Itoa(build))
	}
	var got struct {
		Data     []Resource `json:"data"`
		Included []Resource `json:"included"`
	}
	if err := a.Do(ctx, "GET", "/v1/builds", q, nil, &got); err != nil {
		return Resource{}, "", err
	}
	if len(got.Data) == 0 {
		if build > 0 {
			return Resource{}, "", fmt.Errorf("no processed build %d: is it uploaded, and has Apple finished processing it?", build)
		}
		return Resource{}, "", errors.New("no processed build: upload one with `relix ios release`")
	}
	version := ""
	for _, inc := range got.Included {
		if inc.Type == "preReleaseVersions" {
			version = inc.Str("version")
		}
	}
	return got.Data[0], version, nil
}

// SubmitPlan is what Submit will do.
type SubmitPlan struct {
	Version       Resource // the App Store version to submit
	Build         Resource
	BuildVersion  string // the build's CFBundleShortVersionString
	RenameVersion bool   // the version's number changes to the build's
}

// PlanSubmit pairs the editable version with a processed build. A build is
// offered only for its own version number, so when they differ the
// version's number is changed to the build's.
func (a *Client) PlanSubmit(ctx context.Context, appID string, build int) (SubmitPlan, error) {
	v, err := a.EditableVersion(ctx, appID)
	if err != nil {
		return SubmitPlan{}, err
	}
	b, bv, err := a.FindBuild(ctx, appID, build)
	if err != nil {
		return SubmitPlan{}, err
	}
	return SubmitPlan{Version: v, Build: b, BuildVersion: bv, RenameVersion: bv != "" && bv != v.Str("versionString")}, nil
}

// Submit carries a plan out: the version renamed if it must be, the
// build attached, and the version sent to App Review (a review submission
// made, or the open one reused, the version added to it, and submitted).
func (a *Client) Submit(ctx context.Context, appID string, p SubmitPlan) error {
	if p.RenameVersion {
		in := map[string]any{"data": map[string]any{"type": "appStoreVersions", "id": p.Version.ID,
			"attributes": map[string]any{"versionString": p.BuildVersion}}}
		if err := a.Do(ctx, "PATCH", "/v1/appStoreVersions/"+p.Version.ID, nil, in, nil); err != nil {
			return err
		}
		a.l.OK("version %s is now %s, the build's", p.Version.Str("versionString"), p.BuildVersion)
	}
	in := map[string]any{"data": map[string]any{"type": "builds", "id": p.Build.ID}}
	if err := a.Do(ctx, "PATCH", "/v1/appStoreVersions/"+p.Version.ID+"/relationships/build", nil, in, nil); err != nil {
		return err
	}
	a.l.OK("build %s attached", p.Build.Str("version"))

	// An open submission (made in App Store Connect and never sent) is
	// reused: Apple allows one at a time.
	var subs List
	q := url.Values{"filter[app]": {appID}, "filter[platform]": {"IOS"}, "filter[state]": {"READY_FOR_REVIEW"}}
	if err := a.Do(ctx, "GET", "/v1/reviewSubmissions", q, nil, &subs); err != nil {
		return err
	}
	sub := ""
	if len(subs.Data) > 0 {
		sub = subs.Data[0].ID
		a.l.Info("reusing the open review submission %s", sub)
	} else {
		in := map[string]any{"data": map[string]any{
			"type":          "reviewSubmissions",
			"attributes":    map[string]any{"platform": "IOS"},
			"relationships": map[string]any{"app": map[string]any{"data": map[string]any{"type": "apps", "id": appID}}},
		}}
		var made struct{ Data Resource }
		if err := a.Do(ctx, "POST", "/v1/reviewSubmissions", nil, in, &made); err != nil {
			return err
		}
		sub = made.Data.ID
	}
	item := map[string]any{"data": map[string]any{
		"type": "reviewSubmissionItems",
		"relationships": map[string]any{
			"reviewSubmission": map[string]any{"data": map[string]any{"type": "reviewSubmissions", "id": sub}},
			"appStoreVersion":  map[string]any{"data": map[string]any{"type": "appStoreVersions", "id": p.Version.ID}},
		},
	}}
	err := a.Do(ctx, "POST", "/v1/reviewSubmissionItems", nil, item, nil)
	var ae *Error
	if errors.As(err, &ae) && ae.Status == 409 {
		a.l.Skip("the version is already in the submission")
	} else if err != nil {
		return err
	}
	send := map[string]any{"data": map[string]any{"type": "reviewSubmissions", "id": sub, "attributes": map[string]any{"submitted": true}}}
	if err := a.Do(ctx, "PATCH", "/v1/reviewSubmissions/"+sub, nil, send, nil); err != nil {
		return err
	}
	a.l.OK("sent to App Review")
	return nil
}
