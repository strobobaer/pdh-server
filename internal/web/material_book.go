package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
)

// Seite „Material buchen“ (Entwurf 2026-11-30-vorlagen-buchung 4.3, 0.82.97) – der eine Weg
// zum Buchen von Material, Seitenaufbau Aktion:
//
//	GET  /inventory/book          Seite (Vorbelegung ?teil=…&loc=…&art=…&ref=kind:id&anlage=…)
//	GET  /inventory/book/part     Teil suchen oder scannen (JSON, mit Bestand je Lagerort)
//	GET  /inventory/book/once     schon gebucht? (eigene Einmal-Kennung, nach unklarem Ausgang)
//	POST /inventory/book/once/close  Kennung verbindlich verwerfen („Neue Buchung beginnen“)
//	POST /inventory/book          alle Positionen in einer Transaktion buchen (BookBatch)
//
// Arten: Entnahme (Bezug Pflicht), Zugang, Reservierung (Bezug Pflicht), Rückgabe (Zugang mit
// Bezug – auch auf Vorgänge, die in den letzten 90 Tagen abgeschlossen wurden) und Korrektur
// (gezählter Bestand, Grund Pflicht). Rechte: inventory.book, Korrektur inventory.correct – je
// Position in der Abteilung des Lagerorts (ohne sie: der Anlage des Teils, bookAllowedAt, seit
// 0.82.100) und je Bezug in dessen Abteilung (hasPermRec). Die alten Wege (QR-Seite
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
	RefNote             string // warum der Vorgang aus der Adresse kein Bezug ist
	RefReturn           string // Adresse der Rückgabe dazu (erledigter Wartungsauftrag)
	Infra, InfraLabel   string
	Reference, Notes    string
	Reason, ReasonText  string
	CorrectReasons      []string
	Terminal            *bookTerminal
	Once                string
	Message, Error      string
}

// Einmal-Kennung gegen doppeltes Absenden (Doppelklick, Zurück + erneut senden, zweiter Server):
// jede Seite trägt eine zufällige Kennung („once“). Die Buchung trägt „book:<Person>:<Kennung>“
// (als UUID aus SHA-256) in derselben Transaktion in request_once ein (Migration 122, dauerhaft
// und für beide Server) – eine zweite Buchung mit derselben Kennung bucht nichts. Scheitert die
// Buchung, rollt die Transaktion den Eintrag mit zurück: erneutes Absenden ist dann erlaubt.
// Alte Einträge räumt RequestOnceMiddleware auf (2 Tage).

// errBookDone: dieselbe Einmal-Kennung wurde schon gebucht.
var errBookDone = errors.New("Diese Buchung wurde schon ausgeführt.")

// errBookStale: Formular ohne Einmal-Kennung (alte Seite aus dem Zwischenspeicher).
var errBookStale = errors.New("Die Seite ist veraltet. Bitte neu laden.")

// bookOnceMaxLen: längste angenommene Einmal-Kennung.
const bookOnceMaxLen = 100

func newBookOnce() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// bookOnceToken: Schlüssel in request_once für Person und Einmal-Kennung (UUID-Form aus SHA-256).
func bookOnceToken(userID, once string) string { return pageOnceToken("book", userID, once) }

// pageOnceToken: wie bookOnceToken für jede Buchungsseite (kind: „book“, „transfer“) – dieselbe
// Kennung gilt auf jeder Seite für sich.
func pageOnceToken(kind, userID, once string) string {
	s := sha256.Sum256([]byte(kind + ":" + userID + ":" + once))
	x := hex.EncodeToString(s[:16])
	return x[0:8] + "-" + x[8:12] + "-" + x[12:16] + "-" + x[16:20] + "-" + x[20:32]
}

// bookOnceClaimTx trägt die Einmal-Kennung in der Buchungstransaktion ein; errBookDone, wenn es
// sie schon gibt (eine gleichzeitige zweite Buchung wartet auf die erste und bekommt dann
// errBookDone bzw. darf buchen, wenn die erste gescheitert ist).
func bookOnceClaimTx(userID, once string) func(ctx context.Context, tx pgx.Tx) error {
	return pageOnceClaimTx("book", "/inventory/book", userID, once)
}

// pageOnceClaimTx: wie bookOnceClaimTx für jede Buchungsseite, mit deren eigenem Pfad. Ist die Kennung
// verworfen (Eintrag „<Pfad>:closed“, closeBookOnce), bucht sie nie mehr: errBookClosed.
func pageOnceClaimTx(kind, path, userID, once string) func(ctx context.Context, tx pgx.Tx) error {
	return func(ctx context.Context, tx pgx.Tx) error {
		token := pageOnceToken(kind, userID, once)
		tag, err := tx.Exec(ctx, `INSERT INTO request_once (token, user_id, path) VALUES ($1::uuid, $2::uuid, $3)
			ON CONFLICT (token) DO NOTHING`, token, onceUserArg(userID), path)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			var got string
			if err := tx.QueryRow(ctx, `SELECT path FROM request_once WHERE token = $1::uuid`, token).Scan(&got); err == nil && got == path+onceClosedSuffix {
				return errBookClosed
			}
			return errBookDone
		}
		return nil
	}
}

// errBookClosed: die Kennung wurde nach einem unklaren Ausgang verworfen („Neue Buchung beginnen“).
var errBookClosed = errors.New("Diese Buchung wurde verworfen und nicht ausgeführt. Bitte die Eingaben prüfen und neu buchen.")

// onceClosedSuffix: Pfad-Zusatz eines verworfenen Eintrags in request_once („/inventory/book:closed“).
const onceClosedSuffix = ":closed"

// onceCloseWait: so lange wartet „verwerfen“ höchstens auf eine noch laufende Buchung derselben Kennung.
var onceCloseWait = 15 * time.Second // Variable nur für den Test der Zeitgrenze

func onceUserArg(userID string) any {
	if isUUIDString(userID) {
		return userID
	}
	return nil
}

// bookOncePage: Art und Pfad der Buchungsseite zur Angabe „art“ (transfer = Umbuchen).
func bookOncePage(art string) (kind, path string) {
	if art == "transfer" {
		return "transfer", "/inventory/transfer"
	}
	return "book", "/inventory/book"
}

// bookOnceState: Stand einer Einmal-Kennung nach dem Pfad ihres Eintrags – „done“ (gebucht),
// „closed“ (verworfen) oder „open“ (kein Eintrag: bis jetzt nicht gebucht).
func bookOnceState(path, got string, found bool) string {
	switch {
	case !found:
		return "open"
	case got == path+onceClosedSuffix:
		return "closed"
	}
	return "done"
}

// closeBookOnce verwirft die Einmal-Kennung verbindlich: Es trägt „<Pfad>:closed“ ein. Hält eine noch
// laufende Buchung derselben Kennung den Eintrag schon (in ihrer Transaktion), wartet das INSERT am
// eindeutigen Schlüssel, bis sie festschreibt („done“) oder zurückrollt (dann gilt der Eintrag: „closed“).
// Kommt die Buchung erst danach an, scheitert sie mit errBookClosed. Ergebnis also nie „open“.
func closeBookOnce(ctx context.Context, db *pgxpool.Pool, kind, path, userID, once string) (string, error) {
	token := pageOnceToken(kind, userID, once)
	for try := 0; try < 2; try++ { // zweiter Versuch nur, falls der Eintrag zwischen INSERT und SELECT verschwand
		closed := false
		// In einer Transaktion: Läuft die Wartezeit ab, bemerkt die Datenbank den Abbruch erst nach dem Warten auf die
		// Sperre. Ein einzelnes INSERT würde dann noch festgeschrieben, obwohl die Antwort schon „unknown“ war.
		err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `INSERT INTO request_once (token, user_id, path) VALUES ($1::uuid, $2::uuid, $3)
				ON CONFLICT (token) DO NOTHING`, token, onceUserArg(userID), path+onceClosedSuffix)
			closed = err == nil && tag.RowsAffected() == 1
			return err
		})
		if err != nil {
			return "unknown", err
		}
		if closed {
			return "closed", nil
		}
		var got string
		err = db.QueryRow(ctx, `SELECT path FROM request_once WHERE token = $1::uuid`, token).Scan(&got)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return "unknown", err
		}
		return bookOnceState(path, got, true), nil
	}
	return "unknown", errors.New("Eintrag der Einmal-Kennung verschwand zweimal")
}

// bookOnceReq: gemeinsame Prüfung für „schon gebucht?“ und „verwerfen“ – Recht wie beim Buchen
// (Umbuchen: nur inventory.book), am Terminal wie beim Buchen (systemBookOK), Person aus getUser wie
// beim Eintragen (am Terminal der Systembenutzer). Bei false ist die Antwort schon geschrieben.
func (h *Handler) bookOnceReq(w http.ResponseWriter, r *http.Request, art, once string) (kind, path, uid string, ok bool) {
	book, correct := h.canBookMaterial(r)
	kind, path = bookOncePage(art)
	if kind == "transfer" {
		correct = false
	}
	u := getUser(r)
	if (!book && !correct) || u == nil || u.ID == "" || !h.systemBookOK(r) {
		completionJSON(w, http.StatusForbidden, map[string]any{"error": "Keine Berechtigung."})
		return "", "", "", false
	}
	if once == "" || len(once) > bookOnceMaxLen {
		completionJSON(w, http.StatusBadRequest, map[string]any{"error": "Kennung fehlt."})
		return "", "", "", false
	}
	return kind, path, u.ID, true
}

// MaterialBookOnceWeb: GET /inventory/book/once?once=…[&art=transfer] – ist die Buchung mit dieser
// Einmal-Kennung schon gebucht? Für die Seite nach einem unklaren Ausgang (pdh-book.js). Der Schlüssel
// enthält die Person, also gibt es nur Auskunft über eigene Buchungen. Eingetragen wird in derselben
// Transaktion wie die Buchung: „done“ heißt gebucht, „closed“ verworfen, „open“ bis jetzt nicht gebucht
// (läuft sie noch, kommt sie später – verbindlich ist erst POST …/close), „unknown“ bei einem Fehler.
func (h *Handler) MaterialBookOnceWeb(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	kind, path, uid, ok := h.bookOnceReq(w, r, q.Get("art"), q.Get("once"))
	if !ok {
		return
	}
	state := "unknown"
	if h.db != nil {
		var got string
		err := h.db.QueryRow(r.Context(), `SELECT path FROM request_once WHERE token = $1::uuid`, pageOnceToken(kind, uid, q.Get("once"))).Scan(&got)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			state = "open"
		case err == nil:
			state = bookOnceState(path, got, true)
		default:
			componentLog("lager").Warn().Err(err).Msg("stand der einmal-kennung lesen")
		}
	}
	completionJSON(w, http.StatusOK, map[string]any{"state": state})
}

// MaterialBookOnceCloseWeb: POST /inventory/book/once/close (Felder once, art=transfer) – „Neue Buchung
// beginnen“ nach einem unklaren Ausgang. Verwirft die Kennung verbindlich (closeBookOnce): „closed“ mit
// einer neuen Kennung für die Seite (die alte kann nie mehr buchen), „done“ (die Buchung ist ausgeführt)
// oder „unknown“ (Fehler oder nach 15 s noch keine Entscheidung – dann bleibt die Seite gesperrt).
func (h *Handler) MaterialBookOnceCloseWeb(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		completionJSON(w, http.StatusBadRequest, map[string]any{"error": "Ungültige Eingabe."})
		return
	}
	once := r.PostFormValue("once")
	kind, path, uid, ok := h.bookOnceReq(w, r, r.PostFormValue("art"), once)
	if !ok {
		return
	}
	state := "unknown"
	if h.db != nil {
		ctx, cancel := context.WithTimeout(r.Context(), onceCloseWait)
		s, err := closeBookOnce(ctx, h.db, kind, path, uid, once)
		cancel()
		if err != nil {
			componentLog("lager").Warn().Err(err).Str("seite", path).Msg("einmal-kennung verwerfen")
		}
		state = s
	}
	out := map[string]any{"state": state}
	if state == "closed" {
		out["once"] = newBookOnce()
		componentLog("lager").Info().Str("seite", path).Str("von", uid).Msg("unklare buchung verworfen")
	}
	completionJSON(w, http.StatusOK, out)
}

// canBookMaterial: darf die Person (bzw. das Terminal) überhaupt buchen oder korrigieren?
func (h *Handler) canBookMaterial(r *http.Request) (book, correct bool) {
	return h.hasPerm(r, "inventory.book"), h.hasPerm(r, "inventory.correct")
}

// bookTerminalFor: Terminal-Sicht, wenn ein Systembenutzer bucht; ok=false = am Terminal nicht
// freigeschaltet (Schalter aus) – dann gibt es die Seite dort nicht.
func (h *Handler) bookTerminalFor(r *http.Request) (*bookTerminal, *users.User, bool) {
	// Testansicht: wie am Terminal mit Karte – Schalter des Terminals, Person ist die angemeldete (mit ihren Rechten).
	if v := h.testView(r); v != nil {
		set, _, err := h.terminalFunctions(r.Context(), v.TermID)
		if err != nil || !set["material"].Enabled {
			return nil, nil, false
		}
		return &bookTerminal{Name: v.TermName, Person: strings.TrimSpace(v.Person.FirstName + " " + v.Person.LastName)}, v.Person, true
	}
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
	// nur Orte, an denen die Person buchen darf (Abteilung des Orts; ohne Abteilung: alle)
	if bsc, err := h.stockScopeFor(r, "inventory.book", "inventory.correct"); err == nil {
		d.Storages, _, _ = h.stockVisiblePaths(ctx, bsc)
	} else {
		componentLog("lager").Error().Err(err).Msg("abteilungen zum buchen")
	}
	if ref := q.Get("ref"); ref != "" {
		if kind, rid, ok := strings.Cut(ref, ":"); ok {
			if label, err := h.bookRefLabel(ctx, kind, rid, d.Art == "return"); h.recordInScope(ctx, h.requestScope(r), kind, rid) {
				if err == nil {
					d.RefValue, d.RefLabel = ref, label
				} else {
					d.RefNote = h.bookRefNote(ctx, d.Lang, kind, rid, d.Art == "return")
					if kind == "maintenance_task" && d.Art != "return" && book { // der einzige Weg, der dort noch geht (90 Tage)
						if _, err := h.bookRefLabel(ctx, kind, rid, true); err == nil {
							d.RefReturn = "/inventory/book?" + url.Values{"art": {"return"}, "ref": {ref}}.Encode()
						}
					}
				}
			}
		}
	}
	if a := q.Get("anlage"); isUUIDString(a) {
		if name := h.bookInfraPrefill(r, a, book); name != "" {
			d.Infra, d.InfraLabel = a, name
			if d.RefValue == "" {
				d.Target = "infra"
			}
		}
	} else if term != nil && d.RefValue == "" {
		if infra := h.terminalInfraID(r); infra != "" { // am Terminal: dessen Anlage vorbelegen
			if name := h.bookTerminalPrefill(h.actingRequest(r), infra); name != "" {
				d.Infra, d.InfraLabel, d.Target = infra, name, "infra"
			}
		}
	}
	loc := q.Get("loc")
	teile := q["teil"]
	if term != nil && term.NeedCard {
		teile = nil // ohne Karte keine Teiledaten (Bestände) – erst die Karte vorhalten
	}
	for _, id := range teile {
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

// bookInfraPrefill: Anlagenpfad für die Vorbelegung ?anlage= – nur für eine Anlage, auf die die
// Person (bzw. das Terminal) buchen darf (inventory.book in der Abteilung der Anlage). Sonst ""
// (still weglassen), damit die Adresse keine Anlagenpfade fremder Abteilungen verrät.
func (h *Handler) bookInfraPrefill(r *http.Request, id string, book bool) string {
	if !book || !isUUIDString(id) || !h.hasPermRec(r, "inventory.book", "infrastructure", id) {
		return ""
	}
	return h.infraPath(r.Context(), id)
}

// bookTerminalPrefill: die Anlage des Terminals vorbelegen – unabhängig vom Buchungsrecht (ohne Karte gibt es
// keine Person), nur nicht, wenn sie für die handelnde Person im Bau gesperrt ist.
func (h *Handler) bookTerminalPrefill(r *http.Request, id string) string {
	if h.constructionSight(r).Locked(id) {
		return ""
	}
	return h.infraPath(r.Context(), id)
}

// bookPartByID: Teil mit Bestand je Lagerort (nur in den Abteilungen der Rechte, siehe bookFindParts).
func (h *Handler) bookPartByID(r *http.Request, id string, perms ...string) (BookPart, error) {
	parts, err := h.bookFindParts(r, "", id, perms...)
	if err != nil {
		return BookPart{}, err
	}
	if len(parts) == 0 {
		return BookPart{}, errBookNoPart
	}
	return parts[0], nil
}

// errBookNoPart: das Teil gibt es nicht, oder die Person sieht es nicht.
var errBookNoPart = errors.New("Ersatzteil nicht gefunden")

// bookFindParts: Teile nach Suche (Nummer, Name, EAN, Herstellernummer) oder Kennung – nur
// Teile in den Abteilungen des Rechts (Anlage ∪ Orte mit Bestand oder Reservierung, pdept),
// je Teil nur die Orte, an denen gebucht werden darf (Abteilung des Orts, ohne sie die der
// Anlage des Teils – wie bookAllowedAt). perms: die Rechte, die zählen; ohne Angabe Buchen oder
// Korrigieren („Material buchen“), beim Umbuchen nur inventory.book.
func (h *Handler) bookFindParts(r *http.Request, q, id string, perms ...string) ([]BookPart, error) {
	ctx := r.Context()
	if len(perms) == 0 {
		perms = []string{"inventory.book", "inventory.correct"}
	}
	bsc, err := h.stockScopeFor(r, perms...)
	if err != nil {
		return nil, err
	}
	if bsc.None() {
		return []BookPart{}, nil
	}
	deps := bsc.Arg()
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
	rows, err := h.db.Query(ctx, `WITH `+stockPartDeptCTE+` SELECT sp.id::text, sp.part_number, sp.name, sp.unit
		FROM spare_parts sp WHERE sp.active AND `+cond+` AND `+stockPartVisibleSQL("sp", 1)+`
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
	_, paths, _ := h.stockVisiblePaths(ctx, bsc)
	ids := make([]string, len(out))
	idx := map[string]int{}
	for i, p := range out {
		ids[i], idx[p.ID] = p.ID, i
	}
	srows, err := h.db.Query(ctx, bookLocsSQL, ids, deps)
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

// bookLocsSQL: Bestände der gefundenen Teile ($1) an Orten, an denen die Person buchen darf
// ($2 = Abteilungen, NULL = überall): Abteilung des Orts, Ort ohne Abteilung → Anlage des Teils
// (bookDeptChoice). Die Anlage nur per EXISTS – gehört sie mehreren Abteilungen, entstünde mit
// einem Join je Abteilung eine doppelte Bestandszeile.
const bookLocsSQL = `SELECT st.part_id::text, st.storage_node_id::text, st.qty::float8
		FROM spare_part_stock st JOIN spare_parts sp ON sp.id = st.part_id
		LEFT JOIN storage_department sd ON sd.storage_node_id = st.storage_node_id
		WHERE st.part_id::text = ANY($1::text[]) AND st.qty <> 0
		  AND ($2::uuid[] IS NULL
		       OR sd.department_id = ANY($2::uuid[])
		       OR (sd.department_id IS NULL AND (
		             NOT EXISTS (SELECT 1 FROM infrastructure_department idp WHERE idp.infrastructure_id = sp.infrastructure_id)
		             OR EXISTS (SELECT 1 FROM infrastructure_department idp WHERE idp.infrastructure_id = sp.infrastructure_id
		                         AND idp.department_id = ANY($2::uuid[])))))
		ORDER BY st.qty DESC`

// MaterialBookPartWeb: GET /inventory/book/part?q= (Suche), ?code= (Scan: Nummer, EAN oder
// eigener QR-Code /inventory/{id}[/booking][?loc=…]) oder ?id= (ein Teil per Kennung, z. B. um
// nach dem Wiederherstellen der Positionen die Bestände neu zu laden; Antwort wie ein eindeutiger
// Scan). Mit ?art=transfer für die Seite „Umbuchen“: es zählt nur inventory.book.
func (h *Handler) MaterialBookPartWeb(w http.ResponseWriter, r *http.Request) {
	book, correct := h.canBookMaterial(r)
	var perms []string
	if r.URL.Query().Get("art") == "transfer" {
		correct, perms = false, []string{"inventory.book"}
	}
	if !book && !correct {
		completionJSON(w, http.StatusForbidden, map[string]any{"error": "Keine Berechtigung."})
		return
	}
	term, _, ok := h.bookTerminalFor(r)
	if !ok {
		completionJSON(w, http.StatusForbidden, map[string]any{"error": "Am Terminal nicht freigeschaltet."})
		return
	}
	if term != nil && term.NeedCard { // „nur mit Karte“: ohne Karte keine Teile und Bestände
		completionJSON(w, http.StatusForbidden, map[string]any{"error": "Bitte am Terminal die Karte vorhalten."})
		return
	}
	if id := strings.TrimSpace(r.URL.Query().Get("id")); id != "" {
		if !isUUIDString(id) {
			completionJSON(w, http.StatusOK, map[string]any{"results": []BookPart{}})
			return
		}
		p, err := h.bookPartByID(r, strings.ToLower(id), perms...)
		if err != nil {
			completionJSON(w, http.StatusOK, map[string]any{"results": []BookPart{}})
			return
		}
		completionJSON(w, http.StatusOK, map[string]any{"results": []BookPart{p}, "exact": true})
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if code := strings.TrimSpace(r.URL.Query().Get("code")); code != "" {
		if id, loc, ok := bookOwnQR(code); ok {
			p, err := h.bookPartByID(r, id, perms...)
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
	parts, err := h.bookFindParts(r, q, "", perms...)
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
			return "", trErrorf("%s nicht gefunden", trWord(k.Label))
		}
		if !ok {
			return "", trErrorf("%s „%s“ ist seit mehr als %d Tagen abgeschlossen", trWord(k.Label), title, bookReturnDays)
		}
		return k.Label + ": " + title, nil
	}
	return "", errors.New("Unbekannte Vorgangsart")
}

// bookRefNote: warum der Vorgang aus der Adresse nicht als Bezug übernommen ist ("" = es gibt ihn nicht).
func (h *Handler) bookRefNote(ctx context.Context, lang, kind, id string, returning bool) string {
	for _, k := range bookingRefKinds {
		if k.Kind != kind || !isUUIDString(id) {
			continue
		}
		var archived bool
		if h.db.QueryRow(ctx, `SELECT r.archived_at IS NOT NULL FROM `+k.Table+` r WHERE r.id = $1::uuid`, id).Scan(&archived) != nil {
			return ""
		}
		switch {
		case returning:
			return tr(lang, "Der Vorgang ist seit mehr als 90 Tagen abgeschlossen – eine Rückgabe ist nicht mehr möglich.")
		case archived:
			return tr(lang, "Archiviert – zuerst aus dem Archiv zurückholen.")
		case kind == "maintenance_task": // geht nur aus dem Archiv wieder auf
			return tr(lang, "Der Auftrag ist erledigt – dafür lässt sich nur noch Material zurückgeben.")
		}
		return tr(lang, "Der Vorgang ist erledigt – zum Nachtragen erst wieder öffnen.")
	}
	return ""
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
	bookBackTo(w, r, "/inventory/book", v, msg, err)
}

// bookKeepText: Text aus dem Formular für die Rückkehr nach einem Fehler. Er steht in der Adresse der
// Weiterleitung; mehr sprengte bei kyrillischer Schrift den Platz für den Antwortkopf im nginx. Die ganze
// Notiz kennt der Browser (pdh-book.js).
func bookKeepText(s string) string { return truncateRunes(s, 300) }

// bookBackTo: zurück zur Buchungsseite path mit den Angaben v und der Meldung (auch „Umbuchen“).
func bookBackTo(w http.ResponseWriter, r *http.Request, path string, v url.Values, msg string, err error) {
	if err != nil {
		v.Set("err", friendlyPartError(triggerError(err)))
	} else {
		v.Set("msg", msg)
		v.Set("ok", "1")
	}
	http.Redirect(w, r, path+"?"+v.Encode(), http.StatusSeeOther)
}

// bookItem: eine geprüfte Position als Buchung – für „Material buchen“ und die Vorschläge des KI-Zugangs.
func bookItem(art string, tgt bookTarget, pid, loc string, qty float64, reference, notes, reason string) inventory.BatchItem {
	in := &inventory.BookMovementInput{PartID: pid, Qty: qty, StorageNodeID: loc, Notes: notes}
	switch art {
	case "out":
		in.Type, in.NoNegative = inventory.MovementOut, true
		in.Reference = truncateRunes("Entnahme · "+tgt.Label, 250)
		tgt.apply(in)
	case "in":
		in.Type = inventory.MovementIn
		in.Reference = truncateRunes(firstNonEmpty(reference, "Zugang"), 250)
	case "return":
		in.Type = inventory.MovementIn
		in.Reference = truncateRunes("Rückgabe · "+tgt.Label, 250)
		tgt.apply(in)
	case "correct":
		in.Type = inventory.MovementCorrect
		in.Reason = reason // der Grund steht in reason (festgeschrieben); reference zeigt ihn an
		in.Reference = truncateRunes("Korrektur: "+reason, 250)
	case "reserve":
		return inventory.BatchItem{Reserve: &inventory.ReserveInput{Kind: tgt.Kind, RefID: tgt.ID, PartID: pid, StorageNodeID: loc, Qty: qty}}
	}
	return inventory.BatchItem{Move: in}
}

// bookFollowUp: Folgen einer Buchung je Teil – Kanban-Karten nach Zugang voll melden, Karten nach Bestand
// abgleichen. Liefert die Zahl der wieder vollen Karten und die jetzt leeren Lagerorte.
func (h *Handler) bookFollowUp(ctx context.Context, art string, items []inventory.BatchItem, res []inventory.BatchResult, actor string) (kanbanFull int, empty []string) {
	seen := map[string]bool{}
	for i, it := range items {
		m := res[i].Move
		if m == nil {
			continue
		}
		if art == "in" && it.Move != nil {
			kanbanFull += h.kanbanReceive(ctx, m.PartID, it.Move.Qty, actor)
		}
		if m.QtyAfter == 0 && (art == "out" || art == "reserve" || art == "correct") {
			empty = append(empty, m.StorageNodeID)
		}
		if !seen[m.PartID] {
			seen[m.PartID] = true
			h.kanbanSync(ctx, m.PartID)
		}
	}
	return kanbanFull, empty
}

// bookPos: eine Position, wie sie eingegeben wurde.
type bookPos struct{ Part, Place, Qty string }

// bookPositions prüft die Positionen (Teil, Lagerort, Menge, Recht am Ort) und macht Buchungen daraus – für die Seite
// und die App. Dazu die Pfade aller Lagerorte. code: 403 bei fehlendem Recht, sonst 400.
func (h *Handler) bookPositions(r *http.Request, art bookArt, perm string, tgt bookTarget, pos []bookPos, reference, notes, reason string) ([]inventory.BatchItem, map[string]string, int, error) {
	ctx := r.Context()
	_, paths := h.storagePaths(ctx)
	items := make([]inventory.BatchItem, 0, len(pos))
	known := map[string]bool{}
	for i, p := range pos {
		pid, loc := strings.TrimSpace(p.Part), strings.TrimSpace(p.Place)
		if !isUUIDString(pid) || !isUUIDString(loc) || paths[loc] == "" {
			return nil, nil, http.StatusBadRequest, fmt.Errorf("Position %d: bitte Teil und Lagerort wählen", i+1)
		}
		qty, err := parseQty(p.Qty)
		if err != nil || qty < 0 || (!art.Correct && qty <= 0) {
			return nil, nil, http.StatusBadRequest, fmt.Errorf("Position %d: bitte eine gültige Menge eingeben", i+1)
		}
		if !known[pid] {
			var exists bool
			if h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM spare_parts WHERE id = $1::uuid AND active)`, pid).Scan(&exists) != nil || !exists {
				return nil, nil, http.StatusBadRequest, fmt.Errorf("Position %d: Ersatzteil nicht gefunden", i+1)
			}
			known[pid] = true
		}
		// das Recht gilt in der Abteilung des Lagerorts (ohne sie: Anlage des Teils, wie bis 0.82.99)
		if !h.bookAllowedAt(r, perm, pid, loc) {
			return nil, nil, http.StatusForbidden, errors.New(tr(h.requestLang(r), "Position %d: Für diesen Lagerort fehlt das Recht zum Buchen.", i+1))
		}
		items = append(items, bookItem(art.Key, tgt, pid, loc, qty, reference, notes, reason))
	}
	return items, paths, 0, nil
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
			keep.Set(k, bookKeepText(x))
		}
	}
	if term != nil && term.NeedCard {
		bookBack(w, r, art.Key, keep, "", errors.New("Bitte zuerst am Terminal die Karte vorhalten."))
		return
	}
	// Das Formular sendet immer eine Einmal-Kennung – ohne sie gibt es keinen Schutz gegen doppeltes Buchen.
	once := v("once")
	if once == "" || len(once) > bookOnceMaxLen {
		bookBack(w, r, art.Key, keep, "", errBookStale)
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
	pos := make([]bookPos, len(parts))
	for i := range parts {
		pos[i] = bookPos{Part: parts[i], Place: locs[i], Qty: qtys[i]}
	}
	items, paths, code, err := h.bookPositions(r, art, perm, tgt, pos, v("reference"), notes, reason)
	if code == http.StatusForbidden {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	if err != nil {
		bookBack(w, r, art.Key, keep, "", err)
		return
	}
	// nichts gebucht (auch die Einmal-Kennung nicht): erneutes Absenden ist erlaubt
	res, err := h.inv.BookBatchWith(ctx, items, actor, inventory.BookBatchOpts{BeforeBook: bookOnceClaimTx(getUser(r).ID, once)})
	if err != nil {
		bookBack(w, r, art.Key, keep, "", err)
		return
	}
	kanbanFull, empty := h.bookFollowUp(ctx, art.Key, items, res, actor)
	for i, id := range empty {
		empty[i] = paths[id]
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

// InventoryBookAllowed: Prüfung der Schnittstelle POST /api/v1/inventory/book (main.go). Korrektur
// und Inventur nur mit inventory.correct; das Recht gilt am Teil und am Bezug (Abteilung), ein
// Vorgang muss offen sein (Zugang mit Bezug: bis 90 Tage abgeschlossen), höchstens ein Bezug.
// Umlagerung (seit 0.82.103): Ziel-Lagerort Pflicht, inventory.book an Quelle und Ziel, kein Bezug.
func (h *Handler) InventoryBookAllowed(r *http.Request, in *inventory.BookMovementInput) (int, string) {
	r, code, msg := h.stockAPIReq(r) // zuerst die Person – alle Prüfungen darunter brauchen sie
	if code != 0 {
		return code, msg
	}
	if getUser(r).IsSystemUser { // Terminals buchen nur über „Material buchen“ (Schalter, Karte)
		return http.StatusForbidden, "Terminals buchen über die Seite „Material buchen“"
	}
	perm := "inventory.book"
	switch in.Type {
	case inventory.MovementIn, inventory.MovementOut, inventory.MovementTransfer:
	case inventory.MovementCorrect:
		perm = "inventory.correct"
	case inventory.MovementInventory:
		return http.StatusBadRequest, inventory.ErrInventoryViaList.Error() + "."
	default:
		return http.StatusBadRequest, "unbekannte oder nicht erlaubte Buchungsart"
	}
	if !isUUIDString(in.PartID) || !isUUIDString(in.StorageNodeID) {
		return http.StatusBadRequest, "Teil und Lagerort sind Pflicht"
	}
	transfer := in.Type == inventory.MovementTransfer
	if transfer && !isUUIDString(in.ToStorageNodeID) {
		return http.StatusBadRequest, "Umbuchen braucht einen Ziel-Lagerort"
	}
	if !h.bookAllowedAt(r, perm, in.PartID, in.StorageNodeID) { // Abteilung des Orts, ohne sie die der Anlage
		return http.StatusForbidden, "keine Berechtigung für diesen Lagerort"
	}
	if transfer && !h.bookAllowedAt(r, perm, in.PartID, in.ToStorageNodeID) {
		return http.StatusForbidden, "keine Berechtigung für den Ziel-Lagerort"
	}
	refs := []struct{ kind, id string }{{"fault", in.FaultID}, {"ticket", in.TicketID}, {"task", in.TaskID},
		{"maintenance_task", in.MaintenanceTaskID}, {"infrastructure", in.InfrastructureID}}
	var kind, id string
	for _, x := range refs {
		if x.id == "" {
			continue
		}
		if kind != "" {
			return http.StatusBadRequest, "höchstens ein Bezug je Buchung"
		}
		kind, id = x.kind, x.id
	}
	if kind == "" {
		return 0, ""
	}
	if transfer || perm == "inventory.correct" {
		return http.StatusBadRequest, "Korrektur, Inventur und Umlagerung ohne Bezug"
	}
	target, ref := "record", kind+":"+id
	if kind == "infrastructure" {
		target = "infra"
	}
	if _, code, err := h.checkBookTarget(r, perm, target, ref, id, in.Type == inventory.MovementIn); err != nil {
		if code == 0 {
			code = http.StatusBadRequest
		}
		return code, err.Error()
	}
	return 0, ""
}
