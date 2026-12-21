# Grok Worker Kubernetes Operator

A Kubernetes operator and Helm chart for running self-hosted **Grok Build / Cursor personal ("My Machines") workers** on Kubernetes, with persistent workspaces and **idle-safe rolling updates**.

Each worker is declared as a `GrokWorker` custom resource (`grokworker.io/v1alpha1`). The operator creates and maintains that worker's PersistentVolumeClaim, metrics Service, and single-replica `Recreate` Deployment, and reports the worker's live state in `status`.

## Why use this operator?

Running self-hosted personal workers as plain Helm releases has two common problems:

1. **Disruptive updates.** Changing the worker image or configuration restarts the pod right away, which can kill an active coding or build session.
2. **Fleet sprawl.** Running several named workers (one per project or workload) means duplicating Helm releases and tracking by hand which pods are busy, idle, or crashing.

With one `GrokWorker` resource per worker, both problems go away: updates wait until the worker is idle, and `kubectl get grokworkers` shows every worker's phase in one table.

## How idle-safe rolling updates work

Each worker pod serves Prometheus metrics on its management port (default `:8080/metrics`), including:

- `cursor_self_hosted_worker_connected`
- `cursor_self_hosted_worker_session_active`

On every reconciliation, the operator:

1. Computes a deterministic SHA-256 hash of the desired `PodTemplateSpec` and stores it in the `grokworker.io/template-hash` annotation.
2. Scrapes the running worker pod's `/metrics` endpoint.
3. If the desired template differs from the live Deployment:
   - With `rolloutPolicy: WaitForIdle` (the default), if `sessionActive` is true, the operator **defers** the Deployment patch. It sets `status.pendingUpdate: true` and the condition `UpdatePending=True` (`Reason: WaitingForIdle`), then checks again after `idlePollInterval` (default `15s`).
   - As soon as `sessionActive` is false, or if no worker pod is running, the operator patches the Deployment.
   - With `rolloutPolicy: Immediate`, updates apply right away, even if a session is active.

## Quickstart

### Prerequisites

- A Kubernetes cluster (1.27 or later recommended) and `kubectl` configured for it
- Helm 3
- A personal API key for your self-hosted workers
- A container image for the worker itself (the operator manages workers; it does not include the worker image)

### 1. Install the operator with Helm

```bash
git clone https://github.com/k00p/grok-worker-operator.git
cd grok-worker-operator

helm upgrade --install grok-worker-operator ./charts/grok-worker-operator \
  --namespace grok-worker-system \
  --create-namespace
```

The chart installs the `GrokWorker` CRD from `charts/grok-worker-operator/crds/`. The operator image defaults to `ghcr.io/k00p/grok-worker-operator:0.1.0`.

To limit the operator to one namespace (a Role and RoleBinding instead of a ClusterRole):

```bash
helm upgrade --install grok-worker-operator ./charts/grok-worker-operator \
  --namespace grok-workers \
  --create-namespace \
  --set rbac.namespaced=true
```

### 2. Create the API key Secret

```bash
kubectl create namespace grok-workers   # skip if it already exists
kubectl -n grok-workers create secret generic grok-worker-api-key \
  --from-literal=token="<YOUR_PERSONAL_API_KEY>"
```

### 3. Create a `GrokWorker`

Edit `charts/grok-worker-operator/examples/basic-worker.yaml` so `spec.image.repository` and `spec.image.tag` point at your worker image, then apply it:

```bash
kubectl -n grok-workers apply -f charts/grok-worker-operator/examples/basic-worker.yaml
kubectl -n grok-workers get grokworkers
```

Example output:

```text
NAME           WORKER             PHASE   CONNECTED   SESSION   IMAGE                               AGE
worker-alpha   k8s-worker-alpha   Idle    true        false     ghcr.io/example/grok-worker:1.0.0   4m
```

For several workers spread across nodes, see `charts/grok-worker-operator/examples/ha-multi-worker.yaml`.

## CRD reference (`grokworker.io/v1alpha1`)

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `spec.workerName` | `string` | *(required)* | Name under which the self-hosted worker registers. |
| `spec.workerDir` | `string` | `/work` | Workspace mount path inside the container. |
| `spec.image.repository` | `string` | *(required)* | Worker container image repository. |
| `spec.image.tag` | `string` | `latest` | Worker container image tag. |
| `spec.image.pullPolicy` | `string` | `IfNotPresent` | `Always`, `IfNotPresent`, or `Never`. |
| `spec.imagePullSecrets` | `[]LocalObjectReference` | `[]` | Secrets for private registries. |
| `spec.auth.apiKeySecretRef` | `{name, key}` | `key: token` | Secret mounted at `/var/run/grok-worker/cursor-api-key`. |
| `spec.storage.enabled` | `bool` | `true` | Provision a PVC for `workerDir`. |
| `spec.storage.size` | `string` | `20Gi` | Requested PVC capacity. |
| `spec.storage.storageClassName` | `string` | `""` | Optional StorageClass name. Leave empty to use the cluster default. |
| `spec.storage.retentionPolicy` | `string` | `Retain` | `Retain` keeps the PVC when the `GrokWorker` is deleted. `Delete` removes it with the resource. |
| `spec.rolloutPolicy` | `string` | `WaitForIdle` | `WaitForIdle` or `Immediate`. |
| `spec.metricsPort` | `int32` | `8080` | Port serving `/healthz`, `/readyz`, and `/metrics`. |
| `spec.metricsPath` | `string` | `/metrics` | HTTP path for Prometheus metrics. |
| `spec.idlePollInterval` | `duration` | `15s` | How often the operator rechecks worker metrics while an update is deferred. |
| `spec.spreadAcrossNodes` | `bool` | `false` | Adds preferred pod anti-affinity across managed worker pods. |
| `spec.resources` | `ResourceRequirements` | `{}` | Container CPU and memory requests and limits. |
| `spec.env` / `spec.envFrom` | `[]EnvVar` / `[]EnvFromSource` | `[]` | Extra environment variables for the worker container. |
| `spec.extraVolumes` / `spec.extraVolumeMounts` | `[]Volume` / `[]VolumeMount` | `[]` | Extra volumes and mounts, such as custom CA bundles or git credentials. |
| `spec.nodeSelector` / `spec.tolerations` / `spec.affinity` | standard Kubernetes types | `{}` | Scheduling constraints. |
| `spec.podAnnotations` / `spec.podLabels` | `map[string]string` | `{}` | Extra pod metadata. |
| `spec.serviceAccountName` | `string` | `""` | Optional ServiceAccount for the worker pod. |
| `spec.podSecurityContext` / `spec.securityContext` | standard Kubernetes types | non-root defaults | Security context overrides. |

### Status fields and conditions

- `status.phase`: `Pending`, `Idle`, `Busy`, `Updating`, or `Degraded` (for example `CrashLoopBackOff` or `ImagePullBackOff`).
- `status.connected`, `status.sessionActive`, `status.ready`, `status.pendingUpdate`.
- `status.currentImage`, `status.desiredImage`, `status.observedGeneration`, `status.lastTransitionTime`.
- `status.conditions`: `Ready`, `Connected`, `SessionActive`, `UpdatePending`.

## Helm chart values

Common values in `charts/grok-worker-operator/values.yaml`:

| Value | Default | Description |
| --- | --- | --- |
| `image.repository` | `ghcr.io/k00p/grok-worker-operator` | Operator image repository. |
| `image.tag` | `0.1.0` | Operator image tag. Empty uses the chart `appVersion`. |
| `rbac.namespaced` | `false` | `true` installs namespace-scoped RBAC and watches only the release namespace. |
| `leaderElection.enabled` | `false` | Enable leader election (useful with more than one replica). |
| `metrics.enabled` / `metrics.port` | `true` / `8080` | Expose the operator's own Prometheus metrics Service. |
| `healthProbe.port` | `8081` | Port for `/healthz` and `/readyz`. |
| `scrapeTimeout` | `5s` | Timeout for scraping worker `/metrics`. |

## Development and testing

```bash
go vet ./...
go test -v -race ./...
docker build -t grok-worker-operator:dev .
```

Lint and render the Helm chart:

```bash
helm lint charts/grok-worker-operator
helm template grok-worker-operator charts/grok-worker-operator
helm template grok-worker-operator charts/grok-worker-operator --set rbac.namespaced=true
```

## OLM and OperatorHub readiness

The operator follows standard `controller-runtime` and Kubebuilder conventions, so it can be packaged for the Operator Lifecycle Manager:

- A single static, non-root distroless binary (`Dockerfile`).
- Standard `/healthz`, `/readyz`, and Prometheus `/metrics` endpoints.
- Cluster-scoped and namespace-scoped (`--namespace` or `WATCH_NAMESPACE`) install modes, plus optional leader election (`--leader-elect`).
- A versioned CRD (`grokworker.io/v1alpha1`) with OpenAPI v3 validation, a status subresource, and printer columns, ready for OLM bundle packaging (`operator-sdk generate bundle`).

An OLM bundle is not included yet.

## License

Apache-2.0. See [LICENSE](LICENSE).
