package inventory

// A removal makes its changes to the files alone (LockFiles): two never
// run at once.

// LockFiles holds the files for a removal alone; release lets them go.
func (service *Service) LockFiles() (release func()) {
	if service == nil {
		return func() {}
	}
	service.changes.Lock()
	return service.changes.Unlock
}
