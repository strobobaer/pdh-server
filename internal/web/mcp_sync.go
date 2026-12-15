package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"pdh/internal/modules/extsync"
)

// KI-Zugang (MCP, 0.82.94) – Werkzeuge für den Abgleich mit Fremdsystemen
// (Entwurf docs/superpowers/specs/2026-11-30-mcp-abgleich-design.md).
//
// Lesend: sync_profiles, sync_profile, sync_template_list, sync_template_get.
// Schreibend (Schlüssel „lesen und schreiben“ + mcp.write, nie an einem scharfen
// oder angehaltenen Profil): sync_template_save, sync_profile_draft,
// sync_propose_maps, sync_test_dry, sync_test_write, sync_request_arm.
//
// Entscheidung 1 des Anwenders: Scharf schaltet immer ein Mensch im PDH. Kein
// Werkzeug hier ruft Store.Arm auf (Wächter TestMCPSyncNeverArms); die
// Freigabe-Anfrage benachrichtigt nur und nennt den Link zur Bestätigungsseite.
// Entscheidung 3: Trockenlauf und Schreibversuch darf das Werkzeug starten – hat
// eine betroffene Tabelle Auslöser, kommt nur die Liste und ein Link zurück.
// Fachrechte gelten immer: sync.view/sync.edit am Profil (Abteilung), Anlagen in
// den Zuordnungslisten nur mit „Infrastruktur bearbeiten“ in deren Abteilung.
// Werkzeuge, die die Fremddatenbank öffnen (sync_profile_draft, sync_propose_maps,
// sync_test_dry, sync_test_write, sync_request_arm), brauchen zusätzlich
// mcp.read_external (RateClass external; ohne das Recht unsichtbar, und Run prüft es
// noch einmal vor dem Öffnen der Verbindung, mcpSyncNeedExternal). Die lesenden
// Werkzeuge öffnen sie nie und blenden ohne das Recht Werte des Fremdsystems aus
// (Übersetzungen, Regelwerte, Nummern, Lese-Filter, Fehlertexte früherer Läufe).

const (
	mcpToolSyncRequestArm = "sync_request_arm"

	// mcpSyncDryEvery: höchstens ein Trockenlauf je Profil in dieser Zeit (er
	// liest die Fremdtabelle bis zur Zählgrenze).
	mcpSyncDryEvery = 5 * time.Minute
	// mcpSyncArmRepeat: so lange benachrichtigt eine wiederholte Freigabe-Anfrage
	// niemanden erneut.
	mcpSyncArmRepeat = time.Hour
	// mcpSyncPreviewMax: so viele Zeilen der Vorschau gehen höchstens zurück.
	mcpSyncPreviewMax = 10
)

func mcpSyncCanView(h *Handler, r *http.Request) bool { return h.syncCan(r, permSyncView, "") }
func mcpSyncCanEdit(h *Handler, r *http.Request) bool { return h.syncCan(r, permSyncEdit, "") }

var mcpSyncIDProp = map[string]any{"type": "string", "description": "Kennung des Abgleich-Profils (aus sync_profiles)"}

var mcpSyncSampleProp = map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"},
	"description": "Probewerte je PDH-Feld für hinausgehende Felder (z. B. {\"status\":\"resolved\"}); leer = aktuelle Werte der Meldung"}

var mcpSyncKeyProp = map[string]any{"type": "string",
	"description": "Schlüssel der Meldung im Format von sync_profile/probe (JSON-Liste, z. B. [\"17\"]); leer = die erste Meldung der Tabelle"}

// mcpSyncTemplateSchema: Format einer Vorlage (extsync.TemplatePayload).
var mcpSyncTemplateSchema = map[string]any{
	"type": "object",
	"description": "Profil ohne Kennungen. Tabellen und Spalten mit Namen; geprüft wird gegen die echte Tabelle der Verbindung. " +
		"Felder (field): title*, description, priority (Ticket) bzw. severity (Störmeldung), status, due_date, resolution, root_cause, reporter_name, " +
		"infrastructure_id, asset_part_id, category_id, closed_at (Beendet am: gesetzt = erledigt mit diesem Datum ohne Material- und Zeitbuchung, wieder leer = wieder geöffnet), " +
		"bei Störmeldungen zusätzlich downtime_reason_id, downtime_start, downtime_end. " +
		"Werte von priority/severity: low, medium, high, critical; status Ticket: open, in_progress, pending, resolved, closed; Störmeldung: detected, analyzing, in_progress, pending, resolved, closed.",
	"properties": map[string]any{
		"target_type": map[string]any{"type": "string", "enum": []any{"ticket", "fault"}},
		"source": map[string]any{"type": "object", "properties": map[string]any{
			"schema": map[string]any{"type": "string"}, "table": map[string]any{"type": "string"},
			"key_columns":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"change_kind":    map[string]any{"type": "string", "enum": []any{"none", "timestamp", "rowversion"}},
			"change_column":  map[string]any{"type": "string"},
			"created_column": map[string]any{"type": "string", "description": "Anlagedatum (ältere Meldungen kommen still herein)"},
		}, "required": []any{"table", "key_columns"}},
		"row_rule": map[string]any{"type": "object", "description": "Störungsregel: {\"any\":[{\"all\":[{\"col\":\"IstStoerung\",\"op\":\"true\"}]}]} – Gruppen mit UND, untereinander ODER; op: true, false, in, not_in (mit vals), empty, not_empty"},
		"lookups": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{
			"label": map[string]any{"type": "string"}, "column": map[string]any{"type": "string", "description": "Spalte der Quelle mit der Nummer"},
			"schema": map[string]any{"type": "string"}, "table": map[string]any{"type": "string"},
			"key_column": map[string]any{"type": "string"}, "text_column": map[string]any{"type": "string"}}}},
		"maps": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{
			"field":     map[string]any{"type": "string"},
			"column":    map[string]any{"type": "string", "description": "Spalte der Quelle oder \"nachschlag:<Spalte>\" für den Text einer Nachschlagetabelle"},
			"direction": map[string]any{"type": "string", "enum": []any{"herein", "hinaus", "beides"}},
			"fixed":     map[string]any{"type": "string", "description": "fester Wert (nur herein)"},
			"translate": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Fremdwert → PDH-Wert"}},
			"required": []any{"field"}}},
		"defaults": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
		"comment_table": map[string]any{"type": "object", "properties": map[string]any{
			"schema": map[string]any{"type": "string"}, "table": map[string]any{"type": "string"},
			"fk_column": map[string]any{"type": "string"}, "text_column": map[string]any{"type": "string"},
			"author_column": map[string]any{"type": "string"}, "time_column": map[string]any{"type": "string"},
			"resolving_column": map[string]any{"type": "string", "description": "Ja/Nein-Spalte „Lösung“: beim Beenden geht der Lösungstext mit ja hinaus, alle anderen Kommentare mit nein; leer = keine. Fehlt die Angabe, bleibt die gespeicherte."}}},
		"feedback": map[string]any{"type": "object", "description": "Schritt „Rückmeldung“: Wird ein verknüpfter Vorgang im PDH von einer Person erledigt, wird die Meldung im Fremdsystem beendet (eine Zeile über ihren Schlüssel); " +
			"wieder geöffnet = wieder offen. Fehlt die Angabe, bleibt die gespeicherte. Nur mit „Schreiben erlaubt“ an der Verbindung; sonst ausgeschaltet übernommen.",
			"properties": map[string]any{
				"close":       map[string]any{"type": "boolean", "description": "Beenden zurückmelden"},
				"done_column": map[string]any{"type": "string", "description": "Erledigt (Spalte der Quelle); leer = nicht schreiben"},
				"done_value":  map[string]any{"type": "string", "description": "Wert für erledigt (z. B. 1)"},
				"open_value":  map[string]any{"type": "string", "description": "Wert für offen beim Wiederöffnen (z. B. 0)"},
				"end_column":  map[string]any{"type": "string", "description": "Beendet am (Datums-/Zeitspalte); nur geschrieben, wenn dort leer"},
				"by_column":   map[string]any{"type": "string", "description": "Beendet von (Textspalte, Name der Person)"},
				"only":        map[string]any{"type": "object", "description": "„Nur wenn …“ auf Spalten der Quelle, Format wie row_rule; leer = immer"},
				"actions":     map[string]any{"type": "boolean", "description": "Maßnahmen als Kommentar übertragen (braucht comment_table)"}}},
		"comment_rules": map[string]any{"type": "array", "description": "Nur mit comment_table: je Regel target (comment, action = Maßnahme, cause = Ursache) und rule auf Spalten der Kommentartabelle wie row_rule; erste passende Regel gilt, sonst Kommentar",
			"items": map[string]any{"type": "object", "properties": map[string]any{
				"target": map[string]any{"type": "string", "enum": []any{"comment", "action", "cause"}},
				"rule":   map[string]any{"type": "object"}}, "required": []any{"target", "rule"}}},
		"map_entries": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{
			"kind":        map[string]any{"type": "string", "enum": []any{"asset", "asset_part", "category", "downtime_reason"}},
			"foreign_key": map[string]any{"type": "string"},
			"target":      map[string]any{"type": "string", "description": "Pfad der Anlage („Werk › Halle 1 › Presse 3“) bzw. Name der Kategorie oder des Grundes"}}}},
		"filter_sql":       map[string]any{"type": "string", "description": "Lese-Filter (WHERE-Bedingung, kein SELECT)"},
		"window_days":      map[string]any{"type": "integer"},
		"max_new":          map[string]any{"type": "integer"},
		"interval_minutes": map[string]any{"type": "integer"},
		"time_zone":        map[string]any{"type": "string"},
	},
	"required": []any{"target_type", "source"},
}

func init() {
	mcpRegister(mcpTool{Name: "sync_profiles", ReadOnly: true, Idempotent: true, Needs: mcpSyncCanView,
		Description: "Abgleich-Profile (Fremdsystem ↔ Tickets/Störmeldungen), die du sehen darfst: Zustand (entwurf, getestet, scharf, angehalten), Ziel, Verbindung, Tabelle, letzter Lauf, wartende Änderungen.",
		Run:         (*Handler).mcpSyncProfiles})
	mcpRegister(mcpTool{Name: "sync_profile", ReadOnly: true, Idempotent: true, Needs: mcpSyncCanView,
		Description: "Ein Abgleich-Profil im Detail: Quelle, Störungsregel, Nachschlagetabellen, Feldzuordnungen mit Richtung, Zuordnungslisten, Teststufen, letzte Läufe, Warteliste, was zum Scharfschalten fehlt.",
		Schema:      map[string]any{"type": "object", "properties": map[string]any{"id": mcpSyncIDProp}, "required": []any{"id"}},
		Run:         (*Handler).mcpSyncProfile})
	mcpRegister(mcpTool{Name: "sync_template_list", ReadOnly: true, Idempotent: true, Needs: mcpSyncCanView,
		Description: "Gespeicherte Abgleich-Vorlagen (übertragbar, ohne Kennungen), die du sehen darfst.",
		Run:         (*Handler).mcpSyncTemplateList})
	mcpRegister(mcpTool{Name: "sync_template_get", ReadOnly: true, Idempotent: true, Needs: mcpSyncCanView,
		Description: "Eine Abgleich-Vorlage samt Inhalt (Format wie bei sync_template_save).",
		Schema:      map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}, "required": []any{"id"}},
		Run:         (*Handler).mcpSyncTemplateGet})
	mcpRegister(mcpTool{Name: "sync_template_save", Write: true, Needs: mcpSyncCanEdit, AuditArgs: mcpSyncAuditArgs,
		Description: "Abgleich-Vorlage speichern: aus einem Profil (profile_id) oder aus Angaben (template). Mit template_id wird eine vorhandene Vorlage geändert (neue Fassung). Geprüft wird nur das Format; Tabellen und Spalten erst beim Anwenden (sync_profile_draft).",
		Schema: map[string]any{"type": "object", "properties": map[string]any{
			"name":          map[string]any{"type": "string", "description": "Name der Vorlage, z. B. Name des Fremdsystems"},
			"description":   map[string]any{"type": "string"},
			"department_id": map[string]any{"type": "string", "description": "Abteilung der Vorlage; leer = alle Abteilungen (nur mit Recht überall)"},
			"template_id":   map[string]any{"type": "string", "description": "vorhandene Vorlage ändern"},
			"profile_id":    map[string]any{"type": "string", "description": "Vorlage aus diesem Profil bilden"},
			"template":      mcpSyncTemplateSchema,
		}, "required": []any{"name"}},
		Run: (*Handler).mcpSyncTemplateSave})
	mcpRegister(mcpTool{Name: "sync_profile_draft", Write: true, RateClass: mcpRateExternal, Needs: mcpSyncCanEdit, AuditArgs: mcpSyncAuditArgs,
		Description: "Abgleich-Profil als Entwurf anlegen (ohne profile_id) oder ändern (nur Entwurf/getestet; danach wieder Entwurf) – aus einer Vorlage (template_id) oder aus Angaben (spec). Gleiche Prüfungen wie im PDH: Schlüssel eindeutig, Änderungsspalte, Filter, Störungsregel, Zuordnungen, Zurückschreiben nur mit „Schreiben erlaubt“. Schaltet nie scharf.",
		Schema: map[string]any{"type": "object", "properties": map[string]any{
			"profile_id":    map[string]any{"type": "string", "description": "vorhandenes Profil ändern; leer = neues Profil"},
			"connection_id": map[string]any{"type": "string", "description": "SQL-Server-Verbindung (Pflicht bei neuem Profil)"},
			"name":          map[string]any{"type": "string", "description": "Name des Profils (Pflicht bei neuem Profil)"},
			"department_id": map[string]any{"type": "string", "description": "Abteilung; leer = alle Abteilungen (nur mit Recht überall)"},
			"template_id":   map[string]any{"type": "string", "description": "gespeicherte Vorlage (sync_template_list)"},
			"spec":          mcpSyncTemplateSchema,
		}},
		Run: (*Handler).mcpSyncProfileDraft})
	mcpRegister(mcpTool{Name: "sync_propose_maps", Write: true, RateClass: mcpRateExternal, NoReplay: true, Idempotent: true, Needs: mcpSyncCanEdit,
		Description: "Vorschläge für ein Profil: Feldzuordnungen nach Spaltennamen und Ziele der Zuordnungslisten nach Namen (ohne Sprachmodell). Ohne apply wird nichts gespeichert. apply=true übernimmt die Vorschläge in ein Profil im Zustand Entwurf (vorhandene Zuordnungen bleiben, nur eindeutige Ziele).",
		Schema: map[string]any{"type": "object", "properties": map[string]any{"profile_id": mcpSyncIDProp,
			"apply": map[string]any{"type": "boolean", "description": "Vorschläge übernehmen (nur Entwurf)"}}, "required": []any{"profile_id"}},
		Run: (*Handler).mcpSyncProposeMaps})
	mcpRegister(mcpTool{Name: "sync_test_dry", Write: true, RateClass: mcpRateExternal, NoReplay: true, Needs: mcpSyncCanEdit,
		Description: "Stufe 1 – Trockenlauf: liest die Meldungen und zählt, was im PDH entstünde (neu, rückwirkend, geändert, Fehler); zeigt den Befehl, der hinausginge. Schreibt nirgends, hält nur das Ergebnis am Profil fest. Höchstens einmal je Profil in 5 Minuten.",
		Schema: map[string]any{"type": "object", "properties": map[string]any{"profile_id": mcpSyncIDProp, "key": mcpSyncKeyProp,
			"sample": mcpSyncSampleProp}, "required": []any{"profile_id"}},
		Run: (*Handler).mcpSyncTestDry})
	mcpRegister(mcpTool{Name: "sync_test_write", Write: true, RateClass: mcpRateExternal, NoReplay: true, Needs: mcpSyncCanEdit,
		Description: "Stufe 2 – Schreibversuch: schreibt die Probeänderung in einer Transaktion ins Fremdsystem und nimmt sie sofort zurück. Nur wenn das Profil hinausschreibt und die Verbindung „Schreiben erlaubt“ hat. Hat eine betroffene Tabelle Auslöser (Trigger), läuft nie etwas: du bekommst die Liste und einen Link – den Schreibversuch startet dann eine Person im PDH.",
		Schema: map[string]any{"type": "object", "properties": map[string]any{"profile_id": mcpSyncIDProp, "key": mcpSyncKeyProp,
			"sample": mcpSyncSampleProp}, "required": []any{"profile_id"}},
		Run: (*Handler).mcpSyncTestWrite})
	mcpRegister(mcpTool{Name: mcpToolSyncRequestArm, Write: true, RateClass: mcpRateExternal, Needs: mcpSyncCanEdit,
		Description: "Freigabe-Anfrage zum Scharfschalten: prüft, ob die Teststufen bestanden sind, rechnet aus, was der erste Lauf anlegen würde, und benachrichtigt die Personen mit dem Recht zum Scharfschalten. Schaltet NIE selbst scharf – das macht eine Person im PDH über den Link.",
		Schema:      map[string]any{"type": "object", "properties": map[string]any{"profile_id": mcpSyncIDProp}, "required": []any{"profile_id"}},
		Run:         (*Handler).mcpSyncRequestArm})
}

// ── Hilfen ───────────────────────────────────────────────────────────────

func mcpSyncJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func mcpSyncLink(id, tab string) string { return "/sync/" + id + "?tab=" + tab }

// errMCPSyncProfile: Profil fehlt oder die Person darf es nicht (gleicher Text,
// damit nichts über fremde Profile verraten wird).
var errMCPSyncProfile = errors.New("Profil nicht gefunden oder keine Berechtigung")

// mcpSyncLoad lädt ein Profil mit Recht perm (Abteilung des Profils).
func (h *Handler) mcpSyncLoad(r *http.Request, id, perm string) (*extsync.Profile, error) {
	if !bareUUIDRe.MatchString(id) || h.db == nil {
		return nil, errMCPSyncProfile
	}
	if !h.syncCan(r, perm, id) {
		return nil, errMCPSyncProfile
	}
	p, err := h.syncStore().GetProfile(r.Context(), id)
	if err != nil {
		if errors.Is(err, extsync.ErrNotFound) {
			return nil, errMCPSyncProfile
		}
		return nil, errors.New("Profil konnte nicht geladen werden")
	}
	// Das Recht gilt für die Abteilung, die jetzt im geladenen Profil steht (das
	// Speichern prüft unter Zeilensperre, dass es dort noch liegt – ExpectDept).
	if !h.syncCanDept(r, perm, mcpSyncDeptOf(p)) {
		return nil, errMCPSyncProfile
	}
	return p, nil
}

// mcpSyncDeptOf: Abteilung eines Profils ("" = keine).
func mcpSyncDeptOf(p *extsync.Profile) string {
	if p == nil || p.DepartmentID == nil {
		return ""
	}
	return *p.DepartmentID
}

// mcpSyncChangeable: schreibende Werkzeuge ändern und testen nie ein scharfes
// oder angehaltenes Profil.
func mcpSyncChangeable(p *extsync.Profile) error {
	switch p.State {
	case extsync.StateArmed:
		return errors.New("Profil ist scharf – der KI-Zugang ändert und testet keine laufenden Profile. Für Änderungen ein neues Profil anlegen oder im PDH anhalten und dort bearbeiten")
	case extsync.StateHalted:
		return errors.New("Profil ist angehalten – der KI-Zugang ändert und testet es nicht. Bitte im PDH bearbeiten oder ein neues Profil anlegen")
	}
	return nil
}

// errMCPSyncExternal: Werkzeug öffnet die Fremddatenbank, das Recht fehlt.
var errMCPSyncExternal = errors.New("Dieses Werkzeug liest die Fremddatenbank – dafür braucht es das Recht „KI-Zugang: Fremddatenbanken lesen“ (mcp.read_external)")

// mcpSyncNeedExternal: vor jedem Öffnen der Fremddatenbank (zusätzlich zur
// Sichtbarkeit über RateClass external).
func (h *Handler) mcpSyncNeedExternal(r *http.Request) error {
	if !h.hasPerm(r, permMCPReadExternal) {
		return errMCPSyncExternal
	}
	return nil
}

// mcpSyncConn: Zugangsdaten der Verbindung zum Schwärzen (nil = nichts zu schwärzen).
func (h *Handler) mcpSyncConn(ctx context.Context, connID string) *mcpDBConn {
	if connID == "" || h.db == nil && h.syncForeignHook == nil && h.syncReaderHook == nil {
		return nil
	}
	return &mcpDBConn{ID: connID, Cfg: h.syncConnConfig(ctx, connID)}
}

// mcpSyncRedact: Texte über eine Verbindung ohne deren Zugangsdaten.
func (h *Handler) mcpSyncRedact(ctx context.Context, connID, s string) string {
	return h.mcpSyncConn(ctx, connID).redact(s)
}

// mcpSyncOut: Ergebnis als JSON, ohne Zugangsdaten der Verbindung; Fehler ebenso.
// Geschwärzt wird vor der Kodierung an jedem Text (mcpDBJSON) – die Kodierung
// maskiert Zeichen, ein Zugangswert stünde danach nicht mehr wörtlich im Text –
// und danach noch einmal am fertigen Text.
func (h *Handler) mcpSyncOut(ctx context.Context, connID string, v any, err error) (string, error) {
	c := h.mcpSyncConn(ctx, connID)
	if err != nil {
		return "", errors.New(c.redact(err.Error()))
	}
	return mcpDBJSON(c, v)
}

// mcpSyncRunText: Ergebnis eines früheren Laufs für die KI. Ohne „Fremddatenbanken
// lesen“ nur Zahlen und feste Hinweise – ein abgebrochener Lauf trägt sonst die
// Meldung der Datenbank (sie kann Werte der Meldungen enthalten).
func mcpSyncRunText(run extsync.Run, external bool) string {
	text, _ := syncRunSummary(run)
	if external || run.SkippedReason == "" {
		return text
	}
	switch reason := run.SkippedReason; {
	case reason == extsync.SkippedBusy, reason == extsync.SkippedNoConn,
		strings.HasPrefix(reason, extsync.SkippedOverload), strings.HasPrefix(reason, "Zu viele neue Meldungen"):
		return text
	}
	return "Lauf abgebrochen – Fehlertext ausgeblendet (Recht „KI-Zugang: Fremddatenbanken lesen“ fehlt)"
}

// mcpSyncAuditArgs: Vorlagen und Angaben stehen nur zusammengefasst im Protokoll
// (Übersetzungen, Regelwerte und Nummern sind Daten des Fremdsystems).
func mcpSyncAuditArgs(args json.RawMessage) json.RawMessage {
	var in map[string]any
	if err := json.Unmarshal(args, &in); err != nil || in == nil {
		return mcpAuditArgsDefault(args)
	}
	// Die Zusammenfassung (Tabelle und Anzahlen) kommt erst nach der allgemeinen
	// Bereinigung dazu – die zeigt Texte sonst nur als Art und Länge.
	summary := map[string]string{}
	for _, k := range []string{"template", "spec"} {
		raw, ok := in[k]
		if !ok {
			continue
		}
		delete(in, k)
		b, _ := json.Marshal(raw)
		var t extsync.TemplatePayload
		if json.Unmarshal(b, &t) == nil {
			// Schema und Tabelle kommen ungeprüft von der KI: nur Art und Länge, nie im
			// Klartext (sie könnten Zellwerte sein – Codex Runde 5).
			table := mcpSyncAuditIdent(t.Source.Table)
			if t.Source.Schema != "" {
				table = mcpSyncAuditIdent(t.Source.Schema) + "." + table
			}
			summary[k] = mcpSyncAuditSummary(fmt.Sprintf("(Vorlage: %s, %d Zuordnungen, %d Nachschlagetabellen, %d Listeneinträge)",
				table, len(t.Maps), len(t.Lookups), len(t.MapEntries)))
		} else {
			summary[k] = "…"
		}
	}
	b, _ := json.Marshal(in)
	clean := mcpAuditArgsDefault(b)
	if len(summary) == 0 {
		return clean
	}
	var out map[string]any
	if json.Unmarshal(clean, &out) != nil || out == nil {
		out = map[string]any{}
	}
	for k, v := range summary {
		out[k] = v
	}
	if b, err := json.Marshal(out); err == nil {
		return b
	}
	return clean
}

// mcpSyncAuditIdent: nur Art und Länge des Bezeichners.
func mcpSyncAuditIdent(s string) string {
	if s == "" {
		return ""
	}
	return fmt.Sprintf("(Text, %d Zeichen)", utf8.RuneCountInString(s))
}

// mcpSyncAuditSummaryRe: Zeichen, aus denen eine Zusammenfassung fürs Protokoll bestehen
// darf (Bezeichner, Zahlen und die festen Wörter).
var mcpSyncAuditSummaryRe = regexp.MustCompile(`^[A-Za-z0-9_ .\[\]():,äöüÄÖÜß]{1,400}$`)

// mcpSyncAuditSummary: letzte Bereinigung der Zusammenfassung – passt sie nicht in die
// Erlaubnisliste, steht nur „…“ im Protokoll.
func mcpSyncAuditSummary(s string) string {
	if mcpSyncAuditSummaryRe.MatchString(s) {
		return s
	}
	return "…"
}

func mcpSyncTime(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Local().Format("02.01.2006 15:04")
}

func (h *Handler) syncDeptNames(ctx context.Context) map[string]string {
	out := map[string]string{}
	if h.db == nil {
		return out
	}
	for _, o := range h.syncMapQuery(ctx, `SELECT id::text, name FROM departments`) {
		out[o.Value] = o.Label
	}
	return out
}

func mcpSyncSample(a mcpArgs, target string) map[string]string {
	out := map[string]string{}
	obj := a.Obj("sample")
	if obj == nil {
		return out
	}
	for _, f := range extsync.Fields(target) {
		if v := obj.Str(f.Key); v != "" {
			out[f.Key] = v
		}
	}
	return out
}

// mcpSyncPickKey: gewählte Meldung prüfen oder die erste der Tabelle nehmen.
func (h *Handler) mcpSyncPickKey(ctx context.Context, p *extsync.Profile, key string) (string, error) {
	maps, err := h.syncStore().ListMaps(ctx, p.ID)
	if err != nil {
		return "", errors.New("Zuordnungen konnten nicht geladen werden")
	}
	f, d, _, _, closeFn, err := h.syncOpenForeign(ctx, p.ConnectionID)
	defer closeFn()
	if err != nil {
		return "", err
	}
	rows, err := syncProbeOptions(ctx, f, d, p, maps)
	if err != nil {
		return "", err
	}
	if key == "" {
		if len(rows) == 0 {
			return "", errors.New("Die Tabelle hat (mit Filter und Zeitfenster) keine Meldung für den Test")
		}
		return rows[0].Key, nil
	}
	if !syncHasProbeKey(rows, key) {
		return "", errors.New("Diese Meldung steht nicht zur Auswahl – leer lassen nimmt die erste Meldung der Tabelle")
	}
	return key, nil
}

// ── Lesend ───────────────────────────────────────────────────────────────

type mcpSyncProfileRow struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	State       string `json:"state"`
	StateLabel  string `json:"state_label"`
	StateNote   string `json:"state_note,omitempty"`
	Target      string `json:"target"`
	PerRow      bool   `json:"target_per_row,omitempty"`
	Connection  string `json:"connection"`
	Department  string `json:"department,omitempty"`
	Table       string `json:"table,omitempty"`
	LastRun     string `json:"last_run,omitempty"`
	LastResult  string `json:"last_result,omitempty"`
	OpenOutbox  int    `json:"open_outbox,omitempty"`
	ArmRequests int    `json:"arm_requests,omitempty"`
	Link        string `json:"link"`
}

func (h *Handler) mcpSyncProfiles(r *http.Request, _ json.RawMessage) (string, error) {
	ctx := r.Context()
	store := h.syncStore()
	if store == nil {
		return "[]", nil
	}
	profiles, err := store.ListProfiles(ctx)
	if err != nil {
		return "", errors.New("Profile konnten nicht geladen werden")
	}
	conns := h.syncConnOptions(ctx)
	depts := h.syncDeptNames(ctx)
	external := h.hasPerm(r, permMCPReadExternal)
	out := []mcpSyncProfileRow{}
	for _, p := range profiles {
		if !h.syncCan(r, permSyncView, p.ID) {
			continue
		}
		row := mcpSyncProfileRow{ID: p.ID, Name: p.Name, State: p.State, StateNote: p.StateNote, Target: p.TargetType,
			PerRow: p.PerRowTarget(), Connection: syncOptionLabel(conns, p.ConnectionID), Table: syncTableKey(p.SourceSchema, p.SourceTable),
			Link: "/sync/" + p.ID}
		row.StateLabel, _ = syncStateLabel(p.State)
		if p.DepartmentID != nil {
			row.Department = depts[*p.DepartmentID]
		}
		row.OpenOutbox, _ = store.OpenOutboxCount(ctx, p.ID)
		if runs, err := store.ListRuns(ctx, p.ID, 1); err == nil && len(runs) > 0 {
			at := runs[0].StartedAt
			if runs[0].FinishedAt != nil {
				at = *runs[0].FinishedAt
			}
			row.LastRun = at.Local().Format("02.01.2006 15:04")
			row.LastResult = mcpSyncRunText(runs[0], external)
		}
		pp := p
		row.ArmRequests = len(h.syncArmRequests(ctx, &pp))
		out = append(out, row)
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return mcpSyncJSON(out)
}

type mcpSyncMapOut struct {
	Field     string            `json:"field"`
	Label     string            `json:"label"`
	Column    string            `json:"column,omitempty"`
	Direction string            `json:"direction"`
	Fixed     string            `json:"fixed,omitempty"`
	Translate map[string]string `json:"translate,omitempty"`
	// TranslateHidden: so viele Übersetzungen gibt es, ausgeblendet ohne mcp.read_external.
	TranslateHidden int `json:"translate_hidden,omitempty"`
}

// mcpSyncHiddenNote: Hinweis, wenn Werte des Fremdsystems ausgeblendet sind.
const mcpSyncHiddenNote = "Werte aus dem Fremdsystem (Übersetzungen, Werte der Störungsregel, Nummern der Zuordnungslisten, Lese-Filter, Fehlertexte früherer Läufe) sind ausgeblendet – dafür braucht es das Recht „Fremddatenbanken lesen“ (mcp.read_external)."

// mcpSyncHiddenRowsNote: Hinweis, wenn Werte der Meldungen ausgeblendet sind.
const mcpSyncHiddenRowsNote = "Werte der Meldungen (Beispielzeilen, Schlüssel, Fehlertexte) nur mit dem Recht „KI-Zugang: Fremddatenbanken lesen“ – ohne das Recht nur die Zahlen."

// mcpSyncPutKey: Schlüssel der Test-Meldung in die Antwort. Hat das Werkzeug ihn
// selbst aus der Fremdtabelle gewählt, ist er ein Wert des Fremdsystems – ohne
// „Fremddatenbanken lesen“ steht nur, dass einer gewählt wurde.
func mcpSyncPutKey(out map[string]any, key string, given, external bool) {
	if key == "" {
		return
	}
	if given || external {
		out["key"] = key
		return
	}
	out["key_auto"] = true
}

// mcpSyncHideRule: Störungsregel ohne die Werte bei „eins von“/„keins von“ (Daten des
// Fremdsystems); statt der Werte steht ihre Anzahl. hidden = Zahl der Werte.
func mcpSyncHideRule(rule extsync.RowRule) (out extsync.RowRule, hidden int) {
	for _, g := range rule.Any {
		ng := extsync.RuleGroup{}
		for _, c := range g.All {
			if len(c.Values) > 0 {
				hidden += len(c.Values)
				c.Values = []string{fmt.Sprintf("(%d Werte ausgeblendet)", len(c.Values))}
			}
			ng.All = append(ng.All, c)
		}
		out.Any = append(out.Any, ng)
	}
	return out, hidden
}

// mcpSyncHidePayload: Inhalt einer Vorlage ohne Werte des Fremdsystems – Übersetzungen
// als Anzahl, Regelwerte als Anzahl, Zuordnungslisten nur gezählt je Art, Lese-Filter
// nur als „vorhanden“ (filter_sql_set). hidden = Zahl der ausgeblendeten Werte.
func mcpSyncHidePayload(p extsync.TemplatePayload) (out map[string]any, hidden int) {
	cp := p
	cp.Maps = nil
	transHidden := map[string]int{}
	for _, m := range p.Maps {
		if len(m.Translate) > 0 {
			hidden += len(m.Translate)
			transHidden[m.Field] = len(m.Translate)
			m.Translate = nil
		}
		cp.Maps = append(cp.Maps, m)
	}
	if p.RowRule != nil {
		r, n := mcpSyncHideRule(*p.RowRule)
		hidden += n
		cp.RowRule = &r
	}
	if len(p.RowRules) > 0 {
		cp.RowRules = make([]extsync.TargetRule, 0, len(p.RowRules))
		for _, tr := range p.RowRules {
			r, n := mcpSyncHideRule(tr.Rule)
			hidden += n
			cp.RowRules = append(cp.RowRules, extsync.TargetRule{Kind: tr.Kind, Rule: r})
		}
	}
	if len(p.CommentRules) > 0 {
		cp.CommentRules = make([]extsync.CommentRule, 0, len(p.CommentRules))
		for _, cr := range p.CommentRules {
			r, n := mcpSyncHideRule(cr.Rule)
			hidden += n
			cp.CommentRules = append(cp.CommentRules, extsync.CommentRule{Target: cr.Target, Rule: r})
		}
	}
	if p.Feedback != nil {
		fb := p.Feedback.Copy()
		var n int
		fb.Only, n = mcpSyncHideRule(fb.Only)
		hidden += n
		cp.Feedback = fb
	}
	entryCounts := map[string]int{}
	for _, e := range p.MapEntries {
		entryCounts[e.Kind]++
	}
	hidden += len(p.MapEntries)
	cp.MapEntries = nil
	// Der Lese-Filter nennt Vergleichswerte des Fremdsystems: nur, dass es ihn gibt.
	filterSet := strings.TrimSpace(p.FilterSQL) != ""
	if filterSet {
		hidden++
	}
	cp.FilterSQL = ""
	b, err := json.Marshal(cp)
	out = map[string]any{}
	if err == nil {
		_ = json.Unmarshal(b, &out)
	}
	if len(transHidden) > 0 {
		out["translate_hidden"] = transHidden
	}
	if len(entryCounts) > 0 {
		out["map_entries_hidden"] = entryCounts
	}
	if filterSet {
		out["filter_sql_set"] = true
	}
	return out, hidden
}

func (h *Handler) mcpSyncProfile(r *http.Request, args json.RawMessage) (string, error) {
	a, err := mcpParseArgs(args)
	if err != nil {
		return "", err
	}
	ctx := r.Context()
	p, err := h.mcpSyncLoad(r, a.Str("id"), permSyncView)
	if err != nil {
		return "", err
	}
	store := h.syncStore()
	maps, _ := store.ListMaps(ctx, p.ID)
	lookups, _ := store.Lookups(ctx, p.ID)
	cfg := h.syncConnConfig(ctx, p.ConnectionID)
	allowWrite := syncAllowWrite(cfg)
	labels := map[string]string{}
	for _, f := range extsync.CheckFields(p) {
		labels[f.Key] = f.Label
	}
	out := map[string]any{
		"id": p.ID, "name": p.Name, "state": p.State, "target_type": p.TargetType,
		"connection_id": p.ConnectionID, "connection": syncOptionLabel(h.syncConnOptions(ctx), p.ConnectionID),
		"source": map[string]any{"schema": p.SourceSchema, "table": p.SourceTable, "key_columns": p.KeyColumns,
			"change_kind": p.ChangeKind, "change_column": p.ChangeColumn, "created_column": p.CreatedColumn},
		"window_days": p.WindowDays, "max_new": p.MaxNew, "interval_minutes": p.IntervalMinutes,
		"time_zone": p.TimeZone, "defaults": p.Defaults,
		"tests": map[string]any{"dry_passed_at": mcpSyncTime(p.TestDryAt), "write_passed_at": mcpSyncTime(p.TestWriteAt),
			"needs_write_test": extsync.NeedsWriteTest(maps, p), "connection_allows_write": allowWrite},
		"ever_armed": p.NotifyFrom != nil,
		"link":       "/sync/" + p.ID,
	}
	out["state_label"], _ = syncStateLabel(p.State)
	if p.StateNote != "" {
		out["state_note"] = p.StateNote
	}
	if p.DepartmentID != nil {
		out["department_id"] = *p.DepartmentID
		out["department"] = h.syncDeptNames(ctx)[*p.DepartmentID]
	}
	external := h.hasPerm(r, permMCPReadExternal)
	hidden := 0
	// Der Lese-Filter nennt Vergleichswerte des Fremdsystems: ohne das Recht nur, dass es ihn gibt.
	if external {
		out["filter_sql"] = p.FilterSQL
	} else if strings.TrimSpace(p.FilterSQL) != "" {
		out["filter_sql_set"] = true
		hidden++
	}
	if rules, def := p.EffectiveRules(); def != "" {
		// Regel-Liste je Zielart: je Regel Art und Text; die Werte bei „eins von“ nur mit mcp.read_external.
		name := syncRuleNamer(lookups)
		rows := []map[string]any{}
		for _, tr := range rules {
			rule := tr.Rule
			if !external {
				var n int
				rule, n = mcpSyncHideRule(rule)
				hidden += n
			}
			rows = append(rows, map[string]any{"kind": tr.Kind, "kind_label": extsync.TargetKindLabel(tr.Kind),
				"text": rule.Condition(name), "rule": rule})
		}
		out["row_rules"] = rows
		out["row_default"] = def
		out["row_default_label"] = extsync.TargetKindLabel(def)
	}
	if len(lookups) > 0 {
		var ls []map[string]any
		for _, l := range lookups {
			ls = append(ls, map[string]any{"label": l.Label, "column": l.ForeignColumn, "table": syncTableKey(l.Schema, l.Table),
				"key_column": l.KeyColumn, "text_column": l.TextColumn, "virtual_column": l.FieldKey()})
		}
		out["lookups"] = ls
	}
	ms := []mcpSyncMapOut{}
	for _, m := range maps {
		mo := mcpSyncMapOut{Field: m.PDHField, Label: labels[m.PDHField], Column: m.ForeignColumn, Direction: m.Direction, Translate: m.Translate}
		if m.FixedValue != nil {
			mo.Fixed = *m.FixedValue
		}
		if !external && len(mo.Translate) > 0 {
			mo.TranslateHidden = len(mo.Translate)
			hidden += mo.TranslateHidden
			mo.Translate = nil
		}
		ms = append(ms, mo)
	}
	out["maps"] = ms
	var missing []string
	for _, f := range extsync.MissingRequired(p, maps) {
		missing = append(missing, f.Label)
	}
	out["missing_required"] = missing
	if ct := p.CommentTable; ct != nil {
		out["comment_table"] = map[string]any{"table": syncTableKey(ct.Schema, ct.Table), "fk_column": ct.FKColumn,
			"text_column": ct.TextColumn, "author_column": ct.AuthorColumn, "time_column": ct.TimeColumn,
			"resolving_column": ct.ResolvingColumn, "read_only": ct.ReadOnly}
		// Kommentar-Regeln: Ziel und Text; die Werte bei „eins von“ nur mit mcp.read_external.
		var crs []map[string]any
		for _, cr := range p.CommentRules {
			rule := cr.Rule
			if !external {
				var n int
				rule, n = mcpSyncHideRule(rule)
				hidden += n
			}
			crs = append(crs, map[string]any{"target": cr.Target, "target_label": extsync.CommentTargetLabel(cr.Target),
				"text": rule.Condition(func(c string) string { return c }), "rule": rule})
		}
		if len(crs) > 0 {
			out["comment_rules"] = crs
		}
	}
	// Rückmeldung (0.82.109): Angaben des Schritts; Werte bei „eins von“ nur mit mcp.read_external.
	if fb := p.Feedback; fb != nil {
		only := fb.Only
		if !external {
			var n int
			only, n = mcpSyncHideRule(only)
			hidden += n
		}
		fo := map[string]any{"close": fb.Close, "done_column": fb.DoneColumn, "done_value": fb.DoneValue, "open_value": fb.OpenValue,
			"end_column": fb.EndColumn, "by_column": fb.ByColumn, "only": only,
			"only_text": only.Condition(func(c string) string { return c }), "actions": fb.Actions, "active": fb.Active()}
		if p.FeedbackFrom != nil {
			fo["active_since"] = mcpSyncTime(p.FeedbackFrom)
		}
		out["feedback"] = fo
	} else {
		out["feedback"] = map[string]any{"active": false, "note": "Schritt „Rückmeldung“ nie gespeichert – nichts geht ins Fremdsystem zurück."}
	}
	if entries, err := store.ListMapEntries(ctx, p.ID, ""); err == nil {
		counts := map[string]map[string]int{}
		for _, e := range entries {
			if counts[e.Kind] == nil {
				counts[e.Kind] = map[string]int{"mapped": 0, "unmapped": 0}
			}
			if e.Mapped() {
				counts[e.Kind]["mapped"]++
			} else {
				counts[e.Kind]["unmapped"]++
			}
		}
		out["map_entries"] = counts
	}
	if runs, err := store.ListRuns(ctx, p.ID, 5); err == nil {
		var rs []map[string]any
		for i, row := range syncRunRows(p.TargetType, runs) {
			entry := map[string]any{"when": row.When, "direction": row.Direction, "summary": mcpSyncRunText(runs[i], external), "bad": row.Bad}
			// Fehlertexte früherer Läufe nennen Werte der Meldungen: ohne das Recht nur gezählt.
			if external {
				errs := row.Errors
				if len(errs) > 3 {
					errs = errs[:3]
				}
				entry["errors"] = errs
			} else if len(row.Errors) > 0 {
				entry["error_count"] = len(row.Errors)
				hidden += len(row.Errors)
			}
			if !external && runs[i].SkippedReason != "" && entry["summary"] != row.Summary {
				hidden++
			}
			rs = append(rs, entry)
		}
		out["runs"] = rs
	}
	if hidden > 0 {
		out["values_hidden"] = hidden
		out["values_hidden_note"] = mcpSyncHiddenNote
	}
	out["open_outbox"], _ = store.OpenOutboxCount(ctx, p.ID)
	if p.State != extsync.StateArmed {
		block := syncArmBlock(p, maps, allowWrite)
		if block == "" && p.State == extsync.StateDraft {
			block = "Profil ist noch ein Entwurf – erst testen"
		}
		out["arm_block"] = block
		var reqs []string
		for _, q := range h.syncArmRequests(ctx, p) {
			reqs = append(reqs, strings.TrimSpace(q.At+" "+q.By))
		}
		out["arm_requests"] = reqs
	}
	return h.mcpSyncOut(ctx, p.ConnectionID, out, nil)
}

type mcpSyncTemplateRow struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Department  string `json:"department,omitempty"`
	Version     int    `json:"version"`
	Source      string `json:"source"`
	UpdatedAt   string `json:"updated_at"`
	TargetType  string `json:"target_type"`
	Table       string `json:"table"`
	Maps        int    `json:"maps"`
}

func syncTemplateRowOf(t syncTemplate) mcpSyncTemplateRow {
	return mcpSyncTemplateRow{ID: t.ID, Name: t.Name, Description: t.Description, Department: t.Department, Version: t.Version,
		Source: t.Source, UpdatedAt: t.UpdatedAt.Local().Format("02.01.2006 15:04"), TargetType: t.Payload.TargetType,
		Table: strings.TrimPrefix(t.Payload.Source.Schema+"."+t.Payload.Source.Table, "."), Maps: len(t.Payload.Maps)}
}

func (h *Handler) mcpSyncTemplateList(r *http.Request, _ json.RawMessage) (string, error) {
	list, err := h.syncTemplates(r.Context(), r)
	if err != nil {
		return "", errors.New("Vorlagen konnten nicht geladen werden")
	}
	out := []mcpSyncTemplateRow{}
	for _, t := range list {
		out = append(out, syncTemplateRowOf(t))
	}
	return mcpSyncJSON(out)
}

func (h *Handler) mcpSyncTemplateGet(r *http.Request, args json.RawMessage) (string, error) {
	a, err := mcpParseArgs(args)
	if err != nil {
		return "", err
	}
	t, err := h.syncTemplateByID(r.Context(), r, a.Str("id"))
	if err != nil {
		return "", err
	}
	if h.hasPerm(r, permMCPReadExternal) {
		return mcpSyncJSON(map[string]any{"template": syncTemplateRowOf(*t), "payload": t.Payload})
	}
	payload, hidden := mcpSyncHidePayload(*t.Payload)
	out := map[string]any{"template": syncTemplateRowOf(*t), "payload": payload}
	if hidden > 0 {
		out["values_hidden"] = hidden
		out["values_hidden_note"] = mcpSyncHiddenNote
	}
	return mcpSyncJSON(out)
}

// ── Schreibend: Vorlagen ─────────────────────────────────────────────────

func (h *Handler) mcpSyncTemplateSave(r *http.Request, args json.RawMessage) (string, error) {
	a, err := mcpParseArgs(args)
	if err != nil {
		return "", err
	}
	ctx := r.Context()
	in := syncTemplateSaveIn{ID: a.Str("template_id"), Name: a.Str("name"), Description: a.Str("description"),
		Department: a.Str("department_id"), Source: "mcp"}
	profileID := a.Str("profile_id")
	switch {
	case profileID != "" && a.Has("template"):
		return "", errors.New("Bitte entweder profile_id oder template angeben, nicht beides")
	case profileID != "":
		// Die Vorlage gibt Werte des Profils weiter: „Abgleich einrichten“ am Profil und
		// Ziel-Abteilung gleich der des Profils (sonst Recht überall).
		p, err := h.mcpSyncLoad(r, profileID, permSyncEdit)
		if err != nil {
			return "", err
		}
		if err := h.syncTemplateDeptFromProfile(ctx, r, p, in.Department); err != nil {
			return "", err
		}
		if in.Payload, err = h.syncTemplateFromProfile(ctx, r, p); err != nil {
			return "", err
		}
		mcpAddRef(r, syncRef+":"+p.ID)
	case a.Has("template"):
		if in.Payload, err = extsync.ParseTemplate(a.Raw("template")); err != nil {
			return "", err
		}
	default:
		return "", errors.New("Bitte profile_id (Vorlage aus einem Profil) oder template (Angaben) angeben")
	}
	id, version, err := h.syncTemplateSave(ctx, r, in)
	if err != nil {
		return "", err
	}
	mcpAddRef(r, "sync_template:"+id)
	return mcpSyncJSON(map[string]any{"template_id": id, "version": version, "name": in.Name,
		"hint": "Anwenden mit sync_profile_draft(template_id, connection_id, name)"})
}

// ── Schreibend: Profil-Entwurf ───────────────────────────────────────────

func (h *Handler) mcpSyncProfileDraft(r *http.Request, args json.RawMessage) (string, error) {
	// Öffnet die Fremddatenbank: Recht vor allem anderen prüfen.
	if err := h.mcpSyncNeedExternal(r); err != nil {
		return "", err
	}
	a, err := mcpParseArgs(args)
	if err != nil {
		return "", err
	}
	ctx := r.Context()
	var tpl *extsync.TemplatePayload
	var saved *syncTemplate // gespeicherte Vorlage (Abteilung prüfen, syncTemplateDeptForProfile)
	switch tid := a.Str("template_id"); {
	case tid != "" && a.Has("spec"):
		return "", errors.New("Bitte entweder template_id oder spec angeben, nicht beides")
	case tid != "":
		t, err := h.syncTemplateByID(ctx, r, tid)
		if err != nil {
			return "", err
		}
		saved, tpl = t, t.Payload
	case a.Has("spec"):
		if tpl, err = extsync.ParseTemplate(a.Raw("spec")); err != nil {
			return "", err
		}
	default:
		return "", errors.New("Bitte template_id (gespeicherte Vorlage) oder spec (Angaben) angeben")
	}

	name := a.Str("name")
	if name != "" {
		if l := len([]rune(name)); l < 2 || l > 150 {
			return "", errors.New("Name muss 2 bis 150 Zeichen lang sein")
		}
	}
	var p *extsync.Profile
	var expectDept *string // geprüfte Abteilung des vorhandenen Profils (ExpectDept)
	readFP := ""           // Stand des vorhandenen Profils beim Lesen (ExpectFingerprint)
	if pid := a.Str("profile_id"); pid != "" {
		if p, err = h.mcpSyncLoad(r, pid, permSyncEdit); err != nil {
			return "", err
		}
		orig := mcpSyncDeptOf(p)
		expectDept = &orig
		if err := mcpSyncChangeable(p); err != nil {
			return "", err
		}
		// Stand beim Lesen: die Vorlage ersetzt Feldzuordnung und Nachschlagetabellen
		// und gilt nur, solange niemand inzwischen etwas geändert hat.
		store := h.syncStore()
		maps, err := store.ListMaps(ctx, p.ID)
		if err != nil {
			return "", errors.New("Zuordnungen konnten nicht geladen werden")
		}
		lookups, err := store.Lookups(ctx, p.ID)
		if err != nil {
			return "", errors.New("Nachschlagetabellen konnten nicht geladen werden")
		}
		readFP = extsync.ProfileFingerprint(p, lookups, maps)
		if name != "" {
			p.Name = name
		}
		if c := a.Str("connection_id"); c != "" && c != p.ConnectionID {
			if syncOptionLabel(h.syncConnOptions(ctx), c) == "" {
				return "", errors.New("Verbindung nicht gefunden – der Abgleich nutzt SQL-Server-Verbindungen")
			}
			p.ConnectionID = c
		}
		if a.Has("department_id") {
			dept, cur := a.Str("department_id"), ""
			if p.DepartmentID != nil {
				cur = *p.DepartmentID
			}
			if dept != cur {
				if !h.syncDeptAllowed(r, dept) {
					return "", errors.New("Für diese Abteilung fehlt dir das Recht „Abgleich einrichten“")
				}
				p.DepartmentID = nil
				if dept != "" {
					p.DepartmentID = &dept
				}
			}
		}
	} else {
		if name == "" {
			return "", errors.New("Name des neuen Profils fehlt")
		}
		connID := a.Str("connection_id")
		if syncOptionLabel(h.syncConnOptions(ctx), connID) == "" {
			return "", errors.New("Bitte eine SQL-Server-Verbindung angeben (connection_id)")
		}
		dept := a.Str("department_id")
		if !h.syncDeptAllowed(r, dept) {
			if dept == "" {
				return "", errors.New("Bitte eine Abteilung angeben – „alle Abteilungen“ geht nur mit dem Recht überall")
			}
			return "", errors.New("Für diese Abteilung fehlt dir das Recht „Abgleich einrichten“")
		}
		p = &extsync.Profile{Name: name, ConnectionID: connID, TargetType: tpl.TargetType}
		if dept != "" {
			p.DepartmentID = &dept
		}
	}
	// Eine Vorlage einer Abteilung gibt deren Übersetzungen, Regelwerte und Nummern
	// weiter: nur in Profile genau dieser Abteilung (sonst Recht überall).
	if saved != nil {
		dept := ""
		if p.DepartmentID != nil {
			dept = *p.DepartmentID
		}
		if err := h.syncTemplateDeptForProfile(r, saved, dept); err != nil {
			return "", err
		}
	}
	note := "Entwurf über den KI-Zugang"
	if tok, ok := mcpTokenFrom(r); ok && tok.Prefix != "" {
		note += " (Schlüssel " + tok.Prefix + ")"
	}
	// Zustand prüfen und auf Entwurf setzen in derselben Transaktion wie das
	// Speichern: schaltet eine Person das Profil inzwischen scharf, bleibt es scharf.
	res, err := h.syncApplyTemplateWith(ctx, r, p, tpl, syncApplyOpts{
		DenyStates: []string{extsync.StateArmed, extsync.StateHalted}, DraftNote: note, ExpectDept: expectDept, ExpectFingerprint: readFP})
	if err != nil {
		if strings.Contains(err.Error(), extsync.ErrSourceLocked.Error()) {
			err = errors.New(err.Error() + " (sync_profile_draft ohne profile_id)")
		}
		return h.mcpSyncOut(ctx, p.ConnectionID, nil, err)
	}
	mcpAddRef(r, syncRef+":"+p.ID)
	componentLog("abgleich").Info().Str("profil", p.Name).Str("benutzer", getUser(r).ID).Msg("profil-entwurf über ki-zugang")
	out := map[string]any{"profile_id": p.ID, "name": p.Name, "state": extsync.StateDraft,
		"missing_required": res.Missing, "map_entries_applied": res.Entries, "map_entries_kept": res.Kept,
		"link": mcpSyncLink(p.ID, "maps"), "next": "sync_propose_maps (Vorschläge), dann sync_test_dry"}
	if len(res.Notes) > 0 {
		out["notes"] = res.Notes
	}
	// Nummern und Ziele der offenen Einträge sind Daten des Fremdsystems.
	if h.hasPerm(r, permMCPReadExternal) {
		out["map_entries_unresolved"] = res.Unresolved
	} else if len(res.Unresolved) > 0 {
		out["map_entries_unresolved_count"] = len(res.Unresolved)
		out["values_hidden_note"] = mcpSyncHiddenNote
	}
	return h.mcpSyncOut(ctx, p.ConnectionID, out, nil)
}

// ── Schreibend: Vorschläge ───────────────────────────────────────────────

// mcpSyncFieldWords: Wörter in Spaltennamen, die auf ein PDH-Feld deuten
// (Vergleich ohne Groß-/Kleinschreibung, Umlaute und Sonderzeichen).
var mcpSyncFieldWords = map[string][]string{
	"title":              {"titel", "title", "betreff", "kurztext", "subject", "bezeichnung", "kurzbeschreibung", "meldung"},
	"description":        {"beschreibung", "description", "langtext", "details", "text", "bemerkung", "problem"},
	"priority":           {"prioritaet", "priority", "prio", "dringlichkeit", "wichtigkeit"},
	"severity":           {"schweregrad", "severity", "schwere", "prioritaet", "prio", "dringlichkeit"},
	"status":             {"status", "zustand", "state", "bearbeitungsstatus"},
	"due_date":           {"faellig", "faelligam", "termin", "duedate", "due", "solltermin"},
	"resolution":         {"loesung", "resolution", "massnahme", "behebung", "abhilfe"},
	"root_cause":         {"ursache", "rootcause", "cause", "fehlerursache"},
	"reporter_name":      {"melder", "gemeldetvon", "ersteller", "reporter", "erfasser", "angelegtvon", "benutzer"},
	"infrastructure_id":  {"anlage", "anlagenr", "anlagennr", "anlagennummer", "asset", "maschine", "equipment", "anlageid"},
	"asset_part_id":      {"anlagenteil", "baugruppe", "part", "komponente", "anlagenteilid"},
	"category_id":        {"kategorie", "category", "art", "fehlerart", "meldeart", "typ"},
	"downtime_reason_id": {"stillstandsgrund", "grund", "reason", "downtimereason", "stoergrund"},
	"downtime_start":     {"stillstandbeginn", "stillstandsbeginn", "beginn", "start", "von", "stoerbeginn"},
	"downtime_end":       {"stillstandende", "stillstandsende", "ende", "end", "bis", "stoerende"},
	"closed_at":          {"beendetam", "beendet", "erledigtam", "abgeschlossenam", "geschlossenam", "fertigam", "closedat", "endeam"},
}

func mcpSyncNormWord(s string) string {
	s = strings.ToLower(s)
	s = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss").Replace(s)
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

type mcpSyncMapSuggestion struct {
	Field     string            `json:"field"`
	Label     string            `json:"label"`
	Column    string            `json:"column"`
	Direction string            `json:"direction"`
	Exact     bool              `json:"exact"`
	Translate map[string]string `json:"translate,omitempty"`
	// Unmatched: Werte der Spalte ohne passenden PDH-Wert (von Hand übersetzen).
	Unmatched []string `json:"unmatched,omitempty"`
	// ValuesHidden: so viele Werte sind übersetzt bzw. offen, aber ausgeblendet
	// (ohne „Fremddatenbanken lesen“).
	ValuesHidden int    `json:"values_hidden,omitempty"`
	Applied      bool   `json:"applied,omitempty"`
	Skipped      string `json:"skipped,omitempty"`
	kind         string
}

// mcpSyncSuggestFields: je noch nicht zugeordnetem PDH-Feld die passende Spalte
// der Quelle (genaues Wort vor Teilwort; eine Spalte nur einmal; Schlüssel-,
// rowversion- und berechnete Spalten nur für Felder, die nie hinausgehen).
func mcpSyncSuggestFields(p *extsync.Profile, t *extsync.TableInfo, lookups []extsync.Lookup, maps []extsync.FieldMap) []mcpSyncMapSuggestion {
	used := map[string]bool{}
	mapped := map[string]bool{}
	for _, m := range maps {
		mapped[m.PDHField] = true
		if m.ForeignColumn != "" {
			used[m.ForeignColumn] = true
		}
	}
	for _, k := range p.KeyColumns {
		used[k] = true // Schlüssel bleibt Schlüssel
	}
	if p.ChangeColumn != "" {
		used[p.ChangeColumn] = true
	}
	type cand struct{ col, norm string }
	var cols []cand
	for _, c := range t.Columns {
		if c.IsRowVersion || used[c.Name] {
			continue
		}
		cols = append(cols, cand{c.Name, mcpSyncNormWord(c.Name)})
	}
	textLookups := map[string]string{} // Spalte der Quelle → virtuelle Spalte
	for _, l := range lookups {
		textLookups[l.ForeignColumn] = l.FieldKey()
	}
	var out []mcpSyncMapSuggestion
	for _, f := range extsync.CheckFields(p) {
		if mapped[f.Key] {
			continue
		}
		words := mcpSyncFieldWords[f.Key]
		best, exact := "", false
		for _, w := range words {
			for _, c := range cols {
				if used[c.col] {
					continue
				}
				if c.norm == w {
					best, exact = c.col, true
					break
				}
				if best == "" && len(w) >= 4 && strings.Contains(c.norm, w) {
					best = c.col
				}
			}
			if exact {
				break
			}
		}
		if best == "" {
			continue
		}
		col := best
		// Text- und Auswahlfelder: gibt es zur Nummernspalte eine Nachschlagetabelle,
		// passt deren Text besser als die Nummer.
		if f.Kind != "ref" {
			if v, ok := textLookups[best]; ok {
				col = v
			}
		}
		used[best] = true
		out = append(out, mcpSyncMapSuggestion{Field: f.Key, Label: f.Label, Column: col, Direction: extsync.DirIn, Exact: exact, kind: f.Kind})
	}
	return out
}

// mcpSyncEnumWords: übliche Fremdwerte je PDH-Wert (zusätzlich zum PDH-Wert
// selbst und seiner deutschen Bezeichnung, siehe syncValueLabels).
var mcpSyncEnumWords = map[string][]string{
	"low": {"gering", "niedrig", "klein", "1"}, "medium": {"mittel", "normal", "2"}, "high": {"hoch", "dringend", "wichtig", "3"},
	"critical": {"kritisch", "sehr hoch", "sofort", "notfall", "4"},
	"open":     {"offen", "neu", "new", "angelegt"}, "detected": {"offen", "neu", "new", "gemeldet", "erkannt"},
	"analyzing": {"in analyse", "analyse", "pruefung", "in pruefung"}, "in_progress": {"in arbeit", "in bearbeitung", "bearbeitung", "begonnen"},
	"pending": {"wartend", "warten", "zurueckgestellt", "on hold"}, "resolved": {"erledigt", "behoben", "geloest", "fertig", "done"},
	"closed": {"geschlossen", "abgeschlossen", "beendet", "archiviert"},
}

// mcpSyncEnumMatch: der PDH-Wert eines Fremdwerts eines Auswahlfelds ("" = keiner).
func mcpSyncEnumMatch(f extsync.PDHField, foreign string) string {
	if v, ok := extsync.EnumValue(f, foreign); ok {
		return v
	}
	n := mcpSyncNormWord(foreign)
	for _, v := range f.Values {
		if l := syncValueLabels[v]; l != "" && mcpSyncNormWord(l) == n {
			return v
		}
	}
	for _, v := range f.Values {
		for _, w := range mcpSyncEnumWords[v] {
			if mcpSyncNormWord(w) == n {
				return v
			}
		}
	}
	return ""
}

// mcpSyncTranslate schlägt für Auswahlfelder (Priorität, Schweregrad, Status) die
// Übersetzung der vorkommenden Werte vor: liest höchstens 500 Zeilen der Spalte
// (Filter und Zeitfenster des Profils).
func mcpSyncTranslate(ctx context.Context, rd syncReader, d extsync.Dialect, t *extsync.TableInfo, p *extsync.Profile, fields []mcpSyncMapSuggestion) {
	catalog := map[string]extsync.PDHField{}
	for _, f := range extsync.CheckFields(p) {
		catalog[f.Key] = f
	}
	for i := range fields {
		s := &fields[i]
		f := catalog[s.Field]
		if s.kind != "enum" || strings.HasPrefix(s.Column, extsync.LookupFieldPrefix) {
			continue
		}
		st, err := d.SelectRows(t, []string{s.Column}, p.KeyColumns, "", "none", "", p.FilterSQL, p.WindowDays, 500)
		if err != nil {
			continue
		}
		rows, err := rd.Query(ctx, st)
		if err != nil {
			continue
		}
		for _, v := range syncDistinctValues(rows, s.Column, nil) {
			if _, ok := extsync.EnumValue(f, v.Value); ok {
				continue // gilt schon ohne Übersetzung
			}
			if m := mcpSyncEnumMatch(f, v.Value); m != "" {
				if s.Translate == nil {
					s.Translate = map[string]string{}
				}
				s.Translate[v.Value] = m
			} else {
				s.Unmatched = append(s.Unmatched, v.Value)
			}
		}
	}
}

type mcpSyncEntrySuggestion struct {
	Kind        string `json:"kind"`
	ForeignKey  string `json:"foreign_key"`
	TargetID    string `json:"target_id,omitempty"`
	TargetLabel string `json:"target_label,omitempty"`
	Exact       bool   `json:"exact"`
	Applied     bool   `json:"applied,omitempty"`
}

func (h *Handler) mcpSyncProposeMaps(r *http.Request, args json.RawMessage) (string, error) {
	// Öffnet die Fremddatenbank: Recht vor allem anderen prüfen.
	if err := h.mcpSyncNeedExternal(r); err != nil {
		return "", err
	}
	a, err := mcpParseArgs(args)
	if err != nil {
		return "", err
	}
	ctx := r.Context()
	p, err := h.mcpSyncLoad(r, a.Str("profile_id"), permSyncEdit)
	if err != nil {
		return "", err
	}
	apply := a.Bool("apply")
	if apply {
		if err := mcpSyncChangeable(p); err != nil {
			return "", err
		}
		if p.State != extsync.StateDraft {
			return "", errors.New("Übernehmen nur bei einem Entwurf – das Profil ist getestet; Vorschläge ohne apply ansehen oder im PDH ändern")
		}
	}
	if p.SourceTable == "" {
		return "", errors.New("Das Profil hat noch keine Quelle – erst mit sync_profile_draft eine Tabelle festlegen")
	}
	store := h.syncStore()
	maps, err := store.ListMaps(ctx, p.ID)
	if err != nil {
		return "", errors.New("Zuordnungen konnten nicht geladen werden")
	}
	lookups, err := store.Lookups(ctx, p.ID)
	if err != nil {
		return "", errors.New("Nachschlagetabellen konnten nicht geladen werden")
	}
	// Stand beim Lesen: das Übernehmen ersetzt die ganze Feldzuordnung und gilt nur,
	// solange niemand inzwischen etwas geändert hat (unter Zeilensperre verglichen).
	readFP := extsync.ProfileFingerprint(p, lookups, maps)
	rd, d, cfg, closeFn, err := h.syncOpenReader(ctx, p.ConnectionID)
	defer closeFn()
	if err != nil {
		return h.mcpSyncOut(ctx, p.ConnectionID, nil, err)
	}
	t, err := rd.Describe(ctx, p.SourceSchema, p.SourceTable)
	if err != nil {
		return h.mcpSyncOut(ctx, p.ConnectionID, nil, fmt.Errorf("Tabelle %s nicht lesbar: %v", syncTableKey(p.SourceSchema, p.SourceTable), err))
	}
	fields := mcpSyncSuggestFields(p, t, lookups, maps)
	// Werte der Spalten liest das Werkzeug nur mit „Fremddatenbanken lesen“ – ohne das
	// Recht bleibt es bei Spaltennamen und -typen (keine Übersetzungsvorschläge).
	external := h.hasPerm(r, permMCPReadExternal)
	if external {
		mcpSyncTranslate(ctx, rd, d, t, p, fields)
	}

	// Zuordnungslisten: nicht zugeordnete Nummern → Ziel nach dem Namen.
	entries, err := store.ListMapEntries(ctx, p.ID, "")
	if err != nil {
		return "", errors.New("Zuordnungslisten konnten nicht geladen werden")
	}
	targets := h.syncMapTargets(ctx, r)
	var ents []mcpSyncEntrySuggestion
	for _, e := range entries {
		if e.Mapped() {
			continue
		}
		v, label, exact := syncMapSuggest(e.ForeignKey, targets[e.Kind])
		if v == "" {
			continue
		}
		ents = append(ents, mcpSyncEntrySuggestion{Kind: e.Kind, ForeignKey: e.ForeignKey, TargetID: v, TargetLabel: label, Exact: exact})
	}

	out := map[string]any{"profile_id": p.ID, "applied": false}
	if apply {
		var comments *extsync.TableInfo
		if ct := p.CommentTable; ct != nil {
			comments, _ = rd.Describe(ctx, ct.Schema, ct.Table)
		}
		allowWrite := syncAllowWrite(cfg)
		merged := append([]extsync.FieldMap(nil), maps...)
		pos := len(merged)
		added := 0
		for i := range fields {
			s := &fields[i]
			fm := extsync.FieldMap{PDHField: s.Field, ForeignColumn: s.Column, Direction: s.Direction, Position: pos, Translate: s.Translate}
			if errs := extsync.CheckMaps(d, t, comments, p, append(append([]extsync.FieldMap(nil), merged...), fm), allowWrite); len(errs) > 0 {
				s.Skipped = errs[len(errs)-1].Message
				continue
			}
			merged = append(merged, fm)
			pos++
			added++
			s.Applied = true
		}
		var todo []extsync.EntryWrite
		for i := range ents {
			s := &ents[i]
			if !s.Exact {
				continue
			}
			c := syncMapChange{Kind: s.Kind, Key: s.ForeignKey, Target: s.TargetID}
			if h.syncMayChangeAssetEntry(ctx, r, c, "") != nil {
				continue
			}
			todo = append(todo, extsync.EntryWrite{Kind: c.Kind, ForeignKey: c.Key, TargetID: c.Target, Exists: true})
			s.Applied = true
		}
		// Feldzuordnung und Listen in einer Transaktion, nur solange das Profil (unter
		// Zeilensperre) noch Entwurf ist – nie an einem inzwischen scharfen Profil.
		if added > 0 || len(todo) > 0 {
			if err := store.WriteProfile(ctx, extsync.ProfileWrite{ProfileID: p.ID, SetMaps: added > 0, Maps: merged,
				Entries: todo, RequireState: extsync.StateDraft,
				CheckDept: true, ExpectDept: mcpSyncDeptOf(p), ExpectFingerprint: readFP}); err != nil {
				return h.mcpSyncOut(ctx, p.ConnectionID, nil, syncApplyError(err))
			}
		}
		out["applied"] = added > 0 || len(todo) > 0
		out["maps_added"] = added
		out["map_entries_applied"] = len(todo)
		if added > 0 || len(todo) > 0 {
			mcpAddRef(r, syncRef+":"+p.ID)
		}
		now, _ := store.ListMaps(ctx, p.ID)
		var missing []string
		for _, f := range extsync.MissingRequired(p, now) {
			missing = append(missing, f.Label)
		}
		out["missing_required"] = missing
	}
	// Werte der Spalten (Übersetzungen, Nummern der Listen) gehen nur mit
	// „Fremddatenbanken lesen“ an den KI-Anbieter; übernommen werden sie trotzdem.
	if external {
		out["map_entries"] = ents
	} else {
		for i := range fields {
			fields[i].ValuesHidden = len(fields[i].Translate) + len(fields[i].Unmatched)
			fields[i].Translate, fields[i].Unmatched = nil, nil
		}
		// Nummern der Zuordnungslisten sind Daten des Fremdsystems: nur gezählt.
		counts := map[string]map[string]int{}
		for _, e := range ents {
			if counts[e.Kind] == nil {
				counts[e.Kind] = map[string]int{"suggested": 0, "applied": 0}
			}
			counts[e.Kind]["suggested"]++
			if e.Applied {
				counts[e.Kind]["applied"]++
			}
		}
		out["map_entries_hidden"] = counts
		out["values_hidden_note"] = mcpSyncHiddenNote + " Ohne das Recht liest das Werkzeug keine Werte der Spalten – Übersetzungen bitte im PDH eintragen oder mit dem Recht vorschlagen lassen."
	}
	out["maps"] = fields
	out["link"] = mcpSyncLink(p.ID, "maps")
	if !apply {
		out["hint"] = "Nichts gespeichert. Mit apply=true übernehmen (nur Entwurf, nur eindeutige Ziele) oder im PDH im Schritt Zuordnungen."
	}
	return h.mcpSyncOut(ctx, p.ConnectionID, out, nil)
}

// ── Schreibend: Tests ────────────────────────────────────────────────────

// mcpSyncDryGate: höchstens ein Trockenlauf je Profil in mcpSyncDryEvery (je
// Server; geschrieben wird ohnehin nur am aktiven).
var mcpSyncDryGate = struct {
	mu   sync.Mutex
	last map[string]time.Time
}{last: map[string]time.Time{}}

// mcpSyncDryAllow: darf jetzt ein Trockenlauf für das Profil laufen? Sonst die
// Zeit, ab der es wieder geht.
func mcpSyncDryAllow(profileID string, now time.Time) (bool, time.Time) {
	mcpSyncDryGate.mu.Lock()
	defer mcpSyncDryGate.mu.Unlock()
	for id, at := range mcpSyncDryGate.last {
		if now.Sub(at) >= mcpSyncDryEvery {
			delete(mcpSyncDryGate.last, id)
		}
	}
	if at, ok := mcpSyncDryGate.last[profileID]; ok {
		return false, at.Add(mcpSyncDryEvery)
	}
	mcpSyncDryGate.last[profileID] = now
	return true, time.Time{}
}

func (h *Handler) mcpSyncTestDry(r *http.Request, args json.RawMessage) (string, error) {
	// Öffnet die Fremddatenbank: Recht vor allem anderen prüfen.
	if err := h.mcpSyncNeedExternal(r); err != nil {
		return "", err
	}
	a, err := mcpParseArgs(args)
	if err != nil {
		return "", err
	}
	ctx := r.Context()
	p, err := h.mcpSyncLoad(r, a.Str("profile_id"), permSyncEdit)
	if err != nil {
		return "", err
	}
	if err := mcpSyncChangeable(p); err != nil {
		return "", err
	}
	if p.SourceTable == "" {
		return "", errors.New("Das Profil hat noch keine Quelle")
	}
	if ok, from := mcpSyncDryAllow(p.ID, time.Now()); !ok {
		return "", fmt.Errorf("Für dieses Profil lief eben schon ein Trockenlauf – höchstens einer je %d Minuten, wieder ab %s", int(mcpSyncDryEvery/time.Minute), from.Local().Format("15:04"))
	}
	maps, err := h.syncStore().ListMaps(ctx, p.ID)
	if err != nil {
		return "", errors.New("Zuordnungen konnten nicht geladen werden")
	}
	key := a.Str("key")
	given := key != ""
	if extsync.NeedsWriteTest(maps, p) {
		if key, err = h.mcpSyncPickKey(ctx, p, key); err != nil {
			return h.mcpSyncOut(ctx, p.ConnectionID, nil, err)
		}
	} else {
		key = ""
	}
	res, err := h.syncRunDry(ctx, p, key, mcpSyncSample(a, p.TargetType))
	if err != nil {
		return h.mcpSyncOut(ctx, p.ConnectionID, nil, err)
	}
	mcpAddRef(r, syncRef+":"+p.ID)
	out := map[string]any{"profile_id": p.ID, "passed": res.Passed, "error": res.Error,
		"counts": map[string]any{"new": res.New, "backfilled": res.Backfilled, "archived": res.Archived, "changed": res.Changed,
			"failed": res.Failed, "at_least": res.Truncated},
		"needs_outbound": res.NeedsOut}
	external := h.hasPerm(r, permMCPReadExternal)
	if res.NeedsOut {
		mcpSyncPutKey(out, key, given, external)
		out["outbound_sql"] = res.OutSQL
		out["outbound_comment_sql"] = res.OutCommentSQL
		// Rückmeldung (0.82.109): Satz und Befehl nennen nur Probewerte und Einstellungen.
		if res.OutFeedback != "" || res.OutFeedbackSQL != "" {
			out["feedback"], out["feedback_sql"] = res.OutFeedback, res.OutFeedbackSQL
		}
	}
	// Werte der Meldungen gehen nur mit „Fremddatenbanken lesen“ an den KI-Anbieter –
	// auch Fehlertexte nennen Werte, ohne das Recht nur ihre Anzahl.
	if external {
		n := min(len(res.Previews), mcpSyncPreviewMax)
		out["previews"] = res.Previews[:n]
		if res.NeedsOut {
			out["outbound_params"] = res.OutParams
			out["outbound_errors"] = res.OutErrors
			if res.OutFeedbackSQL != "" {
				out["feedback_params"] = res.OutFeedbackParams
			}
		}
	} else {
		n := 0
		for _, pv := range res.Previews {
			n += len(pv.Errors)
		}
		out["preview_error_count"] = n
		if res.NeedsOut {
			out["outbound_error_count"] = len(res.OutErrors)
		}
		out["previews_hidden"] = mcpSyncHiddenRowsNote
	}
	if q, err := h.syncStore().GetProfile(ctx, p.ID); err == nil {
		out["state"] = q.State
	}
	out["link"] = mcpSyncLink(p.ID, "test")
	if res.Passed {
		out["next"] = "Schreibt das Profil hinaus: sync_test_write; sonst sync_request_arm"
	}
	return h.mcpSyncOut(ctx, p.ConnectionID, out, nil)
}

func (h *Handler) mcpSyncTestWrite(r *http.Request, args json.RawMessage) (string, error) {
	// Öffnet die Fremddatenbank: Recht vor allem anderen prüfen.
	if err := h.mcpSyncNeedExternal(r); err != nil {
		return "", err
	}
	a, err := mcpParseArgs(args)
	if err != nil {
		return "", err
	}
	ctx := r.Context()
	p, err := h.mcpSyncLoad(r, a.Str("profile_id"), permSyncEdit)
	if err != nil {
		return "", err
	}
	if err := mcpSyncChangeable(p); err != nil {
		return "", err
	}
	maps, err := h.syncStore().ListMaps(ctx, p.ID)
	if err != nil {
		return "", errors.New("Zuordnungen konnten nicht geladen werden")
	}
	if !extsync.NeedsWriteTest(maps, p) {
		return "", errors.New(extsync.ProbeNothingToWrite + " – Stufe 2 entfällt")
	}
	if !syncAllowWrite(h.syncConnConfig(ctx, p.ConnectionID)) {
		return "", extsync.ErrWriteNotAllowed
	}
	given := a.Str("key") != ""
	key, err := h.mcpSyncPickKey(ctx, p, a.Str("key"))
	if err != nil {
		return h.mcpSyncOut(ctx, p.ConnectionID, nil, err)
	}
	// Entscheidung 3: mit Auslösern nie über den KI-Zugang (confirmed = false).
	triggers, ask, res, err := h.syncRunWrite(ctx, p, key, mcpSyncSample(a, p.TargetType), false)
	if err != nil {
		return h.mcpSyncOut(ctx, p.ConnectionID, nil, err)
	}
	mcpAddRef(r, syncRef+":"+p.ID)
	if ask {
		return h.mcpSyncOut(ctx, p.ConnectionID, map[string]any{"profile_id": p.ID, "ran": false, "triggers": triggers,
			"link": mcpSyncLink(p.ID, "test"),
			"hint": "Die Tabelle hat Auslöser (Trigger). Ihre Wirkungen hebt eine Rücknahme nicht immer auf – deshalb startet den Schreibversuch eine Person im PDH (Schritt Test, „Trotzdem versuchen“). Bitte den Link weitergeben."}, nil)
	}
	out := map[string]any{"profile_id": p.ID, "ran": true, "passed": res.OK, "rolled_back": res.RolledBack,
		"error": res.Error, "statement": res.Statement,
		"comment_statement": res.CommentStatement, "truncated": res.Truncated, "link": mcpSyncLink(p.ID, "test")}
	if res.FeedbackStatement != "" {
		out["feedback_statement"] = res.FeedbackStatement
	}
	if res.FeedbackBackStatement != "" {
		out["feedback_back_statement"] = res.FeedbackBackStatement
	}
	external := h.hasPerm(r, permMCPReadExternal)
	mcpSyncPutKey(out, key, given, external)
	if external {
		out["params"], out["values"], out["read_back"] = res.Params, res.Values, res.ReadBack
		if res.FeedbackStatement != "" {
			out["feedback_params"] = res.FeedbackParams
		}
		if res.FeedbackBackStatement != "" {
			out["feedback_back_params"] = res.FeedbackBackParams
		}
		out["errors"], out["warnings"] = res.Errors, res.Warnings
	} else {
		// Fehler und Warnungen nennen Werte der Meldung: nur gezählt.
		out["error_count"], out["warning_count"] = len(res.Errors), len(res.Warnings)
		out["values_hidden"] = mcpSyncHiddenRowsNote
	}
	if q, err := h.syncStore().GetProfile(ctx, p.ID); err == nil {
		out["state"] = q.State
	}
	if res.OK {
		out["next"] = "sync_request_arm"
	}
	return h.mcpSyncOut(ctx, p.ConnectionID, out, nil)
}

// ── Schreibend: Freigabe-Anfrage ─────────────────────────────────────────

// syncArmRecipients: aktive Personen mit „Abgleich: scharf schalten“ für das
// Profil (Abteilung des Profils samt Bereichsadministrator).
func (h *Handler) syncArmRecipients(ctx context.Context, p *extsync.Profile) []string {
	if h.db == nil || h.rbac == nil {
		return nil
	}
	var depts []string
	if p.DepartmentID != nil {
		depts = []string{*p.DepartmentID}
	}
	rows, err := h.db.Query(ctx, `SELECT id::text, role FROM users WHERE active AND NOT is_bot AND id <> $1::uuid LIMIT 5000`, pdhSystemUserID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id, role string
		if rows.Scan(&id, &role) != nil {
			continue
		}
		if h.rbac.HasPermissionInDepartment(id, role, permSyncRun, depts) {
			out = append(out, id)
		}
	}
	return out
}

// mcpSyncNotify stellt die Freigabe-Anfrage zu (Chat des PDH-Systems und E-Mail);
// Tests ersetzen es.
var mcpSyncNotify = func(h *Handler, ctx context.Context, userIDs []string, body string) {
	h.systemNotify(ctx, userIDs, body)
}

// syncArmRequestedSince: letzte erfolgreiche Freigabe-Anfrage zum Profil seit since.
func (h *Handler) syncArmRequestedSince(ctx context.Context, profileID string, since time.Time) (time.Time, bool) {
	var at time.Time
	err := h.db.QueryRow(ctx, `SELECT max(created_at) FROM mcp_calls WHERE tool = $1 AND ok AND created_at > $3
		AND (',' || result_ref || ',') LIKE '%,' || $2 || ',%' HAVING max(created_at) IS NOT NULL`,
		mcpToolSyncRequestArm, syncRef+":"+profileID, since).Scan(&at)
	return at, err == nil
}

func (h *Handler) mcpSyncRequestArm(r *http.Request, args json.RawMessage) (string, error) {
	// Öffnet die Fremddatenbank: Recht vor allem anderen prüfen.
	if err := h.mcpSyncNeedExternal(r); err != nil {
		return "", err
	}
	a, err := mcpParseArgs(args)
	if err != nil {
		return "", err
	}
	ctx := r.Context()
	p, err := h.mcpSyncLoad(r, a.Str("profile_id"), permSyncEdit)
	if err != nil {
		return "", err
	}
	if p.State == extsync.StateArmed {
		return "", errors.New("Profil ist schon scharf")
	}
	if p.State == extsync.StateHalted {
		// Angehalten (von einer Person oder selbst, z. B. zu viele neue Meldungen): der
		// Wiederanlauf ist eine Entscheidung im PDH, keine Anfrage des KI-Zugangs.
		return "", mcpSyncChangeable(p)
	}
	maps, err := h.syncStore().ListMaps(ctx, p.ID)
	if err != nil {
		return "", errors.New("Zuordnungen konnten nicht geladen werden")
	}
	if why := syncArmBlock(p, maps, syncAllowWrite(h.syncConnConfig(ctx, p.ConnectionID))); why != "" {
		return "", errors.New(why + " – erst dann kann eine Freigabe angefragt werden")
	}
	if p.State != extsync.StateTested {
		return "", errors.New("Profil ist noch nicht getestet – erst sync_test_dry (und bei Bedarf sync_test_write)")
	}
	// Zahlen der Bestätigungsseite: was der erste Lauf anlegen würde (liest nur).
	conf := map[string]any{"max_new": p.MaxNew}
	f, d, _, _, closeFn, oerr := h.syncOpenForeign(ctx, p.ConnectionID)
	if oerr != nil {
		closeFn()
		return h.mcpSyncOut(ctx, p.ConnectionID, nil, oerr)
	}
	res := extsync.DryInbound(ctx, h.syncInbound(), p, maps, f, d)
	closeFn()
	tooMany := false
	if run := res.Run; run != nil {
		tooMany = run.New > p.MaxNew
		conf["new"], conf["backfilled"], conf["archived"], conf["changed"], conf["failed"], conf["at_least"] =
			run.New, run.Backfilled, run.Archived, run.Changed, run.Failed, run.CountTruncated
	}
	// Die Meldung der Datenbank kann Werte der Meldungen nennen (das Werkzeug braucht
	// mcp.read_external ohnehin; hier zusätzlich abgesichert).
	if res.Error != "" {
		if h.hasPerm(r, permMCPReadExternal) {
			conf["error"] = res.Error
		} else {
			conf["error_present"] = true
		}
	}
	conf["too_many"] = tooMany
	link := mcpSyncLink(p.ID, "test") + "#arm"
	out := map[string]any{"profile_id": p.ID, "armed": false, "confirmation": conf, "link": link,
		"hint": "Scharf schaltet eine Person mit dem Recht „Abgleich: scharf schalten“ im PDH über den Link – der KI-Zugang schaltet nie selbst scharf."}
	if tooMany {
		out["warning"] = fmt.Sprintf("Mehr als %d neue Meldungen – das Profil würde beim ersten Lauf sofort anhalten. Zeitfenster, Filter oder Obergrenze anpassen.", p.MaxNew)
	}
	if at, ok := h.syncArmRequestedSince(ctx, p.ID, time.Now().Add(-mcpSyncArmRepeat)); ok {
		out["requested"] = true
		out["notified"] = 0
		out["already_requested_at"] = at.Local().Format("02.01.2006 15:04")
		mcpAddRef(r, syncRef+":"+p.ID)
		return h.mcpSyncOut(ctx, p.ConnectionID, out, nil)
	}
	recipients := h.syncArmRecipients(ctx, p)
	who := strings.TrimSpace(getUser(r).FirstName + " " + getUser(r).LastName)
	body := fmt.Sprintf("Freigabe-Anfrage über den KI-Zugang (%s): Das Abgleich-Profil „%s“ ist getestet und kann scharf geschaltet werden.", who, p.Name)
	if run := res.Run; run != nil {
		at := ""
		if run.CountTruncated {
			at = "mindestens "
		}
		body += fmt.Sprintf(" Der erste Lauf legt %s%d Meldung(en) neu an, %d rückwirkend (still); %d würden geändert, %d haben Fehler.", at, run.New, run.Backfilled, run.Changed, run.Failed)
	}
	if tooMany {
		body += " Achtung: mehr als die erlaubte Obergrenze – das Profil würde sofort anhalten."
	}
	body += " Bitte prüfen und im PDH scharf schalten: " + link
	mcpSyncNotify(h, ctx, recipients, body)
	mcpAddRef(r, syncRef+":"+p.ID)
	componentLog("abgleich").Info().Str("profil", p.Name).Str("benutzer", getUser(r).ID).Int("empfaenger", len(recipients)).Msg("freigabe-anfrage über ki-zugang")
	out["requested"] = true
	out["notified"] = len(recipients)
	if len(recipients) == 0 {
		out["warning_recipients"] = "Niemand hat für dieses Profil das Recht „Abgleich: scharf schalten“ – bitte die Verwaltung fragen."
	}
	return h.mcpSyncOut(ctx, p.ConnectionID, out, nil)
}
