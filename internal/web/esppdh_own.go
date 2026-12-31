package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/esppdh"
)

// Eigene ESPPDH-Vorlagen (/import/esppdh/vorlagen, nur neuer Rahmen). Was eine eigene Vorlage festlegen darf und was immer aus
// der mitgelieferten Grundlage kommt, steht in internal/modules/esppdh/own.go. Ein Entwurf steht nie im Assistenten; erst
// „Freigeben“ macht daraus eine unveränderliche Fassung. Geräte behalten ihre Fassung.
//
//	GET  /import/esppdh/vorlagen                   Liste (esppdh.view)
//	POST /import/esppdh/vorlagen                   neuer Entwurf (esppdh.templates überall)
//	GET  /import/esppdh/vorlagen/{id}              Vorlage ansehen, mit dem Recht bearbeiten
//	POST /import/esppdh/vorlagen/{id}              Entwurf speichern
//	POST /import/esppdh/vorlagen/{id}/freigeben    Entwurf als neue Fassung freigeben
//	POST /import/esppdh/vorlagen/{id}/verwerfen    offenen Entwurf einer freigegebenen Vorlage verwerfen
//	POST /import/esppdh/vorlagen/{id}/anbieten     zurückziehen (on=0) oder wieder anbieten (on=1)
//	POST /import/esppdh/vorlagen/{id}/delete       nie freigegebene Vorlage löschen (esppdh.admin überall)

// permESPTemplates: eigene Vorlagen anlegen und freigeben (Migration 701).
const permESPTemplates = "esppdh.templates"

const esppdhOwnURL = "/import/esppdh/vorlagen"

// esppdhOwnRow: Zeile aus esppdh_templates.
type esppdhOwnRow struct {
	ID, Key    string
	Draft      *esppdh.Own
	Released   *esppdh.Own // letzte freigegebene Fassung
	Rev        int
	Version    int
	RetiredAt  *time.Time
	ByCopilot  bool
	UpdatedBy  string
	UpdatedAt  time.Time
	ReleasedBy string
	ReleasedAt *time.Time
	Devices    int    // Geräte aus dieser Vorlage, die die Person sieht
	Broken     string // warum die freigegebene Fassung nicht mehr geht ("" = geht)
}

// Shown: Entwurf, sonst die freigegebene Fassung.
func (t esppdhOwnRow) Shown() esppdh.Own {
	if t.Draft != nil {
		return *t.Draft
	}
	if t.Released != nil {
		return *t.Released
	}
	return esppdh.Own{}
}

func (t esppdhOwnRow) Offered() bool { return t.Version > 0 && t.RetiredAt == nil }

var esppdhOwnSelect = `SELECT o.id::text, o.key, o.draft, v.body, o.rev, o.version, o.retired_at, o.by_copilot, ` + esppdhNameSQL("o.updated_by") + `, o.updated_at,
		` + esppdhNameSQL("v.released_by") + `, v.released_at
	FROM esppdh_templates o LEFT JOIN esppdh_template_versions v ON v.template_id = o.id AND v.version = o.version`

func esppdhOwnScan(row pgx.CollectableRow) (t esppdhOwnRow, err error) {
	err = row.Scan(&t.ID, &t.Key, &t.Draft, &t.Released, &t.Rev, &t.Version, &t.RetiredAt, &t.ByCopilot, &t.UpdatedBy, &t.UpdatedAt, &t.ReleasedBy, &t.ReleasedAt)
	if err == nil && t.Released != nil {
		_, msgs := t.Released.Compose(t.Key, t.Version)
		t.Broken = strings.Join(msgs, " ")
	}
	return t, err
}

func esppdhOwnRows(ctx context.Context, q esppdhQuerier, where string, args ...any) ([]esppdhOwnRow, error) {
	rows, err := q.Query(ctx, esppdhOwnSelect+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, esppdhOwnScan)
}

// esppdhOwnDevices zählt die Geräte je Vorlage, die die Person sieht – wie viele es in fremden Abteilungen gibt, verrät die Seite nicht.
func (h *Handler) esppdhOwnDevices(r *http.Request, rows []esppdhOwnRow) error {
	allowed := h.scopeAllowedIDs(r, esppdhRef)
	q, err := h.db.Query(r.Context(), `SELECT id::text, template_key FROM esppdh_devices WHERE template_key LIKE 'eigene-%'`)
	if err != nil {
		return err
	}
	defer q.Close()
	n := map[string]int{}
	for q.Next() {
		var id, key string
		if err := q.Scan(&id, &key); err != nil {
			return err
		}
		if allowed.OK(id) {
			n[key]++
		}
	}
	for i := range rows {
		rows[i].Devices = n[rows[i].Key]
	}
	return q.Err()
}

// esppdhTemplates: alle Vorlagen für den Assistenten – die mitgelieferten, dahinter die freigegebenen eigenen. Eine eigene, die
// nicht mehr zu ihrer Grundlage passt, fehlt hier; ihre Seite nennt den Grund.
func (h *Handler) esppdhTemplates(ctx context.Context) ([]esppdh.Template, error) {
	base, err := esppdh.Templates()
	if err != nil {
		return nil, err
	}
	out := append([]esppdh.Template{}, base...)
	if h.db == nil {
		return out, nil
	}
	own, err := esppdhOwnRows(ctx, h.db, ` WHERE o.version > 0 AND o.retired_at IS NULL ORDER BY v.body->>'name', o.key`)
	if err != nil {
		return nil, err
	}
	for _, o := range own {
		if t, msgs := o.Released.Compose(o.Key, o.Version); len(msgs) == 0 {
			out = append(out, t)
		}
	}
	return out, nil
}

// esppdhEverywhere: Das Recht gilt überall. Eigene Vorlagen stehen allen Abteilungen zur Wahl; ein Recht nur in einer
// Abteilung (auch die Grenze der Stammabteilung eines Administrators) genügt deshalb nicht.
func (h *Handler) esppdhEverywhere(r *http.Request, perm string) bool {
	if !h.esppdhCan(r, perm, "") {
		return false
	}
	if h.hasPermHook != nil {
		return true
	}
	u := getUser(r)
	if u == nil {
		return false
	}
	all, _, ok, err := h.permScopeOf(r.Context(), u, perm)
	return err == nil && ok && all
}

// ── Seiten ───────────────────────────────────────────────────

type esppdhOwnQuestion struct {
	esppdh.Question
	Value  string
	Fixed  bool
	CanFix bool
}

type ESPPDHOwnData struct {
	BaseData
	Rows     []esppdhOwnRow
	Bases    []esppdh.Template
	CanWrite bool
	CanDel   bool
	PartOnly bool // das Recht gibt es, aber nur in einer Abteilung
	NewName  string
	NewBase  string
	Notice   string
	Errs     []string

	// eine Vorlage
	One       bool
	O         esppdhOwnRow
	F         esppdh.Own
	Calc      esppdh.OwnCalc
	Base      esppdh.Template
	T         esppdh.Template // zusammengebaut
	Buy       []esppdh.Part   // Einkaufsliste der Grundlage mit den Angaben dieser Vorlage
	Problems  []string
	Unsaved   bool // die Seite zeigt Eingaben, die nicht gespeichert sind
	Questions []esppdhOwnQuestion
	NoCalc    string // warum keine Rechnung geht
	Main      esppdh.TemplateValue
	DangerTxt string
	StepsTxt  string
	PartsTxt  string
}

var esppdhOwnNotices = map[string]string{
	"new":      "Entwurf angelegt. Ergänzen, speichern und dann freigeben.",
	"saved":    "Entwurf gespeichert. Im Assistenten steht er erst nach dem Freigeben.",
	"released": "Freigegeben. Die Vorlage steht jetzt unter „Aus Vorlage“.",
	"dropped":  "Entwurf verworfen. Es gilt die freigegebene Fassung.",
	"off":      "Zurückgezogen. Neue Geräte lassen sich damit nicht mehr anlegen, vorhandene bleiben.",
	"on":       "Die Vorlage steht wieder unter „Aus Vorlage“.",
	"deleted":  "Vorlage gelöscht.",
}

const errEsppdhOwnMoved = "Die Vorlage wurde inzwischen geändert. Bitte die Seite neu laden und noch einmal versuchen."

// EsppdhOwnPage: GET /import/esppdh/vorlagen und …/{id}.
func (h *Handler) EsppdhOwnPage(w http.ResponseWriter, r *http.Request) {
	if !h.esppdhCanSee(r, "") {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if !h.newFrameFor(r) {
		http.Redirect(w, r, "/import/esppdh", http.StatusSeeOther)
		return
	}
	h.esppdhOwnRender(w, r, ESPPDHOwnData{Notice: esppdhOwnNotices[r.URL.Query().Get("n")]}, chi.URLParam(r, "id"), nil)
}

// esppdhOwnRender zeichnet Liste (id leer) oder Vorlage; edited = Eingaben nach einem Fehler.
func (h *Handler) esppdhOwnRender(w http.ResponseWriter, r *http.Request, d ESPPDHOwnData, id string, edited *esppdh.Own) {
	ctx := r.Context()
	d.BaseData = h.baseData(r, "esppdh", "Eigene Vorlagen", "Import")
	d.CanWrite, d.CanDel = h.esppdhEverywhere(r, permESPTemplates), h.esppdhEverywhere(r, permESPAdmin)
	d.PartOnly = !d.CanWrite && h.esppdhCan(r, permESPTemplates, "")
	d.Bases, _ = esppdh.Templates()
	failed := func(err error) {
		componentLog("esppdh").Error().Err(err).Msg("eigene vorlagen lesen")
		http.Error(w, "Die Vorlagen konnten nicht gelesen werden", http.StatusInternalServerError)
	}
	if id == "" {
		where := ` ORDER BY COALESCE(o.draft, v.body)->>'name', o.key`
		if !d.CanWrite { // Entwürfe sieht nur, wer sie bearbeiten darf
			where = ` WHERE o.version > 0` + where
		}
		rows, err := esppdhOwnRows(ctx, h.db, where)
		if err != nil {
			failed(err)
			return
		}
		if err := h.esppdhOwnDevices(r, rows); err != nil {
			failed(err)
			return
		}
		if !d.CanWrite {
			for i := range rows {
				rows[i].Draft = nil
			}
		}
		d.Rows = rows
	} else {
		o, err := esppdhOwnOne(ctx, h.db, id)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && o.Version == 0 && !d.CanWrite) {
			http.Error(w, "Diese Vorlage gibt es nicht", http.StatusNotFound)
			return
		}
		if err != nil {
			failed(err)
			return
		}
		one := []esppdhOwnRow{o}
		if err := h.esppdhOwnDevices(r, one); err != nil {
			failed(err)
			return
		}
		o = one[0]
		if !d.CanWrite {
			o.Draft = nil
		}
		d.One, d.O, d.F = true, o, o.Shown()
		if edited != nil {
			d.Unsaved = true
			d.F, d.O.Rev = *edited, esppdhRev(r) // gesehener Stand bleibt: noch einmal „Speichern“ überschreibt nie fremde Änderungen
		}
		d.fill()
	}
	if h.faults != nil && h.faults.Copilot().CanUseTools() { // die Copilot-Seitenleiste kennt die Seite (esppdh_copilot.go)
		d.CopilotConn, d.CopilotNoWeb = proposalESPPDH, true
		if d.CanWrite {
			d.CopilotHint = tr(d.Lang, "Zum Beispiel: „Ich will den Inhalt eines stehenden Tanks mit 1 m Durchmesser in Litern sehen.“ Der Copilot schlägt eine Vorlage vor, freigeben musst du sie selbst.")
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	attachAreaBand(&d.BaseData, "esppdh", tplListe, areaStd{None: true})
	h.render(w, "esppdh_own", d)
}

// fill ergänzt, was die Seite einer Vorlage zeigt.
func (d *ESPPDHOwnData) fill() {
	d.Base, _ = esppdh.TemplateByKey(d.F.Base)
	d.T, d.Problems = d.F.Compose(d.O.Key, d.O.Version+1)
	d.Buy = d.T.BuyParts(d.T.Defaults())
	d.NoCalc = d.Base.CalcProblem()
	d.Calc.Decimals = 2
	if d.F.Calc != nil {
		d.Calc = *d.F.Calc
	}
	for _, v := range d.Base.Values {
		if v.Key == d.Base.Main {
			d.Main = v
		}
	}
	for _, q := range d.Base.Questions {
		a, has := d.F.Answers[q.Name()]
		x := esppdhOwnQuestion{Question: q, Value: q.Default, Fixed: a.Fixed, CanFix: q.CanFix()}
		if has {
			x.Value = a.Value
		}
		d.Questions = append(d.Questions, x)
	}
	d.DangerTxt, d.StepsTxt = strings.Join(d.F.Danger, "\n"), strings.Join(d.F.Steps, "\n")
	var parts []string
	for _, p := range d.F.Parts {
		s := p.Qty + " | " + p.Name
		if p.Note != "" {
			s += " | " + p.Note
		}
		parts = append(parts, s)
	}
	d.PartsTxt = strings.Join(parts, "\n")
}

func esppdhOwnOne(ctx context.Context, q esppdhQuerier, id string) (esppdhOwnRow, error) {
	if !meterUUIDRe.MatchString(id) {
		return esppdhOwnRow{}, pgx.ErrNoRows
	}
	rows, err := esppdhOwnRows(ctx, q, ` WHERE o.id = $1::uuid`, id)
	if err == nil && len(rows) == 0 {
		err = pgx.ErrNoRows
	}
	if err != nil {
		return esppdhOwnRow{}, err
	}
	return rows[0], nil
}

// esppdhOwnFromForm liest das Formular einer Vorlage; die Grundlage base steht fest.
func esppdhOwnFromForm(r *http.Request, base string) esppdh.Own {
	val := func(k string) string { return r.PostFormValue(k) }
	o := esppdh.Own{Base: base, Name: val("name"), Measures: val("measures"), Needs: val("needs"), Check: val("check"), Min: val("limit_min"), Max: val("limit_max"),
		Danger: strings.Split(val("danger"), "\n"), Steps: strings.Split(val("steps"), "\n"), Answers: map[string]esppdh.OwnAnswer{}}
	if t, ok := esppdh.TemplateByKey(base); ok {
		for _, q := range t.Questions {
			if !r.PostForm.Has("a_" + q.Name()) {
				continue
			}
			a := esppdh.OwnAnswer{Value: strings.TrimSpace(val("a_" + q.Name())), Fixed: q.CanFix() && val("f_"+q.Name()) == "on"}
			if a.Fixed || a.Value != q.Default { // sonst gilt weiter die Vorgabe der Grundlage
				o.Answers[q.Name()] = a
			}
		}
	}
	for _, line := range strings.Split(val("parts"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.SplitN(line, "|", 3)
		p := esppdh.OwnPart{Qty: "1", Name: f[0]} // ohne Striche: nur die Bezeichnung
		if len(f) > 1 {
			p.Qty, p.Name = f[0], f[1]
		}
		if len(f) > 2 {
			p.Note = f[2]
		}
		o.Parts = append(o.Parts, p)
	}
	if val("calc_label") != "" || val("calc_formula") != "" {
		dec, err := strconv.Atoi(strings.TrimSpace(val("calc_decimals")))
		if err != nil {
			dec = 2
			if strings.TrimSpace(val("calc_decimals")) != "" {
				dec = -1 // Compose meldet es
			}
		}
		o.Calc = &esppdh.OwnCalc{Label: val("calc_label"), Unit: val("calc_unit"), Decimals: dec, Formula: val("calc_formula")}
	}
	o.Clean()
	return o
}

// ── Aktionen ─────────────────────────────────────────────────

// esppdhOwnAction: Recht und Kennung; ok falsch = Antwort ist geschrieben.
func (h *Handler) esppdhOwnAction(w http.ResponseWriter, r *http.Request, perm string) (id string, ok bool) {
	if !h.esppdhEverywhere(r, perm) {
		http.Error(w, "Dafür brauchst du das Recht in allen Abteilungen: Eigene Vorlagen gelten für den ganzen Betrieb.", http.StatusForbidden)
		return "", false
	}
	_ = r.ParseForm()
	id = chi.URLParam(r, "id")
	if id != "" && !meterUUIDRe.MatchString(id) {
		http.Error(w, "Diese Vorlage gibt es nicht", http.StatusNotFound)
		return "", false
	}
	return id, true
}

func (h *Handler) esppdhOwnFail(w http.ResponseWriter, err error) {
	componentLog("esppdh").Error().Err(err).Msg("eigene vorlage speichern")
	http.Error(w, "Die Vorlage konnte nicht gespeichert werden. Näheres steht im Server-Protokoll.", http.StatusInternalServerError)
}

// esppdhOwnInsert legt einen Entwurf an.
func esppdhOwnInsert(ctx context.Context, q esppdhQuerier, o esppdh.Own, byCopilot bool, uid string) (id string, err error) {
	raw, err := json.Marshal(o)
	if err != nil {
		return "", err
	}
	key := "eigene-" + strings.ReplaceAll(uuid.NewString(), "-", "")[20:]
	err = q.QueryRow(ctx, `INSERT INTO esppdh_templates (key, draft, by_copilot, created_by, updated_by)
		VALUES ($1, $2::jsonb, $3, NULLIF($4, '')::uuid, NULLIF($4, '')::uuid) RETURNING id::text`, key, string(raw), byCopilot, uid).Scan(&id)
	return id, err
}

// EsppdhOwnCreateWeb: POST /import/esppdh/vorlagen – neuer Entwurf auf einer Grundlage.
func (h *Handler) EsppdhOwnCreateWeb(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.esppdhOwnAction(w, r, permESPTemplates); !ok {
		return
	}
	name, base := strings.TrimSpace(r.PostFormValue("name")), r.PostFormValue("base")
	t, ok := esppdh.TemplateByKey(base)
	o := esppdh.Own{Base: base, Name: name, Measures: t.Measures}
	o.Clean()
	var errs []string
	if !ok {
		errs = append(errs, "Grundlage: bitte eine aus der Liste wählen.")
	} else {
		_, errs = o.Compose("eigene-neu", 1)
	}
	if len(errs) > 0 {
		h.esppdhOwnRender(w, r, ESPPDHOwnData{Errs: errs, NewName: name, NewBase: base}, "", nil)
		return
	}
	id, err := esppdhOwnInsert(r.Context(), h.db, o, false, getUser(r).ID)
	if err != nil {
		h.esppdhOwnFail(w, err)
		return
	}
	http.Redirect(w, r, esppdhOwnURL+"/"+id+"?n=new", http.StatusSeeOther)
}

// EsppdhOwnSaveWeb: POST /import/esppdh/vorlagen/{id} – Entwurf speichern. Unfertiges darf gespeichert werden; die Seite nennt,
// was vor dem Freigeben noch fehlt. Nur ein Name muss sein.
func (h *Handler) EsppdhOwnSaveWeb(w http.ResponseWriter, r *http.Request) {
	id, ok := h.esppdhOwnAction(w, r, permESPTemplates)
	if !ok {
		return
	}
	ctx := r.Context()
	cur, err := esppdhOwnOne(ctx, h.db, id)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "Diese Vorlage gibt es nicht", http.StatusNotFound)
		return
	}
	if err != nil {
		h.esppdhOwnFail(w, err)
		return
	}
	o := esppdhOwnFromForm(r, cur.Shown().Base)
	fail := func(msg string) {
		h.esppdhOwnRender(w, r, ESPPDHOwnData{Errs: []string{msg}}, id, &o)
	}
	raw, err := json.Marshal(o)
	if err != nil {
		h.esppdhOwnFail(w, err)
		return
	}
	switch {
	case len(o.Name) < 3:
		fail("Name: bitte ausfüllen (mindestens 3 Zeichen).")
		return
	case len(raw) > 40000:
		fail("Die Vorlage ist zu lang. Bitte Texte kürzen.")
		return
	}
	tag, err := h.db.Exec(ctx, `UPDATE esppdh_templates SET draft = $2::jsonb, rev = rev + 1, updated_by = $3::uuid, updated_at = now()
		WHERE id = $1::uuid AND rev = $4`, id, string(raw), getUser(r).ID, esppdhRev(r))
	if err != nil {
		h.esppdhOwnFail(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		fail(errEsppdhOwnMoved)
		return
	}
	http.Redirect(w, r, esppdhOwnURL+"/"+id+"?n=saved", http.StatusSeeOther)
}

// esppdhRev: gesehener Stand (fehlt er, passt er nie).
func esppdhRev(r *http.Request) int {
	n, err := strconv.Atoi(r.PostFormValue("rev"))
	if err != nil {
		return -1
	}
	return n
}

// EsppdhOwnReleaseWeb: POST …/{id}/freigeben – der gezeigte Entwurf wird zur nächsten Fassung.
func (h *Handler) EsppdhOwnReleaseWeb(w http.ResponseWriter, r *http.Request) {
	id, ok := h.esppdhOwnAction(w, r, permESPTemplates)
	if !ok {
		return
	}
	ctx := r.Context()
	fail := func(msgs ...string) { h.esppdhOwnRender(w, r, ESPPDHOwnData{Errs: msgs}, id, nil) }
	if r.PostFormValue("checked") != "on" {
		fail("Bitte bestätigen, dass du die Vorlage geprüft hast.")
		return
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		h.esppdhOwnFail(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT 1 FROM esppdh_templates WHERE id = $1::uuid FOR UPDATE`, id); err != nil {
		h.esppdhOwnFail(w, err)
		return
	}
	o, err := esppdhOwnOne(ctx, tx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "Diese Vorlage gibt es nicht", http.StatusNotFound)
		return
	}
	if err != nil {
		h.esppdhOwnFail(w, err)
		return
	}
	if o.Draft == nil || o.Rev != esppdhRev(r) {
		_ = tx.Rollback(ctx)
		fail(errEsppdhOwnMoved)
		return
	}
	if _, msgs := o.Draft.Compose(o.Key, o.Version+1); len(msgs) > 0 {
		_ = tx.Rollback(ctx)
		fail(msgs...)
		return
	}
	uid := getUser(r).ID
	_, err = tx.Exec(ctx, `INSERT INTO esppdh_template_versions (template_id, version, body, released_by)
		SELECT id, version + 1, draft, $2::uuid FROM esppdh_templates WHERE id = $1::uuid`, id, uid)
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE esppdh_templates SET version = version + 1, draft = NULL, by_copilot = FALSE, rev = rev + 1, retired_at = NULL,
			updated_by = $2::uuid, updated_at = now() WHERE id = $1::uuid`, id, uid)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		h.esppdhOwnFail(w, err)
		return
	}
	componentLog("esppdh").Info().Str("benutzer", uid).Str("vorlage", o.Key).Int("fassung", o.Version+1).Msg("eigene vorlage freigegeben")
	http.Redirect(w, r, esppdhOwnURL+"/"+id+"?n=released", http.StatusSeeOther)
}

// esppdhOwnChange: kleine Änderung mit gesehenem Stand; sql bekommt $1 Vorlage, $2 Stand, $3 Person.
func (h *Handler) esppdhOwnChange(w http.ResponseWriter, r *http.Request, id, sql, notice string) {
	tag, err := h.db.Exec(r.Context(), sql, id, esppdhRev(r), getUser(r).ID)
	if err != nil {
		h.esppdhOwnFail(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		h.esppdhOwnRender(w, r, ESPPDHOwnData{Errs: []string{errEsppdhOwnMoved}}, id, nil)
		return
	}
	http.Redirect(w, r, esppdhOwnURL+"/"+id+"?n="+notice, http.StatusSeeOther)
}

// EsppdhOwnDropWeb: POST …/{id}/verwerfen – nur der Entwurf; die freigegebene Fassung bleibt.
func (h *Handler) EsppdhOwnDropWeb(w http.ResponseWriter, r *http.Request) {
	if id, ok := h.esppdhOwnAction(w, r, permESPTemplates); ok {
		h.esppdhOwnChange(w, r, id, `UPDATE esppdh_templates SET draft = NULL, by_copilot = FALSE, rev = rev + 1, updated_by = $3::uuid, updated_at = now()
			WHERE id = $1::uuid AND rev = $2 AND version > 0`, "dropped")
	}
}

// EsppdhOwnOfferWeb: POST …/{id}/anbieten – zurückziehen oder wieder anbieten.
func (h *Handler) EsppdhOwnOfferWeb(w http.ResponseWriter, r *http.Request) {
	id, ok := h.esppdhOwnAction(w, r, permESPTemplates)
	if !ok {
		return
	}
	if r.PostFormValue("on") == "1" {
		h.esppdhOwnChange(w, r, id, `UPDATE esppdh_templates SET retired_at = NULL, rev = rev + 1, updated_by = $3::uuid, updated_at = now()
			WHERE id = $1::uuid AND rev = $2 AND version > 0`, "on")
		return
	}
	h.esppdhOwnChange(w, r, id, `UPDATE esppdh_templates SET retired_at = now(), rev = rev + 1, updated_by = $3::uuid, updated_at = now()
		WHERE id = $1::uuid AND rev = $2 AND version > 0`, "off")
}

// EsppdhOwnDeleteWeb: POST …/{id}/delete – nur, was nie freigegeben war; damit kann es auch kein Gerät dazu geben.
func (h *Handler) EsppdhOwnDeleteWeb(w http.ResponseWriter, r *http.Request) {
	id, ok := h.esppdhOwnAction(w, r, permESPAdmin)
	if !ok {
		return
	}
	tag, err := h.db.Exec(r.Context(), `DELETE FROM esppdh_templates WHERE id = $1::uuid AND rev = $2 AND version = 0`, id, esppdhRev(r))
	if err != nil {
		h.esppdhOwnFail(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		h.esppdhOwnRender(w, r, ESPPDHOwnData{Errs: []string{errEsppdhOwnMoved}}, id, nil)
		return
	}
	componentLog("esppdh").Info().Str("benutzer", getUser(r).ID).Str("id", id).Msg("eigene vorlage gelöscht")
	http.Redirect(w, r, esppdhOwnURL+"?n=deleted", http.StatusSeeOther)
}
