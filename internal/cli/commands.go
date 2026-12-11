package cli

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/urfave/cli/v3"

	"ella.to/relix/internal/out"
	"ella.to/relix/internal/sim"
)

// Every command is a verb, then the platform it acts on:
//
//	relix release ios          relix release android
//	relix run ios              relix status android
//
// A verb's platforms are subcommands, each with its own flags (and help);
// a verb only one store has explains itself for the other.

// The help's groups. The help sorts them by name, which is also the order
// a project meets them in.
const (
	catStart   = "Begin"
	catDevelop = "Develop"
	catInspect = "Inspect"
	catShip    = "Release"
	catSecrets = "Secrets"
)

// categorized puts cmd in a group of the help.
func categorized(category string, cmd *cli.Command) *cli.Command {
	cmd.Category = category
	return cmd
}

// verb is a command acting on a platform: relix <name> ios|android.
func verb(name, category, usage string, ios, android *cli.Command) *cli.Command {
	ios.Name, android.Name = sim.IOS, sim.Android
	return &cli.Command{
		Name: name, Category: category, Usage: usage, ArgsUsage: "ios|android",
		Commands: []*cli.Command{ios, android},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if a := cmd.Args().First(); a != "" {
				return fmt.Errorf("%q isn't a platform: relix %s ios, or relix %s android", a, name, name)
			}
			return fmt.Errorf("which platform? relix %s ios, or relix %s android", name, name)
		},
	}
}

// only is a verb's form for the platform it doesn't apply to: it says why,
// and what to do instead.
func only(why string) *cli.Command {
	return &cli.Command{
		Usage:  "(" + why + ")",
		Hidden: true,
		Action: func(ctx context.Context, cmd *cli.Command) error { return errors.New(why) },
	}
}

func buildCommand() *cli.Command {
	return verb("build", catShip, "build and sign a release build, to check it (nothing is uploaded)",
		&cli.Command{Usage: "archive and sign with Xcode", Action: iosBuild},
		&cli.Command{Usage: "build and sign the App Bundle with Gradle (a new app's first upload is by hand)", Action: androidBuild},
	)
}

func releaseCommand() *cli.Command {
	listing := func(what string) *cli.BoolFlag {
		return &cli.BoolFlag{Name: "listing", Aliases: []string{"screenshots"}, Usage: "also send " + what}
	}
	return verb("release", catShip, "build, sign and upload a release, and hand it on (TestFlight; a Play track and review)",
		&cli.Command{
			Usage: "build, sign, upload, wait for processing and hand to TestFlight; optionally the store listing and App Review",
			Flags: []cli.Flag{
				listing("the store listing (texts, header, screenshots), to the version being prepared"),
				&cli.BoolFlag{Name: "submit", Usage: "attach the build to the version being prepared and send it to App Review"},
				&cli.BoolFlag{Name: "no-wait", Usage: "don't wait for Apple to process the build (then no TestFlight or submit)"},
				&cli.BoolFlag{Name: "yes", Aliases: []string{"y"}, Usage: "don't ask before submitting"},
			},
			Action: iosRelease,
		},
		&cli.Command{
			Usage: "build, sign, upload, put on the track and send for review; optionally the store listing",
			Flags: []cli.Flag{
				listing("the store listing (texts, images, screenshots) in the same edit"),
				&cli.StringFlag{Name: "track", Usage: "internal, alpha, beta or production (default: android.track)"},
				&cli.StringFlag{Name: "status", Usage: "completed, draft or inProgress (default: android.release_status)"},
				&cli.FloatFlag{Name: "rollout", Usage: "a staged rollout to this share of users, 0.1 for 10% (status inProgress)"},
				&cli.StringFlag{Name: "notes", Usage: "what's new (default: android.release_notes)"},
			},
			Action: androidRelease,
		},
	)
}

func submitCommand() *cli.Command {
	return verb("submit", catShip, "send a processed build to App Review (Google Play reviews what relix release android sends)",
		&cli.Command{
			Usage: "attach a processed build to the version being prepared and send it to App Review",
			Flags: []cli.Flag{
				&cli.IntFlag{Name: "build", Usage: "the build number (default: the newest processed build)"},
				&cli.BoolFlag{Name: "dry-run", Usage: "say what would be submitted, and change nothing"},
				&cli.BoolFlag{Name: "yes", Aliases: []string{"y"}, Usage: "don't ask first"},
			},
			Action: iosSubmit,
		},
		only("Google Play reviews what relix release android sends: there is no separate submit"),
	)
}

func listingCommand() *cli.Command {
	dry := func(what string) []cli.Flag {
		return []cli.Flag{&cli.BoolFlag{Name: "dry-run", Usage: what + ", and change nothing"}}
	}
	return verb("listing", catShip, "send the store listing alone: texts, pictures, screenshots",
		&cli.Command{Usage: "send what is in ios.screenshots to the version being prepared: texts, header, search results picture, screenshots", Flags: dry("say what would change"), Action: iosListing},
		&cli.Command{Usage: "send the store listing for review: texts, icon, feature graphic, screenshots", Flags: dry("compare with Play"), Action: androidListing},
	)
}

func statusCommand() *cli.Command {
	return verb("status", catInspect, "where the app stands in its store, as Markdown on stdout (read-only)",
		&cli.Command{Usage: "versions, App Review submissions and how long they've waited, subscriptions, builds", Action: iosStatus},
		&cli.Command{
			Usage: "releases, reviews, vitals, crashes and ANRs from the Play Console",
			Flags: []cli.Flag{
				&cli.IntFlag{Name: "days", Value: 28, Usage: "how many days of vitals"},
				&cli.StringFlag{Name: "format", Value: "md", Usage: "md or json"},
			},
			Action: androidReport,
		},
	)
}

func keystoreCommand() *cli.Command {
	return verb("keystore", catShip, "make Android's upload key, straight into the vault (iOS signs through the API key)",
		only("iOS needs no key of yours: Xcode signs through the App Store Connect API key (relix doctor checks it)"),
		&cli.Command{Usage: "make the upload key, and keep its password in the vault (or the config before there is one)", Action: androidKeystore},
	)
}

// legacy keeps the commands as they were before the verbs came first
// (relix ios release), hidden, each saying its new spelling: scripts
// keep working while they move.
func legacy() []*cli.Command {
	moved := func(platform string, from *cli.Command) *cli.Command {
		var sub *cli.Command
		for _, c := range from.Commands {
			if c.Name == platform {
				sub = c
			}
		}
		next := "relix " + from.Name + " " + platform
		action := sub.Action
		return &cli.Command{
			Name: from.Name, Usage: next, Flags: sub.Flags, Hidden: true,
			Action: func(ctx context.Context, cmd *cli.Command) error {
				fmt.Fprintln(os.Stderr, out.Paint(os.Stderr, out.StyleWarn, fmt.Sprintf("relix %s %s is now %s; the old form will go", platform, cmd.Name, next)))
				return action(ctx, cmd)
			},
		}
	}
	ios := &cli.Command{Name: sim.IOS, Hidden: true, Usage: "the old spelling: relix <verb> ios"}
	android := &cli.Command{Name: sim.Android, Hidden: true, Usage: "the old spelling: relix <verb> android"}
	for _, v := range []*cli.Command{releaseCommand(), buildCommand(), submitCommand(), listingCommand(), statusCommand()} {
		ios.Commands = append(ios.Commands, moved(sim.IOS, v))
	}
	for _, v := range []*cli.Command{releaseCommand(), buildCommand(), listingCommand(), statusCommand(), keystoreCommand()} {
		android.Commands = append(android.Commands, moved(sim.Android, v))
	}
	// Two were called otherwise.
	for _, c := range ios.Commands {
		if c.Name == "listing" {
			c.Name = "screenshots"
		}
	}
	for _, c := range android.Commands {
		if c.Name == "status" {
			c.Name = "report"
		}
	}
	return []*cli.Command{ios, android}
}

// platformOf is the platform a verb's subcommand is for ("" for the verb
// itself).
func platformOf(cmd *cli.Command) string {
	if cmd.Name == sim.IOS || cmd.Name == sim.Android {
		return cmd.Name
	}
	return ""
}
