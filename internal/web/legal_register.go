package web

// Rechtskataster, Etappe 1 (Entwurf 28.12.2026, Migration 561): die Rechtsquellen mit Gruppe, „Gilt für uns“,
// Kurzfassung und Gültigkeit – Baum links, Vorschrift in der Mitte, CSV und Druck. Nur im neuen Rahmen; der
// klassische zeigt die bisherige Liste (legal.gohtml). Pflichten: legal_duties.go, Anwenden: legal_apply.go.
//
//	GET  /rechtsquellen?id=<id>        eine Vorschrift; ?gruppe=, ?gilt=, ?stand=geaendert filtern die Liste
//	GET  /rechtsquellen?export=csv     Kataster als Datei
//	GET  /rechtsquellen/druck          Druckblatt mit Stand
//	POST /rechtsquellen/{id}/gilt      „Gilt für uns“ (legal.edit überall), eine Person genügt

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

const legalURL = "/rechtsquellen"

// legalGroups: Zweige des Baums, in dieser Reihenfolge.
var legalGroups = []struct{ Key, Label, Icon string }{
	{"eu", "EU-Recht", "ti-world"},
	{"gesetz", "Gesetz", "ti-scale"},
	{"verordnung", "Verordnung", "ti-gavel"},
	{"dguv", "Unfallverhütung (DGUV)", "ti-shield-check"},
	{"regel", "Technische Regel", "ti-ruler-2"},
	{"norm", "Norm (Verweis)", "ti-certificate"},
	{"praxis", "Verwaltung und Praxis", "ti-building-bank"},
	{"eigen", "Eigene Auflagen", "ti-file-certificate"},
}

// legalOwnGroup: eigene Auflagen (z. B. Genehmigungsbescheid) haben oft keinen Link.
const legalOwnGroup = "eigen"

var legalApplies = []legalChoice{{"open", "noch nicht bewertet"}, {"yes", "gilt für uns"}, {"no", "gilt nicht für uns"}}

func legalGroupLabel(key string) string {
	for _, g := range legalGroups {
		if g.Key == key {
			return g.Label
		}
	}
	return ""
}

// legalGroupFor: Gruppe einer mitgelieferten Vorschrift; ohne bekannten Schlüssel nach der Art. Dieselbe Regel
// steht in Migration 561.
func legalGroupFor(key, kind string) string {
	switch {
	case key == "bm-masch-vo" || key == "bm-masch-rl":
		return "eu"
	case strings.HasPrefix(key, "bm-betrsichv"), key == "bm-awsv", key == "bm-stvzo-29", key == "bm-spruefv":
		return "verordnung"
	case strings.HasPrefix(key, "bm-dguv-"):
		return "dguv"
	case strings.HasPrefix(key, "bm-asr-"), strings.HasPrefix(key, "bm-trbs-"):
		return "regel"
	case strings.HasPrefix(key, "bm-en-"):
		return "norm"
	case kind == "gesetz":
		return "gesetz"
	}
	return "praxis"
}

// legalValidFrom: „gültig ab“ einer mitgelieferten Vorschrift, soweit belegt (VO (EU) 2023/1230 Art. 54).
func legalValidFrom(key string) string {
	if key == "bm-masch-vo" {
		return "2027-01-20"
	}
	return ""
}

// legalKindFor: die frühere „Art“ zu einer Gruppe (der klassische Rahmen und die Vorschläge zeigen sie weiter).
func legalKindFor(group string) string {
	switch group {
	case "eu", "gesetz", "verordnung", "dguv":
		return "gesetz"
	case "regel":
		return "verwaltung"
	}
	return "praxis"
}

// readLegalRegister liest die Felder des Katasters. Das klassische Formular schickt sie nicht: Dann bleibt der
// gespeicherte Wert (InRegister = false).
func readLegalRegister(v url.Values, s *legalSource) {
	if !v.Has("grp") {
		return
	}
	get := func(k string) string { return strings.TrimSpace(v.Get(k)) }
	s.InRegister, s.Grp, s.Summary, s.ValidFrom, s.ValidTo = true, get("grp"), get("summary"), get("valid_from"), get("valid_to")
}

// checkLegalRegister: Quelle, Link und Stand sind im Kataster Pflicht.
func checkLegalRegister(s legalSource) error {
	if !s.InRegister {
		return nil
	}
	switch {
	case legalGroupLabel(s.Grp) == "":
		return inField("grp", uiError("Bitte eine Gruppe wählen."))
	case s.Citation == "":
		return inField("citation", uiError("Bitte die Fundstelle angeben (Gesetz und Paragraf)."))
	case s.URL == "" && s.Grp != legalOwnGroup:
		return inField("url", uiError("Bitte den Link zur Quelle angeben."))
	case s.Edition == "":
		return inField("edition", uiError("Bitte Ausgabe oder Stand der Quelle angeben."))
	case len([]rune(s.Summary)) > 4000:
		return inField("summary", uiError("Die Kurzfassung ist zu lang (höchstens 4000 Zeichen)."))
	}
	for _, d := range [][2]string{{"valid_from", s.ValidFrom}, {"valid_to", s.ValidTo}} {
		if _, err := time.Parse("2006-01-02", d[1]); d[1] != "" && err != nil {
			return inField(d[0], uiError("Bitte bei „Gültig von“ und „Gültig bis“ ein Datum angeben."))
		}
	}
	if s.ValidFrom != "" && s.ValidTo != "" && s.ValidTo < s.ValidFrom {
		return inField("valid_to", uiError("„Gültig bis“ liegt vor „Gültig von“."))
	}
	return nil
}

// ── Seite ───────────────────────────────────────────────────

// legalRegister: Inhalt der Seite im neuen Rahmen.
type legalRegister struct {
	Groups                           []legalChoice
	AppliesChoices                   []legalChoice
	Sel                              *legalSource // offene Vorschrift; nil = Liste
	Rows                             []legalSource
	Group, GroupLabel, Applies, Only string // Filter der Liste
	Unrated, Changed                 int    // im ganzen Kataster, nie weggefiltert
	Proposals                        []legalProposal
	Duties                           []legalDuty
	Suggestions                      []legalDutySuggestion
	SuggestCount                     map[string]int // Vorschläge je Vorschrift (Liste)
	Duty                             *legalDuty     // Formular „Pflicht“
	DutyKinds, Bindings              []legalChoice
	CanApply                         bool
	Tools                            listTools
}

// AppliesClass: Farbe des Abzeichens „Gilt für uns“.
func (s legalSource) AppliesClass() string {
	switch s.Applies {
	case "yes":
		return "b-green"
	case "no":
		return "b-gray"
	}
	return "b-amber"
}

func (s legalSource) AppliesLabel() string  { return legalLabel(legalApplies, s.Applies) }
func (s legalSource) GroupLabel() string    { return legalGroupLabel(s.Grp) }
func (s legalSource) MarkLabel() string     { return legalLabel(legalMarks, s.Mark) }
func (s legalSource) ValidFromText() string { return isoDay(s.ValidFrom) }
func (s legalSource) ValidToText() string   { return isoDay(s.ValidTo) }

// legalFilterRows: Liste nach Gruppe, Bewertung und offenen Änderungen.
func legalFilterRows(rows []legalSource, group, applies, only string) []legalSource {
	var out []legalSource
	for _, s := range rows {
		if (group == "" || s.Grp == group) && (applies == "" || s.Applies == applies) && (only != "geaendert" || s.NeedsCheck()) {
			out = append(out, s)
		}
	}
	return out
}

// NeedsCheck: offene Änderung an der Vorschrift oder eine Pflicht, die noch nicht wieder bestätigt ist.
func (s legalSource) NeedsCheck() bool { return s.OpenProposal || s.DutiesChanged > 0 }

// legalFrom: die Vorschrift, von deren Seite eine Aktion kam (Feld „von“), sonst leer.
func legalFrom(r *http.Request) string {
	if id := r.FormValue("von"); bareUUIDRe.MatchString(id) {
		return id
	}
	return ""
}

func legalBackURL(r *http.Request, ok string) string {
	if id := legalFrom(r); id != "" {
		return legalURL + "?id=" + id + "&ok=" + ok
	}
	return legalURL + "?ok=" + ok
}

// fillLegalRegister ergänzt die geladene Seite um alles, was nur der neue Rahmen zeigt.
func (h *Handler) fillLegalRegister(r *http.Request, d *LegalData, v legalView) {
	q := r.URL.Query()
	sel := v.sel
	for _, k := range []string{"edit", "id"} {
		if sel == "" {
			sel = q.Get(k)
		}
	}
	g, err := h.legalRegisterFor(r, d, sel)
	d.Register = g
	if err == nil && d.CanEdit && !d.ShowForm {
		err = h.legalDutyForm(r, g, v.duty)
	}
	if err == nil && g.Sel != nil {
		d.History, err = h.legalHistory(r.Context(), g.Sel.ID)
	}
	if err != nil {
		componentLog("rechtsquellen").Error().Err(err).Msg("kataster lesen")
		d.Error = tr(d.Lang, "Das Rechtskataster konnte nicht vollständig gelesen werden. Bitte später erneut versuchen.")
	}
	h.attachLegalFrame(r, d)
}

// legalDutyForm: ?pflicht=neu bzw. ?pflicht=<id>, nach einem Fehler die Eingaben.
func (h *Handler) legalDutyForm(r *http.Request, g *legalRegister, again *legalDuty) error {
	if again != nil {
		g.Duty = again
		return nil
	}
	switch id := r.URL.Query().Get("pflicht"); {
	case id == "neu":
		d := &legalDuty{Binding: legalRequired, Kind: "inspection", Months: 12, Remind: 30}
		if g.Sel != nil {
			d.SourceID, d.Paragraph, d.Link = g.Sel.ID, "", g.Sel.URL
		}
		g.Duty = d
	case id != "":
		d, err := h.legalDutyByID(r.Context(), id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		g.Duty = &d
	}
	return nil
}

// legalRegisterFor stellt die Seite des neuen Rahmens zusammen. d.Sources und d.Proposals sind geladen.
func (h *Handler) legalRegisterFor(r *http.Request, d *LegalData, selID string) (*legalRegister, error) {
	ctx, q, lang := r.Context(), r.URL.Query(), d.Lang
	g := &legalRegister{AppliesChoices: legalApplies, DutyKinds: legalDutyKinds, Bindings: legalBindings,
		CanApply: h.canApplyDuties(r), SuggestCount: map[string]int{}}
	for _, x := range legalGroups {
		g.Groups = append(g.Groups, legalChoice{x.Key, x.Label})
	}
	for i := range d.Sources {
		s := &d.Sources[i]
		if s.Applies == "open" {
			g.Unrated++
		}
		if s.NeedsCheck() {
			g.Changed++
		}
		if s.ID == selID {
			g.Sel = s
		}
	}
	if g.Sel == nil {
		if v := q.Get("gruppe"); legalGroupLabel(v) != "" {
			g.Group, g.GroupLabel = v, legalGroupLabel(v)
		}
		if v := q.Get("gilt"); legalLabel(legalApplies, v) != "" {
			g.Applies = v
		}
		if q.Get("stand") == "geaendert" {
			g.Only = "geaendert"
		}
		g.Rows, g.Proposals = legalFilterRows(d.Sources, g.Group, g.Applies, g.Only), d.Proposals
		counts, err := h.legalSuggestionCounts(ctx, d.Sources)
		g.SuggestCount = counts
		g.Tools = listToolsFor(&d.BaseData, legalURL, q, false, false, listURL(legalURL, q, map[string]string{"export": "csv", "ok": ""}), "")
		return g, err
	}
	for _, p := range d.Proposals {
		if p.SourceID == g.Sel.ID {
			g.Proposals = append(g.Proposals, p)
		}
	}
	var err error
	if g.Duties, err = h.legalDutiesOf(r, lang, []string{g.Sel.ID}); err != nil {
		return g, err
	}
	g.Suggestions, err = h.legalSuggestionsFor(ctx, *g.Sel)
	return g, err
}

// buildLegalTree: Gruppen → Vorschriften. Unbewertetes und Geändertes ist am Eintrag zu sehen.
func buildLegalTree(rows []legalSource, group, sel, lang string) treeView {
	var groups []areaGroup
	for _, x := range legalGroups {
		g := areaGroup{ID: x.Key, Name: tr(lang, x.Label), Icon: x.Icon, URL: legalURL + "?gruppe=" + x.Key}
		for _, s := range rows {
			if s.Grp != x.Key {
				continue
			}
			leaf := treeLeaf{ID: s.ID, Title: s.Title, URL: legalURL + "?id=" + s.ID, Direct: true}
			switch {
			case s.NeedsCheck():
				leaf.StatusLabel, leaf.StatusTone = tr(lang, "Änderung"), "warn"
			case s.Applies == "open":
				leaf.StatusLabel, leaf.StatusTone = tr(lang, "nicht bewertet"), "muted"
			case s.Applies == "no":
				leaf.StatusLabel, leaf.StatusTone = tr(lang, "gilt nicht"), "muted"
			}
			g.Leaves = append(g.Leaves, leaf)
		}
		groups = append(groups, g)
	}
	return buildAreaTree(areaTreeInput{Groups: groups, SelNode: group, SelLeaf: sel, KeepEmpty: true})
}

// attachLegalFrame: Baum und Menüband des Katasters (nur neuer Rahmen).
func (h *Handler) attachLegalFrame(r *http.Request, d *LegalData) {
	b, g := &d.BaseData, d.Register
	l := func(s string) string { return tr(b.Lang, s) }
	edit := areaAct(b.Lang, d.CanEdit, "Rechtskataster: anlegen und bearbeiten")
	neu := areaGate(b.Lang, ribbonItem{Key: "legal-new", Label: l("Neue Vorschrift"), Icon: "ti-plus", Href: legalURL + "?neu=1", Primary: true}, edit)
	duty := ribbonItem{Key: "legal-duty", Label: l("Neue Pflicht"), Icon: "ti-file-plus", Href: legalURL + "?pflicht=neu"}
	company := ribbonItem{Key: "legal-company", Label: l("Betriebliche Pflichten"), Icon: "ti-building", Href: companyURL, Tip: l("Pflichten ohne Anlage: Unterweisung, Meldung, Gefährdungsbeurteilung")}
	checked := ribbonItem{Key: "legal-checked", Label: l("Geprüft"), Icon: "ti-check", Tip: l("Von Hand geprüft und unverändert")}
	apply := ribbonItem{Key: "legal-apply", Label: l("Anwenden"), Icon: "ti-building-factory", Tip: l("Pflicht auf Anlagen anwenden")}
	if g.Sel == nil {
		checked.Why = l("Bitte zuerst links eine Vorschrift wählen.")
		apply.Why = checked.Why
	} else {
		duty.Href += "&id=" + g.Sel.ID
		var plant []legalDuty // betriebliche Pflichten haben keine Anlage
		for _, x := range g.Duties {
			if !x.Company {
				plant = append(plant, x)
			}
		}
		usable := g.Sel.Applies != "no" && g.Sel.ReplacedBy == ""
		checked.Post, checked.Confirm = legalURL+"/"+g.Sel.ID+"/geprueft?von="+g.Sel.ID, l("Heute geprüft und unverändert?")
		switch n := len(plant); {
		case !usable:
			apply.Why = l("Diese Vorschrift gilt nicht für euch oder wurde ersetzt.")
		case n == 0:
			apply.Why = l("Diese Vorschrift hat noch keine Pflicht.")
		case n == 1:
			apply.Href = legalApplyURL(plant[0].ID)
		default:
			for _, x := range plant {
				apply.Menu = append(apply.Menu, ribbonItem{Key: "legal-apply-" + x.ID, Label: x.Title, Icon: "ti-clipboard-check", Href: legalApplyURL(x.ID)})
			}
		}
	}
	applyRight := areaAct(b.Lang, g.CanApply, "Prüfpflichten & Gefährdungsbeurteilungen pflegen und erledigen")
	if apply.Why == "" {
		if applyRight.Why != "" {
			apply.Menu = nil
		}
		apply = areaGate(b.Lang, apply, applyRight)
	}
	if checked.Why == "" {
		checked = areaGate(b.Lang, checked, edit)
	}
	q := r.URL.Query()
	keep := url.Values{}
	for _, k := range []string{"gruppe", "gilt", "stand"} {
		if v := q.Get(k); v != "" {
			keep.Set(k, v)
		}
	}
	f := &areaFrame{Key: "legal", Acts: pageActs{Band: []ribbonGroup{
		{Label: l("Kataster"), Items: []ribbonItem{neu, areaGate(b.Lang, duty, edit), apply, company, checked}},
		{Label: l("Ausgabe"), Items: []ribbonItem{
			{Key: "legal-print", Label: l("Drucken"), Icon: "ti-printer", Href: listURL(legalURL+"/druck", keep, nil), Blank: true},
			{Key: "legal-csv", Label: l("CSV"), Icon: "ti-file-export", Href: listURL(legalURL, keep, map[string]string{"export": "csv"}), Tip: l("Das Kataster als CSV herunterladen")},
		}},
	}, Start: []ribbonItem{neu}}}
	if areaTreeWanted(r, b) {
		sel, view := "", "tree"
		if g.Sel != nil {
			sel = g.Sel.ID
		}
		if sel != "" || d.ShowForm || g.Duty != nil {
			view = "detail"
		} else if len(q) > 0 {
			view = "list"
		}
		v := buildLegalTree(d.Sources, g.Group, sel, b.Lang)
		areaTreeHead(&v, "legal", legalURL, l("Rechtskataster"), l("Alle Vorschriften"), "ti-scale", legalURL+"?liste=1", view)
		v.BackURL = legalURL
		f.Tree = &v
	}
	attachAreaFrame(b, f)
}

// ── „Gilt für uns“ ──────────────────────────────────────────

// LegalAppliesWeb: POST /rechtsquellen/{id}/gilt (gilt=yes|no|open, grund). Eine Person mit dem Recht genügt; wer
// wann entschieden hat, steht an der Vorschrift und im Verlauf.
func (h *Handler) LegalAppliesWeb(w http.ResponseWriter, r *http.Request) {
	id, ok := h.legalWriteID(w, r, permLegalEdit)
	if !ok {
		return
	}
	lang := h.requestLang(r)
	applies, reason := r.FormValue("gilt"), strings.TrimSpace(r.FormValue("grund"))
	err := func() error {
		switch {
		case legalLabel(legalApplies, applies) == "":
			return inField("gilt", uiError("Bitte wählen, ob die Vorschrift für euch gilt."))
		case applies == "no" && reason == "":
			return inField("grund", uiError("Bitte begründen, warum die Vorschrift nicht für euch gilt."))
		case len([]rune(reason)) > 1000:
			return inField("grund", uiError("Die Begründung ist zu lang (höchstens 1000 Zeichen)."))
		}
		return pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
			var title, old, oldReason string
			if err := tx.QueryRow(r.Context(), `SELECT title, applies, applies_reason FROM legal_sources WHERE id = $1::uuid FOR UPDATE`, id).
				Scan(&title, &old, &oldReason); err != nil {
				return legalGone(err)
			}
			// Der Grund begründet „gilt nicht für uns“: Wer die Bewertung ändert und ihn nicht anfasst, meint ihn nicht mehr
			if old == "no" && applies != "no" && reason == oldReason {
				reason = ""
			}
			if old == applies && oldReason == reason {
				return nil
			}
			if _, err := tx.Exec(r.Context(), `UPDATE legal_sources SET applies = $2, applies_reason = $3,
					applies_by = CASE WHEN $2 = 'open' THEN NULL ELSE $4::uuid END, applies_at = CASE WHEN $2 = 'open' THEN NULL ELSE now() END
				WHERE id = $1::uuid`, id, applies, reason, nullID(getUser(r).ID)); err != nil {
				return err
			}
			msg := "Gilt für uns: " + title
			if reason != "" {
				msg += " – " + reason
			}
			return writeHistory(r.Context(), tx, legalRefType, id, "applies", "Gilt für uns", legalLabel(legalApplies, old), legalLabel(legalApplies, applies), msg, getUser(r).ID)
		})
	}()
	if err != nil {
		h.renderLegalPage(w, r, legalView{sel: id, status: http.StatusConflict, err: tr(lang, plainErr(err)), field: errField(err)})
		return
	}
	http.Redirect(w, r, legalURL+"?id="+id+"&ok=saved", http.StatusSeeOther)
}

// legalWriteID: Recht (überall), Kennung und Formular einer schreibenden Anfrage; false = schon beantwortet.
func (h *Handler) legalWriteID(w http.ResponseWriter, r *http.Request, perm string) (string, bool) {
	lang := h.requestLang(r)
	if !h.hasPermEverywhere(r, perm) {
		text := legalNoEdit
		if perm == permLegalAdmin {
			text = legalNoDelete
		}
		http.Error(w, tr(lang, text), http.StatusForbidden)
		return "", false
	}
	id := chi.URLParam(r, "id")
	if id != "" && !bareUUIDRe.MatchString(id) {
		http.NotFound(w, r)
		return "", false
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Formular konnte nicht gelesen werden."), http.StatusBadRequest)
		return "", false
	}
	return id, true
}

func legalGone(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return uiError("Diesen Eintrag gibt es nicht mehr.")
	}
	return err
}

// ── CSV und Druck ───────────────────────────────────────────

// legalPrintSource: eine Vorschrift mit ihren Pflichten für Druck und Datei.
type legalPrintSource struct {
	legalSource
	Duties []legalDuty
}

type legalPrintGroup struct {
	Label   string
	Sources []legalPrintSource
}

type legalPrintData struct {
	Print             printView
	Lang, Printed, By string
	Groups            []legalPrintGroup
	Unrated           int
}

func (d legalPrintData) Language() string { return d.Lang }

// legalPrintGroups: das gefilterte Kataster nach Gruppen. Prüfpflichten nur, soweit die Person sie sehen darf.
func (h *Handler) legalPrintGroups(r *http.Request, lang string) ([]legalPrintGroup, int, error) {
	all, err := h.legalSources(r, lang, h.legalAutoOn(r.Context()))
	if err != nil {
		return nil, 0, err
	}
	unrated := 0
	for _, s := range all {
		if s.Applies == "open" {
			unrated++
		}
	}
	q := r.URL.Query()
	group, applies := q.Get("gruppe"), q.Get("gilt")
	if legalGroupLabel(group) == "" {
		group = ""
	}
	if legalLabel(legalApplies, applies) == "" {
		applies = ""
	}
	rows := legalFilterRows(all, group, applies, q.Get("stand"))
	ids := make([]string, 0, len(rows))
	for _, s := range rows {
		ids = append(ids, s.ID)
	}
	duties, err := h.legalDutiesOf(r, lang, ids)
	if err != nil {
		return nil, 0, err
	}
	var out []legalPrintGroup
	for _, x := range legalGroups {
		g := legalPrintGroup{Label: tr(lang, x.Label)}
		for _, s := range rows {
			if s.Grp != x.Key {
				continue
			}
			p := legalPrintSource{legalSource: s}
			for _, d := range duties {
				if d.SourceID == s.ID {
					p.Duties = append(p.Duties, d)
				}
			}
			g.Sources = append(g.Sources, p)
		}
		if len(g.Sources) > 0 {
			out = append(out, g)
		}
	}
	return out, unrated, nil
}

func (h *Handler) legalCSV(w http.ResponseWriter, r *http.Request, lang string) {
	l := func(s string) string { return tr(lang, s) }
	groups, _, err := h.legalPrintGroups(r, lang)
	if err != nil {
		componentLog("rechtsquellen").Error().Err(err).Msg("datei erzeugen")
		http.Error(w, l("Die Datei konnte gerade nicht erzeugt werden."), http.StatusInternalServerError)
		return
	}
	head := []string{l("Gruppe"), l("Titel"), l("Fundstelle"), l("Link"), l("Ausgabe / Stand"), l("Abgerufen am"), l("Gültig von"), l("Gültig bis"),
		l("Gilt für uns"), l("Begründung"), l("Kurzfassung"), l("Pflicht"), l("Beschreibung"), l("Paragraf"), l("Link zur Pflicht"), l("Verbindlichkeit"), l("Turnus"), l("Zuständig"),
		l("Nachweis"), l("Vorschrift geändert"), l("Prüfpflichten (sichtbar)"), l("Nächste Frist"), l("Abteilung"), l("Stand der Frist")}
	var rows [][]string
	for _, g := range groups {
		for _, s := range g.Sources {
			base := []string{g.Label, s.Title, s.Citation, s.URL, s.StandText(), s.RetrievedText, isoDay(s.ValidFrom), isoDay(s.ValidTo),
				l(legalLabel(legalApplies, s.Applies)), s.AppliesReason, s.Summary}
			if len(s.Duties) == 0 {
				rows = append(rows, append(base, make([]string, len(head)-len(base))...))
			}
			for _, d := range s.Duties {
				changed := ""
				if d.Changed {
					changed = l("ja")
				}
				plants, dept, state := strconv.Itoa(len(d.Linked)), "", ""
				if d.Company {
					plants, dept, state = "", d.Dept, d.DueLabel(lang)
					if dept == "" {
						dept = l("Ganzer Betrieb")
					}
				}
				rows = append(rows, append(append([]string{}, base...), d.Title, d.Description, d.Paragraph, d.Link, l(d.BindingLabel()), d.TermText(lang), d.Responsible,
					d.Proof, changed, plants, d.NextDue(), dept, state))
			}
		}
	}
	writeListCSV(w, "rechtskataster.csv", head, rows)
}

// LegalPrintPage: GET /rechtsquellen/druck
func (h *Handler) LegalPrintPage(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.canLegalView(r) {
		http.Error(w, tr(lang, legalNoView), http.StatusForbidden)
		return
	}
	groups, unrated, err := h.legalPrintGroups(r, lang)
	if err != nil {
		componentLog("rechtsquellen").Error().Err(err).Msg("druckblatt")
		http.Error(w, tr(lang, "Die Rechtsquellen konnten nicht gelesen werden. Bitte später erneut versuchen."), http.StatusInternalServerError)
		return
	}
	u := getUser(r)
	h.renderPlain(w, "legal_print", "legal-print", legalPrintData{Print: h.orientedPrintView(r), Lang: lang, Groups: groups, Unrated: unrated,
		Printed: time.Now().In(workLocation).Format("02.01.2006 15:04"), By: strings.TrimSpace(u.FirstName + " " + u.LastName)})
}

// StandText: bestätigter Stand; solange er fehlt, der Stand laut Quelle.
func (s legalSource) StandText() string {
	if s.Edition != "" {
		return s.Edition
	}
	return s.Seen
}

// legalRegisterWrite schreibt die Katasterfelder nach dem Speichern in derselben Transaktion.
func legalRegisterWrite(ctx context.Context, q identityExecer, id string, s legalSource) error {
	if !s.InRegister {
		return nil
	}
	_, err := q.Exec(ctx, `UPDATE legal_sources SET grp = $2, summary = $3, valid_from = NULLIF($4, '')::date, valid_to = NULLIF($5, '')::date WHERE id = $1::uuid`,
		id, s.Grp, s.Summary, s.ValidFrom, s.ValidTo)
	return err
}
