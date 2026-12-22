#!/usr/bin/env bash
#
#   hack/stamp-installer.sh v0.3.1 dist
#
set -euo pipefail

tag="${1:?usage: stamp-installer.sh <tag> <out-dir>}"
out="${2:?usage: stamp-installer.sh <tag> <out-dir>}"
root="$(cd "$(dirname "$0")/.." && pwd)"

case "$tag" in
  v[0-9]*.[0-9]*.[0-9]*) ;;
  *) echo "not a release tag: $tag" >&2; exit 1 ;;
esac

crds_ref="$(tr -d '[:space:]' < "$root/hack/skquad-crds-ref")"
case "$crds_ref" in
  *[!0-9a-f]*|'') echo "hack/skquad-crds-ref is not a commit: $crds_ref" >&2; exit 1 ;;
esac
[ "${#crds_ref}" -eq 40 ] || { echo "hack/skquad-crds-ref is not a full commit: $crds_ref" >&2; exit 1; }

mkdir -p "$out"
sed -e "s|^DEFAULT_REF=\"latest\"\$|DEFAULT_REF=\"${tag}\"|" \
    -e "s|^DEFAULT_CRDS_REF=\"main\"\$|DEFAULT_CRDS_REF=\"${crds_ref}\"|" \
    "$root/install.sh" > "$out/install.sh"
cp "$root/uninstall.sh" "$out/uninstall.sh"
chmod +x "$out/install.sh" "$out/uninstall.sh"

grep -qx "DEFAULT_REF=\"${tag}\"" "$out/install.sh" \
  || { echo "install.sh has no DEFAULT_REF line to stamp" >&2; exit 1; }
grep -qx "DEFAULT_CRDS_REF=\"${crds_ref}\"" "$out/install.sh" \
  || { echo "install.sh has no DEFAULT_CRDS_REF line to stamp" >&2; exit 1; }
bash -n "$out/install.sh"
bash -n "$out/uninstall.sh"
echo "stamped $out/install.sh for ${tag}, skquad@${crds_ref}"
