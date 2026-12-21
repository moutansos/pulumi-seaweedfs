#!/usr/bin/env bash
# Install a pinned Pulumi CLI, the YAML, Java, and HCL language hosts, and
# schema-tools into DEST, verifying each download against the SHA-256 pinned in
# pulumi-tools.sha256 next to this script.
# Usage: install-pulumi.sh <cli-version> <yaml-version> <java-version> <hcl-version> <schema-tools-version> <dest>
set -euo pipefail

pins="$(cd "$(dirname "$0")" && pwd)/pulumi-tools.sha256"

cli_version="$1"
yaml_version="$2"
java_version="$3"
hcl_version="$4"
schema_tools_version="$5"
dest="$6"

if [[ -x "$dest/pulumi" && -x "$dest/pulumi-language-yaml" && -x "$dest/pulumi-language-java" &&
	-x "$dest/pulumi-language-hcl" && -x "$dest/schema-tools" ]]; then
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

mkdir -p "$work/cli"
tar -xzf "$work/$cli_asset" -C "$work/cli"
mkdir -p "$dest"
cp "$work"/cli/pulumi/* "$dest"/

host() { # <language> <repository> <version>
	local asset="pulumi-language-$1-v$3-${os}-${yaml_arch}.tar.gz"
	fetch "https://github.com/pulumi/$2/releases/download/v$3/$asset" "$asset"
	verify "$asset"
	mkdir -p "$work/$1"
	tar -xzf "$work/$asset" -C "$work/$1"
	cp "$work/$1/pulumi-language-$1" "$dest"/
}
host yaml pulumi-yaml "$yaml_version"
host java pulumi-java "$java_version"
host hcl pulumi-hcl "$hcl_version"

st_asset="schema-tools-v${schema_tools_version}-${os}-${yaml_arch}.tar.gz"
fetch "https://github.com/pulumi/schema-tools/releases/download/v${schema_tools_version}/$st_asset" "$st_asset"
verify "$st_asset"
mkdir -p "$work/schema-tools"
tar -xzf "$work/$st_asset" -C "$work/schema-tools"
cp "$work/schema-tools/schema-tools" "$dest"/
"$dest/pulumi" version >/dev/null
