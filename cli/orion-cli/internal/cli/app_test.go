package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func newFixtureServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		response := fixtureResponse(r)
		if response == "" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"code":"not_found","message":"unknown route"}}`)
			return
		}
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func fixtureResponse(r *http.Request) string {
	path := r.URL.Path
	switch {
	case path == "/healthz":
		return `{"status":"ok"}`
	case r.Method == http.MethodPost && path == "/v1/auth/tokens":
		return testTokenJSON
	case r.Method == http.MethodGet && path == "/v1/auth/tokens":
		return testTokenJSON
	case r.Method == http.MethodPost && path == "/v1/auth/login":
		return `{"projects":[{"id":"proj-1","name":"One"},{"id":"proj-2","name":"Two"}]}`
	case r.Method == http.MethodGet && path == "/v1/images":
		return `{"images":[` + testImageJSON + `]}`
	case r.Method == http.MethodGet && path == "/v1/images/img-1":
		return `{"image":` + testImageJSON + `}`
	case r.Method == http.MethodGet && path == "/v1/hosts":
		return `{"hosts":[` + testHostJSON + `]}`
	case r.Method == http.MethodGet && path == "/v1/hosts/host-1":
		return `{"host":` + testHostJSON + `}`
	case r.Method == http.MethodPost && strings.HasPrefix(path, "/v1/hosts/host-1/"):
		return `{"host":` + testHostJSON + `}`
	case r.Method == http.MethodGet && path == "/v1/networks":
		return `{"networks":[` + testNetworkJSON + `]}`
	case r.Method == http.MethodGet && path == "/v1/networks/net-1":
		return `{"network":` + testNetworkJSON + `}`
	case r.Method == http.MethodPost && path == "/v1/networks":
		return `{"network":` + testNetworkJSON + `}`
	case r.Method == http.MethodGet && path == "/v1/subnets":
		return `{"subnets":[` + testSubnetJSON + `]}`
	case r.Method == http.MethodGet && path == "/v1/subnets/sub-1":
		return `{"subnet":` + testSubnetJSON + `}`
	case r.Method == http.MethodPost && path == "/v1/subnets":
		return `{"subnet":` + testSubnetJSON + `}`
	case r.Method == http.MethodGet && path == "/v1/ports":
		return `{"ports":[` + testPortJSON + `]}`
	case r.Method == http.MethodGet && path == "/v1/ports/port-1":
		return `{"port":` + testPortJSON + `}`
	case r.Method == http.MethodPost && path == "/v1/ports":
		return `{"port":` + testPortJSON + `}`
	case r.Method == http.MethodGet && path == "/v1/servers":
		return `{"servers":[` + testServerJSON + `]}`
	case r.Method == http.MethodGet && path == "/v1/servers/srv-1":
		return `{"server":` + testServerJSON + `}`
	case r.Method == http.MethodPost && path == "/v1/servers":
		return `{"server":` + testServerJSON + `,"task":` + testTaskJSON + `}`
	case r.Method == http.MethodDelete && path == "/v1/servers/srv-1":
		return `{"task":` + testTaskJSON + `}`
	case r.Method == http.MethodPost && (path == "/v1/servers/srv-1/attach-volume" || path == "/v1/servers/srv-1/detach-volume"):
		return `{"server":` + testServerJSON + `,"task":` + testTaskJSON + `}`
	case r.Method == http.MethodGet && path == "/v1/tasks/task-1":
		return `{"task":` + testTaskJSON + `}`
	case r.Method == http.MethodGet && path == "/v1/volumes":
		return `{"volumes":[` + testVolumeJSON + `]}`
	case r.Method == http.MethodGet && path == "/v1/volumes/vol-1":
		return `{"volume":` + testVolumeJSON + `}`
	case r.Method == http.MethodPost && path == "/v1/volumes":
		return `{"volume":` + testVolumeJSON + `}`
	case r.Method == http.MethodDelete && path == "/v1/volumes/vol-1":
		return `{}`
	}
	return ""
}

func newErrorServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":{"code":"internal","message":"exploded"}}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newRecordingServer(t *testing.T, response string) (*httptest.Server, *string) {
	t.Helper()
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		body = string(data)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(srv.Close)
	return srv, &body
}

func TestTokenIssueCommand(t *testing.T) {
	srv := newFixtureServer(t)
	client := testClientForURL(srv.URL)

	out, err := captureStdout(t, func() error { return (&tokenIssueCmd{}).Run(client) })
	if err != nil {
		t.Fatalf("human output: %v", err)
	}
	for _, want := range []string{"[TOKEN]", "tok-1", "project project=proj-1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("human output missing %q:\n%s", want, out)
		}
	}

	out, err = captureStdout(t, func() error { return (&tokenIssueCmd{outputFlags: outputFlags{Output: "json"}}).Run(client) })
	if err != nil {
		t.Fatalf("json output: %v", err)
	}
	if !strings.Contains(out, `"token"`) || !strings.Contains(out, "tok-1") {
		t.Fatalf("json output missing token envelope:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&tokenIssueCmd{outputFlags: outputFlags{Field: "value"}}).Run(client)
	})
	if err != nil {
		t.Fatalf("field output: %v", err)
	}
	if out != "tok-1\n" {
		t.Fatalf("field output = %q", out)
	}

	out, err = captureStdout(t, func() error { return (&tokenIssueCmd{ValueOnly: true}).Run(client) })
	if err != nil {
		t.Fatalf("value only output: %v", err)
	}
	if out != "tok-1\n" {
		t.Fatalf("value only output = %q", out)
	}

	if err := (&tokenIssueCmd{}).Run(testClientForURL(newErrorServer(t).URL)); err == nil {
		t.Fatal("expected token issue to fail")
	}
}

func TestTokenIssueScope(t *testing.T) {
	srv, body := newRecordingServer(t, testTokenJSON)
	client := testClientForURL(srv.URL)

	if err := (&tokenIssueCmd{Scope: "project", Project: "proj-9", ValueOnly: true}).Run(client); err != nil {
		t.Fatalf("issue project token: %v", err)
	}
	if !strings.Contains(*body, `"project_id":"proj-9"`) {
		t.Fatalf("project scope missing from request: %s", *body)
	}

	if err := (&tokenIssueCmd{Scope: "system", ValueOnly: true}).Run(client); err != nil {
		t.Fatalf("issue system token: %v", err)
	}
	if !strings.Contains(*body, `"type":"system"`) {
		t.Fatalf("system scope missing from request: %s", *body)
	}
}

func TestTokenValidateCommand(t *testing.T) {
	srv := newFixtureServer(t)
	client := testClientForURL(srv.URL)

	if err := (&tokenValidateCmd{}).Run(client); err == nil {
		t.Fatal("expected validation without a token to fail")
	}

	out, err := captureStdout(t, func() error { return (&tokenValidateCmd{TokenValue: "tok-1"}).Run(client) })
	if err != nil {
		t.Fatalf("human output: %v", err)
	}
	if !strings.Contains(out, "[TOKEN]") || !strings.Contains(out, "tok-1") {
		t.Fatalf("human output missing token:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&tokenValidateCmd{TokenValue: "tok-1", outputFlags: outputFlags{Output: "json"}}).Run(client)
	})
	if err != nil {
		t.Fatalf("json output: %v", err)
	}
	if !strings.Contains(out, `"token"`) {
		t.Fatalf("json output missing token:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&tokenValidateCmd{TokenValue: "tok-1", outputFlags: outputFlags{Field: "value"}}).Run(client)
	})
	if err != nil {
		t.Fatalf("field output: %v", err)
	}
	if out != "tok-1\n" {
		t.Fatalf("field output = %q", out)
	}

	if err := (&tokenValidateCmd{TokenValue: "tok-1"}).Run(testClientForURL(newErrorServer(t).URL)); err == nil {
		t.Fatal("expected validation to fail")
	}
}

func TestHealthCheckCommand(t *testing.T) {
	srv := newFixtureServer(t)
	client := testClientForURL(srv.URL)

	out, err := captureStdout(t, func() error { return (&healthCheckCmd{}).Run(client) })
	if err != nil {
		t.Fatalf("human output: %v", err)
	}
	if !strings.Contains(out, "[HEALTH]") || !strings.Contains(out, "ok") {
		t.Fatalf("human output missing health rows:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&healthCheckCmd{outputFlags: outputFlags{Output: "json"}}).Run(client)
	})
	if err != nil {
		t.Fatalf("json output: %v", err)
	}
	if !strings.Contains(out, `"checks"`) || !strings.Contains(out, "ok") {
		t.Fatalf("json output missing checks:\n%s", out)
	}
}

func TestImageCommands(t *testing.T) {
	srv := newFixtureServer(t)
	client := testClientForURL(srv.URL)

	out, err := captureStdout(t, func() error { return (&imageListCmd{}).Run(client) })
	if err != nil {
		t.Fatalf("list human: %v", err)
	}
	if !strings.Contains(out, "[IMAGES]") || !strings.Contains(out, "img-1") {
		t.Fatalf("list human missing image:\n%s", out)
	}

	out, err = captureStdout(t, func() error { return (&imageListCmd{listOutputFlags{outputFlags{Output: "json"}, true}}).Run(client) })
	if err != nil {
		t.Fatalf("list json: %v", err)
	}
	if !strings.Contains(out, `"images"`) {
		t.Fatalf("list json missing images:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&imageListCmd{listOutputFlags: listOutputFlags{outputFlags: outputFlags{Field: "name"}}}).Run(client)
	})
	if err != nil {
		t.Fatalf("list field: %v", err)
	}
	if out != "cirros\n" {
		t.Fatalf("list field output = %q", out)
	}

	out, err = captureStdout(t, func() error { return (&imageListCmd{listOutputFlags{outputFlags{}, true}}).Run(client) })
	if err != nil {
		t.Fatalf("list wide: %v", err)
	}
	if !strings.Contains(out, "ARCH") {
		t.Fatalf("list wide missing ARCH column:\n%s", out)
	}

	out, err = captureStdout(t, func() error { return (&imageGetCmd{ID: "img-1"}).Run(client) })
	if err != nil {
		t.Fatalf("get human: %v", err)
	}
	if !strings.Contains(out, "[IMAGE]") || !strings.Contains(out, "img-1") {
		t.Fatalf("get human missing image:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&imageGetCmd{ID: "img-1", outputFlags: outputFlags{Output: "json"}}).Run(client)
	})
	if err != nil {
		t.Fatalf("get json: %v", err)
	}
	if !strings.Contains(out, `"image"`) {
		t.Fatalf("get json missing image:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&imageGetCmd{ID: "img-1", outputFlags: outputFlags{Field: "id"}}).Run(client)
	})
	if err != nil {
		t.Fatalf("get field: %v", err)
	}
	if out != "img-1\n" {
		t.Fatalf("get field output = %q", out)
	}

	errorClient := testClientForURL(newErrorServer(t).URL)
	if err := (&imageListCmd{}).Run(errorClient); err == nil {
		t.Fatal("expected image list to fail")
	}
	if err := (&imageGetCmd{ID: "img-1"}).Run(errorClient); err == nil {
		t.Fatal("expected image get to fail")
	}
}

func TestHostCommands(t *testing.T) {
	srv := newFixtureServer(t)
	client := testClientForURL(srv.URL)

	out, err := captureStdout(t, func() error { return (&hostListCmd{}).Run(client) })
	if err != nil {
		t.Fatalf("list human: %v", err)
	}
	if !strings.Contains(out, "[HOSTS]") || !strings.Contains(out, "host-1") {
		t.Fatalf("list human missing host:\n%s", out)
	}

	out, err = captureStdout(t, func() error { return (&hostListCmd{listOutputFlags{outputFlags{Output: "json"}, false}}).Run(client) })
	if err != nil {
		t.Fatalf("list json: %v", err)
	}
	if !strings.Contains(out, `"hosts"`) {
		t.Fatalf("list json missing hosts:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&hostListCmd{listOutputFlags: listOutputFlags{outputFlags: outputFlags{Field: "host_id"}}}).Run(client)
	})
	if err != nil {
		t.Fatalf("list field: %v", err)
	}
	if out != "host-1\n" {
		t.Fatalf("list field output = %q", out)
	}

	out, err = captureStdout(t, func() error { return (&hostListCmd{listOutputFlags{outputFlags{}, true}}).Run(client) })
	if err != nil {
		t.Fatalf("list wide: %v", err)
	}
	if !strings.Contains(out, "TRAITS") {
		t.Fatalf("list wide missing traits column:\n%s", out)
	}

	out, err = captureStdout(t, func() error { return (&hostGetCmd{ID: "host-1"}).Run(client) })
	if err != nil {
		t.Fatalf("get human: %v", err)
	}
	if !strings.Contains(out, "[HOST]") || !strings.Contains(out, "host-1") {
		t.Fatalf("get human missing host:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&hostGetCmd{ID: "host-1", outputFlags: outputFlags{Field: "cell_id"}}).Run(client)
	})
	if err != nil {
		t.Fatalf("get field: %v", err)
	}
	if out != "cell-1\n" {
		t.Fatalf("get field output = %q", out)
	}

	for name, run := range map[string]func() error{
		"enable":  func() error { return (&hostEnableCmd{ID: "host-1"}).Run(client) },
		"disable": func() error { return (&hostDisableCmd{ID: "host-1"}).Run(client) },
		"drain":   func() error { return (&hostDrainCmd{ID: "host-1"}).Run(client) },
		"undrain": func() error { return (&hostUndrainCmd{ID: "host-1"}).Run(client) },
	} {
		out, err := captureStdout(t, run)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.Contains(out, "host-1") {
			t.Fatalf("%s output missing host:\n%s", name, out)
		}
	}

	if err := (&hostEnableCmd{ID: "host-1"}).Run(testClientForURL(newErrorServer(t).URL)); err == nil {
		t.Fatal("expected host enable to fail")
	}
}

func TestNetworkCommands(t *testing.T) {
	srv := newFixtureServer(t)
	client := testClientForURL(srv.URL)

	for name, run := range map[string]func() error{
		"list human": func() error { return (&networkListCmd{}).Run(client) },
		"get human":  func() error { return (&networkGetCmd{ID: "net-1"}).Run(client) },
	} {
		out, err := captureStdout(t, run)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.Contains(out, "net-1") {
			t.Fatalf("%s output missing network:\n%s", name, out)
		}
	}

	out, err := captureStdout(t, func() error {
		return (&networkListCmd{listOutputFlags{outputFlags{Output: "json"}, false}}).Run(client)
	})
	if err != nil {
		t.Fatalf("list json: %v", err)
	}
	if !strings.Contains(out, `"networks"`) {
		t.Fatalf("list json missing networks:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&networkListCmd{listOutputFlags: listOutputFlags{outputFlags: outputFlags{Field: "name"}}}).Run(client)
	})
	if err != nil {
		t.Fatalf("list field: %v", err)
	}
	if out != "net\n" {
		t.Fatalf("list field output = %q", out)
	}

	out, err = captureStdout(t, func() error { return (&networkListCmd{listOutputFlags{outputFlags{}, true}}).Run(client) })
	if err != nil {
		t.Fatalf("list wide: %v", err)
	}
	if !strings.Contains(out, "CREATED_AT") {
		t.Fatalf("list wide missing created_at:\n%s", out)
	}

	recording, body := newRecordingServer(t, `{"network":`+testNetworkJSON+`}`)
	recordClient := testClientForURL(recording.URL)
	out, err = captureStdout(t, func() error { return (&networkCreateCmd{Name: "net"}).Run(recordClient) })
	if err != nil {
		t.Fatalf("create with default project: %v", err)
	}
	if !strings.Contains(out, "net-1") {
		t.Fatalf("create output missing network:\n%s", out)
	}
	if !strings.Contains(*body, `"project_id":"proj-1"`) {
		t.Fatalf("create did not use the configured project: %s", *body)
	}

	fallbackClient := NewClient(Config{NetworkURL: recording.URL})
	if err := (&networkCreateCmd{Name: "net"}).Run(fallbackClient); err != nil {
		t.Fatalf("create with fallback project: %v", err)
	}
	if !strings.Contains(*body, `"project_id":"proj_admin"`) {
		t.Fatalf("create did not fall back to proj_admin: %s", *body)
	}

	if err := (&networkCreateCmd{Project: "proj-explicit", Name: "net"}).Run(recordClient); err != nil {
		t.Fatalf("create with explicit project: %v", err)
	}
	if !strings.Contains(*body, `"project_id":"proj-explicit"`) {
		t.Fatalf("create did not use the explicit project: %s", *body)
	}

	errorClient := testClientForURL(newErrorServer(t).URL)
	if err := (&networkListCmd{}).Run(errorClient); err == nil {
		t.Fatal("expected network list to fail")
	}
	if err := (&networkGetCmd{ID: "net-1"}).Run(errorClient); err == nil {
		t.Fatal("expected network get to fail")
	}
	if err := (&networkCreateCmd{Name: "net"}).Run(errorClient); err == nil {
		t.Fatal("expected network create to fail")
	}
}

func TestSubnetCommands(t *testing.T) {
	srv := newFixtureServer(t)
	client := testClientForURL(srv.URL)

	out, err := captureStdout(t, func() error { return (&subnetListCmd{}).Run(client) })
	if err != nil {
		t.Fatalf("list human: %v", err)
	}
	if !strings.Contains(out, "[SUBNETS]") || !strings.Contains(out, "sub-1") {
		t.Fatalf("list human missing subnet:\n%s", out)
	}

	out, err = captureStdout(t, func() error { return (&subnetGetCmd{ID: "sub-1"}).Run(client) })
	if err != nil {
		t.Fatalf("get human: %v", err)
	}
	if !strings.Contains(out, "[SUBNET]") || !strings.Contains(out, "10.0.0.0/24") {
		t.Fatalf("get human missing subnet:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&subnetListCmd{listOutputFlags{outputFlags{Output: "json"}, false}}).Run(client)
	})
	if err != nil {
		t.Fatalf("list json: %v", err)
	}
	if !strings.Contains(out, `"subnets"`) {
		t.Fatalf("list json missing subnets:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&subnetListCmd{listOutputFlags: listOutputFlags{outputFlags: outputFlags{Field: "cidr"}}}).Run(client)
	})
	if err != nil {
		t.Fatalf("list field: %v", err)
	}
	if out != "10.0.0.0/24\n" {
		t.Fatalf("list field output = %q", out)
	}

	out, err = captureStdout(t, func() error { return (&subnetGetCmd{ID: "sub-1", outputFlags: outputFlags{Field: "id"}}).Run(client) })
	if err != nil {
		t.Fatalf("get field: %v", err)
	}
	if out != "sub-1\n" {
		t.Fatalf("get field output = %q", out)
	}

	errorClient := testClientForURL(newErrorServer(t).URL)
	if err := (&subnetListCmd{}).Run(errorClient); err == nil {
		t.Fatal("expected subnet list to fail")
	}
	if err := (&subnetGetCmd{ID: "sub-1"}).Run(errorClient); err == nil {
		t.Fatal("expected subnet get to fail")
	}
	if err := (&subnetCreateCmd{Network: "net-1", Name: "sub", CIDR: "10.0.0.0/24"}).Run(errorClient); err == nil {
		t.Fatal("expected subnet create to fail")
	}
}

func TestSubnetCreateRequestBody(t *testing.T) {
	srv, body := newRecordingServer(t, `{"subnet":`+testSubnetJSON+`}`)
	client := testClientForURL(srv.URL)
	cmd := &subnetCreateCmd{Project: "proj-1", Network: "net-1", Name: "sub", CIDR: "10.0.0.0/24", Gateway: "10.0.0.1", EnableDHCP: true}
	out, err := captureStdout(t, func() error { return cmd.Run(client) })
	if err != nil {
		t.Fatalf("create subnet: %v", err)
	}
	if !strings.Contains(out, "sub-1") {
		t.Fatalf("create output missing subnet:\n%s", out)
	}
	for _, want := range []string{`"network_id":"net-1"`, `"cidr":"10.0.0.0/24"`, `"gateway_ip":"10.0.0.1"`, `"enable_dhcp":true`} {
		if !strings.Contains(*body, want) {
			t.Fatalf("create body missing %q: %s", want, *body)
		}
	}
}

func TestPortCommands(t *testing.T) {
	srv := newFixtureServer(t)
	client := testClientForURL(srv.URL)

	out, err := captureStdout(t, func() error { return (&portListCmd{}).Run(client) })
	if err != nil {
		t.Fatalf("list human: %v", err)
	}
	if !strings.Contains(out, "[PORTS]") || !strings.Contains(out, "port-1") {
		t.Fatalf("list human missing port:\n%s", out)
	}

	out, err = captureStdout(t, func() error { return (&portGetCmd{ID: "port-1"}).Run(client) })
	if err != nil {
		t.Fatalf("get human: %v", err)
	}
	if !strings.Contains(out, "[PORT]") || !strings.Contains(out, "10.0.0.5") {
		t.Fatalf("get human missing port:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&portListCmd{listOutputFlags{outputFlags{Output: "json"}, false}}).Run(client)
	})
	if err != nil {
		t.Fatalf("list json: %v", err)
	}
	if !strings.Contains(out, `"ports"`) {
		t.Fatalf("list json missing ports:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&portListCmd{listOutputFlags: listOutputFlags{outputFlags: outputFlags{Field: "mac_address"}}}).Run(client)
	})
	if err != nil {
		t.Fatalf("list field: %v", err)
	}
	if out != "aa:bb:cc:dd:ee:ff\n" {
		t.Fatalf("list field output = %q", out)
	}

	out, err = captureStdout(t, func() error {
		return (&portGetCmd{ID: "port-1", outputFlags: outputFlags{Field: "status"}}).Run(client)
	})
	if err != nil {
		t.Fatalf("get field: %v", err)
	}
	if out != "active\n" {
		t.Fatalf("get field output = %q", out)
	}

	recording, body := newRecordingServer(t, `{"port":`+testPortJSON+`}`)
	recordClient := testClientForURL(recording.URL)
	cmd := &portCreateCmd{Project: "proj-1", Network: "net-1", DeviceID: "srv-1", DeviceOwner: "compute:nova", BindingHost: "host-9"}
	if _, err := captureStdout(t, func() error { return cmd.Run(recordClient) }); err != nil {
		t.Fatalf("create port: %v", err)
	}
	for _, want := range []string{`"network_id":"net-1"`, `"device_id":"srv-1"`, `"binding_host_id":"host-9"`} {
		if !strings.Contains(*body, want) {
			t.Fatalf("create body missing %q: %s", want, *body)
		}
	}

	errorClient := testClientForURL(newErrorServer(t).URL)
	if err := (&portListCmd{}).Run(errorClient); err == nil {
		t.Fatal("expected port list to fail")
	}
	if err := (&portGetCmd{ID: "port-1"}).Run(errorClient); err == nil {
		t.Fatal("expected port get to fail")
	}
	if err := (&portCreateCmd{Network: "net-1"}).Run(errorClient); err == nil {
		t.Fatal("expected port create to fail")
	}
}

func TestServerCommands(t *testing.T) {
	srv := newFixtureServer(t)
	client := testClientForURL(srv.URL)

	if err := (&serverListCmd{}).Run(client); err == nil {
		t.Fatal("expected server list without a token to fail")
	}

	out, err := captureStdout(t, func() error { return (&serverListCmd{tokenFlag: tokenFlag{Token: "tok-1"}}).Run(client) })
	if err != nil {
		t.Fatalf("list human: %v", err)
	}
	if !strings.Contains(out, "[SERVERS]") || !strings.Contains(out, "srv-1") {
		t.Fatalf("list human missing server:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&serverListCmd{tokenFlag: tokenFlag{Token: "tok-1"}, listOutputFlags: listOutputFlags{outputFlags: outputFlags{Output: "json"}}}).Run(client)
	})
	if err != nil {
		t.Fatalf("list json: %v", err)
	}
	if !strings.Contains(out, `"servers"`) {
		t.Fatalf("list json missing servers:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&serverListCmd{tokenFlag: tokenFlag{Token: "tok-1"}, listOutputFlags: listOutputFlags{outputFlags: outputFlags{Field: "name"}}}).Run(client)
	})
	if err != nil {
		t.Fatalf("list field: %v", err)
	}
	if out != "web\n" {
		t.Fatalf("list field output = %q", out)
	}

	out, err = captureStdout(t, func() error {
		return (&serverListCmd{tokenFlag: tokenFlag{Token: "tok-1"}, listOutputFlags: listOutputFlags{Wide: true}}).Run(client)
	})
	if err != nil {
		t.Fatalf("list wide: %v", err)
	}
	if !strings.Contains(out, "PORTS") {
		t.Fatalf("list wide missing ports column:\n%s", out)
	}

	out, err = captureStdout(t, func() error { return (&serverGetCmd{ID: "srv-1", tokenFlag: tokenFlag{Token: "tok-1"}}).Run(client) })
	if err != nil {
		t.Fatalf("get human: %v", err)
	}
	if !strings.Contains(out, "[SERVER]") || !strings.Contains(out, "srv-1") {
		t.Fatalf("get human missing server:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&serverGetCmd{ID: "srv-1", tokenFlag: tokenFlag{Token: "tok-1"}, outputFlags: outputFlags{Field: "flavor"}}).Run(client)
	})
	if err != nil {
		t.Fatalf("get field: %v", err)
	}
	if out != "tiny\n" {
		t.Fatalf("get field output = %q", out)
	}

	out, err = captureStdout(t, func() error { return (&serverDeleteCmd{ID: "srv-1", tokenFlag: tokenFlag{Token: "tok-1"}}).Run(client) })
	if err != nil {
		t.Fatalf("delete human: %v", err)
	}
	if !strings.Contains(out, "[TASK]") || !strings.Contains(out, "task-1") {
		t.Fatalf("delete human missing task:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&serverDeleteCmd{ID: "srv-1", tokenFlag: tokenFlag{Token: "tok-1"}, outputFlags: outputFlags{Output: "json"}}).Run(client)
	})
	if err != nil {
		t.Fatalf("delete json: %v", err)
	}
	if !strings.Contains(out, `"task"`) {
		t.Fatalf("delete json missing task:\n%s", out)
	}

	if err := (&serverGetCmd{ID: "srv-1"}).Run(client); err == nil {
		t.Fatal("expected server get without a token to fail")
	}

	errorClient := testClientForURL(newErrorServer(t).URL)
	if err := (&serverListCmd{tokenFlag: tokenFlag{Token: "tok-1"}}).Run(errorClient); err == nil {
		t.Fatal("expected server list to fail")
	}
	if err := (&serverDeleteCmd{ID: "srv-1", tokenFlag: tokenFlag{Token: "tok-1"}}).Run(errorClient); err == nil {
		t.Fatal("expected server delete to fail")
	}
}

func TestServerCreateAndVolumeAttachments(t *testing.T) {
	recording, body := newRecordingServer(t, `{"server":`+testServerJSON+`,"task":`+testTaskJSON+`}`)
	client := testClientForURL(recording.URL)

	create := &serverCreateCmd{Name: "web", Image: "img-1", Flavor: "tiny", Networks: "net-1, net-2", Traits: "general, ssd", tokenFlag: tokenFlag{Token: "tok-1"}}
	out, err := captureStdout(t, func() error { return create.Run(client) })
	if err != nil {
		t.Fatalf("create human: %v", err)
	}
	for _, want := range []string{"[SERVER]", "[TASK]", "srv-1", "task-1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("create human missing %q:\n%s", want, out)
		}
	}
	for _, want := range []string{`"name":"web"`, `"image_id":"img-1"`, `"networks":["net-1","net-2"]`, `"traits_required":["general","ssd"]`} {
		if !strings.Contains(*body, want) {
			t.Fatalf("create body missing %q: %s", want, *body)
		}
	}

	out, err = captureStdout(t, func() error {
		return (&serverCreateCmd{Name: "web", Image: "img-1", tokenFlag: tokenFlag{Token: "tok-1"}, outputFlags: outputFlags{Output: "json"}}).Run(client)
	})
	if err != nil {
		t.Fatalf("create json: %v", err)
	}
	if !strings.Contains(out, `"server"`) {
		t.Fatalf("create json missing server:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&serverCreateCmd{Name: "web", Image: "img-1", tokenFlag: tokenFlag{Token: "tok-1"}, outputFlags: outputFlags{Field: "server.id"}}).Run(client)
	})
	if err != nil {
		t.Fatalf("create field: %v", err)
	}
	if out != "srv-1\n" {
		t.Fatalf("create field output = %q", out)
	}

	if err := (&serverCreateCmd{Name: "web", Image: "img-1"}).Run(client); err == nil {
		t.Fatal("expected server create without a token to fail")
	}

	attach := &serverAttachVolumeCmd{ID: "srv-1", Volume: "vol-1", tokenFlag: tokenFlag{Token: "tok-1"}}
	out, err = captureStdout(t, func() error { return attach.Run(client) })
	if err != nil {
		t.Fatalf("attach human: %v", err)
	}
	if !strings.Contains(out, "task-1") {
		t.Fatalf("attach human missing task:\n%s", out)
	}
	if !strings.Contains(*body, `"volume_id":"vol-1"`) {
		t.Fatalf("attach body missing volume: %s", *body)
	}

	out, err = captureStdout(t, func() error {
		return (&serverAttachVolumeCmd{ID: "srv-1", Volume: "vol-1", tokenFlag: tokenFlag{Token: "tok-1"}, outputFlags: outputFlags{Field: "task.id"}}).Run(client)
	})
	if err != nil {
		t.Fatalf("attach field: %v", err)
	}
	if out != "task-1\n" {
		t.Fatalf("attach field output = %q", out)
	}

	detach := &serverDetachVolumeCmd{ID: "srv-1", Volume: "vol-1", tokenFlag: tokenFlag{Token: "tok-1"}}
	out, err = captureStdout(t, func() error { return detach.Run(client) })
	if err != nil {
		t.Fatalf("detach human: %v", err)
	}
	if !strings.Contains(out, "task-1") {
		t.Fatalf("detach human missing task:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&serverDetachVolumeCmd{ID: "srv-1", Volume: "vol-1", tokenFlag: tokenFlag{Token: "tok-1"}, outputFlags: outputFlags{Output: "json"}}).Run(client)
	})
	if err != nil {
		t.Fatalf("detach json: %v", err)
	}
	if !strings.Contains(out, `"task"`) {
		t.Fatalf("detach json missing task:\n%s", out)
	}
}

func TestVolumeCommands(t *testing.T) {
	srv := newFixtureServer(t)
	client := testClientForURL(srv.URL)

	out, err := captureStdout(t, func() error { return (&volumeListCmd{tokenFlag: tokenFlag{Token: "tok-1"}}).Run(client) })
	if err != nil {
		t.Fatalf("list human: %v", err)
	}
	if !strings.Contains(out, "[VOLUMES]") || !strings.Contains(out, "vol-1") {
		t.Fatalf("list human missing volume:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&volumeListCmd{tokenFlag: tokenFlag{Token: "tok-1"}, listOutputFlags: listOutputFlags{outputFlags: outputFlags{Output: "json"}}}).Run(client)
	})
	if err != nil {
		t.Fatalf("list json: %v", err)
	}
	if !strings.Contains(out, `"volumes"`) {
		t.Fatalf("list json missing volumes:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&volumeListCmd{tokenFlag: tokenFlag{Token: "tok-1"}, listOutputFlags: listOutputFlags{outputFlags: outputFlags{Field: "name"}}}).Run(client)
	})
	if err != nil {
		t.Fatalf("list field: %v", err)
	}
	if out != "data\n" {
		t.Fatalf("list field output = %q", out)
	}

	out, err = captureStdout(t, func() error {
		return (&volumeListCmd{tokenFlag: tokenFlag{Token: "tok-1"}, listOutputFlags: listOutputFlags{Wide: true}}).Run(client)
	})
	if err != nil {
		t.Fatalf("list wide: %v", err)
	}
	if !strings.Contains(out, "BACKEND") {
		t.Fatalf("list wide missing backend column:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&volumeGetCmd{ID: "vol-1", tokenFlag: tokenFlag{Token: "tok-1"}}).Run(client)
	})
	if err != nil {
		t.Fatalf("get human: %v", err)
	}
	if !strings.Contains(out, "[VOLUME]") || !strings.Contains(out, "vol-1") {
		t.Fatalf("get human missing volume:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&volumeGetCmd{ID: "vol-1", tokenFlag: tokenFlag{Token: "tok-1"}, outputFlags: outputFlags{Field: "size_gb"}}).Run(client)
	})
	if err != nil {
		t.Fatalf("get field: %v", err)
	}
	if out != "10\n" {
		t.Fatalf("get field output = %q", out)
	}

	out, err = captureStdout(t, func() error {
		return (&volumeCreateCmd{Name: "data", SizeGB: 5, tokenFlag: tokenFlag{Token: "tok-1"}}).Run(client)
	})
	if err != nil {
		t.Fatalf("create human: %v", err)
	}
	if !strings.Contains(out, "vol-1") {
		t.Fatalf("create human missing volume:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&volumeDeleteCmd{ID: "vol-1", tokenFlag: tokenFlag{Token: "tok-1"}}).Run(client)
	})
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if out != "" {
		t.Fatalf("delete output = %q, want empty", out)
	}

	if err := (&volumeListCmd{}).Run(client); err == nil {
		t.Fatal("expected volume list without a token to fail")
	}
	if err := (&volumeGetCmd{ID: "vol-1"}).Run(client); err == nil {
		t.Fatal("expected volume get without a token to fail")
	}
	if err := (&volumeCreateCmd{Name: "data"}).Run(client); err == nil {
		t.Fatal("expected volume create without a token to fail")
	}
	if err := (&volumeDeleteCmd{ID: "vol-1"}).Run(client); err == nil {
		t.Fatal("expected volume delete without a token to fail")
	}

	errorClient := testClientForURL(newErrorServer(t).URL)
	if err := (&volumeListCmd{tokenFlag: tokenFlag{Token: "tok-1"}}).Run(errorClient); err == nil {
		t.Fatal("expected volume list to fail")
	}
	if err := (&volumeDeleteCmd{ID: "vol-1", tokenFlag: tokenFlag{Token: "tok-1"}}).Run(errorClient); err == nil {
		t.Fatal("expected volume delete to fail")
	}
}

func TestVolumeCreateRequestBody(t *testing.T) {
	srv, body := newRecordingServer(t, `{"volume":`+testVolumeJSON+`}`)
	client := testClientForURL(srv.URL)
	cmd := &volumeCreateCmd{Name: "data", SizeGB: 5, tokenFlag: tokenFlag{Token: "tok-1"}}
	if _, err := captureStdout(t, func() error { return cmd.Run(client) }); err != nil {
		t.Fatalf("create volume: %v", err)
	}
	for _, want := range []string{`"name":"data"`, `"size_gb":5`} {
		if !strings.Contains(*body, want) {
			t.Fatalf("create body missing %q: %s", want, *body)
		}
	}
}

func TestTaskCommand(t *testing.T) {
	srv := newFixtureServer(t)
	client := testClientForURL(srv.URL)

	out, err := captureStdout(t, func() error { return (&taskGetCmd{ID: "task-1", tokenFlag: tokenFlag{Token: "tok-1"}}).Run(client) })
	if err != nil {
		t.Fatalf("human: %v", err)
	}
	if !strings.Contains(out, "[TASK]") || !strings.Contains(out, "task-1") {
		t.Fatalf("human output missing task:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&taskGetCmd{ID: "task-1", tokenFlag: tokenFlag{Token: "tok-1"}, outputFlags: outputFlags{Output: "json"}}).Run(client)
	})
	if err != nil {
		t.Fatalf("json: %v", err)
	}
	if !strings.Contains(out, `"task"`) {
		t.Fatalf("json output missing task:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return (&taskGetCmd{ID: "task-1", tokenFlag: tokenFlag{Token: "tok-1"}, outputFlags: outputFlags{Field: "status"}}).Run(client)
	})
	if err != nil {
		t.Fatalf("field: %v", err)
	}
	if out != "pending\n" {
		t.Fatalf("field output = %q", out)
	}

	if err := (&taskGetCmd{ID: "task-1"}).Run(client); err == nil {
		t.Fatal("expected task get without a token to fail")
	}
	if err := (&taskGetCmd{ID: "task-1", tokenFlag: tokenFlag{Token: "tok-1"}}).Run(testClientForURL(newErrorServer(t).URL)); err == nil {
		t.Fatal("expected task get to fail")
	}
}

func TestSplitComma(t *testing.T) {
	if got := splitComma("   "); got != nil {
		t.Fatalf("splitComma(blank) = %#v, want nil", got)
	}
	got := splitComma(" net-1, net-2 ,, net-3 ")
	want := []string{"net-1", "net-2", "net-3"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("splitComma = %#v, want %#v", got, want)
	}
}

func TestEnvOrDefault(t *testing.T) {
	t.Setenv("ORION_TEST_ENV", "custom")
	if got := envOrDefault("ORION_TEST_ENV", "fallback"); got != "custom" {
		t.Fatalf("envOrDefault = %q, want custom", got)
	}
	t.Setenv("ORION_TEST_ENV", "")
	if got := envOrDefault("ORION_TEST_ENV", "fallback"); got != "fallback" {
		t.Fatalf("envOrDefault = %q, want fallback", got)
	}
}

func TestAuthLoginSuccess(t *testing.T) {
	configHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configHome)

	var loginBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/auth/login":
			data, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read login body: %v", err)
			}
			loginBody = string(data)
			_, _ = io.WriteString(w, `{"projects":[{"id":"proj-1","name":"One"},{"id":"proj-2","name":"Two"}]}`)
		case "/v1/auth/tokens":
			_, _ = io.WriteString(w, testTokenJSON)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := testClientForURL(srv.URL)
	var stdout, stderr strings.Builder
	cmd := &authLoginCmd{Username: "admin"}
	err := cmd.login(client, strings.NewReader("alice\n2\n"), &stdout, &stderr, func() ([]byte, error) {
		return []byte("secret"), nil
	})
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	for _, want := range []string{"Username [admin]: ", "1) One (proj-1)", "2) Two (proj-2)", "Saved credentials to config.", "Login successful. Token saved."} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("stdout missing %q:\n%s", want, stdout.String())
		}
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr: %s", stderr.String())
	}
	if !strings.Contains(loginBody, `"username":"alice"`) || !strings.Contains(loginBody, `"password":"secret"`) {
		t.Fatalf("unexpected login body: %s", loginBody)
	}

	creds, err := loadCredentials()
	if err != nil {
		t.Fatalf("load credentials: %v", err)
	}
	if creds.Token != "tok-1" || creds.ProjectID != "proj-2" {
		t.Fatalf("unexpected saved credentials: %#v", creds)
	}
}

func TestAuthLoginSelectionFallback(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv := newFixtureServer(t)
	client := testClientForURL(srv.URL)

	var stdout, stderr strings.Builder
	cmd := &authLoginCmd{Username: "admin"}
	err := cmd.login(client, strings.NewReader("\nnot-a-number\n"), &stdout, &stderr, func() ([]byte, error) {
		return []byte("secret"), nil
	})
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if !strings.Contains(stdout.String(), "Username [admin]: ") {
		t.Fatalf("stdout missing username prompt:\n%s", stdout.String())
	}
	creds, err := loadCredentials()
	if err != nil {
		t.Fatalf("load credentials: %v", err)
	}
	if creds.ProjectID != "proj-1" {
		t.Fatalf("project = %q, want first project", creds.ProjectID)
	}
}

func TestAuthLoginWithoutProjects(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"projects":[]}`)
	}))
	defer srv.Close()

	client := testClientForURL(srv.URL)
	var stdout, stderr strings.Builder
	cmd := &authLoginCmd{Username: "admin"}
	err := cmd.login(client, strings.NewReader("alice\n"), &stdout, &stderr, func() ([]byte, error) {
		return []byte("secret"), nil
	})
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if !strings.Contains(stdout.String(), "no projects available for this user") {
		t.Fatalf("stdout missing no-projects message:\n%s", stdout.String())
	}
	if _, err := loadCredentials(); err == nil {
		t.Fatal("expected no credentials to be saved")
	}
}

func TestAuthLoginFailures(t *testing.T) {
	t.Run("password read", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		client := testClientForURL(newFixtureServer(t).URL)
		var stdout, stderr strings.Builder
		cmd := &authLoginCmd{Username: "admin"}
		err := cmd.login(client, strings.NewReader("alice\n"), &stdout, &stderr, func() ([]byte, error) {
			return nil, os.ErrClosed
		})
		if err == nil {
			t.Fatal("expected password read failure")
		}
		if !strings.Contains(stdout.String(), "Password: ") {
			t.Fatalf("stdout missing password prompt:\n%s", stdout.String())
		}
	})

	t.Run("login request", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		client := testClientForURL(newErrorServer(t).URL)
		var stdout, stderr strings.Builder
		cmd := &authLoginCmd{Username: "admin"}
		err := cmd.login(client, strings.NewReader("alice\n"), &stdout, &stderr, func() ([]byte, error) {
			return []byte("secret"), nil
		})
		if err == nil {
			t.Fatal("expected login request failure")
		}
	})

	t.Run("token request", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/auth/login" {
				_, _ = io.WriteString(w, `{"projects":[{"id":"proj-1","name":"One"}]}`)
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"error":{"code":"internal","message":"exploded"}}`)
		}))
		defer srv.Close()

		client := testClientForURL(srv.URL)
		var stdout, stderr strings.Builder
		cmd := &authLoginCmd{Username: "admin"}
		err := cmd.login(client, strings.NewReader("alice\n1\n"), &stdout, &stderr, func() ([]byte, error) {
			return []byte("secret"), nil
		})
		if err == nil {
			t.Fatal("expected token request failure")
		}
	})

	t.Run("credentials save", func(t *testing.T) {
		blocking := t.TempDir() + "/blocking"
		if err := os.WriteFile(blocking, []byte("file"), 0o600); err != nil {
			t.Fatalf("write blocking file: %v", err)
		}
		t.Setenv("XDG_CONFIG_HOME", blocking)

		srv := newFixtureServer(t)
		client := testClientForURL(srv.URL)
		var stdout, stderr strings.Builder
		cmd := &authLoginCmd{Username: "admin"}
		err := cmd.login(client, strings.NewReader("alice\n1\n"), &stdout, &stderr, func() ([]byte, error) {
			return []byte("secret"), nil
		})
		if err != nil {
			t.Fatalf("login: %v", err)
		}
		if !strings.Contains(stderr.String(), "warning: failed to save credentials") {
			t.Fatalf("stderr missing save warning:\n%s", stderr.String())
		}
		if !strings.Contains(stdout.String(), "Login successful. Token saved.") {
			t.Fatalf("stdout missing success message:\n%s", stdout.String())
		}
	})
}

func TestAuthLoginRunWithoutTerminal(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	client := testClientForURL(newFixtureServer(t).URL)

	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatalf("create stdin pipe: %v", err)
	}
	defer readEnd.Close()
	defer writeEnd.Close()
	if _, err := io.WriteString(writeEnd, "alice\n"); err != nil {
		t.Fatalf("seed stdin: %v", err)
	}

	original := os.Stdin
	os.Stdin = readEnd
	t.Cleanup(func() { os.Stdin = original })

	cmd := &authLoginCmd{Username: "admin"}
	stdout, runErr := captureStdout(t, func() error { return cmd.Run(client) })
	if runErr == nil {
		t.Fatal("expected password read to fail without a terminal")
	}
	if !strings.Contains(stdout, "Password: ") {
		t.Fatalf("stdout missing password prompt:\n%s", stdout)
	}
}

func TestAuthLoginCredentialsJSON(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	client := testClientForURL(newFixtureServer(t).URL)
	var stdout, stderr strings.Builder
	cmd := &authLoginCmd{Username: "admin"}
	if err := cmd.login(client, strings.NewReader("alice\n1\n"), &stdout, &stderr, func() ([]byte, error) {
		return []byte("secret"), nil
	}); err != nil {
		t.Fatalf("login: %v", err)
	}
	path, err := credentialsPath()
	if err != nil {
		t.Fatalf("credentials path: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read credentials: %v", err)
	}
	var decoded savedCredentials
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("decode credentials: %v", err)
	}
	if decoded.Token != "tok-1" || decoded.ProjectID != "proj-1" {
		t.Fatalf("unexpected credentials: %#v", decoded)
	}
}
