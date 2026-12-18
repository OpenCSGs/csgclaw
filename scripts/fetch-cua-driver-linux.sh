#!/bin/sh
set -eu

version=0.76.7
case "$1" in
    arm64)
        arch=arm64
        digest=f50338aee93549956285210db69fb0b67dc26d95fe919cdb78deef0d2e2435ae
        ;;
    amd64)
        arch=x86_64
        digest=6a6a4a4227b36a8e3e68f1ca7baa3fec38353622ec0d8b8694fbf74a9ef922f8
        ;;
    *) printf 'Unsupported Cua Driver architecture: %s\n' "$1" >&2; exit 1 ;;
esac

archive="cua-driver-rs-$version-linux-$arch-binary.tar.gz"
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
curl -fLS --retry 3 "https://github.com/trycua/cua/releases/download/cua-driver-rs-v$version/$archive" -o "$scratch/$archive"
if command -v sha256sum >/dev/null 2>&1; then
    (cd "$scratch" && printf '%s  %s\n' "$digest" "$archive" | sha256sum -c -)
else
    (cd "$scratch" && printf '%s  %s\n' "$digest" "$archive" | shasum -a 256 -c -)
fi
tar -xzf "$scratch/$archive" -C "$scratch" cua-driver cua-cursor-theme
mkdir -p "$2"
install -m 755 "$scratch/cua-driver" "$scratch/cua-cursor-theme" "$2/"
