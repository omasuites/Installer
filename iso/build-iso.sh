#!/usr/bin/env bash
# Build the Fristad installer ISO with embedded, digest-pinned images.
#
#   iso/build-iso.sh variant:channel=ghcr.io/org/repo@sha256:<digest> [...]
#
# Needs (Arch): archiso, skopeo, go, libisoburn, coreutils. Run as root.
# Output in ./out: fristad-<version>.iso, .sha256 and .manifest.json.
# Floating tags are refused: the ISO must name exactly what it contains.
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
outdir=${OUT_DIR:-$root/out}

[ $# -ge 1 ] || { sed -n '2,8p' "${BASH_SOURCE[0]}" >&2; exit 2; }
for tool in mkarchiso skopeo go xorriso sha256sum; do
    command -v "$tool" >/dev/null || { echo "missing tool: $tool" >&2; exit 1; }
done
[ "$(id -u)" -eq 0 ] || { echo "run as root (mkarchiso requires it)" >&2; exit 1; }

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/stage/images" "$outdir"

go_bin="$work/bin"
mkdir -p "$go_bin"
(cd "$root" && CGO_ENABLED=0 go build -trimpath -o "$go_bin/fristad-installer" ./cmd/fristad-installer \
    && CGO_ENABLED=0 go build -trimpath -o "$go_bin/fristad-manifest" ./cmd/fristad-manifest)

digests=()
for spec in "$@"; do
    name=${spec%%=*}; src=${spec#*=}
    [[ $name == *:* && $src == *@sha256:* ]] || { echo "bad spec '$spec' (want variant:channel=repo@sha256:...)" >&2; exit 2; }
    [[ $src =~ @sha256:[0-9a-f]{64}$ ]] || { echo "image must be pinned by full digest: $spec" >&2; exit 2; }
    variant=${name%%:*}; channel=${name#*:}
    # v1 embeds single-platform images only, so the digest survives import.
    raw=$(skopeo inspect --raw "docker://$src")
    if grep -Eq '"mediaType" *: *"application/vnd\.(oci\.image\.index|docker\.distribution\.manifest\.list)' <<<"$raw"; then
        echo "$src is a multi-platform index; pin the linux/amd64 manifest digest instead" >&2; exit 1
    fi
    echo ">> embedding $variant:$channel from $src"
    skopeo copy --preserve-digests "docker://$src" "oci-archive:$work/stage/images/$variant-$channel.oci.tar"
    digests+=("${src##*@}")
done

"$go_bin/fristad-manifest" "$work/stage/images" "$@"

# Version names the embedded digests: date plus a hash over the sorted list.
short=$(printf '%s\n' "${digests[@]}" | sort | sha256sum | cut -c1-12)
version="${FRISTAD_VERSION:-$(date -u +%Y%m%d)-$short}"
label=$(date -u +%Y%m)

profile="$work/profile"
cp -a "$root/iso/profile" "$profile"
install -Dm755 "$go_bin/fristad-installer" "$profile/airootfs/usr/local/bin/fristad-installer"

FRISTAD_VERSION=$version FRISTAD_LABEL=$label \
    mkarchiso -v -w "$work/archiso" -o "$work/iso" "$profile"

base_iso=$(ls "$work"/iso/*.iso)
final="$outdir/fristad-$version.iso"
# Embedded images live on the ISO filesystem, outside the airootfs squashfs.
# They appear at /run/archiso/bootmnt/fristad/images on the live system.
xorriso -indev "$base_iso" -outdev "$final" -boot_image any replay \
    -map "$work/stage/images" /fristad/images -commit

cp "$work/stage/images/manifest.json" "$outdir/fristad-$version.manifest.json"
(cd "$outdir" && sha256sum "fristad-$version.iso" > "fristad-$version.iso.sha256")
echo ">> built $final"
cat "$outdir/fristad-$version.iso.sha256"
