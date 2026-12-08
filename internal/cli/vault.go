package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/urfave/cli/v3"
	"golang.org/x/term"

	"ella.to/relix/internal/config"
	"ella.to/relix/internal/vault"
)

// stdin is read through one buffer by everything (the passphrase with
// --key, then any question), so nothing read ahead is lost.
var stdin = bufio.NewReader(os.Stdin)

// passphraseFlags are on every command: where the vault's passphrase
// comes from when a command needs a secret.
func passphraseFlags() []cli.Flag {
	return []cli.Flag{
		&cli.BoolFlag{Name: "key", Usage: "read the vault's passphrase from stdin's first line (vault passwd: the new one from the second)"},
		&cli.StringFlag{Name: "key-file", Usage: "read the vault's passphrase from a file only its owner can read", Sources: cli.EnvVars("RELIX_KEY_FILE")},
	}
}

// passphrase is the vault's passphrase: --key (stdin), --key-file,
// RELIX_PASSPHRASE, or a prompt on the terminal (twice when making one).
func passphrase(cmd *cli.Command, prompt string, twice bool) ([]byte, error) {
	switch {
	case cmd.Bool("key"):
		return readLine("--key: stdin")
	case cmd.String("key-file") != "":
		path := cmd.String("key-file")
		fi, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if fi.Mode().Perm()&0o077 != 0 {
			return nil, fmt.Errorf("%s can be read by others (mode %v): chmod 600 it", path, fi.Mode().Perm())
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		return bytes.TrimRight(b, "\r\n"), nil
	case os.Getenv("RELIX_PASSPHRASE") != "":
		return []byte(os.Getenv("RELIX_PASSPHRASE")), nil
	case !term.IsTerminal(int(os.Stdin.Fd())):
		return nil, errors.New("the vault is locked: give its passphrase with --key (stdin), --key-file, or RELIX_PASSPHRASE")
	}
	p, err := askHidden(prompt)
	if err != nil || !twice {
		return p, err
	}
	again, err := askHidden("Again, to be sure")
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(p, again) {
		return nil, errors.New("the two passphrases differ")
	}
	clear(again)
	return p, nil
}

func readLine(what string) ([]byte, error) {
	line, err := stdin.ReadBytes('\n')
	line = bytes.TrimRight(line, "\r\n")
	if len(line) == 0 {
		if err != nil {
			return nil, fmt.Errorf("%s: nothing to read (%v)", what, err)
		}
		return nil, fmt.Errorf("%s: an empty line", what)
	}
	return line, nil
}

func askHidden(prompt string) ([]byte, error) {
	fmt.Fprintf(os.Stderr, "%s: ", prompt)
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return nil, err
	}
	if len(b) == 0 {
		return nil, errors.New("no passphrase given")
	}
	return b, nil
}

// openVault reads, verifies and unlocks the project's vault.
func openVault(cmd *cli.Command, c *config.Config) (*vault.Vault, error) {
	raw, err := os.ReadFile(c.VaultPath())
	if err != nil {
		return nil, err
	}
	pass, err := passphrase(cmd, "Vault passphrase", false)
	if err != nil {
		return nil, err
	}
	defer clear(pass)
	v, err := vault.Open(raw, pass, c.Vault.Fingerprint)
	if errors.Is(err, vault.ErrNotPinned) {
		return nil, fmt.Errorf("%w; if you replaced it on purpose, set vault.fingerprint to the new one (relix vault verify)", err)
	}
	return v, err
}

// saveVault seals v and writes it atomically, readable by its owner only.
func saveVault(c *config.Config, v *vault.Vault) error {
	raw, err := v.Seal()
	if err != nil {
		return err
	}
	path := c.VaultPath()
	tmp, err := os.CreateTemp(filepath.Dir(path), ".vault-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	tmp.Close()
	return os.Rename(tmp.Name(), path)
}

// unlock fills the run's config from the vault, once, when there is one.
func (r *run) unlock() error {
	if r.unlocked || !fileExists(r.cfg.VaultPath()) {
		return nil
	}
	r.unlocked = true
	v, err := openVault(r.cmd, r.cfg)
	if err != nil {
		return fmt.Errorf("the vault: %w", err)
	}
	defer v.Close()
	for _, n := range v.Names() {
		if s, ok := config.SlotByName(n); ok && !s.File {
			val, _ := v.Get(n)
			r.l.Secret(string(val))
		}
	}
	r.cfg.UseSecrets(v.Get)
	if r.cfg.Vault.Fingerprint == "" {
		r.l.Warn("the vault isn't pinned: set vault.fingerprint to %s", v.Fingerprint())
	}
	r.l.OK("vault unlocked: %d secrets (%s: %s)", len(v.Names()), v.Format(), v.Algorithms())
	if v.Format() != vault.Current && !r.formatSaid {
		r.l.Warn("the vault is %s (%s): `relix vault upgrade` moves it to %s (%s)", v.Format(), v.Algorithms(), vault.Current, vault.Algorithms(vault.Current))
	}
	return nil
}

func vaultCommand() *cli.Command {
	slots := func() string {
		var b strings.Builder
		for _, s := range config.Slots {
			fmt.Fprintf(&b, "\n   %-30s %s", s.Name, s.Usage)
		}
		return b.String()
	}()
	return &cli.Command{
		Name:  "vault",
		Usage: "the project's secrets, encrypted (ML-KEM-1024) and signed (ML-DSA-87) in .relix/vault",
		Description: `The vault holds the secrets every other command needs, so none of them
has to lie in the clear in .relix/. Its passphrase comes from --key (stdin),
--key-file, RELIX_PASSPHRASE, or a prompt. Secrets:` + slots,
		Commands: []*cli.Command{
			{
				Name:   "init",
				Usage:  "make the vault, moving in every secret the config names (files and passwords)",
				Flags:  []cli.Flag{&cli.BoolFlag{Name: "remove-plaintext", Usage: "delete the plaintext files once the vault is checked (back them up first)"}},
				Action: vaultInit,
			},
			{
				Name:      "set",
				Usage:     "store a secret: a file's contents (--file), or a value typed at a prompt",
				ArgsUsage: "<name>",
				Flags:     []cli.Flag{&cli.StringFlag{Name: "file", Usage: "the file to store"}},
				Action:    vaultSet,
			},
			{
				Name:      "get",
				Usage:     "write a secret to stdout, or to a file (--out), to back it up or use it elsewhere",
				ArgsUsage: "<name>",
				Flags:     []cli.Flag{&cli.StringFlag{Name: "out", Usage: "the file to write (made readable by its owner only)"}},
				Action:    vaultGet,
			},
			{Name: "rm", Usage: "remove a secret", ArgsUsage: "<name>", Action: vaultRm},
			{Name: "list", Usage: "the secrets stored, their sizes and when each changed", Action: vaultList},
			{Name: "verify", Usage: "check the vault's signature and fingerprint, without the passphrase", Action: vaultVerify},
			{Name: "upgrade", Usage: "move a vault made by an older relix to the current format (" + vault.Current + "), and pin its new key", Action: vaultUpgrade},
			{Name: "passwd", Usage: "change the passphrase (the new one from the prompt, --new-key-file, or stdin's second line with --key)",
				Flags:  []cli.Flag{&cli.StringFlag{Name: "new-key-file", Usage: "read the new passphrase from a file"}},
				Action: vaultPasswd},
		},
	}
}

func loadConfig(cmd *cli.Command) (*config.Config, error) { return config.Load(cmd.String("config")) }

func vaultInit(ctx context.Context, cmd *cli.Command) error {
	c, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	if fileExists(c.VaultPath()) {
		return fmt.Errorf("%s exists: use `relix vault set`, or `relix vault passwd`", c.Rel(c.VaultPath()))
	}
	plain := c.Plaintext()
	fmt.Fprintf(os.Stderr, "Making %s (%s, the passphrase stretched with Argon2id).\n", c.Rel(c.VaultPath()), vault.Algorithms(vault.Current))
	fmt.Fprintln(os.Stderr, "Choose a long passphrase (a few random words) and keep it in your password manager.")
	pass, err := passphrase(cmd, "New vault passphrase", true)
	if err != nil {
		return err
	}
	v, err := vault.New(pass)
	if err != nil {
		clear(pass)
		return err
	}
	defer v.Close()
	for _, s := range config.Slots {
		if b, ok := plain[s.Name]; ok {
			v.Set(s.Name, b)
			fmt.Fprintf(os.Stderr, "  + %-30s %d bytes\n", s.Name, len(b))
		}
	}
	if err := saveVault(c, v); err != nil {
		clear(pass)
		return err
	}
	// Check it opens before anything plaintext goes.
	raw, _ := os.ReadFile(c.VaultPath())
	check, err := vault.Open(raw, pass, v.Fingerprint())
	clear(pass)
	if err != nil {
		os.Remove(c.VaultPath())
		return fmt.Errorf("the new vault didn't open again, so nothing was changed: %w", err)
	}
	check.Close()
	if err := config.Edit(c.Path, func(e *config.Config) error {
		e.Vault.Fingerprint = v.Fingerprint()
		e.Android.Signing.Password, e.Android.Signing.KeyPassword = "", ""
		return nil
	}); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "\nWrote %s; pinned it in %s (%s),\nand took the passwords out of the config.\n", c.Rel(c.VaultPath()), c.Rel(c.Path), v.Fingerprint())
	files := map[string]string{config.SlotASCKey: c.IOS.API.KeyFile, config.SlotKeystore: c.Android.Signing.Keystore, config.SlotServiceAccount: c.Android.Play.ServiceAccount}
	for _, s := range config.Slots {
		p := files[s.Name]
		if _, ok := plain[s.Name]; !ok || p == "" {
			continue
		}
		if cmd.Bool("remove-plaintext") {
			if err := os.Remove(c.Abs(p)); err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "Deleted %s: it is in the vault.\n", p)
		} else {
			fmt.Fprintf(os.Stderr, "%s is still in the clear: back it up, then delete it (or run with --remove-plaintext).\n", p)
		}
	}
	return nil
}

func slotArg(cmd *cli.Command) (config.Slot, error) {
	name := cmd.Args().First()
	s, ok := config.SlotByName(name)
	if !ok {
		var names []string
		for _, s := range config.Slots {
			names = append(names, s.Name)
		}
		return s, fmt.Errorf("no secret %q; the names are %s", name, strings.Join(names, ", "))
	}
	return s, nil
}

func vaultSet(ctx context.Context, cmd *cli.Command) error {
	s, err := slotArg(cmd)
	if err != nil {
		return err
	}
	c, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	v, err := openVault(cmd, c)
	if err != nil {
		return err
	}
	defer v.Close()
	var val []byte
	if f := cmd.String("file"); f != "" {
		if val, err = os.ReadFile(f); err != nil {
			return err
		}
	} else if s.File {
		return fmt.Errorf("%s is a file: give it with --file", s.Name)
	} else if !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("type the value at the prompt (a terminal), or give it with --file")
	} else if val, err = askHidden(s.Usage); err != nil {
		return err
	}
	v.Set(s.Name, val)
	clear(val)
	if err := saveVault(c, v); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Stored %s.\n", s.Name)
	return nil
}

func vaultGet(ctx context.Context, cmd *cli.Command) error {
	s, err := slotArg(cmd)
	if err != nil {
		return err
	}
	c, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	v, err := openVault(cmd, c)
	if err != nil {
		return err
	}
	defer v.Close()
	val, ok := v.Get(s.Name)
	if !ok {
		return fmt.Errorf("the vault has no %s", s.Name)
	}
	if out := cmd.String("out"); out != "" {
		return os.WriteFile(out, val, 0o600)
	}
	if s.File && term.IsTerminal(int(os.Stdout.Fd())) {
		return fmt.Errorf("%s is a file: write it with --out, or redirect stdout", s.Name)
	}
	_, err = os.Stdout.Write(val)
	return err
}

func vaultRm(ctx context.Context, cmd *cli.Command) error {
	s, err := slotArg(cmd)
	if err != nil {
		return err
	}
	c, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	v, err := openVault(cmd, c)
	if err != nil {
		return err
	}
	defer v.Close()
	if _, ok := v.Get(s.Name); !ok {
		return fmt.Errorf("the vault has no %s", s.Name)
	}
	delete(v.Secrets, s.Name)
	if err := saveVault(c, v); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Removed %s.\n", s.Name)
	return nil
}

func vaultList(ctx context.Context, cmd *cli.Command) error {
	c, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	v, err := openVault(cmd, c)
	if err != nil {
		return err
	}
	defer v.Close()
	fmt.Printf("%s  %s\n\n", c.Rel(c.VaultPath()), v.Fingerprint())
	for _, s := range config.Slots {
		if sec, ok := v.Secrets[s.Name]; ok {
			fmt.Printf("  %-30s %6d bytes  %s\n", s.Name, len(sec.Value), sec.Updated.Local().Format("2006-01-02 15:04"))
		} else {
			fmt.Printf("  %-30s %6s\n", s.Name, "—")
		}
	}
	return nil
}

func vaultVerify(ctx context.Context, cmd *cli.Command) error {
	c, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(c.VaultPath())
	if err != nil {
		return err
	}
	format, err := vault.FormatOf(raw)
	if err != nil {
		return err
	}
	fp, err := vault.Verify(raw, c.Vault.Fingerprint)
	fmt.Printf("vault        %s\nformat       %s (%s)\nfingerprint  %s\npinned       %s\n", c.Rel(c.VaultPath()), format, vault.Algorithms(format), fp, or(c.Vault.Fingerprint, "no (vault.fingerprint is empty)"))
	if err != nil {
		return err
	}
	fmt.Println("signature    valid")
	if format != vault.Current {
		fmt.Printf("upgrade      relix vault upgrade: to %s (%s)\n", vault.Current, vault.Algorithms(vault.Current))
	}
	return nil
}

// vaultUpgrade moves the vault to the current format: a new key, so the
// config pins the new fingerprint. The secrets and passphrase stay.
func vaultUpgrade(ctx context.Context, cmd *cli.Command) error {
	c, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	v, err := openVault(cmd, c)
	if err != nil {
		return err
	}
	defer v.Close()
	from, algs := v.Format(), v.Algorithms()
	did, err := v.Upgrade()
	if err != nil {
		return err
	}
	if !did {
		fmt.Fprintf(os.Stderr, "%s is already %s (%s).\n", c.Rel(c.VaultPath()), v.Format(), v.Algorithms())
		return nil
	}
	raw, err := v.Seal()
	if err != nil {
		return err
	}
	if _, err := vault.Verify(raw, v.Fingerprint()); err != nil {
		return fmt.Errorf("the upgraded vault doesn't verify, so nothing was changed: %w", err)
	}
	if err := saveVault(c, v); err != nil {
		return err
	}
	if err := config.Edit(c.Path, func(e *config.Config) error {
		e.Vault.Fingerprint = v.Fingerprint()
		return nil
	}); err != nil {
		return fmt.Errorf("the vault is upgraded, but pinning it failed: set vault.fingerprint to %s (%w)", v.Fingerprint(), err)
	}
	fmt.Fprintf(os.Stderr, "Upgraded %s from %s (%s) to %s (%s),\nand pinned its new key in %s (%s).\nThe secrets and the passphrase are as they were. CI keeping a copy of the\nvault needs the new one.\n",
		c.Rel(c.VaultPath()), from, algs, v.Format(), v.Algorithms(), c.Rel(c.Path), v.Fingerprint())
	return nil
}

func vaultPasswd(ctx context.Context, cmd *cli.Command) error {
	c, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	v, err := openVault(cmd, c)
	if err != nil {
		return err
	}
	defer v.Close()
	var next []byte
	switch {
	case cmd.String("new-key-file") != "":
		b, err := os.ReadFile(cmd.String("new-key-file"))
		if err != nil {
			return err
		}
		next = bytes.TrimRight(b, "\r\n")
	case cmd.Bool("key"):
		if next, err = readLine("--key: the new passphrase on stdin's second line"); err != nil {
			return err
		}
	case term.IsTerminal(int(os.Stdin.Fd())):
		if next, err = askHidden("New vault passphrase"); err != nil {
			return err
		}
		again, err := askHidden("Again, to be sure")
		if err != nil {
			return err
		}
		same := bytes.Equal(next, again)
		clear(again)
		if !same {
			return errors.New("the two passphrases differ")
		}
	default:
		return errors.New("give the new passphrase at the prompt, with --new-key-file, or on stdin's second line with --key")
	}
	defer clear(next)
	if err := v.ChangePassphrase(next); err != nil {
		return err
	}
	if err := saveVault(c, v); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "Changed the passphrase; the keys and secrets are as they were.")
	return nil
}
