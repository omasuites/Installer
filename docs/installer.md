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
