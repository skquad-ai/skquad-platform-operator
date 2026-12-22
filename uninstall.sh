#!/usr/bin/env bash
#
# Remove skquad from a Kubernetes cluster.
#
#   curl -fsSL https://github.com/skquad-ai/skquad-platform-operator/releases/latest/download/uninstall.sh | bash
#
# Deletes agents, squads, every SkquadPlatform, each platform namespace with
# its database volume, then the operator and the CRDs, in the order the
# finalizers need. An external database is never touched.
#
# Configure with environment variables or flags:
#
#   SKQUAD_YES       set to 1 to skip confirmation
#   SKQUAD_TIMEOUT   seconds to wait on each step       (default: 300)
#   SKQUAD_MANIFEST  operator manifests to delete with, as a path or URL
#   --keep-data      keep each platform namespace, so the database volume
#                    and the Secret holding its password survive
#   --force          strip finalizers that do not clear within the timeout
#
set -euo pipefail

REPO_URL="https://github.com/skquad-ai/skquad-platform-operator"
OPERATOR_NAMESPACE="skquad-platform-operator-system"
OPERATOR_DEPLOYMENT="skquad-platform-operator-controller-manager"

ASSUME_YES="${SKQUAD_YES:-0}"
TIMEOUT="${SKQUAD_TIMEOUT:-300}"
MANIFEST="${SKQUAD_MANIFEST:-}"
KEEP_DATA=0
FORCE=0

while [ $# -gt 0 ]; do
  case "$1" in
    --keep-data) KEEP_DATA=1;    shift ;;
    --force)     FORCE=1;        shift ;;
    --timeout)   TIMEOUT="$2";   shift 2 ;;
    --manifest)  MANIFEST="$2";  shift 2 ;;
    -y|--yes)    ASSUME_YES=1;   shift ;;
    -h|--help)   awk 'NR>2 && /^#/ {sub(/^# ?/,""); print; next} NR>2 {exit}' "$0"; exit 0 ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
done

if [ -t 1 ]; then
  bold=$'\033[1m'; red=$'\033[31m'; yellow=$'\033[33m'; green=$'\033[32m'; dim=$'\033[2m'; off=$'\033[0m'
else
  bold=''; red=''; yellow=''; green=''; dim=''; off=''
fi

say()  { printf '%s\n' "$*"; }
step() { printf '\n%s==>%s %s%s%s\n' "$green" "$off" "$bold" "$*" "$off"; }
warn() { printf '%s%s%s\n' "$yellow" "$*" "$off" >&2; }
die()  { printf '%s%serror:%s %s\n' "$red" "$bold" "$off" "$*" >&2; exit 1; }

confirm() {
  local prompt="$1" reply
  [ "$ASSUME_YES" = "1" ] && return 0
  ( : > /dev/tty ) 2>/dev/null || die "$2"
  printf '%s [y/N] ' "$prompt" > /dev/tty
  read -r reply < /dev/tty || die "$2"
  case "$reply" in [yY]|[yY][eE][sS]) return 0 ;; *) die "cancelled" ;; esac
}

have_crd() { kubectl get crd "$1" >/dev/null 2>&1; }

list_all() {
  kubectl get "$1" -A --no-headers 2>/dev/null | awk '{print $1"/"$2}' || true
}

wait_empty() {
  local kind="$1"
  local deadline=$(( $(date +%s) + TIMEOUT ))
  STUCK=""
  while :; do
    STUCK="$(list_all "$kind")"
    [ -z "$STUCK" ] && return 0
    [ "$(date +%s)" -ge "$deadline" ] && return 1
    sleep 3
  done
}

strip_finalizers() {
  local kind="$1"
  printf '%s\n' "$STUCK" | while IFS=/ read -r ns name; do
    [ -n "$name" ] || continue
    warn "  stripping finalizers: ${kind} ${ns}/${name}"
    kubectl -n "$ns" patch "$kind" "$name" --type=merge \
      -p '{"metadata":{"finalizers":[]}}' >/dev/null 2>&1 || true
  done
}

drain() {
  local kind="$1" hint="$2"
  have_crd "$kind" || return 0
  local found
  found="$(list_all "$kind")"
  [ -z "$found" ] && return 0
  say "  deleting ${kind}"
  kubectl delete "$kind" -A --all --wait=false >/dev/null 2>&1 || true
  if ! wait_empty "$kind"; then
    if [ "$FORCE" = "1" ]; then
      strip_finalizers "$kind"
      wait_empty "$kind" || die "still present after stripping finalizers: ${STUCK}"
    else
      die "these did not finish terminating within ${TIMEOUT}s: ${STUCK}
A finalizer is stuck — ${hint}
Rerun with --force to strip the finalizers; whatever they were still cleaning up stays behind."
    fi
  fi
}

step "Checking prerequisites"
command -v kubectl >/dev/null 2>&1 || die "kubectl is not on PATH"
kubectl version -o json >/dev/null 2>&1 || die "cannot reach a cluster; check your kubeconfig"

CONTEXT="$(kubectl config current-context 2>/dev/null || echo '<none>')"
SERVER="$(kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}' 2>/dev/null || true)"
say "  context: ${bold}${CONTEXT}${off}"
say "  server:  ${dim}${SERVER}${off}"

PLATFORM_NAMESPACES=""
if have_crd skquadplatforms.platform.skquad.ai; then
  PLATFORM_NAMESPACES="$(kubectl get skquadplatforms -A --no-headers 2>/dev/null | awk '{print $1}' | sort -u || true)"
fi
LABELED="$(kubectl get secrets -A -l app.kubernetes.io/managed-by=skquad-platform-operator --no-headers 2>/dev/null | awk '{print $1}' || true)"
PLATFORM_NAMESPACES="$(printf '%s\n%s\n' "$PLATFORM_NAMESPACES" "$LABELED" | sort -u | sed '/^$/d')"

step "What would be removed"
removed_something=0
for kind in skquadplatforms.platform.skquad.ai squads.skquad.io agents.skquad.io; do
  have_crd "$kind" || continue
  found="$(kubectl get "$kind" -A --no-headers 2>/dev/null || true)"
  [ -n "$found" ] || continue
  removed_something=1
  say "  ${bold}${kind%%.*}${off}"
  printf '%s\n' "$found" | awk '{print "    "$1"/"$2}'
done
if [ -n "$PLATFORM_NAMESPACES" ]; then
  removed_something=1
  say "  ${bold}platform namespaces${off}"
  for ns in $PLATFORM_NAMESPACES; do say "    ${ns}"; done
fi
for ns in $PLATFORM_NAMESPACES; do
  pvcs="$(kubectl -n "$ns" get pvc --no-headers 2>/dev/null | awk '{print "    "$1" ("$4")"}' || true)"
  [ -n "$pvcs" ] || continue
  say "  ${bold}volumes in ${ns}${off}"
  printf '%s\n' "$pvcs"
done
if kubectl get namespace "$OPERATOR_NAMESPACE" >/dev/null 2>&1; then
  removed_something=1
  say "  ${bold}operator${off}"
  say "    namespace ${OPERATOR_NAMESPACE}, its CRD, and the Squad and Agent CRDs"
fi
if [ "$removed_something" = "0" ]; then
  say "  nothing: no skquad platforms, operator or CRDs found"
fi
if [ "$KEEP_DATA" = "1" ]; then
  say ""
  say "  --keep-data: each platform namespace is kept, with the database"
  say "  volume and the Secret holding its password, for a later install."
else
  warn ""
  warn "  ${bold}The database volumes are deleted for good.${off}${yellow} Use --keep-data to keep them."
fi

confirm "Remove skquad from context '${CONTEXT}'?" \
  "no terminal to confirm on; set SKQUAD_YES=1 if you are sure about context '${CONTEXT}'"

step "Removing agents"
drain agents.skquad.io "is the skquad operator still running? Its finalizer removes each agent's deployment and workspace."

step "Removing squads"
drain squads.skquad.io "is the skquad operator still running? Its finalizer removes each squad's namespace."

step "Removing platforms"
drain skquadplatforms.platform.skquad.ai "is the platform operator still running? Its finalizer removes the ClusterRoles it granted."

if [ "$KEEP_DATA" = "0" ]; then
  step "Removing platform namespaces"
  for ns in $PLATFORM_NAMESPACES; do
    kubectl get namespace "$ns" >/dev/null 2>&1 || continue
    deadline=$(( $(date +%s) + TIMEOUT ))
    while :; do
      ours="$(kubectl -n "$ns" get pods,deployments,statefulsets,services \
        -l app.kubernetes.io/managed-by=skquad-platform-operator --no-headers 2>/dev/null || true)"
      [ -z "$ours" ] && break
      [ "$(date +%s)" -ge "$deadline" ] && break
      sleep 3
    done
    left="$(kubectl -n "$ns" get pods,deployments,statefulsets,services \
      -l 'app.kubernetes.io/managed-by!=skquad-platform-operator' --no-headers 2>/dev/null || true)"
    if [ -n "$left" ]; then
      warn "  keeping namespace ${ns}: it still holds workloads that are not skquad's"
      printf '%s\n' "$left" | awk '{print "    "$1}' >&2
      continue
    fi
    say "  deleting namespace ${ns}"
    kubectl delete namespace "$ns" --wait=false >/dev/null 2>&1 || true
  done
elif [ -n "$PLATFORM_NAMESPACES" ]; then
  step "Keeping platform namespaces (--keep-data)"
  for ns in $PLATFORM_NAMESPACES; do
    say "  ${ns}: the database volume and its password Secret stay; the next"
    say "  install into this namespace picks both up and keeps the data."
  done
fi

step "Removing the operator"
if kubectl get namespace "$OPERATOR_NAMESPACE" >/dev/null 2>&1; then
  if [ -z "$MANIFEST" ]; then
    img="$(kubectl -n "$OPERATOR_NAMESPACE" get deployment "$OPERATOR_DEPLOYMENT" \
      -o jsonpath='{.spec.template.spec.containers[0].image}' 2>/dev/null || true)"
    tag="${img##*:}"
    case "$tag" in
      [0-9]*.[0-9]*.[0-9]*) MANIFEST="${REPO_URL}/releases/download/v${tag}/install.yaml" ;;
      *)                    MANIFEST="${REPO_URL}/releases/latest/download/install.yaml" ;;
    esac
  fi
  say "  from: ${dim}${MANIFEST}${off}"
  kubectl delete -f "$MANIFEST" --ignore-not-found --wait=false >/dev/null 2>&1 \
    || warn "  could not delete from ${MANIFEST}; removing the namespace and CRD directly"
  kubectl delete namespace "$OPERATOR_NAMESPACE" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  kubectl delete crd skquadplatforms.platform.skquad.ai --ignore-not-found >/dev/null 2>&1 || true
else
  say "  not installed"
fi

step "Removing the CRDs"
kubectl delete crd squads.skquad.io agents.skquad.io --ignore-not-found 2>/dev/null | sed 's/^/  /' || true
kubectl delete clusterrole skquad-api-agent-workspace-exec --ignore-not-found >/dev/null 2>&1 || true

step "Checking what is left"
leftovers=0
for ns in $PLATFORM_NAMESPACES $OPERATOR_NAMESPACE; do
  if [ "$KEEP_DATA" = "1" ] && [ "$ns" != "$OPERATOR_NAMESPACE" ]; then continue; fi
  phase="$(kubectl get namespace "$ns" -o jsonpath='{.status.phase}' 2>/dev/null || true)"
  [ -z "$phase" ] && continue
  leftovers=1
  if [ "$phase" = "Terminating" ]; then
    say "  namespace ${ns} is still terminating; it finishes on its own"
  else
    warn "  namespace ${ns} still exists"
  fi
done
squad_ns="$(kubectl get namespaces -l skquad.io/squad-id --no-headers 2>/dev/null | awk '{print $1}' || true)"
for ns in $squad_ns; do
  leftovers=1
  say "  squad namespace ${ns} is still terminating; it finishes on its own"
done
roles="$(kubectl get clusterroles,clusterrolebindings --no-headers 2>/dev/null | awk '{print $1}' | grep -i skquad || true)"
if [ -n "$roles" ]; then
  leftovers=1
  warn "  cluster-scoped leftovers:"
  printf '%s\n' "$roles" | sed 's/^/    /' >&2
fi
retained=""
for ns in $PLATFORM_NAMESPACES; do
  found="$(kubectl get pv -o jsonpath="{range .items[?(@.spec.claimRef.namespace=='${ns}')]}{.spec.persistentVolumeReclaimPolicy} {.status.phase} {.metadata.name}{'\n'}{end}" 2>/dev/null \
    | awk '$1=="Retain" && $2=="Released" {print $3}' || true)"
  [ -n "$found" ] && retained="${retained}${found}"$'\n'
done
retained="$(printf '%s' "$retained")"
if [ -n "$retained" ]; then
  leftovers=1
  warn "  released skquad volumes with reclaim policy Retain — the data is still on disk:"
  printf '%s\n' "$retained" | sed 's/^/    /' >&2
  warn "  delete each with: kubectl delete pv <name>"
fi
if [ "$leftovers" = "0" ]; then
  say "  nothing: skquad is gone"
fi
say ""
