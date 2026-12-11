// Package appstore is the App Store Connect API, signed in with an API key
// (Users and Access > Integrations > App Store Connect API): apps, builds,
// TestFlight, review status, screenshots and review submissions.
package appstore

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"ella.to/relix/internal/out"
	"ella.to/relix/internal/retry"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Client is the API, as one key.
type Client struct {
	base          string // ascBase; a test server in tests
	keyID, issuer string
	key           *ecdsa.PrivateKey
	l             *out.Logger
	http          *http.Client
	poll          time.Duration // between looks at a file Apple is processing

	tok string
	exp time.Time
}

const ascBase = "https://api.appstoreconnect.apple.com"

// URLKeys is where the API keys are made, and URLApps the apps.
const (
	URLKeys = "https://appstoreconnect.apple.com/access/integrations/api"
	URLApps = "https://appstoreconnect.apple.com/apps"
)

// New signs in with the key: its ID, its issuer and the .p8 file.
func New(l *out.Logger, keyID, issuer string, pemKey []byte) (*Client, error) {
	block, _ := pem.Decode(pemKey)
	if block == nil {
		return nil, errors.New("the .p8 key is not PEM: download it again from App Store Connect")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("the .p8 key does not parse: %w", err)
	}
	ec, ok := k.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("the .p8 key is not an App Store Connect (EC) key")
	}
	return &Client{base: ascBase, keyID: keyID, issuer: issuer, key: ec, l: l, http: &http.Client{Timeout: 60 * time.Second}, poll: 2 * time.Second}, nil
}

// token is a JWT good for 15 minutes (Apple allows 20), made afresh when
// the last is about to run out.
func (a *Client) token() (string, error) {
	if a.tok != "" && time.Until(a.exp) > 2*time.Minute {
		return a.tok, nil
	}
	now := time.Now()
	exp := now.Add(15 * time.Minute)
	seg := func(v any) string { b, _ := json.Marshal(v); return base64.RawURLEncoding.EncodeToString(b) }
	signing := seg(map[string]any{"alg": "ES256", "kid": a.keyID, "typ": "JWT"}) + "." +
		seg(map[string]any{"iss": a.issuer, "iat": now.Unix(), "exp": exp.Unix(), "aud": "appstoreconnect-v1"})
	sum := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, a.key, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	a.tok, a.exp = signing+"."+base64.RawURLEncoding.EncodeToString(sig), exp
	return a.tok, nil
}

// Resource is one object of the API.
type Resource struct {
	ID         string         `json:"id"`
	Type       string         `json:"type"`
	Attributes map[string]any `json:"attributes"`
}

// Str is an attribute as a string.
func (r Resource) Str(k string) string {
	switch v := r.Attributes[k].(type) {
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

// List is a page of them.
type List struct {
	Data  []Resource `json:"data"`
	Links struct {
		Next string `json:"next"`
	} `json:"links"`
}

// maxPages bounds All: 50 pages is thousands of resources.
const maxPages = 50

// All gets every page of a list, following links.next.
func (a *Client) All(ctx context.Context, path string, q url.Values, list *List) error {
	*list = List{}
	next := path
	for page := 0; next != "" && page < maxPages; page++ {
		var l List
		if err := a.Do(ctx, "GET", next, q, nil, &l); err != nil {
			return err
		}
		list.Data = append(list.Data, l.Data...)
		next, q = l.Links.Next, nil // the next link carries the query
	}
	return nil
}

// Do calls the API, logging the call and how it went. path is from the
// API's root, or a whole URL (a list's next page). A call refused for
// too many requests, or failing on Apple's side when it is safe to
// repeat, is tried again (package retry).
func (a *Client) Do(ctx context.Context, method, path string, q url.Values, in, result any) error {
	u := path
	if !strings.HasPrefix(path, "https://") && !strings.HasPrefix(path, "http://") {
		u = a.base + path
	}
	path = strings.TrimPrefix(u, a.base)
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var payload []byte
	if in != nil {
		payload, _ = json.Marshal(in)
	}
	for attempt := 0; ; attempt++ {
		tok, err := a.token()
		if err != nil {
			return err
		}
		var body io.Reader
		if payload != nil {
			body = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(ctx, method, u, body)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		a.l.Starting("App Store Connect %s %s", method, path)
		start := time.Now()
		resp, err := a.http.Do(req)
		if err != nil {
			a.l.Call("App Store Connect %s %s: %v", method, path, err)
			if wait, ok := retry.After(ctx, attempt, method, 0, err, ""); ok {
				a.l.Warn("retrying in %s", wait.Round(time.Second))
				if retry.Sleep(ctx, wait) == nil {
					continue
				}
			}
			return fmt.Errorf("App Store Connect %s %s: %w", method, path, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		a.l.Call("App Store Connect %s %s → %s (%s)", method, path, resp.Status, out.Since(start))
		if resp.StatusCode >= 300 {
			if wait, ok := retry.After(ctx, attempt, method, resp.StatusCode, nil, resp.Header.Get("Retry-After")); ok {
				a.l.Warn("App Store Connect answered %s: retrying in %s", resp.Status, wait.Round(time.Second))
				if retry.Sleep(ctx, wait) == nil {
					continue
				}
			}
			return apiError(resp.StatusCode, raw)
		}
		if result != nil && len(raw) > 0 {
			return json.Unmarshal(raw, result)
		}
		return nil
	}
}

// Error is the API refusing a call.
type Error struct {
	Status int
	Msg    string
}

func (e *Error) Error() string { return e.Msg }

// Already reports whether err is a 409 Conflict saying the thing is
// already done. Apple answers 409 for invalid data too, which must not
// pass for done.
func Already(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == 409 && strings.Contains(strings.ToLower(e.Msg), "already")
}

func apiError(status int, raw []byte) error {
	var e struct {
		Errors []struct{ Code, Title, Detail string } `json:"errors"`
	}
	json.Unmarshal(raw, &e)
	var parts []string
	for _, x := range e.Errors {
		parts = append(parts, strings.TrimSpace(x.Title+": "+x.Detail))
	}
	msg := strings.Join(parts, "; ")
	if msg == "" {
		msg = strings.TrimSpace(string(raw))
	}
	err := &Error{Status: status, Msg: fmt.Sprintf("App Store Connect said %d: %s", status, msg)}
	switch status {
	case 401:
		return out.Fix(err, URLKeys, "the key ID, issuer ID or .p8 key is wrong, or the key was revoked: compare them with Team Keys")
	case 403:
		return out.Fix(err, URLKeys, "the API key's role is too low: give it Admin (or App Manager with Certificates, Identifiers & Profiles)")
	}
	return err
}

// EnsureBundleID registers the bundle ID with Apple if it is not yet.
func (a *Client) EnsureBundleID(ctx context.Context, identifier, name string) error {
	var list List
	q := url.Values{"filter[identifier]": {identifier}, "limit": {"200"}}
	if err := a.Do(ctx, "GET", "/v1/bundleIds", q, nil, &list); err != nil {
		return err
	}
	for _, b := range list.Data {
		if b.Str("identifier") == identifier {
			a.l.OK("bundle ID %s is registered (%s, platform %s)", identifier, b.ID, b.Str("platform"))
			return nil
		}
	}
	a.l.Info("bundle ID %s is not registered yet: registering it", identifier)
	in := map[string]any{"data": map[string]any{"type": "bundleIds", "attributes": map[string]any{
		"identifier": identifier, "name": name, "platform": "IOS",
	}}}
	var made struct{ Data Resource }
	if err := a.Do(ctx, "POST", "/v1/bundleIds", nil, in, &made); err != nil {
		return err
	}
	a.l.OK("registered bundle ID %s (%s)", identifier, made.Data.ID)
	return nil
}

// FindApp is the App Store Connect app with this bundle ID, if made.
func (a *Client) FindApp(ctx context.Context, bundle string) (Resource, bool, error) {
	var list List
	if err := a.Do(ctx, "GET", "/v1/apps", url.Values{"filter[bundleId]": {bundle}}, nil, &list); err != nil {
		return Resource{}, false, err
	}
	for _, app := range list.Data {
		if app.Str("bundleId") == bundle {
			return app, true, nil
		}
	}
	return Resource{}, false, nil
}

// LatestBuild is the most recently uploaded build: its number and date.
func (a *Client) LatestBuild(ctx context.Context, appID string) (number, uploaded string, err error) {
	var list List
	q := url.Values{"filter[app]": {appID}, "sort": {"-uploadedDate"}, "limit": {"1"}}
	if err := a.Do(ctx, "GET", "/v1/builds", q, nil, &list); err != nil {
		return "", "", err
	}
	if len(list.Data) == 0 {
		return "", "", nil
	}
	return list.Data[0].Str("version"), list.Data[0].Str("uploadedDate"), nil
}

// WaitBuild polls until App Store Connect has processed the build.
func (a *Client) WaitBuild(ctx context.Context, appID, store string, build int, timeout time.Duration) (Resource, error) {
	v := struct{ store, build string }{store, strconv.Itoa(build)}
	deadline := time.Now().Add(timeout)
	start := time.Now()
	last := ""
	q := url.Values{
		"filter[app]":                       {appID},
		"filter[version]":                   {v.build},
		"filter[preReleaseVersion.version]": {v.store},
		"limit":                             {"1"},
	}
	for {
		var list List
		if err := a.Do(ctx, "GET", "/v1/builds", q, nil, &list); err != nil {
			return Resource{}, err
		}
		state := "NOT VISIBLE YET"
		var b Resource
		if len(list.Data) > 0 {
			b = list.Data[0]
			state = b.Str("processingState")
		}
		if state != last {
			a.l.Info("build %s (%s): %s after %s", v.build, v.store, state, out.Since(start))
			last = state
		}
		switch state {
		case "VALID":
			return b, nil
		case "FAILED", "INVALID":
			return b, fmt.Errorf("App Store Connect marked build %s %s; Apple emails the reason to the account holder", v.build, state)
		}
		if time.Now().After(deadline) {
			return b, fmt.Errorf("build %s still %s after %s; it may finish later (watch TestFlight), or raise ios.wait_minutes", v.build, state, out.Since(start))
		}
		a.l.Hint("… waiting 30s (Apple usually takes 5–20 minutes; %s so far)", out.Since(start))
		select {
		case <-ctx.Done():
			return b, ctx.Err()
		case <-time.After(30 * time.Second):
		}
	}
}

// Distribute adds the build to the named TestFlight groups, and sends it
// to beta review when any of them is external (testers outside the team).
func (a *Client) Distribute(ctx context.Context, appID, buildID string, names []string) error {
	var groups List
	q := url.Values{"limit": {"200"}}
	if err := a.All(ctx, "/v1/apps/"+appID+"/betaGroups", q, &groups); err != nil {
		return err
	}
	byName := map[string]Resource{}
	var all []string
	for _, g := range groups.Data {
		byName[strings.ToLower(g.Str("name"))] = g
		kind := "external"
		if g.Str("isInternalGroup") == "true" {
			kind = "internal"
		}
		all = append(all, fmt.Sprintf("%q (%s)", g.Str("name"), kind))
	}
	a.l.Info("TestFlight groups on this app: %s", strings.Join(all, ", "))
	external := false
	for _, name := range names {
		g, ok := byName[strings.ToLower(name)]
		if !ok {
			a.l.Warn("no TestFlight group named %q; create it in App Store Connect > TestFlight, or fix ios.testflight_groups", name)
			continue
		}
		in := map[string]any{"data": []map[string]any{{"type": "builds", "id": buildID}}}
		err := a.Do(ctx, "POST", "/v1/betaGroups/"+g.ID+"/relationships/builds", nil, in, nil)
		switch {
		case Already(err):
			a.l.Skip("group %q already has this build", name)
		case err != nil:
			return err
		default:
			a.l.OK("build added to TestFlight group %q", name)
		}
		if g.Str("isInternalGroup") != "true" {
			external = true
		}
	}
	if !external {
		return nil
	}
	a.l.Info("an external group is on the list: submitting the build for TestFlight beta review")
	in := map[string]any{"data": map[string]any{
		"type":          "betaAppReviewSubmissions",
		"relationships": map[string]any{"build": map[string]any{"data": map[string]any{"type": "builds", "id": buildID}}},
	}}
	err := a.Do(ctx, "POST", "/v1/betaAppReviewSubmissions", nil, in, nil)
	switch {
	case Already(err):
		a.l.Skip("already submitted for beta review")
	case err != nil:
		a.l.Warn("beta review submission failed: %v", err)
		a.l.Hint("fill in TestFlight > Test Information (contact, beta description, review notes) once, then run again")
	default:
		a.l.OK("submitted for TestFlight beta review; Apple usually answers within a day")
	}
	return nil
}
