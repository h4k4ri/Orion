package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/horizon/orion/sdk/go/plugin"
)

const fakeScript = `#!/bin/sh
name=$(basename "$0")
{
  printf '%s' "$name"
  for arg in "$@"; do printf ' %s' "$arg"; done
  printf '\n'
} >> "$ORION_TEST_CMD_LOG"
for candidate in $ORION_TEST_FAIL_CMDS; do
  if [ "$candidate" = "$name" ]; then
    echo "fake failure for $name" >&2
    exit 1
  fi
done
if [ -n "$ORION_TEST_STDOUT" ]; then printf '%s' "$ORION_TEST_STDOUT"; fi
exit 0
`

func installFakeCommands(t *testing.T, names ...string) {
	t.Helper()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "commands.log")
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(fakeScript), 0o750); err != nil {
			t.Fatalf("write fake %s: %v", name, err)
		}
	}
	t.Setenv("ORION_TEST_CMD_LOG", logPath)
	t.Setenv("ORION_TEST_STDOUT", "")
	t.Setenv("ORION_TEST_FAIL_CMDS", "")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

func readCalls(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(os.Getenv("ORION_TEST_CMD_LOG"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		t.Fatalf("read command log: %v", err)
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func requireCall(t *testing.T, want string) {
	t.Helper()
	calls := readCalls(t)
	for _, call := range calls {
		if call == want {
			return
		}
	}
	t.Fatalf("missing command %q in %v", want, calls)
}

func resetCalls(t *testing.T) {
	t.Helper()
	if err := os.Remove(os.Getenv("ORION_TEST_CMD_LOG")); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reset command log: %v", err)
	}
}

func resourceRequest(payload string) *plugin.ResourceRequest {
	return &plugin.ResourceRequest{Payload: []byte(payload)}
}

func requireSuccess(t *testing.T, resp *plugin.ResourceResponse) map[string]interface{} {
	t.Helper()
	if !resp.Success || resp.Error != nil {
		t.Fatalf("expected success, got error %+v", resp.Error)
	}
	if resp.Result == nil {
		return nil
	}
	var result map[string]interface{}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode result %q: %v", string(resp.Result), err)
	}
	return result
}

func requireFailure(t *testing.T, resp *plugin.ResourceResponse, message string) {
	t.Helper()
	if resp.Success || resp.Error == nil {
		t.Fatalf("expected failure, got success=%v", resp.Success)
	}
	if resp.Error.Code != "DBAAS_ERROR" {
		t.Fatalf("error code = %q, want DBAAS_ERROR", resp.Error.Code)
	}
	if !strings.Contains(resp.Error.Message, message) {
		t.Fatalf("error message = %q, want it to contain %q", resp.Error.Message, message)
	}
}

func TestHandleDBCreatePostgresql(t *testing.T) {
	installFakeCommands(t, "pg_ctl")

	resp, err := handleDBCreate(context.Background(), resourceRequest(`{"name":"pg1","engine":"postgresql","size":10,"user":"admin"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	result := requireSuccess(t, resp)
	if result["id"] != "db-postgresql-pg1" || result["status"] != "running" {
		t.Fatalf("unexpected result: %v", result)
	}
	if result["version"] != "latest" || result["port"] != float64(5432) || result["size"] != float64(10) || result["user"] != "admin" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "pg_ctl initdb -D /var/lib/postgresql/data/pg1")
	requireCall(t, "pg_ctl -D /var/lib/postgresql/data/pg1 -o -p 5432 -l /var/log/postgresql/pg1.log start")
}

func TestHandleDBCreateMySQL(t *testing.T) {
	installFakeCommands(t, "mysqld")

	resp, _ := handleDBCreate(context.Background(), resourceRequest(`{"name":"my1","engine":"mysql","engine_version":"8.4","port":3307}`))
	result := requireSuccess(t, resp)
	if result["version"] != "8.4" || result["port"] != float64(3307) {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "mysqld --initialize --datadir /var/lib/mysql/my1 --user=mysql")
}

func TestHandleDBCreateRedis(t *testing.T) {
	installFakeCommands(t, "redis-server")

	resp, _ := handleDBCreate(context.Background(), resourceRequest(`{"name":"r1","engine":"redis","port":6380}`))
	result := requireSuccess(t, resp)
	if result["port"] != float64(6380) {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "redis-server --port 6380 --dir /var/lib/redis/r1 --daemonize yes")
}

func TestHandleDBCreateMariadbUsesDefaultPort(t *testing.T) {
	installFakeCommands(t, "pg_ctl", "mysqld", "redis-server")

	resp, _ := handleDBCreate(context.Background(), resourceRequest(`{"name":"ma1","engine":"mariadb"}`))
	result := requireSuccess(t, resp)
	if result["port"] != float64(3306) {
		t.Fatalf("port = %v, want 3306", result["port"])
	}
	if calls := readCalls(t); len(calls) != 0 {
		t.Fatalf("mariadb create ran commands: %v", calls)
	}
}

func TestHandleDBCreateErrors(t *testing.T) {
	installFakeCommands(t, "pg_ctl")

	resp, _ := handleDBCreate(context.Background(), resourceRequest(`{"engine":"redis"}`))
	requireFailure(t, resp, "name and engine are required")

	resp, _ = handleDBCreate(context.Background(), resourceRequest(`{"name":"x"}`))
	requireFailure(t, resp, "name and engine are required")

	resp, _ = handleDBCreate(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")
}

func TestHandleDBDelete(t *testing.T) {
	installFakeCommands(t, "pg_ctl", "mysqladmin", "redis-cli")

	resp, _ := handleDBDelete(context.Background(), resourceRequest(`{"name":"pg1"}`))
	if !resp.Success || resp.Result != nil {
		t.Fatalf("unexpected response: %+v", resp)
	}
	requireCall(t, "pg_ctl -D /var/lib/postgresql/data/pg1 stop")

	resetCalls(t)
	if resp, _ = handleDBDelete(context.Background(), resourceRequest(`{"name":"my1","engine":"mysql"}`)); !resp.Success {
		t.Fatalf("mysql delete failed: %+v", resp.Error)
	}
	requireCall(t, "mysqladmin -u root shutdown")

	resetCalls(t)
	if resp, _ = handleDBDelete(context.Background(), resourceRequest(`{"name":"r1","engine":"redis"}`)); !resp.Success {
		t.Fatalf("redis delete failed: %+v", resp.Error)
	}
	requireCall(t, "redis-cli shutdown")
}

func TestHandleDBDeleteErrors(t *testing.T) {
	resp, _ := handleDBDelete(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "name is required")

	resp, _ = handleDBDelete(context.Background(), resourceRequest(`[]`))
	requireFailure(t, resp, "cannot unmarshal")
}

func TestHandleDBStart(t *testing.T) {
	installFakeCommands(t, "pg_ctl", "mysqld", "redis-server")

	resp, _ := handleDBStart(context.Background(), resourceRequest(`{"name":"pg1","engine":"postgresql"}`))
	result := requireSuccess(t, resp)
	if result["status"] != "running" || result["id"] != "pg1" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "pg_ctl -D /var/lib/postgresql/data/pg1 start")

	resetCalls(t)
	if resp, _ = handleDBStart(context.Background(), resourceRequest(`{"name":"r1","engine":"redis"}`)); !resp.Success {
		t.Fatalf("redis start failed: %+v", resp.Error)
	}
	requireCall(t, "redis-server --daemonize yes")

	resetCalls(t)
	if resp, _ = handleDBStart(context.Background(), resourceRequest(`{"name":"my1","engine":"mysql"}`)); !resp.Success {
		t.Fatalf("mysql start failed: %+v", resp.Error)
	}
}

func TestHandleDBStartIgnoresCommandFailure(t *testing.T) {
	installFakeCommands(t, "pg_ctl")
	t.Setenv("ORION_TEST_FAIL_CMDS", "pg_ctl")

	resp, _ := handleDBStart(context.Background(), resourceRequest(`{"name":"pg1","engine":"postgresql"}`))
	result := requireSuccess(t, resp)
	if result["status"] != "running" {
		t.Fatalf("unexpected result: %v", result)
	}
}

func TestHandleDBStartErrors(t *testing.T) {
	resp, _ := handleDBStart(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "name is required")

	resp, _ = handleDBStart(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")
}

func TestHandleDBStop(t *testing.T) {
	installFakeCommands(t, "pg_ctl", "mysqladmin", "redis-cli")

	resp, _ := handleDBStop(context.Background(), resourceRequest(`{"name":"pg1","engine":"postgresql"}`))
	result := requireSuccess(t, resp)
	if result["status"] != "stopped" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "pg_ctl -D /var/lib/postgresql/data/pg1 stop")

	resetCalls(t)
	if resp, _ = handleDBStop(context.Background(), resourceRequest(`{"name":"my1","engine":"mysql"}`)); !resp.Success {
		t.Fatalf("mysql stop failed: %+v", resp.Error)
	}
	requireCall(t, "mysqladmin -u root shutdown")

	resetCalls(t)
	if resp, _ = handleDBStop(context.Background(), resourceRequest(`{"name":"r1","engine":"redis"}`)); !resp.Success {
		t.Fatalf("redis stop failed: %+v", resp.Error)
	}
	requireCall(t, "redis-cli shutdown")
}

func TestHandleDBStopErrors(t *testing.T) {
	resp, _ := handleDBStop(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "name is required")

	resp, _ = handleDBStop(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")
}

func TestHandleDBRestart(t *testing.T) {
	installFakeCommands(t, "pg_ctl", "mysqladmin", "redis-cli", "redis-server")

	resp, _ := handleDBRestart(context.Background(), resourceRequest(`{"name":"pg1","engine":"postgresql"}`))
	result := requireSuccess(t, resp)
	if result["status"] != "running" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "pg_ctl -D /var/lib/postgresql/data/pg1 restart")

	resetCalls(t)
	if resp, _ = handleDBRestart(context.Background(), resourceRequest(`{"name":"my1","engine":"mysql"}`)); !resp.Success {
		t.Fatalf("mysql restart failed: %+v", resp.Error)
	}
	requireCall(t, "mysqladmin -u root restart")

	resetCalls(t)
	if resp, _ = handleDBRestart(context.Background(), resourceRequest(`{"name":"r1","engine":"redis"}`)); !resp.Success {
		t.Fatalf("redis restart failed: %+v", resp.Error)
	}
	requireCall(t, "redis-cli shutdown")
	requireCall(t, "redis-server --daemonize yes")
}

func TestHandleDBRestartErrors(t *testing.T) {
	resp, _ := handleDBRestart(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "name is required")

	resp, _ = handleDBRestart(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")
}

func TestHandleDBGetRunning(t *testing.T) {
	installFakeCommands(t, "pg_ctl", "mysqladmin", "redis-cli")

	cases := []struct {
		payload  string
		engine   string
		dataDir  string
		expected string
	}{
		{`{"name":"pg1","engine":"postgresql"}`, "postgresql", "/var/lib/postgresql/data/pg1", "pg_ctl -D /var/lib/postgresql/data/pg1 status"},
		{`{"name":"my1","engine":"mysql"}`, "mysql", "/var/lib/mysql/my1", "mysqladmin -u root status"},
		{`{"name":"r1","engine":"redis"}`, "redis", "/var/lib/redis/r1", "redis-cli ping"},
	}
	for _, tc := range cases {
		resetCalls(t)
		resp, _ := handleDBGet(context.Background(), resourceRequest(tc.payload))
		result := requireSuccess(t, resp)
		if result["status"] != "running" {
			t.Fatalf("%s status = %v, want running", tc.engine, result["status"])
		}
		info, ok := result["info"].(map[string]interface{})
		if !ok || info["data_dir"] != tc.dataDir {
			t.Fatalf("%s info = %v, want data_dir %s", tc.engine, result["info"], tc.dataDir)
		}
		requireCall(t, tc.expected)
	}
}

func TestHandleDBGetStoppedWhenProbeFails(t *testing.T) {
	installFakeCommands(t, "pg_ctl", "mysqladmin", "redis-cli")
	t.Setenv("ORION_TEST_FAIL_CMDS", "pg_ctl mysqladmin redis-cli")

	for _, engine := range []string{"postgresql", "mysql", "redis"} {
		resp, _ := handleDBGet(context.Background(), resourceRequest(`{"name":"db1","engine":"`+engine+`"}`))
		result := requireSuccess(t, resp)
		if result["status"] != "stopped" {
			t.Fatalf("%s status = %v, want stopped", engine, result["status"])
		}
	}
}

func TestHandleDBGetUnknownEngine(t *testing.T) {
	resp, _ := handleDBGet(context.Background(), resourceRequest(`{"name":"x1","engine":"sqlite"}`))
	result := requireSuccess(t, resp)
	if result["status"] != "running" || result["info"] != nil {
		t.Fatalf("unexpected result: %v", result)
	}
}

func TestHandleDBGetErrors(t *testing.T) {
	resp, _ := handleDBGet(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "name is required")

	resp, _ = handleDBGet(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")
}

func TestHandleDBList(t *testing.T) {
	installFakeCommands(t, "ps")
	output := strings.Join([]string{
		"USER PID %CPU %MEM VSZ RSS TTY STAT START TIME COMMAND",
		"postgres 100 0.0 0.1 123 456 ? Ss 10:00 0:00 /usr/bin/postgres -D /data",
		"mysql 200 0.0 0.1 123 456 ? Ss 10:00 0:00 /usr/sbin/mysqld --datadir=/data",
		"redis 300 0.0 0.1 123 456 ? Ss 10:00 0:00 redis-server *:6379",
		"sshd 400 0.0 0.1 123 456 ? Ss 10:00 0:00 /usr/sbin/sshd -D",
		"postgres 500 short",
	}, "\n")
	t.Setenv("ORION_TEST_STDOUT", output)

	resp, _ := handleDBList(context.Background(), &plugin.ResourceRequest{})
	result := requireSuccess(t, resp)
	instances, ok := result["instances"].([]interface{})
	if !ok || len(instances) != 3 {
		t.Fatalf("instances = %v, want three entries", result["instances"])
	}
	first := instances[0].(map[string]interface{})
	if first["engine"] != "postgresql" || first["pid"] != "100" || first["status"] != "running" {
		t.Fatalf("unexpected instance: %v", first)
	}
	if second := instances[1].(map[string]interface{}); second["engine"] != "mysql" {
		t.Fatalf("unexpected instance: %v", second)
	}
	if third := instances[2].(map[string]interface{}); third["engine"] != "redis" {
		t.Fatalf("unexpected instance: %v", third)
	}
	requireCall(t, "ps aux")
}

func TestHandleDBListNoInstances(t *testing.T) {
	installFakeCommands(t, "ps")
	t.Setenv("ORION_TEST_STDOUT", "USER PID\n")

	resp, _ := handleDBList(context.Background(), &plugin.ResourceRequest{})
	result := requireSuccess(t, resp)
	value, present := result["instances"]
	if !present {
		t.Fatalf("instances key missing from result: %v", result)
	}
	if value != nil {
		t.Fatalf("instances = %v, want null when nothing matches", value)
	}
}

func TestHandleDBListError(t *testing.T) {
	installFakeCommands(t, "ps")
	t.Setenv("ORION_TEST_FAIL_CMDS", "ps")

	resp, _ := handleDBList(context.Background(), &plugin.ResourceRequest{})
	requireFailure(t, resp, "failed to list processes")
}

func TestHandleDBBackup(t *testing.T) {
	installFakeCommands(t, "pg_dump", "mysqldump", "redis-cli")

	resp, _ := handleDBBackup(context.Background(), resourceRequest(`{"name":"pg1","engine":"postgresql","destination":"/backups/pg1.bak"}`))
	result := requireSuccess(t, resp)
	if result["id"] != "pg-pg1-/backups/pg1.bak" || result["status"] != "completed" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "pg_dump -Fc -f /backups/pg1.bak pg1")

	resetCalls(t)
	resp, _ = handleDBBackup(context.Background(), resourceRequest(`{"name":"my1","engine":"mysql"}`))
	result = requireSuccess(t, resp)
	if result["destination"] != "/backups/mysql-my1.bak" || result["id"] != "mysql-my1-/backups/mysql-my1.bak" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "mysqldump -u root --all-databases -r /backups/mysql-my1.bak")

	resetCalls(t)
	resp, _ = handleDBBackup(context.Background(), resourceRequest(`{"name":"r1","engine":"redis"}`))
	result = requireSuccess(t, resp)
	if result["id"] != "redis-r1-dump.rdb" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "redis-cli SAVE")
}

func TestHandleDBBackupErrors(t *testing.T) {
	resp, _ := handleDBBackup(context.Background(), resourceRequest(`{"name":"pg1"}`))
	requireFailure(t, resp, "name and engine are required")

	resp, _ = handleDBBackup(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")
}

func TestHandleDBRestore(t *testing.T) {
	installFakeCommands(t, "pg_restore", "mysql", "redis-cli")

	resp, _ := handleDBRestore(context.Background(), resourceRequest(`{"name":"pg1","engine":"postgresql","source":"/backups/pg1.bak"}`))
	result := requireSuccess(t, resp)
	if result["status"] != "restored" || result["source"] != "/backups/pg1.bak" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "pg_restore -d pg1 /backups/pg1.bak")

	resetCalls(t)
	if resp, _ = handleDBRestore(context.Background(), resourceRequest(`{"name":"my1","engine":"mysql","source":"/backups/my1.bak"}`)); !resp.Success {
		t.Fatalf("mysql restore failed: %+v", resp.Error)
	}
	requireCall(t, "mysql -u root my1 -e source /backups/my1.bak")

	resetCalls(t)
	if resp, _ = handleDBRestore(context.Background(), resourceRequest(`{"name":"r1","engine":"redis","source":"/backups/dump.rdb"}`)); !resp.Success {
		t.Fatalf("redis restore failed: %+v", resp.Error)
	}
	requireCall(t, "redis-cli FLUSHALL")
	requireCall(t, "redis-cli --rdb /backups/dump.rdb")
}

func TestHandleDBRestoreErrors(t *testing.T) {
	resp, _ := handleDBRestore(context.Background(), resourceRequest(`{"name":"pg1","engine":"postgresql"}`))
	requireFailure(t, resp, "name, engine, and source are required")

	resp, _ = handleDBRestore(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")
}

func TestHandleDBResize(t *testing.T) {
	resp, _ := handleDBResize(context.Background(), resourceRequest(`{"name":"pg1","engine":"postgresql","size":50}`))
	result := requireSuccess(t, resp)
	if result["size"] != float64(50) || result["status"] != "resized" {
		t.Fatalf("unexpected result: %v", result)
	}
}

func TestHandleDBResizeErrors(t *testing.T) {
	resp, _ := handleDBResize(context.Background(), resourceRequest(`{"name":"pg1"}`))
	requireFailure(t, resp, "name and engine are required")

	resp, _ = handleDBResize(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")
}

func TestGetDefaultPort(t *testing.T) {
	cases := map[string]float64{
		"postgresql": 5432,
		"mysql":      3306,
		"mariadb":    3306,
		"redis":      6379,
		"valkey":     6379,
		"sqlite":     5432,
	}
	for engine, want := range cases {
		if got := getDefaultPort(engine); got != want {
			t.Fatalf("getDefaultPort(%q) = %v, want %v", engine, got, want)
		}
	}
}

func TestErrorResponseAndMarshal(t *testing.T) {
	resp := errorResponse(errors.New("boom"))
	if resp.Success || resp.Error == nil || resp.Error.Code != "DBAAS_ERROR" || resp.Error.Message != "boom" {
		t.Fatalf("errorResponse = %+v", resp)
	}

	if got := string(marshal(map[string]string{"a": "b"})); got != `{"a":"b"}` {
		t.Fatalf("marshal = %s", got)
	}
}
