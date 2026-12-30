package web

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"pdh"
)

// Widgets des Cockpits der Core-Einstellungen (Baum und Detail Paket 3a, Aufgabe 12).
// Jedes Widget zeigt den Zustand einer Quelle und führt in deren Abschnitt. Sichtbar ist ein
// Widget nur, wenn die Person den Abschnitt öffnen darf (Perm = "leaf:<blatt>" über
// settingsLeafVisible, cockpitCan in cockpit.go). Die Daten kommen aus den vorhandenen Quellen
// der Seiten (Update-Stand, Datensicherung, Ausfallschutz, Mail, Zertifikate).

// Rechte der Widgets: Blatt im Einstellbaum; Alternativen mit „|“.
const (
	cockpitPermVersion = "leaf:core:updates"
	cockpitPermBackup  = "leaf:nav:backup"
	cockpitPermCluster = "leaf:srv:dr"
	cockpitPermMail    = "leaf:srv:mail"
	cockpitPermPKI     = "leaf:page:pki"
	// cockpitPermLE: Let's-Encrypt-Zertifikate der Server-Einstellungen – Reiter Cloudflare-Tunnel
	// sichtbar und die Karte der Zertifikate erlaubt (certCanManage)
	cockpitPermLE    = "certs:le"
	cockpitPermCerts = cockpitPermPKI + "|" + cockpitPermLE
	// Warnungen: sichtbar, sobald eine der Quellen sichtbar ist; gesammelt wird nur aus erlaubten
	cockpitPermWarnings = cockpitPermVersion + "|" + cockpitPermBackup + "|" + cockpitPermCluster + "|" + cockpitPermMail + "|" + cockpitPermCerts
)

const (
	catCockpitState = "Zustand"
	catCockpitNotes = "Hinweise"
)

var cockpitCategories = []string{catCockpitNotes, catCockpitState}

// Namen der Widgets (auch für „konnte nicht geladen werden“ in den Warnungen).
const (
	ckNameVersion  = "Version & Updates"
	ckNameBackup   = "Letzte Sicherung"
	ckNameCluster  = "Verbund"
	ckNameMail     = "E-Mail-Versand"
	ckNameCerts    = "Zertifikate"
	ckNameWarnings = "Offene Warnungen"
)

var cockpitDefs = []WidgetDef{
	{Type: "cockpit_warnings", Name: ckNameWarnings, icon: "ti-alert-triangle", Category: catCockpitNotes, Size: 4, Perm: cockpitPermWarnings, Refresh: 120,
		Desc: "Was gerade Aufmerksamkeit braucht – gesammelt aus den Bereichen, die du öffnen darfst", load: loadCockpitWarnings},
	{Type: "cockpit_version", Name: ckNameVersion, icon: "ti-download", Category: catCockpitState, Size: 2, Perm: cockpitPermVersion, Refresh: 600,
		Desc: "Installierte Version und ob ein PDH-Update bereitsteht", load: cockpitWidget(cockpitLoadVersion)},
	{Type: "cockpit_backup", Name: ckNameBackup, icon: "ti-database-export", Category: catCockpitState, Size: 2, Perm: cockpitPermBackup, Refresh: 300,
		Desc: "Wann zuletzt gesichert wurde und ob es geklappt hat", load: cockpitWidget(cockpitLoadBackup)},
	{Type: "cockpit_cluster", Name: ckNameCluster, icon: "ti-shield-check", Category: catCockpitState, Size: 2, Perm: cockpitPermCluster, Refresh: 60,
		Desc: "Einzelserver oder Verbund – und ob alle Server erreichbar sind", load: cockpitWidget(cockpitLoadCluster)},
	{Type: "cockpit_mail", Name: ckNameMail, icon: "ti-mail", Category: catCockpitState, Size: 2, Perm: cockpitPermMail, Refresh: 600,
		Desc: "Ob das PDH Mails verschicken kann und über welchen Weg", load: cockpitWidget(cockpitLoadMail)},
	{Type: "cockpit_certs", Name: ckNameCerts, icon: "ti-certificate", Category: catCockpitState, Size: 2, Perm: cockpitPermCerts, Refresh: 600,
		Desc: "Gültige Zertifikate und welche bald ablaufen", load: cockpitWidget(cockpitLoadCerts)},
}

// cockpitLeafOf: Blatt des Einstellbaums je Widget (Verweis in den Abschnitt).
var cockpitLeafOf = map[string]string{
	"cockpit_version": "core:updates",
	"cockpit_backup":  "nav:backup",
	"cockpit_cluster": "srv:dr",
	"cockpit_mail":    "srv:mail",
	"cockpit_certs":   "page:pki",
}

// cockpitSectionHref: Adresse des Abschnitts eines Widgets. „Offene Warnungen“ hat keinen
// eigenen ("" – das wäre das Cockpit selbst); dort verweist jede Warnung auf ihren Abschnitt.
func cockpitSectionHref(typ string) string {
	if l, ok := settingsLeafIndex[cockpitLeafOf[typ]]; ok {
		return l.Href
	}
	return ""
}

// defaultCockpitWidgets: Vorgabe im Programm (ohne eigene Zusammenstellung und ohne
// Firmenvorgabe) – alle sechs Widgets, die Warnungen über die ganze Breite.
func defaultCockpitWidgets() []WidgetInstance {
	out := make([]WidgetInstance, 0, len(cockpitDefs))
	for i, d := range cockpitDefs {
		out = append(out, WidgetInstance{ID: fmt.Sprintf("k%d", i+1), Type: d.Type, Size: d.Size})
	}
	return out
}

// cockpitLine: eine Zeile im Widget. Tone: ok | warn | err | "" (neutral).
type cockpitLine struct{ Label, Value, Tone string }

// cockpitWarn: eine Warnung mit Verweis in den Abschnitt, der sie beheben kann.
type cockpitWarn struct{ Text, Href, Tone string }

// cockpitData: Inhalt eines Cockpit-Widgets (Vorlage cockpit-body).
type cockpitData struct {
	Lines    []cockpitLine
	Warnings []cockpitWarn
	Href     string // Verweis in den Abschnitt
}

// cockpitSource: Quelle eines Widgets – auch für „Offene Warnungen“.
type cockpitSource struct {
	Type, Perm string
	Load       func(h *Handler, ctx context.Context, uid string, can func(string) bool) (cockpitData, error)
}

// cockpitSources: die Quellen der Warnungen (Funktion statt Variable: sonst
// Initialisierungszyklus über cockpitDefs → loadCockpitWarnings).
func cockpitSources() []cockpitSource {
	return []cockpitSource{
		{Type: "cockpit_version", Perm: cockpitPermVersion, Load: cockpitLoadVersion},
		{Type: "cockpit_backup", Perm: cockpitPermBackup, Load: cockpitLoadBackup},
		{Type: "cockpit_cluster", Perm: cockpitPermCluster, Load: cockpitLoadCluster},
		{Type: "cockpit_mail", Perm: cockpitPermMail, Load: cockpitLoadMail},
		{Type: "cockpit_certs", Perm: cockpitPermCerts, Load: cockpitLoadCerts},
	}
}

var cockpitSourceNames = map[string]string{
	"cockpit_version": ckNameVersion, "cockpit_backup": ckNameBackup, "cockpit_cluster": ckNameCluster,
	"cockpit_mail": ckNameMail, "cockpit_certs": ckNameCerts,
}

// cockpitWidget: Lader einer Quelle als Widget-Lader; setzt den Verweis in den Abschnitt.
func cockpitWidget(fn func(*Handler, context.Context, string, func(string) bool) (cockpitData, error)) func(*Handler, context.Context, string, WidgetInstance, func(string) bool) (any, error) {
	return func(h *Handler, ctx context.Context, uid string, inst WidgetInstance, can func(string) bool) (any, error) {
		d, err := fn(h, ctx, uid, can)
		if err != nil {
			return nil, err
		}
		if d.Href == "" {
			d.Href = cockpitSectionHref(inst.Type)
		}
		return d, nil
	}
}

func loadCockpitWarnings(h *Handler, ctx context.Context, uid string, _ WidgetInstance, can func(string) bool) (any, error) {
	// ohne „Zum Abschnitt“: jede Warnung verweist selbst auf die Stelle, an der sie behoben wird
	return h.cockpitWarningsFrom(ctx, uid, can, cockpitSources()), nil
}

// cockpitWarningsFrom: Warnungen aller Quellen, die die Person sehen darf. Eine Quelle ohne Recht
// wird nicht geladen; scheitert eine, steht das als Warnung da (kein Abbruch, kein Fehlertext).
func (h *Handler) cockpitWarningsFrom(ctx context.Context, uid string, can func(string) bool, src []cockpitSource) cockpitData {
	lang := ctxLang(ctx)
	var out cockpitData
	for _, s := range src {
		if !can(s.Perm) {
			continue
		}
		d, err := s.Load(h, ctx, uid, can)
		if err != nil {
			componentLog("system").Warn().Err(err).Str("widget", s.Type).Msg("cockpit-warnungen")
			out.Warnings = append(out.Warnings, cockpitWarn{Text: tr(lang, "%s: konnte nicht geladen werden.", tr(lang, cockpitSourceNames[s.Type])),
				Href: cockpitSectionHref(s.Type), Tone: "err"})
			continue
		}
		for _, w := range d.Warnings {
			if w.Href == "" {
				w.Href = cockpitSectionHref(s.Type)
			}
			out.Warnings = append(out.Warnings, w)
		}
	}
	return out
}

var errCockpitNoDB = errors.New("keine Datenbank")

// cockpitWhen: Zeitpunkt für die Anzeige.
func cockpitWhen(t time.Time) string { return t.Local().Format("02.01.2006 15:04") }

// cockpitLoadVersion: Update-Stand wie der Abschnitt „PDH-Updates“ (loadCoreUpdates).
func cockpitLoadVersion(h *Handler, ctx context.Context, _ string, _ func(string) bool) (cockpitData, error) {
	lang := ctxLang(ctx)
	var c CoreSettingsPageData
	c.applyUpdateCheck(h.loadUpdateCheck(ctx), h.buildCommit, updateBranch())
	installed := pdh.Version()
	c.CurrentVersion = installed
	if c.UpdateAvailable {
		c.LatestVersion, _ = h.availableReleases(ctx)
	}
	if cm := shortCommit(h.buildCommit); cm != "" && cm != "unknown" {
		installed += " (" + cm + ")"
	}
	d := cockpitData{Lines: []cockpitLine{{Label: tr(lang, "Installiert"), Value: installed}}}
	switch {
	case c.NoNewVersion():
		d.Lines = append(d.Lines, cockpitLine{Label: tr(lang, "Update"), Value: tr(lang, "Keine neue Version, nur ein neuerer Zwischenstand")})
	case c.UpdateAvailable:
		d.Lines = append(d.Lines, cockpitLine{Label: tr(lang, "Update"), Value: tr(lang, "Neuer Stand verfügbar"), Tone: "warn"})
		d.Warnings = append(d.Warnings, cockpitWarn{Text: tr(lang, "Ein PDH-Update ist verfügbar."), Tone: "warn"})
	case c.UpdateCheckStale || c.ComparisonStatus == "":
		d.Lines = append(d.Lines, cockpitLine{Label: tr(lang, "Update"), Value: tr(lang, "Noch nicht geprüft")})
	default:
		d.Lines = append(d.Lines, cockpitLine{Label: tr(lang, "Update"), Value: tr(lang, "Aktuell"), Tone: "ok"})
	}
	checked := tr(lang, "nie")
	if s := h.getUpdateSetting(ctx, "update_last_checked_at", ""); s != "" {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			checked = cockpitWhen(t)
		}
	}
	d.Lines = append(d.Lines, cockpitLine{Label: tr(lang, "Letzte Prüfung"), Value: checked})
	if h.getUpdateSetting(ctx, "update_last_check_error", "") != "" { // nur der Hinweis, nie der Wortlaut
		d.Warnings = append(d.Warnings, cockpitWarn{Text: tr(lang, "Die letzte Update-Prüfung ist fehlgeschlagen."), Tone: "warn"})
	}
	return d, nil
}

// cockpitBackupStale: so lange darf die letzte erfolgreiche Sicherung zurückliegen.
const cockpitBackupStale = 7 * 24 * time.Hour

// cockpitLoadBackup: letzter Lauf und letzte erfolgreiche Sicherung (Tabelle backup_runs wie die
// Seite Datensicherung; Wiederherstellungen zählen nicht).
func cockpitLoadBackup(h *Handler, ctx context.Context, _ string, _ func(string) bool) (cockpitData, error) {
	if h.db == nil {
		return cockpitData{}, errCockpitNoDB
	}
	lang := ctxLang(ctx)
	var status, kind *string
	var started, lastOK *time.Time
	err := h.db.QueryRow(ctx, `
		SELECT l.status, l.kind, l.started_at,
		       (SELECT MAX(started_at) FROM backup_runs WHERE status = 'ok' AND kind <> 'restore')
		  FROM (SELECT 1) x
		  LEFT JOIN LATERAL (SELECT status, kind, started_at FROM backup_runs WHERE kind <> 'restore'
		                      ORDER BY started_at DESC LIMIT 1) l ON true`).Scan(&status, &kind, &started, &lastOK)
	if err != nil {
		return cockpitData{}, err
	}
	var d cockpitData
	if status == nil || started == nil {
		d.Lines = append(d.Lines, cockpitLine{Label: tr(lang, "Letzter Lauf"), Value: tr(lang, "keine"), Tone: "warn"})
	} else {
		v, tone := cockpitWhen(*started), "ok"
		if k := backupKindLabels[deref(kind)]; k != "" {
			v += " · " + tr(lang, k)
		}
		switch *status {
		case "running":
			v, tone = v+" · "+tr(lang, "läuft"), ""
		case "ok":
		default:
			v, tone = v+" · "+tr(lang, "fehlgeschlagen"), "err"
			d.Warnings = append(d.Warnings, cockpitWarn{Text: tr(lang, "Die letzte Datensicherung ist fehlgeschlagen."), Tone: "err"})
		}
		d.Lines = append(d.Lines, cockpitLine{Label: tr(lang, "Letzter Lauf"), Value: v, Tone: tone})
	}
	okText, okTone := tr(lang, "keine"), "warn"
	if lastOK != nil {
		okText, okTone = cockpitWhen(*lastOK), "ok"
	}
	if lastOK == nil || time.Since(*lastOK) > cockpitBackupStale {
		okTone = "warn"
		d.Warnings = append(d.Warnings, cockpitWarn{Text: tr(lang, "Seit über 7 Tagen keine erfolgreiche Datensicherung."), Tone: "warn"})
	}
	d.Lines = append(d.Lines, cockpitLine{Label: tr(lang, "Letzte erfolgreiche"), Value: okText, Tone: okTone})
	return d, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// cockpitLoadCluster: Einzelserver oder Verbund (pdh-ha wie das Update im Verbund, updateCluster).
func cockpitLoadCluster(h *Handler, ctx context.Context, _ string, _ func(string) bool) (cockpitData, error) {
	lang := ctxLang(ctx)
	var d cockpitData
	st, cluster, err := h.updateCluster(ctx)
	if err != nil { // eingerichtet, antwortet aber nicht – ein Zustand, kein Ladefehler
		componentLog("system").Warn().Err(err).Msg("cockpit-verbund")
		d.Lines = append(d.Lines, cockpitLine{Label: tr(lang, "Betrieb"), Value: tr(lang, "Ausfallschutz antwortet nicht"), Tone: "err"})
		d.Warnings = append(d.Warnings, cockpitWarn{Text: tr(lang, "Der Ausfallschutz antwortet nicht."), Tone: "err"})
		return d, nil
	}
	if !cluster {
		d.Lines = append(d.Lines, cockpitLine{Label: tr(lang, "Betrieb"), Value: tr(lang, "Einzelserver")})
	} else {
		d.Lines = append(d.Lines, cockpitLine{Label: tr(lang, "Betrieb"), Value: tr(lang, "Verbund"), Tone: "ok"})
		if st.Self.Role != "" {
			d.Lines = append(d.Lines, cockpitLine{Label: tr(lang, "Dieser Server"), Value: st.Self.Role})
		}
		seen := 0
		for _, p := range st.Peers {
			if p.Seen {
				seen++
			}
		}
		tone := "ok"
		if seen < len(st.Peers) {
			tone = "warn"
			d.Warnings = append(d.Warnings, cockpitWarn{Text: tr(lang, "Ein Partner im Verbund ist nicht erreichbar."), Tone: "warn"})
		}
		d.Lines = append(d.Lines, cockpitLine{Label: tr(lang, "Partner"), Value: tr(lang, "%d von %d erreichbar", seen, len(st.Peers)), Tone: tone})
		for i, w := range st.Warnings { // Hinweise des Ausfallschutzes (eigene Texte von pdh-ha)
			if i == 5 {
				break
			}
			if w = strings.TrimSpace(w); w != "" {
				d.Warnings = append(d.Warnings, cockpitWarn{Text: w, Tone: "warn"})
			}
		}
	}
	if h.Mirror().On {
		d.Lines = append(d.Lines, cockpitLine{Label: tr(lang, "Dieser Server"), Value: tr(lang, "Spiegel – nur lesen"), Tone: "warn"})
	}
	return d, nil
}

// cockpitLoadMail: Mailversand eingerichtet? (Mail-Einstellung der Server-Einstellungen)
func cockpitLoadMail(h *Handler, ctx context.Context, _ string, _ func(string) bool) (cockpitData, error) {
	lang := ctxLang(ctx)
	c := h.mailSendConfig()
	var d cockpitData
	if h.mailConfigured() {
		d.Lines = append(d.Lines, cockpitLine{Label: tr(lang, "Versand"), Value: tr(lang, "eingerichtet"), Tone: "ok"})
	} else {
		d.Lines = append(d.Lines, cockpitLine{Label: tr(lang, "Versand"), Value: tr(lang, "nicht eingerichtet"), Tone: "warn"})
		d.Warnings = append(d.Warnings, cockpitWarn{Text: tr(lang, "Der Mailversand ist nicht eingerichtet."), Tone: "warn"})
	}
	way := "SMTP"
	if h.mailViaGraph() {
		way = "Microsoft 365"
	} else if c.Host != "" {
		way += " · " + c.Host
	}
	d.Lines = append(d.Lines, cockpitLine{Label: tr(lang, "Weg"), Value: way})
	if c.From != "" {
		d.Lines = append(d.Lines, cockpitLine{Label: tr(lang, "Absender"), Value: c.From})
	}
	return d, nil
}

// cockpitCertSoon: so früh warnt das Cockpit vor ablaufenden Zertifikaten der Nextcloud.
const cockpitCertSoon = 30 * 24 * time.Hour

// cockpitPKILine: Zeile (und Warnung) der Nextcloud-Zertifikate. Bei einem Lesefehler neutral
// „Stand nicht lesbar“ – nie grün „0 gültig“.
func cockpitPKILine(lang string, active, soon int, err error) (cockpitLine, *cockpitWarn) {
	label := tr(lang, "Zertifikate (Nextcloud)")
	if err != nil {
		return cockpitLine{Label: label, Value: tr(lang, "Stand nicht lesbar")}, nil
	}
	if soon > 0 {
		return cockpitLine{Label: label, Value: tr(lang, "%d gültig", active), Tone: "warn"},
			&cockpitWarn{Text: tr(lang, "%d Zertifikate (Nextcloud) laufen in den nächsten 30 Tagen ab.", soon), Tone: "warn",
				Href: cockpitSectionHref("cockpit_certs")}
	}
	return cockpitLine{Label: label, Value: tr(lang, "%d gültig", active), Tone: "ok"}, nil
}

// cockpitLoadCerts: Zertifikate je Quelle mit eigenem Recht – Nextcloud (pki_web.go) und
// Let's Encrypt der Server-Einstellungen (certs_store.go, Warnung wie der Zertifikats-Alarm).
func cockpitLoadCerts(h *Handler, ctx context.Context, _ string, can func(string) bool) (cockpitData, error) {
	if h.db == nil {
		return cockpitData{}, errCockpitNoDB
	}
	lang := ctxLang(ctx)
	var d cockpitData
	if can(cockpitPermPKI) {
		// eigene Zählung mit Fehlerrückgabe (pkiList schluckt Fehler und endet bei 500 Zeilen);
		// gültig wie pkiCertRow.Active: nicht zurückgezogen, nicht abgelaufen
		var active, soon int
		err := h.db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE revoked_at IS NULL AND not_after >= now()),
			count(*) FILTER (WHERE revoked_at IS NULL AND not_after >= now() AND not_after < now() + $1::interval)
			FROM pki_certificates`, fmt.Sprintf("%d hours", int(cockpitCertSoon.Hours()))).Scan(&active, &soon)
		if err != nil {
			componentLog("zertifikate").Warn().Err(err).Msg("cockpit-zertifikate")
		}
		line, warn := cockpitPKILine(lang, active, soon, err)
		d.Lines = append(d.Lines, line)
		if warn != nil {
			d.Warnings = append(d.Warnings, *warn)
		}
	}
	if can(cockpitPermLE) {
		le := settingsLeafIndex["srv:cloudflare"].Href
		rows, err := h.certList(ctx)
		if err != nil {
			return cockpitData{}, err
		}
		now := time.Now()
		for _, row := range rows {
			v, tone := tr(lang, "noch keines"), ""
			if !row.NotAfter.IsZero() {
				v, tone = tr(lang, "gültig bis %s", row.NotAfter.Local().Format("02.01.2006")), "ok"
			}
			if text, alarm := certAlarm(row, now); alarm {
				tone = "warn"
				d.Warnings = append(d.Warnings, cockpitWarn{Text: text, Tone: "warn", Href: le}) // Text des Zertifikats-Alarms (wie die Mail)
			}
			d.Lines = append(d.Lines, cockpitLine{Label: row.Name, Value: v, Tone: tone})
		}
		if !can(cockpitPermPKI) {
			d.Href = le
		}
	}
	return d, nil
}
