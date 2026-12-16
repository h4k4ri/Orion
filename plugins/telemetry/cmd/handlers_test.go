package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	orionmetric "github.com/horizon/orion/plugins/telemetry/metric"
	"github.com/horizon/orion/sdk/go/plugin"
)

func useHandlerStore(t *testing.T) *telemetryStore {
	t.Helper()
	previous := _store
	store := newTelemetryStore()
	_store = store
	t.Cleanup(func() { _store = previous })
	return store
}

func callHandler(t *testing.T, handler func(context.Context, *plugin.ResourceRequest) (*plugin.ResourceResponse, error), payload string) *plugin.ResourceResponse {
	t.Helper()
	resp, err := handler(context.Background(), &plugin.ResourceRequest{RequestID: "test-request", Payload: []byte(payload)})
	if err != nil {
		t.Fatalf("handler returned a transport error: %v", err)
	}
	if resp == nil {
		t.Fatal("handler returned no response")
	}
	return resp
}

func decodeHandlerResult(t *testing.T, resp *plugin.ResourceResponse) map[string]interface{} {
	t.Helper()
	if !resp.Success {
		t.Fatalf("handler failed: %+v", resp.Error)
	}
	out := map[string]interface{}{}
	if len(resp.Result) == 0 {
		return out
	}
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		t.Fatalf("decode result %s: %v", resp.Result, err)
	}
	return out
}

func requireHandlerError(t *testing.T, resp *plugin.ResourceResponse, message string) {
	t.Helper()
	if resp.Success {
		t.Fatalf("handler succeeded, want failure containing %q (result %s)", message, resp.Result)
	}
	if resp.Error == nil {
		t.Fatal("failed response carries no error object")
	}
	if resp.Error.Code != "OPERATION_FAILED" {
		t.Errorf("error code = %q, want OPERATION_FAILED", resp.Error.Code)
	}
	if !strings.Contains(resp.Error.Message, message) {
		t.Errorf("error message = %q, want it to contain %q", resp.Error.Message, message)
	}
}

func TestHandleCreateMetric(t *testing.T) {
	useHandlerStore(t)

	created := decodeHandlerResult(t, callHandler(t, handleCreateMetric, `{"name":"cpu_usage"}`))
	if created["name"] != "cpu_usage" || created["type"] != "gauge" {
		t.Errorf("default metric = %v", created)
	}
	if created["timestamp"] == nil {
		t.Error("created metric carries no timestamp")
	}

	counter := decodeHandlerResult(t, callHandler(t, handleCreateMetric,
		`{"name":"requests_total","type":"counter","description":"requests","unit":"1"}`))
	if counter["type"] != "counter" || counter["description"] != "requests" || counter["unit"] != "1" {
		t.Errorf("counter metric = %v", counter)
	}

	requireHandlerError(t, callHandler(t, handleCreateMetric, `{"name":`), "unexpected end of JSON input")
	requireHandlerError(t, callHandler(t, handleCreateMetric, `{}`), "name is required")
	requireHandlerError(t, callHandler(t, handleCreateMetric, `{"name":"latency","type":"histogram"}`), "unsupported metric type")
	requireHandlerError(t, callHandler(t, handleCreateMetric, `{"name":"cpu_usage"}`), "metric already exists")
}

func TestHandleRecordMetric(t *testing.T) {
	useHandlerStore(t)
	if resp := callHandler(t, handleCreateMetric, `{"name":"cpu_usage"}`); !resp.Success {
		t.Fatalf("create metric: %+v", resp.Error)
	}

	recorded := decodeHandlerResult(t, callHandler(t, handleRecordMetric,
		`{"name":"cpu_usage","value":72.5,"labels":{"host":"node-a"}}`))
	if recorded["name"] != "cpu_usage" || recorded["value"] != 72.5 {
		t.Errorf("record result = %v", recorded)
	}
	if recorded["timestamp"] == nil {
		t.Error("record result carries no timestamp")
	}

	at := time.Unix(1700000000, 0).UTC()
	explicit := decodeHandlerResult(t, callHandler(t, handleRecordMetric,
		`{"name":"cpu_usage","value":10,"timestamp":1700000000}`))
	if explicit["timestamp"] != at.Format(time.RFC3339Nano) {
		t.Errorf("timestamp = %v, want %s", explicit["timestamp"], at.Format(time.RFC3339Nano))
	}

	requireHandlerError(t, callHandler(t, handleRecordMetric, `{"value":1}`), "name is required")
	requireHandlerError(t, callHandler(t, handleRecordMetric, `not json`), "invalid character")
	requireHandlerError(t, callHandler(t, handleRecordMetric, `{"name":"missing","value":1}`), "metric not found")
}

func TestHandleGetMetricAndList(t *testing.T) {
	useHandlerStore(t)
	callHandler(t, handleCreateMetric, `{"name":"cpu_usage"}`)
	callHandler(t, handleCreateMetric, `{"name":"memory_usage"}`)

	found := decodeHandlerResult(t, callHandler(t, handleGetMetric, `{"name":"cpu_usage"}`))
	if found["name"] != "cpu_usage" {
		t.Errorf("get result = %v", found)
	}

	listed := decodeHandlerResult(t, callHandler(t, handleListMetrics, ``))
	items, ok := listed["items"].([]interface{})
	if !ok || len(items) != 2 || listed["total"] != float64(2) {
		t.Errorf("list result = %v", listed)
	}
	first, _ := items[0].(map[string]interface{})
	if first["name"] != "cpu_usage" {
		t.Errorf("list is not sorted by name: %v", items)
	}

	requireHandlerError(t, callHandler(t, handleGetMetric, `{"name":"missing"}`), "metric not found")
	requireHandlerError(t, callHandler(t, handleGetMetric, `{"name":42}`), "name is required")
	requireHandlerError(t, callHandler(t, handleGetMetric, `{"name":`), "unexpected end of JSON input")
}

func TestHandleQueryMetrics(t *testing.T) {
	useHandlerStore(t)
	callHandler(t, handleCreateMetric, `{"name":"cpu_usage"}`)
	for _, point := range []string{
		`{"name":"cpu_usage","value":1,"timestamp":100}`,
		`{"name":"cpu_usage","value":2,"timestamp":200}`,
		`{"name":"cpu_usage","value":3,"timestamp":300}`,
	} {
		if resp := callHandler(t, handleRecordMetric, point); !resp.Success {
			t.Fatalf("record %s: %+v", point, resp.Error)
		}
	}

	windowed := decodeHandlerResult(t, callHandler(t, handleQueryMetrics,
		`{"expr":"cpu_usage","start":150,"end":250}`))
	series, ok := windowed["series"].([]interface{})
	if !ok || len(series) != 1 || windowed["total"] != float64(1) {
		t.Fatalf("windowed query = %v", windowed)
	}
	first, _ := series[0].(map[string]interface{})
	points, _ := first["dataPoints"].([]interface{})
	if len(points) != 1 {
		t.Fatalf("windowed data points = %v", points)
	}
	point, _ := points[0].(map[string]interface{})
	if point["value"] != float64(2) {
		t.Errorf("windowed point = %v, want the point at timestamp 200", point)
	}

	unbounded := decodeHandlerResult(t, callHandler(t, handleQueryMetrics, `{"expr":"cpu_usage"}`))
	unboundedSeries, _ := unbounded["series"].([]interface{})
	if len(unboundedSeries) != 1 {
		t.Fatalf("unbounded query = %v", unbounded)
	}
	all, _ := unboundedSeries[0].(map[string]interface{})
	if points, _ := all["dataPoints"].([]interface{}); len(points) != 3 {
		t.Errorf("unbounded data points = %v, want 3", points)
	}

	requireHandlerError(t, callHandler(t, handleQueryMetrics, `{"expr":`), "unexpected end of JSON input")
}

func TestHandleCreateAlert(t *testing.T) {
	useHandlerStore(t)

	created := decodeHandlerResult(t, callHandler(t, handleCreateAlert,
		`{"name":"cpu high","condition":"cpu_usage > 90","threshold":90,"severity":"critical"}`))
	if created["state"] != "inactive" || created["metric"] != "cpu_usage" {
		t.Errorf("alert = %v", created)
	}
	if created["duration"] != float64(time.Minute) {
		t.Errorf("default duration = %v, want %v", created["duration"], time.Minute)
	}
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatal("alert has no id")
	}

	explicit := decodeHandlerResult(t, callHandler(t, handleCreateAlert,
		`{"name":"queue depth","condition":"queue_depth above 10","metric":"queue_depth","duration":"5m"}`))
	if explicit["duration"] != float64(5*time.Minute) || explicit["metric"] != "queue_depth" {
		t.Errorf("alert with duration = %v", explicit)
	}

	requireHandlerError(t, callHandler(t, handleCreateAlert, `{"condition":"above 1"}`), "name and condition are required")
	requireHandlerError(t, callHandler(t, handleCreateAlert, `{"name":"x"}`), "name and condition are required")
	requireHandlerError(t, callHandler(t, handleCreateAlert, `{"name":"x","condition":"above 1","duration":"soon"}`), "invalid duration")
	requireHandlerError(t, callHandler(t, handleCreateAlert, `{"name":`), "unexpected end of JSON input")
}

func TestHandleGetAlertAndList(t *testing.T) {
	useHandlerStore(t)
	first := decodeHandlerResult(t, callHandler(t, handleCreateAlert,
		`{"name":"cpu high","condition":"cpu_usage > 90"}`))
	second := decodeHandlerResult(t, callHandler(t, handleCreateAlert,
		`{"name":"memory high","condition":"memory_usage > 90"}`))
	firstID, _ := first["id"].(string)
	secondID, _ := second["id"].(string)

	found := decodeHandlerResult(t, callHandler(t, handleGetAlert, `{"id":"`+firstID+`"}`))
	if found["name"] != "cpu high" {
		t.Errorf("get alert = %v", found)
	}

	listed := decodeHandlerResult(t, callHandler(t, handleListAlerts, ``))
	items, _ := listed["items"].([]interface{})
	if len(items) != 2 || listed["total"] != float64(2) {
		t.Errorf("list alerts = %v", listed)
	}
	firstListed, _ := items[0].(map[string]interface{})
	if firstID > secondID {
		if firstListed["id"] != secondID {
			t.Errorf("alerts are not sorted by id: %v", items)
		}
	} else if firstListed["id"] != firstID {
		t.Errorf("alerts are not sorted by id: %v", items)
	}

	requireHandlerError(t, callHandler(t, handleGetAlert, `{"id":"alert-missing"}`), "alert not found")
	requireHandlerError(t, callHandler(t, handleGetAlert, `{"id":7}`), "id is required")
	requireHandlerError(t, callHandler(t, handleGetAlert, `{"id":`), "unexpected end of JSON input")
}

func TestHandleCreateAndGetDashboard(t *testing.T) {
	useHandlerStore(t)

	created := decodeHandlerResult(t, callHandler(t, handleCreateDashboard,
		`{"name":"Operations","panels":[{"id":"p1","name":"CPU","type":"graph","targets":[{"expr":"cpu_usage"}]}]}`))
	if created["name"] != "Operations" {
		t.Errorf("dashboard = %v", created)
	}
	generatedID, _ := created["id"].(string)
	if generatedID == "" {
		t.Fatal("dashboard has no generated id")
	}
	panels, _ := created["panels"].([]interface{})
	if len(panels) != 1 {
		t.Errorf("panels = %v", panels)
	}

	pinned := decodeHandlerResult(t, callHandler(t, handleCreateDashboard, `{"id":"dash-pinned","name":"Pinned"}`))
	if pinned["id"] != "dash-pinned" {
		t.Errorf("dashboard with explicit id = %v", pinned)
	}

	found := decodeHandlerResult(t, callHandler(t, handleGetDashboard, `{"id":"dash-pinned"}`))
	if found["name"] != "Pinned" {
		t.Errorf("get dashboard = %v", found)
	}
	found = decodeHandlerResult(t, callHandler(t, handleGetDashboard, `{"id":"`+generatedID+`"}`))
	if found["name"] != "Operations" {
		t.Errorf("get dashboard = %v", found)
	}

	requireHandlerError(t, callHandler(t, handleCreateDashboard, `{"panels":[]}`), "name is required")
	requireHandlerError(t, callHandler(t, handleCreateDashboard, `{"name":`), "unexpected end of JSON input")
	requireHandlerError(t, callHandler(t, handleGetDashboard, `{"id":"dash-missing"}`), "dashboard not found")
	requireHandlerError(t, callHandler(t, handleGetDashboard, `{"id":false}`), "id is required")
	requireHandlerError(t, callHandler(t, handleGetDashboard, `{"id":`), "unexpected end of JSON input")
}

func TestInitTelemetryExposesStoredMetrics(t *testing.T) {
	store := useHandlerStore(t)
	if err := store.createMetric(&orionmetric.Metric{Name: "cpu_usage", Type: orionmetric.MetricTypeGauge}); err != nil {
		t.Fatalf("createMetric: %v", err)
	}
	if err := store.record("cpu_usage", 42, nil, time.Unix(100, 0)); err != nil {
		t.Fatalf("record: %v", err)
	}

	initTelemetry()
	if _reg == nil || _meter == nil {
		t.Fatal("initTelemetry did not install the registry and meter")
	}
	families, err := _reg.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	for _, family := range families {
		if family.GetName() == "orion_cpu_usage" {
			if got := family.GetMetric()[0].GetGauge().GetValue(); got != 42 {
				t.Errorf("orion_cpu_usage = %v, want 42", got)
			}
			return
		}
	}
	t.Errorf("orion_cpu_usage is not exposed; families gathered: %d", len(families))
}

func TestGetEnvOr(t *testing.T) {
	const key = "ORION_TELEMETRY_TEST_VALUE"
	if got := getEnvOr(key, "fallback"); got != "fallback" {
		t.Errorf("getEnvOr unset = %q", got)
	}
	t.Setenv(key, "configured")
	if got := getEnvOr(key, "fallback"); got != "configured" {
		t.Errorf("getEnvOr set = %q", got)
	}
}
