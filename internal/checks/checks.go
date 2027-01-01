// Package checks inspects the live environment: firmware, privileges,
// tools, embedded images and candidate disks. Network is deliberately not
// checked; the installer is offline by design.
package checks

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"

	"github.com/omasuites/installer/internal/manifest"
)

// Status of one check.
type Status int

const (
	Pass Status = iota
	Warn        // shown, does not block
	Fail        // blocks the install
)

// Check is one line on the checks page.
type Check struct {
	Name   string
	Status Status
	Detail string // plain-language reason on Warn/Fail
}

// RequiredTools are executed by the install plan or the executor.
// bootc itself runs from inside the target image, so it is not required here.
var RequiredTools = []string{
	"sgdisk", "wipefs", "udevadm", "cryptsetup", "systemd-cryptenroll",
	"mkfs.fat", "mkfs.ext4", "skopeo", "podman", "openssl",
	"systemd-firstboot", "useradd", "chpasswd", "umount", "mount",
}

// Env abstracts the system so checks are testable.
type Env struct {
	Geteuid  func() int
	Exists   func(path string) bool
	LookPath func(name string) (string, error)
	Lsblk    func() ([]byte, error)
	// EmbeddedDir is where the ISO keeps manifest.json and archives.
	EmbeddedDir string
	// LiveMarker exists only on the live medium (archiso).
	LiveMarker string
	// DryRun downgrades host-specific failures (firmware, root, live medium,
	// tools) to warnings so the flow can be walked on a dev machine.
	DryRun bool
}

// SystemEnv returns the real environment.
func SystemEnv(embeddedDir string) Env {
	return Env{
		Geteuid:  os.Geteuid,
		Exists:   func(p string) bool { _, err := os.Stat(p); return err == nil },
		LookPath: exec.LookPath,
		Lsblk: func() ([]byte, error) {
			return exec.Command("lsblk", "--json", "--bytes", "--tree",
				"--output", "NAME,PATH,TYPE,MODEL,SERIAL,SIZE,RM,MOUNTPOINTS").Output()
		},
		EmbeddedDir: embeddedDir,
		LiveMarker:  "/run/archiso",
	}
}

// Report is the outcome of Run.
type Report struct {
	Checks   []Check
	Manifest *manifest.Manifest
	Disks    []Disk
	Excluded []Excluded
}

// Blocked reports whether any check failed.
func (r Report) Blocked() bool {
	for _, c := range r.Checks {
		if c.Status == Fail {
			return true
		}
	}
	return false
}

// Run executes every check. minDisk is the smallest acceptable disk.
func Run(env Env, minDisk int64) Report {
	var r Report
	add := func(name string, s Status, detail string) {
		r.Checks = append(r.Checks, Check{name, s, detail})
	}
	// soft is for checks that only make sense on the live medium.
	soft := func(name, detail string) {
		if env.DryRun {
			add(name, Warn, detail+" (ignored in dry run)")
			return
		}
		add(name, Fail, detail)
	}

	if env.Exists("/sys/firmware/efi") {
		add("UEFI boot", Pass, "")
	} else {
		soft("UEFI boot", "This machine booted in legacy BIOS mode. Restart and boot the USB in UEFI mode.")
	}
	if env.Geteuid() == 0 {
		add("Running as root", Pass, "")
	} else {
		soft("Running as root", "The installer must run as root on the live medium.")
	}
	if env.Exists(env.LiveMarker) {
		add("Live environment", Pass, "")
	} else {
		soft("Live environment", "This does not look like the live installer medium. Refusing to repartition a running system.")
	}

	m, err := manifest.Load(env.EmbeddedDir)
	if err != nil {
		add("Embedded image", Fail, fmt.Sprintf("No usable image manifest in %s (%v). The ISO may be damaged; write it again.", env.EmbeddedDir, err))
	} else {
		r.Manifest = m
		add("Embedded image", Pass, fmt.Sprintf("%d image(s) available", len(m.Images)))
	}

	var missing []string
	for _, t := range RequiredTools {
		if _, err := env.LookPath(t); err != nil {
			missing = append(missing, t)
		}
	}
	if len(missing) == 0 {
		add("Required tools", Pass, "")
	} else {
		soft("Required tools", "Missing from the live system: "+strings.Join(missing, ", "))
	}

	out, err := env.Lsblk()
	if err != nil {
		add("Disks", Fail, "Could not list disks: "+err.Error())
	} else if disks, excl, err := ParseDisks(out, minDisk); err != nil {
		add("Disks", Fail, "Could not read the disk list: "+err.Error())
	} else {
		r.Disks, r.Excluded = disks, excl
		if len(disks) == 0 {
			add("Disks", Fail, fmt.Sprintf("No disk of at least %s found that is not the install medium.", FormatSize(minDisk)))
		} else {
			add("Disks", Pass, fmt.Sprintf("%d candidate disk(s)", len(disks)))
		}
	}

	if env.Exists("/dev/tpmrm0") || env.Exists("/sys/class/tpm/tpm0") {
		add("TPM 2.0", Pass, "")
	} else {
		add("TPM 2.0", Warn, "No TPM found. Automatic unlock will not be offered; a passphrase still works.")
	}
	return r
}

// Disk is a candidate install target.
type Disk struct {
	Path   string
	Model  string
	Serial string
	Bytes  int64
}

// Excluded is a disk that cannot be chosen, with the reason.
type Excluded struct {
	Path   string
	Reason string
}

// FormatSize renders bytes as GiB/TiB.
func FormatSize(b int64) string {
	const gib = 1 << 30
	if b >= 1<<40 {
		return fmt.Sprintf("%.1f TiB", float64(b)/(1<<40))
	}
	return fmt.Sprintf("%.0f GiB", float64(b)/gib)
}

type lsblkDev struct {
	Path        string     `json:"path"`
	Type        string     `json:"type"`
	Model       *string    `json:"model"`
	Serial      *string    `json:"serial"`
	Size        int64      `json:"size"`
	Mountpoints []*string  `json:"mountpoints"`
	Children    []lsblkDev `json:"children"`
}

// liveMounts identify the installer medium and the running system.
var liveMounts = map[string]bool{
	"/":                     true,
	"/run/archiso/bootmnt":  true,
	"/run/archiso/airootfs": true,
	"/run/archiso/cowspace": true,
	"/run/initramfs/live":   true,
	"/run/initramfs/medium": true,
}

func (d lsblkDev) usesLiveMount() (string, bool) {
	for _, mp := range d.Mountpoints {
		if mp != nil && liveMounts[*mp] {
			return *mp, true
		}
	}
	for _, c := range d.Children {
		if mp, ok := c.usesLiveMount(); ok {
			return mp, true
		}
	}
	return "", false
}

// ParseDisks reads `lsblk --json --tree` output and splits whole disks into
// eligible and excluded. The medium we booted from, and anything the running
// system is mounted from, is always excluded.
func ParseDisks(raw []byte, minBytes int64) ([]Disk, []Excluded, error) {
	var doc struct {
		Blockdevices []lsblkDev `json:"blockdevices"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, nil, err
	}
	var disks []Disk
	var excl []Excluded
	for _, d := range doc.Blockdevices {
		if d.Type != "disk" {
			continue // loop, rom, zram, etc.
		}
		if mp, live := d.usesLiveMount(); live {
			excl = append(excl, Excluded{d.Path, "holds the live installer medium (" + mp + ")"})
			continue
		}
		if d.Size < minBytes {
			excl = append(excl, Excluded{d.Path, fmt.Sprintf("too small (%s, need %s)", FormatSize(d.Size), FormatSize(minBytes))})
			continue
		}
		disks = append(disks, Disk{Path: d.Path, Model: strings.TrimSpace(deref(d.Model)), Serial: strings.TrimSpace(deref(d.Serial)), Bytes: d.Size})
	}
	sort.Slice(disks, func(i, j int) bool { return disks[i].Path < disks[j].Path })
	return disks, excl, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
