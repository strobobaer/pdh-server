package web

// Seite „KI-Zugang (MCP)“ im neuen Rahmen: links der Baum (Verbinden, eigene Zugänge, Verwaltung),
// in der Mitte genau ein Abschnitt, Aktionen im Menüband – Aufbau wie die anderen Seiten
// (Entwurf 2026-12-01-seitenaufbau-baum-detail-design.md). Der klassische Rahmen zeigt weiter
// alles untereinander; nur die Karte „Mit Claude verbinden“ erscheint dort, wenn man sie
// ausdrücklich aufruft (?bereich=verbinden, Verweis der Freigabeseite).

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// mcpSections: Abschnitte der Seite (?bereich=).
var mcpSections = map[string]bool{"verbinden": true, "zugaenge": true, "schluessel": true, "alle": true, "protokoll": true, "loeschen": true, "aenderungen": true, "bereiche": true}

// mcpConnView: Karte „Mit Claude verbinden“.
type mcpConnView struct {
	On          bool   // Verbinden möglich (Schalter an und https-Adresse)
	Switch      bool   // Schalter steht auf „an“
	HTTPS       bool   // öffentliche Adresse ist https
	URL         string // https://…/mcp
	CanConnect  bool   // Person hat mcp.use und mcp.connect
	WindowUntil string // „15 Minuten“-Freigabe offen bis (Uhrzeit), sonst leer
}

// Sectioned: neuer Rahmen mit gewähltem Abschnitt – dann steht nur dieser da.
func (d MCPAccessData) Sectioned() bool { return d.NewFrame && d.Section != "" }

// Show: erscheint der Abschnitt?
func (d MCPAccessData) Show(name string) bool {
	if d.Sectioned() {
		return d.Section == name
	}
	switch name {
	case "loeschen", "aenderungen", "bereiche": // Löschanträge, KI-Änderungen und Bereiche: nur im neuen Rahmen
		return false
	case "verbinden":
		return d.Section == "verbinden"
	case "detail":
		return false
	}
	return true
}

// mcpPageState: Abschnitt und gewählter Zugang aus der Adresse.
func (h *Handler) mcpPageState(r *http.Request, d *MCPAccessData) {
	q := r.URL.Query()
	switch s := q.Get("bereich"); {
	case mcpSections[s]:
		d.Section = s
	case d.LogFilter:
		d.Section = "protokoll"
	default:
		d.Section = "zugaenge"
	}
	if (d.Section == "alle" || d.Section == "protokoll" || d.Section == "bereiche") && !d.IsAdmin {
		d.Section = "zugaenge"
	}
	if id := strings.ToLower(q.Get("zugang")); id != "" {
		for _, list := range [][]mcpToken{d.Tokens, d.All} {
			for i := range list {
				if list[i].ID == id && d.Sel == nil {
					t := list[i]
					d.Sel, d.Section = &t, "detail"
				}
			}
		}
		if d.Sel == nil && !d.ReadErr {
			d.Msg = mcpMsgs["unknown"]
		}
	}
	ctx := r.Context()
	if d.IsAdmin && d.Section == "bereiche" {
		d.Areas = h.mcpAreaList(ctx)
	}
	c := &d.Conn
	c.CanConnect = h.hasPerm(r, permMCPUse) && h.hasPerm(r, permMCPConnect)
	if h.db == nil {
		return
	}
	base := h.mcpPublicBase()
	c.HTTPS = base != ""
	c.Switch = h.appSetting(ctx, keyMCPConnector, "") == "1"
	c.On = h.mcpConnectorOn(ctx) != ""
	if c.HTTPS {
		c.URL = base + "/mcp"
	}
	var until time.Time
	if u := getUser(r); u != nil && u.ID != "" &&
		h.db.QueryRow(ctx, `SELECT expires_at FROM mcp_connect_windows WHERE user_id = $1::uuid AND expires_at > now()`, u.ID).Scan(&until) == nil {
		c.WindowUntil = until.Local().Format("15:04")
	}
}

// attachMCPFrame: Baum und Menüband (nur neuer Rahmen).
func (h *Handler) attachMCPFrame(r *http.Request, d *MCPAccessData) {
	b := &d.BaseData
	if !b.NewFrame {
		return
	}
	l := func(s string) string { return tr(b.Lang, s) }
	f := &areaFrame{Key: "mcp", Acts: h.mcpPageActs(r, d)}
	if areaTreeWanted(r, b) {
		view := "tree"
		if r.URL.Query().Get("baum") == "" && (r.URL.Query().Get("bereich") != "" || d.Sel != nil) {
			view = "detail"
		}
		v := buildMCPTree(d, b.Lang)
		areaTreeHead(&v, "mcp", "/mcp-zugang", l("KI-Zugang (MCP)"), l("KI-Zugang"), "ti-plug-connected", "/mcp-zugang", view)
		v.BackURL = "/mcp-zugang?baum=1"
		f.Tree = &v
	}
	attachAreaFrame(b, f)
}

// buildMCPTree: ohne Datenbank, damit es sich ohne DB prüfen lässt.
func buildMCPTree(d *MCPAccessData, lang string) treeView {
	l := func(s string) string { return tr(lang, s) }
	sel := d.Section
	if d.Sel != nil {
		sel = d.Sel.ID
	}
	leaf := func(id, title, url, icon string) treeLeaf {
		return treeLeaf{ID: id, Title: title, URL: url, Icon: icon, Active: id == sel}
	}
	mine := areaGroup{ID: "g:mine", Name: l("Meine Zugänge"), Icon: "ti-key", URL: "/mcp-zugang?bereich=zugaenge",
		Leaves: []treeLeaf{leaf("zugaenge", l("Übersicht"), "/mcp-zugang?bereich=zugaenge", "ti-list"),
			leaf("loeschen", l("Löschanträge"), "/mcp-zugang?bereich=loeschen", "ti-trash"),
			leaf("aenderungen", l("KI-Änderungen"), setupChangesPath, "ti-arrow-back-up")}}
	for _, t := range d.Tokens {
		if !t.Active() {
			continue // zurückgezogene und abgelaufene stehen nur in der Übersicht
		}
		icon := "ti-key"
		if t.Connector() {
			icon = "ti-plug-connected"
		}
		mine.Leaves = append(mine.Leaves, leaf(t.ID, t.Name, "/mcp-zugang?zugang="+t.ID, icon))
	}
	groups := []areaGroup{
		{ID: "g:neu", Name: l("Einrichten"), Icon: "ti-settings", Leaves: []treeLeaf{
			leaf("verbinden", l("Mit Claude verbinden"), "/mcp-zugang?bereich=verbinden", "ti-plug-connected"),
			leaf("schluessel", l("Zugangsschlüssel anlegen"), "/mcp-zugang?bereich=schluessel", "ti-plus"),
		}},
		mine,
	}
	if d.IsAdmin {
		groups = append(groups, areaGroup{ID: "g:admin", Name: l("Verwaltung"), Icon: "ti-users", Leaves: []treeLeaf{
			leaf("bereiche", l("Bereiche"), "/mcp-zugang?bereich=bereiche", "ti-toggle-right"),
			leaf("alle", l("Alle Zugänge"), "/mcp-zugang?bereich=alle", "ti-users"),
			leaf("protokoll", l("Protokoll"), "/mcp-zugang?bereich=protokoll", "ti-history"),
		}})
	}
	groups = append(groups, areaGroup{ID: "g:ki", Name: l("Vorschläge"), Icon: "ti-sparkles", Leaves: []treeLeaf{
		leaf("vorschlaege", l("KI-Vorschläge"), "/ki-vorschlaege", "ti-sparkles"),
	}})
	return buildAreaTree(areaTreeInput{Groups: groups, SelLeaf: sel})
}

// mcpPageActs: „Neu“ = neuer Zugangsschlüssel; ohne Recht ausgegraut mit Grund.
func (h *Handler) mcpPageActs(r *http.Request, d *MCPAccessData) pageActs {
	b := &d.BaseData
	l := func(s string) string { return tr(b.Lang, s) }
	acts := pageActs{Std: defaultStd(b, tplListe)}
	neu := stdItem{Label: l("Neuer Schlüssel"), Href: "/mcp-zugang?bereich=schluessel"}
	if !h.hasPerm(r, permMCPUse) {
		neu = stdItem{Label: l("Neuer Schlüssel"), Why: stdNoRight(b, permMCPUse)}
	}
	acts.Std.Item[stdNew] = neu
	items := []ribbonItem{
		areaGate(b.Lang, ribbonItem{Key: "mcp-connect", Label: l("Claude verbinden"), Icon: "ti-plug-connected", Href: "/mcp-zugang?bereich=verbinden"},
			areaAct(b.Lang, d.Conn.CanConnect, l("KI-Zugang (MCP): Claude über die Anmeldung verbinden"))),
		{Key: "mcp-deletes", Label: l("Löschanträge"), Icon: "ti-trash", Href: "/mcp-zugang?bereich=loeschen", Count: d.DeletesOpen},
		{Key: "mcp-changes", Label: l("KI-Änderungen"), Icon: "ti-arrow-back-up", Href: setupChangesPath},
		{Key: "mcp-proposals", Label: l("KI-Vorschläge"), Icon: "ti-sparkles", Href: "/ki-vorschlaege", Count: d.Proposals},
		areaGate(b.Lang, ribbonItem{Key: "mcp-areas", Label: l("Bereiche"), Icon: "ti-toggle-right", Href: "/mcp-zugang?bereich=bereiche"},
			areaAct(b.Lang, d.IsAdmin, l("KI-Zugang (MCP) verwalten"))),
		areaGate(b.Lang, ribbonItem{Key: "mcp-log", Label: l("Protokoll"), Icon: "ti-history", Href: "/mcp-zugang?bereich=protokoll"},
			areaAct(b.Lang, d.IsAdmin, l("KI-Zugang (MCP) verwalten"))),
	}
	acts.Band = []ribbonGroup{{Label: l("KI-Zugang"), Items: items}}
	return acts
}

// loadStatMCP: Widget „KI-Zugang“ – nur die eigenen gültigen Zugänge (wie „Meine Zugänge“).
func loadStatMCP(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	var all, conns, soon, deletes, bookings int
	if h.db != nil {
		if !h.Mirror().On {
			if err := mcpRevokeStale(ctx, h.db, uid); err != nil {
				return nil, err
			}
		}
		if err := h.db.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE kind = 'connector'),
			count(*) FILTER (WHERE expires_at < now() + interval '7 days')
			FROM mcp_tokens WHERE user_id = $1::uuid AND revoked_at IS NULL AND expires_at > now()`, uid).Scan(&all, &conns, &soon); err != nil {
			return nil, err
		}
		if err := h.db.QueryRow(ctx, `SELECT count(*) FROM mcp_delete_requests d
			WHERE d.user_id = $1::uuid AND `+mcpDeleteOpenSQL, uid).Scan(&deletes); err != nil {
			return nil, err
		}
		if err := h.db.QueryRow(ctx, `SELECT count(*) FROM mcp_proposals p WHERE p.user_id = $1::uuid AND p.kind = ANY($2) AND `+mcpBookingOpenSQL,
			uid, []string{mcpProposalTime, mcpProposalStock}).Scan(&bookings); err != nil {
			return nil, err
		}
	}
	d := mcpStat(ctxLang(ctx), all, conns, soon)
	if bookings > 0 { // verfallen ebenfalls nach 24 Stunden, dann fehlt die Zeit oder das Material
		d.Sub, d.Alert, d.URL = tr(ctxLang(ctx), "%d Buchungen warten auf Bestätigung", bookings), true, "/ki-vorschlaege"
		if bookings == 1 {
			d.Sub = tr(ctxLang(ctx), "1 Buchung wartet auf Bestätigung")
		}
	}
	if deletes > 0 { // Bestätigen geht vor: Die Anträge verfallen nach 24 Stunden
		d.Sub, d.Alert, d.URL = tr(ctxLang(ctx), "%d Löschanträge warten", deletes), true, "/mcp-zugang?bereich=loeschen"
	}
	return d, nil
}

func mcpStat(lang string, all, conns, soon int) statData {
	d := statData{Value: strconv.Itoa(all), URL: "/mcp-zugang", Color: "green", Sub: tr(lang, "davon %d Verbindungen mit Claude", conns)}
	if soon > 0 {
		d.Sub, d.Alert = tr(lang, "%d laufen in 7 Tagen ab", soon), true
	}
	return d
}

// loadStatMCPSetup: Widget „KI-Änderungen“ – eigene, noch nicht zurückgenommene Änderungen der
// letzten sieben Tage (wie die Seite, nur die eigenen).
func loadStatMCPSetup(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	var week, all int
	if h.db != nil {
		if err := h.db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE created_at > now() - interval '7 days'), count(*)
			FROM mcp_setup_changes WHERE user_id = $1::uuid AND undone_at IS NULL AND after IS NOT NULL
			AND created_at > now() - make_interval(days => $2)`, uid, setupChangeKeep).Scan(&week, &all); err != nil {
			return nil, err
		}
	}
	// Eigene Vorschläge, die noch auf die Übernahme warten.
	var open int
	if h.db != nil {
		if err := h.db.QueryRow(ctx, `SELECT count(*) FROM mcp_proposals WHERE user_id = $1::uuid AND kind = $2
			AND applied_at IS NULL AND expires_at > now()`, uid, mcpProposalSetup).Scan(&open); err != nil {
			return nil, err
		}
	}
	lang := ctxLang(ctx)
	d := statData{Value: strconv.Itoa(week), URL: setupChangesPath, Color: "green",
		Sub: tr(lang, "letzte 7 Tage · %d in 90 Tagen", all)}
	if open > 0 {
		d.Sub, d.Alert, d.URL = tr(lang, "%d Vorschläge warten auf Übernahme", open), true, "/ki-vorschlaege"
	}
	return d, nil
}
