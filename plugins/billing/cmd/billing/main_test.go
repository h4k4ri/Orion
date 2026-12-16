package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"testing"

	"github.com/horizon/orion/plugins/billing"
	"github.com/horizon/orion/plugins/billing/store"
	"github.com/horizon/orion/sdk/go/plugin"
)

// stringsOf reads a manifest list of strings, which the SDK keeps as []string
// in the built manifest and as []interface{} after a JSON round trip.
func stringsOf(t *testing.T, value interface{}) []string {
	t.Helper()
	switch typed := value.(type) {
	case []string:
		return typed
	case []interface{}:
		result := make([]string, 0, len(typed))
		for _, entry := range typed {
			text, ok := entry.(string)
			if !ok {
				t.Fatalf("manifest list entry = %T, want string", entry)
			}
			result = append(result, text)
		}
		return result
	default:
		t.Fatalf("manifest list = %T, want a list of strings", value)
		return nil
	}
}

// manifestServices returns the implementsServices section as a slice of maps.
func manifestServices(t *testing.T, manifest map[string]interface{}) []map[string]interface{} {
	t.Helper()
	raw, ok := manifest["implementsServices"].([]interface{})
	if !ok {
		t.Fatalf("implementsServices = %T", manifest["implementsServices"])
	}
	services := make([]map[string]interface{}, 0, len(raw))
	for _, entry := range raw {
		service, ok := entry.(map[string]interface{})
		if !ok {
			t.Fatalf("implementsServices entry = %T", entry)
		}
		services = append(services, service)
	}
	return services
}

func manifestSubscriptions(t *testing.T, manifest map[string]interface{}) []map[string]interface{} {
	t.Helper()
	raw, ok := manifest["subscriptions"].([]interface{})
	if !ok {
		t.Fatalf("subscriptions = %T", manifest["subscriptions"])
	}
	subs := make([]map[string]interface{}, 0, len(raw))
	for _, entry := range raw {
		sub, ok := entry.(map[string]interface{})
		if !ok {
			t.Fatalf("subscriptions entry = %T", entry)
		}
		subs = append(subs, sub)
	}
	return subs
}

func TestRegisterSucceedsAndDeclaresEveryContract(t *testing.T) {
	p := newPlugin()
	if err := register(p); err != nil {
		t.Fatalf("register: %v", err)
	}
	manifest := p.Manifest()

	// The billing.account resource with its two operations.
	resources := manifest["implements"].([]interface{})
	if len(resources) != 1 {
		t.Fatalf("implements = %d resources, want 1", len(resources))
	}
	resource := resources[0].(map[string]interface{})
	if resource["kind"] != billing.ResourceAccountKind || resource["version"] != billing.ContractVersion {
		t.Fatalf("resource = %+v", resource)
	}
	ops := stringsOf(t, resource["operations"])
	if len(ops) != 2 || ops[0] != "create" || ops[1] != "delete" {
		t.Fatalf("operations = %v, want [create delete]", ops)
	}

	// The three billing services with exactly the contract method names.
	services := manifestServices(t, manifest)
	want := map[string][]string{
		billing.ServiceMeteringKind: {"recordUsage"},
		billing.ServiceInvoiceKind:  {"getInvoice", "issueInvoice"},
		billing.ServiceReportKind:   {"getCostBreakdown", "getProjectCosts"},
	}
	if len(services) != len(want) {
		t.Fatalf("implementsServices = %d services, want %d", len(services), len(want))
	}
	for _, service := range services {
		kind, _ := service["kind"].(string)
		expected, ok := want[kind]
		if !ok {
			t.Fatalf("unexpected service %q", kind)
		}
		if service["version"] != billing.ContractVersion {
			t.Fatalf("%s version = %v, want %s", kind, service["version"], billing.ContractVersion)
		}
		got := map[string]bool{}
		for _, method := range stringsOf(t, service["methods"]) {
			got[method] = true
		}
		if len(got) != len(expected) {
			t.Fatalf("%s methods = %v, want %v", kind, got, expected)
		}
		for _, method := range expected {
			if !got[method] {
				t.Fatalf("%s is missing method %q", kind, method)
			}
		}
	}

	// Event subscriptions.
	subscriptions := manifestSubscriptions(t, manifest)
	if len(subscriptions) != 2 {
		t.Fatalf("subscriptions = %d, want 2", len(subscriptions))
	}
	subscribed := map[string]bool{}
	for _, sub := range subscriptions {
		if sub["version"] != billing.ContractVersion {
			t.Fatalf("subscription version = %v, want %s", sub["version"], billing.ContractVersion)
		}
		subscribed[sub["event"].(string)] = true
	}
	for _, event := range []string{billing.EventResourceCreated, billing.EventUsageRecorded} {
		if !subscribed[event] {
			t.Fatalf("missing subscription for %s", event)
		}
	}

	// Manifest metadata declared by the plugin.
	permissions := stringsOf(t, manifest["permissions"])
	if len(permissions) != 1 || permissions[0] != "events.consume" {
		t.Fatalf("permissions = %v, want [events.consume]", permissions)
	}
	publishes := manifest["publishes"].([]interface{})
	if len(publishes) != 1 {
		t.Fatalf("publishes = %v, want the usage.recorded event", publishes)
	}
	published := publishes[0].(map[string]interface{})
	if published["event"] != billing.EventUsageRecorded || published["version"] != billing.ContractVersion {
		t.Fatalf("published = %+v", published)
	}
	persistence := manifest["persistence"].(map[string]interface{})
	if persistence["mode"] != "managed" || persistence["namespace"] != "billing" {
		t.Fatalf("persistence = %+v", persistence)
	}
}

func TestRegisterCanRunTwiceOnSeparatePlugins(t *testing.T) {
	// Registration rejects duplicates inside one plugin; two plugins (for
	// example a test plugin and the served one) must both register cleanly.
	for i := 0; i < 2; i++ {
		p := newPlugin()
		if err := register(p); err != nil {
			t.Fatalf("register #%d: %v", i+1, err)
		}
	}
}

// TestServiceHandlersThroughPublicPath exercises the dispatch surface the
// runtime uses (GetResourceHandler/GetServiceHandler plus the handler) with
// the in-memory store opened by register.
func TestServiceHandlersThroughPublicPath(t *testing.T) {
	ctx := context.Background()
	p := newPlugin()
	if err := register(p); err != nil {
		t.Fatalf("register: %v", err)
	}

	resource, err := p.GetResourceHandler(billing.ResourceAccountKind, billing.ContractVersion)
	if err != nil {
		t.Fatalf("GetResourceHandler: %v", err)
	}
	create := resource.Ops["create"]
	if create == nil {
		t.Fatal("create operation is not registered")
	}
	resp, err := create(ctx, &plugin.ResourceRequest{
		RequestID: "req-1",
		Operation: "create",
		Payload:   []byte(`{"projectId":"proj-1","name":"demo"}`),
	})
	if err != nil || !resp.Success {
		t.Fatalf("create = %+v, %v", resp, err)
	}
	var created struct {
		AccountID string `json:"accountId"`
	}
	if err := json.Unmarshal(resp.Result, &created); err != nil || created.AccountID == "" {
		t.Fatalf("create result = %s, %v", resp.Result, err)
	}

	meteringSvc, err := p.GetServiceHandler(billing.ServiceMeteringKind, billing.ContractVersion)
	if err != nil {
		t.Fatalf("GetServiceHandler(metering): %v", err)
	}
	recordUsage := meteringSvc.Ops["recordUsage"]
	if recordUsage == nil {
		t.Fatal("recordUsage method is not registered")
	}
	usageResp, err := recordUsage(ctx, &plugin.ServiceRequest{
		RequestID: "req-2",
		Method:    "recordUsage",
		Payload:   []byte(`{"projectId":"proj-1","metric":"compute.instance.hour","quantity":10,"unit":"hour","period":"2026-12"}`),
	})
	if err != nil || !usageResp.Success {
		t.Fatalf("recordUsage = %+v, %v", usageResp, err)
	}
	var recorded struct {
		Accepted bool    `json:"accepted"`
		UsageID  string  `json:"usageId"`
		Cost     float64 `json:"cost"`
	}
	if err := json.Unmarshal(usageResp.Result, &recorded); err != nil {
		t.Fatalf("recordUsage result: %v", err)
	}
	if !recorded.Accepted || recorded.UsageID == "" || recorded.Cost != 0.5 {
		t.Fatalf("recordUsage = %+v, want accepted with cost 0.5", recorded)
	}

	reportSvc, err := p.GetServiceHandler(billing.ServiceReportKind, billing.ContractVersion)
	if err != nil {
		t.Fatalf("GetServiceHandler(report): %v", err)
	}
	costsResp, err := reportSvc.Ops["getProjectCosts"](ctx, &plugin.ServiceRequest{
		RequestID: "req-3",
		Method:    "getProjectCosts",
		Payload:   []byte(`{"projectId":"proj-1","period":"2026-12"}`),
	})
	if err != nil || !costsResp.Success {
		t.Fatalf("getProjectCosts = %+v, %v", costsResp, err)
	}
	var costs struct {
		TotalCost float64 `json:"totalCost"`
		Currency  string  `json:"currency"`
	}
	if err := json.Unmarshal(costsResp.Result, &costs); err != nil {
		t.Fatalf("getProjectCosts result: %v", err)
	}
	if costs.TotalCost != 0.5 || costs.Currency != "USD" {
		t.Fatalf("costs = %+v, want totalCost 0.5 USD", costs)
	}

	invoiceSvc, err := p.GetServiceHandler(billing.ServiceInvoiceKind, billing.ContractVersion)
	if err != nil {
		t.Fatalf("GetServiceHandler(invoice): %v", err)
	}
	issueResp, err := invoiceSvc.Ops["issueInvoice"](ctx, &plugin.ServiceRequest{
		RequestID: "req-4",
		Method:    "issueInvoice",
		Payload:   []byte(`{"projectId":"proj-1","period":"2026-12"}`),
	})
	if err != nil || !issueResp.Success {
		t.Fatalf("issueInvoice = %+v, %v", issueResp, err)
	}
	var issued struct {
		InvoiceID string  `json:"invoiceId"`
		Total     float64 `json:"total"`
		Status    string  `json:"status"`
	}
	if err := json.Unmarshal(issueResp.Result, &issued); err != nil {
		t.Fatalf("issueInvoice result: %v", err)
	}
	if issued.Total != 0.5 || issued.Status != "ISSUED" || issued.InvoiceID == "" {
		t.Fatalf("invoice = %+v, want ISSUED with total 0.5", issued)
	}

	getResp, err := invoiceSvc.Ops["getInvoice"](ctx, &plugin.ServiceRequest{
		RequestID: "req-5",
		Method:    "getInvoice",
		Payload:   []byte(`{"invoiceId":"` + issued.InvoiceID + `"}`),
	})
	if err != nil || !getResp.Success {
		t.Fatalf("getInvoice = %+v, %v", getResp, err)
	}
	var fetched struct {
		InvoiceID string  `json:"invoiceId"`
		Total     float64 `json:"total"`
	}
	if err := json.Unmarshal(getResp.Result, &fetched); err != nil {
		t.Fatalf("getInvoice result: %v", err)
	}
	if fetched.InvoiceID != issued.InvoiceID || fetched.Total != issued.Total {
		t.Fatalf("fetched = %+v, want %+v", fetched, issued)
	}

	// An unknown invoice reports a business error instead of succeeding.
	missing, err := invoiceSvc.Ops["getInvoice"](ctx, &plugin.ServiceRequest{
		RequestID: "req-6",
		Method:    "getInvoice",
		Payload:   []byte(`{"invoiceId":"inv-missing"}`),
	})
	if err != nil {
		t.Fatalf("getInvoice(missing): %v", err)
	}
	if missing.Success || missing.Error == nil || missing.Error.Code != "NOT_FOUND" {
		t.Fatalf("getInvoice(missing) = %+v, want NOT_FOUND", missing)
	}
}

func TestEventConsumerIsRegisteredForBothSubscriptions(t *testing.T) {
	p := newPlugin()
	if err := register(p); err != nil {
		t.Fatalf("register: %v", err)
	}
	for _, event := range []string{billing.EventUsageRecorded, billing.EventResourceCreated} {
		handler, err := p.GetEventHandler(event, billing.ContractVersion)
		if err != nil {
			t.Fatalf("GetEventHandler(%s): %v", event, err)
		}
		if handler.Handler == nil {
			t.Fatalf("%s has no handler", event)
		}
	}
	if _, err := p.GetEventHandler(billing.EventResourceDeleted, billing.ContractVersion); err == nil {
		t.Fatal("resource.deleted must not be subscribed")
	}
}

func TestOpenStoreRejectsInvalidDatabaseURL(t *testing.T) {
	t.Setenv(DatabaseEnv, "postgres://%zz@localhost/db")
	if _, err := openStore(); err == nil {
		t.Fatal("openStore with a malformed DatabaseEnv must fail")
	}
}

func TestRunFailsWhenThePluginCannotListen(t *testing.T) {
	t.Setenv(DatabaseEnv, "")
	t.Setenv("ORION_PLUGIN_ENDPOINT", "missing-port")
	err := run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "Failed to serve") {
		t.Fatalf("run = %v, want a serve failure", err)
	}
	if activeStore == nil {
		t.Fatal("run must open the store before serving")
	}
}

type closeErrorStore struct{ store.Store }

func (closeErrorStore) Close() error { return errors.New("close failed") }

func TestCloseStoreLogsFailures(t *testing.T) {
	previous := activeStore
	activeStore = closeErrorStore{Store: store.NewMemory()}
	t.Cleanup(func() { activeStore = previous })

	var buffer bytes.Buffer
	previousOutput := log.Writer()
	log.SetOutput(&buffer)
	t.Cleanup(func() { log.SetOutput(previousOutput) })

	closeStore()

	if !strings.Contains(buffer.String(), "close failed") {
		t.Fatalf("close failure was not logged: %q", buffer.String())
	}
}
