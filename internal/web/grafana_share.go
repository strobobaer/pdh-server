package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Werte ohne Datenquelle: Momentaufnahmen tragen sie selbst, öffentliche Dashboards fragen sie am Benutzer vorbei ab, und
// über laufende Nummern ist nicht zu sehen, welche Quelle gemeint ist. grafanaGuard sieht nur den Aufruf; was er dort nicht
// entscheiden kann, klärt grafanaContentCheck mit einer Rückfrage bei Grafana. Gesperrt ist nur, was Serverauslastung oder
// Personendaten trägt. Bleibt die Antwort aus, bleibt der Weg zu.

// grafanaSealKey: Kennzeichnung im Inhalt einer Momentaufnahme – welche Rechte zum Ansehen nötig sind. Das PDH schreibt sie
// beim Anlegen (immer, auch „keine“); Grafana bewahrt unbekannte Felder auf (geprüft mit 11.2 und 13.0).
const grafanaSealKey = "pdhRechte"

// grafanaSeal: welche gesperrten Inhalte ein Dashboard oder eine Momentaufnahme trägt.
type grafanaSeal struct {
	Person bool `json:"person"`
	Load   bool `json:"load"`
	// Area: Lager, Bestellungen, Messmittel (Reihenfolge wie grafanaAreas). Eine Aufnahme sagt nicht, welche Abteilungen sie
	// zeigt: Zum Ansehen zählt das Recht überall.
	Area   [grafanaAreaCount]bool `json:"fach"`
	Hidden bool                   `json:"-"` // nennt eine Quelle, die nur das PDH einsetzt
}

func (s grafanaSeal) or(o grafanaSeal) grafanaSeal {
	for i, on := range o.Area {
		s.Area[i] = s.Area[i] || on
	}
	return grafanaSeal{Person: s.Person || o.Person, Load: s.Load || o.Load, Area: s.Area, Hidden: s.Hidden || o.Hidden}
}

// denied: Grund, warum die Person den Inhalt nicht sieht; "" = erlaubt.
func (s grafanaSeal) denied(a grafanaAccess) string {
	switch {
	case s.Person && !a.Persons:
		return "Der Inhalt enthält personenbezogene Auswertungen"
	case s.Load && !a.Load:
		return "Der Inhalt enthält die Serverauslastung"
	case s.Hidden:
		return grafanaWhyHidden
	}
	for i, on := range s.Area {
		if on && !a.Area[i].All {
			return "Der Inhalt enthält " + grafanaAreas[i].label + " – dafür brauchst du das Recht überall"
		}
	}
	return ""
}

const grafanaUnclear = "Grafana gibt keine Auskunft über den Inhalt"

// grafanaSetupCall: Aufruf an Grafana mit der Anmeldung des PDH (nur über die interne Adresse).
func grafanaSetupCall(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, grafanaInternalURL()+grafanaProxyPath+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("X-WEBAUTH-USER", grafanaSetupUser)
	req.Header.Set("X-WEBAUTH-ROLE", "Admin")
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, grafanaWriteMax))
	return resp.StatusCode, b, err
}

// grafanaDashSeal: was das gespeicherte Dashboard trägt – immer am Inhalt, denn auch ein mitgeliefertes kann ergänzt sein.
// found = false: Grafana kennt es weder über die alte noch über die neue Schnittstelle.
// varDS: Eine Datenquelle des Dashboards ist wählbar (Platzhalter).
func grafanaDashSeal(ctx context.Context, uid string) (s grafanaSeal, varDS, found bool, err error) {
	low := strings.ToLower(uid)
	s = grafanaSeal{Person: grafanaPersonDashboards[low], Load: grafanaLoadDashboards[low]}
	code, b, err := grafanaAsk(ctx, "/api/dashboards/uid/"+url.PathEscape(uid))
	if err == nil && code != http.StatusOK { // Grafana 13: Dashboards im neuen Aufbau
		code, b, err = grafanaAsk(ctx, "/apis/dashboard.grafana.app/v2/namespaces/default/dashboards/"+url.PathEscape(uid))
	}
	switch {
	case err != nil:
		return s, false, false, err
	case code == http.StatusNotFound:
		return s, false, false, nil
	case code != http.StatusOK:
		return s, false, false, fmt.Errorf("Dashboard nicht lesbar (HTTP %d)", code)
	}
	v, ok := grafanaParse(b)
	o, _ := v.(grafanaObj)
	content := o.get("dashboard")
	if content == nil {
		content = o.get("spec")
	}
	if !ok || content == nil {
		return s, false, false, fmt.Errorf("Dashboard nicht lesbar")
	}
	refs := grafanaCollect(content, false)
	s = s.or(refs.seal())
	libs, libVar, err := grafanaLibSeal(ctx, refs.libs)
	return s.or(libs), refs.varDS || libVar, true, err
}

// grafanaDashDenied: für Wege, auf denen Grafana die Werte selbst abfragt. Unbekanntes bleibt zu. fixed: Auch wählbare
// Datenquellen bleiben zu.
func grafanaDashDenied(ctx context.Context, uid string, a grafanaAccess, fixed bool) string {
	s, varDS, found, err := grafanaDashSeal(ctx, uid)
	switch {
	case err != nil:
		return grafanaUnclear
	case !found:
		return "Dashboard nicht gefunden"
	case fixed && varDS:
		return "Die Datenquelle dieses Dashboards ist wählbar"
	}
	s.Area = [grafanaAreaCount]bool{} // Grafana fragt dabei die Platzhalter-Quellen, und die geben nichts her
	return s.denied(a)
}

// grafanaRenderDenied: Ein Bild (/render/…) erzeugt Grafana, indem es die Seite selbst aufruft – seine Abfragen laufen am
// Durchreicher vorbei. Ohne alle Rechte gibt es deshalb nur Bilder, deren Inhalt vorher feststeht; ohne Bearbeitungsrecht
// keine, weil die Abteilungsgrenze dort nicht gälte.
func grafanaRenderDenied(ctx context.Context, u *url.URL, a grafanaAccess) string {
	if !a.Edit {
		return "Bilder von Dashboards gibt es nur mit dem Bearbeitungsrecht"
	}
	if a.All() {
		return ""
	}
	_, seg := grafanaPathOf(u.Path)
	switch {
	case len(seg) >= 2 && (seg[0] == "d" || seg[0] == "d-solo"):
		return grafanaDashDenied(ctx, seg[1], a, true)
	case len(seg) == 3 && (seg[0] == "dashboard" || seg[0] == "dashboard-solo") && seg[1] == "snapshot":
		code, b, err := grafanaAsk(ctx, "/api/snapshots/"+url.PathEscape(seg[2]))
		if err != nil || code != http.StatusOK {
			return grafanaUnclear
		}
		return grafanaSnapDenied(ctx, b, a)
	case len(seg) == 2 && seg[0] == "public-dashboards":
		return grafanaPublicDenied(ctx, seg[1], a)
	}
	return "Bild nicht prüfbar"
}

// grafanaLibSeal: was die Bibliotheks-Panels tragen (ihr Inhalt steht nicht im Dashboard).
func grafanaLibSeal(ctx context.Context, uids []string) (s grafanaSeal, varDS bool, err error) {
	slices.Sort(uids)
	for _, uid := range slices.Compact(uids) {
		code, b, err := grafanaAsk(ctx, "/api/library-elements/"+url.PathEscape(uid))
		if err != nil {
			return s, varDS, err
		}
		if code == http.StatusNotFound {
			continue
		}
		v, ok := grafanaParse(b)
		if code != http.StatusOK || !ok {
			return s, varDS, fmt.Errorf("Bibliotheks-Panel nicht lesbar (HTTP %d)", code)
		}
		refs := grafanaCollect(v, false)
		varDS = varDS || refs.varDS
		s = s.or(refs.seal())
	}
	return s, varDS, nil
}

// Grafana legt in die Werte einer Momentaufnahme den Abfragetext (meta.executedQueryString), nicht aber die Datenquelle.
var (
	grafanaPersonSQLRe = regexp.MustCompile(`(?i)\bstat_person\b`)
	grafanaLoadSQLRe   = regexp.MustCompile(`(?i)\bstat_load\b|\bserver_load_`)
	// Die Leserollen der Fachbereiche haben keinen Suchpfad: Jede Abfrage nennt das Schema (grafanadb.ensureSchemaReader).
	grafanaAreaSQLRe = [grafanaAreaCount]*regexp.Regexp{
		grafanaStock:    regexp.MustCompile(`(?i)\bstat_stock\b`),
		grafanaPurchase: regexp.MustCompile(`(?i)\bstat_purchase\b`),
		grafanaGauge:    regexp.MustCompile(`(?i)\bstat_gauge\b`),
	}
)

func grafanaSQLSeal(x any) grafanaSeal {
	var s grafanaSeal
	switch t := x.(type) {
	case grafanaObj:
		for _, f := range t {
			s = s.or(grafanaSQLSeal(f.val))
		}
	case []any:
		for _, e := range t {
			s = s.or(grafanaSQLSeal(e))
		}
	case string:
		s = grafanaSeal{Person: grafanaPersonSQLRe.MatchString(t), Load: grafanaLoadSQLRe.MatchString(t)}
		for i, re := range grafanaAreaSQLRe {
			s.Area[i] = re.MatchString(t)
		}
	}
	return s
}

// grafanaStatSQLRe: Abfrage an die geprüften Sichten. Deren Leserollen kennen die Fachbereiche nicht, und wer die Tabellen
// liest („PDH“), kennt umgekehrt diese Sichten nicht.
var grafanaStatSQLRe = regexp.MustCompile(`(?i)\bstat(_person|_load)?\s*\.`)

// grafanaUnproven: trägt der Inhalt Werte, deren Abfragetext fehlt oder nicht an die geprüften Sichten geht? Dann lässt sich
// nicht ausschließen, dass sie aus einem Fachbereich stammen (freie Abfrage über „PDH“, umgerechnete Werte).
func grafanaUnproven(x any) bool {
	proven := func(e any) bool {
		found, ok := false, true
		var walk func(v any)
		walk = func(v any) {
			switch t := v.(type) {
			case grafanaObj:
				for _, f := range t {
					if s, isText := f.val.(string); isText && strings.EqualFold(f.key, "executedQueryString") {
						found, ok = true, ok && grafanaStatSQLRe.MatchString(s)
						continue
					}
					walk(f.val)
				}
			case []any:
				for _, e := range t {
					walk(e)
				}
			}
		}
		walk(e)
		return found && ok
	}
	switch t := x.(type) {
	case grafanaObj:
		if grafanaHasValues(t) {
			return !proven(t)
		}
		for _, f := range t {
			if l, ok := f.val.([]any); ok && strings.EqualFold(f.key, "snapshotData") {
				for _, e := range l { // Werte ohne erkennbaren Aufbau, z. B. Markierungen
					if o, ok := e.(grafanaObj); ok && o.get("fields") == nil && o.get("schema") == nil && len(o) > 0 {
						return true
					}
				}
			}
			if grafanaUnproven(f.val) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(t, grafanaUnproven)
	}
	return false
}

// grafanaHasValues: eine Tabelle mit Werten – neuer Aufbau (schema, data.values) oder alter (fields[].values).
func grafanaHasValues(o grafanaObj) bool {
	filled := func(v any) bool {
		if b, ok := v.(grafanaObj); ok { // Werte können in „buffer“ stecken
			return len(b) > 0
		}
		l, _ := v.([]any)
		return len(l) > 0
	}
	if d, ok := o.get("data").(grafanaObj); ok && d.get("values") != nil {
		cols, ok := d.get("values").([]any)
		return !ok || slices.ContainsFunc(cols, filled)
	}
	fields, _ := o.get("fields").([]any)
	return slices.ContainsFunc(fields, func(f any) bool {
		fo, _ := f.(grafanaObj)
		return filled(fo.get("values"))
	})
}

// grafanaSnapSeal: was der Inhalt einer Momentaufnahme trägt – genannte Quellen, Abfragetexte und das Dashboard, aus dem
// sie stammt. known = false: Das Dashboard gibt es nicht (mehr), der Inhalt ist nur nach Augenschein geprüft. seen: die
// Bereiche, aus denen nicht nachweisbare Werte stammen können.
func grafanaSnapSeal(ctx context.Context, dash any, seen [grafanaAreaCount]bool) (s grafanaSeal, known bool, err error) {
	o, _ := dash.(grafanaObj)
	refs := grafanaCollect(dash, false)
	if refs.raw || grafanaUnproven(dash) {
		s.Area = seen
	}
	s = s.or(refs.seal()).or(grafanaSQLSeal(dash))
	uids := []string{o.str("uid")}
	if sn, ok := o.get("snapshot").(grafanaObj); ok {
		uids = append(uids, grafanaUIDFromURL(sn.str("originalUrl")))
	}
	slices.Sort(uids)
	for _, uid := range slices.Compact(uids) {
		if uid == "" {
			continue
		}
		d, _, found, err := grafanaDashSeal(ctx, uid)
		if err != nil {
			return s, false, err
		}
		s, known = s.or(d), known || found
	}
	libs, _, err := grafanaLibSeal(ctx, refs.libs)
	return s.or(libs), known, err
}

// grafanaSnapPath: gehört der Weg zu den Momentaufnahmen mit Inhalt (alte und neue Schnittstelle)?
func grafanaSnapPath(seg []string) bool {
	if len(seg) >= 2 && seg[0] == "api" && strings.EqualFold(seg[1], "snapshots") {
		return true
	}
	return len(seg) >= 3 && seg[0] == "apis" && (seg[1] == "dashboardsnapshot.grafana.app" ||
		seg[1] == "dashboard.grafana.app" && slices.Contains(seg[2:], "snapshots"))
}

// grafanaContentCheck klärt mit Rückfragen bei Grafana, was grafanaGuard am Aufruf allein nicht sieht. Rückgabe: der Inhalt,
// der weitergeht (Momentaufnahmen bekommen ihre Kennzeichnung), und der Grund einer Ablehnung ("" = erlaubt).
func grafanaContentCheck(ctx context.Context, method, rawPath string, body []byte, a grafanaAccess) ([]byte, string) {
	p, seg := grafanaPathOf(rawPath)
	lp := strings.ToLower(p)
	switch {
	case grafanaSnapPath(seg) && strings.EqualFold(method, http.MethodPost):
		return grafanaSealSnapshot(ctx, body, a)
	case a.All(): // die verborgenen Quellen ändert und nennt auch mit allen Rechten niemand, umbenannt stünden sie offen
		return body, grafanaNumbersDenied(ctx, method, p, seg, body, a)
	case strings.HasPrefix(lp, "/api/public/dashboards/"):
		return body, grafanaPublicDenied(ctx, seg[3], a)
	case len(seg) >= 5 && strings.HasPrefix(lp, "/api/dashboards/uid/") && strings.EqualFold(seg[4], "public-dashboards") &&
		grafanaWrites(method) && !strings.EqualFold(method, http.MethodDelete):
		return body, grafanaDashDenied(ctx, seg[3], a, false)
	}
	if !a.Persons { // Nummern ohne Personenrecht hat grafanaGuard schon abgelehnt
		return body, ""
	}
	return body, grafanaNumbersDenied(ctx, method, p, seg, body, a)
}

// grafanaSealSnapshot prüft eine neue Momentaufnahme und schreibt ihre Kennzeichnung hinein.
func grafanaSealSnapshot(ctx context.Context, body []byte, a grafanaAccess) ([]byte, string) {
	const why = "Momentaufnahme nicht prüfbar"
	// Zuerst eindeutig machen (doppelte und anders geschriebene Felder): geprüft und weitergegeben wird derselbe Inhalt.
	// Zahlen bleiben unverändert (json.Number).
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var m map[string]any
	if !json.Valid(body) || dec.Decode(&m) != nil {
		return body, why
	}
	d, _ := m["dashboard"].(map[string]any)
	if d == nil {
		return body, why
	}
	external := false
	for k, v := range m {
		if k != "dashboard" && grafanaFold(k) == "dashboard" {
			delete(m, k)
		}
		if on, _ := v.(bool); on && grafanaFold(k) == "external" {
			external = true
		}
	}
	for k := range d {
		if strings.EqualFold(k, grafanaSealKey) {
			delete(d, k)
		}
	}
	plain, err := json.Marshal(d)
	if err != nil {
		return body, why
	}
	dash, ok := grafanaParse(plain)
	if !ok {
		return body, why
	}
	// Was sich nicht nachweisen lässt, kann nur aus Bereichen stammen, die die Person selbst sieht
	seen := grafanaSeal{Person: a.Persons, Load: a.Load}
	for i, r := range a.Area {
		seen.Area[i] = r.May
	}
	s, known, err := grafanaSnapSeal(ctx, dash, seen.Area)
	if err != nil {
		return body, grafanaUnclear
	}
	// Grafana nimmt Aufnahmen nur zu gespeicherten Dashboards an. Kennt es keines, bleibt die Herkunft offen: Aufnahmen
	// nennen ihre Datenquelle nicht, und der Abfragetext nennt nicht immer das Schema – dann zählt, was die Person sieht.
	if !known {
		s = s.or(seen)
	}
	if no := s.denied(a); no != "" {
		return body, no
	}
	if external && s != (grafanaSeal{}) {
		return body, "Personenbezogene Auswertungen, Serverauslastung, Lager, Bestellungen und Kalibrierungen gehen nicht an einen fremden Dienst"
	}
	d[grafanaSealKey] = s
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if enc.Encode(m) != nil {
		return body, why
	}
	return out.Bytes(), ""
}

// grafanaPublicDenied: das Dashboard hinter der Kennung eines öffentlichen Dashboards.
func grafanaPublicDenied(ctx context.Context, token string, a grafanaAccess) string {
	for page := 1; page <= 20; page++ {
		code, b, err := grafanaAsk(ctx, fmt.Sprintf("/api/dashboards/public-dashboards?perpage=1000&page=%d", page))
		var l struct {
			PublicDashboards []struct {
				AccessToken  string `json:"accessToken"`
				DashboardUID string `json:"dashboardUid"`
			} `json:"publicDashboards"`
		}
		if err != nil || code != http.StatusOK || json.Unmarshal(b, &l) != nil {
			return grafanaUnclear
		}
		for _, d := range l.PublicDashboards {
			if d.AccessToken != token {
				continue
			}
			return grafanaDashDenied(ctx, d.DashboardUID, a, false)
		}
		if len(l.PublicDashboards) < 1000 {
			break
		}
	}
	return "Öffentliches Dashboard nicht gefunden"
}

// grafanaNumbersDenied: mit Personenrecht – meint eine laufende Nummer die Auslastung (ohne Recht) oder eine Quelle, die
// nur das PDH einsetzt?
func grafanaNumbersDenied(ctx context.Context, method, p string, seg []string, body []byte, a grafanaAccess) string {
	const why = "Datenquelle oder Dashboard der Serverauslastung oder eines Fachbereichs"
	var sources, dashes []string
	switch {
	case grafanaQueryPath(method, p):
		refs, _ := grafanaDsRefs(body)
		sources = refs.ids
	case strings.EqualFold(p, "/api/dashboards/calculate-diff"):
		v, _ := grafanaParse(body)
		o, _ := v.(grafanaObj)
		for _, f := range o { // base und new, auch doppelt
			side, _ := f.val.(grafanaObj)
			for _, n := range side {
				if strings.EqualFold(n.key, "dashboardId") {
					dashes = append(dashes, fmt.Sprint(n.val))
				}
			}
		}
	case len(seg) >= 4 && seg[0] == "api" && strings.EqualFold(seg[1], "datasources") && (strings.EqualFold(seg[2], "proxy") || strings.EqualFold(seg[2], "id")) && isAllDigits(seg[3]):
		sources = []string{seg[3]}
	case len(seg) >= 3 && seg[0] == "api" && strings.EqualFold(seg[1], "datasources") && isAllDigits(seg[2]):
		sources = []string{seg[2]}
	case len(seg) >= 4 && seg[0] == "api" && strings.EqualFold(seg[1], "dashboards") && strings.EqualFold(seg[2], "id"):
		dashes = []string{seg[3]}
	}
	if len(sources) > 0 {
		code, b, err := grafanaAsk(ctx, "/api/datasources")
		var l []struct {
			ID  json.Number `json:"id"`
			UID string      `json:"uid"`
		}
		if err != nil || code != http.StatusOK || json.Unmarshal(b, &l) != nil {
			return grafanaUnclear
		}
		known := map[string]string{}
		for _, d := range l {
			known[d.ID.String()] = d.UID
		}
		for _, id := range sources {
			if uid := known[id]; uid == "" || grafanaIsHidden(uid) || (!a.Load && strings.EqualFold(uid, grafanaLoadDS)) {
				return why
			}
		}
	}
	for _, id := range dashes {
		if a.Load {
			break // nur das Dashboard der Auslastung ist hier gesperrt
		}
		code, b, err := grafanaAsk(ctx, "/api/search?dashboardIds="+url.QueryEscape(id))
		var l []struct {
			UID string `json:"uid"`
		}
		if err != nil || code != http.StatusOK || json.Unmarshal(b, &l) != nil {
			return grafanaUnclear
		}
		if !isAllDigits(id) || slices.ContainsFunc(l, func(d struct {
			UID string `json:"uid"`
		}) bool {
			return grafanaLoadDashboards[strings.ToLower(d.UID)]
		}) {
			return why
		}
	}
	return ""
}

// grafanaAnswerCheck: Antworten, die erst am Inhalt zu beurteilen sind; nil = unverändert durchreichen. Die Prüfung liefert
// den Inhalt, der an den Browser geht, und den Grund einer Ablehnung.
func grafanaAnswerCheck(method, rawPath string, a grafanaAccess) func(ctx context.Context, b []byte) ([]byte, string) {
	if a.All() || !strings.EqualFold(method, http.MethodGet) {
		return nil
	}
	_, seg := grafanaPathOf(rawPath)
	if grafanaSnapPath(seg) {
		return func(ctx context.Context, b []byte) ([]byte, string) { return b, grafanaSnapDenied(ctx, b, a) }
	}
	if !a.Load && grafanaDashList(seg) {
		return func(_ context.Context, b []byte) ([]byte, string) { return grafanaListWithoutLoad(b) }
	}
	return nil
}

// grafanaDashList: Liste der Dashboards samt Inhalt (neue Schnittstelle).
func grafanaDashList(seg []string) bool {
	return len(seg) >= 3 && seg[0] == "apis" && seg[1] == "dashboard.grafana.app" && seg[len(seg)-1] == "dashboards"
}

// grafanaSnapDenied: darf die Person diese Momentaufnahme sehen? Ohne Kennzeichnung (vor 0.82.471 angelegt) zählt der
// Inhalt; ist die Herkunft nicht mehr feststellbar, kann er Personendaten tragen. Dasselbe gilt für Lager, Bestellungen und
// Messmittel, wenn die Kennzeichnung sie noch nicht nennt (vor 0.82.550): „PDH“ las damals alle Tabellen.
func grafanaSnapDenied(ctx context.Context, b []byte, a grafanaAccess) string {
	v, ok := grafanaParse(b)
	if !ok {
		return "Momentaufnahme nicht prüfbar"
	}
	var found []grafanaObj
	var walk func(x any)
	walk = func(x any) {
		switch t := x.(type) {
		case grafanaObj:
			// Der Inhalt steht je nach Schnittstelle unter „dashboard“, unter „spec“ oder ganz oben
			if t.get("panels") != nil || t.get("elements") != nil || t.get(grafanaSealKey) != nil {
				found = append(found, t)
				return
			}
			for _, f := range t {
				if d, ok := f.val.(grafanaObj); ok && strings.EqualFold(f.key, "dashboard") {
					found = append(found, d)
					continue
				}
				walk(f.val)
			}
		case []any:
			for _, e := range t {
				walk(e)
			}
		}
	}
	walk(v)
	every := [grafanaAreaCount]bool{}
	for i := range every {
		every[i] = true
	}
	for _, d := range found {
		var s grafanaSeal
		if m, ok := d.get(grafanaSealKey).(grafanaObj); ok {
			s.Person, _ = m.get("person").(bool)
			s.Load, _ = m.get("load").(bool)
			fach, _ := m.get("fach").([]any)
			for i := range min(len(fach), len(s.Area)) {
				s.Area[i], _ = fach[i].(bool)
			}
			if len(fach) != len(s.Area) {
				old, known, err := grafanaSnapSeal(ctx, d, every)
				if err != nil {
					return grafanaUnclear
				}
				if s.Area = old.Area; !known {
					s.Area = every
				}
			}
		} else {
			var known bool
			var err error
			if s, known, err = grafanaSnapSeal(ctx, d, every); err != nil {
				return grafanaUnclear
			}
			if !known {
				s.Person, s.Area = true, every
			}
		}
		if why := s.denied(a); why != "" {
			return why
		}
	}
	return ""
}

// grafanaListWithoutLoad nimmt das Dashboard der Serverauslastung aus der Liste; alles andere bleibt unverändert.
func grafanaListWithoutLoad(b []byte) ([]byte, string) {
	const why = "Liste der Dashboards nicht prüfbar"
	var top map[string]json.RawMessage
	if json.Unmarshal(b, &top) != nil {
		return nil, why
	}
	for _, key := range []string{"items", "rows"} {
		raw, ok := top[key]
		if !ok {
			continue
		}
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil {
			return nil, why
		}
		keep := make([]json.RawMessage, 0, len(items))
		for _, it := range items {
			type meta struct {
				Metadata struct {
					Name string `json:"name"`
				} `json:"metadata"`
			}
			var m struct {
				meta
				Object meta `json:"object"`
			}
			if json.Unmarshal(it, &m) != nil {
				return nil, why
			}
			if !grafanaLoadDashboards[strings.ToLower(m.Metadata.Name)] && !grafanaLoadDashboards[strings.ToLower(m.Object.Metadata.Name)] {
				keep = append(keep, it)
			}
		}
		nb, err := json.Marshal(keep)
		if err != nil {
			return nil, why
		}
		top[key] = nb
	}
	nb, err := json.Marshal(top)
	if err != nil {
		return nil, why
	}
	return nb, ""
}

// grafanaRefuse: Ablehnung mit einem Text, den Grafana dem Anwender zeigt.
func grafanaRefuse(w http.ResponseWriter, code int, msg string) {
	b, _ := json.Marshal(map[string]string{"message": msg})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write(b)
}
