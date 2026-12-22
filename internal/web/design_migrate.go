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
//   - einen Schalter „Alte Editoren ausblenden“ (Einstellung design.hide_old_editors, Vorgabe aus). Er lässt sich nur einschalten,
//     wenn (neue Editoren aktiv) UND (alle Vorlagen im neuen Format) gelten, und wirkt nur, solange beides weiter gilt; wird ein
//     Rückfall-Schalter eingeschaltet oder kommt eine Vorlage im alten Format dazu, sind die Links sofort wieder da.
//
// Rechte: Übernehmen verlangt design.edit überall (Schalter: design.admin überall) und je Dokument design.edit und das Bearbeiten-Recht
// der Formulare an der Abteilung des Dokuments. Es gibt kein neues Recht.

import (
	"context"
	"fmt"
	"net/http"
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
)

// designMigIssue: ein Dokument in der Vorschau oder in der Liste der nicht übernehmbaren.
type designMigIssue struct{ ID, Number, Name, Reason string }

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
		if len(m.Header)+len(m.Footer) > 0 {
			return false
		}
	}
	for _, p := range def.Pages {
		if len(p.Body) > 0 {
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

// designMigrateDef rechnet eine Definition ins neue Format um: Objekte auf die Zeichenfläche und wieder zurück (wie das Speichern im
// Designer ohne Änderung). Gleichheitsnachweis: ohne die Kennungen muss das Ergebnis der Ausgangsdefinition entsprechen und die Prüfung
// der Freigabe dasselbe melden. Gibt die neue Definition zurück oder den Grund (deutsch), warum sie nicht übernommen wird.
func designMigrateDef(doc *document.Document, def document.Definition) (document.Definition, string) {
	kind := document.Kind(doc.Kind)
	fill := document.IsFill(kind)
	if fill {
		if why := formDesignable(doc, def); why != "" {
			return def, why
		}
	} else if why := docDesignable(doc, def); why != "" {
		return def, why
	}
	pages, header, footer := formBody(def)
	in := formSaveIn{Header: header, Footer: footer}
	for _, p := range pages {
		in.Pages = append(in.Pages, struct {
			Body []protocol.Element `json:"body"`
		}{Body: p})
	}
	var merged document.Definition
	var err error
	if fill {
		merged, err = mergeFormDefinition(def, in, nil)
	} else {
		merged, err = mergeDocCanvas(def, docSaveIn{formSaveIn: in})
	}
	if err != nil {
		return def, "Das Dokument lässt sich nicht umrechnen."
	}
	a, errA := document.Canonical(stripFormIDs(def))
	b, errB := document.Canonical(stripFormIDs(merged))
	if errA != nil || errB != nil || string(a) != string(b) {
		return def, "Gleichheitsnachweis nicht erbracht: Öffnen und Speichern würde die Vorlage verändern."
	}
	if len(document.Validate(kind, def)) != len(document.Validate(kind, merged)) {
		return def, "Gleichheitsnachweis nicht erbracht: die Prüfung der Freigabe meldet nach dem Speichern anderes."
	}
	if !designFormatDone(merged) {
		return def, "Das Dokument bekommt beim Speichern keine Kennungen."
	}
	return merged, ""
}

// designMigClassify ordnet ein Dokument ein: "done", "todo" oder "blocked" (mit Grund). q: Datenbank oder Transaktion.
func (h *Handler) designMigClassify(ctx context.Context, q document.Q, doc *document.Document) (string, string) {
	kind := document.Kind(doc.Kind)
	if !document.IsFill(kind) && document.DesignKind(kind) != document.DesignCanvas {
		return "done", ""
	}
	num := doc.CurrentRev
	if doc.OpenRev > 0 {
		num = doc.OpenRev
	}
	if num == 0 {
		return "blocked", "Das Dokument hat keine Revision."
	}
	rev, err := h.docStore().Revision(ctx, q, doc.ID, num)
	if err != nil {
		return "blocked", "Die Revision lässt sich nicht lesen."
	}
	if designFormatDone(rev.Def) {
		return "done", ""
	}
	if doc.OpenRev > 0 && doc.OpenState != document.StateDraft {
		return "blocked", "Die Revision ist in Prüfung. Nach Freigabe oder Rückgabe erneut übernehmen."
	}
	if _, why := designMigrateDef(doc, rev.Def); why != "" {
		return "blocked", why
	}
	return "todo", ""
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
			state, why := h.designMigClassify(ctx, h.db, d)
			is := designMigIssue{ID: d.ID, Number: d.Number, Name: d.Name, Reason: why}
			switch state {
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

// designMigrateDoc übernimmt ein Dokument. changed=false mit Grund: nicht angefasst.
func (h *Handler) designMigrateDoc(r *http.Request, id string) (changed bool, reason string, err error) {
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
	if state, why := h.designMigClassify(ctx, tx, doc); state != "todo" {
		return false, why, nil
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
	def, why := designMigrateDef(doc, rev.Def)
	if why != "" {
		return false, why, nil
	}
	note := rev.ChangeNote
	if strings.TrimSpace(note) == "" {
		note = designMigNote
	}
	if err := st.SaveDraft(ctx, tx, rev.ID, def, note, rev.EditedAt, actor); err != nil {
		return false, h.docMsg(r, err), nil
	}
	if err := tx.Commit(ctx); err != nil {
		return false, "", err
	}
	componentLog("design").Info().Str("dokument", doc.ID).Str("art", doc.Kind).Int("revision", rev.Rev).Str("von", getUser(r).ID).Msg("dokument ins neue format übernommen")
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
				changed, _, err := h.designMigrateDoc(r, is.ID)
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
