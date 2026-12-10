package drift

import (
	"context"
	"errors"
	"testing"

	"github.com/horizon/orion/plugins/terraform/state"
)

// fakeDiffRunner scripts PlanDiff and records what it received.
type fakeDiffRunner struct {
	diff      string
	err       error
	calls     int
	workspace string
	desired   []byte
}

func (f *fakeDiffRunner) Apply(ctx context.Context, workspace string, plan []byte) ([]byte, error) {
	return nil, errors.New("not implemented")
}

func (f *fakeDiffRunner) Destroy(ctx context.Context, workspace string) error {
	return errors.New("not implemented")
}

func (f *fakeDiffRunner) PlanDiff(ctx context.Context, workspace string, desired []byte) (string, error) {
	f.calls++
	f.workspace = workspace
	f.desired = append([]byte(nil), desired...)
	return f.diff, f.err
}

func newDetector(fake *fakeDiffRunner, st *state.Store, spec string) *Detector {
	return &Detector{
		Runner: fake,
		State:  st,
		Desired: func(stack, workspace string) ([]byte, error) {
			if stack != "network" {
				return nil, errors.New("stack not found")
			}
			return []byte(spec), nil
		},
	}
}

func TestDriftWithoutChange(t *testing.T) {
	fake := &fakeDiffRunner{diff: ""}
	st := state.NewMemory()
	if err := st.Put("prod", []byte(`{"version":4}`)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	detector := newDetector(fake, st, `{"cidr":"10.0.0.0/16"}`)

	result, err := detector.Drift(context.Background(), "network", "prod")
	if err != nil {
		t.Fatalf("Drift: %v", err)
	}
	if result.HasDrift {
		t.Errorf("HasDrift = true for an empty diff (%q)", result.Diff)
	}
	if !result.StateFound {
		t.Error("StateFound = false, want true")
	}
	if fake.calls != 1 || fake.workspace != "prod" {
		t.Errorf("PlanDiff called %d times for %q, want once for prod", fake.calls, fake.workspace)
	}
	if string(fake.desired) != `{"cidr":"10.0.0.0/16"}` {
		t.Errorf("desired passed to the runner = %q", fake.desired)
	}
}

func TestDriftWithChange(t *testing.T) {
	fake := &fakeDiffRunner{diff: "  ~ vpc.cidr: \"10.0.0.0/16\" -> \"10.1.0.0/16\""}
	st := state.NewMemory()
	if err := st.Put("prod", []byte(`{"version":4}`)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	detector := newDetector(fake, st, `{"cidr":"10.1.0.0/16"}`)

	result, err := detector.Drift(context.Background(), "network", "prod")
	if err != nil {
		t.Fatalf("Drift: %v", err)
	}
	if !result.HasDrift {
		t.Error("HasDrift = false for a non-empty diff")
	}
	if result.Diff != fake.diff {
		t.Errorf("Diff = %q, want %q", result.Diff, fake.diff)
	}
}

func TestDriftReportsMissingStateAndFailures(t *testing.T) {
	fake := &fakeDiffRunner{diff: ""}
	st := state.NewMemory()
	detector := newDetector(fake, st, "spec")

	result, err := detector.Drift(context.Background(), "network", "dev")
	if err != nil {
		t.Fatalf("Drift: %v", err)
	}
	if result.StateFound {
		t.Error("StateFound = true for a workspace without state")
	}
	if result.HasDrift {
		t.Error("HasDrift = true for an empty diff")
	}

	// Unknown stack: the desired specification cannot be resolved.
	if _, err := detector.Drift(context.Background(), "missing", "prod"); err == nil {
		t.Error("Drift accepted an unknown stack")
	}

	// Runner failures are propagated.
	fake.err = errors.New("provider unreachable")
	if _, err := detector.Drift(context.Background(), "network", "prod"); err == nil {
		t.Error("Drift swallowed the runner error")
	}

	// A detector without a runner fails explicitly.
	empty := &Detector{}
	if _, err := empty.Drift(context.Background(), "network", "prod"); err == nil {
		t.Error("Drift accepted a detector without runner")
	}
}
