package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/horizon/orion/libs/go/kit/authn"
	"github.com/horizon/orion/libs/go/kit/compute"
	"github.com/horizon/orion/libs/go/kit/image"
	networkkit "github.com/horizon/orion/libs/go/kit/network"
	"github.com/horizon/orion/libs/go/kit/task"
	volumekit "github.com/horizon/orion/libs/go/kit/volume"
)

const testTokenJSON = `{"token":{"value":"tok-1","actor":{"user_id":"user-1","username":"alice","roles":["admin"],"scope":{"type":"project","project_id":"proj-1"}},"issued_at":"2026-01-02T03:04:05Z","expires_at":"2026-01-02T03:04:05Z"}}`

const testHostJSON = `{"host_id":"host-1","cell_id":"cell-1","group":"default","enabled":true,"traits":["general"],"inventory":{"vcpus_total":8,"vcpus_allocated":2},"generation":3}`

const testNetworkJSON = `{"id":"net-1","project_id":"proj-1","name":"net","status":"active"}`

const testSubnetJSON = `{"id":"sub-1","project_id":"proj-1","network_id":"net-1","name":"sub","cidr":"10.0.0.0/24","gateway_ip":"10.0.0.1","enable_dhcp":true}`

const testPortJSON = `{"id":"port-1","project_id":"proj-1","network_id":"net-1","device_id":"srv-1","mac_address":"aa:bb:cc:dd:ee:ff","fixed_ips":[{"subnet_id":"sub-1","ip_address":"10.0.0.5"}],"status":"active"}`

const testServerJSON = `{"id":"srv-1","project_id":"proj-1","name":"web","image_id":"img-1","flavor":"tiny","port_ids":["port-1"],"status":"active"}`

const testTaskJSON = `{"id":"task-1","kind":"server.create","status":"pending","target_ref":"srv-1"}`

const testVolumeJSON = `{"id":"vol-1","project_id":"proj-1","name":"data","size_gb":10,"status":"available"}`

const testImageJSON = `{"id":"img-1","name":"cirros","status":"active","disk_format":"qcow2","min_disk_gb":1}`

type apiCase struct {
	name     string
	call     func(*Client) (any, error)
	method   string
	path     string
	response string
	wantBody string
	headers  map[string]string
	verify   func(t *testing.T, got any)
}

func TestClientEndpoints(t *testing.T) {
	tests := []apiCase{
		{
			name: "issue token",
			call: func(c *Client) (any, error) {
				return c.IssueToken(context.Background(), AuthenticateRequest{Username: "alice", Password: "secret", Scope: authn.Scope{Type: authn.ScopeTypeProject, ProjectID: "proj-1"}})
			},
			method:   http.MethodPost,
			path:     "/v1/auth/tokens",
			response: testTokenJSON,
			wantBody: `"password":"secret"`,
			verify: func(t *testing.T, got any) {
				token := got.(authn.Token)
				if token.Value != "tok-1" || token.Actor.Username != "alice" {
					t.Fatalf("unexpected token: %#v", token)
				}
			},
		},
		{
			name:     "validate token",
			call:     func(c *Client) (any, error) { return c.ValidateToken(context.Background(), "tok-1") },
			method:   http.MethodGet,
			path:     "/v1/auth/tokens",
			response: testTokenJSON,
			headers:  map[string]string{"X-Subject-Token": "tok-1"},
			verify: func(t *testing.T, got any) {
				if got.(authn.Token).Value != "tok-1" {
					t.Fatalf("unexpected token: %#v", got)
				}
			},
		},
		{
			name:     "login",
			call:     func(c *Client) (any, error) { return c.Login(context.Background(), "alice", "secret") },
			method:   http.MethodPost,
			path:     "/v1/auth/login",
			response: `{"projects":[{"id":"p1","name":"One"},{"id":"p2","name":"Two"}]}`,
			wantBody: `"username":"alice"`,
			verify: func(t *testing.T, got any) {
				projects := got.([]struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				})
				if len(projects) != 2 || projects[1].Name != "Two" {
					t.Fatalf("unexpected projects: %#v", projects)
				}
			},
		},
		{
			name:     "list images",
			call:     func(c *Client) (any, error) { return c.ListImages(context.Background()) },
			method:   http.MethodGet,
			path:     "/v1/images",
			response: `{"images":[` + testImageJSON + `]}`,
			verify: func(t *testing.T, got any) {
				items := got.([]image.Image)
				if len(items) != 1 || items[0].ID != "img-1" {
					t.Fatalf("unexpected images: %#v", items)
				}
			},
		},
		{
			name:     "get image",
			call:     func(c *Client) (any, error) { return c.GetImage(context.Background(), "img-1") },
			method:   http.MethodGet,
			path:     "/v1/images/img-1",
			response: `{"image":` + testImageJSON + `}`,
			verify: func(t *testing.T, got any) {
				if got.(image.Image).Name != "cirros" {
					t.Fatalf("unexpected image: %#v", got)
				}
			},
		},
		{
			name:     "list hosts",
			call:     func(c *Client) (any, error) { return c.ListHosts(context.Background()) },
			method:   http.MethodGet,
			path:     "/v1/hosts",
			response: `{"hosts":[` + testHostJSON + `]}`,
			verify: func(t *testing.T, got any) {
				items := got.([]Host)
				if len(items) != 1 || items[0].HostID != "host-1" {
					t.Fatalf("unexpected hosts: %#v", items)
				}
			},
		},
		{
			name:     "get host",
			call:     func(c *Client) (any, error) { return c.GetHost(context.Background(), "host-1") },
			method:   http.MethodGet,
			path:     "/v1/hosts/host-1",
			response: `{"host":` + testHostJSON + `}`,
			verify: func(t *testing.T, got any) {
				if got.(Host).Inventory.VCPUsTotal != 8 {
					t.Fatalf("unexpected host: %#v", got)
				}
			},
		},
		{
			name:     "enable host",
			call:     func(c *Client) (any, error) { return c.EnableHost(context.Background(), "host-1") },
			method:   http.MethodPost,
			path:     "/v1/hosts/host-1/enable",
			response: `{"host":` + testHostJSON + `}`,
			verify:   verifyHostID,
		},
		{
			name:     "disable host",
			call:     func(c *Client) (any, error) { return c.DisableHost(context.Background(), "host-1") },
			method:   http.MethodPost,
			path:     "/v1/hosts/host-1/disable",
			response: `{"host":` + testHostJSON + `}`,
			verify:   verifyHostID,
		},
		{
			name:     "drain host",
			call:     func(c *Client) (any, error) { return c.DrainHost(context.Background(), "host-1") },
			method:   http.MethodPost,
			path:     "/v1/hosts/host-1/drain",
			response: `{"host":` + testHostJSON + `}`,
			verify:   verifyHostID,
		},
		{
			name:     "undrain host",
			call:     func(c *Client) (any, error) { return c.UndrainHost(context.Background(), "host-1") },
			method:   http.MethodPost,
			path:     "/v1/hosts/host-1/undrain",
			response: `{"host":` + testHostJSON + `}`,
			verify:   verifyHostID,
		},
		{
			name:     "list networks",
			call:     func(c *Client) (any, error) { return c.ListNetworks(context.Background()) },
			method:   http.MethodGet,
			path:     "/v1/networks",
			response: `{"networks":[` + testNetworkJSON + `]}`,
			verify: func(t *testing.T, got any) {
				items := got.([]networkkit.Network)
				if len(items) != 1 || items[0].ID != "net-1" {
					t.Fatalf("unexpected networks: %#v", items)
				}
			},
		},
		{
			name:     "get network",
			call:     func(c *Client) (any, error) { return c.GetNetwork(context.Background(), "net-1") },
			method:   http.MethodGet,
			path:     "/v1/networks/net-1",
			response: `{"network":` + testNetworkJSON + `}`,
			verify:   verifyNetworkID,
		},
		{
			name: "create network",
			call: func(c *Client) (any, error) {
				return c.CreateNetwork(context.Background(), networkkit.CreateNetworkRequest{ProjectID: "proj-1", Name: "net"})
			},
			method:   http.MethodPost,
			path:     "/v1/networks",
			response: `{"network":` + testNetworkJSON + `}`,
			wantBody: `"name":"net"`,
			verify:   verifyNetworkID,
		},
		{
			name:     "list subnets",
			call:     func(c *Client) (any, error) { return c.ListSubnets(context.Background()) },
			method:   http.MethodGet,
			path:     "/v1/subnets",
			response: `{"subnets":[` + testSubnetJSON + `]}`,
			verify: func(t *testing.T, got any) {
				items := got.([]networkkit.Subnet)
				if len(items) != 1 || items[0].CIDR != "10.0.0.0/24" {
					t.Fatalf("unexpected subnets: %#v", items)
				}
			},
		},
		{
			name:     "get subnet",
			call:     func(c *Client) (any, error) { return c.GetSubnet(context.Background(), "sub-1") },
			method:   http.MethodGet,
			path:     "/v1/subnets/sub-1",
			response: `{"subnet":` + testSubnetJSON + `}`,
			verify:   verifySubnetID,
		},
		{
			name: "create subnet",
			call: func(c *Client) (any, error) {
				return c.CreateSubnet(context.Background(), networkkit.CreateSubnetRequest{NetworkID: "net-1", Name: "sub", CIDR: "10.0.0.0/24"})
			},
			method:   http.MethodPost,
			path:     "/v1/subnets",
			response: `{"subnet":` + testSubnetJSON + `}`,
			wantBody: `"cidr":"10.0.0.0/24"`,
			verify:   verifySubnetID,
		},
		{
			name:     "list ports",
			call:     func(c *Client) (any, error) { return c.ListPorts(context.Background()) },
			method:   http.MethodGet,
			path:     "/v1/ports",
			response: `{"ports":[` + testPortJSON + `]}`,
			verify: func(t *testing.T, got any) {
				items := got.([]networkkit.Port)
				if len(items) != 1 || items[0].MACAddress != "aa:bb:cc:dd:ee:ff" {
					t.Fatalf("unexpected ports: %#v", items)
				}
			},
		},
		{
			name:     "get port",
			call:     func(c *Client) (any, error) { return c.GetPort(context.Background(), "port-1") },
			method:   http.MethodGet,
			path:     "/v1/ports/port-1",
			response: `{"port":` + testPortJSON + `}`,
			verify:   verifyPortID,
		},
		{
			name: "create port",
			call: func(c *Client) (any, error) {
				return c.CreatePort(context.Background(), networkkit.CreatePortRequest{NetworkID: "net-1", DeviceID: "srv-1"})
			},
			method:   http.MethodPost,
			path:     "/v1/ports",
			response: `{"port":` + testPortJSON + `}`,
			wantBody: `"device_id":"srv-1"`,
			verify:   verifyPortID,
		},
		{
			name:     "list servers",
			call:     func(c *Client) (any, error) { return c.ListServers(context.Background()) },
			method:   http.MethodGet,
			path:     "/v1/servers",
			response: `{"servers":[` + testServerJSON + `]}`,
			verify: func(t *testing.T, got any) {
				items := got.([]compute.Server)
				if len(items) != 1 || items[0].ID != "srv-1" {
					t.Fatalf("unexpected servers: %#v", items)
				}
			},
		},
		{
			name:     "get server",
			call:     func(c *Client) (any, error) { return c.GetServer(context.Background(), "srv-1") },
			method:   http.MethodGet,
			path:     "/v1/servers/srv-1",
			response: `{"server":` + testServerJSON + `}`,
			verify: func(t *testing.T, got any) {
				if got.(compute.Server).Flavor != "tiny" {
					t.Fatalf("unexpected server: %#v", got)
				}
			},
		},
		{
			name: "create server",
			call: func(c *Client) (any, error) {
				return c.CreateServer(context.Background(), compute.CreateServerRequest{Name: "web", ImageID: "img-1", Flavor: "tiny"})
			},
			method:   http.MethodPost,
			path:     "/v1/servers",
			response: `{"server":` + testServerJSON + `,"task":` + testTaskJSON + `}`,
			wantBody: `"flavor":"tiny"`,
			verify: func(t *testing.T, got any) {
				response := got.(compute.CreateServerResponse)
				if response.Server.ID != "srv-1" || response.Task.ID != "task-1" {
					t.Fatalf("unexpected create response: %#v", response)
				}
			},
		},
		{
			name:     "delete server",
			call:     func(c *Client) (any, error) { return c.DeleteServer(context.Background(), "srv-1") },
			method:   http.MethodDelete,
			path:     "/v1/servers/srv-1",
			response: `{"task":` + testTaskJSON + `}`,
			verify: func(t *testing.T, got any) {
				if got.(task.Task).ID != "task-1" {
					t.Fatalf("unexpected task: %#v", got)
				}
			},
		},
		{
			name:     "attach volume",
			call:     func(c *Client) (any, error) { return c.AttachVolume(context.Background(), "srv-1", "vol-1") },
			method:   http.MethodPost,
			path:     "/v1/servers/srv-1/attach-volume",
			response: `{"server":` + testServerJSON + `,"task":` + testTaskJSON + `}`,
			wantBody: `"volume_id":"vol-1"`,
			verify:   verifyCreateServerResponse,
		},
		{
			name:     "detach volume",
			call:     func(c *Client) (any, error) { return c.DetachVolume(context.Background(), "srv-1", "vol-1") },
			method:   http.MethodPost,
			path:     "/v1/servers/srv-1/detach-volume",
			response: `{"server":` + testServerJSON + `,"task":` + testTaskJSON + `}`,
			wantBody: `"volume_id":"vol-1"`,
			verify:   verifyCreateServerResponse,
		},
		{
			name:     "get task",
			call:     func(c *Client) (any, error) { return c.GetTask(context.Background(), "task-1") },
			method:   http.MethodGet,
			path:     "/v1/tasks/task-1",
			response: `{"task":` + testTaskJSON + `}`,
			verify: func(t *testing.T, got any) {
				if got.(task.Task).Kind != "server.create" {
					t.Fatalf("unexpected task: %#v", got)
				}
			},
		},
		{
			name:     "list volumes",
			call:     func(c *Client) (any, error) { return c.ListVolumes(context.Background()) },
			method:   http.MethodGet,
			path:     "/v1/volumes",
			response: `{"volumes":[` + testVolumeJSON + `]}`,
			verify: func(t *testing.T, got any) {
				items := got.([]volumekit.Volume)
				if len(items) != 1 || items[0].SizeGB != 10 {
					t.Fatalf("unexpected volumes: %#v", items)
				}
			},
		},
		{
			name:     "get volume",
			call:     func(c *Client) (any, error) { return c.GetVolume(context.Background(), "vol-1") },
			method:   http.MethodGet,
			path:     "/v1/volumes/vol-1",
			response: `{"volume":` + testVolumeJSON + `}`,
			verify: func(t *testing.T, got any) {
				if got.(volumekit.Volume).ID != "vol-1" {
					t.Fatalf("unexpected volume: %#v", got)
				}
			},
		},
		{
			name: "create volume",
			call: func(c *Client) (any, error) {
				return c.CreateVolume(context.Background(), volumekit.CreateVolumeRequest{Name: "data", SizeGB: 10})
			},
			method:   http.MethodPost,
			path:     "/v1/volumes",
			response: `{"volume":` + testVolumeJSON + `}`,
			wantBody: `"size_gb":10`,
			verify: func(t *testing.T, got any) {
				if got.(volumekit.Volume).Name != "data" {
					t.Fatalf("unexpected volume: %#v", got)
				}
			},
		},
		{
			name:     "delete volume",
			call:     func(c *Client) (any, error) { err := c.DeleteVolume(context.Background(), "vol-1"); return nil, err },
			method:   http.MethodDelete,
			path:     "/v1/volumes/vol-1",
			response: `{}`,
			verify: func(t *testing.T, got any) {
				if got != nil {
					t.Fatalf("delete volume returned a payload: %#v", got)
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runAPICase(t, tc)
		})
	}
}

func verifyHostID(t *testing.T, got any) {
	t.Helper()
	if got.(Host).HostID != "host-1" {
		t.Fatalf("unexpected host: %#v", got)
	}
}

func verifyNetworkID(t *testing.T, got any) {
	t.Helper()
	if got.(networkkit.Network).ID != "net-1" {
		t.Fatalf("unexpected network: %#v", got)
	}
}

func verifySubnetID(t *testing.T, got any) {
	t.Helper()
	if got.(networkkit.Subnet).ID != "sub-1" {
		t.Fatalf("unexpected subnet: %#v", got)
	}
}

func verifyPortID(t *testing.T, got any) {
	t.Helper()
	if got.(networkkit.Port).ID != "port-1" {
		t.Fatalf("unexpected port: %#v", got)
	}
}

func verifyCreateServerResponse(t *testing.T, got any) {
	t.Helper()
	response := got.(compute.CreateServerResponse)
	if response.Server.ID != "srv-1" || response.Task.ID != "task-1" {
		t.Fatalf("unexpected response: %#v", response)
	}
}

func runAPICase(t *testing.T, tc apiCase) {
	t.Helper()
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != tc.method {
			t.Errorf("method = %s, want %s", r.Method, tc.method)
		}
		if r.URL.Path != tc.path {
			t.Errorf("path = %s, want %s", r.URL.Path, tc.path)
		}
		if got := r.Header.Get("Authorization"); requiresAuth(tc.path) {
			if got != "Bearer tok-1" {
				t.Errorf("authorization = %q, want bearer token", got)
			}
		} else if got != "" {
			t.Errorf("authorization = %q, want none", got)
		}
		if tc.wantBody != "" {
			payload, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read body: %v", err)
			}
			body = string(payload)
			if got := r.Header.Get("Content-Type"); got != "application/json" {
				t.Errorf("content-type = %q, want application/json", got)
			}
		}
		for key, value := range tc.headers {
			if got := r.Header.Get(key); got != value {
				t.Errorf("header %s = %q, want %q", key, got, value)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, tc.response)
	}))
	defer srv.Close()

	client := testClientForURL(srv.URL)
	got, err := tc.call(client)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tc.wantBody != "" && !strings.Contains(body, tc.wantBody) {
		t.Fatalf("request body = %q, want substring %q", body, tc.wantBody)
	}
	if tc.verify != nil {
		tc.verify(t, got)
	}
}

func requiresAuth(path string) bool {
	return strings.HasPrefix(path, "/v1/servers") || strings.HasPrefix(path, "/v1/volumes") || strings.HasPrefix(path, "/v1/tasks")
}

func testClientForURL(url string) *Client {
	return NewClient(Config{
		APIURL:              url,
		IdentityURL:         url,
		PlacementURL:        url,
		ImageURL:            url,
		NetworkURL:          url,
		NodeAgentURL:        url,
		NetworkHostAgentURL: url,
		VolumeURL:           url,
		VolumeHostAgentURL:  url,
		Token:               "tok-1",
		DefaultProject:      "proj-1",
	})
}

func TestClientErrorResponses(t *testing.T) {
	ctx := context.Background()

	t.Run("api error envelope", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"code":"unauthorized","message":"invalid token"}}`)
		}))
		defer srv.Close()

		_, err := testClientForURL(srv.URL).GetServer(ctx, "srv-1")
		if err == nil || err.Error() != "unauthorized: invalid token" {
			t.Fatalf("error = %v, want envelope message", err)
		}
	})

	t.Run("plain text error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, "  boom  \n")
		}))
		defer srv.Close()

		_, err := testClientForURL(srv.URL).GetServer(ctx, "srv-1")
		if err == nil || err.Error() != "boom" {
			t.Fatalf("error = %v, want trimmed body", err)
		}
	})

	t.Run("empty error body", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer srv.Close()

		_, err := testClientForURL(srv.URL).GetServer(ctx, "srv-1")
		if err == nil || !strings.Contains(err.Error(), "503") {
			t.Fatalf("error = %v, want HTTP status fallback", err)
		}
	})

	t.Run("invalid json response", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, "not-json")
		}))
		defer srv.Close()

		_, err := testClientForURL(srv.URL).GetServer(ctx, "srv-1")
		if err == nil {
			t.Fatal("expected a decode error")
		}
	})

	t.Run("transport failure", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		url := srv.URL
		srv.Close()

		_, err := testClientForURL(url).GetServer(ctx, "srv-1")
		if err == nil {
			t.Fatal("expected a transport error")
		}
	})

	t.Run("invalid url", func(t *testing.T) {
		client := NewClient(Config{APIURL: "://invalid"})
		if _, err := client.GetServer(ctx, "srv-1"); err == nil {
			t.Fatal("expected a request construction error")
		}
	})

	t.Run("unmarshalable body", func(t *testing.T) {
		client := NewClient(Config{APIURL: "http://127.0.0.1:1"})
		err := client.doJSON(ctx, requestSpec{Method: http.MethodPost, URL: "http://127.0.0.1:1", Body: make(chan int)}, nil)
		if err == nil {
			t.Fatal("expected a marshal error")
		}
	})
}

func TestHealthChecks(t *testing.T) {
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	}))
	defer okSrv.Close()

	downSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	downURL := downSrv.URL
	downSrv.Close()

	client := NewClient(Config{
		APIURL:              okSrv.URL,
		IdentityURL:         okSrv.URL,
		PlacementURL:        okSrv.URL,
		ImageURL:            okSrv.URL,
		NetworkURL:          okSrv.URL,
		NodeAgentURL:        okSrv.URL,
		NetworkHostAgentURL: okSrv.URL,
		VolumeURL:           okSrv.URL,
		VolumeHostAgentURL:  downURL,
	})

	results := client.HealthChecks(context.Background())
	if len(results) != 9 {
		t.Fatalf("health results = %d, want 9", len(results))
	}
	if results[0].Name != "api" || results[0].Status != "ok" || results[0].Error != "" {
		t.Fatalf("unexpected api health: %#v", results[0])
	}
	last := results[len(results)-1]
	if last.Name != "volume-host-agent" || last.Status != "down" || last.Error == "" {
		t.Fatalf("unexpected failing health result: %#v", last)
	}
}

func TestNewClientFromEnv(t *testing.T) {
	configHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configHome)

	for _, key := range []string{
		"ORION_API_URL",
		"ORION_IDENTITY_URL",
		"ORION_PLACEMENT_URL",
		"ORION_IMAGE_URL",
		"ORION_NETWORK_URL",
		"ORION_NODE_AGENT_URL",
		"ORION_NETWORK_HOST_AGENT_URL",
		"ORION_VOLUME_URL",
		"ORION_VOLUME_HOST_AGENT_URL",
		"ORION_TOKEN",
	} {
		t.Setenv(key, "")
	}
	t.Setenv("ORION_API_URL", "http://api.example:9000")
	t.Setenv("ORION_TOKEN", "env-token")

	client := NewClientFromEnv()
	if client.cfg.APIURL != "http://api.example:9000" {
		t.Fatalf("api url = %q", client.cfg.APIURL)
	}
	if client.cfg.IdentityURL != "http://127.0.0.1:8081" {
		t.Fatalf("identity url = %q, want default", client.cfg.IdentityURL)
	}
	if client.cfg.VolumeHostAgentURL != "http://127.0.0.1:8088" {
		t.Fatalf("volume host agent url = %q, want default", client.cfg.VolumeHostAgentURL)
	}
	if client.cfg.Token != "env-token" {
		t.Fatalf("token = %q, want env token", client.cfg.Token)
	}

	if err := saveCredentials(savedCredentials{Token: "file-token", ProjectID: "proj-file"}); err != nil {
		t.Fatalf("save credentials: %v", err)
	}
	client = NewClientFromEnv()
	if client.cfg.Token != "file-token" {
		t.Fatalf("token = %q, want credentials token", client.cfg.Token)
	}
	if client.cfg.DefaultProject != "proj-file" {
		t.Fatalf("default project = %q, want credentials project", client.cfg.DefaultProject)
	}

	path := configHome + "/orion/credentials.json"
	if err := writeFileForTest(path, "not-json"); err != nil {
		t.Fatalf("write invalid credentials: %v", err)
	}
	client = NewClientFromEnv()
	if client.cfg.Token != "env-token" {
		t.Fatalf("token = %q, want env token when credentials are invalid", client.cfg.Token)
	}
}
