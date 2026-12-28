package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/inventory"
)

// Buchungsvorschläge des KI-Zugangs (Zeit und Material): Die KI bucht nie selbst. Sie legt einen Vorschlag
// an (mcp_proposals, Arten „time“ und „stock“); gebucht wird auf /ki-vorschlag/{id}, nur von der Person, deren
// Zugang ihn gestellt hat, angemeldet im Browser. Beim Bestätigen wird alles neu geprüft; Buchung und
// „Vorschlag erledigt“ stehen in derselben Transaktion (mcpBookingClaim) – genau einmal oder gar nicht.
//
// Ein Vorschlag gilt 24 Stunden und nur, solange sein KI-Zugang gilt und sein Bereich eingeschaltet ist.

const (
	mcpProposalTime  = "time"
	mcpProposalStock = "stock"

	mcpBookingHours   = 24
	mcpBookingMaxOpen = 20 // offene Buchungsvorschläge je Person
	mcpBookingKeep    = 90 // Tage, die ein bestätigter Vorschlag als Nachweis bleibt
	mcpOriginVia      = "ki"
)

// bookingProposal: Inhalt eines Buchungsvorschlags (mcp_proposals.payload).
type bookingProposal struct {
	// Area: Schalter, an dem der Vorschlag hängt. Leer: eigene Zeit aus work_finish (kein eigener Bereich).
	Area string `json:"area"`
	// Also: zweiter Bereich, an dem er ebenfalls hängt („war dabei“ aus einem Abschluss: Zeiten).
	Also  string         `json:"also,omitempty"`
	Time  *timeProposal  `json:"time,omitempty"`
	Stock *stockProposal `json:"stock,omitempty"`
}

// mcpBookingOpenSQL: ein Buchungsvorschlag (Alias p) wartet nur, solange er weder gebucht noch abgelaufen ist,
// sein KI-Zugang noch schreiben darf und seine Bereiche eingeschaltet sind.
const mcpBookingOpenSQL = `(p.applied_at IS NULL AND p.expires_at > clock_timestamp()
	AND EXISTS (SELECT 1 FROM mcp_tokens k WHERE k.id = p.token_id AND k.revoked_at IS NULL AND k.expires_at > clock_timestamp() AND k.scope = 'write')
	AND NOT EXISTS (SELECT 1 FROM unnest(ARRAY[p.payload->>'area', p.payload->>'also']) a WHERE COALESCE(a, '') <> ''
		AND NOT EXISTS (SELECT 1 FROM app_settings s WHERE s.key = '` + mcpAreaKeyPrefix + `' || a AND s.value = '1')))`

// areas: die Schalter, an denen der Vorschlag hängt.
func (b bookingProposal) areas() []string {
	return slices.DeleteFunc([]string{b.Area, b.Also}, func(a string) bool { return a == "" })
}

// record: Vorgang, den die Buchung sperrt, mit der Art aus archive.Kinds ("" = keiner: Anlage, IT-Gerät,
// Sonstiges, Zugang, Umbuchung).
func (b bookingProposal) record() (kind, id string) {
	switch {
	case b.Time != nil && timeRefKnown(b.Time.Kind):
		return mcpScopeRef(b.Time.Kind), b.Time.ID
	case b.Stock != nil && b.Stock.RefID != "" && b.Stock.RefType != "asset":
		return mcpStockRefs[b.Stock.RefType], b.Stock.RefID
	}
	return "", ""
}

func mcpBookingKind(kind string) bool { return kind == mcpProposalTime || kind == mcpProposalStock }

// mcpBookingMay: hat die Person (noch) alle Rechte des KI-Zugangs, unter denen der Vorschlag entstand?
func (h *Handler) mcpBookingMay(r *http.Request, b bookingProposal) bool {
	perms := []string{permMCPUse}
	if b.Area == "" { // eigene Zeit aus work_finish
		perms = append(perms, permMCPWork)
	}
	for _, key := range b.areas() {
		a, ok := mcpAreaByKey(key)
		if !ok {
			return false
		}
		perms = append(perms, a.Perm)
	}
	return !slices.ContainsFunc(perms, func(p string) bool { return !h.hasPerm(r, p) })
}

// mcpBookingAdd legt einen Vorschlag für die angemeldete Person an und benachrichtigt sie. link ist der Bezug
// („art:id“) oder leer. summary ohne Titel und Namen: Sie steht in der Liste, auch wenn die Sicht später fehlt.
func (h *Handler) mcpBookingAdd(r *http.Request, kind, link, summary string, p bookingProposal) (string, error) {
	fail := errors.New("Der Vorschlag konnte nicht gespeichert werden – bitte später erneut versuchen. Nichts gebucht.")
	tok, ok := mcpTokenFrom(r)
	if !ok {
		return "", fail
	}
	ctx, uid := r.Context(), getUser(r).ID
	payload, err := json.Marshal(p)
	if err != nil {
		return "", fail
	}
	var id, off string
	open := 0
	err = pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		// Schalter festhalten: Wer den Bereich gerade ausschaltet, soll auch diesen Vorschlag verwerfen
		for _, a := range p.areas() {
			var x int
			switch err := tx.QueryRow(ctx, `SELECT 1 FROM app_settings WHERE key = $1 AND value = '1' FOR SHARE`, mcpAreaKeyPrefix+a).Scan(&x); {
			case errors.Is(err, pgx.ErrNoRows):
				off = a
				return nil
			case err != nil:
				return err
			}
		}
		// Sperre auf die Person: zwei gleichzeitige Aufrufe zählen nacheinander
		if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1::uuid FOR UPDATE`, uid); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM mcp_proposals p WHERE p.user_id = $1::uuid AND p.kind = ANY($2) AND `+mcpBookingOpenSQL,
			uid, []string{mcpProposalTime, mcpProposalStock}).Scan(&open); err != nil {
			return err
		}
		if open >= mcpBookingMaxOpen {
			return nil
		}
		return tx.QueryRow(ctx, `INSERT INTO mcp_proposals (kind, user_id, payload, summary, link_ref, token_id, expires_at)
			VALUES ($1, $2::uuid, $3::jsonb, $4, $5, $6::uuid, now() + make_interval(hours => $7)) RETURNING id::text`,
			kind, uid, string(payload), summary, link, tok.ID, mcpBookingHours).Scan(&id)
	})
	if err != nil {
		componentLog("mcp").Error().Err(err).Str("art", kind).Msg("buchungsvorschlag speichern")
		return "", fail
	}
	if off != "" {
		return "", errors.New(mcpAreaOff(off))
	}
	if id == "" {
		return "", fmt.Errorf("Es warten schon %d Buchungsvorschläge – bitte die Person, sie im PDH unter „KI-Vorschläge“ zu bestätigen oder zu verwerfen. Nichts gebucht.", open)
	}
	h.systemNotify(context.WithoutCancel(ctx), []string{uid}, fmt.Sprintf("✨ Die KI hat eine Buchung (%s) vorbereitet. Bitte innerhalb von 24 Stunden bestätigen oder verwerfen: /ki-vorschlag/%s",
		mcpBookingName(kind), id))
	return id, nil
}

func mcpBookingName(kind string) string {
	if kind == mcpProposalStock {
		return "Material"
	}
	return "Zeit"
}

// mcpBookingOpen: offene Vorschläge der Person zu einem Bezug (link „art:id“) bzw. alle (link "").
func (h *Handler) mcpBookingOpen(ctx context.Context, uid, kind, link string) (map[string]bookingProposal, error) {
	rows, err := h.db.Query(ctx, `SELECT p.id::text, p.payload FROM mcp_proposals p WHERE p.user_id = $1::uuid AND p.kind = $2
		AND ($3 = '' OR p.link_ref = $3) AND `+mcpBookingOpenSQL, uid, kind, link)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bookingProposal{}
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var p bookingProposal
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		out[id] = p
	}
	return out, rows.Err()
}

// errBookingBroken: eine Prüfung ließ sich nicht ausführen – dann wird nichts gebucht.
var errBookingBroken = uiError("Die Buchung konnte nicht geprüft werden – bitte später erneut versuchen.")

// errBookingAgain: Seit dem Anzeigen gibt es dieselbe Buchung noch einmal – die Person bestätigt sie ausdrücklich.
var errBookingAgain = uiError("Seit dem Öffnen der Seite gab es dieselbe Buchung noch einmal. Ist sie trotzdem richtig, bestätige sie mit „Trotzdem buchen“.")

// mcpBookingSlots: Die Prüfungen in der Buchungstransaktion lesen über weitere Verbindungen. Höchstens vier
// Bestätigungen gleichzeitig, damit sie sich die Verbindungen nicht gegenseitig nehmen.
var mcpBookingSlots = make(chan struct{}, 4)

// mcpBookingClaim läuft als Erstes in der Buchungstransaktion: Es sperrt den Vorschlag, dann seinen Vorgang, und
// liest danach alles neu – Frist, KI-Zugang und Schalter (mcpBookingOpenSQL), die Person, ihre Rechte und ihre
// Stammabteilung. Die Anfrage kommt mit dem neuen Stand der Person zurück; die fachlichen Prüfungen
// (stockProposalCheck, timeProposalCheck) laufen damit noch einmal. errMCPProposalGone: schon gebucht,
// verworfen, abgelaufen, Zugang zurückgezogen oder Bereich ausgeschaltet.
//
// Auf die Rechte selbst gibt es keine Sperre: Ein Entzug im Augenblick nach dieser Prüfung zählt als später.
func (h *Handler) mcpBookingClaim(ctx context.Context, tx pgx.Tx, r *http.Request, p *mcpProposalRow) (*http.Request, error) {
	uid := getUser(r).ID
	broken := func(err error) error {
		componentLog("mcp").Error().Err(err).Str("vorschlag", p.ID).Msg("ki-vorschlag beim buchen prüfen")
		return errBookingBroken
	}
	var x int
	switch err := tx.QueryRow(ctx, `SELECT 1 FROM mcp_proposals WHERE id = $1::uuid AND user_id = $2::uuid AND applied_at IS NULL FOR UPDATE`, p.ID, uid).Scan(&x); {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, errMCPProposalGone
	case err != nil:
		return nil, broken(err)
	}
	if kind, id := p.Booking.record(); kind != "" {
		if err := inventory.LockRecord(ctx, tx, kind, id); err != nil {
			return nil, broken(err)
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE mcp_proposals p SET applied_at = clock_timestamp(), applied_by = $2::uuid
		WHERE p.id = $1::uuid AND p.user_id = $2::uuid AND `+mcpBookingOpenSQL, p.ID, uid)
	if err != nil {
		return nil, broken(err)
	}
	if tag.RowsAffected() != 1 {
		return nil, errMCPProposalGone
	}
	u, err := h.userByID(ctx, uid)
	switch {
	case errors.Is(err, pgx.ErrNoRows): // gesperrt oder Einsatz beendet
		return nil, errMCPProposalGone
	case err != nil:
		return nil, broken(err)
	}
	if err := h.rbac.RefreshCache(ctx); err != nil {
		return nil, broken(err)
	}
	adminHomeCacheClear()
	now := r.WithContext(context.WithValue(r.Context(), "user", u))
	if !h.mcpBookingMay(now, *p.Booking) {
		return nil, errBookingNoRight
	}
	return now, nil
}

var errBookingNoRight = uiError("Dir fehlt inzwischen das Recht für diesen Bereich des KI-Zugangs.")

// ── Seite ───────────────────────────────────────────────────

type bookingFact struct{ Label, Value string }

// bookingLine: eine Position eines Materialvorschlags.
type bookingLine struct {
	Part, Number, From, To, Qty string
	Before, After               string // frei jetzt → danach (leer = nicht anzeigen)
	Double                      bool   // dieselbe Buchung gab es in den letzten 24 Stunden schon
}

// MCPBookingData: Seite „KI-Vorschlag: Zeit/Material“ (mcp_booking.gohtml).
type MCPBookingData struct {
	BaseData
	P          *mcpProposalRow
	Kind       string
	Facts      []bookingFact
	Lines      []bookingLine
	People     []UserOption // „war dabei“, abwählbar
	Warnings   []string
	Seen       []string // gleiche Buchungen, die diese Seite zeigt; andere fragen beim Buchen noch einmal nach
	Problem    string   // warum es gerade nicht geht
	Error      string
	Pending    bool
	Expired    bool
	CanApply   bool
	CanDiscard bool
	CanList    bool
}

func (h *Handler) renderBookingProposal(w http.ResponseWriter, r *http.Request, p *mcpProposalRow, status int, errText string) {
	d := MCPBookingData{BaseData: h.baseData(r, "mcp-proposals", "KI-Vorschlag", "KI-Zugang (MCP)"), P: p, Kind: p.Kind,
		CanList: h.canOpenMCPProposals(r), Error: errText}
	d.Pending = p.AppliedAt == nil
	d.Expired = d.Pending && !p.Live
	d.CanDiscard = d.Pending
	var err error
	if p.Booking.Stock != nil {
		err = h.stockProposalView(r, p, &d)
	} else if p.Booking.Time != nil {
		err = h.timeProposalView(r, p, &d)
	}
	if err != nil && d.Pending && !d.Expired {
		d.Problem = err.Error()
	}
	if d.Pending && !d.Expired && !h.mcpBookingMay(r, *p.Booking) {
		d.Problem = tr(d.Lang, errBookingNoRight.Error())
	}
	d.CanApply = d.Pending && !d.Expired && d.Problem == ""
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
	}
	h.render(w, "mcp_booking", d)
}

// MCPBookingApplyWeb: POST /ki-vorschlag/{id}/buchen – nur die eigene Person, nur aus dem Browser (nie Schlüssel,
// App, Terminal, Leitstand oder Karte), ohne Kennwort: dieselbe Buchung geht im PDH auch ohne.
func (h *Handler) MCPBookingApplyWeb(w http.ResponseWriter, r *http.Request) {
	if foreignOrigin(r, h.mailConfig().PublicURL) || h.mcpDeleteSessionBlock(r) {
		http.Error(w, "Bestätigen geht nur angemeldet im Browser und nicht während einer Wartung des PDH.", http.StatusForbidden)
		return
	}
	formErr := r.ParseForm()
	p, ok := h.mcpProposalFromRequest(w, r)
	if !ok {
		return
	}
	if p.Booking == nil {
		http.Error(w, "Vorschlag nicht gefunden", http.StatusNotFound)
		return
	}
	lang := h.requestLang(r)
	switch {
	case p.AppliedAt != nil:
		h.renderBookingProposal(w, r, p, http.StatusConflict, tr(lang, "Der Vorschlag ist bereits gebucht."))
		return
	case !p.Live:
		h.renderBookingProposal(w, r, p, http.StatusGone, tr(lang, "Der Vorschlag gilt nicht mehr – bitte die KI einen neuen machen lassen."))
		return
	case !h.mcpBookingMay(r, *p.Booking):
		h.renderBookingProposal(w, r, p, http.StatusForbidden, "")
		return
	case formErr != nil || r.PostForm.Get("ganz") != "1": // „ganz“ steht am Ende des Formulars
		h.renderBookingProposal(w, r, p, http.StatusBadRequest, tr(lang, "Das Formular kam nicht vollständig an. Bitte noch einmal prüfen und buchen. Nichts gebucht."))
		return
	}
	select {
	case mcpBookingSlots <- struct{}{}:
		defer func() { <-mcpBookingSlots }()
	case <-r.Context().Done():
		return
	}
	var err error
	missing := 0
	if p.Booking.Stock != nil {
		err = h.applyStockProposal(r, p, r.PostForm["gesehen"])
	} else {
		missing, err = h.applyTimeProposal(r, p, r.PostForm["person"])
	}
	if errors.Is(err, errMCPProposalGone) { // zweites Fenster, Doppelklick, gerade abgelaufen
		const msg = "Der Vorschlag ist inzwischen gebucht, verworfen oder abgelaufen."
		if now, lerr := h.loadMCPProposal(r.Context(), p.ID); lerr == nil {
			h.renderBookingProposal(w, r, now, http.StatusConflict, tr(lang, msg))
			return
		}
		http.Error(w, tr(lang, msg), http.StatusConflict)
		return
	}
	if err != nil {
		text, none := trErr(lang, err), tr(lang, "Nichts gebucht.")
		if !strings.Contains(text, none) {
			text = strings.TrimSpace(text + " " + none)
		}
		h.renderBookingProposal(w, r, p, http.StatusConflict, text)
		return
	}
	componentLog("mcp").Info().Str("user", getUser(r).ID).Str("vorschlag", p.ID).Str("art", p.Kind).Msg("ki-vorschlag gebucht")
	msg := "booked"
	if missing > 0 {
		msg = "booked_part"
	}
	http.Redirect(w, r, mcpProposalsPath+"?tab=erledigt&msg="+msg, http.StatusSeeOther)
}

// mcpLang: Sprache der Texte, die Werkzeug und Seite gemeinsam haben – für die KI deutsch wie alle Werkzeuge, auf
// der Seite die der Person.
func (h *Handler) mcpLang(r *http.Request) string {
	if _, ok := mcpTokenFrom(r); ok {
		return defaultLang
	}
	return h.requestLang(r)
}

// mcpForeignReasons: Ablehnungen aus gemeinsamen Prüfungen (ResolveTimeTarget, checkBookTarget), die auf der Seite
// eines Vorschlags stehen können. Hier nur, damit sie in den Übersetzungen nicht fehlen.
var mcpForeignReasons = []error{
	uiError("Anlage nicht gefunden."), uiError("Anlage nicht gefunden"), uiError("IT-Asset nicht gefunden."),
	uiError("Keine Berechtigung für IT-Assets."), uiError("Dieses IT-Asset gehört zu einer anderen Abteilung."),
	uiError("Bitte beschreiben, woran gearbeitet wurde."), uiError("Für diese Anlage fehlt das Recht zum Buchen."),
	uiError("Beginn und Ende dürfen höchstens 5 Minuten in der Zukunft liegen."), uiError("Vorgang ungültig"),
}

func mcpClock(t time.Time) string { return t.In(workLocation).Format("15:04") }
