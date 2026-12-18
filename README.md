<div align="center">
  <img src="docs/assets/evroc-logo.png" alt="evroc" width="300"/>
</div>

# Cluster API Provider for evroc

[![License](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](https://opensource.org/licenses/Apache-2.0)
[![golangci-lint](https://img.shields.io/github/actions/workflow/status/evroc-oss/cluster-api-provider-evroc/ci.yml?branch=main&label=golangci-lint&logo=go)](https://github.com/evroc-oss/cluster-api-provider-evroc/actions/workflows/ci.yml)

This repository provides the evroc infrastructure provider for Kubernetes Cluster API (CAPI).

The provider reconciles:

- `EvrocCluster` - infrastructure cluster resources
- `EvrocMachine` - compute machine resources
- `EvrocMachineTemplate` - machine templates for MachineDeployments
- `EvrocClusterTemplate` - cluster templates for ClusterClass (advanced)

It manages evroc cloud primitives such as virtual machines, disks, public IPs, security groups, and placement groups.

## Table of Contents

- [Quick Start](#quick-start)
  - [Prerequisites](#prerequisites)
  - [1) Create a management cluster](#1-create-a-management-cluster)
  - [2) Install cert-manager](#2-install-cert-manager)
  - [3) Install clusterctl](#3-install-clusterctl)
  - [4) Configure clusterctl for evroc provider](#4-configure-clusterctl-for-evroc-provider)
  - [5) Initialize Cluster API with evroc provider](#5-initialize-cluster-api-with-evroc-provider)
  - [6) Create a service account](#6-create-a-service-account)
  - [7) Create evroc credentials secret](#7-create-evroc-credentials-secret)
  - [7b) Target a private cloud deployment (optional)](#7b-target-a-private-cloud-deployment-optional)
  - [8) Create your first workload cluster](#8-create-your-first-workload-cluster)
  - [9) Monitor cluster creation](#9-monitor-cluster-creation)
  - [10) Access the workload cluster](#10-access-the-workload-cluster)
  - [Topology Labels](#topology-labels)
- [Alternative: Helm-Based Installation](#alternative-helm-based-installation)
  - [Rancher with Turtles](#rancher-with-turtles)
  - [RKE2 Flavor](#rke2-flavor)
- [Advanced: ClusterClass](#advanced-clusterclass)
  - [When to Use ClusterClass](#when-to-use-clusterclass)
  - [Example](#example)
- [Common Operations](#common-operations)
  - [Scale Workers](#scale-workers)
  - [Scale Control Plane](#scale-control-plane)
  - [Update Security Groups](#update-security-groups)
  - [Customize node bootstrap](#customize-node-bootstrap)
  - [Access Nodes (SSH)](#access-nodes-ssh)
  - [Use a Custom Disk Image](#use-a-custom-disk-image)
  - [Upgrade the evroc Provider](#upgrade-the-evroc-provider)
  - [Upgrade Kubernetes Version](#upgrade-kubernetes-version)
  - [Delete a Workload Cluster](#delete-a-workload-cluster)
  - [Uninstall the Provider](#uninstall-the-provider)
- [Troubleshooting](#troubleshooting)
  - [Check Provider Logs](#check-provider-logs)
  - [Check Machine Status](#check-machine-status)
  - [Common Issues](#common-issues)
- [Metrics and Observability](#metrics-and-observability)
  - [Exposed evroc SDK Metrics](#exposed-evroc-sdk-metrics)
  - [Configuration](#configuration)
- [Repository Layout](#repository-layout)
- [Core Capabilities](#core-capabilities)
- [Custom Labels](#custom-labels)
  - [Cluster-Level Labels](#cluster-level-labels)
  - [Machine-Level Labels](#machine-level-labels)
  - [Automatic Ownership Labels](#automatic-ownership-labels)
  - [Cluster Ownership ID](#cluster-ownership-id)
- [Build and Test](#build-and-test)
  - [Run Local Code on k3d](#run-local-code-on-k3d)
  - [Service Account Setup for E2E Tests](#service-account-setup-for-e2e-tests)
- [Documentation](#documentation)
- [Security](#security)
  - [Bootstrap Data Exposure](#bootstrap-data-exposure)
  - [Image Signing and Verification](#image-signing-and-verification)
  - [Software Bill of Materials (SBOM)](#software-bill-of-materials-sbom)
  - [SLSA Provenance](#slsa-provenance)
  - [Helm Chart Signing](#helm-chart-signing)
- [Support and Contributions](#support-and-contributions)
- [License](#license)

## Quick Start

### Prerequisites

- Docker running locally
- `kubectl` and `kind` installed
- evroc service account (either existing, or created in step 6)

The release is validated with the following stack:

| Component | Version |
|-----------|---------|
| Kubernetes management and kubeadm workload clusters | 1.35.8 |
| RKE2 workload clusters | 1.35.8+rke2r1 |
| Standalone CAPI core and kubeadm providers | 1.12.11 |
| CAPRKE2 | 0.24.4 |
| Rancher Community and Rancher Prime | 2.15.1 |

### 1) Create a management cluster

```bash
kind create cluster --name capi-mgmt \
  --image kindest/node:v1.35.8
kubectl cluster-info
```

### 2) Install cert-manager

The provider uses admission webhooks for validation and defaulting, which require TLS certificates managed by cert-manager:

```bash
kubectl apply -f https://github.com/cert-manager/cert-manager/releases/latest/download/cert-manager.yaml

# Wait for cert-manager to be ready
kubectl wait --for=condition=Available deployment/cert-manager -n cert-manager --timeout=120s
kubectl wait --for=condition=Available deployment/cert-manager-webhook -n cert-manager --timeout=120s
```

### 3) Install clusterctl

This provider targets Cluster API **v1beta2**. For Kubernetes 1.35.5 and newer,
use clusterctl and CAPI core/kubeadm providers **v1.12.8 or newer**; this guide
pins the tested v1.12.11 release.

```bash
# Download clusterctl v1.12.11
curl -L https://github.com/kubernetes-sigs/cluster-api/releases/download/v1.12.11/clusterctl-linux-amd64 \
  -o ~/.local/bin/clusterctl
chmod +x ~/.local/bin/clusterctl

clusterctl version
```

> **macOS:** Replace `linux-amd64` with `darwin-amd64` (or `darwin-arm64` for Apple Silicon).

### 4) Configure clusterctl for evroc provider

```bash
mkdir -p ~/.cluster-api

cat > ~/.cluster-api/clusterctl.yaml <<EOF
providers:
  - name: evroc
    type: InfrastructureProvider
    url: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/latest/infrastructure-components.yaml
EOF
```

### 5) Initialize Cluster API with evroc provider

```bash
# Installs the tested CAPI core, kubeadm bootstrap/control-plane, and evroc provider
clusterctl init \
  --core cluster-api:v1.12.11 \
  --bootstrap kubeadm:v1.12.11 \
  --control-plane kubeadm:v1.12.11 \
  --infrastructure evroc
```

Verify:

```bash
kubectl get deployments -n capi-evroc-system
# Expected: cluster-api-provider-evroc-controller-manager

kubectl get crd | grep evroc
# Expected CRDs:
#   evrocclusters.infrastructure.cluster.x-k8s.io
#   evrocmachines.infrastructure.cluster.x-k8s.io
#   evrocclustertemplates.infrastructure.cluster.x-k8s.io
#   evrocmachinetemplates.infrastructure.cluster.x-k8s.io
```

### 6) Create a service account

The provider uses project-scoped service accounts. Role bindings grant an
account permissions within its project; they do not make the account global.
Select the target project first, then create the service account and credential
using the evroc CLI:

```bash
# The service account and workload cluster must use the same project.
export EVROC_PROJECT="$(evroc config current-project)"

# Create the service account
evroc iam serviceaccount create my-capi-sa

# Create a credential (save the private key — it is only shown once)
evroc iam serviceaccount credential create my-key --service-account my-capi-sa
```

Assign the required roles:

```bash
SA_PRINCIPAL="/iam/projects/${EVROC_PROJECT}/serviceAccounts/my-capi-sa"

evroc iam rolebinding assign --principal "$SA_PRINCIPAL" --role /iam/roles/computeOperator
evroc iam rolebinding assign --principal "$SA_PRINCIPAL" --role /iam/roles/networkingOperator
evroc iam rolebinding assign --principal "$SA_PRINCIPAL" --role /iam/roles/loadBalancerOperator
```

### 7) Create evroc credentials secret

Create a secret with the service account credentials. Each `EvrocCluster` references its credentials via `spec.credentialsRef`:

```bash
kubectl create secret generic evroc-credentials -n default \
  --from-literal=serviceAccountID=my-capi-sa \
  --from-literal=serviceAccountSecret="<base64-encoded-jwk-private-key>" \
  --from-literal=organization="<your-organization-id>"   # optional
```

> **Important:** `serviceAccountID` is the plain service-account name
> (e.g. `my-capi-sa`) — do **not** append the project ID. The SDK derives the
> OAuth client ID as `<serviceAccountID>_<project>` automatically, using the
> project from the `EvrocCluster` spec. The `serviceAccountSecret` value is the
> base64 JWK exactly as printed by
> `evroc iam serviceaccount credential create` — paste it verbatim; do not
> decode or re-encode it, and make sure no trailing newline is introduced.
>
> The pre-v0.2.1 `config.yaml` Secret format has been **removed**. Secrets
> containing only a `config.yaml` key are rejected with a migration hint.

> **Note:** The secret contains only authentication material. Project and region
> come from the `EvrocCluster` spec (`spec.project` / `spec.region`), which is
> the single source of truth for where resources are created.
>
> For `clusterctl move`, the controller creates an owned copy in the
> `EvrocCluster` namespace. The user-managed source Secret is never owned or
> deleted by the controller. The source Secret must be in the same namespace as
> the `EvrocCluster`.

For multi-tenant environments, create separate secrets per tenant and reference them in each `EvrocCluster`:

```yaml
spec:
  credentialsRef:
    name: tenant-a-evroc-creds
```

Every `EvrocCluster` must name its credentials — there is no controller-level
fallback. All cluster templates include `credentialsRef`; `EVROC_CREDENTIALS_SECRET`
is required and `clusterctl` errors if it is unset:

```bash
export EVROC_CREDENTIALS_SECRET="evroc-credentials"
```

### 7b) Target a private cloud deployment (optional)

By default clusters talk to the public evroc cloud. To target a private
deployment — or a non-production environment such as staging — set
`spec.endpoints` on the `EvrocCluster`:

```yaml
spec:
  endpoints:
    apiBaseURL: https://api.example.com
    issuerURL: https://authn.example.com/realms/evroc-customer
```

These are the same `apiURL` and `issuerURL` values as the profile for that
deployment in the evroc CLI config (`~/.evroc/config.yaml`), so they can be
copied across directly. The OAuth2 token endpoint is derived from `issuerURL`
by appending `/protocol/openid-connect/token`, matching what the evroc SDK does
when it loads that config.

Each field is independently optional; omitting one keeps the public evroc cloud
default for that field. Omit the whole block for the public cloud.

- `apiBaseURL` — base URL for the evroc APIs (`apiURL` in the CLI config).
- `issuerURL` — the OIDC issuer (Keycloak realm) URL, **not** the token
  endpoint. A value ending in `/protocol/openid-connect/token` is rejected.
- `clientID` — only needed if the deployment's identity provider does not
  register clients as `<serviceAccountID>_<project>` (see step 7). Leave unset
  otherwise.

Both URLs must use `https` and are validated at apply time. All three fields are
**immutable once set**: repointing a running cluster at a different deployment
would make the controller look for infrastructure that does not exist there.
Changing endpoints means recreating the cluster.

> **Important:** the credentials in `credentialsRef` must be valid against
> whichever endpoints are configured here. Nothing validates that pairing — a
> mismatch surfaces as an authentication failure when the controller first
> contacts the API, not at apply time. Keep per-environment service accounts in
> separate secrets.

### 8) Create your first workload cluster

**Option A: Using `clusterctl generate cluster` (recommended)**

`clusterctl` handles variable substitution natively. It applies `${VAR:=default}`
defaults **only for variables it has no value for**; any variable it knows about
(including ones you export as empty) is substituted as-is, so the `:=default` is
skipped. Replica counts in particular have no working default — see the note
under **Available flavors** below and always pass `--control-plane-machine-count`
/ `--worker-machine-count`.

```bash
export CLUSTER_NAME="my-cluster"
export EVROC_PROJECT="$(evroc config current-project)"
export EVROC_CREDENTIALS_SECRET="evroc-credentials"
export EVROC_REGION="se-sto"
export KUBERNETES_VERSION="v1.35.8"
export EVROC_ALLOWED_CIDR="192.0.2.10/32" # CIDR allowed to access SSH (22) and the Kubernetes API (6443)
export EVROC_SSH_KEY="your-ssh-public-key"  # may be empty (""), but MUST be exported — clusterctl errors on unset variables even when the template declares a default

clusterctl generate cluster "${CLUSTER_NAME}" \
  --infrastructure evroc \
  --flavor minimal \
  --kubernetes-version "${KUBERNETES_VERSION}" \
  | kubectl apply -f -
```

**Option B: Using `envsubst` directly**

> **Important:** `envsubst` does **not** support the `${VAR:=default}` bash syntax used in templates. You must either export all variables or strip the defaults first:

```bash
# Export required variables (defaults won't be substituted by envsubst)
export CLUSTER_NAME="my-cluster"
export EVROC_PROJECT="$(evroc config current-project)"
export EVROC_CREDENTIALS_SECRET="evroc-credentials"
export EVROC_REGION="se-sto"
export KUBERNETES_VERSION="v1.35.8"
export EVROC_ALLOWED_CIDR="192.0.2.10/32" # CIDR allowed to access SSH (22) and the Kubernetes API (6443)
export NAMESPACE="default"
export EVROC_AVAILABILITY_ZONE="a"
export EVROC_IMAGE="ubuntu.24-04.1"
export EVROC_SSH_KEY=""  # set to your SSH public key, or leave empty

# Strip :=default syntax then substitute
sed -E 's/\$\{([A-Z_]+):=[^}]*\}/${\1}/g' templates/cluster-template-minimal.yaml \
  | envsubst | kubectl apply -f -
```

**Available flavors:**
- `minimal` - 1 control plane, 1 worker, Calico CNI pre-installed (dev/test)
- `default` - multi-zone, Cilium CNI (eBPF) via `postKubeadmCommands` (production; select it by omitting `--flavor`)
- `prebuilt` - multi-zone kubeadm with Cilium, using your existing custom image; skips package installation (see [image prerequisites and baking example](examples/custom-images/README.md))
- `calico` - same topology as `default`, with Calico CNI instead of Cilium (opt-in)
- `dualstack` - single-zone IPv4/IPv6 cluster with Calico CNI
- `ha-lb` - multi-zone control plane behind an L4 load balancer, Calico CNI (high availability)
- `rke2` - RKE2 (SUSE enterprise-hardened Kubernetes) with Canal CNI
- `private` (**experimental**) - 1 control plane reachable only on a private IP (no load balancer), Calico CNI. The endpoint is a hostname (`EVROC_CONTROL_PLANE_ENDPOINT_HOST`) resolved via `/etc/hosts`; the management cluster must run in the VPC and resolve that name. See the template header for prerequisites and limitations.

> **Replica counts:** the `default`, `prebuilt`, `ha-lb`, and `rke2` templates leave
> `spec.replicas` bound to `${CONTROL_PLANE_MACHINE_COUNT}` /
> `${WORKER_MACHINE_COUNT}` **without a substituted default** — `clusterctl`
> renders an unset count as empty, which yields 1 control plane / 0 workers, not
> 3 / 3. Always pass the counts explicitly (they must be odd for the control
> plane):
>
> ```bash
> clusterctl generate cluster "${CLUSTER_NAME}" \
>   --infrastructure evroc \
>   --kubernetes-version "${KUBERNETES_VERSION}" \
>   --control-plane-machine-count 3 \
>   --worker-machine-count 3 \
>   | kubectl apply -f -
> ```

#### Internal control plane load balancer

Set `scheme: Internal` at creation to use a private API endpoint. The default
is `External`. Omit `existingPublicIPID` for internal load balancers.

```yaml
spec:
  failureDomains: [a, b]
  network:
    vpcRef: my-vpc
    subnetRefs: {a: my-subnet-a, b: my-subnet-b}
  controlPlaneConfig:
    loadBalancer:
      scheme: Internal
```

- The load balancer covers the zones in `failureDomains`. They are fixed at
  creation, so include every zone that will have nodes.
- The management cluster must run in the same VPC, in one of those zones.
- Control plane security groups must allow TCP 6443 from the subnets in
  `subnetRefs`. The load balancer connects to the nodes from these subnets.
- The endpoint is the load balancer's address in the first zone alphabetically,
  and never changes. Clients in every covered zone can use it. It does not fail
  over to another zone's address.

By default, the load balancer takes its addresses from `subnetRefs`. To use
separate subnets, set one per failure domain in the same VPC. To use an IPv6
endpoint, set `frontendIPFamily`. It defaults to IPv4 unless the cluster is
IPv6-only. Neither setting can be changed later.

```yaml
      frontendNetwork: {a: vip-a, b: vip-b}
      frontendIPFamily: IPv6
```

For an IPv6-only frontend, use IPv6-only subnets in every zone. IPv6-only
clusters also need IPv6 pod and service CIDRs and IPv6 security group rules.

See [templates/](./templates/) for all flavor variables and defaults.

### 9) Monitor cluster creation

```bash
# Show aggregate cluster status
kubectl get cluster,kubeadmcontrolplane,machinedeployment

# Watch machines progress through provisioning
kubectl get machines -w

# Watch evroc-specific resources
kubectl get evroccluster,evrocmachine -A

# Detailed cluster description
clusterctl describe cluster "${CLUSTER_NAME}"
```

Typical provisioning takes 5-10 minutes. Machines progress through phases:
`Pending` → `Provisioning` → `Running`

The control plane machine provisions first. Workers start provisioning once the control plane API endpoint is available.

### 10) Access the workload cluster

```bash
clusterctl get kubeconfig "${CLUSTER_NAME}" > "${CLUSTER_NAME}.kubeconfig"
kubectl --kubeconfig="${CLUSTER_NAME}.kubeconfig" get nodes
```

**CNI note:** The `minimal`, `calico`, and `ha-lb` flavors install Calico automatically via `postKubeadmCommands`. The `default` and `prebuilt` flavors install Cilium the same way. The `rke2` flavor includes Canal CNI. You only need to install a CNI manually if you are using a custom template without CNI.

```bash
# Only needed for custom templates without built-in CNI:
export CALICO_VERSION="v3.32.2"
kubectl --kubeconfig="${CLUSTER_NAME}.kubeconfig" apply -f \
  "https://raw.githubusercontent.com/projectcalico/calico/${CALICO_VERSION}/manifests/calico.yaml"

# Wait for nodes Ready
kubectl --kubeconfig="${CLUSTER_NAME}.kubeconfig" wait \
  --for=condition=Ready nodes --all --timeout=5m
```

### Topology Labels

The **single-zone** template (`minimal`) sets both `topology.kubernetes.io/region` and `topology.kubernetes.io/zone` labels on nodes at bootstrap time from `EVROC_REGION` and `EVROC_AVAILABILITY_ZONE`.

The **multi-zone** templates (`default`, `ha-lb`, `rke2`) set only the `topology.kubernetes.io/region` label. Zone labels require either per-zone MachineDeployments (each with its own bootstrap config specifying the zone) or a Cloud Controller Manager (CCM). These templates include a note that nodes will **not** have zone labels until a CCM is available.

These labels are required by the [evroc CSI driver](https://github.com/evroc-oss/evroc-csi-driver) for topology-aware volume placement. If you need per-zone volume placement with a multi-zone template, create separate MachineDeployments per zone:

```yaml
# Example: per-zone worker MachineDeployment for zone "a"
apiVersion: bootstrap.cluster.x-k8s.io/v1beta2
kind: KubeadmConfigTemplate
metadata:
  name: ${CLUSTER_NAME}-workers-zone-a
spec:
  template:
    spec:
      joinConfiguration:
        nodeRegistration:
          kubeletExtraArgs:
          - name: node-labels
            value: "topology.kubernetes.io/region=${EVROC_REGION},topology.kubernetes.io/zone=a"
```

For **RKE2**, topology labels are set via `agentConfig.nodeLabels` in `RKE2ControlPlane` and `RKE2ConfigTemplate`.

Verify labels are set on workload cluster nodes:

```bash
kubectl --kubeconfig="${CLUSTER_NAME}.kubeconfig" get nodes \
  -o custom-columns='NAME:.metadata.name,REGION:.metadata.labels.topology\.kubernetes\.io/region,ZONE:.metadata.labels.topology\.kubernetes\.io/zone'
```

---

## Alternative: Helm-Based Installation

If you prefer Helm over `clusterctl init`, you can install the provider directly:

```bash
helm install evroc-provider \
  oci://ghcr.io/evroc-oss/charts/cluster-api-provider-evroc \
  -n capi-evroc-system \
  --wait
```

This requires that CAPI core components are already installed (e.g., via
`clusterctl init` without `--infrastructure`, or via Rancher 2.15).

### Rancher with Turtles

Rancher 2.15 bundles Turtles and installs CAPI core components automatically.
Do not install a separate Turtles chart. Rancher Community and Rancher Prime
use the same provider flow after Rancher is running, but have different chart
and image sources.

For Rancher Community:

```bash
helm repo add rancher-latest https://releases.rancher.com/server-charts/latest
helm upgrade --install rancher rancher-latest/rancher \
  --version 2.15.1 \
  --namespace cattle-system --create-namespace \
  --set hostname="rancher.example.com" \
  --set replicas=1 --set bootstrapPassword='<strong-password>' \
  --set ingress.tls.source=rancher --wait --timeout=10m
```

For Rancher Prime, obtain the registry username and password from the
[SUSE Customer Center](https://scc.suse.com/) under the subscribed
organization's **Settings → Organization Credentials**. Create the pull secret
before installing the Prime chart:

```bash
export RANCHER_PRIME_REGISTRY_USERNAME='<SCC organization username>'
export RANCHER_PRIME_REGISTRY_PASSWORD='<SCC organization password>'

kubectl create namespace cattle-system
kubectl create secret docker-registry rancher-prime-registry \
  --namespace cattle-system \
  --docker-server=registry.rancher.com \
  --docker-username="$RANCHER_PRIME_REGISTRY_USERNAME" \
  --docker-password="$RANCHER_PRIME_REGISTRY_PASSWORD"
unset RANCHER_PRIME_REGISTRY_USERNAME RANCHER_PRIME_REGISTRY_PASSWORD

helm repo add rancher-prime https://charts.rancher.com/server-charts/prime
helm upgrade --install rancher rancher-prime/rancher \
  --version 2.15.1 \
  --namespace cattle-system --create-namespace \
  --set hostname="rancher.example.com" \
  --set replicas=1 --set bootstrapPassword='<strong-password>' \
  --set ingress.tls.source=rancher \
  --set-string 'imagePullSecrets[0].name=rancher-prime-registry' \
  --set systemRegistryInheritsPullSecrets=true \
  --wait --timeout=10m
```

Then install the evroc provider using the Helm command above. The Prime pull
secret is only for images from `registry.rancher.com`; evroc credentials remain
per workload cluster as described in step 7.

### RKE2 Flavor

The `rke2` flavor requires the [CAPRKE2](https://github.com/rancher/cluster-api-provider-rke2) bootstrap and control plane providers:

```bash
clusterctl init --infrastructure evroc \
  --bootstrap rke2:v0.24.4 \
  --control-plane rke2:v0.24.4

clusterctl generate cluster rke2-prod \
  --infrastructure evroc \
  --flavor rke2 \
  --kubernetes-version v1.35.8+rke2r1 \
  | kubectl apply -f -
```

RKE2's embedded CCM sets `rke2://` node providerIDs, which the evroc provider cannot overwrite. Either keep
`disableComponents.kubernetesComponents: [cloudController]` as the template does, or, when RKE2's CCM must stay
enabled (Rancher-provisioned clusters), annotate the `EvrocCluster` with
`infrastructure.cluster.x-k8s.io/external-cloud-provider: "true"` so the provider adopts the CCM's providerIDs
(see `examples/rke2-rancher-ccm-cluster.yaml`).

---

## Advanced: ClusterClass

**ClusterClass** is an advanced CAPI feature that provides reusable cluster blueprints. Instead of creating full cluster manifests each time, you define a ClusterClass once and reference it from lightweight Cluster resources.

### When to Use ClusterClass

**Use ClusterClass if:**
- Managing 10+ clusters with similar configurations
- Multi-tenancy scenarios (same blueprint, different clusters)
- Centralized version upgrade management
- Platform teams automating cluster deployments

**Use regular flavors if:**
- Single cluster deployments
- Highly customized unique clusters
- Getting started with CAPI

### Example

See [`examples/clusterclass-example.yaml`](./examples/clusterclass-example.yaml) for a complete working example.

```bash
# 1. Apply the ClusterClass definition
envsubst < examples/clusterclass-example.yaml | kubectl apply -f -

# 2. Create clusters using just 15 lines
cat <<EOF | kubectl apply -f -
apiVersion: cluster.x-k8s.io/v1beta2
kind: Cluster
metadata:
  name: my-cluster
  namespace: default
spec:
  topology:
    class: evroc-basic
    version: v1.35.8
    controlPlane:
      replicas: 3
    workers:
      machineDeployments:
      - class: default-worker
        name: workers
        replicas: 3
EOF
```

The ClusterClass handles all the infrastructure templates, bootstrap configurations, and machine definitions automatically. This approach is far more concise than the 200+ line traditional cluster manifests.

**Prerequisites:**
- CAPI core v1.2+ (topology feature; satisfied by the v1.12.8+ requirement)
- Bootstrap/control-plane providers:
  - Kubeadm (for standard Kubernetes) - installed via `clusterctl init`
  - RKE2 (for SUSE enterprise Kubernetes) - only if using RKE2 flavor

---

## Common Operations

### Scale Workers

```bash
kubectl edit machinedeployment ${CLUSTER_NAME}-md-0
# Change spec.replicas
```

### Scale Control Plane

```bash
kubectl edit kubeadmcontrolplane ${CLUSTER_NAME}-control-plane
# Change spec.replicas (must be odd: 3, 5, 7)
```

### Update Security Groups

```bash
kubectl edit evroccluster ${CLUSTER_NAME}
# Edit spec.securityGroups.common.inlineSecurityGroups[*].rules
# Changes apply automatically to all existing VMs with inheritFromCluster enabled
```

### Customize node bootstrap

For kubeadm flavors (including `private`), choose where to configure each change
based on when it needs to take effect:

| Customization | Where to put it |
| --- | --- |
| SSH access | `EvrocMachineTemplate.spec.template.spec.sshKey` or `sshKeys`, for each node role |
| Additional cloud-config files and commands | `EvrocMachineTemplate.spec.template.spec.userData`, starting with `#cloud-config` |
| Files needed by bootstrap | `KubeadmControlPlane.spec.kubeadmConfigSpec.files` for the control plane; `KubeadmConfigTemplate.spec.template.spec.files` for workers |
| Commands that must finish before kubeadm | `preKubeadmCommands` alongside the `files` fields above |
| Commands that should run after kubeadm | `postKubeadmCommands` in those same bootstrap configurations |

For example, add this to each relevant **EvrocMachineTemplate**, alongside its
existing `image`, `computeProfile`, and other machine settings:

```yaml
spec:
  template:
    spec:
      userData: |
        #cloud-config
        write_files:
          - path: /etc/node-customization.conf
            permissions: '0644'
            content: |
              example-setting=true
        runcmd:
          - [logger, "Node customization applied"]
```

From v0.8.1, the provider preserves CAPI's bootstrap configuration and appends
custom cloud-config lists, including `write_files` and `runcmd`. Jinja bootstrap
templates are rendered by cloud-init on the VM. Custom `runcmd` entries run after
the bootstrap configuration's existing commands; use `preKubeadmCommands` for
networking or other prerequisites needed **before** kubeadm can initialize or
join the cluster. Existing bootstrap scalar settings take precedence unless
explicit cloud-init merge settings override them.

For a command needed before kubeadm, edit the generated manifest at these paths:

```yaml
# KubeadmControlPlane: control-plane nodes
spec:
  kubeadmConfigSpec:
    preKubeadmCommands:
      - logger "Preparing control-plane node"
      # Keep all existing template commands after this entry.
```

```yaml
# KubeadmConfigTemplate: worker nodes
spec:
  template:
    spec:
      preKubeadmCommands:
        - logger "Preparing worker node"
        # Keep all existing template commands after this entry.
```

These are excerpts to merge into the generated resources, not standalone
manifests. Preserve existing `files` and command lists, including the private
flavor's endpoint mapping and Kubernetes installation commands. Do not configure
the same file or command in both `userData` and the bootstrap configuration.
Template edits apply to newly created machines; they do not rewrite bootstrap
Secrets already generated for existing machines.

### Access Nodes (SSH)

By default, VMs created by the provider do not have a public IPv4 address — only the cluster's load balancer does. Nodes can still be reached over SSH as the `evroc-user` user, using the key from `EVROC_SSH_KEY` (port 22 is open to your `EVROC_ALLOWED_CIDR`):

- **Jump host:** SSH to the node's private IPv4 address from any host with network access to the cluster's VPC.
- **IPv6:** VMs get an IPv6 address when the cluster network includes IPv6 (`network.stackType` defaults to `dual-stack`); the `dualstack` flavor opens SSH to `EVROC_ALLOWED_CIDR_V6`, other flavors need an IPv6 SSH rule added to the security groups first.
- **Per-node public IP (opt-in):** set `networkingConfig.publicIP.enabled: true` on an `EvrocMachineTemplate` to have the provider create a public IP named `<machine-name>-public-ip` for each machine; it is deleted with the machine.

Retrieve node addresses from the `EvrocMachine` resources: `kubectl get evrocmachines -o wide`. In `status.addresses`, `InternalIP` is the private IPv4 (and the node's IPv6 when present); `ExternalIP` is the public IPv4, when one is configured.

### Use a Custom Disk Image

Disk images accept stock names or full references.

Register the image in the cluster's project and region first, with the evroc
SDK or API. Then set `image` (or `EVROC_IMAGE` in the templates) to `custom:<name>`
instead of an evroc image name:

```yaml
kind: EvrocMachineTemplate
spec:
  template:
    spec:
      project: my-project
      region: se-sto
      image: custom:my-image-v1
      rootDiskSize: 50   # at least the image's virtual size
```

The shorthand resolves in the machine's `project` and `region`. Full refs such as
`/compute/projects/my-project/regions/se-sto/customDiskImages/my-image-v1`
remain supported, including on additional disks.

The ref's project and region must match `project` and `region`, because evroc
does not allow custom images across projects. `image` is immutable; roll out a
new image by creating a new machine template.

See the [custom image baking example](examples/custom-images/README.md) for
image preparation and the `prebuilt` kubeadm flavor, which skips package
installation at first boot.

### Upgrade the evroc Provider

Upgrading the infrastructure provider on the management cluster does not
upgrade Kubernetes in existing workload clusters.

If the provider was installed with `clusterctl`, inspect the plan and apply an
explicit evroc version so unrelated providers are not changed:

```bash
clusterctl upgrade plan
clusterctl upgrade apply --infrastructure evroc:v0.5.1 --wait-providers
```

If the provider was installed with Helm, apply the new CRDs before upgrading
the chart because Helm does not upgrade files from a chart's `crds/` directory:

```bash
helm pull oci://ghcr.io/evroc-oss/charts/cluster-api-provider-evroc \
  --version 0.5.1 --untar --untardir /tmp
kubectl apply --server-side \
  -f /tmp/cluster-api-provider-evroc/crds/

helm upgrade evroc-provider \
  oci://ghcr.io/evroc-oss/charts/cluster-api-provider-evroc \
  --version 0.5.1 --namespace capi-evroc-system --wait
```

### Upgrade Kubernetes Version

For the `prebuilt` flavor, follow the [custom-image upgrade procedure](examples/custom-images/README.md#upgrading-prebuilt-clusters). Update the versioned image and bootstrap checks together; the package-install procedure below applies to stock-image flavors.

#### kubeadm flavors

These steps apply to the kubeadm flavors (`default`, `minimal`, `calico`,
`dualstack`, and `ha-lb`). The templates use a generic Ubuntu image and install
an exact Kubernetes package version in `preKubeadmCommands`. Consequently,
changing only a CAPI `spec.version` field is not sufficient: replacement
machines would install the original version from their bootstrap commands.

Check that the target version is supported by the CAPI components installed on
the management cluster, and upgrade one Kubernetes minor version at a time.
Kubernetes 1.35.5 and newer require CAPI core, kubeadm bootstrap, and kubeadm
control-plane v1.12.8 or newer for safe control-plane rollouts; v1.12.11 is the
tested version. Earlier CAPI patches can leave the rollout stuck because they
do not create kubeadm's required API-server-to-kubelet ClusterRoleBinding.
For clusters created before v0.5.0, set
`spec.machineTemplate.spec.deletion.nodeDeletionTimeoutSeconds: 0` on the
`KubeadmControlPlane` and
`spec.template.spec.deletion.nodeDeletionTimeoutSeconds: 0` on each
`MachineDeployment` before starting. This makes CAPI retry Node removal instead
of leaving a stale Node after its default 10-second timeout.
Before upgrading Kubernetes, upgrade Cilium or Calico if the target Kubernetes
version is not supported by the CNI currently running in the workload cluster.
The CNI pin in `postKubeadmCommands` is only used to create a new cluster; the
command skips installation when the CNI already exists and therefore does not
upgrade a running CNI. Follow the upstream [Cilium upgrade
guide](https://docs.cilium.io/en/stable/operations/upgrade/) or [Calico upgrade
guide](https://docs.tigera.io/calico/latest/operations/upgrading/) separately.

Upgrade the control plane first:

```bash
kubectl edit kubeadmcontrolplane ${CLUSTER_NAME}-control-plane
# In the same edit:
# 1. Change spec.version to the target version.
# 2. Replace the old version in every
#    spec.kubeadmConfigSpec.preKubeadmCommands entry.

kubectl get kubeadmcontrolplane ${CLUSTER_NAME}-control-plane -w
# Continue when VERSION is the target and READY/UP-TO-DATE match the desired replicas.
```

Then update every worker `KubeadmConfigTemplate` before changing its
`MachineDeployment` version. Updating the bootstrap template alone does not
roll existing Machines; changing the MachineDeployment version starts the
worker rollout and ensures the replacement Machines use the updated commands.

```bash
kubectl edit kubeadmconfigtemplate ${CLUSTER_NAME}-workers
# Replace the old version in every
# spec.template.spec.preKubeadmCommands entry.

kubectl edit machinedeployment ${CLUSTER_NAME}-workers
# Change spec.template.spec.version to the same target version.

kubectl get machines -w
```

Verify both CAPI Machines and workload Nodes after the rollout:

```bash
kubectl get machines -o wide
kubectl --kubeconfig="${CLUSTER_NAME}.kubeconfig" get nodes -o wide
```

If a deleted control-plane VM leaves a stale Node and KubeadmControlPlane
reports that the Node has no corresponding Machine, first confirm that both the
CAPI Machine and the evroc VM are gone. Only then remove the stale workload
cluster object with
`kubectl --kubeconfig="${CLUSTER_NAME}.kubeconfig" delete node <node-name>`.

#### RKE2 flavor

Upgrade the RKE2 control plane first, using the complete RKE2 version including
its revision (for example, `v1.35.8+rke2r1`):

```bash
kubectl edit rke2controlplane ${CLUSTER_NAME}-control-plane
# Change spec.version, then wait for the control-plane rollout to finish.

kubectl get rke2controlplane ${CLUSTER_NAME}-control-plane -w
```

Then update each worker MachineDeployment to exactly the same version:

```bash
kubectl edit machinedeployment ${CLUSTER_NAME}-md-0
# Change spec.template.spec.version.

kubectl get machines -w
kubectl --kubeconfig="${CLUSTER_NAME}.kubeconfig" get nodes -o wide
```

The current RKE2 template does not embed the Kubernetes version in its
`RKE2ConfigTemplate`, so no bootstrap-template version replacement is needed.
RKE2 also manages its bundled CNI as part of the RKE2 release.

### Delete a Workload Cluster

Deleting the CAPI `Cluster` resource triggers the controller to clean up all associated cloud resources (VMs, disks, public IPs, security groups):

```bash
kubectl delete cluster ${CLUSTER_NAME}
```

Monitor the teardown until all resources are gone:

```bash
kubectl get evrocmachines,evrocclusters -A -w
```

The controller deletes resources in order: workers first, then control plane, then the EvrocCluster (which cleans up shared resources like security groups). This typically takes 1-2 minutes.

> **Important:** Always delete clusters via `kubectl delete cluster` rather than deleting individual machines. Deleting the Cluster resource ensures proper ordering and finalizer-based cleanup. Deleting machines directly can leave orphaned cloud resources.

#### Driver resource cleanup

Load balancers created by the evroc CCM for `type: LoadBalancer` Services and
disks provisioned by the evroc CSI driver are not CAPI resources, and the
drivers that created them are gone once the nodes are. If the drivers were
installed with the [cluster ownership ID](#cluster-ownership-id) as their
identifier, the provider removes their resources as part of cluster deletion:

- CCM load balancers, routes, backend services, backend pools and public IPs
  are deleted.
- CSI disk attachments are deleted once the cluster's VMs are gone.
- CSI disks are **retained**, because they hold user data. To delete them with
  the cluster, annotate the `EvrocCluster` before deleting:

  ```bash
  kubectl annotate evroccluster ${CLUSTER_NAME} \
    evroccluster.infrastructure.cluster.x-k8s.io/delete-csi-disks=true
  ```

  This deletes **every** disk labelled with the ownership ID regardless of the
  PersistentVolume reclaim policy.

The `EvrocCluster` finalizer is held until these resources are gone. Drivers
installed with any other identifier are outside the cluster's scope and are
left untouched. If an owned disk is still attached to a VM outside the cluster,
deletion stops with an error naming the VM; detach it to continue.

### Uninstall the Provider

```bash
# Remove the evroc infrastructure provider
helm uninstall evroc-provider -n capi-evroc-system

# Remove CAPI core (optional — only if no other providers need it)
kubectl delete namespace capi-evroc-system
```

---

## Troubleshooting

### Check Provider Logs

```bash
kubectl logs -n capi-evroc-system \
  deployment/cluster-api-provider-evroc-controller-manager -f
```

### Check Machine Status

```bash
kubectl get evrocmachine -A -o yaml
# Look at status.conditions for errors
```

### Common Issues

**Credentials errors (`secret not found`, `credentialsRef must be specified`):**
- `spec.credentialsRef` is required on every EvrocCluster. A cluster without it is rejected at apply time.
- Ensure the referenced secret exists in the **same namespace as the EvrocCluster**, not in `capi-evroc-system`. If `clusterctl generate cluster ... | kubectl apply -f -` creates the cluster in `default`, the secret must also be in `default`.
- Verify the secret contains the `serviceAccountID` and `serviceAccountSecret` keys (step 7). The old `config.yaml` format is rejected.

**`401 invalid_client` in controller logs:**
- `serviceAccountID` must be the plain SA name — the SDK appends `_<project>` itself. A doubled or missing project suffix produces exactly this error.
- Verify the credential is not expired and the JWK was pasted verbatim (no re-encoding, no trailing newline).

**API endpoint refuses connections (`connection reset by peer` on 6443):**
- A *reset* (not timeout) means the LB is up but nothing is listening on the node — bootstrap failed. It is not a firewall problem.
- SSH to the node (via a jump host in the same VPC if nodes have no public IP — see [Access Nodes (SSH)](#access-nodes-ssh)) and check:
  - `/run/cluster-api/bootstrap-success.complete` — absent means bootstrap did not finish
  - `/var/log/cloud-init-output.log` — the failing command's output is here

**Machines stuck in Provisioning:**
- Check evroc credentials are valid and not expired (token refresh)
- Verify project ID and region are correct
- Check quota limits in evroc console
- Check controller logs for `secrets is forbidden` errors — this indicates RBAC issues with the controller reading bootstrap data

**Machines stuck in Pending:**
- Worker machines remain `Pending` until the control plane API endpoint is available
- If the control plane machine is `Running` but workers are `Pending`, check that the control plane API is reachable (port 6443 open in security groups)

**Nodes NotReady:**
- Ensure CNI is installed — the `minimal` and `ha-lb` flavors install Calico automatically; for custom templates you must install a CNI manually
- Check kubelet logs on workload nodes: SSH to the node as described in [Access Nodes (SSH)](#access-nodes-ssh), then run `sudo journalctl -u kubelet`

**Control plane timeout:**
- Verify security groups allow port 6443 (Kubernetes API) and port 10250 (kubelet)
- Check bootstrap data secret exists: `kubectl get secrets | grep bootstrap`
- Check controller logs: `kubectl logs -n capi-evroc-system deployment/cluster-api-provider-evroc-controller-manager -f`

**Webhook errors (`failed calling webhook`, `connection refused`):**

The provider uses admission webhooks that require cert-manager for TLS certificates. If you see errors like:

```
Internal error occurred: failed calling webhook "mevroccluster.kb.io": connection refused
```

1. Verify cert-manager is installed and running:
   ```bash
   kubectl get pods -n cert-manager
   ```
2. If cert-manager is not installed, install it:
   ```bash
   kubectl apply -f https://github.com/cert-manager/cert-manager/releases/latest/download/cert-manager.yaml
   kubectl wait --for=condition=Available deployment/cert-manager-webhook -n cert-manager --timeout=120s
   ```
3. Restart the provider controller to pick up the new certificates:
   ```bash
   kubectl rollout restart deployment -n capi-evroc-system
   ```
4. To disable webhooks entirely (not recommended for production):
   ```bash
   kubectl delete mutatingwebhookconfiguration -l cluster.x-k8s.io/provider=infrastructure-evroc
   kubectl delete validatingwebhookconfiguration -l cluster.x-k8s.io/provider=infrastructure-evroc
   ```

---

## Metrics and Observability

The provider exposes Prometheus metrics on port `8080` (enabled by default). These include standard controller-runtime metrics (reconciliation counts, queue depth, work duration) and evroc SDK metrics for authentication, retries, and cloud resource readiness.

### Exposed evroc SDK Metrics

| Metric | Type | Description |
|--------|------|-------------|
| `evroc_sdk_auth_token_refreshes_total` | Counter | Token refresh attempts |
| `evroc_sdk_auth_token_refresh_errors_total` | Counter | Token refresh failures |
| `evroc_sdk_auth_token_refresh_duration_seconds` | Histogram | Token refresh latency |
| `evroc_sdk_auth_initial_auth_total` | Counter | Initial authentication attempts |
| `evroc_sdk_auth_initial_auth_errors_total` | Counter | Initial authentication failures |
| `evroc_sdk_auth_initial_auth_duration_seconds` | Histogram | Initial authentication latency |
| `evroc_sdk_retries_total` | Counter | API call retries (labels: `method`, `status_code`) |
| `evroc_sdk_retry_backoff_duration_seconds` | Histogram | Retry backoff wait time |
| `evroc_sdk_waiter_operations_total` | Counter | Wait-for-ready operations (labels: `resource_type`, `result`) |
| `evroc_sdk_waiter_duration_seconds` | Histogram | Time waiting for resources (labels: `resource_type`) |
| `evroc_sdk_waiter_attempts` | Histogram | Poll attempts per wait operation (labels: `resource_type`) |

The `waiter` metrics are particularly useful for understanding how long cloud resources (VMs, disks, public IPs) take to become ready.

### Configuration

Metrics are controlled via Helm values:

```yaml
metrics:
  enabled: true       # Enable/disable metrics endpoint (default: true)
  port: 8080          # Metrics port (default: 8080)
  serviceMonitor:
    enabled: false     # Create Prometheus Operator ServiceMonitor (default: false)
    interval: 30s
    scrapeTimeout: 10s
    additionalLabels: {}
```

**Disable metrics entirely:**

```bash
helm install evroc-provider \
  oci://ghcr.io/evroc-oss/charts/cluster-api-provider-evroc \
  --set metrics.enabled=false \
  -n capi-evroc-system
```

**Enable Prometheus Operator ServiceMonitor:**

```bash
helm install evroc-provider \
  oci://ghcr.io/evroc-oss/charts/cluster-api-provider-evroc \
  --set metrics.serviceMonitor.enabled=true \
  --set metrics.serviceMonitor.additionalLabels.prometheus=kube-prometheus \
  -n capi-evroc-system
```

**Manual scrape (without Prometheus Operator):**

```bash
kubectl port-forward -n capi-evroc-system \
  deployment/cluster-api-provider-evroc-controller-manager 8080:8080
curl http://localhost:8080/metrics
```

---

## Repository Layout

```text
.
├── api/v1beta1/                    # CRD types and webhooks
├── cmd/manager/                    # Controller manager entrypoint
├── internal/controller/            # Reconciliation logic
├── internal/cloud/                 # evroc SDK client wrappers
├── templates/                       # cluster templates & infrastructure-components.yaml
├── examples/                       # ready-to-run example manifests
├── helm/cluster-api-provider-evroc # Helm chart for provider install
└── test/                           # unit, integration, e2e suites
```

## Core Capabilities

- Cluster reconciliation via `EvrocCluster`
- Machine lifecycle management via `EvrocMachine`
- Inline public IP and security group configuration
- Cloud resource ownership tracking in status
- Finalizer-based cleanup for managed cloud resources
- Admission defaulting and validation webhooks
- Cluster API compliance checks and e2e suites

## Custom Labels

You can attach custom labels to all cloud resources (VMs, disks, public IPs, security groups, placement groups) for cost tracking, billing allocation, and resource organization.

### Cluster-Level Labels

Labels defined in `EvrocCluster.spec.additionalLabels` are applied to **every** cloud resource in the cluster, similar to Terraform's project-level `default_labels`:

```yaml
apiVersion: infrastructure.cluster.x-k8s.io/v1beta1
kind: EvrocCluster
metadata:
  name: my-cluster
spec:
  project: "your-project-id"
  region: "se-sto"
  additionalLabels:
    department: analytics
    cost-center: "42"
    environment: production
```

### Machine-Level Labels

Labels defined in `EvrocMachine.spec.additionalLabels` are merged with cluster-level labels. When both levels define the same key, **machine labels take precedence**:

```yaml
apiVersion: infrastructure.cluster.x-k8s.io/v1beta1
kind: EvrocMachine
metadata:
  name: gpu-worker-0
spec:
  additionalLabels:
    workload: gpu-training
    environment: staging   # overrides cluster-level "production"
```

### Automatic Ownership Labels

The provider automatically adds ownership labels to every cloud resource. These cannot be overridden by user labels:

| Label | Description |
|-------|-------------|
| `capi_cluster-name` | Name of the owning CAPI cluster |
| `capi_cluster-id` | Immutable annotation-backed cluster ownership ID that survives `clusterctl move` |
| `capi_machine-id` | Immutable annotation-backed machine ownership ID (machine resources only) |
| `capi_machine-name` | Name of the owning `EvrocMachine` (machine resources only) |
| `capi_managed-by` | Always `cluster-api-provider-evroc` |

> **Note:** evroc does not allow `/` in label keys, so the provider uses `_` as a separator (e.g., `capi_cluster-name` instead of `capi/cluster-name`).

### Cluster Ownership ID

The value of `capi_cluster-id` is the **cluster ownership ID**. The controller
generates it once, on the first reconcile of an `EvrocCluster`, and stores it in
the annotation:

```
evroccluster.infrastructure.cluster.x-k8s.io/ownership-id
```

It never changes afterwards. Unlike the object's `metadata.uid`, which
`clusterctl move` replaces, the annotation travels with the object, so the
provider can still find every cloud resource it owns after a move or when the
`EvrocCluster` status is empty. Teardown selects resources by this ID rather
than by name or status.

Read it with:

```bash
kubectl get evroccluster ${CLUSTER_NAME} \
  -o jsonpath='{.metadata.annotations.evroccluster\.infrastructure\.cluster\.x-k8s\.io/ownership-id}'
```

The evroc [CCM](https://github.com/evroc-oss/evroc-ccm) and
[CSI driver](https://github.com/evroc-oss/evroc-csi-driver) label everything
they create with `managed-by=<identifier>`. Install them with the ownership ID
as their `ccm.identifier` / `csi.identifier` and the provider can clean up
their resources when the cluster is deleted; see
[Driver resource cleanup](#driver-resource-cleanup).

## Build and Test

```bash
make build
make manifests
make test
make check-compliance
```

Extended testing:

```bash
make test-integration
make test-e2e-capi
make test-e2e-isolated
```

### Run Local Code on k3d

A quick sanity check of your changes on a local k3d management cluster. You
need Docker, k3d v5, kubectl, Helm, and clusterctl **v1.12.8 or newer**
([step 3](#3-install-clusterctl)). Run from the repository root:

```bash
mkdir -p ~/.kube
export KUBECONFIG=$HOME/.kube/k3d-capi-dev.yaml   # absolute path
k3d cluster create capi-dev --image rancher/k3s:v1.35.8-k3s1 \
  --kubeconfig-update-default=false --kubeconfig-switch-context=false --wait
k3d kubeconfig get capi-dev > $KUBECONFIG

# CAPI core (also installs cert-manager). Do not pass --infrastructure.
clusterctl init --core cluster-api:v1.12.11 \
  --bootstrap kubeadm:v1.12.11 --control-plane kubeadm:v1.12.11

make docker-build IMG=cluster-api-provider-evroc:latest
k3d image import cluster-api-provider-evroc:latest -c capi-dev
helm upgrade --install capi-evroc ./helm/cluster-api-provider-evroc \
  -n capi-evroc-system --create-namespace \
  --set controller.image.repository=cluster-api-provider-evroc \
  --set controller.image.tag=latest --wait
```

After a code change, rebuild, import, and restart:

```bash
make docker-build IMG=cluster-api-provider-evroc:latest
k3d image import cluster-api-provider-evroc:latest -c capi-dev
kubectl -n capi-evroc-system rollout restart deploy
```

To create a workload cluster, follow Quick Start [steps 6-8](#6-create-a-service-account),
but use `--from templates/cluster-template-minimal.yaml` instead of
`--infrastructure evroc --flavor minimal` so your local templates are used.

### Service Account Setup for E2E Tests

Follow [step 6](#6-create-a-service-account) to create a service account, then
create the two (gitignored) E2E config files from their samples:

```bash
cp test/e2e/config.yaml.sample test/e2e/config.yaml
cp test/e2e/capi-e2e-config.yaml.sample test/e2e/capi-e2e-config.yaml
```

Put the credentials in `test/e2e/config.yaml`:

```yaml
variables:
  EVROC_ORGANIZATION: "your-organization-id"
  EVROC_SERVICE_ACCOUNT_ID: "my-capi-sa"
  EVROC_SERVICE_ACCOUNT_SECRET: "<base64-encoded-jwk-private-key>"
```

Replace the `<your-...>` placeholders in `test/e2e/capi-e2e-config.yaml`
(`EVROC_PROJECT`, `EVROC_SSH_KEY`, `EVROC_ALLOWED_CIDR`). Values in this file
take precedence over `config.yaml`.

Then run (this builds the provider image from your checkout first):

```bash
make test-e2e-capi
```

## Documentation

- [Helm chart README](./helm/cluster-api-provider-evroc/README.md) - Helm values reference
- [templates/](./templates/) - Available cluster template flavors

## Security

### Bootstrap Data Exposure

The VM `cloudInitUserData` stored by evroc contains kubeadm bootstrap data,
including cluster CA private keys. Anyone with permission to read VM details
(including the `computeOperator` role) can retrieve that data. Until the cloud
API redacts it, treat project membership with VM-read access as equivalent to
cluster-admin access and limit it accordingly.

### Image Signing and Verification

All container images are signed with [Sigstore Cosign](https://github.com/sigstore/cosign) using keyless signing. This ensures that images have not been tampered with and originate from our trusted CI pipeline.

**Verify image signature** (replace `$VERSION` with your release tag):

```bash
cosign verify ghcr.io/evroc-oss/cluster-api-provider-evroc:$VERSION \
  --certificate-identity=https://github.com/evroc-oss/cluster-api-provider-evroc/.github/workflows/release.yml@refs/tags/$VERSION \
  --certificate-oidc-issuer=https://token.actions.githubusercontent.com
```

### Software Bill of Materials (SBOM)

Each release includes a Software Bill of Materials generated with [Syft](https://github.com/anchore/syft) in SPDX format and attested to the container image. This enables vulnerability tracking and license compliance.

**Verify and inspect SBOM:**

```bash
cosign verify-attestation ghcr.io/evroc-oss/cluster-api-provider-evroc:$VERSION \
  --type spdxjson \
  --certificate-identity=https://github.com/evroc-oss/cluster-api-provider-evroc/.github/workflows/release.yml@refs/tags/$VERSION \
  --certificate-oidc-issuer=https://token.actions.githubusercontent.com \
  | jq -r '.payload' | base64 -d | jq .
```

### SLSA Provenance

All images include [SLSA](https://slsa.dev/) provenance attestations documenting the build process, source materials, and builder identity. This provides supply chain transparency and helps prevent tampering.

**Verify SLSA provenance:**

```bash
cosign verify-attestation ghcr.io/evroc-oss/cluster-api-provider-evroc:$VERSION \
  --type slsaprovenance \
  --certificate-identity=https://github.com/evroc-oss/cluster-api-provider-evroc/.github/workflows/release.yml@refs/tags/$VERSION \
  --certificate-oidc-issuer=https://token.actions.githubusercontent.com \
  | jq -r '.payload' | base64 -d | jq .
```

### Helm Chart Signing

Helm chart packages are signed with Cosign. Signatures (`.sig`) and certificates (`.pem`) are published alongside chart releases.

**Verify Helm chart:**

```bash
# Download the chart, signature, and certificate from GitHub release
wget https://github.com/evroc-oss/cluster-api-provider-evroc/releases/download/$VERSION/cluster-api-provider-evroc-${VERSION#v}.tgz
wget https://github.com/evroc-oss/cluster-api-provider-evroc/releases/download/$VERSION/cluster-api-provider-evroc-${VERSION#v}.tgz.bundle

# Verify the signature
cosign verify-blob cluster-api-provider-evroc-${VERSION#v}.tgz \
  --bundle cluster-api-provider-evroc-${VERSION#v}.tgz.bundle \
  --certificate-identity=https://github.com/evroc-oss/cluster-api-provider-evroc/.github/workflows/release.yml@refs/tags/$VERSION \
  --certificate-oidc-issuer=https://token.actions.githubusercontent.com
```

## Support and Contributions

This project does not accept external contributions or pull requests. GitHub
Issues are not used for support or bug reporting and are not monitored.

Support requests and bug reports must be submitted through the normal evroc
support channels.

- Cluster API documentation: https://cluster-api.sigs.k8s.io/
- evroc documentation: https://docs.evroc.com/

## License

Apache License 2.0. See `LICENSE`.
