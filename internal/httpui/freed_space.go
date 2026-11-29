package httpui

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/overfin/overtide/internal/cleanup"
	"github.com/overfin/overtide/internal/inventory"
	"github.com/overfin/overtide/internal/removal"
)

// After a removal, Overtide reads the disk's free space again. When it
// didn't grow by at least minFreedShare of what the removal planned to
// free, read again every freedRecheckDelay up to freedRechecks times (a
// filesystem can release space a while later, qBittorrent deletes its files after answering), the
// space stays somewhere: a ZFS or btrfs snapshot, a recycle bin, a file
// held open by a player. Every further removal would free nothing too, so
// automatic removal is paused on that disk for autoRemovalPause, or until
// the operator saves the disk's settings. Removals freeing less than
// minMeasuredBytes there aren't measured: what downloads write meanwhile
// would drown them.
const (
	minFreedShare     = 0.5
	freedRecheckDelay = 15 * time.Second
	// freedRechecks is how many times it's read again, freedRecheckDelay
	// apart, before a disk counts as short: 3 minutes in all, as ZFS frees
	// a large file's space a while after it's deleted.
	freedRechecks    = 12
	autoRemovalPause = 24 * time.Hour
	minMeasuredBytes = 1 << 30
)

// diskFree is a disk a removal frees space on, measured before it runs.
type diskFree struct {
	// Path is the disk's representative path, its key in the settings.
	Path    string
	Planned int64
	Before  uint64
}

// statfsFree is a filesystem's free bytes, as an unprivileged writer
// gets them.
func statfsFree(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	size := uint64(st.Frsize)
	if size == 0 {
		size = uint64(st.Bsize)
	}
	return st.Bavail * size, nil
}

func (server *Server) readFree(path string) (uint64, error) {
	if server.freeSpace != nil {
		return server.freeSpace(path)
	}
	return statfsFree(path)
}

// deviceOn is the representative path of the storage device on
// filesystem dev (a file's st_dev).
func deviceOn(dev uint64, devices []inventory.StorageDevice) (string, bool) {
	for _, device := range devices {
		info, err := os.Stat(device.RepresentativePath)
		if err != nil {
			continue
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok && uint64(st.Dev) == dev {
			return device.RepresentativePath, true
		}
	}
	return "", false
}

// disksBefore are the disks plan frees enough on to be measured, with
// their free space now.
func (server *Server) disksBefore(plan removal.RemovalPlan, devices []inventory.StorageDevice) []diskFree {
	var out []diskFree
	for _, impact := range plan.DeviceImpacts {
		// What the files take on the disk, not their size: a sparse file
		// (a download not done) frees only its blocks.
		planned := impact.Bytes
		if impact.AllocatedBytes > 0 {
			planned = min(planned, impact.AllocatedBytes)
		}
		if planned < minMeasuredBytes {
			continue
		}
		path, ok := deviceOn(impact.Device, devices)
		if !ok {
			continue
		}
		free, err := server.readFree(path)
		if err != nil {
			continue
		}
		out = append(out, diskFree{Path: path, Planned: planned, Before: free})
	}
	return out
}

// checkFreed reads each disk's free space again after a removal (label)
// and pauses automatic removal on those that didn't gain what it planned.
// It answers one line per disk paused.
func (server *Server) checkFreed(ctx context.Context, disks []diskFree, label string) []string {
	gained := map[string]int64{}
	short := func(list []diskFree) []diskFree {
		var out []diskFree
		for _, disk := range list {
			after, err := server.readFree(disk.Path)
			if err != nil {
				continue
			}
			gained[disk.Path] = int64(after) - int64(disk.Before)
			if float64(gained[disk.Path]) < float64(disk.Planned)*minFreedShare {
				out = append(out, disk)
			}
		}
		return out
	}
	missing := short(disks)
	if len(missing) == 0 {
		return nil
	}
	delay := server.freedRecheck
	if delay == 0 {
		delay = freedRecheckDelay
	}
	for range freedRechecks {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
		if missing = short(missing); len(missing) == 0 {
			return nil
		}
	}
	var lines []string
	for _, disk := range missing {
		until := time.Now().Add(autoRemovalPause)
		reason := fmt.Sprintf("%s freed %s of the %s planned", label, cleanup.Human(uint64(max(gained[disk.Path], 0))), cleanup.Human(uint64(disk.Planned)))
		if err := server.pauseAutoRemoval(disk.Path, until, reason); err != nil {
			log.Printf("[auto-removal] couldn't pause on %s: %v", disk.Path, err)
			continue
		}
		line := fmt.Sprintf("automatic removal paused on %s until %s: %s (a snapshot, a recycle bin or a file held open keeps the space)", disk.Path, until.Local().Format("Mon 2 Jan 15:04"), reason)
		log.Printf("[auto-removal] %s", line)
		lines = append(lines, line)
	}
	return lines
}

// autoRemovalPauseState is a disk's pause, kept in the database.
type autoRemovalPauseState struct {
	Until  time.Time `json:"until"`
	Reason string    `json:"reason"`
}

func pauseKey(path string) string { return "auto-removal-paused|" + filepath.Clean(path) }

func (server *Server) pauseAutoRemoval(path string, until time.Time, reason string) error {
	database := server.inv.Store()
	if database == nil {
		return fmt.Errorf("no database")
	}
	value, err := json.Marshal(autoRemovalPauseState{Until: until, Reason: reason})
	if err != nil {
		return err
	}
	return database.SetMeta(pauseKey(path), string(value))
}

// autoRemovalPause is the disk's pause, while it lasts.
func (server *Server) autoRemovalPause(path string) (autoRemovalPauseState, bool) {
	if server.inv == nil || server.inv.Store() == nil {
		return autoRemovalPauseState{}, false
	}
	value, err := server.inv.Store().Meta(pauseKey(path))
	if err != nil || value == "" {
		return autoRemovalPauseState{}, false
	}
	var pause autoRemovalPauseState
	if json.Unmarshal([]byte(value), &pause) != nil || !time.Now().Before(pause.Until) {
		return autoRemovalPauseState{}, false
	}
	return pause, true
}

// liftAutoRemovalPause ends the disk's pause: the operator saved its
// settings.
func (server *Server) liftAutoRemovalPause(path string) error {
	if server.inv.Store() == nil {
		return nil
	}
	return server.inv.Store().SetMeta(pauseKey(path), "")
}

// autoRemovalPausedFor refuses a removal freeing space on a disk where
// automatic removal is paused.
func (server *Server) autoRemovalPausedFor(plan removal.RemovalPlan, devices []inventory.StorageDevice) error {
	for _, impact := range plan.DeviceImpacts {
		path, ok := deviceOn(impact.Device, devices)
		if !ok {
			continue
		}
		if pause, paused := server.autoRemovalPause(path); paused {
			return fmt.Errorf("on %s until %s: %s", path, pause.Until.Local().Format("Mon 2 Jan 15:04"), pause.Reason)
		}
	}
	return nil
}

// pauseMessage is what a paused disk's plan says.
func pauseMessage(pause autoRemovalPauseState) string {
	return fmt.Sprintf("Automatic removal is paused on this disk until %s: %s. A snapshot, a recycle bin or a file held open may keep removed files' space. Save this disk's settings (🔧) to resume now.",
		pause.Until.Local().Format("Mon 2 Jan 15:04"), pause.Reason)
}
