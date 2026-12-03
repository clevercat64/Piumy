//go:build windows

package main

import (
	"context"
	_ "embed"
	"log"
	"os/exec"
	"sync"
	"time"

	"fyne.io/systray"
	"golang.org/x/sys/windows/registry"

	"piumy-gateway/internal/config"
	"piumy-gateway/internal/i18n"
	"piumy-gateway/internal/state"
	"piumy-gateway/internal/store"
	"piumy-gateway/internal/version"
)

// accountLabelPollEvery is how often a named account's tray re-reads its
// WhatsApp name (S5, ct-2026-09-23-2038). A poll, not an event: the name is one
// field of state.Status, which has no change notification, and it moves once
// in an account's life. ponytail: up to 5 s between linking and the tray
// saying it — move to an event if the tray ever watches more than this field.
const accountLabelPollEvery = 5 * time.Second

// accountLabels is what the tray says for this account right now — config
// decides the format, sm holds the WhatsApp name and number it is made from —
// and the label it said while only the number was known (bare): the name
// arrives after the number, so a shortcut can still carry that one.
func accountLabels(account string, sm *state.Manager) (label, bare string) {
	snap := sm.Snapshot()
	return config.AccountLabel(account, snap.OwnName, snap.OwnJID), config.AccountLabel(account, "", snap.OwnJID)
}

// trayTitle is the tray's title and tooltip: the product name, then the
// account's label when it has one. "Piumy Gateway" is never translated and the
// label is data (see runTrayOrWait's own notes).
func trayTitle(label string) string {
	if label == "" {
		return "Piumy Gateway"
	}
	return "Piumy Gateway — " + label
}

// trayIcon is la carita Piumy (círculo verde fósforo sobre negro) en
// 16/32/48 px — generado con un programa descartable stdlib-only
// (image/png + un contenedor ICO escrito a mano) desde el logo de marca y
// committeado como asset estático; ver docs/MANUAL.md para cómo se hizo.
//
//go:embed assets/tray.ico
var trayIcon []byte

// runTrayOrWait shows a Windows system tray icon (ct-2026-07-10-2312, F3) —
// menu version (disabled) / "Abrir dashboard" / "Salir" — and blocks until
// shutdown. Three ways out, all converging on the same graceful-shutdown
// path main() already has: "Salir" calls stop() (identical to Ctrl+C);
// ctx.Done() firing externally (Ctrl+C) calls systray.Quit() so the icon
// never lingers after the rest of the process starts tearing down; and
// Windows itself (shutdown, logoff, or a taskkill without /F) sends
// WM_CLOSE/WM_ENDSESSION, which fyne.io/systray's own wndProc turns into a
// call to onExit below (ct-2026-08-07) — before this, that third path
// reached systray and stopped there, never calling stop(), so the process
// could outlive its own tray icon.
//
// fyne.io/systray is CGO-free on Windows (syscall + golang.org/x/sys/windows
// only — verified with an explicit CGO_ENABLED=0 build before adding this
// dependency; its only cgo file is systray_darwin.go, never compiled here) —
// CGO_ENABLED=0 stays intact, the project's central invariant.
//
// account is the id ("cuenta-2", "" for the default one) — what decides the
// icon's color. What the tray SAYS is label (S5, ct-2026-09-23-2038): the
// WhatsApp name once the session has one, re-read from sm every
// accountLabelPollEvery, and the shortcuts are renamed with it. st is where
// "Abrir otro Piumy" reads this account's dashboard login to hand it on.
func runTrayOrWait(ctx context.Context, stop context.CancelFunc, dashboardURL string, lang i18n.Lang, langChanged <-chan i18n.Lang, account string, st *store.Store, sm *state.Manager, pairedAtStart bool, paired func() bool) {
	systray.Run(func() {
		// T37 (ct-2026-08-08-1433, boss: "quiero que el tray diga la version
		// de piumy" — acotado después, verbatim: "en el tray en el menú, no
		// al pasar el mouse") — solo el ítem de menú. El tooltip/título
		// quedan sin tocar a propósito, no es un olvido.
		//
		// "Piumy Gateway" NO se traduce (T153 etapa 3c, ct-2026-09-16-1854):
		// es el nombre del producto, en SetTitle/SetTooltip y acá en el
		// texto del ítem de versión — nunca pasa por i18n.T, en ningún
		// idioma. El nombre de cuenta (S2, ct-2026-09-20-1134) tampoco se
		// traduce nunca — es un dato, no texto de interfaz.
		//
		// Tensión con T37, a propósito, no un olvido: T37 acotó la VERSIÓN
		// al ítem de menú porque su trabajo es informar. El nombre de
		// cuenta va en título + tooltip + ítem porque su trabajo es
		// impedir un click equivocado entre dos instancias — y el mouse
		// pasa por encima ANTES del click, así que el tooltip también
		// tiene que decirlo. No "corregir" esto para que quede igual a la
		// versión: son dos jobs distintos.
		label, bare := accountLabels(account, sm)
		startupDir, err := startupFolder()
		if err != nil {
			log.Printf("tray: carpeta Inicio de Windows: %v", err)
		}
		// T212 (ct-2026-12-03-1138): clean up Startup entries left by S5
		// for named accounts that were opened and never linked.
		canStart := account == "" || pairedAtStart
		startupNames := startupShortcutNames(account, label, bare)
		if startupDir != "" && !canStart {
			logStartupError(removeStartupShortcuts(startupDir, startupNames))
		}
		title := trayTitle(label)
		// S3 (ct-2026-09-20-1202): config.ColorForAccount is the ONE place
		// that decides what color this account gets — internal/restapi reads
		// the exact same function for the dashboard's accent, so the two
		// surfaces can never disagree. This file only paints.
		icon, err := RecolorTrayIcon(trayIcon, config.ColorForAccount(account).HueDelta)
		if err != nil {
			log.Printf("tray: recolor icon for account %q: %v — usando el ícono normal", account, err)
		}
		systray.SetIcon(icon)
		systray.SetTitle(title)
		systray.SetTooltip(title)
		mVersion := systray.AddMenuItem("Piumy Gateway "+version.Version, i18n.T(lang, "server.tray_version_tooltip"))
		mVersion.Disable()
		var mAccount *systray.MenuItem
		if account != "" {
			mAccount = systray.AddMenuItem(i18n.T(lang, "account.label", "account", label), i18n.T(lang, "account.label", "account", label))
			mAccount.Disable()
			// The WhatsApp name can already be known (status.json survives
			// restarts) while the shortcuts still carry the id.
			if label != account {
				go renameShortcutsToLabel(account, label, bare)
				if startupDir != "" && canStart {
					logStartupError(renameAccountShortcuts([]string{startupDir}, label, account, bare))
				}
			}
		}
		mOpen := systray.AddMenuItem(i18n.T(lang, "server.tray_open_dashboard"), i18n.T(lang, "server.tray_open_dashboard_tooltip"))
		// S4 (ct-2026-09-23-1908): "Abrir otro Piumy". Absent — not disabled —
		// where it can't work (see config.CanOpenAnotherAccount). anotherClicked
		// stays nil then, and a nil channel never fires inside the select below.
		var mAnother *systray.MenuItem
		var anotherClicked <-chan struct{}
		if config.CanOpenAnotherAccount() {
			mAnother = systray.AddMenuItem(i18n.T(lang, "server.tray_open_another"), i18n.T(lang, "server.tray_open_another_tooltip"))
			anotherClicked = mAnother.ClickedCh
		}
		mStartup := systray.AddMenuItemCheckbox(i18n.T(lang, "server.tray_start_with_windows"), "", startupEnabled(startupDir, startupNames))
		if !canStart || startupDir == "" {
			mStartup.Disable()
		}
		mQuit := systray.AddMenuItem(i18n.T(lang, "server.tray_quit"), i18n.T(lang, "server.tray_quit_tooltip"))

		go func() {
			curLang := lang
			// T190 (ct-2026-11-11-101756): this tick now runs ALWAYS, also
			// on the default account. It used to exist only for a named
			// account, because the label was the only thing the tray
			// watched — accountLabelPollEvery's own comment asked for this
			// to be revisited the day the tray watched more than that
			// field, and that day is today: it also refreshes the alert
			// mark. Leaving it conditional would have left the DEFAULT
			// install — the most common one — with no outage mark in the
			// tray at all, silently.
			trayTicker := time.NewTicker(accountLabelPollEvery)
			defer trayTicker.Stop()
			trayTick := trayTicker.C
			// What the tray is showing right now, so a tick that changes
			// nothing costs no Win32 calls. The icon was painted above
			// without the mark, and the tooltip from the plain title.
			alertShown := false
			shownTooltip := title
			for {
				select {
				case <-mOpen.ClickedCh:
					// Own goroutine: showDashboard can wait seconds for a cold
					// browser's window — same reason as openAnotherPiumy below.
					go showDashboard(dashboardURL, account, sm)
				case <-anotherClicked:
					// Own goroutine: it runs powershell (about a second) and must
					// not freeze this loop — Quit and language changes keep working.
					go openAnotherPiumy(st)
				case <-mStartup.ClickedCh:
					if startupDir != "" && (account == "" || paired()) {
						logStartupError(toggleStartupShortcut(startupDir, account, startupNames))
						refreshStartupCheck(mStartup, startupDir, startupNames)
					}
				case <-trayTick:
					if account != "" {
						nowPaired := paired()
						if startupDir != "" && canStart && !nowPaired {
							logStartupError(removeStartupShortcuts(startupDir, startupNames))
						}
						if newLabel, newBare := accountLabels(account, sm); newLabel != label || newBare != bare {
							previous := label
							label, bare = newLabel, newBare
							mAccount.SetTitle(i18n.T(curLang, "account.label", "account", label))
							mAccount.SetTooltip(i18n.T(curLang, "account.label", "account", label))
							go renameShortcutsToLabel(account, label, previous, bare)
							if startupDir != "" && nowPaired {
								logStartupError(renameAccountShortcuts([]string{startupDir}, label, account, previous, bare))
							}
							startupNames = startupShortcutNames(account, label, bare)
						}
						if startupDir != "" && nowPaired != canStart {
							canStart = nowPaired
							updateStartupAvailability(mStartup, account, startupNames, nowPaired)
						}
					}
					refreshStartupCheck(mStartup, startupDir, startupNames)
					// The title/tooltip are set from appearanceFor, not from
					// trayTitle directly: while WhatsApp is down the tooltip
					// also carries the motive, and the mouse hovers BEFORE
					// the click — the same reason the account name is in the
					// tooltip at all (see this function's own header).
					look := appearanceFor(sm.Snapshot(), trayTitle(label), curLang)
					if look.Tooltip != shownTooltip {
						shownTooltip = look.Tooltip
						systray.SetTitle(trayTitle(label))
						systray.SetTooltip(look.Tooltip)
					}
					if look.Alert != alertShown {
						alertShown = look.Alert
						systray.SetIcon(trayIconFor(trayIcon, account, look.Alert))
					}
				case <-mQuit.ClickedCh:
					stop()
					systray.Quit()
					return
				case newLang := <-langChanged:
					curLang = newLang
					// Measured before writing (T153 etapa 3c): AddMenuItem's
					// own doc says "can be safely invoked from different
					// goroutines" and SetTitle/SetTooltip route through the
					// identical update() path — safe to call here, off the
					// HTTP handler goroutine that sent newLang. Title only
					// actually moves on screen: read systray_windows.go's
					// addOrUpdateMenuItem — it never passes a tooltip to
					// Win32's SetMenuItemInfo, so SetTooltip on a menu item
					// is a silent no-op on THIS platform (native popup menus
					// don't support per-item tooltips at all). Called anyway
					// for when the tray ships on Linux/Mac (T113), where it
					// does render.
					mOpen.SetTitle(i18n.T(newLang, "server.tray_open_dashboard"))
					mOpen.SetTooltip(i18n.T(newLang, "server.tray_open_dashboard_tooltip"))
					if mAnother != nil {
						mAnother.SetTitle(i18n.T(newLang, "server.tray_open_another"))
						mAnother.SetTooltip(i18n.T(newLang, "server.tray_open_another_tooltip"))
					}
					mStartup.SetTitle(i18n.T(newLang, "server.tray_start_with_windows"))
					mQuit.SetTitle(i18n.T(newLang, "server.tray_quit"))
					mQuit.SetTooltip(i18n.T(newLang, "server.tray_quit_tooltip"))
					mVersion.SetTooltip(i18n.T(newLang, "server.tray_version_tooltip"))
					if mAccount != nil {
						mAccount.SetTitle(i18n.T(newLang, "account.label", "account", label))
						mAccount.SetTooltip(i18n.T(newLang, "account.label", "account", label))
					}
				case <-ctx.Done():
					stop()
					systray.Quit()
					return
				}
			}
		}()
	}, func() { stop() })
}

func logStartupError(err error) {
	if err != nil {
		log.Printf("tray: iniciar con Windows: %v", err)
	}
}

func updateStartupAvailability(item *systray.MenuItem, account string, names []string, paired bool) {
	if !paired {
		item.Disable()
		return
	}
	if dir := autostartFolder(); dir != "" {
		logStartupError(enableStartupShortcut(dir, account, names))
	}
	item.Enable()
}

func refreshStartupCheck(item *systray.MenuItem, dir string, names []string) {
	enabled := startupEnabled(dir, names)
	if enabled && !item.Checked() {
		item.Check()
	} else if !enabled && item.Checked() {
		item.Uncheck()
	}
}

// browserAppPath resolves exeName's full path via the Windows registry's App
// Paths key (T62, ct-2026-08-11-1527) — the actual source of truth for
// "where is msedge.exe", NOT the process PATH: Windows deliberately never
// puts browsers there, it registers them under
// SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\<exe>, the same key
// Explorer/"Run" itself resolves a bare exe name through. CURRENT_USER
// checked before LOCAL_MACHINE — Chrome installs per-user often enough that
// checking only LOCAL_MACHINE would miss it.
func browserAppPath(exeName string) (string, bool) {
	const appPathsKey = `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\`
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		k, err := registry.OpenKey(root, appPathsKey+exeName, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		raw, _, err := k.GetStringValue("")
		k.Close()
		if err != nil || raw == "" {
			continue
		}
		if expanded, err := registry.ExpandString(raw); err == nil {
			return expanded, true
		}
		return raw, true
	}
	return "", false
}

// showDashboardMu makes showDashboard one at a time: "is there a window?" and
// "launch one" must not interleave between a tray click and a second launch's
// request, or both would launch.
var showDashboardMu sync.Mutex

// showDashboard is the ONE door to the dashboard (T186, ct-2026-11-11-095349,
// boss: «que solo se abra 1 dashboard del mismo piumy»): if this account
// already has its window open it is restored and brought to the front, and
// only otherwise does openAppWindow launch one. Called by the tray's "Abrir
// tablero", by the startup open of a fresh named account, and by a second
// launch's request (listenShowRequests).
//
// Two titles are accepted: the account's label (what the page paints once the
// WhatsApp name is known) and its bare id (what it says before that, and for a
// few seconds after: the open window repaints on its next status poll). The
// default account has no label, both collapse into "Piumy Gateway".
//
// Blocks while a launched browser starts (windowAppearTimeout) — call it from
// its own goroutine. ponytail: if the window never matches (the default-browser
// fallback, or a title the finder can't read) it waited for nothing and the
// next call launches another, which is how it behaved before T186.
func showDashboard(url, account string, sm *state.Manager) {
	showDashboardMu.Lock()
	defer showDashboardMu.Unlock()
	label, _ := accountLabels(account, sm)
	titles := []string{trayTitle(label), trayTitle(account)}
	find := func() (topWindow, bool) { return pickAppWindow(listTopWindows(), titles...) }
	if w, ok := find(); ok {
		raiseWindow(w)
		return
	}
	openAppWindow(url)
	waitUntil(windowAppearTimeout, windowAppearEvery, func() bool { _, ok := find(); return ok })
}

// openAppWindow launches url as a chromeless "app window" — msedge first
// (ships with every modern Windows), chrome fallback, then the OS default
// browser as a last resort. Each Start() is fire-and-forget — the spawned
// browser outlives this process's own lifecycle checks, same as
// double-clicking a shortcut. It always launches: showDashboard is the caller
// that first looks for a window already open.
//
// T62 (ct-2026-08-11-1527, boss: "no me gusta que al querer verlo una
// ventana negra se abra, es como que en vez de abrir la web, usan un
// terminal para hacerlo") — this used to run exec.Command("msedge", ...)/
// ("chrome", ...) directly, which searches the process PATH. Since neither
// browser is ever on the PATH (see browserAppPath's doc), both Start() calls
// failed SILENTLY every single time, and every launch fell through to the
// third branch, which used to be `cmd /c start <url>` — a visible console
// window. The "app window" this function's own name promises had never
// opened once since it was written. Fixed at both ends: real paths from the
// registry instead of a PATH search, and a last resort that can't ever
// spawn a console — rundll32.exe (System32, which unlike browsers IS always
// on the PATH) delegates to the OS default browser via
// url.dll,FileProtocolHandler without a console window of its own.
func openAppWindow(url string) {
	for _, exe := range []string{"msedge.exe", "chrome.exe"} {
		path, ok := browserAppPath(exe)
		if !ok {
			continue
		}
		if err := exec.Command(path, "--app="+url).Start(); err == nil {
			return
		}
	}
	if err := exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start(); err != nil {
		log.Printf("tray: open dashboard: %v", err)
	}
}
