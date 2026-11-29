//go:build !windows

package desktop

func (s *Service) AutostartEnabled() (bool, error) {
	return false, errAutostartUnavailable
}

func (s *Service) SetAutostart(bool) error {
	return errAutostartUnavailable
}
