# Installer
The Installer for the Images of Fristad

# Fristad installer

Go + Bubble Tea installer for a live ISO that installs an embedded composefs bootc image, offline, onto a whole disk. Design and plan: see the GitHub issues (start with #2) and `docs/`.

```sh
go test ./...
go build ./cmd/fristad-installer
```

Dependencies (Go modules and GitHub Actions) are updated by [Renovate](https://docs.renovatebot.com/); see `renovate.json`.
