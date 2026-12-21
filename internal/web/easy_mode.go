package web

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	recorigin "pdh/internal/core/origin"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/tickets"
	"pdh/pkg/appsettings"
)

// „Easy to use mode“ – Meldung per QR-Code für jedermann, ohne Anmeldung.
//
//	QR an der Anlage scannen → /a/<id> leitet Nicht-Angemeldete auf /e/<id>
//	→ Seite in der Sprache des Geräts: die letzten 5 Meldungen der Anlage,
//	  Knöpfe „Störung +“ und „Ticket +“, oben „Anmelden“ (Normalmodus)
//	→ Schritte: Was ist zu melden? (Meldetext antippen oder selbst schreiben)
//	  → elektrisch/mechanisch (entfällt, wenn der Meldetext sie vorgibt)
//	  → Anlage läuft/steht → Fertig
//
// Der Meldetext wird automatisch ins Deutsche übersetzt (Copilot); in der
// Meldung steht der deutsche Text immer über dem Original. Ersteller ist der
// Systembenutzer „Service“, die meldende Person steht im Text und in der
// Historie. Abschaltbar unter Core-Einstellungen (KeyEasyMode).

// KeyEasyMode: 1 = Meldungen ohne Anmeldung per QR erlaubt (Standard), 0 = aus.
const KeyEasyMode = "easy_mode_enabled"

// easyPhotoMax: Fotos je Easy-Mode-Meldung (record_photos.go speichert sie)
const easyPhotoMax = 3

func (h *Handler) easyModeEnabled(ctx context.Context) bool {
	return h.db != nil && appsettings.GetInt(ctx, h.db, KeyEasyMode, 1) == 1
}

type easyRecent struct {
	Type, Title, When, Status, StatusClass string
}

type EasyPageData struct {
	BaseData
	AssetID, AssetName, AssetPath, TypeIcon string
	Recent                                  []easyRecent
	Texts                                   []easyTextOption // Meldetexte der Anlage (easy_texts.go)
	LoginURL                                string
	Test                                    bool // Testansicht für Admins (Knopf an der Anlage)
	CanTranslate                            bool
	Open                                    []easyOpenItem // offene Störungen/Tickets zum Kommentieren (easy_comment.go)
	CanComment                              bool           // Kommentar ohne Anmeldung möglich (Schalter an, offene Meldungen da)
	Setup                                   setupBarView   // Abschnitt „Rüsten“ (setup_easy.go)
}

// easyAsset: Name und Pfad einer aktiven Anlage ("" = unbekannt).
func (h *Handler) easyAsset(ctx context.Context, id string) (name, path, typ string) {
	_ = h.db.QueryRow(ctx, `WITH RECURSIVE up AS (
			SELECT id, parent_id, name, 0 AS d FROM infrastructure WHERE id = $1::uuid AND active AND hidden_at IS NULL
			UNION ALL SELECT i.id, i.parent_id, i.name, up.d + 1 FROM infrastructure i JOIN up ON i.id = up.parent_id)
		SELECT (SELECT name FROM up WHERE d = 0),
		       COALESCE((SELECT string_agg(name, ' › ' ORDER BY d DESC) FROM up WHERE d > 0), ''),
		       (SELECT type::text FROM infrastructure WHERE id = $1::uuid)`, id).Scan(&name, &path, &typ)
	return
}

// easyLocked: liegt die Anlage im Bau? Die Easy-Wege sind öffentlich, also gilt die leere Person
// (alles im Bau gesperrt, bei einem Fehler im Zweifel jede Anlage).
func (h *Handler) easyLocked(ctx context.Context, id string) bool {
	return h.constructionSightFor(ctx, "", "").Locked(id)
}

// easyUnavailable: neutrale Hinweisseite für eine Anlage im Bau – ohne Namen, Pfad und Vorgänge.
func (h *Handler) easyUnavailable(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	_, _ = io.WriteString(w, `<!doctype html><html lang="`+lang+`"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>PDH</title></head><body style="font-family:sans-serif;padding:2rem"><p>`+
		html.EscapeString(tr(lang, "Für diese Anlage ist die Meldung über diesen QR-Code derzeit nicht verfügbar."))+`</p></body></html>`)
}

// EasyPage: GET /e/{id} – öffentliche Meldeseite einer Anlage.
func (h *Handler) EasyPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	if !uuidInPathRe.MatchString(id) || len(id) != 36 {
		http.NotFound(w, r)
		return
	}
	login := "/login?next=" + "/a/" + id
	test := r.URL.Query().Get("test") == "1" && h.easyAdmin(r)
	if !h.easyModeEnabled(ctx) && !test {
		http.Redirect(w, r, login, http.StatusFound)
		return
	}
	if h.easyLocked(ctx, id) {
		h.easyUnavailable(w, r)
		return
	}
	name, path, typ := h.easyAsset(ctx, id)
	if name == "" {
		http.Error(w, "Zu diesem QR-Code gibt es keine Anlage (mehr).", http.StatusNotFound)
		return
	}
	d := EasyPageData{AssetID: id, AssetName: name, AssetPath: path, TypeIcon: infraTypeIcon(typ), LoginURL: login,
		CanTranslate: h.faults != nil, Test: test}
	lang := h.requestLang(r)
	d.Lang, d.Title, d.Page, d.Brand = lang, name, "easy", h.branding()
	d.Look = h.appearance(r, d.Brand)
	d.Recent = h.easyRecent(ctx, lang, h.easyOpenIDs(ctx, h.infraSubtreeIDs(ctx, id)))
	d.Texts = h.easyTextOptions(ctx, lang, h.easyTextsFor(ctx, id))
	if h.easyCommentsEnabled(ctx) {
		d.Open = h.easyOpenRecords(ctx, lang, id)
		d.CanComment = len(d.Open) > 0
	}
	d.Setup = h.setupBarFor(ctx, lang, id, "/e/"+id+"/setup", "", test, r.URL.Query().Get("setup"))
	d.Setup.Easy = true
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	t, err := h.tmpl.Clone()
	if err == nil {
		t = bindLang(t, lang)
		if _, err = t.ParseFiles("web/templates/easy.gohtml"); err == nil {
			err = t.ExecuteTemplate(w, "easy.gohtml", d)
		}
	}
	if err != nil {
		componentLog("easy").Error().Err(err).Msg("seite")
	}
}

// easyOpenIDs: die Anlagen ohne die im Bau.
func (h *Handler) easyOpenIDs(ctx context.Context, ids []string) []string {
	sight := h.constructionSightFor(ctx, "", "")
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if !sight.Locked(id) {
			out = append(out, id)
		}
	}
	return out
}

// easyRecent: die letzten 5 Störungen/Tickets der Anlage (samt Unteranlagen) –
// nur Titel, Zeitpunkt und Status, keine Namen.
func (h *Handler) easyRecent(ctx context.Context, lang string, ids []string) []easyRecent {
	// zusätzlich zur Auswahl der Anlagen (easyOpenIDs) die Bau-Sperre der leeren Person in der Abfrage
	sc := h.deptScopeFor(ctx, "", "")
	fl, fa := sightLockCond(sc, "f", 1)
	tl, ta := sightLockCond(sc, "t", 1+len(fa))
	if fl != "" {
		fl = " AND " + fl
	}
	if tl != "" {
		tl = " AND " + tl
	}
	args := append(append([]any{ids}, fa...), ta...)
	rows, err := h.db.Query(ctx, `
		SELECT 'fault', f.title, f.created_at, f.status::text FROM faults f WHERE f.infrastructure_id = ANY($1::uuid[]) AND f.archived_at IS NULL`+fl+`
		UNION ALL
		SELECT 'ticket', t.title, t.created_at, t.status::text FROM tickets t WHERE t.infrastructure_id = ANY($1::uuid[]) AND t.archived_at IS NULL`+tl+`
		ORDER BY 3 DESC LIMIT 5`, args...)
	if err != nil {
		componentLog("easy").Warn().Err(err).Msg("letzte meldungen")
		return nil
	}
	defer rows.Close()
	var out []easyRecent
	for rows.Next() {
		var e easyRecent
		var at time.Time
		if rows.Scan(&e.Type, &e.Title, &at, &e.Status) == nil {
			e.When = at.Local().Format("02.01. 15:04")
			e.StatusClass = statusClass(e.Status)
			e.Status = tr(lang, statusLabel(e.Status))
			e.Type = tr(lang, map[string]string{"fault": "Störung", "ticket": "Ticket"}[e.Type])
			out = append(out, e)
		}
	}
	return out
}

// easyAdmin: angemeldete Person mit Admin-Recht (Rollen verwalten) – darf den
// Easy-Mode über den Knopf an der Anlage testen, auch wenn er ausgeschaltet ist.
// /e/ läuft ohne authMiddleware, daher die Sitzung hier selbst prüfen.
func (h *Handler) easyAdmin(r *http.Request) bool {
	u := h.sessionUser(r)
	return u != nil && h.rbac != nil && h.rbac.HasPermissionForUser(u.ID, string(u.Role), "system.manage_roles")
}

// ── Meldung absenden ──────────────────────────────────────────

type easyReportIn struct {
	Type    string `json:"type"`    // fault | ticket
	Name    string `json:"name"`    // wer meldet – freiwillig (die Seite fragt nicht mehr danach)
	Text    string `json:"text"`    // was ist zu melden (Muttersprache); mit Meldetext freiwillig
	TextID  string `json:"text_id"` // gewählter Meldetext (easy_texts.go)
	preset  string // dessen deutscher Text (vom Server nachgeschlagen)
	Kind    string `json:"kind"`  // electrical | mechanical
	State   string `json:"state"` // running | stopped
	Website string `json:"website"`
	Test    bool   `json:"test"` // nur für Admins: Titel beginnt mit „TEST:“
}

var easyKindDE = map[string]string{"electrical": "elektrisch", "mechanical": "mechanisch"}
var easyStateDE = map[string]string{"running": "Anlage läuft", "stopped": "Anlage steht"}

// easyLimiter bremst Massen-Meldungen (öffentliches Formular).
type easyLimiter struct {
	mu        sync.Mutex
	hits      map[string][]time.Time
	maxPer    time.Duration // längstes bisher verlangtes Fenster
	lastSweep time.Time
	order     []string // Einfügereihenfolge der Schlüssel (für das Verdrängen des ältesten)
}

// easyLimitMaxKeys: Obergrenze der gemerkten Schlüssel (Schutz vor Speicherwachstum durch erfundene
// Schlüssel). Darüber wird der älteste Schlüssel verdrängt – neue Absender werden nie abgewiesen,
// nur weil jemand die Liste gefüllt hat.
const easyLimitMaxKeys = 50000

var easyLimit = &easyLimiter{hits: map[string][]time.Time{}}

// terminalLimit: eigener Zähler der angemeldeten Anlagenterminals (Schlüssel "asset:<Anlage>"),
// getrennt von den Zählern ohne Anmeldung – Fremde können ihn weder füllen noch verdrängen.
var terminalLimit = &easyLimiter{hits: map[string][]time.Time{}}

// forget vergisst einen Schlüssel (z. B. wenn der gezählte Versuch nicht gespeichert wurde).
func (l *easyLimiter) forget(key string) {
	l.mu.Lock()
	delete(l.hits, key)
	l.mu.Unlock()
}

// sweep räumt Schlüssel auf, deren letzter Treffer länger als das längste Fenster her ist (Sperre l.mu).
func (l *easyLimiter) sweep(now time.Time) {
	for k, ts := range l.hits {
		if len(ts) == 0 || now.Sub(ts[len(ts)-1]) >= l.maxPer {
			delete(l.hits, k)
		}
	}
	l.lastSweep = now
	if len(l.order) > 2*len(l.hits)+1024 { // Warteschlange von Altlasten befreien
		l.order = l.order[:0]
		for k := range l.hits {
			l.order = append(l.order, k)
		}
	}
}

// evictOldest verdrängt den ältesten Schlüssel (Sperre l.mu); amortisiert O(1) über die Einfügereihenfolge.
func (l *easyLimiter) evictOldest() {
	for len(l.order) > 0 {
		k := l.order[0]
		l.order = l.order[1:]
		if _, ok := l.hits[k]; ok {
			delete(l.hits, k)
			return
		}
	}
	// keine Reihenfolge bekannt (Schlüssel von außen eingetragen): den mit dem ältesten letzten Treffer nehmen
	var oldest string
	var at time.Time
	first := true
	for k, ts := range l.hits {
		var last time.Time
		if len(ts) > 0 {
			last = ts[len(ts)-1]
		}
		if first || last.Before(at) {
			oldest, at, first = k, last, false
		}
	}
	if !first {
		delete(l.hits, oldest)
	}
}

func (l *easyLimiter) allow(key string, max int, per time.Duration, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if per > l.maxPer {
		l.maxPer = per
	}
	if now.Sub(l.lastSweep) >= time.Minute { // nur gelegentlich: nicht bei jedem Aufruf alle Schlüssel durchlaufen
		l.sweep(now)
	}
	if _, known := l.hits[key]; !known {
		if len(l.hits) >= easyLimitMaxKeys {
			l.evictOldest()
		}
		l.order = append(l.order, key)
	}
	keep := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if now.Sub(t) < per {
			keep = append(keep, t)
		}
	}
	if len(keep) >= max {
		l.hits[key] = keep
		return false
	}
	l.hits[key] = append(keep, now)
	return true
}

// easyClient: Absender für die Bremse. Weitergereichte Adressen zählen nur, wenn
// die Anfrage vom eigenen Rechner kommt (Cloudflare-Tunnel, nginx davor) – sonst
// könnte jeder mit einem erfundenen X-Forwarded-For die Bremse umgehen. Dann gilt
// der rechteste Nicht-Loopback-Eintrag von X-Forwarded-For (den hat der nächste
// Proxy angehängt, nicht der Absender) – siehe originAddr.
func easyClient(r *http.Request) string {
	if a, _ := originAddr(r); a.IsValid() {
		return a.String()
	}
	return clientIP(r)
}

// easyValidate prüft die Eingaben (ohne Datenbank).
func easyValidate(in *easyReportIn) error {
	in.Name, in.Text = strings.TrimSpace(in.Name), strings.TrimSpace(in.Text)
	switch {
	case in.Type != "fault" && in.Type != "ticket":
		return errors.New("type")
	case utf8.RuneCountInString(in.Name) > 80:
		return errors.New("name")
	case (in.TextID == "" && utf8.RuneCountInString(in.Text) < 3) || utf8.RuneCountInString(in.Text) > 2000:
		return errors.New("text")
	case easyKindDE[in.Kind] == "":
		return errors.New("kind")
	case easyStateDE[in.State] == "":
		return errors.New("state")
	}
	return nil
}

// easyCompose: Titel und Beschreibung – deutscher Text immer über dem Original.
// Mit Meldetext steht dieser als Titel und erste Zeile, der selbst
// geschriebene Text (freiwillig) als Ergänzung darunter.
func easyCompose(in easyReportIn, german, langName string, translated bool) (title, desc string) {
	return easyComposeFrom(in, german, langName, translated, "Gemeldet per QR-Code (Easy-Mode)")
}

// easyComposeFrom: wie easyCompose, mit frei wählbarer Herkunftszeile (Easy-Modus, Terminal).
func easyComposeFrom(in easyReportIn, german, langName string, translated bool, source string) (title, desc string) {
	if german == "" {
		german = in.Text
	}
	title = strings.TrimSpace(strings.SplitN(german, "\n", 2)[0])
	if in.preset != "" {
		title = in.preset
	}
	if r := []rune(title); len(r) > 80 {
		title = strings.TrimSpace(string(r[:77])) + " …"
	}
	var b strings.Builder
	if in.preset != "" {
		b.WriteString(in.preset)
		if german != "" {
			b.WriteString("\n\n")
		}
	}
	b.WriteString(german)
	if in.Text == "" {
		// nur Meldetext, nichts selbst geschrieben
	} else if translated && strings.TrimSpace(german) != in.Text {
		label := "— Original"
		if langName != "Deutsch" {
			label += " (" + langName + ")"
		}
		b.WriteString("\n\n" + label + ":\n" + in.Text)
	} else if !translated && langName != "Deutsch" {
		b.WriteString("\n\n(Automatische Übersetzung nicht verfügbar – Text in " + langName + ")")
	}
	b.WriteString("\n\n" + source + easyFrom(in.Name, ": ") + " · " + easyKindDE[in.Kind] + " · " + easyStateDE[in.State])
	return title, b.String()
}

// easyFrom: „ von<sep>Name“ – leer, wenn kein Name mitgeschickt wurde.
func easyFrom(name, sep string) string {
	if name == "" {
		return ""
	}
	return " von" + sep + name
}

// EasyReportWeb: POST /e/{id}/report (JSON) – legt Störung oder Ticket an.
func (h *Handler) EasyReportWeb(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	fail := func(code int, msg string) { writeJSON(w, code, map[string]any{"success": false, "error": msg}) }
	if !uuidInPathRe.MatchString(id) || len(id) != 36 {
		fail(http.StatusNotFound, "not available")
		return
	}
	// nur aus der eigenen Seite (Kopfzeile setzt das Skript) – einfache Hürde gegen Fremdformulare
	if r.Header.Get("X-PDH-Easy") != "1" {
		fail(http.StatusBadRequest, "bad request")
		return
	}
	if h.easyLocked(ctx, id) { // Anlage im Bau: nicht melden (wie eine unbekannte Anlage)
		fail(http.StatusNotFound, "not available")
		return
	}
	var in easyReportIn
	// mit Fotos: Formular (data = JSON, files = Bilder), sonst reines JSON
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, easyPhotoMax*recordPhotoMaxSize+(1<<20))
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			fail(http.StatusRequestEntityTooLarge, "too large")
			return
		}
		if fs := r.MultipartForm.File["files"]; len(fs) > easyPhotoMax {
			r.MultipartForm.File["files"] = fs[:easyPhotoMax]
		}
		if err := json.Unmarshal([]byte(r.FormValue("data")), &in); err != nil {
			fail(http.StatusBadRequest, "bad request")
			return
		}
	} else if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&in); err != nil {
		fail(http.StatusBadRequest, "bad request")
		return
	}
	if in.Website != "" { // Honigtopf: Menschen sehen das Feld nicht
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
		return
	}
	in.Test = in.Test && h.easyAdmin(r)
	if !h.easyModeEnabled(ctx) && !in.Test {
		fail(http.StatusNotFound, "not available")
		return
	}
	if err := easyValidate(&in); err != nil {
		fail(http.StatusBadRequest, err.Error())
		return
	}
	now := time.Now()
	// erst prüfen, ob die Anlage existiert: erfundene Kennungen legen keinen Zähler an
	name, _, _ := h.easyAsset(ctx, id)
	if name == "" {
		fail(http.StatusNotFound, "asset")
		return
	}
	if !easyLimit.allow("ip:"+guestAddrKey(easyClient(r)), 6, 10*time.Minute, now) || !easyLimit.allow("asset:"+strings.ToLower(id), 30, time.Hour, now) {
		fail(http.StatusTooManyRequests, "too many")
		return
	}
	lang := h.requestLang(r)
	langName := "Deutsch"
	for _, l := range supportedLangs {
		if l.Code == lang {
			langName = l.Name
		}
	}
	// Meldetext: muss an dieser Anlage gelten und zur Art passen
	if in.TextID != "" {
		for _, t := range h.easyTextsFor(ctx, id) {
			if t.ID == in.TextID && t.ForType(in.Type) {
				in.preset = t.Text
			}
		}
		if in.preset == "" {
			fail(http.StatusBadRequest, "text")
			return
		}
	}
	// Übersetzen (auch bei deutscher Oberfläche – das Handy kann anders eingestellt sein als die Eingabe)
	german, translated := in.Text, false
	if h.faults != nil && in.Text != "" {
		tctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		if de, err := h.faults.Translate(tctx, in.Text); err == nil && de != "" {
			german, translated = de, true
		} else if err != nil {
			componentLog("easy").Warn().Err(err).Msg("übersetzung")
		}
		cancel()
	}
	title, desc := easyCompose(in, german, langName, translated || lang == "de")
	if in.Test {
		title = "TEST: " + title
		desc += "\n\nTestmeldung aus der Easy-Mode-Vorschau (Admin) – kann gelöscht werden."
	}
	tags := []string{easyKindDE[in.Kind], easyStateDE[in.State]}
	recID, err := h.reportCreate(ctx, in.Type, in.State, title, desc, tags, id, pdhSystemUserID, recorigin.Easy, "")
	if err != nil {
		componentLog("easy").Error().Err(err).Str("art", in.Type).Msg("meldung anlegen")
		fail(http.StatusInternalServerError, "save")
		return
	}
	photos := 0
	if r.MultipartForm != nil {
		var err error
		if photos, err = h.saveRecordPhotos(ctx, in.Type, recID, pdhSystemUserID, r); err != nil {
			componentLog("easy").Warn().Err(err).Str("id", recID).Msg("fotos")
		}
	}
	actor := in.Name
	if actor == "" {
		actor = "QR-Code (Easy-Mode)"
	}
	h.addHistory(ctx, in.Type, recID, "create", "", "", actor, "Gemeldet per QR-Code (Easy-Mode)"+easyFrom(in.Name, " ")+" – "+langName, pdhSystemUserID)
	componentLog("easy").Info().Str("art", in.Type).Str("id", recID).Str("anlage", id).Str("sprache", lang).Bool("übersetzt", translated).Int("fotos", photos).Msg("meldung")
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "title": title})
}

// EasyModeSettingsWeb: POST /core/settings/easy-mode (enabled=on) – Core-Einstellungen.
func (h *Handler) EasyModeSettingsWeb(w http.ResponseWriter, r *http.Request) {
	if !h.coreMay(r, permManageRoles) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	v, msg := "0", "Easy-Mode ausgeschaltet – QR-Codes führen wieder zur Anmeldung"
	if r.FormValue("enabled") == "on" {
		v, msg = "1", "Easy-Mode eingeschaltet – QR-Codes öffnen die Meldeseite"
	}
	if err := h.setUpdateSetting(r.Context(), KeyEasyMode, v); err != nil {
		http.Error(w, "Einstellung konnte nicht gespeichert werden", http.StatusInternalServerError)
		return
	}
	if r.FormValue("extra") == "1" { // Kommentare ohne Anmeldung und Abmeldezeit nach dem Fertigmelden (0.82.308)
		c := "0"
		if r.FormValue("comments") == "on" {
			c = "1"
		}
		if err := h.setUpdateSetting(r.Context(), KeyEasyComments, c); err != nil {
			http.Error(w, "Einstellung konnte nicht gespeichert werden", http.StatusInternalServerError)
			return
		}
		if n, err := strconv.Atoi(strings.TrimSpace(r.FormValue("jump_min"))); err == nil && n >= 1 && n <= scanJumpLogoutMax {
			if err := h.setUpdateSetting(r.Context(), KeyScanJumpLogoutMin, strconv.Itoa(n)); err != nil {
				http.Error(w, "Einstellung konnte nicht gespeichert werden", http.StatusInternalServerError)
				return
			}
		}
	}
	http.Redirect(w, r, coreSettingsBack(r, "/core/settings?abschnitt=easy&notice="+url.QueryEscape(msg)), http.StatusSeeOther)
}

// reportCreate legt Störung oder Ticket an – gemeinsam für Easy-Modus und Anlagenterminal (gleiche
// Anlage-Logik, Benachrichtigungen des Dienstes und Push-Alarm bei „Anlage steht“). by = Ersteller.
// org, orgLabel: Herkunft (recorigin.Easy bzw. recorigin.Terminal mit dem Namen des Terminals).
func (h *Handler) reportCreate(ctx context.Context, typ, state, title, desc string, tags []string, infra, by, org, orgLabel string) (string, error) {
	var recID string
	switch typ {
	case "fault":
		sev := faults.Severity("medium")
		if state == "stopped" {
			sev = "high"
		}
		f, err := h.faults.Create(ctx, &faults.CreateFaultInput{Title: title, Description: desc, Symptoms: tags, Severity: sev, InfrastructureID: &infra,
			Origin: org, OriginLabel: orgLabel}, by)
		if err != nil {
			return "", err
		}
		recID = f.ID
	default:
		prio := tickets.Priority("medium")
		if state == "stopped" {
			prio = "high"
		}
		t, err := h.tickets.Create(ctx, &tickets.CreateInput{Title: title, Description: desc, Priority: prio, InfrastructureID: &infra, Tags: tags,
			Origin: org, OriginLabel: orgLabel}, by)
		if err != nil {
			return "", err
		}
		recID = t.ID
	}
	if state == "stopped" {
		h.markPlantStopped(ctx, typ, recID, by) // Push-Alarm bis zur Annahme (push.go)
	}
	return recID, nil
}
