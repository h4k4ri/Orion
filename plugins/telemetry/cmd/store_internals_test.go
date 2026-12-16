package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	orionmetric "github.com/horizon/orion/plugins/telemetry/metric"
	promclient "github.com/prometheus/client_golang/prometheus"
)

func writeStateFile(t *testing.T, payload string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "telemetry.json")
	if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
		t.Fatalf("write state file: %v", err)
	}
	return path
}

func TestLoadRejectsMalformedState(t *testing.T) {
	store := newTelemetryStoreWithFile(writeStateFile(t, `{"metrics":`))
	err := store.load()
	if err == nil {
		t.Fatal("load accepted malformed state")
	}
	if !strings.Contains(err.Error(), "decode telemetry state") {
		t.Errorf("error = %q", err)
	}
}

func TestLoadSkipsIncompleteEntries(t *testing.T) {
	store := newTelemetryStoreWithFile(writeStateFile(t, `{
		"metrics": [null, {}, {"definition": {"name": ""}}, {"definition": {"name": "cpu_usage", "type": "gauge"}}],
		"alerts": [null, {"id": ""}],
		"dashboards": [{"id": ""}]
	}`))
	if err := store.load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	metric, ok := store.getMetric("cpu_usage")
	if !ok {
		t.Fatal("valid metric was not restored")
	}
	if metric.Name != "cpu_usage" {
		t.Errorf("restored metric = %+v", metric)
	}
	if series := store.query("", time.Time{}, time.Time{}); len(series) != 0 {
		t.Errorf("restored series = %v, want none", series)
	}
	if alerts := store.listAlerts(); len(alerts) != 0 {
		t.Errorf("restored alerts = %v, want none", alerts)
	}
	if _, ok := store.getDashboard(""); ok {
		t.Error("dashboard without id was restored")
	}
}

func TestLoadEvaluatesRestoredPendingAlert(t *testing.T) {
	store := newTelemetryStoreWithFile(writeStateFile(t, `{
		"metrics": [{"definition": {"name": "cpu_usage", "type": "gauge"}}],
		"alerts": [{
			"id": "alert-1", "name": "cpu high", "metric": "cpu_usage",
			"condition": "above", "threshold": 10, "duration": 1000000000, "state": "pending"
		}],
		"pending_since": {"alert-1": "1970-01-01T00:00:10Z"}
	}`))
	if err := store.load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	if err := store.record("cpu_usage", 11, nil, time.Unix(20, 0)); err != nil {
		t.Fatalf("record: %v", err)
	}
	alert, ok := store.getAlert("alert-1")
	if !ok {
		t.Fatal("alert was not restored")
	}
	if alert.State != orionmetric.AlertStateFiring || alert.FiredAt == nil {
		t.Errorf("restored alert = %+v, want firing at the first breach after its pending window", alert)
	}
}

func TestPersistWritesSortedState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "telemetry.json")
	store := newTelemetryStoreWithFile(path)
	for _, name := range []string{"z_metric", "a_metric"} {
		if err := store.createMetric(&orionmetric.Metric{Name: name, Type: orionmetric.MetricTypeGauge}); err != nil {
			t.Fatalf("createMetric(%s): %v", name, err)
		}
	}
	if err := store.createAlert(&orionmetric.Alert{ID: "alert-z", Metric: "z_metric", Condition: "above", Threshold: 1}); err != nil {
		t.Fatalf("createAlert: %v", err)
	}
	if err := store.createAlert(&orionmetric.Alert{ID: "alert-a", Metric: "a_metric", Condition: "above", Threshold: 1}); err != nil {
		t.Fatalf("createAlert: %v", err)
	}
	store.saveDashboard(orionmetric.Dashboard{ID: "dash-z", Name: "Z"})
	store.saveDashboard(orionmetric.Dashboard{ID: "dash-a", Name: "A"})

	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read state file: %v", err)
	}
	var state persistedTelemetry
	if err := json.Unmarshal(payload, &state); err != nil {
		t.Fatalf("decode state file: %v", err)
	}
	if len(state.Metrics) != 2 || state.Metrics[0].Definition.Name != "a_metric" || state.Metrics[1].Definition.Name != "z_metric" {
		t.Errorf("persisted metrics = %v", state.Metrics)
	}
	if len(state.Alerts) != 2 || state.Alerts[0].ID != "alert-a" || state.Alerts[1].ID != "alert-z" {
		t.Errorf("persisted alerts = %v", state.Alerts)
	}
	if len(state.Dashboards) != 2 || state.Dashboards[0].ID != "dash-a" || state.Dashboards[1].ID != "dash-z" {
		t.Errorf("persisted dashboards = %v", state.Dashboards)
	}
}

func TestPersistReportsUnwritableDirectory(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(parent, []byte("x"), 0o600); err != nil {
		t.Fatalf("write parent file: %v", err)
	}
	store := newTelemetryStoreWithFile(filepath.Join(parent, "telemetry.json"))
	err := store.createMetric(&orionmetric.Metric{Name: "cpu_usage", Type: orionmetric.MetricTypeGauge})
	if err == nil {
		t.Fatal("createMetric succeeded without a writable state directory")
	}
	if !strings.Contains(err.Error(), "not a directory") {
		t.Errorf("error = %q", err)
	}
}

func TestCreateAndGetMetricCopies(t *testing.T) {
	store := newTelemetryStore()
	if err := store.createMetric(&orionmetric.Metric{Name: "cpu_usage", Type: orionmetric.MetricTypeGauge}); err != nil {
		t.Fatalf("createMetric: %v", err)
	}
	if err := store.createMetric(&orionmetric.Metric{Name: "cpu_usage", Type: orionmetric.MetricTypeGauge}); err == nil {
		t.Fatal("duplicate metric was accepted")
	}

	metric, ok := store.getMetric("cpu_usage")
	if !ok {
		t.Fatal("getMetric did not find the metric")
	}
	metric.Name = "mutated"
	again, _ := store.getMetric("cpu_usage")
	if again.Name != "cpu_usage" {
		t.Errorf("store exposes its internal metric: %q", again.Name)
	}
	if _, ok := store.getMetric("missing"); ok {
		t.Error("getMetric found an unknown metric")
	}

	items := store.listMetrics()
	if len(items) != 1 || items[0].Name != "cpu_usage" {
		t.Errorf("listMetrics = %+v", items)
	}
}

func TestRecordMergesDefinitionLabels(t *testing.T) {
	store := newTelemetryStore()
	if err := store.createMetric(&orionmetric.Metric{
		Name: "cpu_usage", Type: orionmetric.MetricTypeGauge,
		Labels: map[string]string{"service": "api"},
	}); err != nil {
		t.Fatalf("createMetric: %v", err)
	}
	if err := store.record("cpu_usage", 3, map[string]string{"host": "node-a"}, time.Unix(100, 0)); err != nil {
		t.Fatalf("record: %v", err)
	}
	series := store.query("cpu_usage", time.Time{}, time.Time{})
	if len(series) != 1 {
		t.Fatalf("series = %v", series)
	}
	if series[0].Labels["service"] != "api" || series[0].Labels["host"] != "node-a" {
		t.Errorf("series labels = %v, want the definition and record labels merged", series[0].Labels)
	}
	if err := store.record("missing", 1, nil, time.Unix(100, 0)); err == nil {
		t.Fatal("record accepted an unknown metric")
	}
}

func TestRecordTruncatesHistory(t *testing.T) {
	store := newTelemetryStore()
	if err := store.createMetric(&orionmetric.Metric{Name: "requests", Type: orionmetric.MetricTypeCounter}); err != nil {
		t.Fatalf("createMetric: %v", err)
	}
	for i := 0; i < 10005; i++ {
		if err := store.record("requests", float64(i), nil, time.Unix(int64(i), 0)); err != nil {
			t.Fatalf("record %d: %v", i, err)
		}
	}
	series := store.query("requests", time.Time{}, time.Time{})
	if len(series) != 1 {
		t.Fatalf("series = %v", series)
	}
	points := series[0].DataPoints
	if len(points) != 10000 {
		t.Fatalf("retained points = %d, want 10000", len(points))
	}
	if points[0].Value != 5 || points[len(points)-1].Value != 10004 {
		t.Errorf("retained window = [%v, %v], want the last 10000 points", points[0].Value, points[len(points)-1].Value)
	}
}

func TestQueryMatchesPromNameAndTimeRange(t *testing.T) {
	store := newTelemetryStore()
	if err := store.createMetric(&orionmetric.Metric{Name: "cpu.usage", Type: orionmetric.MetricTypeGauge}); err != nil {
		t.Fatalf("createMetric: %v", err)
	}
	for i, value := range []float64{1, 2, 3} {
		at := time.Unix(int64(100*(i+1)), 0)
		if err := store.record("cpu.usage", value, nil, at); err != nil {
			t.Fatalf("record: %v", err)
		}
	}

	windowed := store.query("orion_cpu_usage", time.Unix(150, 0), time.Unix(250, 0))
	if len(windowed) != 1 || len(windowed[0].DataPoints) != 1 || windowed[0].DataPoints[0].Value != 2 {
		t.Errorf("windowed query = %#v", windowed)
	}
	if all := store.query("cpu.usage", time.Time{}, time.Time{}); len(all) != 1 || len(all[0].DataPoints) != 3 {
		t.Errorf("unbounded query = %#v", all)
	}
	if none := store.query("missing", time.Time{}, time.Time{}); len(none) != 0 {
		t.Errorf("query for an unknown metric = %#v", none)
	}
}

func TestQuerySortsSeriesByName(t *testing.T) {
	store := newTelemetryStore()
	for _, name := range []string{"z_metric", "a_metric"} {
		if err := store.createMetric(&orionmetric.Metric{Name: name, Type: orionmetric.MetricTypeGauge}); err != nil {
			t.Fatalf("createMetric(%s): %v", name, err)
		}
		if err := store.record(name, 1, nil, time.Unix(100, 0)); err != nil {
			t.Fatalf("record(%s): %v", name, err)
		}
	}
	series := store.query("", time.Time{}, time.Time{})
	if len(series) != 2 || series[0].Name != "a_metric" || series[1].Name != "z_metric" {
		t.Errorf("series = %v, want them sorted by name", series)
	}
}

func TestAlertLifecycleEdges(t *testing.T) {
	store := newTelemetryStore()
	if err := store.createMetric(&orionmetric.Metric{Name: "cpu_usage", Type: orionmetric.MetricTypeGauge}); err != nil {
		t.Fatalf("createMetric: %v", err)
	}
	immediate := &orionmetric.Alert{ID: "alert-immediate", Metric: "cpu_usage", Condition: "above", Threshold: 10}
	if err := store.createAlert(immediate); err != nil {
		t.Fatalf("createAlert: %v", err)
	}
	if err := store.createAlert(immediate); err == nil {
		t.Fatal("duplicate alert was accepted")
	}
	other := &orionmetric.Alert{
		ID: "alert-other", Metric: "memory_usage", Condition: "above", Threshold: 1,
		State: orionmetric.AlertStateInactive,
	}
	if err := store.createAlert(other); err != nil {
		t.Fatalf("createAlert: %v", err)
	}

	if err := store.record("cpu_usage", 11, nil, time.Unix(100, 0)); err != nil {
		t.Fatalf("record: %v", err)
	}
	fired, _ := store.getAlert("alert-immediate")
	if fired.State != orionmetric.AlertStateFiring || fired.FiredAt == nil {
		t.Fatalf("alert after first breach = %+v, want firing without a duration", fired)
	}
	firedAt := *fired.FiredAt

	if err := store.record("cpu_usage", 12, nil, time.Unix(200, 0)); err != nil {
		t.Fatalf("record: %v", err)
	}
	still, _ := store.getAlert("alert-immediate")
	if still.State != orionmetric.AlertStateFiring {
		t.Errorf("alert state = %s, want firing to be retained", still.State)
	}
	if still.FiredAt == nil || !still.FiredAt.Equal(firedAt) {
		t.Errorf("FiredAt = %v, want the first firing time %v", still.FiredAt, firedAt)
	}

	untouched, _ := store.getAlert("alert-other")
	if untouched.State != orionmetric.AlertStateInactive {
		t.Errorf("alert for another metric = %s, want inactive", untouched.State)
	}
	if _, ok := store.getAlert("alert-missing"); ok {
		t.Error("getAlert found an unknown alert")
	}
}

func TestListAlertsSortsByID(t *testing.T) {
	store := newTelemetryStore()
	for _, id := range []string{"alert-b", "alert-a"} {
		if err := store.createAlert(&orionmetric.Alert{ID: id, Metric: "cpu_usage", Condition: "above"}); err != nil {
			t.Fatalf("createAlert(%s): %v", id, err)
		}
	}
	alerts := store.listAlerts()
	if len(alerts) != 2 || alerts[0].ID != "alert-a" || alerts[1].ID != "alert-b" {
		t.Errorf("alerts = %v, want them sorted by id", alerts)
	}
}

func TestMetricCollectorExposesSeries(t *testing.T) {
	store := newTelemetryStore()
	if err := store.createMetric(&orionmetric.Metric{
		Name: "cpu usage", Description: "CPU usage", Type: orionmetric.MetricTypeGauge,
		Labels: map[string]string{"service": "api"},
	}); err != nil {
		t.Fatalf("createMetric: %v", err)
	}
	if err := store.record("cpu usage", 42, nil, time.Unix(100, 0)); err != nil {
		t.Fatalf("record: %v", err)
	}
	if err := store.createMetric(&orionmetric.Metric{Name: "requests", Type: orionmetric.MetricTypeCounter}); err != nil {
		t.Fatalf("createMetric: %v", err)
	}
	if err := store.record("requests", 7, nil, time.Unix(100, 0)); err != nil {
		t.Fatalf("record: %v", err)
	}

	registry := promclient.NewRegistry()
	registry.MustRegister(&metricCollector{store: store})
	families, err := registry.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	byName := make(map[string]func() (float64, string, map[string]string), len(families))
	for _, family := range families {
		family := family
		byName[family.GetName()] = func() (float64, string, map[string]string) {
			metric := family.GetMetric()[0]
			labels := make(map[string]string, len(metric.GetLabel()))
			for _, label := range metric.GetLabel() {
				labels[label.GetName()] = label.GetValue()
			}
			if metric.GetCounter() != nil {
				return metric.GetCounter().GetValue(), family.GetType().String(), labels
			}
			return metric.GetGauge().GetValue(), family.GetType().String(), labels
		}
	}

	value, kind, labels := byName["orion_cpu_usage"]()
	if value != 42 || kind != "GAUGE" || labels["service"] != "api" {
		t.Errorf("orion_cpu_usage = (%v, %s, %v)", value, kind, labels)
	}
	value, kind, _ = byName["orion_requests"]()
	if value != 7 || kind != "COUNTER" {
		t.Errorf("orion_requests = (%v, %s)", value, kind)
	}
}

func TestSanitizeMetricName(t *testing.T) {
	cases := map[string]string{
		"cpu_usage": "orion_cpu_usage",
		"cpu.usage": "orion_cpu_usage",
		"9lives":    "orion_metric_9lives",
		"":          "orion_metric_",
	}
	for input, want := range cases {
		if got := sanitizeMetricName(input); got != want {
			t.Errorf("sanitizeMetricName(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestConditionMatches(t *testing.T) {
	cases := []struct {
		condition string
		value     float64
		threshold float64
		want      bool
	}{
		{"above", 11, 10, true},
		{"above", 10, 10, false},
		{"greater_than", 11, 10, true},
		{"gt", 9, 10, false},
		{">", 11, 10, true},
		{"at_or_above", 10, 10, true},
		{"gte", 11, 10, true},
		{">=", 9, 10, false},
		{"below", 9, 10, true},
		{"less_than", 10, 10, false},
		{"lt", 9, 10, true},
		{"<", 11, 10, false},
		{"at_or_below", 10, 10, true},
		{"lte", 11, 10, false},
		{"<=", 9, 10, true},
		{"equal", 10, 10, true},
		{"eq", 9, 10, false},
		{"=", 10, 10, true},
		{"==", 10, 10, true},
		{"  ABOVE  ", 11, 10, true},
		{"unknown", 11, 10, true},
		{"unknown", 10, 10, false},
	}
	for _, tc := range cases {
		if got := conditionMatches(tc.condition, tc.value, tc.threshold); got != tc.want {
			t.Errorf("conditionMatches(%q, %v, %v) = %v, want %v", tc.condition, tc.value, tc.threshold, got, tc.want)
		}
	}
}

func TestLabelsKeyIgnoresMapOrder(t *testing.T) {
	first := labelsKey(map[string]string{"service": "api", "host": "node-a"})
	second := labelsKey(map[string]string{"host": "node-a", "service": "api"})
	if first != second {
		t.Errorf("labelsKey depends on map order: %q != %q", first, second)
	}
	if names := sortedLabelNames(map[string]string{"b": "", "a": ""}); len(names) != 2 || names[0] != "a" || names[1] != "b" {
		t.Errorf("sortedLabelNames = %v", names)
	}
}
