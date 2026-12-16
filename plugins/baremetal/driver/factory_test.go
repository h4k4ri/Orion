package driver

import (
	"strings"
	"testing"

	"github.com/horizon/orion/plugins/baremetal/bmc"
)

func TestNewDriverUnsupportedProtocol(t *testing.T) {
	drv, err := NewDriver("snmp", nil)
	if err == nil || !strings.Contains(err.Error(), "unsupported protocol: snmp") {
		t.Fatalf("err = %v", err)
	}
	if drv != nil {
		t.Fatalf("driver = %v", drv)
	}
}

func TestNewDriverIPMIRequiresAddress(t *testing.T) {
	if _, err := NewDriver("ipmi", map[string]interface{}{"address": "   "}); err == nil ||
		!strings.Contains(err.Error(), "IPMI address is required") {
		t.Fatalf("err = %v", err)
	}
}

func TestNewDriverRedfish(t *testing.T) {
	f := newFakeRedfish(t)
	cfg := f.config()
	drv, err := NewDriver("redfish", map[string]interface{}{
		"address":  cfg.Address,
		"port":     float64(cfg.Port),
		"insecure": true,
	})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	state, err := drv.GetPowerState(t.Context())
	if err != nil {
		t.Fatalf("GetPowerState: %v", err)
	}
	if state != bmc.PowerStateOn {
		t.Fatalf("state = %q", state)
	}
}

func TestGetString(t *testing.T) {
	m := map[string]interface{}{"name": "node-1", "count": 3.0}
	if got := getString(m, "name"); got != "node-1" {
		t.Fatalf("getString name = %q", got)
	}
	if got := getString(m, "count"); got != "" {
		t.Fatalf("getString count = %q", got)
	}
	if got := getString(m, "missing"); got != "" {
		t.Fatalf("getString missing = %q", got)
	}
}

func TestGetBool(t *testing.T) {
	m := map[string]interface{}{"secure": true, "name": "node"}
	if !getBool(m, "secure") {
		t.Fatal("getBool secure = false")
	}
	if getBool(m, "name") {
		t.Fatal("getBool name = true")
	}
	if getBool(m, "missing") {
		t.Fatal("getBool missing = true")
	}
}

func TestGetInt(t *testing.T) {
	m := map[string]interface{}{"float": 623.0, "int": 42, "text": "7", "fraction": 1.9}
	if got := getInt(m, "float"); got != 623 {
		t.Fatalf("getInt float = %d", got)
	}
	if got := getInt(m, "int"); got != 42 {
		t.Fatalf("getInt int = %d", got)
	}
	if got := getInt(m, "fraction"); got != 1 {
		t.Fatalf("getInt fraction = %d", got)
	}
	if got := getInt(m, "text"); got != 0 {
		t.Fatalf("getInt text = %d", got)
	}
	if got := getInt(m, "missing"); got != 0 {
		t.Fatalf("getInt missing = %d", got)
	}
}
