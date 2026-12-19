#!/usr/bin/env bash
#
# Check that the operator and the Helm chart still agree on which SKQUAD_*
# environment variables they set.
#
# The chart (charts/skquad in skquad-ai/skquad) and this operator are two
# descriptions of the same install, and nothing else stops them drifting. A
# setting added to one and not the other fails here until it is either wired
# up or listed, with a reason, in hack/chart-drift-allowlist.txt.
#
# This compares names only: not values, defaults, or which component gets them.
#
# Usage: CHART_DIR=../skquad/charts/skquad make verify-chart-drift

set -euo pipefail
export LC_ALL=C

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
chart="${CHART_DIR:-$root/../skquad/charts/skquad}"
allowlist="$root/hack/chart-drift-allowlist.txt"

[ -d "$chart/templates" ] || {
  echo "no chart at $chart; set CHART_DIR to charts/skquad from skquad-ai/skquad" >&2
  exit 2
}

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

# `name: SKQUAD_X` in a template is an env var being set, and `SKQUAD_X:` at
# the start of a line is a ConfigMap or Secret key loaded through envFrom. A
# mention in a comment is neither.
{ grep -rhv '^[[:space:]]*#' "$chart/templates" || true; } >"$tmp/yaml"
{
  grep -oE 'name:[[:space:]]*"?SKQUAD_[A-Z0-9_]+' "$tmp/yaml" || true
  grep -oE '^[[:space:]]*"?SKQUAD_[A-Z0-9_]+"?:' "$tmp/yaml" || true
} | { grep -oE 'SKQUAD_[A-Z0-9_]+' || true; } | sort -u >"$tmp/chart"

# In Go they are string literals, directly or through a constant.
{ grep -rhoE '"SKQUAD_[A-Z0-9_]+' --include='*.go' --exclude='*_test.go' "$root/internal" || true; } |
  { grep -oE 'SKQUAD_[A-Z0-9_]+' || true; } | sort -u >"$tmp/operator"

# An empty side means the extraction broke, not that there is nothing to set.
for side in chart operator; do
  [ -s "$tmp/$side" ] || { echo "found no SKQUAD_* variables in the $side" >&2; exit 2; }
done

sed -e 's/\r$//' -e '/^[[:space:]]*#/d' -e '/^[[:space:]]*$/d' "$allowlist" >"$tmp/entries"
awk '{print $1}' "$tmp/entries" | sort -u >"$tmp/allowed"

comm -23 "$tmp/chart" "$tmp/operator" >"$tmp/chart-only"
comm -13 "$tmp/chart" "$tmp/operator" >"$tmp/operator-only"
sort -u "$tmp/chart-only" "$tmp/operator-only" >"$tmp/differ"

fail=0
report() { # file, heading
  [ -s "$1" ] || return 0
  printf '%s\n' "$2"
  sed 's/^/  /' "$1"
  fail=1
}

comm -23 "$tmp/chart-only" "$tmp/allowed" >"$tmp/new-chart"
comm -23 "$tmp/operator-only" "$tmp/allowed" >"$tmp/new-operator"
comm -13 "$tmp/differ" "$tmp/allowed" >"$tmp/stale"
awk 'NF < 2 {print $1}' "$tmp/entries" >"$tmp/no-reason"

report "$tmp/new-chart" "Set by the chart but not by the operator:"
report "$tmp/new-operator" "Set by the operator but not by the chart:"
report "$tmp/stale" "Listed in the allowlist but no longer different (delete the line):"
report "$tmp/no-reason" "Listed in the allowlist without a reason:"

if [ "$fail" -ne 0 ]; then
  echo
  echo "Wire the setting up, or add it to hack/chart-drift-allowlist.txt with a reason."
  exit 1
fi
echo "chart and operator agree, apart from $(wc -l <"$tmp/allowed" | tr -d ' ') listed differences"
