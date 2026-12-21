#!/usr/bin/env bash
# Install a pinned Pulumi CLI and YAML language host into DEST, verifying
# release checksums. Usage: install-pulumi.sh <cli-version> <yaml-version> <dest>
set -euo pipefail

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

verify() { # <checksums file> <asset>
	local want got
	want="$(awk -v f="$2" '$2 == f { print $1 }' "$work/$1")"
	if [[ -z "$want" ]]; then echo "no checksum for $2" >&2; exit 1; fi
	got="$( (sha256sum "$work/$2" 2>/dev/null || shasum -a 256 "$work/$2") | awk '{ print $1 }')"
	if [[ "$want" != "$got" ]]; then echo "checksum mismatch for $2" >&2; exit 1; fi
}

cli_asset="pulumi-v${cli_version}-${os}-${cli_arch}.tar.gz"
cli_sums="pulumi-${cli_version}-checksums.txt"
cli_base="https://github.com/pulumi/pulumi/releases/download/v${cli_version}"
fetch "$cli_base/$cli_asset" "$cli_asset"
fetch "$cli_base/$cli_sums" "$cli_sums"
verify "$cli_sums" "$cli_asset"

yaml_asset="pulumi-language-yaml-v${yaml_version}-${os}-${yaml_arch}.tar.gz"
yaml_sums="pulumi-yaml-${yaml_version}-checksums.txt"
yaml_base="https://github.com/pulumi/pulumi-yaml/releases/download/v${yaml_version}"
fetch "$yaml_base/$yaml_asset" "$yaml_asset"
fetch "$yaml_base/$yaml_sums" "$yaml_sums"
verify "$yaml_sums" "$yaml_asset"

mkdir -p "$work/cli" "$work/yaml"
tar -xzf "$work/$cli_asset" -C "$work/cli"
tar -xzf "$work/$yaml_asset" -C "$work/yaml"
mkdir -p "$dest"
cp "$work"/cli/pulumi/* "$dest"/
cp "$work/yaml/pulumi-language-yaml" "$dest"/
"$dest/pulumi" version >/dev/null
