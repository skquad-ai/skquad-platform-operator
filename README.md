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
> skquad and this operator are pre-1.0. The default install has **no
> authentication**. Read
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
current phase, how many components are ready, and why a phase failed.

Two operators are involved. The **platform operator** (this repository)
installs the platform. The **skquad operator** (upstream) is one of the things
it installs, and reconciles squads and agents.

## Core concepts

| Concept | Meaning |
| --- | --- |
| **SkquadPlatform** | One skquad install: version, auth mode, database, profile and per-component settings. |
| **Phase** | A step of the install, applied only when its dependencies are ready. |
| **Profile** | The component set: `minimal`, `standard` or `complete`. |
| **Component override** | `spec.components.<name>.enabled` turns one component on or off, whatever the profile says. |

## Profiles

| Component | `minimal` | `standard` (default) | `complete` |
| --- | :---: | :---: | :---: |
| PostgreSQL, API server, LiteLLM gateway, tool gateway | ✓ | ✓ | ✓ |
| Web console, embedder | | ✓ | ✓ |
| Browser service, terminal service, agent egress proxy | | | ✓ |

The scoped Kubernetes MCP server (`k8sMcp`) is off in every profile. Turn it on
only with an explicit scope.

## Getting started

You need:

- **Kubernetes** and **kubectl** with permission to create CRDs and cluster
  roles. The network plugin should enforce NetworkPolicy.
- **A default StorageClass** for PostgreSQL and the agent workspaces.
- **amd64 nodes** for the embedder, which upstream publishes for amd64 only.
  `install.sh` turns it off when it finds none.
- **An LLM provider API key**, added after install, so agents can work.

```sh
curl -fsSL https://raw.githubusercontent.com/skquad-ai/skquad-platform-operator/main/install.sh | bash
```

The script installs the operator, the `Squad` and `Agent` CRDs and a platform
in the `skquad` namespace, then waits for it to be ready. It asks before it
changes anything. **The default is dev mode: no login, and every caller is a
platform admin.** Use it on a local cluster only.

With an identity provider:

```sh
curl -fsSL https://raw.githubusercontent.com/skquad-ai/skquad-platform-operator/main/install.sh |
  SKQUAD_AUTH_MODE=oidc \
  SKQUAD_OIDC_ISSUER=https://idp.example.com \
  SKQUAD_OIDC_AUDIENCE=skquad \
  SKQUAD_OIDC_ADMIN_GROUPS=skquad-admins bash
```

`install.sh --help` lists the other options, such as namespace, version,
registry and profile.

### Open the console

```sh
kubectl -n skquad port-forward svc/skquad-web 8080:80
```

Then visit <http://localhost:8080>.

> [!WARNING]
> **Known limitation in dev mode:** through this port-forward the console's API
> calls return "Not Found", because nothing routes `/api/v1` to the API server
> without an ingress, and the operator creates none.

### Remove it

```sh
kubectl -n skquad delete skquadplatform skquad
```

This removes the platform. The operator, the CRDs, the namespaces and the
database volume stay. Before recreating a platform on a retained volume, read
[#8](https://github.com/skquad-ai/skquad-platform-operator/issues/8). A full
uninstall script is tracked in
[#14](https://github.com/skquad-ai/skquad-platform-operator/issues/14).

## Configuration

A platform that signs people in with OIDC:

```yaml
apiVersion: platform.skquad.ai/v1alpha1
kind: SkquadPlatform
metadata:
  name: skquad
  namespace: skquad
spec:
  version: "0.2"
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

## Development

You need the Go version in [`go.mod`](go.mod), Docker and `make`.

```sh
make test                  # unit and envtest suites
make lint
make run                   # run the operator against your kubeconfig's cluster
make docker-build IMG=<registry>/skquad-platform-operator:tag
make deploy IMG=<registry>/skquad-platform-operator:tag
make test-e2e              # needs Kind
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

- **Do not expose a dev install.** `install.sh` also sets
  `devAuth.allowRemote`, so every pod in the cluster, agent pods included, is a
  platform admin.
- A real deployment needs OIDC, a production PostgreSQL
  (`database.mode: External`), TLS in front of the console, a network plugin
  that enforces NetworkPolicy, and backups.
- The operator holds broad cluster permissions, because it must hold every
  permission it grants to the components it installs.

## Contributing

Contributions are welcome through issues and pull requests. Run `make test` and
`make lint` before opening one.

## License

Apache License 2.0.
