#!/usr/bin/env bash
#
# Install the skquad platform on a Kubernetes cluster.
#
#   curl -fsSL https://raw.githubusercontent.com/skquad-ai/skquad-platform-operator/main/install.sh | bash
#
# This installs the operator and a SkquadPlatform resource; the operator
# builds the platform from there. The default is token mode: you sign in to
# the console with a Kubernetes token the script shows how to mint, and
# nothing is reachable without one.
#
# Configure with environment variables or flags:
#
#   SKQUAD_NAMESPACE      where the platform runs          (default: skquad)
#   SKQUAD_VERSION        platform image tag               (default: latest)
#   SKQUAD_REGISTRY       image registry                   (default: upstream)
#   SKQUAD_PROFILE        minimal | standard               (default: standard)
#   SKQUAD_EMBEDDER       on | off | auto                  (default: auto)
#   SKQUAD_AUTH_MODE      token | oidc | dev               (default: token)
#   SKQUAD_OIDC_ISSUER    issuer URL                       (oidc mode)
#   SKQUAD_OIDC_AUDIENCE  client/audience                  (oidc mode)
#   SKQUAD_OIDC_ADMIN_GROUPS  comma-separated group claims (oidc mode)
#   SKQUAD_OPERATOR_IMAGE override the operator image
#   SKQUAD_REF            release tag to install, or 'latest' (default: latest)
#   SKQUAD_MANIFEST       operator manifests to apply, as a path or URL,
#                         for an air-gapped or pre-release install
#   SKQUAD_YES            set to 1 to skip confirmation
#   SKQUAD_TIMEOUT        seconds to wait for Ready        (default: 900)
#
set -euo pipefail

REPO_URL="https://github.com/skquad-ai/skquad-platform-operator"
UPSTREAM_RAW="https://raw.githubusercontent.com/skquad-ai/skquad"

NAMESPACE="${SKQUAD_NAMESPACE:-skquad}"
VERSION="${SKQUAD_VERSION:-latest}"
REGISTRY="${SKQUAD_REGISTRY:-}"
PROFILE="${SKQUAD_PROFILE:-standard}"
EMBEDDER="${SKQUAD_EMBEDDER:-auto}"
AUTH_MODE="${SKQUAD_AUTH_MODE:-token}"
OIDC_ISSUER="${SKQUAD_OIDC_ISSUER:-}"
OIDC_AUDIENCE="${SKQUAD_OIDC_AUDIENCE:-}"
OIDC_ADMIN_GROUPS="${SKQUAD_OIDC_ADMIN_GROUPS:-}"
OPERATOR_IMAGE="${SKQUAD_OPERATOR_IMAGE:-}"
REF="${SKQUAD_REF:-latest}"
MANIFEST="${SKQUAD_MANIFEST:-}"
ASSUME_YES="${SKQUAD_YES:-0}"
TIMEOUT="${SKQUAD_TIMEOUT:-900}"

OPERATOR_NAMESPACE="skquad-platform-operator-system"
PLATFORM_NAME="skquad"

while [ $# -gt 0 ]; do
  case "$1" in
    --namespace)   NAMESPACE="$2";   shift 2 ;;
    --version)     VERSION="$2";     shift 2 ;;
    --registry)    REGISTRY="$2";    shift 2 ;;
    --profile)     PROFILE="$2";     shift 2 ;;
    --embedder)    EMBEDDER="$2";    shift 2 ;;
    --auth-mode)   AUTH_MODE="$2";   shift 2 ;;
    --ref)         REF="$2";         shift 2 ;;
    --manifest)    MANIFEST="$2";    shift 2 ;;
    --timeout)     TIMEOUT="$2";     shift 2 ;;
    -y|--yes)      ASSUME_YES=1;     shift ;;
    -h|--help)     awk 'NR>2 && /^#/ {sub(/^# ?/,""); print; next} NR>2 {exit}' "$0"; exit 0 ;;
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

# A script run as `curl | bash` has the script itself on stdin, so a prompt
# has to come from the terminal directly. Without one -- CI, a pipeline --
# there is nobody to ask, so the caller has to have said yes in advance.
confirm() {
  local prompt="$1" reply
  [ "$ASSUME_YES" = "1" ] && return 0
  [ -e /dev/tty ] || die "$2"
  printf '%s [y/N] ' "$prompt" > /dev/tty
  read -r reply < /dev/tty || die "$2"
  case "$reply" in [yY]|[yY][eE][sS]) return 0 ;; *) die "cancelled" ;; esac
}

step "Checking prerequisites"
command -v kubectl >/dev/null 2>&1 || die "kubectl is not on PATH"
kubectl version -o json >/dev/null 2>&1 || die "cannot reach a cluster; check your kubeconfig"

CONTEXT="$(kubectl config current-context 2>/dev/null || echo '<none>')"
SERVER="$(kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}' 2>/dev/null || true)"
say "  context: ${bold}${CONTEXT}${off}"
say "  server:  ${dim}${SERVER}${off}"

case "$AUTH_MODE" in
  token|oidc|dev) ;;
  *) die "SKQUAD_AUTH_MODE must be 'token', 'oidc' or 'dev', got '$AUTH_MODE'" ;;
esac

case "$PROFILE" in
  minimal|standard) ;;
  *) die "SKQUAD_PROFILE must be 'minimal' or 'standard', got '$PROFILE'" ;;
esac

# Token mode landed upstream in 0.2.715; an older api-server image refuses
# to start on it. Only a plain x.y.z pin can be checked here; anything else
# (latest, a digest, a local tag) is the operator's problem to report.
if [ "$AUTH_MODE" = "token" ]; then
  case "$VERSION" in
    [0-9]*.[0-9]*.[0-9]*)
      IFS=. read -r v_major v_minor v_patch <<EOF
$VERSION
EOF
      if [ "$v_major" -eq 0 ] 2>/dev/null &&
         { [ "$v_minor" -lt 2 ] || { [ "$v_minor" -eq 2 ] && [ "$v_patch" -lt 715 ]; }; } 2>/dev/null; then
        die "token mode needs skquad 0.2.715 or later, got '$VERSION'; pick a newer --version or another --auth-mode"
      fi
      ;;
  esac
fi

if [ "$AUTH_MODE" = "oidc" ]; then
  [ -n "$OIDC_ISSUER" ]   || die "oidc mode needs SKQUAD_OIDC_ISSUER"
  [ -n "$OIDC_AUDIENCE" ] || die "oidc mode needs SKQUAD_OIDC_AUDIENCE"
  # The operator rejects this combination too, but failing here costs the
  # caller a second rather than a half-built platform.
  [ -n "$OIDC_ADMIN_GROUPS" ] || die \
    "oidc mode needs SKQUAD_OIDC_ADMIN_GROUPS: without it every user signs in as an ordinary user and nobody can administer the platform"
fi

if [ "$AUTH_MODE" = "dev" ]; then
  warn ""
  warn "  ${bold}dev mode has no authentication.${off}${yellow}"
  warn "  Every caller that can reach the API is a platform admin, with no login."
  warn "  It is for trying skquad on a local cluster. Do not expose it."
  warn "  Token mode (the default) still signs you in; oidc is for deployments."
  warn ""
fi

confirm "Install skquad into context '${CONTEXT}', namespace '${NAMESPACE}'?" \
  "no terminal to confirm on; set SKQUAD_YES=1 if you are sure about context '${CONTEXT}'"

step "Installing the operator"
# The release workflow attaches install.yaml to each release, with the
# operator image of that release written into it. 'latest' resolves to the
# newest release; a tag pins it.
if [ -z "$MANIFEST" ]; then
  if [ "$REF" = "latest" ]; then
    MANIFEST="${REPO_URL}/releases/latest/download/install.yaml"
  else
    MANIFEST="${REPO_URL}/releases/download/${REF}/install.yaml"
  fi
fi
say "  from: ${dim}${MANIFEST}${off}"
kubectl apply --server-side -f "$MANIFEST" \
  || die "could not install the operator manifests from ${MANIFEST}"

if [ -n "$OPERATOR_IMAGE" ]; then
  say "  operator image: ${OPERATOR_IMAGE}"
  # Someone naming their own image usually built it and put it on the
  # nodes, so a forced pull would look for a registry that has never heard
  # of it. Trust what is on the node when it is already there.
  kubectl -n "$OPERATOR_NAMESPACE" patch deployment/skquad-platform-operator-controller-manager \
    --type=json -p "$(printf '%s' '[
      {"op":"replace","path":"/spec/template/spec/containers/0/image","value":"'"$OPERATOR_IMAGE"'"},
      {"op":"replace","path":"/spec/template/spec/containers/0/imagePullPolicy","value":"IfNotPresent"}
    ]')" >/dev/null || die "could not set the operator image"
fi

step "Installing the Squad and Agent CRDs"
# These belong to skquad itself, not to this operator. Helm installs them
# from the chart; without Helm nothing does, and the skquad operator comes
# up with nothing to watch.
for crd in skquad.io_squads.yaml skquad.io_agents.yaml; do
  kubectl apply --server-side -f "${UPSTREAM_RAW}/main/charts/skquad/crds/${crd}" \
    || die "could not install ${crd}"
done

step "Waiting for the operator"
kubectl -n "$OPERATOR_NAMESPACE" rollout status \
  deployment/skquad-platform-operator-controller-manager --timeout=300s \
  || die "the operator did not become ready; try: kubectl -n ${OPERATOR_NAMESPACE} logs deploy/skquad-platform-operator-controller-manager"

case "$EMBEDDER" in
  on|off|auto) ;;
  *) die "SKQUAD_EMBEDDER must be 'on', 'off' or 'auto', got '$EMBEDDER'" ;;
esac

# Upstream publishes the embedder for linux/amd64 only. On an arm64 node it
# never pulls, and since the platform is not Ready until every enabled
# component is, that one image would hold the whole install short of done.
# Memory search is the only thing lost.
if [ "$EMBEDDER" = "auto" ]; then
  arches="$(kubectl get nodes -o jsonpath='{.items[*].status.nodeInfo.architecture}' 2>/dev/null || true)"
  case " ${arches} " in
    *" amd64 "*) EMBEDDER=on ;;
    "  ")        EMBEDDER=on ;;  # could not read the nodes; leave it to the profile
    *)
      EMBEDDER=off
      warn "  No amd64 node found, so the embedder is off: upstream publishes that"
      warn "  image for amd64 only. Memory search will be unavailable."
      warn "  Override with --embedder on."
      ;;
  esac
fi

step "Creating the platform"
kubectl create namespace "$NAMESPACE" --dry-run=client -o yaml | kubectl apply -f - >/dev/null

{
  cat <<YAML
apiVersion: platform.skquad.ai/v1alpha1
kind: SkquadPlatform
metadata:
  name: ${PLATFORM_NAME}
  namespace: ${NAMESPACE}
spec:
  version: ${VERSION}
  profile: ${PROFILE}
  authMode: ${AUTH_MODE}
YAML
  [ -n "$REGISTRY" ] && printf '  registry: %s\n' "$REGISTRY"
  # Token mode needs nothing more: the operator creates the admin
  # ServiceAccount and the defaults do the rest.
  if [ "$AUTH_MODE" = "dev" ]; then
    # Spelled out rather than defaulted: the CRD refuses dev mode without
    # it, so no CR can end up without authentication by omission.
    cat <<'YAML'
  devAuth:
    acknowledgeInsecure: true
    allowRemote: true
YAML
  elif [ "$AUTH_MODE" = "oidc" ]; then
    printf '  oidc:\n    issuer: %s\n    audience: %s\n' "$OIDC_ISSUER" "$OIDC_AUDIENCE"
    printf '    adminGroups:\n'
    printf '%s' "$OIDC_ADMIN_GROUPS" | tr ',' '\n' | while read -r g; do
      [ -n "$g" ] && printf '      - %s\n' "$g"
    done
  fi
  if [ "$EMBEDDER" = "off" ]; then
    cat <<'YAML'
  components:
    embedder:
      enabled: false
YAML
  fi
  cat <<'YAML'
  database:
    mode: Bundled
YAML
} | kubectl apply -f - || die "the cluster refused the platform resource"

step "Building the platform"
say "${dim}  The operator installs in phases: Database, ControlPlane, ToolPlane,${off}"
say "${dim}  Interface, Extras. This takes a few minutes on a first install.${off}"
say ""

deadline=$(( $(date +%s) + TIMEOUT ))
last=""
while [ "$(date +%s)" -lt "$deadline" ]; do
  phase="$(kubectl -n "$NAMESPACE" get skquadplatform "$PLATFORM_NAME" \
    -o jsonpath='{.status.phase}' 2>/dev/null || true)"
  ready="$(kubectl -n "$NAMESPACE" get skquadplatform "$PLATFORM_NAME" \
    -o jsonpath='{.status.componentsReady}' 2>/dev/null || true)"

  if [ "$phase|$ready" != "$last" ] && [ -n "$phase" ]; then
    printf '  %-14s %s\n' "$phase" "${ready:-}"
    last="$phase|$ready"
  fi

  [ "$phase" = "Ready" ] && break

  # Degraded is the operator saying waiting will not help. Its message
  # names what a human has to decide, so show it rather than time out.
  degraded="$(kubectl -n "$NAMESPACE" get skquadplatform "$PLATFORM_NAME" \
    -o jsonpath='{.status.conditions[?(@.type=="Degraded")].status}' 2>/dev/null || true)"
  if [ "$degraded" = "True" ]; then
    msg="$(kubectl -n "$NAMESPACE" get skquadplatform "$PLATFORM_NAME" \
      -o jsonpath='{.status.conditions[?(@.type=="Degraded")].message}' 2>/dev/null || true)"
    die "the platform cannot continue: ${msg}"
  fi
  sleep 5
done

if [ "${phase:-}" != "Ready" ]; then
  warn ""
  warn "  Timed out after ${TIMEOUT}s in phase '${phase:-unknown}'."
  # The operator records why a phase failed on the resource, so say that
  # rather than making the caller go and find it.
  reason="$(kubectl -n "$NAMESPACE" get skquadplatform "$PLATFORM_NAME" \
    -o jsonpath='{.status.conditions[?(@.type=="Ready")].reason}' 2>/dev/null || true)"
  if [ "$reason" = "PhaseFailed" ]; then
    detail="$(kubectl -n "$NAMESPACE" get skquadplatform "$PLATFORM_NAME" \
      -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}' 2>/dev/null || true)"
    warn ""
    warn "  The operator reported: ${detail}"
  fi
  warn "  The operator keeps trying. To see what it is waiting on:"
  warn "    kubectl -n ${NAMESPACE} get skquadplatform ${PLATFORM_NAME} -o yaml"
  warn "    kubectl -n ${NAMESPACE} get pods"
  exit 1
fi

step "skquad is ready"
kubectl -n "$NAMESPACE" get skquadplatform "$PLATFORM_NAME"
say ""
say "  Open the console:"
say "    ${bold}kubectl -n ${NAMESPACE} port-forward svc/${PLATFORM_NAME}-web 8080:80${off}"
say "    then visit http://localhost:8080"
say ""
if [ "$AUTH_MODE" = "token" ]; then
  say "  Sign in with a Kubernetes token (the sign-in screen shows this too):"
  say "    ${bold}kubectl -n ${NAMESPACE} create token ${PLATFORM_NAME}-admin --audience=skquad-console --duration=8h${off}"
  say ""
fi
say "  Remove it again:"
say "    kubectl -n ${NAMESPACE} delete skquadplatform ${PLATFORM_NAME}"
say ""
if [ "$AUTH_MODE" = "dev" ]; then
  warn "  Reminder: this install has no authentication. Keep it off the network."
  say ""
fi
