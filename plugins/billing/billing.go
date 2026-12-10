// Package billing is the Orion billing plugin. It is optional: the core runs
// without it and the plugin only participates when it is installed.
//
// The package holds the contract references implemented by the plugin plus the
// small helpers shared by its subpackages (accounts, metering, pricing,
// invoices, ledger, reports, store and events).
package billing

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/horizon/orion/sdk/go/plugin"
)

// Contract references implemented by the plugin. They mirror the official
// specs in contracts/specs/v1: resources/billing.account.yaml and
// services/billing.{metering,invoice,report}.yaml.
const (
	ResourceAccountKind  = "orion.io/billing.account"
	ServiceMeteringKind  = "orion.io/billing.metering"
	ServiceInvoiceKind   = "orion.io/billing.invoice"
	ServiceReportKind    = "orion.io/billing.report"
	EventUsageRecorded   = "orion.io/usage.recorded"
	EventResourceCreated = "orion.io/resource.created"
	EventResourceDeleted = "orion.io/resource.deleted"
	ContractVersion      = "v1"
)

// PeriodLayout is the billing period format used by every billing contract.
const PeriodLayout = "2006-01"

// NewID returns a short unique identifier such as "billing-1f2e3d4c". The
// prefix is caller controlled so each entity keeps a readable namespace.
func NewID(prefix string) string {
	var raw [4]byte
	if _, err := rand.Read(raw[:]); err != nil {
		// crypto/rand should never fail; fall back to the clock so a
		// transient failure cannot stall a billing operation.
		return fmt.Sprintf("%s%x", prefix, time.Now().UnixNano()&0xffffffff)
	}
	return prefix + hex.EncodeToString(raw[:])
}

// PeriodOf renders a timestamp as its YYYY-MM billing period.
func PeriodOf(t time.Time) string {
	return t.UTC().Format(PeriodLayout)
}

// ValidPeriod reports whether value is a well-formed YYYY-MM billing period.
func ValidPeriod(value string) bool {
	if len(value) != len(PeriodLayout) || value[4] != '-' {
		return false
	}
	if _, err := time.Parse(PeriodLayout, value); err != nil {
		return false
	}
	return true
}

// JSON encodes a value for a handler result. Encoding errors cannot happen
// for the plain maps used by this plugin, so an empty payload is returned.
func JSON(value interface{}) []byte {
	encoded, err := json.Marshal(value)
	if err != nil {
		return []byte("{}")
	}
	return encoded
}

// ResourceOK builds a successful resource response.
func ResourceOK(result interface{}) *plugin.ResourceResponse {
	return &plugin.ResourceResponse{Success: true, Result: JSON(result)}
}

// ResourceError builds a failed resource response.
func ResourceError(code string, err error) *plugin.ResourceResponse {
	return &plugin.ResourceResponse{Success: false, Error: &plugin.Error{Code: code, Message: err.Error()}}
}

// ServiceOK builds a successful service response.
func ServiceOK(result interface{}) *plugin.ServiceResponse {
	return &plugin.ServiceResponse{Success: true, Result: JSON(result)}
}

// ServiceError builds a failed service response.
func ServiceError(code string, err error) *plugin.ServiceResponse {
	return &plugin.ServiceResponse{Success: false, Error: &plugin.Error{Code: code, Message: err.Error()}}
}
