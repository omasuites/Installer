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

## TUI flow

`fristad-installer` walks: checks, choices (one question per screen), summary with typed `ERASE`, progress, done.

- Keys: enter next, esc back (until confirmation), up/down to pick. Ctrl+C quits before confirmation and is ignored while installing.
- Checks block with a plain-language reason: UEFI, root, live medium, embedded manifest, required tools, candidate disks. TPM2 only warns. Network is not checked.
- Disks: whole disks at or above the minimum size. Any disk holding a live mount (`/`, `/run/archiso/*`) is excluded and listed with the reason.
- Embedded images are verified in the background while you answer questions. A mismatch blocks the confirmation page, and the executor verifies again as its first step.
- Passwords and the LUKS passphrase are masked, kept in memory, cleared from the model when the install starts, and never logged.
- On failure the page shows the failing step and the log tail, the executor unmounts and closes LUKS best-effort, and the only action is to exit.

### Dry run

```sh
fristad-installer --dry-run --embedded ./some-dir-with-manifest.json
```

Root, UEFI, live-medium and tool checks downgrade to warnings. Disks are read with `lsblk`, but no command from the plan runs. The plan is printed when the TUI exits.

`--log` (default `/run/fristad/installer.log`, mode 0600) records commands and stderr, never secrets.

## Building the ISO

```sh
sudo iso/build-iso.sh \
  workstation:stable=ghcr.io/omasuites/fristad@sha256:<64 hex digest>
```

Requires an Arch host (`archiso`, `skopeo`, `go`, `libisoburn`). The `iso` workflow does the same in an Arch container via manual dispatch.

- Every image must be pinned by digest. Tags are refused.
- Images must be single-platform (linux/amd64) manifests, so the digest survives the offline import. The script refuses multi-platform indexes.
- `fristad-manifest` compares each archive's OCI index digest to the pinned digest and writes `manifest.json`. A mismatch fails the build.
- Archives and `manifest.json` are added to the ISO filesystem at `/fristad/images` (outside the squashfs), which the live system sees at `/run/archiso/bootmnt/fristad/images`.
- The version is `YYYYMMDD-<12 hex of a hash over the embedded digests>`. `fristad-<version>.manifest.json` beside the ISO lists the full digests.
- Output: `fristad-<version>.iso`, `.iso.sha256`, `.manifest.json`.

### Live medium

`iso/profile` is a minimal archiso profile (UEFI only, no desktop, no network services). tty1 autologins as root and runs `fristad-session`, which starts the installer and, when it exits, prints a banner and opens a rescue shell. Root has no password. The live system persists nothing.

**Not yet proven:** this profile and script have not been run to a booted ISO. `mkarchiso` needs an Arch host, and the boot-mode names, `xorriso -boot_image any replay` step and the `/run/archiso/bootmnt` path are from documentation. The VM e2e (#14) is where they get proven.
