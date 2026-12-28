package web

// Bestandsmigration und bedingte Abschaltung der alten Editoren (Designer Paket 6, 0.82.358; Entwurf
// docs/superpowers/specs/2026-12-22-folien-designer-design.md, Abschnitte 4a und 4b, Frage 3).
//
// Die alten Editoren, die Rückfall-Schalter und der Pfad über label_templates werden NICHT gelöscht. Sie bleiben die Notbremse. Das Paket
// liefert stattdessen
//
//   - ein Werkzeug „Vorlagen ins neue Format übernehmen“ im Arbeitsplatz (/design): Vorschau mit Zähler je Dokumentart, Ausführen je Art
//     oder für alle, Gleichheitsnachweis je Vorlage (die Definition wird geöffnet und gespeichert; bis auf die Kennungen der Objekte muss
//     sie Byte für Byte gleich sein, sonst bleibt sie unberührt und wird mit Grund aufgeführt), Eintrag im Änderungsverlauf des Dokuments
//     (Vermerk der Revision) und im Server-Protokoll. Freigegebenes wird nie überschrieben: Es entsteht eine neue Revision im Entwurf.
//     Seit 0.82.376: mehrere Master gehen, wenn alle Seiten denselben nutzen; Schichtplan und Mail ohne Angaben bekommen die
//     mitgelieferten (designMigrateSpecial); scheitert nur der Gleichheitsnachweis, zeigt die Karte die Abweichungen und wandelt nach
//     Bestätigung um (DesignMigrateForce, nie über „Alle“). Seit 0.82.465 öffnet der Designer auch Ableitungen, gesperrte
//     Firmenvorlagen und mehrere Master; eine Ableitung gilt als übernommen (ihr Aufbau kommt aus der Basis).
//   - einen Schalter „Alte Editoren ausblenden“ (Einstellung design.hide_old_editors, Vorgabe aus). Er lässt sich nur einschalten,
//     wenn (neue Editoren aktiv) UND (alle Vorlagen im neuen Format) gelten, und wirkt nur, solange beides weiter gilt; wird ein
//     Rückfall-Schalter eingeschaltet oder kommt eine Vorlage im alten Format dazu, sind die Links sofort wieder da.
//
// Rechte: Übernehmen verlangt design.edit überall (Schalter: design.admin überall) und je Dokument design.edit und das Bearbeiten-Recht
// der Formulare an der Abteilung des Dokuments. Es gibt kein neues Recht.

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

const (
	settingDesignHideOld = "design.hide_old_editors"
	designMigTTL         = 30 * time.Second
	designMigNote        = "Übernahme ins neue Format des Designers (nur Kennungen der Objekte ergänzt, sonst unverändert)"
	designMigNoteForced  = "Übernahme ins neue Format des Designers mit bestätigten Abweichungen (Vorschau vor der Übernahme gesehen)"
)

// designMigIssue: ein Dokument in der Vorschau oder in der Liste der nicht übernehmbaren.
// Diffs/Lines/Force: scheiterte nur der Gleichheitsnachweis, steht hier, was sich ändern würde (Vorschau „Trotzdem umwandeln“).
type designMigIssue struct {
	ID, Number, Name, Reason string
	Diffs                    []designMigDiff
	Lines                    []string
	Force                    bool
}

// designMigKind: Stand einer Dokumentart.
type designMigKind struct {
	Key, Label    string
	Total, Done   int
	Todo, Blocked []designMigIssue
	Migratable    bool // das Werkzeug übernimmt diese Art (Zeichenfläche, Etiketten, Folien)
}

// designMigState: der Stand aller Arten samt Bedingungen der Abschaltung.
type designMigState struct {
	Kinds     []designMigKind
	Complete  bool     // keine Art hat noch etwas zu übernehmen oder nicht Übernehmbares
	Active    bool     // alle Profile aktiv und kein Rückfall-Schalter an
	Fallbacks []string // eingeschaltete Rückfälle (deutsch)
}

// Ready: darf der Schalter „Alte Editoren ausblenden“ wirken?
func (s *designMigState) Ready() bool { return s != nil && s.Complete && s.Active }

// designFormatDone: liegt die Definition schon im neuen Format? Sie trägt Felder des Designers oder hat gar keine Objekte (dann gibt es
// nichts zu übernehmen).
func designFormatDone(def document.Definition) bool {
	if document.UsesDesignerFields(def) {
		return true
	}
	for _, m := range def.Masters {
		if len(m.Header)+len(m.Footer) > 0 && !slices.Contains(def.Locked, document.LockMasters) {
			return false
		}
	}
	for _, p := range def.Pages {
		// Gesperrtes (Objekte, Kopf und Fuß als Teil) bleibt wörtlich (ohne Kennung), sonst passten die Ableitungen nicht mehr
		if slices.ContainsFunc(p.Body, func(e protocol.Element) bool { return !e.Lock }) {
			return false
		}
	}
	return true
}

// stripFormIDs: die Definition ohne die Kennungen der Objekte (für den Gleichheitsnachweis).
func stripFormIDs(d document.Definition) document.Definition {
	raw, _ := document.Canonical(d)
	d, _ = document.Decode(raw)
	for i := range d.Pages {
		for j := range d.Pages[i].Body {
			d.Pages[i].Body[j].ID = ""
		}
	}
	for i := range d.Masters {
		for j := range d.Masters[i].Header {
			d.Masters[i].Header[j].ID = ""
		}
		for j := range d.Masters[i].Footer {
			d.Masters[i].Footer[j].ID = ""
		}
	}
	return d
}

// stripFreeIDs: wie stripFormIDs, aber Gesperrtes behält seine Kennung. Dort ist auch sie Teil des Nachweises, denn an
// Gesperrtem wäre eine neue Kennung für die Ableitungen eine Änderung.
func stripFreeIDs(d document.Definition) document.Definition {
	out := stripFormIDs(d)
	for i, p := range d.Pages {
		for j, e := range p.Body {
			if e.Lock {
				out.Pages[i].Body[j].ID = e.ID
			}
		}
	}
	if slices.Contains(d.Locked, document.LockMasters) {
		for i, m := range d.Masters {
			for j, e := range m.Header {
				out.Masters[i].Header[j].ID = e.ID
			}
			for j, e := range m.Footer {
				out.Masters[i].Footer[j].ID = e.ID
			}
		}
	}
	return out
}

// designMigrateDef rechnet eine Definition ins neue Format um: Objekte auf die Zeichenfläche und wieder zurück (wie das Speichern im
// Designer ohne Änderung). Gleichheitsnachweis: ohne die Kennungen muss das Ergebnis der Ausgangsdefinition entsprechen und die Prüfung
// der Freigabe dasselbe melden. Gibt die neue Definition zurück oder den Grund (deutsch), warum sie nicht übernommen wird.
func designMigrateDef(doc *document.Document, def document.Definition) (document.Definition, string) {
	t := designMigrateTry(doc, def)
	switch {
	case t.Why != "":
		return def, t.Why
	case t.ProofOnlyCheck():
		return def, "Gleichheitsnachweis nicht erbracht: die Prüfung der Freigabe meldet nach dem Speichern anderes."
	case len(t.Diffs) > 0:
		return def, designMigProofFailed
	}
	return t.Merged, ""
}

// designMigProofFailed: der Grund, wenn der Gleichheitsnachweis scheitert (die Vorlage lässt sich dann nur bestätigt umwandeln).
const designMigProofFailed = "Gleichheitsnachweis nicht erbracht: Öffnen und Speichern würde die Vorlage verändern."

// designMigDiff: eine Abweichung, die das Öffnen und Speichern der Vorlage brächte (für die Vorschau „Trotzdem umwandeln“).
// Part: page (Seite/Objekt), header, footer (Kopf/Fuß des Masters), master (Maße), check (Prüfung der Freigabe), doc (sonstiges).
type designMigDiff struct {
	Part                 string
	Page, Obj            int // ab 1, 0 = keine Angabe
	Field, Before, After string
}

// designMigTry: Ergebnis der Umrechnung. Why = harter Grund (nichts umgerechnet); Diffs = der Gleichheitsnachweis ist nicht erbracht,
// Merged ist dann nur das, was nach Bestätigung gespeichert würde.
type designMigTry struct {
	Merged document.Definition
	Why    string
	Diffs  []designMigDiff
}

// ProofOnlyCheck: nur die Prüfung der Freigabe weicht ab, die Vorlage selbst bleibt gleich.
func (t designMigTry) ProofOnlyCheck() bool {
	if len(t.Diffs) == 0 {
		return false
	}
	for _, d := range t.Diffs {
		if d.Part != "check" {
			return false
		}
	}
	return true
}

// designMigrateTry rechnet um und sammelt, was dabei anders würde (Gleichheitsnachweis).
func designMigrateTry(doc *document.Document, def document.Definition) designMigTry {
	kind := document.Kind(doc.Kind)
	fill := document.IsFill(kind)
	if !fill {
		if why := docDesignable(doc); why != "" {
			return designMigTry{Why: why}
		}
	}
	if doc.BaseID != "" {
		return designMigTry{Why: "Eine Ableitung wird nicht umgerechnet; ihr Aufbau kommt aus der Firmenvorlage."}
	}
	if len(def.Pages) == 0 || len(def.Masters) == 0 {
		return designMigTry{Why: "Das Dokument lässt sich nicht umrechnen."}
	}
	pages, header, footer := formBody(def)
	in := formSaveIn{Header: header, Footer: footer}
	for i, p := range pages {
		master := def.Pages[i].Master
		in.Pages = append(in.Pages, formPageIn{Body: p, Master: &master})
	}
	if designMasterIdx(def) < 0 { // Seiten mit verschiedenen Gestaltungen: jede einzeln mitgeben
		_, masters := formKern(def)
		for i, m := range def.Masters {
			in.Masters = append(in.Masters, formMasterIn{Key: m.Key, Header: masters[i].header, Footer: masters[i].footer})
		}
	}
	var merged document.Definition
	var err error
	if fill {
		merged, err = mergeFormDefinition(def, in, nil)
	} else {
		merged, err = mergeDocCanvas(def, docSaveIn{formSaveIn: in})
	}
	if err == nil {
		err = designApplyRules(doc, def, &merged, in)
	}
	if err != nil {
		return designMigTry{Why: "Das Dokument lässt sich nicht umrechnen."}
	}
	if !designFormatDone(merged) {
		return designMigTry{Why: "Das Dokument bekommt beim Speichern keine Kennungen."}
	}
	t := designMigTry{Merged: merged}
	sa, sb := stripFreeIDs(def), stripFreeIDs(merged)
	a, errA := document.Canonical(sa)
	b, errB := document.Canonical(sb)
	if errA != nil || errB != nil {
		return designMigTry{Why: "Das Dokument lässt sich nicht umrechnen."}
	}
	if string(a) != string(b) {
		t.Diffs = designMigDiffs(a, b)
		if len(t.Diffs) == 0 {
			t.Diffs = []designMigDiff{{Part: "doc"}}
		}
	}
	if nb, na := len(document.Validate(kind, def)), len(document.Validate(kind, merged)); nb != na {
		t.Diffs = append(t.Diffs, designMigDiff{Part: "check", Before: strconv.Itoa(nb), After: strconv.Itoa(na)})
	}
	return t
}

const designMigMaxDiffs = 25

var (
	designMigPagePath = regexp.MustCompile(`^pages\[(\d+)\]\.body\[(\d+)\](?:\.(.*))?$`)
	designMigHeadPath = regexp.MustCompile(`^masters\[(\d+)\]\.(header|footer)\[(\d+)\](?:\.(.*))?$`)
	designMigMastPath = regexp.MustCompile(`^masters\[(\d+)\](?:\.(.*))?$`)
)

// designMigDiffs vergleicht zwei kanonische Definitionen (JSON) und nennt die abweichenden Stellen.
func designMigDiffs(a, b []byte) []designMigDiff {
	var va, vb any
	if json.Unmarshal(a, &va) != nil || json.Unmarshal(b, &vb) != nil {
		return nil
	}
	var out []designMigDiff
	var walk func(path string, x, y any)
	add := func(path string, x, y any) {
		d := designMigDiff{Part: "doc", Field: path, Before: designMigShow(x), After: designMigShow(y)}
		if m := designMigPagePath.FindStringSubmatch(path); m != nil {
			d.Part, d.Page, d.Obj, d.Field = "page", atoi1(m[1]), atoi1(m[2]), m[3]
		} else if m := designMigHeadPath.FindStringSubmatch(path); m != nil {
			d.Part, d.Page, d.Obj, d.Field = m[2], atoi1(m[1]), atoi1(m[3]), m[4]
		} else if m := designMigMastPath.FindStringSubmatch(path); m != nil {
			d.Part, d.Page, d.Field = "master", atoi1(m[1]), m[2]
		}
		out = append(out, d)
	}
	walk = func(path string, x, y any) {
		if len(out) >= designMigMaxDiffs {
			return
		}
		join := func(k string) string {
			if path == "" {
				return k
			}
			return path + "." + k
		}
		switch xv := x.(type) {
		case map[string]any:
			yv, ok := y.(map[string]any)
			if !ok {
				add(path, x, y)
				return
			}
			keys := map[string]bool{}
			for k := range xv {
				keys[k] = true
			}
			for k := range yv {
				keys[k] = true
			}
			for _, k := range slices.Sorted(maps.Keys(keys)) {
				walk(join(k), xv[k], yv[k])
			}
		case []any:
			yv, ok := y.([]any)
			if !ok {
				add(path, x, y)
				return
			}
			for i := 0; i < max(len(xv), len(yv)); i++ {
				var xi, yi any
				if i < len(xv) {
					xi = xv[i]
				}
				if i < len(yv) {
					yi = yv[i]
				}
				walk(fmt.Sprintf("%s[%d]", path, i), xi, yi)
			}
		default:
			if !reflect.DeepEqual(x, y) {
				add(path, x, y)
			}
		}
	}
	walk("", va, vb)
	return out
}

func atoi1(s string) int { n, _ := strconv.Atoi(s); return n + 1 }

// designMigShow: ein Wert für die Anzeige (gekürzt).
func designMigShow(v any) string {
	if v == nil {
		return "–"
	}
	var s string
	switch t := v.(type) {
	case string:
		s = t
	default:
		raw, _ := json.Marshal(t)
		s = string(raw)
	}
	if r := []rune(s); len(r) > 80 {
		s = string(r[:80]) + "…"
	}
	return s
}

// designMigText: eine Abweichung als Zeile in der Sprache der Person.
func designMigText(lang string, d designMigDiff) string {
	var where string
	switch d.Part {
	case "page":
		where = fmt.Sprintf("%s %d, %s %d", tr(lang, "Seite"), d.Page, tr(lang, "Objekt"), d.Obj)
	case "header":
		where = fmt.Sprintf("%s, %s %d", tr(lang, "Kopf"), tr(lang, "Objekt"), d.Obj)
	case "footer":
		where = fmt.Sprintf("%s, %s %d", tr(lang, "Fuß"), tr(lang, "Objekt"), d.Obj)
	case "master":
		where = tr(lang, "Master")
	case "check":
		return fmt.Sprintf("%s: %s → %s", tr(lang, "Offene Angaben der Prüfung vor der Freigabe"), d.Before, d.After)
	default:
		where = tr(lang, "Dokument")
	}
	if d.Field == "" && d.Before == "" && d.After == "" {
		return where
	}
	return fmt.Sprintf("%s · %s: %s → %s", where, d.Field, d.Before, d.After)
}

// designMigClass: die Einordnung eines Dokuments. State: "done", "todo" oder "blocked"; Diffs gefüllt = der Gleichheitsnachweis ist
// gescheitert, die Vorlage lässt sich nur nach Vorschau und ausdrücklicher Bestätigung umwandeln.
type designMigClass struct {
	State, Why string
	Diffs      []designMigDiff
}

// designMigSpecialNeeded: ein Schichtplan oder eine Mail ohne Angaben (Plan oder Mail fehlt in der Definition)?
func designMigSpecialNeeded(kind document.Kind, def document.Definition) bool {
	switch document.DesignKind(kind) {
	case document.DesignPlan:
		return def.Plan == nil
	case document.DesignMail:
		return def.Mail == nil
	}
	return false
}

// designMigrateSpecial ergänzt bei einem Schichtplan oder einer Mail ohne Angaben die mitgelieferten. Gleichheit: Fehlt die Angabe,
// druckt und versendet das PDH mit genau diesen Vorgaben (shiftTemplateFor, mailSpecFor) – es ändert sich nur, dass der Designer
// sie öffnen kann.
func designMigrateSpecial(doc *document.Document, def document.Definition) (document.Definition, string) {
	if doc.BaseID != "" {
		return def, "Eine Ableitung wird nicht umgerechnet; ihr Aufbau kommt aus der Firmenvorlage."
	}
	kind := document.Kind(doc.Kind)
	raw, err := document.Canonical(def)
	if err != nil {
		return def, "Das Dokument lässt sich nicht umrechnen."
	}
	out, err := document.Decode(raw)
	if err != nil {
		return def, "Das Dokument lässt sich nicht umrechnen."
	}
	switch document.DesignKind(kind) {
	case document.DesignPlan:
		if out.Plan != nil {
			return def, ""
		}
		spec := document.DefaultPlanSpec()
		if shiftDocTemplateFromPlan(spec) != shiftDocTemplateDefault {
			return def, "Gleichheitsnachweis nicht erbracht: die Vorgabe des Schichtplans weicht ab."
		}
		out.Plan = &spec
	case document.DesignMail:
		if out.Mail != nil {
			return def, ""
		}
		spec := document.DefaultMailSpec(kind)
		out.Mail = &spec
	default:
		return def, "Dieses Dokument gestaltest du nicht im Designer."
	}
	return out, ""
}

// designMigClassify ordnet ein Dokument ein (q: Datenbank oder Transaktion). Was der Designer nicht bearbeiten kann, gilt nie als
// übernommen, auch wenn die Definition schon Kennungen trägt: Sonst ließen sich die alten Editoren ausblenden, obwohl die Vorlage nur
// dort zu bearbeiten ist.
func (h *Handler) designMigClassify(ctx context.Context, q document.Q, doc *document.Document) designMigClass {
	kind := document.Kind(doc.Kind)
	cls := document.DesignKind(kind)
	if !document.IsFill(kind) && cls == "" {
		return designMigClass{State: "done"}
	}
	num := doc.CurrentRev
	if doc.OpenRev > 0 {
		num = doc.OpenRev
	}
	if doc.BaseID != "" {
		return designMigClass{State: "done"} // eine Ableitung öffnet der Designer so, wie sie ist; umzurechnen ist nichts
	}
	if num == 0 {
		return designMigClass{State: "done"} // ohne Revision gibt es nichts zu übernehmen und nichts zu drucken
	}
	rev, err := h.docStore().Revision(ctx, q, doc.ID, num)
	if err != nil {
		return designMigClass{State: "blocked", Why: "Die Revision lässt sich nicht lesen."}
	}
	if cls == document.DesignPlan || cls == document.DesignMail {
		if !designMigSpecialNeeded(kind, rev.Def) {
			return designMigClass{State: "done"}
		}
		if doc.OpenRev > 0 && doc.OpenState != document.StateDraft {
			return designMigClass{State: "blocked", Why: "Die Revision ist in Prüfung. Nach Freigabe oder Rückgabe erneut übernehmen."}
		}
		if _, why := designMigrateSpecial(doc, rev.Def); why != "" {
			return designMigClass{State: "blocked", Why: why}
		}
		return designMigClass{State: "todo", Why: "Die Angaben fehlen; die mitgelieferten werden ergänzt (Ausgabe wie bisher)."}
	}
	if designFormatDone(rev.Def) {
		return designMigClass{State: "done"}
	}
	if doc.OpenRev > 0 && doc.OpenState != document.StateDraft {
		return designMigClass{State: "blocked", Why: "Die Revision ist in Prüfung. Nach Freigabe oder Rückgabe erneut übernehmen."}
	}

	t := designMigrateTry(doc, rev.Def)
	switch {
	case t.Why != "":
		return designMigClass{State: "blocked", Why: t.Why}
	case t.ProofOnlyCheck():
		return designMigClass{State: "blocked", Why: "Gleichheitsnachweis nicht erbracht: die Prüfung der Freigabe meldet nach dem Speichern anderes.", Diffs: t.Diffs}
	case len(t.Diffs) > 0:
		return designMigClass{State: "blocked", Why: designMigProofFailed, Diffs: t.Diffs}
	}
	return designMigClass{State: "todo"}
}

// designFallbackLabels: die Rückfall-Schalter, die den Betrieb auf den alten Weg lenken (Einstellung → Beschriftung).
func (h *Handler) designFallbackLabels(ctx context.Context) []string {
	list := []struct{ key, label string }{
		{settingLabelEditorFallback, "Etiketten im alten Editor gestalten"},
		{settingFormEditorFallback, "Ausfüllformulare im alten Editor gestalten"},
		{settingDocEditorFallback, "Protokolle, Scheine, Schichtplan und Mails im alten Editor gestalten"},
		{settingLabelsFallback, "Etiketten mit den alten Vorlagen drucken"},
		{settingFormsFallback, "Protokolle mit der mitgelieferten Vorlage erzeugen"},
		{settingFormsFallbackSpecial, "Schichtplan-PDF und Mails mit den fest eingebauten Texten erzeugen"},
		{settingFormsFallbackSlides, "Folien aus den alten Einstellungen zeigen"},
	}
	for _, f := range formFallbackKeys {
		list = append(list, struct{ key, label string }{f.Setting, f.Label})
	}
	var out []string
	for _, f := range list {
		if h.appSetting(ctx, f.key, "0") == "1" {
			out = append(out, f.label)
		}
	}
	return out
}

// designMigScan liest den Stand aller Arten (alle Dokumente, unabhängig davon, wer fragt).
func (h *Handler) designMigScan(ctx context.Context) *designMigState {
	st := &designMigState{Complete: true}
	st.Fallbacks = h.designFallbackLabels(ctx)
	st.Active = len(st.Fallbacks) == 0
	for _, p := range document.Profiles() {
		if !p.EditorActive {
			st.Active = false
		}
		k := designMigKind{Key: string(p.Kind), Label: p.Label}
		docs, err := h.docStore().List(ctx, h.db, document.Filter{Kind: string(p.Kind), Limit: 2000})
		if err != nil {
			k.Blocked = append(k.Blocked, designMigIssue{Name: "–", Reason: "Die Dokumente lassen sich nicht lesen."})
		} else if len(docs) >= 2000 {
			k.Blocked = append(k.Blocked, designMigIssue{Name: "–", Reason: "Zu viele Dokumente dieser Art für die Prüfung (mehr als 1999)."})
		}
		k.Total = len(docs)
		kind := p.Kind
		k.Migratable = document.IsFill(kind) || document.DesignKind(kind) == document.DesignCanvas || document.IsLabel(kind) || kind == document.KindSlide
		for _, d := range docs {
			c := h.designMigClassify(ctx, h.db, d)
			is := designMigIssue{ID: d.ID, Number: d.Number, Name: d.Name, Reason: c.Why, Diffs: c.Diffs, Force: c.State == "blocked" && len(c.Diffs) > 0}
			switch c.State {
			case "done":
				k.Done++
			case "todo":
				k.Todo = append(k.Todo, is)
			default:
				k.Blocked = append(k.Blocked, is)
			}
		}
		switch {
		case document.IsLabel(kind):
			if h.labelsLegacy(ctx) {
				k.Blocked = append(k.Blocked, designMigIssue{Name: "–", Reason: "Die Etiketten laufen im Rückfall auf die alte Tabelle label_templates."})
			} else if h.labelsPending(ctx) {
				k.Todo = append(k.Todo, designMigIssue{Name: "label_templates", Reason: "Vorlagen der alten Tabelle label_templates sind noch nicht als Dokumente übernommen."})
			}
		case kind == document.KindSlide:
			var n int
			if err := h.db.QueryRow(ctx, `SELECT count(*) FROM terminal_slides WHERE document_id IS NULL AND kind <> $1`, slideKindDokument).Scan(&n); err != nil {
				k.Blocked = append(k.Blocked, designMigIssue{Name: "–", Reason: "Die Folien lassen sich nicht lesen."})
			} else if n > 0 {
				k.Todo = append(k.Todo, designMigIssue{Name: "terminal_slides", Reason: "Folien des Infobildschirms ohne Dokument werden als Dokument angelegt."})
			}
		}
		if len(k.Todo)+len(k.Blocked) > 0 {
			st.Complete = false
		}
		st.Kinds = append(st.Kinds, k)
	}
	return st
}

// designMigState: der Stand, kurz zwischengespeichert (der Arbeitsplatz und die Schalterprüfung fragen oft).
func (h *Handler) designMigStateCached(ctx context.Context) *designMigState {
	h.designMigMu.Lock()
	defer h.designMigMu.Unlock()
	if h.designMig != nil && time.Since(h.designMigAt) < designMigTTL {
		return h.designMig
	}
	h.designMig, h.designMigAt = h.designMigScan(ctx), time.Now()
	return h.designMig
}

func (h *Handler) designMigForget() {
	h.designMigMu.Lock()
	h.designMig = nil
	h.designMigMu.Unlock()
}

// oldEditorsHidden: sind die Links in die alten Editoren ausgeblendet? Nur wenn der Schalter an ist und weiterhin alles migriert und
// aktiv ist; sonst bleiben sie, auch bei einem Fehler beim Lesen (Notbremse).
func (h *Handler) oldEditorsHidden(ctx context.Context) bool {
	if h.db == nil || h.appSetting(ctx, settingDesignHideOld, "0") != "1" {
		return false
	}
	return h.designMigStateCached(ctx).Ready()
}

// ---------- Ausführen ----------

// designMigrateDoc übernimmt ein Dokument. changed=false mit Grund: nicht angefasst. force: auch wenn der Gleichheitsnachweis
// scheitert – nur nach Vorschau und ausdrücklicher Bestätigung (DesignMigrateForce); alles andere (Rechte, Revision im Entwurf,
// Freigegebenes bleibt) gilt unverändert.
func (h *Handler) designMigrateDoc(r *http.Request, id string, force bool) (changed bool, reason string, err error) {
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return false, "", err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit wirkungslos
	st := h.docStore()
	if _, err := tx.Exec(ctx, `SELECT 1 FROM documents WHERE id = $1::uuid FOR UPDATE`, id); err != nil {
		return false, "", err
	}
	doc, err := st.Get(ctx, tx, id)
	if err != nil {
		return false, "Das Dokument gibt es nicht.", nil
	}
	if ok, why := h.docCan(r, doc, dactEdit); !ok {
		return false, why, nil
	}
	if !h.designHas(r, permDesignEdit, doc) {
		return false, "Dir fehlt das Recht „Design: gestalten und speichern“.", nil
	}
	class := h.designMigClassify(ctx, tx, doc)
	forced := force && class.State == "blocked" && len(class.Diffs) > 0
	if class.State != "todo" && !forced {
		return false, class.Why, nil
	}
	actor := docActor(r)
	var rev *document.Revision
	if doc.OpenRev > 0 {
		rev, err = st.Revision(ctx, tx, doc.ID, doc.OpenRev)
	} else {
		rev, err = st.NewRevision(ctx, tx, doc.ID, designMigNote, actor)
	}
	if err != nil {
		return false, h.docMsg(r, err), nil
	}
	var def document.Definition
	switch {
	case designMigSpecialNeeded(document.Kind(doc.Kind), rev.Def):
		var why string
		if def, why = designMigrateSpecial(doc, rev.Def); why != "" {
			return false, why, nil
		}
	case forced:
		t := designMigrateTry(doc, rev.Def)
		if t.Why != "" {
			return false, t.Why, nil
		}
		def = t.Merged
	default:
		var why string
		if def, why = designMigrateDef(doc, rev.Def); why != "" {
			return false, why, nil
		}
	}
	note := rev.ChangeNote
	switch {
	case forced && (strings.TrimSpace(note) == "" || note == designMigNote):
		note = designMigNoteForced
	case strings.TrimSpace(note) == "":
		note = designMigNote
	}
	if err := st.SaveDraft(ctx, tx, rev.ID, def, note, rev.EditedAt, actor); err != nil {
		return false, h.docMsg(r, err), nil
	}
	if err := tx.Commit(ctx); err != nil {
		return false, "", err
	}
	componentLog("design").Info().Str("dokument", doc.ID).Str("art", doc.Kind).Int("revision", rev.Rev).Bool("bestaetigt_mit_abweichungen", forced).Int("abweichungen", len(class.Diffs)).Str("von", getUser(r).ID).Msg("dokument ins neue format übernommen")
	return true, "", nil
}

// DesignMigrate: POST /design/migrate – art=<Art>|all.
func (h *Handler) DesignMigrate(w http.ResponseWriter, r *http.Request) {
	if !h.designAll(r, permDesignEdit) {
		http.Error(w, tr(h.requestLang(r), "Dir fehlt das Recht „Design: gestalten und speichern“."), http.StatusForbidden)
		return
	}
	if h.protoStandIn(r) {
		http.Error(w, tr(h.requestLang(r), msgProtoStandIn), http.StatusForbidden)
		return
	}
	art := r.FormValue("art")
	ctx := r.Context()
	h.designMigForget()
	st := h.designMigScan(ctx)
	ok, skip := 0, 0
	for _, k := range st.Kinds {
		if art != "all" && art != k.Key {
			continue
		}
		kind := document.Kind(k.Key)
		switch {
		case document.IsLabel(kind):
			if len(k.Todo) > 0 && !h.labelsLegacy(ctx) {
				if err := h.EnsureLabelDocuments(ctx); err != nil {
					componentLog("design").Warn().Err(err).Msg("etiketten übernehmen")
					skip++
				} else {
					ok++
				}
			}
		case kind == document.KindSlide:
			if len(k.Todo) > 0 {
				if err := h.EnsureSlideDocuments(ctx); err != nil {
					componentLog("design").Warn().Err(err).Msg("folien übernehmen")
					skip++
				} else {
					ok++
				}
			}
		default:
			for _, is := range k.Todo {
				changed, _, err := h.designMigrateDoc(r, is.ID, false)
				switch {
				case err != nil:
					componentLog("design").Warn().Err(err).Str("dokument", is.ID).Msg("dokument übernehmen")
					skip++
				case changed:
					ok++
				default:
					skip++
				}
			}
		}
	}
	h.designMigForget()
	componentLog("design").Info().Str("art", art).Int("übernommen", ok).Int("nicht", skip).Str("von", getUser(r).ID).Msg("vorlagen ins neue format übernommen")
	http.Redirect(w, r, "/design?mig_ok="+strconv.Itoa(ok)+"&mig_skip="+strconv.Itoa(skip)+"#migrate", http.StatusSeeOther)
}

// DesignMigrateForce: POST /design/migrate/force – id=<Dokument>, confirm=1. Wandelt eine Vorlage um, bei der der Gleichheitsnachweis
// gescheitert ist, nachdem die Person die Abweichungen in der Vorschau gesehen und bestätigt hat. Es entsteht wie sonst ein Entwurf
// (Freigegebenes bleibt unverändert); ohne Bestätigung geschieht nichts.
func (h *Handler) DesignMigrateForce(w http.ResponseWriter, r *http.Request) {
	if !h.designAll(r, permDesignEdit) {
		http.Error(w, tr(h.requestLang(r), "Dir fehlt das Recht „Design: gestalten und speichern“."), http.StatusForbidden)
		return
	}
	if h.protoStandIn(r) {
		http.Error(w, tr(h.requestLang(r), msgProtoStandIn), http.StatusForbidden)
		return
	}
	id := r.FormValue("id")
	if !isUUIDString(id) || r.FormValue("confirm") != "1" {
		http.Redirect(w, r, "/design?mig_err=confirm#migrate", http.StatusSeeOther)
		return
	}
	h.designMigForget()
	changed, why, err := h.designMigrateDoc(r, id, true)
	ok, skip := 0, 1
	if err != nil {
		componentLog("design").Warn().Err(err).Str("dokument", id).Msg("dokument mit bestätigten abweichungen übernehmen")
	} else if changed {
		ok, skip = 1, 0
	} else {
		componentLog("design").Info().Str("dokument", id).Str("grund", why).Msg("übernahme mit bestätigten abweichungen nicht möglich")
	}
	h.designMigForget()
	http.Redirect(w, r, "/design?mig_ok="+strconv.Itoa(ok)+"&mig_skip="+strconv.Itoa(skip)+"#migrate", http.StatusSeeOther)
}

// DesignMigrateHide: POST /design/migrate/hide – hide=1 schaltet ein (nur wenn alles migriert und aktiv ist), sonst aus.
func (h *Handler) DesignMigrateHide(w http.ResponseWriter, r *http.Request) {
	if !h.designAll(r, permDesignAdmin) {
		http.Error(w, tr(h.requestLang(r), "Dir fehlt das Recht, den Design-Bereich zu verwalten."), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	want := r.FormValue("hide") == "1"
	h.designMigForget()
	flash := "hide_off"
	if want {
		if !h.designMigScan(ctx).Ready() {
			http.Redirect(w, r, "/design?mig_err=hide#migrate", http.StatusSeeOther)
			return
		}
		flash = "hide_on"
	}
	if err := h.setAppSetting(ctx, settingDesignHideOld, map[bool]string{true: "1", false: "0"}[want]); err != nil {
		http.Error(w, tr(h.requestLang(r), h.docMsg(r, err)), http.StatusInternalServerError)
		return
	}
	h.designMigForget()
	componentLog("design").Info().Bool("ausblenden", want).Str("von", getUser(r).ID).Msg("alte editoren ausblenden umgestellt")
	http.Redirect(w, r, "/design?mig_flash="+flash+"#migrate", http.StatusSeeOther)
}

// ---------- Ansicht ----------

type designMigRow struct {
	Key, Label      string
	Total, Done     int
	Todo, Blocked   []designMigIssue
	TodoN, BlockedN int
	Migratable      bool
	Pending         bool // gibt etwas zu übernehmen
}

type designMigView struct {
	Rows          []designMigRow
	Complete      bool
	Active        bool
	Hide          bool // Einstellung an
	Effective     bool // wirkt gerade
	CanSwitch     bool
	Fallbacks     []string
	OK, Skip      int
	Flash         string
	HasResult     bool
	SomethingToDo bool
}

// designMigViewFor baut die Ansicht für den Arbeitsplatz (nur für Personen mit design.edit überall).
func (h *Handler) designMigViewFor(r *http.Request, lang string) *designMigView {
	if !h.designAll(r, permDesignEdit) {
		return nil
	}
	ctx := r.Context()
	st := h.designMigStateCached(ctx)
	v := &designMigView{Complete: st.Complete, Active: st.Active, CanSwitch: h.designAll(r, permDesignAdmin)}
	v.Hide = h.appSetting(ctx, settingDesignHideOld, "0") == "1"
	v.Effective = v.Hide && st.Ready()
	for _, f := range st.Fallbacks {
		v.Fallbacks = append(v.Fallbacks, tr(lang, f))
	}
	tl := func(in []designMigIssue) []designMigIssue {
		out := make([]designMigIssue, 0, len(in))
		for _, is := range in {
			is.Reason = tr(lang, is.Reason)
			for _, d := range is.Diffs {
				is.Lines = append(is.Lines, designMigText(lang, d))
			}
			out = append(out, is)
		}
		return out
	}
	for _, k := range st.Kinds {
		if k.Total == 0 && len(k.Todo)+len(k.Blocked) == 0 {
			continue
		}
		row := designMigRow{Key: k.Key, Label: tr(lang, k.Label), Total: k.Total, Done: k.Done, Todo: tl(k.Todo), Blocked: tl(k.Blocked),
			TodoN: len(k.Todo), BlockedN: len(k.Blocked), Migratable: k.Migratable, Pending: k.Migratable && len(k.Todo) > 0}
		if row.Pending {
			v.SomethingToDo = true
		}
		v.Rows = append(v.Rows, row)
	}
	q := r.URL.Query()
	if q.Has("mig_ok") || q.Has("mig_skip") {
		v.HasResult = true
		v.OK, _ = strconv.Atoi(q.Get("mig_ok"))
		v.Skip, _ = strconv.Atoi(q.Get("mig_skip"))
	}
	switch {
	case q.Get("mig_err") == "hide":
		v.Flash = "hide_denied"
	case q.Get("mig_err") == "confirm":
		v.Flash = "force_confirm"
	case slices.Contains([]string{"hide_on", "hide_off"}, q.Get("mig_flash")):
		v.Flash = q.Get("mig_flash")
	}
	return v
}

// designMigSummary: eine Zeile für Tests und das Protokoll.
func (s *designMigState) String() string {
	var b strings.Builder
	for _, k := range s.Kinds {
		fmt.Fprintf(&b, "%s %d/%d todo=%d blocked=%d; ", k.Key, k.Done, k.Total, len(k.Todo), len(k.Blocked))
	}
	return b.String()
}
