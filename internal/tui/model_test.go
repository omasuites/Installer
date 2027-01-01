package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/omasuites/installer/internal/checks"
	"github.com/omasuites/installer/internal/exec"
	"github.com/omasuites/installer/internal/manifest"
	"github.com/omasuites/installer/internal/plan"
)

var h64 = strings.Repeat("b", 64)

func img(variant, channel string) manifest.Image {
	return manifest.Image{Variant: variant, Channel: channel, Ref: "ghcr.io/omasuites/fristad", Digest: "sha256:" + h64,
		Archive: variant + "-" + channel + ".tar", SHA256: h64, Size: 1}
}

func report(tpm bool, blocked bool) checks.Report {
	m := &manifest.Manifest{Schema: 1, Images: []manifest.Image{img("gaming", "stable"), img("workstation", "stable"), img("workstation", "testing")}}
	r := checks.Report{
		Manifest: m,
		Disks:    []checks.Disk{{Path: "/dev/nvme0n1", Model: "Samsung", Serial: "S1", Bytes: 1 << 40}, {Path: "/dev/sdb", Bytes: 64 << 30}},
		Checks:   []checks.Check{{Name: "UEFI boot"}},
	}
	if tpm {
		r.Checks = append(r.Checks, checks.Check{Name: "TPM 2.0"})
	} else {
		r.Checks = append(r.Checks, checks.Check{Name: "TPM 2.0", Status: checks.Warn})
	}
	if blocked {
		r.Checks = append(r.Checks, checks.Check{Name: "Disks", Status: checks.Fail, Detail: "none"})
	}
	return r
}

type harness struct {
	t       *testing.T
	m       *Model
	verify  func(manifest.Image) error
	install func(context.Context, manifest.Image, plan.Plan, exec.Secrets, func(exec.Event)) (exec.Result, error)
	got     exec.Secrets
	ran     plan.Plan
}

func newHarness(t *testing.T, r checks.Report) *harness {
	h := &harness{t: t, verify: func(manifest.Image) error { return nil }}
	h.install = func(_ context.Context, _ manifest.Image, p plan.Plan, s exec.Secrets, on func(exec.Event)) (exec.Result, error) {
		h.ran = p
		h.got = exec.Secrets{Username: s.Username, Password: append([]byte(nil), s.Password...), LUKSPassphrase: append([]byte(nil), s.LUKSPassphrase...)}
		for i, st := range p.Steps {
			on(exec.Event{Step: st, Index: i, Total: len(p.Steps), State: exec.Started})
			on(exec.Event{Step: st, Index: i, Total: len(p.Steps), State: exec.Done})
		}
		return exec.Result{RecoveryKey: "rk-1234"}, nil
	}
	h.m = New(Deps{
		Check:    func() checks.Report { return r },
		Verify:   func(im manifest.Image) error { return h.verify(im) },
		ImageDir: "/iso/images",
		Install: func(c context.Context, i manifest.Image, p plan.Plan, s exec.Secrets, on func(exec.Event)) (exec.Result, error) {
			return h.install(c, i, p, s, on)
		},
	})
	return h
}

// send delivers a message and runs any resulting commands to completion.
func (h *harness) send(msg tea.Msg) {
	_, cmd := h.m.Update(msg)
	h.drain(cmd)
}

func (h *harness) drain(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	msg := cmd()
	switch v := msg.(type) {
	case tea.BatchMsg:
		for _, c := range v {
			h.drain(c)
		}
	case nil:
	default:
		_, next := h.m.Update(v)
		h.drain(next)
	}
}

func (h *harness) boot() {
	h.drain(h.m.Init())
}

func (h *harness) typ(s string) {
	for _, r := range s {
		h.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}
func (h *harness) enter() { h.send(tea.KeyMsg{Type: tea.KeyEnter}) }
func (h *harness) esc()   { h.send(tea.KeyMsg{Type: tea.KeyEsc}) }
func (h *harness) down()  { h.send(tea.KeyMsg{Type: tea.KeyDown}) }
func (h *harness) clear(n int) {
	for i := 0; i < n; i++ {
		h.send(tea.KeyMsg{Type: tea.KeyBackspace})
	}
}

func (h *harness) cur() string { return h.m.qs[h.m.cur].id }

// answerAll walks all questions with valid answers for an encrypted install.
func (h *harness) answerAll(tpm bool) {
	h.enter() // image (default workstation:stable)
	h.down()  // second disk
	h.enter() // disk /dev/sdb
	h.enter() // encrypt yes
	h.typ("luks-pass-1")
	h.enter()
	h.typ("luks-pass-1")
	h.enter()
	if tpm {
		h.enter() // tpm yes
	}
	h.enter() // recovery yes
	h.clear(4)
	h.typ("ed")
	h.enter()
	h.typ("user-pass-1")
	h.enter()
	h.typ("user-pass-1")
	h.enter()
	h.enter()
	h.enter()
	h.enter()
	h.enter() // host, locale, tz, keymap defaults
}

func TestHappyPath(t *testing.T) {
	h := newHarness(t, report(true, false))
	h.boot()
	if h.m.page != pageChecks {
		t.Fatal("should start on checks")
	}
	if h.m.verified["workstation:stable"] != nil || len(h.m.verified) != 3 {
		t.Fatalf("background verify: %v", h.m.verified)
	}
	h.enter()
	if h.m.page != pageChoices || h.cur() != "image" {
		t.Fatalf("page %v cur %s", h.m.page, h.cur())
	}
	if h.m.q("image").value() != "workstation:stable" {
		t.Fatalf("default image %s", h.m.q("image").value())
	}
	h.answerAll(true)
	if h.m.page != pageSummary {
		t.Fatalf("page = %v, err %q", h.m.page, h.m.lastErr)
	}
	sum := strings.Join(h.m.Summary(), "\n")
	for _, want := range []string{"ERASES EVERYTHING on /dev/sdb", "workstation:stable", "LUKS2", "TPM2", "recovery key", "ghcr.io/omasuites/fristad:stable"} {
		if !strings.Contains(sum, want) {
			t.Errorf("summary lacks %q:\n%s", want, sum)
		}
	}
	// Wrong words do not start the install.
	h.typ("erase")
	h.enter()
	h.clear(5)
	h.typ("ERASE ")
	h.enter()
	if h.m.page != pageSummary || h.ran.Steps != nil {
		t.Fatal("started without exact confirmation")
	}
	h.clear(6)
	h.typ("ERASE")
	h.enter()
	if h.m.page != pageDone || h.m.result.RecoveryKey != "rk-1234" {
		t.Fatalf("page %v", h.m.page)
	}
	if string(h.got.Password) != "user-pass-1" || string(h.got.LUKSPassphrase) != "luks-pass-1" || h.got.Username != "ed" {
		t.Fatalf("secrets = %+v", h.got)
	}
	if h.ran.Steps[0].ID != "verify-image" {
		t.Fatal("plan did not start with verification")
	}
	for _, s := range h.ran.Steps {
		if a := strings.Join(s.Argv, " "); s.Destructive && !strings.Contains(a, "/dev/sdb") && !strings.Contains(a, "/dev/mapper/") {
			t.Fatalf("destructive step not on chosen disk: %v", s.Argv)
		}
	}
	// Secrets are gone from the model after install.
	if h.m.userPass != nil || h.m.luksPass != nil || len(h.m.q("pass").input) != 0 || len(h.m.q("luks").input) != 0 {
		t.Fatal("secrets retained")
	}
	if !strings.Contains(h.m.View(), "rk-1234") || !strings.Contains(h.m.View(), "only once") {
		t.Fatal("done page lacks recovery key warning")
	}
}

func TestNoEncryptionSkipsEncryptionQuestions(t *testing.T) {
	h := newHarness(t, report(true, false))
	h.boot()
	h.enter()
	h.enter() // image
	h.enter() // disk
	h.down()  // encrypt: No
	if h.m.q("encrypt").value() != "no" {
		t.Fatal("expected no")
	}
	h.enter()
	if h.cur() != "user" {
		t.Fatalf("next question = %s", h.cur())
	}
}

func TestTPMQuestionHiddenWithoutTPM(t *testing.T) {
	h := newHarness(t, report(false, false))
	h.boot()
	h.enter()
	h.enter()
	h.enter()
	h.enter() // image, disk, encrypt yes
	h.typ("luks-pass-1")
	h.enter()
	h.typ("luks-pass-1")
	h.enter()
	if h.cur() != "recovery" {
		t.Fatalf("got %s", h.cur())
	}
}

func TestValidationAndBack(t *testing.T) {
	h := newHarness(t, report(true, false))
	h.boot()
	h.enter()
	h.enter()
	h.enter()
	h.enter() // through encrypt
	h.typ("short")
	h.enter()
	if h.cur() != "luks" || h.m.lastErr == "" {
		t.Fatal("short passphrase accepted")
	}
	h.clear(5)
	h.typ("long-enough")
	h.enter()
	h.typ("different-one")
	h.enter()
	if h.cur() != "luks2" || h.m.lastErr == "" {
		t.Fatal("mismatch accepted")
	}
	h.esc()
	if h.cur() != "luks" {
		t.Fatalf("back went to %s", h.cur())
	}
	// Back all the way out returns to checks.
	for i := 0; i < 5; i++ {
		h.esc()
	}
	if h.m.page != pageChecks {
		t.Fatalf("page %v", h.m.page)
	}
}

func TestUsernameRules(t *testing.T) {
	h := newHarness(t, report(false, false))
	h.boot()
	h.enter()
	h.enter()
	h.enter()
	h.down()
	h.enter() // encrypt no
	for _, bad := range []string{"root", "Bad Name", "-x", ""} {
		h.clear(20)
		h.typ(bad)
		h.enter()
		if h.cur() != "user" {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestBlockedChecksCannotProceed(t *testing.T) {
	h := newHarness(t, report(true, true))
	h.boot()
	h.enter()
	if h.m.page != pageChecks {
		t.Fatal("proceeded past failing checks")
	}
	if !strings.Contains(h.m.View(), "Cannot install") {
		t.Fatal("no reason shown")
	}
}

func TestCorruptMediumBlocksConfirmation(t *testing.T) {
	h := newHarness(t, report(true, false))
	h.verify = func(im manifest.Image) error {
		if im.Name() == "workstation:stable" {
			return manifest.ErrChecksum
		}
		return nil
	}
	h.boot()
	h.enter()
	h.enter() // image
	h.enter() // disk
	h.down()
	h.enter() // encrypt no
	h.clear(4)
	h.typ("ed")
	h.enter()
	h.typ("user-pass-1")
	h.enter()
	h.typ("user-pass-1")
	h.enter()
	h.enter()
	h.enter()
	h.enter()
	h.enter()
	if h.m.page != pageSummary {
		t.Fatalf("page %v %q", h.m.page, h.m.lastErr)
	}
	h.typ("ERASE")
	h.enter()
	if h.m.page != pageSummary || h.ran.Steps != nil {
		t.Fatal("installed from corrupt medium")
	}
	if !strings.Contains(h.m.View(), "corrupt") {
		t.Fatal("corruption not explained")
	}
}

func TestFailureShowsStepAndStopsAtFailedPage(t *testing.T) {
	h := newHarness(t, report(true, false))
	h.install = func(_ context.Context, _ manifest.Image, p plan.Plan, _ exec.Secrets, on func(exec.Event)) (exec.Result, error) {
		on(exec.Event{Step: p.Steps[3], Index: 3, Total: len(p.Steps), State: exec.Failed})
		return exec.Result{}, &exec.StepError{Step: p.Steps[3], Err: errors.New("boom"), LogTail: "$ sgdisk ..."}
	}
	cleaned := false
	h.m.deps.Cleanup = func(context.Context) { cleaned = true }
	h.boot()
	h.enter()
	h.enter()
	h.enter()
	h.down()
	h.enter()
	h.clear(4)
	h.typ("ed")
	h.enter()
	h.typ("user-pass-1")
	h.enter()
	h.typ("user-pass-1")
	h.enter()
	h.enter()
	h.enter()
	h.enter()
	h.enter()
	h.typ("ERASE")
	h.enter()
	if h.m.page != pageFailed || !cleaned {
		t.Fatalf("page %v cleaned %v", h.m.page, cleaned)
	}
	v := h.m.View()
	if !strings.Contains(v, p3(h)) || !strings.Contains(v, "sgdisk") || !strings.Contains(v, "boom") {
		t.Fatalf("failure view:\n%s", v)
	}
}

func p3(h *harness) string { return h.m.plan.Steps[3].Description }

func TestNoEscapeDuringProgress(t *testing.T) {
	m := New(Deps{})
	m.page = pageProgress
	for _, k := range []tea.KeyMsg{{Type: tea.KeyCtrlC}, {Type: tea.KeyEsc}, {Type: tea.KeyEnter}} {
		if _, cmd := m.Update(k); cmd != nil {
			t.Fatalf("key %v did something during install", k)
		}
	}
}

func TestSecretsMaskedInView(t *testing.T) {
	h := newHarness(t, report(false, false))
	h.boot()
	h.enter()
	h.enter()
	h.enter()
	h.enter()
	h.typ("topsecret-pw")
	if v := h.m.View(); strings.Contains(v, "topsecret") || !strings.Contains(v, "************") {
		t.Fatalf("not masked:\n%s", v)
	}
}
