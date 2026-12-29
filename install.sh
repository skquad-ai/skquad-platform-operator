#!/usr/bin/env bash
#
# Install the skquad platform on a Kubernetes cluster.
#
#   curl -fsSL https://github.com/skquad-ai/skquad-platform-operator/releases/latest/download/install.sh | bash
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
#   SKQUAD_CLUSTER_CIDRS  in-cluster ranges the tool gateway must not
#                         reach, comma-separated          (default: detected)
#   SKQUAD_OPERATOR_IMAGE override the operator image
#   SKQUAD_NETCHECK_IMAGE image for the NetworkPolicy check (default: busybox:1.36)
#   SKQUAD_REF            release tag to install, or 'latest'. A script
#                         downloaded from a release defaults to that release
#   SKQUAD_CRDS_REF       skquad git ref the Squad and Agent CRDs come from
#   SKQUAD_MANIFEST       operator manifests to apply, as a path or URL,
#                         for an air-gapped or pre-release install
#   SKQUAD_YES            set to 1 to skip confirmation
#   SKQUAD_TIMEOUT        seconds to wait for Ready        (default: 900)
#
set -euo pipefail

REPO_URL="https://github.com/skquad-ai/skquad-platform-operator"
UPSTREAM_RAW="https://raw.githubusercontent.com/skquad-ai/skquad"

DEFAULT_REF="latest"
DEFAULT_CRDS_REF="main"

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
CLUSTER_CIDRS="${SKQUAD_CLUSTER_CIDRS:-}"
REF="${SKQUAD_REF:-$DEFAULT_REF}"
CRDS_REF="${SKQUAD_CRDS_REF:-$DEFAULT_CRDS_REF}"
MANIFEST="${SKQUAD_MANIFEST:-}"
ASSUME_YES="${SKQUAD_YES:-0}"
TIMEOUT="${SKQUAD_TIMEOUT:-900}"

OPERATOR_NAMESPACE="skquad-platform-operator-system"
PLATFORM_NAME="skquad"
NETCHECK_IMAGE="${SKQUAD_NETCHECK_IMAGE:-busybox:1.36}"

while [ $# -gt 0 ]; do
  case "$1" in
    --namespace)   NAMESPACE="$2";   shift 2 ;;
    --version)     VERSION="$2";     shift 2 ;;
    --registry)    REGISTRY="$2";    shift 2 ;;
    --profile)     PROFILE="$2";     shift 2 ;;
    --embedder)    EMBEDDER="$2";    shift 2 ;;
    --auth-mode)   AUTH_MODE="$2";   shift 2 ;;
    --cluster-cidrs) CLUSTER_CIDRS="$2"; shift 2 ;;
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

confirm() {
  local prompt="$1" reply
  [ "$ASSUME_YES" = "1" ] && return 0
  ( : > /dev/tty ) 2>/dev/null || die "$2"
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

netcheck_probe() {
  kubectl -n "$1" exec client -- sh -c \
    'wget -q -T 3 -O - "$1" >/dev/null 2>&1 && echo OPEN || echo SHUT' probe "$2" 2>/dev/null || true
}

netcheck_run() {
  local ns="$1" ip url _
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    kubectl -n "$ns" get serviceaccount default >/dev/null 2>&1 && break
    sleep 1
  done
  kubectl -n "$ns" run server --image="$NETCHECK_IMAGE" --restart=Never -- \
    sh -c 'echo ok > index.html && httpd -f -p 8080' >/dev/null 2>&1 || return 2
  kubectl -n "$ns" run client --image="$NETCHECK_IMAGE" --restart=Never -- \
    sleep 600 >/dev/null 2>&1 || return 2
  kubectl -n "$ns" wait --for=condition=Ready pod/server pod/client --timeout=90s >/dev/null 2>&1 || return 2
  ip="$(kubectl -n "$ns" get pod server -o jsonpath='{.status.podIP}' 2>/dev/null)"
  case "$ip" in
    "")  return 2 ;;
    *:*) url="http://[${ip}]:8080/index.html" ;;
    *)   url="http://${ip}:8080/index.html" ;;
  esac

  for _ in 1 2 3 4 5; do
    [ "$(netcheck_probe "$ns" "$url")" = "OPEN" ] && break
    sleep 2
  done
  [ "$(netcheck_probe "$ns" "$url")" = "OPEN" ] || return 2

  kubectl -n "$ns" apply -f - >/dev/null 2>&1 <<'YAML' || return 2
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: deny-egress
spec:
  podSelector:
    matchLabels:
      run: client
  policyTypes: [Egress]
YAML
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    case "$(netcheck_probe "$ns" "$url")" in
      SHUT) return 0 ;;
      OPEN) sleep 2 ;;
      *) return 2 ;;
    esac
  done
  return 1
}

check_network_policy() {
  local ns="skquad-netcheck-$$" result=0
  kubectl create namespace "$ns" >/dev/null 2>&1 || return 2
  trap 'kubectl delete namespace '"$ns"' --wait=false >/dev/null 2>&1 || true' EXIT
  netcheck_run "$ns" || result=$?
  kubectl delete namespace "$ns" --wait=false >/dev/null 2>&1 || true
  trap - EXIT
  return "$result"
}

step "Checking that the cluster enforces NetworkPolicy"
netcheck=0
check_network_policy || netcheck=$?
case "$netcheck" in
  0) say "  it does" ;;
  1)
    warn "  This cluster's network plugin does not enforce NetworkPolicy. The tool"
    warn "  gateway will not become ready, and the platform will report Degraded."
    warn "  Use a plugin that does, such as Calico or Cilium, or turn the gateway off:"
    warn "  set spec.components.toolGateway.enabled to false on the platform."
    ;;
  *) warn "  Could not check it (is ${NETCHECK_IMAGE} pullable?). Carrying on." ;;
esac

step "Installing the operator"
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
  kubectl -n "$OPERATOR_NAMESPACE" patch deployment/skquad-platform-operator-controller-manager \
    --type=json -p "$(printf '%s' '[
      {"op":"replace","path":"/spec/template/spec/containers/0/image","value":"'"$OPERATOR_IMAGE"'"},
      {"op":"replace","path":"/spec/template/spec/containers/0/imagePullPolicy","value":"IfNotPresent"}
    ]')" >/dev/null || die "could not set the operator image"
fi

step "Installing the Squad and Agent CRDs"
say "  from: ${dim}skquad@${CRDS_REF}${off}"
for crd in skquad.io_squads.yaml skquad.io_agents.yaml; do
  kubectl apply --server-side -f "${UPSTREAM_RAW}/${CRDS_REF}/charts/skquad/crds/${crd}" \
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

DEFAULT_CLUSTER_CIDRS="10.42.0.0/16,10.43.0.0/16"

control_plane_flag() {
  kubectl -n kube-system get pods -l "component=$1" \
    -o jsonpath='{range .items[0].spec.containers[0].command[*]}{@}{"\n"}{end}' 2>/dev/null \
    | sed -n "s/^--$2=//p" | head -n1 || true
}

join_lines() { sort -u | paste -sd, - || true; }

ip4_int() {
  local IFS=.
  # shellcheck disable=SC2086
  set -- $1
  echo $(( ($1 << 24) + ($2 << 16) + ($3 << 8) + $4 ))
}

cidr_within() {
  [[ "$1" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+/[0-9]+$ ]] || return 1
  local addr="${1%/*}" len="${1#*/}" outer="${2%/*}" outer_len="${2#*/}" mask
  [ "$len" -ge "$outer_len" ] || return 1
  mask=$(( outer_len == 0 ? 0 : (0xFFFFFFFF << (32 - outer_len)) & 0xFFFFFFFF ))
  [ $(( $(ip4_int "$addr") & mask )) -eq $(( $(ip4_int "$outer") & mask )) ]
}

within_defaults() {
  local cidr outer found
  for cidr in ${1//,/ }; do
    found=0
    for outer in ${DEFAULT_CLUSTER_CIDRS//,/ }; do
      cidr_within "$cidr" "$outer" && found=1
    done
    [ "$found" = 1 ] || return 1
  done
}

detect_cluster_cidrs() {
  local pods services missing
  pods="$(control_plane_flag kube-controller-manager cluster-cidr)"
  if [ -z "$pods" ]; then
    pods="$(kubectl get nodes \
      -o jsonpath='{range .items[*]}{range .spec.podCIDRs[*]}{@}{"\n"}{end}{end}' 2>/dev/null | join_lines)"
  fi
  services="$(kubectl get servicecidrs.networking.k8s.io \
    -o jsonpath='{range .items[*]}{range .spec.cidrs[*]}{@}{"\n"}{end}{end}' 2>/dev/null | join_lines)"
  [ -n "$services" ] || services="$(control_plane_flag kube-apiserver service-cluster-ip-range)"

  if [ -z "$pods" ] || [ -z "$services" ]; then
    missing="pod and service"
    [ -z "$pods" ] || missing="service"
    [ -z "$services" ] || missing="pod"
    warn "  Could not find this cluster's ${missing} network range."
    warn "  If the ranges below are wrong, set spec.components.toolGateway.clusterCIDRs"
    warn "  on the platform, or pass --cluster-cidrs <pod-range>,<service-range>."
  fi
  SUGGESTED_CIDRS="$DEFAULT_CLUSTER_CIDRS"
  [ -n "$pods$services" ] || return 0
  if within_defaults "${pods}${pods:+,}${services}"; then
    return 0
  fi
  SUGGESTED_CIDRS="${pods}${pods:+${services:+,}}${services}"
}

valid_cidrs() {
  local cidr
  [ -n "$1" ] || return 1
  for cidr in ${1//,/ }; do
    [[ "$cidr" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+/[0-9]+$ ]] \
      || [[ "$cidr" =~ ^[0-9a-fA-F:]+/[0-9]+$ ]] || return 1
  done
}

step "Creating the platform"
if [ -n "$CLUSTER_CIDRS" ]; then
  CLUSTER_CIDRS="${CLUSTER_CIDRS// /}"
  valid_cidrs "$CLUSTER_CIDRS" \
    || die "SKQUAD_CLUSTER_CIDRS must be ranges such as 10.244.0.0/16,10.96.0.0/12, got '$CLUSTER_CIDRS'"
  cidrs_source="as you set them"
else
  CLUSTER_CIDRS="$(kubectl -n "$NAMESPACE" get skquadplatform "$PLATFORM_NAME" \
    -o jsonpath='{range .spec.components.toolGateway.clusterCIDRs[*]}{@}{"\n"}{end}' 2>/dev/null \
    | paste -sd, - || true)"
  cidrs_source="kept from the existing platform"
  if [ -z "$CLUSTER_CIDRS" ]; then
    detect_cluster_cidrs
    CLUSTER_CIDRS="$SUGGESTED_CIDRS"
    cidrs_source="detected from this cluster"
    [ "$CLUSTER_CIDRS" != "$DEFAULT_CLUSTER_CIDRS" ] || cidrs_source="the defaults"
  fi
fi
say "  The tool gateway may reach the internet, but not these in-cluster ranges:"
say "    ${bold}${CLUSTER_CIDRS}${off} ${dim}(${cidrs_source})${off}"
say "${dim}  Change them later in spec.components.toolGateway.clusterCIDRs.${off}"
[ "$CLUSTER_CIDRS" != "$DEFAULT_CLUSTER_CIDRS" ] || CLUSTER_CIDRS=""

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
  if [ "$AUTH_MODE" = "dev" ]; then
    cat <<'YAML'
  devAuth:
    acknowledgeInsecure: true
    allowRemote: true
YAML
  elif [ "$AUTH_MODE" = "oidc" ]; then
    printf '  oidc:\n    issuer: %s\n    audience: %s\n' "$OIDC_ISSUER" "$OIDC_AUDIENCE"
    printf '    adminGroups:\n'
    printf '%s' "$OIDC_ADMIN_GROUPS" | tr ',' '\n' | while read -r g || [ -n "$g" ]; do
      [ -n "$g" ] && printf '      - %s\n' "$g"
    done
  fi
  if [ "$EMBEDDER" = "off" ] || [ -n "$CLUSTER_CIDRS" ]; then
    printf '  components:\n'
    [ "$EMBEDDER" = "off" ] && printf '    embedder:\n      enabled: false\n'
    if [ -n "$CLUSTER_CIDRS" ]; then
      printf '    toolGateway:\n      clusterCIDRs:\n'
      printf '%s' "$CLUSTER_CIDRS" | tr ',' '\n' | while read -r c || [ -n "$c" ]; do
        [ -n "$c" ] && printf '        - "%s"\n' "$c"
      done
    fi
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
last_phase=""
while [ "$(date +%s)" -lt "$deadline" ]; do
  phase="$(kubectl -n "$NAMESPACE" get skquadplatform "$PLATFORM_NAME" \
    -o jsonpath='{.status.phase}' 2>/dev/null || true)"
  ready="$(kubectl -n "$NAMESPACE" get skquadplatform "$PLATFORM_NAME" \
    -o jsonpath='{.status.componentsReady}' 2>/dev/null || true)"

  if [ "$phase|$ready" != "$last" ] && [ -n "$phase" ]; then
    printf '  %-14s %s\n' "$phase" "${ready:-}"
    last="$phase|$ready"
  fi
  [ -z "$phase" ] || last_phase="$phase"

  [ "$phase" = "Ready" ] && break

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
  warn "  Timed out after ${TIMEOUT}s in phase '${last_phase:-not started}'."
  detail="$(kubectl -n "$NAMESPACE" get skquadplatform "$PLATFORM_NAME" \
    -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}' 2>/dev/null || true)"
  [ -z "$detail" ] || warn "  The operator reported: ${detail}"
  waiting="$(kubectl -n "$NAMESPACE" get skquadplatform "$PLATFORM_NAME" \
    -o jsonpath='{range .status.components[*]}{.name}={.ready}{"\n"}{end}' 2>/dev/null \
    | sed -n '/=true$/!s/=.*$//p' || true)"
  for component in $waiting; do
    warn ""
    warn "  ${bold}${component}${off}${yellow} is not ready. Its last log lines:"
    kubectl -n "$NAMESPACE" logs "deploy/${PLATFORM_NAME}-${component}" --tail=3 2>/dev/null \
      | sed 's/^/    /' >&2 || true
  done
  warn ""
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
