//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStartupShortcutsAreScopedToTheAccount(t *testing.T) {
	dir := t.TempDir()
	defaultNames := startupShortcutNames("", "", "")
	named := startupShortcutNames("cuenta-2", "Prueba: 555", "...5550")
	if defaultNames[0] != "Piumy.lnk" || named[0] != "Piumy (Prueba 555).lnk" {
		t.Fatalf("unexpected default or preferred name: %v, %v", defaultNames, named)
	}
	if startupEnabled(dir, named) {
		t.Fatal("an empty Startup folder shows the account enabled")
	}
	for _, file := range append(named, defaultNames...) {
		if err := os.WriteFile(filepath.Join(dir, file), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if !startupEnabled(dir, named) {
		t.Fatal("account shortcuts are present")
	}
	if err := toggleStartupShortcut(dir, "cuenta-2", named); err != nil {
		t.Fatal(err)
	}
	if startupEnabled(dir, named) || !startupEnabled(dir, defaultNames) {
		t.Fatal("turning off a named account must remove all its aliases and preserve the default")
	}
	if err := removeStartupShortcuts(dir, named); err != nil {
		t.Fatalf("repeating cleanup: %v", err)
	}
}

func TestNamedStartupShortcutUsesAccountLaunchSettings(t *testing.T) {
	appDir, startupDir := t.TempDir(), t.TempDir()
	exe := filepath.Join(appDir, "Piumy.exe")
	if err := os.WriteFile(exe, []byte("MZ"), 0o600); err != nil {
		t.Fatal(err)
	}
	icon, err := writeAccountIcon(appDir, "cuenta-2")
	if err != nil {
		t.Fatal(err)
	}
	names := startupShortcutNames("cuenta-2", "Prueba 555", "...5550")
	if err := writeStartupShortcut(startupDir, names[0], exe, "cuenta-2", icon); err != nil {
		t.Fatal(err)
	}
	if !startupEnabled(startupDir, names) {
		t.Fatal("named account has no Startup shortcut")
	}
	target, args, workDir, gotIcon := readShortcut(t, filepath.Join(startupDir, names[0]))
	if !strings.EqualFold(target, exe) || args != "--account cuenta-2" ||
		!strings.EqualFold(workDir, appDir) || !strings.EqualFold(gotIcon, icon+",0") {
		t.Errorf("unexpected shortcut settings: %q %q %q %q", target, args, workDir, gotIcon)
	}
}

func TestStartupFindsLegacyIDAndNumberAliases(t *testing.T) {
	for _, alias := range []string{"cuenta-2", "...5550"} {
		t.Run(alias, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, shortcutName(alias)), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			names := startupShortcutNames("cuenta-2", "Prueba 555", "...5550")
			if !startupEnabled(dir, names) {
				t.Fatal("legacy shortcut did not count as enabled")
			}
			if err := removeStartupShortcuts(dir, names); err != nil {
				t.Fatal(err)
			}
			if startupEnabled(dir, names) {
				t.Fatal("legacy shortcut survived cleanup")
			}
		})
	}
}
