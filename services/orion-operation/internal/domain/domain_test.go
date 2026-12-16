package domain

import "testing"

func TestOperationStateIsTerminal(t *testing.T) {
	terminal := []OperationState{StateSucceeded, StateFailed, StateCancelled, StateTimedOut, StateCompensated}
	for _, state := range terminal {
		if !state.IsTerminal() {
			t.Fatalf("%s should be terminal", state)
		}
	}
	active := []OperationState{StatePending, StateValidating, StateScheduling, StateAllocatingNetwork, StatePreparingStorage, StateSpawning, StateVerifying, StateCompensating}
	for _, state := range active {
		if state.IsTerminal() {
			t.Fatalf("%s should not be terminal", state)
		}
	}
}

func TestOperationStateTransitions(t *testing.T) {
	cases := []struct {
		from OperationState
		to   OperationState
		want bool
	}{
		{StatePending, StateValidating, true},
		{StatePending, StateFailed, true},
		{StatePending, StateSucceeded, false},
		{StateValidating, StateScheduling, true},
		{StateScheduling, StateAllocatingNetwork, true},
		{StateAllocatingNetwork, StatePreparingStorage, true},
		{StateAllocatingNetwork, StateCompensating, true},
		{StatePreparingStorage, StateSpawning, true},
		{StateSpawning, StateVerifying, true},
		{StateVerifying, StateSucceeded, true},
		{StateVerifying, StateCompensating, true},
		{StateCompensating, StateCompensated, true},
		{StateCompensating, StateFailed, true},
		{StateCompensating, StateSucceeded, false},
		{StateSucceeded, StatePending, false},
		{StateFailed, StatePending, false},
		{OperationState("UNKNOWN"), StatePending, false},
	}
	for _, tc := range cases {
		if got := tc.from.CanTransitionTo(tc.to); got != tc.want {
			t.Fatalf("%s -> %s = %v, want %v", tc.from, tc.to, got, tc.want)
		}
	}
}
