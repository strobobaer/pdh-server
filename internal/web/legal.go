package web

// Wissen › Rechtsquellen (Migration 283, Entscheidung F4): kleine Liste der Rechtsgrundlagen mit
// Fundstelle, Link, Abrufdatum, Kennzeichen (G/V/S/U) und Art.
//
//	GET  /rechtsquellen                Liste (legal.view), ?neu=1 bzw. ?edit=<id> mit Formular
//	POST /rechtsquellen[/{id}]         anlegen bzw. ändern (legal.edit)
//	POST /rechtsquellen/{id}/delete    endgültig löschen (legal.admin)
//
// Stand prüfen, Vorschläge und Erinnerungen: legal_updates.go.
//
// Die Liste gilt für das ganze Unternehmen: Ändern und Löschen verlangen das Recht überall
// (gateRules mit gateEverywhere und hier noch einmal).

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

const (
	legalNoView   = "Keine Berechtigung: Dafür brauchst du das Recht „Rechtskataster: ansehen“."
	legalNoEdit   = "Keine Berechtigung: Das Rechtskataster ändern darf, wer das Recht dafür in allen Abteilungen hat."
	legalNoDelete = "Keine Berechtigung: Löschen darf nur der Bereichsadministrator des Rechtskatasters."
)

const (
	permLegalView  = "legal.view"
	permLegalEdit  = "legal.edit"
	permLegalAdmin = "legal.admin"
)

type legalChoice struct{ Key, Label string }

// legalMarks: Kennzeichen der Quelle (Entwurf Abschnitt 5).
var legalMarks = []legalChoice{
	{"G", "G – Gesetzestext gelesen"},
	{"V", "V – Verwaltungsanweisung"},
	{"S", "S – Fachquelle"},
	{"U", "U – unsicher, Original nicht gelesen"},
}

var legalKinds = []legalChoice{
	{"gesetz", "Gesetz"}, {"verwaltung", "Verwaltung"}, {"praxis", "Praxisempfehlung"},
}

func legalLabel(list []legalChoice, key string) string {
	for _, c := range list {
		if c.Key == key {
			return c.Label
		}
	}
	return ""
}

type legalSource struct {
	ID, Key, Title, Citation, URL string
	Retrieved, RetrievedText      string // JJJJ-MM-TT und TT.MM.JJJJ
	Mark, Kind, KindLabel         string

	// Prüfung des Stands (legal_updates.go)
	Edition, CheckURL, CheckMode string
	Months                       int
	MonthsRaw                    string // Eingabe im Formular
	Entered                      bool   // aus dem Formular: Geleertes bleibt leer
	ResponsibleID, Responsible   string
	CheckedAt, FailedSince       *time.Time
	CreatedAt                    time.Time
	CheckedText, ReplacedBy      string
	OpenProposal                 bool

	// Rechtskataster (legal_register.go)
	InRegister                         bool // Formular des Katasters abgeschickt
	Grp, Summary, ValidFrom, ValidTo   string
	Applies, AppliesReason             string // open, yes, no
	AppliesText                        string // „am … von …“
	DutyCount, DutiesChanged           int
	MoreDuties                         bool   // betriebliche Pflichten, die die Person nicht sieht
	Seen                         string // Stand laut Quelle, solange „Ausgabe / Stand“ leer ist
	Status, StatusText           string
}

// LegalData: Seite „Rechtsquellen“.
type LegalData struct {
	BaseData
	Sources            []legalSource
	Kinds, Marks       []legalChoice
	CanEdit, CanDelete bool
	ShowForm           bool
	Form               legalSource
	Message, Error     string
	AutoOn             bool
	Proposals          []legalProposal
	History            []legalHistoryRow
	People             []UserOption
	ErrorField         string         // Name des beanstandeten Felds
	Register           *legalRegister // nur neuer Rahmen
}

// MonthsText: Wert des Formularfelds; beim Anlegen leer, bis jemand etwas einträgt.
func (s legalSource) MonthsText() string {
	if s.Entered || s.ID == "" {
		return s.MonthsRaw
	}
	return strconv.Itoa(s.Months)
}

func (h *Handler) canLegalView(r *http.Request) bool {
	return h.hasPerm(r, permLegalView) || h.hasPerm(r, permLegalEdit)
}

// parseLegalForm prüft die Eingaben; today (JJJJ-MM-TT) begrenzt das Abrufdatum. Die Eingaben
// stehen auch bei einem Fehler im Ergebnis, damit das Formular sie wieder zeigt.
func parseLegalForm(v url.Values, today string) (legalSource, error) {
	get := func(k string) string { return strings.TrimSpace(v.Get(k)) }
	s := legalSource{Title: get("title"), Citation: get("citation"), URL: get("url"),
		Retrieved: get("retrieved_on"), Mark: get("mark"), Kind: get("kind"),
		Edition: get("edition"), CheckURL: get("check_url"), CheckMode: get("check_mode"), ResponsibleID: get("responsible_id"),
		MonthsRaw: get("interval_months"), Entered: true}
	if s.CheckMode == "" {
		s.CheckMode = "manual"
	}
	months, merr := strconv.Atoi(s.MonthsRaw)
	if merr == nil {
		s.Months = months
	}
	readLegalRegister(v, &s)
	switch {
	case s.Title == "" || len([]rune(s.Title)) > 200:
		return s, inField("title", uiError("Bitte einen Titel angeben (höchstens 200 Zeichen)."))
	case len([]rune(s.Citation)) > 2000:
		return s, inField("citation", uiError("Die Fundstelle ist zu lang (höchstens 2000 Zeichen)."))
	case legalLabel(legalMarks, s.Mark) == "":
		return s, inField("mark", uiError("Bitte ein Kennzeichen wählen."))
	case v.Has("grp") && s.Kind == "": // das Kataster zeigt nur noch die Gruppe
		s.Kind = legalKindFor(get("grp"))
	case legalLabel(legalKinds, s.Kind) == "":
		return s, inField("kind", uiError("Bitte eine Art wählen."))
	}
	if s.URL != "" && !legalLink(s.URL, "http", "https") {
		return s, inField("url", uiError("Der Link muss mit https:// oder http:// beginnen."))
	}
	if len([]rune(s.Edition)) > legalMaxState {
		return s, inField("edition", uiError("Die Angabe zu Ausgabe/Stand ist zu lang (höchstens 1000 Zeichen)."))
	}
	if s.CheckMode != "manual" && s.CheckMode != "auto" {
		return s, inField("check_mode", uiError("Bitte eine Prüfart wählen."))
	}
	if s.ResponsibleID != "" && !uuidInPathRe.MatchString(s.ResponsibleID) {
		return s, inField("responsible_id", uiError("Bitte eine Person aus der Liste wählen."))
	}
	if s.CheckURL != "" && !legalLink(s.CheckURL, "https") {
		return s, inField("check_url", uiError("Die Prüfadresse muss mit https:// beginnen."))
	}
	if s.MonthsRaw == "" {
		s.Months = 12
		if s.CheckMode == "auto" {
			s.Months = 1
		}
	}
	if s.CheckMode == "auto" {
		if s.CheckURL == "" {
			s.CheckURL = s.URL
		}
		if _, ok := legalGIISlug(s.CheckURL); !ok {
			return s, inField("check_mode", uiError("Automatisch prüft das PDH nur Gesetze und Verordnungen bei www.gesetze-im-internet.de. Bitte „von Hand“ wählen."))
		}
	}
	if s.MonthsRaw != "" && (merr != nil || months < 1 || months > 120) {
		return s, inField("interval_months", uiError("Der Abstand der Prüfung ist eine Zahl von 1 bis 120 Monaten."))
	}
	if s.Retrieved != "" {
		d, err := time.Parse("2006-01-02", s.Retrieved)
		if err != nil || d.Format("2006-01-02") > today {
			return s, inField("retrieved_on", uiError("Bitte beim Abrufdatum einen Tag angeben, der nicht in der Zukunft liegt."))
		}
	}
	return s, checkLegalRegister(s)
}

// legalLink: brauchbare Adresse mit einem der Protokolle, ohne Anmeldedaten.
func legalLink(raw string, schemes ...string) bool {
	u, err := url.Parse(raw)
	return err == nil && len(raw) <= 2000 && slices.Contains(schemes, u.Scheme) && u.Hostname() != "" && u.User == nil
}

// legalSources: alle Vorschriften. Pflichten zählen nur, soweit die Person sie sieht; gibt es weitere, steht MoreDuties.
func (h *Handler) legalSources(r *http.Request, lang string, autoOn bool) ([]legalSource, error) {
	ctx := r.Context()
	sight, err := h.companySightFor(r)
	if err != nil {
		return nil, err
	}
	seen, args := sight.duties("ld", 1)
	rows, err := h.db.Query(ctx, `SELECT s.id::text, COALESCE(s.key, ''), s.title, s.citation, s.url,
		COALESCE(to_char(s.retrieved_on, 'YYYY-MM-DD'), ''), COALESCE(to_char(s.retrieved_on, 'DD.MM.YYYY'), ''), s.mark, s.kind,
		s.edition, s.check_url, s.check_mode, s.interval_months,
		COALESCE(s.responsible_id::text, ''), COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''),
		s.checked_at, s.failed_since, s.created_at, COALESCE(n.title, ''),
		EXISTS (SELECT 1 FROM legal_proposals p WHERE p.source_id = s.id AND p.status = 'open'),
		CASE WHEN s.check_mode = 'auto' AND s.edition = '' THEN s.seen_state ELSE '' END,
		s.grp, s.summary, COALESCE(to_char(s.valid_from, 'YYYY-MM-DD'), ''), COALESCE(to_char(s.valid_to, 'YYYY-MM-DD'), ''),
		s.applies, s.applies_reason, s.applies_at, COALESCE(TRIM(a.first_name || ' ' || a.last_name), ''),
		(SELECT count(*) FROM legal_duties ld WHERE ld.source_id = s.id AND `+seen+`),
		(SELECT count(*) FROM legal_duties ld WHERE ld.source_id = s.id AND ld.ended_at IS NULL AND `+legalDutyChangedSQL+` AND `+seen+`),
		EXISTS (SELECT 1 FROM legal_duties ld WHERE ld.source_id = s.id AND NOT `+seen+`)
		FROM legal_sources s
		LEFT JOIN users a ON a.id = s.applies_by
		LEFT JOIN users u ON u.id = s.responsible_id
		LEFT JOIN legal_sources n ON n.id = s.replaced_by
		ORDER BY s.title, s.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []legalSource
	now := time.Now()
	for rows.Next() {
		var s legalSource
		var appliesAt *time.Time
		var appliesBy string
		if err := rows.Scan(&s.ID, &s.Key, &s.Title, &s.Citation, &s.URL, &s.Retrieved, &s.RetrievedText, &s.Mark, &s.Kind,
			&s.Edition, &s.CheckURL, &s.CheckMode, &s.Months, &s.ResponsibleID, &s.Responsible,
			&s.CheckedAt, &s.FailedSince, &s.CreatedAt, &s.ReplacedBy, &s.OpenProposal, &s.Seen,
			&s.Grp, &s.Summary, &s.ValidFrom, &s.ValidTo, &s.Applies, &s.AppliesReason, &appliesAt, &appliesBy, &s.DutyCount, &s.DutiesChanged, &s.MoreDuties); err != nil {
			return nil, err
		}
		if appliesAt != nil {
			s.AppliesText = joinSub(legalDate(*appliesAt), appliesBy)
		}
		s.KindLabel = tr(lang, legalLabel(legalKinds, s.Kind))
		if s.CheckedAt != nil {
			s.CheckedText = legalDate(*s.CheckedAt)
		}
		s.Status = legalStatus(s, autoOn, now)
		s.StatusText = legalStatusText(lang, s)
		out = append(out, s)
	}
	return out, rows.Err()
}

// legalView: was die Seite zeigen soll. sel, form und duty kommen sonst aus der Adresse.
type legalView struct {
	sel    string       // offene Vorschrift
	form   *legalSource // Formular der Vorschrift (auch nach einem Fehler)
	editID string
	duty   *legalDuty // Formular einer Pflicht nach einem Fehler
	status int
	err    string
	field  string // beanstandetes Feld (inField)
}

// renderLegal zeigt die Liste; form != nil zeigt dazu das Formular (auch nach einem Fehler).
func (h *Handler) renderLegal(w http.ResponseWriter, r *http.Request, form *legalSource, editID string, status int, err error) {
	h.renderLegalPage(w, r, legalView{sel: editID, form: form, editID: editID, status: status, err: tr(h.requestLang(r), plainErr(err)), field: errField(err)})
}

func (h *Handler) renderLegalPage(w http.ResponseWriter, r *http.Request, v legalView) {
	form, editID, status, errText := v.form, v.editID, v.status, v.err
	if status == 0 {
		status = http.StatusOK
	}
	lang := h.requestLang(r)
	d := LegalData{BaseData: h.baseData(r, "legal", "Rechtskataster", "Wissen"), Kinds: legalKinds, Marks: legalMarks,
		CanEdit: h.hasPermEverywhere(r, permLegalEdit), CanDelete: h.hasPermEverywhere(r, permLegalAdmin), Error: errText, ErrorField: v.field}
	d.BaseData.LegalEditAll = d.CanEdit // Menüband (page_actions.go)
	switch r.URL.Query().Get("ok") {
	case "saved":
		d.Message = tr(lang, "Gespeichert.")
	case "deleted":
		d.Message = tr(lang, "Gelöscht.")
	case "accepted":
		d.Message = tr(lang, "Übernommen.")
	case "rejected":
		d.Message = tr(lang, "Verworfen.")
	case "checked":
		d.Message = tr(lang, "Als geprüft vermerkt.")
	case "angewendet":
		d.Message = legalAppliedText(lang, r.URL.Query())
	}
	ctx := r.Context()
	d.AutoOn = h.legalAutoOn(ctx)
	var err error
	if d.Sources, err = h.legalSources(r, lang, d.AutoOn); err == nil {
		d.Proposals, err = h.legalProposals(ctx, lang)
	}
	if err == nil {
		d.History, err = h.legalHistory(ctx, "")
	}
	if err == nil && d.CanEdit {
		d.People, err = h.legalPeople(ctx)
	}
	if err != nil {
		componentLog("rechtsquellen").Error().Err(err).Msg("liste lesen")
		d.Error = tr(lang, "Die Rechtsquellen konnten nicht gelesen werden. Bitte später erneut versuchen.")
	}
	if form == nil && d.CanEdit {
		if id := r.URL.Query().Get("edit"); id != "" {
			for i := range d.Sources {
				if d.Sources[i].ID == id {
					form, editID = &d.Sources[i], id
				}
			}
		} else if r.URL.Query().Get("neu") == "1" {
			form = &legalSource{Retrieved: time.Now().In(workLocation).Format("2006-01-02"), Mark: "S", Kind: "praxis", CheckMode: "manual", Months: 12}
			if g := r.URL.Query().Get("gruppe"); d.NewFrame && legalGroupLabel(g) != "" {
				form.Grp = g
			}
		}
	}
	if form != nil && d.CanEdit {
		d.ShowForm, d.Form = true, *form
		d.Form.ID = editID
	}
	if d.NewFrame && err == nil {
		h.fillLegalRegister(r, &d, v)
	}
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
	}
	h.render(w, "legal", d)
}

// LegalPage: GET /rechtsquellen
func (h *Handler) LegalPage(w http.ResponseWriter, r *http.Request) {
	if !h.canLegalView(r) {
		http.Error(w, tr(h.requestLang(r), legalNoView), http.StatusForbidden)
		return
	}
	if r.URL.Query().Get("export") == "csv" {
		h.legalCSV(w, r, h.requestLang(r))
		return
	}
	h.renderLegalPage(w, r, legalView{})
}

// LegalSaveWeb: POST /rechtsquellen und /rechtsquellen/{id}
func (h *Handler) LegalSaveWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.hasPermEverywhere(r, permLegalEdit) {
		http.Error(w, tr(lang, legalNoEdit), http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	if id != "" && !uuidInPathRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Formular konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	s, err := parseLegalForm(r.PostForm, time.Now().In(workLocation).Format("2006-01-02"))
	if err != nil {
		h.renderLegal(w, r, &s, id, http.StatusBadRequest, err)
		return
	}
	var by any
	if u := getUser(r); u.ID != "" {
		by = u.ID
	}
	args := []any{s.Title, s.Citation, s.URL, s.Retrieved, s.Mark, s.Kind, by,
		s.Edition, s.CheckURL, s.CheckMode, s.Months, s.ResponsibleID}
	action, message, oldEdition := "create", "Angelegt: "+s.Title, ""
	if id == "" {
		err = pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
			var newID string
			if err := tx.QueryRow(r.Context(), `INSERT INTO legal_sources (title, citation, url, retrieved_on, mark, kind, updated_by,
				edition, check_url, check_mode, interval_months, responsible_id, hand_edited, grp)
			VALUES ($1, $2, $3, NULLIF($4, '')::date, $5, $6, $7::uuid, $8, $9, $10, $11, NULLIF($12, '')::uuid, TRUE, $13)
			RETURNING id::text`, append(args, legalGroupFor("", s.Kind))...).Scan(&newID); err != nil {
				return err
			}
			if err := legalRegisterWrite(r.Context(), tx, newID, s); err != nil {
				return err
			}
			id = newID
			return nil
		})
	} else {
		action, message = "update", "Bearbeitet: "+s.Title
		oldEdition, err = h.legalUpdate(r.Context(), id, s, args)
		if errors.Is(err, pgx.ErrNoRows) {
			err = uiError("Diesen Eintrag gibt es nicht mehr.")
		}
	}
	if err == nil {
		from, to := "", ""
		if oldEdition != s.Edition {
			from, to = oldEdition, s.Edition
		}
		h.addHistory(r.Context(), legalRefType, id, action, "Stand", from, to, message, getUser(r).ID)
	}
	if err != nil {
		h.renderLegal(w, r, &s, id, http.StatusConflict, err)
		return
	}
	to := legalURL + "?ok=saved"
	if s.InRegister {
		to = legalURL + "?id=" + id + "&ok=saved"
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// legalUpdate speichert einen bestehenden Eintrag und liefert den bisherigen Stand. Eine andere
// Prüfadresse oder Prüfart beginnt von vorn. Dann und bei von Hand geändertem Stand sind offene
// Funde dazu überholt, eine automatische Quelle wird bald neu geprüft.
func (h *Handler) legalUpdate(ctx context.Context, id string, s legalSource, args []any) (string, error) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	// Erst sperren, dann in neuen Anweisungen schreiben: So ist auch ein Fund sichtbar, den der
	// Prüflauf unter seiner Sperre gerade angelegt hat.
	var edition, checkURL, mode string
	if err := tx.QueryRow(ctx, `SELECT edition, check_url, check_mode FROM legal_sources WHERE id = $1::uuid FOR UPDATE`, id).
		Scan(&edition, &checkURL, &mode); err != nil {
		return "", err
	}
	restart := checkURL != s.CheckURL || mode != s.CheckMode
	recheck := restart || (s.CheckMode == "auto" && edition != s.Edition)
	if restart || edition != s.Edition {
		if _, err := tx.Exec(ctx, `UPDATE legal_proposals SET status = 'superseded', decided_at = now()
			WHERE source_id = $1::uuid AND origin = 'check' AND status = 'open'`, id); err != nil {
			return "", err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE legal_sources s SET title = $1::text, citation = $2::text, url = $3::text,
			retrieved_on = NULLIF($4, '')::date, mark = $5::text, kind = $6::text, updated_by = $7::uuid, updated_at = now(),
			edition = $8::text, check_url = $9::text, check_mode = $10::text, interval_months = $11, responsible_id = NULLIF($12, '')::uuid,
			hand_edited = s.hand_edited OR (s.title, s.citation, s.url, s.edition, s.mark, s.kind)
				IS DISTINCT FROM ($1::text, $2::text, $3::text, $8::text, $5::text, $6::text),
			seen_state   = CASE WHEN $14::boolean THEN '' ELSE s.seen_state END,
			checked_at   = CASE WHEN $15::boolean THEN NULL ELSE s.checked_at END,
			tried_at     = CASE WHEN $15::boolean THEN NULL ELSE s.tried_at END,
			failed_since = CASE WHEN $15::boolean THEN NULL ELSE s.failed_since END,
			reminded_on = NULL
		WHERE s.id = $13::uuid`, append(args, id, restart, recheck)...); err != nil {
		return "", err
	}
	if err := legalRegisterWrite(ctx, tx, id, s); err != nil {
		return "", err
	}
	return edition, tx.Commit(ctx)
}

// LegalDeleteWeb: POST /rechtsquellen/{id}/delete
func (h *Handler) LegalDeleteWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.hasPermEverywhere(r, permLegalAdmin) {
		http.Error(w, tr(lang, legalNoDelete), http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	if !uuidInPathRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	may, err := h.legalDeleteDepts(r, id)
	if err == nil {
		err = h.legalDeleteSource(r.Context(), id, may, getUser(r).ID)
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		h.renderLegal(w, r, nil, "", http.StatusConflict, err)
		return
	}
	http.Redirect(w, r, "/rechtsquellen?ok=deleted", http.StatusSeeOther)
}
