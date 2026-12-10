package validation

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"github.com/horizon/orion/contracts/specs/v1/events"
	"github.com/horizon/orion/contracts/specs/v1/relationships"
	"github.com/horizon/orion/contracts/specs/v1/resources"
	"github.com/horizon/orion/contracts/specs/v1/services"
	"github.com/horizon/orion/contracts/specs/v1/workflows"
)

type ValidationError struct {
	Field   string
	Message string
}

func (e ValidationError) Error() string {
	return fmt.Sprintf("%s: %s", e.Field, e.Message)
}

type Validator struct{}

func NewValidator() *Validator {
	return &Validator{}
}

func (v *Validator) ValidatePluginManifest(manifest interface{}) []ValidationError {
	var errors []ValidationError
	if manifest == nil || (reflect.ValueOf(manifest).Kind() == reflect.Ptr && reflect.ValueOf(manifest).IsNil()) {
		return []ValidationError{{Field: "manifest", Message: "manifest is required"}}
	}

	encoded, err := json.Marshal(manifest)
	if err != nil {
		return []ValidationError{{Field: "manifest", Message: fmt.Sprintf("cannot encode manifest: %v", err)}}
	}
	var normalized struct {
		APIVersion string `json:"apiVersion"`
		PluginID   string `json:"pluginId"`
		Name       string `json:"name"`
		Version    string `json:"version"`
		Runtime    struct {
			Protocol        string `json:"protocol"`
			ProtocolVersion string `json:"protocolVersion"`
		} `json:"runtime"`
		Implements []struct {
			Kind         string                 `json:"kind"`
			Version      string                 `json:"version"`
			Operations   []string               `json:"operations"`
			Capabilities map[string]interface{} `json:"capabilities"`
		} `json:"implements"`
		Relationships []struct {
			Kind       string   `json:"kind"`
			Version    string   `json:"version"`
			Role       string   `json:"role"`
			Operations []string `json:"operations"`
		} `json:"implementsRelationships"`
		Services []struct {
			Kind    string   `json:"kind"`
			Version string   `json:"version"`
			Methods []string `json:"methods"`
		} `json:"implementsServices"`
		Workflows []struct {
			Kind       string   `json:"kind"`
			Version    string   `json:"version"`
			Operations []string `json:"operations"`
		} `json:"implementsWorkflows"`
		Subscriptions []struct {
			Event   string `json:"event"`
			Version string `json:"version"`
		} `json:"subscriptions"`
	}
	if err := json.Unmarshal(encoded, &normalized); err != nil {
		return []ValidationError{{Field: "manifest", Message: fmt.Sprintf("invalid manifest: %v", err)}}
	}
	if normalized.PluginID == "" {
		errors = append(errors, ValidationError{"pluginId", "is required"})
	}
	if normalized.Name == "" {
		errors = append(errors, ValidationError{"name", "is required"})
	}
	if normalized.Version == "" {
		errors = append(errors, ValidationError{"version", "is required"})
	}
	if normalized.APIVersion != "" && normalized.APIVersion != "orion.io/v1" {
		errors = append(errors, ValidationError{"apiVersion", "must be orion.io/v1"})
	}
	if normalized.Runtime.Protocol != "" && normalized.Runtime.Protocol != "grpc" {
		errors = append(errors, ValidationError{"runtime.protocol", "must be grpc"})
	}
	if normalized.Runtime.ProtocolVersion != "" && normalized.Runtime.ProtocolVersion != "v1" {
		errors = append(errors, ValidationError{"runtime.protocolVersion", "must be v1"})
	}

	implementedKinds := make([]string, 0, len(normalized.Implements))
	for i, implementation := range normalized.Implements {
		field := fmt.Sprintf("implements[%d]", i)
		if implementation.Kind == "" {
			errors = append(errors, ValidationError{field + ".kind", "is required"})
			continue
		}
		if err := v.ValidateResourceSpec(implementation.Kind, implementation.Version); err != nil {
			errors = append(errors, ValidationError{field, err.Error()})
		}
		if len(implementation.Operations) == 0 {
			errors = append(errors, ValidationError{field + ".operations", "must contain at least one operation"})
		}
		implementedKinds = append(implementedKinds, implementation.Kind)
	}
	for _, implementation := range normalized.Implements {
		errors = append(errors, v.ValidateCapabilityDependencies(implementation.Kind, implementation.Capabilities, implementedKinds)...)
	}
	for i, relationship := range normalized.Relationships {
		field := fmt.Sprintf("implementsRelationships[%d]", i)
		if err := v.ValidateRelationshipSpec(relationship.Kind, relationship.Version); err != nil {
			errors = append(errors, ValidationError{field, err.Error()})
		}
		if relationship.Role != "source" && relationship.Role != "target" {
			errors = append(errors, ValidationError{field + ".role", "must be source or target"})
		}
		if len(relationship.Operations) == 0 {
			errors = append(errors, ValidationError{field + ".operations", "must contain at least one operation"})
		}
	}
	for i, service := range normalized.Services {
		field := fmt.Sprintf("implementsServices[%d]", i)
		if service.Kind == "" {
			errors = append(errors, ValidationError{field + ".kind", "is required"})
			continue
		}
		if err := v.ValidateServiceSpec(service.Kind, service.Version); err != nil {
			errors = append(errors, ValidationError{field, err.Error()})
		}
		if len(service.Methods) == 0 {
			errors = append(errors, ValidationError{field + ".methods", "must contain at least one method"})
		}
	}
	for i, workflow := range normalized.Workflows {
		field := fmt.Sprintf("implementsWorkflows[%d]", i)
		if workflow.Kind == "" {
			errors = append(errors, ValidationError{field + ".kind", "is required"})
			continue
		}
		if err := v.ValidateWorkflowSpec(workflow.Kind, workflow.Version); err != nil {
			errors = append(errors, ValidationError{field, err.Error()})
		}
		if len(workflow.Operations) == 0 {
			errors = append(errors, ValidationError{field + ".operations", "must contain at least one operation"})
		}
	}
	for i, subscription := range normalized.Subscriptions {
		field := fmt.Sprintf("subscriptions[%d]", i)
		if subscription.Event == "" {
			errors = append(errors, ValidationError{field + ".event", "is required"})
			continue
		}
		if err := v.ValidateEventSpec(subscription.Event, subscription.Version); err != nil {
			errors = append(errors, ValidationError{field, err.Error()})
		}
	}
	return errors
}

func (v *Validator) ValidateResourceSpec(kind, version string) error {
	if err := validateKindShape(kind); err != nil {
		return err
	}
	if strings.HasPrefix(kind, officialKindNamespace) && !knownResourceKind(kind) {
		return fmt.Errorf("unknown resource kind: %s", kind)
	}
	if version != "v1" {
		return fmt.Errorf("unsupported version for %s: %s", kind, version)
	}
	return nil
}

func (v *Validator) ValidateRelationshipSpec(kind, version string) error {
	if err := validateKindShape(kind); err != nil {
		return err
	}
	if strings.HasPrefix(kind, officialKindNamespace) && !knownRelationshipKind(kind) {
		return fmt.Errorf("unknown relationship kind: %s", kind)
	}
	if version != "v1" {
		return fmt.Errorf("unsupported version for %s: %s", kind, version)
	}
	return nil
}

func (v *Validator) ValidateServiceSpec(kind, version string) error {
	if err := validateKindShape(kind); err != nil {
		return err
	}
	if strings.HasPrefix(kind, officialKindNamespace) && !knownServiceKind(kind) {
		return fmt.Errorf("unknown service kind: %s", kind)
	}
	if version != "v1" {
		return fmt.Errorf("unsupported version for %s: %s", kind, version)
	}
	return nil
}

// ValidateWorkflowSpec checks a workflow contract reference: the kind must be
// well formed (official kinds are restricted to the known list) and the only
// supported version is v1.
func (v *Validator) ValidateWorkflowSpec(kind, version string) error {
	if err := validateKindShape(kind); err != nil {
		return err
	}
	if strings.HasPrefix(kind, officialKindNamespace) && !knownWorkflowKind(kind) {
		return fmt.Errorf("unknown workflow kind: %s", kind)
	}
	if version != "v1" {
		return fmt.Errorf("unsupported version for %s: %s", kind, version)
	}
	return nil
}

func (v *Validator) ValidateEventSpec(kind, version string) error {
	if err := validateKindShape(kind); err != nil {
		return err
	}
	if strings.HasPrefix(kind, officialKindNamespace) && !knownEventKind(kind) {
		return fmt.Errorf("unknown event kind: %s", kind)
	}
	if version != "v1" {
		return fmt.Errorf("unsupported version for %s: %s", kind, version)
	}
	return nil
}

const officialKindNamespace = "orion.io/"

// thirdPartyNamespacePattern matches the reverse-DNS namespace of a
// third-party kind: lowercase labels separated by at least one dot.
var thirdPartyNamespacePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

// thirdPartyNamePattern matches the name of a third-party kind: lowercase
// dot-separated identifiers such as "analytics.pipeline".
var thirdPartyNamePattern = regexp.MustCompile(`^[a-z][a-z0-9]*(\.[a-z][a-z0-9]*)*$`)

// validateKindShape enforces the namespace/name shape of every kind.
// Official kinds keep the "orion.io/" namespace and are checked against the
// known* lists; any other namespace must be a valid reverse-DNS namespace
// with a lowercase dot-separated name.
func validateKindShape(kind string) error {
	if kind == "" {
		return fmt.Errorf("kind is required")
	}
	if strings.HasPrefix(kind, officialKindNamespace) {
		return nil
	}
	separator := strings.Index(kind, "/")
	if separator <= 0 || separator == len(kind)-1 {
		return fmt.Errorf("invalid kind %q: must be <namespace>/<name>", kind)
	}
	namespace, name := kind[:separator], kind[separator+1:]
	if !thirdPartyNamespacePattern.MatchString(namespace) {
		return fmt.Errorf("invalid kind %q: namespace %q must be lowercase reverse-DNS with at least one dot", kind, namespace)
	}
	if !thirdPartyNamePattern.MatchString(name) {
		return fmt.Errorf("invalid kind %q: name %q must be lowercase dot-separated identifiers", kind, name)
	}
	return nil
}

func knownResourceKind(kind string) bool {
	switch kind {
	case resources.StorageVolumeKind, resources.StorageSnapshotKind, resources.StorageFilesystemKind, resources.StorageObjectKind, resources.StorageShareKind,
		resources.ComputeInstanceKind, resources.ComputeHostKind, resources.ComputeBaremetalKind,
		resources.NetworkNetworkKind, resources.NetworkSubnetKind, resources.NetworkPortKind, resources.NetworkRouterKind, resources.NetworkFloatingIpKind,
		resources.LoadbalancerLoadbalancerKind, resources.LoadbalancerListenerKind, resources.LoadbalancerPoolKind, resources.LoadbalancerMemberKind, resources.LoadbalancerHealthmonitorKind,
		resources.SecretSecretKind, resources.SecretKeyKind, resources.SecretCertificateKind, resources.DNSZoneKind, resources.DNSRecordKind,
		resources.ImageImageKind, resources.BackupJobKind, resources.DatabaseInstanceKind, resources.MonitoringMetricKind, resources.MonitoringAlarmKind, resources.HAProtectionKind,
		resources.ResourceBillingAccountKind:
		return true
	default:
		return false
	}
}

func knownRelationshipKind(kind string) bool {
	switch kind {
	case relationships.StorageAttachmentKind, relationships.NetworkPortAttachmentKind, relationships.NetworkFloatingIpBindingKind,
		relationships.LoadbalancerMembershipKind, relationships.SecretAttachmentKind, relationships.LoadbalancerCertificateBindingKind:
		return true
	default:
		return false
	}
}

func knownServiceKind(kind string) bool {
	switch kind {
	case services.ServiceBillingReportKind, services.ServiceBillingMeteringKind, services.ServiceBillingInvoiceKind, services.ServiceSecretManagerKind:
		return true
	default:
		return false
	}
}

func knownEventKind(kind string) bool {
	switch kind {
	case events.ResourceCreatedKind, events.ResourceUpdatedKind, events.ResourceDeletedKind,
		events.UsageRecordedKind, events.OperationCompletedKind, events.ProviderUnavailableKind,
		events.QuotaExceededKind, events.SecretRotatedKind:
		return true
	default:
		return false
	}
}

func knownWorkflowKind(kind string) bool {
	switch kind {
	case workflows.AutomationStackKind, workflows.AutomationWorkspaceKind, workflows.AutomationPlanKind,
		workflows.AutomationExecutionKind, workflows.AutomationStateKind, workflows.AutomationModuleKind:
		return true
	default:
		return false
	}
}

func (v *Validator) ValidateCapabilityDependencies(
	kind string,
	capabilities map[string]interface{},
	implementedKinds []string,
) []ValidationError {
	var errors []ValidationError

	// Check snapshots: true requires storage.snapshot implementation
	if snapshots, ok := capabilities["snapshots"]; ok {
		if snapshots == true {
			hasSnapshotImpl := false
			for _, k := range implementedKinds {
				if k == "orion.io/storage.snapshot" {
					hasSnapshotImpl = true
					break
				}
			}
			if !hasSnapshotImpl {
				errors = append(errors, ValidationError{
					Field:   "capabilities.snapshots",
					Message: "snapshots: true requires implementation of orion.io/storage.snapshot",
				})
			}
		}
	}

	return errors
}
