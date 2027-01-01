package checks

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const lsblk = `{"blockdevices":[
 {"path":"/dev/sda","type":"disk","model":"USB STICK","serial":"U1","size":16000000000,"mountpoints":[null],
  "children":[{"path":"/dev/sda1","type":"part","size":1,"mountpoints":["/run/archiso/bootmnt"]}]},
 {"path":"/dev/nvme0n1","type":"disk","model":"Samsung 990","serial":"S1","size":1000204886016,"mountpoints":[null],
  "children":[{"path":"/dev/nvme0n1p1","type":"part","size":1,"mountpoints":[null]}]},
 {"path":"/dev/vdb","type":"disk","model":null,"serial":null,"size":8589934592,"mountpoints":[null]},
 {"path":"/dev/sdb","type":"disk","model":"Old","serial":"O1","size":512110190592,"mountpoints":[null],
  "children":[{"path":"/dev/sdb1","type":"part","size":1,"mountpoints":["/"]}]},
 {"path":"/dev/loop0","type":"loop","size":1000204886016,"mountpoints":["/run/archiso/airootfs"]}
]}`

func TestParseDisks(t *testing.T) {
	disks, excl, err := ParseDisks([]byte(lsblk), 32<<30)
	if err != nil {
		t.Fatal(err)
	}
	if len(disks) != 1 || disks[0].Path != "/dev/nvme0n1" || disks[0].Model != "Samsung 990" || disks[0].Serial != "S1" {
		t.Fatalf("disks = %+v", disks)
	}
	reasons := map[string]string{}
	for _, e := range excl {
		reasons[e.Path] = e.Reason
	}
	if !strings.Contains(reasons["/dev/sda"], "live installer medium") {
		t.Errorf("live medium not excluded: %v", reasons)
	}
	if !strings.Contains(reasons["/dev/sdb"], "live installer medium") {
		t.Errorf("disk holding / not excluded: %v", reasons)
	}
	if !strings.Contains(reasons["/dev/vdb"], "too small") {
		t.Errorf("small disk not excluded: %v", reasons)
	}
	if _, ok := reasons["/dev/loop0"]; ok {
		t.Error("loop device should be ignored, not listed")
	}
}

func TestParseDisksBadJSON(t *testing.T) {
	if _, _, err := ParseDisks([]byte("nope"), 0); err == nil {
		t.Fatal("expected error")
	}
}

func goodEnv(t *testing.T) Env {
	dir := t.TempDir()
	h := strings.Repeat("a", 64)
	os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"schema":1,"images":[{"variant":"workstation","channel":"stable","ref":"ghcr.io/o/f","digest":"sha256:`+h+`","archive":"w.tar","sha256":"`+h+`","size":1}]}`), 0o600)
	return Env{
		Geteuid:     func() int { return 0 },
		Exists:      func(string) bool { return true },
		LookPath:    func(s string) (string, error) { return "/usr/bin/" + s, nil },
		Lsblk:       func() ([]byte, error) { return []byte(lsblk), nil },
		EmbeddedDir: dir,
		LiveMarker:  "/run/archiso",
	}
}

func find(r Report, name string) Check {
	for _, c := range r.Checks {
		if c.Name == name {
			return c
		}
	}
	return Check{}
}

func TestRunAllGood(t *testing.T) {
	r := Run(goodEnv(t), 32<<30)
	if r.Blocked() {
		t.Fatalf("blocked: %+v", r.Checks)
	}
	if r.Manifest == nil || len(r.Disks) != 1 {
		t.Fatal("report incomplete")
	}
}

func TestRunFailures(t *testing.T) {
	tests := map[string]struct {
		mut   func(*Env)
		check string
		want  Status
	}{
		"bios":       {func(e *Env) { e.Exists = func(p string) bool { return p != "/sys/firmware/efi" } }, "UEFI boot", Fail},
		"not root":   {func(e *Env) { e.Geteuid = func() int { return 1000 } }, "Running as root", Fail},
		"not live":   {func(e *Env) { e.Exists = func(p string) bool { return p != "/run/archiso" } }, "Live environment", Fail},
		"no image":   {func(e *Env) { e.EmbeddedDir = "/nonexistent" }, "Embedded image", Fail},
		"no tool":    {func(e *Env) { e.LookPath = func(string) (string, error) { return "", errors.New("no") } }, "Required tools", Fail},
		"lsblk fail": {func(e *Env) { e.Lsblk = func() ([]byte, error) { return nil, errors.New("x") } }, "Disks", Fail},
		"no disk":    {func(e *Env) { e.Lsblk = func() ([]byte, error) { return []byte(`{"blockdevices":[]}`), nil } }, "Disks", Fail},
		"no tpm":     {func(e *Env) { e.Exists = func(p string) bool { return !strings.Contains(p, "tpm") } }, "TPM 2.0", Warn},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			e := goodEnv(t)
			tc.mut(&e)
			r := Run(e, 32<<30)
			c := find(r, tc.check)
			if c.Status != tc.want {
				t.Fatalf("%s = %+v", tc.check, c)
			}
			if tc.want == Fail && (!r.Blocked() || c.Detail == "") {
				t.Fatal("must block with a reason")
			}
			if tc.want == Warn && r.Blocked() {
				t.Fatal("warning must not block")
			}
		})
	}
}

func TestDryRunDowngradesHostChecks(t *testing.T) {
	e := goodEnv(t)
	e.DryRun = true
	e.Geteuid = func() int { return 1000 }
	e.Exists = func(p string) bool { return false }
	r := Run(e, 32<<30)
	for _, n := range []string{"UEFI boot", "Running as root", "Live environment"} {
		if find(r, n).Status != Warn {
			t.Errorf("%s should warn in dry run", n)
		}
	}
	e.EmbeddedDir = "/nonexistent"
	if !Run(e, 32<<30).Blocked() {
		t.Error("a missing manifest must still block in dry run")
	}
}
