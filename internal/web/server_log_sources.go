package web

// Quellen von „Server-Protokoll ansehen“: neben dem PDH-Protokoll die Dienste am Server (samt
// Nextcloud und den Zusatzdiensten). Deren Zeilen holt der Update-Agent beim Ansehen frisch (GET /v1/logs).

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"pdh/pkg/logger"
)

// logSourceList: feste Liste (ID wie im Update-Agenten). Die Datenbank ist nie voreingestellt.
var logSourceList = []struct{ ID, Name string }{
	{"pdh", "PDH"}, {"update-agent", "Update-Agent"}, {"nginx", "nginx"}, {"postgresql", "PostgreSQL"},
	{"cloudflared", "Cloudflare-Tunnel"}, {"tailscale", "Tailscale"}, {"wireguard", "WireGuard"},
	{"valkey", "Valkey"}, {"ha", "Ausfallschutz"}, {"nextcloud", "Nextcloud"},
	{"grafana", "Grafana"}, {"n8n", "n8n"}, {"code-server", "code-server"}, {"gitea", "Gitea"},
	{vaultLogSource, "Kennwort-Tresor"}, // nur, wenn eingerichtet (vault.go)
	{syslogSourceID, "Geräte im Netz"}, // Meldungen der Geräte (syslog_web.go) – nur neuer Rahmen
}

// logMoreNote: Hinweis „abgeschnitten“ (kein Fehlschlag – widget_logerrors.go unterscheidet das).
const logMoreNote = ": es gibt mehr Zeilen als angezeigt – Zeitraum kürzen oder suchen"

// logAbsentNote: Dienst gibt es auf diesem Server nicht – ein Hinweis, kein Fehlschlag.
const logAbsentNote = ": auf diesem Server nicht eingerichtet"

// splitLogNotes trennt Fehlendes (errs) von nicht eingerichteten Diensten (hints).
func splitLogNotes(notes []string) (errs, hints []string) {
	for _, n := range notes {
		if strings.HasSuffix(n, logAbsentNote) {
			hints = append(hints, n)
		} else {
			errs = append(errs, n)
		}
	}
	return errs, hints
}

type logSourceView struct {
	ID, Name, Reason string // Reason: warum nicht wählbar
	Checked          bool
}

func logSourceName(id string) string {
	for _, s := range logSourceList {
		if s.ID == id {
			return s.Name
		}
	}
	return id
}

// parseLogSources: gewählte Quellen (src) in der Reihenfolge der Liste; ohne gültige Wahl das PDH.
func parseLogSources(q url.Values) []string {
	var ids []string
	for _, s := range logSourceList {
		if slices.Contains(q["src"], s.ID) {
			ids = append(ids, s.ID)
		}
	}
	if len(ids) == 0 {
		return []string{"pdh"}
	}
	return ids
}

func (h *Handler) logSourceViews(selected []string) []logSourceView {
	var out []logSourceView
	for _, s := range logSourceList {
		if s.ID == vaultLogSource && !h.vaultShown(context.Background()) {
			continue
		}
		v := logSourceView{ID: s.ID, Name: s.Name, Checked: slices.Contains(selected, s.ID)}
		switch {
		case s.ID == syslogSourceID:
			if h.syslogStore() == nil {
				v.Reason, v.Checked = "Geräte-Meldungen sind auf diesem Server nicht gestartet", false
			}
		case s.ID != "pdh" && !h.driveAgentConfigured():
			v.Reason, v.Checked = "Der Update-Agent ist nicht eingerichtet", false
		}
		out = append(out, v)
	}
	return out
}

// agentLogs: Zeilen einer Quelle vom Update-Agenten.
func (h *Handler) agentLogs(ctx context.Context, id string, f logger.Filter) (entries []logger.Entry, more bool, note string) {
	if !h.driveAgentConfigured() {
		return nil, false, "Der Update-Agent ist nicht eingerichtet"
	}
	to := f.To
	if to.IsZero() {
		to = time.Now()
	}
	from := f.From
	if from.IsZero() {
		from = to.Add(-24 * time.Hour)
	}
	q := url.Values{"source": {id}, "from": {strconv.FormatInt(from.Unix(), 10)}, "to": {strconv.FormatInt(to.Unix(), 10)},
		"limit": {strconv.Itoa(f.Limit)}}
	if f.MinLevel != "" {
		q.Set("level", f.MinLevel)
	}
	if f.Text != "" {
		q.Set("q", f.Text)
	}
	if id == "nextcloud" {
		q.Set("ncdir", h.ncDir(ctx))
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.updateAgentURL+"/v1/logs?"+q.Encode(), nil)
	if err != nil {
		return nil, false, "Update-Agent nicht erreichbar"
	}
	req.Header.Set("Authorization", "Bearer "+h.updateAgentToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, false, "Update-Agent nicht erreichbar"
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, false, "Der Update-Agent ist zu alt – zuerst das PDH aktualisieren"
	}
	var d struct {
		OK      bool   `json:"ok"`
		Error   string `json:"error"`
		More    bool   `json:"more"`
		Absent  bool   `json:"absent"`
		Entries []struct {
			T     time.Time `json:"t"`
			Level string    `json:"level"`
			Msg   string    `json:"msg"`
		} `json:"entries"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&d) != nil {
		return nil, false, "Update-Agent antwortet unverständlich (" + resp.Status + ")"
	}
	name := logSourceName(id)
	for _, e := range d.Entries {
		raw, _ := json.Marshal(map[string]string{"time": e.T.Format(time.RFC3339Nano), "level": e.Level, "bereich": name, "message": e.Msg})
		entries = append(entries, logger.Entry{Time: e.T, Level: e.Level, Msg: e.Msg, Fields: map[string]interface{}{"bereich": name}, Raw: string(raw)})
	}
	switch {
	case d.Absent:
		note = strings.TrimPrefix(logAbsentNote, ": ")
	case resp.StatusCode == http.StatusBadRequest && strings.HasPrefix(d.Error, "unbekannte Quelle"):
		note = "Der Update-Agent ist zu alt – zuerst das PDH aktualisieren"
	case !d.OK:
		note = d.Error
	}
	return entries, d.More, note
}

func logNewest(e []logger.Entry, limit int) []logger.Entry {
	slices.SortStableFunc(e, func(a, b logger.Entry) int { return b.Time.Compare(a.Time) })
	if limit > 0 && len(e) > limit {
		e = e[:limit]
	}
	return e
}

// collectLogs mischt die Quellen des Agenten: neueste zuerst, höchstens f.Limit Zeilen. notes
// nennt je Quelle, was fehlt.
func (h *Handler) collectLogs(ctx context.Context, ids []string, f logger.Filter) (out []logger.Entry, notes []string) {
	type result struct {
		entries []logger.Entry
		more    bool
		note    string
	}
	res := make([]result, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		if id == "pdh" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if id == syslogSourceID { // eigene Ablage, nicht über den Update-Agenten
				res[i].entries, res[i].more, res[i].note = h.syslogLogEntries(ctx, f)
				return
			}
			res[i].entries, res[i].more, res[i].note = h.agentLogs(ctx, id, f)
		}()
	}
	wg.Wait()
	for i, id := range ids {
		if res[i].note != "" {
			notes = append(notes, logSourceName(id)+": "+res[i].note)
		}
		if res[i].more {
			notes = append(notes, logSourceName(id)+logMoreNote)
		}
		for _, e := range res[i].entries {
			if f.Match(e) {
				out = append(out, e)
			}
		}
	}
	return logNewest(out, f.Limit), notes
}

// logEntries: wie collectLogs, dazu das eigene Protokoll, wenn „PDH“ gewählt ist.
func (h *Handler) logEntries(ctx context.Context, ids []string, f logger.Filter) (out []logger.Entry, scanned int, notes []string, err error) {
	out, notes = h.collectLogs(ctx, ids, f)
	scanned = len(out)
	if slices.Contains(ids, "pdh") {
		own, n, qerr := logger.Store().Query(f)
		scanned, err = scanned+n, qerr
		out = logNewest(append(out, own...), f.Limit)
	}
	return out, scanned, notes, err
}
