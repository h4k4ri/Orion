package main

import (
	"context"
	"sync"

	"github.com/horizon/orion/plugins/terraform/runner"
)

// fakeRunner is a scripted runner.Runner used by the handler tests: it
// records every call and returns the configured outputs. It lives in a test
// file so it can never be linked into the plugin binary.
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
}

var _ runner.Runner = (*fakeRunner)(nil)

func (f *fakeRunner) Apply(ctx context.Context, workspace string, plan []byte) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applies = append(f.applies, workspace)
	return []byte(f.patch), f.applyErr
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
