package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Projektmodus B1, Aufgabe 5: die Anlage im Bau selbst.
//   - Wer nicht Mitglied ist, sieht statt der Anlage eine Hinweisseite (QR-Code und Unteranlagen
//     leiten auf den obersten Knoten im Bau); alle anderen Wege der Anlage sind gesperrt
//     (ConstructionInfraMiddleware, dazu die Schnittstelle in constructionAPIDenied).
//   - Niemand außer den Mitgliedern hängt etwas an eine Anlage im Bau: Das Schreibnetz
//     (ConstructionWriteGuard) prüft die Anlagenfelder jeder schreibenden Anfrage, Handler mit
//     ParseMultipartForm prüfen danach selbst (constructionGuardForm).
// Regel wie überall im Projektmodus: Ist der Stand nicht ladbar, gilt jede Anlage als gesperrt.

var (
	constructionInfraPathRe  = regexp.MustCompile(`^/infrastructure/` + uuidRe + `(/.*)?$`)
	constructionAssetPathRe  = regexp.MustCompile(`^/a/` + uuidRe + `$`)
	constructionRecordPathRe = regexp.MustCompile(`^/records/(?:[a-z_]+/)?infrastructure/` + uuidRe + `(?:/.*)?$`)
	// Schnittstelle (Pfad ohne /api/v1): die Anlage selbst und ihre Anhänge
	constructionAPIInfraRe = regexp.MustCompile(`^/(?:attachments/)?infrastructure/` + uuidRe + `(?:/.*)?$`)
	// parent_id ist nur auf den Wegen der Infrastruktur eine Anlage
	constructionParentPathRe = regexp.MustCompile(`^(?:/api/v1)?/infrastructure(?:/.*)?$`)
)

// constructionInfraTarget: Anlage, die ein Web-Weg anspricht. kind: "infra" (/infrastructure/…),
// "asset" (/a/… – Anlage oder IT-Gerät) oder "record" (/records/…/infrastructure/…); exact: genau
// die Seite der Anlage (kein Reiter, keine Datei, keine Aktion).
func constructionInfraTarget(path string) (id, kind string, exact bool) {
	if m := constructionInfraPathRe.FindStringSubmatch(path); m != nil {
		return strings.ToLower(m[1]), "infra", m[2] == ""
	}
	if m := constructionAssetPathRe.FindStringSubmatch(path); m != nil {
		return strings.ToLower(m[1]), "asset", true
	}
	if m := constructionRecordPathRe.FindStringSubmatch(path); m != nil {
		return strings.ToLower(m[1]), "record", false
	}
	return "", "", false
}

// ConstructionInfraMiddleware: Wege der Anlage selbst (Web). Nicht gesperrt → weiter. Gesperrt:
// GET genau auf die Anlage → Unteranlage: 302 auf den obersten Knoten im Bau, sonst die
// Hinweisseite; jeder andere Weg 403. Ohne Recht an Anlagen antwortet bei /infrastructure der
// Handler wie bisher; /a/{id} eines IT-Geräts läuft weiter.
func (h *Handler) ConstructionInfraMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, kind, exact := constructionInfraTarget(r.URL.Path)
		if id == "" || (kind == "infra" && !h.canViewInfra(r)) {
			next.ServeHTTP(w, r)
			return
		}
		sight := h.constructionSight(r)
		if !sight.Locked(id) {
			next.ServeHTTP(w, r)
			return
		}
		if kind == "asset" && sight.Broken {
			// Ohne Stand ist jede Kennung gesperrt – /a/ gilt aber auch IT-Geräten (die der Sperre
			// nicht folgen). Nur eine sicher erkannte andere Art läuft weiter.
			var isInfra bool
			err := h.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM infrastructure WHERE id = $1::uuid)`, id).Scan(&isInfra)
			if err == nil && !isInfra {
				next.ServeHTTP(w, r)
				return
			}
		}
		if exact && (r.Method == http.MethodGet || r.Method == http.MethodHead) && !sight.Broken {
			if root := sight.Root[id]; root != "" && root != id {
				prefix := "/infrastructure/"
				if kind == "asset" {
					prefix = "/a/"
				}
				http.Redirect(w, r, prefix+root, http.StatusFound)
				return
			}
			h.renderConstructionHint(w, r, id)
			return
		}
		gateDeny(w, r, msgConstructionLocked, msgConstructionLocked)
	})
}

// InfraConstructionData: Hinweisseite statt einer Anlage im Bau (Entwurf 4.5).
type InfraConstructionData struct {
	BaseData
	Name, Path, ProjectName, LeadName string
	ITCount, MeterCount               int
}

// renderConstructionHint zeigt die Hinweisseite für den obersten Knoten im Bau: Pfad, Hinweis,
// Ansprechperson, Projekt (nur mit Sicht darauf) und die Zahl der IT-Geräte und Messstellen im
// Teilbaum, die die Person nach ihren Fachrechten sieht – ohne Namen der Unteranlagen.
func (h *Handler) renderConstructionHint(w http.ResponseWriter, r *http.Request, rootID string) {
	ctx := r.Context()
	snap, err := h.constructionSnap(ctx)
	if err != nil {
		gateDeny(w, r, msgConstructionLocked, msgConstructionLocked)
		return
	}
	info, ok := snap.Infra[rootID]
	if !ok {
		gateDeny(w, r, msgConstructionLocked, msgConstructionLocked)
		return
	}
	var name string
	if err := h.db.QueryRow(ctx, `SELECT name FROM infrastructure WHERE id = $1::uuid`, rootID).Scan(&name); err != nil {
		componentLog("rechte").Error().Err(err).Msg("hinweisseite anlage im bau: anlage laden")
		gateDeny(w, r, msgConstructionLocked, msgConstructionLocked)
		return
	}
	data := InfraConstructionData{
		BaseData: h.baseData(r, "infrastructure", name, constructionNeutralName),
		Name:     name,
		Path:     h.infraPath(ctx, rootID),
	}
	if info.ProjectID != "" && h.canViewRec(r, "project", info.ProjectID) {
		data.ProjectName = snap.Name[info.ProjectID]
	}
	if lead := snap.Lead[info.ProjectID]; lead != "" {
		if err := h.db.QueryRow(ctx, `SELECT TRIM(COALESCE(first_name, '') || ' ' || COALESCE(last_name, '')) FROM users WHERE id = $1::uuid`, lead).Scan(&data.LeadName); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			componentLog("rechte").Error().Err(err).Msg("hinweisseite anlage im bau: ansprechperson nicht ladbar") // Seite ohne Ansprechperson
		}
	}
	data.ITCount, data.MeterCount = h.constructionHintCounts(r, rootID)
	if data.NewFrame && h.infra != nil { // Baum und Band wie auf jeder Anlagenseite; die gesperrte Anlage bleibt ohne Angaben
		h.attachInfraFrame(r, &data.BaseData, &infraFrame{Page: "detail", Locked: true}, h.infraTreeFor(r), rootID)
	}
	t, err := h.tmpl.Clone()
	if err == nil {
		t = bindLang(t, data.Lang)
		_, err = parsePages(t, "infra_construction.gohtml")
	}
	if err != nil {
		componentLog("web").Error().Err(err).Msg("hinweisseite anlage im bau: vorlage")
		http.Error(w, "Die Seite konnte nicht angezeigt werden.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	_ = t.ExecuteTemplate(w, frameTemplateName(data), data) // klassisch oder neuer Rahmen
}

// constructionHintCounts: IT-Geräte (nur mit it.view/it.edit) und Messstellen (nur mit
// energy.view) im Teilbaum, so gezählt wie die Listen „IT-Assets“ und „Messstellen“ sie der
// Person zeigen. Fehler zählen nichts (die Zeile entfällt dann).
func (h *Handler) constructionHintCounts(r *http.Request, rootID string) (itCount, meterCount int) {
	showIT, showMeters := h.canViewIT(r), h.energyCan(r, permEnergyView, "")
	if !showIT && !showMeters {
		return 0, 0
	}
	ctx := r.Context()
	sub := h.infraSubtreeIDs(ctx, rootID)
	count := func(q string, visible map[string]bool) int {
		rows, err := h.db.Query(ctx, q, sub)
		if err != nil {
			componentLog("rechte").Error().Err(err).Msg("hinweisseite anlage im bau: zählen")
			return 0
		}
		defer rows.Close()
		n := 0
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil && (visible == nil || visible[id]) {
				n++
			}
		}
		if rows.Err() != nil {
			return 0
		}
		return n
	}
	if showIT {
		itCount = count(`SELECT id::text FROM it_assets WHERE infrastructure_id = ANY($1::uuid[])`, h.itVisibleIDs(r))
	}
	if showMeters {
		meterCount = count(`SELECT id::text FROM energy_meters WHERE infrastructure_id = ANY($1::uuid[])`, h.scopeAllowedIDs(r, meterRef).allowSet())
	}
	return itCount, meterCount
}

// ── Schreibnetz ──

// constructionWriteFields: Felder, die in Formular oder JSON eine Anlage nennen. sf_infra_pick
// (Folien-Auswahl, wie infra_ids) und terminal_infrastructure_id (Anlage eines Terminal-Benutzers)
// ergänzen die Liste des Plans – TestConstructionWriteFieldsKnown hat sie gefunden. target_id
// nennt bei der Partner-Zuweisung (target=infra) und beim Kopieren unter /infrastructure eine
// Anlage; bei anderen Zielen ist es die Kennung eines anderen Datensatzes (Teil, IT-Gerät,
// Lagerort, „fault:<id>“), die nie die einer Anlage ist – darum ohne Bedingung geprüft.
//
// Aufgabe 6 (K2, Feldwächter TestConstructionWriteFieldsKnown und TestConstructionFieldFlowKnown):
// assign (Easy-Modus-Meldetext einer Anlage zuordnen, easy_texts.go) und asset_id (Störung aus der
// App, app_scan.go) nennen eine Anlage, ohne „infra“ im Namen. Andere Werte dieser Felder (Personen,
// Gruppen) sind nie die Kennung einer Anlage.
var constructionWriteFields = []string{"infrastructure_id", "infra", "infra_ids", "infraId", "station_infra_id", "infrastructure",
	"sf_infra_pick", "terminal_infrastructure_id", "target_id", "assign", "asset_id",
	"located_at", "part_of_add", "supplies_add",
	"add_infra"} // Standort und Zugehörigkeit (asset_links_web.go); Anlagen am Ersatzteil (asset_links_part.go)

// constructionWriteFieldsIgnore: Felder, die nach einer Anlage klingen (mit „infra“ im Namen oder
// nach constructionAnlageFieldRe im Wächter) bzw. in eine Prüfung an einer Anlage fließen, aber
// keine Anlage zuordnen (Grund).
var constructionWriteFieldsIgnore = map[string]string{"asset_base": "Adresse der Bild-Assets einer Eigenen Folie (Anzeige am Bildschirm), keine Anlage", "bg_asset": "Kennung eines Bildes im Dokumentmodell (Design-Arbeitsplatz), keine Anlage","default_infrastructure_id": "Vorgabe-Anlage eines Postfachs (E-Mail-Eingang, nur mailin.admin überall); der Vorgang aus der Mail entsteht erst später", "measure_infra_id": "Ausgabe am Prüfpunkt (vom Server abgeleitete Anlage des Messpunkts), wird nie eingelesen",
	"infra_name": "Text", "infrastructure_name": "Text", "infraPath": "Anzeige", "clear_infrastructure": "Ja/Nein",
	"located_at_from": "Standort beim Öffnen der Stammdaten – nur Vergleich, ob inzwischen geändert (saveAssetLinks), ordnet nichts zu",
	"gone_it_asset":   "Name eines gelöschten IT-Assets an einer Zeitbuchung (Anzeige), wird nie eingelesen",
	"station_id":      "Station beim Unterbrechen einer Wartung: nur Auswahl aus den Stationen des Auftrags (errPauseStation), ordnet nichts zu",
	"station":         "Name der Station in der Übergabe (Anzeige, im Bau neutral), wird nie eingelesen",
	"station_no":      "Nummer der Station im Rundgang (Anzeige)",
	"station_count":   "Zahl der Stationen im Rundgang (Anzeige)",
	"last_infra":      "letzter Einsatzort im Merker eines Werkzeugs (core/tooling), kein Eingabefeld",
	"part_of_shown":   "Kennungen von Verknüpfungen (Gehört zu), keine Anlage",
	"part_of_keep":    "Kennungen von Verknüpfungen (Gehört zu), keine Anlage",
	"part_of_add_pos": "Text (Position)",
	"supplies_shown":  "Kennungen von Verknüpfungen (Versorgt), keine Anlage",
	"supplies_keep":   "Kennungen von Verknüpfungen (Versorgt), keine Anlage",
	"parent_from":     "Übergeordnetes beim Öffnen der Stammdaten – nur Vergleich, ob inzwischen verschoben (infraMasterParent), ordnet nichts zu",
	"from":            "Übergeordnetes, das das Skript beim Ziehen gesehen hat – nur Vergleich (409 bei Abweichung), ordnet nichts zu",
	"children":        "Ja/Nein (Kopieren mit Unteranlagen)",
	"text":            "Text (nOK-Beschreibung aus der Schnellübersicht)",
	"name":            "Text (Name der neuen Anlage)",
	"anlage":          "Anlagenname in Antworten von Copilot und KI-Zugang (Ausgabe, keine Eingabe)",
	"anlage_gefunden": "Ja/Nein in einer Antwort des KI-Zugangs (Ausgabe)",
	"asset":           "Platz einer neuen Anlage im KI-Vorschlag (Zahl; Übernehmen prüft je Anlage hasPermRec, mcp_syncmap.go – Werkzeug-Argumente B2, K1)",
	"parent_new":      "Platz einer neuen übergeordneten Anlage im KI-Vorschlag (Zahl)",
	"asset_path":      "Anzeige (Pfad im Copilot-Vorschlag)",
	"it_asset_id":     "IT-Gerät (constructionExempt: sichtbar mit Fachrecht), keine Anlage",
	"plant":           "Anlagenname in einer Antwort des Terminals (Ausgabe)",
	"plant_stopped":   "Ja/Nein („Anlage steht“)",
	"same_asset":      "Ja/Nein (Copilot: gleiche Anlage)",
	"station_name":    "Text (Name der Station in einem Wartungsplan, Ausgabe)",
}

// constructionGuardMaxBody: so viel eines Körpers liest das Schreibnetz (urlencoded, JSON und
// kleine multipart-Körper) – so viel wie der großzügigste eigene Handler ohne multipart annimmt
// (Inventur, stock_stocktake.go: 4 MiB; TestConstructionGuardReadsOwnLimits). Größere
// urlencoded- oder JSON-Körper an eigene Wege lehnt es ab, wenn es für die Person etwas zu
// sperren gibt (ein Handler ohne Grenze läse sie sonst ungeprüft); größere multipart-Körper
// (Dateien) prüft der Handler selbst (constructionGuardForm). Durchgereichte Dienste prüft das
// Netz nicht (constructionProxyPrefixes).
const constructionGuardMaxBody = 4 << 20

const msgConstructionBodyTooLarge = "Kein Zugriff: Die Anfrage ist zu groß für die Prüfung der Anlagen im Bau."

// msgConstructionTooDeep: JSON tiefer verschachtelt als constructionJSONMaxDepth (N3).
const msgConstructionTooDeep = "Kein Zugriff: Die Anfrage ist zu tief verschachtelt für die Prüfung der Anlagen im Bau."

// constructionProxyPrefixes: durchgereichte Dienste (n8n samt Webhooks, pgAdmin, Grafana,
// VS Code). Sie kennen keine Anlagenfelder des PDH – das Schreibnetz lässt sie unberührt.
// TestConstructionProxyPrefixesComplete gleicht die Liste mit den Proxy-Wegen in main.go und
// handler.go ab.
var constructionProxyPrefixes = []string{"/n8n", "/pgadmin", "/grafana", "/code"}

// constructionProxyPath: gehört der Weg zu einem durchgereichten Dienst?
func constructionProxyPath(path string) bool {
	for _, p := range constructionProxyPrefixes {
		if path == p || strings.HasPrefix(path, p+"/") {
			return true
		}
	}
	return false
}

// constructionKeepRoute: Wege ausgenommener oder sichtbar bleibender Datensätze (IT-Geräte,
// Messstellen, KVP …), die beim Speichern ihre Anlage mitschicken. Ein gesperrter Wert ist dort
// erlaubt, wenn er gleich einer gespeicherten Anlage des Datensatzes ist (Speichern ohne
// Anlagenwechsel; Query darf mehrere Zeilen liefern, z. B. die Stationen eines Rundgangs); ein
// Wechsel auf eine gesperrte Anlage nicht. Die Kennung des Datensatzes kommt aus derselben Quelle wie im
// Handler: aus dem Pfad oder – mit IDField – nur aus dem obersten Objekt des JSON-Körpers (nie aus
// Abfrage-Teil oder Formular); mehrere Schlüssel dafür (auch in anderer Schreibweise) gelten als
// unbestimmt und sperren.
type constructionKeepRoute struct {
	Path           *regexp.Regexp
	IDField, Query string
}

var constructionKeep = []constructionKeepRoute{
	{regexp.MustCompile(`^(/api/v1)?/it/` + uuidRe + `(/edit-web)?$`), "", "SELECT infrastructure_id::text FROM it_assets WHERE id = $1::uuid"},
	{regexp.MustCompile(`^/energy/meters/save-web$`), "id", "SELECT infrastructure_id::text FROM energy_meters WHERE id = $1::uuid"},
	// KVP-Vorschläge bleiben vorerst sichtbar und bearbeitbar (Frage an den Anwender offen)
	{regexp.MustCompile(`^/kvp/` + uuidRe + `$`), "", "SELECT infrastructure_id::text FROM kvp_ideas WHERE id = $1::uuid"},
	// Stammdaten: Ersatzteil, Benutzer (Terminal-Anlage), Projekt (ausgenommen)
	{regexp.MustCompile(`^/inventory/` + uuidRe + `/master$`), "", "SELECT infrastructure_id::text FROM spare_parts WHERE id = $1::uuid"},
	{regexp.MustCompile(`^/users/` + uuidRe + `/master$`), "", "SELECT terminal_infrastructure_id::text FROM users WHERE id = $1::uuid"},
	{regexp.MustCompile(`^/projects/` + uuidRe + `/infrastructure$`), "", "SELECT infrastructure_id::text FROM projects WHERE id = $1::uuid"},
	// Wartungsplan (Editor, PUT): eigener Vergleich nach Stelle, constructionPlanDenied
}

// constructionPlanPathRe: Plan-Editor (PUT /api/v1/maintenance/plans/{id}). Bereich und Stationen
// werden nach Stelle verglichen (W1 der Nachprüfung 2 von Aufgabe 6): ein gesperrter Bereich nur,
// wenn er genau der gespeicherte Bereich ist; eine Station an einer gesperrten Anlage nur, wenn genau
// dieses Paar aus Vorlage und Anlage an diesem Plan gespeichert ist. Neu zuordnen, umhängen, den Plan
// in den Bau verlegen und eine Kennung aus einem anderen Plan gehen nicht.
var constructionPlanPathRe = regexp.MustCompile(`^/api/v1/maintenance/plans/` + uuidRe + `$`)

// constructionPlanBody: die Felder des Plan-Editors mit Anlage – gelesen wie im Handler
// (maintenance.PlanInput, json.NewDecoder(…).Decode: gleiche Namen, gleiche Zuordnung).
type constructionPlanBody struct {
	InfrastructureID string `json:"infrastructure_id"`
	Checklists       []struct {
		TemplateID       string `json:"template_id"`
		InfrastructureID string `json:"infrastructure_id"`
	} `json:"checklists"`
}

// constructionPlanDenied: Entscheidung für den Plan-Editor. Jede gesperrte Anlage des Körpers muss an
// einer erlaubten Stelle stehen; steht sie woanders (anderes Feld), ist der Körper nicht lesbar oder
// der gespeicherte Plan nicht ladbar: gesperrt.
func (h *Handler) constructionPlanDenied(ctx context.Context, planID string, sight constructionSight, in constructionInput) bool {
	var locked []string
	for _, id := range in.ids {
		if sight.Locked(id) {
			locked = append(locked, id)
		}
	}
	if len(locked) == 0 {
		return false
	}
	var body constructionPlanBody
	if planID == "" || in.raw == nil || json.NewDecoder(bytes.NewReader(in.raw)).Decode(&body) != nil {
		return true
	}
	var area string
	pairs := map[string]bool{}
	err := h.db.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text, '') FROM maintenance_plans WHERE id = $1::uuid`, planID).Scan(&area)
	if err == nil {
		var rows pgx.Rows
		if rows, err = h.db.Query(ctx, `SELECT template_id::text, COALESCE(infrastructure_id::text, '') FROM maintenance_plan_checklists WHERE plan_id = $1::uuid`, planID); err == nil {
			for rows.Next() {
				var tpl, infra string
				if err = rows.Scan(&tpl, &infra); err != nil {
					break
				}
				pairs[constructionUUID(tpl)+":"+constructionUUID(infra)] = true
			}
			rows.Close()
			if err == nil {
				err = rows.Err()
			}
		}
	}
	if err != nil {
		componentLog("rechte").Error().Err(err).Msg("anlage im bau: gespeicherten wartungsplan laden")
		return true
	}
	placed := map[string]bool{}
	if a := constructionUUID(body.InfrastructureID); a != "" {
		placed[a] = true
		if sight.Locked(a) && a != constructionUUID(area) {
			return true // Plan in den Bau verlegen
		}
	}
	for _, c := range body.Checklists {
		st := constructionUUID(c.InfrastructureID)
		if st == "" {
			continue
		}
		placed[st] = true
		if sight.Locked(st) && !pairs[constructionUUID(c.TemplateID)+":"+st] {
			return true // neue oder umgehängte Station im Bau
		}
	}
	for _, id := range locked {
		if !placed[id] {
			return true // gesperrte Anlage in einem anderen Feld
		}
	}
	return false
}

// constructionKeepFor: Keep-Weg und Kennung aus dem Pfad ("" = aus IDField bzw. neu).
func constructionKeepFor(path string) (*constructionKeepRoute, string) {
	for i := range constructionKeep {
		k := &constructionKeep[i]
		m := k.Path.FindStringSubmatch(path)
		if m == nil {
			continue
		}
		for _, s := range m[1:] {
			if id := constructionUUID(s); id != "" {
				return k, id
			}
		}
		return k, ""
	}
	return nil, ""
}

// constructionKeepDecide: ist der gesendete Wert erlaubt? Nicht gesperrt: ja. Gesperrt: nur, wenn
// er gleich der gespeicherten Anlage ist und die sicher geladen wurde.
func constructionKeepDecide(locked bool, sent, stored string, loadErr error) bool {
	if !locked {
		return true
	}
	if loadErr != nil {
		return false
	}
	s := constructionUUID(sent)
	return s != "" && s == constructionUUID(stored)
}

// constructionUUID: Kennung in Normalform (klein, mit Bindestrichen) aus jeder Schreibweise,
// die PostgreSQL als uuid annimmt (Großbuchstaben, Klammern, ohne oder mit anderen Bindestrichen,
// urn:uuid:); "" für alles andere.
func constructionUUID(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "urn:uuid:")
	if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
		s = s[1 : len(s)-1]
	}
	s = strings.ReplaceAll(s, "-", "")
	if len(s) != 32 {
		return ""
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return ""
		}
	}
	return s[0:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:]
}

// constructionParentFields: Übergeordnetes beim Anlegen, Sammelanlegen und Bearbeiten (parent_id)
// und beim Ziehen (parent, tree_move.go) – nur auf den Wegen der Infrastruktur eine Anlage (beim
// Lager ein Lagerort; im KI-Vorschlag mcp_syncmap.go ist „parent“ die Nummer des Fremdsystems,
// Werkzeug-Argumente B2, K1).
var constructionParentFields = []string{"parent_id", "parent"}

// constructionFieldsFor: geprüfte Felder eines Wegs (constructionParentFields nur bei der Infrastruktur).
func constructionFieldsFor(path string) []string {
	if constructionParentPathRe.MatchString(path) {
		return append(append([]string{}, constructionWriteFields...), constructionParentFields...)
	}
	return constructionWriteFields
}

// constructionInput: Anlagen-Kennungen aus den geprüften Feldern (Normalform, ohne Doppelte) und
// die Kennung des Datensatzes aus dem Feld eines Keep-Wegs (recAmbiguous: mehrere Schlüssel dafür).
type constructionInput struct {
	tooDeep      bool   // JSON tiefer verschachtelt als constructionJSONMaxDepth: nicht lesbar
	raw          []byte // gelesener JSON-Körper (für den Vergleich nach Stelle, constructionPlanDenied)
	ids          []string
	recID        string
	recAmbiguous bool
	seen         map[string]bool
}

func (in *constructionInput) add(raw string) {
	for _, part := range strings.FieldsFunc(raw, func(c rune) bool { return c == ',' || c == ';' || c == ' ' || c == '\t' || c == '\n' || c == '\r' }) {
		if id := constructionUUID(part); id != "" && !in.seen[id] {
			if in.seen == nil {
				in.seen = map[string]bool{}
			}
			in.seen[id] = true
			in.ids = append(in.ids, id)
		}
	}
}

// fromValues: Felder aus Formular-Werten (Name genau wie im Handler). Die Kennung eines Keep-Wegs
// kommt nie aus Formular oder Abfrage-Teil (siehe constructionKeepRoute).
func (in *constructionInput) fromValues(v url.Values, fields []string) {
	for _, f := range fields {
		for _, s := range v[f] {
			in.add(s)
		}
	}
}

// fromJSON: Felder der obersten Ebene und der Objekte in einer Liste der obersten Ebene; die
// Kennung eines Keep-Wegs (idField) nur aus dem obersten Objekt. Gelesen wird wie in den
// Handlern (json.NewDecoder(…).Decode): der erste Wert, Folgendes zählt nicht. encoding/json
// ordnet Schlüssel ohne Rücksicht auf Groß-/Kleinschreibung zu (bytes.EqualFold) – hier ebenso.
func (in *constructionInput) fromJSON(raw []byte, fields []string, idField string) {
	in.raw = raw
	var v any
	if json.NewDecoder(bytes.NewReader(raw)).Decode(&v) != nil {
		return
	}
	// Anlagenfelder werden in jeder Tiefe gelesen (A1, Prüfung von Aufgabe 6: Rundgang-Stationen in
	// checklists[].infrastructure_id), die Kennung des Datensatzes nur auf oberster Ebene.
	var object func(o map[string]any, top bool, depth int)
	var nested func(val any, depth int)
	nested = func(val any, depth int) {
		if depth > constructionJSONMaxDepth {
			in.tooDeep = true
			return
		}
		switch x := val.(type) {
		case map[string]any:
			object(x, false, depth+1)
		case []any:
			for _, e := range x {
				nested(e, depth+1)
			}
		}
	}
	object = func(o map[string]any, top bool, depth int) {
		if top && idField != "" {
			n := 0
			for k, val := range o {
				if strings.EqualFold(k, idField) {
					n++
					s, _ := val.(string)
					in.recID = constructionUUID(s)
				}
			}
			if n > 1 { // "id" und "ID": encoding/json nimmt den letzten im Text – nicht nachzubilden
				in.recID, in.recAmbiguous = "", true
			}
		}
		for k, val := range o {
			for _, f := range fields {
				if !strings.EqualFold(k, f) {
					continue
				}
				switch x := val.(type) {
				case string:
					in.add(x)
				case []any:
					for _, e := range x {
						if s, ok := e.(string); ok {
							in.add(s)
						} else if o, ok := e.(map[string]any); ok && strings.EqualFold(f, "assignees") {
							// Zuständige auch als [{"id":…}] (assignees.IDs); Schlüssel wie encoding/json ohne Groß/Klein
							for k, v := range o {
								if s, ok := v.(string); ok && strings.EqualFold(k, "id") {
									in.add(s)
								}
							}
						}
					}
				}
			}
			nested(val, depth)
		}
	}
	switch x := v.(type) {
	case map[string]any:
		object(x, true, 0)
	case []any:
		nested(x, 0)
	}
}

// constructionJSONMaxDepth: so tief liest das Schreibnetz verschachteltes JSON. Tiefer verschachtelte
// Körper (kein Formular des PDH schickt so etwas) gelten als nicht lesbar und werden mit eigenem Satz
// abgelehnt, sobald es für die Person etwas zu sperren gibt (constructionInput.tooDeep,
// msgConstructionTooDeep). Bekannte Grenze (N4): Ein Objekt als Wert eines Anlagenfelds
// ({"infrastructure":{"id":"…"}}) liest das Netz nicht als Anlage – nur Text und Listen von Text;
// kein Handler nimmt diese Form heute an.
const constructionJSONMaxDepth = 32

// constructionRequestValues liest die geprüften Felder aus Abfrage-Teil und Körper (urlencoded,
// JSON – auch ohne passenden Content-Type, wie die JSON-Handler – und multipart bis
// constructionGuardMaxBody); der Körper bleibt danach unverändert lesbar. ok = false: Der Körper
// ist zu groß (nicht multipart) oder nicht lesbar.
func constructionRequestValues(r *http.Request, fields []string, idField string) (constructionInput, bool) {
	var in constructionInput
	in.fromValues(r.URL.Query(), fields)
	if r.Body == nil || r.Body == http.NoBody {
		return in, true
	}
	ct, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	br := bufio.NewReaderSize(r.Body, 4096)
	orig := r.Body
	if ct == "multipart/form-data" {
		// Dateien liest das Netz nicht: Nur ein Körper bis zur Grenze wird gelesen. Beginnt er wie
		// JSON (ein JSON-Handler liest ihn trotz des Kopfs), gilt die Grenze wie für JSON.
		head, _ := br.Peek(512)
		looksJSON := len(bytes.TrimLeft(head, " \t\r\n")) > 0 && strings.ContainsRune("{[", rune(bytes.TrimLeft(head, " \t\r\n")[0]))
		raw, err := io.ReadAll(io.LimitReader(br, constructionGuardMaxBody+1))
		r.Body = constructionBody{io.MultiReader(bytes.NewReader(raw), br), orig}
		if err != nil {
			return in, false
		}
		if len(raw) > constructionGuardMaxBody {
			return in, !looksJSON
		}
		if looksJSON {
			in.fromJSON(raw, fields, idField)
			return in, !in.tooDeep
		}
		if b := params["boundary"]; b != "" {
			mr := multipart.NewReader(bytes.NewReader(raw), b)
			for {
				p, err := mr.NextPart()
				if err != nil {
					break
				}
				if p.FileName() == "" {
					val, _ := io.ReadAll(io.LimitReader(p, constructionGuardMaxBody))
					in.fromValues(url.Values{p.FormName(): {string(val)}}, fields)
				}
				_ = p.Close()
			}
		}
		return in, true
	}
	raw, err := io.ReadAll(io.LimitReader(br, constructionGuardMaxBody+1))
	r.Body = constructionBody{io.MultiReader(bytes.NewReader(raw), br), orig}
	if err != nil || len(raw) > constructionGuardMaxBody {
		return in, false
	}
	if ct == "application/x-www-form-urlencoded" {
		if v, err := url.ParseQuery(string(raw)); err == nil || len(v) > 0 {
			in.fromValues(v, fields)
		}
	}
	in.fromJSON(raw, fields, idField)
	return in, !in.tooDeep
}

// constructionBody: wiederhergestellter Körper; Close schließt den ursprünglichen.
type constructionBody struct {
	io.Reader
	orig io.ReadCloser
}

func (b constructionBody) Close() error { return b.orig.Close() }

// constructionSightRequest: Sicht der Person einer Anfrage. Im Wurzel-Router (vor der Anmeldung
// der Route) wird sie wie im PermissionGate bestimmt; ist keine Person bestimmbar, ist alles im Bau
// gesperrt.
func (h *Handler) constructionSightRequest(r *http.Request) constructionSight {
	ctx := r.Context()
	if u := getUser(r); u != nil && u.ID != "" {
		return h.terminalRequestSight(r, u)
	}
	uid, _ := h.requestCredentials(r)
	if uid == "" || h.users == nil {
		return h.constructionSightFor(ctx, "", "")
	}
	u, err := h.loadPerson(ctx, uid)
	if err != nil || u == nil {
		return h.constructionSightFor(ctx, "", "")
	}
	return h.terminalRequestSight(r, u)
}

// constructionValuesDenied: nennt die Anfrage eine für die Person gesperrte Anlage, die nicht nach
// constructionKeep erlaubt ist? Ladefehler sperren.
func (h *Handler) constructionValuesDenied(ctx context.Context, path string, sight constructionSight, in constructionInput) bool {
	if m := constructionPlanPathRe.FindStringSubmatch(path); m != nil {
		return h.constructionPlanDenied(ctx, constructionUUID(m[1]), sight, in)
	}
	keep, recID := constructionKeepFor(path)
	if keep != nil && recID == "" && !in.recAmbiguous {
		recID = in.recID
	}
	loaded, stored, loadErr := false, map[string]bool{}, error(nil)
	for _, id := range in.ids {
		if !sight.Locked(id) {
			continue
		}
		if keep == nil || recID == "" {
			return true
		}
		if !loaded {
			loaded = true
			if stored, loadErr = constructionKeepStored(ctx, h.db, keep.Query, recID); loadErr != nil {
				componentLog("rechte").Error().Err(loadErr).Msg("anlage im bau: gespeicherte anlage laden")
			}
		}
		match := ""
		if stored[constructionUUID(id)] {
			match = id
		}
		if !constructionKeepDecide(true, id, match, loadErr) {
			return true
		}
	}
	return false
}

// constructionKeepStored: gespeicherte Anlagen eines Datensatzes (Normalform, leere ausgelassen).
func constructionKeepStored(ctx context.Context, db *pgxpool.Pool, query, recID string) (map[string]bool, error) {
	out := map[string]bool{}
	rows, err := db.Query(ctx, query, recID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var s *string
		if err := rows.Scan(&s); err != nil {
			return map[string]bool{}, err
		}
		if s != nil {
			if id := constructionUUID(*s); id != "" {
				out[id] = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		return map[string]bool{}, err
	}
	return out, nil
}

// ConstructionWriteGuard: Schreibnetz im Wurzel-Router (nach dem PermissionGate). Nur schreibende
// Anfragen und nur, wenn es für die Person etwas zu sperren gibt: Nennt ein Anlagenfeld eine für
// sie gesperrte Anlage, 403.
func (h *Handler) ConstructionWriteGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next := next // je Anfrage: unten kommt die Zuweisungs-Prüfung davor
		if !isWriteMethod(r.Method) || constructionProxyPath(r.URL.Path) {
			next.ServeHTTP(w, r) // nur Schreiben; durchgereichte Dienste kennen keine Anlagen des PDH
			return
		}
		if h.adminHomeBodyGuard(w, r) { // Anlage im Inhalt außerhalb der Stammabteilung eines Administrators
			return
		}
		// Formulare der App: Bilder sind größer als die Prüfgrenze, und hier ist die Person noch nicht angemeldet (die
		// Signatur prüft erst die Route). Die Handler prüfen die Bau-Sperre des Bezugs selbst mit der Person (app_forms.go).
		if strings.HasPrefix(r.URL.Path, appFormsWritePath) {
			next.ServeHTTP(w, r)
			return
		}
		// Rückfallstand (Degraded) zählt nicht als „keine“: die Zuweisungs-Prüfung fragt dann die Datenbank
		if snap, err := h.constructionSnap(r.Context()); err == nil && !snap.Degraded && len(snap.Infra) == 0 {
			next.ServeHTTP(w, r) // keine Anlage im Bau
			return
		}
		next = h.constructionAssignNext(next) // Zuweisen an Nicht-Mitglieder (construction_assign.go)
		keep, _ := constructionKeepFor(r.URL.Path)
		idField := ""
		if keep != nil {
			idField = keep.IDField
		}
		in, ok := constructionRequestValues(r, constructionFieldsFor(r.URL.Path), idField)
		if ok && len(in.ids) == 0 {
			next.ServeHTTP(w, r)
			return
		}
		sight := h.constructionSightRequest(r)
		if !sight.Active() {
			next.ServeHTTP(w, r)
			return
		}
		if sight.Broken { // K4: der Betrieb soll den Grund finden
			componentLog("rechte").Warn().Str("pfad", r.URL.Path).Msg("anlage im bau: stand nicht ladbar – schreibzugriff mit anlagenfeld abgelehnt")
		}
		if !ok {
			msg := msgConstructionBodyTooLarge
			if in.tooDeep {
				msg = msgConstructionTooDeep
			}
			gateDeny(w, r, msg, msg)
			return
		}
		if h.constructionValuesDenied(r.Context(), r.URL.Path, sight, in) {
			gateDeny(w, r, msgConstructionLocked, msgConstructionLocked)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// errConstructionLocked: Ergebnis von constructionGuardForm (Text für die Anzeige).
var errConstructionLocked = errors.New(msgConstructionLocked)

// constructionGuardForm: dieselbe Prüfung im Handler nach ParseMultipartForm (das Schreibnetz
// liest große multipart-Körper nicht). Antwort bei einem Fehler: gateDeny mit msgConstructionLocked.
func (h *Handler) constructionGuardForm(r *http.Request) error {
	if r.Form == nil {
		return nil
	}
	var in constructionInput
	in.fromValues(r.Form, constructionFieldsFor(r.URL.Path))
	if len(in.ids) == 0 {
		return nil
	}
	sight := h.constructionSightRequest(r)
	if !sight.Active() {
		return nil
	}
	if h.constructionValuesDenied(r.Context(), r.URL.Path, sight, in) {
		return errConstructionLocked
	}
	return nil
}

// constructionAPIDenied: Schnittstelle (Pfad ohne /api/v1) – die Anlage selbst, ihre Anhänge und das
// Löschen eines Anhangs einer Anlage, lesend und schreibend. Ohne gültiges Token antwortet die
// Anmeldung der Route selbst; jeder Fehler sperrt.
func (h *Handler) constructionAPIDenied(r *http.Request, path string) bool {
	infraID, attID := "", ""
	if m := constructionAPIInfraRe.FindStringSubmatch(path); m != nil {
		infraID = strings.ToLower(m[1])
	} else if r.Method == http.MethodDelete {
		if m := archiveAttachmentRe.FindStringSubmatch(path); m != nil {
			attID = strings.ToLower(m[1])
		}
	}
	if infraID == "" && attID == "" {
		return false
	}
	sight, valid := h.constructionAPISight(r)
	if !valid || !sight.Active() {
		return false
	}
	if attID != "" {
		var refType, refID string
		err := h.db.QueryRow(r.Context(), `SELECT ref_type, ref_id::text FROM attachments WHERE id = $1::uuid`, attID).Scan(&refType, &refID)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return false // unbekannt: das Modul antwortet selbst
		case err != nil:
			componentLog("rechte").Error().Err(err).Msg("anlage im bau: anhang laden")
			return true
		case refType != "infrastructure":
			return false
		}
		infraID = refID
	}
	return sight.Locked(strings.ToLower(infraID))
}

// constructionAPISight: Sicht der Person einer Anfrage an die Schnittstelle, Token gelesen wie in
// middleware.Auth. valid = false: kein gültiges Token (dann antwortet die Anmeldung der Route
// selbst). Ist keine Person bestimmbar, ist alles im Bau gesperrt.
func (h *Handler) constructionAPISight(r *http.Request) (constructionSight, bool) {
	uid, valid := h.apiTokenUser(r)
	if !valid {
		return constructionSight{}, false
	}
	if uid != "" && h.users != nil {
		if u, err := h.loadPerson(r.Context(), uid); err == nil && u != nil {
			return h.constructionSightFor(r.Context(), u.ID, string(u.Role)), true
		}
	}
	return h.constructionSightFor(r.Context(), "", ""), true
}

// constructionNamesAPIRe: Antworten der Schnittstelle (Pfad ohne /api/v1), die Stationen eines
// Rundgangs beim Namen nennen können – das ganze Wartungsmodul (Pläne, Aufträge samt Schritten,
// Checklisten eines Auftrags …), nicht einzelne Wege: Ein neuer Weg, der Schritte zurückgibt (W1 der
// Prüfung von Aufgabe 7: POST tasks/{id}/checklists), ist so von selbst erfasst. Das Modul liefert nur
// JSON (keine Dateien); ersetzt wird nur in Paaren aus Kennung und Name (constructionNamePairs). Das
// Wartungsmodul kennt die Sicht nicht; die Namen werden an der Grenze ersetzt.
var constructionNamesAPIRe = regexp.MustCompile(`^/(?:maintenance|it|inventory|projects|time)(?:/.*)?$`)

// constructionNamesAPI: ersetzt in der Antwort den Namen jeder für die Person gesperrten Anlage im
// Bau (Station oder Bereich) durch „Anlage im Bau“; die Kennung bleibt (Zurückschicken unverändert,
// constructionPlanDenied). Gibt es für die Person nichts zu sperren, geht die Antwort unverändert durch.
func (h *Handler) constructionNamesAPI(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sight, valid := h.constructionAPISight(r)
		if !valid || !sight.Active() {
			next.ServeHTTP(w, r)
			return
		}
		rec := &bufferWriter{header: http.Header{}, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		body := rec.buf.Bytes()
		if rec.status < 300 {
			body = constructionNeutralJSON(body, sight, tr(h.requestLang(r), constructionNeutralName))
		}
		for k, v := range rec.header {
			w.Header()[k] = v
		}
		w.Header().Del("Content-Length")
		w.WriteHeader(rec.status)
		_, _ = w.Write(body)
	})
}

// constructionNamePairs: Kennung -> Name in den JSON-Objekten des Wartungsmoduls.
var constructionNamePairs = [][2]string{{"infrastructure_id", "infra_name"}, {"station_infra_id", "station_name"}}

// constructionNeutralJSON: in jedem Objekt (jede Tiefe) mit gesperrter Anlage den Namen neutral.
// Unverändert, wenn nichts zu ersetzen ist oder der Körper kein JSON ist; Zahlen bleiben genau.
func constructionNeutralJSON(body []byte, sight constructionSight, neutral string) []byte {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return body
	}
	changed := false
	var walk func(x any)
	walk = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			if id, _ := t["station_infra_id"].(string); id != "" && sight.Locked(constructionUUID(id)) {
				for _, k := range constructionStepKeys { // Werte einer Station im Bau
					if _, has := t[k]; has {
						if k == "value" || k == "checked_by" || k == "updated_by" {
							t[k] = ""
						} else {
							t[k] = nil
						}
						changed = true
					}
				}
			}
			for _, p := range constructionNamePairs {
				id, _ := t[p[0]].(string)
				if _, has := t[p[1]]; has && sight.Locked(constructionUUID(id)) {
					t[p[1]] = neutral
					changed = true
				}
			}
			for _, e := range t {
				walk(e)
			}
		case []any:
			for _, e := range t {
				walk(e)
			}
		}
	}
	walk(v)
	if !changed {
		return body
	}
	var buf bytes.Buffer
	if json.NewEncoder(&buf).Encode(v) != nil {
		return body
	}
	return buf.Bytes()
}
