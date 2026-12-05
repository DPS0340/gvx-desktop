#!/bin/sh
# Writes the Arch User Repository package of a release into a directory, a
# checkout of the AUR's gvx-desktop-bin repository:
#
#	release/aur.sh VERSION SHA256_AMD64 SHA256_ARM64 DIR
#
# VERSION is the release without its v, and the checksums are those of its
# two Linux tarballs. The package builds nothing: makepkg downloads the
# tarball for the machine from the GitHub release, checks it, and installs
# its usr/ tree, the files the .deb and the .rpm hold, as they were built.
# The AUR calls a package of prebuilt programs NAME-bin.
#
# Besides the PKGBUILD the script writes the .SRCINFO the AUR reads the
# package by, so it runs on a host without makepkg; the release workflow
# checks it against makepkg --printsrcinfo on Arch Linux. The package's
# description, maintainer and license are read from ggui.toml, so run it
# from the repository's root.
set -eu

usage='usage: aur.sh VERSION SHA256_AMD64 SHA256_ARM64 DIR'
version=${1:?$usage}
amd64=${2:?$usage}
arm64=${3:?$usage}
dir=${4:?$usage}

case $version in
'' | .* | *. | *..* | *[!0-9.]*)
	echo "aur.sh: $version is not a version such as 1.2.3" >&2
	exit 1
	;;
esac
for sum in "$amd64" "$arm64"; do
	case $sum in
	*[!0-9a-f]*) ;;
	*) [ ${#sum} -eq 64 ] && continue ;;
	esac
	echo "aur.sh: $sum is not a SHA-256 in hex" >&2
	exit 1
done

# toml KEY prints the value of KEY in ggui.toml, which goes in the PKGBUILD
# between single quotes.
toml() {
	value=$(sed -n "s/^$1 = \"\(.*\)\"\$/\1/p" ggui.toml)
	[ -n "$value" ] || { echo "aur.sh: ggui.toml has no $1" >&2; return 1; }
	case $value in *"'"*) echo "aur.sh: ggui.toml's $1 has a quote" >&2; return 1 ;; esac
	printf '%s\n' "$value"
}
pkgdesc=$(toml description)
maintainer=$(toml maintainer)
license=$(toml license)

pkgname=gvx-desktop-bin
url=https://github.com/ironpark/gvx-desktop
download=$url/releases/download/v$version/gvx-desktop-$version-linux

# What the program and its graphics driver load, which the .deb depends on
# by Debian's names, and the owner of the icons' folders.
depends='glibc
hicolor-icon-theme
libglvnd
libx11
libxcursor
libxext
libxi
libxinerama
libxrandr
libxrender
vulkan-icd-loader'
# What the program uses when it is there: a native Wayland window, drawn
# with Vulkan only, and the Secret Service, without which an extension's
# secrets are kept in a file only its user may read.
optdepends='libxkbcommon: native Wayland window
org.freedesktop.secrets: keep extension secrets in the system keychain
vulkan-driver: GPU rendering with Vulkan, which a Wayland window needs
wayland: native Wayland window'

# array NAME VALUES writes a PKGBUILD array, a value a line.
array() {
	printf '%s=(\n' "$1"
	printf '%s\n' "$2" | while IFS= read -r value; do
		printf "  '%s'\n" "$value"
	done
	printf ')\n'
}

# field KEY VALUES writes a .SRCINFO field for each value.
field() {
	printf '%s\n' "$2" | while IFS= read -r value; do
		printf '\t%s = %s\n' "$1" "$value"
	done
}

mkdir -p "$dir"

{
	cat <<SH
# Maintainer: $maintainer
#
# Written by release/aur.sh in the release workflow of
# github.com/ironpark/gvx-desktop; edits made here are overwritten by the
# next release.

pkgname=$pkgname
_pkgname=gvx-desktop
pkgver=$version
pkgrel=1
pkgdesc='$pkgdesc'
arch=('x86_64' 'aarch64')
url='$url'
license=('$license')
SH
	array depends "$depends"
	array optdepends "$optdepends"
	cat <<'SH'
provides=("$_pkgname=$pkgver")
conflicts=("$_pkgname")
# The release's files go in as they were built, checked and attested:
# stripping them would change them.
options=('!strip' '!debug')
source_x86_64=("$url/releases/download/v$pkgver/$_pkgname-$pkgver-linux-amd64.tar.gz")
source_aarch64=("$url/releases/download/v$pkgver/$_pkgname-$pkgver-linux-arm64.tar.gz")
SH
	cat <<SH
sha256sums_x86_64=('$amd64')
sha256sums_aarch64=('$arm64')

package() {
  cp -dr --no-preserve=ownership usr "\$pkgdir/"
}
SH
} > "$dir/PKGBUILD"

{
	cat <<SRCINFO
pkgbase = $pkgname
	pkgdesc = $pkgdesc
	pkgver = $version
	pkgrel = 1
	url = $url
	arch = x86_64
	arch = aarch64
	license = $license
SRCINFO
	field depends "$depends"
	field optdepends "$optdepends"
	cat <<SRCINFO
	provides = gvx-desktop=$version
	conflicts = gvx-desktop
	options = !strip
	options = !debug
	source_x86_64 = $download-amd64.tar.gz
	sha256sums_x86_64 = $amd64
	source_aarch64 = $download-arm64.tar.gz
	sha256sums_aarch64 = $arm64

pkgname = $pkgname
SRCINFO
} > "$dir/.SRCINFO"
