package web

// Aktualisierung der Vorschriften (Wissen › Rechtsquellen, Migration 310,
// docs/superpowers/specs/2026-12-14-vorschriften-aktualisierung-design.md):
// regelmäßig prüfen, Änderung vormerken, ein Mensch bestätigt.
//
//	POST /rechtsquellen/vorschlag/{id}/uebernehmen | verwerfen   (legal.edit)
//	POST /rechtsquellen/{id}/geprueft                            von Hand geprüft (legal.edit)
//	POST /rechtsquellen/pruefung                                 automatische Prüfung an/aus (legal.admin)
//
// Automatisch abgerufen wird ausschließlich gesetze-im-internet.de: Die Adresse baut das Programm
// selbst aus dem Kürzel des Gesetzes, eine frei eingegebene Adresse wird nie aufgerufen. Andere
// Stellen (DGUV, VdS, BGN, KomNet, BAuA …) verbieten oder sperren das Auslesen und werden nur
// verlinkt. Prüffristen an Anlagen ändert dieser Lauf nie.

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

const (
	legalHostGII    = "www.gesetze-im-internet.de"
	legalUserAgent  = "PDH-Rechtsquellenpruefung" // ohne Angaben zum Betrieb
	legalTimeout    = 30 * time.Second
	legalMaxZip     = 15 << 20
	legalMaxXML     = 60 << 20
	legalMaxState   = 1000 // Zeichen
	legalRetryAfter = 23 * time.Hour
	keyLegalAuto    = "legal_auto_check" // "0" = automatische Prüfung aus
	legalRefType    = "legal_source"     // record_history
)

// legalFetchPause: Abstand zwischen zwei Abrufen beim selben Anbieter.
var legalFetchPause = 3 * time.Second

var legalSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]*$`)

// legalGIISlug: Kürzel des Gesetzes aus einer Adresse bei gesetze-im-internet.de; sonst false.
func legalGIISlug(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Host != legalHostGII && u.Host != "gesetze-im-internet.de") {
		return "", false
	}
	seg := strings.Split(u.Path, "/") // "", Kürzel, Rest
	if len(seg) < 3 || !legalSlugRe.MatchString(seg[1]) || strings.Contains(seg[1], "..") {
		return "", false
	}
	return seg[1], true
}

// legalFetchState holt die XML-Fassung eines Gesetzes und liefert dessen Standangabe.
func (h *Handler) legalFetchState(ctx context.Context, slug string) (string, error) {
	client := &http.Client{Timeout: legalTimeout, Transport: h.legalTransport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 || req.URL.Scheme != "https" || req.URL.Host != legalHostGII {
				return errors.New("Weiterleitung auf eine nicht erlaubte Adresse")
			}
			return nil
		}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+legalHostGII+"/"+slug+"/xml.zip", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", legalUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, legalMaxZip+1))
	if err != nil {
		return "", err
	}
	if len(data) > legalMaxZip {
		return "", errors.New("Datei zu groß")
	}
	return legalStateFromZip(data)
}

var legalBuildDateRe = regexp.MustCompile(` builddate="[^"]*"`)

// legalStateFromZip liest die Standangaben zum ganzen Gesetz (erster Abschnitt der XML-Datei).
// Ohne Standangabe zählt der Inhalt; das Erstellungsdatum der Datei bleibt außen vor.
func legalStateFromZip(data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("keine ZIP-Datei: %w", err)
	}
	var raw []byte
	for _, f := range zr.File {
		if !strings.HasSuffix(strings.ToLower(f.Name), ".xml") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		raw, err = io.ReadAll(io.LimitReader(rc, legalMaxXML+1))
		rc.Close()
		if err != nil {
			return "", err
		}
		if len(raw) > legalMaxXML {
			return "", errors.New("XML-Datei zu groß")
		}
		break
	}
	if len(raw) == 0 {
		return "", errors.New("keine XML-Datei enthalten")
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.Entity = xml.HTMLEntity
	root := ""
	for {
		tok, err := dec.Token()
		if err != nil {
			return "", fmt.Errorf("XML ohne Angaben zum Gesetz: %w", err)
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if root == "" {
			if root = start.Name.Local; root != "dokumente" {
				return "", errors.New("unerwartetes Dateiformat")
			}
		}
		if start.Name.Local != "metadaten" {
			continue
		}
		var meta struct {
			Angaben []struct {
				Art  string `xml:"standtyp"`
				Text string `xml:"standkommentar"`
			} `xml:"standangabe"`
		}
		if err := dec.DecodeElement(&meta, &start); err != nil {
			return "", err
		}
		var parts []string
		for _, a := range meta.Angaben {
			text := strings.Join(strings.Fields(a.Text), " ")
			// „Aufh“ kündigt die Aufhebung an. „Sonst“ nennt auch Ersetztes und Inkrafttreten; nur Änderungshinweise zählen.
			if text == "" || (a.Art != "Stand" && a.Art != "Hinweis" && a.Art != "Aufh" && !strings.Contains(text, "Änderung") && !strings.Contains(text, "geändert")) {
				continue
			}
			parts = append(parts, text)
		}
		sum := func(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:6]) }
		if len(parts) == 0 {
			return "ohne Standangabe (Inhalt " + sum(legalBuildDateRe.ReplaceAll(raw, nil)) + ")", nil
		}
		state := strings.Join(parts, "; ")
		if r := []rune(state); len(r) > legalMaxState {
			state = string(r[:legalMaxState-20]) + " … " + sum([]byte(state))
		}
		return state, nil
	}
}

// ── Stand einer Quelle ──────────────────────────────────────

// legalDue: Tag, an dem die nächste Prüfung von Hand fällig ist.
func legalDue(s legalSource) time.Time {
	base := s.CreatedAt
	if s.CheckedAt != nil {
		base = *s.CheckedAt
	} else if d, err := time.ParseInLocation("2006-01-02", s.Retrieved, workLocation); err == nil {
		base = d
	}
	y, m, d := base.In(workLocation).Date()
	return time.Date(y, m+time.Month(max(s.Months, 1)), d, 0, 0, 0, 0, workLocation)
}

// legalStatus: current, checked, never, due, failed, off, changed, replaced. „current“ nur nach
// einer gelungenen Prüfung.
func legalStatus(s legalSource, autoOn bool, now time.Time) string {
	switch {
	case s.ReplacedBy != "":
		return "replaced"
	case s.OpenProposal:
		return "changed"
	}
	if s.CheckMode == "auto" {
		switch {
		case !autoOn:
			return "off"
		case s.FailedSince != nil:
			return "failed"
		case s.CheckedAt == nil:
			return "never"
		case s.CheckedAt.AddDate(0, max(s.Months, 1), 7).Before(now):
			return "due"
		}
		return "current"
	}
	switch {
	case !legalDue(s).After(now):
		return "due"
	case s.CheckedAt == nil:
		return "never"
	}
	return "checked"
}

func legalDate(t time.Time) string { return t.In(workLocation).Format("02.01.2006") }

func legalStatusText(lang string, s legalSource) string {
	switch s.Status {
	case "replaced":
		return tr(lang, "ersetzt durch") + " " + s.ReplacedBy
	case "changed":
		return tr(lang, "Änderung gefunden")
	case "off":
		return tr(lang, "automatische Prüfung ausgeschaltet")
	case "failed":
		return tr(lang, "nicht prüfbar seit") + " " + legalDate(*s.FailedSince)
	case "never":
		return tr(lang, "noch nicht geprüft")
	case "due":
		return tr(lang, "Prüfung fällig")
	case "current":
		return tr(lang, "aktuell")
	}
	return tr(lang, "geprüft")
}

func (h *Handler) legalAutoOn(ctx context.Context) bool {
	return h.appSetting(ctx, keyLegalAuto, "1") != "0"
}

// ── Mit PDH-Updates gelieferte Vorschriften ─────────────────

func (h *Handler) legalEntries() []legalShipped {
	if h.legalShippedList != nil {
		return h.legalShippedList
	}
	return legalCatalog
}

// legalSyncShipped legt für neue, geänderte und ersetzte Vorschriften Vorschläge an. Nichts wird
// direkt übernommen; Verworfenes und Gelöschtes wird nicht erneut angeboten.
func (h *Handler) legalSyncShipped(ctx context.Context) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('pdh.legal_shipped'))`); err != nil {
		return err
	}
	for _, e := range h.legalEntries() {
		if err := legalOffer(ctx, tx, e); err != nil {
			return fmt.Errorf("%s: %w", e.Key, err)
		}
	}
	return tx.Commit(ctx)
}

func legalOffer(ctx context.Context, tx pgx.Tx, e legalShipped) error {
	var rev int
	err := tx.QueryRow(ctx, `SELECT rev FROM legal_shipped WHERE key = $1`, e.Key).Scan(&rev)
	known := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if known && rev >= e.Rev {
		return nil
	}
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	type source struct {
		id, title, citation, link, edition, mark, kind string
		own, replaced                                  bool
	}
	find := func(key string) (s source, err error) {
		err = tx.QueryRow(ctx, `SELECT id::text, title, citation, url, edition, mark, kind, hand_edited, replaced_by IS NOT NULL
			FROM legal_sources WHERE key = $1 FOR UPDATE`, key).
			Scan(&s.id, &s.title, &s.citation, &s.link, &s.edition, &s.mark, &s.kind, &s.own, &s.replaced)
		if errors.Is(err, pgx.ErrNoRows) {
			err = nil
		}
		return
	}
	insert := func(kind, sourceID, old string) error {
		if _, err := tx.Exec(ctx, `UPDATE legal_proposals SET status = 'superseded', decided_at = now()
			WHERE status = 'open' AND origin = 'update' AND (($1 <> '' AND source_id = NULLIF($1, '')::uuid) OR (source_id IS NULL AND source_key = $2))`,
			sourceID, e.Key); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO legal_proposals (source_id, source_key, kind, origin, title, old_state, new_state, link, data)
			VALUES (NULLIF($1, '')::uuid, $2, $3, 'update', $4, $5, $6, $7, $8::jsonb)`,
			sourceID, e.Key, kind, e.Title, old, e.Edition, e.URL, string(data))
		return err
	}
	s, err := find(e.Key)
	if err != nil {
		return err
	}
	switch {
	case s.id != "":
		// An von Hand geänderten Einträgen wird nur der Stand nachgeführt, also auch nur er verglichen.
		differs := s.edition != e.Edition || (!s.own && (s.title != e.Title || s.citation != e.Citation ||
			s.link != e.URL || s.mark != e.Mark || s.kind != e.Kind))
		if differs && !s.replaced {
			err = insert("change", s.id, s.edition)
		} else { // ersetzt oder gleich der Fassung: ein älterer offener Vorschlag ist überholt
			_, err = tx.Exec(ctx, `UPDATE legal_proposals SET status = 'superseded', decided_at = now()
				WHERE status = 'open' AND origin = 'update' AND source_id = $1::uuid`, s.id)
		}
	case known: // noch offenen Vorschlag durch einen neuen ersetzen; Verworfenes und Gelöschtes bleibt weg
		var sourceID, kind, old string
		// Sperren wie beim Entscheiden (erst Quelle, dann Vorschlag): Wird gerade übernommen oder
		// verworfen, liest die zweite Abfrage das Ergebnis und bietet nichts erneut an.
		if _, err = tx.Exec(ctx, `SELECT 1 FROM legal_sources WHERE id IN (SELECT source_id FROM legal_proposals
			WHERE status = 'open' AND origin = 'update' AND source_key = $1) FOR UPDATE`, e.Key); err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `SELECT COALESCE(source_id::text, ''), kind, old_state FROM legal_proposals
			WHERE status = 'open' AND origin = 'update' AND source_key = $1 FOR UPDATE`, e.Key).Scan(&sourceID, &kind, &old)
		if errors.Is(err, pgx.ErrNoRows) {
			err = nil
		} else if err == nil { // neue Kennung: eine schon geöffnete Seite bestätigt nichts Ungesehenes
			err = insert(kind, sourceID, old)
		}
	default:
		var old source
		if e.Replaces != "" {
			if old, err = find(e.Replaces); err != nil {
				return err
			}
		}
		if old.id != "" && !old.replaced {
			err = insert("replaced", old.id, old.edition)
		} else {
			err = insert("new", "", "")
		}
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO legal_shipped (key, rev) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET rev = EXCLUDED.rev, offered_at = now()`, e.Key, e.Rev)
	return err
}

// ── Prüfen ──────────────────────────────────────────────────

// legalStopped: ausgeschaltet, Spiegel oder Wartung – dann nichts abrufen und nichts festhalten.
func (h *Handler) legalStopped(ctx context.Context) bool {
	return h.Mirror().On || h.MaintLocked() || !h.legalAutoOn(ctx)
}

// runLegalChecks prüft die fälligen automatischen Quellen; je Gesetz ein Abruf.
func (h *Handler) runLegalChecks(ctx context.Context, now time.Time) error {
	rows, err := h.db.Query(ctx, `SELECT id::text, check_url, updated_at FROM legal_sources
		WHERE check_mode = 'auto' AND replaced_by IS NULL AND (tried_at IS NULL
		   OR (failed_since IS NOT NULL AND tried_at <= $1::timestamptz)
		   OR (failed_since IS NULL AND tried_at <= $2::timestamptz - make_interval(months => interval_months)))
		ORDER BY check_url, id`, now.Add(-legalRetryAfter), now)
	if err != nil {
		return err
	}
	// updated: Stand des Eintrags beim Auswählen; wurde er seither gespeichert, gilt der Abruf nicht.
	type due struct {
		id, url string
		updated time.Time
	}
	bySlug := map[string][]due{}
	var order []string
	for rows.Next() {
		var d due
		if err := rows.Scan(&d.id, &d.url, &d.updated); err != nil {
			rows.Close()
			return err
		}
		slug, _ := legalGIISlug(d.url) // "" = nicht erlaubte Adresse: kein Abruf
		if _, ok := bySlug[slug]; !ok {
			order = append(order, slug)
		}
		bySlug[slug] = append(bySlug[slug], d)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i, slug := range order {
		var state string
		fetchErr := errors.New("Adresse liegt nicht bei gesetze-im-internet.de")
		if slug != "" && i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(legalFetchPause):
			}
		}
		if h.legalStopped(ctx) {
			return nil
		}
		if slug != "" {
			state, fetchErr = h.legalFetchState(ctx, slug)
		}
		if ctx.Err() != nil {
			return ctx.Err() // abgebrochen ist nicht „nicht prüfbar“
		}
		if h.legalStopped(ctx) { // während des Abrufs abgeschaltet
			return nil
		}
		if fetchErr != nil {
			componentLog("rechtsquellen").Warn().Err(fetchErr).Str("gesetz", slug).Msg("stand nicht prüfbar")
		}
		for _, d := range bySlug[slug] {
			if err := h.legalApplyState(ctx, d.id, d.url, d.updated, state, fetchErr, now); err != nil {
				return err
			}
		}
	}
	return nil
}

// legalApplyState hält das Ergebnis eines Abrufs fest; eine Änderung wird nur vorgemerkt.
func (h *Handler) legalApplyState(ctx context.Context, id, checkURL string, updated time.Time, state string, fetchErr error, now time.Time) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var title, link, edition, seen string
	err = tx.QueryRow(ctx, `SELECT title, url, edition, seen_state FROM legal_sources
		WHERE id = $1::uuid AND check_mode = 'auto' AND check_url = $2 AND replaced_by IS NULL AND updated_at = $3 FOR UPDATE`,
		id, checkURL, updated).Scan(&title, &link, &edition, &seen)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // inzwischen geändert oder gelöscht
	}
	if err != nil {
		return err
	}
	if h.legalStopped(ctx) { // während des Wartens auf die Sperre abgeschaltet
		return nil
	}
	if fetchErr != nil {
		if _, err = tx.Exec(ctx, `UPDATE legal_sources SET tried_at = $2, failed_since = COALESCE(failed_since, $2) WHERE id = $1::uuid`, id, now); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	if seen == "" || state == edition { // erster Abruf oder schon von Hand nachgetragen
		seen = state
	}
	// Ins bestätigte Feld „Ausgabe / Stand“ schreibt der Abruf nie; die Seite zeigt sonst „Laut Quelle“.
	if _, err = tx.Exec(ctx, `UPDATE legal_sources SET tried_at = $2, checked_at = $2, failed_since = NULL,
		seen_state = $3 WHERE id = $1::uuid`, id, now, seen); err != nil {
		return err
	}
	// Ein offener Fund, den die Quelle nicht mehr zeigt, ist überholt.
	if _, err = tx.Exec(ctx, `UPDATE legal_proposals SET status = 'superseded', decided_at = $3
		WHERE source_id = $1::uuid AND origin = 'check' AND status = 'open' AND new_state <> $2`, id, state, now); err != nil {
		return err
	}
	if state != seen {
		if _, err = tx.Exec(ctx, `INSERT INTO legal_proposals (source_id, kind, origin, title, old_state, new_state, link, found_at)
			SELECT $1::uuid, 'change', 'check', $2, $3, $4, $5, $6
			 WHERE NOT EXISTS (SELECT 1 FROM legal_proposals WHERE source_id = $1::uuid AND origin = 'check' AND status = 'open')`,
			id, title, seen, state, link, now); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// ── Melden ──────────────────────────────────────────────────

// legalAdmins: wer das Recht legal.admin für alle Abteilungen hat; sonst die Administratoren.
func (h *Handler) legalAdmins(ctx context.Context) []string {
	rows, err := h.db.Query(ctx, `SELECT u.id::text FROM users u
		WHERE u.active AND NOT u.is_bot AND u.id <> $2::uuid AND (
		  EXISTS (SELECT 1 FROM user_permissions up JOIN permissions p ON p.id = up.permission_id
		          WHERE up.user_id = u.id AND p.key = $1 AND up.granted AND up.department_id IS NULL)
		  OR (EXISTS (SELECT 1 FROM roles ro JOIN role_permissions rp ON rp.role_id = ro.id JOIN permissions p ON p.id = rp.permission_id
		              WHERE ro.key = u.role AND p.key = $1 AND rp.department_id IS NULL)
		      AND NOT EXISTS (SELECT 1 FROM user_permissions up JOIN permissions p ON p.id = up.permission_id
		                      WHERE up.user_id = u.id AND p.key = $1 AND NOT up.granted)))`, permLegalAdmin, pdhSystemUserID)
	var ids []string
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		err = rows.Err()
	}
	if err != nil {
		componentLog("rechtsquellen").Error().Err(err).Msg("empfänger ermitteln")
	}
	if len(ids) == 0 {
		return h.adminIDs(ctx)
	}
	return ids
}

// legalMessages sammelt Zeilen je Empfänger und schickt eine Nachricht je Person.
type legalMessages struct {
	h      *Handler
	admins []string
	lines  map[string][]string
}

func (m *legalMessages) add(ctx context.Context, responsible, line string) {
	to := []string{responsible}
	if responsible == "" {
		if m.admins == nil {
			m.admins = m.h.legalAdmins(ctx)
		}
		to = m.admins
	}
	if m.lines == nil {
		m.lines = map[string][]string{}
	}
	for _, uid := range to {
		m.lines[uid] = append(m.lines[uid], line)
	}
}

func (m *legalMessages) send(ctx context.Context, head string) {
	base := strings.TrimRight(strings.TrimSpace(m.h.mailConfig().PublicURL), "/")
	for uid, lines := range m.lines {
		if len(lines) > 10 {
			lines = append(lines[:10:10], fmt.Sprintf("… und %d weitere", len(lines)-10))
		}
		body := head + "\n• " + strings.Join(lines, "\n• ") + "\n" + base + "/rechtsquellen"
		if m.h.legalNotifyHook != nil {
			m.h.legalNotifyHook(uid, body)
			continue
		}
		m.h.systemNotify(ctx, []string{uid}, body)
	}
}

// legalActiveResponsible: verantwortliche Person, solange ihr Konto aktiv ist.
const legalActiveResponsible = `COALESCE((SELECT u.id::text FROM users u WHERE u.id = s.responsible_id AND u.active AND NOT u.is_bot), '')`

// legalNotifyProposals meldet jeden Fund genau einmal.
func (h *Handler) legalNotifyProposals(ctx context.Context) error {
	rows, err := h.db.Query(ctx, `WITH neu AS (
			UPDATE legal_proposals SET notified_at = now() WHERE status = 'open' AND notified_at IS NULL
			RETURNING source_id, kind, title, new_state, found_at)
		SELECT neu.kind, neu.title, neu.new_state, `+legalActiveResponsible+`
		  FROM neu LEFT JOIN legal_sources s ON s.id = neu.source_id ORDER BY neu.title`)
	if err != nil {
		return err
	}
	type found struct{ kind, title, state, responsible string }
	var list []found
	for rows.Next() {
		var f found
		if err := rows.Scan(&f.kind, &f.title, &f.state, &f.responsible); err != nil {
			rows.Close()
			return err
		}
		list = append(list, f)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	msg := &legalMessages{h: h}
	for _, f := range list {
		line := f.title + " – " + map[string]string{"new": "neue Vorschrift", "replaced": "ersetzt eine alte", "change": "geändert"}[f.kind]
		if f.state != "" {
			line += " (" + f.state + ")"
		}
		msg.add(ctx, f.responsible, line)
	}
	msg.send(ctx, "📚 Rechtskataster: bitte prüfen und übernehmen oder verwerfen")
	return nil
}

// legalRemind erinnert an die Prüfung von Hand, einmal je Fälligkeit. Dazu zählen auch
// automatische Quellen, die ausgeschaltet oder seit Langem nicht prüfbar sind.
func (h *Handler) legalRemind(ctx context.Context, now time.Time, autoOn bool) error {
	rows, err := h.db.Query(ctx, `SELECT s.id::text, s.title, COALESCE(to_char(s.retrieved_on, 'YYYY-MM-DD'), ''),
			s.check_mode, s.interval_months, s.checked_at, s.created_at, s.failed_since, `+legalActiveResponsible+`
		FROM legal_sources s WHERE s.replaced_by IS NULL ORDER BY s.title`)
	if err != nil {
		return err
	}
	type item struct {
		s           legalSource
		responsible string
	}
	var list []item
	for rows.Next() {
		var i item
		if err := rows.Scan(&i.s.ID, &i.s.Title, &i.s.Retrieved, &i.s.CheckMode, &i.s.Months, &i.s.CheckedAt, &i.s.CreatedAt, &i.s.FailedSince, &i.responsible); err != nil {
			rows.Close()
			return err
		}
		list = append(list, i)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	msg := &legalMessages{h: h}
	for _, i := range list {
		due := legalDue(i.s)
		if (i.s.CheckMode == "auto" && autoOn && i.s.FailedSince == nil) || due.After(now) {
			continue
		}
		tag, err := h.db.Exec(ctx, `UPDATE legal_sources SET reminded_on = $2::date WHERE id = $1::uuid AND reminded_on IS DISTINCT FROM $2::date`,
			i.s.ID, due.Format("2006-01-02"))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			msg.add(ctx, i.responsible, i.s.Title+" (fällig seit "+legalDate(due)+")")
		}
	}
	msg.send(ctx, "📚 Rechtskataster: bitte von Hand prüfen und „Geprüft“ vermerken")
	return nil
}

// ── Lauf ────────────────────────────────────────────────────

// runLegalUpdates: ein Durchgang. Nicht am Spiegel und nicht während der Wartung.
func (h *Handler) runLegalUpdates(ctx context.Context, now time.Time) error {
	if h.db == nil || h.Mirror().On || h.maintSkip("rechtsquellen") {
		return nil
	}
	if err := h.legalSyncShipped(ctx); err != nil {
		return fmt.Errorf("mitgelieferte vorschriften: %w", err)
	}
	autoOn := h.legalAutoOn(ctx)
	if autoOn {
		if err := h.runLegalChecks(ctx, now); err != nil {
			return fmt.Errorf("prüfen: %w", err)
		}
		if h.Mirror().On || h.MaintLocked() {
			return nil
		}
	}
	if err := h.legalNotifyProposals(ctx); err != nil {
		return fmt.Errorf("melden: %w", err)
	}
	if err := h.legalRemind(ctx, now, autoOn); err != nil {
		return fmt.Errorf("erinnern: %w", err)
	}
	return nil
}

// StartLegalUpdates: erster Lauf nach 5 Minuten, dann alle 6 Stunden; was fällig ist, entscheidet der Lauf.
func (h *Handler) StartLegalUpdates(ctx context.Context) {
	if h.db == nil {
		return
	}
	go func() {
		timer := time.NewTimer(5 * time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if h.MaintLocked() {
					timer.Reset(time.Minute)
					continue
				}
				runCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
				if err := h.runLegalUpdates(runCtx, time.Now()); err != nil {
					componentLog("rechtsquellen").Error().Err(err).Msg("aktualisierung")
				}
				cancel()
				timer.Reset(6 * time.Hour)
			}
		}
	}()
}

// ── Bedienung ───────────────────────────────────────────────

// legalProposal: offener Vorschlag auf der Seite.
type legalProposal struct {
	ID, SourceID, Kind, KindLabel, Title, Old, New, Link string
	Citation, FoundText                        string
	HandEdited                                 bool
}

type legalHistoryRow struct{ At, User, Text, Old, New string }

func (h *Handler) legalProposals(ctx context.Context, lang string) ([]legalProposal, error) {
	rows, err := h.db.Query(ctx, `SELECT p.id::text, COALESCE(p.source_id::text, ''), p.kind, p.title, p.old_state, p.new_state, p.link,
			COALESCE(p.data->>'Citation', s.citation, ''), p.found_at, COALESCE(p.origin = 'update' AND p.kind = 'change' AND s.hand_edited, FALSE)
		FROM legal_proposals p LEFT JOIN legal_sources s ON s.id = p.source_id
		WHERE p.status = 'open' ORDER BY p.title, p.found_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []legalProposal
	for rows.Next() {
		var p legalProposal
		var found time.Time
		if err := rows.Scan(&p.ID, &p.SourceID, &p.Kind, &p.Title, &p.Old, &p.New, &p.Link, &p.Citation, &found, &p.HandEdited); err != nil {
			return nil, err
		}
		p.FoundText = legalDate(found)
		switch p.Kind {
		case "new":
			p.KindLabel = tr(lang, "Neue Vorschrift")
		case "replaced":
			p.KindLabel = tr(lang, "Ersetzt eine Vorschrift")
		default:
			p.KindLabel = tr(lang, "Änderung")
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// legalHistory: die letzten Einträge, mit source nur die dieser Vorschrift.
func (h *Handler) legalHistory(ctx context.Context, source string) ([]legalHistoryRow, error) {
	return h.legalHistoryOf(ctx, legalRefType, source)
}

func (h *Handler) legalHistoryOf(ctx context.Context, refType, source string) ([]legalHistoryRow, error) {
	rows, err := h.db.Query(ctx, `SELECT r.created_at, COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''),
			COALESCE(r.message, ''), COALESCE(r.old_value, ''), COALESCE(r.new_value, '')
		FROM record_history r LEFT JOIN users u ON u.id = r.created_by
		WHERE r.ref_type = $1 AND ($2 = '' OR r.ref_id::text = $2) ORDER BY r.created_at DESC LIMIT 50`, refType, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []legalHistoryRow
	for rows.Next() {
		var x legalHistoryRow
		var at time.Time
		if err := rows.Scan(&at, &x.User, &x.Text, &x.Old, &x.New); err != nil {
			return nil, err
		}
		x.At = at.In(workLocation).Format("02.01.2006 15:04")
		out = append(out, x)
	}
	return out, rows.Err()
}

// legalPeople: Auswahl „Verantwortliche Person“.
func (h *Handler) legalPeople(ctx context.Context) ([]UserOption, error) {
	rows, err := h.db.Query(ctx, `SELECT id::text, TRIM(first_name || ' ' || last_name) FROM users
		WHERE active AND NOT is_bot AND id <> $1::uuid AND id <> $2::uuid ORDER BY 2, 1`, pdhSystemUserID, pdhGuestUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserOption
	for rows.Next() {
		var u UserOption
		if err := rows.Scan(&u.ID, &u.Name); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

var errLegalDecided = uiError("Über diesen Vorschlag wurde schon entschieden. Bitte die Seite neu laden.")

// legalRebaseUpdate: Der Stand der Quelle ist bestätigt. Ein offener Vorschlag aus einem
// PDH-Update ist damit erledigt und darf ihn nicht mehr überschreiben. Bringt er mehr als den
// Stand (Titel, Fundstelle, Link …), wird er mit dem bestätigten Stand neu angeboten.
func legalRebaseUpdate(ctx context.Context, tx pgx.Tx, sourceID, state, today string) error {
	var old string
	err := tx.QueryRow(ctx, `UPDATE legal_proposals SET status = 'superseded', decided_at = now()
		WHERE source_id = $1::uuid AND origin = 'update' AND kind = 'change' AND status = 'open'
		RETURNING id::text`, sourceID).Scan(&old)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO legal_proposals (source_id, source_key, kind, origin, title, old_state, new_state, link, data, notified_at)
		SELECT p.source_id, p.source_key, p.kind, p.origin, p.title, $2, $2, p.link,
			(p.data - 'Seen') || jsonb_build_object('Edition', $2::text, 'Retrieved', $3::text), p.notified_at
		FROM legal_proposals p JOIN legal_sources s ON s.id = p.source_id
		WHERE p.id = $1::uuid AND NOT s.hand_edited AND (s.title, s.citation, s.url, s.mark, s.kind)
			IS DISTINCT FROM (p.data->>'Title', p.data->>'Citation', p.data->>'URL', p.data->>'Mark', p.data->>'Kind')`,
		old, state, today)
	return err
}

// legalDropFind: Ein Vorschlag aus dem Update ist übernommen. Ein Fund mit anderem Stand würde
// ihn wieder überschreiben: schließen und die Quelle bald neu prüfen.
func legalDropFind(ctx context.Context, tx pgx.Tx, sourceID, edition string) error {
	var other bool
	err := tx.QueryRow(ctx, `UPDATE legal_proposals SET status = 'superseded', decided_at = now()
		WHERE source_id = $1::uuid AND origin = 'check' AND status = 'open' RETURNING new_state <> $2`, sourceID, edition).Scan(&other)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil || !other {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE legal_sources SET tried_at = NULL, checked_at = NULL, failed_since = NULL WHERE id = $1::uuid`, sourceID)
	return err
}

// legalDecide übernimmt oder verwirft einen Vorschlag; beides steht im Verlauf.
func (h *Handler) legalDecide(ctx context.Context, id string, accept bool, userID string) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var sourceID, key, kind, origin, title, old, state string
	var data []byte
	// Wie der Prüflauf zuerst die Quelle sperren, dann den Vorschlag (sonst Verklemmung).
	if _, err := tx.Exec(ctx, `SELECT 1 FROM legal_sources WHERE id = (SELECT source_id FROM legal_proposals WHERE id = $1::uuid) FOR UPDATE`, id); err != nil {
		return err
	}
	err = tx.QueryRow(ctx, `SELECT COALESCE(source_id::text, ''), source_key, kind, origin, title, old_state, new_state, data
		FROM legal_proposals WHERE id = $1::uuid AND status = 'open' FOR UPDATE`, id).
		Scan(&sourceID, &key, &kind, &origin, &title, &old, &state, &data)
	if errors.Is(err, pgx.ErrNoRows) {
		return errLegalDecided
	}
	if err != nil {
		return err
	}
	var e legalShipped
	if origin == "update" {
		if err := json.Unmarshal(data, &e); err != nil {
			return err
		}
	}
	mode, months := "manual", 12
	seen := ""
	if e.Auto {
		mode, months = "auto", 1
		// Ohne Standangabe der Quelle passt der Katalogtext nie zum Abruf: Dann zählt der Inhaltsstand.
		seen = cmp.Or(e.Seen, e.Edition)
	}
	historyID := sourceID
	switch {
	case accept && origin == "check":
		today := time.Now().In(workLocation).Format("2006-01-02")
		_, err = tx.Exec(ctx, `UPDATE legal_sources SET edition = $2, seen_state = $2, retrieved_on = $3::date,
			checked_at = now(), reminded_on = NULL, updated_by = NULLIF($4, '')::uuid, updated_at = now() WHERE id = $1::uuid`,
			sourceID, state, today, userID)
		if err == nil {
			err = legalRebaseUpdate(ctx, tx, sourceID, state, today)
		}
	case accept && kind == "change":
		// Von Hand geänderte Einträge behalten Titel, Fundstelle und Link; nur der Stand kommt dazu.
		_, err = tx.Exec(ctx, `UPDATE legal_sources SET edition = $2, retrieved_on = $3::date,
			title    = CASE WHEN hand_edited THEN title ELSE $4 END,
			citation = CASE WHEN hand_edited THEN citation ELSE $5 END,
			url      = CASE WHEN hand_edited THEN url ELSE $6 END,
			check_url = CASE WHEN hand_edited OR check_mode <> 'auto' THEN check_url ELSE $6 END,
			mark     = CASE WHEN hand_edited THEN mark ELSE $7 END,
			kind     = CASE WHEN hand_edited THEN kind ELSE $8 END,
			seen_state = CASE WHEN $9 <> '' THEN $9 ELSE seen_state END,
			reminded_on = NULL, updated_by = NULLIF($10, '')::uuid, updated_at = now() WHERE id = $1::uuid`,
			sourceID, e.Edition, e.Retrieved, e.Title, e.Citation, e.URL, e.Mark, e.Kind, seen, userID)
		if err == nil {
			err = legalDropFind(ctx, tx, sourceID, cmp.Or(e.Seen, e.Edition))
		}
	case accept: // neu oder ersetzt
		checkURL := ""
		if e.Auto {
			checkURL = e.URL
		}
		var newID string
		err = tx.QueryRow(ctx, `INSERT INTO legal_sources (key, title, citation, url, edition, retrieved_on, mark, kind,
				check_mode, check_url, interval_months, seen_state, updated_by, grp, valid_from)
			VALUES ($1, $2, $3, $4, $5, NULLIF($6, '')::date, $7, $8, $9, $10, $11, $12, NULLIF($13, '')::uuid, $14, NULLIF($15, '')::date)
			ON CONFLICT (key) DO NOTHING RETURNING id::text`,
			key, e.Title, e.Citation, e.URL, e.Edition, e.Retrieved, e.Mark, e.Kind, mode, checkURL, months, seen, userID,
			legalGroupFor(key, e.Kind), legalValidFrom(key)).Scan(&newID)
		if errors.Is(err, pgx.ErrNoRows) {
			return uiError("Diese Vorschrift steht schon in der Liste. Bitte den Vorschlag verwerfen.")
		}
		if err == nil && kind == "replaced" {
			_, err = tx.Exec(ctx, `UPDATE legal_sources SET replaced_by = $2::uuid, updated_by = NULLIF($3, '')::uuid, updated_at = now() WHERE id = $1::uuid`,
				sourceID, newID, userID)
			if err == nil {
				_, err = tx.Exec(ctx, `UPDATE legal_proposals SET status = 'superseded', decided_at = now()
					WHERE source_id = $1::uuid AND status = 'open' AND id <> $2::uuid`, sourceID, id)
			}
		}
		historyID = newID
	case origin == "check": // verworfen: derselbe Fund kommt nicht wieder
		_, err = tx.Exec(ctx, `UPDATE legal_sources SET seen_state = $2 WHERE id = $1::uuid`, sourceID, state)
	}
	if err != nil {
		return err
	}
	status, verb := "rejected", "Verworfen"
	if accept {
		status, verb = "accepted", "Übernommen"
	}
	if _, err := tx.Exec(ctx, `UPDATE legal_proposals SET status = $2, decided_by = NULLIF($3, '')::uuid, decided_at = now() WHERE id = $1::uuid`,
		id, status, userID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if historyID == "" {
		historyID = id
	}
	h.addHistory(ctx, legalRefType, historyID, status, "Stand", old, state, verb+": "+title, userID)
	return nil
}

func (h *Handler) legalProposalWeb(w http.ResponseWriter, r *http.Request, accept bool) {
	lang := h.requestLang(r)
	if !h.hasPermEverywhere(r, permLegalEdit) {
		http.Error(w, tr(lang, legalNoEdit), http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	if !uuidInPathRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	if err := h.legalDecide(r.Context(), id, accept, getUser(r).ID); err != nil {
		h.renderLegalPage(w, r, legalView{sel: legalFrom(r), status: http.StatusConflict, err: tr(lang, plainErr(err))})
		return
	}
	ok := "rejected"
	if accept {
		ok = "accepted"
	}
	http.Redirect(w, r, legalBackURL(r, ok), http.StatusSeeOther)
}

// LegalProposalAcceptWeb: POST /rechtsquellen/vorschlag/{id}/uebernehmen
func (h *Handler) LegalProposalAcceptWeb(w http.ResponseWriter, r *http.Request) {
	h.legalProposalWeb(w, r, true)
}

// LegalProposalRejectWeb: POST /rechtsquellen/vorschlag/{id}/verwerfen
func (h *Handler) LegalProposalRejectWeb(w http.ResponseWriter, r *http.Request) {
	h.legalProposalWeb(w, r, false)
}

// LegalCheckedWeb: POST /rechtsquellen/{id}/geprueft – von Hand geprüft, unverändert.
func (h *Handler) LegalCheckedWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.hasPermEverywhere(r, permLegalEdit) {
		http.Error(w, tr(lang, legalNoEdit), http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	if !uuidInPathRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	var title, edition string
	err := h.db.QueryRow(r.Context(), `UPDATE legal_sources SET checked_at = now(), reminded_on = NULL WHERE id = $1::uuid RETURNING title, edition`, id).
		Scan(&title, &edition)
	if errors.Is(err, pgx.ErrNoRows) {
		err = uiError("Diesen Eintrag gibt es nicht mehr.")
	}
	if err != nil {
		h.renderLegal(w, r, nil, "", http.StatusConflict, tr(lang, plainErr(err)))
		return
	}
	h.addHistory(r.Context(), legalRefType, id, "checked", "Stand", "", edition, "Von Hand geprüft: "+title, getUser(r).ID)
	http.Redirect(w, r, legalBackURL(r, "checked"), http.StatusSeeOther)
}

// LegalAutoWeb: POST /rechtsquellen/pruefung (aktiv=1 bzw. 0)
func (h *Handler) LegalAutoWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.hasPermEverywhere(r, permLegalAdmin) {
		http.Error(w, tr(lang, "Keine Berechtigung: Die automatische Prüfung schaltet der Bereichsadministrator des Rechtskatasters."), http.StatusForbidden)
		return
	}
	value := "0"
	if r.FormValue("aktiv") == "1" {
		value = "1"
	}
	if err := h.setAppSetting(r.Context(), keyLegalAuto, value); err != nil {
		h.renderLegal(w, r, nil, "", http.StatusConflict, tr(lang, plainErr(err)))
		return
	}
	componentLog("rechtsquellen").Info().Str("wert", value).Str("user", getUser(r).ID).Msg("automatische prüfung umgestellt")
	http.Redirect(w, r, "/rechtsquellen?ok=saved", http.StatusSeeOther)
}
