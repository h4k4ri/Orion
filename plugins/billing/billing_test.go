package billing

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

func TestNewIDUsesPrefixAndStaysUnique(t *testing.T) {
	seen := make(map[string]struct{}, 128)
	for i := 0; i < 128; i++ {
		id := NewID("billing-")
		if !strings.HasPrefix(id, "billing-") {
			t.Fatalf("id %q does not use the billing- prefix", id)
		}
		if len(id) != len("billing-")+8 {
			t.Fatalf("id %q length = %d, want %d", id, len(id), len("billing-")+8)
		}
		if _, duplicate := seen[id]; duplicate {
			t.Fatalf("NewID returned duplicate %q", id)
		}
		seen[id] = struct{}{}
	}
}

func TestPeriodOfRendersUTCMonth(t *testing.T) {
	local := time.Date(2026, 12, 31, 23, 30, 0, 0, time.FixedZone("UTC-3", -3*60*60))
	if got := PeriodOf(local); got != "2027-01" {
		t.Fatalf("PeriodOf(%s) = %q, want 2027-01 after UTC normalization", local, got)
	}
	if got := PeriodOf(time.Date(2026, 1, 9, 0, 0, 0, 0, time.UTC)); got != "2026-01" {
		t.Fatalf("PeriodOf = %q, want 2026-01", got)
	}
}

func TestValidPeriod(t *testing.T) {
	cases := map[string]bool{
		"2026-12": true,
		"2026-01": true,
		"":        false,
		"2026-13": false,
		"2026-00": false,
		"2026/12": false,
		"2026-1":  false,
		"26-12":   false,
	}
	for value, want := range cases {
		if got := ValidPeriod(value); got != want {
			t.Errorf("ValidPeriod(%q) = %v, want %v", value, got, want)
		}
	}
}

func TestJSONFallsBackToEmptyObjectOnEncodeError(t *testing.T) {
	encoded := JSON(map[string]interface{}{"total": 1.5, "period": "2026-12"})
	var decoded map[string]interface{}
	if err := json.Unmarshal(encoded, &decoded); err != nil || decoded["period"] != "2026-12" {
		t.Fatalf("JSON = %s, %v", encoded, err)
	}
	if got := string(JSON(math.NaN())); got != "{}" {
		t.Fatalf("JSON(NaN) = %q, want {}", got)
	}
	if got := string(JSON(func() {})); got != "{}" {
		t.Fatalf("JSON(func) = %q, want {}", got)
	}
}

func TestResourceResponsesCarryResultOrError(t *testing.T) {
	ok := ResourceOK(map[string]interface{}{"accountId": "billing-1"})
	if !ok.Success || ok.Error != nil {
		t.Fatalf("ResourceOK = %+v", ok)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(ok.Result, &decoded); err != nil || decoded["accountId"] != "billing-1" {
		t.Fatalf("ResourceOK result = %s, %v", ok.Result, err)
	}

	failed := ResourceError("INVALID_INPUT", errors.New("projectId is required"))
	if failed.Success || failed.Error == nil {
		t.Fatalf("ResourceError = %+v", failed)
	}
	if failed.Error.Code != "INVALID_INPUT" || failed.Error.Message != "projectId is required" {
		t.Fatalf("ResourceError error = %+v", failed.Error)
	}
}

func TestServiceResponsesCarryResultOrError(t *testing.T) {
	ok := ServiceOK(map[string]interface{}{"accepted": true})
	if !ok.Success || ok.Error != nil {
		t.Fatalf("ServiceOK = %+v", ok)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(ok.Result, &decoded); err != nil || decoded["accepted"] != true {
		t.Fatalf("ServiceOK result = %s, %v", ok.Result, err)
	}

	failed := ServiceError("NOT_FOUND", errors.New("invoice not found"))
	if failed.Success || failed.Error == nil || failed.Error.Code != "NOT_FOUND" {
		t.Fatalf("ServiceError = %+v", failed)
	}
	if failed.Error.Message != "invoice not found" {
		t.Fatalf("ServiceError message = %q", failed.Error.Message)
	}
}
