// Package cli is Relix's command line.
package cli

import (
	"context"
	"fmt"
	"os"

	"github.com/urfave/cli/v3"

	"ella.to/relix/internal/config"
	"ella.to/relix/internal/version"
)

// Version is Relix's own version, set at build time.
var Version = "dev"

// Command is relix.
func Command() *cli.Command {
	return &cli.Command{
		Name:    "relix",
		Usage:   "build, sign and release mobile apps to the App Store and Google Play",
		Version: Version,
		Description: `Relix takes an iOS and Android app from a commit to the stores' review:
versions from git, the native builds signed with the stores' keys, uploads,
TestFlight, Play tracks, store listings and screenshots, review submission,
and read-only reports of where each store stands.

Start here, in the project:
  relix init        write .relix/config.toml: finds what it can, asks the rest
  relix vault init  encrypt the keys and passwords into .relix/vault
  relix doctor      check everything; each problem comes with a link to fix it
  relix run ios     build and run it on a simulator (relix devices manages them)

README.md explains every command; docs/guide.md sets up a new app in each store.`,
		Flags: append([]cli.Flag{
			&cli.StringFlag{Name: "config", Usage: "the config file (default: .relix/config.toml here or above)", Sources: cli.EnvVars("RELIX_CONFIG")},
			&cli.BoolFlag{Name: "verbose", Aliases: []string{"v"}, Usage: "show every line every tool prints"},
			&cli.BoolFlag{Name: "ci", Usage: "log for CI: plain text, every action as it starts and ends, every tool's output, no questions (on by itself when CI is set)", Sources: cli.EnvVars("RELIX_CI")},
		}, passphraseFlags()...),
		Commands: append([]*cli.Command{
			categorized(catStart, initCommand()),
			categorized(catStart, doctorCommand()),
			categorized(catDevelop, runCommand()),
			categorized(catDevelop, devicesCommand()),
			buildCommand(),
			releaseCommand(),
			submitCommand(),
			listingCommand(),
			keystoreCommand(),
			statusCommand(),
			categorized(catInspect, versionCommand()),
			categorized(catSecrets, vaultCommand()),
		}, legacy()...),
	}
}

func versionCommand() *cli.Command {
	return &cli.Command{
		Name:  "version",
		Usage: "print the version this commit releases as (--write updates the version files)",
		Flags: []cli.Flag{&cli.BoolFlag{Name: "write", Usage: "write ios.version_file and android.version_file"}},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			c, err := config.Load(cmd.String("config"))
			if err != nil {
				return err
			}
			v, err := version.FromGit(c.Root, c.Version.BuildOffset)
			if err != nil {
				return err
			}
			fmt.Printf("version        %s\nstore version  %s\nbuild          %d\n", v.Full, v.Store, v.Build)
			if v.Dirty {
				fmt.Println("(uncommitted changes: commit before a release)")
			}
			if !cmd.Bool("write") {
				return nil
			}
			if p := c.IOS.VersionFile; p != "" {
				if err := v.WriteXcconfig(c.Abs(p)); err != nil {
					return err
				}
				fmt.Fprintln(os.Stderr, "wrote "+p)
			}
			if p := c.Android.VersionFile; p != "" {
				if err := v.WriteProperties(c.Abs(p)); err != nil {
					return err
				}
				fmt.Fprintln(os.Stderr, "wrote "+p)
			}
			return nil
		},
	}
}
