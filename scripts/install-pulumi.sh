#!/usr/bin/env bash
# Install a pinned Pulumi CLI and YAML language host into DEST, verifying each
# download against the SHA-256 pinned in pulumi-tools.sha256 next to this script.
# Usage: install-pulumi.sh <cli-version> <yaml-version> <dest>
set -euo pipefail

pins="$(cd "$(dirname "$0")" && pwd)/pulumi-tools.sha256"

cli_version="$1"
yaml_version="$2"
dest="$3"

if [[ -x "$dest/pulumi" && -x "$dest/pulumi-language-yaml" ]]; then
	exit 0
fi

case "$(uname -s)" in
Linux) os=linux ;;
Darwin) os=darwin ;;
*) echo "unsupported OS: $(uname -s)" >&2; exit 1 ;;
esac
case "$(uname -m)" in
x86_64 | amd64) cli_arch=x64; yaml_arch=amd64 ;;
arm64 | aarch64) cli_arch=arm64; yaml_arch=arm64 ;;
*) echo "unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

fetch() { curl --fail --silent --show-error --location --retry 3 --output "$work/$2" "$1"; }

verify() { # <asset>
	local want got
	want="$(awk -v f="$1" '$2 == f { print $1 }' "$pins")"
	if [[ -z "$want" ]]; then echo "no pinned checksum for $1 in $pins" >&2; exit 1; fi
	got="$( (sha256sum "$work/$1" 2>/dev/null || shasum -a 256 "$work/$1") | awk '{ print $1 }')"
	if [[ "$want" != "$got" ]]; then echo "checksum mismatch for $1" >&2; exit 1; fi
}

cli_asset="pulumi-v${cli_version}-${os}-${cli_arch}.tar.gz"
fetch "https://github.com/pulumi/pulumi/releases/download/v${cli_version}/$cli_asset" "$cli_asset"
verify "$cli_asset"

yaml_asset="pulumi-language-yaml-v${yaml_version}-${os}-${yaml_arch}.tar.gz"
fetch "https://github.com/pulumi/pulumi-yaml/releases/download/v${yaml_version}/$yaml_asset" "$yaml_asset"
verify "$yaml_asset"

mkdir -p "$work/cli" "$work/yaml"
tar -xzf "$work/$cli_asset" -C "$work/cli"
tar -xzf "$work/$yaml_asset" -C "$work/yaml"
mkdir -p "$dest"
cp "$work"/cli/pulumi/* "$dest"/
cp "$work/yaml/pulumi-language-yaml" "$dest"/
"$dest/pulumi" version >/dev/null
