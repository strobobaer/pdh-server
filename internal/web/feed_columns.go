package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Lesebereich in drei Spalten (0.82.138, Entwurf 2026-12-09-lesebereich-spalten): links Infos,
// Mitte Meldungen, rechts Verlauf, je höchstens x Zeilen. Dieser Teil sammelt die kleinen,
// einzeln prüfbaren Regeln: Zeilenzahl, Rücksprung-Adresse, Gerätekonto, Ratenbegrenzung und
// das Zusammenführen der Meldungen.

// Zeilen je Spalte: Vorgabe 5, Auswahl 3, 5, 10 oder 20.
const (
	feedRowsDefault     = 5
	keyDefaultFeedRows  = "defaults.feed_rows"
	feedAllRows         = 200 // „…“ am Gerät: so viele Zeilen lädt die Spalte nach
	feedBackMax         = 2000
	feedDeviceMaxPerMin = 30
)

var feedRowsChoices = []int{3, 5, 10, 20}

// feedRowsValid: eine der erlaubten Zeilenzahlen?
func feedRowsValid(n int) bool {
	for _, c := range feedRowsChoices {
		if c == n {
			return true
		}
	}
	return false
}

// feedRowsResolve: eigene Wahl → Vorgabe der Firma → 5 (ungültige Werte zählen als nicht gesetzt).
func feedRowsResolve(own, firm int) int {
	switch {
	case feedRowsValid(own):
		return own
	case feedRowsValid(firm):
		return firm
	}
	return feedRowsDefault
}

// feedFirmRows: Vorgabe der Firma (0 = keine).
func (h *Handler) feedFirmRows(ctx context.Context) int {
	n, _ := strconv.Atoi(strings.TrimSpace(h.getUpdateSetting(ctx, keyDefaultFeedRows, "")))
	if !feedRowsValid(n) {
		return 0
	}
	return n
}

// feedRowsFor: Zeilen je Spalte für diese Anfrage. Gerätekonten und Gäste nutzen die Firmenvorgabe.
func (h *Handler) feedRowsFor(r *http.Request) int {
	ctx := r.Context()
	own := 0
	if u := getUser(r); u != nil && u.ID != "" && !u.IsSystemUser {
		own = h.ownAreaPrefs(ctx, u.ID).FeedRows
	}
	return feedRowsResolve(own, h.feedFirmRows(ctx))
}

// feedBackSafe: Rücksprung-Adresse prüfen. Erlaubt ist nur ein eigener Pfad: genau ein führendes
// „/“, kein „//“ am Anfang, kein Schema, kein Backslash, keine Steuerzeichen, höchstens 2000
// Zeichen. Alles andere ergibt "" (wird ignoriert).
func feedBackSafe(back string) string {
	if back == "" || len(back) > feedBackMax || !utf8.ValidString(back) {
		return ""
	}
	if back[0] != '/' || strings.HasPrefix(back, "//") || strings.ContainsAny(back, "\\") {
		return ""
	}
	for _, c := range back {
		if c < 0x20 || c == 0x7f {
			return ""
		}
	}
	u, err := url.Parse(back)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		return ""
	}
	return back
}

// requestBack: geprüfter Rücksprung aus ?back= (leer = keiner).
func requestBack(r *http.Request) string { return feedBackSafe(r.URL.Query().Get("back")) }

// feedLimiter: höchstens max Meldungen je Schlüssel in einem Zeitfenster (im Speicher, je Server).
type feedLimiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	hits   map[string]*feedWindow
}

type feedWindow struct {
	start time.Time
	n     int
}

func newFeedLimiter(max int, window time.Duration) *feedLimiter {
	return &feedLimiter{max: max, window: window, hits: map[string]*feedWindow{}}
}

// allow zählt einen Versuch; false = über der Grenze.
func (l *feedLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.hits) > 1000 { // alte Fenster aufräumen
		for k, w := range l.hits {
			if now.Sub(w.start) >= l.window {
				delete(l.hits, k)
			}
		}
	}
	w := l.hits[key]
	if w == nil || now.Sub(w.start) >= l.window {
		l.hits[key] = &feedWindow{start: now, n: 1}
		return true
	}
	if w.n >= l.max {
		return false
	}
	w.n++
	return true
}

// feedDeviceLimit: Gerätekonten dürfen je Gerät höchstens 30 Meldungen in der Minute eintragen.
var feedDeviceLimit = newFeedLimiter(feedDeviceMaxPerMin, time.Minute)

// feedDevice: festes Gerätekonto ohne Person (Systembenutzer von Leitstand/Anlagenterminal ohne
// Personen-Token). Wer sich am Gerät mit Karte oder Kurzsitzung ausweist, ist eine Person.
func (h *Handler) feedDevice(r *http.Request) bool {
	u := getUser(r)
	return u != nil && u.ID != "" && u.IsSystemUser && h.boardCompleteClaims(r) == nil
}

// feedReload: „…“ lädt die Spalte nach, statt die Detailseite zu öffnen (Gerätekonto oder
// Leitstand-/Terminal-Token: dort gibt es keine Navigation in die Stammdaten).
func (h *Handler) feedReload(r *http.Request) bool {
	return h.feedDevice(r) || h.boardCompleteClaims(r) != nil
}

// feedAuthorPick: Autor einer Meldung vom Gerät – die zugewiesene Person, sonst die
// verantwortliche; "" = keine geeignete Person (dann gilt das Gerätekonto). eligible nennt
// die Personen, die als Autor taugen (aktiv, kein Systembenutzer, kein Bot).
func feedAuthorPick(assigned []string, responsible string, eligible map[string]bool) string {
	for _, a := range assigned {
		if eligible[a] {
			return a
		}
	}
	if eligible[responsible] {
		return responsible
	}
	return ""
}

// feedDeviceAuthor liest Zuweisung und Verantwortlichen des Vorgangs und wählt den Autor.
func (h *Handler) feedDeviceAuthor(ctx context.Context, k workKind, id string) string {
	st, ok := scopeTables[k.Module]
	if !ok || h.db == nil {
		return ""
	}
	var assigned []string
	var responsible string
	if k.Key == "task" {
		assigned, _ = h.queryStrings(ctx, `SELECT user_id::text FROM task_assignees WHERE task_id = $1::uuid ORDER BY user_id`, id)
		_ = h.db.QueryRow(ctx, `SELECT COALESCE(responsible_to::text, '') FROM `+st.table+` WHERE id = $1::uuid`, id).Scan(&responsible)
	} else {
		var a string
		_ = h.db.QueryRow(ctx, `SELECT COALESCE(assigned_to::text, ''), COALESCE(responsible_to::text, '') FROM `+st.table+` WHERE id = $1::uuid`, id).Scan(&a, &responsible)
		if a != "" {
			assigned = []string{a}
		}
	}
	cand := append(append([]string{}, assigned...), responsible)
	eligible := map[string]bool{}
	for _, c := range cand {
		if c == "" || !bareUUIDRe.MatchString(c) {
			continue
		}
		var yes bool
		if h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1::uuid AND active AND NOT is_system_user AND NOT is_bot)`, c).Scan(&yes) == nil && yes {
			eligible[c] = true
		}
	}
	return feedAuthorPick(assigned, responsible, eligible)
}

// feedDeviceSuffix: Zusatz am Text einer Meldung vom Gerät: „ (am Gerät <Name>)“.
func feedDeviceSuffix(name string) string {
	name = strings.TrimSpace(strings.NewReplacer("\n", " ", "\r", " ").Replace(name))
	if name == "" {
		return ""
	}
	return " (am Gerät " + name + ")"
}

// feedWhen: Zeitpunkt eines Eintrags – bei Ursache/Lösung steht nur die Zeichenkette „TT.MM.JJJJ[ HH:MM]“.
func feedWhen(e feedEntry) time.Time {
	if !e.At.IsZero() {
		return e.At
	}
	for _, layout := range []string{"02.01.2006 15:04", "02.01.2006"} {
		if t, err := time.ParseInLocation(layout, e.When, time.Local); err == nil {
			return t
		}
	}
	return time.Time{}
}

// feedMerge führt Einträge mehrerer Abschnitte zu einer Liste „neueste zuerst“ zusammen und
// kürzt sie auf rows Zeilen; more sagt, ob es mehr gibt, als die Spalte zeigt (total = Gesamtzahl).
// Einträge ohne Zeit (Chat) stehen am Ende; bei gleicher Zeit bleibt die Reihenfolge der Abschnitte.
func feedMerge(rows, total int, lists ...[]feedEntry) (out []feedEntry, more bool) {
	for _, l := range lists {
		out = append(out, l...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := feedWhen(out[i]), feedWhen(out[j])
		switch {
		case a.IsZero() != b.IsZero():
			return !a.IsZero()
		default:
			return a.After(b)
		}
	})
	if rows > 0 && len(out) > rows {
		out = out[:rows]
	}
	return out, total > len(out)
}

const keyDefaultGuestFeed = "defaults.feed_guest_link"

// feedGuestLinkOn: dürfen Gäste über den Link des Leitstands Meldungen eintragen? (Vorgabe: ja)
func (h *Handler) feedGuestLinkOn(ctx context.Context) bool {
	return strings.TrimSpace(h.getUpdateSetting(ctx, keyDefaultGuestFeed, "")) != "0"
}

// setOwnFeedRows: merkt nur die Zeilenzahl (Schlüssel feedrows in users.ui_areas); 0 löscht sie.
func (h *Handler) setOwnFeedRows(ctx context.Context, uid string, n int) error {
	if !feedRowsValid(n) {
		n = 0
	}
	if h.db == nil { // nur Tests ohne Datenbank
		p := h.ownAreaPrefs(ctx, uid)
		p.FeedRows = n
		return h.setOwnAreaPrefs(ctx, uid, p)
	}
	var err error
	if n == 0 {
		_, err = h.db.Exec(ctx, `UPDATE users SET ui_areas = NULLIF(COALESCE(ui_areas, '{}'::jsonb) - 'feedrows', '{}'::jsonb) WHERE id = $1::uuid`, uid)
	} else {
		_, err = h.db.Exec(ctx, `UPDATE users SET ui_areas = jsonb_set(COALESCE(ui_areas, '{}'::jsonb), '{feedrows}', to_jsonb($2::int)) WHERE id = $1::uuid`, uid, n)
	}
	return err
}

// FeedRowsSaveWeb: POST /account/feed-rows {"rows":N} – eigene Zeilenzahl (0 = wie die Firma).
func (h *Handler) FeedRowsSaveWeb(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	if u == nil || u.ID == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"success": false, "error": "nicht angemeldet"})
		return
	}
	if u.IsSystemUser { // Gerätekonten nutzen die Firmenvorgabe
		writeJSON(w, http.StatusForbidden, map[string]any{"success": false, "error": "am Gerät gilt die Firmenvorgabe"})
		return
	}
	var req struct {
		Rows int `json:"rows"`
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<10+1))
	if err != nil || len(body) > 1<<10 || json.Unmarshal(body, &req) != nil || (req.Rows != 0 && !feedRowsValid(req.Rows)) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "ungültige Zeilenzahl"})
		return
	}
	if err := h.setOwnFeedRows(r.Context(), u.ID, req.Rows); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": "nicht gespeichert"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

// FeedFirmSaveWeb: POST /admin/gestaltung/lesebereich – Vorgabe der Firma (system.ui_defaults):
// Formularfelder rows (3, 5, 10, 20) und gastlink (Haken).
func (h *Handler) FeedFirmSaveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permUIDefaults) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	n, _ := strconv.Atoi(r.FormValue("rows"))
	if !feedRowsValid(n) {
		http.Error(w, "ungültige Zeilenzahl", http.StatusBadRequest)
		return
	}
	guest := "0"
	if r.FormValue("gastlink") == "1" {
		guest = "1"
	}
	ctx := r.Context()
	if err := h.setUpdateSetting(ctx, keyDefaultFeedRows, strconv.Itoa(n)); err != nil {
		http.Error(w, "nicht gespeichert", http.StatusInternalServerError)
		return
	}
	if err := h.setUpdateSetting(ctx, keyDefaultGuestFeed, guest); err != nil {
		http.Error(w, "nicht gespeichert", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/admin/gestaltung?saved=lesebereich#lesebereich", http.StatusSeeOther)
}
// feedGuestTag: Kennzeichen am Ende einer Meldung, die ein Gast über den Link des Leitstands
// eingetragen hat (ohne Anmeldung). Es steht im Text, damit es in Anzeige, Verlauf und Ausleitungen
// sichtbar bleibt; die Anzeige trennt es ab und zeigt es als Schild.
const feedGuestTag = " (Gast – über Link, ohne Anmeldung)"

// feedMarkGuests: Meldungen mit dem Kennzeichen markieren und den Text ohne das Kennzeichen zeigen.
func feedMarkGuests(es []feedEntry) {
	for i := range es {
		if t, ok := strings.CutSuffix(es[i].Text, feedGuestTag); ok {
			es[i].Text, es[i].Guest = t, true
		}
	}
}