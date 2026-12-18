// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2026 evroc

package controller

import (
	"context"
	"errors"
	"testing"

	evroc "github.com/evroc-oss/evroc-go-sdk"
	networkingtypes "github.com/evroc-oss/evroc-go-sdk/types/networking"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	infrav1 "github.com/evroc-oss/cluster-api-provider-evroc/api/v1beta1"
	"github.com/evroc-oss/cluster-api-provider-evroc/internal/cloud"
	"github.com/evroc-oss/cluster-api-provider-evroc/internal/cloud/mocks"
)

// internalLBCluster returns a cluster with an internal control plane load balancer.
func internalLBCluster() *infrav1.EvrocCluster {
	c := &infrav1.EvrocCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-cluster",
			Namespace: "default",
			UID:       "kubernetes-object-uid",
			Annotations: map[string]string{
				clusterOwnershipIDAnnotation:    "test-cluster-abcd1234",
				clusterResourcePrefixAnnotation: "test-cluster-abcd1234",
			},
		},
		Spec: infrav1.EvrocClusterSpec{
			Project:        "test-project",
			Region:         "se-sto",
			FailureDomains: []string{"a", "b"},
			Network: infrav1.NetworkSpec{
				VPCRef:     ptr.To("my-vpc"),
				SubnetRefs: map[string]string{"a": "subnet-a", "b": "/networking/projects/test-project/regions/se-sto/subnets/subnet-b"},
			},
			ControlPlaneConfig: &infrav1.ControlPlaneConfig{
				LoadBalancer: &infrav1.LoadBalancerConfig{Scheme: infrav1.LoadBalancerSchemeInternal},
			},
		},
	}
	return c
}

func subnetWithStack(stack networkingtypes.SubnetSpecStackType) *networkingtypes.Subnet {
	s := &networkingtypes.Subnet{}
	s.Spec.StackType = stack
	s.Spec.VpcRef = "/networking/projects/test-project/regions/se-sto/virtualPrivateClouds/my-vpc"
	return s
}

func subnetIn(vpcRef, zone string) *networkingtypes.Subnet {
	s := subnetWithStack(networkingtypes.SubnetSpecStackTypeDualStack)
	s.Spec.VpcRef = vpcRef
	s.Spec.Placement.Zone = &zone
	return s
}

func TestReconcileAutoCreatedLoadBalancer_InternalFrontendSubnets(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = infrav1.AddToScheme(scheme)
	_ = clusterv1.AddToScheme(scheme)

	tests := []struct {
		name        string
		vpcRef      string
		stackType   string                             // overrides the default dual-stack
		subnetRefs  map[string]string                  // overrides the cluster's subnetRefs
		frontend    map[string]string                  // separate frontend subnets
		noLookup    string                             // a subnet name that must never be looked up
		subnets     map[string]*networkingtypes.Subnet // by bare subnet name; a missing entry fails the lookup
		wantCreate  bool
		wantErr     string
		wantReason  string
		wantMessage string
	}{
		{
			name:     "VPC in another project",
			vpcRef:   "/networking/projects/other/regions/se-sto/virtualPrivateClouds/my-vpc",
			wantErr:  "vpcRef: reference",
			noLookup: "subnet-a",
		},
		{
			name:    "VPC in another region",
			vpcRef:  "/networking/projects/test-project/regions/fr-par/virtualPrivateClouds/my-vpc",
			wantErr: "outside the cluster's project",
		},
		{
			name:   "dual-stack subnets create the load balancer",
			vpcRef: "/networking/projects/test-project/regions/se-sto/virtualPrivateClouds/my-vpc",
			subnets: map[string]*networkingtypes.Subnet{
				"subnet-a": subnetWithStack(networkingtypes.SubnetSpecStackTypeDualStack),
				"subnet-b": subnetWithStack(networkingtypes.SubnetSpecStackTypeDualStack),
			},
			wantCreate: true,
		},
		{
			name: "an IPv6-only subnet is rejected before anything is created",
			subnets: map[string]*networkingtypes.Subnet{
				"subnet-a": subnetWithStack(networkingtypes.SubnetSpecStackTypeDualStack),
				"subnet-b": subnetWithStack(networkingtypes.SubnetSpecStackTypeIpv6Only),
			},
			wantErr:     `subnet "subnet-b" in zone "b" is IPv6-only`,
			wantReason:  infrav1.InvalidConfigurationReason,
			wantMessage: "set frontendIPFamily to IPv6",
		},
		{
			name:      "an ipv6-only cluster accepts IPv6-only and dual-stack subnets",
			stackType: "ipv6-only",
			subnets: map[string]*networkingtypes.Subnet{
				"subnet-a": subnetWithStack(networkingtypes.SubnetSpecStackTypeDualStack),
				"subnet-b": subnetWithStack(networkingtypes.SubnetSpecStackTypeIpv6Only),
			},
			wantCreate: true,
		},
		{
			// A local subnet with the same name must not satisfy this reference.
			name:       "a reference to another project is rejected, not looked up by name",
			subnetRefs: map[string]string{"a": "subnet-a", "b": "/networking/projects/other-project/regions/se-sto/subnets/subnet-b"},
			subnets: map[string]*networkingtypes.Subnet{
				"subnet-a": subnetWithStack(networkingtypes.SubnetSpecStackTypeDualStack),
				"subnet-b": subnetWithStack(networkingtypes.SubnetSpecStackTypeDualStack),
			},
			wantErr:     `outside the cluster's project "test-project" and region "se-sto"`,
			wantReason:  infrav1.InvalidConfigurationReason,
			wantMessage: "other-project",
			noLookup:    "subnet-b",
		},
		{
			name:       "a reference to another region is rejected",
			subnetRefs: map[string]string{"a": "/networking/projects/test-project/regions/fr-par/subnets/subnet-a", "b": "subnet-b"},
			wantErr:    `outside the cluster's project "test-project" and region "se-sto"`,
		},
		{
			name:       "a malformed reference is rejected",
			subnetRefs: map[string]string{"a": "/networking/subnets/subnet-a", "b": "subnet-b"},
			wantErr:    "invalid network reference",
		},
		{
			name: "a failed lookup is an error, not a pass",
			subnets: map[string]*networkingtypes.Subnet{
				"subnet-a": subnetWithStack(networkingtypes.SubnetSpecStackTypeDualStack),
			},
			wantErr: `failed to look up subnet "subnet-b" in zone "b"`,
		},
		{
			name:     "a missing backend subnet is rejected with separate frontend subnets",
			frontend: map[string]string{"a": "vip-a", "b": "vip-b"},
			subnets: map[string]*networkingtypes.Subnet{
				"subnet-a": subnetWithStack(networkingtypes.SubnetSpecStackTypeDualStack),
				"vip-a":    subnetWithStack(networkingtypes.SubnetSpecStackTypeDualStack),
				"vip-b":    subnetWithStack(networkingtypes.SubnetSpecStackTypeDualStack),
			},
			wantErr:    `failed to look up subnet "subnet-b" in zone "b"`,
			wantReason: infrav1.InvalidConfigurationReason,
		},
		{
			name: "a subnet in another VPC is rejected",
			subnets: map[string]*networkingtypes.Subnet{
				"subnet-a": subnetIn("/networking/projects/test-project/regions/se-sto/virtualPrivateClouds/default-se-sto", "a"),
			},
			wantErr:    `subnet "subnet-a" for zone "a" is in VPC`,
			wantReason: infrav1.InvalidConfigurationReason,
		},
		{
			name: "a VPC with the same name in another project is rejected",
			subnets: map[string]*networkingtypes.Subnet{
				"subnet-a": subnetIn("/networking/projects/other/regions/se-sto/virtualPrivateClouds/my-vpc", "a"),
			},
			wantErr: `subnet "subnet-a" for zone "a" is in VPC`,
		},
		{
			name: "a subnet in another zone is rejected",
			subnets: map[string]*networkingtypes.Subnet{
				"subnet-a": subnetIn("my-vpc", "b"),
			},
			wantErr:    `subnet "subnet-a" is in zone "b", but the cluster uses it for zone "a"`,
			wantReason: infrav1.InvalidConfigurationReason,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster := internalLBCluster()
			if tt.vpcRef != "" {
				cluster.Spec.Network.VPCRef = &tt.vpcRef
			}
			if tt.subnetRefs != nil {
				cluster.Spec.Network.SubnetRefs = tt.subnetRefs
			}
			if tt.stackType != "" {
				cluster.Spec.Network.StackType = &tt.stackType
			}
			cluster.Spec.ControlPlaneConfig.LoadBalancer.FrontendNetwork = tt.frontend

			mockClient := new(mocks.MockClient)
			subnets := new(mocks.MockSubnetService)
			for _, name := range []string{"subnet-a", "subnet-b", "vip-a", "vip-b"} {
				if s, ok := tt.subnets[name]; ok {
					subnets.On("Get", mock.Anything, name).Return(s, nil)
				} else {
					subnets.On("Get", mock.Anything, name).Return(nil, errors.New("not found"))
				}
			}
			mockClient.On("Subnets").Return(subnets)

			lbs := new(mocks.MockLoadBalancerService)
			mockClient.On("LoadBalancers").Return(lbs)
			lbs.On("Get", mock.Anything, mock.Anything).Return((*cloud.LoadBalancer)(nil), evroc.ErrNotFound).Once()
			if tt.wantCreate {
				lbs.On("Create", mock.Anything, mock.MatchedBy(func(r *cloud.LoadBalancerCreateRequest) bool {
					return r.Internal && r.ExistingPublicIPID == ""
				})).Return(&cloud.LoadBalancer{Name: "lb", ID: "uid", Internal: true, Status: cloud.LoadBalancerStatusCreating}, nil)
			}

			reconciler := &EvrocClusterReconciler{
				Client: fake.NewClientBuilder().WithScheme(scheme).Build(),
				Scheme: scheme,
			}
			_, err := reconciler.reconcileAutoCreatedLoadBalancer(
				context.Background(), cluster, "test-cluster-abcd1234-cp-lb", mockClient)

			if tt.wantErr == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, tt.wantErr)
			}
			if !tt.wantCreate {
				lbs.AssertNotCalled(t, "Create", mock.Anything, mock.Anything)
			}
			if tt.noLookup != "" {
				subnets.AssertNotCalled(t, "Get", mock.Anything, tt.noLookup)
			}
			if tt.wantReason != "" {
				var cond *clusterv1.Condition
				for i := range cluster.Status.Conditions {
					if cluster.Status.Conditions[i].Type == infrav1.LoadBalancerReadyCondition {
						cond = &cluster.Status.Conditions[i]
					}
				}
				if assert.NotNil(t, cond, "expected the LoadBalancerReady condition to be set") {
					assert.Equal(t, corev1.ConditionFalse, cond.Status)
					assert.Equal(t, tt.wantReason, cond.Reason)
					assert.Contains(t, cond.Message, tt.wantMessage)
				}
			}
		})
	}
}

func TestReconcileAutoCreatedLoadBalancer_NotReady(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = infrav1.AddToScheme(scheme)

	tests := []struct {
		name            string
		reason, message string
		wantSeverity    clusterv1.ConditionSeverity
		wantReason      string
		wantMessage     string
	}{
		{name: "no condition yet", wantSeverity: clusterv1.ConditionSeverityInfo, wantReason: infrav1.LoadBalancerProvisioningReason, wantMessage: "Load balancer is being provisioned"},
		{name: "provisioning", reason: "AttemptingToProvision", message: "Waiting to become ready", wantSeverity: clusterv1.ConditionSeverityInfo, wantReason: "AttemptingToProvision", wantMessage: "Waiting to become ready"},
		{name: "failed", reason: "ProvisioningFailed", message: "Subnet does not exist", wantSeverity: clusterv1.ConditionSeverityError, wantReason: "ProvisioningFailed", wantMessage: "Subnet does not exist"},
		{name: "internal error", reason: "InternalProvisioningFailed", message: "an internal error occurred", wantSeverity: clusterv1.ConditionSeverityWarning, wantReason: "InternalProvisioningFailed", wantMessage: "an internal error occurred"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster := internalLBCluster()
			mockClient := new(mocks.MockClient)
			lbs := new(mocks.MockLoadBalancerService)
			mockClient.On("LoadBalancers").Return(lbs)
			lbs.On("Get", mock.Anything, mock.Anything).Return(&cloud.LoadBalancer{
				Name: "lb", Internal: true, Status: cloud.LoadBalancerStatusCreating, Reason: tt.reason, Message: tt.message,
			}, nil)

			reconciler := &EvrocClusterReconciler{
				Client: fake.NewClientBuilder().WithScheme(scheme).Build(),
				Scheme: scheme,
			}
			result, err := reconciler.reconcileAutoCreatedLoadBalancer(context.Background(), cluster, "lb", mockClient)

			assert.NoError(t, err)
			assert.False(t, result.IsZero(), "must keep retrying")
			if assert.Len(t, cluster.Status.Conditions, 1) {
				cond := cluster.Status.Conditions[0]
				assert.Equal(t, corev1.ConditionFalse, cond.Status)
				assert.Equal(t, tt.wantSeverity, cond.Severity)
				assert.Equal(t, tt.wantReason, cond.Reason)
				assert.Equal(t, tt.wantMessage, cond.Message)
			}
		})
	}
}

// The endpoint is immutable, so it must wait for the cluster's address family.
func TestReconcileAutoCreatedLoadBalancer_InternalEndpointFamily(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = infrav1.AddToScheme(scheme)
	_ = clusterv1.AddToScheme(scheme)

	tests := []struct {
		name         string
		stackType    string
		ipv4, ipv6   string
		family       string
		wantEndpoint string
	}{
		{name: "dual-stack with IPv6 frontend", family: "IPv6", stackType: "dual-stack", ipv6: "fd00::5", wantEndpoint: "fd00::5"},
		{name: "dual-stack uses IPv4", stackType: "dual-stack", ipv4: "10.0.1.5", ipv6: "fd00::5", wantEndpoint: "10.0.1.5"},
		{name: "dual-stack waits for IPv4", stackType: "dual-stack", ipv6: "fd00::5"},
		{name: "ipv6-only uses IPv6", stackType: "ipv6-only", ipv6: "fd00::5", wantEndpoint: "fd00::5"},
		{name: "ipv6-only ignores IPv4", stackType: "ipv6-only", ipv4: "10.0.1.5", ipv6: "fd00::5", wantEndpoint: "fd00::5"},
		{name: "ipv6-only waits for IPv6", stackType: "ipv6-only", ipv4: "10.0.1.5"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster := internalLBCluster()
			cluster.Spec.Network.StackType = &tt.stackType
			cluster.Spec.ControlPlaneConfig.LoadBalancer.FrontendIPFamily = tt.family

			mockClient := new(mocks.MockClient)
			stubSubnets(mockClient)
			lbs := new(mocks.MockLoadBalancerService)
			mockClient.On("LoadBalancers").Return(lbs)
			lbs.On("Get", mock.Anything, mock.Anything).Return(&cloud.LoadBalancer{
				Name: "lb", ID: "uid", Internal: true, Status: cloud.LoadBalancerStatusActive,
				Address: tt.ipv4, IPv6Address: tt.ipv6,
			}, nil)

			reconciler := &EvrocClusterReconciler{
				Client: fake.NewClientBuilder().WithScheme(scheme).Build(),
				Scheme: scheme,
			}
			result, err := reconciler.reconcileAutoCreatedLoadBalancer(
				context.Background(), cluster, "test-cluster-abcd1234-cp-lb", mockClient)

			assert.NoError(t, err)
			assert.Equal(t, tt.wantEndpoint, cluster.Spec.ControlPlaneEndpoint.Host)
			assert.Equal(t, tt.wantEndpoint == "", !result.IsZero(), "requeue only while waiting")
		})
	}
}

// The conventional public IP name may belong to another resource.
func TestCleanupResources_InternalLBLeavesPublicIPs(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = infrav1.AddToScheme(scheme)
	_ = clusterv1.AddToScheme(scheme)

	cluster := internalLBCluster()
	cluster.Status.Resources = &infrav1.ClusterResources{
		LoadBalancer: &infrav1.ManagedLoadBalancer{ID: "test-cluster-abcd1234-cp-lb"},
	}

	mockClient := new(mocks.MockClient)
	stubSubnets(mockClient)
	mockLB := new(mocks.MockLoadBalancerService)
	mockClient.On("LoadBalancers").Return(mockLB)
	mockClient.On("SDKClient").Return(testSDKClientForCluster())
	mockSG := new(mocks.MockSecurityGroupService)
	mockClient.On("SecurityGroups").Return(mockSG)
	expectNoWorkloadResources(mockClient)
	mockSG.On("ListByOwner", mock.Anything, "test-cluster-abcd1234").Return([]string{}, nil)
	mockLB.On("Delete", mock.Anything, "test-cluster-abcd1234-cp-lb", "test-cluster-abcd1234", false).Return(nil)
	mockLB.On("DeletionComplete", mock.Anything, "test-cluster-abcd1234-cp-lb", "test-cluster-abcd1234", false).Return(true, nil)

	reconciler := &EvrocClusterReconciler{
		Client: fake.NewClientBuilder().WithScheme(scheme).Build(),
		Scheme: scheme,
	}

	assert.NoError(t, reconciler.cleanupResources(context.Background(), cluster, mockClient))
	mockLB.AssertExpectations(t)
}

func TestSubnetNameInScope(t *testing.T) {
	tests := []struct {
		name    string
		ref     string
		want    string
		wantErr string
	}{
		{name: "bare name", ref: "my-subnet", want: "my-subnet"},
		{name: "fully-qualified in scope", ref: "/networking/projects/test-project/regions/se-sto/subnets/my-subnet", want: "my-subnet"},
		{name: "other project", ref: "/networking/projects/other/regions/se-sto/subnets/my-subnet", wantErr: "outside the cluster's project"},
		{name: "other region", ref: "/networking/projects/test-project/regions/fr-par/subnets/my-subnet", wantErr: "outside the cluster's project"},
		{name: "wrong resource type", ref: "/networking/projects/test-project/regions/se-sto/virtualPrivateClouds/my-vpc", wantErr: "invalid network reference"},
		{name: "extra segments", ref: "/networking/projects/test-project/regions/se-sto/subnets/my-subnet/extra", wantErr: "invalid network reference"},
		{name: "empty name", ref: "/networking/projects/test-project/regions/se-sto/subnets/", wantErr: "invalid network reference"},
		{name: "relative path", ref: "projects/test-project/subnets/my-subnet", wantErr: "invalid network reference"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := networkNameInScope(tt.ref, "test-project", "se-sto", "subnets")
			if tt.wantErr != "" {
				assert.ErrorContains(t, err, tt.wantErr)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestReconcileAutoCreatedLoadBalancer_SchemeMismatch(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = infrav1.AddToScheme(scheme)
	_ = clusterv1.AddToScheme(scheme)

	external := &cloud.LoadBalancer{Name: "lb", ID: "uid", Address: "203.0.113.7", Status: cloud.LoadBalancerStatusActive}
	internal := &cloud.LoadBalancer{Name: "lb", ID: "uid", Address: "10.0.1.5", Internal: true, Status: cloud.LoadBalancerStatusActive}

	tests := []struct {
		name         string
		cluster      func() *infrav1.EvrocCluster
		existing     *cloud.LoadBalancer // returned by Get; nil means not found
		created      *cloud.LoadBalancer // returned by Create, e.g. the existing LB of a conflict
		wantErr      string
		wantEndpoint string
	}{
		{
			name:     "an internal cluster rejects an existing external load balancer",
			cluster:  internalLBCluster,
			existing: external,
			wantErr:  "already exists with scheme External, but the cluster needs Internal",
		},
		{
			name:    "an internal cluster rejects an external load balancer returned by a conflicting create",
			cluster: internalLBCluster,
			created: external,
			wantErr: "already exists with scheme External, but the cluster needs Internal",
		},
		{
			name: "an external cluster rejects an existing internal load balancer",
			cluster: func() *infrav1.EvrocCluster {
				c := internalLBCluster()
				c.Spec.ControlPlaneConfig = nil
				return c
			},
			existing: internal,
			wantErr:  "already exists with scheme Internal, but the cluster needs External",
		},
		{
			name:         "an internal cluster adopts an existing internal load balancer",
			cluster:      internalLBCluster,
			existing:     internal,
			wantEndpoint: "10.0.1.5",
		},
		{
			name: "an external cluster adopts an existing external load balancer",
			cluster: func() *infrav1.EvrocCluster {
				c := internalLBCluster()
				c.Spec.ControlPlaneConfig = nil
				return c
			},
			existing:     external,
			wantEndpoint: "203.0.113.7",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster := tt.cluster()

			mockClient := new(mocks.MockClient)
			stubSubnets(mockClient)
			lbs := new(mocks.MockLoadBalancerService)
			mockClient.On("LoadBalancers").Return(lbs)
			if tt.existing != nil {
				lbs.On("Get", mock.Anything, mock.Anything).Return(tt.existing, nil)
			} else {
				lbs.On("Get", mock.Anything, mock.Anything).Return((*cloud.LoadBalancer)(nil), evroc.ErrNotFound).Once()
				lbs.On("Create", mock.Anything, mock.Anything).Return(tt.created, nil)
			}

			reconciler := &EvrocClusterReconciler{
				Client: fake.NewClientBuilder().WithScheme(scheme).Build(),
				Scheme: scheme,
			}
			_, err := reconciler.reconcileAutoCreatedLoadBalancer(
				context.Background(), cluster, "test-cluster-abcd1234-cp-lb", mockClient)

			if tt.wantErr != "" {
				assert.ErrorContains(t, err, tt.wantErr)
				assert.Empty(t, cluster.Spec.ControlPlaneEndpoint.Host, "the mismatched load balancer's address must not become the endpoint")
				var reason string
				for _, c := range cluster.Status.Conditions {
					if c.Type == infrav1.LoadBalancerReadyCondition {
						reason = c.Reason
					}
				}
				assert.Equal(t, infrav1.InvalidConfigurationReason, reason)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.wantEndpoint, cluster.Spec.ControlPlaneEndpoint.Host)
		})
	}
}

func TestSeparateIPv6Frontend(t *testing.T) {
	cluster := internalLBCluster()
	cfg := cluster.Spec.ControlPlaneConfig.LoadBalancer
	cfg.FrontendIPFamily = "IPv6"
	cfg.FrontendNetwork = map[string]string{"a": "vip-a", "b": "vip-b"}
	req := buildLoadBalancerCreateRequest(cluster, "lb")
	assert.Equal(t, "dual-stack", req.StackType)
	assert.Equal(t, "subnet-a", req.BackendNetwork.SubnetNames["a"])
	assert.Equal(t, "vip-a", req.FrontendNetwork["a"])
	client := new(mocks.MockClient)
	subnets := new(mocks.MockSubnetService)
	client.On("Subnets").Return(subnets)
	for _, name := range cfg.FrontendNetwork {
		subnets.On("Get", mock.Anything, name).Return(subnetWithStack(networkingtypes.SubnetSpecStackTypeIpv6Only), nil).Once()
	}
	for _, name := range []string{"subnet-a", "subnet-b"} {
		subnets.On("Get", mock.Anything, name).Return(subnetWithStack(networkingtypes.SubnetSpecStackTypeDualStack), nil).Once()
	}
	assert.NoError(t, validateInternalNetworks(context.Background(), cluster.Spec.Project, cluster.Spec.Region, req, client))
	subnets.AssertExpectations(t)
}
