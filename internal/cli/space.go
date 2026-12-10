package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/urfave/cli/v3"

	"ella.to/relix/internal/out"
	"ella.to/relix/internal/sim"
)

func spaceCommands() []*cli.Command {
	return []*cli.Command{
		{
			Name: "space", Aliases: []string{"du"}, ArgsUsage: "[ios|android]",
			Usage:  "what each device and OS version takes on disk, which are running, and when each was last used",
			Action: devicesSpace,
		},
		{
			Name: "prune", Aliases: []string{"clean"}, ArgsUsage: "[ios|android]",
			Usage: "free disk space: delete devices not used for a while (never running ones), and with --images the OS versions no device uses",
			Flags: []cli.Flag{
				&cli.StringFlag{Name: "unused", Value: "30d", Usage: "delete devices not used for this long: 30d, 2w, 12h; 0 for every device not running"},
				&cli.BoolFlag{Name: "images", Usage: "also uninstall the OS versions no remaining device uses (the most space; download again with relix devices download)"},
				&cli.BoolFlag{Name: "dry-run", Usage: "show what would go, and change nothing"},
				&cli.BoolFlag{Name: "yes", Aliases: []string{"y"}, Usage: "don't ask"},
			},
			Action: devicesPrune,
		},
		{
			Name: "gc", ArgsUsage: "[ios|android]",
			Usage: "remove every device never used or unused for a day (never running ones), then list them and the space freed; no questions",
			Flags: []cli.Flag{
				&cli.StringFlag{Name: "older", Value: "1d", Usage: "remove devices unused for this long: 1d, 12h, 1w"},
				&cli.BoolFlag{Name: "images", Usage: "also uninstall the OS versions no remaining device uses"},
				&cli.BoolFlag{Name: "dry-run", Usage: "show what would go, and change nothing"},
			},
			Action: devicesGC,
		},
	}
}

// storageOf measures a platform's devices and OS versions.
func storageOf(p string) (sim.Storage, sim.AndroidTools, error) {
	if p == sim.IOS {
		s, err := sim.IOSStorage()
		return s, sim.AndroidTools{}, err
	}
	t, err := sim.AndroidReady()
	if err != nil {
		return sim.Storage{}, t, err
	}
	return sim.AndroidStorage(t), t, nil
}

func devicesSpace(ctx context.Context, cmd *cli.Command) error {
	ps, err := platformsOf(cmd.Args().Slice())
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	defer w.Flush()
	paint := func(style, s string) string { return out.Paint(os.Stdout, style, s) }
	var total, prunable, prunableImages int64
	for i, p := range ps {
		if i > 0 {
			fmt.Fprintln(w)
		}
		s, _, err := storageOf(p)
		if err != nil {
			fmt.Fprintln(w, paint(out.StyleBold, platformTitle[p]))
			problem(w, err)
			continue
		}
		total += s.Total()
		fmt.Fprintf(w, "%s\t\t%s\t\n", paint(out.StyleBold, platformTitle[p]), paint(out.StyleBold, size(s.Total())))
		if len(s.Devices) == 0 {
			fmt.Fprintln(w, "  no devices")
		}
		for _, d := range s.Devices {
			mark := " "
			if d.Running {
				mark = paint(out.StyleOK, "●")
			}
			fmt.Fprintf(w, "  %s %s\t%s\t%s\t%s\n", mark, d.Name, osLabel(d), size(d.Size), used(d))
		}
		for _, d := range s.Broken {
			fmt.Fprintf(w, "  %s %s\t%s\t%s\t%s\n", paint(out.StyleWarn, "!"), d.Name, d.OS, size(d.Size), paint(out.StyleWarn, "its iOS is gone"))
		}
		if len(s.Images) > 0 {
			fmt.Fprintf(w, "  %s\n", paint(out.StyleDim, map[string]string{sim.IOS: "iOS versions", sim.Android: "system images"}[p]))
		}
		for _, img := range s.Images {
			users := fmt.Sprintf("%d devices", img.Users)
			switch img.Users {
			case 1:
				users = "1 device"
			case 0:
				users = paint(out.StyleWarn, "no device uses it")
			}
			if !img.Deletable {
				users += paint(out.StyleDim, " (inside Xcode)")
			}
			fmt.Fprintf(w, "    %s\t\t%s\t%s\n", img.Name, size(img.Size), users)
		}
		cutoff := time.Now().AddDate(0, 0, -30)
		prunable += sim.PlanPrune(s, cutoff, false).Frees()
		prunableImages += sim.PlanPrune(s, cutoff, true).Frees()
	}
	w.Flush()
	fmt.Printf("\n%s in all.", size(total))
	if prunableImages == 0 {
		fmt.Println(" Every device was used in the last 30 days, and every OS version is in use.")
		return nil
	}
	fmt.Println(" To free space:")
	if prunable > 0 {
		fmt.Printf("  relix devices prune            devices unused for 30 days: %s\n", size(prunable))
	}
	if prunableImages > prunable {
		fmt.Printf("  relix devices prune --images   ...and the OS versions no device uses: %s\n", size(prunableImages))
	}
	fmt.Println(paint(out.StyleDim, "  (prune shows what goes and asks first; running devices are never touched)"))
	return nil
}

func devicesPrune(ctx context.Context, cmd *cli.Command) error {
	return prune(cmd, cmd.String("unused"), "devices-prune", true)
}

func devicesGC(ctx context.Context, cmd *cli.Command) error {
	return prune(cmd, cmd.String("older"), "devices-gc", false)
}

// removal is one device or OS version a prune deleted, or failed to.
type removal struct {
	platform, name, os, why string
	size                    int64
	err                     error
}

// prune deletes the devices not used for unused (and with --images, the
// OS versions no device left uses), asking first when ask, then lists
// what went and the space freed. A failure doesn't stop the rest.
func prune(cmd *cli.Command, unused, logName string, ask bool) (err error) {
	ps, err := platformsOf(cmd.Args().Slice())
	if err != nil {
		return err
	}
	age, err := parseAge(unused)
	if err != nil {
		return err
	}
	cutoff := time.Now().Add(-age)

	type platformPlan struct {
		p     string
		plan  sim.Plan
		tools sim.AndroidTools
	}
	var plans []platformPlan
	var frees int64
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	for _, p := range ps {
		s, t, err := storageOf(p)
		if err != nil {
			problem(w, err)
			continue
		}
		plan := sim.PlanPrune(s, cutoff, cmd.Bool("images"))
		if plan.Empty() {
			continue
		}
		plans = append(plans, platformPlan{p, plan, t})
		frees += plan.Frees()
		if !ask && !cmd.Bool("dry-run") {
			continue // gc lists what it removed at the end
		}
		fmt.Fprintln(w, out.Paint(os.Stdout, out.StyleBold, platformTitle[p]))
		for _, d := range plan.Devices {
			fmt.Fprintf(w, "  %s\t%s\t%s\t%s\n", d.Name, osLabel(d), size(d.Size), used(d))
		}
		for _, d := range plan.Broken {
			fmt.Fprintf(w, "  %s\t%s\t%s\t%s\n", d.Name, d.OS, size(d.Size), "its iOS is gone")
		}
		for _, img := range plan.Images {
			fmt.Fprintf(w, "  %s\t\t%s\t%s\n", img.Name, size(img.Size), "no device left uses it")
		}
	}
	w.Flush()
	if len(plans) == 0 {
		what := "devices never used or unused for " + unused
		if cmd.Bool("images") {
			what += ", or OS versions no device uses"
		}
		fmt.Printf("Nothing to remove: no %s (running devices are never removed).\n", what)
		return nil
	}
	if ask || cmd.Bool("dry-run") {
		fmt.Printf("\nThis frees %s.", size(frees))
		if !cmd.Bool("images") {
			fmt.Print(" --images also uninstalls the OS versions no device uses.")
		}
		fmt.Println()
	}
	if cmd.Bool("dry-run") {
		fmt.Println("Dry run: nothing deleted.")
		return nil
	}
	if ask && !confirm(cmd.Bool("yes"), "Delete these, with their apps and data?") {
		return errors.New("nothing deleted")
	}

	r := devicesRun(cmd, logName, len(plans))
	defer func() { err = r.l.Done(err) }()
	var done []removal
	try := func(rm removal, what string, del func() error) {
		r.l.Begin("%s %s", what, rm.name)
		if rm.err = del(); rm.err != nil {
			r.l.Fail("%s: %v", rm.name, rm.err)
			r.l.Explain(rm.err)
		} else {
			r.l.OK("%s (%s)", rm.name, size(rm.size))
		}
		done = append(done, rm)
	}
	for _, pp := range plans {
		r.l.Step("%s", platformTitle[pp.p])
		for _, d := range pp.plan.Devices {
			try(removal{platformName[pp.p], d.Name, osLabel(d), ago(d.LastUsed), d.Size, nil}, "deleting", func() error {
				if d.Platform == sim.IOS {
					return sim.DeleteIOS(r.l, d)
				}
				return sim.DeleteAndroid(r.l, pp.tools, d)
			})
		}
		if len(pp.plan.Broken) > 0 {
			n := sim.Plan{Broken: pp.plan.Broken}.Frees()
			name := fmt.Sprintf("%d simulators whose iOS is gone", len(pp.plan.Broken))
			try(removal{platformName[pp.p], name, "", "iOS gone", n, nil}, "deleting", func() error { return sim.DeleteBrokenIOS(r.l) })
		}
		for _, img := range pp.plan.Images {
			try(removal{platformName[pp.p], img.Name, "", "unused OS", img.Size, nil}, "uninstalling", func() error {
				return sim.DeleteImage(r.l, pp.tools, img)
			})
		}
	}
	return r.summary(done)
}

// summary lists what a prune removed and the space it freed, then what
// it couldn't.
func (r *run) summary(done []removal) error {
	var freed int64
	var ok, failed []removal
	for _, d := range done {
		if d.err != nil {
			failed = append(failed, d)
			continue
		}
		ok = append(ok, d)
		freed += d.size
	}
	r.l.Title("Freed %s: %d removed", size(freed), len(ok))
	wName, wOS := 0, 0
	for _, d := range ok {
		wName, wOS = max(wName, len([]rune(d.name))), max(wOS, len(d.os))
	}
	for _, d := range ok {
		r.l.Line("  %-8s %-*s  %-*s  %8s  %s", d.platform, wName, d.name, wOS, d.os, size(d.size), d.why)
	}
	if len(failed) == 0 {
		return nil
	}
	var names []string
	for _, d := range failed {
		names = append(names, d.name)
	}
	return fmt.Errorf("%d not removed (see above): %s", len(failed), strings.Join(names, ", "))
}

// parseAge reads 30d, 2w, 12h, 90m, or 0.
func parseAge(s string) (time.Duration, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "0" {
		return 0, nil
	}
	for suffix, unit := range map[string]time.Duration{"d": 24 * time.Hour, "w": 7 * 24 * time.Hour} {
		if n, err := strconv.Atoi(strings.TrimSuffix(s, suffix)); err == nil && strings.HasSuffix(s, suffix) && n >= 0 {
			return time.Duration(n) * unit, nil
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("--unused %q: a time like 30d, 2w or 12h", s)
	}
	return d, nil
}

// size is n bytes as people read them, in decimal units as Finder shows.
func size(n int64) string {
	switch {
	case n >= 1e9:
		return fmt.Sprintf("%.1f GB", float64(n)/1e9)
	case n >= 1e6:
		return fmt.Sprintf("%.0f MB", float64(n)/1e6)
	case n >= 1e3:
		return fmt.Sprintf("%.0f KB", float64(n)/1e3)
	}
	return fmt.Sprintf("%d B", n)
}

// used says when a device was last used.
func used(d sim.Device) string {
	if d.Running {
		return out.Paint(os.Stdout, out.StyleOK, "running")
	}
	return ago(d.LastUsed)
}

func ago(t time.Time) string {
	if t.IsZero() {
		return "never used"
	}
	days := int(time.Since(t).Hours() / 24)
	switch {
	case days < 1:
		return "today"
	case days == 1:
		return "yesterday"
	case days < 60:
		return fmt.Sprintf("%d days ago", days)
	case days < 730:
		return fmt.Sprintf("%d months ago", days/30)
	}
	return fmt.Sprintf("%d years ago", days/365)
}

func osLabel(d sim.Device) string {
	if d.Platform == sim.IOS {
		return "iOS " + d.OS
	}
	return fmt.Sprintf("Android %s (API %d)", d.OS, d.API)
}
