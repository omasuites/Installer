// Package manifest defines the contract between the ISO build and the
// installer: which images are embedded, and how to verify them.
package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// SchemaVersion is the only manifest schema this installer understands.
const SchemaVersion = 1

// Channels the installer knows about.
const (
	ChannelStable  = "stable"
	ChannelTesting = "testing"
)

var (
	hexSHA256   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	digestRe    = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	variantRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	refRe       = regexp.MustCompile(`^[a-z0-9.-]+(:[0-9]+)?(/[a-z0-9._-]+)+$`)
	ErrChecksum = errors.New("embedded image checksum mismatch")
)

// Image is one embedded variant:channel.
type Image struct {
	Variant string `json:"variant"`
	Channel string `json:"channel"`
	// Ref is the registry repository the installed system tracks for
	// upgrades, without tag or digest (e.g. ghcr.io/omasuites/fristad).
	Ref string `json:"ref"`
	// Digest is the OCI manifest digest of the image (sha256:...).
	Digest string `json:"digest"`
	// Archive is the file name of the OCI archive next to manifest.json.
	Archive string `json:"archive"`
	// SHA256 is the hex SHA-256 of the archive file.
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// Name returns "variant:channel".
func (i Image) Name() string { return i.Variant + ":" + i.Channel }

// TargetImgRef is the reference recorded on the installed system so
// `bootc upgrade` follows the channel.
func (i Image) TargetImgRef() string { return i.Ref + ":" + i.Channel }

// Manifest is the parsed manifest.json.
type Manifest struct {
	Schema int     `json:"schema"`
	Images []Image `json:"images"`
}

// Parse decodes and validates a manifest. Unknown fields are rejected.
func Parse(r io.Reader) (*Manifest, error) {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("manifest: decode: %w", err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

// Load reads and validates dir/manifest.json.
func Load(dir string) (*Manifest, error) {
	f, err := os.Open(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	defer f.Close()
	return Parse(f)
}

// Validate checks schema rules.
func (m *Manifest) Validate() error {
	if m.Schema != SchemaVersion {
		return fmt.Errorf("manifest: unsupported schema %d (want %d)", m.Schema, SchemaVersion)
	}
	if len(m.Images) == 0 {
		return errors.New("manifest: no images")
	}
	seen := map[string]bool{}
	for n, im := range m.Images {
		where := fmt.Sprintf("manifest: images[%d]", n)
		switch {
		case !variantRe.MatchString(im.Variant):
			return fmt.Errorf("%s: invalid variant %q", where, im.Variant)
		case im.Channel != ChannelStable && im.Channel != ChannelTesting:
			return fmt.Errorf("%s: invalid channel %q", where, im.Channel)
		case !refRe.MatchString(im.Ref) || strings.ContainsAny(im.Ref, "@"):
			return fmt.Errorf("%s: invalid ref %q (repository only, no tag or digest)", where, im.Ref)
		case !digestRe.MatchString(im.Digest):
			return fmt.Errorf("%s: invalid digest %q", where, im.Digest)
		case im.Archive == "" || im.Archive != filepath.Base(im.Archive) || im.Archive == "." || im.Archive == ".." || im.Archive == "manifest.json":
			return fmt.Errorf("%s: invalid archive name %q", where, im.Archive)
		case !hexSHA256.MatchString(im.SHA256):
			return fmt.Errorf("%s: invalid sha256 %q", where, im.SHA256)
		case im.Size <= 0:
			return fmt.Errorf("%s: invalid size %d", where, im.Size)
		}
		if seen[im.Name()] {
			return fmt.Errorf("%s: duplicate %s", where, im.Name())
		}
		seen[im.Name()] = true
	}
	return nil
}

// Find returns the entry for variant and channel.
func (m *Manifest) Find(variant, channel string) (Image, bool) {
	for _, im := range m.Images {
		if im.Variant == variant && im.Channel == channel {
			return im, true
		}
	}
	return Image{}, false
}

// Default returns workstation:stable when embedded, else the first entry.
func (m *Manifest) Default() Image {
	if im, ok := m.Find("workstation", ChannelStable); ok {
		return im
	}
	return m.Images[0]
}

// Verify streams the archive in dir and checks size and SHA-256.
// It must pass before any disk is written.
func (im Image) Verify(dir string) error {
	f, err := os.Open(filepath.Join(dir, im.Archive))
	if err != nil {
		return fmt.Errorf("verify %s: %w", im.Name(), err)
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return fmt.Errorf("verify %s: %w", im.Name(), err)
	}
	if n != im.Size {
		return fmt.Errorf("%w: %s size %d, manifest says %d", ErrChecksum, im.Name(), n, im.Size)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != im.SHA256 {
		return fmt.Errorf("%w: %s sha256 %s, manifest says %s", ErrChecksum, im.Name(), got, im.SHA256)
	}
	return nil
}
