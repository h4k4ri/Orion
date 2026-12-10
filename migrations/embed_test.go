package migrations

import (
	"io/fs"
	"testing"
)

// TestFilesEmbedsSQLMigrations guards the ApplyMigrations input: the embed
// must expose every *.sql file of this directory at the FS root, because the
// kernel applies them with dir ".".
func TestFilesEmbedsSQLMigrations(t *testing.T) {
	entries, err := fs.ReadDir(Files, ".")
	if err != nil {
		t.Fatalf("read embedded migrations: %v", err)
	}
	found := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if name := entry.Name(); len(name) < 5 || name[len(name)-4:] != ".sql" {
			t.Fatalf("unexpected embedded entry %q", name)
		}
		body, err := fs.ReadFile(Files, entry.Name())
		if err != nil {
			t.Fatalf("read %s: %v", entry.Name(), err)
		}
		if len(body) == 0 {
			t.Fatalf("migration %s is empty", entry.Name())
		}
		found++
	}
	if found == 0 {
		t.Fatal("no SQL migrations embedded")
	}
}
