package execution

import (
	"context"
	"sync"
)

// fakeRunner is a scripted runner.Runner: it records every call and returns
// the configured outputs, optionally blocking inside Apply so tests can
// exercise cancellation of an in-flight execution.
type fakeRunner struct {
	mu sync.Mutex

	applies    []string
	destroys   []string
	diffs      []string
	patch      string
	diff       string
	applyErr   error
	destroyErr error
	diffErr    error

	started chan struct{}
	block   chan struct{}
}

func (f *fakeRunner) Apply(ctx context.Context, workspace string, plan []byte) ([]byte, error) {
	f.mu.Lock()
	f.applies = append(f.applies, workspace)
	started, block, err := f.started, f.block, f.applyErr
	f.mu.Unlock()

	if started != nil {
		select {
		case started <- struct{}{}:
		default:
		}
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return []byte(f.patch), err
}

func (f *fakeRunner) Destroy(ctx context.Context, workspace string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.destroys = append(f.destroys, workspace)
	return f.destroyErr
}

func (f *fakeRunner) PlanDiff(ctx context.Context, workspace string, desired []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.diffs = append(f.diffs, workspace)
	return f.diff, f.diffErr
}

func (f *fakeRunner) appliedWorkspaces() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.applies...)
}
