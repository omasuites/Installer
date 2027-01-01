package exec

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/omasuites/installer/internal/manifest"
	"github.com/omasuites/installer/internal/plan"
)

type call struct {
	argv  []string
	stdin string
}

type fake struct {
	calls  []call
	failOn string // argv[0] to fail on
}

func (f *fake) Run(_ context.Context, argv []string, stdin []byte, capture bool) ([]byte, error) {
	f.calls = append(f.calls, call{argv, string(stdin)})
	if argv[0] == f.failOn {
		return nil, errors.New("boom")
	}
	switch {
	case argv[0] == "openssl":
		return []byte("$6$salt$hash\n"), nil
	case capture:
		return []byte("aaaa-bbbb-cccc\n"), nil
	}
	return nil, nil
}

func setup(t *testing.T, encrypt, rec bool) (plan.Plan, manifest.Image, string) {
	dir := t.TempDir()
	data := []byte("archive")
	sum := sha256.Sum256(data)
	im := manifest.Image{Variant: "workstation", Channel: "stable", Ref: "ghcr.io/omasuites/fristad",
		Digest: "sha256:" + strings.Repeat("a", 64), Archive: "w.tar", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
	os.WriteFile(filepath.Join(dir, "w.tar"), data, 0o600)
	p, err := plan.Build(plan.Choices{Image: im, ImageDir: dir, Disk: "/dev/vda", DiskBytes: 64 << 30,
		Encrypt: encrypt, Recovery: rec, Username: "ed", Hostname: "h", Locale: "en_US.UTF-8", Timezone: "UTC", Keymap: "us"})
	if err != nil {
		t.Fatal(err)
	}
	return p, im, dir
}

// Rewrite the marker path so the test doesn't write under /run.
func redirect(p plan.Plan, dir string) {
	for i, s := range p.Steps {
		if s.File != nil {
			f := *s.File
			f.Path = filepath.Join(dir, "marker")
			p.Steps[i].File = &f
		}
	}
}

func TestRunOrderSecretsAndRecoveryKey(t *testing.T) {
	p, im, dir := setup(t, true, true)
	redirect(p, t.TempDir())
	f := &fake{}
	var log bytes.Buffer
	ex := &Executor{Runner: f, Image: im, ImageDir: dir, Log: &log}
	res, err := ex.Run(context.Background(), p, Secrets{LUKSPassphrase: []byte("CANARY-LUKS"), Username: "ed", Password: []byte("CANARY-PW")})
	if err != nil {
		t.Fatal(err)
	}
	if res.RecoveryKey != "aaaa-bbbb-cccc" {
		t.Fatalf("recovery key %q", res.RecoveryKey)
	}
	// Commands ran verbatim and in plan order (openssl first, for hashing).
	if f.calls[0].argv[0] != "openssl" || f.calls[0].stdin != "CANARY-PW" {
		t.Fatalf("hash call: %+v", f.calls[0])
	}
	var got []string
	for _, c := range f.calls[1:] {
		got = append(got, strings.Join(c.argv, " "))
	}
	var want []string
	for _, s := range p.Steps {
		if len(s.Argv) > 0 {
			want = append(want, strings.Join(s.Argv, " "))
		}
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatal("executed commands differ from plan")
	}
	for _, c := range f.calls {
		if strings.Contains(strings.Join(c.argv, " "), "CANARY") {
			t.Fatal("secret in argv")
		}
		if c.argv[0] == "chpasswd" && c.stdin != "ed:$6$salt$hash\n" {
			t.Fatalf("chpasswd stdin %q", c.stdin)
		}
	}
	for _, s := range []string{"CANARY-LUKS", "CANARY-PW", "aaaa-bbbb", "$6$salt"} {
		if strings.Contains(log.String(), s) {
			t.Fatalf("log contains %q", s)
		}
	}
}

func TestTamperedImageAbortsBeforeAnyWrite(t *testing.T) {
	p, im, dir := setup(t, true, false)
	os.WriteFile(filepath.Join(dir, "w.tar"), []byte("tampered"), 0o600)
	f := &fake{}
	ex := &Executor{Runner: f, Image: im, ImageDir: dir}
	_, err := ex.Run(context.Background(), p, Secrets{LUKSPassphrase: []byte("x"), Username: "ed", Password: []byte("y")})
	var se *StepError
	if !errors.As(err, &se) || se.Step.ID != "verify-image" || !errors.Is(err, manifest.ErrChecksum) {
		t.Fatalf("err = %v", err)
	}
	for _, c := range f.calls {
		if c.argv[0] != "openssl" {
			t.Fatalf("command ran before verification: %v", c.argv)
		}
	}
}

func TestFailureStopsAndReports(t *testing.T) {
	p, im, dir := setup(t, true, false)
	f := &fake{failOn: "mkfs.ext4"}
	var events []Event
	ex := &Executor{Runner: f, Image: im, ImageDir: dir, OnEvent: func(e Event) { events = append(events, e) }}
	_, err := ex.Run(context.Background(), p, Secrets{LUKSPassphrase: []byte("x"), Username: "ed", Password: []byte("y")})
	var se *StepError
	if !errors.As(err, &se) || se.Step.ID != "mkfs-root" {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(se.LogTail, "mkfs.ext4") {
		t.Fatalf("tail: %q", se.LogTail)
	}
	for _, c := range f.calls {
		if c.argv[0] == "skopeo" || c.argv[0] == "podman" {
			t.Fatal("ran past failed step")
		}
	}
	if last := events[len(events)-1]; last.State != Failed {
		t.Fatal("last event not Failed")
	}
	n := 0
	for _, c := range f.calls {
		if c.argv[0] == "mkfs.ext4" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("destructive step ran %d times", n)
	}
}

func TestDryRunTouchesNothing(t *testing.T) {
	p, im, _ := setup(t, true, true)
	var out bytes.Buffer
	ex := &Executor{Runner: DryRunner{W: &out}, Image: im, ImageDir: "/nonexistent", DryRun: true}
	res, err := ex.Run(context.Background(), p, Secrets{LUKSPassphrase: []byte("CANARY"), Username: "ed", Password: []byte("CANARY2")})
	if err != nil {
		t.Fatal(err)
	}
	if res.RecoveryKey != RecoveryKeyPlaceholder {
		t.Fatal("placeholder key expected")
	}
	if !strings.Contains(out.String(), "sgdisk") || strings.Contains(out.String(), "CANARY") {
		t.Fatalf("dry-run output:\n%s", out.String())
	}
}
