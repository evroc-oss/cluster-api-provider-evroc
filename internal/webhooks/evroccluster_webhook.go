// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2026 evroc

package webhooks

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"

	infrav1 "github.com/evroc-oss/cluster-api-provider-evroc/api/v1beta1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"
	ctrl "sigs.k8s.io/controller-runtime"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

// log is for logging in this package.
var evrocclusterlog = logf.Log.WithName("evroccluster-resource")

// EvrocClusterDefaulter implements admission.CustomDefaulter for EvrocCluster.
type EvrocClusterDefaulter struct{}

// EvrocClusterValidator implements admission.CustomValidator for EvrocCluster.
type EvrocClusterValidator struct{}

// SetupEvrocClusterWebhookWithManager sets up the webhook with the Manager.
func SetupEvrocClusterWebhookWithManager(mgr ctrl.Manager) error {
	return ctrl.NewWebhookManagedBy(mgr).
		For(&infrav1.EvrocCluster{}).
		WithDefaulter(&EvrocClusterDefaulter{}).
		WithValidator(&EvrocClusterValidator{}).
		Complete()
}

// +kubebuilder:webhook:path=/mutate-infrastructure-cluster-x-k8s-io-v1beta1-evroccluster,mutating=true,failurePolicy=fail,sideEffects=None,groups=infrastructure.cluster.x-k8s.io,resources=evrocclusters,verbs=create;update,versions=v1beta1,name=mevroccluster.kb.io,admissionReviewVersions=v1

// Default implements admission.CustomDefaulter.
func (d *EvrocClusterDefaulter) Default(_ context.Context, obj runtime.Object) error {
	r, ok := obj.(*infrav1.EvrocCluster)
	if !ok {
		return fmt.Errorf("expected an EvrocCluster but got a %T", obj)
	}

	evrocclusterlog.Info("default", "name", r.Name)

	// Set default region if not specified
	if r.Spec.Region == "" {
		r.Spec.Region = "se-sto"
	}

	// Set default failure domains if not specified
	if len(r.Spec.FailureDomains) == 0 {
		r.Spec.FailureDomains = []string{
			"a",
			"b",
			"c",
		}
	}

	return nil
}

// +kubebuilder:webhook:path=/validate-infrastructure-cluster-x-k8s-io-v1beta1-evroccluster,mutating=false,failurePolicy=fail,sideEffects=None,groups=infrastructure.cluster.x-k8s.io,resources=evrocclusters,verbs=create;update,versions=v1beta1,name=vevroccluster.kb.io,admissionReviewVersions=v1

// ValidateCreate implements admission.CustomValidator.
func (v *EvrocClusterValidator) ValidateCreate(_ context.Context, obj runtime.Object) (admission.Warnings, error) {
	r, ok := obj.(*infrav1.EvrocCluster)
	if !ok {
		return nil, fmt.Errorf("expected an EvrocCluster but got a %T", obj)
	}

	evrocclusterlog.Info("validate create", "name", r.Name)

	return validateEvrocCluster(r)
}

// ValidateUpdate implements admission.CustomValidator.
func (v *EvrocClusterValidator) ValidateUpdate(_ context.Context, oldObj, newObj runtime.Object) (admission.Warnings, error) {
	r, ok := newObj.(*infrav1.EvrocCluster)
	if !ok {
		return nil, fmt.Errorf("expected an EvrocCluster but got a %T", newObj)
	}

	evrocclusterlog.Info("validate update", "name", r.Name)

	var allErrs field.ErrorList

	// Validate immutable fields
	oldCluster, ok := oldObj.(*infrav1.EvrocCluster)
	if !ok {
		return nil, fmt.Errorf("expected an EvrocCluster but got a %T", oldObj)
	}

	// Project is immutable
	if r.Spec.Project != oldCluster.Spec.Project {
		allErrs = append(allErrs, field.Forbidden(
			field.NewPath("spec", "project"),
			"project is immutable",
		))
	}

	// Region is immutable
	if r.Spec.Region != oldCluster.Spec.Region {
		allErrs = append(allErrs, field.Forbidden(
			field.NewPath("spec", "region"),
			"region is immutable",
		))
	}

	// VPCRef is immutable once set (changing VPC would orphan running VMs)
	if oldCluster.Spec.Network.VPCRef != nil && (r.Spec.Network.VPCRef == nil || *r.Spec.Network.VPCRef != *oldCluster.Spec.Network.VPCRef) {
		allErrs = append(allErrs, field.Forbidden(
			field.NewPath("spec", "network", "vpcRef"),
			"vpcRef is immutable once set",
		))
	}

	// SubnetRefs are immutable per zone once set: changing or removing the
	// subnet for a zone that may already host VMs would orphan those machines
	// (same rationale as vpcRef). Adding a subnet for a new zone is allowed.
	for zone, oldSubnet := range oldCluster.Spec.Network.SubnetRefs {
		if newSubnet, ok := r.Spec.Network.SubnetRefs[zone]; !ok || newSubnet != oldSubnet {
			allErrs = append(allErrs, field.Forbidden(
				field.NewPath("spec", "network", "subnetRefs").Key(zone),
				"subnetRef for a zone is immutable once set",
			))
		}
	}

	// StackType is immutable once set. It is applied only at creation time, to
	// both the VMs (networking.stackType) and the load balancer backend routing
	// (ipProtocolSelection). A change propagates to neither existing VMs nor the
	// LB, so it would only affect newly-created VMs and silently fragment the
	// cluster's IP stack. Changing it requires recreating the cluster.
	if oldCluster.Spec.Network.StackType != nil && (r.Spec.Network.StackType == nil || *r.Spec.Network.StackType != *oldCluster.Spec.Network.StackType) {
		allErrs = append(allErrs, field.Forbidden(
			field.NewPath("spec", "network", "stackType"),
			"stackType is immutable once set",
		))
	}

	// Endpoints are immutable once set. Repointing a running cluster at a
	// different evroc deployment would make the controller look for VMs that do
	// not exist there and start recreating infrastructure that is still running
	// against the original endpoints (same rationale as vpcRef).
	for _, f := range []struct {
		name     string
		old, new string
	}{
		{"apiBaseURL", oldCluster.Spec.Endpoints.GetAPIBaseURL(), r.Spec.Endpoints.GetAPIBaseURL()},
		{"issuerURL", oldCluster.Spec.Endpoints.GetIssuerURL(), r.Spec.Endpoints.GetIssuerURL()},
		{"clientID", oldCluster.Spec.Endpoints.GetClientID(), r.Spec.Endpoints.GetClientID()},
	} {
		if f.old != "" && f.new != f.old {
			allErrs = append(allErrs, field.Forbidden(
				field.NewPath("spec", "endpoints", f.name),
				fmt.Sprintf("%s is immutable once set", f.name),
			))
		}
	}

	// ControlPlaneEndpoint is immutable once set (check both host and port)
	oldEP := oldCluster.Spec.ControlPlaneEndpoint
	newEP := r.Spec.ControlPlaneEndpoint
	if (oldEP.Host != "" || oldEP.Port != 0) && (newEP.Host != oldEP.Host || newEP.Port != oldEP.Port) {
		allErrs = append(allErrs, field.Forbidden(
			field.NewPath("spec", "controlPlaneEndpoint"),
			"controlPlaneEndpoint is immutable once set",
		))
	}

	// Endpoint ownership is immutable. Switching from Managed to External would
	// orphan CAPE's load balancer, while the reverse could create a second
	// endpoint alongside the externally managed one.
	if oldCluster.ShouldManageControlPlaneEndpoint() != r.ShouldManageControlPlaneEndpoint() {
		allErrs = append(allErrs, field.Forbidden(
			field.NewPath("spec", "controlPlaneEndpointPolicy"),
			"controlPlaneEndpointPolicy is immutable",
		))
	}

	oldLB := oldCluster.Spec.ControlPlaneConfig.GetLoadBalancer()
	newLB := r.Spec.ControlPlaneConfig.GetLoadBalancer()
	lbPath := field.NewPath("spec", "controlPlaneConfig", "loadBalancer")
	if oldLB.GetScheme() != newLB.GetScheme() {
		allErrs = append(allErrs, field.Forbidden(lbPath.Child("scheme"), "scheme is immutable"))
	}
	if oldLB == nil {
		oldLB = &infrav1.LoadBalancerConfig{}
	}
	if newLB == nil {
		newLB = &infrav1.LoadBalancerConfig{}
	}
	if !maps.Equal(oldLB.FrontendNetwork, newLB.FrontendNetwork) || oldLB.FrontendIPFamily != newLB.FrontendIPFamily {
		allErrs = append(allErrs, field.Forbidden(lbPath, "frontendNetwork and frontendIPFamily are immutable"))
	}

	// FailureDomains: block removal of existing zones. Adding zones is fine,
	// but removing one that may already host VMs would orphan those machines.
	newZones := make(map[string]bool, len(r.Spec.FailureDomains))
	for _, z := range r.Spec.FailureDomains {
		newZones[z] = true
	}
	for _, z := range oldCluster.Spec.FailureDomains {
		if !newZones[z] {
			allErrs = append(allErrs, field.Forbidden(
				field.NewPath("spec", "failureDomains"),
				fmt.Sprintf("cannot remove failure domain %q: existing VMs may be running in it", z),
			))
		}
	}

	// An internal load balancer cannot gain zones, and nodes in a zone it does
	// not cover cannot reach the endpoint.
	if oldCluster.ShouldManageControlPlaneEndpoint() && oldLB.GetScheme() == infrav1.LoadBalancerSchemeInternal {
		for _, z := range r.Spec.FailureDomains {
			if !slices.Contains(oldCluster.Spec.FailureDomains, z) {
				allErrs = append(allErrs, field.Forbidden(
					field.NewPath("spec", "failureDomains"),
					fmt.Sprintf("cannot add failure domain %q: the zones of an internal load balancer are fixed at cluster creation", z),
				))
			}
		}
	}

	// Run general validation
	warnings, err := validateEvrocCluster(r)
	if err != nil {
		allErrs = append(allErrs, field.Invalid(
			field.NewPath("spec"),
			r.Spec,
			err.Error(),
		))
	}

	if len(allErrs) > 0 {
		return warnings, allErrs.ToAggregate()
	}

	return warnings, nil
}

// ValidateDelete implements admission.CustomValidator.
func (v *EvrocClusterValidator) ValidateDelete(_ context.Context, _ runtime.Object) (admission.Warnings, error) {
	return nil, nil
}

// validateEvrocCluster performs common validation for EvrocCluster
func validateEvrocCluster(c *infrav1.EvrocCluster) (admission.Warnings, error) {
	var allErrs field.ErrorList
	var warnings admission.Warnings

	// Validate required fields
	if c.Spec.Project == "" {
		allErrs = append(allErrs, field.Required(
			field.NewPath("spec", "project"),
			"project must be specified",
		))
	}

	if c.Spec.Region == "" {
		allErrs = append(allErrs, field.Required(
			field.NewPath("spec", "region"),
			"region must be specified",
		))
	}

	// Every cluster must name the credentials it uses. The CRD schema rejects an
	// absent credentialsRef, but a present-but-empty name still reaches here.
	if c.Spec.CredentialsRef == nil {
		allErrs = append(allErrs, field.Required(
			field.NewPath("spec", "credentialsRef"),
			"credentialsRef must be specified",
		))
	} else if c.Spec.CredentialsRef.Name == "" {
		allErrs = append(allErrs, field.Required(
			field.NewPath("spec", "credentialsRef", "name"),
			"credentialsRef.name must be specified",
		))
	}

	// Validate region format
	regionPattern := regexp.MustCompile(`^[a-z]{2}-[a-z]{3}$`)
	if c.Spec.Region != "" && !regionPattern.MatchString(c.Spec.Region) {
		allErrs = append(allErrs, field.Invalid(
			field.NewPath("spec", "region"),
			c.Spec.Region,
			"region must be in format xx-xxx (e.g., se-sto)",
		))
	}

	// Validate endpoint overrides. A malformed URL here would otherwise surface
	// as an opaque SDK request failure on every reconcile.
	for _, u := range []struct {
		name  string
		value string
	}{
		{"apiBaseURL", c.Spec.Endpoints.GetAPIBaseURL()},
		{"issuerURL", c.Spec.Endpoints.GetIssuerURL()},
	} {
		if u.value == "" {
			continue
		}
		parsed, err := url.Parse(u.value)
		switch {
		case err != nil:
			allErrs = append(allErrs, field.Invalid(
				field.NewPath("spec", "endpoints", u.name),
				u.value,
				fmt.Sprintf("must be a valid URL: %v", err),
			))
		case parsed.Scheme != "https":
			allErrs = append(allErrs, field.Invalid(
				field.NewPath("spec", "endpoints", u.name),
				u.value,
				"must use the https scheme",
			))
		case parsed.Host == "":
			allErrs = append(allErrs, field.Invalid(
				field.NewPath("spec", "endpoints", u.name),
				u.value,
				"must include a host",
			))
		}
	}

	// The token endpoint is derived from issuerURL, so a full token URL here
	// would be double-suffixed. Catch the paste rather than failing at the first
	// token request.
	if issuer := c.Spec.Endpoints.GetIssuerURL(); strings.HasSuffix(strings.TrimSuffix(issuer, "/"), infrav1.TokenPathSuffix) {
		allErrs = append(allErrs, field.Invalid(
			field.NewPath("spec", "endpoints", "issuerURL"),
			issuer,
			fmt.Sprintf("must be the issuer (realm) URL, not the token endpoint; drop the trailing %q", infrav1.TokenPathSuffix),
		))
	}

	// Validate controlPlaneEndpoint: if partially set, reject it.
	ep := c.Spec.ControlPlaneEndpoint
	if (ep.Host != "" && ep.Port == 0) || (ep.Host == "" && ep.Port != 0) {
		allErrs = append(allErrs, field.Invalid(
			field.NewPath("spec", "controlPlaneEndpoint"),
			ep,
			"host and port must both be set or both be empty",
		))
	}

	switch c.Spec.ControlPlaneEndpointPolicy {
	case "", infrav1.EndpointManaged, infrav1.EndpointExternal:
	default:
		allErrs = append(allErrs, field.NotSupported(
			field.NewPath("spec", "controlPlaneEndpointPolicy"),
			c.Spec.ControlPlaneEndpointPolicy,
			[]string{string(infrav1.EndpointManaged), string(infrav1.EndpointExternal)},
		))
	}

	// Validate failure domains
	if len(c.Spec.FailureDomains) == 0 {
		allErrs = append(allErrs, field.Required(
			field.NewPath("spec", "failureDomains"),
			"at least one failure domain must be specified",
		))
	}

	// Validate each failure domain format
	// Evroc uses simple zone names: a, b, c
	zonePattern := regexp.MustCompile(`^[a-c]$`)
	seenZones := make(map[string]bool)
	for i, zone := range c.Spec.FailureDomains {
		// Check format
		if !zonePattern.MatchString(zone) {
			allErrs = append(allErrs, field.Invalid(
				field.NewPath("spec", "failureDomains").Index(i),
				zone,
				"failure domain must be a, b, or c",
			))
			continue
		}

		// Check for duplicates
		if seenZones[zone] {
			allErrs = append(allErrs, field.Duplicate(
				field.NewPath("spec", "failureDomains").Index(i),
				zone,
			))
			continue
		}
		seenZones[zone] = true
	}

	// Warn about single failure domain (no HA)
	if len(c.Spec.FailureDomains) == 1 {
		warnings = append(warnings, "using a single failure domain provides no high availability; consider using multiple zones for production clusters")
	}

	// Recommend at least 3 zones for production HA
	if len(c.Spec.FailureDomains) == 2 {
		warnings = append(warnings, "using 2 failure domains may not provide optimal high availability; consider using 3 zones for production clusters")
	}

	// Validate cluster name length for derived evroc resource names.
	// Cluster resources use the prefix "{name}-{uid[:8]}" (name + 9 chars).
	// The longest built-in suffix is "-cp-ip" (6 chars), so: name + 15 <= 63.
	clusterResourceOverhead := 9 + 6 // "-{uid[:8]}" + "-cp-ip"
	if len(c.Name)+clusterResourceOverhead > evrocMaxResourceNameLen {
		allErrs = append(allErrs, field.TooLong(
			field.NewPath("metadata", "name"),
			c.Name,
			evrocMaxResourceNameLen-clusterResourceOverhead,
		))
	}

	// Validate additionalLabels for evroc compatibility
	if len(c.Spec.AdditionalLabels) > 0 {
		allErrs = append(allErrs, validateAdditionalLabels(c.Spec.AdditionalLabels, field.NewPath("spec", "additionalLabels"))...)
	}

	// Validate network spec
	if len(c.Spec.Network.SubnetRefs) > 0 {
		for zone := range c.Spec.Network.SubnetRefs {
			if !zonePattern.MatchString(zone) {
				allErrs = append(allErrs, field.Invalid(
					field.NewPath("spec", "network", "subnetRefs").Key(zone),
					zone,
					"subnet ref key must be a valid zone letter (a, b, or c)",
				))
			}
		}

		if c.Spec.Network.VPCRef == nil {
			warnings = append(warnings, "subnetRefs is set without vpcRef; default VPC subnets are auto-named, explicit subnet refs are typically used with a custom VPC")
		}

		for _, zone := range c.Spec.FailureDomains {
			if _, ok := c.Spec.Network.SubnetRefs[zone]; !ok {
				warnings = append(warnings, fmt.Sprintf("failure domain %q has no entry in subnetRefs; VMs in this zone will use the default subnet", zone))
			}
		}
	}

	if cfg := c.Spec.ControlPlaneConfig.GetLoadBalancer(); cfg != nil {
		path := field.NewPath("spec", "controlPlaneConfig", "loadBalancer")
		if cfg.Scheme != infrav1.LoadBalancerSchemeInternal && (cfg.FrontendNetwork != nil || cfg.FrontendIPFamily != "") {
			allErrs = append(allErrs, field.Forbidden(path, "frontend settings require an internal load balancer"))
		}
		if front := cfg.FrontendNetwork; front != nil {
			valid := len(front) == len(c.Spec.FailureDomains)
			for _, z := range c.Spec.FailureDomains {
				valid = valid && front[z] != ""
			}
			if !valid {
				allErrs = append(allErrs, field.Invalid(path.Child("frontendNetwork"), front, "provide one subnet per failure domain"))
			}
		}
		stack := c.Spec.Network.StackType
		if stack != nil && ((*stack == "ipv4-only" && cfg.FrontendIPFamily == "IPv6") ||
			(*stack == "ipv6-only" && cfg.FrontendIPFamily == "IPv4")) {
			allErrs = append(allErrs, field.Invalid(path.Child("frontendIPFamily"), cfg.FrontendIPFamily, "incompatible with cluster stack type"))
		}
	}
	if lbCfg := c.Spec.ControlPlaneConfig.GetLoadBalancer(); lbCfg != nil && c.ShouldManageControlPlaneEndpoint() &&
		lbCfg.Scheme == infrav1.LoadBalancerSchemeInternal {
		lbPath := field.NewPath("spec", "controlPlaneConfig", "loadBalancer")
		if lbCfg.ExistingPublicIPID != nil {
			allErrs = append(allErrs, field.Forbidden(
				lbPath.Child("existingPublicIPID"),
				"an internal load balancer has no public IP",
			))
		}
		if c.Spec.Network.VPCRef == nil || *c.Spec.Network.VPCRef == "" {
			allErrs = append(allErrs, field.Required(
				field.NewPath("spec", "network", "vpcRef"),
				"vpcRef must be set for an internal load balancer",
			))
		}
	}

	// Validate security group sections (common, controlPlane, worker)
	if c.Spec.SecurityGroups != nil {
		seenSGNames := make(map[string]bool) // names must be unique across ALL sections

		sgSections := []struct {
			name   string
			config *infrav1.SecurityGroupsConfig
		}{
			{"common", c.Spec.SecurityGroups.Common},
			{"controlPlane", c.Spec.SecurityGroups.ControlPlane},
			{"worker", c.Spec.SecurityGroups.Worker},
		}

		for _, section := range sgSections {
			if section.config == nil {
				continue
			}
			for i, sg := range section.config.InlineSecurityGroups {
				sgPath := field.NewPath("spec", "securityGroups", section.name, "inlineSecurityGroups").Index(i)

				if seenSGNames[sg.Name] {
					allErrs = append(allErrs, field.Duplicate(sgPath.Child("name"),
						fmt.Sprintf("%s (SG names must be unique across all sections)", sg.Name)))
				}
				seenSGNames[sg.Name] = true

				derivedLen := len(c.Name) + 9 + 1 + len(sg.Name)
				if derivedLen > evrocMaxResourceNameLen {
					maxSGName := evrocMaxResourceNameLen - len(c.Name) - 10
					allErrs = append(allErrs, field.TooLong(sgPath.Child("name"), sg.Name, maxSGName))
				}

				for j, rule := range sg.Rules {
					rulePath := sgPath.Child("rules").Index(j)
					allErrs = append(allErrs, validateSecurityGroupRule(rule, rulePath)...)
				}
			}

			// Check for duplicates in existingIDs, and cross-check against inline names.
			for i, name := range section.config.ExistingIDs {
				sgPath := field.NewPath("spec", "securityGroups", section.name, "existingIDs").Index(i)
				if seenSGNames[name] {
					allErrs = append(allErrs, field.Duplicate(sgPath,
						fmt.Sprintf("%s (SG names must be unique across all sections)", name)))
				}
				seenSGNames[name] = true
			}
		}
	}

	switch v := c.Annotations[infrav1.DeleteCSIDisksAnnotation]; v {
	case "", "true", "false":
	default:
		allErrs = append(allErrs, field.NotSupported(
			field.NewPath("metadata", "annotations").Key(infrav1.DeleteCSIDisksAnnotation), v, []string{"true", "false"}))
	}

	if len(allErrs) > 0 {
		return warnings, allErrs.ToAggregate()
	}

	return warnings, nil
}

// validateSecurityGroupRule validates a single security group rule.
func validateSecurityGroupRule(rule infrav1.SecurityGroupRule, path *field.Path) field.ErrorList {
	var errs field.ErrorList

	if rule.RemoteCIDR != "" && rule.RemoteSecurityGroup != "" {
		errs = append(errs, field.Forbidden(path,
			"remoteCIDR and remoteSecurityGroup are mutually exclusive"))
	}

	if rule.Port != nil && (*rule.Port < 0 || *rule.Port > 65535) {
		errs = append(errs, field.Invalid(path.Child("port"), *rule.Port,
			"port must be between 0 and 65535"))
	}

	if rule.EndPort != nil && (*rule.EndPort < 0 || *rule.EndPort > 65535) {
		errs = append(errs, field.Invalid(path.Child("endPort"), *rule.EndPort,
			"endPort must be between 0 and 65535"))
	}

	if rule.Port != nil && rule.EndPort != nil && *rule.EndPort < *rule.Port {
		errs = append(errs, field.Invalid(path.Child("endPort"), *rule.EndPort,
			"endPort must be greater than or equal to port"))
	}

	return errs
}

// evrocMaxResourceNameLen is the maximum length of an evroc cloud resource name.
const evrocMaxResourceNameLen = 63

// validateAdditionalLabels validates label keys and values for evroc cloud resources.
// evroc does not allow "/" in label keys. Keys and values must also respect length limits.
func validateAdditionalLabels(labels map[string]string, fldPath *field.Path) field.ErrorList {
	var errs field.ErrorList
	for k, v := range labels {
		keyPath := fldPath.Key(k)
		if len(k) == 0 {
			errs = append(errs, field.Required(keyPath, "label key must not be empty"))
		}
		if len(k) > 253 {
			errs = append(errs, field.TooLong(keyPath, k, 253))
		}
		if strings.Contains(k, "/") {
			errs = append(errs, field.Invalid(keyPath, k,
				"evroc does not allow '/' in label keys; use '_' as separator instead"))
		}
		if len(v) > 63 {
			errs = append(errs, field.TooLong(keyPath, v, 63))
		}
	}
	return errs
}
