package web

// D7: Bearbeiten der Dokumentarten ohne Zeichenfläche – Schichtplan (Planraster mit Kopf, Fuß und Legende)
// und Mail (Betreff und Text mit Variablen). Gleiche Adresse und Rechte wie der Editor der Protokolle.

import (
	"errors"
	"html"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"pdh/internal/modules/document"
)

type docSpecialLegend struct {
	Key, Label string
	On         bool
}

type docSpecialData struct {
	BaseData
	ID, Number, Name, Kind string
	RevNum                 int
	Shift, Mail, Protocol  bool
	MailText               bool
	A3                     bool
	Portrait               bool // A4 hoch, im Designer gewählt
	Plan                   document.PlanSpec
	Legend                 []docSpecialLegend
	Subject, Paragraphs    string
	Footer, Sender         bool
	Vars                   []docEditVar
	Note, Edited, Msg, Err string
	Derived                bool
	InDesigner             bool
	Problems               []string
}

var shiftLegendLabels = map[string]string{
	document.LegendUnder:    "Mindestbesetzung unterschritten",
	document.LegendVacation: "Urlaub",
	document.LegendExternal: "extern = ohne Benutzerkonto",
	document.LegendPending:  "? = beantragt, noch nicht genehmigt",
	document.LegendDraft:    "* = Entwurf, noch nicht veröffentlicht",
}

// docSpecialEdit: GET/POST des Editors einer Schichtplan- oder Mail-Revision (Entwurf).
func (h *Handler) docSpecialEdit(w http.ResponseWriter, r *http.Request, doc *document.Document, rev *document.Revision, info document.KindInfo) {
	lang := h.requestLang(r)
	errMsg := ""
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Ungültige Eingabe", http.StatusBadRequest)
			return
		}
		if doc.BaseID != "" {
			errMsg = tr(lang, "Ableitungen erben Planraster und Mailtext der Firmenvorlage. Bitte dort ändern.")
		} else if msg := h.docSpecialSave(r, doc, rev, info); msg != "" {
			errMsg = msg
		} else {
			http.Redirect(w, r, "/documents/"+doc.ID+"/revisions/"+strconv.Itoa(rev.Rev)+"/edit?ok=1", http.StatusSeeOther)
			return
		}
		if again, err := h.docStore().Revision(r.Context(), h.db, doc.ID, rev.Rev); err == nil {
			rev = again
		}
	}
	def := rev.Def
	d := docSpecialData{BaseData: h.docBase(r, doc.Number+" "+doc.Name), ID: doc.ID, Number: doc.Number, Name: doc.Name, Kind: doc.Kind,
		RevNum: rev.Rev, Shift: info.Class == document.ClassShift, Mail: info.Class == document.ClassMail, Note: rev.ChangeNote,
		Err: errMsg, Derived: doc.BaseID != "", A3: def.Format.Size == "A3", Portrait: planSizeOf(def.Format) == "a4p"}
	if r.URL.Query().Get("ok") == "1" {
		d.Msg = tr(d.Lang, "Gespeichert.")
	}
	if rev.EditedAt != nil {
		d.Edited = rev.EditedAt.Format(time.RFC3339Nano)
	}
	if def.Plan != nil {
		d.Plan = *def.Plan
	}
	for _, k := range document.LegendKeys {
		on := false
		for _, l := range d.Plan.Legend {
			on = on || l == k
		}
		d.Legend = append(d.Legend, docSpecialLegend{Key: k, Label: tr(d.Lang, shiftLegendLabels[k]), On: on})
	}
	d.MailText = document.IsMailText(document.Kind(doc.Kind))
	if def.Mail != nil {
		d.Subject = def.Mail.Subject
		d.Paragraphs = strings.Join(def.Mail.Paragraphs, "\n")
		d.Footer, d.Sender = def.Mail.Footer, def.Mail.Sender
	}
	for k, v := range document.MailVars(document.Kind(doc.Kind)) {
		d.Vars = append(d.Vars, docEditVar{k, tr(d.Lang, v)})
	}
	sort.Slice(d.Vars, func(i, j int) bool { return d.Vars[i].Key < d.Vars[j].Key })
	for _, p := range document.Validate(document.Kind(doc.Kind), def) {
		d.Problems = append(d.Problems, p.Path+": "+p.Text)
	}
	d.InDesigner = !h.docEditorLegacyFor(r.Context(), doc.Kind) && formDraftRev(doc) == rev.Rev
	h.render(w, "document_special", d)
}

// docSpecialSave übernimmt das Formular in den Entwurf; liefert eine Fehlermeldung oder "".
func (h *Handler) docSpecialSave(r *http.Request, doc *document.Document, rev *document.Revision, info document.KindInfo) string {
	lang := h.requestLang(r)
	def := rev.Def
	switch info.Class {
	case document.ClassShift:
		p := document.PlanSpec{Title: strings.TrimSpace(r.PostFormValue("titel")),
			Logo: r.PostFormValue("logo") != "", Company: r.PostFormValue("firma") != "", Address: r.PostFormValue("adresse") != "",
			Stand: r.PostFormValue("stand") != "", Filters: r.PostFormValue("filter") != "", Responsible: r.PostFormValue("verantwortlich") != "",
			Legal: r.PostFormValue("pflicht") != "", PageNumbers: r.PostFormValue("seiten") != ""}
		for _, k := range document.LegendKeys {
			if r.PostFormValue("legende_"+k) != "" {
				p.Legend = append(p.Legend, k)
			}
		}
		def.Plan = &p
		if !setPlanSize(&def, r.PostFormValue("format")) {
			setPlanSize(&def, "a4")
		}
	case document.ClassMail:
		m := document.MailSpec{Footer: r.PostFormValue("fusszeile") != "", Sender: r.PostFormValue("absender") != ""}
		if document.IsMailText(document.Kind(doc.Kind)) {
			m.Subject = strings.TrimSpace(r.PostFormValue("betreff"))
			for _, l := range strings.Split(strings.ReplaceAll(r.PostFormValue("text"), "\r", ""), "\n") {
				if strings.TrimSpace(l) != "" {
					m.Paragraphs = append(m.Paragraphs, strings.TrimSpace(l))
				}
			}
		}
		if def.Mail != nil {
			m.Signature = def.Mail.Signature // die eigene Signatur kennt nur der neue Designer; hier bleibt sie, wie sie ist
		}
		def.Mail = &m
	default:
		return tr(lang, "Ungültige Eingabe")
	}
	var edited *time.Time
	if s := r.PostFormValue("edited"); s != "" {
		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return tr(lang, "Ungültige Eingabe")
		}
		edited = &t
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		return h.docMsg(r, err)
	}
	defer tx.Rollback(r.Context())
	if err := h.docStore().SaveDraft(r.Context(), tx, rev.ID, def, r.PostFormValue("notiz"), edited, docActor(r)); err != nil {
		if errors.Is(err, document.ErrStale) {
			return tr(lang, "Der Entwurf wurde inzwischen von jemand anderem geändert. Bitte neu laden.")
		}
		return h.docMsg(r, err)
	}
	if err := tx.Commit(r.Context()); err != nil {
		return h.docMsg(r, err)
	}
	return ""
}

// shiftPreviewDoc: kleiner Beispielplan für die Vorschau des Dokuments „Schichtplan“.
func shiftPreviewDoc(size string) *shiftPDFDoc {
	start := time.Date(2026, 12, 21, 0, 0, 0, 0, time.Local)
	d := &shiftPDFDoc{Lang: "de", Title: []string{"Beispielabteilung"}, Stamp: time.Now(),
		Company: "Muster Werke GmbH", Address: "Industriestraße 5 · 86150 Augsburg", Legal: "Muster Werke GmbH · HRB 1", By: "Beispielperson",
		Responsible: []string{"Beispielperson"}, HasDraft: true, HasPending: true, HasExternal: true}
	d.setSize(size)
	var week shiftPDFWeek
	for i := range week.Days {
		week.Days[i] = shiftPDFDay{Date: start.AddDate(0, 0, i)}
	}
	week.Shifts = []shiftPDFRow{
		{Title: "Frühschicht", Sub: "F · 06:00–14:00 · min. 2", Color: "#3B82F6", MinStaff: 2},
		{Title: "Spätschicht", Sub: "S · 14:00–22:00 · min. 2", Color: "#F59E0B", MinStaff: 2},
	}
	for s := range week.Shifts {
		for i := 0; i < 5; i++ {
			week.Shifts[s].Cells[i].People = []shiftPDFChip{{Name: "Person " + strconv.Itoa(s*2+1)}, {Name: "Person " + strconv.Itoa(s*2+2), Draft: i == 4}}
		}
	}
	week.Shifts[1].Cells[6].Under = true
	d.Weeks = []shiftPDFWeek{week}
	return d
}

// docSpecialPreview: Vorschau eines Schichtplan- oder Mail-Dokuments (PDF bzw. HTML mit Beispielwerten).
func (h *Handler) docSpecialPreview(w http.ResponseWriter, r *http.Request, doc *document.Document, def document.Definition, info document.KindInfo) {
	if info.Class == document.ClassShift && def.Plan != nil {
		pd := shiftPreviewDoc(planSizeOf(def.Format))
		pd.Logo = h.exportLogoFile() // wie im echten PDF: das Logo der Firma, sofern eingerichtet
		frame, err := h.shiftFrame(r.Context(), &def, !pd.Portrait, actorIDOf(r))
		if err != nil {
			http.Error(w, h.docMsg(r, err), http.StatusInternalServerError)
			return
		}
		if frame != nil {
			frame.Number = doc.Number
		}
		pd.Frame = frame
		data, err := renderShiftPDFWith(pd, shiftDocTemplateFromPlan(*def.Plan))
		if err != nil {
			http.Error(w, h.docMsg(r, err), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", `inline; filename="`+strings.ReplaceAll(doc.Number, `"`, "")+`-Vorschau.pdf"`)
		w.Header().Set("Cache-Control", "private, no-store")
		_, _ = w.Write(data)
		return
	}
	if info.Class == document.ClassMail && def.Mail != nil {
		subject, body := "(Betreff der Mail)", "<p>"+tr(h.requestLang(r), "Dieses Dokument bestimmt nur Fußzeile und Absendername der übrigen Mails.")+"</p>"
		if vars := h.mailPreviewVars(r, document.Kind(doc.Kind)); vars != nil {
			subject, body = document.RenderMail(*def.Mail, vars)
		}
		if def.Mail.Footer {
			general := *def.Mail
			if document.IsMailText(document.Kind(doc.Kind)) {
				general = h.mailSpecFor(r.Context(), document.KindMailGeneral)
			}
			body = mailAppendFooter(body, h.mailFooterPreview(r.Context(), general, actorIDOf(r)))
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, no-store")
		_, _ = w.Write([]byte("<!doctype html><meta charset=utf-8><title>" + html.EscapeString(doc.Number) + "</title><body style=\"font-family:sans-serif\"><p><b>" +
			html.EscapeString(subject) + "</b></p><hr>" + body))
		return
	}
	http.Error(w, "Keine Vorschau", http.StatusUnprocessableEntity)
}

// mailPreviewVars: Beispielwerte der Variablen einer Mail-Art für die Vorschau; nil für „Absender und Fußzeile“.
func (h *Handler) mailPreviewVars(r *http.Request, kind document.Kind) map[string]string {
	app := firstNonEmpty(h.branding().AppName, "PDH")
	company := h.company(r.Context()).Name
	switch kind {
	case document.KindMailProtocol:
		return map[string]string{"Art": "Wartungsprotokoll", "Nummer": "WP-0001", "Titel": "Beispielprotokoll",
			"Freigabe": "Freigegeben von Beispielperson am 01.01.2027, 08:00 Uhr.", "Firma": company}
	case document.KindMailNotify:
		p := systemMailParts("📌 Neu für dich: Störung **Presse 3 steht**.\n/faults/beispiel", "https://pdh.example", app)
		return map[string]string{"App": app, "Betreff": p.first, "BetreffApp": p.subjectApp, "Meldung": p.lines, "Link": p.link, "Firma": company}
	case document.KindMailReset:
		link := "https://pdh.example/login/reset?token=BEISPIEL"
		return map[string]string{"App": app, "Name": "Beispielperson", "Link": link,
			"Knopf": `<p><a href="` + html.EscapeString(link) + `">Neues Passwort vergeben</a></p>`}
	case document.KindMailTest:
		return map[string]string{"App": app, "Name": "Beispielperson", "Zeit": "01.01.2027 08:00", "Von": "Beispielperson"}
	}
	return nil
}

func actorIDOf(r *http.Request) string {
	if u := getUser(r); u != nil {
		return u.ID
	}
	return ""
}
