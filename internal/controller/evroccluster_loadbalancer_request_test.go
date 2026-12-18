// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2026 evroc

package controller

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/utils/ptr"

	infrav1 "github.com/evroc-oss/cluster-api-provider-evroc/api/v1beta1"
)

func TestBuildLoadBalancerCreateRequest_Scheme(t *testing.T) {
	cluster := func(lbCfg *infrav1.LoadBalancerConfig) *infrav1.EvrocCluster {
		c := &infrav1.EvrocCluster{}
		c.Name = "test"
		c.Spec.Region = "se-sto"
		c.Spec.FailureDomains = []string{"a", "b"}
		c.Spec.Network.VPCRef = ptr.To("my-vpc")
		c.Spec.Network.SubnetRefs = map[string]string{"a": "subnet-a"}
		if lbCfg != nil {
			c.Spec.ControlPlaneConfig = &infrav1.ControlPlaneConfig{LoadBalancer: lbCfg}
		}
		return c
	}

	tests := []struct {
		name         string
		lbCfg        *infrav1.LoadBalancerConfig
		wantInternal bool
	}{
		{name: "no config is external"},
		{name: "unset scheme is external", lbCfg: &infrav1.LoadBalancerConfig{}},
		{name: "external", lbCfg: &infrav1.LoadBalancerConfig{Scheme: infrav1.LoadBalancerSchemeExternal}},
		{name: "internal", lbCfg: &infrav1.LoadBalancerConfig{Scheme: infrav1.LoadBalancerSchemeInternal}, wantInternal: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := buildLoadBalancerCreateRequest(cluster(tt.lbCfg), "test-cp-lb")

			assert.Equal(t, tt.wantInternal, req.Internal)
			if assert.NotNil(t, req.BackendNetwork) {
				assert.Equal(t, "my-vpc", req.BackendNetwork.VPCName)
				assert.Equal(t, map[string]string{"a": "subnet-a", "b": "default-se-sto-b"}, req.BackendNetwork.SubnetNames)
			}
		})
	}
}
