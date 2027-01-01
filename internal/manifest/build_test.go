package manifest

import (
	"archive/tar"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeOCI(t *testing.T, dir, name, index string) {
	t.Helper()
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tw := tar.NewWriter(f)
	for n, c := range map[string]string{"oci-layout": `{"imageLayoutVersion":"1.0.0"}`, "index.json": index} {
		tw.WriteHeader(&tar.Header{Name: n, Size: int64(len(c)), Mode: 0o644})
		tw.Write([]byte(c))
	}
	tw.Close()
}

func TestParseSpec(t *testing.T) {
	s, err := ParseSpec("workstation:stable=ghcr.io/o/f@sha256:" + d64)
	if err != nil || s.Variant != "workstation" || s.Ref != "ghcr.io/o/f" || s.Digest != "sha256:"+d64 {
		t.Fatalf("%+v %v", s, err)
	}
	for _, bad := range []string{"workstation:stable=ghcr.io/o/f:latest", "workstation=ghcr.io/o/f@sha256:" + d64, "x", "a:b=r@sha256:abc"} {
		if _, err := ParseSpec(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestBuildRoundTrip(t *testing.T) {
	dir := t.TempDir()
	dg := "sha256:" + d64
	writeOCI(t, dir, "workstation-stable.oci.tar", `{"manifests":[{"digest":"`+dg+`"}]}`)
	m, err := Build(dir, []Spec{{"workstation", "stable", "ghcr.io/o/f", dg}})
	if err != nil {
		t.Fatal(err)
	}
	im := m.Images[0]
	if err := im.Verify(dir); err != nil {
		t.Fatalf("built manifest must verify: %v", err)
	}
}

func TestBuildRejectsDigestMismatchAndBadIndex(t *testing.T) {
	dir := t.TempDir()
	other := "sha256:" + strings.Repeat("1", 64)
	writeOCI(t, dir, "workstation-stable.oci.tar", `{"manifests":[{"digest":"`+other+`"}]}`)
	spec := Spec{"workstation", "stable", "ghcr.io/o/f", "sha256:" + d64}
	if _, err := Build(dir, []Spec{spec}); err == nil || !strings.Contains(err.Error(), "pinned") {
		t.Fatalf("err = %v", err)
	}
	writeOCI(t, dir, "workstation-stable.oci.tar", `{"manifests":[{"digest":"`+other+`"},{"digest":"`+other+`"}]}`)
	if _, err := Build(dir, []Spec{spec}); err == nil {
		t.Fatal("multi-manifest index accepted")
	}
	if _, err := Build(dir, []Spec{{"gaming", "stable", "ghcr.io/o/f", other}}); err == nil {
		t.Fatal("missing archive accepted")
	}
}
