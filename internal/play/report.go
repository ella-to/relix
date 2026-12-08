package play

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Report reads what the Play Console shows about the app, changing
// nothing: every release on every track, reviews with text from the last
// week (all the API keeps), Android vitals per versionCode over days days
// against Play's thresholds, anomalies, crash and ANR clusters, and the
// latest error reports. A section the service account may not read is
// reported with the fix, and the rest still runs. The result is Markdown
// (Markdown) or every API answer as it came (JSON).
func (api *Client) Report(ctx context.Context, days int) (*Report, error) {
	l := api.l
	api.AddScope(scopeReporting)
	if _, err := api.Token(ctx); err != nil {
		return nil, err
	}
	l.OK("signed in as %s for %s", api.email, api.pkg)
	r := &Report{Package: api.pkg, Account: api.email, Generated: time.Now().UTC().Format(time.RFC3339), Days: days, Sections: map[string]json.RawMessage{}, Errors: map[string]string{}}
	reportingOff := false // the Reporting API is off: one error says so, not ten
	// get reads one section; with a key, every page of the list under it,
	// up to max items (0: all).
	get := func(name, method, u string, body map[string]any, key string, max int) json.RawMessage {
		reporting := strings.HasPrefix(u, playReporting)
		if reporting && reportingOff {
			return nil
		}
		var raw json.RawMessage
		var err error
		if key != "" {
			raw, err = api.Pages(ctx, method, u, body, key, max)
		} else {
			err = api.Do(ctx, method, u, nil, nil, 0, &raw)
		}
		if err != nil {
			var pe *Error
			if reporting && errors.As(err, &pe) && pe.Status == 403 && (strings.Contains(pe.Msg, "has not been used") || strings.Contains(pe.Msg, "is disabled")) {
				reportingOff = true
				name = "vitals, anomalies, crashes and ANRs"
			}
			r.Errors[name] = err.Error() + reportHint(err)
			l.Warn("%s: %v", name, err)
			return nil
		}
		r.Sections[name] = raw
		return raw
	}

	l.Step("Releases and reviews")
	if edit, err := api.OpenEdit(ctx); err != nil {
		r.Errors["tracks"] = err.Error() + reportHint(err)
	} else {
		get("tracks", "GET", api.App()+"/edits/"+edit+"/tracks", nil, "", 0)
		api.DeleteEdit(ctx, edit) // only looking
	}
	get("reviews", "GET", api.App()+"/reviews?maxResults=100", nil, "reviews", 500)
	l.OK("tracks and reviews read")

	l.Step("Android vitals")
	rep := playReporting + url.PathEscape(api.pkg)
	for _, m := range vitalMetrics {
		var fresh struct {
			FreshnessInfo struct {
				Freshnesses []struct {
					AggregationPeriod string          `json:"aggregationPeriod"`
					LatestEndTime     json.RawMessage `json:"latestEndTime"`
				} `json:"freshnesses"`
			} `json:"freshnessInfo"`
		}
		raw := get(m.set, "GET", rep+"/"+m.set, nil, "", 0)
		if raw == nil {
			continue
		}
		delete(r.Sections, m.set)
		json.Unmarshal(raw, &fresh)
		var end civil
		for _, f := range fresh.FreshnessInfo.Freshnesses {
			if f.AggregationPeriod == "DAILY" {
				json.Unmarshal(f.LatestEndTime, &end)
			}
		}
		if end.Year == 0 {
			r.Errors[m.set] = "Play has no daily data for it yet"
			continue
		}
		start := end.time().AddDate(0, 0, -days)
		body := map[string]any{
			"timelineSpec": map[string]any{"aggregationPeriod": "DAILY", "startTime": civilOf(start, end.TimeZone), "endTime": end},
			"dimensions":   m.dims,
			"metrics":      m.metrics,
			"pageSize":     10000, // the most a page holds
		}
		get(m.set, "POST", rep+"/"+m.set+":query", body, "rows", 0)
	}
	get("anomalies", "GET", rep+"/anomalies?pageSize=100", nil, "anomalies", 500)
	l.OK("vitals read for the last %d days", days)

	l.Step("Crashes and ANRs")
	from, now := time.Now().UTC().AddDate(0, 0, -days), time.Now().UTC()
	interval := "interval.startTime.year=" + strconv.Itoa(from.Year()) + "&interval.startTime.month=" + strconv.Itoa(int(from.Month())) + "&interval.startTime.day=" + strconv.Itoa(from.Day())
	interval += "&interval.endTime.year=" + strconv.Itoa(now.Year()) + "&interval.endTime.month=" + strconv.Itoa(int(now.Month())) + "&interval.endTime.day=" + strconv.Itoa(now.Day())
	if get("issues", "GET", rep+"/errorIssues:search?pageSize=100&"+interval, nil, "errorIssues", 500) == nil {
		// the interval is optional; some accounts' data refuses one
		delete(r.Errors, "issues")
		get("issues", "GET", rep+"/errorIssues:search?pageSize=100", nil, "errorIssues", 500)
	}
	get("reports", "GET", rep+"/errorReports:search?pageSize=30", nil, "errorReports", 30)
	l.OK("error issues and reports read")
	if len(r.Sections) == 0 {
		return r, errors.New("Google Play answered nothing; see the errors above")
	}
	return r, nil
}

// JSON is the report as every API answer came.
func (r *Report) JSON() []byte {
	b, _ := json.MarshalIndent(r, "", "  ")
	return append(b, '\n')
}

// reportHint says what to change when Google refuses a read.
func reportHint(err error) string {
	var pe *Error
	if !errors.As(err, &pe) {
		return ""
	}
	switch {
	case strings.Contains(strings.ToLower(pe.Msg), "suspended"):
		return " (the app is suspended: only an appeal in the Play Console changes that)"
	case pe.Status == 403 && (strings.Contains(pe.Msg, "has not been used") || strings.Contains(pe.Msg, "is disabled")):
		return " (fix: enable that API in the service account's Google Cloud project; the message has the link)"
	case pe.Status == 401 || pe.Status == 403:
		return " (fix: Play Console > Users and permissions > the service account > give it \"View app information and download bulk reports\" for this app)"
	case pe.Status == 404:
		return " (Play has nothing here for this app yet)"
	}
	return ""
}

type vitalMetric struct {
	set, title string
	metrics    []string
	dims       []string
	rate       string  // the metric judged against the threshold
	bad        float64 // Play's "bad behaviour" threshold for it (0: none)
}

// vitalMetrics are the core vitals and Play's overall bad-behaviour
// thresholds: above them, Play shows the app less and may warn users.
var vitalMetrics = []vitalMetric{
	{set: "crashRateMetricSet", title: "User-perceived crash rate", metrics: []string{"userPerceivedCrashRate", "crashRate", "distinctUsers"}, dims: []string{"versionCode"}, rate: "userPerceivedCrashRate", bad: 0.0109},
	{set: "anrRateMetricSet", title: "User-perceived ANR rate", metrics: []string{"userPerceivedAnrRate", "anrRate", "distinctUsers"}, dims: []string{"versionCode"}, rate: "userPerceivedAnrRate", bad: 0.0047},
	{set: "slowStartRateMetricSet", title: "Slow cold start rate", metrics: []string{"slowStartRate", "distinctUsers"}, dims: []string{"versionCode", "startType"}, rate: "slowStartRate"},
	{set: "slowRenderingRateMetricSet", title: "Slow rendering rate (under 20 fps)", metrics: []string{"slowRenderingRate20Fps", "distinctUsers"}, dims: []string{"versionCode"}, rate: "slowRenderingRate20Fps"},
	{set: "excessiveWakeupRateMetricSet", title: "Excessive wakeup rate", metrics: []string{"excessiveWakeupRate", "distinctUsers"}, dims: []string{"versionCode"}, rate: "excessiveWakeupRate"},
	{set: "stuckBackgroundWakelockRateMetricSet", title: "Stuck background wakelock rate", metrics: []string{"stuckBgWakelockRate", "distinctUsers"}, dims: []string{"versionCode"}, rate: "stuckBgWakelockRate"},
}

// civil is the Reporting API's date-time.
type civil struct {
	Year     int       `json:"year"`
	Month    int       `json:"month"`
	Day      int       `json:"day"`
	Hours    int       `json:"hours,omitempty"`
	TimeZone *timeZone `json:"timeZone,omitempty"`
}

type timeZone struct {
	ID string `json:"id"`
}

func (c civil) time() time.Time {
	return time.Date(c.Year, time.Month(c.Month), c.Day, 0, 0, 0, 0, time.UTC)
}

func civilOf(t time.Time, tz *timeZone) civil {
	return civil{Year: t.Year(), Month: int(t.Month()), Day: t.Day(), TimeZone: tz}
}

// Report is what Report read.
type Report struct {
	Package   string                     `json:"package"`
	Account   string                     `json:"account"`
	Generated string                     `json:"generated"`
	Days      int                        `json:"days"`
	Sections  map[string]json.RawMessage `json:"sections"`
	Errors    map[string]string          `json:"errors,omitempty"`
}

// Markdown is the report for a person or an agent to read.
func (r *Report) Markdown() string {
	var b strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	p("# Google Play report: %s", r.Package)
	p("")
	p("Generated %s by %s. Vitals cover the last %d days. Read-only: nothing in the Play Console was changed.", r.Generated, r.Account, r.Days)
	if len(r.Errors) > 0 {
		p("")
		p("## Could not read")
		p("")
		for _, k := range sortedKeys(r.Errors) {
			p("- **%s**: %s", k, r.Errors[k])
		}
	}
	r.mdTracks(p)
	r.mdVitals(p)
	r.mdAnomalies(p)
	r.mdIssues(p)
	r.mdReports(p)
	r.mdReviews(p)
	return b.String()
}

type printer func(string, ...any)

func (r *Report) mdTracks(p printer) {
	var t struct {
		Tracks []struct {
			Track    string `json:"track"`
			Releases []struct {
				Name         string   `json:"name"`
				Status       string   `json:"status"`
				VersionCodes []string `json:"versionCodes"`
				UserFraction float64  `json:"userFraction"`
				ReleaseNotes []struct {
					Language string `json:"language"`
					Text     string `json:"text"`
				} `json:"releaseNotes"`
			} `json:"releases"`
		} `json:"tracks"`
	}
	if json.Unmarshal(r.Sections["tracks"], &t) != nil {
		return
	}
	p("")
	p("## Releases")
	p("")
	p("| Track | Release | Status | Version codes | Rollout |")
	p("|---|---|---|---|---|")
	for _, tr := range t.Tracks {
		if len(tr.Releases) == 0 {
			p("| %s | — | empty | | |", tr.Track)
		}
		for _, rel := range tr.Releases {
			roll := "100%"
			if rel.UserFraction > 0 {
				roll = fmt.Sprintf("%.1f%%", rel.UserFraction*100)
			}
			p("| %s | %s | %s | %s | %s |", tr.Track, cell(rel.Name), rel.Status, strings.Join(rel.VersionCodes, ", "), roll)
		}
	}
}

// metricRows reads a metric set's answer into per-day rows.
type metricRow struct {
	dims    map[string]string
	metrics map[string]float64
}

func metricRows(raw json.RawMessage) []metricRow {
	var q struct {
		Rows []struct {
			Dimensions []struct {
				Dimension   string `json:"dimension"`
				StringValue string `json:"stringValue"`
				Int64Value  string `json:"int64Value"`
			} `json:"dimensions"`
			Metrics []struct {
				Metric       string `json:"metric"`
				DecimalValue struct {
					Value string `json:"value"`
				} `json:"decimalValue"`
			} `json:"metrics"`
		} `json:"rows"`
	}
	json.Unmarshal(raw, &q)
	var rows []metricRow
	for _, row := range q.Rows {
		mr := metricRow{dims: map[string]string{}, metrics: map[string]float64{}}
		for _, d := range row.Dimensions {
			mr.dims[d.Dimension] = d.StringValue + d.Int64Value
		}
		for _, m := range row.Metrics {
			if v, err := strconv.ParseFloat(m.DecimalValue.Value, 64); err == nil {
				mr.metrics[m.Metric] = v
			}
		}
		rows = append(rows, mr)
	}
	return rows
}

func (r *Report) mdVitals(p printer) {
	header := false
	for _, m := range vitalMetrics {
		raw, ok := r.Sections[m.set]
		if !ok {
			continue
		}
		if !header {
			p("")
			p("## Android vitals")
			p("")
			p("Rates are averaged over the days in the window, weighted by each day's users (close to, not exactly, the Play Console's 28-day figure).")
			header = true
		}
		type agg struct{ sum, users, days float64 }
		by := map[string]*agg{}
		all := &agg{}
		for _, row := range metricRows(raw) {
			if st, ok := row.dims["startType"]; ok && st != "COLD" {
				continue
			}
			v, ok := row.metrics[m.rate]
			if !ok {
				continue
			}
			u := row.metrics["distinctUsers"]
			if u == 0 {
				u = 1
			}
			k := row.dims["versionCode"]
			if by[k] == nil {
				by[k] = &agg{}
			}
			for _, a := range []*agg{by[k], all} {
				a.sum += v * u
				a.users += u
				a.days++
			}
		}
		p("")
		p("### %s", m.title)
		p("")
		if all.users == 0 {
			p("No data in the window.")
			continue
		}
		judge := func(rate float64) string {
			if m.bad == 0 {
				return ""
			}
			if rate > m.bad {
				return fmt.Sprintf(" **over Play's %.2f%% threshold**", m.bad*100)
			}
			return fmt.Sprintf(" (threshold %.2f%%)", m.bad*100)
		}
		p("Overall: %.3f%%%s", all.sum/all.users*100, judge(all.sum/all.users))
		p("")
		p("| versionCode | Rate | User-days | Days |")
		p("|---|---|---|---|")
		keys := make([]string, 0, len(by))
		for k := range by {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { a, _ := strconv.Atoi(keys[i]); b, _ := strconv.Atoi(keys[j]); return a > b })
		for _, k := range keys {
			a := by[k]
			p("| %s | %.3f%%%s | %.0f | %.0f |", k, a.sum/a.users*100, judge(a.sum/a.users), a.users, a.days)
		}
	}
}

func (r *Report) mdAnomalies(p printer) {
	var a struct {
		Anomalies []struct {
			MetricSet string `json:"metricSet"`
			Metric    struct {
				Metric       string                 `json:"metric"`
				DecimalValue struct{ Value string } `json:"decimalValue"`
			} `json:"metric"`
			Dimensions []struct {
				Dimension   string `json:"dimension"`
				StringValue string `json:"stringValue"`
				Int64Value  string `json:"int64Value"`
			} `json:"dimensions"`
			TimelineSpec struct {
				StartTime civil `json:"startTime"`
				EndTime   civil `json:"endTime"`
			} `json:"timelineSpec"`
		} `json:"anomalies"`
	}
	if json.Unmarshal(r.Sections["anomalies"], &a) != nil || len(a.Anomalies) == 0 {
		return
	}
	p("")
	p("## Anomalies Play flagged")
	p("")
	for _, x := range a.Anomalies {
		var dims []string
		for _, d := range x.Dimensions {
			dims = append(dims, d.Dimension+"="+d.StringValue+d.Int64Value)
		}
		p("- %s %s = %s (%s) from %04d-%02d-%02d to %04d-%02d-%02d", strings.TrimSuffix(x.MetricSet[strings.LastIndex(x.MetricSet, "/")+1:], "MetricSet"),
			x.Metric.Metric, x.Metric.DecimalValue.Value, strings.Join(dims, ", "),
			x.TimelineSpec.StartTime.Year, x.TimelineSpec.StartTime.Month, x.TimelineSpec.StartTime.Day,
			x.TimelineSpec.EndTime.Year, x.TimelineSpec.EndTime.Month, x.TimelineSpec.EndTime.Day)
	}
}

type appVersion struct {
	VersionCode string `json:"versionCode"`
}

func (r *Report) mdIssues(p printer) {
	var s struct {
		ErrorIssues []struct {
			Name                string                    `json:"name"`
			Type                string                    `json:"type"`
			Cause               string                    `json:"cause"`
			Location            string                    `json:"location"`
			ErrorReportCount    string                    `json:"errorReportCount"`
			DistinctUsers       string                    `json:"distinctUsers"`
			LastErrorReportTime string                    `json:"lastErrorReportTime"`
			FirstAppVersion     appVersion                `json:"firstAppVersion"`
			LastAppVersion      appVersion                `json:"lastAppVersion"`
			FirstOsVersion      struct{ ApiLevel string } `json:"firstOsVersion"`
			LastOsVersion       struct{ ApiLevel string } `json:"lastOsVersion"`
			IssueURI            string                    `json:"issueUri"`
		} `json:"errorIssues"`
	}
	if _, ok := r.Sections["issues"]; !ok {
		return
	}
	json.Unmarshal(r.Sections["issues"], &s)
	p("")
	p("## Crash and ANR issues")
	p("")
	if len(s.ErrorIssues) == 0 {
		p("None reported in the window.")
		return
	}
	n := func(v string) int64 { x, _ := strconv.ParseInt(v, 10, 64); return x }
	sort.SliceStable(s.ErrorIssues, func(i, j int) bool {
		return n(s.ErrorIssues[i].ErrorReportCount) > n(s.ErrorIssues[j].ErrorReportCount)
	})
	p("| Type | Cause | Location | Reports | Users | Versions | API levels | Last seen |")
	p("|---|---|---|---|---|---|---|---|")
	for _, x := range s.ErrorIssues {
		p("| %s | %s | %s | %s | %s | %s–%s | %s–%s | %s |", x.Type, cell(x.Cause), cell(x.Location), x.ErrorReportCount, x.DistinctUsers,
			x.FirstAppVersion.VersionCode, x.LastAppVersion.VersionCode, x.FirstOsVersion.ApiLevel, x.LastOsVersion.ApiLevel, x.LastErrorReportTime)
	}
}

func (r *Report) mdReports(p printer) {
	var s struct {
		ErrorReports []struct {
			Type        string                    `json:"type"`
			Issue       string                    `json:"issue"`
			EventTime   string                    `json:"eventTime"`
			ReportText  string                    `json:"reportText"`
			AppVersion  appVersion                `json:"appVersion"`
			OsVersion   struct{ ApiLevel string } `json:"osVersion"`
			DeviceModel struct {
				MarketingName string `json:"marketingName"`
				DeviceID      struct {
					BuildBrand  string `json:"buildBrand"`
					BuildDevice string `json:"buildDevice"`
				} `json:"deviceId"`
			} `json:"deviceModel"`
		} `json:"errorReports"`
	}
	if json.Unmarshal(r.Sections["reports"], &s) != nil || len(s.ErrorReports) == 0 {
		return
	}
	p("")
	p("## Latest error reports")
	seen := map[string]int{}
	for _, x := range s.ErrorReports {
		// two samples per issue are enough to see a pattern
		if seen[x.Issue]++; seen[x.Issue] > 2 {
			continue
		}
		dev := x.DeviceModel.MarketingName
		if dev == "" {
			dev = x.DeviceModel.DeviceID.BuildBrand + " " + x.DeviceModel.DeviceID.BuildDevice
		}
		p("")
		p("### %s at %s: versionCode %s, API %s, %s", x.Type, x.EventTime, x.AppVersion.VersionCode, x.OsVersion.ApiLevel, strings.TrimSpace(dev))
		p("")
		p("```")
		p("%s", strings.TrimSpace(limitLines(x.ReportText, 60)))
		p("```")
	}
}

func (r *Report) mdReviews(p printer) {
	var s struct {
		Reviews []struct {
			AuthorName string `json:"authorName"`
			Comments   []struct {
				UserComment *struct {
					Text             string `json:"text"`
					StarRating       int    `json:"starRating"`
					ReviewerLanguage string `json:"reviewerLanguage"`
					Device           string `json:"device"`
					AndroidOsVersion int    `json:"androidOsVersion"`
					AppVersionCode   int    `json:"appVersionCode"`
					LastModified     struct {
						Seconds string `json:"seconds"`
					} `json:"lastModified"`
				} `json:"userComment"`
				DeveloperComment *struct {
					Text string `json:"text"`
				} `json:"developerComment"`
			} `json:"comments"`
		} `json:"reviews"`
	}
	if _, ok := r.Sections["reviews"]; !ok {
		return
	}
	json.Unmarshal(r.Sections["reviews"], &s)
	p("")
	p("## Reviews with text (last 7 days)")
	p("")
	if len(s.Reviews) == 0 {
		p("None. (The API only returns reviews with text from the last week.)")
		return
	}
	stars := map[int]int{}
	for _, rv := range s.Reviews {
		var u, replied = 0, false
		for _, c := range rv.Comments {
			if c.UserComment != nil {
				u = c.UserComment.StarRating
			}
			if c.DeveloperComment != nil {
				replied = true
			}
		}
		stars[u]++
		for _, c := range rv.Comments {
			if uc := c.UserComment; uc != nil {
				when := ""
				if sec, err := strconv.ParseInt(uc.LastModified.Seconds, 10, 64); err == nil {
					when = time.Unix(sec, 0).UTC().Format("2006-01-02")
				}
				reply := ""
				if !replied {
					reply = " · no reply yet"
				}
				p("- %s %d★ · versionCode %d · %s · Android API %d · %s%s: %s", when, uc.StarRating, uc.AppVersionCode, uc.Device, uc.AndroidOsVersion, uc.ReviewerLanguage, reply, oneLine(uc.Text))
			}
		}
	}
	p("")
	p("Stars: 5★ %d · 4★ %d · 3★ %d · 2★ %d · 1★ %d", stars[5], stars[4], stars[3], stars[2], stars[1])
}

func cell(s string) string { return strings.ReplaceAll(oneLine(s), "|", "\\|") }

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func limitLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) <= n {
		return s
	}
	return strings.Join(lines[:n], "\n") + fmt.Sprintf("\n… %d more lines (FORMAT=json has them all)", len(lines)-n)
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
