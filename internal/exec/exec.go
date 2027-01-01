// Package exec runs an install plan verbatim. It never retries, never
// reorders, and keeps secrets in memory only.
package exec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/omasuites/installer/internal/manifest"
	"github.com/omasuites/installer/internal/plan"
)

// Runner runs one command. Stdin carries secrets; implementations must not
// log it. Stdout is returned only when capture is true.
type Runner interface {
	Run(ctx context.Context, argv []string, stdin []byte, capture bool) (stdout []byte, err error)
}

// Secrets are the values steps may read on stdin. Zero them when done.
type Secrets struct {
	LUKSPassphrase []byte
	Username       string
	Password       []byte
}

// Event reports step progress.
type Event struct {
	Step  plan.Step
	Index int
	Total int
	State State
	Err   error
}

// State of a step.
type State int

const (
	Started State = iota
	Done
	Failed
)

// StepError identifies the failing step and carries the tail of the log.
type StepError struct {
	Step    plan.Step
	Err     error
	LogTail string
}

func (e *StepError) Error() string { return fmt.Sprintf("step %q failed: %v", e.Step.ID, e.Err) }
func (e *StepError) Unwrap() error { return e.Err }

// Executor runs plans.
type Executor struct {
	Runner   Runner
	Image    manifest.Image
	ImageDir string
	// Log receives step transcripts. Never secrets.
	Log io.Writer
	// OnEvent is called for every state change. May be nil.
	OnEvent func(Event)
	// DryRun skips image verification (nothing is on disk to verify).
	DryRun bool

	tail tailBuffer
}

// Result holds values produced by the install.
type Result struct {
	// RecoveryKey is set when the plan captured one. Show it once.
	RecoveryKey string
}

// Run executes p. The first failing step aborts the run.
func (e *Executor) Run(ctx context.Context, p plan.Plan, s Secrets) (Result, error) {
	var res Result
	secrets, err := e.secretMap(ctx, s)
	if err != nil {
		return res, fmt.Errorf("prepare secrets: %w", err)
	}
	defer func() {
		for _, v := range secrets {
			zero(v)
		}
	}()
	for i, st := range p.Steps {
		e.emit(Event{Step: st, Index: i, Total: len(p.Steps), State: Started})
		out, err := e.runStep(ctx, st, secrets)
		if err != nil {
			e.emit(Event{Step: st, Index: i, Total: len(p.Steps), State: Failed, Err: err})
			return res, &StepError{Step: st, Err: err, LogTail: e.tail.String()}
		}
		if st.Capture == plan.CaptureRecoveryKey {
			res.RecoveryKey = strings.TrimSpace(string(out))
			zero(out)
		}
		e.emit(Event{Step: st, Index: i, Total: len(p.Steps), State: Done})
	}
	return res, nil
}

// Cleanup is a best-effort safe exit after a failure: unmount the target and
// close the LUKS mapping. Errors are ignored; the disk is in an undefined
// state and the install restarts from disk selection.
func (e *Executor) Cleanup(ctx context.Context) {
	e.Runner.Run(ctx, []string{"umount", "--recursive", plan.TargetMount}, nil, false)
	e.Runner.Run(ctx, []string{"cryptsetup", "close", plan.MapperName}, nil, false)
}

func (e *Executor) runStep(ctx context.Context, st plan.Step, secrets map[string][]byte) ([]byte, error) {
	switch st.Internal {
	case plan.InternalVerifyImage:
		if e.DryRun {
			e.logf("skip verify (dry run): %s\n", e.Image.Archive)
			return nil, nil
		}
		e.logf("verify %s\n", e.Image.Archive)
		return nil, e.Image.Verify(e.ImageDir)
	case plan.InternalWriteFile:
		if st.File == nil {
			return nil, errors.New("write-file step without file")
		}
		e.logf("write %s\n", st.File.Path)
		if e.DryRun {
			return nil, nil
		}
		if err := os.MkdirAll(filepath.Dir(st.File.Path), 0o755); err != nil {
			return nil, err
		}
		return nil, os.WriteFile(st.File.Path, []byte(st.File.Content), os.FileMode(st.File.Mode))
	case "":
	default:
		return nil, fmt.Errorf("unknown internal action %q", st.Internal)
	}
	if len(st.Argv) == 0 {
		return nil, errors.New("step has no argv")
	}
	var stdin []byte
	if st.Stdin != "" {
		v, ok := secrets[st.Stdin]
		if !ok {
			return nil, fmt.Errorf("secret %q not provided", st.Stdin)
		}
		stdin = v
	}
	e.logf("$ %s\n", strings.Join(st.Argv, " "))
	return e.Runner.Run(ctx, st.Argv, stdin, st.Capture != "")
}

func (e *Executor) secretMap(ctx context.Context, s Secrets) (map[string][]byte, error) {
	m := map[string][]byte{}
	if len(s.LUKSPassphrase) > 0 {
		m[plan.SecretLUKSPassphrase] = append([]byte(nil), s.LUKSPassphrase...)
	}
	if s.Username != "" && len(s.Password) > 0 {
		hash, err := e.Runner.Run(ctx, []string{"openssl", "passwd", "-6", "-stdin"}, s.Password, true)
		if err != nil {
			return nil, fmt.Errorf("hash password: %w", err)
		}
		line := []byte(s.Username + ":" + strings.TrimSpace(string(hash)) + "\n")
		zero(hash)
		m[plan.SecretChpasswdLine] = line
	}
	return m, nil
}

func (e *Executor) emit(ev Event) {
	if e.OnEvent != nil {
		e.OnEvent(ev)
	}
}

func (e *Executor) logf(format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	e.tail.Write([]byte(line))
	if e.Log != nil {
		io.WriteString(e.Log, line)
	}
}

func zero(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// SystemRunner runs real commands. Stderr is appended to Log.
type SystemRunner struct {
	Log io.Writer
	// OnStderr, if set, also receives stderr (for the log tail).
	OnStderr func([]byte)
}

// Run implements Runner.
func (r SystemRunner) Run(ctx context.Context, argv []string, stdin []byte, capture bool) ([]byte, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	if capture {
		cmd.Stdout = &out
	} else {
		cmd.Stdout = &errb
	}
	cmd.Stderr = &errb
	err := cmd.Run()
	if errb.Len() > 0 {
		if r.Log != nil {
			r.Log.Write(errb.Bytes())
		}
		if r.OnStderr != nil {
			r.OnStderr(errb.Bytes())
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", argv[0], err)
	}
	return out.Bytes(), nil
}

// DryRunner prints commands instead of running them. Stdin is not printed.
type DryRunner struct{ W io.Writer }

// RecoveryKeyPlaceholder is returned for captured steps in dry-run mode.
const RecoveryKeyPlaceholder = "DRY-RUN-NOT-A-REAL-KEY"

// Run implements Runner.
func (r DryRunner) Run(_ context.Context, argv []string, stdin []byte, capture bool) ([]byte, error) {
	note := ""
	if stdin != nil {
		note = "   (secret on stdin)"
	}
	fmt.Fprintf(r.W, "  %s%s\n", strings.Join(argv, " "), note)
	if capture {
		return []byte(RecoveryKeyPlaceholder + "\n"), nil
	}
	return nil, nil
}

// tailBuffer keeps the last bytes written, for failure reports.
type tailBuffer struct{ b []byte }

const tailMax = 4096

func (t *tailBuffer) Write(p []byte) {
	t.b = append(t.b, p...)
	if len(t.b) > tailMax {
		t.b = t.b[len(t.b)-tailMax:]
	}
}
func (t *tailBuffer) String() string { return string(t.b) }
