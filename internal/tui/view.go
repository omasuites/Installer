package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/omasuites/installer/internal/checks"
	"github.com/omasuites/installer/internal/exec"
)

var (
	bold = lipgloss.NewStyle().Bold(true)
	dim  = lipgloss.NewStyle().Faint(true)
	red  = lipgloss.NewStyle().Foreground(lipgloss.Color("1")).Bold(true)
	grn  = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	ylw  = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
)

// View renders the current page.
func (m *Model) View() string {
	var b strings.Builder
	title := "Fristad installer"
	if m.deps.DryRun {
		title += "  [DRY RUN: nothing will be written]"
	}
	b.WriteString(bold.Render(title) + "\n\n")
	switch m.page {
	case pageChecks:
		m.viewChecks(&b)
	case pageChoices:
		m.viewChoice(&b)
	case pageSummary:
		m.viewSummary(&b)
	case pageProgress:
		m.viewProgress(&b)
	case pageDone:
		m.viewDone(&b)
	case pageFailed:
		m.viewFailed(&b)
	}
	return b.String()
}

func (m *Model) viewChecks(b *strings.Builder) {
	if !m.checked {
		b.WriteString("Checking this machine...\n")
		return
	}
	for _, c := range m.report.Checks {
		mark := grn.Render("ok  ")
		switch c.Status {
		case checks.Warn:
			mark = ylw.Render("warn")
		case checks.Fail:
			mark = red.Render("FAIL")
		}
		fmt.Fprintf(b, " %s  %s\n", mark, c.Name)
		if c.Detail != "" {
			fmt.Fprintf(b, "       %s\n", dim.Render(c.Detail))
		}
	}
	for _, e := range m.report.Excluded {
		fmt.Fprintf(b, " %s  %s %s\n", dim.Render("skip"), e.Path, dim.Render(e.Reason))
	}
	if m.report.Blocked() {
		b.WriteString("\n" + red.Render("Cannot install.") + " Fix the problems above, then restart.\n\nenter: exit")
	} else {
		b.WriteString("\nenter: continue   q: quit")
	}
}

func (m *Model) viewChoice(b *strings.Builder) {
	q := m.qs[m.cur]
	pos, total := 0, 0
	for i := range m.qs {
		if m.visible(i) {
			total++
			if i <= m.cur {
				pos = total
			}
		}
	}
	fmt.Fprintf(b, "%s %s\n", dim.Render(fmt.Sprintf("(%d/%d)", pos, total)), bold.Render(q.prompt))
	if q.help != "" {
		b.WriteString(dim.Render(q.help) + "\n")
	}
	b.WriteString("\n")
	switch q.kind {
	case kindChoice:
		for i, o := range q.options {
			cursor := "  "
			if i == q.sel {
				cursor = "> "
			}
			b.WriteString(cursor + o.label + "\n")
		}
		b.WriteString(dim.Render("\nup/down: select   enter: next   esc: back"))
	case kindText:
		b.WriteString("> " + string(q.input) + "_\n")
		b.WriteString(dim.Render("\nenter: next   esc: back"))
	case kindSecret:
		b.WriteString("> " + strings.Repeat("*", len(q.input)) + "_\n")
		b.WriteString(dim.Render("\nenter: next   esc: back"))
	}
	if m.lastErr != "" {
		b.WriteString("\n" + red.Render(m.lastErr))
	}
}

// Summary lists every destructive consequence.
func (m *Model) Summary() []string {
	c := m.choices
	var d string
	for _, x := range m.report.Disks {
		if x.Path == c.Disk {
			d = strings.TrimSpace(fmt.Sprintf("%s %s %s", x.Path, checksSize(x.Bytes), x.Model))
		}
	}
	lines := []string{
		"ERASES EVERYTHING on " + d + ". Existing partitions and data cannot be recovered.",
		"Creates a 2 GiB EFI partition and a root partition filling the rest.",
		"Installs " + c.Image.Name() + " (" + c.Image.Digest[:19] + "...) from this medium. No network is used.",
		"Updates will follow " + c.Image.TargetImgRef() + " after first boot.",
	}
	switch {
	case !c.Encrypt:
		lines = append(lines, red.Render("Disk encryption: OFF. Anyone with the disk can read your files."))
	default:
		lines = append(lines, "Disk encryption: LUKS2 with your passphrase.")
		if c.TPM2 {
			lines = append(lines, "TPM2 automatic unlock will be enrolled.")
		}
		if c.Recovery {
			lines = append(lines, "A recovery key will be created and shown once at the end.")
		}
	}
	lines = append(lines,
		fmt.Sprintf("User %s (administrator), host %s, locale %s, timezone %s, keyboard %s.",
			c.Username, c.Hostname, c.Locale, c.Timezone, c.Keymap))
	return lines
}

func (m *Model) viewSummary(b *strings.Builder) {
	b.WriteString(bold.Render("Review") + "\n\n")
	for _, l := range m.Summary() {
		b.WriteString(" - " + l + "\n")
	}
	b.WriteString("\n")
	if err, done := m.imageState(); !done {
		b.WriteString(ylw.Render("Verifying the embedded image... please wait.") + "\n")
	} else if err != nil {
		b.WriteString(red.Render("The installer medium is corrupt: "+err.Error()) + "\nWrite the ISO to the USB again. Nothing was changed.\n")
		b.WriteString(dim.Render("\nesc: back   ctrl+c: quit"))
		return
	}
	fmt.Fprintf(b, "Type %s to begin: %s_\n", red.Render(ConfirmWord), string(m.confirm))
	b.WriteString(dim.Render("\nenter: install   esc: back"))
}

func (m *Model) viewProgress(b *strings.Builder) {
	b.WriteString(bold.Render("Installing") + dim.Render("  (do not power off)") + "\n\n")
	for _, s := range m.steps {
		mark := "  .  "
		switch {
		case s.done && s.state == exec.Done:
			mark = grn.Render(" done")
		case s.done && s.state == exec.Failed:
			mark = red.Render(" FAIL")
		case s.state == exec.Started && !s.done:
			mark = ylw.Render(" ... ")
		}
		fmt.Fprintf(b, "%s %s\n", mark, s.desc)
	}
}

func (m *Model) viewDone(b *strings.Builder) {
	if m.deps.DryRun {
		b.WriteString(ylw.Render("Dry run finished. Nothing was written to any disk.") + "\n\n")
	} else {
		b.WriteString(grn.Render("Installation complete.") + "\n\n")
	}
	if k := m.result.RecoveryKey; k != "" {
		b.WriteString(bold.Render("Recovery key") + "\n\n  " + k + "\n\n")
		b.WriteString(red.Render("Write this down now. It is shown only once and is not saved anywhere.") + "\n\n")
	}
	b.WriteString("Remove the USB stick and reboot. On first boot you will reach the login screen.\n")
	b.WriteString("Updates arrive with `bootc upgrade` and can be rolled back from the boot menu.\n")
	b.WriteString(dim.Render("\nenter: exit to shell (then run `reboot`)"))
}

func (m *Model) viewFailed(b *strings.Builder) {
	b.WriteString(red.Render("Installation failed.") + "\n\n")
	if m.failure != nil {
		fmt.Fprintf(b, "Failing step: %s\n%v\n\n", m.failure.Step.Description, m.failure.Err)
		if m.failure.LogTail != "" {
			b.WriteString(dim.Render(m.failure.LogTail) + "\n")
		}
	} else {
		b.WriteString(m.failText + "\n\n")
	}
	b.WriteString("The target disk is in an unknown state and has been unmounted where possible.\n")
	b.WriteString("Restart the installer to try again. Nothing is half-hidden: the full log is in the log file.\n")
	b.WriteString(dim.Render("\nenter: exit to shell"))
}
