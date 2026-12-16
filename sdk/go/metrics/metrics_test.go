package metrics

import (
	"sync"
	"testing"
	"time"
)

func TestRecorderTracksRequestsAndDuration(t *testing.T) {
	recorder := NewRecorder()
	if requests, successes, failures, avg := recorder.Get("missing"); requests != 0 || successes != 0 || failures != 0 || avg != 0 {
		t.Fatalf("unexpected empty metrics %d %d %d %f", requests, successes, failures, avg)
	}

	recorder.Record("/svc/A", 200*time.Millisecond, true)
	recorder.Record("/svc/A", 100*time.Millisecond, false)

	requests, successes, failures, avg := recorder.Get("/svc/A")
	if requests != 2 || successes != 1 || failures != 1 {
		t.Fatalf("unexpected counters %d %d %d", requests, successes, failures)
	}
	if avg != 150 {
		t.Fatalf("unexpected average %f", avg)
	}
}

func TestRecorderSnapshot(t *testing.T) {
	recorder := NewRecorder()
	recorder.Record("/svc/A", 10*time.Millisecond, true)
	recorder.Record("/svc/B", 5*time.Millisecond, false)

	snapshot := recorder.Snapshot()
	if len(snapshot) != 2 {
		t.Fatalf("expected two methods, got %d", len(snapshot))
	}
	a := snapshot["/svc/A"]
	if a.Requests != 1 || a.Successes != 1 || a.Failures != 0 || a.AvgDurationMs != 10 {
		t.Fatalf("unexpected snapshot for A: %+v", a)
	}
	b := snapshot["/svc/B"]
	if b.Requests != 1 || b.Successes != 0 || b.Failures != 1 || b.AvgDurationMs != 5 {
		t.Fatalf("unexpected snapshot for B: %+v", b)
	}
}

func TestRecorderConcurrentRecord(t *testing.T) {
	recorder := NewRecorder()
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			method := "/svc/A"
			if i%2 == 0 {
				method = "/svc/B"
			}
			recorder.Record(method, time.Millisecond, i%3 != 0)
		}(i)
	}
	wg.Wait()

	requests, successes, failures, _ := recorder.Get("/svc/A")
	if requests != 50 || successes+failures != requests {
		t.Fatalf("unexpected counters for A: %d %d %d", requests, successes, failures)
	}
	if len(recorder.Snapshot()) != 2 {
		t.Fatalf("expected two methods, got %d", len(recorder.Snapshot()))
	}
}
