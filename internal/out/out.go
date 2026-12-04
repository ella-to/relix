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
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Logger is one run's output.
type Logger struct {
	mu      sync.Mutex
	out     io.Writer
	file    *os.File
	dir     string
	stamp   string
	verbose bool
	secrets []string

	steps, step int
	stepAt      time.Time
	startAt     time.Time
}

// New starts a run named name with steps numbered steps, logging into dir
// (none when dir is empty). The console is stdout; ToStderr moves it.
func New(dir, name string, steps int, verbose bool) *Logger {
	stamp := time.Now().Format("2006-01-02_150405")
	l := &Logger{out: os.Stdout, dir: dir, stamp: stamp + "-" + name, verbose: verbose, steps: steps, startAt: time.Now()}
	if dir != "" {
		os.MkdirAll(dir, 0o700)
		if f, err := os.Create(filepath.Join(dir, l.stamp+".log")); err == nil {
			l.file = f
			l.out = io.MultiWriter(os.Stdout, f)
		}
	}
	return l
}

// ToStderr sends the console output to stderr, for commands whose stdout
// is a report to pipe on.
func (l *Logger) ToStderr() {
	l.out = os.Stderr
	if l.file != nil {
		l.out = io.MultiWriter(os.Stderr, l.file)
	}
}

// Stamp names this run's files: 2026-11-13_141502-ios-release.
func (l *Logger) Stamp() string { return l.stamp }

// Verbose reports whether every line of every command is shown.
func (l *Logger) Verbose() bool { return l.verbose }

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

func (l *Logger) Line(format string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintf(l.out, "%s  %s\n", time.Now().Format("15:04:05"), l.mask(fmt.Sprintf(format, a...)))
}

func (l *Logger) Title(format string, a ...any) {
	t := fmt.Sprintf(format, a...)
	bar := strings.Repeat("━", max(4, 64-len([]rune(t))))
	fmt.Fprintln(l.out)
	l.Line("━━━ %s %s", t, bar)
}

// Step opens the next numbered step.
func (l *Logger) Step(format string, a ...any) {
	l.step++
	l.stepAt = time.Now()
	fmt.Fprintln(l.out)
	l.Line("[%d/%d] %s", l.step, l.steps, fmt.Sprintf(format, a...))
}

func (l *Logger) Info(format string, a ...any) { l.Line("  · %s", fmt.Sprintf(format, a...)) }
func (l *Logger) Call(format string, a ...any) { l.Line("  → %s", fmt.Sprintf(format, a...)) }
func (l *Logger) Warn(format string, a ...any) { l.Line("  ! %s", fmt.Sprintf(format, a...)) }
func (l *Logger) Hint(format string, a ...any) { l.Line("    %s", fmt.Sprintf(format, a...)) }
func (l *Logger) Skip(format string, a ...any) { l.Line("  – %s", fmt.Sprintf(format, a...)) }
func (l *Logger) Debug(format string, a ...any) {
	if l.verbose {
		l.Line("    %s", fmt.Sprintf(format, a...))
	}
}

// OK marks a result, with the time since the step began.
func (l *Logger) OK(format string, a ...any) {
	from := l.stepAt
	if from.IsZero() {
		from = l.startAt // before the first step
	}
	l.Line("  ✓ %s  (%s)", fmt.Sprintf(format, a...), Since(from))
}

// Done closes the run: the result, how long it took, and where the logs are.
func (l *Logger) Done(err error) {
	fmt.Fprintln(l.out)
	if err != nil {
		l.Line("✗ FAILED after %s: %v", Since(l.startAt), err)
	} else {
		l.Line("✓ DONE in %s", Since(l.startAt))
	}
	if l.file != nil {
		l.Line("  session log: %s", l.file.Name())
		l.file.Close()
	}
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

	l.Line("  $ %s %s", name, strings.Join(QuoteAll(args), " "))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		l.Debug("env %s=…", k)
	}
	l.Line("    (full output: %s)", logPath)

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
				l.Line("    │ %s", strings.TrimRight(text, " "))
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
			l.Line("    … still %s (%s, %d lines of output so far)", label, Since(start), n)
		}
	}
	beat.Stop()
	<-done

	if runErr != nil {
		l.Line("    last lines of %s:", logPath)
		for _, t := range tail {
			l.Line("    ┊ %s", t)
		}
		return fmt.Errorf("%s failed after %s (%v); see %s", label, Since(start), runErr, logPath)
	}
	l.Line("    finished in %s, %d lines of output", Since(start), lines)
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
}

// Settings prints the table, values of secrets hidden, and says how many
// are missing.
func (l *Logger) Settings(rows []Setting) (missing int) {
	w := 0
	for _, s := range rows {
		w = max(w, len(s.Key))
	}
	for _, s := range rows {
		v, mark := s.Value, "✓"
		switch {
		case s.Missing:
			v, mark = "MISSING", "✗"
			missing++
		case s.Secret && v != "":
			v = fmt.Sprintf("set (%d characters, hidden)", len(v))
		case v == "":
			v = "(not set)"
		}
		note := ""
		if s.Note != "" {
			note = "  " + s.Note
		}
		l.Line("  %s %-*s  %s%s", mark, w, s.Key, v, note)
	}
	return missing
}
