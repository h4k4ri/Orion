// Command secrets runs the optional Orion secret manager plugin: it
// registers the secret.secret resource, the secret.manager service and the
// published secret.rotated event with the SDK, then serves them on the
// plugin endpoint.
package main

import (
	"context"
	"log"
	"os"
	"time"

	"github.com/horizon/orion/plugins/secrets/secrets"
	"github.com/horizon/orion/plugins/secrets/store"
	"github.com/horizon/orion/sdk/go/plugin"
)

// DatabaseEnv selects the PostgreSQL store. When it is empty the plugin runs
// with the in-memory store, which keeps the plugin usable without any
// external dependency.
const DatabaseEnv = "ORION_SECRETS_DATABASE_URL"

// activeStore is opened by register so main can close it on shutdown.
var activeStore store.Store

// newPlugin builds the plugin descriptor shared by main and tests.
func newPlugin() *plugin.Plugin {
	return plugin.New(plugin.Config{
		ID:      "secrets-plugin",
		Name:    "Secrets",
		Version: "1.0.0",
		Vendor:  "Orion",
	})
}

// register wires every secret contract into p: the secret.secret resource
// with its create and delete operations, the secret.manager service with
// accessSecret, and the declaration that the plugin publishes
// orion.io/secret.rotated. Every Register call is checked, so a duplicate or
// an empty registration aborts the plugin instead of being silently dropped.
//
// The store is closed again when registration fails, so a rejected duplicate
// registration never leaks the store it just opened.
func register(p *plugin.Plugin) error {
	st, err := openStore()
	if err != nil {
		return err
	}
	if err := wire(p, st); err != nil {
		_ = st.Close()
		return err
	}
	activeStore = st
	return nil
}

// wire declares the contracts of the plugin on p using st as backing store.
func wire(p *plugin.Plugin, st store.Store) error {
	logger := log.New(os.Stderr, "secrets: ", log.LstdFlags)
	manager := secrets.New(st, time.Now, logger)

	if err := p.Resource(secrets.ResourceSecretKind, secrets.ContractVersion).
		Handle("create", manager.HandleCreate).
		Handle("delete", manager.HandleDelete).
		Register(); err != nil {
		return err
	}
	if err := p.Service(secrets.ServiceManagerKind, secrets.ContractVersion).
		Handle("accessSecret", manager.HandleAccessSecret).
		Register(); err != nil {
		return err
	}

	// The plugin declares the rotation event it publishes. The actual
	// emission arrives with the event bus wiring: until then the rotation
	// intent is recorded in the store (see secrets.Manager).
	p.Publishes(secrets.EventRotatedKind, secrets.ContractVersion)
	p.Persistence(map[string]interface{}{"mode": "managed", "namespace": "secrets"})
	return nil
}

// openStore selects the backing store: PostgreSQL when
// ORION_SECRETS_DATABASE_URL is set, the in-memory store otherwise.
func openStore() (store.Store, error) {
	if dsn := os.Getenv(DatabaseEnv); dsn != "" {
		return store.NewPostgres(context.Background(), dsn)
	}
	return store.NewMemory(), nil
}

func main() {
	p := newPlugin()
	if err := register(p); err != nil {
		log.Fatalf("Secrets plugin registration failed: %v", err)
	}
	defer func() {
		if activeStore != nil {
			if err := activeStore.Close(); err != nil {
				log.Printf("Secrets plugin store close failed: %v", err)
			}
		}
	}()

	endpoint := os.Getenv("ORION_PLUGIN_ENDPOINT")
	if endpoint == "" {
		endpoint = ":50051"
	}
	log.Printf("Secrets plugin starting on %s...", endpoint)
	// Serve honours ORION_PLUGIN_ENDPOINT and writes the manifest declared by
	// ORION_PLUGIN_MANIFEST before accepting connections.
	if err := p.Serve(context.Background(), endpoint); err != nil {
		log.Fatalf("Failed to serve: %v", err)
	}
}
