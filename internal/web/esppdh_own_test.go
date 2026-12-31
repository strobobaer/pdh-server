package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/modules/esppdh"
	"pdh/pkg/testdb"
)

// Eigene ESPPDH-Vorlagen (Etappe 4).

func (e *esppdhEnvT) ownPost(t *testing.T, fn http.HandlerFunc, id, act string, u *users.User, v url.Values) *httptest.ResponseRecorder {
	t.Helper()
	path := esppdhOwnURL
	if id != "" {
		path += "/" + id
	}
	return esppdhDo(fn, "POST", path+act, id, u, v)
}

// ownNew legt einen Entwurf an und räumt ihn am Ende samt Fassungen weg.
func (e *esppdhEnvT) ownNew(t *testing.T, u *users.User, base, name string) string {
	t.Helper()
	w := e.ownPost(t, e.h.EsppdhOwnCreateWeb, "", "", u, url.Values{"base": {base}, "name": {name}})
	loc := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(loc, esppdhOwnURL+"/") {
		t.Fatalf("anlegen: %d %s", w.Code, w.Body.String())
	}
	id := strings.TrimSuffix(strings.TrimPrefix(loc, esppdhOwnURL+"/"), "?n=new")
	e.ownCleanup(t, id)
	return id
}

func (e *esppdhEnvT) ownCleanup(t *testing.T, id string) {
	t.Cleanup(func() {
		c := context.Background()
		_ = testdb.ExecFrozen(c, e.pool, `DELETE FROM esppdh_template_versions WHERE template_id = $1::uuid`, id)
		_, _ = e.pool.Exec(c, `DELETE FROM esppdh_templates WHERE id = $1::uuid`, id)
	})
}

func (e *esppdhEnvT) own(t *testing.T, id string) esppdhOwnRow {
	t.Helper()
	o, err := esppdhOwnOne(context.Background(), e.pool, id)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func ownForm(rev, name, formula string) url.Values {
	return url.Values{"rev": {rev}, "name": {name}, "measures": {"Wie viel im Tank ist"}, "calc_label": {"Füllmenge"}, "calc_formula": {formula}, "calc_unit": {"l"}, "calc_decimals": {"1"},
		"limit_min": {"100"}, "danger": {"Tank kann heiß sein\n\n"}, "steps": {"Fühler unten einbauen"}, "parts": {"2 | Schelle | Edelstahl\nDichtung"}}
}

// Entwurf, Freigabe, Gerät aus der Vorlage, neue Fassung, Zurückziehen.
func TestESPPDHOwnTemplates(t *testing.T) {
	e := tplEnv(t)
	u := e.wizUser(t)
	e.allow[permESPTemplates], e.allow[permESPAdmin] = true, true
	ctx := context.Background()
	name := "Tank " + e.sfx
	id := e.ownNew(t, u, "temperatur", name)
	wizard := func() string { return esppdhDo(e.h.EsppdhWizardPage, "GET", esppdhWizardURL, "", u, nil).Body.String() }
	page := func() string {
		return esppdhDo(e.h.EsppdhOwnPage, "GET", esppdhOwnURL+"/"+id, id, u, nil).Body.String()
	}
	if strings.Contains(wizard(), name) {
		t.Fatal("ein Entwurf steht im Assistenten")
	}
	// eine falsche Rechnung lässt sich speichern, aber nicht freigeben
	if w := e.ownPost(t, e.h.EsppdhOwnSaveWeb, id, "", u, ownForm("1", name, "DRUCK * 2")); w.Code != http.StatusSeeOther {
		t.Fatalf("speichern: %d %s", w.Code, w.Body.String())
	}
	if b := page(); !strings.Contains(b, "Vor dem Freigeben fehlt noch") || strings.Contains(b, "Als Fassung 1 freigeben") {
		t.Error("Mangel fehlt auf der Seite")
	}
	if w := e.ownPost(t, e.h.EsppdhOwnReleaseWeb, id, "/freigeben", u, url.Values{"rev": {"2"}, "checked": {"on"}}); !strings.Contains(w.Body.String(), "DRUCK") || e.own(t, id).Version != 0 {
		t.Fatalf("falsche Rechnung freigegeben: %d", w.Code)
	}
	// veralteter Stand überschreibt nichts
	if w := e.ownPost(t, e.h.EsppdhOwnSaveWeb, id, "", u, ownForm("1", "Anders", "WERT")); !strings.Contains(w.Body.String(), "inzwischen geändert") || e.own(t, id).Shown().Name != name {
		t.Error("alter Stand gespeichert")
	} else if b := w.Body.String(); !strings.Contains(b, `name="rev" value="1"`) || strings.Contains(b, `name="rev" value="2"`) || strings.Contains(b, "/freigeben") {
		t.Error("nach der Ablehnung überschreibt noch einmal Speichern die fremde Änderung")
	}
	if w := e.ownPost(t, e.h.EsppdhOwnSaveWeb, id, "", u, ownForm("2", name, "WERT * 10")); w.Code != http.StatusSeeOther {
		t.Fatalf("speichern: %d", w.Code)
	}
	o := e.own(t, id).Shown()
	if len(o.Danger) != 1 || len(o.Parts) != 2 || o.Parts[1].Name != "Dichtung" || o.Parts[1].Qty != "1" || o.Calc.Decimals != 1 {
		t.Errorf("Formular: %+v", o)
	}
	if b := page(); !strings.Contains(b, "WERT = 10 ergibt 100 l") || !strings.Contains(b, "Als Fassung 1 freigeben") {
		t.Error("Beispiel oder Freigabe fehlt")
	}
	// ungespeicherte Eingaben sperren „Freigeben“ (pdh-esp-vorlage.js); was gesperrt wird, hängt an diesen Kennungen
	for _, want := range []string{"data-espo-draft>", "data-espo-release>", `id="espo-dirty"`, "pdh-esp-vorlage.js"} {
		if !strings.Contains(page(), want) {
			t.Errorf("Freigabe: %q fehlt", want)
		}
	}
	for _, v := range []url.Values{{"rev": {"3"}}, {"rev": {"2"}, "checked": {"on"}}, {"checked": {"on"}}} { // ohne Haken, alter Stand, ohne Stand
		if w := e.ownPost(t, e.h.EsppdhOwnReleaseWeb, id, "/freigeben", u, v); w.Code == http.StatusSeeOther {
			t.Errorf("freigegeben mit %v", v)
		}
	}
	if w := e.ownPost(t, e.h.EsppdhOwnReleaseWeb, id, "/freigeben", u, url.Values{"rev": {"3"}, "checked": {"on"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("freigeben: %d %s", w.Code, w.Body.String())
	}
	key := e.own(t, id).Key
	if b := wizard(); !strings.Contains(b, `value="`+key+`"`) || !strings.Contains(b, "Eigene Vorlage") {
		t.Fatal("Vorlage fehlt im Assistenten")
	}
	// die freigegebene Fassung ist unveränderlich
	if _, err := e.pool.Exec(ctx, `UPDATE esppdh_template_versions SET body = '{}' WHERE template_id = $1::uuid`, id); err == nil {
		t.Error("Fassung ließ sich ändern")
	}
	if _, err := e.pool.Exec(ctx, `DELETE FROM esppdh_template_versions WHERE template_id = $1::uuid`, id); err == nil {
		t.Error("Fassung ließ sich löschen")
	}

	// Assistent: Vorgabe der Grenze, Hinweise beider Vorlagen, Gerät anlegen
	v := e.wizForm(key, "3", nil)
	three := esppdhDo(e.h.EsppdhWizardPage, "POST", esppdhWizardURL, "", u, v).Body.String()
	if !strings.Contains(three, `name="limit_min" class="form-input" inputmode="decimal" maxlength="20" value="100"`) || !strings.Contains(three, "Füllmenge in") {
		t.Errorf("Vorgabe der Grenze fehlt: %s", three[strings.Index(three, "Ampel und Meldung"):])
	}
	base, _ := esppdh.TemplateByKey("temperatur")
	v = e.wizForm(key, "4", url.Values{"limit_min": {"100"}, "limit_max": {""}})
	four := esppdhDo(e.h.EsppdhWizardPage, "POST", esppdhWizardURL, "", u, v).Body.String()
	for _, want := range []string{"Tank kann heiß sein", "Schelle", "Grundlage " + base.Name, "WERT * 10", `id="espt-extra"`, "Vom PDH nicht geprüft."} {
		if !strings.Contains(four, want) {
			t.Errorf("Schritt 4 ohne %q", want)
		}
	}
	tpl, msgs := o.Compose(key, 1)
	if len(msgs) > 0 {
		t.Fatal(msgs)
	}
	v.Set("to", "create")
	v.Set("danger", esppdhDangerMark(base)) // der Hinweis der Grundlage genügt nicht
	if w := esppdhDo(e.h.EsppdhWizardPage, "POST", esppdhWizardURL, "", u, v); w.Code == http.StatusSeeOther {
		t.Fatal("ohne passende Bestätigung angelegt")
	}
	v.Set("danger", esppdhDangerMark(tpl))
	w := esppdhDo(e.h.EsppdhWizardPage, "POST", esppdhWizardURL, "", u, v)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("anlegen: %d %s", w.Code, w.Body.String())
	}
	devID := strings.TrimPrefix(strings.SplitN(w.Header().Get("Location"), "?", 2)[0], "/import/esppdh/")
	m, _, err := esppdhStateValue(ctx, e.pool, devID)
	if err != nil || m == "" {
		t.Fatal("berechneter Wert fehlt", err)
	}
	if f, src, err := esppdhFormulaNow(ctx, e.pool, m, esppdh.OwnInput); err != nil || f != "WERT * 10" || src == "" {
		t.Errorf("Formel %q %q %v", f, src, err)
	}
	var meters int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM energy_meters WHERE import_mapping_id = $1::uuid AND unit = 'l'`, m).Scan(&meters)
	if meters != 1 {
		t.Errorf("%d Messstellen über der Rechnung", meters)
	}

	// neue Fassung: das Gerät behält seine
	if w := e.ownPost(t, e.h.EsppdhOwnSaveWeb, id, "", u, ownForm("4", name, "WERT * 20")); w.Code != http.StatusSeeOther {
		t.Fatalf("zweiter Entwurf: %d", w.Code)
	}
	if o := e.own(t, id); o.Draft == nil || o.Released.Calc.Formula != "WERT * 10" {
		t.Errorf("Entwurf neben der Fassung: %+v", o)
	}
	if b := page(); !strings.Contains(b, "<dt>Geräte, die du siehst</dt><dd>1 ") {
		t.Error("Zahl der Geräte fehlt")
	}
	if w := e.ownPost(t, e.h.EsppdhOwnReleaseWeb, id, "/freigeben", u, url.Values{"rev": {"5"}, "checked": {"on"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("zweite Freigabe: %d", w.Code)
	}
	d, err := e.h.esppdhLoad(ctx, devID)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := d.template(); !ok || got.Version != 1 || got.Derived.Calc != "WERT * 10" || d.Tpl.OwnVersion != 2 || got.Calibrates() {
		t.Errorf("Gerät: %v %+v", ok, d.Tpl)
	}
	dev := esppdhDo(e.h.EsppdhDevicePage, "GET", "/import/esppdh/"+devID, devID, u, nil).Body.String()
	if !strings.Contains(dev, "neuere Fassung") || strings.Contains(dev, `id="esp-kal"`) {
		t.Error("Geräteseite: Hinweis fehlt oder Kalibrieren angeboten")
	}

	// verwerfen lässt die Fassung stehen, zurückziehen nimmt sie aus dem Assistenten; löschen geht nicht mehr
	_ = e.ownPost(t, e.h.EsppdhOwnSaveWeb, id, "", u, ownForm("6", name, "WERT"))
	if w := e.ownPost(t, e.h.EsppdhOwnDropWeb, id, "/verwerfen", u, url.Values{"rev": {"7"}}); w.Code != http.StatusSeeOther || e.own(t, id).Draft != nil {
		t.Error("nicht verworfen")
	}
	if w := e.ownPost(t, e.h.EsppdhOwnDeleteWeb, id, "/delete", u, url.Values{"rev": {"8"}}); w.Code == http.StatusSeeOther {
		t.Error("freigegebene Vorlage gelöscht")
	}
	if w := e.ownPost(t, e.h.EsppdhOwnOfferWeb, id, "/anbieten", u, url.Values{"rev": {"8"}, "on": {"0"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("zurückziehen: %d", w.Code)
	}
	if strings.Contains(wizard(), key) {
		t.Error("zurückgezogen, aber im Assistenten")
	}
	if b := esppdhDo(e.h.EsppdhWizardPage, "POST", esppdhWizardURL, "", u, e.wizForm(key, "3", nil)).Body.String(); !strings.Contains(b, "nicht mehr zur Auswahl") {
		t.Error("Meldung zur zurückgezogenen Vorlage fehlt")
	}
	if d, err = e.h.esppdhLoad(ctx, devID); err != nil {
		t.Fatal(err)
	} else if _, ok := d.template(); !ok {
		t.Error("Gerät hat seine Vorlage verloren")
	}
}

// Passt die Vorlage nach einem Update nicht mehr zu ihrer Grundlage, sagen das Gerät, Ampel und Vorlage – sie verschwinden nicht.
func TestESPPDHOwnBroken(t *testing.T) {
	e := tplEnv(t)
	u := e.wizUser(t)
	ctx := context.Background()
	id := e.tplCreate(t, "temperatur", "kaputt-"+e.sfx, espTplAll)
	if _, err := e.pool.Exec(ctx, `UPDATE esppdh_devices SET template_key = 'gibts-nicht', limit_notify = true, limit_max = 5 WHERE id = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	d, err := e.h.esppdhLoad(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if l := e.h.esppdhLights(ctx, []esppdhDevice{d}, time.Now())[id]; l.Key != "broken" || l.Label != "Vorlage ungültig" || l.Checked || l.Hint == "" {
		t.Errorf("Ampel: %+v", l)
	}
	b := esppdhDo(e.h.EsppdhDevicePage, "GET", "/import/esppdh/"+id, id, u, nil).Body.String()
	if !strings.Contains(b, "<b>Vorlage ungültig.</b>") || !strings.Contains(b, "Ampel, Grenzen und Meldung ruhen") {
		t.Error("Hinweis auf der Geräteseite fehlt")
	}
	e.h.esppdhLimitTick(ctx, time.Now())
	if _, ok := esppdhBrokenLogged.Load(id); !ok {
		t.Error("Lauf der Meldungen übergeht das Gerät wortlos")
	}
}

// Ohne das Recht: keine Entwürfe, keine Aktion; mit einem Recht nur in einer Abteilung ebenso.
func TestESPPDHOwnTemplateRights(t *testing.T) {
	e := tplEnv(t)
	u := e.wizUser(t)
	e.allow[permESPTemplates], e.allow[permESPAdmin] = true, true
	name := "Geheimer Entwurf " + e.sfx
	id := e.ownNew(t, u, "temperatur", name)
	e.allow[permESPTemplates], e.allow[permESPAdmin] = false, false
	e.allow[permESPView] = true
	if w := esppdhDo(e.h.EsppdhOwnPage, "GET", esppdhOwnURL, "", u, nil); w.Code != 200 || strings.Contains(w.Body.String(), name) || strings.Contains(w.Body.String(), "Entwurf anlegen") {
		t.Errorf("Liste ohne Recht: %d", w.Code)
	}
	if w := esppdhDo(e.h.EsppdhOwnPage, "GET", esppdhOwnURL+"/"+id, id, u, nil); w.Code != http.StatusNotFound {
		t.Errorf("Entwurf ohne Recht: %d", w.Code)
	}
	for act, fn := range map[string]http.HandlerFunc{"": e.h.EsppdhOwnSaveWeb, "/freigeben": e.h.EsppdhOwnReleaseWeb, "/verwerfen": e.h.EsppdhOwnDropWeb, "/anbieten": e.h.EsppdhOwnOfferWeb, "/delete": e.h.EsppdhOwnDeleteWeb} {
		if w := e.ownPost(t, fn, id, act, u, url.Values{"rev": {"1"}, "checked": {"on"}, "name": {"Fremd"}}); w.Code != http.StatusForbidden {
			t.Errorf("%q ohne Recht: %d", act, w.Code)
		}
	}
	if w := e.ownPost(t, e.h.EsppdhOwnCreateWeb, "", "", u, url.Values{"base": {"temperatur"}, "name": {"Fremd"}}); w.Code != http.StatusForbidden {
		t.Errorf("anlegen ohne Recht: %d", w.Code)
	}
	// löschen: nur der Bereichsadministrator, nur nie Freigegebenes
	e.allow[permESPTemplates] = true
	if w := e.ownPost(t, e.h.EsppdhOwnDeleteWeb, id, "/delete", u, url.Values{"rev": {"1"}}); w.Code != http.StatusForbidden {
		t.Errorf("löschen ohne Bereichsadministrator: %d", w.Code)
	}
	e.allow[permESPAdmin] = true
	if w := e.ownPost(t, e.h.EsppdhOwnDeleteWeb, id, "/delete", u, url.Values{"rev": {"1"}}); w.Code != http.StatusSeeOther {
		t.Errorf("löschen: %d", w.Code)
	}
	for path, want := range map[string]string{"": permESPTemplates, "/" + itNetTestID: permESPTemplates, "/" + itNetTestID + "/freigeben": permESPTemplates,
		"/" + itNetTestID + "/verwerfen": permESPTemplates, "/" + itNetTestID + "/anbieten": permESPTemplates, "/" + itNetTestID + "/delete": permESPAdmin} {
		if _, perm, _, _, ok := matchGate("POST", esppdhOwnURL+path); !ok || perm != want {
			t.Errorf("Regel zu %q: %v %q", path, ok, perm)
		}
	}
}

// Eine Rechnung ohne Ergebnis ist „kein Wert“, nie „in Toleranz“.
func TestESPPDHOwnLight(t *testing.T) {
	o := esppdh.Own{Base: "temperatur", Name: "Kehrwert", Measures: "Kehrwert der Temperatur", Calc: &esppdh.OwnCalc{Label: "Kehrwert", Decimals: 2, Formula: "100 / WERT"}}
	tpl, msgs := o.Compose("eigene-0123456789ab", 1)
	if len(msgs) > 0 {
		t.Fatal(msgs)
	}
	now := time.Now()
	d := esppdhDevice{Slug: "k", BoardKey: "esp32dev", Tpl: esppdhTpl{Key: tpl.Key, Version: 1, Own: &o, Params: tpl.Defaults(), Min: f64(4)}}
	light := func(raw string) esppdhLight {
		return esppdhLightOf(d, tpl.For(d.tplParams(tpl)), esppdhReading{Broker: true, Has: true, Text: raw, At: now, Stale: time.Minute, FW: esppdhFWFits}, now)
	}
	if l := light("20"); l.Key != "ok" || l.Label != "in Toleranz" || l.Value != "5" || l.Name != "Kehrwert" || !l.Checked {
		t.Errorf("20: %+v", l)
	}
	if l := light("50"); !l.Out {
		t.Errorf("50: %+v", l)
	}
	if l := light("0"); l.Key != "none" || l.Fresh || l.Checked || l.Hint == "" {
		t.Errorf("0: %+v", l)
	}
	if t2, ok := d.template(); !ok || t2.Derived.Calc != "100 / WERT" {
		t.Error("Vorlage am Gerät")
	}
	d.Tpl.Own.Base = "gibtsnicht"
	if _, ok := d.template(); ok {
		t.Error("Vorlage ohne Grundlage")
	}
}
