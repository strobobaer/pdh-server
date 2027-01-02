package web

// Serverauslastung in Grafana (Stufe 3): Das mitgelieferte Dashboard „Serverauslastung“ liest über die Datenquelle
// „PDH Serverauslastung“, deren Datenbankbenutzer nur die Sichten im Schema stat_load kennt. Die Datenquelle legt das
// PDH selbst in Grafana an (wie die Datenquellen der Abteilungen): Das geht ohne Neustart von Grafana, gilt nach einem
// Update und nach einem Rollentausch im Verbund. Die Grenze (system.load_view) steht im Durchreicher (grafanaGuard).

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/grafanadb"
)

// grafanaSetupState: Stand einer Einrichtung in Grafana. Sie läuft im Hintergrund, höchstens einmal gleichzeitig – ein
// hängendes Grafana hält damit keinen anderen Aufruf auf.
type grafanaSetupState struct {
	mu      sync.Mutex
	next    time.Time     // davor wird nicht erneut eingerichtet
	running chan struct{} // laufende Einrichtung; geschlossen, wenn sie fertig ist
	ready   bool          // in diesem Lauf des PDH schon einmal gelungen
}

var grafanaLoadState grafanaSetupState

const (
	grafanaLoadRecheck = 5 * time.Minute
	grafanaLoadRetry   = time.Minute
	grafanaLoadWait    = 3 * time.Second // so lange wartet, wer die Datenquelle selbst braucht, auf die erste Einrichtung
	// grafanaWriteMax: größter Inhalt, den der Durchreicher prüft (Dashboards, Momentaufnahmen, hochgeladene Dateien).
	grafanaWriteMax = 32 << 20
	// grafanaViewerMax: dasselbe ohne Bearbeitungsrecht – dort geht nur wenig Kleines durch.
	grafanaViewerMax = 1 << 20
)

// grafanaLoadSource legt die Datenquelle an oder bringt sie auf Stand. needed: Dieser Aufruf braucht sie; er wartet kurz,
// wenn es sie noch nie gab. Ein Fehler steht nur im Protokoll: Die übrigen Dashboards laufen weiter.
func (h *Handler) grafanaLoadSource(ctx context.Context, needed bool) {
	pw := os.Getenv("PDH_GRAFANA_DB_PASSWORD")
	if pw == "" || !grafanaProxyEnabled() {
		return
	}
	grafanaLoadState.run(h, ctx, needed, "grafana: datenquelle der serverauslastung nicht eingerichtet", func(ctx context.Context) error {
		return grafanaEnsureSource(ctx, grafanaLoadDS, grafanaLoadDSName, grafanadb.LoadRole, grafanadb.LoadPassword(pw))
	})
}

// run stößt die Einrichtung an, wenn sie fällig ist. needed: Der Aufruf wartet kurz, wenn sie noch nie gelungen ist.
func (s *grafanaSetupState) run(h *Handler, ctx context.Context, needed bool, failed string, setup func(context.Context) error) {
	s.mu.Lock()
	if s.running == nil {
		if time.Now().Before(s.next) {
			s.mu.Unlock()
			return
		}
		s.running = make(chan struct{})
		go s.work(h, context.WithoutCancel(ctx), failed, setup, s.running)
	}
	done, ready := s.running, s.ready
	s.mu.Unlock()
	if !needed || ready {
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
	case <-time.After(grafanaLoadWait):
	}
}

func (s *grafanaSetupState) work(h *Handler, ctx context.Context, failed string, setup func(context.Context) error, done chan struct{}) {
	ok := false
	defer func() {
		s.mu.Lock()
		s.next = time.Now().Add(grafanaLoadRetry)
		if ok {
			s.next, s.ready = time.Now().Add(grafanaLoadRecheck), true
		}
		s.running = nil
		s.mu.Unlock()
		close(done)
	}()
	defer h.loadRecover()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := setup(ctx); err != nil {
		componentLog("grafana").Warn().Err(err).Msg(failed)
		return
	}
	ok = true
}

// grafanaNeedsLoad: Dashboard oder Abfrage der Serverauslastung.
func grafanaNeedsLoad(rawPath string, body []byte) bool {
	lp := strings.ToLower(rawPath)
	return strings.Contains(lp, grafanaLoadUID) || strings.Contains(lp, grafanaLoadDS) || bytes.Contains(body, []byte(grafanaLoadDS))
}

// grafanaBodyReader: wie der Inhalt dieses Aufrufs zum Prüfen gelesen wird; nil = gar nicht (er läuft ungelesen durch).
func grafanaBodyReader(r *http.Request, a grafanaAccess) func(*http.Request) ([]byte, bool) {
	p, seg := grafanaPathOf(r.URL.Path)
	switch {
	case grafanaQueryPath(r.Method, p):
		return grafanaReadBody
	case !grafanaWrites(r.Method):
		return nil
	case a.All() && !grafanaAlertPath(strings.ToLower(p)) && !grafanaSnapPath(seg):
		return nil // nichts ist gesperrt
	case !a.Edit:
		return func(r *http.Request) ([]byte, bool) { return grafanaReadWrite(r, grafanaViewerMax) }
	}
	return func(r *http.Request) ([]byte, bool) { return grafanaReadWrite(r, grafanaWriteMax) }
}

// grafanaReadWrite liest den Inhalt eines ändernden Aufrufs (begrenzt) und legt ihn unverändert zurück. Ein gepackter Inhalt
// wäre nicht prüfbar und wird abgelehnt.
func grafanaReadWrite(r *http.Request, limit int64) ([]byte, bool) {
	if enc := r.Header.Get("Content-Encoding"); enc != "" && !strings.EqualFold(enc, "identity") {
		return nil, false
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	_ = r.Body.Close()
	if err != nil || int64(len(b)) > limit {
		return nil, false
	}
	grafanaSetBody(r, b)
	return b, true
}

func grafanaSetBody(r *http.Request, b []byte) {
	r.Body = io.NopCloser(bytes.NewReader(b))
	r.ContentLength = int64(len(b))
	r.Header.Del("Content-Length")
}

// grafanaTooBig: Meldung, wenn der Inhalt nicht gelesen werden konnte.
func grafanaTooBig(r *http.Request, a grafanaAccess) string {
	p, _ := grafanaPathOf(r.URL.Path)
	switch {
	case grafanaQueryPath(r.Method, p):
		return "Abfrage zu groß oder nicht lesbar"
	case !a.Edit:
		return "Inhalt zu groß oder nicht lesbar (höchstens 1 MB)"
	}
	return "Inhalt zu groß oder nicht lesbar: Dashboards, Momentaufnahmen und Dateien dürfen höchstens 32 MB haben und nicht gepackt sein"
}

// grafanaHeaderDenied: Ein Import von Prometheus-Regeln nennt die Datenquelle im Kopf statt im Inhalt.
func grafanaHeaderDenied(r *http.Request, a grafanaAccess) string {
	if !grafanaWrites(r.Method) {
		return ""
	}
	p, _ := grafanaPathOf(r.URL.Path)
	for k, vals := range r.Header {
		if !strings.Contains(strings.ToLower(k), "datasource") {
			continue
		}
		for _, v := range vals {
			v = strings.TrimSpace(v)
			switch {
			case grafanaIsHidden(v):
				return grafanaWhyHidden
			case grafanaIsLoadDS(v) && (!a.Load || grafanaAlertPath(strings.ToLower(p))):
				return "Datenquelle der Serverauslastung"
			case grafanaIsPersonDS(v) && !a.Persons:
				return "personenbezogene Datenquelle"
			}
		}
	}
	return ""
}

// Prüfungen halten Inhalt und Antwort im Speicher und fragen bei Grafana zurück – beides begrenzt.
const (
	grafanaAskMax   = 100     // Rückfragen je Aufruf
	grafanaBigCheck = 1 << 20 // ab hier zählt eine Prüfung als groß
)

var (
	grafanaCheckTime = 10 * time.Second       // Gesamtfrist der Prüfung eines Aufrufs
	grafanaBigSlots  = make(chan struct{}, 4) // gleichzeitig gepufferte große Inhalte
)

type grafanaAskKey struct{}

// grafanaCheckCtx: Frist und Zahl der Rückfragen für die Prüfung eines Aufrufs.
func grafanaCheckCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	left := grafanaAskMax
	return context.WithTimeout(context.WithValue(ctx, grafanaAskKey{}, &left), grafanaCheckTime)
}

// grafanaAsk: Rückfrage bei Grafana innerhalb der Prüfung eines Aufrufs (grafanaCheckCtx).
func grafanaAsk(ctx context.Context, path string) (int, []byte, error) {
	left, _ := ctx.Value(grafanaAskKey{}).(*int)
	if left == nil || *left <= 0 {
		return 0, nil, errors.New("zu viele Rückfragen bei Grafana")
	}
	*left--
	return grafanaSetupCall(ctx, http.MethodGet, path, nil)
}

// grafanaBigSlot wartet auf einen Platz für einen großen Inhalt (size < 0: Größe unbekannt). ok = false: alle belegt.
// Freigeben darf man mehrfach.
func grafanaBigSlot(ctx context.Context, size int64) (release func(), ok bool) {
	if size >= 0 && size <= grafanaBigCheck {
		return func() {}, true
	}
	t := time.NewTimer(grafanaCheckTime)
	defer t.Stop()
	select {
	case grafanaBigSlots <- struct{}{}:
		return sync.OnceFunc(func() { <-grafanaBigSlots }), true
	case <-ctx.Done():
	case <-t.C:
	}
	return func() {}, false
}

// grafanaUsesStat: nennt die Abfrage die Datenquelle „PDH Statistik“? Nur dann braucht ein Betrachter die seiner Abteilung.
func grafanaUsesStat(body []byte) bool {
	refs, ok := grafanaDsRefs(body)
	return !ok || slices.Contains(refs.uids, grafanaStatDS)
}
