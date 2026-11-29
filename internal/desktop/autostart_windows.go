package desktop

import (
	"errors"
	"fmt"
	"os"
	"unicode/utf16"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	autostartKey   = `Software\Microsoft\Windows\CurrentVersion\Run`
	autostartValue = "Build Studio"
)

// AutostartEnabled reports whether Build Studio is registered to run at login.
func (s *Service) AutostartEnabled() (bool, error) {
	if !isReleaseBuild() {
		return false, errAutostartUnavailable
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, autostartKey, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("读取开机自启设置: %w", err)
	}
	defer key.Close()
	value, _, err := key.GetStringValue(autostartValue)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("读取开机自启设置: %w", err)
	}
	return value != "", nil
}

// SetAutostart changes the login registration for the current Windows user.
func (s *Service) SetAutostart(enabled bool) error {
	if !isReleaseBuild() {
		return errAutostartUnavailable
	}
	if !enabled {
		key, err := registry.OpenKey(registry.CURRENT_USER, autostartKey, registry.SET_VALUE)
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("关闭开机自启: %w", err)
		}
		defer key.Close()
		if err := key.DeleteValue(autostartValue); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return fmt.Errorf("关闭开机自启: %w", err)
		}
		return nil
	}

	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("定位开机自启程序: %w", err)
	}
	command := windows.ComposeCommandLine([]string{exe, AutostartArgument, s.core.Root()})
	// Windows Run entries accept command lines up to 260 characters.
	if len(utf16.Encode([]rune(command))) > 260 {
		return fmt.Errorf("程序或数据目录路径过长，无法开启开机自启")
	}
	key, _, err := registry.CreateKey(registry.CURRENT_USER, autostartKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("开启开机自启: %w", err)
	}
	defer key.Close()
	if err := key.SetStringValue(autostartValue, command); err != nil {
		return fmt.Errorf("开启开机自启: %w", err)
	}
	return nil
}
