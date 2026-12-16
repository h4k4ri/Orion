package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/horizon/orion/sdk/go/plugin"
)

type commandStub struct {
	logPath string
}

func newCommandStub(t *testing.T, names ...string) *commandStub {
	t.Helper()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "invocations.log")
	script := "#!/bin/sh\n" +
		"printf '%s %s\\n' \"${0##*/}\" \"$*\" >> \"$STUB_LOG\"\n" +
		"if [ -n \"$STUB_FAIL_MATCH\" ]; then\n" +
		"  case \"$*\" in\n" +
		"  *\"$STUB_FAIL_MATCH\"*) printf 'stub failure\\n' >&2; exit \"${STUB_EXIT:-1}\" ;;\n" +
		"  esac\n" +
		"fi\n" +
		"printf '%s' \"$STUB_STDOUT\"\n" +
		"exit 0\n"
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatalf("write stub %s: %v", name, err)
		}
	}
	t.Setenv("STUB_LOG", logPath)
	t.Setenv("STUB_STDOUT", "")
	t.Setenv("STUB_FAIL_MATCH", "")
	t.Setenv("STUB_EXIT", "2")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return &commandStub{logPath: logPath}
}

func (s *commandStub) invocations(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(s.logPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("read stub log: %v", err)
	}
	if len(data) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

func requireInvocation(t *testing.T, invocations []string, want string) {
	t.Helper()
	for _, got := range invocations {
		if got == want {
			return
		}
	}
	t.Fatalf("missing invocation %q, got %v", want, invocations)
}

func requireNoInvocation(t *testing.T, invocations []string, prefix string) {
	t.Helper()
	for _, got := range invocations {
		if strings.HasPrefix(got, prefix) {
			t.Fatalf("unexpected invocation %q, got %v", got, invocations)
		}
	}
}

func requireSuccess(t *testing.T, resp *plugin.ResourceResponse) map[string]interface{} {
	t.Helper()
	if resp == nil {
		t.Fatal("nil response")
	}
	if !resp.Success {
		t.Fatalf("expected success, got error %+v", resp.Error)
	}
	if resp.Error != nil {
		t.Fatalf("expected nil error, got %+v", resp.Error)
	}
	if len(resp.Result) == 0 {
		return nil
	}
	var result map[string]interface{}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode result %q: %v", string(resp.Result), err)
	}
	return result
}

func requireFailure(t *testing.T, resp *plugin.ResourceResponse, contains string) {
	t.Helper()
	if resp == nil {
		t.Fatal("nil response")
	}
	if resp.Success {
		t.Fatalf("expected failure, got success %q", string(resp.Result))
	}
	if resp.Error == nil {
		t.Fatal("expected error payload")
	}
	if resp.Error.Code != "DNS_ERROR" {
		t.Fatalf("unexpected error code %q", resp.Error.Code)
	}
	if !strings.Contains(resp.Error.Message, contains) {
		t.Fatalf("error %q does not contain %q", resp.Error.Message, contains)
	}
}

func request(t *testing.T, payload string) *plugin.ResourceRequest {
	t.Helper()
	return &plugin.ResourceRequest{RequestID: "req-1", Operation: "test", Payload: []byte(payload)}
}

func TestHandleZoneCreate(t *testing.T) {
	t.Run("creates zone and zone keys", func(t *testing.T) {
		stub := newCommandStub(t, "pdnsutil")
		resp, err := handleZoneCreate(context.Background(), request(t, `{"name":"example.com","nameservers":["ns1.example.com","ns2.example.com"]}`))
		if err != nil {
			t.Fatalf("handleZoneCreate: %v", err)
		}
		result := requireSuccess(t, resp)
		if result["id"] != "example.com" || result["name"] != "example.com" {
			t.Fatalf("unexpected id/name: %v", result)
		}
		if result["type"] != "Native" {
			t.Fatalf("expected default zone type Native, got %v", result["type"])
		}
		if result["status"] != "active" {
			t.Fatalf("unexpected status %v", result["status"])
		}
		invocations := stub.invocations(t)
		requireInvocation(t, invocations, "pdnsutil create-zone example.com")
		requireInvocation(t, invocations, "pdnsutil add-zone-key example.com ns1.example.com KSK")
		requireInvocation(t, invocations, "pdnsutil add-zone-key example.com ns2.example.com KSK")
	})

	t.Run("honours explicit zone type and skips empty nameservers", func(t *testing.T) {
		stub := newCommandStub(t, "pdnsutil")
		resp, err := handleZoneCreate(context.Background(), request(t, `{"name":"internal.test","type":"Master","nameservers":["",7]}`))
		if err != nil {
			t.Fatalf("handleZoneCreate: %v", err)
		}
		result := requireSuccess(t, resp)
		if result["type"] != "Master" {
			t.Fatalf("expected Master, got %v", result["type"])
		}
		requireNoInvocation(t, stub.invocations(t), "pdnsutil add-zone-key")
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		resp, err := handleZoneCreate(context.Background(), request(t, `{"name":`))
		if err != nil {
			t.Fatalf("handleZoneCreate: %v", err)
		}
		requireFailure(t, resp, "unexpected end of JSON input")
	})

	t.Run("requires name", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		resp, err := handleZoneCreate(context.Background(), request(t, `{"name":""}`))
		if err != nil {
			t.Fatalf("handleZoneCreate: %v", err)
		}
		requireFailure(t, resp, "name is required")
	})

	t.Run("stays successful when pdnsutil fails", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		t.Setenv("STUB_FAIL_MATCH", "create-zone")
		resp, err := handleZoneCreate(context.Background(), request(t, `{"name":"example.com"}`))
		if err != nil {
			t.Fatalf("handleZoneCreate: %v", err)
		}
		requireSuccess(t, resp)
	})
}

func TestHandleZoneDelete(t *testing.T) {
	t.Run("deletes zone", func(t *testing.T) {
		stub := newCommandStub(t, "pdnsutil")
		resp, err := handleZoneDelete(context.Background(), request(t, `{"name":"example.com"}`))
		if err != nil {
			t.Fatalf("handleZoneDelete: %v", err)
		}
		requireSuccess(t, resp)
		requireInvocation(t, stub.invocations(t), "pdnsutil delete-zone example.com")
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		resp, err := handleZoneDelete(context.Background(), request(t, `[]`))
		if err != nil {
			t.Fatalf("handleZoneDelete: %v", err)
		}
		requireFailure(t, resp, "cannot unmarshal array")
	})

	t.Run("requires name", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		resp, err := handleZoneDelete(context.Background(), request(t, `{}`))
		if err != nil {
			t.Fatalf("handleZoneDelete: %v", err)
		}
		requireFailure(t, resp, "name is required")
	})

	t.Run("reports command failure", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		t.Setenv("STUB_FAIL_MATCH", "delete-zone")
		resp, err := handleZoneDelete(context.Background(), request(t, `{"name":"example.com"}`))
		if err != nil {
			t.Fatalf("handleZoneDelete: %v", err)
		}
		requireFailure(t, resp, "pdnsutil delete-zone failed")
	})

	t.Run("propagates context cancellation", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		resp, err := handleZoneDelete(ctx, request(t, `{"name":"example.com"}`))
		if err != nil {
			t.Fatalf("handleZoneDelete: %v", err)
		}
		requireFailure(t, resp, "pdnsutil delete-zone failed")
	})
}

func TestHandleZoneGet(t *testing.T) {
	t.Run("returns zone listing", func(t *testing.T) {
		stub := newCommandStub(t, "pdnsutil")
		t.Setenv("STUB_STDOUT", "example.com. 3600 IN SOA ns1.example.com. hostmaster.example.com. 1 2 3 4 5\n")
		resp, err := handleZoneGet(context.Background(), request(t, `{"name":"example.com"}`))
		if err != nil {
			t.Fatalf("handleZoneGet: %v", err)
		}
		result := requireSuccess(t, resp)
		if result["zone"] != "example.com. 3600 IN SOA ns1.example.com. hostmaster.example.com. 1 2 3 4 5\n" {
			t.Fatalf("unexpected zone %q", result["zone"])
		}
		if result["status"] != "active" {
			t.Fatalf("unexpected status %v", result["status"])
		}
		requireInvocation(t, stub.invocations(t), "pdnsutil list-zone example.com")
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		resp, err := handleZoneGet(context.Background(), request(t, `nope`))
		if err != nil {
			t.Fatalf("handleZoneGet: %v", err)
		}
		requireFailure(t, resp, "invalid character")
	})

	t.Run("requires name", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		resp, err := handleZoneGet(context.Background(), request(t, `{"name":null}`))
		if err != nil {
			t.Fatalf("handleZoneGet: %v", err)
		}
		requireFailure(t, resp, "name is required")
	})

	t.Run("reports command failure", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		t.Setenv("STUB_FAIL_MATCH", "list-zone")
		resp, err := handleZoneGet(context.Background(), request(t, `{"name":"example.com"}`))
		if err != nil {
			t.Fatalf("handleZoneGet: %v", err)
		}
		requireFailure(t, resp, "pdnsutil list-zone failed")
	})
}

func TestHandleZoneList(t *testing.T) {
	t.Run("lists zones", func(t *testing.T) {
		stub := newCommandStub(t, "pdnsutil")
		t.Setenv("STUB_STDOUT", "example.com\nexample.org\n")
		resp, err := handleZoneList(context.Background(), request(t, `{}`))
		if err != nil {
			t.Fatalf("handleZoneList: %v", err)
		}
		result := requireSuccess(t, resp)
		zones, ok := result["zones"].([]interface{})
		if !ok {
			t.Fatalf("zones is not a list: %v", result["zones"])
		}
		if len(zones) != 2 || zones[0] != "example.com" || zones[1] != "example.org" {
			t.Fatalf("unexpected zones %v", zones)
		}
		requireInvocation(t, stub.invocations(t), "pdnsutil list-zones")
	})

	t.Run("returns empty list for empty output", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		resp, err := handleZoneList(context.Background(), request(t, `{}`))
		if err != nil {
			t.Fatalf("handleZoneList: %v", err)
		}
		result := requireSuccess(t, resp)
		zones, ok := result["zones"].([]interface{})
		if !ok {
			t.Fatalf("zones is not a list: %v", result["zones"])
		}
		if len(zones) != 0 {
			t.Fatalf("expected empty zones, got %v", zones)
		}
	})

	t.Run("reports command failure", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		t.Setenv("STUB_FAIL_MATCH", "list-zones")
		resp, err := handleZoneList(context.Background(), request(t, `{}`))
		if err != nil {
			t.Fatalf("handleZoneList: %v", err)
		}
		requireFailure(t, resp, "pdnsutil list-zones failed")
	})
}

func TestHandleZoneUpdate(t *testing.T) {
	t.Run("marks zone updated", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		resp, err := handleZoneUpdate(context.Background(), request(t, `{"name":"example.com"}`))
		if err != nil {
			t.Fatalf("handleZoneUpdate: %v", err)
		}
		result := requireSuccess(t, resp)
		if result["id"] != "example.com" || result["status"] != "updated" {
			t.Fatalf("unexpected result %v", result)
		}
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		resp, err := handleZoneUpdate(context.Background(), request(t, `""`))
		if err != nil {
			t.Fatalf("handleZoneUpdate: %v", err)
		}
		requireFailure(t, resp, "cannot unmarshal string")
	})

	t.Run("requires name", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		resp, err := handleZoneUpdate(context.Background(), request(t, `{}`))
		if err != nil {
			t.Fatalf("handleZoneUpdate: %v", err)
		}
		requireFailure(t, resp, "name is required")
	})
}

func TestHandleRecordCreate(t *testing.T) {
	t.Run("creates record with default ttl", func(t *testing.T) {
		stub := newCommandStub(t, "pdnsutil")
		resp, err := handleRecordCreate(context.Background(), request(t, `{"zone":"example.com","name":"www","type":"A","value":"192.0.2.1"}`))
		if err != nil {
			t.Fatalf("handleRecordCreate: %v", err)
		}
		result := requireSuccess(t, resp)
		if result["id"] != "example.com www A" {
			t.Fatalf("unexpected id %v", result["id"])
		}
		if result["name"] != "www.example.com." {
			t.Fatalf("expected fully qualified name, got %v", result["name"])
		}
		if result["ttl"] != float64(3600) {
			t.Fatalf("unexpected ttl %v", result["ttl"])
		}
		requireInvocation(t, stub.invocations(t), "pdnsutil add-record example.com www A 3600 192.0.2.1")
	})

	t.Run("keeps fully qualified names and explicit ttl", func(t *testing.T) {
		stub := newCommandStub(t, "pdnsutil")
		resp, err := handleRecordCreate(context.Background(), request(t, `{"zone":"example.com","name":"mail.example.com.","type":"MX","value":"10 mx.example.com.","ttl":60}`))
		if err != nil {
			t.Fatalf("handleRecordCreate: %v", err)
		}
		result := requireSuccess(t, resp)
		if result["name"] != "mail.example.com." {
			t.Fatalf("expected unchanged name, got %v", result["name"])
		}
		if result["ttl"] != float64(60) {
			t.Fatalf("unexpected ttl %v", result["ttl"])
		}
		requireInvocation(t, stub.invocations(t), "pdnsutil add-record example.com mail.example.com. MX 60 10 mx.example.com.")
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		resp, err := handleRecordCreate(context.Background(), request(t, `{`))
		if err != nil {
			t.Fatalf("handleRecordCreate: %v", err)
		}
		requireFailure(t, resp, "unexpected end of JSON input")
	})

	t.Run("requires all fields", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		resp, err := handleRecordCreate(context.Background(), request(t, `{"zone":"example.com","name":"www","type":"A"}`))
		if err != nil {
			t.Fatalf("handleRecordCreate: %v", err)
		}
		requireFailure(t, resp, "zone, name, type, and value are required")
	})

	t.Run("reports command failure", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		t.Setenv("STUB_FAIL_MATCH", "add-record")
		resp, err := handleRecordCreate(context.Background(), request(t, `{"zone":"example.com","name":"www","type":"A","value":"192.0.2.1"}`))
		if err != nil {
			t.Fatalf("handleRecordCreate: %v", err)
		}
		requireFailure(t, resp, "pdnsutil add-record failed")
	})
}

func TestHandleRecordDelete(t *testing.T) {
	t.Run("deletes record", func(t *testing.T) {
		stub := newCommandStub(t, "pdnsutil")
		resp, err := handleRecordDelete(context.Background(), request(t, `{"zone":"example.com","name":"www","type":"A"}`))
		if err != nil {
			t.Fatalf("handleRecordDelete: %v", err)
		}
		requireSuccess(t, resp)
		requireInvocation(t, stub.invocations(t), "pdnsutil remove-record example.com www A")
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		resp, err := handleRecordDelete(context.Background(), request(t, `[]`))
		if err != nil {
			t.Fatalf("handleRecordDelete: %v", err)
		}
		requireFailure(t, resp, "cannot unmarshal array")
	})

	t.Run("requires fields", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		resp, err := handleRecordDelete(context.Background(), request(t, `{"zone":"example.com","name":"www"}`))
		if err != nil {
			t.Fatalf("handleRecordDelete: %v", err)
		}
		requireFailure(t, resp, "zone, name, and type are required")
	})

	t.Run("reports command failure", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		t.Setenv("STUB_FAIL_MATCH", "remove-record")
		resp, err := handleRecordDelete(context.Background(), request(t, `{"zone":"example.com","name":"www","type":"A"}`))
		if err != nil {
			t.Fatalf("handleRecordDelete: %v", err)
		}
		requireFailure(t, resp, "pdnsutil remove-record failed")
	})
}

func TestHandleRecordUpdate(t *testing.T) {
	t.Run("replaces record with ttl", func(t *testing.T) {
		stub := newCommandStub(t, "pdnsutil")
		resp, err := handleRecordUpdate(context.Background(), request(t, `{"zone":"example.com","name":"www","type":"A","value":"192.0.2.9","ttl":120}`))
		if err != nil {
			t.Fatalf("handleRecordUpdate: %v", err)
		}
		result := requireSuccess(t, resp)
		if result["value"] != "192.0.2.9" || result["zone"] != "example.com" {
			t.Fatalf("unexpected result %v", result)
		}
		requireInvocation(t, stub.invocations(t), "pdnsutil replace-record example.com www A 120 192.0.2.9")
	})

	t.Run("defaults ttl when omitted", func(t *testing.T) {
		stub := newCommandStub(t, "pdnsutil")
		resp, err := handleRecordUpdate(context.Background(), request(t, `{"zone":"example.com","name":"www","type":"A","value":"192.0.2.9"}`))
		if err != nil {
			t.Fatalf("handleRecordUpdate: %v", err)
		}
		requireSuccess(t, resp)
		requireInvocation(t, stub.invocations(t), "pdnsutil replace-record example.com www A 3600 192.0.2.9")
	})

	t.Run("falls back to add-record without value", func(t *testing.T) {
		stub := newCommandStub(t, "pdnsutil")
		resp, err := handleRecordUpdate(context.Background(), request(t, `{"zone":"example.com","name":"www","type":"A"}`))
		if err != nil {
			t.Fatalf("handleRecordUpdate: %v", err)
		}
		requireSuccess(t, resp)
		requireInvocation(t, stub.invocations(t), "pdnsutil add-record example.com www A 3600 ")
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		resp, err := handleRecordUpdate(context.Background(), request(t, `{`))
		if err != nil {
			t.Fatalf("handleRecordUpdate: %v", err)
		}
		requireFailure(t, resp, "unexpected end of JSON input")
	})

	t.Run("requires fields", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		resp, err := handleRecordUpdate(context.Background(), request(t, `{"zone":"example.com","name":"www"}`))
		if err != nil {
			t.Fatalf("handleRecordUpdate: %v", err)
		}
		requireFailure(t, resp, "zone, name, and type are required")
	})

	t.Run("reports command failure", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		t.Setenv("STUB_FAIL_MATCH", "replace-record")
		resp, err := handleRecordUpdate(context.Background(), request(t, `{"zone":"example.com","name":"www","type":"A","value":"192.0.2.9"}`))
		if err != nil {
			t.Fatalf("handleRecordUpdate: %v", err)
		}
		requireFailure(t, resp, "pdnsutil replace-record failed")
	})
}

func TestHandleRecordList(t *testing.T) {
	t.Run("parses records and skips malformed lines", func(t *testing.T) {
		stub := newCommandStub(t, "pdnsutil")
		t.Setenv("STUB_STDOUT", "www.example.com. 3600 A 192.0.2.1\nexample.com. 3600 NS ns1.example.com.\nmalformed\n")
		resp, err := handleRecordList(context.Background(), request(t, `{"zone":"example.com"}`))
		if err != nil {
			t.Fatalf("handleRecordList: %v", err)
		}
		result := requireSuccess(t, resp)
		records, ok := result["records"].([]interface{})
		if !ok {
			t.Fatalf("records is not a list: %v", result["records"])
		}
		if len(records) != 2 {
			t.Fatalf("expected 2 records, got %v", records)
		}
		first, ok := records[0].(map[string]interface{})
		if !ok {
			t.Fatalf("record is not an object: %v", records[0])
		}
		if first["name"] != "www.example.com." || first["ttl"] != "3600" || first["type"] != "A" || first["value"] != "192.0.2.1" {
			t.Fatalf("unexpected record %v", first)
		}
		second := records[1].(map[string]interface{})
		if second["value"] != "ns1.example.com." {
			t.Fatalf("unexpected value %v", second["value"])
		}
		requireInvocation(t, stub.invocations(t), "pdnsutil list-zone example.com")
	})

	t.Run("returns empty list without records", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		resp, err := handleRecordList(context.Background(), request(t, `{"zone":"example.com"}`))
		if err != nil {
			t.Fatalf("handleRecordList: %v", err)
		}
		result := requireSuccess(t, resp)
		if records, ok := result["records"].([]interface{}); ok && len(records) != 0 {
			t.Fatalf("expected no records, got %v", records)
		}
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		resp, err := handleRecordList(context.Background(), request(t, `{`))
		if err != nil {
			t.Fatalf("handleRecordList: %v", err)
		}
		requireFailure(t, resp, "unexpected end of JSON input")
	})

	t.Run("requires zone", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		resp, err := handleRecordList(context.Background(), request(t, `{"zone":""}`))
		if err != nil {
			t.Fatalf("handleRecordList: %v", err)
		}
		requireFailure(t, resp, "zone is required")
	})

	t.Run("reports command failure", func(t *testing.T) {
		newCommandStub(t, "pdnsutil")
		t.Setenv("STUB_FAIL_MATCH", "list-zone")
		resp, err := handleRecordList(context.Background(), request(t, `{"zone":"example.com"}`))
		if err != nil {
			t.Fatalf("handleRecordList: %v", err)
		}
		requireFailure(t, resp, "pdnsutil list-zone failed")
	})
}

func TestHandleRecordGet(t *testing.T) {
	t.Run("queries fully qualified name", func(t *testing.T) {
		stub := newCommandStub(t, "dig")
		t.Setenv("STUB_STDOUT", "192.0.2.1\n")
		resp, err := handleRecordGet(context.Background(), request(t, `{"zone":"example.com","name":"www","type":"A"}`))
		if err != nil {
			t.Fatalf("handleRecordGet: %v", err)
		}
		result := requireSuccess(t, resp)
		if result["name"] != "www.example.com" {
			t.Fatalf("unexpected name %v", result["name"])
		}
		if result["value"] != "192.0.2.1" {
			t.Fatalf("unexpected value %q", result["value"])
		}
		requireInvocation(t, stub.invocations(t), "dig +short www.example.com A")
	})

	t.Run("keeps fully qualified name", func(t *testing.T) {
		stub := newCommandStub(t, "dig")
		resp, err := handleRecordGet(context.Background(), request(t, `{"zone":"example.com","name":"www.example.com.","type":"A"}`))
		if err != nil {
			t.Fatalf("handleRecordGet: %v", err)
		}
		result := requireSuccess(t, resp)
		if result["name"] != "www.example.com." {
			t.Fatalf("unexpected name %v", result["name"])
		}
		requireInvocation(t, stub.invocations(t), "dig +short www.example.com. A")
	})

	t.Run("returns success when dig fails", func(t *testing.T) {
		newCommandStub(t, "dig")
		t.Setenv("STUB_FAIL_MATCH", "www.example.com")
		resp, err := handleRecordGet(context.Background(), request(t, `{"zone":"example.com","name":"www","type":"A"}`))
		if err != nil {
			t.Fatalf("handleRecordGet: %v", err)
		}
		result := requireSuccess(t, resp)
		if result["value"] != "stub failure" {
			t.Fatalf("expected combined output surfaced as value, got %q", result["value"])
		}
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		newCommandStub(t, "dig")
		resp, err := handleRecordGet(context.Background(), request(t, `{`))
		if err != nil {
			t.Fatalf("handleRecordGet: %v", err)
		}
		requireFailure(t, resp, "unexpected end of JSON input")
	})

	t.Run("requires zone and name", func(t *testing.T) {
		newCommandStub(t, "dig")
		resp, err := handleRecordGet(context.Background(), request(t, `{"zone":"example.com"}`))
		if err != nil {
			t.Fatalf("handleRecordGet: %v", err)
		}
		requireFailure(t, resp, "zone and name are required")
	})
}

func TestMarshalAndErrorResponse(t *testing.T) {
	if got := string(marshal(map[string]string{"k": "v"})); got != `{"k":"v"}` {
		t.Fatalf("unexpected marshal output %q", got)
	}
	if got := marshal(make(chan int)); got != nil {
		t.Fatalf("expected nil for unmarshalable value, got %q", string(got))
	}

	resp := errorResponse(errors.New("boom"))
	if resp.Success || resp.Error == nil || resp.Error.Code != "DNS_ERROR" || resp.Error.Message != "boom" {
		t.Fatalf("unexpected error response %+v", resp)
	}
}

func TestStubResolutionFailsClosed(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	_, err := exec.LookPath("pdnsutil")
	if err == nil {
		t.Fatal("expected pdnsutil to be unavailable")
	}
	resp, err := handleZoneList(context.Background(), request(t, `{}`))
	if err != nil {
		t.Fatalf("handleZoneList: %v", err)
	}
	requireFailure(t, resp, "pdnsutil list-zones failed")
}
