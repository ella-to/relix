package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/urfave/cli/v3"
)

func find(cmds []*cli.Command, name string) *cli.Command {
	for _, c := range cmds {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// Every platform verb takes both platforms, and the old spelling is
// hidden but still there.
func TestCommandTree(t *testing.T) {
	root := Command()
	for _, v := range []string{"build", "release", "submit", "listing", "keystore", "status", "run"} {
		c := find(root.Commands, v)
		if c == nil {
			t.Fatalf("no relix %s", v)
		}
		if find(c.Commands, "ios") == nil || find(c.Commands, "android") == nil {
			t.Errorf("relix %s lacks a platform", v)
		}
		if c.Category == "" {
			t.Errorf("relix %s has no group in the help", v)
		}
	}
	for _, p := range []string{"ios", "android"} {
		c := find(root.Commands, p)
		if c == nil || !c.Hidden {
			t.Errorf("the old relix %s should be there, hidden", p)
		}
	}
	old := find(root.Commands, "ios")
	for _, v := range []string{"release", "build", "status", "screenshots", "submit"} {
		if find(old.Commands, v) == nil {
			t.Errorf("relix ios %s went", v)
		}
	}
	old = find(root.Commands, "android")
	for _, v := range []string{"release", "build", "keystore", "listing", "report"} {
		if find(old.Commands, v) == nil {
			t.Errorf("relix android %s went", v)
		}
	}
	// --listing means the same on both platforms (and --screenshots still works on iOS).
	rel := find(root.Commands, "release")
	for _, p := range []string{"ios", "android"} {
		var ok bool
		for _, f := range find(rel.Commands, p).Flags {
			for _, n := range f.Names() {
				ok = ok || n == "listing"
			}
		}
		if !ok {
			t.Errorf("relix release %s has no --listing", p)
		}
	}
}

// A verb without a platform, with a wrong one, or with the one it doesn't
// apply to, says what to do.
func TestCommandErrors(t *testing.T) {
	for args, want := range map[string]string{
		"release":         "which platform? relix release ios, or relix release android",
		"release windows": `"windows" isn't a platform`,
		"submit android":  "Google Play reviews what relix release android sends",
		"keystore ios":    "Xcode signs through the App Store Connect API key",
		"status":          "which platform? relix status ios",
	} {
		root := Command()
		err := root.Run(context.Background(), append([]string{"relix"}, strings.Fields(args)...))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("relix %s: %v; want %q", args, err, want)
		}
	}
}
