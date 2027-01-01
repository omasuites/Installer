package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const d64 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func valid() string {
	return `{"schema":1,"images":[
 {"variant":"gaming","channel":"stable","ref":"ghcr.io/omasuites/fristad-gaming","digest":"sha256:` + d64 + `","archive":"g.tar","sha256":"` + d64 + `","size":10},
 {"variant":"workstation","channel":"stable","ref":"ghcr.io/omasuites/fristad","digest":"sha256:` + d64 + `","archive":"w.tar","sha256":"` + d64 + `","size":10}]}`
}

func TestParseValidAndDefault(t *testing.T) {
	m, err := Parse(strings.NewReader(valid()))
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Default().Name(); got != "workstation:stable" {
		t.Fatalf("default = %s", got)
	}
	if got := m.Images[1].TargetImgRef(); got != "ghcr.io/omasuites/fristad:stable" {
		t.Fatalf("target = %s", got)
	}
}

func TestDefaultFallsBackToFirst(t *testing.T) {
	m, _ := Parse(strings.NewReader(valid()))
	m.Images = m.Images[:1]
	if m.Default().Name() != "gaming:stable" {
		t.Fatal("expected first entry")
	}
}

func TestParseRejects(t *testing.T) {
	cases := map[string]func(string) string{
		"schema":    func(s string) string { return strings.Replace(s, `"schema":1`, `"schema":2`, 1) },
		"channel":   func(s string) string { return strings.Replace(s, `"channel":"stable"`, `"channel":"nightly"`, 1) },
		"digest":    func(s string) string { return strings.Replace(s, "sha256:"+d64, "sha256:abc", 1) },
		"sha":       func(s string) string { return strings.Replace(s, `"sha256":"`+d64, `"sha256":"ZZ`, 1) },
		"path":      func(s string) string { return strings.Replace(s, `"g.tar"`, `"../g.tar"`, 1) },
		"size":      func(s string) string { return strings.Replace(s, `"size":10`, `"size":0`, 1) },
		"tagged":    func(s string) string { return strings.Replace(s, `fristad-gaming"`, `fristad-gaming:latest"`, 1) },
		"unknown":   func(s string) string { return strings.Replace(s, `"schema":1`, `"schema":1,"x":1`, 1) },
		"duplicate": func(s string) string { return strings.Replace(s, `"variant":"gaming"`, `"variant":"workstation"`, 1) },
		"empty":     func(string) string { return `{"schema":1,"images":[]}` },
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse(strings.NewReader(mut(valid()))); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestVerify(t *testing.T) {
	dir := t.TempDir()
	data := []byte("oci archive bytes")
	sum := sha256.Sum256(data)
	im := Image{Variant: "workstation", Channel: "stable", Archive: "w.tar", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
	if err := os.WriteFile(filepath.Join(dir, "w.tar"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := im.Verify(dir); err != nil {
		t.Fatal(err)
	}
	// Same size, flipped byte: must fail on the hash, not the size.
	data[0] ^= 1
	os.WriteFile(filepath.Join(dir, "w.tar"), data, 0o600)
	if err := im.Verify(dir); !errors.Is(err, ErrChecksum) {
		t.Fatalf("tampered: %v", err)
	}
	// Truncated.
	os.WriteFile(filepath.Join(dir, "w.tar"), data[:3], 0o600)
	if err := im.Verify(dir); !errors.Is(err, ErrChecksum) {
		t.Fatalf("truncated: %v", err)
	}
	// Missing.
	os.Remove(filepath.Join(dir, "w.tar"))
	if err := im.Verify(dir); err == nil {
		t.Fatal("missing file passed")
	}
}
