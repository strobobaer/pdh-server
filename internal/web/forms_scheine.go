package web

// Weitere Dokumentarten (Dokumenten-Designer D8): Ausgabe-/Übergabeschein (Betriebsmittelausgabe und
// Messmittel), Arbeitsschein und Prüfprotokoll. Das PDF entsteht beim Abruf aus den Daten des Vorgangs und der
// freigegebenen Revision des Dokuments der Art (Verwendungsvermerk bei jedem Ausdruck); im Rückfall
// (Einstellung je Art) gilt die mitgelieferte Vorlage. Jeder Weg prüft „Formulare drucken“ und die Sicht auf den
// Datensatz mit denselben Regeln wie dessen Seite.

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// Rückfall je Art: "1" = die mitgelieferte Vorlage statt der freigegebenen Revision.
const (
	settingFallbackIssue      = "forms.fallback.issue"
	settingFallbackWork       = "forms.fallback.work"
	settingFallbackInspection = "forms.fallback.inspection"
	settingFallbackDelivery   = "forms.fallback.delivery"
	settingFallbackTooling    = "forms.fallback.tooling"
)

// formFallbackKeys: Einstellung und Beschriftung je Scheinart (Reihenfolge der Einstellungsseite).
var formFallbackKeys = []struct {
	Kind      document.Kind
	Setting   string
	Label     string
	FieldName string
}{
	{document.KindFormIssue, settingFallbackIssue, "Ausgabe-/Übergabeschein", "rueckfall_ausgabe"},
	{document.KindFormWork, settingFallbackWork, "Arbeitsschein", "rueckfall_arbeit"},
	{document.KindFormInspection, settingFallbackInspection, "Prüfprotokoll", "rueckfall_pruefung"},
	{document.KindFormDelivery, settingFallbackDelivery, "Lieferschein", "rueckfall_lieferung"},
	{document.KindFormTooling, settingFallbackTooling, "Werkzeugauswertung", "rueckfall_werkzeuge"},
}

// formFallbackOpt: ein Schalter der Einstellungsseite.
type formFallbackOpt struct {
	Field, Label string
	On           bool
}

func formSetting(k document.Kind) string {
	for _, f := range formFallbackKeys {
		if f.Kind == k {
			return f.Setting
		}
	}
	return ""
}

// formTemplate: Vorlage der Art – aus der freigegebenen Revision (Person und Abteilungen des Datensatzes zählen),
// sonst die mitgelieferte. docID und rev sind 0/"" im Rückfall.
func (h *Handler) formTemplate(ctx context.Context, k document.Kind, sc document.Scope) (protocol.Template, string, int) {
	info, _ := document.Info(k)
	base := info.Builtin()
	if h.appSetting(ctx, formSetting(k), "0") == "1" {
		return base, "", 0
	}
	d, rev, err := h.docStoreFor(ctx).EffectiveFor(ctx, h.db, k, sc)
	return h.formTemplateOf(k, base, d, rev, err)
}

// docStoreFor: In einer Druckvorschau wird eine unpassende Ableitung nur übergangen; den Prüfvermerk an der Vorlage
// setzt erst eine Ausgabe.
func (h *Handler) docStoreFor(ctx context.Context) document.Store {
	s := h.docStore()
	run, _ := ctx.Value(printRunKey{}).(*printRun)
	s.ReadOnly = run != nil && !run.confirmed && !run.office
	return s
}

// formTemplateOf macht aus einem gewählten Dokument die Vorlage; ist es nicht lesbar, gilt die mitgelieferte.
func (h *Handler) formTemplateOf(k document.Kind, base protocol.Template, d *document.Document, rev *document.Revision, err error) (protocol.Template, string, int) {
	if err != nil {
		if !errors.Is(err, document.ErrNoRelease) {
			componentLog("formulare").Warn().Err(err).Str("art", string(k)).Msg("dokument für schein nicht lesbar – mitgelieferte vorlage")
		}
		return base, "", 0
	}
	tpl, err := rev.Def.ProtocolTemplate(base.Key, base.Kind, base.Name)
	if err != nil {
		componentLog("formulare").Warn().Err(err).Str("dokument", d.Number).Msg("revision nicht als vorlage lesbar – mitgelieferte vorlage")
		return base, "", 0
	}
	return tpl, d.ID, rev.Rev
}

// formScope: für wen gedruckt wird – die Person und die Abteilungen des Datensatzes.
func (h *Handler) formScope(r *http.Request, refType, refID string) document.Scope {
	sc := document.Scope{}
	if u := getUser(r); u != nil && isUUIDString(u.ID) {
		sc.UserID = u.ID
	}
	if refID != "" {
		for _, d := range h.recordDepartments(r.Context(), refType, refID) {
			if isUUIDString(d) {
				sc.DeptIDs = append(sc.DeptIDs, d)
			}
		}
	}
	return sc
}

// formChoiceParam: gewählte Vorlage (Dokument-ID) in der Adresse der Druckvorschau.
const formChoiceParam = "vorlage"

// formChoose bietet der Druckvorschau die Vorlagen an, die diese Person hier verwenden darf.
// builtin: Ohne Wahl gilt die Vorlage des Programms („Standard“).
func (h *Handler) formChoose(r *http.Request, k document.Kind, sc document.Scope, docID string, builtin bool) {
	if !printPreviewing(r) {
		return
	}
	list, err := h.docStoreFor(r.Context()).Choices(r.Context(), h.db, k, sc)
	if err != nil {
		componentLog("formulare").Warn().Err(err).Str("art", string(k)).Msg("vorlagen zur auswahl nicht lesbar")
		return
	}
	c := printChoice{Param: formChoiceParam, Label: "Vorlage", Value: docID}
	if builtin {
		c.Options = append(c.Options, KindOption{"", "Standard"})
	}
	for _, d := range list {
		c.Options = append(c.Options, KindOption{d.ID, d.Name})
	}
	printChoose(r, c)
}

// formServe erzeugt das PDF und schickt es; schreibt den Verwendungsvermerk.
// scope (optional: Typ, Kennung) nennt den Datensatz, dessen Abteilung die Dokumentauswahl bestimmt, wenn der
// Bezug des Verwendungsvermerks selbst keine Abteilung hat (Ausgabebeleg: die Ausgabestelle).
func (h *Handler) formServe(w http.ResponseWriter, r *http.Request, k document.Kind, data protocol.Data, refType, refID, name string, scope ...string) {
	ctx := r.Context()
	scT, scID := refType, refID
	if len(scope) == 2 {
		scT, scID = scope[0], scope[1]
	}
	sc := h.formScope(r, scT, scID)
	tpl, docID, revNum := h.formTemplate(ctx, k, sc)
	builtin := docID == ""
	if !builtin || h.appSetting(ctx, formSetting(k), "0") != "1" { // im Rückfall gilt die mitgelieferte Vorlage, dann gibt es nichts zu wählen
		if want := r.URL.Query().Get(formChoiceParam); want != "" && want != docID {
			info, _ := document.Info(k)
			d, rev, err := h.docStoreFor(ctx).Chosen(ctx, h.db, k, sc, want)
			if errors.Is(err, document.ErrNotFound) {
				http.Error(w, tr(h.requestLang(r), "Diese Vorlage steht hier nicht zur Wahl."), http.StatusBadRequest)
				return
			}
			tpl, docID, revNum = h.formTemplateOf(k, info.Builtin(), d, rev, err)
		}
		h.formChoose(r, k, sc, docID, builtin)
	}
	st := protocol.Stamp{ReleasedAt: time.Now()} // mitgelieferte Programmvorlage: niemand hat sie freigegeben, die Zeile entfällt
	if docID != "" {
		ds, err := h.docStampFor(ctx, docID, revNum)
		if err != nil || ds == nil {
			componentLog("formulare").Warn().Err(err).Str("art", string(k)).Msg("dokumentkopf nicht lesbar")
			http.Error(w, tr(h.requestLang(r), "Das PDF konnte gerade nicht erzeugt werden."), http.StatusInternalServerError)
			return
		}
		st = protocol.Stamp{Number: ds.Number, Version: revNum, ReleasedBy: ds.ReleasedBy, ReleasedAt: ds.ReleasedAt, Doc: ds}
		if st.ReleasedAt.IsZero() {
			st.ReleasedAt = time.Now()
		}
	}
	kind, ok := h.officeKind(w, r)
	if !ok {
		return
	}
	use := func(output string) {
		if docID == "" {
			return
		}
		if err := h.docStore().RecordUse(ctx, h.db, document.Use{DocumentID: docID, Revision: revNum, Output: output, By: docActor(r),
			RefType: refType, RefID: refID}); err != nil {
			componentLog("formulare").Warn().Err(err).Str("dokument", docID).Msg("verwendungsvermerk nicht gespeichert")
		}
	}
	if kind != "" {
		doc, err := h.officeDoc(ctx, h.db, tpl, data, st, formsUserID(r))
		if err != nil {
			h.officeFail(w, r, err)
			return
		}
		// Word und Excel zählen als „print“: die Verwendungsliste kennt keine eigene Art dafür.
		if h.writeOffice(w, r, doc, kind, name) {
			use("print")
		}
		return
	}
	pdf, err := h.renderPrint(ctx, h.db, tpl, data, st, protocol.RenderOptions{}, formsUserID(r))
	if err != nil {
		componentLog("formulare").Warn().Err(err).Str("art", string(k)).Msg("pdf nicht erzeugt")
		http.Error(w, tr(h.requestLang(r), "Das PDF konnte gerade nicht erzeugt werden."), http.StatusInternalServerError)
		return
	}
	printDone(r, func() { use("pdf") })
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": name + ".pdf"}))
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(pdf)
}

// formMayPrint: „Formulare drucken“ (irgendwo; die Abteilung des Datensatzes prüft die Sicht auf ihn).
func (h *Handler) formMayPrint(w http.ResponseWriter, r *http.Request) bool {
	if h.db == nil || !h.formsAny(r, permFormsPrint) {
		http.Error(w, tr(h.requestLang(r), "Dir fehlt das Recht „Formulare drucken“."), http.StatusForbidden)
		return false
	}
	return true
}

func formDate(t time.Time) string { return t.In(time.Local).Format("02.01.2006") }

func qtyText(q float64, unit string) string {
	return strings.TrimSpace(fmtMeasure(q) + " " + unit)
}

// ── Ausgabe-/Übergabeschein: Betriebsmittelausgabe ───────────

// FormBMIssueWeb: GET /forms/ausgabeschein/bm/{id} – alle Positionen der Ausgabe oder Rückgabe, zu der die Zeile gehört
// (gleiche Person, Buchende, Zeit und Richtung; berichtigte Zeilen zählen nicht).
func (h *Handler) FormBMIssueWeb(w http.ResponseWriter, r *http.Request) {
	if !h.formMayPrint(w, r) {
		return
	}
	id := chi.URLParam(r, "id")
	if !isUUIDString(id) {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	rows, err := h.db.Query(ctx, `
		SELECT b.part_id::text, b.kind, b.storage_node_id::text, b.created_at, sp.name, COALESCE(sp.part_number, ''), COALESCE(sp.unit, ''), b.qty::float8,
		       TRIM(pu.first_name || ' ' || pu.last_name), TRIM(cu.first_name || ' ' || cu.last_name),
		       COALESCE(cc.number || ' ' || cc.name, ''), COALESCE(b.infrastructure_id::text, ''), COALESCE(sn.name, '')
		  FROM bm_issues b
		  JOIN bm_issues me ON me.id = $1::uuid AND me.person_id = b.person_id AND me.created_by = b.created_by
		       AND me.created_at = b.created_at AND me.kind = b.kind
		  JOIN spare_parts sp ON sp.id = b.part_id
		  JOIN users pu ON pu.id = b.person_id
		  JOIN users cu ON cu.id = b.created_by
		  JOIN storage_nodes sn ON sn.id = b.storage_node_id
		  LEFT JOIN cost_centers cc ON cc.id = b.cost_center_id
		 WHERE b.superseded_at IS NULL AND b.storno_movement_id IS NULL AND b.kind <> 'loss'
		 ORDER BY sp.name, b.id`, id)
	if err != nil {
		componentLog("formulare").Warn().Err(err).Msg("ausgabeschein lesen")
		http.Error(w, tr(h.requestLang(r), "Der Schein konnte gerade nicht gelesen werden."), http.StatusInternalServerError)
		return
	}
	var (
		kind, person, issuer string
		at                   time.Time
		pos                  []bmPos
		nodeOrder            []string
		nodePlace            = map[string]string{}
		ccs, infras          []string
	)
	addOnce := func(list []string, v string) []string {
		if v == "" {
			return list
		}
		for _, x := range list {
			if x == v {
				return list
			}
		}
		return append(list, v)
	}
	for rows.Next() { // erst alles einlesen, dann die Rechte prüfen (die Abfrage belegt die Verbindung)
		var part, node, name, number, unit, place, k, ccText, ifr, pn, cn string
		var qty float64
		var when time.Time
		if err := rows.Scan(&part, &k, &node, &when, &name, &number, &unit, &qty, &pn, &cn, &ccText, &ifr, &place); err != nil {
			rows.Close()
			componentLog("formulare").Warn().Err(err).Msg("ausgabeschein lesen")
			http.Error(w, tr(h.requestLang(r), "Der Schein konnte gerade nicht gelesen werden."), http.StatusInternalServerError)
			return
		}
		if _, ok := nodePlace[node]; !ok {
			nodePlace[node] = place
			nodeOrder = append(nodeOrder, node)
		}
		kind, person, issuer, at = k, pn, cn, when
		ccs, infras = addOnce(ccs, ccText), addOnce(infras, ifr)
		pos = append(pos, bmPos{part, node, name, number, unit, place, ccText, ifr, qty})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		componentLog("formulare").Warn().Err(err).Msg("ausgabeschein lesen")
		http.Error(w, tr(h.requestLang(r), "Der Schein konnte gerade nicht gelesen werden."), http.StatusInternalServerError)
		return
	}
	if len(pos) == 0 {
		http.NotFound(w, r)
		return
	}
	var places []string
	for _, node := range nodeOrder {
		ok1, e1 := h.bmNodeAllowed(r, node, []string{"bm.issue"})
		ok2, e2 := h.bmNodeAllowed(r, node, []string{"bm.admin"})
		if e1 != nil || e2 != nil || (!ok1 && !ok2) || !h.hasPermRec(r, permFormsPrint, "storage", node) {
			http.NotFound(w, r) // wer die Ausgabestelle nicht bedienen darf, erfährt nichts über den Schein
			return
		}
		places = append(places, nodePlace[node])
	}
	table := protocol.Table{Empty: "Keine Positionen."}
	firsts, sums := bmMergePositions(pos)
	for i, p := range firsts {
		var target []string
		if p.cc != "" {
			target = append(target, p.cc)
		}
		if p.infra != "" {
			target = append(target, h.formInfraPath(r, p.infra))
		}
		table.Rows = append(table.Rows, protocol.Row{Cells: map[string]string{"nr": fmt.Sprint(i + 1), "name": p.name, "number": p.number, "qty": qtyText(sums[i], p.unit),
			"note": strings.Join(target, " · ")}})
	}
	title, subject := "Ausgabeschein", "Ausgabe an "+person
	if kind == "return" {
		title, subject = "Rückgabeschein", "Rückgabe von "+person
	}
	d := protocol.Data{Fields: map[string]string{
		"form_title": title, "subject": subject, "title": subject, "person": person, "issuer": issuer, "at": at.In(time.Local).Format("02.01.2006, 15:04 Uhr"),
		"date": formDate(at), "place": strings.Join(places, ", "), "cost_center": strings.Join(ccs, "; "),
	}, Tables: map[string]protocol.Table{"items": table}}
	var infraTexts []string
	for _, ifr := range infras {
		infraTexts = addOnce(infraTexts, h.formInfraPath(r, ifr))
	}
	if len(infraTexts) > 0 {
		d.Fields["infra"] = strings.Join(infraTexts, "; ")
	}
	h.protoLetterhead(ctx, &d, getUser(r).ID, d.Fields["date"])
	h.formServe(w, r, document.KindFormIssue, d, "bm_issue", id, safeFileName(title+" "+person+" "+formDate(at)), "storage", nodeOrder[0])
}

// bmPos: eine Position eines Ausgabe- oder Rückgabebelegs.
type bmPos struct {
	part, node, name, number, unit, place, cc, infra string
	qty                                              float64
}

// bmMergePositions: gleiches Teil, gleiche Ausgabestelle, gleiche Kostenstelle und gleiche Anlage ergeben eine
// Zeile mit der Summe; ein anderes Verwendungsziel bleibt eine eigene Zeile (Reihenfolge der ersten Fundstelle).
func bmMergePositions(pos []bmPos) ([]bmPos, []float64) {
	merged := map[string]int{}
	var sums []float64
	var firsts []bmPos
	for _, p := range pos {
		key := p.part + "|" + p.node + "|" + p.cc + "|" + p.infra
		if i, ok := merged[key]; ok {
			sums[i] += p.qty
			continue
		}
		merged[key] = len(firsts)
		firsts = append(firsts, p)
		sums = append(sums, p.qty)
	}
	return firsts, sums
}

// formInfraPath: Anlagenpfad nur mit Ansichtsrecht an der Anlage (Abteilung) und aus dem Baum mit Bau-Sperre;
// sonst der neutrale Satz – nie der Name einer verborgenen Anlage.
func (h *Handler) formInfraPath(r *http.Request, id string) string {
	if id == "" {
		return ""
	}
	lang := h.requestLang(r)
	if !h.hasPermRec(r, "infrastructure.view", "infrastructure", id) {
		if h.hasPerm(r, "infrastructure.view") && !h.constructionSight(r).Locked(id) {
			return tr(lang, "Anlage einer anderen Abteilung") // Recht nur in anderen Abteilungen
		}
		return tr(lang, "Keine Sicht auf die Anlage")
	}
	if p := infraPathByID(h.infraTreeFor(r))[id]; p != "" {
		return p
	}
	return tr(lang, "Keine Sicht auf die Anlage") // gesperrt (Anlage im Bau)
}

// ── Ausgabe-/Übergabeschein: Messmittel ──────────────────────

var gaugeActionTitles = map[string][2]string{
	"issue":   {"Ausgabeschein", "Ausgabe an %s"},
	"return":  {"Rückgabeschein", "Rückgabe von %s"},
	"send":    {"Versandschein", "Versand an %s"},
	"receive": {"Eingangsschein", "Rückkehr von %s"},
	"retire":  {"Ausmusterungsbeleg", "Ausmusterung"},
}

// FormGaugeIssueWeb: GET /forms/ausgabeschein/messmittel/{id} – Schein zu einer Bewegung (Ausgabe, Rückgabe, Versand, Rückkehr, Ausmusterung).
func (h *Handler) FormGaugeIssueWeb(w http.ResponseWriter, r *http.Request) {
	if !h.formMayPrint(w, r) {
		return
	}
	id := chi.URLParam(r, "id")
	if !isUUIDString(id) {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	var gid, action, note, gnum, gname, serial, infraID string
	var person, partner, issuer string
	var at time.Time
	var nextDue *time.Time
	err := h.db.QueryRow(ctx, `
		SELECT g.id::text, m.action, m.note, m.created_at, g.number, g.name, g.serial_no, COALESCE(g.infrastructure_id::text, ''),
		       CASE WHEN NOT EXISTS (SELECT 1 FROM gauge_moves n WHERE n.gauge_id = g.id AND (n.created_at, n.id) > (m.created_at, m.id))
		             AND NOT EXISTS (SELECT 1 FROM gauge_calibrations c WHERE c.gauge_id = g.id AND c.created_at > m.created_at) THEN g.next_due END,
		       COALESCE(TRIM(pu.first_name || ' ' || pu.last_name), ''), COALESCE(bp.name, cd.name, NULLIF(m.calib_department_name, ''), ''), COALESCE(TRIM(cu.first_name || ' ' || cu.last_name), '')
		  FROM gauge_moves m
		  JOIN gauges g ON g.id = m.gauge_id AND g.hidden_at IS NULL
		  LEFT JOIN users pu ON pu.id = m.person_id
		  LEFT JOIN business_partners bp ON bp.id = m.partner_id
		  LEFT JOIN departments cd ON cd.id = m.calib_department_id
		  LEFT JOIN users cu ON cu.id = m.created_by
		 WHERE m.id = $1::uuid`, id).Scan(&gid, &action, &note, &at, &gnum, &gname, &serial, &infraID, &nextDue, &person, &partner, &issuer)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (!h.gaugeCan(r, permGaugesView, gid) || !h.hasPermRec(r, permFormsPrint, gaugeRef, gid))) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		componentLog("formulare").Warn().Err(err).Msg("messmittel-schein lesen")
		http.Error(w, tr(h.requestLang(r), "Der Schein konnte gerade nicht gelesen werden."), http.StatusInternalServerError)
		return
	}
	t, ok := gaugeActionTitles[action]
	if !ok {
		http.NotFound(w, r)
		return
	}
	who := person
	if action == "send" || action == "receive" {
		who = partner
	}
	subject := t[1]
	if strings.Contains(subject, "%s") {
		subject = fmt.Sprintf(subject, who)
	}
	itemNote := ""
	if nextDue != nil {
		itemNote = "Kalibrierung fällig " + formDate(*nextDue)
	}
	number := gnum
	if serial != "" {
		number += " · " + serial
	}
	d := protocol.Data{Fields: map[string]string{
		"form_title": t[0], "subject": subject, "title": subject, "person": who, "issuer": issuer, "at": at.In(time.Local).Format("02.01.2006, 15:04 Uhr"),
		"date": formDate(at), "note": strings.TrimSpace(note),
	}, Tables: map[string]protocol.Table{"items": {Rows: []protocol.Row{{Cells: map[string]string{"nr": "1", "name": gname, "number": number, "qty": "1", "note": itemNote}}}}}}
	if action == "send" || action == "receive" {
		d.Fields["partner"] = partner
	}
	if infraID != "" {
		d.Fields["infra"] = h.formGaugeInfraPath(r, infraID)
	}
	h.protoLetterhead(ctx, &d, getUser(r).ID, d.Fields["date"])
	h.formServe(w, r, document.KindFormIssue, d, "gauge", gid, safeFileName(t[0]+" "+gnum+" "+formDate(at)))
}

// formGaugeInfraPath: Einsatzort eines Messmittels wie in der Liste (ohne die Namen fremder Anlagen).
func (h *Handler) formGaugeInfraPath(r *http.Request, infraID string) string {
	sight, err := h.gaugeSight(r)
	if err != nil {
		sight = stockScope{}
	}
	if p := h.gaugePlacesFor(r.Context(), sight, h.infraTreeFor(r)).shownPaths(h.requestLang(r))[infraID]; p != "" {
		return p
	}
	return tr(h.requestLang(r), "Anlage einer anderen Abteilung")
}

// ── Arbeitsschein ────────────────────────────────────────────

// FormWorkOrderWeb: GET /forms/arbeitsschein/{kind}/{id} – Arbeitsschein zu einer Störung, einem Ticket, einer Aufgabe
// oder einem Wartungsauftrag; Sicht wie die Kurzansicht des Vorgangs.
func (h *Handler) FormWorkOrderWeb(w http.ResponseWriter, r *http.Request) {
	if !h.formMayPrint(w, r) {
		return
	}
	k, ok := workKinds[chi.URLParam(r, "kind")]
	id := chi.URLParam(r, "id")
	if !ok || k.Key == "setup" || !bareUUIDRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	if s := h.requestScope(r); s != nil && !h.recordInScope(r.Context(), s, k.Module, id) {
		http.NotFound(w, r)
		return
	}
	if !h.canViewRec(r, k.Module, id) || !h.hasPermRec(r, permFormsPrint, k.Module, id) {
		http.NotFound(w, r)
		return
	}
	peek, err := h.workPeekRow(r, k, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	lang := h.requestLang(r)
	var desc, infraID string
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(`+exprOr(k.DescExpr, `r.description`)+`, ''), COALESCE(r.infrastructure_id::text, '') FROM `+k.Table+` r WHERE r.id = $1::uuid`, id).Scan(&desc, &infraID); err != nil {
		componentLog("formulare").Warn().Err(err).Msg("arbeitsschein lesen")
		http.Error(w, tr(lang, "Der Schein konnte gerade nicht gelesen werden."), http.StatusInternalServerError)
		return
	}
	desc = dropRecordPaths(desc)
	if r := []rune(strings.TrimSpace(desc)); len(r) > 4000 {
		desc = string(r[:4000]) + " …"
	}
	infra := "" // nie der ungeprüfte Name aus der Kurzabfrage: nur der Pfad mit Sichtprüfung
	if infraID != "" {
		infra = h.formInfraPath(r, infraID)
	}
	subject := tr(lang, k.Label) + ": " + peek.Title
	d := protocol.Data{Fields: map[string]string{
		"subject": subject, "title": subject, "kind_label": tr(lang, k.Label), "infra": infra, "status": tr(lang, peek.StatusLabel),
		"number":   h.recordNumber(ctx, k.Module, id),
		"assignee": peek.Who, "due": peek.Due, "created": formDate(peek.CreatedAt), "description": strings.TrimSpace(desc),
		"printed_by": userFullName(r), "date": formDate(time.Now()), "form_title": "Arbeitsschein",
	}, Tables: map[string]protocol.Table{}}
	if peek.HasPrio {
		d.Fields["priority"] = tr(lang, peek.PriorityLabel)
	}
	acts, aerr := h.workActionsLimitErr(ctx, lang, k, id, 40)
	if aerr != nil {
		componentLog("formulare").Warn().Err(aerr).Msg("arbeitsschein: massnahmen lesen")
		http.Error(w, tr(lang, "Der Schein konnte gerade nicht gelesen werden."), http.StatusInternalServerError)
		return
	}
	t := protocol.Table{}
	for i := len(acts) - 1; i >= 0; i-- { // älteste zuerst
		t.Rows = append(t.Rows, protocol.Row{Cells: map[string]string{"when": acts[i].At.In(time.Local).Format("02.01.2006 15:04"), "who": acts[i].Who, "text": dropRecordPaths(acts[i].Text)}})
	}
	d.Tables["actions"] = t
	h.protoLetterhead(ctx, &d, getUser(r).ID, d.Fields["date"])
	h.formServe(w, r, document.KindFormWork, d, k.Module, id, safeFileName("Arbeitsschein "+peek.Title))
}

// ── Prüfprotokoll ────────────────────────────────────────────

var obligationResultLabels = map[string]string{"ok": "Ohne Mängel", "defects": "Mit Mängeln"}

// FormInspectionWeb: GET /forms/pruefprotokoll/{id}/{oid}/{lid} – Protokoll einer Durchführung (Nachweis) einer Prüfpflicht
// der Anlage {id}. Sicht wie der Reiter „Prüfungen & Nachweise“ (Cybersecurity nur mit dem Recht dafür).
func (h *Handler) FormInspectionWeb(w http.ResponseWriter, r *http.Request) {
	if !h.formMayPrint(w, r) {
		return
	}
	infraID, oid, lid := chi.URLParam(r, "id"), chi.URLParam(r, "oid"), chi.URLParam(r, "lid")
	if !isUUIDString(infraID) || !isUUIDString(oid) || !isUUIDString(lid) || !h.canViewInfra(r) || !h.hasPermRec(r, permFormsPrint, "infrastructure", infraID) {
		http.NotFound(w, r)
		return
	}
	acc, err := h.obligationAccess(r, infraID, oid, func(rt obligationRights) bool { return rt.View })
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	var title, basis, inspector, result, note, who, recorder string
	var interval int
	var done time.Time
	err = h.db.QueryRow(ctx, `
		SELECT o.title, o.basis, o.inspector, o.interval_months, l.done_on, l.result, l.note,
		       COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''), COALESCE(TRIM(u.first_name || ' ' || u.last_name), '')
		  FROM infra_obligation_log l
		  JOIN infra_obligations o ON o.id = l.obligation_id AND o.infrastructure_id = $2::uuid
		  LEFT JOIN users u ON u.id = l.done_by
		 WHERE l.id = $1::uuid AND l.obligation_id = $3::uuid`, lid, infraID, oid).Scan(&title, &basis, &inspector, &interval, &done, &result, &note, &who, &recorder)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		componentLog("formulare").Warn().Err(err).Msg("prüfprotokoll lesen")
		http.Error(w, tr(h.requestLang(r), "Der Schein konnte gerade nicht gelesen werden."), http.StatusInternalServerError)
		return
	}
	subject := "Prüfprotokoll: " + title
	d := protocol.Data{Fields: map[string]string{
		"form_title": "Prüfprotokoll", "subject": subject, "title": subject, "infra": h.formInfraPath(r, infraID), "obligation": title,
		"kind_label": obligationKinds[acc.Kind], "basis": basis, "inspector": inspector, "done_on": formDate(done),
		"result": obligationResultLabels[result], "recorded_by": recorder, "note": strings.TrimSpace(note), "date": formDate(done),
	}, Tables: map[string]protocol.Table{}}
	if interval > 0 {
		d.Fields["interval"] = fmt.Sprintf("%d Monate", interval)
		if next := obligationNextDue(done, interval); next != nil {
			d.Fields["next_due"] = formDate(*next)
		}
	}
	h.protoLetterhead(ctx, &d, getUser(r).ID, d.Fields["date"])
	h.formServe(w, r, document.KindFormInspection, d, "infrastructure", infraID, safeFileName("Prüfprotokoll "+title+" "+formDate(done)))
}
