package tries

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRetryDelay(t *testing.T) {
	want := []int{1, 2, 4, 8, 16, 30, 30}
	for i, days := range want {
		if got := RetryDelay(i + 1); got != time.Duration(days)*24*time.Hour {
			t.Errorf("try %d: %s, want %d days", i+1, got, days)
		}
	}
}

func TestSearchAndCheck(t *testing.T) {
	PollEvery = time.Millisecond
	statuses := []string{"queued", "started", "completed"}
	status := func(int) (string, error) {
		next := statuses[0]
		if len(statuses) > 1 {
			statuses = statuses[1:]
		}
		return next, nil
	}
	grabbed, err := SearchAndCheck(context.Background(), func() (int, error) { return 7, nil }, status, func() (bool, error) { return true, nil })
	if err != nil || !grabbed {
		t.Fatalf("got %v %v", grabbed, err)
	}
	failed := func(int) (string, error) { return "failed", nil }
	if _, err := SearchAndCheck(context.Background(), func() (int, error) { return 7, nil }, failed, func() (bool, error) { return true, nil }); err == nil {
		t.Fatal("a failed search went through")
	}
}

// A search that couldn't be asked for or followed, or that the app
// aborted or cancelled, is an error, never a grab; the caller giving up
// stops the wait. None of these ask whether something was grabbed.
func TestSearchAndCheckFailures(t *testing.T) {
	PollEvery = time.Millisecond
	asked := false
	grabbed := func() (bool, error) { asked = true; return true, nil }
	ok := func() (int, error) { return 7, nil }
	for name, c := range map[string]struct {
		search func() (int, error)
		status func(int) (string, error)
		want   string
	}{
		"not asked":    {func() (int, error) { return 0, errors.New("500") }, nil, "couldn't ask"},
		"not followed": {ok, func(int) (string, error) { return "", errors.New("404") }, "couldn't follow"},
		"aborted":      {ok, func(int) (string, error) { return "aborted", nil }, "the search aborted"},
		"cancelled":    {ok, func(int) (string, error) { return "cancelled", nil }, "the search cancelled"},
	} {
		asked = false
		got, err := SearchAndCheck(context.Background(), c.search, c.status, grabbed)
		if got || err == nil || !strings.Contains(err.Error(), c.want) || asked {
			t.Errorf("%s: %v %v (grab asked: %v)", name, got, err, asked)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	running := func(int) (string, error) { cancel(); return "started", nil }
	asked = false
	if got, err := SearchAndCheck(ctx, ok, running, grabbed); got || !errors.Is(err, context.Canceled) || asked {
		t.Errorf("given up: %v %v", got, err)
	}
}
