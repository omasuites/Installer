#!/usr/bin/env bash
# shellcheck disable=SC2034
# archiso profile for the Fristad installer medium. UEFI only.

iso_name="fristad"
iso_label="FRISTAD_${FRISTAD_LABEL:-INSTALL}"
iso_publisher="Fristad <https://github.com/omasuites/Installer>"
iso_application="Fristad installer"
iso_version="${FRISTAD_VERSION:-dev}"
install_dir="arch"
buildmodes=('iso')
bootmodes=('uefi-x64.systemd-boot.esp' 'uefi-x64.systemd-boot.eltorito')
arch="x86_64"
pacman_conf="pacman.conf"
airootfs_image_type="squashfs"
airootfs_image_tool_options=('-comp' 'xz' '-Xbcj' 'x86' '-b' '1M' '-Xdict-size' '1M')
bootstrap_tarball_compression=('zstd' '-c' '-T0' '--long' '-19')
file_permissions=(
  ["/etc/shadow"]="0:0:400"
  ["/etc/gshadow"]="0:0:400"
  ["/root"]="0:0:750"
  ["/usr/local/bin/fristad-installer"]="0:0:755"
  ["/usr/local/bin/fristad-session"]="0:0:755"
)
