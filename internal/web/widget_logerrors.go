package web

// Widget „Fehler im Protokoll“: Anzahl und neueste Fehler der letzten 24 Stunden aus allen
// Quellen von „Server-Protokoll ansehen“ (logEntries, samt Dienste am Server). Sehen und laden
// nur wie die Seite (canViewLogs). Die Dienste fragt der Update-Agent ab, deshalb mit
// Zeitgrenze und kurzem Zwischenspeicher – die Protokolle sind für alle Berechtigten dieselben.

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/users"
	"pdh/pkg/logger"
)

const (
	permSystemLogs  = "system.logs"
	logErrorsMax    = 500 // Grenze der Zählung; darüber „mindestens“
	logErrorsShown  = 8
	logErrorsMaxAge = time.Minute
)

var logErrorsTimeout = 8 * time.Second

// logErrorsData: Inhalt der Kachel. Missing nennt, was nicht gelesen wurde – dann darf die
// Kachel nie „keine Fehler“ melden.
type logErrorsData struct {
	Count   int
	More    bool
	Rows    []listItem
	Missing []string
	URL     string
}

type logErrorsCache struct {
	mu   sync.Mutex
	at   time.Time
	data logErrorsData
}

func (h *Handler) logErrors(ctx context.Context) logErrorsData {
	c := &h.logErrCache
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.at) < logErrorsMaxAge {
		return c.data
	}
	// ohne Abbruch durch die Anfrage: das Ergebnis gilt auch für die nächste
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), logErrorsTimeout)
	defer cancel()

	ids := []string{"pdh"}
	var missing []string
	if h.driveAgentConfigured() {
		for _, s := range logSourceList[1:] {
			if s.ID == vaultLogSource && !h.vaultShown(ctx) {
				continue
			}
			if s.ID != syslogSourceID { // Geräte haben ein eigenes Widget (widget_deviceerrors.go)
				ids = append(ids, s.ID)
			}
		}
	} else {
		missing = append(missing, "Dienste am Server: Der Update-Agent ist nicht eingerichtet")
	}
	f := logger.Filter{From: time.Now().Add(-24 * time.Hour), MinLevel: "error", Limit: logErrorsMax}
	entries, _, notes, err := h.logEntries(ctx, ids, f)

	base := "/admin/server-config/logs?level=error&limit=500&range=24h"
	d := logErrorsData{Count: len(entries), More: len(entries) >= logErrorsMax, Missing: missing,
		URL: base + "&" + url.Values{"src": ids}.Encode()}
	errs, _ := splitLogNotes(notes) // nicht eingerichtete Dienste fehlen nicht
	for _, n := range errs {
		if strings.HasSuffix(n, logMoreNote) {
			d.More = true
			continue
		}
		d.Missing = append(d.Missing, n)
	}
	if err != nil {
		componentLog("system").Warn().Err(err).Msg("widget fehler im protokoll")
		d.Missing = append(d.Missing, "PDH: Protokolldatei nicht lesbar")
	}
	for _, e := range entries[:min(len(entries), logErrorsShown)] {
		row := logRow(e)
		id, from := "pdh", "PDH · "+row.Component
		for _, s := range logSourceList[1:] {
			if row.Component == s.Name {
				id, from = s.ID, s.Name
			}
		}
		title := []rune(row.Msg)
		if len(title) > 200 {
			title = append(title[:200], '…')
		}
		d.Rows = append(d.Rows, listItem{Icon: "ti-alert-circle", Title: string(title),
			Sub: joinSub(e.Time.Local().Format("02.01. 15:04"), from), URL: base + "&src=" + id})
	}
	c.at, c.data = time.Now(), d
	return d
}

func loadListLogErrors(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	u, ok := ctx.Value("user").(*users.User)
	if !ok || u == nil || u.ID != uid {
		return logErrorsData{}, nil
	}
	// leere Anfrage nur für die Rechteprüfung der Seite – es geht nichts nach außen
	if !h.canViewLogs((&http.Request{}).WithContext(ctx)) {
		return logErrorsData{}, nil
	}
	return h.logErrors(ctx), nil
}
