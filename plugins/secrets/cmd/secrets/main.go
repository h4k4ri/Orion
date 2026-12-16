// Command secrets runs the optional Orion secret manager plugin.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/horizon/orion/plugins/secrets/secrets"
	"github.com/horizon/orion/plugins/secrets/store"
	"github.com/horizon/orion/sdk/go/plugin"
)

// DatabaseEnv selects the PostgreSQL store; an empty value selects the
// in-memory store.
const DatabaseEnv = "ORION_SECRETS_DATABASE_URL"

// activeStore is closed by main on shutdown.
var activeStore store.Store

func newPlugin() *plugin.Plugin {
	return plugin.New(plugin.Config{
		ID:      "secrets-plugin",
		Name:    "Secrets",
		Version: "1.0.0",
		Vendor:  "Orion",
	})
}

// register wires every secret contract into p. The store is closed again when
// registration fails, so a rejected duplicate registration never leaks it.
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

	// Emission arrives with the event bus wiring; until then the rotation
	// intent is only recorded (see secrets.Manager).
	p.Publishes(secrets.EventRotatedKind, secrets.ContractVersion)
	p.Persistence(map[string]interface{}{"mode": "managed", "namespace": "secrets"})
	return nil
}

// openStore selects PostgreSQL when DatabaseEnv is set, memory otherwise.
func openStore() (store.Store, error) {
	if dsn := os.Getenv(DatabaseEnv); dsn != "" {
		return store.NewPostgres(context.Background(), dsn)
	}
	return store.NewMemory(), nil
}

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatalf("%v", err)
	}
}

// run builds, wires and serves the plugin until ctx is cancelled.
func run(ctx context.Context) error {
	p := newPlugin()
	if err := register(p); err != nil {
		return fmt.Errorf("Secrets plugin registration failed: %w", err)
	}
	defer closeStore()

	endpoint := os.Getenv("ORION_PLUGIN_ENDPOINT")
	if endpoint == "" {
		endpoint = ":50051"
	}
	log.Printf("Secrets plugin starting on %s...", endpoint)
	if err := p.Serve(ctx, endpoint); err != nil {
		return fmt.Errorf("Failed to serve: %w", err)
	}
	return nil
}

func closeStore() {
	if activeStore != nil {
		if err := activeStore.Close(); err != nil {
			log.Printf("Secrets plugin store close failed: %v", err)
		}
	}
}
