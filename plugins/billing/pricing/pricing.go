// Package pricing holds the static price table used to cost metered usage.
package pricing

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
)

// Table maps a metric name to its unit price.
type Table map[string]float64

// EnvVar configures the price table as "metric=price,metric=price". When the
// variable is set it replaces the default table entirely, so a deployment
// prices exactly the metrics it declares.
const EnvVar = "ORION_BILLING_PRICING"

// Default prices used when no configuration is present. They are plain,
// deterministic numbers: tests and demos price usage without any external
// configuration.
func Default() Table {
	return Table{
		"compute.instance.hour":   0.05,
		"storage.volume.gb.month": 0.1,
		"network.egress.gb":       0.01,
		"api.request.count":       0.0001,
	}
}

// FromEnv builds the price table from EnvVar, falling back to Default when
// the variable is empty. Malformed entries are skipped so a single typo
// cannot prevent the plugin from starting.
func FromEnv() Table {
	raw := strings.TrimSpace(os.Getenv(EnvVar))
	if raw == "" {
		return Default()
	}
	table := Table{}
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		metric, rawPrice, found := strings.Cut(entry, "=")
		if !found {
			metric, rawPrice, found = strings.Cut(entry, ":")
		}
		metric = strings.TrimSpace(metric)
		if !found || metric == "" {
			continue
		}
		price, err := strconv.ParseFloat(strings.TrimSpace(rawPrice), 64)
		if err != nil || price < 0 {
			continue
		}
		table[metric] = price
	}
	if len(table) == 0 {
		return Default()
	}
	return table
}

// Cost prices quantity of metric. ok is false when the metric has no price:
// the cost is then zero and the caller logs a warning, so an unknown metric
// never fails a usage record.
func (t Table) Cost(metric string, quantity float64) (cost float64, ok bool) {
	price, found := t[metric]
	if !found {
		return 0, false
	}
	return Round(price * quantity), true
}

// String renders the table for logs in a stable order-independent form.
func (t Table) String() string {
	pairs := make([]string, 0, len(t))
	for metric, price := range t {
		pairs = append(pairs, fmt.Sprintf("%s=%g", metric, price))
	}
	return strings.Join(pairs, ",")
}

// Round stabilizes money arithmetic at six decimal places so totals are
// reproducible across platforms.
func Round(value float64) float64 {
	return math.Round(value*1e6) / 1e6
}
