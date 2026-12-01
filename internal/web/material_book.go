package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
)

// Seite „Material buchen“ (Entwurf 2026-11-30-vorlagen-buchung 4.3, 0.82.97) – der eine Weg
// zum Buchen von Material, Seitenaufbau Aktion:
//
//	GET  /inventory/book          Seite (Vorbelegung ?teil=…&loc=…&art=…&ref=kind:id&anlage=…)
//	GET  /inventory/book/part     Teil suchen oder scannen (JSON, mit Bestand je Lagerort)
//	POST /inventory/book          alle Positionen in einer Transaktion buchen (BookBatch)
//
// Arten: Entnahme (Bezug Pflicht), Zugang, Reservierung (Bezug Pflicht), Rückgabe (Zugang mit
// Bezug – auch auf Vorgänge, die in den letzten 90 Tagen abgeschlossen wurden) und Korrektur
// (gezählter Bestand, Grund Pflicht). Rechte: inventory.book, Korrektur inventory.correct – je
// Teil und je Bezug in dessen Abteilung (hasPermRec). Die alten Wege (QR-Seite
// /inventory/{id}/booking, Dialog der Ersatzteilliste, Formular im Reiter Bestand) öffnen nur
// noch diese Seite.
//
// Am Anlagenterminal (Systembenutzer, Schalter „Material buchen“): es gilt das Recht des
// Terminals, als Buchender steht die Person mit der Karte (Entscheidung des Anwenders vom
// 01.12.2026); in der Betriebsart „nur mit Karte“ geht es nur mit Karte.

const bookReturnDays = 90 // Rückgabe auf Vorgänge, die bis zu so viele Tage abgeschlossen sind

type bookArt struct {
	Key, Label, Icon, Hint string
	NeedsRef, Correct      bool
}

var bookArts = []bookArt{
	{"out", "Entnahme", "ti-upload", "Teile für einen Vorgang oder eine Anlage aus dem Lager nehmen", true, false},
	{"in", "Zugang", "ti-download", "Wareneingang an einen Lagerort", false, false},
	{"reserve", "Reservierung", "ti-bookmark", "Für einen Vorgang oder eine Anlage zurücklegen", true, false},
	{"return", "Rückgabe", "ti-arrow-back-up", "Nicht verbrauchte Teile aus einem Vorgang zurück ins Lager", true, false},
	{"correct", "Korrektur", "ti-adjustments", "Gezählten Bestand am Lagerort eintragen (mit Grund)", false, true},
}

func bookArtByKey(k string) (bookArt, bool) {
	for _, a := range bookArts {
		if a.Key == k {
			return a, true
		}
	}
	return bookArt{}, false
}

// bookMaxPositions: so viele Positionen nimmt eine Buchung höchstens an.
const bookMaxPositions = 100

// BookLoc: Bestand eines Teils an einem Lagerort.
type BookLoc struct {
	ID   string  `json:"id"`
	Path string  `json:"path"`
	Qty  float64 `json:"qty"`
}

// BookPart: Teil für die Positionsliste.
type BookPart struct {
	ID     string    `json:"id"`
	Number string    `json:"number"`
	Name   string    `json:"name"`
	Unit   string    `json:"unit"`
	Locs   []BookLoc `json:"locs"`
	Loc    string    `json:"loc,omitempty"` // vorgewählter Lagerort (Etikett)
}

// bookTerminal: Sicht am Anlagenterminal.
type bookTerminal struct {
	Name     string // Terminal
	Person   string // Person mit der Karte ("" = keine)
	NeedCard bool   // Betriebsart „nur mit Karte“ und keine Karte
	Device   bool   // Gerätesitzung (Karte pingt)
}

// MaterialBookData: Seite „Material buchen“.
type MaterialBookData struct {
	BaseData
	Arts                []bookArt
	Art                 string
	CanBook, CanCorrect bool
	CanMovements        bool
	Prefill             []BookPart
	Storages            []partnerOption // alle Lagerorte (Zugang, Rückgabe, Korrektur)
	Target              string          // record | infra
	RefValue, RefLabel  string
	Infra, InfraLabel   string
	Reference, Notes    string
	Reason, ReasonText  string
	CorrectReasons      []string
	Terminal            *bookTerminal
	Once                string
	Message, Error      string
}

// bookOnce: Einmal-Kennungen gegen doppeltes Absenden (Doppelklick, Zurück + erneut senden).
var bookOnce = struct {
	sync.Mutex
	used map[string]time.Time
}{used: map[string]time.Time{}}

func newBookOnce() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// bookOnceClaim: true beim ersten Mal; leere Kennung ist erlaubt.
func bookOnceClaim(k string) bool {
	if k == "" {
		return true
	}
	bookOnce.Lock()
	defer bookOnce.Unlock()
	now := time.Now()
	for x, t := range bookOnce.used {
		if now.Sub(t) > 2*time.Hour {
			delete(bookOnce.used, x)
		}
	}
	if _, ok := bookOnce.used[k]; ok {
		return false
	}
	bookOnce.used[k] = now
	return true
}

func bookOnceRelease(k string) {
	bookOnce.Lock()
	delete(bookOnce.used, k)
	bookOnce.Unlock()
}

// canBookMaterial: darf die Person (bzw. das Terminal) überhaupt buchen oder korrigieren?
func (h *Handler) canBookMaterial(r *http.Request) (book, correct bool) {
	return h.hasPerm(r, "inventory.book"), h.hasPerm(r, "inventory.correct")
}

// bookTerminalFor: Terminal-Sicht, wenn ein Systembenutzer bucht; ok=false = am Terminal nicht
// freigeschaltet (Schalter aus) – dann gibt es die Seite dort nicht.
func (h *Handler) bookTerminalFor(r *http.Request) (*bookTerminal, *users.User, bool) {
	u := getUser(r)
	if u == nil || !u.IsSystemUser {
		return nil, nil, true
	}
	t := &bookTerminal{Name: strings.TrimSpace(u.FirstName + " " + u.LastName), Device: h.terminalDeviceSession(r)}
	if h.db == nil {
		return nil, nil, false
	}
	// Schalter gilt für jeden Systembenutzer (Grundwert aus, fail-closed) – nicht nur für
	// erkannte Terminals mit Anlage oder Gerät.
	set, _, err := h.terminalFunctions(r.Context(), u.ID)
	if err != nil || !set["material"].Enabled {
		return nil, nil, false
	}
	var card *users.User
	if t.Device { // Karten gibt es nur in der Gerätesitzung
		if p, err := h.cardSessionPerson(r.Context(), u.ID); err == nil && p != nil {
			card = p
			t.Person = strings.TrimSpace(p.FirstName + " " + p.LastName)
		}
	}
	// „Nur mit Karte“ gilt auch bei einer Passwortsitzung des Systembenutzers (dort gibt es nie eine Karte)
	if card == nil && h.terminalVorgaengeModus(r.Context(), u.ID) != vorgModusOhneKarte {
		t.NeedCard = true
	}
	return t, card, true
}

// systemBookOK: darf ein Systembenutzer (Terminal) gerade buchen? Nur mit Schalter und – in der
// Betriebsart „nur mit Karte“ – mit Karte. Für alle anderen Personen true. Gilt für jeden Weg,
// der das Recht inventory.book nutzt (Vorgangssuche, Kanban, Teileseite), damit das Recht der
// Rolle „terminal“ (Migration 240) nicht an Schalter und Karte vorbei wirkt.
func (h *Handler) systemBookOK(r *http.Request) bool {
	term, _, ok := h.bookTerminalFor(r)
	return ok && (term == nil || !term.NeedCard)
}

// MaterialBookPage: GET /inventory/book
func (h *Handler) MaterialBookPage(w http.ResponseWriter, r *http.Request) {
	book, correct := h.canBookMaterial(r)
	if !book && !correct {
		http.Error(w, "Keine Berechtigung zum Buchen von Material.", http.StatusForbidden)
		return
	}
	term, _, ok := h.bookTerminalFor(r)
	if !ok {
		http.Error(w, "Material buchen ist an diesem Terminal nicht freigeschaltet.", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	d := MaterialBookData{
		BaseData: h.baseData(r, "inventory-book", "Material buchen", "Material"),
		CanBook:  book, CanCorrect: correct, CanMovements: h.hasPerm(r, "inventory.view"),
		Target: "record", CorrectReasons: bookingCorrectReasons, Terminal: term,
		Once: newBookOnce(), Message: q.Get("msg"), Error: q.Get("err"),
		Reference: truncateRunes(q.Get("reference"), 250), Notes: truncateRunes(q.Get("notes"), 1000),
		Reason: truncateRunes(q.Get("reason"), 200), ReasonText: truncateRunes(q.Get("reason_text"), 200),
	}
	for _, a := range bookArts {
		if (a.Correct && correct) || (!a.Correct && book) {
			d.Arts = append(d.Arts, a)
		}
	}
	d.Art = d.Arts[0].Key
	for _, a := range d.Arts {
		if a.Key == q.Get("art") {
			d.Art = a.Key
		}
	}
	d.Storages, _ = h.storagePaths(ctx)
	if ref := q.Get("ref"); ref != "" {
		if kind, rid, ok := strings.Cut(ref, ":"); ok {
			if label, err := h.bookRefLabel(ctx, kind, rid, d.Art == "return"); err == nil && h.recordInScope(ctx, h.requestScope(r), kind, rid) {
				d.RefValue, d.RefLabel = ref, label
			}
		}
	}
	if a := q.Get("anlage"); isUUIDString(a) {
		if name := h.infraPath(ctx, a); name != "" {
			d.Infra, d.InfraLabel = a, name
			if d.RefValue == "" {
				d.Target = "infra"
			}
		}
	} else if term != nil && d.RefValue == "" {
		if infra := h.terminalInfraID(r); infra != "" { // am Terminal: dessen Anlage vorbelegen
			d.Infra, d.InfraLabel, d.Target = infra, h.infraPath(ctx, infra), "infra"
		}
	}
	loc := q.Get("loc")
	for _, id := range q["teil"] {
		if len(d.Prefill) >= 20 || !isUUIDString(id) {
			continue
		}
		if p, err := h.bookPartByID(r, id); err == nil {
			if isUUIDString(loc) && len(d.Prefill) == 0 {
				p.Loc = loc
			}
			d.Prefill = append(d.Prefill, p)
		} else if d.Error == "" {
			d.Error = tr(d.Lang, "Das Ersatzteil gibt es nicht, oder für seine Abteilung fehlt das Recht zum Buchen.")
		}
	}
	h.render(w, "inventory_book", d)
}

// bookPartVisible: SQL-Bedingung „Teil in den Abteilungen des Rechts“ ($p = Abteilungen, NULL =
// überall). Teile ohne Anlage oder ohne Abteilung gelten für alle mit dem Recht (wie
// HasPermissionInDepartment).
func bookPartVisible(alias string, p int) string {
	return fmt.Sprintf(`($%[2]d::text[] IS NULL OR %[1]s.infrastructure_id IS NULL
		OR NOT EXISTS (SELECT 1 FROM infrastructure_department idp WHERE idp.infrastructure_id = %[1]s.infrastructure_id)
		OR EXISTS (SELECT 1 FROM infrastructure_department idp WHERE idp.infrastructure_id = %[1]s.infrastructure_id AND idp.department_id::text = ANY($%[2]d::text[])))`, alias, p)
}

// bookScope: Abteilungen, in denen gebucht oder korrigiert werden darf; nil = überall, leer = keine.
func (h *Handler) bookScope(r *http.Request) ([]string, error) {
	all, deps, ok, err := h.refPermScope(r, "inventory.book", "inventory.correct")
	if err != nil {
		return []string{}, err
	}
	if !ok {
		return []string{}, nil
	}
	if all {
		return nil, nil
	}
	return deps, nil
}

// bookPartByID: Teil mit Bestand je Lagerort (nur in den Abteilungen des Rechts).
func (h *Handler) bookPartByID(r *http.Request, id string) (BookPart, error) {
	parts, err := h.bookFindParts(r, "", id)
	if err != nil {
		return BookPart{}, err
	}
	if len(parts) == 0 {
		return BookPart{}, errors.New("Ersatzteil nicht gefunden")
	}
	return parts[0], nil
}

// bookFindParts: Teile nach Suche (Nummer, Name, EAN, Herstellernummer) oder Kennung.
func (h *Handler) bookFindParts(r *http.Request, q, id string) ([]BookPart, error) {
	ctx := r.Context()
	deps, err := h.bookScope(r)
	if err != nil {
		return nil, err
	}
	var cond string
	args := []any{deps}
	if id != "" {
		args = append(args, id)
		cond = "sp.id = $2::uuid"
	} else {
		args = append(args, q, "%"+escapeLike(q)+"%")
		cond = `(lower(sp.part_number) = lower($2) OR COALESCE(sp.ean, '') = $2
			OR sp.part_number ILIKE $3 OR sp.name ILIKE $3 OR COALESCE(sp.manufacturer_part, '') ILIKE $3)`
	}
	rows, err := h.db.Query(ctx, `SELECT sp.id::text, sp.part_number, sp.name, sp.unit
		FROM spare_parts sp WHERE sp.active AND `+cond+` AND `+bookPartVisible("sp", 1)+`
		ORDER BY sp.name LIMIT 12`, args...)
	if err != nil {
		return nil, err
	}
	var out []BookPart
	for rows.Next() {
		var p BookPart
		if err := rows.Scan(&p.ID, &p.Number, &p.Name, &p.Unit); err != nil {
			rows.Close()
			return nil, err
		}
		p.Locs = []BookLoc{}
		out = append(out, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}
	_, paths := h.storagePaths(ctx)
	ids := make([]string, len(out))
	idx := map[string]int{}
	for i, p := range out {
		ids[i], idx[p.ID] = p.ID, i
	}
	srows, err := h.db.Query(ctx, `SELECT part_id::text, storage_node_id::text, qty::float8 FROM spare_part_stock
		WHERE part_id::text = ANY($1::text[]) AND qty <> 0 ORDER BY qty DESC`, ids)
	if err != nil {
		return nil, err
	}
	defer srows.Close()
	for srows.Next() {
		var pid, node string
		var qty float64
		if srows.Scan(&pid, &node, &qty) == nil {
			out[idx[pid]].Locs = append(out[idx[pid]].Locs, BookLoc{ID: node, Path: paths[node], Qty: qty})
		}
	}
	return out, srows.Err()
}

// MaterialBookPartWeb: GET /inventory/book/part?q= (Suche) oder ?code= (Scan: Nummer, EAN oder
// eigener QR-Code /inventory/{id}[/booking][?loc=…]).
func (h *Handler) MaterialBookPartWeb(w http.ResponseWriter, r *http.Request) {
	book, correct := h.canBookMaterial(r)
	if !book && !correct {
		completionJSON(w, http.StatusForbidden, map[string]any{"error": "Keine Berechtigung."})
		return
	}
	if _, _, ok := h.bookTerminalFor(r); !ok {
		completionJSON(w, http.StatusForbidden, map[string]any{"error": "Am Terminal nicht freigeschaltet."})
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if code := strings.TrimSpace(r.URL.Query().Get("code")); code != "" {
		if id, loc, ok := bookOwnQR(code); ok {
			p, err := h.bookPartByID(r, id)
			if err != nil {
				completionJSON(w, http.StatusOK, map[string]any{"results": []BookPart{}})
				return
			}
			p.Loc = loc
			completionJSON(w, http.StatusOK, map[string]any{"results": []BookPart{p}, "exact": true})
			return
		}
		q = code
	}
	if len([]rune(q)) < 2 {
		completionJSON(w, http.StatusOK, map[string]any{"results": []BookPart{}})
		return
	}
	if rr := []rune(q); len(rr) > 100 {
		q = string(rr[:100])
	}
	parts, err := h.bookFindParts(r, q, "")
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("teile für die buchung suchen")
		completionJSON(w, http.StatusInternalServerError, map[string]any{"error": "Die Suche ist fehlgeschlagen."})
		return
	}
	if parts == nil {
		parts = []BookPart{}
	}
	completionJSON(w, http.StatusOK, map[string]any{"results": parts})
}

// bookOwnQR: eigener QR-Code eines Teils (Etikett) – auch als volle Adresse mit ?loc=.
func bookOwnQR(code string) (id, loc string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(code))
	if err != nil || !strings.HasPrefix(u.Path, "/inventory/") {
		return "", "", false
	}
	rest := strings.TrimSuffix(strings.TrimPrefix(u.Path, "/inventory/"), "/booking")
	if !isUUIDString(rest) {
		return "", "", false
	}
	if l := u.Query().Get("loc"); isUUIDString(l) {
		loc = l
	}
	return rest, loc, true
}

// bookRefLabel prüft einen Vorgang und liefert seine Bezeichnung. Offen muss er sein – bei einer
// Rückgabe genügt „in den letzten 90 Tagen abgeschlossen“.
func (h *Handler) bookRefLabel(ctx context.Context, kind, id string, returning bool) (string, error) {
	if !returning {
		return h.bookingRefLabel(ctx, kind, id)
	}
	if !uuidInPathRe.MatchString(id) {
		return "", errors.New("Vorgang ungültig")
	}
	for _, k := range bookingRefKinds {
		if k.Kind != kind {
			continue
		}
		var title string
		var ok bool
		if err := h.db.QueryRow(ctx, `SELECT r.title, ((`+k.Open+` AND r.archived_at IS NULL) OR `+k.Closed+` >= now() - make_interval(days => $2))
			FROM `+k.Table+` r WHERE r.id = $1::uuid`, id, bookReturnDays).Scan(&title, &ok); err != nil {
			return "", errors.New(k.Label + " nicht gefunden")
		}
		if !ok {
			return "", fmt.Errorf("%s „%s“ ist seit mehr als %d Tagen abgeschlossen", k.Label, title, bookReturnDays)
		}
		return k.Label + ": " + title, nil
	}
	return "", errors.New("Unbekannte Vorgangsart")
}

// bookTarget: geprüfter Bezug einer Buchung.
type bookTarget struct {
	Kind, ID, Label string // Kind: fault, ticket, task, maintenance_task, infrastructure
}

// checkBookTarget: Vorgang („kind:id“) oder Anlage prüfen – vorhanden, offen (Rückgabe: bis 90
// Tage abgeschlossen), in der Abteilungssicht und das Recht in seiner Abteilung (hasPermRec).
// Der Statuscode ist 403 bei fehlendem Recht, sonst 400.
func (h *Handler) checkBookTarget(r *http.Request, perm, target, ref, infra string, returning bool) (bookTarget, int, error) {
	ctx := r.Context()
	if target == "infra" {
		if !isUUIDString(infra) {
			return bookTarget{}, http.StatusBadRequest, errors.New("Bitte die Anlage im Infrastruktur-Baum auswählen")
		}
		var name string
		if h.db.QueryRow(ctx, `SELECT name FROM infrastructure WHERE id = $1::uuid`, infra).Scan(&name) != nil {
			return bookTarget{}, http.StatusBadRequest, errors.New("Anlage nicht gefunden")
		}
		if !h.hasPermRec(r, perm, "infrastructure", infra) {
			return bookTarget{}, http.StatusForbidden, errors.New("Für diese Anlage fehlt das Recht zum Buchen.")
		}
		return bookTarget{Kind: "infrastructure", ID: infra, Label: "Anlage: " + firstNonEmpty(h.infraPath(ctx, infra), name)}, 0, nil
	}
	kind, rid, ok := strings.Cut(ref, ":")
	if !ok || rid == "" {
		return bookTarget{}, http.StatusBadRequest, errors.New("Bitte den Vorgang auswählen – oder „Anlage“ wählen")
	}
	if !uuidInPathRe.MatchString(rid) {
		return bookTarget{}, http.StatusBadRequest, errors.New("Vorgang ungültig")
	}
	// erst Sicht und Recht, dann der Titel – kein Titel fremder Vorgänge in Meldungen
	if !h.recordInScope(ctx, h.requestScope(r), kind, rid) || !h.hasPermRec(r, perm, kind, rid) {
		return bookTarget{}, http.StatusForbidden, errors.New("Für diesen Vorgang fehlt das Recht zum Buchen.")
	}
	label, err := h.bookRefLabel(ctx, kind, rid, returning)
	if err != nil {
		return bookTarget{}, http.StatusBadRequest, err
	}
	return bookTarget{Kind: kind, ID: rid, Label: label}, 0, nil
}

func (t bookTarget) apply(in *inventory.BookMovementInput) {
	switch t.Kind {
	case "fault":
		in.FaultID = t.ID
	case "ticket":
		in.TicketID = t.ID
	case "task":
		in.TaskID = t.ID
	case "maintenance_task":
		in.MaintenanceTaskID = t.ID
	case "infrastructure":
		in.InfrastructureID = t.ID
	}
}

// bookBack: zurück zur Seite mit Meldung; die Positionen hält der Browser (sessionStorage) –
// nach einem Erfolg leert er sie (?ok=1), nach einem Fehler bleiben sie stehen.
func bookBack(w http.ResponseWriter, r *http.Request, art string, keep url.Values, msg string, err error) {
	v := url.Values{"art": {art}}
	for k, x := range keep {
		v[k] = x
	}
	if err != nil {
		v.Set("err", friendlyPartError(triggerError(err)))
	} else {
		v.Set("msg", msg)
		v.Set("ok", "1")
	}
	http.Redirect(w, r, "/inventory/book?"+v.Encode(), http.StatusSeeOther)
}

// MaterialBookWeb: POST /inventory/book – alle Positionen in einer Transaktion.
func (h *Handler) MaterialBookWeb(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Ungültige Eingabe.", http.StatusBadRequest)
		return
	}
	v := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
	art, ok := bookArtByKey(v("art"))
	if !ok {
		bookBack(w, r, "out", nil, "", errors.New("Bitte eine Buchungsart wählen"))
		return
	}
	perm := "inventory.book"
	if art.Correct {
		perm = "inventory.correct"
	}
	if !h.hasPerm(r, perm) {
		http.Error(w, "Keine Berechtigung.", http.StatusForbidden)
		return
	}
	term, card, okTerm := h.bookTerminalFor(r)
	if !okTerm {
		http.Error(w, "Material buchen ist an diesem Terminal nicht freigeschaltet.", http.StatusForbidden)
		return
	}
	keep := url.Values{}
	if x := v("ref"); x != "" && v("target") != "infra" {
		keep.Set("ref", x)
	}
	if x := v("infrastructure_id"); isUUIDString(x) && v("target") == "infra" {
		keep.Set("anlage", x)
	}
	for _, k := range []string{"reference", "notes", "reason", "reason_text"} { // nach einem Fehler wieder im Formular
		if x := v(k); x != "" {
			keep.Set(k, truncateRunes(x, 300))
		}
	}
	if term != nil && term.NeedCard {
		bookBack(w, r, art.Key, keep, "", errors.New("Bitte zuerst am Terminal die Karte vorhalten."))
		return
	}
	actor := getUser(r).ID
	if card != nil {
		actor = card.ID // am Terminal: die Person mit der Karte bucht, mit dem Recht des Terminals
	}

	parts, locs, qtys := r.Form["pos_part"], r.Form["pos_loc"], r.Form["pos_qty"]
	if len(parts) == 0 {
		bookBack(w, r, art.Key, keep, "", errors.New("Bitte mindestens ein Teil hinzufügen"))
		return
	}
	if len(parts) != len(locs) || len(parts) != len(qtys) || len(parts) > bookMaxPositions {
		bookBack(w, r, art.Key, keep, "", errors.New("Die Positionsliste ist unvollständig – bitte neu laden"))
		return
	}
	var tgt bookTarget
	if art.NeedsRef {
		var code int
		var err error
		tgt, code, err = h.checkBookTarget(r, perm, v("target"), v("ref"), v("infrastructure_id"), art.Key == "return")
		if code == http.StatusForbidden {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		if err != nil {
			bookBack(w, r, art.Key, keep, "", err)
			return
		}
		if art.Key == "reserve" && tgt.Kind == "" {
			bookBack(w, r, art.Key, keep, "", errors.New("Bitte den Vorgang oder die Anlage wählen"))
			return
		}
	}
	reason := truncateRunes(firstNonEmpty(v("reason_text"), v("reason")), 200)
	if art.Correct && reason == "" {
		bookBack(w, r, art.Key, keep, "", errors.New("Bitte einen Grund für die Korrektur angeben"))
		return
	}
	notes := truncateRunes(v("notes"), 1000)
	if term != nil {
		notes = strings.TrimSpace(notes + " (am Terminal " + term.Name + ")")
	}
	_, paths := h.storagePaths(ctx)
	items := make([]inventory.BatchItem, 0, len(parts))
	known := map[string]bool{}
	for i := range parts {
		pid, loc := strings.TrimSpace(parts[i]), strings.TrimSpace(locs[i])
		if !isUUIDString(pid) || !isUUIDString(loc) || paths[loc] == "" {
			bookBack(w, r, art.Key, keep, "", fmt.Errorf("Position %d: bitte Teil und Lagerort wählen", i+1))
			return
		}
		qty, err := parseQty(qtys[i])
		if err != nil || qty < 0 || (!art.Correct && qty <= 0) {
			bookBack(w, r, art.Key, keep, "", fmt.Errorf("Position %d: bitte eine gültige Menge eingeben", i+1))
			return
		}
		if !known[pid] {
			var exists bool
			if h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM spare_parts WHERE id = $1::uuid AND active)`, pid).Scan(&exists) != nil || !exists {
				bookBack(w, r, art.Key, keep, "", fmt.Errorf("Position %d: Ersatzteil nicht gefunden", i+1))
				return
			}
			if !h.hasPermRec(r, perm, "part", pid) {
				http.Error(w, fmt.Sprintf("Position %d: für dieses Ersatzteil fehlt das Recht zum Buchen.", i+1), http.StatusForbidden)
				return
			}
			known[pid] = true
		}
		in := &inventory.BookMovementInput{PartID: pid, Qty: qty, StorageNodeID: loc, Notes: notes}
		switch art.Key {
		case "out":
			in.Type, in.NoNegative = inventory.MovementOut, true
			in.Reference = truncateRunes("Entnahme · "+tgt.Label, 250)
			tgt.apply(in)
		case "in":
			in.Type = inventory.MovementIn
			in.Reference = truncateRunes(firstNonEmpty(v("reference"), "Zugang"), 250)
		case "return":
			in.Type = inventory.MovementIn
			in.Reference = truncateRunes("Rückgabe · "+tgt.Label, 250)
			tgt.apply(in)
		case "correct":
			in.Type = inventory.MovementCorrect
			in.Reference = truncateRunes("Korrektur: "+reason, 250)
		case "reserve":
			items = append(items, inventory.BatchItem{Reserve: &inventory.ReserveInput{Kind: tgt.Kind, RefID: tgt.ID, PartID: pid, StorageNodeID: loc, Qty: qty}})
			continue
		}
		items = append(items, inventory.BatchItem{Move: in})
	}
	once := v("once")
	if !bookOnceClaim(once) {
		bookBack(w, r, art.Key, keep, "", errors.New("Diese Buchung wurde schon abgeschickt – bitte die Lagerbewegungen prüfen"))
		return
	}
	res, err := h.inv.BookBatch(ctx, items, actor)
	if err != nil {
		bookOnceRelease(once) // nichts gebucht: erneutes Absenden ist erlaubt
		bookBack(w, r, art.Key, keep, "", err)
		return
	}
	// Folgen je Teil: Kanban-Karten nach Zugang voll melden, Karten nach Bestand abgleichen
	kanbanFull := 0
	seen := map[string]bool{}
	var empty []string
	for i, it := range items {
		m := res[i].Move
		if m == nil {
			continue
		}
		if art.Key == "in" && it.Move != nil {
			kanbanFull += h.kanbanReceive(ctx, m.PartID, it.Move.Qty, actor)
		}
		if m.QtyAfter == 0 && (art.Key == "out" || art.Key == "reserve" || art.Key == "correct") {
			empty = append(empty, paths[m.StorageNodeID])
		}
		if !seen[m.PartID] {
			seen[m.PartID] = true
			h.kanbanSync(ctx, m.PartID)
		}
	}
	msg := fmt.Sprintf("%s: %d Position(en) gebucht", art.Label, len(items))
	if tgt.Label != "" {
		msg += " (" + tgt.Label + ")"
	}
	if kanbanFull > 0 {
		msg += fmt.Sprintf(" – %d Kanban-Karte(n) wieder voll", kanbanFull)
	}
	if len(empty) > 0 {
		msg += " – jetzt leer: " + strings.Join(empty, ", ")
	}
	componentLog("lager").Info().Str("art", art.Key).Int("positionen", len(items)).Str("bezug", tgt.Label).Str("von", actor).Bool("terminal", term != nil).Msg("material gebucht")
	for _, k := range []string{"reference", "notes", "reason", "reason_text"} { // nach Erfolg nur Art und Bezug
		keep.Del(k)
	}
	bookBack(w, r, art.Key, keep, msg, nil)
}

// PartBookingRedirect: GET /inventory/{id}/booking – alte Adresse (Etiketten-QR, Kanban-Karte,
// gedruckte Etiketten): öffnet „Material buchen“ mit Teil, Lagerort, Art und Bezug.
func (h *Handler) PartBookingRedirect(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/inventory/"), "/booking")
	if !uuidInPathRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	v := url.Values{"teil": {id}}
	if loc := q.Get("loc"); isUUIDString(loc) {
		v.Set("loc", loc)
	}
	if art := map[string]string{"in": "in", "out": "out", "reserve": "reserve", "other": "correct", "correct": "correct"}[q.Get("action")]; art != "" {
		v.Set("art", art)
	}
	if ref := q.Get("ref"); ref != "" {
		v.Set("ref", ref)
	}
	http.Redirect(w, r, "/inventory/book?"+v.Encode(), http.StatusFound)
}

// InventoryBookAllowed: Prüfung der Schnittstelle POST /api/v1/inventory/book (main.go). Korrektur,
// Inventur und Umlagerung nur mit inventory.correct; das Recht gilt am Teil und am Bezug
// (Abteilung), ein Vorgang muss offen sein (Zugang mit Bezug: bis 90 Tage abgeschlossen),
// höchstens ein Bezug.
func (h *Handler) InventoryBookAllowed(r *http.Request, in *inventory.BookMovementInput) (int, string) {
	if u := getUser(r); u != nil && u.IsSystemUser { // Terminals buchen nur über „Material buchen“ (Schalter, Karte)
		return http.StatusForbidden, "terminals buchen über die seite „material buchen“"
	}
	perm := "inventory.book"
	switch in.Type {
	case inventory.MovementIn, inventory.MovementOut:
	case inventory.MovementCorrect, inventory.MovementInventory, inventory.MovementTransfer:
		perm = "inventory.correct"
	default:
		return http.StatusBadRequest, "unbekannte oder nicht erlaubte buchungsart"
	}
	if !isUUIDString(in.PartID) || !isUUIDString(in.StorageNodeID) {
		return http.StatusBadRequest, "teil und lagerort sind pflicht"
	}
	if !h.hasPermRec(r, perm, "part", in.PartID) {
		return http.StatusForbidden, "keine berechtigung für dieses ersatzteil"
	}
	refs := []struct{ kind, id string }{{"fault", in.FaultID}, {"ticket", in.TicketID}, {"task", in.TaskID},
		{"maintenance_task", in.MaintenanceTaskID}, {"infrastructure", in.InfrastructureID}}
	var kind, id string
	for _, x := range refs {
		if x.id == "" {
			continue
		}
		if kind != "" {
			return http.StatusBadRequest, "höchstens ein bezug je buchung"
		}
		kind, id = x.kind, x.id
	}
	if kind == "" {
		return 0, ""
	}
	if perm == "inventory.correct" {
		return http.StatusBadRequest, "korrektur, inventur und umlagerung ohne bezug"
	}
	target, ref := "record", kind+":"+id
	if kind == "infrastructure" {
		target = "infra"
	}
	if _, code, err := h.checkBookTarget(r, perm, target, ref, id, in.Type == inventory.MovementIn); err != nil {
		if code == 0 {
			code = http.StatusBadRequest
		}
		return code, strings.ToLower(err.Error())
	}
	return 0, ""
}
