package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"pdh/internal/modules/esppdh"
)

// Assistent „Aus Vorlage“ (/import/esppdh/vorlage, nur neuer Rahmen): 1 Aufgabe, 2 Gerät, 3 Angaben, 4 Prüfen,
// 5 Inbetriebnahme auf der Geräteseite. Es gibt keinen Zwischenstand am Server: Jeder Schritt schickt alle
// Eingaben mit, und der Server prüft jedes Mal alle Schritte davor. Kennwörter stehen nie im Formular; sie
// entstehen erst beim Anlegen.
//
// Das Anschlussbild liefert der Server erst, wenn der Hinweis auf elektrische Gefahr bestätigt ist; ohne die
// Bestätigung legt er auch nichts an.

const esppdhWizardURL = "/import/esppdh/vorlage"

// esppdhTplBand: Gruppe „Vorlagen“ im Menüband der Seite ESPPDH.
func esppdhTplBand(b *BaseData, canEdit, enabled bool) ribbonGroup {
	it := ribbonItem{Key: "esp-template", Label: tr(b.Lang, "Aus Vorlage"), Icon: "ti-template", Href: esppdhWizardURL,
		Tip: tr(b.Lang, "Messgerät aus einer Vorlage anlegen")}
	switch {
	case !canEdit:
		it.Href, it.Why = "", stdNoRight(b, permESPEdit)
	case !enabled:
		it.Href, it.Why = "", tr(b.Lang, "ESPPDH ist ausgeschaltet.")
	}
	own := ribbonItem{Key: "esp-own", Label: tr(b.Lang, "Eigene Vorlagen"), Icon: "ti-stack-2", Href: esppdhOwnURL,
		Tip: tr(b.Lang, "Eigene Vorlagen auf einer mitgelieferten Grundlage ansehen und anlegen")}
	return ribbonGroup{Label: tr(b.Lang, "Vorlagen"), Items: []ribbonItem{it, own}}
}

type esppdhKV struct{ Key, Value string }

type esppdhWizStep struct {
	No   int
	Name string
}

// esppdhWizBoard: Platine mit dem Grund, warum sie mit WLAN bzw. Kabel nicht geht ("" = geht).
type esppdhWizBoard struct {
	Key, Label        string
	WhyWLAN, WhyWired string
	Selected          bool
}

type esppdhWizQuestion struct {
	esppdh.Question
	Value string
}

type ESPPDHWizardData struct {
	BaseData
	Step      int
	Steps     []esppdhWizStep
	State     esppdhState
	Templates []esppdh.Template
	T         esppdh.Template
	Fig       string // Skizze zum Baustein
	F         esppdhForm
	Choices   esppdhChoices
	Boards    []esppdhWizBoard
	Questions []esppdhWizQuestion
	L         esppdhLimitForm
	Hidden    []esppdhKV
	Errs      []string
	PlainPort int

	// Schritt 4
	Danger     bool // Hinweis bestätigt
	DangerMark string
	Parts      []esppdhPart
	Buy        []esppdh.Part
	Example    string // Rechenbeispiel einer eigenen Vorlage
	Pins       []esppdhKV
	Summary    []esppdhKV
	Missing    bool
	Hints      []string // ungewöhnliche Angaben; sperren nichts
}

// esppdhDangerMark: Wert der Bestätigung – gilt nur für diese Vorlage in dieser Fassung.
// Bei einer eigenen Vorlage zählt auch die Fassung der Grundlage: Von ihr kommen die Hinweise.
func esppdhDangerMark(t esppdh.Template) string {
	m := t.Key + "-" + strconv.Itoa(t.Version)
	if t.OwnBase != "" {
		m += "-" + strconv.Itoa(t.BaseVersion)
	}
	return m
}

// answers: Angaben der Vorlage aus dem Formular; was noch nicht gefragt wurde, mit der Vorgabe.
func esppdhAnswers(r *http.Request, t esppdh.Template) map[string]string {
	out := t.Defaults()
	for _, q := range t.Questions {
		if r.PostForm.Has("a_" + q.Name()) {
			out[q.Name()] = strings.TrimSpace(r.PostFormValue("a_" + q.Name()))
		}
	}
	return out
}

// EsppdhWizardPage: GET und POST /import/esppdh/vorlage.
func (h *Handler) EsppdhWizardPage(w http.ResponseWriter, r *http.Request) {
	if !h.esppdhCan(r, permESPEdit, "") {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if !h.newFrameFor(r) {
		http.Redirect(w, r, "/import/esppdh", http.StatusSeeOther)
		return
	}
	ctx := r.Context()
	d := ESPPDHWizardData{BaseData: h.baseData(r, "esppdh", "Messgerät aus Vorlage", "Import"), Step: 1, State: h.esppdhStateOf(ctx),
		Steps: []esppdhWizStep{{1, "Aufgabe"}, {2, "Gerät"}, {3, "Angaben"}, {4, "Prüfen"}, {5, "In Betrieb nehmen"}}}
	list, err := h.esppdhTemplates(ctx)
	if err != nil {
		componentLog("esppdh").Error().Err(err).Msg("vorlagen lesen")
		http.Error(w, "Die Vorlagen konnten nicht gelesen werden", http.StatusInternalServerError)
		return
	}
	d.Templates = list
	post := r.Method == http.MethodPost
	if !d.State.Enabled {
		if post {
			http.Error(w, "ESPPDH ist ausgeschaltet – einschalten unter Server-Einstellungen → ESPPDH.", http.StatusConflict)
			return
		}
		h.esppdhWizardRender(w, r, &d, "")
		return
	}
	token, to, key := "", "1", r.URL.Query().Get("vorlage")
	if post {
		_ = r.ParseForm()
		token, to, key = r.PostFormValue("token"), r.PostFormValue("to"), r.PostFormValue("vorlage")
		d.F = esppdhFormFrom(r)
		// vor jeder Ausgabe: Der Name der Anlage wird erst geladen, wenn sie freigegeben ist
		if meterUUIDRe.MatchString(d.F.InfraID) && !h.esppdhCanInfra(r, permESPEdit, d.F.InfraID) {
			http.Error(w, "Keine Berechtigung für Geräte an dieser Anlage.", http.StatusForbidden)
			return
		}
	} else if key != "" {
		to = "2"
	}
	if _, err := uuid.Parse(token); err != nil {
		token = uuid.NewString()
	}
	d.Choices = h.esppdhChoicesOf(ctx)
	if !post {
		if len(d.Choices.Conns) == 1 {
			d.F.ConnID = d.Choices.Conns[0].ID
		}
		if len(d.Choices.WLANs) == 1 {
			d.F.Net = d.Choices.WLANs[0].ID
		}
	}
	var t esppdh.Template
	i := slices.IndexFunc(list, func(x esppdh.Template) bool { return x.Key == key })
	if i >= 0 {
		t = list[i]
	} else if key != "" && to != "1" { // z. B. inzwischen zurückgezogen
		d.Errs = []string{"Diese Vorlage gibt es nicht mehr zur Auswahl. Bitte eine andere wählen."}
	}
	if i < 0 || to == "1" {
		h.esppdhWizardRender(w, r, &d, token)
		return
	}
	d.T, d.Fig, d.DangerMark = t, t.Kind, esppdhDangerMark(t)
	d.Danger = post && r.PostFormValue("danger") == d.DangerMark
	answers := t.Defaults()
	if post {
		answers = esppdhAnswers(r, t)
		d.L = esppdhLimitFormFrom(r, "a_"+t.Threshold)
	}
	if !r.PostForm.Has("limit_min") { // noch nicht gefragt: Vorgabe einer eigenen Vorlage
		d.L.Min = t.LimitMin
	}
	if !r.PostForm.Has("limit_max") {
		d.L.Max = t.LimitMax
	}
	t = t.For(answers)
	d.T = t
	wired := d.F.Net == esppdhWired
	if d.F.BoardKey == "" {
		d.F.BoardKey = esppdh.SuggestBoard(wired)
	}
	for _, b := range esppdh.Boards() {
		if b.Key == esppdh.BoardOther {
			continue
		}
		d.Boards = append(d.Boards, esppdhWizBoard{Key: b.Key, Label: b.Label, WhyWLAN: t.BoardProblem(b.Key, false), WhyWired: t.BoardProblem(b.Key, true), Selected: b.Key == d.F.BoardKey})
	}
	for _, q := range t.Questions {
		d.Questions = append(d.Questions, esppdhWizQuestion{q, answers[q.Name()]})
	}

	d.Step = 2
	if to == "2" {
		h.esppdhWizardRender(w, r, &d, token)
		return
	}
	// ein wiederholtes Absenden zeigt das Gerät, das schon da ist – vor jeder Prüfung (die Kennung ist jetzt vergeben)
	if to == "create" {
		id, err := h.esppdhByToken(ctx, token, getUser(r).ID)
		if errors.Is(err, errEsppdhTokenUsed) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if err == nil && id != "" {
			http.Redirect(w, r, "/import/esppdh/"+id+"?n=template-again", http.StatusSeeOther)
			return
		}
	}
	dev, mqttPW, apPW, ok := h.esppdhWizardDevice(w, r, &d)
	if !ok {
		return
	}
	if len(d.Errs) > 0 || to == "3" {
		if len(d.Errs) == 0 {
			d.Step = 3
		}
		h.esppdhWizardRender(w, r, &d, token)
		return
	}
	d.Step = 3
	blk, msgs := t.Block(dev.BoardKey, answers)
	dev.Blocks = []esppdhBlock{{Kind: blk.Kind, Nr: blk.Nr, Params: blk.Params}}
	lo, hi, lmsgs := d.L.limits()
	msgs = append(msgs, lmsgs...)
	if len(msgs) == 0 {
		msgs, _ = h.esppdhCheck(ctx, &dev, mqttPW, apPW, r.Host, true)
	}
	if len(msgs) > 0 {
		d.Errs = msgs
		h.esppdhWizardRender(w, r, &d, token)
		return
	}
	params, all := map[string]string{}, t.With(answers)
	for _, q := range t.Questions {
		v := answers[q.Name()]
		if q.Field == "" { // geprüft in t.Block
			n, _ := q.Number(v)
			v = esppdh.ExactNumber(n)
		}
		if v != "" && (q.OnlyKey == "" || all[q.OnlyKey] == q.OnlyVal) {
			params[q.Name()] = v
		}
	}
	dev.Tpl = esppdhTpl{Key: t.Key, Version: t.Version, Params: params, Min: lo, Max: hi, Notify: d.L.Notify}
	grants := h.esppdhGrantsFor(r, dev.InfraID)

	d.Step = 4
	if to == "create" && !d.Danger {
		d.Errs = []string{"Bitte zuerst den Hinweis auf elektrische Gefahr bestätigen."}
	}
	if to == "create" && len(d.Errs) == 0 {
		id, again, err := h.esppdhCreateTpl(ctx, dev, t, grants, mqttPW, apPW, getUser(r).ID, token)
		switch {
		case err == nil:
			next := "?n=template"
			if again {
				next = "?n=template-again"
			} else {
				componentLog("esppdh").Info().Str("benutzer", getUser(r).ID).Str("gerät", dev.Slug).Str("id", id).Str("vorlage", t.Key).Msg("gerät aus vorlage angelegt")
				if h.esppdhSyncBroker(ctx, dev.ConnID) != nil {
					next = "?w=template-sync"
				}
			}
			http.Redirect(w, r, "/import/esppdh/"+id+next, http.StatusSeeOther)
			return
		case networkDup(err):
			d.Step, d.Errs = 2, []string{esppdhSlugTaken(dev.Slug)}
			h.esppdhWizardRender(w, r, &d, token)
			return
		}
		d.Errs = []string{h.esppdhProvisionErr(err, dev.Slug)}
	}
	parts, _, err := h.esppdhProvision(ctx, nil, dev, t, grants, "")
	if err != nil {
		componentLog("esppdh").Error().Err(err).Msg("übersicht der vorlage")
		http.Error(w, "Die Übersicht konnte nicht erstellt werden", http.StatusInternalServerError)
		return
	}
	d.Parts = parts
	d.Missing = slices.ContainsFunc(parts, func(p esppdhPart) bool { return p.State == "missing" })
	d.Buy, d.Pins, d.Hints = esppdhBuyList(dev, t, params), esppdhPinList(dev, t), t.Hints(params)
	d.Example = t.Example(params)
	d.Summary = h.esppdhWizardSummary(ctx, dev, t, d)
	h.esppdhWizardRender(w, r, &d, token)
}

// esppdhWizardDevice prüft Schritt 2 und liefert das Gerät (noch ohne Baustein) mit neuen Kennwörtern. Meldungen
// stehen in d.Errs; ok falsch = Antwort ist schon geschrieben.
func (h *Handler) esppdhWizardDevice(w http.ResponseWriter, r *http.Request, d *ESPPDHWizardData) (dev esppdhDevice, mqttPW, apPW string, ok bool) {
	ctx := r.Context()
	if d.F.Slug == "" {
		d.F.Slug = esppdhSlugFrom(d.F.Name)
	}
	dev.Slug = d.F.Slug
	d.F.apply(&dev)
	var err1, err2, err3 error
	mqttPW, err1 = esppdhNewPassword()
	apPW, err2 = esppdhNewPassword()
	dev.webPW, err3 = esppdhNewPassword()
	if err1 != nil || err2 != nil || err3 != nil {
		http.Error(w, "Kennwort konnte nicht erzeugt werden", http.StatusInternalServerError)
		return dev, "", "", false
	}
	if why := d.T.BoardProblem(dev.BoardKey, dev.Wired); why != "" {
		d.Errs = append(d.Errs, "Platine: "+why)
	}
	msgs, plain := h.esppdhCheck(ctx, &dev, mqttPW, apPW, r.Host, false)
	d.PlainPort = plain
	if esppdh.ValidSlug(dev.Slug) {
		var taken bool
		if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM esppdh_devices WHERE slug = $1)`, dev.Slug).Scan(&taken); err == nil && taken {
			d.Errs = append(d.Errs, esppdhSlugTaken(dev.Slug))
		}
	}
	d.Errs = append(d.Errs, msgs...)
	return dev, mqttPW, apPW, true
}

// esppdhBuyList: Einkaufsliste samt Platine und Stromversorgung, passend zu den Antworten.
func esppdhBuyList(d esppdhDevice, t esppdh.Template, params map[string]string) []esppdh.Part {
	out := []esppdh.Part{{Qty: "1", Name: esppdhBoardLabel(d.BoardKey, "")}}
	if d.Wired && d.BoardKey == "olimex-poe" {
		out = append(out, esppdh.Part{Qty: "1", Name: "Netzwerkkabel", Note: "Strom kommt über das Kabel (PoE-Switch oder PoE-Injektor)"})
	} else {
		out = append(out, esppdh.Part{Qty: "1", Name: "Netzteil 5 V, mindestens 1 A", Note: "mit dem Stecker der Platine"})
		if d.Wired {
			out = append(out, esppdh.Part{Qty: "1", Name: "Netzwerkkabel"})
		}
	}
	return append(out, t.BuyParts(params)...)
}

// esppdhPinList: welcher Anschluss des Bausteins an welchen Pin der Platine kommt.
func esppdhPinList(d esppdhDevice, t esppdh.Template) []esppdhKV {
	var out []esppdhKV
	for _, def := range esppdh.BlockDefs() {
		if def.Kind != t.Kind {
			continue
		}
		for _, f := range def.Fields {
			if f.Type == "pin" {
				out = append(out, esppdhKV{f.Label, t.Pins[d.BoardKey][f.Key]})
			}
		}
	}
	return out
}

func (h *Handler) esppdhWizardSummary(ctx context.Context, dev esppdhDevice, t esppdh.Template, d ESPPDHWizardData) []esppdhKV {
	name := t.Name
	if t.OwnBase != "" {
		name += " (eigene Vorlage, Grundlage " + t.OwnBase + ")"
	}
	out := []esppdhKV{{"Vorlage", name}, {"Name", dev.Name}, {"Kennung", dev.Slug},
		{"Anlage", h.infraPaths(ctx, []string{dev.InfraID})[dev.InfraID]}, {"Platine", esppdhBoardLabel(dev.BoardKey, "")}}
	net := "Kabel"
	for _, c := range d.Choices.WLANs {
		if !dev.Wired && c.ID == dev.WLANID {
			net = "WLAN " + c.Label
		}
	}
	out = append(out, esppdhKV{"Anschluss", net})
	for _, c := range d.Choices.Conns {
		if c.ID == dev.ConnID {
			out = append(out, esppdhKV{"Broker", c.Label})
		}
	}
	for _, q := range t.Questions {
		if v := dev.Tpl.Params[q.Name()]; v != "" {
			out = append(out, esppdhKV{q.Label, strings.TrimSpace(v)})
		}
	}
	if lim := esppdhLimitText(dev, t); lim != "" {
		note := " (ohne Meldung)"
		if dev.Tpl.Notify {
			note = " (mit Meldung)"
		}
		out = append(out, esppdhKV{"Grenzen", lim + note})
	}
	return out
}

// esppdhWizardRender zeichnet den Schritt; alle Eingaben der übrigen Schritte gehen als versteckte Felder mit.
func (h *Handler) esppdhWizardRender(w http.ResponseWriter, r *http.Request, d *ESPPDHWizardData, token string) {
	if meterUUIDRe.MatchString(d.F.InfraID) && d.F.InfraLabel == "" { // geprüft am Anfang von EsppdhWizardPage
		d.F.InfraLabel = h.infraPaths(r.Context(), []string{d.F.InfraID})[d.F.InfraID]
	}
	add := func(k, v string) {
		if v != "" {
			d.Hidden = append(d.Hidden, esppdhKV{k, v})
		}
	}
	add("token", token)
	on := map[bool]string{true: "on"}
	if d.Step > 1 {
		add("vorlage", d.T.Key)
	}
	if d.Step != 2 {
		f := d.F
		for _, kv := range []esppdhKV{{"name", f.Name}, {"slug", f.Slug}, {"infrastructure_id", f.InfraID}, {"connection_id", f.ConnID}, {"board_key", f.BoardKey},
			{"net", f.Net}, {"segment_id", f.SegmentID}, {"note", f.Note}, {"plain", on[f.Plain]}, {"web", on[!f.WebOff]}} {
			add(kv.Key, kv.Value)
		}
	}
	if d.Step == 2 || d.Step == 4 {
		for _, q := range d.Questions {
			d.Hidden = append(d.Hidden, esppdhKV{"a_" + q.Name(), q.Value}) // auch leer: bewusst geleert
		}
		d.Hidden = append(d.Hidden, esppdhKV{"limit_min", d.L.Min}, esppdhKV{"limit_max", d.L.Max}) // auch leer: bewusst geleert
		add("notify", on[d.L.Notify])
	}
	if d.Danger {
		add("danger", d.DangerMark)
	}
	attachAreaBand(&d.BaseData, "esppdh", tplListe, areaStd{None: true})
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "esppdh_template", d)
}

// ── Geräteseite: Inbetriebnahme und Ampel ────────────────────

type esppdhStart struct {
	Done bool
	Text string
	Hint string
}

// esppdhTplView: Karten „Inbetriebnahme“ und „Ampel und Meldung“ eines Geräts aus einer Vorlage.
type esppdhTplView struct {
	T           esppdh.Template
	D           esppdhDevice
	Fig         string
	CanEdit     bool
	Light       esppdhLight
	Limits      string
	LF          esppdhLimitForm
	Threshold   *esppdhWizQuestion
	Steps       []esppdhStart
	Pins        []esppdhKV
	Parts       []esppdhPart
	PartsErr    bool
	CanComplete bool // mit den Rechten der Person lässt sich etwas ergänzen
	Missing     bool
	Newer       bool           // es gibt eine neuere Fassung der Vorlage
	NobodyGets  bool           // Meldung an, aber niemand bekäme sie
	Gets        string         // wer die Meldung gerade bekäme
	ByOther     string         // eingeschaltet von jemand anderem (Name)
	Cal         *esppdhCalView // nil = Vorlage ohne Kalibrierung
	SeesValues  bool
}

func (h *Handler) esppdhTplCard(r *http.Request, pd *ESPPDHDevicePageData, d esppdhDevice, lf *esppdhLimitForm) *esppdhTplView {
	t, ok := d.template()
	if !ok {
		return nil
	}
	ctx := r.Context()
	v := &esppdhTplView{T: t, D: d, Fig: t.Kind, CanEdit: pd.CanEdit, Limits: esppdhLimitText(d, t), LF: esppdhLimitFormOf(d, t),
		Newer: max(t.Version, d.Tpl.OwnVersion) > d.Tpl.Version, Pins: esppdhPinList(d, t)}
	if lf != nil {
		v.LF = *lf
	}
	if !pd.SeesValues {
		v.Light = esppdhLightHidden()
	} else if pd.Values.Light != nil {
		v.Light = *pd.Values.Light
	} else {
		v.Light = h.esppdhLights(ctx, []esppdhDevice{d}, time.Now())[d.ID]
	}
	for _, q := range t.Questions {
		if t.Threshold != "" && q.Name() == t.Threshold {
			v.Threshold = &esppdhWizQuestion{q, v.LF.Threshold}
		}
	}
	built := slices.ContainsFunc(pd.Runs, func(x esppdhRunView) bool { return x.Status == "ok" })
	v.Steps = []esppdhStart{
		{built, "Firmware gebaut", "Unten bei „Firmware“ bauen und per USB aufspielen."},
		{pd.Live.Key == "online", "Gerät meldet sich", pd.Live.Hint},
		{v.Light.Fresh, "Wert kommt an", v.Light.Hint},
		{d.Tpl.CheckedAt != nil, "Wert ist plausibel", t.Check},
	}
	v.SeesValues = pd.SeesValues
	if v.Cal = h.esppdhCalCard(r, d, t, v.Light, pd.SeesValues); v.Cal != nil {
		v.Steps = slices.Insert(v.Steps, 3, esppdhStart{v.Cal.Why == "", "Kalibriert", v.Cal.Why})
	}
	parts, _, err := h.esppdhProvision(ctx, nil, d, t, h.esppdhGrantsFor(r, d.InfraID), "")
	if err != nil {
		componentLog("esppdh").Error().Err(err).Str("gerät", d.Slug).Msg("zuordnungen der vorlage lesen")
		v.PartsErr = true
	}
	v.Parts = parts
	for _, p := range parts {
		v.CanComplete = v.CanComplete || p.State == "new" || p.Link
		v.Missing = v.Missing || p.State == "missing"
	}
	v.CanComplete = v.CanComplete && v.CanEdit
	if d.Tpl.Notify {
		to := h.esppdhLimitRecipients(ctx, d)
		v.NobodyGets = len(to) == 0
		v.Gets = h.esppdhNames(ctx, to)
		if d.Tpl.NotifyBy != "" && d.Tpl.NotifyBy != getUser(r).ID {
			v.ByOther = d.Tpl.NotifyName
		}
	}
	return v
}
