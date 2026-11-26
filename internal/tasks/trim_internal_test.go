package tasks

import (
	"fmt"
	"testing"
	"time"
)

// The kept history at its limit: the oldest finished executions go
// first, with their finished triggers; a running one is never trimmed,
// however old; a trigger not finished stays (recovery reads it).
func TestTrimHistory(t *testing.T) {
	m := NewWithClock(realClock{})
	m.mu.Lock()
	defer m.mu.Unlock()
	base := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 6; i++ {
		id := fmt.Sprintf("e%d", i)
		tr := fmt.Sprintf("t%d", i)
		m.state.Executions[id] = &Execution{ID: id, State: "succeeded", FinishedAt: base.Add(time.Duration(i) * time.Hour), TriggerIDs: []string{tr}}
		state := "fulfilled"
		if i == 1 {
			state = "queued" // not finished
		}
		m.state.Triggers[tr] = &Trigger{ID: tr, State: state}
	}
	// e0, the oldest, still runs.
	m.running["e0"] = &runtimeExecution{}
	m.trimHistoryLocked(3)
	if len(m.state.Executions) != 3 {
		t.Fatalf("kept %d executions", len(m.state.Executions))
	}
	for _, id := range []string{"e0", "e4", "e5"} {
		if m.state.Executions[id] == nil {
			t.Errorf("%s trimmed", id)
		}
	}
	for tr, want := range map[string]bool{"t1": true, "t2": false, "t3": false, "t4": true, "t5": true, "t0": true} {
		if _, kept := m.state.Triggers[tr]; kept != want {
			t.Errorf("trigger %s kept %v, want %v", tr, kept, want)
		}
	}
	// Under the limit: nothing goes.
	m.trimHistoryLocked(10)
	if len(m.state.Executions) != 3 {
		t.Errorf("trimmed under the limit: %d", len(m.state.Executions))
	}
}

// A retry waits its policy's first delay (a minute without one), doubled
// each attempt, never past its maximum.
func TestRetryDelay(t *testing.T) {
	p := RetryPolicy{InitialDelay: 10 * time.Second, MaxDelay: time.Minute}
	for attempt, want := range map[int]time.Duration{1: 10 * time.Second, 2: 20 * time.Second, 3: 40 * time.Second, 4: time.Minute, 9: time.Minute} {
		if got := retryDelay(p, attempt); got != want {
			t.Errorf("attempt %d: %v, want %v", attempt, got, want)
		}
	}
	if got := retryDelay(RetryPolicy{}, 3); got != time.Minute {
		t.Errorf("no policy: %v", got)
	}
	if got := retryDelay(RetryPolicy{InitialDelay: time.Second}, 5); got != 16*time.Second {
		t.Errorf("no maximum: %v", got)
	}
}
