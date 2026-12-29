<div align="center">

  <img src="https://raw.githubusercontent.com/skquad-ai/skquad/main/docs/images/logo/skquad-banner.png" style="width: 50%; height: auto;" alt="skquad">
  <br />
  <div>
    <a href="https://github.com/skquad-ai/skquad-platform-operator/actions/workflows/test.yml">
      <img src="https://github.com/skquad-ai/skquad-platform-operator/actions/workflows/test.yml/badge.svg" alt="Tests">
    </a>
    <a href="https://github.com/skquad-ai/skquad-platform-operator/actions/workflows/release.yml">
      <img src="https://github.com/skquad-ai/skquad-platform-operator/actions/workflows/release.yml/badge.svg" alt="Release">
    </a>
    <img src="https://img.shields.io/badge/License-Apache%202.0-brightgreen.svg?style=flat" alt="License: Apache 2.0">
  </div>
  <br />
</div>

The skquad platform operator installs and runs
[skquad](https://github.com/skquad-ai/skquad) on Kubernetes. You declare a
`SkquadPlatform` resource, and the operator builds the platform from it in
dependency order and keeps it that way. It is the alternative to installing the
upstream Helm chart by hand.

> [!IMPORTANT]
> skquad and this operator are pre-1.0. The default install signs you in with a
> Kubernetes token and answers only a `kubectl port-forward` -- but read
> [Security and production use](#security-and-production-use) before deploying
> anywhere other people or untrusted agents can reach.

## How it works

```text
SkquadPlatform ──► platform operator
                        │
                        ├─ 1. Database        PostgreSQL (bundled or external)
                        ├─ 2. ControlPlane    API server, LiteLLM gateway
                        ├─ 3. ToolPlane       tool gateway, fence canary
                        ├─ 4. Interface       web console, embedder
                        └─ 5. Extras          skquad operator, optional services

Squad and Agent resources ──► skquad operator ──► per-squad namespaces and agent pods
```

Each phase waits for the one it depends on. The resource's status shows the
current phase, how many components are ready, whether the network is isolated,
and why a phase failed.

Two operators are involved. The **platform operator** (this repository)
installs the platform. The **skquad operator** (upstream) is one of the things
it installs, and reconciles squads and agents.

## Core concepts

| Concept | Meaning |
| --- | --- |
| **SkquadPlatform** | One skquad install: version, auth mode, database, profile and per-component settings. |
| **Phase** | A step of the install, applied only when its dependencies are ready. |
| **Auth mode** | How people sign in: `token` (default, a Kubernetes token), `oidc` (an identity provider) or `dev` (no login). |
| **Profile** | The component set: `minimal` or `standard`. |
| **Network isolation** | Whether NetworkPolicy fences agents and tools: `spec.networkPolicy` is `Required` (default), `Auto` or `Disabled`. |
| **Component override** | `spec.components.<name>.enabled` turns one component on or off, whatever the profile says. |

## Profiles

There are two profiles. `minimal` is the smallest platform: the console, agents
and the tool gateway that gives them tools. `standard` is the whole platform,
adding memory search and the quarantined services -- a shared browser and a
terminal service, each in a namespace of its own that default-deny policies
seal off, with an HTTP proxy as the browser's only way out.

Both work best on a CNI that enforces NetworkPolicy, such as Calico or Cilium;
k3s and recent kind and minikube do too. See
[Network isolation](#network-isolation) for what happens on one that does not.

| Component | What it does | `minimal` | `standard` (default) |
| --- | --- | :---: | :---: |
| PostgreSQL | State and memory store (bundled or external) | ✓ | ✓ |
| API server | The control plane | ✓ | ✓ |
| LiteLLM gateway | One door to every LLM provider | ✓ | ✓ |
| Web console | The UI | ✓ | ✓ |
| Tool gateway | MCP tools for agents | ✓ | ✓ |
| Embedder | Vector embeddings for memory search (amd64 only) | | ✓ |
| Browser service | Shared headless browser, quarantined, egress via proxy only | | ✓ |
| Terminal service | SSH sessions via short-lived step-ca certificates, quarantined | | ✓ |
| HTTP proxy | The quarantine's one door to the internet | | with browser or egress |
| Agent egress proxy | Routes agent traffic through that proxy, per-squad host lists | | after the spoof drill |
| Kubernetes MCP server | Read-only cluster and ArgoCD access for agents | | once scoped |

Two of those hold back until you decide something only you can check:

- **Agent egress** identifies each caller by its pod IP, which is only safe
  on a CNI that stops pods from forging source addresses. Upstream's
  `scripts/security-drills/egress_spoof_drill.sh` proves that on a live
  cluster; the operator cannot run it for you. Record the date it passed in
  `spec.components.agentEgress.spoofDrillPassedOn: "2026-12-21"` and the
  standard profile turns egress on. Without that field it stays off, and
  setting `enabled: true` without it is rejected.
- **The Kubernetes MCP server** fails closed when its scope is empty, so it
  installs only once `spec.components.k8sMcp.namespaces` or `.argoCDApps`
  names what agents may touch. Its RBAC is pinned to exactly that list --
  reads in the named namespaces, ArgoCD sync patches on the named apps only:

  ```yaml
  components:
    k8sMcp:
      namespaces: [staging]
      argoCDApps: [demo-app]
  ```

The terminal service can stream session recordings to S3-compatible
storage: set `spec.components.terminalService.recording.endpoint` (and
`namespace`, for the NetworkPolicy), then fill in the credentials Secret
the operator creates empty in the terminal namespace. Unset, sessions are
not recorded. `sshEgressNetworks` lists the CIDRs sessions may SSH into;
empty reaches nothing.

## Getting started

You need:

- **Kubernetes** and **kubectl** with permission to create CRDs and cluster
  roles. The network plugin should enforce
  [NetworkPolicy](#network-isolation).
- **A default StorageClass** for PostgreSQL and the agent workspaces.
- **amd64 nodes** for the embedder, which upstream publishes for amd64 only.
  `install.sh` turns it off when it finds none.
- **An LLM provider API key**, added after install, so agents can work.

```sh
curl -fsSL https://github.com/skquad-ai/skquad-platform-operator/releases/latest/download/install.sh | bash
```

The script installs the operator, the `Squad` and `Agent` CRDs and a platform
in the `skquad` namespace, then waits for it to be ready, and warns if the
platform runs [without network isolation](#network-isolation). It asks before
it changes anything. The default is **token mode**: you sign in to the console
with a Kubernetes token, no identity provider needed. Token mode needs skquad
**0.2.715 or later** (the default, `latest`, is fine).

With an identity provider:

```sh
curl -fsSL https://github.com/skquad-ai/skquad-platform-operator/releases/latest/download/install.sh |
  SKQUAD_AUTH_MODE=oidc \
  SKQUAD_OIDC_ISSUER=https://idp.example.com \
  SKQUAD_OIDC_AUDIENCE=skquad \
  SKQUAD_OIDC_ADMIN_GROUPS=skquad-admins bash
```

`install.sh --help` lists the other options, such as namespace, version,
registry and profile.

Each release carries its own copy of the script, which installs that release
of the operator and the `Squad` and `Agent` CRDs it was tested with. To stay
on one version, name it in the URL:

```sh
curl -fsSL https://github.com/skquad-ai/skquad-platform-operator/releases/download/v0.3.1/install.sh | bash
```

### Network isolation

skquad fences agents, tools, the browser and the terminal with NetworkPolicy,
which only works if the cluster's network plugin enforces it. The tool gateway
tests that all the time, and the operator asks it for the answer.
`spec.networkPolicy` says what to do with it:

| Value | On a cluster that does not enforce NetworkPolicy |
| --- | --- |
| `Required` (default) | The platform waits, and does not become ready until the policies work |
| `Auto` (what `install.sh` sets) | Runs **without isolation**, with a warning |
| `Disabled` | Never creates the policies, on any cluster |

Without isolation the platform still installs, but agents, tools, the browser
and the terminal can reach each other, the database and the rest of the
cluster, so use it for development only. For production, install with
`--network-policy Required`, or set it on the resource:

```yaml
spec:
  networkPolicy: Required
```

`Auto` decides carefully, because it gives up a safeguard. The gateway must
get through to a pod that its policy forbids every time it is asked, for three
minutes. Once the gateway has shown that the policies work, `Auto` never gives
them up, and a platform that an older operator made ready with a tool gateway
counts as proven. When it does decide the policies have no effect:

- The policies stay in place.
- It switches off the two upstream checks that wait for enforcement, the tool
  gateway's fence probe and the agents' `netpol-guard`, because neither could
  ever pass.
- It does not ask again. After you install a plugin that enforces
  NetworkPolicy, set `Required` to turn the checks back on.

To see which one you have:

```sh
kubectl -n skquad get skquadplatform skquad
```

`ISOLATED` is `True` when the policies work, `False` when skquad runs without
isolation, and `Unknown` until the tool gateway has shown either. The
`NetworkPolicyEnforced` condition says why. When it is `False` the operator
also writes a warning event and a log line.

Only the tool gateway can tell. If you switch it off, `ISOLATED` stays
`Unknown`, and on a cluster that does not enforce NetworkPolicy agents do not
start: use `Disabled` there.

### Cluster network ranges

The tool gateway may reach the internet but nothing inside the cluster.
NetworkPolicy can only allow, so the operator writes that as "everywhere
except the cluster's pod and service ranges", taken from
`spec.components.toolGateway.clusterCIDRs`. The defaults, `10.42.0.0/16` and
`10.43.0.0/16`, are k3s's.

`install.sh` looks the ranges up and sets them for you. The field on the
`SkquadPlatform` is where you choose: change it there at any time and the
operator rewrites the policy. If the script cannot find the ranges it says
so and leaves the defaults, and if you apply a `SkquadPlatform` yourself you
set them by hand. With wrong ranges the tool gateway never becomes ready and
the platform reports `Degraded` with reason `ClusterCIDRsMismatch`.

To find them on kubeadm, kind and minikube:

```sh
kubectl cluster-info dump | grep -E 'cluster-cidr|service-cluster-ip-range'
```

On a managed cluster, take them from the cluster's network settings. To set
them at install time, pass them to the script:

```sh
curl -fsSL https://github.com/skquad-ai/skquad-platform-operator/releases/latest/download/install.sh |
  SKQUAD_CLUSTER_CIDRS=10.244.0.0/16,10.96.0.0/12 bash
```

Those are minikube's values. The same setting on the resource:

```yaml
spec:
  components:
    toolGateway:
      clusterCIDRs: ["10.244.0.0/16", "10.96.0.0/12"]
```

### Open the console

```sh
kubectl -n skquad port-forward svc/skquad-web 8080:80
```

Then visit <http://localhost:8080> and sign in with a token:

```sh
kubectl -n skquad create token skquad-admin --audience=skquad-console --duration=8h
```

The install script prints this command, and the sign-in screen shows it too.
In token mode the console forwards `/api/v1` to the API server itself, so this
one port-forward is a complete working install -- no ingress needed.

### Upgrade

Back up the database first, because skquad's migrations only go forward. Then
run the install script again with the options you installed with: what you
leave out goes back to its default. It keeps the cluster network ranges.

The script also keeps `spec.networkPolicy`. Coming from v0.3.1 or earlier,
nothing changes for an existing platform:

- It gets `spec.networkPolicy: Required`, which is how it already behaved.
- A `minimal` platform stays without the tool gateway that new ones get. To
  add it, set `spec.components.toolGateway.enabled: true`, and the
  [cluster network ranges](#cluster-network-ranges) unless the cluster is k3s.

### Remove it

```sh
curl -fsSL https://github.com/skquad-ai/skquad-platform-operator/releases/latest/download/uninstall.sh | bash
```

This removes agents, squads, every platform, the platform namespace with its
database volume, then the operator and the CRDs, in the order the finalizers
need. Pass `--keep-data` to keep each platform namespace: the database volume
and the Secret holding its password survive, and the next install into that
namespace picks both up and keeps the data.

To remove only the platform and keep the operator:

```sh
kubectl -n skquad delete skquadplatform skquad
```

The namespace, the database volume and its password Secret stay, so
recreating the platform finds its data again.

## Configuration

The smallest valid platform -- token sign-in and the standard profile are the
defaults:

```yaml
apiVersion: platform.skquad.ai/v1alpha1
kind: SkquadPlatform
metadata:
  name: skquad
  namespace: skquad
spec:
  version: latest
  database:
    mode: Bundled
```

The same platform signing people in with OIDC:

```yaml
apiVersion: platform.skquad.ai/v1alpha1
kind: SkquadPlatform
metadata:
  name: skquad
  namespace: skquad
spec:
  version: latest
  profile: standard
  authMode: oidc
  oidc:
    issuer: https://idp.example.com
    audience: skquad
    adminGroups:
      - skquad-admins
  database:
    mode: Bundled
```

Every component gets a default memory request and limit (the embedder the
largest, at 2Gi/6Gi, because it holds its model in RAM and peaks near 4.3Gi), so the pods pass
cluster policies that require limits. Set
`spec.components.<name>.resources` to size a component yourself; whatever
you set there wins, and the defaults only fill what you leave open.

See [`config/samples/`](config/samples/) for more, and
[`api/v1alpha1/`](api/v1alpha1/skquadplatform_types.go) for every field.

## Images

The operator's image is built and published from this repository for
linux/amd64 and linux/arm64. The components it installs are upstream's images,
pulled from `ghcr.io/skquad-ai` unless `spec.registry` says otherwise. This
repository neither builds nor publishes those.

Each release attaches an `install.yaml` that installs the operator alone:

```sh
kubectl apply -f https://github.com/skquad-ai/skquad-platform-operator/releases/latest/download/install.yaml
```

You then apply the `Squad` and `Agent` CRDs and a `SkquadPlatform` yourself.
Set its [cluster network ranges](#cluster-network-ranges) unless the cluster is
k3s. It waits for a cluster that enforces NetworkPolicy unless you set
[`spec.networkPolicy`](#network-isolation) to `Auto`.

## Development

You need the Go version in [`go.mod`](go.mod), Docker and `make`.

```sh
make test                  # unit and envtest suites
make lint
make run                   # run the operator against your kubeconfig's cluster
make docker-build IMG=<registry>/skquad-platform-operator:tag
make deploy IMG=<registry>/skquad-platform-operator:tag
make test-e2e              # needs Kind
test/agent/run.py isolated # has an agent answer a message on an installed platform
```

CI also checks that the operator and the upstream chart set the same
`SKQUAD_*` variables: `CHART_DIR=<skquad>/charts/skquad make verify-chart-drift`.
`make help` lists every target.

## Documentation

| Area | Documents |
| --- | --- |
| API | [`SkquadPlatform` types](api/v1alpha1/skquadplatform_types.go), [samples](config/samples/) |
| skquad itself | [Architecture](https://github.com/skquad-ai/skquad/blob/main/docs/ARCHITECTURE.md), [installation](https://github.com/skquad-ai/skquad/blob/main/docs/installation.md), [identity and security](https://github.com/skquad-ai/skquad/blob/main/docs/identity-security.md) |

## Security and production use

- **Token mode's admin is whoever can mint its tokens.** The operator creates
  the ServiceAccount `<name>-admin` with no RBAC; anyone who may run
  `kubectl create token` against it signs in as platform admin. Widen the
  allow list with `tokenAuth.additionalAdmins`, never by granting that
  ServiceAccount anything.
- **Do not expose a dev install** (`--auth-mode dev`): it has no login, and
  `install.sh` also sets `devAuth.allowRemote`, so every pod in the cluster,
  agent pods included, is a platform admin.
- A real deployment needs OIDC, a production PostgreSQL
  (`database.mode: External`), TLS in front of the console, a network plugin
  that enforces NetworkPolicy with `spec.networkPolicy: Required`, and backups.
- **`ISOLATED` `False` means nothing fences the agents.** Do not run untrusted
  agents or share such a cluster.
- The operator holds broad cluster permissions, because it must hold every
  permission it grants to the components it installs.

## Contributing

Contributions are welcome through issues and pull requests. Run `make test` and
`make lint` before opening one.

## License

Apache License 2.0.
