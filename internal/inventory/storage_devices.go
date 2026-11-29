package inventory

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/overfin/overtide/internal/config"
	"github.com/overfin/overtide/internal/model"
	"github.com/overfin/overtide/internal/storagecapabilities"
)

// StorageDevice reports one physical storage device known from the last file
// reconciliation's service-discovered roots, with real filesystem usage
// alongside Overtide's own attribution of claimed bytes by service. The
// two are kept separate rather than forced to agree: OtherBytes is whatever
// real usage Overtide's claims do not account for, preserved as Unknown
// rather than guessed away.
type StorageDevice struct {
	Filesystem         string
	RootLabels         []string
	RepresentativePath string
	Available          bool
	Error              string
	TotalBytes         uint64
	FreeBytes          uint64
	UsedBytes          uint64
	Claimed            []ClaimedSegment
	UnmanagedBytes     uint64
	OtherBytes         uint64
	// ReservedBytes is the portion of OtherBytes explained by the
	// filesystem's own reserved-for-root blocks (see
	// storagecapabilities.Capabilities.ReservedBytes) — a real, permanent,
	// unwritable-by-Overtide allocation, not another service's data. Always
	// <= OtherBytes. See UnexplainedOtherBytes for what's left over.
	ReservedBytes uint64
	// ServiceRoots is this device's own subset of each service's root
	// paths, keyed by service name — unlike the global ServiceRootPaths
	// (every root a service has, across every device), this only ever
	// lists paths that actually resolved to this specific physical device,
	// so a service split across two disks (e.g. a torrent client's normal
	// save path here, its separate incomplete-downloads directory on
	// another disk) doesn't show the other device's path under this one.
	ServiceRoots map[string][]string
	// Folders are the Radarr and Sonarr root folders on this device, by
	// path, with what each holds: a file hardlinked elsewhere (a torrent's
	// copy, say) counts once, in its root folder.
	Folders []FolderUsage
}

// FolderUsage is one Radarr or Sonarr root folder on a device.
type FolderUsage struct {
	Path    string
	Service string
	Bytes   uint64
}

// FolderOf is the device's root folder holding path (a title's folder, a
// file, or the root folder itself), "" when none does.
func (d StorageDevice) FolderOf(path string) string {
	return folderOf(d.Folders, path)
}

func folderOf(folders []FolderUsage, path string) string {
	path = filepath.Clean(path)
	best := ""
	for _, folder := range folders {
		if (path == folder.Path || strings.HasPrefix(path, folder.Path+string(filepath.Separator))) && len(folder.Path) > len(best) {
			best = folder.Path
		}
	}
	return best
}

// UsableBytes is this device's capacity once space already held by things
// outside Overtide's own view (OtherBytes) is set aside — the ceiling
// Overtide's own claimed/unmanaged/free bytes always sum to exactly.
func (d StorageDevice) UsableBytes() uint64 {
	return d.TotalBytes - d.OtherBytes
}

// OvertideUsedBytes is UsedBytes with OtherBytes excluded — the portion of
// real disk usage Overtide can actually account for (Claimed + Unmanaged),
// pairing with UsableBytes so "X used of Y usable" never counts space Overtide
// doesn't even attribute to itself.
func (d StorageDevice) OvertideUsedBytes() uint64 {
	return d.UsedBytes - d.OtherBytes
}

// UnexplainedOtherBytes is OtherBytes minus ReservedBytes — what's left
// with no known cause at all, after subtracting the one cause Overtide can
// actually detect directly from the filesystem itself. Display code should
// show this and ReservedBytes as two distinct facts ("reserved by the
// filesystem" vs. "used elsewhere"), not lump them under one ambiguous
// "Other" label — a filesystem's own reserved blocks aren't another
// service's data.
func (d StorageDevice) UnexplainedOtherBytes() uint64 {
	if d.ReservedBytes >= d.OtherBytes {
		return 0
	}
	return d.OtherBytes - d.ReservedBytes
}

// CapacityBytes is the disk less what its filesystem reserves: Overtide's
// used bytes, the free bytes and what's used elsewhere add up to it. Unlike
// UsableBytes, it doesn't move when something else writes to the disk.
func (d StorageDevice) CapacityBytes() uint64 {
	return d.TotalBytes - (d.OtherBytes - d.UnexplainedOtherBytes())
}

// ClaimedSegment is one service's share of a device's used bytes, sorted
// by service name for deterministic rendering.
type ClaimedSegment struct {
	Service string
	Bytes   uint64
}

type deviceGroup struct {
	device         uint64
	rootLabels     map[string]bool
	representative string
	// rootPaths is this device's own subset of each service's root paths,
	// keyed by service name — see StorageDevice.ServiceRoots.
	rootPaths map[string]map[string]bool
	// folders are its Radarr and Sonarr root folders: path to service.
	folders map[string]string
}

// betterRepresentative reports whether path should name its device instead
// of current. A device's settings are saved under that name, so it must not
// change with the order roots are found in: a root with saved settings
// first, then the first root in alphabetical order.
func betterRepresentative(path, current string, saved map[string]config.DeviceThreshold) bool {
	_, pathSaved := saved[path]
	_, currentSaved := saved[current]
	if pathSaved != currentSaved {
		return pathSaved
	}
	return path < current
}

// knownDeviceRoots groups the storage roots discovered by the last
// successful file reconciliation by physical device (multiple service
// roots can share one disk). It touches no file-level data, only a stat of
// each already-known root path, so it is cheap enough to call on a short
// interval purely to detect capacity changes.
func (service *Service) knownDeviceRoots() (groups map[uint64]*deviceGroup, order []uint64) {
	service.mu.RLock()
	roots := append([]storageRoot(nil), service.storageRoots...)
	saved := service.cfg.Storage.DeviceThresholds
	service.mu.RUnlock()

	groups = map[uint64]*deviceGroup{}
	for _, root := range roots {
		info, err := os.Stat(root.Path)
		if err != nil {
			continue
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			continue
		}
		device := uint64(stat.Dev)
		group, exists := groups[device]
		if !exists {
			group = &deviceGroup{device: device, rootLabels: map[string]bool{}, representative: root.Path, rootPaths: map[string]map[string]bool{}, folders: map[string]string{}}
			groups[device] = group
			order = append(order, device)
		}
		if betterRepresentative(root.Path, group.representative, saved) {
			group.representative = root.Path
		}
		if root.Label != "" {
			group.rootLabels[root.Label] = true
		}
		if root.Service.Name != "" {
			if group.rootPaths[root.Service.Name] == nil {
				group.rootPaths[root.Service.Name] = map[string]bool{}
			}
			group.rootPaths[root.Service.Name][root.Path] = true
		}
		if (root.Service.Type == "radarr" || root.Service.Type == "sonarr") && root.Purpose == "" {
			group.folders[filepath.Clean(root.Path)] = root.Service.Name
		}
	}
	return groups, order
}

// KnownStorageDevicePaths returns the representative root path for each
// currently known physical device. It is the cheap half of StorageDevices,
// safe to call on a short interval (it never touches file-level data).
func (service *Service) KnownStorageDevicePaths() []string {
	groups, order := service.knownDeviceRoots()
	out := make([]string, 0, len(order))
	for _, device := range order {
		out = append(out, groups[device].representative)
	}
	return out
}

// deviceGroups additionally snapshots file-level data for the full
// StorageDevices/MediaByDevice aggregation; unlike knownDeviceRoots it is not
// meant for frequent polling.
func (service *Service) deviceGroups() (groups map[uint64]*deviceGroup, order []uint64, files []model.File, mediaRefs []model.MediaFileRef, torrentRefs []model.TorrentFileRef) {
	groups, order = service.knownDeviceRoots()
	service.mu.RLock()
	files = append([]model.File(nil), service.files...)
	mediaRefs = append([]model.MediaFileRef(nil), service.mediaFileRefs...)
	torrentRefs = append([]model.TorrentFileRef(nil), service.torrentFileRefs...)
	service.mu.RUnlock()
	return groups, order, files, mediaRefs, torrentRefs
}

// StorageDevices reports one entry per physical device, with real filesystem
// usage and Overtide's own attribution of claimed bytes by service.
func (service *Service) StorageDevices() []StorageDevice {
	groups, order, files, mediaRefs, torrentRefs := service.deviceGroups()
	if len(groups) == 0 {
		return nil
	}

	mediaOwner := map[string]string{}
	for _, ref := range mediaRefs {
		if _, claimed := mediaOwner[ref.Path]; !claimed {
			mediaOwner[ref.Path] = ref.ServiceName
		}
	}
	torrentOwner := map[string]string{}
	for _, ref := range torrentRefs {
		if _, claimed := torrentOwner[ref.Path]; !claimed {
			torrentOwner[ref.Path] = ref.ServiceName
		}
	}

	// A hardlinked file has one path per link; its owner must be decided by
	// the physical identity as a whole (media takes priority over torrent),
	// not by whichever of its paths happens to be walked first.
	type identity struct {
		device uint64
		inode  uint64
	}
	type physicalFile struct {
		device uint64
		size   int64
		paths  []string
	}
	physicalFiles := map[identity]*physicalFile{}
	var physicalOrder []identity
	for _, f := range files {
		if !f.Exists || !f.IdentityKnown {
			continue
		}
		if _, tracked := groups[f.Device]; !tracked {
			continue
		}
		id := identity{f.Device, f.Inode}
		entry, exists := physicalFiles[id]
		if !exists {
			entry = &physicalFile{device: f.Device, size: f.SizeBytes}
			physicalFiles[id] = entry
			physicalOrder = append(physicalOrder, id)
		}
		entry.paths = append(entry.paths, f.Path)
	}

	claimedByDevice := make(map[uint64]map[string]uint64, len(groups))
	unmanagedByDevice := make(map[uint64]uint64, len(groups))
	foldersByDevice := make(map[uint64][]FolderUsage, len(groups))
	folderBytes := map[string]uint64{}
	for device, group := range groups {
		claimedByDevice[device] = map[string]uint64{}
		for path, name := range group.folders {
			foldersByDevice[device] = append(foldersByDevice[device], FolderUsage{Path: path, Service: name})
		}
		sort.Slice(foldersByDevice[device], func(i, j int) bool { return foldersByDevice[device][i].Path < foldersByDevice[device][j].Path })
	}
	for _, id := range physicalOrder {
		entry := physicalFiles[id]
		for _, path := range entry.paths {
			if folder := folderOf(foldersByDevice[entry.device], path); folder != "" {
				folderBytes[folder] += uint64(entry.size)
				break
			}
		}
		owner := ""
		for _, path := range entry.paths {
			if name := mediaOwner[path]; name != "" {
				owner = name
				break
			}
		}
		if owner == "" {
			for _, path := range entry.paths {
				if name := torrentOwner[path]; name != "" {
					owner = name
					break
				}
			}
		}
		if owner != "" {
			claimedByDevice[entry.device][owner] += uint64(entry.size)
		} else {
			unmanagedByDevice[entry.device] += uint64(entry.size)
		}
	}

	out := make([]StorageDevice, 0, len(order))
	for _, device := range order {
		group := groups[device]
		capabilities := storagecapabilities.Inspect(group.representative)
		serviceRoots := make(map[string][]string, len(group.rootPaths))
		for name, paths := range group.rootPaths {
			serviceRoots[name] = sortedKeys(paths)
		}
		result := StorageDevice{
			RootLabels: sortedKeys(group.rootLabels), RepresentativePath: group.representative,
			Available: capabilities.Visible, Error: capabilities.Error, Filesystem: capabilities.Filesystem,
			TotalBytes: capabilities.TotalBytes, FreeBytes: capabilities.FreeBytes, ReservedBytes: capabilities.ReservedBytes, UnmanagedBytes: unmanagedByDevice[device],
			ServiceRoots: serviceRoots,
		}
		for _, folder := range foldersByDevice[device] {
			folder.Bytes = folderBytes[folder.Path]
			result.Folders = append(result.Folders, folder)
		}
		var claimedNames []string
		for name := range claimedByDevice[device] {
			claimedNames = append(claimedNames, name)
		}
		sort.Strings(claimedNames)
		var claimedTotal uint64
		for _, name := range claimedNames {
			bytes := claimedByDevice[device][name]
			result.Claimed = append(result.Claimed, ClaimedSegment{Service: name, Bytes: bytes})
			claimedTotal += bytes
		}
		if result.Available && result.TotalBytes > 0 {
			result.UsedBytes = result.TotalBytes - result.FreeBytes
			accounted := claimedTotal + result.UnmanagedBytes
			if result.UsedBytes > accounted {
				result.OtherBytes = result.UsedBytes - accounted
			}
		}
		out = append(out, result)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RepresentativePath < out[j].RepresentativePath })
	return out
}

// MediaByDevice partitions the given media by the physical device its known
// files resolve to, keyed by that device's representative root path (the
// same Key used by StorageDevices). Media whose device cannot be resolved
// (no known file yet) is omitted; callers that need every item regardless
// should fall back to the full list when no devices are known at all.
func (service *Service) MediaByDevice(items []model.Media) map[string][]model.Media {
	groups, _, files, mediaRefs, _ := service.deviceGroups()
	if len(groups) == 0 {
		return nil
	}
	deviceByPath := make(map[string]uint64, len(files))
	for _, f := range files {
		if f.IdentityKnown {
			deviceByPath[f.Path] = f.Device
		}
	}
	deviceByMediaKey := map[string]uint64{}
	for _, ref := range mediaRefs {
		key := fmt.Sprintf("%s:%s:%d", ref.MediaType, ref.ServiceID, ref.MediaID)
		if _, known := deviceByMediaKey[key]; known {
			continue
		}
		if device, ok := deviceByPath[ref.Path]; ok {
			deviceByMediaKey[key] = device
		}
	}
	out := map[string][]model.Media{}
	for _, item := range items {
		device, ok := deviceByMediaKey[fmt.Sprintf("%s:%s:%d", item.Type, item.ServiceID, item.SourceID)]
		if !ok {
			continue
		}
		group, tracked := groups[device]
		if !tracked {
			continue
		}
		out[group.representative] = append(out[group.representative], item)
	}
	return out
}

// TorrentsByDevice partitions the given torrents by the physical device their
// own known files resolve to, keyed by that device's representative root path
// (the same key used by StorageDevices/MediaByDevice). A torrent's device is
// resolved from its own files, never from any media it may be associated
// with, so an independent copy on a different device than its media lands in
// that device's own list rather than leaking into the media's. A torrent
// whose device cannot be resolved (no known file yet) is omitted.
func (service *Service) TorrentsByDevice(items []model.Torrent) map[string][]model.Torrent {
	groups, _, files, _, torrentRefs := service.deviceGroups()
	if len(groups) == 0 {
		return nil
	}
	deviceByPath := make(map[string]uint64, len(files))
	for _, f := range files {
		if f.IdentityKnown {
			deviceByPath[f.Path] = f.Device
		}
	}
	// By client and hash: the same torrent in another client has files of
	// its own, maybe on another disk.
	deviceByKey := map[string]uint64{}
	for _, ref := range torrentRefs {
		key := model.TorrentKey(ref.ServiceID, ref.Hash)
		if _, known := deviceByKey[key]; known {
			continue
		}
		if device, ok := deviceByPath[ref.Path]; ok {
			deviceByKey[key] = device
		}
	}
	out := map[string][]model.Torrent{}
	for _, item := range items {
		device, ok := deviceByKey[model.TorrentKey(item.ServiceID, item.Hash)]
		if !ok {
			continue
		}
		group, tracked := groups[device]
		if !tracked {
			continue
		}
		out[group.representative] = append(out[group.representative], item)
	}
	return out
}

// ServiceRootPaths returns, for each service currently contributing a
// storage root, the root path(s) the last file reconciliation
// configured/discovered for it — keyed by the service's display name so
// the Storage/Services pages can show each service's own paths alongside
// its usage/connection status.
func (service *Service) ServiceRootPaths() map[string][]string {
	service.mu.RLock()
	roots := append([]storageRoot(nil), service.storageRoots...)
	service.mu.RUnlock()

	seen := map[string]map[string]bool{}
	for _, root := range roots {
		name := root.Service.Name
		if name == "" {
			continue
		}
		if seen[name] == nil {
			seen[name] = map[string]bool{}
		}
		seen[name][root.Path] = true
	}
	out := make(map[string][]string, len(seen))
	for name, paths := range seen {
		out[name] = sortedKeys(paths)
	}
	return out
}

// RootCapability describes one service-reported storage root and what
// Overtide can currently do with it. A reachable root gets real filesystem
// facts (storagecapabilities.Inspect). An unreachable one instead gets
// whatever its owning service has already told Overtide lives there —
// self-reported from data already in memory, independent of Overtide's own
// filesystem view — so what mounting the path would add is still visible
// even sight-unseen.
type RootCapability struct {
	Path        string
	ServiceName string
	ServiceType string
	Purpose     string
	Reachable   bool

	// Populated only when Reachable.
	Filesystem    string
	FreeBytes     uint64
	ReservedBytes uint64

	// Populated only when !Reachable.
	SelfReportedCount     int
	SelfReportedSizeBytes int64
}

// StorageCapabilities reports every currently known service root —
// reachable and unreachable alike — superseding UnreachableServiceRoots'
// unreachable-only view with what each root currently unlocks, or would
// unlock once mounted.
func (service *Service) StorageCapabilities() []RootCapability {
	service.mu.RLock()
	roots := append([]storageRoot(nil), service.storageRoots...)
	items := cloneMedia(service.items)
	torrents := append([]model.Torrent(nil), service.torrents...)
	service.mu.RUnlock()

	seen := map[string]bool{}
	var out []RootCapability
	for _, root := range roots {
		if root.Service.Name == "" || seen[root.Path] {
			continue
		}
		seen[root.Path] = true
		entry := RootCapability{Path: root.Path, ServiceName: root.Service.Name, ServiceType: root.Service.Type, Purpose: root.Purpose}
		if info, err := os.Stat(root.Path); err == nil && info.IsDir() {
			entry.Reachable = true
			inspected := storagecapabilities.Inspect(root.Path)
			entry.Filesystem = inspected.Filesystem
			entry.FreeBytes = inspected.FreeBytes
			entry.ReservedBytes = inspected.ReservedBytes
		} else {
			switch root.Service.Type {
			case "radarr", "sonarr":
				for _, m := range items {
					if m.ServiceID == root.Service.ID && under(root.Path, m.Path) {
						entry.SelfReportedCount++
						entry.SelfReportedSizeBytes += m.SizeBytes
					}
				}
			case "qbittorrent":
				for _, t := range torrents {
					if t.ServiceID == root.Service.ID && under(root.Path, t.SavePath) {
						entry.SelfReportedCount++
						entry.SelfReportedSizeBytes += t.SizeBytes
					}
				}
			}
		}
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// RootFolders are the Radarr and Sonarr root folders, as the last file
// reconciliation found them, by path.
func (service *Service) RootFolders() []string {
	return service.RootFoldersOf("")
}

// RootFoldersOf are one Radarr's or Sonarr's root folders (all of them
// for serviceID ""), by path.
func (service *Service) RootFoldersOf(serviceID string) []string {
	service.mu.RLock()
	roots := append([]storageRoot(nil), service.storageRoots...)
	service.mu.RUnlock()
	seen := map[string]bool{}
	for _, root := range roots {
		if (root.Service.Type == "radarr" || root.Service.Type == "sonarr") && root.Purpose == "" && (serviceID == "" || root.Service.ID == serviceID) {
			seen[filepath.Clean(root.Path)] = true
		}
	}
	return sortedKeys(seen)
}

// RootFolderOf is the Radarr or Sonarr root folder holding path (a title's
// folder, or a root folder itself), "" when none does.
func (service *Service) RootFolderOf(path string) string {
	if path == "" {
		return ""
	}
	var folders []FolderUsage
	for _, root := range service.RootFolders() {
		folders = append(folders, FolderUsage{Path: root})
	}
	return folderOf(folders, path)
}
