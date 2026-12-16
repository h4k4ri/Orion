package logging

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"testing"
)

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("create pipe: %v", err)
	}
	original := os.Stdout
	os.Stdout = writer
	defer func() { os.Stdout = original }()

	fn()

	if err := writer.Close(); err != nil {
		t.Fatalf("close pipe writer: %v", err)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read captured output: %v", err)
	}
	if err := reader.Close(); err != nil {
		t.Fatalf("close pipe reader: %v", err)
	}
	return string(data)
}

func TestNewUsesConfiguredLevel(t *testing.T) {
	cases := []struct {
		level    string
		debug    bool
		info     bool
		warn     bool
		errorLog bool
	}{
		{level: "", debug: false, info: true, warn: true, errorLog: true},
		{level: "DEBUG", debug: true, info: true, warn: true, errorLog: true},
		{level: "warn", debug: false, info: false, warn: true, errorLog: true},
		{level: "Error", debug: false, info: false, warn: false, errorLog: true},
		{level: "verbose", debug: false, info: true, warn: true, errorLog: true},
	}

	for _, tc := range cases {
		t.Run(tc.level, func(t *testing.T) {
			t.Setenv("ORION_LOG_LEVEL", tc.level)

			var logger *slog.Logger
			output := captureStdout(t, func() {
				logger = New("orion-api")
				logger.Error("started")
			})

			ctx := context.Background()
			if got := logger.Enabled(ctx, slog.LevelDebug); got != tc.debug {
				t.Errorf("debug enabled = %v", got)
			}
			if got := logger.Enabled(ctx, slog.LevelInfo); got != tc.info {
				t.Errorf("info enabled = %v", got)
			}
			if got := logger.Enabled(ctx, slog.LevelWarn); got != tc.warn {
				t.Errorf("warn enabled = %v", got)
			}
			if got := logger.Enabled(ctx, slog.LevelError); got != tc.errorLog {
				t.Errorf("error enabled = %v", got)
			}

			var record map[string]any
			if err := json.Unmarshal([]byte(output), &record); err != nil {
				t.Fatalf("decode log line %q: %v", output, err)
			}
			if record["service"] != "orion-api" {
				t.Errorf("service attr = %v", record["service"])
			}
			if record["level"] != "ERROR" {
				t.Errorf("level = %v, want ERROR", record["level"])
			}
			if record["msg"] != "started" {
				t.Errorf("msg = %v", record["msg"])
			}
		})
	}
}
