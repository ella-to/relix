// Package out is how Relix talks while it works: numbered steps, every
// API call and command, timings, and a heartbeat for anything slow.
// Everything shown also goes to a session log, and every command's full
// output to a log of its own, so a failure can be read in full afterwards:
//
//	.relix/logs/2026-11-13_141502-ios-release.log           the session
//	.relix/logs/2026-11-13_141502-ios-release-archive.log   one command
//
// Passwords and keys given to Secret never reach the screen or the logs.
package out

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
)

// Options say how a run talks.
type Options struct {
	// Verbose shows every line every command prints.
	Verbose bool
	// CI is for a log nobody watches live: plain text, no color, every
	// action on its own line as it starts and as it ends, every command's
	// output in full, and steps folded into groups on GitHub Actions.
	CI bool
}

// Logger is one run's output.
type Logger struct {
	mu      sync.Mutex
	console io.Writer
	file    *os.File
	dir     string
	stamp   string
	secrets []string

	verbose, ci bool
	live        bool // a terminal: a check's line is replaced by its result
	color       bool // ...and colors (NO_COLOR unset)
	github      bool // GitHub Actions, in CI mode: ::group:: per step
	grouped     bool
	pending     bool // a check's line is on screen, waiting for its result

	steps, step int
	stepAt      time.Time
	checkAt     time.Time
	startAt     time.Time
}

// New starts a run named name with steps numbered steps, logging into dir
// (none when dir is empty). The console is stdout; ToStderr moves it.
func New(dir, name string, steps int, o Options) *Logger {
	stamp := time.Now().Format("2006-01-02_150405")
	l := &Logger{dir: dir, stamp: stamp + "-" + name, verbose: o.Verbose || o.CI, ci: o.CI, steps: steps, startAt: time.Now()}
	l.github = o.CI && os.Getenv("GITHUB_ACTIONS") == "true"
	l.setConsole(os.Stdout)
	if dir != "" {
		os.MkdirAll(dir, 0o700)
		if f, err := os.Create(filepath.Join(dir, l.stamp+".log")); err == nil {
			l.file = f
		}
	}
	return l
}

func (l *Logger) setConsole(f *os.File) {
	l.console = f
	l.live = !l.ci && term.IsTerminal(int(f.Fd()))
	l.color = l.live && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
}

// ToStderr sends the console output to stderr, for commands whose stdout
// is a report to pipe on.
func (l *Logger) ToStderr() { l.setConsole(os.Stderr) }

// Stamp names this run's files: 2026-11-13_141502-ios-release.
func (l *Logger) Stamp() string { return l.stamp }

// Verbose reports whether every line of every command is shown.
func (l *Logger) Verbose() bool { return l.verbose }

// CI reports whether this run is logging for CI.
func (l *Logger) CI() bool { return l.ci }

// Secret hides v wherever the log would print it.
func (l *Logger) Secret(v string) {
	if len(v) >= 4 {
		l.secrets = append(l.secrets, v)
	}
}

func (l *Logger) mask(s string) string {
	for _, v := range l.secrets {
		s = strings.ReplaceAll(s, v, "••••••")
	}
	return s
}

// Terminal styles.
const (
	reset  = "\033[0m"
	bold   = "\033[1m"
	faint  = "\033[2m"
	red    = "\033[31m"
	green  = "\033[32m"
	yellow = "\033[33m"
	cyan   = "\033[36m"
	link   = "\033[4;36m"
)

// Styles for Paint.
const (
	StyleOK   = green
	StyleFail = red
	StyleWarn = yellow
	StyleDim  = faint
	StyleBold = bold
	StyleLink = link
)

// Paint is s in style when f is a terminal that takes colors (NO_COLOR
// unset), else s: for output that isn't a run's log, like a listing.
func Paint(f *os.File, style, s string) string {
	if !term.IsTerminal(int(f.Fd())) || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return s
	}
	return style + s + reset
}

// seg is a piece of a line, in a style.
type seg struct{ style, text string }

// emit writes one line: plain to the session log, styled to a terminal.
// result replaces a check's line still waiting on screen.
func (l *Logger) emit(result bool, segs ...seg) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var plain, styled strings.Builder
	for _, s := range segs {
		t := l.mask(s.text)
		plain.WriteString(t)
		if l.color && s.style != "" {
			styled.WriteString(s.style + t + reset)
		} else {
			styled.WriteString(t)
		}
	}
	ts := time.Now().Format("15:04:05")
	if l.file != nil {
		fmt.Fprintf(l.file, "%s  %s\n", ts, plain.String())
	}
	if l.pending {
		if result {
			fmt.Fprint(l.console, "\r\033[K")
		} else {
			fmt.Fprintln(l.console)
		}
		l.pending = false
	}
	if l.color {
		ts = faint + ts + reset
	}
	fmt.Fprintf(l.console, "%s  %s\n", ts, styled.String())
}

// raw writes s to the console alone (CI's workflow commands).
func (l *Logger) raw(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintln(l.console, s)
}

// blank is an empty line, before a step or the end.
func (l *Logger) blank() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pending {
		fmt.Fprintln(l.console)
		l.pending = false
	}
	fmt.Fprintln(l.console)
	if l.file != nil {
		fmt.Fprintln(l.file)
	}
}

// Line is a line as it is: a command's output, a heartbeat.
func (l *Logger) Line(format string, a ...any) { l.emit(false, seg{"", fmt.Sprintf(format, a...)}) }

func (l *Logger) Title(format string, a ...any) {
	t := fmt.Sprintf(format, a...)
	bar := strings.Repeat("━", max(4, 64-len([]rune(t))))
	l.blank()
	l.emit(false, seg{bold, "━━━ " + t + " " + bar})
}

// Steps changes how many steps the run has, before the first.
func (l *Logger) Steps(n int) { l.steps = n }

// Step opens the next numbered step.
func (l *Logger) Step(format string, a ...any) {
	l.step++
	l.stepAt = time.Now()
	l.checkAt = time.Time{}
	t := fmt.Sprintf("[%d/%d] %s", l.step, l.steps, fmt.Sprintf(format, a...))
	if l.github {
		if l.grouped {
			l.raw("::endgroup::")
		}
		l.raw("::group::" + t)
		l.grouped = true
	}
	l.blank()
	l.emit(false, seg{bold + cyan, t})
}

// Begin says what is being checked or done, before it is: on a terminal
// the line waits for its result (OK, Fail, Warn, Skip), which replaces it;
// elsewhere it is a line of its own.
func (l *Logger) Begin(format string, a ...any) {
	text := l.mask(fmt.Sprintf(format, a...))
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pending {
		fmt.Fprintln(l.console)
	}
	l.checkAt = time.Now()
	ts := l.checkAt.Format("15:04:05")
	if l.file != nil {
		fmt.Fprintf(l.file, "%s    … %s\n", ts, text)
	}
	if l.live {
		if l.color {
			fmt.Fprintf(l.console, "%s  %s", faint+ts+reset, faint+"  … "+text+reset)
		} else {
			fmt.Fprintf(l.console, "%s    … %s", ts, text)
		}
		l.pending = true
		return
	}
	fmt.Fprintf(l.console, "%s    … %s\n", ts, text)
}

func (l *Logger) Info(format string, a ...any) {
	l.emit(false, seg{faint, "  · "}, seg{"", fmt.Sprintf(format, a...)})
}
func (l *Logger) Call(format string, a ...any) {
	l.emit(false, seg{faint, "  → " + fmt.Sprintf(format, a...)})
}
func (l *Logger) Hint(format string, a ...any) {
	l.emit(false, seg{"", "    " + fmt.Sprintf(format, a...)})
}
func (l *Logger) Debug(format string, a ...any) {
	if l.verbose {
		l.emit(false, seg{faint, "    " + fmt.Sprintf(format, a...)})
	}
}

// Starting logs an action as it starts, in CI only: a terminal shows it
// once it ends (Call), with how long it took.
func (l *Logger) Starting(format string, a ...any) {
	if l.ci {
		l.emit(false, seg{faint, "  … " + fmt.Sprintf(format, a...)})
	}
}

// Link is a page to open, under a hint or a failure.
func (l *Logger) Link(url string) { l.emit(false, seg{"", "    ↗ "}, seg{link, url}) }

// Warn is a result that needs a look but stops nothing.
func (l *Logger) Warn(format string, a ...any) {
	l.emit(true, seg{yellow + bold, "  ! "}, seg{yellow, fmt.Sprintf(format, a...)})
	l.checkAt = time.Time{}
}

// Skip is a result: nothing to do.
func (l *Logger) Skip(format string, a ...any) {
	l.emit(true, seg{faint, "  – " + fmt.Sprintf(format, a...)})
	l.checkAt = time.Time{}
}

// OK marks a result, with the time since its check (Begin), else since
// the step, began.
func (l *Logger) OK(format string, a ...any) {
	from := l.checkAt
	if from.IsZero() {
		from = l.stepAt
	}
	if from.IsZero() {
		from = l.startAt // before the first step
	}
	l.emit(true, seg{green + bold, "  ✓ "}, seg{"", fmt.Sprintf(format, a...)}, seg{faint, "  (" + Since(from) + ")"})
	l.checkAt = time.Time{}
}

// Fail marks a result that failed. Explain follows it with what to do.
func (l *Logger) Fail(format string, a ...any) {
	l.emit(true, seg{red + bold, "  ✗ "}, seg{red, fmt.Sprintf(format, a...)})
	l.checkAt = time.Time{}
}

// Explain prints the advice err carries (Fix), if any: what to do, and
// the page to do it on.
func (l *Logger) Explain(err error) {
	var a *Advice
	if !errors.As(err, &a) {
		return
	}
	for _, d := range a.Do {
		l.Hint("%s", d)
	}
	if a.URL != "" {
		l.Link(a.URL)
	}
}

// Done closes the run: the result, how long it took, and where the logs
// are. It returns err marked Reported, so it isn't printed twice.
func (l *Logger) Done(err error) error {
	if l.github && l.grouped {
		l.raw("::endgroup::")
		l.grouped = false
	}
	l.blank()
	if err != nil {
		l.emit(false, seg{red + bold, fmt.Sprintf("✗ FAILED after %s: ", Since(l.startAt))}, seg{red, err.Error()})
		l.Explain(err)
		if l.github {
			l.raw("::error::" + l.mask(err.Error()))
		}
	} else {
		l.emit(false, seg{green + bold, "✓ DONE"}, seg{"", " in " + Since(l.startAt)})
	}
	if l.file != nil {
		l.emit(false, seg{faint, "  session log: " + l.file.Name()})
		l.file.Close()
	}
	if err != nil {
		return &Reported{err}
	}
	return nil
}

// Reported is an error a run has already shown, advice and all.
type Reported struct{ Err error }

func (r *Reported) Error() string { return r.Err.Error() }
func (r *Reported) Unwrap() error { return r.Err }

// Advice is an error with what to do about it, and where.
type Advice struct {
	Err error
	Do  []string // what to do, a line each
	URL string   // the page to do it on
}

func (a *Advice) Error() string { return a.Err.Error() }
func (a *Advice) Unwrap() error { return a.Err }

// Fix is err with what to do about it and the page to do it on (url may
// be empty). A nil err stays nil.
func Fix(err error, url string, do ...string) error {
	if err == nil {
		return nil
	}
	return &Advice{Err: err, Do: do, URL: url}
}

// Run runs a command, streaming its output into a log file of its own.
// The console gets the lines show picks out (all of them with --verbose),
// a heartbeat every 20 seconds while it runs, and the last lines of the
// output if it fails. env adds to the environment; values listed as
// secrets are masked wherever they would be printed.
func (l *Logger) Run(label, dir string, env []string, show func(string) bool, name string, args ...string) error {
	logPath := filepath.Join(l.dir, l.stamp+"-"+label+".log")
	var f io.Writer = io.Discard
	if l.dir != "" {
		file, err := os.Create(logPath)
		if err != nil {
			return err
		}
		defer file.Close()
		f = file
	} else {
		logPath = "(not kept)"
	}

	l.emit(false, seg{faint, "  $ "}, seg{"", name + " " + strings.Join(QuoteAll(args), " ")})
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		l.Debug("env %s=…", k)
	}
	l.emit(false, seg{faint, "    (full output: " + logPath + ")"})

	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}

	var (
		mu    sync.Mutex
		lines int
		tail  []string
	)
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			text := sc.Text()
			fmt.Fprintln(f, l.mask(text))
			mu.Lock()
			lines++
			tail = append(tail, text)
			if len(tail) > 40 {
				tail = tail[1:]
			}
			mu.Unlock()
			if l.verbose || (show != nil && show(text)) {
				l.emit(false, seg{faint, "    │ "}, seg{"", strings.TrimRight(text, " ")})
			}
		}
	}()

	beat := time.NewTicker(20 * time.Second)
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait(); pw.Close() }()
	var runErr error
loop:
	for {
		select {
		case runErr = <-waited:
			break loop
		case <-beat.C:
			mu.Lock()
			n := lines
			mu.Unlock()
			l.emit(false, seg{faint, fmt.Sprintf("    … still %s (%s, %d lines of output so far)", label, Since(start), n)})
		}
	}
	beat.Stop()
	<-done

	if runErr != nil {
		l.emit(false, seg{red, "    last lines of " + logPath + ":"})
		for _, t := range tail {
			l.emit(false, seg{red, "    ┊ "}, seg{"", t})
		}
		return fmt.Errorf("%s failed after %s (%v); see %s", label, Since(start), runErr, logPath)
	}
	l.emit(false, seg{faint, fmt.Sprintf("    finished in %s, %d lines of output", Since(start), lines)})
	return nil
}

// Output runs a short command and returns what it printed.
func (l *Logger) Output(dir string, env []string, name string, args ...string) (string, error) {
	l.Debug("$ %s %s", name, strings.Join(QuoteAll(args), " "))
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	b, err := cmd.CombinedOutput()
	return string(b), err
}

// QuoteAll quotes args the way a shell would need them.
func QuoteAll(args []string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		if a == "" || strings.ContainsAny(a, " \t'\"$") {
			a = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
		out[i] = a
	}
	return out
}

// Matcher shows a line when it contains any of the needles.
func Matcher(needles ...string) func(string) bool {
	return func(s string) bool {
		for _, n := range needles {
			if strings.Contains(s, n) {
				return true
			}
		}
		return false
	}
}

// Since is how long ago t was, short: 340ms, 4.2s, 3m05s.
func Since(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	case d < time.Minute:
		return fmt.Sprintf("%.1fs", d.Seconds())
	default:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
}

// MB is a size in megabytes.
func MB(n int64) string { return fmt.Sprintf("%.1f MB", float64(n)/(1<<20)) }

// Setting is one row of the settings table a run starts with.
type Setting struct {
	Key, Value, Note string
	Secret, Missing  bool
	// Problem is what is wrong with a value that is set.
	Problem string
	// Link is the page where the value is found or made, shown when it is
	// missing or wrong.
	Link string
}

// Bad reports whether the row needs fixing.
func (s Setting) Bad() bool { return s.Missing || s.Problem != "" }

// Settings prints the table, values of secrets hidden, each missing or
// wrong one with what to do and where, and says how many need fixing.
func (l *Logger) Settings(rows []Setting) (bad int) {
	w := 0
	for _, s := range rows {
		w = max(w, len(s.Key))
	}
	for _, s := range rows {
		v := s.Value
		switch {
		case s.Missing:
			v = "MISSING"
		case s.Secret && v != "":
			v = fmt.Sprintf("set (%d characters, hidden)", len(v))
		case v == "":
			v = "(not set)"
		}
		key := fmt.Sprintf("%-*s  ", w, s.Key)
		note := s.Note
		if s.Problem != "" {
			note = s.Problem
		}
		if note != "" {
			note = "  " + note
		}
		if !s.Bad() {
			l.emit(false, seg{green, "  ✓ "}, seg{"", key + v}, seg{faint, note})
			continue
		}
		bad++
		l.emit(false, seg{red + bold, "  ✗ "}, seg{red, key + v}, seg{"", note})
		if s.Link != "" {
			l.emit(false, seg{"", "    " + strings.Repeat(" ", w+2) + "↗ "}, seg{link, s.Link})
		}
	}
	return bad
}
