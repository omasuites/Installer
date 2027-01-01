// Package tui is the guided installer flow: checks, choices, typed
// confirmation, progress, done. Keyboard only; works on a plain TTY.
package tui

import (
	"context"
	"errors"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/omasuites/installer/internal/checks"
	"github.com/omasuites/installer/internal/exec"
	"github.com/omasuites/installer/internal/manifest"
	"github.com/omasuites/installer/internal/plan"
)

// ConfirmWord must be typed to start the install.
const ConfirmWord = "ERASE"

// MinSecretLen is the shortest accepted password or passphrase.
const MinSecretLen = 8

type page int

const (
	pageChecks page = iota
	pageChoices
	pageSummary
	pageProgress
	pageDone
	pageFailed
)

// Deps are the side effects the model needs. Tests replace them.
type Deps struct {
	// Check gathers the environment report.
	Check func() checks.Report
	// Verify checks an embedded image archive. Runs in the background.
	Verify func(manifest.Image) error
	// ImageDir is where archives live.
	ImageDir string
	// Install runs the plan. Secrets are zeroed by the implementation.
	Install func(ctx context.Context, img manifest.Image, p plan.Plan, s exec.Secrets, on func(exec.Event)) (exec.Result, error)
	// Cleanup is the safe exit after a failed install.
	Cleanup func(ctx context.Context)
	// DryRun is shown in the UI; nothing is written.
	DryRun bool
}

// Model is the Bubble Tea model.
type Model struct {
	deps Deps
	page page

	report   checks.Report
	checked  bool
	verified map[string]error // image name -> result; absent while pending

	qs  []*question
	cur int // index into qs

	confirm []rune

	events   chan tea.Msg
	steps    []stepView
	result   exec.Result
	failure  *exec.StepError
	failText string

	// Secrets, collected as bytes. Memory only.
	luksPass []byte
	userPass []byte

	width   int
	lastErr string // validation message for the current question
	// Chosen is the plan built at the summary page.
	plan    plan.Plan
	choices plan.Choices
}

type stepView struct {
	desc  string
	state exec.State
	done  bool
}

// New returns a model at the checks page.
func New(d Deps) *Model {
	return &Model{deps: d, verified: map[string]error{}}
}

// Message types.
type (
	checkedMsg  checks.Report
	verifiedMsg struct {
		name string
		err  error
	}
	eventMsg    exec.Event
	finishedMsg struct {
		res exec.Result
		err error
	}
)

// Init starts the checks.
func (m *Model) Init() tea.Cmd {
	return func() tea.Msg { return checkedMsg(m.deps.Check()) }
}

// Update handles messages.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
	case checkedMsg:
		m.report, m.checked = checks.Report(msg), true
		if !m.report.Blocked() {
			return m, m.startVerify()
		}
	case verifiedMsg:
		m.verified[msg.name] = msg.err
	case eventMsg:
		m.applyEvent(exec.Event(msg))
		return m, m.waitEvent()
	case finishedMsg:
		m.wipeSecrets()
		if msg.err != nil {
			m.page = pageFailed
			var se *exec.StepError
			if errors.As(msg.err, &se) {
				m.failure = se
			}
			m.failText = msg.err.Error()
			return m, m.cleanup()
		}
		m.result, m.page = msg.res, pageDone
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m *Model) startVerify() tea.Cmd {
	var cmds []tea.Cmd
	for _, im := range m.report.Manifest.Images {
		im := im
		cmds = append(cmds, func() tea.Msg { return verifiedMsg{im.Name(), m.deps.Verify(im)} })
	}
	return tea.Batch(cmds...)
}

func (m *Model) cleanup() tea.Cmd {
	return func() tea.Msg {
		if m.deps.Cleanup != nil {
			m.deps.Cleanup(context.Background())
		}
		return nil
	}
}

func (m *Model) key(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := msg.String()
	// No escape hatch once execution starts: a half-finished install must
	// not be interrupted by a stray Ctrl+C.
	if m.page == pageProgress {
		return m, nil
	}
	if s == "ctrl+c" {
		return m, tea.Quit
	}
	switch m.page {
	case pageChecks:
		switch {
		case s == "q" || s == "esc":
			return m, tea.Quit
		case s == "enter" && m.checked && !m.report.Blocked():
			m.startChoices()
		case s == "enter" && m.checked && m.report.Blocked():
			return m, tea.Quit
		}
	case pageChoices:
		return m.choiceKey(msg)
	case pageSummary:
		return m.summaryKey(msg)
	case pageDone, pageFailed:
		if s == "enter" {
			return m, tea.Quit
		}
	}
	return m, nil
}

func (m *Model) summaryKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.confirm = nil
		m.page = pageChoices
		m.cur = m.lastVisible()
	case tea.KeyBackspace:
		if len(m.confirm) > 0 {
			m.confirm = m.confirm[:len(m.confirm)-1]
		}
	case tea.KeyEnter:
		if string(m.confirm) != ConfirmWord {
			return m, nil
		}
		if err, done := m.imageState(); !done || err != nil {
			return m, nil
		}
		return m, m.startInstall()
	case tea.KeyRunes, tea.KeySpace:
		if len(m.confirm) < 16 {
			m.confirm = append(m.confirm, msg.Runes...)
		}
	}
	return m, nil
}

// imageState reports verification of the chosen image.
func (m *Model) imageState() (error, bool) {
	err, ok := m.verified[m.choices.Image.Name()]
	return err, ok
}

func (m *Model) startInstall() tea.Cmd {
	m.page = pageProgress
	m.steps = make([]stepView, len(m.plan.Steps))
	for i, s := range m.plan.Steps {
		m.steps[i].desc = s.Description
	}
	for _, q := range m.qs { // secrets now live only in m.luksPass / m.userPass
		if q.kind == kindSecret {
			q.input = nil
		}
	}
	m.events = make(chan tea.Msg, 16)
	sec := exec.Secrets{Username: m.choices.Username, Password: m.userPass}
	if m.choices.Encrypt {
		sec.LUKSPassphrase = m.luksPass
	}
	p, img, install, ch := m.plan, m.choices.Image, m.deps.Install, m.events
	run := func() tea.Msg {
		go func() {
			res, err := install(context.Background(), img, p, sec, func(e exec.Event) { ch <- eventMsg(e) })
			ch <- finishedMsg{res, err}
		}()
		return <-ch
	}
	return run
}

func (m *Model) waitEvent() tea.Cmd {
	ch := m.events
	return func() tea.Msg { return <-ch }
}

func (m *Model) applyEvent(e exec.Event) {
	if e.Index < len(m.steps) {
		m.steps[e.Index].state = e.State
		m.steps[e.Index].done = e.State != exec.Started
	}
}

func (m *Model) wipeSecrets() {
	for _, b := range [][]byte{m.luksPass, m.userPass} {
		for i := range b {
			b[i] = 0
		}
	}
	m.luksPass, m.userPass = nil, nil
}

// Finished reports whether the install completed or failed.
func (m *Model) Finished() (done, failed bool) { return m.page == pageDone, m.page == pageFailed }
