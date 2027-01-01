// Command fristad-installer is the guided installer run from the live ISO.
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/omasuites/installer/internal/checks"
	"github.com/omasuites/installer/internal/exec"
	"github.com/omasuites/installer/internal/manifest"
	"github.com/omasuites/installer/internal/plan"
	"github.com/omasuites/installer/internal/tui"
)

func main() {
	dry := flag.Bool("dry-run", false, "walk the whole flow and print the plan; touch no disks")
	dir := flag.String("embedded", "/run/archiso/bootmnt/fristad/images", "directory with manifest.json and image archives")
	logPath := flag.String("log", "/run/fristad/installer.log", "install log (never contains secrets)")
	flag.Parse()

	var logw io.Writer = io.Discard
	if !*dry {
		if err := os.MkdirAll(filepath.Dir(*logPath), 0o700); err == nil {
			if f, err := os.OpenFile(*logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
				defer f.Close()
				logw = f
			}
		}
	}

	env := checks.SystemEnv(*dir)
	env.DryRun = *dry
	var dryOut bytes.Buffer

	deps := tui.Deps{
		DryRun:   *dry,
		ImageDir: *dir,
		Check:    func() checks.Report { return checks.Run(env, plan.MinDiskBytes) },
		Verify: func(im manifest.Image) error {
			if *dry {
				return nil
			}
			return im.Verify(*dir)
		},
		Install: func(ctx context.Context, im manifest.Image, p plan.Plan, s exec.Secrets, on func(exec.Event)) (exec.Result, error) {
			var r exec.Runner = exec.SystemRunner{Log: logw}
			if *dry {
				r = exec.DryRunner{W: &dryOut}
			}
			ex := &exec.Executor{Runner: r, Image: im, ImageDir: *dir, Log: logw, OnEvent: on, DryRun: *dry}
			res, err := ex.Run(ctx, p, s)
			if err != nil && !*dry {
				ex.Cleanup(ctx)
			}
			return res, err
		},
	}

	m := tui.New(deps)
	if _, err := tea.NewProgram(m).Run(); err != nil {
		fmt.Fprintln(os.Stderr, "fristad-installer:", err)
		os.Exit(1)
	}
	if *dry && dryOut.Len() > 0 {
		fmt.Println("Dry run: the install would execute, in order:")
		fmt.Print(dryOut.String())
	}
	if _, failed := m.Finished(); failed {
		os.Exit(1)
	}
}
