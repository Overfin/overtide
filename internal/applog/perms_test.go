package applog

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A log is Overtide's user's alone: its folder 0700, each day's file
// 0600, a file an older Overtide made more open tightened; settings that
// can't make a log refused.
func TestDailyFileIsPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	now := time.Date(2026, 11, 26, 10, 0, 0, 0, time.Local)
	os.MkdirAll(dir, 0o755)
	old := filepath.Join(dir, "overtide-2026-11-26.log")
	os.WriteFile(old, []byte("before\n"), 0o644)
	w, err := OpenDaily(dir, "overtide", 10, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	w.Write([]byte("after\n"))
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0o700 {
		t.Errorf("folder: %v", st.Mode().Perm())
	}
	if st, _ := os.Stat(old); st.Mode().Perm() != 0o600 {
		t.Errorf("an older file: %v", st.Mode().Perm())
	}
	if b, _ := os.ReadFile(old); string(b) != "before\nafter\n" {
		t.Errorf("appended: %q", b)
	}
	for _, bad := range []struct {
		dir, prefix string
		keep        int
		now         func() time.Time
	}{{"", "x", 1, time.Now}, {dir, " ", 1, time.Now}, {dir, "x", 0, time.Now}, {dir, "x", 1, nil}} {
		if _, err := OpenDaily(bad.dir, bad.prefix, bad.keep, bad.now); err == nil {
			t.Errorf("%+v: opened", bad)
		}
	}
}

// The next day's file that can't be made: the failure is said once, on
// the errors channel, and every later write fails with it.
func TestDailyFileRollFailure(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes anywhere")
	}
	dir := t.TempDir()
	now := time.Date(2026, 11, 26, 23, 59, 0, 0, time.Local)
	w, err := OpenDaily(dir, "overtide", 10, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	os.Chmod(dir, 0o500)
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	now = now.Add(2 * time.Minute)
	if _, err := w.Write([]byte("x\n")); err == nil {
		t.Fatal("wrote past midnight into a folder it can't write")
	}
	select {
	case err := <-w.Errors():
		if err == nil {
			t.Error("a nil failure")
		}
	default:
		t.Error("the failure not said")
	}
	os.Chmod(dir, 0o700)
	if _, err := w.Write([]byte("y\n")); err == nil || w.Err() == nil {
		t.Error("a later write went through after the failure")
	}
	select {
	case err := <-w.Errors():
		t.Errorf("said twice: %v", err)
	default:
	}
}
