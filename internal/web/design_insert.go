package web

// Menü- und Knopfleiste über der Zeichenfläche aller Designer (Paket „Einfügen“, 0.82.361): Objekte einfügen, Variablen einfügen
// (durchsuchbar, nach Gruppen, mit Beispielwert) und „Mit KI vorschlagen“.
//
// Die Variablen sind genau der Katalog der Art (document.Info(...).Catalog.Fields, bei Etiketten die Felder der Art) – dieselbe
// Positivliste, gegen die auch das Speichern prüft. Die KI nutzt die vorhandene Copilot-Anbindung (Server-Einstellungen →
// Copilot; kein eigener Zugang, kein eigenes Recht: es gilt „Design: gestalten“ am Dokument). Sie bekommt nur die Beschreibung
// der Person sowie Schlüssel und Beschriftungen des Katalogs – nie Datensätze, Personen- oder Firmendaten. Ihre Antwort wird
// streng geprüft (validateInsertProposal): nur Objektarten und Schlüssel des Profils, kein HTML, keine Skripte, keine fremden
// Platzhalter. Übernommen wird erst nach Vorschau durch die Person.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/document"
)

const (
	insertMaxItems   = 12
	insertMaxText    = 200
	insertMaxSummary = 200
	insertMaxPrompt  = 400
	insertMinPrompt  = 3
	insertMaxFields  = 200
	insertAIBody     = 4 << 10
	insertAITimeout  = 60 * time.Second
)

// insertField: eine Variable der Liste „Variable einfügen“.
type insertField struct {
	Key, Label, Sample, Group string
}

// insertAILimit: höchstens 12 Anfragen je Person in 10 Minuten (jede ist ein bezahlter Aufruf beim KI-Anbieter).
var insertAILimit = &easyLimiter{hits: map[string][]time.Time{}}

// designInsertFields: die Variablen und die einfügbaren Objektarten (neutrale Namen: text, field, line, box, barcode) der Art.
func designInsertFields(lang string, doc *document.Document, labelSample map[string]string) ([]insertField, []string) {
	kind := document.Kind(doc.Kind)
	var out []insertField
	switch {
	case document.IsLabel(kind):
		for _, f := range labelFieldsFor(document.LabelKindOf(kind)) {
			out = append(out, insertField{Key: f.Key, Label: tr(lang, f.Label), Sample: f.Sample, Group: tr(lang, "Felder des Etiketts")})
		}
		return out, []string{"text", "field", "line", "box", "barcode"}
	case kind == document.KindSlide:
		info, _ := document.Info(kind)
		for _, k := range sortedKeys(info.Catalog.Fields) {
			out = append(out, insertField{Key: k, Label: tr(lang, info.Catalog.Fields[k]), Group: tr(lang, "Allgemein")})
		}
		return out, []string{"text", "line", "box"}
	}
	info, ok := document.Info(kind)
	if !ok {
		return nil, nil
	}
	var sample map[string]string
	if info.Sample != nil {
		sample = info.Sample(1).Fields
	}
	for _, k := range sortedKeys(info.Catalog.Fields) {
		g := "Inhalt"
		if document.IsCommonField(k) {
			g = "Allgemein"
		}
		out = append(out, insertField{Key: k, Label: tr(lang, info.Catalog.Fields[k]), Sample: sample[k], Group: tr(lang, g)})
	}
	types := []string{"text", "field", "line", "box"}
	if document.IsFill(kind) || document.DesignKind(kind) == document.DesignCanvas {
		return out, types
	}
	return out, nil
}

// designInsertBoot: der Datenblock „insert“ der Zeichenflächen (Variablenliste, Objektarten, Zustand der KI).
func (h *Handler) designInsertBoot(lang string, doc *document.Document) map[string]any {
	fields, types := designInsertFields(lang, doc, nil)
	list := make([]map[string]string, 0, len(fields))
	for _, f := range fields {
		list = append(list, map[string]string{"key": f.Key, "label": f.Label, "sample": f.Sample, "group": f.Group})
	}
	ai := map[string]any{"ok": false, "why": tr(lang, "Die KI ist nicht eingerichtet (Server-Einstellungen → Copilot). Der Designer funktioniert auch ohne.")}
	if len(types) > 0 && h.faults != nil && h.faults.Copilot() != nil {
		ai = map[string]any{"ok": true, "url": "/design/d/" + doc.ID + "/insert-ai"}
	} else if len(types) == 0 {
		ai["why"] = tr(lang, "Für diese Art gibt es keinen KI-Vorschlag.")
	}
	return map[string]any{"fields": list, "types": types, "ai": ai, "images": h.insertBrandSources(lang), "brandUrl": "/design/d/" + doc.ID + "/brand-image",
		"imagesUrl": "/design/d/" + doc.ID + "/images", "imageUseUrl": "/design/d/" + doc.ID + "/image-use"}
}

// insertItem: ein vom Server geprüfter Vorschlag für ein Objekt (ohne Lage: die Zeichenfläche ordnet sie untereinander an).
type insertItem struct {
	Type  string `json:"type"`
	Text  string `json:"text,omitempty"`
	Field string `json:"field,omitempty"`
}

type insertProposal struct {
	Summary string       `json:"summary"`
	Items   []insertItem `json:"items"`
	Dropped int          `json:"dropped"`
}

var insertPlaceholderRe = regexp.MustCompile(`\{([^{}]*)\}`)

// insertClean: Text ohne Steuerzeichen und ohne spitze Klammern (kein HTML), gekürzt, Leerraum beschnitten.
func insertClean(s string, max int) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '<' || r == '>' || r == '`':
			continue
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteRune(' ')
		case unicode.IsControl(r) || r == '​' || r == '‮' || r == '⁦' || r == '⁧' || r == '⁨' || r == '⁩':
			continue
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if utf8.RuneCountInString(out) > max {
		out = string([]rune(out)[:max])
	}
	return out
}

// validateInsertProposal prüft die Antwort der KI gegen Katalog und erlaubte Objektarten. Fremde Objekte werden verworfen (und gezählt);
// bleibt nichts übrig, ist es ein Fehler. Es kommt nie etwas durch, das nicht aus dieser Positivliste stammt.
func validateInsertProposal(raw string, fields []insertField, types []string, allowPlaceholders bool) (insertProposal, error) {
	var zero insertProposal
	if i := strings.Index(raw, "{"); i >= 0 {
		raw = raw[i:]
	}
	if i := strings.LastIndex(raw, "}"); i >= 0 {
		raw = raw[:i+1]
	}
	var in struct {
		Summary string           `json:"summary"`
		Items   []map[string]any `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return zero, errors.New("Die Antwort der KI war nicht lesbar.")
	}
	keys := map[string]bool{}
	for _, f := range fields {
		keys[f.Key] = true
	}
	typeOK := map[string]bool{}
	for _, t := range types {
		typeOK[t] = true
	}
	out := insertProposal{Summary: insertClean(in.Summary, insertMaxSummary)}
	for i, m := range in.Items {
		if i >= insertMaxItems {
			out.Dropped += len(in.Items) - i
			break
		}
		str := func(k string) string { s, _ := m[k].(string); return s }
		it := insertItem{Type: strings.ToLower(strings.TrimSpace(str("type")))}
		if !typeOK[it.Type] {
			out.Dropped++
			continue
		}
		ok := true
		switch it.Type {
		case "text":
			it.Text = insertClean(str("text"), insertMaxText)
			ok = it.Text != ""
			if !allowPlaceholders && strings.ContainsAny(it.Text, "{}") {
				ok = false // Etiketten-Freitext kennt keine Platzhalter
			}
			for _, ph := range insertPlaceholderRe.FindAllStringSubmatch(it.Text, -1) {
				if !keys[ph[1]] {
					ok = false
				}
			}
			if strings.ContainsAny(strings.ReplaceAll(strings.ReplaceAll(it.Text, "{", ""), "}", ""), "{}") {
				ok = false
			}
		case "field", "barcode":
			it.Field = strings.TrimSpace(str("field"))
			ok = keys[it.Field] && !(it.Type == "barcode" && (it.Field == "qr" || it.Field == "logo"))
			if ok && it.Type == "field" {
				it.Text = insertClean(str("text"), insertMaxText)
			}
		}
		if !ok {
			out.Dropped++
			continue
		}
		out.Items = append(out.Items, it)
	}
	if len(out.Items) == 0 {
		return zero, errors.New("Die KI hat keinen brauchbaren Vorschlag gemacht. Beschreibe, was du brauchst, etwas genauer.")
	}
	return out, nil
}

const insertSystemPrompt = `Du hilfst beim Gestalten einer Vorlage (Etikett, Formular, Protokoll, Schein, Folie) in einem Instandhaltungs-Programm.
Die Person beschreibt in einem Satz, was sie braucht. Du antwortest ausschließlich mit gültigem JSON, ohne Markdown und ohne Text davor oder danach, in dieser Form:
{"summary":"ein Satz, was der Vorschlag tut","items":[{"type":"text","text":"Anlage: {infra}"},{"type":"field","field":"schlüssel","text":"Beschriftung"},{"type":"line"},{"type":"box"},{"type":"barcode","field":"schlüssel"}]}
Regeln:
- Erlaubt sind nur die Objektarten aus "typen". Eine Variable steht in geschweiften Klammern, z. B. {infra}, und nur mit einem Schlüssel aus "felder". Erfinde keine Schlüssel.
- Ein Objekt "field" zeigt den Wert eines Schlüssels aus "felder" (Angabe "field"), "text" ist seine Beschriftung. Ein "barcode" zeigt den Wert eines Schlüssels als Strichcode.
- Ist "platzhalter" false, enthält ein Text keine geschweiften Klammern; Variablen zeigst du dann mit einem Objekt "field".
- Reihenfolge: von oben nach unten, so wie es auf der Vorlage stehen soll. Höchstens 12 Objekte. Kein HTML, keine Skripte, keine Adressen, keine Positionsangaben.
- Texte auf Deutsch, kurz.`

// DesignInsertAI: POST /design/d/{id}/insert-ai {"prompt": "…"} – Vorschlag der KI aus den Variablen und Objektarten der Art.
func (h *Handler) DesignInsertAI(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	fail := func(status int, msg string) {
		writeJSON(w, status, map[string]any{"error": tr(lang, msg)})
	}
	id := chi.URLParam(r, "id")
	if !isUUIDString(id) || h.db == nil {
		fail(http.StatusNotFound, "Das Dokument gibt es nicht.")
		return
	}
	doc, err := h.docStore().Get(r.Context(), h.db, id)
	if err != nil || !h.designHas(r, permDesignView, doc) {
		fail(http.StatusNotFound, "Das Dokument gibt es nicht.")
		return
	}
	if !h.designHas(r, permDesignEdit, doc) {
		fail(http.StatusForbidden, "Dir fehlt das Recht „Design: gestalten und speichern“ für dieses Dokument.")
		return
	}
	if h.protoStandIn(r) {
		fail(http.StatusForbidden, msgProtoStandIn)
		return
	}
	fields, types := designInsertFields(lang, doc, nil)
	if len(types) == 0 {
		fail(http.StatusBadRequest, "Für diese Art gibt es keinen KI-Vorschlag.")
		return
	}
	if h.faults == nil || h.faults.Copilot() == nil {
		fail(http.StatusServiceUnavailable, "Die KI ist nicht eingerichtet (Server-Einstellungen → Copilot). Der Designer funktioniert auch ohne.")
		return
	}
	var in struct {
		Prompt string `json:"prompt"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, insertAIBody)).Decode(&in); err != nil {
		fail(http.StatusBadRequest, "Die Eingabe ist ungültig.")
		return
	}
	prompt := insertClean(in.Prompt, insertMaxPrompt)
	if utf8.RuneCountInString(prompt) < insertMinPrompt {
		fail(http.StatusBadRequest, "Beschreibe in einem Satz, was du brauchst.")
		return
	}
	if !insertAILimit.allow(formsUserID(r), 12, 10*time.Minute, time.Now()) {
		fail(http.StatusTooManyRequests, "Zu viele Anfragen an die KI. Bitte in ein paar Minuten noch einmal.")
		return
	}
	// An die KI gehen nur Schlüssel und Beschriftungen des Katalogs und der Wunsch der Person.
	var cat []map[string]string
	for i, f := range fields {
		if i >= insertMaxFields {
			break
		}
		cat = append(cat, map[string]string{"key": f.Key, "label": f.Label})
	}
	msg, _ := json.Marshal(map[string]any{"wunsch": prompt, "typen": types, "felder": cat, "platzhalter": !document.IsLabel(document.Kind(doc.Kind))})
	ctx, cancel := context.WithTimeout(r.Context(), insertAITimeout)
	defer cancel()
	raw, err := h.faults.Copilot().CompleteJSON(ctx, insertSystemPrompt, string(msg))
	if err != nil {
		componentLog("design-ki").Warn().Err(err).Str("art", doc.Kind).Msg("vorschlag")
		fail(http.StatusBadGateway, "Die KI hat nicht geantwortet. Bitte später noch einmal versuchen.")
		return
	}
	p, err := validateInsertProposal(raw, fields, types, !document.IsLabel(document.Kind(doc.Kind)))
	if err != nil {
		fail(http.StatusUnprocessableEntity, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, p)
}

// ── Bilder aus dem PDH (Firmenlogos, Hintergrundbild der Anmeldeseite) ──

// insertBrandSources: die Bilder des Erscheinungsbilds, die es gerade gibt (Schlüssel → Beschriftung). Aufgelöst wird nur, was
// unter /uploads/branding/ liegt.
func (h *Handler) insertBrandSources(lang string) []map[string]string {
	b := h.branding()
	var out []map[string]string
	add := func(key, label, url string) {
		if brandImageName(url) != "" {
			out = append(out, map[string]string{"key": key, "label": tr(lang, label), "url": url})
		}
	}
	add("app", "Firmenlogo (App)", b.AppLogo)
	if !b.PrintSame {
		add("print", "Logo für Druck", b.PrintLogo)
	}
	if !b.ExportSame {
		add("export", "Logo für Exporte", b.ExportLogo)
	}
	add("login_bg", "Hintergrundbild der Anmeldeseite", b.LoginBG)
	return out
}

// brandImageName: Dateiname, wenn die Adresse ein einfacher Name unter /uploads/branding/ ist; sonst leer.
func brandImageName(u string) string {
	const pre = "/" + brandingDir + "/"
	if !strings.HasPrefix(u, pre) {
		return ""
	}
	name := u[len(pre):]
	if name == "" || len(name) > 80 || strings.HasPrefix(name, ".") {
		return ""
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return ""
		}
	}
	return name
}

// DesignBrandImage: POST /design/d/{id}/brand-image {"source":"app|print|export|login_bg"} – legt eines der Bilder des
// Erscheinungsbilds als Bild des Dokuments an (wie ein Hochladen). Ausgeliefert wird es danach nur über die geprüfte Route
// /design/assets/{id}; es entsteht kein neuer offener Pfad.
func (h *Handler) DesignBrandImage(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	fail := func(status int, msg string) { writeJSON(w, status, map[string]any{"error": tr(lang, msg)}) }
	id := chi.URLParam(r, "id")
	if !isUUIDString(id) || h.db == nil {
		fail(http.StatusNotFound, "Das Dokument gibt es nicht.")
		return
	}
	doc, err := h.docStore().Get(r.Context(), h.db, id)
	if err != nil || !h.designHas(r, permDesignView, doc) {
		fail(http.StatusNotFound, "Das Dokument gibt es nicht.")
		return
	}
	if !h.designHas(r, permDesignEdit, doc) {
		fail(http.StatusForbidden, "Dir fehlt das Recht „Design: gestalten und speichern“ für dieses Dokument.")
		return
	}
	if h.protoStandIn(r) {
		fail(http.StatusForbidden, msgProtoStandIn)
		return
	}
	var in struct {
		Source string `json:"source"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&in); err != nil {
		fail(http.StatusBadRequest, "Die Eingabe ist ungültig.")
		return
	}
	url := ""
	for _, s := range h.insertBrandSources(lang) {
		if s["key"] == in.Source {
			url = s["url"]
		}
	}
	name := brandImageName(url)
	if name == "" {
		fail(http.StatusNotFound, "Dieses Bild gibt es nicht.")
		return
	}
	f, err := os.Open(brandFile(url))
	if err != nil {
		fail(http.StatusNotFound, "Dieses Bild gibt es nicht.")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, document.MaxAssetBytes+1))
	if err != nil {
		fail(http.StatusInternalServerError, "Das Bild lässt sich nicht lesen.")
		return
	}
	a, err := h.docStore().SaveAsset(r.Context(), h.db, id, name, data, formsUserID(r))
	switch {
	case errors.Is(err, document.ErrAssetType):
		fail(http.StatusUnsupportedMediaType, "Erlaubt sind PNG, JPEG, GIF und WebP.")
		return
	case errors.Is(err, document.ErrAssetSize):
		fail(http.StatusRequestEntityTooLarge, "Das Bild ist leer oder größer als 10 MB.")
		return
	case err != nil:
		fail(http.StatusInternalServerError, h.errText(r, err))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"id": a.ID, "mime": a.Mime, "size": a.Size, "url": "/design/assets/" + a.ID})
}
