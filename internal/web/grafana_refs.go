package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Welche Datenquellen nennt ein Aufruf an Grafana? Zwei Maßstäbe:
//   - Datenabfragen (grafanaDsRefs): jede Zeichenkette, die genau Kennung oder Name einer gesperrten Quelle ist.
//   - Ändernde Aufrufe (grafanaWriteRefs): nur Felder, die eine Datenquelle bezeichnen, samt den Variablen und Eingaben,
//     auf die sie verweisen können – ein Ordner oder ein Panel darf „PDH Personen“ heißen.
// Was sich nicht vollständig lesen lässt, geht nicht durch: Grafana liest oft nur den Anfang und nähme etwas anderes als geprüft.

// grafanaDsRef: welche Datenquellen eine Abfrage nennt (nur Kennungen, Namen und Nummern).
type grafanaDsRef struct {
	uids   []string
	ids    []string // Datenquellen über ihre Nummer (datasourceId)
	person bool     // die personenbezogene Datenquelle (Kennung oder Name) kommt vor
	load   bool     // die Datenquelle der Serverauslastung kommt vor
	byID   bool     // Datenquelle über eine Nummer (datasourceId) – nur mit Rückfrage bei Grafana prüfbar
	varDS  bool     // eine Datenquelle ist ein Platzhalter
	raw    bool     // „PDH“ (freie Abfrage der Tabellen) kommt vor
	hidden bool     // eine Quelle mit den Daten der Fachbereiche kommt vor – die setzt nur das PDH ein
	area   [grafanaAreaCount]bool
	libs   []string // Bibliotheks-Panels (Kennung): Ihr Inhalt steht nicht im Dashboard
}

// grafanaObj: ein JSON-Objekt mit allen Feldern in ihrer Reihenfolge. Doppelte Felder bleiben erhalten – Grafana könnte
// ein anderes davon nehmen als eine Go-Map.
type grafanaObj []grafanaField

type grafanaField struct {
	key string
	val any
}

func (o grafanaObj) get(key string) any {
	for _, f := range o {
		if strings.EqualFold(f.key, key) {
			return f.val
		}
	}
	return nil
}

func (o grafanaObj) str(key string) string { s, _ := o.get(key).(string); return s }

// grafanaParse liest JSON in grafanaObj, []any, string und json.Number. json.Valid begrenzt zugleich die Schachtelung.
func grafanaParse(b []byte) (any, bool) {
	if !json.Valid(b) {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	v, err := grafanaParseValue(dec)
	return v, err == nil
}

func grafanaParseValue(dec *json.Decoder) (any, error) {
	t, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t {
	case json.Delim('{'):
		o := grafanaObj{}
		for dec.More() {
			k, err := dec.Token()
			if err != nil {
				return nil, err
			}
			v, err := grafanaParseValue(dec)
			if err != nil {
				return nil, err
			}
			key, _ := k.(string)
			o = append(o, grafanaField{key, v})
		}
		_, err = dec.Token()
		return o, err
	case json.Delim('['):
		l := []any{}
		for dec.More() {
			v, err := grafanaParseValue(dec)
			if err != nil {
				return nil, err
			}
			l = append(l, v)
		}
		_, err = dec.Token()
		return l, err
	}
	return t, nil
}

// grafanaFold: Feldname zum Vergleichen, wie Go ihn beim Einlesen gleichsetzt (auch „ſ“ und das Kelvin-Zeichen).
func grafanaFold(s string) string {
	return strings.NewReplacer("ſ", "s", "\u212a", "k").Replace(strings.ToLower(s))
}

func grafanaIsPersonDS(s string) bool {
	return strings.EqualFold(s, grafanaPersonDS) || strings.EqualFold(s, grafanaPersonDSName)
}

const grafanaWhyHidden = "diese Datenquelle setzt nur das PDH ein"

// areaDenied: Grund, warum die Person eine Abfrage an die Fachbereiche nicht stellen darf; "" = erlaubt.
func (d grafanaDsRef) areaDenied(a grafanaAccess) string {
	if d.hidden {
		return grafanaWhyHidden
	}
	for i, on := range d.area {
		if on && !a.Area[i].May {
			return "für " + grafanaAreas[i].label + " fehlt das Recht"
		}
	}
	return ""
}

func (d grafanaDsRef) seal() grafanaSeal {
	return grafanaSeal{Person: d.person, Load: d.load, Area: d.area, Hidden: d.hidden}
}

func grafanaIsLoadDS(s string) bool {
	return strings.EqualFold(s, grafanaLoadDS) || strings.EqualFold(s, grafanaLoadDSName)
}

// grafanaDsRefs: Maßstab für Datenabfragen (jede Zeichenkette zählt).
func grafanaDsRefs(body []byte) (grafanaDsRef, bool) {
	v, ok := grafanaParse(body)
	if !ok {
		return grafanaDsRef{}, false
	}
	return grafanaCollect(v, true), true
}

// grafanaCollect sammelt die Datenquellen. all: jede Zeichenkette zählt; sonst nur Felder, die eine Datenquelle bezeichnen.
func grafanaCollect(root any, all bool) grafanaDsRef {
	var out grafanaDsRef
	var walk func(x any, scan bool)
	walk = func(x any, scan bool) {
		switch t := x.(type) {
		case grafanaObj:
			kind := grafanaFold(t.str("type") + " " + t.str("kind"))
			// Auswahl einer Datenquelle: Variable, Eingabe beim Import
			scan = scan || strings.Contains(kind, "datasource")
			for _, f := range t {
				k := grafanaFold(f.key)
				switch k {
				case "datasourceid":
					out.byID = true
					out.ids = append(out.ids, fmt.Sprint(f.val))
				case "datasource":
					variable := func(v any) {
						s, _ := v.(string)
						out.varDS = out.varDS || strings.Contains(s, "$") || strings.Contains(s, "[[")
					}
					variable(f.val)
					switch d := f.val.(type) {
					case grafanaObj:
						for _, df := range d {
							variable(df.val)
							if s, ok := df.val.(string); ok && strings.EqualFold(df.key, "uid") {
								out.uids = append(out.uids, s)
							}
						}
					case string:
						out.uids = append(out.uids, d)
					}
				case "librarypanel":
					if d, ok := f.val.(grafanaObj); ok && d.str("uid") != "" {
						out.libs = append(out.libs, d.str("uid"))
					}
				}
				if k == "label" || k == "description" {
					walk(f.val, all) // nur Anzeige
					continue
				}
				walk(f.val, scan || grafanaSourceKey(k))
			}
		case []any:
			for _, e := range t {
				walk(e, scan)
			}
		case string:
			out.hidden = out.hidden || grafanaIsHidden(t)
			if scan {
				for i := range out.area {
					out.area[i] = out.area[i] || grafanaIsAreaDS(i, t)
				}
				out.person = out.person || grafanaIsPersonDS(t)
				out.load = out.load || grafanaIsLoadDS(t)
				out.raw = out.raw || strings.EqualFold(t, grafanaRawDS) || strings.EqualFold(t, grafanaRawDSName)
			}
		}
	}
	walk(root, all)
	return out
}

// grafanaSourceKey: Felder, die eine Datenquelle bezeichnen oder den Wert für ihren Platzhalter liefern.
func grafanaSourceKey(folded string) bool {
	return strings.Contains(folded, "datasource") || slices.Contains([]string{"inputs", "__inputs", "templating", "variables", "targetuid", "sourceuid"}, folded)
}

// grafanaWriteRefs: Datenquellen in einem ändernden Aufruf (lp: Pfad in Kleinbuchstaben). ok = false: nicht vollständig
// lesbar. Nur JSON – YAML allein dort, wo Grafana es annimmt.
func grafanaWriteRefs(method, lp string, body []byte) (grafanaDsRef, bool) {
	v, ok := grafanaParse(body)
	if !ok && (strings.HasPrefix(lp, "/apis/") || strings.HasPrefix(lp, "/api/convert/")) {
		v, ok = grafanaParseYAML(body)
		switch v.(type) {
		case grafanaObj, []any:
		default:
			ok = false // bloßer Text, z. B. ein Formular
		}
	}
	if !ok {
		return grafanaDsRef{}, false
	}
	if ops, isList := v.([]any); isList && strings.EqualFold(method, http.MethodPatch) {
		return grafanaPatchRefs(ops)
	}
	// Datenquellen selbst tragen ihre Kennung in Feldern wie „uid“ und „name“
	return grafanaCollect(v, strings.HasPrefix(lp, "/api/datasources") || strings.HasPrefix(lp, "/apis/") && strings.Contains(strings.SplitN(lp, "/", 4)[2], "datasource")), true
}

// grafanaPatchRefs: JSON Patch – ob ein Wert eine Datenquelle bezeichnet, sagt der Pfad. Kopieren und Verschieben dorthin
// ist nicht prüfbar (der Wert steht im gespeicherten Dashboard).
func grafanaPatchRefs(ops []any) (grafanaDsRef, bool) {
	var out grafanaDsRef
	for _, op := range ops {
		o, ok := op.(grafanaObj)
		if !ok {
			return out, false
		}
		source, from := false, false
		for _, f := range o {
			switch s, _ := f.val.(string); grafanaFold(f.key) {
			case "path":
				for _, part := range strings.Split(grafanaFold(s), "/") {
					source = source || grafanaSourceKey(part)
				}
			case "from":
				from = true
			}
		}
		if source && from {
			return out, false
		}
		refs := grafanaCollect(o, source)
		out.person, out.load, out.hidden = out.person || refs.person, out.load || refs.load, out.hidden || refs.hidden
	}
	return out, true
}

func grafanaIsUpload(lp string) bool { return strings.HasPrefix(lp, "/api/storage/upload") }

// grafanaUploadDenied prüft hochgeladene Dateien; das Trennzeichen steht wie für Grafana im Content-Type.
func grafanaUploadDenied(r *http.Request, body []byte, a grafanaAccess) string {
	p, _ := grafanaPathOf(r.URL.Path)
	if !grafanaWrites(r.Method) || !grafanaIsUpload(strings.ToLower(p)) || len(body) == 0 {
		return ""
	}
	refs, ok := grafanaUploadRefs(r.Header.Get("Content-Type"), body)
	switch {
	case !ok:
		return "Datei nicht vollständig lesbar"
	case refs.hidden:
		return grafanaWhyHidden
	case refs.load && !a.Load:
		return "Datenquelle der Serverauslastung"
	case refs.person && !a.Persons:
		return "personenbezogene Datenquelle"
	}
	return ""
}

// grafanaIsImage: Bilddatei, auch SVG (Text, den http.DetectContentType nicht als Bild erkennt).
func grafanaIsImage(b []byte) bool {
	if strings.HasPrefix(http.DetectContentType(b), "image/") {
		return true
	}
	head := bytes.ToLower(bytes.TrimSpace(bytes.TrimPrefix(b[:min(len(b), 200)], []byte("\xef\xbb\xbf"))))
	return bytes.HasPrefix(head, []byte("<svg")) || bytes.HasPrefix(head, []byte("<?xml"))
}

// grafanaUploadRefs: Bilder tragen keine Datenquelle; alles andere muss lesbar sein, und jede Zeichenkette zählt.
func grafanaUploadRefs(contentType string, body []byte) (grafanaDsRef, bool) {
	var out grafanaDsRef
	kind, params, err := mime.ParseMediaType(contentType)
	if err != nil || kind != "multipart/form-data" || params["boundary"] == "" {
		return out, false
	}
	mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			return out, true
		}
		if err != nil {
			return out, false
		}
		b, err := io.ReadAll(part)
		if err != nil {
			return out, false
		}
		if grafanaIsImage(b) {
			continue
		}
		v, ok := grafanaParse(b)
		if !ok {
			v, ok = grafanaParseYAML(b)
		}
		if !ok {
			return out, false
		}
		refs := grafanaCollect(v, true)
		out.person, out.load, out.hidden = out.person || refs.person, out.load || refs.load, out.hidden || refs.hidden
	}
}

// grafanaParseYAML liest YAML vollständig (alle Dokumente) in denselben Baum wie grafanaParse.
func grafanaParseYAML(b []byte) (any, bool) {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	docs := []any{}
	for {
		var v any
		err := dec.Decode(&v)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false
		}
		docs = append(docs, grafanaFromYAML(v))
	}
	if len(docs) == 1 {
		return docs[0], true
	}
	return docs, true
}

func grafanaFromYAML(x any) any {
	switch t := x.(type) {
	case map[string]any:
		o := grafanaObj{}
		for k, v := range t {
			o = append(o, grafanaField{k, grafanaFromYAML(v)})
		}
		return o
	case map[any]any:
		o := grafanaObj{}
		for k, v := range t {
			o = append(o, grafanaField{fmt.Sprint(k), grafanaFromYAML(v)})
		}
		return o
	case []any:
		l := make([]any, 0, len(t))
		for _, e := range t {
			l = append(l, grafanaFromYAML(e))
		}
		return l
	}
	return x
}
