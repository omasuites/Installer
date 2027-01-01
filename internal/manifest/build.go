package manifest

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Spec is one image the ISO build wants embedded.
type Spec struct {
	Variant string
	Channel string
	Ref     string // repository, no tag or digest
	Digest  string // sha256:... the digest pinned by the caller
}

// ParseSpec parses "variant:channel=repo@sha256:digest". Floating tags are
// rejected: an ISO must name exactly the image it contains.
func ParseSpec(s string) (Spec, error) {
	name, src, ok := strings.Cut(s, "=")
	if !ok {
		return Spec{}, fmt.Errorf("spec %q: want variant:channel=repo@sha256:digest", s)
	}
	variant, channel, ok := strings.Cut(name, ":")
	if !ok {
		return Spec{}, fmt.Errorf("spec %q: want variant:channel before '='", s)
	}
	repo, digest, ok := strings.Cut(src, "@")
	if !ok || !digestRe.MatchString(digest) {
		return Spec{}, fmt.Errorf("spec %q: image must be pinned by digest (repo@sha256:...), not a tag", s)
	}
	return Spec{Variant: variant, Channel: channel, Ref: repo, Digest: digest}, nil
}

// ArchiveName is the file name the build uses for a spec's OCI archive.
func (s Spec) ArchiveName() string { return s.Variant + "-" + s.Channel + ".oci.tar" }

// Build creates a manifest from archives already present in dir. It refuses
// archives whose OCI index digest differs from the pinned one.
func Build(dir string, specs []Spec) (*Manifest, error) {
	m := &Manifest{Schema: SchemaVersion}
	for _, s := range specs {
		path := filepath.Join(dir, s.ArchiveName())
		got, err := ArchiveDigest(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.ArchiveName(), err)
		}
		if got != s.Digest {
			return nil, fmt.Errorf("%s: archive holds %s but %s:%s is pinned to %s", s.ArchiveName(), got, s.Variant, s.Channel, s.Digest)
		}
		sum, size, err := hashFile(path)
		if err != nil {
			return nil, err
		}
		m.Images = append(m.Images, Image{Variant: s.Variant, Channel: s.Channel, Ref: s.Ref,
			Digest: s.Digest, Archive: s.ArchiveName(), SHA256: sum, Size: size})
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return m, nil
}

// ArchiveDigest returns the digest of the single top-level manifest listed
// in an OCI archive's index.json.
func ArchiveDigest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	tr := tar.NewReader(f)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return "", errors.New("not an OCI archive: no index.json")
		}
		if err != nil {
			return "", fmt.Errorf("read archive: %w", err)
		}
		if strings.TrimPrefix(h.Name, "./") != "index.json" {
			continue
		}
		var idx struct {
			Manifests []struct {
				Digest string `json:"digest"`
			} `json:"manifests"`
		}
		if err := json.NewDecoder(io.LimitReader(tr, 1<<20)).Decode(&idx); err != nil {
			return "", fmt.Errorf("index.json: %w", err)
		}
		if len(idx.Manifests) != 1 {
			return "", fmt.Errorf("index.json lists %d manifests, want exactly 1", len(idx.Manifests))
		}
		return idx.Manifests[0].Digest, nil
	}
}

func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}
