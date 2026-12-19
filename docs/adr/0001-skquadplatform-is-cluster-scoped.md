# 1. SkquadPlatform is cluster-scoped

Status: accepted, 2026-12-19. Closes #1.

## Context

A platform needs cluster-scoped objects (ClusterRoles and
ClusterRoleBindings) as well as namespaced ones. A namespaced object cannot
own a cluster-scoped one, so while `SkquadPlatform` was namespaced, garbage
collection could not reach that RBAC and a finalizer had to remove it.

## Decision

`SkquadPlatform` is cluster-scoped. `spec.namespace` names the namespace its
components are installed into. It is required, must already exist, and cannot
be changed: moving would strand the database volume and its credentials.

## Consequences

- Installing a platform needs cluster-level permission to create the
  resource. A namespace admin can no longer do it.
- Platform names are unique across the cluster.
- Namespaced children are still owned by the platform and are removed with it.
  The Postgres credentials Secret and volume are still left behind on purpose.
- Secrets the spec refers to are read from `spec.namespace`.
- The finalizer for cluster-scoped RBAC is kept. Owner references could now
  replace it; that is a separate change.

## Upgrading from v0.1.0

This is a breaking change. Kubernetes does not allow a CRD's scope to change,
so the old CRD has to be removed first. Removing it deletes every
`SkquadPlatform`; the database volume and credentials Secret survive.

1. With the v0.1.0 operator still running, save and then delete each
   platform, so that its finalizer removes the cluster-scoped RBAC:
   `kubectl get skquadplatform -A -o yaml > platforms.yaml`, then
   `kubectl -n <namespace> delete skquadplatform <name>`.
2. `kubectl delete crd skquadplatforms.platform.skquad.ai`
3. Install the new release.
4. Recreate each platform with the same name, with `metadata.namespace`
   moved to `spec.namespace`. Keeping the name and namespace reuses the
   database volume.
