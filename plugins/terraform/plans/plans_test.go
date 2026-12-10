package plans

import (
	"errors"
	"testing"
)

func TestGenerateRecordsPendingPlan(t *testing.T) {
	r := New()
	plan := r.Generate("network", "prod", "~ vpc changed")

	if plan.ID == "" {
		t.Fatal("Generate returned a plan without id")
	}
	if plan.Status != StatusPending {
		t.Errorf("Status = %q, want %q", plan.Status, StatusPending)
	}
	if plan.Stack != "network" || plan.Workspace != "prod" || plan.Diff != "~ vpc changed" {
		t.Errorf("plan = %+v, want stack network, workspace prod and the diff", plan)
	}
	if plan.CreatedAt.IsZero() || plan.UpdatedAt.IsZero() {
		t.Errorf("plan timestamps = %v / %v, want both set", plan.CreatedAt, plan.UpdatedAt)
	}

	got, ok := r.Get(plan.ID)
	if !ok {
		t.Fatal("Get did not find the generated plan")
	}
	if got.Diff != "~ vpc changed" {
		t.Errorf("Get diff = %q", got.Diff)
	}
	if listed := r.List(); len(listed) != 1 || listed[0].ID != plan.ID {
		t.Errorf("List() = %+v, want the generated plan", listed)
	}

	// The returned plan is a copy: mutating it cannot corrupt the registry.
	got.Status = StatusApplied
	again, _ := r.Get(plan.ID)
	if again.Status != StatusPending {
		t.Errorf("registry was mutated through the returned plan: %q", again.Status)
	}
}

func TestApproveRejectAndApplyTransitions(t *testing.T) {
	r := New()
	plan := r.Generate("network", "prod", "diff")

	if _, err := r.Approve("missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Approve(missing) error = %v, want ErrNotFound", err)
	}
	if _, err := r.MarkApplied(plan.ID); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("MarkApplied from PENDING error = %v, want ErrInvalidTransition", err)
	}

	approved, err := r.Approve(plan.ID)
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if approved.Status != StatusApproved {
		t.Errorf("Status after Approve = %q, want %q", approved.Status, StatusApproved)
	}
	if _, err := r.Approve(plan.ID); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("second Approve error = %v, want ErrInvalidTransition", err)
	}

	applied, err := r.MarkApplied(plan.ID)
	if err != nil {
		t.Fatalf("MarkApplied: %v", err)
	}
	if applied.Status != StatusApplied {
		t.Errorf("Status after MarkApplied = %q, want %q", applied.Status, StatusApplied)
	}
}

func TestRejectMovesPendingPlanToRejected(t *testing.T) {
	r := New()
	plan := r.Generate("network", "prod", "diff")

	rejected, err := r.Reject(plan.ID)
	if err != nil {
		t.Fatalf("Reject: %v", err)
	}
	if rejected.Status != StatusRejected {
		t.Errorf("Status = %q, want %q", rejected.Status, StatusRejected)
	}
	if _, err := r.Approve(plan.ID); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("Approve after Reject error = %v, want ErrInvalidTransition", err)
	}
	if _, err := r.MarkApplied(plan.ID); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("MarkApplied after Reject error = %v, want ErrInvalidTransition", err)
	}
}
