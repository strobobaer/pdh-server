package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Welche Datenquellen nennt ein Aufruf an Grafana? Zwei Maßstäbe:
//   - Datenabfragen (grafanaDsRefs): jede Zeichenkette, die genau Kennung oder Name einer gesperrten Quelle ist.
//   - Ändernde Aufrufe (grafanaWriteRefs): nur Felder, die eine Datenquelle bezeichnen – ein Ordner oder ein Panel darf
//     „PDH Personen“ heißen. Steht in so einem Feld ein Platzhalter, zählt wieder jede Zeichenkette.

// grafanaDsRef: welche Datenquellen eine Abfrage nennt (nur Kennungen, Namen und Nummern).
type grafanaDsRef struct {
	uids   []string
	ids    []string // Datenquellen über ihre Nummer (datasourceId)
	person bool     // die personenbezogene Datenquelle (Kennung oder Name) kommt vor
	load   bool     // die Datenquelle der Serverauslastung kommt vor
	byID   bool     // Datenquelle über eine Nummer (datasourceId) – nur mit Rückfrage bei Grafana prüfbar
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
	anyPerson, anyLoad, placeholder := false, false, false
	var walk func(x any, scan bool)
	walk = func(x any, scan bool) {
		switch t := x.(type) {
		case grafanaObj:
			kind := grafanaFold(t.str("type") + " " + t.str("kind"))
			// Auswahl einer Datenquelle (Variable, Import-Eingabe) oder einzelne Änderung mit Pfad und Wert (JSON Patch)
			scan = scan || strings.Contains(kind, "datasource") || (t.get("op") != nil && t.get("path") != nil)
			for _, f := range t {
				k := grafanaFold(f.key)
				switch k {
				case "datasourceid":
					out.byID = true
					out.ids = append(out.ids, fmt.Sprint(f.val))
				case "datasource":
					switch d := f.val.(type) {
					case grafanaObj:
						for _, df := range d {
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
				if (k == "label" || k == "description") && kind == "datasource " {
					walk(f.val, false) // Beschriftung einer Import-Eingabe: nur Anzeige
					continue
				}
				walk(f.val, scan || strings.Contains(k, "datasource") || slices.Contains([]string{"inputs", "__inputs", "targetuid", "sourceuid"}, k))
			}
		case []any:
			for _, e := range t {
				walk(e, scan)
			}
		case string:
			anyPerson = anyPerson || grafanaIsPersonDS(t)
			anyLoad = anyLoad || grafanaIsLoadDS(t)
			if scan {
				out.person = out.person || grafanaIsPersonDS(t)
				out.load = out.load || grafanaIsLoadDS(t)
				placeholder = placeholder || strings.Contains(t, "$") || strings.Contains(t, "[[")
			}
		}
	}
	walk(root, false)
	if all || placeholder {
		out.person, out.load = anyPerson, anyLoad
	}
	return out
}

// grafanaWriteRefs: Datenquellen in einem ändernden Aufruf. all wie bei grafanaCollect. Was kein JSON ist (Alarmregeln als
// YAML, hochgeladene Dateien), wird als Text durchsucht; YAML zusätzlich gelesen, weil es Zeichen umschreiben kann.
func grafanaWriteRefs(body []byte, all bool) grafanaDsRef {
	if v, ok := grafanaParse(body); ok {
		return grafanaCollect(v, all)
	}
	var out grafanaDsRef
	text := func(low string) {
		out.person = out.person || strings.Contains(low, grafanaPersonDS) || strings.Contains(low, strings.ToLower(grafanaPersonDSName))
		out.load = out.load || strings.Contains(low, grafanaLoadDS) || strings.Contains(low, strings.ToLower(grafanaLoadDSName))
	}
	text(string(bytes.ToLower(body)))
	var walk func(x any)
	walk = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			for k, v := range t {
				text(strings.ToLower(k))
				walk(v)
			}
		case map[any]any:
			for k, v := range t {
				walk(k)
				walk(v)
			}
		case []any:
			for _, e := range t {
				walk(e)
			}
		case string:
			text(strings.ToLower(t))
		}
	}
	dec := yaml.NewDecoder(bytes.NewReader(body))
	for {
		var v any
		if err := dec.Decode(&v); err != nil {
			return out // Ende, oder kein YAML: dann bleibt es bei der Textsuche
		}
		walk(v)
	}
}
