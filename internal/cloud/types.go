// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2026 evroc

package cloud

import "fmt"

// LoadBalancerStatus represents the lifecycle state of a load balancer.
type LoadBalancerStatus string

const (
	LoadBalancerStatusCreating LoadBalancerStatus = "Creating"
	LoadBalancerStatusActive   LoadBalancerStatus = "Active"
)

// LoadBalancerCreateRequest defines the parameters for creating a load balancer.
// The cloud layer transparently creates all required sub-resources
// (PublicIP, BackendPool, BackendService, L4Route, LoadBalancer).
type LoadBalancerCreateRequest struct {
	Name            string
	Port            int32   // Frontend listener port (e.g. 6443)
	BackendPort     int32   // Backend port forwarded to VMs (e.g. 6443)
	AdditionalPorts []int32 // Additional ports to forward (e.g. 9345 for RKE2 supervisor)
	// ExistingPublicIPID, if set, fronts the load balancer with this
	// pre-existing public IP instead of auto-creating one. Either its
	// fully-qualified ID or its bare name is accepted; the load balancer
	// references whichever the public IP lookup resolved to.
	ExistingPublicIPID string
	Labels             map[string]string
	// BackendNetwork configures the VPC and per-zone subnets for the LB.
	// When nil, the LB uses the default bootstrap networking subnet.
	BackendNetwork *LoadBalancerBackendNetwork
	// FrontendNetwork overrides the internal frontend subnets by zone.
	FrontendNetwork map[string]string
	// FrontendIPv6 selects IPv6 for the internal endpoint.
	FrontendIPv6 bool
	// Internal excludes ExistingPublicIPID.
	Internal bool
	// StackType selects the backend IP protocol.
	StackType string
}

func (r *LoadBalancerCreateRequest) validate() error {
	if !r.Internal {
		return nil
	}
	if r.ExistingPublicIPID != "" {
		return fmt.Errorf("an internal load balancer has no public IP, but existing public IP %q was given", r.ExistingPublicIPID)
	}
	if r.BackendNetwork == nil || r.BackendNetwork.VPCName == "" || len(r.BackendNetwork.SubnetNames) == 0 {
		return fmt.Errorf("an internal load balancer needs a VPC and a subnet for each zone")
	}
	return nil
}

// LoadBalancerBackendNetwork configures the VPC and subnets for the LB backend.
// Names are resolved to fully-qualified IDs by the LoadBalancerService.
type LoadBalancerBackendNetwork struct {
	VPCName     string            // VPC name (resolved to FQID internally)
	SubnetNames map[string]string // zone letter → subnet name (resolved to FQIDs internally)
}

// Backend represents a VM registered as a backend target of the load balancer.
type Backend struct {
	Name string // VM name (used as backend pool ref key)
}

// LoadBalancer represents a load balancer and its associated sub-resources.
type LoadBalancer struct {
	Name        string
	ID          string
	Address     string             // Control plane address, IPv4 as read from the cloud.
	IPv6Address string             // IPv6 frontend address of an internal load balancer.
	Internal    bool               // True for a private frontend.
	Status      LoadBalancerStatus // Creating or Active
	Reason      string             // Reason of the cloud Ready condition while not Active.
	Message     string             // Message of the cloud Ready condition while not Active.
	Backends    []Backend
}

// IsActive returns true when the load balancer has reached a usable state.
func (lb *LoadBalancer) IsActive() bool {
	return lb.Status == LoadBalancerStatusActive
}
