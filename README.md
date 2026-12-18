# skquad-platform-operator
// TODO(user): Add simple overview of use/purpose

## Description
// TODO(user): An in-depth paragraph about your project and overview of use

## Quick start

```sh
curl -fsSL https://raw.githubusercontent.com/skquad-ai/skquad-platform-operator/main/install.sh | bash
```

That installs the operator, the Squad and Agent CRDs, and a platform, then
waits for it to come up. It needs only `kubectl` and a cluster.

**The default is dev mode, which has no authentication**: every caller that
can reach the API is a platform admin, with no login. It is for trying
skquad on a local cluster, and the script says so before it starts. For
anything reachable by other people:

```sh
curl -fsSL .../install.sh | SKQUAD_AUTH_MODE=oidc \
  SKQUAD_OIDC_ISSUER=https://idp.example.com \
  SKQUAD_OIDC_AUDIENCE=skquad \
  SKQUAD_OIDC_ADMIN_GROUPS=skquad-admins bash
```

Run `install.sh --help` for the rest of the options.

### Which images this installs

The operator's own image comes from this repository, published by the
release workflow. The components it installs -- api-server, llm-gateway,
tool-gateway, web console, embedder, agent runtime, and the skquad
operator that reconciles Squad and Agent resources -- are upstream's
images, pulled from `ghcr.io/rossbrigoli` unless `spec.registry` says
otherwise. This repository neither builds nor publishes those.

## Getting Started

### Prerequisites
- go version v1.24.0+
- docker version 17.03+.
- kubectl version v1.11.3+.
- Access to a Kubernetes v1.11.3+ cluster.

### To Deploy on the cluster
**Build and push your image to the location specified by `IMG`:**

```sh
make docker-build docker-push IMG=<some-registry>/skquad-platform-operator:tag
```

**NOTE:** This image ought to be published in the personal registry you specified.
And it is required to have access to pull the image from the working environment.
Make sure you have the proper permission to the registry if the above commands don’t work.

**Install the CRDs into the cluster:**

```sh
make install
```

**Deploy the Manager to the cluster with the image specified by `IMG`:**

```sh
make deploy IMG=<some-registry>/skquad-platform-operator:tag
```

> **NOTE**: If you encounter RBAC errors, you may need to grant yourself cluster-admin
privileges or be logged in as admin.

**Create instances of your solution**
You can apply the samples (examples) from the config/sample:

```sh
kubectl apply -k config/samples/
```

>**NOTE**: Ensure that the samples has default values to test it out.

### To Uninstall
**Delete the instances (CRs) from the cluster:**

```sh
kubectl delete -k config/samples/
```

**Delete the APIs(CRDs) from the cluster:**

```sh
make uninstall
```

**UnDeploy the controller from the cluster:**

```sh
make undeploy
```

## Project Distribution

Following the options to release and provide this solution to the users.

### By providing a bundle with all YAML files

1. Build the installer for the image built and published in the registry:

```sh
make build-installer IMG=<some-registry>/skquad-platform-operator:tag
```

**NOTE:** The makefile target mentioned above generates an 'install.yaml'
file in the dist directory. This file contains all the resources built
with Kustomize, which are necessary to install this project without its
dependencies.

2. Using the installer

Each release attaches `install.yaml`, with that release's operator image
written into it:

```sh
kubectl apply -f https://github.com/skquad-ai/skquad-platform-operator/releases/latest/download/install.yaml
```

That installs the operator alone. For the operator plus the Squad and
Agent CRDs plus a platform, use `install.sh` -- see Quick start.

### By providing a Helm Chart

1. Build the chart using the optional helm plugin

```sh
operator-sdk edit --plugins=helm/v1-alpha
```

2. See that a chart was generated under 'dist/chart', and users
can obtain this solution from there.

**NOTE:** If you change the project, you need to update the Helm Chart
using the same command above to sync the latest changes. Furthermore,
if you create webhooks, you need to use the above command with
the '--force' flag and manually ensure that any custom configuration
previously added to 'dist/chart/values.yaml' or 'dist/chart/manager/manager.yaml'
is manually re-applied afterwards.

## Contributing
// TODO(user): Add detailed information on how you would like others to contribute to this project

**NOTE:** Run `make help` for more information on all potential `make` targets

More information can be found via the [Kubebuilder Documentation](https://book.kubebuilder.io/introduction.html)

## License

Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.

