package orion

// discovery_test.go covers the discovery routes: contracts, plugins,
// providers, services and capabilities.

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestContractsListAndGet(t *testing.T) {
	var rec recorder
	listBody := `{"contracts":[{"kind":"orion.io/storage.volume","version":"v1","type":"resource","packageId":"orion.io"}]}`
	detailBody := `{"contract":{"kind":"orion.io/storage.volume","version":"v1","type":"resource",` +
		`"packageId":"orion.io","definition":{"properties":{"size":{"type":"integer"}}}}}`
	srv := stub(t, &rec, func(_ int, req *http.Request, _ string) (int, string) {
		switch req.URL.Path {
		case "/v1/contracts":
			return http.StatusOK, listBody
		case "/v1/contracts/orion.io/storage.volume/v1":
			return http.StatusOK, detailBody
		}
		return http.StatusNotFound, `{"error":{"code":"contract_not_found","message":"contract not found"}}`
	})
	c := newClient(t, srv, Config{})

	contracts, err := c.Contracts.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(contracts) != 1 {
		t.Fatalf("contracts: got %d, want 1", len(contracts))
	}
	if contracts[0].Kind != "orion.io/storage.volume" || contracts[0].Type != "resource" || contracts[0].PackageID != "orion.io" {
		t.Fatalf("unexpected contract: %+v", contracts[0])
	}

	detail, err := c.Contracts.Get("orion.io", "storage.volume", "v1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if detail.Kind != "orion.io/storage.volume" || detail.Definition == nil {
		t.Fatalf("unexpected contract detail: %+v", detail)
	}
	if _, ok := detail.Definition["properties"]; !ok {
		t.Fatalf("definition missing properties: %+v", detail.Definition)
	}

	reqs := rec.all()
	if len(reqs) != 2 {
		t.Fatalf("recorded %d requests, want 2", len(reqs))
	}
	// The kind is split into three path segments: namespace/name/version,
	// the internal slash must not be escaped into a single segment.
	if reqs[1].Path != "/v1/contracts/orion.io/storage.volume/v1" {
		t.Fatalf("detail path = %q", reqs[1].Path)
	}
	if strings.Contains(reqs[1].Path, "%2F") {
		t.Fatalf("detail path escaped the kind: %q", reqs[1].Path)
	}
}

func TestContractsGetRequiresSegments(t *testing.T) {
	var rec recorder
	srv := stub(t, &rec, always(http.StatusOK, `{"contract":{}}`))
	c := newClient(t, srv, Config{})

	if _, err := c.Contracts.Get("", "storage.volume", "v1"); err == nil {
		t.Fatal("Get succeeded with empty namespace, want error")
	}
	if got := rec.count(); got != 0 {
		t.Fatalf("recorded %d requests, want 0", got)
	}
}

func TestContractsNotFound(t *testing.T) {
	var rec recorder
	srv := stub(t, &rec, always(http.StatusNotFound, `{"error":{"code":"contract_not_found","message":"contract not found"}}`))
	c := newClient(t, srv, Config{})

	_, err := c.Contracts.Get("orion.io", "missing", "v1")
	apiErr, ok := AsAPIError(err)
	if !ok || !apiErr.IsNotFound() || apiErr.Code != "contract_not_found" {
		t.Fatalf("error = %v, want 404 contract_not_found", err)
	}
}

func TestPluginsListGetRegisterDelete(t *testing.T) {
	var rec recorder
	manifest := `{"name":"echo-plugin","version":"1.0.0","implements":[{"kind":"orion.io/test.echo","version":"v1"}]}`
	srv := stub(t, &rec, func(_ int, req *http.Request, _ string) (int, string) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/plugins":
			return http.StatusOK, `{"plugins":[` + fixturePlugin + `]}`
		case req.Method == http.MethodGet && req.URL.Path == "/v1/plugins/plug-1":
			return http.StatusOK, `{"plugin":` + fixturePlugin + `}`
		case req.Method == http.MethodPost && req.URL.Path == "/v1/plugins":
			return http.StatusCreated, `{"pluginId":"plug-9"}`
		case req.Method == http.MethodDelete && req.URL.Path == "/v1/plugins/plug-1":
			return http.StatusNoContent, ""
		case req.Method == http.MethodGet && req.URL.Path == "/v1/plugins/plug-missing":
			return http.StatusNotFound, `{"error":{"code":"plugin_not_found","message":"plugin not found"}}`
		}
		return http.StatusNotFound, `{"error":{"code":"plugin_not_found","message":"plugin not found"}}`
	})
	c := newClient(t, srv, Config{})

	plugins, err := c.Plugins.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(plugins) != 1 {
		t.Fatalf("plugins: got %d, want 1", len(plugins))
	}
	p := plugins[0]
	if p.PluginID != "plug-1" || p.Name != "echo-plugin" || p.Health.State != "HEALTHY" {
		t.Fatalf("unexpected plugin: %+v", p)
	}
	if p.Health.LastCheck == nil {
		t.Fatal("health.lastCheck not decoded")
	}
	if len(p.UnmetRequires) != 1 || p.UnmetRequires[0] != "orion.io/dep.service@v1" {
		t.Fatalf("unexpected unmetRequires: %+v", p.UnmetRequires)
	}

	detail, err := c.Plugins.Get("plug-1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if detail.PluginID != "plug-1" {
		t.Fatalf("unexpected plugin detail: %+v", detail)
	}

	pluginID, err := c.Plugins.Register(PluginRegistration{
		Name:     "echo-plugin",
		Version:  "1.0.0",
		Vendor:   "acme",
		Endpoint: "127.0.0.1:9001",
		Manifest: json.RawMessage(manifest),
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if pluginID != "plug-9" {
		t.Fatalf("pluginId = %q, want plug-9", pluginID)
	}

	if err := c.Plugins.Delete("plug-1"); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	_, err = c.Plugins.Get("plug-missing")
	if apiErr, ok := AsAPIError(err); !ok || !apiErr.IsNotFound() || apiErr.Code != "plugin_not_found" {
		t.Fatalf("Get missing plugin: %v, want 404 plugin_not_found", err)
	}

	reqs := rec.all()
	if len(reqs) != 5 {
		t.Fatalf("recorded %d requests, want 5", len(reqs))
	}
	if reqs[2].Method != http.MethodPost || reqs[2].Path != "/v1/plugins" {
		t.Fatalf("register request = %s %s", reqs[2].Method, reqs[2].Path)
	}
	if reqs[3].Method != http.MethodDelete || reqs[3].Path != "/v1/plugins/plug-1" {
		t.Fatalf("delete request = %s %s", reqs[3].Method, reqs[3].Path)
	}

	registerBody := decodeMap(t, reqs[2].Body)
	if registerBody["name"] != "echo-plugin" || registerBody["vendor"] != "acme" {
		t.Fatalf("unexpected register body: %s", reqs[2].Body)
	}
	rawManifest, ok := registerBody["manifest"].(map[string]any)
	if !ok {
		t.Fatalf("manifest is not a JSON object: %s", reqs[2].Body)
	}
	if rawManifest["version"] != "1.0.0" {
		t.Fatalf("unexpected manifest: %v", rawManifest)
	}
}

func TestProvidersListCreateDelete(t *testing.T) {
	var rec recorder
	provider := `{"providerId":"prov-1","pluginId":"plug-1","nodeId":"node-1","name":"",` +
		`"endpoint":"127.0.0.1:9000","config":{"backend":"memory"},"administrativeState":"ENABLED",` +
		`"healthState":"UNKNOWN","generation":1,"observedGeneration":0,` +
		`"createdAt":"2026-12-10T10:00:00Z","lastSeenAt":"2026-12-10T10:00:00Z"}`
	srv := stub(t, &rec, func(_ int, req *http.Request, _ string) (int, string) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/providers":
			return http.StatusOK, `{"providers":[` + provider + `]}`
		case req.Method == http.MethodPost && req.URL.Path == "/v1/providers":
			return http.StatusCreated, `{"provider":` + provider + `}`
		case req.Method == http.MethodDelete && req.URL.Path == "/v1/providers/prov-1":
			return http.StatusNoContent, ""
		}
		return http.StatusNotFound, `{"error":{"code":"not_found","message":"provider not found"}}`
	})
	c := newClient(t, srv, Config{})

	providers, err := c.Providers.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(providers) != 1 || providers[0].ProviderID != "prov-1" {
		t.Fatalf("unexpected providers: %+v", providers)
	}
	if providers[0].AdministrativeState != "ENABLED" {
		t.Fatalf("unexpected administrativeState: %+v", providers[0])
	}

	created, err := c.Providers.Create(ProviderRegistration{
		ProviderID: "prov-1",
		PluginID:   "plug-1",
		NodeID:     "node-1",
		Endpoint:   "127.0.0.1:9000",
		Config:     json.RawMessage(`{"backend":"memory"}`),
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if created.ProviderID != "prov-1" || created.PluginID != "plug-1" {
		t.Fatalf("unexpected provider: %+v", created)
	}

	if err := c.Providers.Delete("prov-1"); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	reqs := rec.all()
	if len(reqs) != 3 {
		t.Fatalf("recorded %d requests, want 3", len(reqs))
	}
	if reqs[1].Method != http.MethodPost || reqs[1].Path != "/v1/providers" {
		t.Fatalf("create request = %s %s", reqs[1].Method, reqs[1].Path)
	}
	body := decodeMap(t, reqs[1].Body)
	if body["providerId"] != "prov-1" || body["pluginId"] != "plug-1" {
		t.Fatalf("unexpected create body: %s", reqs[1].Body)
	}
	if _, ok := body["config"].(map[string]any); !ok {
		t.Fatalf("config is not a JSON object: %s", reqs[1].Body)
	}
	if reqs[2].Method != http.MethodDelete || reqs[2].Path != "/v1/providers/prov-1" {
		t.Fatalf("delete request = %s %s", reqs[2].Method, reqs[2].Path)
	}
}

func TestProvidersCreateValidationErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		code   string
		check  func(*APIError) bool
	}{
		{"duplicate", http.StatusConflict, "already_exists", (*APIError).IsConflict},
		{"missing ids", http.StatusBadRequest, "invalid_request", (*APIError).IsBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var rec recorder
			srv := stub(t, &rec, always(tc.status, `{"error":{"code":"`+tc.code+`","message":"nope"}}`))
			c := newClient(t, srv, Config{})

			_, err := c.Providers.Create(ProviderRegistration{ProviderID: "prov-1", PluginID: "plug-1"})
			apiErr, ok := AsAPIError(err)
			if !ok || !tc.check(apiErr) || apiErr.Code != tc.code {
				t.Fatalf("error = %v, want %d %s", err, tc.status, tc.code)
			}
			if tc.name == "duplicate" && !IsAlreadyExists(err) {
				t.Fatal("IsAlreadyExists = false")
			}
		})
	}
}

func TestServicesAndCapabilitiesList(t *testing.T) {
	var rec recorder
	srv := stub(t, &rec, func(_ int, req *http.Request, _ string) (int, string) {
		switch req.URL.Path {
		case "/v1/services":
			return http.StatusOK, `{"services":[{"kind":"orion.io/test.echo","version":"v1","plugins":["plug-1"]}]}`
		case "/v1/capabilities":
			return http.StatusOK, `{"capabilities":[{"kind":"orion.io/test.widget","version":"v1",` +
				`"capabilities":{"maxSize":100,"iops":1000}}]}`
		}
		return http.StatusNotFound, `{"error":{"code":"not_found","message":"unexpected route"}}`
	})
	c := newClient(t, srv, Config{})

	services, err := c.Services.List()
	if err != nil {
		t.Fatalf("Services.List: %v", err)
	}
	if len(services) != 1 || services[0].Kind != "orion.io/test.echo" {
		t.Fatalf("unexpected services: %+v", services)
	}
	if len(services[0].Plugins) != 1 || services[0].Plugins[0] != "plug-1" {
		t.Fatalf("unexpected service plugins: %+v", services[0].Plugins)
	}

	capabilities, err := c.Capabilities.List()
	if err != nil {
		t.Fatalf("Capabilities.List: %v", err)
	}
	if len(capabilities) != 1 || capabilities[0].Kind != "orion.io/test.widget" {
		t.Fatalf("unexpected capabilities: %+v", capabilities)
	}
	if capabilities[0].Capabilities["maxSize"] != float64(100) {
		t.Fatalf("unexpected capability map: %+v", capabilities[0].Capabilities)
	}
}
