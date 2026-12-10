// Command billing runs the optional Orion billing plugin: it registers the
// billing contracts with the SDK and serves them on the plugin endpoint.
package main

import (
	"context"
	"log"
	"os"
	"time"

	"github.com/horizon/orion/plugins/billing"
	"github.com/horizon/orion/plugins/billing/accounts"
	"github.com/horizon/orion/plugins/billing/events"
	"github.com/horizon/orion/plugins/billing/invoices"
	"github.com/horizon/orion/plugins/billing/ledger"
	"github.com/horizon/orion/plugins/billing/metering"
	"github.com/horizon/orion/plugins/billing/pricing"
	"github.com/horizon/orion/plugins/billing/reports"
	"github.com/horizon/orion/plugins/billing/store"
	"github.com/horizon/orion/sdk/go/plugin"
)

// DatabaseEnv selects the PostgreSQL store. When it is empty the plugin runs
// with the in-memory store, which keeps the plugin usable without any
// external dependency.
const DatabaseEnv = "ORION_BILLING_DATABASE_URL"

// activeStore is opened by register so main can close it on shutdown.
var activeStore store.Store

// newPlugin builds the plugin descriptor shared by main and tests.
func newPlugin() *plugin.Plugin {
	return plugin.New(plugin.Config{
		ID:      "billing-plugin",
		Name:    "Billing",
		Version: "1.0.0",
		Vendor:  "Orion",
	})
}

// register wires every billing contract into p: the billing.account resource,
// the billing.metering, billing.invoice and billing.report services and the
// event subscriptions. Every Register call is checked, so a duplicate or an
// empty registration aborts the plugin instead of being silently dropped.
func register(p *plugin.Plugin) error {
	st, err := openStore()
	if err != nil {
		return err
	}
	activeStore = st

	now := time.Now
	logger := log.New(os.Stderr, "billing: ", log.LstdFlags)
	book := ledger.New(st, now)
	accountsSvc := accounts.New(st, book, now)
	recorder := metering.New(st, pricing.FromEnv(), book, now, logger)
	invoiceSvc := invoices.New(st, book, now, logger)
	reportSvc := reports.New(st, logger)
	consumer := events.NewConsumer(recorder, logger)

	if err := p.Resource(billing.ResourceAccountKind, billing.ContractVersion).
		Handle("create", accountsSvc.HandleCreate).
		Handle("delete", accountsSvc.HandleDelete).
		AddCapability("appendOnlyLedger", true).
		AddCapability("creditBalance", 0.0).
		Register(); err != nil {
		return err
	}
	if err := p.Service(billing.ServiceMeteringKind, billing.ContractVersion).
		Handle("recordUsage", recorder.HandleRecordUsage).
		Register(); err != nil {
		return err
	}
	if err := p.Service(billing.ServiceInvoiceKind, billing.ContractVersion).
		Handle("issueInvoice", invoiceSvc.HandleIssue).
		Handle("getInvoice", invoiceSvc.HandleGet).
		Register(); err != nil {
		return err
	}
	if err := p.Service(billing.ServiceReportKind, billing.ContractVersion).
		Handle("getProjectCosts", reportSvc.HandleGetProjectCosts).
		Handle("getCostBreakdown", reportSvc.HandleGetCostBreakdown).
		Register(); err != nil {
		return err
	}
	if err := p.Event(billing.EventResourceCreated, billing.ContractVersion).
		Handle(consumer.ConsumeEvent).
		Register(); err != nil {
		return err
	}
	if err := p.Event(billing.EventUsageRecorded, billing.ContractVersion).
		Handle(consumer.ConsumeEvent).
		Register(); err != nil {
		return err
	}

	p.Permission("events.consume")
	p.Publishes(billing.EventUsageRecorded, billing.ContractVersion)
	p.Persistence(map[string]interface{}{"mode": "managed", "namespace": "billing"})
	return nil
}

// openStore selects the backing store: PostgreSQL when
// ORION_BILLING_DATABASE_URL is set, the in-memory store otherwise.
func openStore() (store.Store, error) {
	if dsn := os.Getenv(DatabaseEnv); dsn != "" {
		return store.NewPostgres(context.Background(), dsn)
	}
	return store.NewMemory(), nil
}

func main() {
	p := newPlugin()
	if err := register(p); err != nil {
		log.Fatalf("Billing plugin registration failed: %v", err)
	}
	defer func() {
		if activeStore != nil {
			if err := activeStore.Close(); err != nil {
				log.Printf("Billing plugin store close failed: %v", err)
			}
		}
	}()

	endpoint := os.Getenv("ORION_PLUGIN_ENDPOINT")
	if endpoint == "" {
		endpoint = ":50051"
	}
	log.Printf("Billing plugin starting on %s...", endpoint)
	// Serve honours ORION_PLUGIN_ENDPOINT and writes the manifest declared by
	// ORION_PLUGIN_MANIFEST before accepting connections.
	if err := p.Serve(context.Background(), endpoint); err != nil {
		log.Fatalf("Failed to serve: %v", err)
	}
}
