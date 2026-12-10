package pricing

import "testing"

func TestCostPricesKnownMetric(t *testing.T) {
	cost, ok := Default().Cost("compute.instance.hour", 10)
	if !ok {
		t.Fatal("expected compute.instance.hour to be priced")
	}
	if cost != 0.5 {
		t.Fatalf("cost = %v, want 0.5", cost)
	}
}

func TestCostUnknownMetricIsZeroAndNotOk(t *testing.T) {
	cost, ok := Table{"known.metric": 1}.Cost("unknown.metric", 10)
	if ok {
		t.Fatal("expected unknown metric to report no price")
	}
	if cost != 0 {
		t.Fatalf("cost = %v, want 0", cost)
	}
}

func TestRoundStabilizesMoney(t *testing.T) {
	if got := Round(0.1 + 0.2); got != 0.3 {
		t.Fatalf("Round(0.1+0.2) = %v, want 0.3", got)
	}
}

func TestFromEnvBuildsConfiguredTable(t *testing.T) {
	t.Setenv(EnvVar, "custom.metric=2.5, broken entry, other.metric=-1")
	table := FromEnv()
	if len(table) != 1 || table["custom.metric"] != 2.5 {
		t.Fatalf("FromEnv = %v, want only custom.metric=2.5", table)
	}
}

func TestFromEnvFallsBackToDefaultWhenUnset(t *testing.T) {
	t.Setenv(EnvVar, "")
	table := FromEnv()
	if _, priced := table.Cost("compute.instance.hour", 1); !priced {
		t.Fatalf("default table lost compute.instance.hour: %v", table)
	}
}
