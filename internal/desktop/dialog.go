package desktop

import (
	"errors"
	"strings"
)

// Wails' Windows file dialog returns an internal (unexported) cancellation
// sentinel. Normalize only native picker cancellation to an empty selection.
func dialogSelection(path string, err error) (string, error) {
	for cause := err; cause != nil; cause = errors.Unwrap(cause) {
		switch strings.ToLower(strings.TrimSpace(cause.Error())) {
		case "cancelled by user", "canceled by user":
			return "", nil
		}
	}
	return path, err
}
