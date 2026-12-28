package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/energie"
)

// Energiedaten – die Seite „Messstellen“: Zuweisungstabelle und globale
// Übersicht in einem. Jede Messstelle hat eine Anlage, eine Quelle (ein
// importierter Wert) oder eine Formel, Einheit, Art und Faktor. Bearbeitet
// wird direkt in der Tabelle (energy_meter_table.gohtml); gespeichert und
// geprüft wird in energie.Store.

var meterUUIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// energyCan: Recht für Messstellen (id "" = irgendwo vorhanden). Für eine
// bestimmte Messstelle zählt die Abteilung ihrer Anlage (hasPermRec).
func (h *Handler) energyCan(r *http.Request, perm, id string) bool {
	if h.hasPermHook != nil {
		return h.hasPermHook(r, perm)
	}
	if id == "" {
		return h.hasPerm(r, perm)
	}
	return h.hasPermRec(r, perm, meterRef, id)
}

// energyCanInfra: Recht für eine Messstelle an dieser Anlage (Abteilung der Anlage).
func (h *Handler) energyCanInfra(r *http.Request, perm, infraID string) bool {
	if h.hasPermHook != nil {
		return h.hasPermHook(r, perm)
	}
	return h.hasPermRec(r, perm, "infrastructure", infraID)
}

// energyDenied lehnt ab: Seiten leiten zur Startseite, Aktionen antworten 403.
func energyDenied(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.Header.Get("HX-Request") == "" {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	writeGlobalBoardError(w, http.StatusForbidden, "Dafür fehlt die Berechtigung.")
}

// energyBase: Seitenkopf; nur in Tests ohne Rechtedienst leer.
func (h *Handler) energyBase(r *http.Request) BaseData {
	if h.rbac == nil {
		var none BaseData
		return none
	}
	return h.baseData(r, "energy", "Messstellen", "Energiedaten")
}

// MeterRow ist eine Zeile der Tabelle.
type MeterRow struct {
	energie.Meter
	Calc                 bool // berechnet (Formel statt Quelle)
	KindText, FactorText string
	LastText, LastAtText string
	Stale                bool
	CanEdit, CanDelete   bool
	ThrText              string // „2 · 1 Alarm“ (Schwellwerte der Messstelle)
	ThrAlarms            int
	EditJSON             string // Vorbelegung des Bearbeiten-Formulars
	Recalculating        bool   // in einer laufenden Neurechnung (Fassungen)
	URL                  string // nur neuer Rahmen: diese Messstelle allein zeigen
}

// MeterFilterView: Filter so, wie das Formular sie wieder anzeigt.
type MeterFilterView struct {
	Infra, InfraLabel, Virtual, Export, Active string
	Unit, Kind, Conn, Q                        string
	Stale                                      bool
	Alarm                                      bool
	Locked                                     bool // Filter nach einer gesperrten Anlage im Bau: „Neu“ belegt die Anlage nicht vor
}

// MeterSourceOption: ein importierter Wert, der als Quelle gewählt werden kann.
type MeterSourceOption struct{ ID, Label string }

// MeterConnOption: eine Verbindung für den Filter.
type MeterConnOption struct{ ID, Name string }

// EnergyMetersData ist das Datenmodell der Seite.
type EnergyMetersData struct {
	BaseData
	Rows              []MeterRow
	Total             int
	CanCreate         bool
	Filter            MeterFilterView
	FilterOn          bool
	Units             []string
	Conns             []MeterConnOption
	Sources           []MeterSourceOption
	Sort              string
	Desc              bool
	SortURL, SortMark map[string]string
	Err               string
	// Nur neuer Rahmen (plant_tree.go): gewählte Messstelle und zurück zur Liste der Anlage
	Selected *MeterRow
	ListURL  string

	// Reiter „Einstellungen“ (energy_settings.go)
	Tab               string
	Set               energie.Settings
	SetCanEdit        bool
	SetChoices        []int
	SetNotice, SetErr string
}

// meterSortURL: Adresse der Seite mit Sortierung nach col (Klick auf die
// Spaltenüberschrift wechselt auf/ab); alle Filter bleiben erhalten.
func meterSortURL(q url.Values, col string) string {
	nq := url.Values{}
	for k, v := range q {
		nq[k] = v
	}
	f := meterFilterFromQuery(q)
	nq.Set("sort", col)
	if f.Sort == col && !f.Desc {
		nq.Set("dir", "desc")
	} else {
		nq.Del("dir")
	}
	return "/energy/meters?" + nq.Encode()
}

// meterNumber: Zahl mit Dezimalkomma, höchstens vier Nachkommastellen, ohne Nullen am Ende.
func meterNumber(v float64) string {
	s := strconv.FormatFloat(v, 'f', 4, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if s == "-0" {
		s = "0"
	}
	return strings.Replace(s, ".", ",", 1)
}

// newMeterRow bereitet eine Messstelle für die Tabelle auf (ohne Rechte).
func newMeterRow(m energie.Meter, now time.Time) MeterRow {
	row := MeterRow{Meter: m, Calc: m.Virtual(), KindText: meterKindLabel(m.Kind), FactorText: meterNumber(m.Factor)}
	if m.LastValue != nil {
		row.LastText = meterNumber(*m.LastValue)
		if m.Unit != "" {
			row.LastText += " " + m.Unit
		}
	}
	if m.LastAt != nil {
		row.LastAtText = m.LastAt.Local().Format("02.01.2006 15:04")
	}
	row.Stale = m.LastAt == nil || now.Sub(*m.LastAt) > energie.StaleAfter
	edit, _ := json.Marshal(map[string]any{
		"id": m.ID, "key": m.Key, "name": m.Name, "infrastructure_id": m.InfraID, "infra_label": m.InfraPath,
		"source_id": m.SourceID, "formula": m.Formula, "unit": m.Unit, "kind": m.Kind, "factor": m.Factor,
		"export": m.Export, "active": m.Active,
	})
	row.EditJSON = string(edit)
	return row
}

// EnergyMetersPage: GET /energy/meters.
func (h *Handler) EnergyMetersPage(w http.ResponseWriter, r *http.Request) {
	if !h.energyCan(r, permEnergyView, "") {
		energyDenied(w, r)
		return
	}
	st := h.energyStore()
	if st == nil {
		http.Error(w, "keine Datenbank", http.StatusServiceUnavailable)
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	f := meterFilterFromQuery(q)
	f.AllowedIDs = h.scopeAllowedIDs(r, meterRef).allowSet() // Messstellen: nur Abteilung (constructionExempt)

	d := EnergyMetersData{Sort: f.Sort, Desc: f.Desc, SortURL: map[string]string{}, SortMark: map[string]string{}}
	d.Set, _ = st.Settings(ctx) // bei Fehler gelten die Vorgaben
	d.SetCanEdit, d.SetChoices = h.energyCan(r, permEnergyAdmin, ""), energie.MinuteChoices
	d.SetNotice, d.SetErr = q.Get("notice"), q.Get("err")
	if q.Get("tab") == "settings" {
		d.Tab = "settings"
	}
	for _, col := range []string{"key", "name", "infra", "unit", "kind", "last"} {
		d.SortURL[col] = meterSortURL(q, col)
	}
	if f.Desc {
		d.SortMark[f.Sort] = "▼"
	} else {
		d.SortMark[f.Sort] = "▲"
	}
	d.Filter = MeterFilterView{Infra: f.InfraID, Unit: f.Unit, Kind: f.Kind, Conn: f.ConnectionID, Q: f.Query, Stale: f.Stale, Alarm: f.Alarm}
	for k, p := range map[string]*string{"virtual": &d.Filter.Virtual, "export": &d.Filter.Export, "active": &d.Filter.Active} {
		if v := q.Get(k); v == "0" || v == "1" {
			*p = v
		}
	}
	d.FilterOn = f.InfraID != "" || f.ConnectionID != "" || f.Unit != "" || f.Kind != "" || f.Query != "" || f.Stale || f.Alarm ||
		f.Virtual != nil || f.Export != nil || f.Active != nil
	// Anlagen im Bau (Festlegung 13): Anlage nur als „Pfad bis zum obersten Knoten – Im Bau“; ein
	// Filter nach einer gesperrten Anlage wirkt wie ein Filter nach dem obersten Knoten im Bau, damit
	// weder Anzeige noch Trefferzahl eine Unteranlage verraten (ohne Stand: keine Treffer).
	cs := h.constructionSight(r)
	infraLabel := h.constructionLabeler(r)
	if f.InfraID != "" && h.db != nil {
		_ = h.db.QueryRow(ctx, `SELECT name FROM infrastructure WHERE id = $1::uuid`, f.InfraID).Scan(&d.Filter.InfraLabel)
		if lid := constructionUUID(f.InfraID); cs.Locked(lid) {
			if root := cs.Root[lid]; root != "" && !cs.Broken {
				f.InfraID = root
			} else {
				f.AllowedIDs = map[string]bool{}
			}
			d.Filter.Infra = f.InfraID
			d.Filter.InfraLabel, _ = infraLabel(lid, "")
			d.Filter.Locked = true
		}
	}

	list, err := st.List(ctx, f)
	if err != nil {
		componentLog("energiedaten").Error().Err(err).Msg("messstellen laden")
		d.Err = "Die Messstellen konnten nicht geladen werden."
	}
	if d.Units, err = st.Units(ctx); err != nil {
		componentLog("energiedaten").Error().Err(err).Msg("einheiten laden")
	}
	// Quellen an einer gesperrten Anlage im Bau (Import-Zuordnungen bleiben gesperrt): nicht anbieten;
	// die schon gebundene Quelle einer Messstelle bleibt neutral wählbar (Speichern ohne Änderung).
	bound, lockedSrc := map[string]bool{}, map[string]bool{}
	for _, m := range list {
		if m.SourceID != "" {
			bound[strings.ToLower(m.SourceID)] = true
		}
	}
	if sources, err := h.availableExportSourcesAll(ctx); err != nil {
		componentLog("energiedaten").Error().Err(err).Msg("quellen laden")
	} else {
		seen := map[string]bool{}
		for _, s := range sources {
			if cs.Locked(constructionUUID(s.InfrastructureID)) {
				lockedSrc[strings.ToLower(s.ID)] = true
				if bound[strings.ToLower(s.ID)] {
					d.Sources = append(d.Sources, MeterSourceOption{ID: s.ID, Label: constructionSourceLabel})
				}
				continue
			}
			label := s.Name
			if s.ConnectionName != "" {
				label = s.ConnectionName + " · " + s.Name
			}
			if s.InfrastructureName != "" {
				infra, _ := infraLabel(s.InfrastructureID, s.InfrastructureName)
				label += " (" + infra + ")"
			}
			d.Sources = append(d.Sources, MeterSourceOption{ID: s.ID, Label: label})
			if s.ConnectionID != "" && !seen[s.ConnectionID] {
				seen[s.ConnectionID] = true
				d.Conns = append(d.Conns, MeterConnOption{ID: s.ConnectionID, Name: s.ConnectionName})
			}
		}
	}

	// Rechte je Anlage einmal prüfen: die Abteilung hängt an der Anlage.
	counts, err := st.ThresholdCounts(ctx)
	if err != nil {
		componentLog("energiedaten").Error().Err(err).Msg("schwellwerte zählen")
	}
	canEdit, canDel := map[string]bool{}, map[string]bool{}
	running, err := st.RunningRecalc(ctx)
	if err != nil {
		componentLog("energiedaten").Error().Err(err).Msg("laufende neurechnung laden")
	}
	now := time.Now()
	// Anlagen fremder Abteilungen wie im Anlagenbaum (plant_tree.go) nie beim Namen nennen
	shown := h.meterInfraShown(r)
	if shown != nil && d.Filter.Infra != "" && !d.Filter.Locked && shown[strings.ToLower(d.Filter.Infra)] == "" {
		d.Filter.InfraLabel = tr(h.requestLang(r), meterForeignInfra)
	}
	meterLabel := h.meterInfraLabeler(r, infraLabel, shown)
	// rowsOf: die Zeilen zu einer Liste – auch für den Baum (ohne Anlagenfilter).
	rowsOf := func(list []energie.Meter) (rows []MeterRow) {
		for _, m := range list {
			var locked bool
			srcLocked := lockedSrc[strings.ToLower(m.SourceID)]
			if srcLocked {
				m.SourceLabel = constructionSourceLabel
			}
			raw := m.InfraPath
			m.InfraPath, locked = meterLabel(m.InfraID, m.InfraPath)
			if (locked || srcLocked || m.InfraPath != raw) && !meterQueryMatches(m, f.Query) {
				continue // die Suche traf nur den verborgenen Pfad bzw. den Namen der gesperrten Quelle
			}
			row := newMeterRow(m, now)
			row.Stale = m.LastAt == nil || now.Sub(*m.LastAt) > d.Set.StaleAfter()
			if locked {
				// Anlage im Bau: das Recht an der Messstelle zählt (constructionExempt, Abteilung der Anlage)
				row.CanEdit, row.CanDelete = h.energyCan(r, permEnergyEdit, m.ID), h.energyCan(r, permEnergyAdmin, m.ID)
			} else {
				if _, ok := canEdit[m.InfraID]; !ok {
					canEdit[m.InfraID] = h.energyCanInfra(r, permEnergyEdit, m.InfraID)
					canDel[m.InfraID] = h.energyCanInfra(r, permEnergyAdmin, m.InfraID)
				}
				row.CanEdit, row.CanDelete = canEdit[m.InfraID], canDel[m.InfraID]
			}
			row.ThrText, row.ThrAlarms = thresholdCountText(counts[m.ID])
			row.Recalculating = running != nil && slicesContains(running.MeterKeys, m.Key)
			rows = append(rows, row)
		}
		return rows
	}
	d.Rows = rowsOf(list)
	d.Total = len(d.Rows)
	d.CanCreate = h.energyCan(r, permEnergyEdit, "")
	d.BaseData = h.energyBase(r)
	if d.NewFrame {
		treeRows := d.Rows
		var treeErr error
		if d.Err != "" {
			treeErr = errors.New(d.Err)
		}
		if f.InfraID != "" {
			all, aerr := st.List(ctx, meterRowsList(f))
			if aerr != nil {
				componentLog("energiedaten").Error().Err(aerr).Msg("messstellen für den baum laden")
				treeErr = aerr
			}
			treeRows = rowsOf(all)
		}
		if d.Tab != "settings" && h.faults != nil && h.faults.Copilot().CanUseTools() { // Copilot-Seitenleiste kennt die Seite (energy_copilot.go)
			d.CopilotConn, d.CopilotNoWeb = proposalEnergy, true
			if d.CanCreate {
				d.CopilotHint = tr(d.Lang, "Zum Beispiel: „Ab 1. Januar kommt Presse 4 in die Hallensumme.“ Der Copilot schlägt die neue Formel vor, übernehmen musst du sie selbst.")
			}
		}
		h.attachMeterFrame(r, &d, treeRows, treeErr)
	}
	h.render(w, "energy_meters", d)
}

const meterForeignInfra = "Anlage ohne Zugang"

// meterInfraLabeler: Anzeige der Anlage einer Messstelle – Anlage im Bau (locked) nur als oberster
// Knoten, Anlagen fremder Abteilungen (nicht in shown) nie beim Namen.
func (h *Handler) meterInfraLabeler(r *http.Request, construction func(id, path string) (string, bool), shown map[string]string) func(id, path string) (string, bool) {
	return func(id, path string) (label string, locked bool) {
		label, locked = construction(id, path)
		if locked || shown == nil || id == "" {
			return label, locked
		}
		if label = shown[id]; label == "" {
			label = tr(h.requestLang(r), meterForeignInfra)
		}
		return label, false
	}
}

// meterInfraShown: die Anlagenpfade, wie die Person sie in Liste und Filter lesen darf (nur
// Anlagen ihrer Abteilungen nach energy.view). nil = keine Einschränkung; fehlt eine Anlage in
// der Liste, wird sie nicht benannt. Fehler: keine Anlage sichtbar.
func (h *Handler) meterInfraShown(r *http.Request) map[string]string {
	if h.rbac == nil || h.db == nil {
		return nil
	}
	sight, err := h.stockScopeFor(r, permEnergyView)
	if err != nil {
		componentLog("energiedaten").Error().Err(err).Msg("abteilungen für die spalte anlage")
		sight = stockScope{}
	}
	if sight.All {
		return nil
	}
	_, paths, _ := h.infraPlacesFor(r.Context(), "energiedaten", sight, h.infraTreeFor(r))
	for id, p := range paths { // die Liste trennt Pfade mit „ / “
		paths[id] = strings.ReplaceAll(p, " › ", " / ")
	}
	return paths
}

// meterQueryMatches: trifft die Suche q die Messstelle ohne den Pfad ihrer Anlage (Schlüssel, Name,
// Einheit, Quelle oder die angezeigte Anlage)? Für Messstellen an einer gesperrten Anlage im Bau, deren
// Treffer sonst den verborgenen Pfad verriete.
func meterQueryMatches(m energie.Meter, q string) bool {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return true
	}
	for _, s := range []string{m.Key, m.Name, m.Unit, m.SourceLabel, m.InfraPath} {
		if strings.Contains(strings.ToLower(s), q) {
			return true
		}
	}
	return false
}

// constructionSourceLabel: Anzeige einer Quelle (Import-Zuordnung) an einer Anlage im Bau, die die
// Person nicht sieht – ohne Namen der Zuordnung und der Anlage.
const constructionSourceLabel = "Quelle an einer Anlage im Bau"

// meterSourceOK: darf die Messstelle meterID ("" = neu) die Quelle sourceID binden? Eine Quelle an
// einer für die Person gesperrten Anlage im Bau nur, wenn sie schon die gespeicherte Quelle dieser
// Messstelle ist (Speichern ohne Änderung). Eine unbekannte Quelle meldet der Speicher selbst.
func (h *Handler) meterSourceOK(r *http.Request, meterID, sourceID string) (bool, error) {
	if sourceID == "" || h.db == nil {
		return true, nil
	}
	cs := h.constructionSight(r)
	if !cs.Active() {
		return true, nil
	}
	var infra string
	err := h.db.QueryRow(r.Context(), `SELECT COALESCE(infrastructure_id::text, '') FROM import_mappings WHERE id = $1::uuid`, sourceID).Scan(&infra)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if !cs.Locked(constructionUUID(infra)) {
		return true, nil
	}
	if meterID == "" {
		return false, nil
	}
	var cur string
	err = h.db.QueryRow(r.Context(), `SELECT COALESCE(import_mapping_id::text, '') FROM energy_meters WHERE id = $1::uuid`, meterID).Scan(&cur)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return strings.EqualFold(cur, sourceID), nil
}

// energyMeterInfraOK: Recht an der gewählten Anlage. Bleibt eine Messstelle an ihrer gespeicherten
// Anlage im Bau, die die Person nicht sieht (Festlegung 15; das Schreibnetz hat den Wert schon gegen
// die gespeicherte Anlage geprüft), zählt das Recht an der Messstelle (energyCan, Aufrufer).
func (h *Handler) energyMeterInfraOK(r *http.Request, meterID, infraID string) bool {
	if h.energyCanInfra(r, permEnergyEdit, infraID) {
		return true
	}
	if meterID == "" || h.hasPermHook != nil || !h.constructionSight(r).Locked(constructionUUID(infraID)) {
		return false
	}
	st := h.energyStore()
	if st == nil {
		return false
	}
	cur, err := st.Get(r.Context(), meterID)
	return err == nil && constructionUUID(cur.InfraID) == constructionUUID(infraID)
}

// meterSaveInput: Eingabe von POST /energy/meters/save-web.
type meterSaveInput struct {
	ID       string `json:"id"`
	Key      string `json:"key"`
	Name     string `json:"name"`
	InfraID  string `json:"infrastructure_id"`
	SourceID string `json:"source_id"`
	Formula  string `json:"formula"`
	// FormulaOrig: Formel, wie das Formular sie beim Öffnen zeigte. Ist die
	// Formel unverändert, bleibt die jetzt geltende – auch wenn inzwischen eine
	// geplante Fassung gegriffen hat.
	FormulaOrig *string `json:"formula_orig"`
	Unit        string  `json:"unit"`
	Kind        string  `json:"kind"`
	Factor      float64 `json:"factor"`
	Export      bool    `json:"export"`
	Active      bool    `json:"active"`
}

func meterJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

// EnergyMeterSaveWeb: POST /energy/meters/save-web (JSON). Ohne id legt die
// Zeile eine Messstelle an (Recht an der gewählten Anlage), mit id ändert sie
// diese (Recht am Datensatz und an der gewählten Anlage).
func (h *Handler) EnergyMeterSaveWeb(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	var in meterSaveInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeGlobalBoardError(w, http.StatusBadRequest, "Ungültige Eingabe.")
		return
	}
	in.ID, in.Key, in.Name = strings.TrimSpace(in.ID), strings.TrimSpace(in.Key), strings.TrimSpace(in.Name)
	in.InfraID, in.SourceID = strings.TrimSpace(in.InfraID), strings.TrimSpace(in.SourceID)
	in.Formula, in.Unit = strings.TrimSpace(in.Formula), strings.TrimSpace(in.Unit)
	if !meterUUIDRe.MatchString(in.InfraID) {
		writeGlobalBoardError(w, http.StatusBadRequest, meterSaveMessage(energie.ErrNoInfra))
		return
	}
	if in.SourceID != "" && !meterUUIDRe.MatchString(in.SourceID) {
		writeGlobalBoardError(w, http.StatusBadRequest, "Die gewählte Quelle gibt es nicht.")
		return
	}
	if in.ID != "" && !meterUUIDRe.MatchString(in.ID) {
		writeGlobalBoardError(w, http.StatusNotFound, meterSaveMessage(energie.ErrNotFound))
		return
	}
	if !h.energyMeterInfraOK(r, in.ID, in.InfraID) || (in.ID != "" && !h.energyCan(r, permEnergyEdit, in.ID)) {
		energyDenied(w, r)
		return
	}
	if ok, err := h.meterSourceOK(r, in.ID, in.SourceID); err != nil {
		componentLog("energiedaten").Error().Err(err).Msg("quelle der messstelle prüfen")
		writeGlobalBoardError(w, http.StatusInternalServerError, "Die Quelle konnte nicht geprüft werden.")
		return
	} else if !ok {
		writeGlobalBoardError(w, http.StatusForbidden, msgConstructionLocked)
		return
	}
	if utf8.RuneCountInString(in.Name) > 150 {
		writeGlobalBoardError(w, http.StatusBadRequest, "Die Bezeichnung darf höchstens 150 Zeichen lang sein.")
		return
	}
	if utf8.RuneCountInString(in.Unit) > 20 {
		writeGlobalBoardError(w, http.StatusBadRequest, "Die Einheit darf höchstens 20 Zeichen lang sein.")
		return
	}
	st := h.energyStore()
	if st == nil {
		writeGlobalBoardError(w, http.StatusServiceUnavailable, "Keine Datenbank.")
		return
	}
	if in.ID != "" && in.Formula != "" && in.FormulaOrig != nil && in.Formula == strings.TrimSpace(*in.FormulaOrig) {
		// Formel nicht angefasst: die geltende behalten (Formular von vor einer Fassung).
		if cur, err := st.Get(r.Context(), in.ID); err == nil && cur.Formula != "" {
			in.Formula = cur.Formula
		}
	}
	m := &energie.Meter{ID: in.ID, Key: in.Key, Name: in.Name, InfraID: in.InfraID, SourceID: in.SourceID,
		Formula: in.Formula, Unit: in.Unit, Kind: in.Kind, Factor: in.Factor, Export: in.Export, Active: in.Active}
	created, err := st.Save(r.Context(), m, getUser(r).ID)
	if err != nil {
		writeGlobalBoardError(w, meterSaveStatus(err), meterSaveMessage(err))
		return
	}
	meterJSON(w, map[string]any{"status": "ok", "id": m.ID, "created": created})
}

// EnergyMeterDeleteWeb: POST /energy/meters/{id}/delete-web – nur Bereichsadministrator.
func (h *Handler) EnergyMeterDeleteWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !meterUUIDRe.MatchString(id) {
		writeGlobalBoardError(w, http.StatusNotFound, meterSaveMessage(energie.ErrNotFound))
		return
	}
	if !h.energyCan(r, permEnergyAdmin, id) {
		energyDenied(w, r)
		return
	}
	st := h.energyStore()
	if st == nil {
		writeGlobalBoardError(w, http.StatusServiceUnavailable, "Keine Datenbank.")
		return
	}
	if err := st.Delete(r.Context(), id); err != nil {
		writeGlobalBoardError(w, meterSaveStatus(err), meterSaveMessage(err))
		return
	}
	meterJSON(w, map[string]string{"status": "ok"})
}
