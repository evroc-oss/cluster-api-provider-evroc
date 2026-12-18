// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2026 evroc

package webhooks

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/utils/ptr"

	infrav1 "github.com/evroc-oss/cluster-api-provider-evroc/api/v1beta1"
)

func clusterWithLoadBalancer(lbCfg *infrav1.LoadBalancerConfig, vpc string) *infrav1.EvrocCluster {
	c := &infrav1.EvrocCluster{Spec: infrav1.EvrocClusterSpec{
		Project:        "test-project",
		Region:         "se-sto",
		FailureDomains: []string{"a", "b", "c"},
		CredentialsRef: &infrav1.SecretReference{Name: "test-creds"},
	}}
	if vpc != "" {
		c.Spec.Network.VPCRef = ptr.To(vpc)
	}
	if lbCfg != nil {
		c.Spec.ControlPlaneConfig = &infrav1.ControlPlaneConfig{LoadBalancer: lbCfg}
	}
	return c
}

func TestEvrocClusterValidateCreate_InternalLoadBalancer(t *testing.T) {
	internal := infrav1.LoadBalancerSchemeInternal

	tests := []struct {
		name    string
		cluster *infrav1.EvrocCluster
		wantErr string
	}{
		{
			name:    "internal with a VPC",
			cluster: clusterWithLoadBalancer(&infrav1.LoadBalancerConfig{Scheme: internal}, "my-vpc"),
		},
		{
			name:    "internal without a VPC",
			cluster: clusterWithLoadBalancer(&infrav1.LoadBalancerConfig{Scheme: internal}, ""),
			wantErr: "vpcRef must be set for an internal load balancer",
		},
		{
			name: "internal with an existing public IP",
			cluster: clusterWithLoadBalancer(
				&infrav1.LoadBalancerConfig{Scheme: internal, ExistingPublicIPID: ptr.To("ip")}, "my-vpc"),
			wantErr: "an internal load balancer has no public IP",
		},
		{
			name: "external with an existing public IP and no VPC",
			cluster: clusterWithLoadBalancer(
				&infrav1.LoadBalancerConfig{Scheme: infrav1.LoadBalancerSchemeExternal, ExistingPublicIPID: ptr.To("ip")}, ""),
		},
		{
			name: "internal is not checked when another component owns the endpoint",
			cluster: func() *infrav1.EvrocCluster {
				c := clusterWithLoadBalancer(&infrav1.LoadBalancerConfig{Scheme: internal}, "")
				c.Spec.ControlPlaneEndpointPolicy = infrav1.EndpointExternal
				return c
			}(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := clusterValidator.ValidateCreate(context.Background(), tt.cluster)
			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			assert.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestEvrocClusterValidateUpdate_LoadBalancerSchemeImmutable(t *testing.T) {
	withScheme := func(scheme infrav1.LoadBalancerScheme) *infrav1.EvrocCluster {
		return clusterWithLoadBalancer(&infrav1.LoadBalancerConfig{Scheme: scheme}, "my-vpc")
	}

	tests := []struct {
		name    string
		oldC    *infrav1.EvrocCluster
		newC    *infrav1.EvrocCluster
		wantErr bool
	}{
		{name: "unchanged internal", oldC: withScheme(infrav1.LoadBalancerSchemeInternal), newC: withScheme(infrav1.LoadBalancerSchemeInternal)},
		{name: "unset is external", oldC: withScheme(""), newC: withScheme(infrav1.LoadBalancerSchemeExternal)},
		{name: "no config is external", oldC: clusterWithLoadBalancer(nil, "my-vpc"), newC: withScheme(infrav1.LoadBalancerSchemeExternal)},
		{name: "external to internal", oldC: withScheme(infrav1.LoadBalancerSchemeExternal), newC: withScheme(infrav1.LoadBalancerSchemeInternal), wantErr: true},
		{name: "internal to external", oldC: withScheme(infrav1.LoadBalancerSchemeInternal), newC: withScheme(infrav1.LoadBalancerSchemeExternal), wantErr: true},
		{name: "default to internal", oldC: clusterWithLoadBalancer(nil, "my-vpc"), newC: withScheme(infrav1.LoadBalancerSchemeInternal), wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := clusterValidator.ValidateUpdate(context.Background(), tt.oldC, tt.newC)
			if tt.wantErr {
				assert.ErrorContains(t, err, "scheme is immutable")
				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestEvrocClusterValidateUpdate_AddFailureDomain(t *testing.T) {
	internal := &infrav1.LoadBalancerConfig{Scheme: infrav1.LoadBalancerSchemeInternal}

	tests := []struct {
		name    string
		lbCfg   *infrav1.LoadBalancerConfig
		policy  infrav1.EndpointManagementPolicy
		from    []string
		to      []string
		wantErr bool
	}{
		{name: "internal", lbCfg: internal, from: []string{"a", "b"}, to: []string{"a", "b", "c"}, wantErr: true},
		{name: "internal reordered", lbCfg: internal, from: []string{"a", "b"}, to: []string{"b", "a"}},
		{name: "internal with an externally managed endpoint", lbCfg: internal, policy: infrav1.EndpointExternal, from: []string{"a"}, to: []string{"a", "b"}},
		{name: "external", lbCfg: &infrav1.LoadBalancerConfig{Scheme: infrav1.LoadBalancerSchemeExternal}, from: []string{"a"}, to: []string{"a", "b"}},
		{name: "no load balancer config", from: []string{"a"}, to: []string{"a", "b"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			oldC := clusterWithLoadBalancer(tt.lbCfg, "my-vpc")
			oldC.Spec.ControlPlaneEndpointPolicy = tt.policy
			oldC.Spec.FailureDomains = tt.from
			newC := oldC.DeepCopy()
			newC.Spec.FailureDomains = tt.to

			_, err := clusterValidator.ValidateUpdate(context.Background(), oldC, newC)
			if tt.wantErr {
				assert.ErrorContains(t, err, `cannot add failure domain "c": the zones of an internal load balancer are fixed at cluster creation`)
				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestInternalFrontend(t *testing.T) {
	ctx := context.Background()
	cluster := clusterWithLoadBalancer(&infrav1.LoadBalancerConfig{
		Scheme:           infrav1.LoadBalancerSchemeInternal,
		FrontendNetwork:  map[string]string{"a": "vip-a", "b": "vip-b", "c": "vip-c"},
		FrontendIPFamily: "IPv6",
	}, "my-vpc")
	_, err := clusterValidator.ValidateCreate(ctx, cluster)
	assert.NoError(t, err)

	updated := cluster.DeepCopy()
	updated.Spec.ControlPlaneConfig.LoadBalancer.FrontendNetwork["a"] = "other"
	_, err = clusterValidator.ValidateUpdate(ctx, cluster, updated)
	assert.ErrorContains(t, err, "immutable")

	delete(updated.Spec.ControlPlaneConfig.LoadBalancer.FrontendNetwork, "b")
	_, err = clusterValidator.ValidateCreate(ctx, updated)
	assert.ErrorContains(t, err, "one subnet per failure domain")

	cluster.Spec.Network.StackType = ptr.To("ipv4-only")
	_, err = clusterValidator.ValidateCreate(ctx, cluster)
	assert.ErrorContains(t, err, "incompatible with cluster stack type")
}
