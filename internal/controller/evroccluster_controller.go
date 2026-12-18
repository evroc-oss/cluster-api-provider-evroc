// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2026 evroc

package controller

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"k8s.io/utils/ptr"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	runtimecontroller "sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	evroc "github.com/evroc-oss/evroc-go-sdk"
	"github.com/evroc-oss/evroc-go-sdk/metrics"
	networkingtypes "github.com/evroc-oss/evroc-go-sdk/types/networking"

	infrav1 "github.com/evroc-oss/cluster-api-provider-evroc/api/v1beta1"
	"github.com/evroc-oss/cluster-api-provider-evroc/internal/cloud"
	"github.com/evroc-oss/cluster-api-provider-evroc/internal/controller/helpers"
	capipatch "sigs.k8s.io/cluster-api/util/patch"
)

const (
	clusterFinalizer = "evroccluster.infrastructure.cluster.x-k8s.io"

	// The ownership ID is immutable and independent of cloud resource names.
	// clusterctl move preserves annotations while assigning a new live UID.
	clusterOwnershipIDAnnotation = infrav1.EvrocClusterOwnershipIDAnnotation

	// The resource prefix preserves deterministic cloud resource names across
	// clusterctl move. It is deliberately not used as an ownership identity.
	clusterResourcePrefixAnnotation = "evroccluster.infrastructure.cluster.x-k8s.io/resource-prefix"

	// Set to "true" to delete CSI-provisioned disks together with the cluster.
	// Disks are retained by default because they hold user data.
	deleteCSIDisksAnnotation = infrav1.DeleteCSIDisksAnnotation
)

var errCloudResourcesDeleting = errors.New("cloud resources still deleting")

// EvrocClusterReconciler reconciles an EvrocCluster object
type EvrocClusterReconciler struct {
	client.Client
	Scheme     *runtime.Scheme
	Recorder   record.EventRecorder
	SDKMetrics *metrics.Manager

	// clientFactory builds the cloud client for a cluster. Defaults to
	// cloud.ClientForCluster; tests override it to inject a fake.
	clientFactory clusterClientFactory
}

// clusterClientFactory matches the signature of cloud.ClientForCluster.
type clusterClientFactory func(
	ctx context.Context,
	k8sClient client.Reader,
	secretName, secretNamespace string,
	clusterCtx cloud.ClusterContext,
	m *metrics.Manager,
) (cloud.ClientInterface, error)

func (r *EvrocClusterReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	// Fetch the EvrocCluster instance
	evrocCluster := &infrav1.EvrocCluster{}
	if err := r.Get(ctx, req.NamespacedName, evrocCluster); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	// Check for pause (CAPI contract): check both the annotation on this object
	// and Spec.Paused on the owning Cluster. This must happen BEFORE deletion
	// handling so that clusterctl move does not trigger infrastructure cleanup.
	if helpers.IsPaused(ctx, r.Client, evrocCluster) {
		log.FromContext(ctx).Info("Reconciliation is paused for this object")
		setClusterCondition(evrocCluster, infrav1.PausedCondition, corev1.ConditionTrue, clusterv1.ConditionSeverityNone, infrav1.PausedReason, "Reconciliation is paused")
		if err := r.Status().Update(ctx, evrocCluster); err != nil {
			return ctrl.Result{}, fmt.Errorf("updating paused condition: %w", err)
		}
		return ctrl.Result{}, nil
	}

	// Resolve the cloud client for this cluster from its credentialsRef.
	cloudClient, err := r.resolveCloudClient(ctx, evrocCluster)
	if err != nil {
		// Surface the cause on the object. Without this the controller retries
		// silently and the only clue is in its logs, which looks identical to
		// "still provisioning" from the outside.
		setClusterCondition(evrocCluster, infrav1.ClusterReadyCondition, corev1.ConditionFalse, clusterv1.ConditionSeverityError,
			infrav1.CredentialsNotFoundReason, err.Error())
		credentialErr := fmt.Errorf("resolving cloud credentials: %w", err)
		if statusErr := r.Status().Update(ctx, evrocCluster); statusErr != nil {
			return ctrl.Result{}, errors.Join(credentialErr, fmt.Errorf("updating credential failure condition: %w", statusErr))
		}
		return ctrl.Result{}, credentialErr
	}
	defer cloudClient.Close()

	ownershipInitialized := false
	if evrocCluster.DeletionTimestamp.IsZero() {
		ownershipInitialized, err = ensureOwnershipID(evrocCluster, clusterOwnershipIDAnnotation)
		if err != nil {
			return ctrl.Result{}, err
		}
	}

	// Handle deletion using helper
	if deleting, err := helpers.HandleDeletion(ctx, r.Client, evrocCluster, clusterFinalizer,
		func(ctx context.Context) error {
			return r.cleanupResources(ctx, evrocCluster, cloudClient)
		}); deleting {
		if errors.Is(err, errCloudResourcesDeleting) {
			return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
		}
		return ctrl.Result{}, err
	}

	// Ensure finalizer using helper
	if requeue, err := helpers.EnsureFinalizer(ctx, r.Client, evrocCluster, clusterFinalizer); err != nil {
		return ctrl.Result{}, err
	} else if requeue {
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}
	if ownershipInitialized {
		if err := r.Update(ctx, evrocCluster); err != nil {
			return ctrl.Result{}, fmt.Errorf("persisting cluster ownership ID: %w", err)
		}
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}

	// Handle normal reconciliation
	return r.reconcileNormal(ctx, evrocCluster, cloudClient)
}

func (r *EvrocClusterReconciler) reconcileNormal(ctx context.Context, evrocCluster *infrav1.EvrocCluster, cloudClient cloud.ClientInterface) (_ ctrl.Result, retErr error) {
	log := log.FromContext(ctx)

	// Snapshot the object before mutations. The deferred Patch computes a
	// diff (spec and status separately) and sends a single pair of patches
	// at the end, eliminating intermediate Status().Update() conflicts.
	patchHelper, err := capipatch.NewHelper(evrocCluster, r.Client)
	if err != nil {
		return ctrl.Result{}, err
	}
	defer func() {
		if err := patchHelper.Patch(ctx, evrocCluster); err != nil {
			retErr = errors.Join(retErr, err)
		}
	}()

	log.Info("Reconciling EvrocCluster",
		"project", evrocCluster.Spec.Project,
		"region", evrocCluster.Spec.Region)

	// Mark the Paused condition as False now that reconciliation has resumed.
	setClusterCondition(evrocCluster, infrav1.PausedCondition, corev1.ConditionFalse, clusterv1.ConditionSeverityNone, "Reconciling", "Reconciliation is active")

	// Keep an owned copy of the credential secret so clusterctl move carries the
	// credentials with the cluster, without taking ownership of the user's secret.
	if err := r.ensureCredentialSecretCopy(ctx, evrocCluster); err != nil {
		log.Error(err, "Failed to copy credential secret")
		// Non-fatal: the cluster still reconciles using the referenced secret.
	}

	// Set up failure domains based on the region.
	if err := r.reconcileFailureDomains(evrocCluster); err != nil {
		log.Error(err, "Failed to reconcile failure domains")
		return ctrl.Result{}, err
	}

	// Store resolved network configuration in status.
	evrocCluster.Status.Network.VPCID = resolveVPCName(evrocCluster)
	evrocCluster.Status.Network.StackType = resolveStackType(evrocCluster)
	subnetIDs := make(map[string]string, len(evrocCluster.Spec.FailureDomains))
	for _, zone := range evrocCluster.Spec.FailureDomains {
		subnetIDs[zone] = resolveSubnetName(evrocCluster, zone)
	}
	evrocCluster.Status.Network.SubnetCIDRs = resolveSubnetCIDRs(ctx, evrocCluster, subnetIDs, cloudClient)
	evrocCluster.Status.Network.SubnetIDs = subnetIDs

	// Reconcile the control plane load balancer only when CAPE owns the endpoint.
	if evrocCluster.ShouldManageControlPlaneEndpoint() {
		lbName, err := resolveLoadBalancerName(evrocCluster)
		if err != nil {
			return ctrl.Result{}, err
		}
		result, err := r.reconcileAutoCreatedLoadBalancer(ctx, evrocCluster, lbName, cloudClient)
		if err != nil {
			return r.handleClusterError(ctx, evrocCluster, err)
		}
		if !result.IsZero() {
			return result, nil
		}
	} else {
		log.Info("Control plane endpoint is externally managed; skipping load balancer creation",
			"policy", evrocCluster.Spec.ControlPlaneEndpointPolicy)
	}

	// Reconcile SecurityGroups
	if err := r.reconcileSecurityGroups(ctx, evrocCluster, cloudClient); err != nil {
		log.Error(err, "Failed to reconcile security groups")
		return r.handleClusterError(ctx, evrocCluster, err)
	}

	// Mark infrastructure as provisioned and ready.
	//
	// Most control plane providers (such as CAPPKE2)
	// required Ready=true before they will create control plane machines.
	if evrocCluster.ShouldManageControlPlaneEndpoint() {
		log.Info("EvrocCluster is ready",
			"endpoint", evrocCluster.Spec.ControlPlaneEndpoint.String())
	} else {
		log.Info("EvrocCluster worker infrastructure is ready; control plane endpoint is externally managed")
	}
	evrocCluster.Status.Initialization.Provisioned = ptr.To(true)
	evrocCluster.Status.Initialization.InfrastructureProvisioned = ptr.To(true)
	evrocCluster.Status.Ready = true
	setClusterCondition(evrocCluster, infrav1.ClusterReadyCondition, corev1.ConditionTrue, clusterv1.ConditionSeverityNone,
		infrav1.ClusterReadyReason, "")

	return ctrl.Result{}, nil
}

// resolveLoadBalancerName returns the deterministic LB name for this cluster.
func resolveLoadBalancerName(cluster *infrav1.EvrocCluster) (string, error) {
	prefix, err := clusterResourcePrefix(cluster)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s-cp-lb", prefix), nil
}

// buildLoadBalancerCreateRequest creates a LoadBalancerCreateRequest from the cluster config.
func buildLoadBalancerCreateRequest(cluster *infrav1.EvrocCluster, resourceName string) *cloud.LoadBalancerCreateRequest {
	req := &cloud.LoadBalancerCreateRequest{
		Name:        resourceName,
		Port:        6443,
		BackendPort: 6443,
		Labels:      helpers.ResourceLabels(cluster.Name, clusterOwnershipID(cluster), cluster.Spec.AdditionalLabels),
	}
	if lbCfg := cluster.Spec.ControlPlaneConfig.GetLoadBalancer(); lbCfg != nil {
		if lbCfg.ExistingPublicIPID != nil {
			req.ExistingPublicIPID = *lbCfg.ExistingPublicIPID
		}
		req.AdditionalPorts = lbCfg.AdditionalPorts
		req.Internal = lbCfg.Scheme == infrav1.LoadBalancerSchemeInternal
		if req.Internal {
			req.FrontendNetwork = lbCfg.FrontendNetwork
			req.FrontendIPv6 = internalIPv6(cluster)
		}
	}
	req.StackType = resolveStackType(cluster)

	if vpcName := resolveVPCName(cluster); vpcName != "" {
		bn := &cloud.LoadBalancerBackendNetwork{
			VPCName:     vpcName,
			SubnetNames: make(map[string]string, len(cluster.Spec.FailureDomains)),
		}
		for _, zone := range cluster.Spec.FailureDomains {
			bn.SubnetNames[zone] = resolveSubnetName(cluster, zone)
		}
		req.BackendNetwork = bn
	}

	return req
}

func internalIPv6(cluster *infrav1.EvrocCluster) bool {
	cfg := cluster.Spec.ControlPlaneConfig.GetLoadBalancer()
	return resolveStackType(cluster) == stackTypeIPv6Only || (cfg != nil && cfg.FrontendIPFamily == "IPv6")
}

// Check the subnets before creating any resources, because the networks of a
// load balancer cannot be changed.
func validateInternalNetworks(
	ctx context.Context,
	project, region string,
	req *cloud.LoadBalancerCreateRequest,
	cloudClient cloud.ClientInterface,
) error {
	if req.BackendNetwork == nil {
		return nil
	}
	vpc, err := networkNameInScope(req.BackendNetwork.VPCName, project, region, "virtualPrivateClouds")
	if err != nil {
		return fmt.Errorf("vpcRef: %w", err)
	}
	front := req.FrontendNetwork
	if front == nil {
		front = req.BackendNetwork.SubnetNames
	} else if err := validateInternalSubnets(ctx, project, region, vpc, req.BackendNetwork.SubnetNames, true, cloudClient); err != nil {
		return err
	}
	return validateInternalSubnets(ctx, project, region, vpc, front, req.FrontendIPv6, cloudClient)
}

// validateInternalSubnets checks that each subnet exists in its zone and the
// VPC, and has IPv4 unless allowIPv6Only is set.
func validateInternalSubnets(
	ctx context.Context,
	project, region, vpc string,
	subnets map[string]string,
	allowIPv6Only bool,
	cloudClient cloud.ClientInterface,
) error {
	for _, zone := range slices.Sorted(maps.Keys(subnets)) {
		name, err := networkNameInScope(subnets[zone], project, region, "subnets")
		if err != nil {
			return fmt.Errorf("subnet for zone %q: %w", zone, err)
		}
		subnet, err := cloudClient.Subnets().Get(ctx, name)
		if err != nil {
			return fmt.Errorf("failed to look up subnet %q in zone %q for the internal load balancer: %w", name, zone, err)
		}
		if got, err := networkNameInScope(subnet.Spec.VpcRef, project, region, "virtualPrivateClouds"); err != nil || got != vpc {
			return fmt.Errorf("subnet %q for zone %q is in VPC %q, but the cluster uses VPC %q", name, zone, subnet.Spec.VpcRef, vpc)
		}
		if got := subnet.Spec.Placement.Zone; got != nil && *got != zone {
			return fmt.Errorf("subnet %q is in zone %q, but the cluster uses it for zone %q", name, *got, zone)
		}
		if !allowIPv6Only && subnet.Spec.StackType == networkingtypes.SubnetSpecStackTypeIpv6Only {
			return fmt.Errorf("subnet %q in zone %q is IPv6-only, set frontendIPFamily to IPv6 on dual-stack clusters or use spec.network.stackType %s",
				name, zone, stackTypeIPv6Only)
		}
	}
	return nil
}

// networkNameInScope accepts bare names and validates qualified references
// before the SDK looks up a resource by name in the cluster project.
func networkNameInScope(ref, project, region, collection string) (string, error) {
	if !strings.Contains(ref, "/") {
		return ref, nil
	}
	parts := strings.Split(ref, "/")
	if len(parts) != 8 || parts[0] != "" || parts[1] != "networking" || parts[2] != "projects" ||
		parts[4] != "regions" || parts[6] != collection || parts[7] == "" {
		return "", fmt.Errorf("invalid network reference %q (expected %s)", ref, collection)
	}
	if parts[3] != project || parts[5] != region {
		return "", fmt.Errorf("reference %q is outside the cluster's project %q and region %q", ref, project, region)
	}
	return parts[7], nil
}

// checkLoadBalancerScheme prevents adopting a public endpoint for a private cluster.
func checkLoadBalancerScheme(cluster *infrav1.EvrocCluster, lb *cloud.LoadBalancer) error {
	want := cluster.Spec.ControlPlaneConfig.GetLoadBalancer().GetScheme()
	got := infrav1.LoadBalancerSchemeExternal
	if lb.Internal {
		got = infrav1.LoadBalancerSchemeInternal
	}
	if got != want {
		return fmt.Errorf("load balancer %q already exists with scheme %s, but the cluster needs %s", lb.Name, got, want)
	}
	return nil
}

// loadBalancerNotReady describes why the load balancer is not usable yet.
func loadBalancerNotReady(lb *cloud.LoadBalancer) (severity clusterv1.ConditionSeverity, reason, message string) {
	if lb.Reason == "" {
		return clusterv1.ConditionSeverityInfo, infrav1.LoadBalancerProvisioningReason, "Load balancer is being provisioned"
	}
	switch lb.Reason {
	case "ProvisioningFailed":
		severity = clusterv1.ConditionSeverityError
	case "InternalProvisioningFailed": // an evroc-side error, which may clear up
		severity = clusterv1.ConditionSeverityWarning
	default:
		severity = clusterv1.ConditionSeverityInfo
	}
	return severity, lb.Reason, lb.Message
}

// reconcileAutoCreatedLoadBalancer creates and manages a load balancer for the control plane endpoint.
func (r *EvrocClusterReconciler) reconcileAutoCreatedLoadBalancer(
	ctx context.Context,
	cluster *infrav1.EvrocCluster,
	resourceName string,
	cloudClient cloud.ClientInterface,
) (ctrl.Result, error) {
	log := log.FromContext(ctx)

	// Check cloud API directly — do not use status as source of truth.
	log.V(1).Info("Checking if LoadBalancer exists in cloud", "name", resourceName)
	lb, err := cloudClient.LoadBalancers().Get(ctx, resourceName)
	if err != nil {
		if !cloud.IsNotFoundError(err) {
			return ctrl.Result{}, fmt.Errorf("failed to check for existing load balancer: %w", err)
		}

		// Not found — create.
		log.Info("Creating managed LoadBalancer in cloud", "name", resourceName)
		request := buildLoadBalancerCreateRequest(cluster, resourceName)
		if request.Internal {
			if err := validateInternalNetworks(ctx, cluster.Spec.Project, cluster.Spec.Region, request, cloudClient); err != nil {
				setClusterCondition(cluster, infrav1.LoadBalancerReadyCondition, corev1.ConditionFalse, clusterv1.ConditionSeverityError,
					infrav1.InvalidConfigurationReason, err.Error())
				return ctrl.Result{}, err
			}
		}
		lb, err = cloudClient.LoadBalancers().Create(ctx, request)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to create load balancer: %w", err)
		}
	} else {
		log.Info("Found existing managed LoadBalancer in cloud, will use it", "name", resourceName)
	}

	if err := checkLoadBalancerScheme(cluster, lb); err != nil {
		setClusterCondition(cluster, infrav1.LoadBalancerReadyCondition, corev1.ConditionFalse, clusterv1.ConditionSeverityError,
			infrav1.InvalidConfigurationReason, err.Error())
		return ctrl.Result{}, err
	}

	if lb.Internal && internalIPv6(cluster) {
		lb.Address = lb.IPv6Address
	}

	// Wait for LB to be active and have an address.
	if lb.Address == "" || !lb.IsActive() {
		log.Info("Waiting for LoadBalancer to become active", "name", resourceName, "status", lb.Status)
		severity, reason, message := loadBalancerNotReady(lb)
		setClusterCondition(cluster, infrav1.LoadBalancerReadyCondition, corev1.ConditionFalse, severity, reason, message)
		return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
	}

	return r.useLoadBalancer(ctx, cluster, lb)
}

// useLoadBalancer stores LoadBalancer information in cluster status and sets controlPlaneEndpoint.
func (r *EvrocClusterReconciler) useLoadBalancer(
	_ context.Context,
	cluster *infrav1.EvrocCluster,
	lb *cloud.LoadBalancer,
) (ctrl.Result, error) {
	if lb.Address == "" {
		return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
	}

	// Set controlPlaneEndpoint to the LB address.
	if cluster.Spec.ControlPlaneEndpoint.IsZero() {
		cluster.Spec.ControlPlaneEndpoint = clusterv1.APIEndpoint{
			Host: lb.Address,
			Port: 6443,
		}
	}

	// Store LB info in status.
	if cluster.Status.Resources == nil {
		cluster.Status.Resources = &infrav1.ClusterResources{}
	}

	backendNames := make([]string, len(lb.Backends))
	for i, b := range lb.Backends {
		backendNames[i] = b.Name
	}

	cluster.Status.Resources.LoadBalancer = &infrav1.ManagedLoadBalancer{
		ID:       lb.Name,
		UID:      lb.ID,
		Address:  lb.Address,
		Backends: backendNames,
	}

	setClusterCondition(cluster, infrav1.LoadBalancerReadyCondition, corev1.ConditionTrue, clusterv1.ConditionSeverityNone,
		infrav1.LoadBalancerReadyReason, "Load balancer is active")

	return ctrl.Result{}, nil
}

// reconcileFailureDomains sets up the failure domains based on the spec
func (r *EvrocClusterReconciler) reconcileFailureDomains(evrocCluster *infrav1.EvrocCluster) error {
	// Use zones from spec (simple format: "a", "b", "c")
	// Create a slice of FailureDomain objects (v1beta2 uses list instead of map)
	failureDomains := make([]clusterv1.FailureDomain, 0, len(evrocCluster.Spec.FailureDomains))

	for _, zone := range evrocCluster.Spec.FailureDomains {
		controlPlane := true
		failureDomains = append(failureDomains, clusterv1.FailureDomain{
			Name:         zone,
			ControlPlane: &controlPlane, // All zones can host control plane
		})
	}

	evrocCluster.Status.FailureDomains = failureDomains
	return nil
}

// reconcileSecurityGroups reconciles security groups across all three sections
// (common, controlPlane, worker). Creates inline security groups, tracks existing
// ones in status, and deletes cloud resources for inline SGs removed from the spec.
func (r *EvrocClusterReconciler) reconcileSecurityGroups(ctx context.Context, cluster *infrav1.EvrocCluster, cloudClient cloud.ClientInterface) error {
	log := log.FromContext(ctx)

	// If SG config was removed entirely, clean up all previously managed SGs.
	if cluster.Spec.SecurityGroups == nil {
		if err := r.deleteStaleSecurityGroups(ctx, cluster, cloudClient, nil); err != nil {
			return err
		}
		if cluster.Status.Resources != nil && len(cluster.Status.Resources.SecurityGroups) > 0 {
			cluster.Status.Resources.SecurityGroups = nil
			if err := r.reconcileClusterSecurityGroupsOnVMs(ctx, cluster, cloudClient); err != nil {
				return fmt.Errorf("failed to propagate empty SG list to VMs: %w", err)
			}
		}
		return nil
	}

	managedSGs := make([]infrav1.ManagedSecurityGroup, 0)

	// Compute prefix once if any section has inline SGs.
	sgCfg := cluster.Spec.SecurityGroups
	needsPrefix := (sgCfg.Common != nil && len(sgCfg.Common.InlineSecurityGroups) > 0) ||
		(sgCfg.ControlPlane != nil && len(sgCfg.ControlPlane.InlineSecurityGroups) > 0) ||
		(sgCfg.Worker != nil && len(sgCfg.Worker.InlineSecurityGroups) > 0)

	var prefix string
	if needsPrefix {
		var err error
		prefix, err = clusterResourcePrefix(cluster)
		if err != nil {
			return err
		}
	}

	// Process each section: common, controlPlane, worker.
	sections := []struct {
		role   string
		config *infrav1.SecurityGroupsConfig
	}{
		{"common", sgCfg.Common},
		{"controlPlane", sgCfg.ControlPlane},
		{"worker", sgCfg.Worker},
	}

	for _, section := range sections {
		if section.config == nil {
			continue
		}
		sgs, err := r.reconcileSecurityGroupSection(ctx, cluster, cloudClient, prefix, section.role, section.config)
		if err != nil {
			return err
		}
		managedSGs = append(managedSGs, sgs...)
	}

	// Delete cloud resources for managed SGs that were removed from the spec.
	if err := r.deleteStaleSecurityGroups(ctx, cluster, cloudClient, managedSGs); err != nil {
		return err
	}

	// Update status
	if cluster.Status.Resources == nil {
		cluster.Status.Resources = &infrav1.ClusterResources{}
	}
	cluster.Status.Resources.SecurityGroups = managedSGs

	// Update VMs that inherit cluster security groups.
	if err := r.reconcileClusterSecurityGroupsOnVMs(ctx, cluster, cloudClient); err != nil {
		return fmt.Errorf("failed to propagate cluster SGs to VMs: %w", err)
	}

	log.Info("Reconciled security groups", "count", len(managedSGs))
	return nil
}

// reconcileSecurityGroupSection reconciles a single SG section (common/controlPlane/worker).
func (r *EvrocClusterReconciler) reconcileSecurityGroupSection(
	ctx context.Context,
	cluster *infrav1.EvrocCluster,
	cloudClient cloud.ClientInterface,
	prefix, role string,
	sgConfig *infrav1.SecurityGroupsConfig,
) ([]infrav1.ManagedSecurityGroup, error) {
	log := log.FromContext(ctx)
	var managed []infrav1.ManagedSecurityGroup

	for _, inlineSG := range sgConfig.InlineSecurityGroups {
		sgName := fmt.Sprintf("%s-%s", prefix, inlineSG.Name)
		sdkRules := helpers.ConvertSecurityGroupRulesToSDK(inlineSG.Rules)

		exists, err := cloudClient.SecurityGroups().Exists(ctx, sgName)
		if err != nil {
			return nil, fmt.Errorf("failed to check security group existence: %w", err)
		}

		if !exists {
			log.Info("Creating inline security group", "name", sgName, "role", role, "rules", len(inlineSG.Rules))
			_, err := cloudClient.SecurityGroups().Create(ctx, sgName, sdkRules, helpers.ResourceLabels(cluster.Name, clusterOwnershipID(cluster), cluster.Spec.AdditionalLabels), resolveVPCName(cluster))
			if err != nil {
				return nil, fmt.Errorf("failed to create security group %s: %w", sgName, err)
			}
		} else {
			log.V(1).Info("Updating inline security group", "name", sgName, "role", role, "rules", len(inlineSG.Rules))
			existingSG, err := cloudClient.SecurityGroups().Get(ctx, sgName)
			if err != nil {
				return nil, fmt.Errorf("failed to get security group %s: %w", sgName, err)
			}
			existingSG.Spec.Rules = &sdkRules
			_, err = cloudClient.SecurityGroups().Update(ctx, sgName, existingSG)
			if err != nil {
				return nil, fmt.Errorf("failed to update security group %s: %w", sgName, err)
			}
		}

		managed = append(managed, infrav1.ManagedSecurityGroup{
			ID: sgName, Managed: true, Role: role,
		})
	}

	for _, existingID := range sgConfig.ExistingIDs {
		exists, err := cloudClient.SecurityGroups().Exists(ctx, existingID)
		if err != nil {
			return nil, fmt.Errorf("failed to check existing security group %s: %w", existingID, err)
		}
		if !exists {
			return nil, fmt.Errorf("existing security group %s not found", existingID)
		}

		managed = append(managed, infrav1.ManagedSecurityGroup{
			ID: existingID, Managed: false, Role: role,
		})
	}

	return managed, nil
}

// deleteStaleSecurityGroups removes cloud resources for managed SGs that exist in the
// old status but are no longer in the desired list. This prevents orphaned cloud
// resources when a user removes an inline SG from the spec.
func (r *EvrocClusterReconciler) deleteStaleSecurityGroups(ctx context.Context, cluster *infrav1.EvrocCluster, cloudClient cloud.ClientInterface, desired []infrav1.ManagedSecurityGroup) error {
	if cluster.Status.Resources == nil {
		return nil
	}

	log := log.FromContext(ctx)

	desiredNames := make(map[string]bool, len(desired))
	for _, sg := range desired {
		desiredNames[sg.ID] = true
	}

	for _, old := range cluster.Status.Resources.SecurityGroups {
		if !old.Managed {
			continue // never delete externally-managed SGs
		}
		if desiredNames[old.ID] {
			continue // still desired
		}
		log.Info("Deleting stale managed security group", "name", old.ID)
		if err := cloudClient.SecurityGroups().Delete(ctx, old.ID); err != nil {
			if !helpers.IsNotFoundError(err) {
				return fmt.Errorf("failed to delete stale security group %s: %w", old.ID, err)
			}
		}
	}
	return nil
}

// reconcileClusterSecurityGroupsOnVMs triggers a reconcile of machines that inherit
// cluster security groups by annotating them. The actual SG update is performed
// by the machine controller's reconcileVMSecurityGroups, which is the single owner
// of VM security group state.
func (r *EvrocClusterReconciler) reconcileClusterSecurityGroupsOnVMs(ctx context.Context, cluster *infrav1.EvrocCluster, _ cloud.ClientInterface) error {
	log := log.FromContext(ctx)

	// Use the CAPI cluster name label (set by CAPI on infra objects) rather
	// than assuming the EvrocCluster name matches the CAPI Cluster name.
	clusterName := cluster.Name
	if name, ok := cluster.Labels[clusterv1.ClusterNameLabel]; ok && name != "" {
		clusterName = name
	}

	machineList := &infrav1.EvrocMachineList{}
	if err := r.List(ctx, machineList, client.InNamespace(cluster.Namespace), client.MatchingLabels{
		clusterv1.ClusterNameLabel: clusterName,
	}); err != nil {
		return fmt.Errorf("failed to list machines: %w", err)
	}

	touchedCount := 0
	for i := range machineList.Items {
		machine := &machineList.Items[i]

		if machine.Spec.NetworkingConfig == nil ||
			machine.Spec.NetworkingConfig.SecurityGroups == nil ||
			!machine.Spec.NetworkingConfig.SecurityGroups.InheritFromCluster {
			continue
		}

		if machine.Status.MachineID == "" {
			continue
		}

		// Annotate the machine to trigger a reconcile by the machine controller,
		// which owns the actual UpdateSecurityGroups call.
		annotations := machine.GetAnnotations()
		if annotations == nil {
			annotations = map[string]string{}
		}
		annotations["infrastructure.cluster.x-k8s.io/sg-sync"] = cluster.ResourceVersion
		machine.SetAnnotations(annotations)
		if err := r.Update(ctx, machine); err != nil {
			log.Error(err, "Failed to trigger machine SG reconcile", "machine", machine.Name)
			continue
		}
		touchedCount++
	}

	if touchedCount > 0 {
		log.Info("Triggered SG reconcile on machines", "count", touchedCount)
	}

	return nil
}

// clusterSecurityGroupNamesForRole returns SG names for a machine based on its role.
// Control plane machines get "common" + "controlPlane" SGs.
// Worker machines get "common" + "worker" SGs.
func clusterSecurityGroupNamesForRole(cluster *infrav1.EvrocCluster, isControlPlane bool) []string {
	if cluster == nil || cluster.Status.Resources == nil {
		return nil
	}

	roleFilter := "worker"
	if isControlPlane {
		roleFilter = "controlPlane"
	}

	var names []string
	for _, sg := range cluster.Status.Resources.SecurityGroups {
		if sg.Role == "common" || sg.Role == roleFilter {
			names = append(names, sg.ID)
		}
	}
	return names
}

// cleanupResources deletes cloud resources that were created and owned by CAPI.
// External resources (managed=false) are not deleted.
//
// This function is non-blocking: it fires off delete requests, then checks if
// resources still exist. If any resource is still being deleted, it returns an
// error so the controller requeues without blocking other reconciles.
func (r *EvrocClusterReconciler) cleanupResources(ctx context.Context, cluster *infrav1.EvrocCluster, cloudClient cloud.ClientInterface) error {
	log := log.FromContext(ctx)

	// Teardown must not rely on EvrocCluster status: clusterctl move recreates
	// the object without status, and an orphaned cluster has none. Resources are
	// found by the stable capi_cluster-id ownership label and by the
	// deterministic LB name, both derived from the cluster (not its status).
	clusterID := clusterOwnershipID(cluster)
	if clusterID == "" {
		return fmt.Errorf("cluster %s/%s has no ownership ID", cluster.Namespace, cluster.Name)
	}

	var errs []error
	var stillDeleting []string

	// Resources the CCM and CSI drivers created inside the workload cluster
	// carry managed-by=<ownership ID>. The drivers are gone with the nodes, so
	// the provider removes them (see README "Cluster ownership ID").
	shouldDeleteDisks := cluster.Annotations[deleteCSIDisksAnnotation] == "true" // validated by the webhook
	areChileResourcesLeft, err := cloudClient.WorkloadResources().Cleanup(ctx, clusterID, shouldDeleteDisks)
	if err != nil {
		errs = append(errs, fmt.Errorf("failed to clean up workload driver resources: %w", err))
	}
	if areChileResourcesLeft {
		stillDeleting = append(stillDeleting, "driver resources labelled managed-by="+clusterID)
	}

	if cluster.ShouldManageControlPlaneEndpoint() {
		pendingLB, err := r.cleanupLB(ctx, cluster, clusterID, cloudClient)
		if err != nil {
			errs = append(errs, err)
		}
		stillDeleting = append(stillDeleting, pendingLB...)
	}

	pendingSGs, err := r.cleanupSGs(ctx, clusterID, cloudClient)
	if err != nil {
		errs = append(errs, err)
	}
	stillDeleting = append(stillDeleting, pendingSGs...)

	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	if len(stillDeleting) > 0 {
		log.Info("Waiting for cloud resources to finish deleting", "resources", stillDeleting)
		return fmt.Errorf("%w: %s", errCloudResourcesDeleting, strings.Join(stillDeleting, ", "))
	}

	return nil
}

// cleanupLB deletes the managed LoadBalancer and its sub-resources when the
// cluster owns its control-plane endpoint. The LB name is deterministic; its
// sub-resources (BackendPool, BackendService, L4Route, PublicIP) are found by
// the capi_cluster-id label, so every one is removed regardless of how many
// ports the load balancer had.
//
// It returns the cloud resource names still being deleted.
func (r *EvrocClusterReconciler) cleanupLB(ctx context.Context, cluster *infrav1.EvrocCluster, clusterID string, cloudClient cloud.ClientInterface) ([]string, error) {
	var stillDeleting []string
	var errs []error

	lbName, err := resolveLoadBalancerName(cluster)
	if err != nil {
		return nil, fmt.Errorf("resolving load balancer name for cleanup: %w", err)
	}

	// Only delete public IPs allocated by this provider.
	deletePublicIP := true
	if lbCfg := cluster.Spec.ControlPlaneConfig.GetLoadBalancer(); lbCfg != nil &&
		(lbCfg.Scheme == infrav1.LoadBalancerSchemeInternal ||
			lbCfg.ExistingPublicIPID != nil && *lbCfg.ExistingPublicIPID != "") {
		deletePublicIP = false
	}
	log.FromContext(ctx).Info("Deleting LoadBalancer", "id", lbName)
	if err := cloudClient.LoadBalancers().Delete(ctx, lbName, clusterID, deletePublicIP); err != nil {
		if !cloud.IsNotFoundError(err) {
			errs = append(errs, fmt.Errorf("failed to delete managed LoadBalancer %s: %w", lbName, err))
		}
	}
	// Hold the finalizer until every sub-resource is gone, not just until
	// the deletes are issued.
	if done, err := cloudClient.LoadBalancers().DeletionComplete(ctx, lbName, clusterID, deletePublicIP); err != nil {
		errs = append(errs, fmt.Errorf("failed to check LoadBalancer deletion for cluster %s: %w", cluster.UID, err))
	} else if !done {
		stillDeleting = append(stillDeleting, "LoadBalancer/"+lbName)
	}

	return stillDeleting, errors.Join(errs...)
}

// cleanupSGs deletes managed SecurityGroups by ownership label. Only SGs the
// provider created carry capi_cluster-id, so externally-managed SGs are never
// selected. This works even when status is empty (post-move / orphan).
//
// It returns the names of owned security groups that still remain.
func (r *EvrocClusterReconciler) cleanupSGs(ctx context.Context, clusterID string, cloudClient cloud.ClientInterface) ([]string, error) {
	var errs []error

	sgNames, err := cloudClient.SecurityGroups().ListByOwner(ctx, clusterID)
	if err != nil {
		return nil, fmt.Errorf("failed to list security groups for cleanup: %w", err)
	}
	for _, name := range sgNames {
		log.FromContext(ctx).Info("Deleting managed SecurityGroup", "id", name)
		if err := cloudClient.SecurityGroups().Delete(ctx, name); err != nil {
			if !cloud.IsNotFoundError(err) {
				errs = append(errs, fmt.Errorf("failed to delete managed SecurityGroup %s: %w", name, err))
			}
		}
	}
	// Hold the finalizer until no owned SGs remain.
	remaining, err := cloudClient.SecurityGroups().ListByOwner(ctx, clusterID)
	if err != nil {
		errs = append(errs, fmt.Errorf("failed to recheck security groups for cleanup: %w", err))
		return nil, errors.Join(errs...)
	}
	var stillDeleting []string
	for _, name := range remaining {
		stillDeleting = append(stillDeleting, "SecurityGroup/"+name)
	}

	return stillDeleting, errors.Join(errs...)
}

// resolveCloudClient returns a cloud client for the given cluster, built from
// the secret named by the cluster's mandatory CredentialsRef.
func (r *EvrocClusterReconciler) resolveCloudClient(ctx context.Context, cluster *infrav1.EvrocCluster) (cloud.ClientInterface, error) {
	secretKey := types.NamespacedName{Namespace: cluster.Namespace}
	if ref := cluster.Spec.CredentialsRef; ref != nil {
		secretKey.Name = ref.Name
	}
	clusterCtx := cloud.ClusterContext{
		Project:      cluster.Spec.Project,
		Region:       cluster.Spec.Region,
		APIBaseURL:   cluster.Spec.Endpoints.GetAPIBaseURL(),
		AuthTokenURL: cluster.Spec.Endpoints.GetAuthTokenURL(),
		ClientID:     cluster.Spec.Endpoints.GetClientID(),
	}
	factory := r.clientFactory
	if factory == nil {
		factory = cloud.ClientForCluster
	}
	cloudClient, err := factory(ctx, r.Client, secretKey.Name, secretKey.Namespace, clusterCtx, r.SDKMetrics)
	if !apierrors.IsNotFound(err) {
		return cloudClient, err
	}

	// clusterctl move carries the owned copy, while the user-managed source
	// secret may not exist in the target management cluster.
	copyKey := credentialSecretCopyKey(cluster)
	cloudClient, copyErr := factory(ctx, r.Client, copyKey.Name, copyKey.Namespace, clusterCtx, r.SDKMetrics)
	if apierrors.IsNotFound(copyErr) {
		return nil, err
	}
	return cloudClient, copyErr
}

// credentialSecretCopyKey identifies the owned credential copy in the same
// namespace as the EvrocCluster so it can be included in clusterctl move.
func credentialSecretCopyKey(cluster *infrav1.EvrocCluster) types.NamespacedName {
	return types.NamespacedName{Name: cluster.Name + "-evroc-credentials", Namespace: cluster.Namespace}
}

// ensureCredentialSecretCopy copies the secret named by credentialsRef into a
// per-cluster secret that this EvrocCluster owns. The copy, rather than the
// user-managed source, moves with and is garbage-collected with the cluster.
func (r *EvrocClusterReconciler) ensureCredentialSecretCopy(ctx context.Context, cluster *infrav1.EvrocCluster) error {
	ref := cluster.Spec.CredentialsRef
	if ref == nil {
		return nil // defensive: the webhook rejects a cluster without credentialsRef
	}

	ns := cluster.Namespace

	src := &corev1.Secret{}
	if err := r.Get(ctx, types.NamespacedName{Name: ref.Name, Namespace: ns}, src); err != nil {
		if apierrors.IsNotFound(err) {
			// The source is not moved because it is user-managed. Keep using the
			// owned copy transferred with the cluster when it is available.
			if copyErr := r.Get(ctx, credentialSecretCopyKey(cluster), &corev1.Secret{}); copyErr == nil {
				return nil
			}
		}
		return fmt.Errorf("failed to get credential secret %s/%s: %w", ns, ref.Name, err)
	}

	copyKey := credentialSecretCopyKey(cluster)
	gvk := infrav1.GroupVersion.WithKind("EvrocCluster")
	desired := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      copyKey.Name,
			Namespace: copyKey.Namespace,
			Labels:    map[string]string{clusterv1.ClusterNameLabel: cluster.Name},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: gvk.GroupVersion().String(),
				Kind:       gvk.Kind,
				Name:       cluster.Name,
				UID:        cluster.UID,
			}},
		},
		Type: src.Type,
		Data: src.Data,
	}

	existing := &corev1.Secret{}
	err := r.Get(ctx, copyKey, existing)
	if apierrors.IsNotFound(err) {
		if err := r.Create(ctx, desired); err != nil {
			return fmt.Errorf("failed to create credential secret copy: %w", err)
		}
		log.FromContext(ctx).Info("Copied credential secret for this cluster",
			"from", ns+"/"+ref.Name, "to", desired.Namespace+"/"+desired.Name)
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to get credential secret copy: %w", err)
	}

	// Keep the copy in step with the source.
	if !reflect.DeepEqual(existing.Data, desired.Data) {
		existing.Data = desired.Data
		if err := r.Update(ctx, existing); err != nil {
			return fmt.Errorf("failed to update credential secret copy: %w", err)
		}
		log.FromContext(ctx).Info("Refreshed credential secret copy", "secret", desired.Namespace+"/"+desired.Name)
	}
	return nil
}

// clusterResourcePrefix returns the stable prefix for cluster-level cloud resources.
// The annotation survives clusterctl move, where the UID changes and status is
// not transferred. Existing clusters recover the prefix from their managed LB.
func clusterResourcePrefix(cluster *infrav1.EvrocCluster) (string, error) {
	if prefix := cluster.Annotations[clusterResourcePrefixAnnotation]; prefix != "" {
		return prefix, nil
	}
	if cluster.Status.Resources != nil && cluster.Status.Resources.LoadBalancer != nil {
		if lbName := cluster.Status.Resources.LoadBalancer.ID; strings.HasSuffix(lbName, "-cp-lb") {
			prefix := strings.TrimSuffix(lbName, "-cp-lb")
			// reconcileNormal's deferred patchHelper.Patch persists this annotation.
			setClusterResourcePrefixAnnotation(cluster, prefix)
			return prefix, nil
		}
	}
	if cluster.UID == "" {
		return "", fmt.Errorf("cluster %s/%s has empty UID, cannot generate unique resource prefix", cluster.Namespace, cluster.Name)
	}
	uidPrefix := string(cluster.UID)
	if len(uidPrefix) > 8 {
		uidPrefix = uidPrefix[:8]
	}
	prefix := fmt.Sprintf("%s-%s", cluster.Name, uidPrefix)
	setClusterResourcePrefixAnnotation(cluster, prefix)
	return prefix, nil
}

func setClusterResourcePrefixAnnotation(cluster *infrav1.EvrocCluster, prefix string) {
	if cluster.Annotations == nil {
		cluster.Annotations = map[string]string{}
	}
	cluster.Annotations[clusterResourcePrefixAnnotation] = prefix
}

func clusterOwnershipID(cluster *infrav1.EvrocCluster) string {
	if cluster == nil {
		return ""
	}
	return cluster.Annotations[clusterOwnershipIDAnnotation]
}

// ensureOwnershipID persists the object's original UID as its immutable cloud
// ownership identity. The annotation, unlike metadata.uid, survives a move.
func ensureOwnershipID(obj client.Object, annotation string) (bool, error) {
	if obj.GetAnnotations()[annotation] != "" {
		return false, nil
	}
	annotations := obj.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	// A generated UUID keeps the ownership contract independent of Kubernetes
	// UID semantics and remains safely within the cloud label value limit.
	annotations[annotation] = uuid.NewString()
	obj.SetAnnotations(annotations)
	return true, nil
}

// handleClusterError sets the cluster's Ready condition to False with a
// reason matching the error class. Persistence is handled by the deferred
// patch helper in reconcileNormal.
func (r *EvrocClusterReconciler) handleClusterError(ctx context.Context, evrocCluster *infrav1.EvrocCluster, err error) (ctrl.Result, error) {
	evrocCluster.Status.Ready = false

	return helpers.HandleCloudError(ctx, evrocCluster, r.Recorder, err,
		infrav1.ClusterReconciliationFailedReason,
		fmt.Sprintf("Failed to reconcile cluster: %v", err),
		func(reason, message string) {
			setClusterCondition(evrocCluster, infrav1.ClusterReadyCondition, corev1.ConditionFalse, clusterv1.ConditionSeverityError, reason, message)
		})
}

// setClusterCondition sets or updates a condition on the cluster's status.
func setClusterCondition(cluster *infrav1.EvrocCluster, condType clusterv1.ConditionType, status corev1.ConditionStatus, severity clusterv1.ConditionSeverity, reason, message string) {
	now := metav1.Now()
	newCond := clusterv1.Condition{
		Type:               condType,
		Status:             status,
		LastTransitionTime: now,
		Reason:             reason,
		Message:            message,
		Severity:           severity,
	}
	for i, c := range cluster.Status.Conditions {
		if c.Type == condType {
			if c.Status == status {
				newCond.LastTransitionTime = c.LastTransitionTime
			}
			cluster.Status.Conditions[i] = newCond
			return
		}
	}
	cluster.Status.Conditions = append(cluster.Status.Conditions, newCond)
}

// resolveVPCName returns the VPC name from the cluster spec, or empty string for default VPC.
func resolveVPCName(cluster *infrav1.EvrocCluster) string {
	if cluster.Spec.Network.VPCRef != nil {
		return *cluster.Spec.Network.VPCRef
	}
	return ""
}

// resolveSubnetName returns the subnet name for a given zone,
// using SubnetRefs if specified, or the default naming convention.
func resolveSubnetName(cluster *infrav1.EvrocCluster, zone string) string {
	if name, ok := cluster.Spec.Network.SubnetRefs[zone]; ok {
		return name
	}
	return fmt.Sprintf("default-%s-%s", cluster.Spec.Region, zone)
}

// resolveSubnetCIDRs looks up each zone's subnet CIDRs. A failed lookup is
// logged and keeps what was known before, so it never blocks the reconcile.
func resolveSubnetCIDRs(
	ctx context.Context,
	cluster *infrav1.EvrocCluster,
	subnetIDs map[string]string,
	cloudClient cloud.ClientInterface,
) map[string]infrav1.SubnetCIDRs {
	log := log.FromContext(ctx)
	prevIDs := cluster.Status.Network.SubnetIDs
	prevCIDRs := cluster.Status.Network.SubnetCIDRs

	cidrs := make(map[string]infrav1.SubnetCIDRs, len(subnetIDs))
	for zone, name := range subnetIDs {
		prev, known := prevCIDRs[zone]
		known = known && prevIDs[zone] == name
		// Neither block changes once set, so skip subnets already fully known.
		if known && prev.IPv6CIDRBlock != "" {
			cidrs[zone] = prev
			continue
		}
		// subnetRefs may hold a fully-qualified ref, but Get takes a bare name.
		subnet, err := cloudClient.Subnets().Get(ctx, evroc.NameFromRef(name))
		if err != nil {
			log.Error(err, "Failed to look up subnet CIDRs", "zone", zone, "subnet", name)
			if known {
				cidrs[zone] = prev
			}
			continue
		}
		var c infrav1.SubnetCIDRs
		if subnet.Spec.Ipv4CidrBlock != nil {
			c.IPv4CIDRBlock = *subnet.Spec.Ipv4CidrBlock
		}
		if subnet.Status.AssignedIPv6GUABlock != nil {
			c.IPv6CIDRBlock = *subnet.Status.AssignedIPv6GUABlock
		}
		cidrs[zone] = c
	}
	return cidrs
}

// stackTypeIPv6Only is the NetworkSpec.StackType of a cluster without IPv4.
const stackTypeIPv6Only = "ipv6-only"

// resolveStackType returns the cluster's stack type, defaulting to dual-stack
// when unset (matches the kubebuilder default on NetworkSpec.StackType).
func resolveStackType(cluster *infrav1.EvrocCluster) string {
	if cluster.Spec.Network.StackType != nil {
		return *cluster.Spec.Network.StackType
	}
	return "dual-stack"
}

// SetupWithManager sets up the controller with the Manager.
func (r *EvrocClusterReconciler) SetupWithManager(ctx context.Context, mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&infrav1.EvrocCluster{}).
		WithOptions(runtimecontroller.Options{MaxConcurrentReconciles: maxConcurrentReconciles}).
		// Re-reconcile EvrocCluster if its CredentialRef secret changes.
		Watches(
			&corev1.Secret{},
			handler.EnqueueRequestsFromMapFunc(r.secretToCluster),
		).
		Watches(
			&infrav1.EvrocMachine{},
			handler.EnqueueRequestsFromMapFunc(r.machineToCluster),
		).
		Watches(
			&clusterv1.Cluster{},
			handler.EnqueueRequestsFromMapFunc(r.capiClusterToEvrocCluster),
		).
		Complete(r)
}

func (r *EvrocClusterReconciler) secretToCluster(ctx context.Context, obj client.Object) []reconcile.Request {
	secret, ok := obj.(*corev1.Secret)
	if !ok {
		return nil
	}
	clusterlist := &infrav1.EvrocClusterList{}
	if err := r.List(ctx, clusterlist, client.InNamespace(secret.Namespace)); err != nil {
		return nil
	}
	var reqs []reconcile.Request
	for i := range clusterlist.Items {
		cluster := &clusterlist.Items[i]
		if ref := cluster.Spec.CredentialsRef; ref != nil && ref.Name == secret.Name {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(cluster)})
			continue
		}
	}
	return reqs
}

// capiClusterToEvrocCluster maps a CAPI Cluster event to the associated EvrocCluster.
// This is required so the controller is notified when the Cluster is unpaused
// after clusterctl move.
func (r *EvrocClusterReconciler) capiClusterToEvrocCluster(_ context.Context, obj client.Object) []reconcile.Request {
	cluster, ok := obj.(*clusterv1.Cluster)
	if !ok {
		return nil
	}
	ref := cluster.Spec.InfrastructureRef
	if ref.Kind != "EvrocCluster" || ref.Name == "" {
		return nil
	}
	return []reconcile.Request{
		{NamespacedName: types.NamespacedName{Name: ref.Name, Namespace: cluster.Namespace}},
	}
}

// machineToCluster maps an EvrocMachine event to its owning EvrocCluster.
// It resolves the CAPI Cluster's InfrastructureRef to find the correct
// EvrocCluster name, rather than assuming it matches the CAPI Cluster name.
func (r *EvrocClusterReconciler) machineToCluster(ctx context.Context, obj client.Object) []reconcile.Request {
	clusterName, ok := obj.GetLabels()[clusterv1.ClusterNameLabel]
	if !ok || clusterName == "" {
		return nil
	}

	capiCluster := &clusterv1.Cluster{}
	if err := r.Get(ctx, types.NamespacedName{
		Name:      clusterName,
		Namespace: obj.GetNamespace(),
	}, capiCluster); err != nil {
		return nil
	}

	infraName := capiCluster.Spec.InfrastructureRef.Name
	if infraName == "" {
		return nil
	}

	return []reconcile.Request{
		{
			NamespacedName: types.NamespacedName{
				Name:      infraName,
				Namespace: obj.GetNamespace(),
			},
		},
	}
}
