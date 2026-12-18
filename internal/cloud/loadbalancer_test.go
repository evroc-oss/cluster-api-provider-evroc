// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2026 evroc

package cloud

import (
	"encoding/json"
	"testing"

	lbtypes "github.com/evroc-oss/evroc-go-sdk/types/loadbalancer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// internalLB decodes a load balancer from the JSON of its spec networks and status.
func internalLB(t *testing.T, frontendSubnets, zonalAddresses string) *lbtypes.Loadbalancer {
	t.Helper()
	body := `{"spec": {"scheme": "Internal", "frontendNetwork": {"vpcRef": "vpc", "subnets": ` + frontendSubnets + `}},
		"status": {"networking": {"zonalAddresses": ` + zonalAddresses + `}}}`
	lb := &lbtypes.Loadbalancer{}
	require.NoError(t, json.Unmarshal([]byte(body), lb))
	return lb
}

func TestInternalAddress(t *testing.T) {
	const subnets = `[{"zone": "c", "subnetRef": "sc"}, {"zone": "a", "subnetRef": "sa"}, {"zone": "b", "subnetRef": "sb"}]`

	tests := []struct {
		name      string
		subnets   string
		addresses string
		want      string
		wantIPv6  string
	}{
		{
			name:      "uses the lowest zone, whatever the order",
			subnets:   subnets,
			addresses: `[{"zone": "c", "privateIPv4Address": "10.0.3.5"}, {"zone": "b", "privateIPv4Address": "10.0.2.5"}, {"zone": "a", "privateIPv4Address": "10.0.1.5"}]`,
			want:      "10.0.1.5",
		},
		{
			name:      "waits for the lowest zone instead of using another one",
			subnets:   subnets,
			addresses: `[{"zone": "b", "privateIPv4Address": "10.0.2.5"}, {"zone": "c", "privateIPv4Address": "10.0.3.5"}]`,
			want:      "",
		},
		{
			name:      "returns both families",
			subnets:   `[{"zone": "a", "subnetRef": "sa"}]`,
			addresses: `[{"zone": "a", "privateIPv4Address": "10.0.1.5", "ipv6Address": "fd00::5"}]`,
			want:      "10.0.1.5",
			wantIPv6:  "fd00::5",
		},
		{
			name:      "never reports IPv6 as IPv4",
			subnets:   `[{"zone": "a", "subnetRef": "sa"}]`,
			addresses: `[{"zone": "a", "ipv6Address": "fd00::5"}]`,
			wantIPv6:  "fd00::5",
		},
		{
			name:      "zone without an address",
			subnets:   `[{"zone": "a", "subnetRef": "sa"}]`,
			addresses: `[{"zone": "a"}]`,
			want:      "",
		},
		{
			name:      "no addresses yet",
			subnets:   `[{"zone": "a", "subnetRef": "sa"}]`,
			addresses: `[]`,
			want:      "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ipv4, ipv6 := internalAddresses(internalLB(t, tt.subnets, tt.addresses))
			assert.Equal(t, tt.want, ipv4)
			assert.Equal(t, tt.wantIPv6, ipv6)
		})
	}

	t.Run("external load balancer", func(t *testing.T) {
		lb := &lbtypes.Loadbalancer{}
		require.NoError(t, json.Unmarshal([]byte(`{"spec": {"publicIPRef": "ip"}, "status": {"networking": {"publicIPv4Address": "1.2.3.4"}}}`), lb))
		ipv4, ipv6 := internalAddresses(lb)
		assert.Empty(t, ipv4+ipv6)
	})

	t.Run("no status", func(t *testing.T) {
		ipv4, ipv6 := internalAddresses(&lbtypes.Loadbalancer{})
		assert.Empty(t, ipv4+ipv6)
	})
}

func TestLoadBalancerCreateRequestValidate(t *testing.T) {
	network := &LoadBalancerBackendNetwork{VPCName: "vpc", SubnetNames: map[string]string{"a": "subnet-a"}}

	tests := []struct {
		name    string
		request LoadBalancerCreateRequest
		wantErr string
	}{
		{name: "external needs nothing"},
		{name: "external with an existing public IP", request: LoadBalancerCreateRequest{ExistingPublicIPID: "ip"}},
		{name: "internal", request: LoadBalancerCreateRequest{Internal: true, BackendNetwork: network}},
		{
			name:    "internal with an existing public IP",
			request: LoadBalancerCreateRequest{Internal: true, BackendNetwork: network, ExistingPublicIPID: "ip"},
			wantErr: "has no public IP",
		},
		{
			name:    "internal without a network",
			request: LoadBalancerCreateRequest{Internal: true},
			wantErr: "needs a VPC and a subnet for each zone",
		},
		{
			name:    "internal without subnets",
			request: LoadBalancerCreateRequest{Internal: true, BackendNetwork: &LoadBalancerBackendNetwork{VPCName: "vpc"}},
			wantErr: "needs a VPC and a subnet for each zone",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.request.validate()
			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			assert.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestIsInternal(t *testing.T) {
	tests := []struct {
		name string
		json string
		want bool
	}{
		{name: "internal", json: `{"spec": {"scheme": "Internal"}}`, want: true},
		{name: "external", json: `{"spec": {"scheme": "External"}}`},
		{name: "unset is external", json: `{"spec": {}}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lb := &lbtypes.Loadbalancer{}
			require.NoError(t, json.Unmarshal([]byte(tt.json), lb))
			assert.Equal(t, tt.want, isInternal(lb))
		})
	}
}

func TestNotReadyReason(t *testing.T) {
	lb := &lbtypes.Loadbalancer{}
	reason, message := notReadyReason(lb)
	assert.Empty(t, reason+message)

	require.NoError(t, json.Unmarshal([]byte(`{"status": {"conditions": [
		{"type": "Other", "status": "False", "reason": "No", "message": "no", "lastTransitionTime": "2026-01-01T00:00:00Z"},
		{"type": "Ready", "status": "False", "reason": "ProvisioningFailed", "message": "Subnet does not exist", "lastTransitionTime": "2026-01-01T00:00:00Z"}
	]}}`), lb))
	reason, message = notReadyReason(lb)
	assert.Equal(t, "ProvisioningFailed", reason)
	assert.Equal(t, "Subnet does not exist", message)
}
