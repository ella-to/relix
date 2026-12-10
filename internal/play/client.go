// Package play is the Google Play Developer API (and the Reporting API),
// signed in as a Google Cloud service account the Play Console has
// invited: edits, bundle uploads, tracks, the store listing, and a
// read-only report of releases, vitals, crashes and reviews.
package play

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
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
	"maps"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

// Client is the API for one app.
type Client struct {
	email    string
	key      *rsa.PrivateKey
	tokenURI string
	scope    string // space-separated OAuth scopes
	pkg      string
	l        *out.Logger
	http     *http.Client

	tok string
	exp time.Time
}

const (
	playBase   = "https://androidpublisher.googleapis.com/androidpublisher/v3/applications/"
	playUpload = "https://androidpublisher.googleapis.com/upload/androidpublisher/v3/applications/"
	// playReporting is the Play Developer Reporting API: Android vitals
	// (crash and ANR rates, error issues and reports) and anomalies.
	playReporting = "https://playdeveloperreporting.googleapis.com/v1beta1/apps/"

	// The pages to fix things on.
	URLConsole      = "https://play.google.com/console"
	URLUsers        = "https://play.google.com/console/users-and-permissions"
	URLPublisherAPI = "https://console.cloud.google.com/apis/library/androidpublisher.googleapis.com"
	URLServiceAccts = "https://console.cloud.google.com/iam-admin/serviceaccounts"

	scopePublisher = "https://www.googleapis.com/auth/androidpublisher"
	scopeReporting = "https://www.googleapis.com/auth/playdeveloperreporting"
)

// New signs in with a service account JSON key, for the app pkg.
func New(l *out.Logger, account []byte, pkg string) (*Client, error) {
	var sa struct {
		Type        string `json:"type"`
		ClientEmail string `json:"client_email"`
		PrivateKey  string `json:"private_key"`
		TokenURI    string `json:"token_uri"`
	}
	if err := json.Unmarshal(account, &sa); err != nil {
		return nil, fmt.Errorf("the service account file is not JSON: %w", err)
	}
	if sa.Type != "service_account" || sa.ClientEmail == "" || sa.PrivateKey == "" {
		return nil, errors.New("the service account file is not a service account key (Google Cloud > IAM > Service accounts > Keys > Add key > JSON)")
	}
	block, _ := pem.Decode([]byte(sa.PrivateKey))
	if block == nil {
		return nil, errors.New("the service account's private_key is not PEM")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("the service account's private_key does not parse: %w", err)
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("the service account's private_key is not RSA")
	}
	if sa.TokenURI == "" {
		sa.TokenURI = "https://oauth2.googleapis.com/token"
	}
	return &Client{email: sa.ClientEmail, key: rk, tokenURI: sa.TokenURI, scope: scopePublisher, pkg: pkg, l: l,
		http: &http.Client{Timeout: 0}}, nil // uploads are big; each call has its own deadline
}

// token trades a signed JWT for an access token, renewed before it ends.
func (p *Client) Token(ctx context.Context) (string, error) {
	if p.tok != "" && time.Until(p.exp) > 5*time.Minute {
		return p.tok, nil
	}
	now := time.Now()
	seg := func(v any) string { b, _ := json.Marshal(v); return base64.RawURLEncoding.EncodeToString(b) }
	signing := seg(map[string]any{"alg": "RS256", "typ": "JWT"}) + "." + seg(map[string]any{
		"iss": p.email, "scope": p.scope,
		"aud": p.tokenURI, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	})
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, p.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	form := url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
		"assertion":  {signing + "." + base64.RawURLEncoding.EncodeToString(sig)},
	}
	var raw []byte
	var resp *http.Response
	for attempt := 0; ; attempt++ {
		tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		req, _ := http.NewRequestWithContext(tctx, "POST", p.tokenURI, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		p.l.Starting("Google sign-in as %s", p.email)
		start := time.Now()
		var err error
		resp, err = p.http.Do(req)
		status := 0
		if err == nil {
			raw, _ = io.ReadAll(resp.Body)
			resp.Body.Close()
			status = resp.StatusCode
			p.l.Call("Google sign-in as %s → %s (%s)", p.email, resp.Status, out.Since(start))
		}
		cancel()
		// Signing in changes nothing: as safe to repeat as a GET.
		if err != nil || status >= 300 {
			if wait, ok := retry.After(ctx, attempt, http.MethodGet, status, err, ""); ok {
				p.l.Warn("Google sign-in: retrying in %s", wait.Round(time.Second))
				if retry.Sleep(ctx, wait) == nil {
					continue
				}
			}
		}
		if err != nil {
			return "", fmt.Errorf("Google sign-in: %w", err)
		}
		break
	}
	if resp.StatusCode != 200 {
		return "", out.Fix(fmt.Errorf("Google refused the service account (%s): %s", resp.Status, strings.TrimSpace(string(raw))), URLServiceAccts,
			"the key may have been deleted: the service account > Keys > Add key > JSON, then `relix vault set android.play.service_account --file <it>`")
	}
	var t struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &t); err != nil {
		return "", err
	}
	p.tok, p.exp = t.AccessToken, now.Add(time.Duration(t.ExpiresIn)*time.Second)
	return p.tok, nil
}

// Error is the API refusing a call.
type Error struct {
	Status int
	Msg    string
}

func (e *Error) Error() string { return e.Msg }

// Do calls the API. body may be JSON (in) or a raw upload (r, with size),
// sent as application/octet-stream: an App Bundle.
func (p *Client) Do(ctx context.Context, method, u string, in any, r io.Reader, size int64, result any) error {
	return p.do(ctx, method, u, in, r, size, "application/octet-stream", result)
}

// do is Do with the raw upload's content type: images must be image/*.
// A call refused for too many requests, or failing on Google's side when
// it is safe to repeat, is tried again (package retry); a raw upload only
// when it can be read again from the start (images, not the bundle).
func (p *Client) do(ctx context.Context, method, u string, in any, r io.Reader, size int64, rawType string, result any) error {
	var payload []byte
	if in != nil && r == nil {
		payload, _ = json.Marshal(in)
	}
	rewind, canRewind := r.(io.Seeker)
	timeout := time.Minute
	if r != nil {
		timeout = 30 * time.Minute
	}
	short := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(u, playUpload), playBase), playReporting)
	for attempt := 0; ; attempt++ {
		raw, status, retryAfter, err := p.send(ctx, method, u, short, payload, r, size, rawType, timeout)
		if err == nil && status < 300 {
			if result != nil && len(raw) > 0 {
				return json.Unmarshal(raw, result)
			}
			return nil
		}
		if r == nil || canRewind {
			if wait, ok := retry.After(ctx, attempt, method, status, err, retryAfter); ok {
				p.l.Warn("Google Play %s: retrying in %s", or(http.StatusText(status), "no answer"), wait.Round(time.Second))
				if retry.Sleep(ctx, wait) == nil {
					if canRewind {
						rewind.Seek(0, io.SeekStart)
					}
					continue
				}
			}
		}
		if err != nil {
			return fmt.Errorf("Google Play %s %s: %w", method, short, err)
		}
		var e struct {
			Error struct{ Message string } `json:"error"`
		}
		json.Unmarshal(raw, &e)
		msg := e.Error.Message
		if msg == "" {
			msg = strings.TrimSpace(string(raw))
		}
		return &Error{Status: status, Msg: fmt.Sprintf("Google Play said %d: %s", status, msg)}
	}
}

// send makes one call, logged: the answer, its status and Retry-After.
func (p *Client) send(ctx context.Context, method, u, short string, payload []byte, r io.Reader, size int64, rawType string, timeout time.Duration) ([]byte, int, string, error) {
	tok, err := p.Token(ctx)
	if err != nil {
		return nil, 0, "", err
	}
	var body io.Reader
	ctype := ""
	switch {
	case r != nil:
		body, ctype = r, rawType
	case payload != nil:
		body, ctype = bytes.NewReader(payload), "application/json"
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, 0, "", err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if r != nil {
		req.ContentLength = size
	}
	p.l.Starting("Google Play %s %s", method, short)
	start := time.Now()
	resp, err := p.http.Do(req)
	if err != nil {
		p.l.Call("Google Play %s %s: %v", method, short, err)
		return nil, 0, "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	p.l.Call("Google Play %s %s → %s (%s)", method, short, resp.Status, out.Since(start))
	return raw, resp.StatusCode, resp.Header.Get("Retry-After"), nil
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// maxPages bounds Pages.
const maxPages = 20

// Pages calls a list method page after page, merging the items under key,
// until there is no next page or there are max of them (0: no limit). The
// page token goes as androidpublisher's token, the Reporting API's
// pageToken, or a POST body's pageToken.
func (p *Client) Pages(ctx context.Context, method, u string, body map[string]any, key string, max int) (json.RawMessage, error) {
	var first map[string]json.RawMessage
	var items []json.RawMessage
	next := ""
	for page := 0; page < maxPages; page++ {
		pu, pb := u, body
		if next != "" {
			if method == http.MethodGet {
				param, sep := "token", "?"
				if strings.HasPrefix(u, playReporting) {
					param = "pageToken"
				}
				if strings.Contains(u, "?") {
					sep = "&"
				}
				pu = u + sep + param + "=" + url.QueryEscape(next)
			} else {
				pb = maps.Clone(body)
				pb["pageToken"] = next
			}
		}
		var in any
		if pb != nil {
			in = pb
		}
		var m map[string]json.RawMessage
		if err := p.Do(ctx, method, pu, in, nil, 0, &m); err != nil {
			return nil, err
		}
		if first == nil {
			first = m
		}
		var got []json.RawMessage
		json.Unmarshal(m[key], &got)
		items = append(items, got...)
		if next = nextToken(m); next == "" || max > 0 && len(items) >= max {
			break
		}
	}
	if first == nil {
		first = map[string]json.RawMessage{}
	}
	if max > 0 && len(items) > max {
		items = items[:max]
	}
	if len(items) > 0 {
		first[key], _ = json.Marshal(items)
	}
	delete(first, "nextPageToken")
	delete(first, "tokenPagination")
	return json.Marshal(first)
}

// nextToken is a list answer's next page: nextPageToken, or
// tokenPagination.nextPageToken (reviews).
func nextToken(m map[string]json.RawMessage) string {
	var tok string
	if json.Unmarshal(m["nextPageToken"], &tok) == nil && tok != "" {
		return tok
	}
	var tp struct {
		NextPageToken string `json:"nextPageToken"`
	}
	json.Unmarshal(m["tokenPagination"], &tp)
	return tp.NextPageToken
}

func (p *Client) App() string { return playBase + p.pkg }

// OpenEdit starts a Play edit: every change goes into one, and nothing is
// live until it is committed.
func (p *Client) OpenEdit(ctx context.Context) (string, error) {
	var e struct{ ID string }
	err := p.Do(ctx, "POST", p.App()+"/edits", map[string]any{}, nil, 0, &e)
	var pe *Error
	if errors.As(err, &pe) {
		switch {
		case pe.Status == 404:
			err = out.Fix(fmt.Errorf("Google Play has no app %s yet, or the service account can't see it: %w", p.pkg, err), URLConsole,
				"1. Play Console > Create app, with package "+p.pkg,
				"2. the very first bundle goes up by hand: `relix build android`, then",
				"   Testing > Internal testing > Create new release > upload the .aab it prints",
				"3. after that, `relix release android` does every release")
		case strings.Contains(strings.ToLower(pe.Msg), "suspended"):
			err = out.Fix(fmt.Errorf("Google Play has suspended %s; nothing can change until an appeal reinstates it: %w", p.pkg, err), URLConsole,
				"Play Console > Policy status > the suspension > Appeal (see docs/store-review.md)",
				"don't publish it again under a new package name: Google treats that as evading the suspension")
		case pe.Status == 403 && (strings.Contains(pe.Msg, "has not been used") || strings.Contains(pe.Msg, "is disabled")):
			err = out.Fix(fmt.Errorf("the Google Play Android Developer API is off in the service account's Cloud project: %w", err), URLPublisherAPI,
				"enable it (in the project the service account belongs to), wait a few minutes, run again")
		case pe.Status == 401 || pe.Status == 403:
			err = out.Fix(fmt.Errorf("the service account %s is not allowed into this Play account: %w", p.email, err), URLUsers,
				"Play Console > Users and permissions > Invite new users > "+p.email+",",
				"with access to "+p.pkg+" and the Release permissions; access can take a day to start working")
		}
	}
	return e.ID, err
}

// DeleteEdit throws an edit away: nothing in it reaches Play.
func (p *Client) DeleteEdit(ctx context.Context, id string) {
	if err := p.Do(ctx, "DELETE", p.App()+"/edits/"+id, nil, nil, 0, nil); err != nil {
		p.l.Debug("deleting edit %s: %v", id, err)
	}
}

// HighestVersionCode is the highest versionCode uploaded so far (0: none).
func (p *Client) HighestVersionCode(ctx context.Context, edit string) (int64, error) {
	var b struct {
		Bundles []struct{ VersionCode int64 } `json:"bundles"`
	}
	if err := p.Do(ctx, "GET", p.App()+"/edits/"+edit+"/bundles", nil, nil, 0, &b); err != nil {
		return 0, err
	}
	var top int64
	for _, x := range b.Bundles {
		top = max(top, x.VersionCode)
	}
	return top, nil
}

// DescribeTrack logs what the track has on it now.
func (p *Client) DescribeTrack(ctx context.Context, edit, track string) {
	var t struct {
		Releases []struct {
			Name         string   `json:"name"`
			Status       string   `json:"status"`
			VersionCodes []string `json:"versionCodes"`
		} `json:"releases"`
	}
	if err := p.Do(ctx, "GET", p.App()+"/edits/"+edit+"/tracks/"+track, nil, nil, 0, &t); err != nil {
		p.l.Info("track %q: nothing on it yet", track)
		return
	}
	for _, r := range t.Releases {
		p.l.Info("track %q now: %q, %s, version codes %s", track, r.Name, r.Status, strings.Join(r.VersionCodes, ", "))
	}
}

// UploadBundle sends the .aab, logging progress every 10%.
func (p *Client) UploadBundle(ctx context.Context, edit, path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	fi, _ := f.Stat()
	pr := &progress{r: f, total: fi.Size(), l: p.l, start: time.Now()}
	var out struct {
		VersionCode int64  `json:"versionCode"`
		Sha256      string `json:"sha256"`
	}
	u := playUpload + p.pkg + "/edits/" + edit + "/bundles?uploadType=media"
	if err := p.Do(ctx, "POST", u, nil, pr, fi.Size(), &out); err != nil {
		return 0, "", err
	}
	return out.VersionCode, out.Sha256, nil
}

type progress struct {
	r     io.Reader
	total int64
	sent  atomic.Int64
	shown int64
	l     *out.Logger
	start time.Time
}

func (p *progress) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	sent := p.sent.Add(int64(n))
	if pct := sent * 100 / max(p.total, 1); pct >= p.shown+10 || sent == p.total && p.shown < 100 {
		p.shown = pct - pct%10
		rate := float64(sent) / max(time.Since(p.start).Seconds(), 0.001) / (1 << 20)
		p.l.Line("    ↑ %s of %s (%d%%), %.1f MB/s", out.MB(sent), out.MB(p.total), pct, rate)
	}
	return n, err
}

// Release is one release on a track.
type Release struct {
	Name, Status string
	Code         int64
	// Notes, in Language (the listing's), are what's new.
	Notes, Language string
	// Fraction is the share of users a staged rollout (inProgress) reaches.
	Fraction float64
}

// ErrNoFraction: a staged rollout without its share of users.
var ErrNoFraction = errors.New("a staged rollout (status inProgress) needs the share of users it reaches: --rollout 0.1 is 10%")

// Release puts the version code on the track.
func (p *Client) Release(ctx context.Context, edit, track string, r Release) error {
	rel := map[string]any{"name": r.Name, "versionCodes": []string{fmt.Sprint(r.Code)}, "status": r.Status}
	switch {
	case r.Status == "inProgress" && (r.Fraction <= 0 || r.Fraction >= 1):
		return ErrNoFraction
	case r.Status == "inProgress" || r.Status == "halted" && r.Fraction > 0:
		rel["userFraction"] = r.Fraction
	}
	if r.Notes != "" {
		rel["releaseNotes"] = []map[string]string{{"language": r.Language, "text": r.Notes}}
	}
	body := map[string]any{"track": track, "releases": []any{rel}}
	return p.Do(ctx, "PUT", p.App()+"/edits/"+edit+"/tracks/"+track, body, nil, 0, nil)
}

// commit commits the edit: with notForReview, Play waits for "Send for
// review" in the Console.
func (p *Client) commit(ctx context.Context, edit string, notForReview bool) error {
	u := p.App() + "/edits/" + edit + ":commit"
	if notForReview {
		u += "?changesNotSentForReview=true"
	}
	return p.Do(ctx, "POST", u, map[string]any{}, nil, 0, nil)
}

// Commit commits the edit, which sends its changes for review. With
// Managed publishing on, Play wants them sent by hand: then it commits
// without, and says so.
func (p *Client) Commit(ctx context.Context, edit string) error {
	err := p.commit(ctx, edit, false)
	var pe *Error
	if errors.As(err, &pe) && strings.Contains(pe.Msg, "changesNotSentForReview") {
		p.l.Warn("Play wants these changes sent for review by hand")
		p.l.Hint("committing without sending them; then Play Console > Publishing overview > Send for review")
		err = p.commit(ctx, edit, true)
	}
	return err
}

// Email is the service account signed in as.
func (p *Client) Email() string { return p.email }

// AddScope asks for another OAuth scope (the Reporting API's) at sign-in.
func (p *Client) AddScope(scope string) { p.scope += " " + scope; p.tok = "" }
