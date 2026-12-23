# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.11.1] - 2026-12-21

### Added

- Send `cluster-api-provider-evroc/<version>` as the User-Agent on evroc API requests.

### Changed

- Upgrade the evroc Go SDK to v0.15.1.

### Fixed

- Fix bug where attaching a pre-existing public IP via  fully-qualified ID in the `EvrocCluster.spec.controlPlaneConfig.loadBalancer.existingPublicIPID` field did not work.

## [0.11.0] - 2026-12-18

### Added

- Support internal control plane load balancers with separate frontend subnets and IPv6 endpoints. Their failure domains are fixed at cluster creation.
- Kind constants exported from `api/v1beta1` (`EvrocClusterKind`, `EvrocMachineKind`, `EvrocClusterTemplateKind`, `EvrocMachineTemplateKind`), following core CAPI's precedent (`ClusterKind`), so consumers can build object references without recreating the strings.

### Changed

- Update `evroc-go-sdk` to v0.15.0. Building now requires Go 1.26.
- The `LoadBalancerReady` condition now shows why a load balancer is not ready, with severity `Error` when provisioning failed.

## [0.10.0] - 2026-11-26

### Changed

- `api/v1beta1` is now a types-only package: the admission webhook handlers moved to `internal/webhooks`, so importing the provider's api package from another module no longer pulls in the provider's webhook machinery, evroc SDK or internal packages. Helm chart, CRDs and webhook behavior are unchanged.

### Added

- Exported `EvrocClusterOwnershipIDAnnotation`, `EvrocMachineOwnershipIDAnnotation` and `ClusterIDLabel` constants from `api/v1beta1`; previously these values were only defined (unexported) inside the controller and cloud packages.

## [0.9.0] - 2026-11-24

### Added

- `status.network.subnetCidrs` on EvrocCluster, with each zone's subnet IPv4 and IPv6 CIDRs.

## [0.8.1] - 2026-11-18

### Fixed

- Allow custom `EvrocMachine.spec.userData` with the private endpoint annotation and Jinja-prefixed CAPI bootstrap data. Validate the original bootstrap configuration before composing VM user data.
- Inject SSH keys before multipart packaging and keep bootstrap, custom data, and the endpoint boothook as separate MIME parts. Append cloud-config lists so custom `write_files` and `runcmd` entries preserve kubeadm's bootstrap files and commands.

## [0.8.0] - 2026-11-17

### Added

- `sshKeys` on EvrocMachine and EvrocMachineTemplate for multiple SSH public keys. Existing `sshKey` keeps working and is added first.
- Experimental `private` kubeadm flavor: a single control plane reachable only on its private IP, with no load balancer or public IP. It uses `controlPlaneEndpointPolicy: External` and a hostname endpoint.
- EvrocCluster annotation `infrastructure.cluster.x-k8s.io/control-plane-endpoint-etc-hosts: "true"`. When set, CAPE maps `spec.controlPlaneEndpoint.host` to an existing control plane machine's private IPv4 in `/etc/hosts` on joining nodes, via a cloud-init boothook. Workers wait until a control plane private IP is known. It requires cloud-config bootstrap data (kubeadm).

## [0.7.4] - 2026-11-10

### Fixed

- Close the evroc SDK client at the end of every reconcile. Each reconcile builds a new client, and its idle connections previously stayed open for 90 seconds, so open connections grew with the number of machines and could exhaust the cloud's ingress connection limit. Requires evroc-go-sdk v0.10.3.

## [0.7.3] - 2026-11-09

### Added

- Support additional controller volumes and volume mounts in the Helm chart, allowing site CA certificates to be mounted for private-CA deployments. Configure the controller environment to use the mounted trust bundle.

## [0.7.2] - 2026-11-02

### Fixed
- Validate compute profiles and stock disk images against the current API catalogs during reconciliation instead of static SDK allowlists in admission. Custom image scope checks remain unchanged.
- Reuse catalog snapshots across reconciliations for the same credentials and endpoint, with no automatic expiry or refresh.
- Upgrade the evroc Go SDK to v0.10.2 for API-backed catalog validation.

## [0.7.1] - 2026-10-26

### Security

- Fix CVE-2026-111943: build with Go 1.27.3, whose `crypto/x509` rejects certificate chains through the compromised eMudhra intermediate CAs. The fix is compiled into the binary, so all published images must be rebuilt with this toolchain.
- Pin the runtime base image to a `gcr.io/distroless/static:nonroot` build whose CA trust store drops the compromised eMudhra roots (Debian `ca-certificates` update).

## [0.7.0] - 2026-10-20

### Added

- The `EvrocCluster` resource contains a new optional field on its spec
  - When `spec.controlPlaneEndpointPolicy` is `Managed` (the default, also true is not present), CAPE creates the control plane load balancer and its supporting resources, and sets (and owns) the `spec.controlPlaneEndpoint` field on the `Cluster` resource.
  - When `spec.controlPlaneEndpointPolicy` is `External`, another component owns the endpoint and CAPE does not create or delete load balancer resources. The `spec.controlPlaneEndpoint` field on the `Cluster` resource.

### Changed

- Upgraded `evroc-go-sdk` to v0.9.3.

### Fixed

- Surface terminal cloud API failures (quota, permissions, invalid
  configuration) as `Ready=False` conditions with a matching reason on
  `EvrocCluster` and `EvrocMachine`, emit warning events, and add a
  `Reason` printer column to both CRDs for visibility in `kubectl get`.

## [0.6.0] - 2026-10-06

### Added

- Custom boot and additional disk images through `custom:<name>` or full image
  references in the machine's project and region.
- Full stock image references alongside existing stock image names.
- A `prebuilt` kubeadm flavor and Ubuntu image-baking guide, including bucket
  service account setup and custom image registration.

### Changed

- Upgraded `evroc-go-sdk` to v0.9.2.

## [0.5.3] - 2026-09-30

### Added

- Delete evroc CCM load balancers and CSI disk attachments labelled with the
  cluster ownership ID on cluster deletion; CSI disks too when the
  `delete-csi-disks` annotation is set.
- `examples/rke2-rancher-ccm-cluster.yaml`: RKE2 with its built-in CCM enabled.

### Fixed

- With the `external-cloud-provider` annotation, adopt the CCM's node
  providerID instead of writing CAPE's own.

### Documentation

- Cluster ownership ID, driver resource cleanup and the RKE2 embedded CCM options.

## [0.5.2] - 2026-09-17

### Fixed

- Publish the repository `metadata.yaml` as the release asset instead of a
  generated single-series file, so `clusterctl upgrade plan` and
  `clusterctl upgrade apply` work from v0.4 installs.

## [0.5.1] - 2026-09-16

### Fixed

- Keep the v0.4 release series in `metadata.yaml` so `clusterctl upgrade plan`
  and `clusterctl upgrade apply` work from v0.4 installs.
- Disable RKE2's embedded cloud controller manager in the `rke2` flavor and
  examples so it no longer sets `rke2://` node providerIDs that block the evroc
  provider from linking Machines to Nodes.

### Documentation

- Document tested Rancher Community and Rancher Prime 2.15 installation paths,
  provider upgrades, and kubeadm and RKE2 workload upgrades.

## [0.5.0] - 2026-09-16

### Changed

- Align templates, examples, and tests on Kubernetes 1.35.8 and centralize the
  tested CAPI, Kubernetes, and CNI versions.

### Fixed

- Make Kubernetes upgrades reliable with CAPI v1.12.11, consistent bootstrap
  versions, and retried Node deletion.
- Correct default-flavor generation and clarify the full control-plane and
  worker upgrade sequence.

## [0.4.2] - 2026-09-15

### Fixed

- Let public-cloud cluster templates render without explicit API and issuer
  variables, and clarify project-scoped service account setup in the quick start.

## [0.4.1] - 2026-09-14

### Fixed

- Allow managed control-plane load balancers to reach RKE2 API server backends
  over the VPC network.

## [0.4.0] - 2026-09-10

### Changed

- Updated public defaults and examples to Ubuntu 24.04 and Kubernetes 1.31.14.
- Wired Helm logging configuration to the controller-runtime logging flags.
- Refined installation, CSI integration, topology, and cloud resource ownership
  documentation for public users.

### Fixed

- Use the publicly available `v1.31.14+rke2r1` release for RKE2 templates,
  examples, and end-to-end tests.
- Tightened Secret RBAC, workload kubeconfig TLS validation, management ingress
  defaults, and metrics exposure.

## [0.3.5] - 2026-09-04

### Added

- External cloud-controller-manager support. Set the
  `infrastructure.cluster.x-k8s.io/external-cloud-provider: "true"` annotation
  on an `EvrocCluster` to leave node metadata, topology labels, and removal of
  the cloud-provider initialization taint to the CCM. Unannotated clusters keep
  the existing CAPE-managed node initialization behavior.
- A validated standalone cluster example that installs Calico, the evroc CCM,
  and the evroc CSI driver with separate service-account credentials.

## [0.3.4] - 2026-08-25

### Fixed

- Set the EvrocCluster `Ready` condition to `True` once reconciliation succeeds, so a `CredentialsNotFound` condition no longer sticks after the secret is created.

## [0.3.3] - 2026-08-25

### Fixed

- Re-queue reconcilation of an EvrocCluster cluster if the secret it is referencing changes.
- Fix template `preKubeadmCommands` to pin to the right *patch* version of `kubelet`, `kubeadm` and `kubectl` within a minor version.
- A machine's availability zone is assigned once and persisted before any
  cloud resource is created. Re-picking the least-used zone on every reconcile
  could create the boot disk and the VM in different zones, which failed the
  VM start until the machine was recreated.

## [0.3.2] - 2026-08-14

### Added

- `spec.endpoints` on `EvrocCluster` selects which evroc deployment a cluster
  talks to (`apiBaseURL`, `issuerURL`, and an optional `clientID`). Omit it to
  use the public evroc cloud. `apiBaseURL` and `issuerURL` are the same values
  as `apiURL`/`issuerURL` in an evroc CLI config profile, so they can be copied
  across; the OAuth2 token endpoint is derived from `issuerURL`. The URLs are
  validated at apply time and are immutable once set, since repointing a running
  cluster would orphan its infrastructure. Cluster templates accept the values
  via `EVROC_API_BASE_URL` and `EVROC_ISSUER_URL`; when unset the `endpoints`
  block is omitted entirely, so existing manifests are unchanged.

### Fixed

- Machines no longer get stuck in `MachineOperationFailed` when the boot disk
  briefly reports the non-terminal `DiskImageImportCompleted` condition.
- Placement is now patched only when the placement group changes, instead of
  retrying the immutable `placement.zone` field on every reconcile.

### Documentation

- Dropped `/download` from the clusterctl provider URL in the README, which
  prevented `clusterctl init --infrastructure evroc` from finding its assets.

## [0.3.0] - 2026-07-31

### Added

- IPv6/dual-stack networking, custom VPC/subnet selection, and new `dualstack`
  and `calico` flavors. The default kubeadm flavor now uses Cilium.

### Changed

- Cloud resource ownership and asynchronous VM deletion now work reliably
  across `clusterctl move` and controller reconciliations.

### Fixed

- Fixed standalone release image builds and added the Namespace to standalone
  `infrastructure-components.yaml` manifests.
- Load balancer teardown now finds and removes related resources after moves or
  incomplete status updates.

### Security

- Documented that VM-readable cloud-init data contains kubeadm secrets, making
  VM-read access equivalent to cluster-admin access.

## [0.2.1] - 2026-07-21

### Removed

- **BREAKING:** The `config.yaml` credentials Secret format was removed.
  Credentials Secrets must use the `serviceAccountID` / `serviceAccountSecret`
  (and optional `organization`) keys; Secrets containing only a `config.yaml`
  key are rejected with a migration hint. This also removes the bug where the
  YAML path derived an OAuth client ID with an empty project suffix, causing
  `401 invalid_client` on every token request.
- The Helm chart no longer templates the release Namespace, fixing first
  installs: `helm install` previously failed with either "namespace already
  exists" (with `--create-namespace`) or "namespace not found" (without).
  Create the namespace up front or pass `--create-namespace`.
- The unused `installCRDs` and `namespace` chart values were removed. CRDs ship
  in the chart's `crds/` directory (installed on first install; apply manually
  on upgrades).

### Fixed

- kubeadm cloud-init now installs `conntrack`, which `kubeadm init` requires;
  without it every kubeadm-flavor cluster failed bootstrap with the API
  endpoint resetting connections.
- The default cluster template now installs Calico like the other kubeadm
  flavors; previously its nodes stayed `NotReady` (`cni plugin not
  initialized`).
- Cloud-resource deletion now requeues on a fixed 10s interval instead of
  feeding controller-runtime's exponential backoff, and logs which resources
  it is still waiting on.
- Removed the placeholder `0.0.0.0` API-server certSAN from kubeadm templates
  (kubeadm includes the control-plane endpoint automatically).
- `sync-to-github.sh` now requires an explicit `--branch`/`--tag` and pushes to
  the named ref, instead of deriving a `sync/snapshot-<version>` branch that
  could collide with existing branches.

### Added

- `AGENTS.md`: first-contact guide for AI agents and new contributors,
  including an evroc CLI cheat sheet and known pitfalls.
- Chart README documents the GHCR image pull secret requirement and the CRD
  upgrade procedure.
- README troubleshooting for `401 invalid_client` and API-endpoint
  connection-reset diagnosis.

## [0.2.0] - 2026-07-21

### Added

- Managed load balancers, Cluster API move support, custom VPC configuration,
  and a load-balancer-enabled HA template.
- ArtifactHub repository metadata for Helm chart discovery.

### Removed
- **BREAKING:** Global controller credentials were removed; the provider no longer reads `/etc/evroc/config.yaml`, and the Helm chart no longer accepts `evroc.existingConfigSecret`.

### Changed

- **BREAKING:** `EvrocCluster.spec.credentialsRef` is now required. Clusters that
  previously omitted it and inherited the controller's credentials are rejected at
  apply time and must name their credentials explicitly.
- Upgraded `evroc-go-sdk` to v0.7.1 and Go to 1.25.

### Fixed

- Hardened load balancer, credential, RKE2, and cluster-move reconciliation,
  with expanded manifest and end-to-end validation.
- Modernized GitHub Actions and added Sigstore bundles for all release assets.

## [0.1.2] - 2026-02-11

### Fixed
- Resolved SA4006 lint errors for unused variable assignments in disk and machine controllers
- Fixed webhook validation test failures by standardizing zone format to simple a/b/c notation
- Corrected error wrapping in status helper to use proper error chains

### Changed
- Standardized availability zone format across all webhooks and tests to use simple notation (a, b, c)
- Updated all test cases to use consistent se-sto region

## [0.1.1] - 2026-02-11

### Added
- Initial release of cluster-api-provider-evroc
- Complete SDK integration for all controllers
- SDK waiters and status helpers for async operations
- Support for EvrocCluster and EvrocMachine resources
- Webhook validation and defaulting for custom resources
- Integration with Cluster API v1beta2

### Features
- Automated cluster provisioning on evroc Cloud
- Multi-zone failure domain support
- Persistent disk management through inline machine configuration
- Security group and public IP management
- Placement group support for VM spread

[0.1.2]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.1.2
[0.1.1]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.1.1

[Unreleased]: https://github.com/evroc-oss/cluster-api-provider-evroc/compare/v0.11.1...HEAD
[0.1.6]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.1.6
[0.1.14]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.1.14
[0.1.15]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.1.15
[0.1.16]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.1.16
[0.1.17]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.1.17
[0.1.18]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.1.18
[0.1.19]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.1.19
[0.1.20]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.1.20
[0.1.21]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.1.21
[0.1.22]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.1.22
[0.1.23]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.1.23
[0.1.24]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.1.24
[0.1.25]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.1.25
[0.1.26]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.1.26
[0.1.27]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.1.27
[0.1.28]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.1.28
[0.2.0]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.2.0
[0.2.1]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.2.1
[0.3.0]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.3.0
[0.3.1]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.3.1
[0.3.2]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.3.2
[0.3.3]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.3.3
[0.3.4]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.3.4
[0.3.5]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.3.5
[0.4.0]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.4.0
[0.4.1]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.4.1
[0.4.2]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.4.2
[0.5.0]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.5.0
[0.5.1]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.5.1
[0.5.2]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.5.2
[0.5.3]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.5.3
[0.6.0]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.6.0
[0.7.0]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.7.0
[0.7.1]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.7.1

[0.7.2]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.7.2
[0.7.3]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.7.3
[0.7.4]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.7.4
[0.8.0]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.8.0

[0.8.1]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.8.1
[0.9.0]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.9.0
[0.10.0]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.10.0
[0.11.0]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.11.0
[0.11.1]: https://github.com/evroc-oss/cluster-api-provider-evroc/releases/tag/v0.11.1
