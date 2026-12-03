//go:build windows

package main

import (
	"errors"
	"log"
	"os"
	"path/filepath"

	"piumy-gateway/internal/config"
)

// startupShortcutNames lists the names this account can carry in Startup
// (T212, ct-2026-12-03-1138). The preferred name comes first.
func startupShortcutNames(account, label, bare string) []string {
	if account == "" {
		return []string{installerStartupShortcut}
	}
	var names []string
	for _, candidate := range []string{label, bare, account} {
		if clean := cleanShortcutLabel(candidate); clean != "" {
			names = append(names, shortcutName(clean))
		}
	}
	return names
}

func startupEnabled(dir string, names []string) bool {
	if dir == "" {
		return false
	}
	for _, name := range names {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

// removeStartupShortcuts clears the aliases too: an old id shortcut can
// coexist with a renamed one on installations that have been updated.
func removeStartupShortcuts(dir string, names []string) error {
	var errs []error
	for _, name := range names {
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err == nil && !info.IsDir() {
			err = os.Remove(path)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func writeStartupShortcut(dir, name, exe, account, icon string) error {
	link := filepath.Join(dir, name)
	if account == "" {
		return createShortcut(link, exe, "", filepath.Dir(exe), "")
	}
	return createAccountShortcut(link, exe, account, icon)
}

func enableStartupShortcut(dir, account string, names []string) error {
	if startupEnabled(dir, names) {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	var icon string
	if account != "" {
		dataDir, err := config.DataDir()
		if err != nil {
			return err
		}
		if icon, err = writeAccountIcon(dataDir, account); err != nil {
			log.Printf("tray: ícono de %s: %v — se usa el ícono normal", account, err)
			icon = ""
		}
	}
	return writeStartupShortcut(dir, names[0], exe, account, icon)
}

func toggleStartupShortcut(dir, account string, names []string) error {
	if startupEnabled(dir, names) {
		return removeStartupShortcuts(dir, names)
	}
	return enableStartupShortcut(dir, account, names)
}
