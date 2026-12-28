package web

// Datenobjekte im Profil Folie (Designer Paket 2, 0.82.350): Auswahl der Quellen, Vorschau mit echten Daten, Prüfung beim
// Speichern und die Rücknahme der Schoner-Freigabe, wenn jemand ohne das Recht Datenobjekte ändert. Gestaltet wird mit
// design.edit; was später gezeigt wird, entscheiden allein die Rechte des Betrachters (slide_data.go).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/readings"
	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

const designSlidePickMax = 40 // Treffer je Auswahl

// designSlideLiveKinds: die Arten, die als Live-Objekt auf eine Folie dürfen, mit Anzeigenamen (für den Editor).
func designSlideLiveKinds(lang string) []map[string]string {
	out := make([]map[string]string, 0, len(document.EmbedLiveKinds))
	for _, k := range document.EmbedLiveKinds {
		out = append(out, map[string]string{"key": k, "label": tr(lang, slideKindLabels[k])})
	}
	return out
}

// designSlideValueSources: Quellen der Messwerte (Schlüssel wie protocol.ValueSrc*).
func designSlideValueSources(lang string) []map[string]string {
	return []map[string]string{
		{"key": protocol.ValueSrcMeter, "label": tr(lang, "Messstelle (Energie)")},
		{"key": protocol.ValueSrcMeasure, "label": tr(lang, "Messgröße einer Anlage")},
		{"key": protocol.ValueSrcMapping, "label": tr(lang, "Zuordnung (Schnittstelle)")},
	}
}

// slideValuePerm: das Recht, das für die Quelle gilt (an der Abteilung der Anlage).
func slideValuePerm(src string) string {
	switch src {
	case protocol.ValueSrcMeter:
		return "energy.view"
	case protocol.ValueSrcMapping:
		return "import.read"
	}
	return "infrastructure.view"
}

// slideValueInfra: die Anlage der Quelle; ok=false, wenn es die Quelle nicht (mehr) gibt.
func (h *Handler) slideValueInfra(ctx context.Context, spec protocol.ValueSpec) (string, bool, error) {
	var infra *string
	switch spec.Src {
	case protocol.ValueSrcMeter:
		if err := h.db.QueryRow(ctx, `SELECT (SELECT infrastructure_id::text FROM energy_meters WHERE id = $1::uuid AND active)`, spec.Ref).Scan(&infra); err != nil {
			return "", false, err
		}
	case protocol.ValueSrcMapping:
		if err := h.db.QueryRow(ctx, `SELECT (SELECT infrastructure_id::text FROM import_mappings WHERE id = $1::uuid)`, spec.Ref).Scan(&infra); err != nil {
			return "", false, err
		}
	case protocol.ValueSrcMeasure:
		cfgs, err := readings.Configs(ctx, h.db, spec.Ref, true)
		if err != nil {
			return "", false, err
		}
		for _, c := range cfgs {
			if c.FieldID == spec.Field {
				return spec.Ref, true, nil
			}
		}
		return "", false, nil
	}
	if infra == nil || *infra == "" {
		return "", false, nil
	}
	return *infra, true, nil
}

// slideDataKey: Fingerabdruck der Datenobjekte einer Folie (Einstellungen, Quellen, Schwellen).
func slideDataKey(def document.Definition) string {
	objs := def.DataObjects()
	if len(objs) == 0 {
		return ""
	}
	b, err := json.Marshal(objs)
	if err != nil {
		return "?"
	}
	return string(b)
}

// designSlideCheckData prüft die Datenobjekte, die gegenüber dem bisherigen Stand neu oder geändert sind: Einstellungen
// eines Live-Objekts müssen die Prüfung der Datenfolien bestehen; jede Quelle, Anlage und jedes Projekt muss es geben und die
// Person muss sie sehen dürfen (auch bei Listen und Statistiken). Unveränderte Objekte bleiben unberührt – wer
// ohne das Recht an der Quelle andere Teile der Folie ändert, soll nicht blockiert werden. Das gilt nur für dasselbe Objekt
// (Kennung): In ein anderes Objekt lässt sich ein fremder Bezug nicht übernehmen, auch nicht durch Kopieren. msg: warum die
// Folie so nicht gespeichert wird; err: Die Prüfung selbst ging nicht.
func (h *Handler) designSlideCheckData(r *http.Request, prev, def document.Definition) (msg string, err error) {
	lang := h.requestLang(r)
	before := map[string]string{}
	known := map[string]map[string]bool{} // Objekt -> Bezüge, die es schon hat
	inSlide := map[string]bool{}          // Bezüge irgendwo in der Folie: nur für die Meldung beim Kopieren
	for _, o := range prev.AllDataObjects() {
		b, _ := json.Marshal(o)
		refs := map[string]bool{}
		for _, ref := range dataRefs(o) {
			refs[ref], inSlide[ref] = true, true
		}
		if o.OID != "" {
			before[o.OID], known[o.OID] = string(b), refs
		}
	}
	for _, o := range def.AllDataObjects() { // auch verdeckte: eingeblendet wären sie sonst nie geprüft
		if o.Live != nil {
			ps := terminalSlide{ID: "x", Active: true}
			applyLive(&ps, *o.Live)
			if !slices.Contains(document.EmbedLiveKinds, ps.Kind) {
				return tr(lang, "Diese Art von Datenobjekt gibt es nicht."), nil
			}
			if err := validateTerminalSlide(&ps); err != nil {
				return tr(lang, "Die Einstellungen eines Datenobjekts sind nicht gültig: ") + h.errText(r, err), nil
			}
		}
		if b, _ := json.Marshal(o); before[o.OID] == string(b) {
			continue
		}
		msg, err := h.slideDataProblem(r, o, known[o.OID])
		if err != nil {
			return "", err
		}
		if msg == "" {
			continue
		}
		if _, old := known[o.OID]; !old && slices.ContainsFunc(dataRefs(o), func(ref string) bool { return inSlide[ref] }) {
			msg = tr(lang, "Dieses Objekt lässt sich nicht kopieren: Es zeigt Daten, die du nicht sehen darfst. Lösche die Kopie; das ursprüngliche Objekt kann bleiben.")
		}
		return msg, nil
	}
	return "", nil
}

// dataRefs: alle Bezüge eines Datenobjekts als Schlüssel, auch die Quelle eines Messwerts.
func dataRefs(o document.DataObject) []string {
	var out []string
	for _, ref := range liveRefs(o.Live) {
		out = append(out, ref.key())
	}
	if o.Value != nil {
		out = append(out, "value:"+string(o.Value.Src)+":"+strings.ToLower(o.Value.Ref)+":"+o.Value.Field)
	}
	return out
}

// liveRef: ein Bezug eines Live-Objekts auf einen Datensatz.
type liveRef struct{ kind, id string }

func (l liveRef) key() string { return l.kind + ":" + strings.ToLower(l.id) }

// liveRefs: alle Bezüge, auch solche, die für die gewählte Art nichts bewirken – sie stünden sonst ungeprüft in der Folie.
func liveRefs(l *protocol.Live) []liveRef {
	if l == nil {
		return nil
	}
	var out []liveRef
	for _, id := range l.InfraIDs {
		out = append(out, liveRef{"infra", id})
	}
	for _, id := range l.DepartmentIDs {
		out = append(out, liveRef{"dept", id})
	}
	if l.ShiftPlanID != "" {
		out = append(out, liveRef{"plan", l.ShiftPlanID})
	}
	if l.ProjectID != "" {
		out = append(out, liveRef{"project", l.ProjectID})
	}
	return out
}

// slideRefQueries: gibt es den Datensatz? Bei Anlagen und Projekten zählt außerdem, ob die Person ihn sehen darf. Namen von
// Abteilungen und Schichtplänen sieht ohnehin jeder Angemeldete.
var slideRefQueries = map[string]string{
	"infra":   `SELECT EXISTS (SELECT 1 FROM infrastructure WHERE id = $1::uuid AND active AND hidden_at IS NULL)`,
	"dept":    `SELECT EXISTS (SELECT 1 FROM departments WHERE id = $1::uuid AND active)`,
	"plan":    `SELECT EXISTS (SELECT 1 FROM shift_plans WHERE id = $1::uuid)`,
	"project": `SELECT EXISTS (SELECT 1 FROM projects WHERE id = $1::uuid)`,
}

// slideDataProblem: Gibt es alles, worauf das Datenobjekt zeigt, und darf die Person es sehen? known: Bezüge, die nicht mehr
// geprüft werden. msg: warum nicht; err: Es lässt sich gerade nicht feststellen (Datenbank) – das ist kein „nein“.
func (h *Handler) slideDataProblem(r *http.Request, o document.DataObject, known map[string]bool) (msg string, err error) {
	lang := h.requestLang(r)
	for _, ref := range liveRefs(o.Live) {
		if known[ref.key()] {
			continue
		}
		ok := slideUUIDRe.MatchString(ref.id)
		if ok {
			if err := h.db.QueryRow(r.Context(), slideRefQueries[ref.kind], ref.id).Scan(&ok); err != nil {
				return "", err
			}
		}
		// eine Meldung für „gibt es nicht“ und „darfst du nicht sehen“: sie soll nicht verraten, ob es den Datensatz gibt
		if !ok || (ref.kind == "infra" && !h.maySeeReadings(r, ref.id)) || (ref.kind == "project" && !h.canViewRec(r, "project", ref.id)) {
			if ok {
				if err := h.slideSightErr(r, map[string]string{"infra": "infrastructure", "project": "project"}[ref.kind], ref.id); err != nil {
					return "", err
				}
			}
			return tr(lang, "Eine Anlage, eine Abteilung, einen Schichtplan oder ein Projekt aus einem Datenobjekt gibt es hier nicht, oder du darfst es nicht sehen."), nil
		}
	}
	if o.Value != nil {
		infra, ok, err := h.slideValueInfra(r.Context(), *o.Value)
		if err != nil {
			return "", err
		}
		if !ok {
			return tr(lang, "Die Quelle eines Messwerts gibt es nicht."), nil
		}
		if !h.hasPermRec(r, slideValuePerm(o.Value.Src), "infrastructure", infra) || !h.maySeeInfraRec(r, infra) ||
			(o.Value.Src == protocol.ValueSrcMeasure && !h.maySeeReadings(r, infra)) {
			if err := h.slideSightErr(r, "infrastructure", infra); err != nil {
				return "", err
			}
			return tr(lang, "Diese Quelle darfst du nicht verwenden: Dir fehlt das Recht, den Wert zu sehen."), nil
		}
	}
	return "", nil
}

var errSlideSight = errors.New("Deine Rechte lassen sich gerade nicht prüfen. Bitte versuche es noch einmal.")

// slideSightErr: Die Rechteprüfungen sagen bei einem Datenbankfehler „nein“. Hier zeigt sich, ob das „nein“ daher kommt.
func (h *Handler) slideSightErr(r *http.Request, refType, id string) error {
	if h.constructionSight(r).Broken {
		return errSlideSight
	}
	u := getUser(r)
	if u == nil {
		return nil
	}
	_, _, err := h.recordPermCheck(r.Context(), u.ID, string(u.Role), refType, id)
	return err
}

// DesignSlidePick: GET /design/d/{id}/pick?what=infra|meter|measure|mapping&q=&infra= – Auswahl für die Datenobjekte. Nur,
// was die Person selbst sehen darf (Recht an der Abteilung der Anlage, Sperre im Bau).
func (h *Handler) DesignSlidePick(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.designSlideDoc(w, r); !ok {
		return
	}
	ctx := r.Context()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if rs := []rune(q); len(rs) > 60 {
		q = string(rs[:60])
	}
	like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
	type item struct {
		ID    string `json:"id"`
		Label string `json:"label"`
		Sub   string `json:"sub,omitempty"`
		Unit  string `json:"unit,omitempty"`
	}
	items := []item{}
	fail := func(err error) {
		componentLog("design").Error().Err(err).Msg("folie: auswahl")
		slideJSON(w, http.StatusInternalServerError, map[string]any{"error": h.errText(r, err)})
	}
	switch what := r.URL.Query().Get("what"); what {
	case "infra":
		var gi *globalInfra
		{
			g, err := h.loadGlobalInfra(ctx)
			if err != nil {
				fail(err)
				return
			}
			g.withoutBlocked(h.requestScope(r)) // Anlagen im Bau, die die Person nicht sehen darf, fehlen
			gi = g
		}
		var rows pgx.Rows
		var err error
		if ids := slideIDList(r.URL.Query().Get("ids")); len(ids) > 0 { // Namen schon gewählter Anlagen
			rows, err = h.db.Query(ctx, `SELECT id::text FROM infrastructure WHERE active AND hidden_at IS NULL AND id = ANY($1::uuid[])`, ids)
		} else {
			rows, err = h.db.Query(ctx, `SELECT id::text FROM infrastructure WHERE active AND hidden_at IS NULL AND name ILIKE $1 ORDER BY name LIMIT 300`, like)
		}
		if err != nil {
			fail(err)
			return
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				fail(err)
				return
			}
			ids = append(ids, id)
		}
		rows.Close()
		for _, id := range ids {
			if len(items) >= designSlidePickMax {
				break
			}
			if h.maySeeReadings(r, id) {
				items = append(items, item{ID: id, Label: gi.nodes[id].Name, Sub: gi.path(id)})
			}
		}
	case "dept":
		// Abteilungen: nur Namen, die der Baum ohnehin allen Angemeldeten zeigt; gezeigt wird später nach den Rechten des Betrachters
		var rows pgx.Rows
		var err error
		if ids := slideIDList(r.URL.Query().Get("ids")); len(ids) > 0 {
			rows, err = h.db.Query(ctx, `SELECT id::text, name FROM departments WHERE active AND id = ANY($1::uuid[]) ORDER BY name`, ids)
		} else {
			rows, err = h.db.Query(ctx, `SELECT id::text, name FROM departments WHERE active AND name ILIKE $1 ORDER BY name LIMIT $2`, like, designSlidePickMax)
		}
		if err != nil {
			fail(err)
			return
		}
		for rows.Next() {
			var it item
			if err := rows.Scan(&it.ID, &it.Label); err != nil {
				rows.Close()
				fail(err)
				return
			}
			items = append(items, it)
		}
		rows.Close()
	case "meter":
		rows, err := h.db.Query(ctx, `SELECT m.id::text, m.name, m.unit, m.infrastructure_id::text, i.name
			FROM energy_meters m JOIN infrastructure i ON i.id = m.infrastructure_id
			WHERE m.active AND m.name ILIKE $1 ORDER BY m.name LIMIT 300`, like)
		if err != nil {
			fail(err)
			return
		}
		type raw struct{ id, name, unit, infra, iname string }
		var all []raw
		for rows.Next() {
			var x raw
			if err := rows.Scan(&x.id, &x.name, &x.unit, &x.infra, &x.iname); err != nil {
				rows.Close()
				fail(err)
				return
			}
			all = append(all, x)
		}
		rows.Close()
		for _, x := range all {
			if len(items) >= designSlidePickMax {
				break
			}
			if h.energyCanInfra(r, "energy.view", x.infra) && h.maySeeInfraRec(r, x.infra) {
				items = append(items, item{ID: x.id, Label: x.name, Sub: x.iname, Unit: x.unit})
			}
		}
	case "measure":
		infra := r.URL.Query().Get("infra")
		if !h.maySeeReadings(r, infra) {
			slideJSON(w, http.StatusOK, map[string]any{"items": items})
			return
		}
		cfgs, err := readings.Configs(ctx, h.db, infra, true)
		if err != nil {
			fail(err)
			return
		}
		for _, c := range cfgs {
			if !c.Active || (c.FieldType != "number") || (q != "" && !strings.Contains(strings.ToLower(c.Name), strings.ToLower(q))) {
				continue
			}
			if len(items) >= designSlidePickMax {
				break
			}
			items = append(items, item{ID: c.FieldID, Label: c.Name, Sub: c.SetName, Unit: c.Unit})
		}
	case "mapping":
		rows, err := h.db.Query(ctx, `SELECT m.id::text, m.name, c.name, m.infrastructure_id::text
			FROM import_mappings m JOIN import_export_connections c ON c.id = m.connection_id
			WHERE m.infrastructure_id IS NOT NULL AND m.name ILIKE $1 ORDER BY m.name LIMIT 300`, like)
		if err != nil {
			fail(err)
			return
		}
		type raw struct{ id, name, cname, infra string }
		var all []raw
		for rows.Next() {
			var x raw
			if err := rows.Scan(&x.id, &x.name, &x.cname, &x.infra); err != nil {
				rows.Close()
				fail(err)
				return
			}
			all = append(all, x)
		}
		rows.Close()
		for _, x := range all {
			if len(items) >= designSlidePickMax {
				break
			}
			if h.hasPermRec(r, "import.read", "infrastructure", x.infra) && h.maySeeInfraRec(r, x.infra) {
				items = append(items, item{ID: x.id, Label: x.name, Sub: x.cname})
			}
		}
	default:
		slideJSON(w, http.StatusBadRequest, map[string]any{"error": tr(h.requestLang(r), "Die Eingabe ist ungültig.")})
		return
	}
	slideJSON(w, http.StatusOK, map[string]any{"items": items})
}

// slideIDList: bis zu 12 Kennungen aus einer Kommaliste (nur gültige UUIDs).
func slideIDList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); slideUUIDRe.MatchString(p) && len(out) < 12 {
			out = append(out, strings.ToLower(p))
		}
	}
	return out
}

// maySeeInfraRec: darf die Person die Anlage sehen (nicht im Bau gesperrt, in ihrer Abteilungssicht)?
func (h *Handler) maySeeInfraRec(r *http.Request, infraID string) bool {
	return bareUUIDRe.MatchString(infraID) && !h.constructionSight(r).Locked(strings.ToLower(infraID))
}

// DesignSlidePreview: POST /design/d/{id}/preview – die Daten der Objekte, so wie die Person sie selbst sähe (Rechte der
// Person, keine Abteilungsgrenze eines Schoners). Die Zeichenfläche zeigt damit echte Werte statt Platzhaltern.
func (h *Handler) DesignSlidePreview(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	doc, ok := h.designSlideDoc(w, r)
	if !ok {
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, designSlideMaxBody))
	var body designSlideSaveBody
	if err == nil {
		err = json.Unmarshal(raw, &body)
	}
	if err != nil || len(body.Def) == 0 {
		slideJSON(w, http.StatusBadRequest, map[string]any{"error": tr(lang, "Die Folie ist zu groß oder nicht lesbar.")})
		return
	}
	def, err := document.Decode(body.Def)
	if err != nil || len(document.Validate(document.KindSlide, def)) > 0 {
		slideJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": tr(lang, "Die Folie ist nicht lesbar.")})
		return
	}
	slide, err := h.slideByDocument(r.Context(), doc.ID)
	if err != nil {
		slideJSON(w, http.StatusNotFound, map[string]any{"error": tr(lang, "Das Dokument gibt es nicht.")})
		return
	}
	u := getUser(r)
	v := slideViewer{UserID: u.ID, Role: string(u.Role), Person: true}
	var gi *globalInfra
	var sink bytes.Buffer
	lives, vals, err := h.slideDataObjects(r.Context(), v, &gi, slide, def.DataObjects(), &sink)
	if err != nil {
		componentLog("design").Error().Err(err).Msg("folie: vorschau")
		slideJSON(w, http.StatusInternalServerError, map[string]any{"error": h.errText(r, err)})
		return
	}
	slideJSON(w, http.StatusOK, map[string]any{"lives": lives, "values": vals})
}
