package main

import (
	"os"
	"strings"
	"time"

	. "modernc.org/tk9.0"

	"gameforge/internal/brand"
)

// logMenu opens the log's right-click menu: save the log to a file, or
// clear it.
func (u *ui) logMenu(x, y int) {
	m := Menu(Tearoff(false))
	m.AddCommand(Lbl(T("log.menu_save")), Command(u.saveLog))
	m.AddCommand(Lbl(T("log.menu_clear")), Command(u.clearLog))
	Popup(m.Window, x, y, nil)
}

// saveLog asks where to save the log and writes it there as text, in the
// language it is shown in.
func (u *ui) saveLog() {
	u.flush()
	text := strings.TrimSpace(renderLog(u.logLines))
	if text == "" {
		return
	}
	name := brand.Name + " - " + time.Now().Format("2006-01-02 15-04-05") + ".txt"
	path := u.saveFile(name, []FileType{{TypeName: "Text", Extensions: []string{".txt"}}})
	if path == "" {
		return
	}
	if err := os.WriteFile(path, []byte(text+"\n"), 0o600); err != nil {
		u.logf("log.save_error", err)
	} else {
		u.logf("log.saved", path)
	}
	u.flush()
}

// clearLog empties the log, with the lines not shown yet.
func (u *ui) clearLog() {
	u.mu.Lock()
	u.pendingLog, u.logged = nil, false
	u.mu.Unlock()
	u.logLines = nil
	u.log.Clear()
}
