package tui

import (
	"errors"
	"fmt"
	"regexp"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/omasuites/installer/internal/plan"
)

type kind int

const (
	kindChoice kind = iota
	kindText
	kindSecret
)

type option struct {
	label string
	value string
}

type question struct {
	id     string
	prompt string
	help   string
	kind   kind

	options []option // kindChoice
	sel     int

	input []rune // kindText, kindSecret
	// confirmOf is the id of the secret this question must repeat.
	confirmOf string

	skip     func(m *Model) bool
	validate func(m *Model, v string) error
}

func (q *question) value() string {
	if q.kind == kindChoice {
		if len(q.options) == 0 {
			return ""
		}
		return q.options[q.sel].value
	}
	return string(q.input)
}

func (m *Model) q(id string) *question {
	for _, q := range m.qs {
		if q.id == id {
			return q
		}
	}
	return nil
}

func (m *Model) encrypting() bool { return m.q("encrypt").value() == "yes" }

var (
	reUser   = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	reHost   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	reLocale = regexp.MustCompile(`^[A-Za-z]{2,3}(_[A-Za-z]{2})?(\.[A-Za-z0-9-]+)?$`)
	reZone   = regexp.MustCompile(`^[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+){0,2}$`)
	reKeymap = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,40}$`)
)

func textRule(re *regexp.Regexp, msg string) func(*Model, string) error {
	return func(_ *Model, v string) error {
		if !re.MatchString(v) {
			return errors.New(msg)
		}
		return nil
	}
}

func secretRule(_ *Model, v string) error {
	if len(v) < MinSecretLen {
		return fmt.Errorf("use at least %d characters", MinSecretLen)
	}
	return nil
}

func confirmRule(of string) func(*Model, string) error {
	return func(m *Model, v string) error {
		if v != m.q(of).value() {
			return errors.New("does not match")
		}
		return nil
	}
}

// startChoices builds the question list from the checks report.
func (m *Model) startChoices() {
	var imgs, disks []option
	for _, im := range m.report.Manifest.Images {
		imgs = append(imgs, option{im.Name(), im.Name()})
	}
	for _, d := range m.report.Disks {
		label := fmt.Sprintf("%s  %s  %s", d.Path, checksSize(d.Bytes), d.Model)
		if d.Serial != "" {
			label += "  (serial " + d.Serial + ")"
		}
		disks = append(disks, option{label, d.Path})
	}
	imgQ := &question{id: "image", prompt: "Which image?", kind: kindChoice, options: imgs,
		help: "Only images embedded in this ISO are offered.",
		skip: func(*Model) bool { return len(imgs) == 1 }}
	for i, o := range imgs {
		if o.value == m.report.Manifest.Default().Name() {
			imgQ.sel = i
		}
	}
	hasTPM := false
	for _, c := range m.report.Checks {
		if c.Name == "TPM 2.0" && c.Status == 0 {
			hasTPM = true
		}
	}
	enc := func(m *Model) bool { return !m.encrypting() }
	m.qs = []*question{
		imgQ,
		{id: "disk", prompt: "Install to which disk?", kind: kindChoice, options: disks,
			help: "The whole disk will be erased. The installer medium is not listed."},
		{id: "encrypt", prompt: "Encrypt the disk?", kind: kindChoice,
			options: []option{{"Yes, encrypt with LUKS2 (recommended)", "yes"}, {"No. Anyone with the disk can read your files", "no"}}},
		{id: "luks", prompt: "Disk encryption passphrase", kind: kindSecret, skip: enc, validate: func(m *Model, v string) error { return secretRule(m, v) },
			help: "Asked at every boot unless you enable automatic unlock."},
		{id: "luks2", prompt: "Repeat passphrase", kind: kindSecret, skip: enc, confirmOf: "luks", validate: confirmRule("luks")},
		{id: "tpm2", prompt: "Unlock automatically with the TPM?", kind: kindChoice,
			options: []option{{"Yes", "yes"}, {"No, ask for the passphrase", "no"}},
			skip:    func(m *Model) bool { return !m.encrypting() || !hasTPM },
			help:    "Bound to Secure Boot state. The passphrase still works."},
		{id: "recovery", prompt: "Create a recovery key?", kind: kindChoice,
			options: []option{{"Yes, show it once at the end", "yes"}, {"No", "no"}}, skip: enc},
		{id: "user", prompt: "Username", kind: kindText, input: []rune("user"),
			validate: func(m *Model, v string) error {
				if v == "root" || !reUser.MatchString(v) {
					return errors.New("lowercase letters, digits, _ and -, starting with a letter; not root")
				}
				return nil
			}},
		{id: "pass", prompt: "Password", kind: kindSecret, validate: func(m *Model, v string) error { return secretRule(m, v) },
			help: "For login and sudo. There is no default password and no root password."},
		{id: "pass2", prompt: "Repeat password", kind: kindSecret, confirmOf: "pass", validate: confirmRule("pass")},
		{id: "host", prompt: "Hostname", kind: kindText, input: []rune("fristad"),
			validate: textRule(reHost, "letters, digits and hyphens only")},
		{id: "locale", prompt: "Locale", kind: kindText, input: []rune("en_US.UTF-8"),
			validate: textRule(reLocale, "e.g. en_US.UTF-8")},
		{id: "tz", prompt: "Timezone", kind: kindText, input: []rune("UTC"),
			validate: textRule(reZone, "e.g. Europe/London")},
		{id: "keymap", prompt: "Keyboard layout", kind: kindText, input: []rune("us"),
			validate: textRule(reKeymap, "console keymap name, e.g. us, de, uk")},
	}
	m.page, m.cur = pageChoices, m.firstVisible()
}

func checksSize(b int64) string {
	const gib = 1 << 30
	if b >= 1<<40 {
		return fmt.Sprintf("%.1f TiB", float64(b)/(1<<40))
	}
	return fmt.Sprintf("%d GiB", b/gib)
}

func (m *Model) visible(i int) bool {
	q := m.qs[i]
	return q.skip == nil || !q.skip(m)
}

func (m *Model) firstVisible() int {
	for i := range m.qs {
		if m.visible(i) {
			return i
		}
	}
	return 0
}

func (m *Model) lastVisible() int {
	for i := len(m.qs) - 1; i >= 0; i-- {
		if m.visible(i) {
			return i
		}
	}
	return 0
}

// answeredYes is true only when the question was shown and answered yes.
func (m *Model) answeredYes(id string) bool {
	for i, q := range m.qs {
		if q.id == id {
			return m.visible(i) && q.value() == "yes"
		}
	}
	return false
}

func (m *Model) choiceKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	q := m.qs[m.cur]
	switch msg.Type {
	case tea.KeyEsc:
		m.lastErr = ""
		for i := m.cur - 1; i >= 0; i-- {
			if m.visible(i) {
				m.cur = i
				return m, nil
			}
		}
		m.page = pageChecks
	case tea.KeyEnter:
		if q.validate != nil {
			if err := q.validate(m, q.value()); err != nil {
				m.lastErr = err.Error()
				return m, nil
			}
		}
		m.lastErr = ""
		for i := m.cur + 1; i < len(m.qs); i++ {
			if m.visible(i) {
				m.cur = i
				return m, nil
			}
		}
		return m, m.finishChoices()
	case tea.KeyUp:
		if q.kind == kindChoice && q.sel > 0 {
			q.sel--
		}
	case tea.KeyDown:
		if q.kind == kindChoice && q.sel < len(q.options)-1 {
			q.sel++
		}
	case tea.KeyBackspace:
		if q.kind != kindChoice && len(q.input) > 0 {
			q.input = q.input[:len(q.input)-1]
			m.lastErr = ""
		}
	case tea.KeyRunes, tea.KeySpace:
		if q.kind != kindChoice {
			q.input = append(q.input, msg.Runes...)
			m.lastErr = ""
		}
	}
	return m, nil
}

// finishChoices builds the plan and moves to the summary page.
func (m *Model) finishChoices() tea.Cmd {
	img, _ := m.report.Manifest.Find(splitName(m.q("image").value()))
	var disk checksDisk
	for _, d := range m.report.Disks {
		if d.Path == m.q("disk").value() {
			disk = checksDisk{d.Path, d.Bytes}
		}
	}
	c := plan.Choices{
		Image: img, ImageDir: m.deps.ImageDir, Disk: disk.path, DiskBytes: disk.bytes,
		Encrypt:  m.encrypting(),
		TPM2:     m.answeredYes("tpm2"),
		Recovery: m.answeredYes("recovery"),
		Username: m.q("user").value(), Hostname: m.q("host").value(),
		Locale: m.q("locale").value(), Timezone: m.q("tz").value(), Keymap: m.q("keymap").value(),
	}
	p, err := plan.Build(c)
	if err != nil {
		m.lastErr = err.Error()
		return nil
	}
	m.plan, m.choices = p, c
	m.userPass = []byte(m.q("pass").value())
	m.luksPass = nil
	if c.Encrypt {
		m.luksPass = []byte(m.q("luks").value())
	}
	m.page = pageSummary
	return nil
}

type checksDisk struct {
	path  string
	bytes int64
}

func splitName(n string) (string, string) {
	for i := 0; i < len(n); i++ {
		if n[i] == ':' {
			return n[:i], n[i+1:]
		}
	}
	return n, ""
}
