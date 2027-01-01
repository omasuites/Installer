package plan

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/omasuites/installer/internal/manifest"
)

var update = flag.Bool("update", false, "rewrite golden files")

const d64 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func base(variant string) Choices {
	return Choices{
		Image: manifest.Image{Variant: variant, Channel: "stable", Ref: "ghcr.io/omasuites/fristad-" + variant,
			Digest: "sha256:" + d64, Archive: variant + "-stable.oci.tar", SHA256: d64, Size: 1},
		ImageDir: "/run/iso/images", Disk: "/dev/nvme0n1", DiskBytes: 512 << 30,
		Encrypt: true, Username: "edward", Hostname: "fristad", Locale: "en_US.UTF-8",
		Timezone: "Europe/London", Keymap: "us",
	}
}

type combo struct {
	name              string
	encrypt, tpm, rec bool
}

var combos = []combo{
	{"luks", true, false, false},
	{"luks-tpm2", true, true, false},
	{"luks-recovery", true, false, true},
	{"luks-tpm2-recovery", true, true, true},
	{"plain", false, false, false},
}

func TestGoldens(t *testing.T) {
	for _, variant := range []string{"workstation", "gaming", "nvidia"} {
		for _, cb := range combos {
			name := variant + "-" + cb.name
			t.Run(name, func(t *testing.T) {
				c := base(variant)
				c.Encrypt, c.TPM2, c.Recovery = cb.encrypt, cb.tpm, cb.rec
				p, err := Build(c)
				if err != nil {
					t.Fatal(err)
				}
				got, _ := json.MarshalIndent(p, "", "  ")
				got = append(got, '\n')
				path := filepath.Join("testdata", name+".golden.json")
				if *update {
					os.MkdirAll("testdata", 0o755)
					if err := os.WriteFile(path, got, 0o644); err != nil {
						t.Fatal(err)
					}
				}
				want, err := os.ReadFile(path)
				if err != nil {
					t.Fatalf("%v (run with -update)", err)
				}
				if string(want) != string(got) {
					t.Fatalf("plan differs from %s; review and run with -update", path)
				}
			})
		}
	}
}

// Properties that must hold for every choice combination.
func TestProperties(t *testing.T) {
	const canary = "hunter2-canary"
	for _, cb := range combos {
		for _, disk := range []string{"/dev/sda", "/dev/nvme0n1", "/dev/mmcblk0", "/dev/vdb"} {
			c := base("workstation")
			c.Disk, c.Encrypt, c.TPM2, c.Recovery = disk, cb.encrypt, cb.tpm, cb.rec
			p, err := Build(c)
			if err != nil {
				t.Fatal(err)
			}
			idx := map[string]int{}
			for i, s := range p.Steps {
				idx[s.ID] = i
				if strings.Contains(fmt.Sprint(s), canary) {
					t.Fatal("secret in plan")
				}
				for _, a := range s.Argv {
					if strings.Contains(strings.ToLower(a), "passphrase") || strings.Contains(strings.ToLower(a), "password=") {
						t.Fatalf("suspicious argv in %s: %q", s.ID, a)
					}
				}
				// Secrets flow only via stdin.
				if s.Stdin != "" && len(s.Argv) == 0 {
					t.Fatalf("%s: stdin without argv", s.ID)
				}
			}
			if p.Steps[0].Internal != InternalVerifyImage {
				t.Fatal("verify must be first, before any write")
			}
			for i, s := range p.Steps {
				if s.Destructive && i < idx["verify-image"] {
					t.Fatal("destructive before verify")
				}
			}
			order := []string{"verify-image", "wipe", "zap", "partition", "mkfs-root", "import-image", "bootc-install", "identity-system", "unmount", "sync"}
			for i := 1; i < len(order); i++ {
				if idx[order[i-1]] >= idx[order[i]] {
					t.Fatalf("%s must precede %s", order[i-1], order[i])
				}
			}
			if cb.encrypt {
				if idx["luks-format"] > idx["luks-open"] || idx["luks-open"] > idx["mkfs-root"] {
					t.Fatal("LUKS order")
				}
			} else if _, ok := idx["luks-format"]; ok {
				t.Fatal("LUKS step in plain plan")
			}
			_, hasTPM := idx["tpm2-enroll"]
			_, hasRec := idx["recovery-key"]
			if hasTPM != cb.tpm || hasRec != cb.rec {
				t.Fatal("enrollment steps don't match choices")
			}
			if hasRec {
				if p.Steps[idx["recovery-key"]].Capture != CaptureRecoveryKey {
					t.Fatal("recovery key not captured")
				}
			}
			// Bootc step pins the composefs backend and records the channel ref.
			argv := strings.Join(p.Steps[idx["bootc-install"]].Argv, " ")
			for _, want := range []string{"--composefs-backend", "--target-imgref ghcr.io/omasuites/fristad-workstation:stable", "--network=none"} {
				if !strings.Contains(argv, want) {
					t.Fatalf("bootc step missing %q", want)
				}
			}
		}
	}
}

func TestPartPath(t *testing.T) {
	for in, want := range map[string]string{"/dev/sda": "/dev/sda2", "/dev/nvme0n1": "/dev/nvme0n1p2", "/dev/mmcblk0": "/dev/mmcblk0p2"} {
		if got := PartPath(in, 2); got != want {
			t.Errorf("%s: %s want %s", in, got, want)
		}
	}
}

func TestValidateRejects(t *testing.T) {
	muts := map[string]func(*Choices){
		"no image":       func(c *Choices) { c.Image = manifest.Image{} },
		"disk traversal": func(c *Choices) { c.Disk = "/dev/../etc/passwd" },
		"disk not dev":   func(c *Choices) { c.Disk = "/tmp/x" },
		"disk flag":      func(c *Choices) { c.Disk = "-rf" },
		"too small":      func(c *Choices) { c.DiskBytes = 1 << 30 },
		"tpm no luks":    func(c *Choices) { c.Encrypt, c.TPM2 = false, true },
		"rec no luks":    func(c *Choices) { c.Encrypt, c.Recovery = false, true },
		"root user":      func(c *Choices) { c.Username = "root" },
		"bad user":       func(c *Choices) { c.Username = "Bob; rm" },
		"bad host":       func(c *Choices) { c.Hostname = "-x" },
		"bad locale":     func(c *Choices) { c.Locale = "en US" },
		"bad zone":       func(c *Choices) { c.Timezone = "../../etc" },
		"bad keymap":     func(c *Choices) { c.Keymap = "us; x" },
	}
	for name, mut := range muts {
		t.Run(name, func(t *testing.T) {
			c := base("workstation")
			mut(&c)
			if _, err := Build(c); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}
