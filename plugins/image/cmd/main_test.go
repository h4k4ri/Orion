package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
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
	if resp.Error.Code != "IMAGE_ERROR" {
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

func TestHandleImageCreate(t *testing.T) {
	t.Run("creates image with defaults", func(t *testing.T) {
		stub := newCommandStub(t, "qemu-img")
		resp, err := handleImageCreate(context.Background(), request(t, `{"name":"disk.qcow2"}`))
		if err != nil {
			t.Fatalf("handleImageCreate: %v", err)
		}
		result := requireSuccess(t, resp)
		wantPath := defaultPool + "/disk.qcow2"
		if result["path"] != wantPath || result["id"] != wantPath {
			t.Fatalf("unexpected path %v", result["path"])
		}
		if result["format"] != "qcow2" || result["size"] != float64(10) {
			t.Fatalf("unexpected defaults: %v", result)
		}
		if result["status"] != "created" || result["encryption"] != false {
			t.Fatalf("unexpected status %v", result)
		}
		requireInvocation(t, stub.invocations(t), "qemu-img create -f qcow2 "+wantPath+" 10G")
	})

	t.Run("passes backing, encryption and compression options", func(t *testing.T) {
		stub := newCommandStub(t, "qemu-img")
		resp, err := handleImageCreate(context.Background(), request(t, `{"name":"overlay.qcow2","format":"raw","size":20,"backing_file":"/base.qcow2","encryption":true,"compression":"zstd"}`))
		if err != nil {
			t.Fatalf("handleImageCreate: %v", err)
		}
		result := requireSuccess(t, resp)
		if result["encryption"] != true || result["size"] != float64(20) {
			t.Fatalf("unexpected result %v", result)
		}
		requireInvocation(t, stub.invocations(t), "qemu-img create -f raw -b /base.qcow2 -o encryption=on -o compression_type=zstd "+defaultPool+"/overlay.qcow2 20G")
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		newCommandStub(t, "qemu-img")
		resp, err := handleImageCreate(context.Background(), request(t, `{`))
		if err != nil {
			t.Fatalf("handleImageCreate: %v", err)
		}
		requireFailure(t, resp, "unexpected end of JSON input")
	})

	t.Run("requires name", func(t *testing.T) {
		newCommandStub(t, "qemu-img")
		resp, err := handleImageCreate(context.Background(), request(t, `{"size":5}`))
		if err != nil {
			t.Fatalf("handleImageCreate: %v", err)
		}
		requireFailure(t, resp, "name is required")
	})

	t.Run("reports command failure", func(t *testing.T) {
		newCommandStub(t, "qemu-img")
		t.Setenv("STUB_FAIL_MATCH", "create")
		resp, err := handleImageCreate(context.Background(), request(t, `{"name":"disk.qcow2"}`))
		if err != nil {
			t.Fatalf("handleImageCreate: %v", err)
		}
		requireFailure(t, resp, "qemu-img create failed")
	})
}

func TestHandleImageDelete(t *testing.T) {
	t.Run("deletes image file", func(t *testing.T) {
		stub := newCommandStub(t, "rm")
		resp, err := handleImageDelete(context.Background(), request(t, `{"path":"/tmp/disk.qcow2"}`))
		if err != nil {
			t.Fatalf("handleImageDelete: %v", err)
		}
		requireSuccess(t, resp)
		requireInvocation(t, stub.invocations(t), "rm -f /tmp/disk.qcow2")
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		newCommandStub(t, "rm")
		resp, err := handleImageDelete(context.Background(), request(t, `[]`))
		if err != nil {
			t.Fatalf("handleImageDelete: %v", err)
		}
		requireFailure(t, resp, "cannot unmarshal array")
	})

	t.Run("requires path", func(t *testing.T) {
		newCommandStub(t, "rm")
		resp, err := handleImageDelete(context.Background(), request(t, `{}`))
		if err != nil {
			t.Fatalf("handleImageDelete: %v", err)
		}
		requireFailure(t, resp, "path is required")
	})

	t.Run("reports command failure", func(t *testing.T) {
		newCommandStub(t, "rm")
		t.Setenv("STUB_FAIL_MATCH", "-f")
		resp, err := handleImageDelete(context.Background(), request(t, `{"path":"/tmp/disk.qcow2"}`))
		if err != nil {
			t.Fatalf("handleImageDelete: %v", err)
		}
		requireFailure(t, resp, "rm failed")
	})
}

func TestHandleImageResize(t *testing.T) {
	t.Run("resizes image", func(t *testing.T) {
		stub := newCommandStub(t, "qemu-img")
		resp, err := handleImageResize(context.Background(), request(t, `{"path":"/tmp/disk.qcow2","size":40}`))
		if err != nil {
			t.Fatalf("handleImageResize: %v", err)
		}
		result := requireSuccess(t, resp)
		if result["size"] != float64(40) || result["status"] != "resized" {
			t.Fatalf("unexpected result %v", result)
		}
		requireInvocation(t, stub.invocations(t), "qemu-img resize /tmp/disk.qcow2 40G")
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		newCommandStub(t, "qemu-img")
		resp, err := handleImageResize(context.Background(), request(t, `{`))
		if err != nil {
			t.Fatalf("handleImageResize: %v", err)
		}
		requireFailure(t, resp, "unexpected end of JSON input")
	})

	t.Run("requires path", func(t *testing.T) {
		newCommandStub(t, "qemu-img")
		resp, err := handleImageResize(context.Background(), request(t, `{"size":10}`))
		if err != nil {
			t.Fatalf("handleImageResize: %v", err)
		}
		requireFailure(t, resp, "path is required")
	})

	t.Run("requires size", func(t *testing.T) {
		newCommandStub(t, "qemu-img")
		resp, err := handleImageResize(context.Background(), request(t, `{"path":"/tmp/disk.qcow2"}`))
		if err != nil {
			t.Fatalf("handleImageResize: %v", err)
		}
		requireFailure(t, resp, "size is required")
	})

	t.Run("reports command failure", func(t *testing.T) {
		newCommandStub(t, "qemu-img")
		t.Setenv("STUB_FAIL_MATCH", "resize")
		resp, err := handleImageResize(context.Background(), request(t, `{"path":"/tmp/disk.qcow2","size":40}`))
		if err != nil {
			t.Fatalf("handleImageResize: %v", err)
		}
		requireFailure(t, resp, "qemu-img resize failed")
	})
}

func TestHandleImageConvert(t *testing.T) {
	t.Run("converts with compression and source format", func(t *testing.T) {
		stub := newCommandStub(t, "qemu-img")
		resp, err := handleImageConvert(context.Background(), request(t, `{"source_path":"/src.raw","dest_path":"/dst.qcow2","source_format":"raw","compression":"zstd"}`))
		if err != nil {
			t.Fatalf("handleImageConvert: %v", err)
		}
		result := requireSuccess(t, resp)
		if result["dest_format"] != "qcow2" || result["status"] != "converted" {
			t.Fatalf("unexpected result %v", result)
		}
		requireInvocation(t, stub.invocations(t), "qemu-img convert -O qcow2 -o compression_type=zstd -f raw /src.raw /dst.qcow2")
	})

	t.Run("ignores unsupported compression", func(t *testing.T) {
		stub := newCommandStub(t, "qemu-img")
		resp, err := handleImageConvert(context.Background(), request(t, `{"source_path":"/src.raw","dest_path":"/dst.vmdk","dest_format":"vmdk","compression":"brotli"}`))
		if err != nil {
			t.Fatalf("handleImageConvert: %v", err)
		}
		requireSuccess(t, resp)
		requireInvocation(t, stub.invocations(t), "qemu-img convert -O vmdk /src.raw /dst.vmdk")
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		newCommandStub(t, "qemu-img")
		resp, err := handleImageConvert(context.Background(), request(t, `{`))
		if err != nil {
			t.Fatalf("handleImageConvert: %v", err)
		}
		requireFailure(t, resp, "unexpected end of JSON input")
	})

	t.Run("requires source and destination", func(t *testing.T) {
		newCommandStub(t, "qemu-img")
		resp, err := handleImageConvert(context.Background(), request(t, `{"source_path":"/src.raw"}`))
		if err != nil {
			t.Fatalf("handleImageConvert: %v", err)
		}
		requireFailure(t, resp, "source_path and dest_path are required")
	})

	t.Run("reports command failure", func(t *testing.T) {
		newCommandStub(t, "qemu-img")
		t.Setenv("STUB_FAIL_MATCH", "convert")
		resp, err := handleImageConvert(context.Background(), request(t, `{"source_path":"/src.raw","dest_path":"/dst.qcow2"}`))
		if err != nil {
			t.Fatalf("handleImageConvert: %v", err)
		}
		requireFailure(t, resp, "qemu-img convert failed")
	})
}

func TestHandleImageSnapshot(t *testing.T) {
	t.Run("creates snapshot", func(t *testing.T) {
		stub := newCommandStub(t, "qemu-img")
		resp, err := handleImageSnapshot(context.Background(), request(t, `{"path":"/tmp/disk.qcow2","snapshot_name":"before-upgrade"}`))
		if err != nil {
			t.Fatalf("handleImageSnapshot: %v", err)
		}
		result := requireSuccess(t, resp)
		if result["id"] != "/tmp/disk.qcow2@snapshot-before-upgrade" || result["status"] != "snapshotted" {
			t.Fatalf("unexpected result %v", result)
		}
		requireInvocation(t, stub.invocations(t), "qemu-img snapshot -c before-upgrade /tmp/disk.qcow2")
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		newCommandStub(t, "qemu-img")
		resp, err := handleImageSnapshot(context.Background(), request(t, `{`))
		if err != nil {
			t.Fatalf("handleImageSnapshot: %v", err)
		}
		requireFailure(t, resp, "unexpected end of JSON input")
	})

	t.Run("requires path and snapshot name", func(t *testing.T) {
		newCommandStub(t, "qemu-img")
		resp, err := handleImageSnapshot(context.Background(), request(t, `{"path":"/tmp/disk.qcow2"}`))
		if err != nil {
			t.Fatalf("handleImageSnapshot: %v", err)
		}
		requireFailure(t, resp, "path and snapshot_name are required")
	})

	t.Run("reports command failure", func(t *testing.T) {
		newCommandStub(t, "qemu-img")
		t.Setenv("STUB_FAIL_MATCH", "snapshot")
		resp, err := handleImageSnapshot(context.Background(), request(t, `{"path":"/tmp/disk.qcow2","snapshot_name":"s1"}`))
		if err != nil {
			t.Fatalf("handleImageSnapshot: %v", err)
		}
		requireFailure(t, resp, "qemu-img snapshot failed")
	})
}

func TestHandleImageInfo(t *testing.T) {
	t.Run("parses json output", func(t *testing.T) {
		stub := newCommandStub(t, "qemu-img")
		t.Setenv("STUB_STDOUT", `{"format":"qcow2","virtual-size":10737418240}`)
		resp, err := handleImageInfo(context.Background(), request(t, `{"path":"/tmp/disk.qcow2"}`))
		if err != nil {
			t.Fatalf("handleImageInfo: %v", err)
		}
		result := requireSuccess(t, resp)
		if result["format"] != "qcow2" || result["virtual-size"] != float64(10737418240) {
			t.Fatalf("unexpected info %v", result)
		}
		requireInvocation(t, stub.invocations(t), "qemu-img info --output json /tmp/disk.qcow2")
	})

	t.Run("falls back to text output", func(t *testing.T) {
		stub := newCommandStub(t, "qemu-img")
		t.Setenv("STUB_FAIL_MATCH", "--output")
		t.Setenv("STUB_STDOUT", "image: /tmp/disk.qcow2\nfile format: qcow2\nvirtual size: 10G\n")
		resp, err := handleImageInfo(context.Background(), request(t, `{"path":"/tmp/disk.qcow2"}`))
		if err != nil {
			t.Fatalf("handleImageInfo: %v", err)
		}
		result := requireSuccess(t, resp)
		if result["file format"] != "qcow2" || result["virtual size"] != "10G" {
			t.Fatalf("unexpected info %v", result)
		}
		requireInvocation(t, stub.invocations(t), "qemu-img info /tmp/disk.qcow2")
	})

	t.Run("reports failure when both formats fail", func(t *testing.T) {
		newCommandStub(t, "qemu-img")
		t.Setenv("STUB_FAIL_MATCH", "info")
		resp, err := handleImageInfo(context.Background(), request(t, `{"path":"/tmp/disk.qcow2"}`))
		if err != nil {
			t.Fatalf("handleImageInfo: %v", err)
		}
		requireFailure(t, resp, "qemu-img info failed")
	})

	t.Run("reports unparsable json", func(t *testing.T) {
		newCommandStub(t, "qemu-img")
		t.Setenv("STUB_STDOUT", "not json")
		resp, err := handleImageInfo(context.Background(), request(t, `{"path":"/tmp/disk.qcow2"}`))
		if err != nil {
			t.Fatalf("handleImageInfo: %v", err)
		}
		requireFailure(t, resp, "failed to parse qemu-img output")
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		newCommandStub(t, "qemu-img")
		resp, err := handleImageInfo(context.Background(), request(t, `{`))
		if err != nil {
			t.Fatalf("handleImageInfo: %v", err)
		}
		requireFailure(t, resp, "unexpected end of JSON input")
	})

	t.Run("requires path", func(t *testing.T) {
		newCommandStub(t, "qemu-img")
		resp, err := handleImageInfo(context.Background(), request(t, `{}`))
		if err != nil {
			t.Fatalf("handleImageInfo: %v", err)
		}
		requireFailure(t, resp, "path is required")
	})
}

func TestParseQemuImgInfo(t *testing.T) {
	info := parseQemuImgInfo("image: /tmp/disk.qcow2\nfile format: qcow2\nvirtual size: 10 GiB\ndisk size: 196 KiB\nno colon line\n")
	if info["image"] != "/tmp/disk.qcow2" {
		t.Fatalf("unexpected image value %v", info["image"])
	}
	if info["virtual size"] != "10 GiB" {
		t.Fatalf("unexpected virtual size %v", info["virtual size"])
	}
	if _, ok := info["no colon line"]; ok {
		t.Fatalf("malformed line should be skipped: %v", info)
	}
	if len(info) != 4 {
		t.Fatalf("unexpected entry count %d: %v", len(info), info)
	}
	if len(parseQemuImgInfo("")) != 0 {
		t.Fatal("expected empty info for empty input")
	}
}

func TestHandleImageClone(t *testing.T) {
	t.Run("clones image with default format", func(t *testing.T) {
		stub := newCommandStub(t, "qemu-img")
		resp, err := handleImageClone(context.Background(), request(t, `{"source_path":"/base.qcow2","clone_name":"clone.qcow2"}`))
		if err != nil {
			t.Fatalf("handleImageClone: %v", err)
		}
		result := requireSuccess(t, resp)
		if result["path"] != defaultPool+"/clone.qcow2" || result["format"] != "qcow2" {
			t.Fatalf("unexpected result %v", result)
		}
		requireInvocation(t, stub.invocations(t), "qemu-img create -f qcow2 -b /base.qcow2 "+defaultPool+"/clone.qcow2")
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		newCommandStub(t, "qemu-img")
		resp, err := handleImageClone(context.Background(), request(t, `{`))
		if err != nil {
			t.Fatalf("handleImageClone: %v", err)
		}
		requireFailure(t, resp, "unexpected end of JSON input")
	})

	t.Run("requires source and clone name", func(t *testing.T) {
		newCommandStub(t, "qemu-img")
		resp, err := handleImageClone(context.Background(), request(t, `{"source_path":"/base.qcow2"}`))
		if err != nil {
			t.Fatalf("handleImageClone: %v", err)
		}
		requireFailure(t, resp, "source_path and clone_name are required")
	})

	t.Run("reports command failure", func(t *testing.T) {
		newCommandStub(t, "qemu-img")
		t.Setenv("STUB_FAIL_MATCH", "clone.qcow2")
		resp, err := handleImageClone(context.Background(), request(t, `{"source_path":"/base.qcow2","clone_name":"clone.qcow2"}`))
		if err != nil {
			t.Fatalf("handleImageClone: %v", err)
		}
		requireFailure(t, resp, "qemu-img clone failed")
	})
}

func TestHandleImageImport(t *testing.T) {
	t.Run("imports remote image and derives name", func(t *testing.T) {
		stub := newCommandStub(t, "curl", "qemu-img")
		resp, err := handleImageImport(context.Background(), request(t, `{"url":"https://example.com/disks/base.img"}`))
		if err != nil {
			t.Fatalf("handleImageImport: %v", err)
		}
		result := requireSuccess(t, resp)
		if result["name"] != "base.img" || result["path"] != defaultPool+"/base.img" {
			t.Fatalf("unexpected result %v", result)
		}
		if result["status"] != "imported" || result["format"] != "qcow2" {
			t.Fatalf("unexpected status %v", result)
		}
		invocations := stub.invocations(t)
		requireInvocation(t, invocations, "curl -sL https://example.com/disks/base.img -o "+defaultPool+"/base.img")
		requireInvocation(t, invocations, "qemu-img convert -O qcow2 "+defaultPool+"/base.img "+defaultPool+"/base.img.qcow2")
	})

	t.Run("keeps explicit name and tolerates convert failure", func(t *testing.T) {
		newCommandStub(t, "curl", "qemu-img")
		t.Setenv("STUB_FAIL_MATCH", "convert")
		resp, err := handleImageImport(context.Background(), request(t, `{"url":"https://example.com/base.img","name":"renamed.qcow2","format":"raw"}`))
		if err != nil {
			t.Fatalf("handleImageImport: %v", err)
		}
		result := requireSuccess(t, resp)
		if result["name"] != "renamed.qcow2" || result["format"] != "raw" {
			t.Fatalf("unexpected result %v", result)
		}
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		newCommandStub(t, "curl", "qemu-img")
		resp, err := handleImageImport(context.Background(), request(t, `{`))
		if err != nil {
			t.Fatalf("handleImageImport: %v", err)
		}
		requireFailure(t, resp, "unexpected end of JSON input")
	})

	t.Run("requires url", func(t *testing.T) {
		newCommandStub(t, "curl", "qemu-img")
		resp, err := handleImageImport(context.Background(), request(t, `{"name":"disk.qcow2"}`))
		if err != nil {
			t.Fatalf("handleImageImport: %v", err)
		}
		requireFailure(t, resp, "url is required")
	})

	t.Run("reports download failure", func(t *testing.T) {
		newCommandStub(t, "curl", "qemu-img")
		t.Setenv("STUB_FAIL_MATCH", "https://")
		resp, err := handleImageImport(context.Background(), request(t, `{"url":"https://example.com/base.img"}`))
		if err != nil {
			t.Fatalf("handleImageImport: %v", err)
		}
		requireFailure(t, resp, "curl failed")
	})
}

func TestHandleImageExport(t *testing.T) {
	t.Run("uploads image", func(t *testing.T) {
		stub := newCommandStub(t, "curl")
		resp, err := handleImageExport(context.Background(), request(t, `{"path":"/tmp/disk.qcow2","dest_url":"https://example.com/disk.qcow2","format":"qcow2"}`))
		if err != nil {
			t.Fatalf("handleImageExport: %v", err)
		}
		result := requireSuccess(t, resp)
		if result["id"] != "https://example.com/disk.qcow2" || result["status"] != "exported" {
			t.Fatalf("unexpected result %v", result)
		}
		requireInvocation(t, stub.invocations(t), "curl -sL -T /tmp/disk.qcow2 https://example.com/disk.qcow2")
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		newCommandStub(t, "curl")
		resp, err := handleImageExport(context.Background(), request(t, `{`))
		if err != nil {
			t.Fatalf("handleImageExport: %v", err)
		}
		requireFailure(t, resp, "unexpected end of JSON input")
	})

	t.Run("requires path and destination", func(t *testing.T) {
		newCommandStub(t, "curl")
		resp, err := handleImageExport(context.Background(), request(t, `{"path":"/tmp/disk.qcow2"}`))
		if err != nil {
			t.Fatalf("handleImageExport: %v", err)
		}
		requireFailure(t, resp, "path and dest_url are required")
	})

	t.Run("reports upload failure", func(t *testing.T) {
		newCommandStub(t, "curl")
		t.Setenv("STUB_FAIL_MATCH", "-T")
		resp, err := handleImageExport(context.Background(), request(t, `{"path":"/tmp/disk.qcow2","dest_url":"https://example.com/disk.qcow2"}`))
		if err != nil {
			t.Fatalf("handleImageExport: %v", err)
		}
		requireFailure(t, resp, "curl upload failed")
	})
}

func TestParseSizeGB(t *testing.T) {
	cases := []struct {
		input string
		want  int
	}{
		{"10G", 10},
		{" 2048M ", 2},
		{"2T", 2048},
		{"1073741824", 1},
		{"512", 0},
		{"", 0},
		{"not-a-size", 0},
	}
	for _, tc := range cases {
		if got := parseSizeGB(tc.input); got != tc.want {
			t.Fatalf("parseSizeGB(%q) = %d, want %d", tc.input, got, tc.want)
		}
	}
}

func TestMarshalAndErrorResponse(t *testing.T) {
	if got := string(marshal(map[string]string{"k": "v"})); got != `{"k":"v"}` {
		t.Fatalf("unexpected marshal output %q", got)
	}
	if got := marshal(make(chan int)); got != nil {
		t.Fatalf("expected nil for unmarshalable value, got %q", string(got))
	}

	resp := errorResponse(errors.New("boom"))
	if resp.Success || resp.Error == nil || resp.Error.Code != "IMAGE_ERROR" || resp.Error.Message != "boom" {
		t.Fatalf("unexpected error response %+v", resp)
	}
}
