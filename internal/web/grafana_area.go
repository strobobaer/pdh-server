package web

import (
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"pdh/internal/core/grafanadb"
)

// Lager, Bestellungen und Messmittel in Grafana (Migration 800): Die Statistik allein genügt dafür nicht, die Person
// braucht das Recht des Fachbereichs – und sieht nie mehr Abteilungen, als dieses Recht abdeckt. So ist es dicht:
//   - Dashboards nennen nur die Platzhalter-Quellen unten oder „PDH“ (freie Abfrage der Tabellen). Deren Datenbankbenutzer
//     (pdh_stat, pdh_grafana) dürfen nichts davon lesen: Was Grafana am Durchreicher vorbei abfragt (öffentliche Dashboards,
//     Bilder, Alarme), scheitert an der Datenbank – auch bei Dashboards, die jemand mit allen Rechten gebaut hat.
//   - Die Quellen mit Daten (grafanaHiddenDS) setzt nur der Durchreicher ein, bei jeder Abfrage neu nach den Rechten: für
//     die Platzhalter je Bereich und Umfang, für „PDH“ nach den Bereichen, deren Recht die Person überall hat.
//     Nennt ein Aufruf eine davon selbst (Abfrage, Speichern, Pfad), wird er abgelehnt, für jede Person.
//   - Momentaufnahmen tragen die Werte selbst; zum Ansehen zählt das Recht überall (grafana_share.go).

// Rechte für Lager und Bestellungen: Bestellungen zeigen Teile und Bestände, deshalb beide.
var (
	permsStock    = []string{"inventory.view"}
	permsPurchase = []string{"inventory.view", permPurchaseView}
)

// grafanaAreaDef: ein Fachbereich mit Platzhalter-Quelle (ds "" = keine, nur Tabellen für „PDH“) und den Rechten, die alle
// nötig sind; any: dazu mindestens eines davon.
type grafanaAreaDef struct {
	area     grafanadb.Area
	ds, name string
	perms    []string
	label    string
	any      []string
}

const (
	grafanaStock = iota
	grafanaPurchase
	grafanaGauge
	grafanaToolCost
	grafanaAreaCount

	grafanaStockDS    = "pdh-stat-stock"
	grafanaPurchaseDS = "pdh-stat-purchase"
	grafanaGaugeDS    = "pdh-stat-gauge"

	grafanaRawDS     = "pdh-postgres" // „PDH“: die Tabellen, nur mit Bearbeitungsrecht
	grafanaRawDSName = "PDH"

	grafanaHiddenDS     = "pdh-fach-"
	grafanaHiddenDSName = "PDH Fach "
)

var grafanaAreas = [grafanaAreaCount]grafanaAreaDef{
	grafanaStock:    {grafanadb.AreaStock, grafanaStockDS, "PDH Lager", permsStock, "das Lager", nil},
	grafanaPurchase: {grafanadb.AreaPurchase, grafanaPurchaseDS, "PDH Bestellungen", permsPurchase, "Bestellungen", nil},
	grafanaGauge:    {grafanadb.AreaGauge, grafanaGaugeDS, "PDH Messmittel", []string{permGaugesView}, "Kalibrierungen", nil},
	// wie im PDH: Kosten sieht, wer schärft oder bearbeitet (toolingCostSQL), alles mit Arbeitszeit und Stundensatz nur mit
	// tooling.cost_view. In den Tabellen steht beides beieinander, deshalb zählt beides.
	grafanaToolCost: {grafanadb.AreaCost, "", "", []string{permToolingView, permToolingLabor}, "Werkzeugkosten und Stundensätze", []string{permToolingSharpen, permToolingEdit}},
}

// grafanaAreaDashboards: Dashboards, die ohne das Recht des Fachbereichs nichts zeigen; nie am Wandbildschirm.
var grafanaAreaDashboards = map[string]int{grafanaMaterialUID: grafanaStock}

// grafanaAreaRight: May = mindestens für die eigene Abteilung, All = überall.
type grafanaAreaRight struct{ May, All bool }

type grafanaAreaRights [grafanaAreaCount]grafanaAreaRight

// All: nichts in Grafana ist für die Person gesperrt.
func (a grafanaAccess) All() bool {
	for _, r := range a.Area {
		if !r.All {
			return false
		}
	}
	return a.Persons && a.Load
}

// mayDash: darf die Person ein Dashboard eines Fachbereichs öffnen? Andere Dashboards: ja.
func (a grafanaAccess) mayDash(uid string) bool {
	i, ok := grafanaAreaDashboards[strings.ToLower(uid)]
	return !ok || a.Area[i].May
}

func grafanaAreaDash(uid string) bool {
	_, ok := grafanaAreaDashboards[strings.ToLower(uid)]
	return ok
}

func grafanaIsAreaDS(i int, s string) bool {
	return s != "" && strings.EqualFold(s, grafanaAreas[i].ds) || s != "" && strings.EqualFold(s, grafanaAreas[i].name)
}

// grafanaIsHidden: nennt s eine Quelle mit den Daten der Fachbereiche?
func grafanaIsHidden(s string) bool {
	low := strings.ToLower(s)
	return strings.Contains(low, grafanaHiddenDS) || strings.Contains(low, strings.ToLower(grafanaHiddenDSName))
}

// grafanaAreaAccess setzt die Rechte der Fachbereiche und die Abteilung der Person. Ein Lesefehler heißt: kein Recht.
func (h *Handler) grafanaAreaAccess(r *http.Request, a *grafanaAccess) {
	u := getUser(r)
	if !a.View || u == nil || u.ID == "" || h.rbac == nil || h.db == nil {
		return
	}
	need := a.Restricted
	for i, def := range grafanaAreas {
		has := func(p string) bool {
			ok, _ := h.scopeHome(r, p) // mit Stammabteilung eines Administrators: nicht überall
			return ok && h.hasPermEverywhere(r, p)
		}
		all := len(def.any) == 0 || slices.ContainsFunc(def.any, has)
		for _, p := range def.perms {
			all = all && has(p)
		}
		a.Area[i] = grafanaAreaRight{May: all, All: all}
		need = need || (!all && def.ds != "")
	}
	if !need {
		return
	}
	if h.db.QueryRow(r.Context(), `SELECT COALESCE(department_id::text, '') FROM users WHERE id = $1::uuid AND active`, u.ID).Scan(&a.dept) != nil {
		a.dept = ""
	}
	for i, def := range grafanaAreas {
		if a.Area[i].All || a.dept == "" || def.ds == "" { // ohne Platzhalter-Quelle nur überall
			continue
		}
		may := true
		for _, p := range def.perms {
			may = may && h.hasPermIn(r, p, []string{a.dept}) // gilt samt Unterabteilungen
		}
		a.Area[i].May = may
	}
}

// grafanaAreaForUID: Recht des Fachbereichs für eine Person ohne Anfrage (Widgets). Die Zahlen prüft der Durchreicher.
func (h *Handler) grafanaAreaForUID(ctx context.Context, uid string, i int) bool {
	if h.rbac == nil || h.db == nil || uid == "" {
		return false
	}
	var role, dept string
	if h.db.QueryRow(ctx, `SELECT COALESCE(role::text, ''), COALESCE(department_id::text, '') FROM users WHERE id = $1::uuid AND active`, uid).Scan(&role, &dept) != nil {
		return false
	}
	role = h.limitRole(ctx, uid, role)
	for _, p := range grafanaAreas[i].perms {
		if all, _ := h.rbac.Scope(uid, role, p); all || role == "admin" {
			continue
		}
		if dept == "" || !h.rbac.HasPermissionInDepartment(uid, role, p, []string{dept}) {
			return false
		}
	}
	return true
}

var errGrafanaNoArea = errors.New("dafür fehlt dir das Recht des Fachbereichs")

// grafanaAreaSource: Kennung der Quelle mit den Daten, die die Person sehen darf; legt Leserolle und Quelle bei Bedarf an.
func (h *Handler) grafanaAreaSource(ctx context.Context, a grafanaAccess, i int) (string, error) {
	if !a.Area[i].May || grafanaAreas[i].ds == "" {
		return "", errGrafanaNoArea
	}
	dept := ""
	if a.Restricted || !a.Area[i].All {
		if dept = a.dept; dept == "" {
			return "", errGrafanaNoDept
		}
	}
	pw := os.Getenv("PDH_GRAFANA_DB_PASSWORD")
	if pw == "" {
		return "", errors.New("PDH_GRAFANA_DB_PASSWORD fehlt")
	}
	key := strings.ReplaceAll(strings.TrimPrefix(grafanadb.AreaRole(grafanaAreas[i].area, dept), "pdh_fach_"), "_", "-")
	uid := grafanaHiddenDS + key
	return uid, grafanaHiddenSource(ctx, uid, key, grafanaDeptRecheck, func() (string, string, error) {
		return grafanadb.EnsureAreaReader(ctx, h.db, grafanaAreas[i].area, dept, pw)
	})
}

// grafanaRetryPause: so lange wird eine gescheiterte Einrichtung nicht wiederholt (Rechtevergabe auf alle Tabellen).
const grafanaRetryPause = 30 * time.Second

var errGrafanaPause = errors.New("die Einrichtung ist gerade gescheitert, nächster Versuch gleich")

// grafanaFailed: letzte gescheiterte Einrichtung je Quelle, unter grafanaDeptMu.
var grafanaFailed = map[string]time.Time{}

// grafanaHiddenSource richtet Leserolle und Quelle ein, wenn das länger als recheck her ist.
func grafanaHiddenSource(ctx context.Context, uid, key string, recheck time.Duration, ensure func() (role, pw string, err error)) error {
	grafanaDeptMu.Lock() // auch gegen gleichzeitige GRANTs
	defer grafanaDeptMu.Unlock()
	if time.Since(grafanaDeptDone[uid]) < recheck {
		return nil
	}
	if time.Since(grafanaFailed[uid]) < grafanaRetryPause {
		return errGrafanaPause
	}
	role, rolePW, err := ensure()
	if err == nil {
		err = grafanaEnsureSource(ctx, uid, grafanaHiddenDSName+key, role, rolePW)
	}
	if err != nil {
		if ctx.Err() == nil { // ein Abbruch durch den Browser zählt nicht
			grafanaFailed[uid] = time.Now()
		}
		return err
	}
	delete(grafanaFailed, uid)
	grafanaDeptDone[uid] = time.Now()
	return nil
}

// grafanaRawRecheck: Die Leserollen für „PDH“ bekommen Rechte auf alle Tabellen – das ist teurer und ändert sich nur mit einem Update.
const grafanaRawRecheck = time.Hour

// grafanaRawSource: Quelle, über die eine Abfrage an „PDH“ läuft: mit den Tabellen der Bereiche, deren Recht die Person
// überall hat. "" = „PDH“ selbst, das keinen davon kennt.
func (h *Handler) grafanaRawSource(ctx context.Context, a grafanaAccess) (string, error) {
	var areas []grafanadb.Area
	for i, r := range a.Area {
		if r.All {
			areas = append(areas, grafanaAreas[i].area)
		}
	}
	pw := os.Getenv("PDH_GRAFANA_DB_PASSWORD")
	if !a.Edit || len(areas) == 0 || pw == "" {
		return "", nil
	}
	key := strings.ReplaceAll(strings.TrimPrefix(grafanadb.RawRole(areas), "pdh_fach_"), "_", "-")
	uid := grafanaHiddenDS + key
	return uid, grafanaHiddenSource(ctx, uid, key, grafanaRawRecheck, func() (string, string, error) {
		return grafanadb.EnsureRawReader(ctx, h.db, areas, pw)
	})
}

// grafanaAreaState: Einrichtung der Platzhalter-Quellen (sie müssen in Grafana stehen, bevor eine Seite geladen wird).
var grafanaAreaState grafanaSetupState

func (h *Handler) grafanaAreaPlaceholders(ctx context.Context, rawPath string) {
	pw := os.Getenv("PDH_GRAFANA_DB_PASSWORD")
	if pw == "" || !grafanaProxyEnabled() {
		return
	}
	lp := strings.ToLower(rawPath)
	needed := strings.Contains(lp, grafanaMaterialUID) || strings.Contains(lp, grafanaWartungUID)
	grafanaAreaState.run(h, ctx, needed, "grafana: datenquellen der fachbereiche nicht eingerichtet", func(ctx context.Context) error {
		for _, def := range grafanaAreas {
			if def.ds == "" {
				continue
			}
			if err := grafanaEnsureSource(ctx, def.ds, def.name, grafanadb.StatRole, pw); err != nil {
				return err
			}
		}
		return nil
	})
}
