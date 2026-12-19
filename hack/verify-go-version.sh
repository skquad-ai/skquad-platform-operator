#!/usr/bin/env bash
#
# Check that every pinned Go version matches go.mod's directive.
#
# go.mod is the source of truth. The workflows already follow it through
# setup-go's go-version-file, but a container image tag cannot read a file,
# so the Dockerfile and the devcontainer repeat the number by hand. When one
# of them falls behind, the build fails somewhere unhelpful: the builder
# image runs with GOTOOLCHAIN=local, so an older image refuses the module
# with "go.mod requires go >= X", long after the change that caused it.
#
# Run from the repository root, or via `make verify-go-version`.

set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

fail=0

note() { printf '  %s\n' "$*"; }
bad() {
  printf 'MISMATCH %s\n' "$1"
  shift
  for line in "$@"; do note "$line"; done
  fail=1
}

# "go 1.27.0" -> "1.27". Image tags are major.minor; the patch is the
# toolchain's business, not ours.
directive="$(awk '/^go [0-9]/ { print $2; exit }' go.mod)"
if [ -z "$directive" ]; then
  echo "could not read the go directive from go.mod" >&2
  exit 1
fi
want="$(printf '%s' "$directive" | cut -d. -f1,2)"

echo "go.mod requires Go $directive, so pinned images should be golang:$want"

dockerfile_tag="$(awk -F'golang:' '/^FROM golang:/ { split($2, a, " "); print a[1]; exit }' Dockerfile)"
if [ "$dockerfile_tag" != "$want" ]; then
  bad "Dockerfile" "FROM golang:$dockerfile_tag" "expected golang:$want"
fi

devcontainer=".devcontainer/devcontainer.json"
if [ -f "$devcontainer" ]; then
  devcontainer_tag="$(sed -n 's/.*"image"[[:space:]]*:[[:space:]]*"golang:\([^"]*\)".*/\1/p' "$devcontainer")"
  if [ "$devcontainer_tag" != "$want" ]; then
    bad "$devcontainer" "image golang:$devcontainer_tag" "expected golang:$want"
  fi
fi

# A workflow that spells the version out stops tracking go.mod the moment
# the directive moves, so require go-version-file everywhere instead. The
# value has to be there for this to be setup-go's input: a bare
# "go-version:" at the start of a line is a job called go-version.
literal="$(grep -rn '^[[:space:]]*go-version:[[:space:]]*[^[:space:]]' .github/workflows/ || true)"
if [ -n "$literal" ]; then
  bad "a workflow pins go-version instead of go-version-file" "$literal"
fi

if [ "$fail" -ne 0 ]; then
  echo
  echo "Update the pins above, or change go.mod if the directive is what moved."
  exit 1
fi

echo "OK: every pinned Go version matches go.mod"
