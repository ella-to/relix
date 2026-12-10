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

func devicesPrune(ctx context.Context, cmd *cli.Command) (err error) {
	ps, err := platformsOf(cmd.Args().Slice())
	if err != nil {
		return err
	}
	age, err := parseAge(cmd.String("unused"))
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
		what := "devices unused for " + cmd.String("unused")
		if cmd.Bool("images") {
			what += ", or OS versions no device uses"
		}
		fmt.Printf("Nothing to prune: no %s.\n", what)
		return nil
	}
	fmt.Printf("\nThis frees %s.", size(frees))
	if !cmd.Bool("images") {
		fmt.Print(" --images also uninstalls the OS versions no device uses.")
	}
	fmt.Println()
	if cmd.Bool("dry-run") {
		fmt.Println("Dry run: nothing deleted.")
		return nil
	}
	if !confirm(cmd.Bool("yes"), "Delete these, with their apps and data?") {
		return errors.New("nothing deleted")
	}

	r := devicesRun(cmd, "devices-prune", len(plans))
	defer func() { err = r.l.Done(err) }()
	var freed int64
	for _, pp := range plans {
		r.l.Step("%s", platformTitle[pp.p])
		for _, d := range pp.plan.Devices {
			r.l.Begin("deleting %s", d.Name)
			if d.Platform == sim.IOS {
				err = sim.DeleteIOS(r.l, d)
			} else {
				err = sim.DeleteAndroid(r.l, pp.tools, d)
			}
			if err != nil {
				return err
			}
			freed += d.Size
			r.l.OK("deleted %s (%s)", d.Name, size(d.Size))
		}
		if len(pp.plan.Broken) > 0 {
			r.l.Begin("deleting the %d simulators whose iOS is gone", len(pp.plan.Broken))
			if err := sim.DeleteBrokenIOS(r.l); err != nil {
				return err
			}
			n := sim.Plan{Broken: pp.plan.Broken}.Frees()
			freed += n
			r.l.OK("deleted %d simulators (%s)", len(pp.plan.Broken), size(n))
		}
		for _, img := range pp.plan.Images {
			r.l.Begin("uninstalling %s", img.Name)
			if err := sim.DeleteImage(r.l, pp.tools, img); err != nil {
				return err
			}
			freed += img.Size
			r.l.OK("uninstalled %s (%s)", img.Name, size(img.Size))
		}
	}
	r.l.Info("freed %s", size(freed))
	return nil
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
