package web

// Serverauslastung in Grafana (Stufe 3): Das mitgelieferte Dashboard „Serverauslastung“ liest über die Datenquelle
// „PDH Serverauslastung“, deren Datenbankbenutzer nur die Sichten im Schema stat_load kennt. Die Datenquelle legt das
// PDH selbst in Grafana an (wie die Datenquellen der Abteilungen): Das geht ohne Neustart von Grafana, gilt nach einem
// Update und nach einem Rollentausch im Verbund. Die Grenze (system.load_view) steht im Durchreicher (grafanaGuard).

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/grafanadb"
)

var (
	grafanaLoadMu   sync.Mutex
	grafanaLoadNext time.Time // davor wird nicht erneut eingerichtet
)

const (
	grafanaLoadRecheck = 5 * time.Minute
	grafanaLoadRetry   = time.Minute
	// grafanaWriteMax: größter Inhalt eines ändernden Aufrufs, den der Durchreicher prüft.
	grafanaWriteMax = 8 << 20
)

// grafanaLoadSource legt die Datenquelle an oder bringt sie auf Stand. Ein Fehler steht nur im Protokoll: Die übrigen
// Dashboards laufen weiter.
func (h *Handler) grafanaLoadSource(ctx context.Context) {
	pw := os.Getenv("PDH_GRAFANA_DB_PASSWORD")
	if pw == "" || !grafanaProxyEnabled() {
		return
	}
	grafanaLoadMu.Lock()
	defer grafanaLoadMu.Unlock()
	if time.Now().Before(grafanaLoadNext) {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := grafanaEnsureSource(ctx, grafanaLoadDS, grafanaLoadDSName, grafanadb.LoadRole, grafanadb.LoadPassword(pw)); err != nil {
		componentLog("grafana").Warn().Err(err).Msg("grafana: datenquelle der serverauslastung nicht eingerichtet")
		grafanaLoadNext = time.Now().Add(grafanaLoadRetry)
		return
	}
	grafanaLoadNext = time.Now().Add(grafanaLoadRecheck)
}

// grafanaBodyReader: wie der Inhalt dieses Aufrufs zum Prüfen gelesen wird; nil = gar nicht.
func grafanaBodyReader(r *http.Request) func(*http.Request) ([]byte, bool) {
	p := strings.TrimPrefix(path.Clean(r.URL.Path), grafanaProxyPath)
	switch {
	case grafanaQueryPath(r.Method, p):
		return grafanaReadBody
	case grafanaWrites(r.Method):
		return grafanaReadWrite
	}
	return nil
}

// grafanaReadWrite liest den Inhalt eines ändernden Aufrufs (begrenzt) und legt ihn unverändert zurück.
func grafanaReadWrite(r *http.Request) ([]byte, bool) {
	b, err := io.ReadAll(io.LimitReader(r.Body, grafanaWriteMax+1))
	_ = r.Body.Close()
	if err != nil || len(b) > grafanaWriteMax {
		return nil, false
	}
	r.Body = io.NopCloser(bytes.NewReader(b))
	r.ContentLength = int64(len(b))
	return b, true
}

// grafanaUsesStat: nennt die Abfrage die Datenquelle „PDH Statistik“? Nur dann braucht ein Betrachter die seiner Abteilung.
func grafanaUsesStat(body []byte) bool {
	refs, ok := grafanaDsRefs(body)
	return !ok || slices.Contains(refs.uids, grafanaStatDS)
}
