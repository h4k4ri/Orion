package plugin

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type ManifestBuilder struct {
	manifest map[string]interface{}
}

func NewManifest(cfg Config) *ManifestBuilder {
	return &ManifestBuilder{
		manifest: map[string]interface{}{
			"apiVersion": "orion.io/v1",
			"pluginId":   cfg.ID,
			"name":       cfg.Name,
			"version":    cfg.Version,
			"vendor":     cfg.Vendor,
			"runtime": map[string]string{
				"protocol":        "grpc",
				"protocolVersion": "v1",
			},
			"implements":              []interface{}{},
			"implementsRelationships": []interface{}{},
			"implementsServices":      []interface{}{},
			"subscriptions":           []interface{}{},
			"implementsWorkflows":     []interface{}{},
			"requires":                []interface{}{},
			"permissions":             []interface{}{},
			"publishes":               []interface{}{},
		},
	}
}

func (mb *ManifestBuilder) AddResource(kind, version string, ops []string, capabilities map[string]interface{}) *ManifestBuilder {
	resource := map[string]interface{}{
		"kind":         kind,
		"version":      version,
		"operations":   ops,
		"capabilities": capabilities,
	}

	impl := mb.manifest["implements"].([]interface{})
	mb.manifest["implements"] = append(impl, resource)
	return mb
}

func (mb *ManifestBuilder) AddRelationship(kind, version, role string, ops []string) *ManifestBuilder {
	relationship := map[string]interface{}{
		"kind":       kind,
		"version":    version,
		"role":       role,
		"operations": ops,
	}

	impl := mb.manifest["implementsRelationships"].([]interface{})
	mb.manifest["implementsRelationships"] = append(impl, relationship)
	return mb
}

// AddService records an RPC-style service contract implemented by the plugin.
func (mb *ManifestBuilder) AddService(kind, version string, methods []string) *ManifestBuilder {
	service := map[string]interface{}{
		"kind":    kind,
		"version": version,
		"methods": methods,
	}

	impl := mb.manifest["implementsServices"].([]interface{})
	mb.manifest["implementsServices"] = append(impl, service)
	return mb
}

// AddSubscription records an event contract consumed by the plugin. Event
// registrations are also declared as subscriptions in the manifest.
func (mb *ManifestBuilder) AddSubscription(event, version string) *ManifestBuilder {
	subscription := map[string]interface{}{
		"event":   event,
		"version": version,
	}

	impl := mb.manifest["subscriptions"].([]interface{})
	mb.manifest["subscriptions"] = append(impl, subscription)
	return mb
}

// AddWorkflow records a compound workflow contract implemented by the plugin.
func (mb *ManifestBuilder) AddWorkflow(kind, version string, ops []string) *ManifestBuilder {
	workflow := map[string]interface{}{
		"kind":       kind,
		"version":    version,
		"operations": ops,
	}

	impl := mb.manifest["implementsWorkflows"].([]interface{})
	mb.manifest["implementsWorkflows"] = append(impl, workflow)
	return mb
}

// AddRequire records a contract the plugin needs from another plugin.
func (mb *ManifestBuilder) AddRequire(kind, version string) *ManifestBuilder {
	requirement := map[string]interface{}{
		"kind":    kind,
		"version": version,
	}

	impl := mb.manifest["requires"].([]interface{})
	mb.manifest["requires"] = append(impl, requirement)
	return mb
}

// AddPermission records a permission requested by the plugin.
func (mb *ManifestBuilder) AddPermission(permission string) *ManifestBuilder {
	impl := mb.manifest["permissions"].([]interface{})
	mb.manifest["permissions"] = append(impl, permission)
	return mb
}

// AddPublish records an event contract emitted by the plugin.
func (mb *ManifestBuilder) AddPublish(event, version string) *ManifestBuilder {
	publication := map[string]interface{}{
		"event":   event,
		"version": version,
	}

	impl := mb.manifest["publishes"].([]interface{})
	mb.manifest["publishes"] = append(impl, publication)
	return mb
}

// SetConfiguration declares the schema used to validate plugin configuration.
func (mb *ManifestBuilder) SetConfiguration(schema map[string]interface{}) *ManifestBuilder {
	mb.manifest["configuration"] = schema
	return mb
}

// SetPersistence declares the storage needs of the plugin.
func (mb *ManifestBuilder) SetPersistence(fields map[string]interface{}) *ManifestBuilder {
	mb.manifest["persistence"] = fields
	return mb
}

// SetCompatibility declares the runtime versions the plugin supports.
func (mb *ManifestBuilder) SetCompatibility(runtimes []string) *ManifestBuilder {
	mb.manifest["compatibility"] = runtimes
	return mb
}

// SetExecution declares execution restrictions and requirements.
func (mb *ManifestBuilder) SetExecution(rules map[string]interface{}) *ManifestBuilder {
	mb.manifest["execution"] = rules
	return mb
}

// AddEndpoint declares an interface exposed by the plugin.
func (mb *ManifestBuilder) AddEndpoint(fields map[string]interface{}) *ManifestBuilder {
	endpoints, _ := mb.manifest["endpoints"].([]interface{})
	mb.manifest["endpoints"] = append(endpoints, fields)
	return mb
}

// SetLifecycle declares initialization, upgrade and shutdown hooks.
func (mb *ManifestBuilder) SetLifecycle(hooks map[string]interface{}) *ManifestBuilder {
	mb.manifest["lifecycle"] = hooks
	return mb
}

// provides aggregates every contract implemented by the plugin into a single
// list of kind/version/type entries, so consumers do not need to merge the
// per-type sections.
func (mb *ManifestBuilder) buildProvides() {
	provides := []interface{}{}

	if resources, ok := mb.manifest["implements"].([]interface{}); ok {
		for _, entry := range resources {
			resource, ok := entry.(map[string]interface{})
			if !ok {
				continue
			}
			provides = append(provides, map[string]interface{}{
				"kind":    resource["kind"],
				"version": resource["version"],
				"type":    "resource",
			})
		}
	}
	if relationships, ok := mb.manifest["implementsRelationships"].([]interface{}); ok {
		for _, entry := range relationships {
			relationship, ok := entry.(map[string]interface{})
			if !ok {
				continue
			}
			provides = append(provides, map[string]interface{}{
				"kind":    relationship["kind"],
				"version": relationship["version"],
				"type":    "relationship",
			})
		}
	}
	if services, ok := mb.manifest["implementsServices"].([]interface{}); ok {
		for _, entry := range services {
			service, ok := entry.(map[string]interface{})
			if !ok {
				continue
			}
			provides = append(provides, map[string]interface{}{
				"kind":    service["kind"],
				"version": service["version"],
				"type":    "service",
			})
		}
	}
	if workflows, ok := mb.manifest["implementsWorkflows"].([]interface{}); ok {
		for _, entry := range workflows {
			workflow, ok := entry.(map[string]interface{})
			if !ok {
				continue
			}
			provides = append(provides, map[string]interface{}{
				"kind":    workflow["kind"],
				"version": workflow["version"],
				"type":    "workflow",
			})
		}
	}
	mb.manifest["provides"] = provides
}

func (mb *ManifestBuilder) Build() map[string]interface{} {
	mb.buildProvides()
	return mb.manifest
}

// ManifestJSON serializes the manifest using stable indentation for humans and
// for tools that inspect installed plugins.
func (mb *ManifestBuilder) ManifestJSON() ([]byte, error) {
	return json.MarshalIndent(mb.Build(), "", "  ")
}

// WriteManifest writes the manifest atomically, so a plugin manager never
// observes a partially-written file during discovery or startup.
func (mb *ManifestBuilder) WriteManifest(path string) error {
	if path == "" {
		return fmt.Errorf("manifest path is required")
	}
	data, err := mb.ManifestJSON()
	if err != nil {
		return fmt.Errorf("marshal plugin manifest: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create manifest directory: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".manifest-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary manifest: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return fmt.Errorf("set manifest permissions: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write manifest: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close manifest: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("publish manifest: %w", err)
	}
	return nil
}

// WriteManifest publishes the current plugin registration as a manifest.
func (p *Plugin) WriteManifest(path string) error {
	return (&ManifestBuilder{manifest: p.Manifest()}).WriteManifest(path)
}
