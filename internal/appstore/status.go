package appstore

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Status reads, and never changes, where an app stands with App Review,
// as Markdown: every App Store version and its state, the review
// submissions (when each was sent, what it holds, how long it has
// waited), the in-app subscriptions' states, and the latest builds. For
// "why has it been waiting so long?": the answer is often here. A
// submission whose items are still READY_FOR_REVIEW was never sent; a
// subscription Ready to Submit isn't in the review; a build is attached
// only for its own version number.
func (a *Client) Status(ctx context.Context, app Resource) (string, error) {
	var b strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	p("# App Store Connect: %s (%s)\n", app.Str("name"), app.Str("bundleId"))
	p("Read %s. Nothing in App Store Connect was changed.\n", time.Now().UTC().Format(time.RFC3339))

	var versions List
	q := url.Values{"filter[platform]": {"IOS"}, "limit": {"10"}}
	if err := a.Do(ctx, "GET", "/v1/apps/"+app.ID+"/appStoreVersions", q, nil, &versions); err != nil {
		return "", err
	}
	p("## Versions\n")
	p("| Version | State | Created | Release |")
	p("|---|---|---|---|")
	for _, v := range versions.Data {
		p("| %s | %s | %s | %s |", v.Str("versionString"), State(v), day(v.Str("createdDate")), v.Str("releaseType"))
	}
	for _, v := range versions.Data {
		var build struct{ Data *Resource }
		if a.Do(ctx, "GET", "/v1/appStoreVersions/"+v.ID+"/build", nil, nil, &build) == nil && build.Data != nil {
			p("\n%s carries build %s (uploaded %s, %s).", v.Str("versionString"), build.Data.Str("version"), day(build.Data.Str("uploadedDate")), build.Data.Str("processingState"))
		}
	}

	var subs List
	q = url.Values{"filter[app]": {app.ID}, "filter[platform]": {"IOS"}, "limit": {"20"}}
	if err := a.Do(ctx, "GET", "/v1/reviewSubmissions", q, nil, &subs); err != nil {
		p("\n(review submissions: %v)", err)
	} else {
		p("\n## Review submissions\n")
		p("| Submitted | State | Items |")
		p("|---|---|---|")
		var waited []string
		for _, s := range subs.Data {
			var items List
			a.Do(ctx, "GET", "/v1/reviewSubmissions/"+s.ID+"/items", nil, nil, &items)
			var states []string
			for _, it := range items.Data {
				states = append(states, it.Str("state"))
			}
			sent := day(s.Str("submittedDate"))
			if sent == "" {
				sent = "(not sent)"
			}
			p("| %s | %s | %d (%s) |", sent, s.Str("state"), len(items.Data), strings.Join(states, ", "))
			if t, err := time.Parse(time.RFC3339, s.Str("submittedDate")); err == nil && (s.Str("state") == "WAITING_FOR_REVIEW" || s.Str("state") == "IN_REVIEW") {
				waited = append(waited, fmt.Sprintf("The submission of %s has been with Apple for %d days (most are reviewed within 1–2).", day(s.Str("submittedDate")), int(time.Since(t).Hours()/24)))
			}
		}
		for _, w := range waited {
			p("\n%s", w)
		}
	}

	var groups List
	if err := a.Do(ctx, "GET", "/v1/apps/"+app.ID+"/subscriptionGroups", nil, nil, &groups); err != nil {
		p("\n(subscriptions: %v)", err)
	} else if len(groups.Data) > 0 {
		p("\n## Subscriptions\n")
		p("| Group | Product | State |")
		p("|---|---|---|")
		for _, g := range groups.Data {
			var subs List
			a.Do(ctx, "GET", "/v1/subscriptionGroups/"+g.ID+"/subscriptions", nil, nil, &subs)
			for _, s := range subs.Data {
				p("| %s | %s | %s |", g.Str("referenceName"), s.Str("productId"), s.Str("state"))
			}
		}
	}

	var builds List
	q = url.Values{"filter[app]": {app.ID}, "sort": {"-uploadedDate"}, "limit": {"5"}, "include": {"preReleaseVersion"}}
	if err := a.Do(ctx, "GET", "/v1/builds", q, nil, &builds); err == nil {
		p("\n## Latest builds\n")
		p("| Build | Uploaded | Processing | Expired |")
		p("|---|---|---|---|")
		for _, b := range builds.Data {
			p("| %s | %s | %s | %s |", b.Str("version"), day(b.Str("uploadedDate")), b.Str("processingState"), b.Str("expired"))
		}
	}
	return b.String(), nil
}

// State is a version's state: appVersionState, or the older appStoreState.
func State(v Resource) string {
	if s := v.Str("appStoreState"); s != "" {
		return s
	}
	return v.Str("appVersionState")
}

func day(s string) string {
	if len(s) >= 10 {
		return s[:10]
	}
	return s
}
