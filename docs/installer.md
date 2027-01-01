# Installer

## Embedded image contract

The ISO carries `manifest.json` plus one OCI archive per offered `variant:channel`.

```json
{
  "schema": 1,
  "images": [
    {
      "variant": "workstation",
      "channel": "stable",
      "ref": "ghcr.io/omasuites/fristad",
      "digest": "sha256:<oci manifest digest>",
      "archive": "workstation-stable.oci.tar",
      "sha256": "<hex sha256 of the archive file>",
      "size": 123456789
    }
  ]
}
```

Rules enforced by `internal/manifest`:

- Unknown fields, unknown schema versions and duplicate `variant:channel` pairs are rejected.
- `ref` is a repository only. The installed system tracks `ref:channel`.
- `archive` is a bare file name next to `manifest.json`.
- The archive's size and SHA-256 are verified before any disk write. A mismatch aborts before partitioning.
- The default pick is `workstation:stable` when present, otherwise the first entry.

## Install plan

`internal/plan` turns choices into ordered steps. A plan is data: no disk access, no root, no secrets. Steps name secrets (`luks-passphrase`, `chpasswd-line`) and the executor supplies them on stdin. Golden files in `internal/plan/testdata` cover every variant × {LUKS, LUKS+TPM2, LUKS+recovery, LUKS+TPM2+recovery, plain}. After an intentional change, run `go test ./internal/plan -update` and review the diff.

Steps, in order: verify image → wipe → GPT (2 GiB ESP + root, DPS type GUIDs) → LUKS2 → mkfs (ext4 `-O verity`) → mount → `skopeo copy --preserve-digests` → `bootc install to-filesystem --composefs-backend --bootloader systemd` → identity → TPM2 / recovery key → unmount → sync.

### Unproven assumptions (settle in VM e2e, #14)

These were written from documentation and have not run against a real image:

- ESP mounted at `<target>/boot`, and identity writes going to `<target>/etc`. With composefs the deployment's `/etc` location may differ.
- `containers-storage:` as the offline source (issue #2 P0 flags conflicting field reports).
- PCR 7 for TPM2 enrollment, and whether `systemd-cryptenroll` accepts `--unlock-key-file=/dev/stdin`.
- The 32 GiB minimum disk size.
