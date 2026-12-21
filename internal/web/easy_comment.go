package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/rowtag"
)

// Easy-Modus: Kommentar zu einer offenen Meldung ohne Anmeldung (Entwurf 2026-12-21-anlagen-scan-design,
// Teil A, 0.82.308).
//
//	QR-Code scannen → /e/<anlage> zeigt die offenen Störungen und Tickets der Anlage (samt Unteranlagen)
//	→ „Kommentar zu einer Meldung“: Meldung wählen, Text, freiwillig Kürzel/Name → POST /e/<anlage>/comment
//
// Der Kommentar gehört dem Gast-Konto und trägt die Herkunft guest_link (wie beim Link des Leitstands):
// er geht nie an ein Fremdsystem (Abgleich) und die Datenbank lehnt ihn an einem archivierten Vorgang ab.
// Schutz wie bei der Meldung und beim Leitstand-Link: Herkunftsprüfung und Grenze je Absender vor jeder
// Abfrage (guestWriteGate), Kopfzeile X-PDH-Easy, Honigtopf, Grenzen je Anlage, Vorgang und für alle
// Gäste zusammen, Längen, doppelter Text und die Wartungssperre. Abschaltbar unter Core-Einstellungen
// (KeyEasyComments, Vorgabe an).

// KeyEasyComments: 0 = Kommentare ohne Anmeldung aus (die Meldungen bleiben möglich), sonst an (Vorgabe).
const KeyEasyComments = "easy_comments_enabled"

const (
	easyCommentMaxLen  = feedGuestMaxLen // Zeichen des Kommentars
	easyCommentMinLen  = 3
	easyNameMaxLen     = 80
	easyNameMinLetters = 3  // wenn ein Kürzel oder Name eingegeben wird
	easyOpenMax        = 20 // offene Meldungen in der Auswahl
)

// easyCommentsEnabled: dürfen Gäste über den QR-Code kommentieren? Setzt den Easy-Modus voraus.
func (h *Handler) easyCommentsEnabled(ctx context.Context) bool {
	return h.easyModeEnabled(ctx) && strings.TrimSpace(h.getUpdateSetting(ctx, KeyEasyComments, "")) != "0"
}

// easyOpenItem: eine offene Störung oder ein offenes Ticket in der Auswahl (keine Namen von Personen).
type easyOpenItem struct {
	Kind, ID, Title, Type, Status, StatusClass, Since, Where string
}

// easyOpenKinds: Arten, zu denen Gäste kommentieren dürfen (keine Aufgaben und Wartungen).
var easyOpenKinds = []string{"fault", "ticket"}

// easyOpenRecords: offene Störungen und Tickets der Anlage samt Unteranlagen, die ein Gast sehen darf
// (Abteilungssicht und Bau-Sperre der leeren Person wie beim Leitstand-Link), neueste zuerst.
func (h *Handler) easyOpenRecords(ctx context.Context, lang, assetID string) []easyOpenItem {
	if h.db == nil {
		return nil
	}
	ids := h.easyOpenIDs(ctx, h.infraSubtreeIDs(ctx, assetID))
	sc := h.deptScopeFor(ctx, "", "")
	var out []easyOpenItem
	for _, key := range easyOpenKinds {
		k := workKinds[key]
		rows, err := h.db.Query(ctx, `SELECT r.id::text, r.title, r.status::text, r.created_at, r.infrastructure_id::text, COALESCE(i.name, '')
			FROM `+k.Table+` r LEFT JOIN infrastructure i ON i.id = r.infrastructure_id
			WHERE r.infrastructure_id = ANY($1::uuid[]) AND r.archived_at IS NULL AND r.status::text = ANY($2::text[])
			ORDER BY r.created_at DESC LIMIT 40`, ids, k.OpenStatuses)
		if err != nil {
			componentLog("easy").Warn().Err(err).Str("art", key).Msg("offene meldungen")
			continue
		}
		type cand struct {
			it    easyOpenItem
			infra string
		}
		var cands []cand
		var candIDs []string
		for rows.Next() {
			var c cand
			var at time.Time
			var status, infraName string
			if rows.Scan(&c.it.ID, &c.it.Title, &status, &at, &c.infra, &infraName) != nil {
				continue
			}
			c.it.Kind, c.it.Type = key, tr(lang, map[string]string{"fault": "Störung", "ticket": "Ticket"}[key])
			c.it.Status, c.it.StatusClass = tr(lang, statusLabel(status)), statusClass(status)
			c.it.Since = at.Local().Format("02.01. 15:04")
			if c.infra != assetID {
				c.it.Where = infraName
			}
			cands = append(cands, c)
			candIDs = append(candIDs, c.it.ID)
		}
		rows.Close()
		if len(cands) == 0 {
			continue
		}
		var sight *idSight
		if sc != nil {
			sight = h.allowedIDsFor(ctx, sc, k.Module)
		}
		var locked map[string]bool
		if constructionLockable(refAlias(k.Module)) {
			if cs := h.constructionSightFor(ctx, "", ""); cs.Active() {
				locked = h.recordsLockedMany(ctx, cs, refAlias(k.Module), candIDs)
			}
		}
		for _, c := range cands {
			if (sc != nil && !sight.OK(c.it.ID)) || locked[c.it.ID] {
				continue
			}
			out = append(out, c.it)
		}
	}
	// neueste zuerst über beide Arten; die Anzeige-Zeit ist nur Text, also nach der Reihenfolge der Abfrage
	// je Art zusammenführen (Störungen zuerst) – wichtiger ist die begrenzte Anzahl
	if len(out) > easyOpenMax {
		out = out[:easyOpenMax]
	}
	return out
}

var errEasyTarget = errors.New("target")

// easyCommentTarget prüft, ob der Gast zu diesem Vorgang kommentieren darf: Art Störung oder Ticket, der
// Vorgang liegt an der Anlage oder einer Unteranlage, ist offen und nicht archiviert, die Anlage ist nicht im
// Bau und die Abteilungssicht der leeren Person lässt ihn zu.
func (h *Handler) easyCommentTarget(ctx context.Context, assetID, kind, id string) (workKind, error) {
	var zero workKind
	if kind != "fault" && kind != "ticket" {
		return zero, errEasyTarget
	}
	k, ok := workKinds[kind]
	if !ok || !bareUUIDRe.MatchString(id) || h.db == nil {
		return zero, errEasyTarget
	}
	var infra, status string
	var archived bool
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text, ''), status::text, archived_at IS NOT NULL FROM `+k.Table+` WHERE id = $1::uuid`, id).
		Scan(&infra, &status, &archived); err != nil || archived || infra == "" || !workStatusOpen(k, status) {
		return zero, errEasyTarget
	}
	inTree := false
	for _, x := range h.easyOpenIDs(ctx, h.infraSubtreeIDs(ctx, assetID)) {
		if strings.EqualFold(x, infra) {
			inTree = true
			break
		}
	}
	if !inTree {
		return zero, errEasyTarget
	}
	if sc := h.deptScopeFor(ctx, "", ""); sc != nil && !h.allowedIDsFor(ctx, sc, k.Module).OK(id) {
		return zero, errEasyTarget
	}
	if h.recordLocked(ctx, "", "", k.Module, id) {
		return zero, errEasyTarget
	}
	return k, nil
}

// easyCommentIn: Eingaben des Kommentars.
type easyCommentIn struct {
	Kind    string `json:"kind"` // fault | ticket
	ID      string `json:"id"`
	Text    string `json:"text"`
	Name    string `json:"name"` // freiwillig: Kürzel oder Name
	Website string `json:"website"`
}

// easyLetters: Zahl der Buchstaben (Unicode) in s.
func easyLetters(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			n++
		}
	}
	return n
}

// easyNameChars: der Name ist eine Zeile aus Buchstaben, Ziffern, Leerzeichen und - . ' ’ (keine
// Umbrüche, keine Steuerzeichen).
func easyNameChars(s string) bool {
	for _, r := range s {
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == ' ' || r == '-' || r == '.' || r == '\'' || r == '’') {
			return false
		}
	}
	return true
}

// easyTextHash: kurzer Schlüssel für den Duplikatfilter (ohne Groß-/Kleinschreibung und Leerraum am Rand).
func easyTextHash(s string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(s))))
	return hex.EncodeToString(sum[:8])
}

// easyCommentValidate prüft die Eingaben (ohne Datenbank). Kürzel oder Name ist freiwillig, wenn aber
// etwas eingegeben wird, mindestens easyNameMinLetters Buchstaben.
func easyCommentValidate(in *easyCommentIn) error {
	in.Name, in.Text = strings.TrimSpace(in.Name), strings.TrimSpace(in.Text)
	in.ID = strings.ToLower(strings.TrimSpace(in.ID)) // Zähler und Schlüssel nie nach Schreibweise getrennt
	switch {
	case in.Kind != "fault" && in.Kind != "ticket":
		return errors.New("kind")
	case !bareUUIDRe.MatchString(in.ID):
		return errors.New("id")
	case utf8.RuneCountInString(in.Text) < easyCommentMinLen || utf8.RuneCountInString(in.Text) > easyCommentMaxLen:
		return errors.New("text")
	case in.Name != "" && (easyLetters(in.Name) < easyNameMinLetters || utf8.RuneCountInString(in.Name) > easyNameMaxLen || !easyNameChars(in.Name)):
		return errors.New("name")
	}
	return nil
}

// easyCommentCompose: der gespeicherte Text – deutscher Text zuerst, bei einer Übersetzung darunter das
// Original, mit dem Namen davor (wenn angegeben). Leerzeilen gibt es im Kommentar nicht (feedNormalize).
func easyCommentCompose(in easyCommentIn, german, langName string, translated bool) string {
	if german == "" {
		german = in.Text
	}
	var b strings.Builder
	if in.Name != "" {
		b.WriteString(in.Name + ": ")
	}
	b.WriteString(german)
	if translated && strings.TrimSpace(german) != in.Text {
		label := "— Original"
		if langName != "Deutsch" {
			label += " (" + langName + ")"
		}
		b.WriteString("\n" + label + ":\n" + in.Text)
	} else if !translated && langName != "Deutsch" {
		b.WriteString("\n(Automatische Übersetzung nicht verfügbar – Text in " + langName + ")")
	}
	return feedNormalize(b.String())
}

// EasyCommentWeb: POST /e/{id}/comment (JSON) – Kommentar zu einer offenen Meldung der Anlage, ohne Anmeldung.
// Davor läuft guestWriteGate (Herkunft der Anfrage, Grenze je Absender), noch vor jeder Datenbankabfrage.
func (h *Handler) EasyCommentWeb(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	asset := strings.ToLower(chi.URLParam(r, "id"))
	fail := func(code int, msg string) { writeJSON(w, code, map[string]any{"success": false, "error": msg}) }
	if !uuidInPathRe.MatchString(asset) || len(asset) != 36 {
		fail(http.StatusNotFound, "not available")
		return
	}
	if r.Header.Get("X-PDH-Easy") != "1" { // nur aus der eigenen Seite
		fail(http.StatusBadRequest, "bad request")
		return
	}
	var in easyCommentIn
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&in); err != nil {
		fail(http.StatusBadRequest, "bad request")
		return
	}
	if in.Website != "" { // Honigtopf: Menschen sehen das Feld nicht
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
		return
	}
	if h.MaintLocked() {
		fail(http.StatusServiceUnavailable, "maintenance")
		return
	}
	if !h.easyCommentsEnabled(ctx) {
		fail(http.StatusNotFound, "not available")
		return
	}
	if h.easyLocked(ctx, asset) { // Anlage im Bau: wie eine unbekannte Anlage
		fail(http.StatusNotFound, "not available")
		return
	}
	if err := easyCommentValidate(&in); err != nil {
		fail(http.StatusBadRequest, err.Error())
		return
	}
	k, err := h.easyCommentTarget(ctx, asset, in.Kind, in.ID)
	if err != nil {
		fail(http.StatusNotFound, "target")
		return
	}
	now := time.Now()
	if !easyLimit.allow("ccasset:"+asset, 20, time.Hour, now) || !easyLimit.allow("ccrec:"+in.ID, 10, time.Hour, now) {
		fail(http.StatusTooManyRequests, "too many")
		return
	}
	// gemeinsames Stundenkontingent aller Gäste: zählt erst jetzt, wo der Kommentar gültig ist
	booking, charged := guestChargeAll()
	if !charged {
		fail(http.StatusTooManyRequests, "too many")
		return
	}
	// derselbe Originaltext am selben Vorgang binnen 10 Minuten ist schon gespeichert (echte Dublette, als gespeichert
	// gemeldet), noch vor der Übersetzung; das Kontingent geht zurück. Der Zähler verdrängt bei Überlauf den ältesten
	// Eintrag und lehnt nie ab – ein Treffer heißt immer: wirklich schon gespeichert. Scheitert das Speichern
	// unten, gibt der aufgeschobene Aufruf den Eintrag wieder frei (jeder Fehlerweg und jede Panik).
	dupKey := "ccdup:" + in.ID + ":" + easyTextHash(in.Name+"|"+in.Text)
	if !easyLimit.allow(dupKey, 1, 10*time.Minute, now) {
		booking.refund()
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
		return
	}
	saved := false
	defer func() {
		if !saved {
			booking.refund()
			easyLimit.forget(dupKey) // ein späterer Versuch darf wieder durch
		}
	}()
	lang := h.requestLang(r)
	langName := "Deutsch"
	for _, l := range supportedLangs {
		if l.Code == lang {
			langName = l.Name
		}
	}
	german, translated := in.Text, false
	if h.faults != nil && lang != "de" { // deutscher Text braucht keine Übersetzung
		tctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		if de, terr := h.faults.Translate(tctx, in.Text); terr == nil && de != "" {
			german, translated = de, true
		} else if terr != nil {
			componentLog("easy").Warn().Err(terr).Msg("übersetzung")
		}
		cancel()
	}
	text := easyCommentCompose(in, german, langName, translated || lang == "de")
	wctx := rowtag.WithOrigin(ctx, feedOriginGuest) // Herkunft wandert bis in den INSERT
	if werr := h.feedInsertComment(wctx, k, in.ID, pdhGuestUserID, text); werr != nil {
		switch {
		case errors.Is(werr, errFeedArchivedNow), errors.Is(werr, errFeedClosedNow):
			fail(http.StatusConflict, "closed")
		default:
			componentLog("easy").Error().Err(werr).Str("art", in.Kind).Msg("kommentar")
			fail(http.StatusInternalServerError, "save")
		}
		return
	}
	saved = true
	componentLog("easy").Info().Str("art", in.Kind).Str("id", in.ID).Str("anlage", asset).Str("absender", easyClient(r)).Msg("kommentar ohne anmeldung")
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}
