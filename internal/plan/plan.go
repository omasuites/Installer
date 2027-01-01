// Package plan turns user choices into an ordered list of install steps.
// A plan is pure data: building one touches no disks, needs no root, and
// never contains secrets. Steps refer to secrets by name and the executor
// supplies the values.
package plan

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/omasuites/installer/internal/manifest"
)

// Secret names a step may read on stdin. Values live only in executor memory.
const (
	SecretLUKSPassphrase = "luks-passphrase"
	SecretChpasswdLine   = "chpasswd-line" // "user:crypt-hash\n"
)

// Capture names a step may produce from stdout.
const CaptureRecoveryKey = "recovery-key"

// Layout constants. The target mount point is inside the live environment.
const (
	TargetMount = "/run/fristad/target"
	MapperName  = "fristad-root"
	ESPSize     = "2G" // sgdisk size suffix (GiB multiples)
	// MinDiskBytes is the smallest disk offered. Open decision; see #2.
	MinDiskBytes int64 = 32 << 30

	gptESP     = "C12A7328-F81F-11D2-BA4B-00A0C93EC93B"
	gptRootX64 = "4F68BCE3-E8CD-4DB1-96E7-FBCAF984B709" // DPS: root, x86-64
)

// Step internal actions, handled by the executor itself rather than exec.
const (
	InternalVerifyImage = "verify-image"
	InternalWriteFile   = "write-file"
)

// Choices is everything the TUI collects. It holds no secrets.
type Choices struct {
	Image     manifest.Image
	ImageDir  string // directory holding the archive on the live medium
	Disk      string // whole-disk device, e.g. /dev/nvme0n1
	DiskBytes int64
	Encrypt   bool
	TPM2      bool
	Recovery  bool
	Username  string
	Hostname  string
	Locale    string
	Timezone  string
	Keymap    string
}

// File is the payload of a write-file step. Content is never secret.
type File struct {
	Path    string `json:"path"`
	Mode    uint32 `json:"mode"`
	Content string `json:"content"`
}

// Step is one verbatim unit of work.
type Step struct {
	ID          string   `json:"id"`
	Description string   `json:"description"`
	Destructive bool     `json:"destructive,omitempty"`
	Internal    string   `json:"internal,omitempty"`
	Argv        []string `json:"argv,omitempty"`
	Stdin       string   `json:"stdin_secret,omitempty"`
	Capture     string   `json:"capture,omitempty"`
	File        *File    `json:"file,omitempty"`
}

// Plan is an ordered list of steps.
type Plan struct {
	Steps []Step `json:"steps"`
}

var (
	userRe     = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	hostRe     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	localeRe   = regexp.MustCompile(`^[A-Za-z]{2,3}(_[A-Za-z]{2})?(\.[A-Za-z0-9-]+)?$`)
	zoneRe     = regexp.MustCompile(`^[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+){0,2}$`)
	keymapRe   = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,40}$`)
	diskRe     = regexp.MustCompile(`^/dev/[a-zA-Z0-9_/-]+$`)
	reservedUs = map[string]bool{"root": true}
)

// Validate checks choices. Every rule here protects a later step from
// receiving a value that is unsafe or meaningless.
func (c Choices) Validate() error {
	switch {
	case c.Image.Archive == "" || c.ImageDir == "":
		return fmt.Errorf("plan: no embedded image selected")
	case !diskRe.MatchString(c.Disk) || strings.Contains(c.Disk, ".."):
		return fmt.Errorf("plan: invalid disk %q", c.Disk)
	case c.DiskBytes < MinDiskBytes:
		return fmt.Errorf("plan: disk %s is %d bytes, minimum is %d", c.Disk, c.DiskBytes, MinDiskBytes)
	case (c.TPM2 || c.Recovery) && !c.Encrypt:
		return fmt.Errorf("plan: TPM2 and recovery key require encryption")
	case !userRe.MatchString(c.Username) || reservedUs[c.Username]:
		return fmt.Errorf("plan: invalid username %q", c.Username)
	case !hostRe.MatchString(c.Hostname):
		return fmt.Errorf("plan: invalid hostname %q", c.Hostname)
	case !localeRe.MatchString(c.Locale):
		return fmt.Errorf("plan: invalid locale %q", c.Locale)
	case !zoneRe.MatchString(c.Timezone) || strings.Contains(c.Timezone, ".."):
		return fmt.Errorf("plan: invalid timezone %q", c.Timezone)
	case !keymapRe.MatchString(c.Keymap):
		return fmt.Errorf("plan: invalid keymap %q", c.Keymap)
	}
	return nil
}

// PartPath returns the device node of partition n on disk. Disks whose
// names end in a digit (nvme0n1, mmcblk0) use a "p" separator.
func PartPath(disk string, n int) string {
	if last := disk[len(disk)-1]; last >= '0' && last <= '9' {
		return fmt.Sprintf("%sp%d", disk, n)
	}
	return fmt.Sprintf("%s%d", disk, n)
}

// RootDevice is the block device that carries the root filesystem.
func (c Choices) RootDevice() string {
	if c.Encrypt {
		return "/dev/mapper/" + MapperName
	}
	return PartPath(c.Disk, 2)
}

// Build validates c and returns the install plan.
func Build(c Choices) (Plan, error) {
	if err := c.Validate(); err != nil {
		return Plan{}, err
	}
	esp, rawRoot, root := PartPath(c.Disk, 1), PartPath(c.Disk, 2), c.RootDevice()
	archive := filepath.Join(c.ImageDir, c.Image.Archive)
	imgRef := c.Image.TargetImgRef()
	var p Plan
	add := func(s Step) { p.Steps = append(p.Steps, s) }

	add(Step{ID: "verify-image", Description: "Verify embedded image checksum", Internal: InternalVerifyImage})

	add(Step{ID: "wipe", Description: "Wipe existing signatures on " + c.Disk, Destructive: true,
		Argv: []string{"wipefs", "--all", "--force", c.Disk}})
	add(Step{ID: "zap", Description: "Destroy existing partition tables on " + c.Disk, Destructive: true,
		Argv: []string{"sgdisk", "--zap-all", c.Disk}})
	add(Step{ID: "partition", Description: "Create GPT: 2 GiB ESP + root", Destructive: true,
		Argv: []string{"sgdisk",
			"--new=1:0:+" + ESPSize, "--typecode=1:" + gptESP, "--change-name=1:ESP",
			"--new=2:0:0", "--typecode=2:" + gptRootX64, "--change-name=2:root", c.Disk}})
	add(Step{ID: "settle", Description: "Wait for partition devices",
		Argv: []string{"udevadm", "settle", "--timeout=30"}})

	if c.Encrypt {
		add(Step{ID: "luks-format", Description: "Create LUKS2 container on " + rawRoot, Destructive: true,
			Argv:  []string{"cryptsetup", "luksFormat", "--type=luks2", "--batch-mode", "--key-file=-", rawRoot},
			Stdin: SecretLUKSPassphrase})
		add(Step{ID: "luks-open", Description: "Unlock LUKS container",
			Argv:  []string{"cryptsetup", "open", "--key-file=-", rawRoot, MapperName},
			Stdin: SecretLUKSPassphrase})
	}

	add(Step{ID: "mkfs-esp", Description: "Format ESP", Destructive: true,
		Argv: []string{"mkfs.fat", "-F", "32", "-n", "ESP", esp}})
	// ext4 with verity is the working default; btrfs vs ext4 is an open decision (#2).
	add(Step{ID: "mkfs-root", Description: "Format root (ext4, verity)", Destructive: true,
		Argv: []string{"mkfs.ext4", "-F", "-O", "verity", "-L", "root", root}})
	add(Step{ID: "mount-root", Description: "Mount root",
		Argv: []string{"sh", "-c", `mkdir -p "$0" && mount "$1" "$0"`, TargetMount, root}})
	add(Step{ID: "mount-esp", Description: "Mount ESP",
		Argv: []string{"sh", "-c", `mkdir -p "$0/boot" && mount "$1" "$0/boot"`, TargetMount, esp}})

	add(Step{ID: "import-image", Description: "Import embedded image into local storage (digest preserved)",
		Argv: []string{"skopeo", "copy", "--preserve-digests",
			"oci-archive:" + archive, "containers-storage:" + imgRef}})

	add(Step{ID: "bootc-install", Description: "Install image with bootc (composefs, systemd-boot)",
		Argv: []string{"podman", "run", "--rm", "--privileged", "--pid=host",
			"--security-opt", "label=type:unconfined_t",
			"-v", "/dev:/dev",
			"-v", "/var/lib/containers:/var/lib/containers",
			"-v", TargetMount + ":/target",
			"--network=none",
			imgRef,
			"bootc", "install", "to-filesystem",
			"--composefs-backend", "--bootloader", "systemd",
			"--target-imgref", imgRef, "--skip-fetch-check", "/target"}})

	add(Step{ID: "identity-system", Description: "Set hostname, locale, timezone, keymap",
		Argv: []string{"systemd-firstboot", "--root=" + TargetMount, "--force",
			"--hostname=" + c.Hostname, "--locale=" + c.Locale,
			"--timezone=" + c.Timezone, "--keymap=" + c.Keymap}})
	add(Step{ID: "identity-user", Description: "Create user " + c.Username + " (wheel)",
		Argv: []string{"useradd", "--root", TargetMount, "--create-home",
			"--groups", "wheel", "--shell", "/bin/bash", c.Username}})
	add(Step{ID: "identity-password", Description: "Set password for " + c.Username,
		Argv:  []string{"chpasswd", "--root", TargetMount, "--encrypted"},
		Stdin: SecretChpasswdLine})
	add(Step{ID: "first-login-marker", Description: "Leave first-login handoff marker",
		Internal: InternalWriteFile,
		File: &File{Path: TargetMount + "/etc/fristad/first-login.pending", Mode: 0o644,
			Content: "user=" + c.Username + "\n"}})

	if c.TPM2 {
		// PCR 7 (Secure Boot state) does not change on kernel updates, unlike PCR 11.
		add(Step{ID: "tpm2-enroll", Description: "Enroll TPM2 unlock (PCR 7)",
			Argv:  []string{"systemd-cryptenroll", "--unlock-key-file=/dev/stdin", "--tpm2-device=auto", "--tpm2-pcrs=7", rawRoot},
			Stdin: SecretLUKSPassphrase})
	}
	if c.Recovery {
		add(Step{ID: "recovery-key", Description: "Add recovery key slot",
			Argv:    []string{"systemd-cryptenroll", "--unlock-key-file=/dev/stdin", "--recovery-key", rawRoot},
			Stdin:   SecretLUKSPassphrase,
			Capture: CaptureRecoveryKey})
	}

	add(Step{ID: "unmount", Description: "Unmount target",
		Argv: []string{"umount", "--recursive", TargetMount}})
	if c.Encrypt {
		add(Step{ID: "luks-close", Description: "Lock LUKS container",
			Argv: []string{"cryptsetup", "close", MapperName}})
	}
	add(Step{ID: "sync", Description: "Flush writes", Argv: []string{"sync"}})
	return p, nil
}
