package web

// Seite „Security“ (Verwaltung › Server, /admin/security, Recht system.security nur überall) und der Sammelweg
// für Meldungen der Content-Security-Policy. Zeigt und steuert die Schutzschicht aus security.go; am Spiegel
// nur lesen.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"pdh/internal/core/users"
)

const permSecurity = "system.security"

// secState-Teil für die Meldungen: höchstens secCSPPerMinute je Absender.
type cspRate struct {
	n    int
	from time.Time
}

const (
	secCSPPerMinute       = 30
	secCSPGlobalPerMinute = 600 // alle Absender zusammen
	secCSPFlushEvery      = 60 * time.Second
	secCSPMaxKeys         = 300 // verschiedene Meldungsarten je Tag
	secCSPMaxBody         = 8 << 10
	secJWTMinLen          = 32
)

var secMsgs = map[string]string{
	"saved":   "Gespeichert.",
	"mirror":  "Am Spiegelserver ist das nur lesbar – bitte am aktiven Server ändern.",
	"invalid": "Die Angaben sind nicht gültig.",
	"frame":   "Eine eingetragene Herkunft für die Einbettung ist ungültig (erwartet: https://rechner[:port]).",
	"cors":    "Eine eingetragene Herkunft für CORS ist ungültig (erwartet: https://rechner[:port]).",
	"hosts":   "Ein eingetragener Rechnername ist ungültig.",
	"body":    "Die Größengrenze muss eine Zahl von 0 bis 1024 sein.",
	"days":    "Die Anmeldedauer der Systembenutzer muss eine Zahl von 1 bis 3650 Tagen sein.",
	"error":   "Nicht gespeichert.",

	"admin_home_pw":     "Das Kennwort stimmt nicht. Die Abteilungsgrenze wurde nicht umgeschaltet.",
	"admin_home_same":   "Die Abteilungsgrenze stand schon so.",
	"admin_home_off":    "Die Abteilungsgrenze ist jetzt aus.",
	"admin_home_report": "Die Abteilungsgrenze meldet jetzt nur (nichts wird gesperrt).",
	"admin_home_on":     "Die Abteilungsgrenze ist jetzt an: Administratoren mit Stammabteilung sehen nur diese Abteilung.",

	"smtp_on":      "Die TLS-Prüfung für den Mailversand ist eingeschaltet.",
	"smtp_off":     "Die TLS-Prüfung für den Mailversand ist ausgeschaltet. Das Kennwort kann im Netz mitgelesen werden.",
	"smtp_confirm": "Zum Ausschalten bitte den Haken „Ich weiß, dass …“ setzen.",
}

type secStatusRow struct {
	Level string // ok | warn | bad | info
	Label string
	Note  string
}

// SecurityData: Daten der Seite.
type SecurityData struct {
	BaseData
	Cfg                                  secConfig
	FrameText, CORSText, HostsText       string
	Msg                                  string
	Mirror                               bool
	Rows                                 []secStatusRow
	OwnOrigins                           string
	Exempt                               []string
	CSRFBlocked, CORSDenied, CSPReports7 int64
	CSPTop                               []secCSPRow
	SMTP                                 SMTPCard
	SysDays                              int // Laufzeit der Anmeldung von Systembenutzern in Tagen (auth.system_session_days)
	Uploads                              uploadsSummary
	AdminHome                            AdminHomeCard // Karte „Abteilungsgrenze“ (admin_home_switch.go)
	UnassignedOpen                       bool          // Schalter rights.unassigned_open (unassigned_switch.go)
}

type secCSPRow struct {
	Directive, Blocked string
	Hits               int
}

func (h *Handler) securityRoutes(r chi.Router) {
	r.Get("/admin/security", h.SecurityPage)
	r.Post("/admin/security", h.SecuritySave)
	r.Post("/admin/security/admin-home", h.AdminHomeSwitch) // Schalter der Abteilungsgrenze (admin_home_switch.go)
	r.Post("/admin/security/unassigned-open", h.UnassignedSwitch)
	r.Post(secReportPath, h.CSPReport)
	h.smtpTLSRoutes(r)
}

func (h *Handler) securityAllowed(w http.ResponseWriter, r *http.Request) bool {
	if !h.hasPermEverywhere(r, permSecurity) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	return true
}

// SecurityPage: GET /admin/security.
func (h *Handler) SecurityPage(w http.ResponseWriter, r *http.Request) {
	if !h.securityAllowed(w, r) {
		return
	}
	h.secForget() // die Seite zeigt immer den gespeicherten Stand
	h.cspFlush()  // gesammelte Meldungen sichtbar machen
	d := h.securityData(r)
	if m := secMsgs[r.URL.Query().Get("msg")]; m != "" {
		d.Msg = m
	}
	h.render(w, "security", d)
}

func (h *Handler) securityData(r *http.Request) SecurityData {
	c := h.secCfg()
	d := SecurityData{BaseData: h.baseData(r, "security", "Security", "Security"), Cfg: *c}
	d.Mirror = h.Mirror().On
	d.FrameText, d.CORSText, d.HostsText = strings.Join(c.Frame, "\n"), strings.Join(c.CORS, "\n"), strings.Join(c.Hosts, "\n")
	d.OwnOrigins = strings.Join(h.ownOrigins(c), " ")
	d.Exempt = csrfExemptPaths
	d.CSRFBlocked, d.CORSDenied = h.sec.csrfBlocked.Load(), h.sec.corsDenied.Load()
	d.CSPReports7, d.CSPTop = h.cspSummary(r)
	d.Uploads = h.uploadsStats(r)
	d.AdminHome = h.adminHomeCard(r)
	d.UnassignedOpen = h.db != nil && h.unassignedOpen(r.Context())
	d.Rows = h.securityRows(r, c, d.CSPReports7)
	d.SMTP = h.smtpCard(r.Context())
	d.SysDays = int(h.systemSessionTTL() / (24 * time.Hour))
	return d
}

func (h *Handler) cspSummary(r *http.Request) (int64, []secCSPRow) {
	if h.db == nil {
		return 0, nil
	}
	var total int64
	_ = h.db.QueryRow(r.Context(), `SELECT COALESCE(SUM(hits), 0) FROM security_csp_reports WHERE day >= CURRENT_DATE - 6`).Scan(&total)
	rows, err := h.db.Query(r.Context(), `SELECT directive, blocked, SUM(hits)::int AS n FROM security_csp_reports
		WHERE day >= CURRENT_DATE - 6 GROUP BY directive, blocked ORDER BY n DESC, directive, blocked LIMIT 10`)
	if err != nil {
		return total, nil
	}
	defer rows.Close()
	var out []secCSPRow
	for rows.Next() {
		var x secCSPRow
		if rows.Scan(&x.Directive, &x.Blocked, &x.Hits) == nil {
			out = append(out, x)
		}
	}
	return total, out
}

// securityRows: Zustandsliste. Jede Zeile nennt, was gilt und was zu tun ist.
func (h *Handler) securityRows(r *http.Request, c *secConfig, cspN int64) []secStatusRow {
	lang := h.requestLang(r)
	t := func(s string) string { return tr(lang, s) }
	var rows []secStatusRow
	add := func(level, label, note string, args ...any) {
		rows = append(rows, secStatusRow{level, t(label), tr(lang, note, args...)})
	}

	if requestHTTPS(r) {
		add("ok", "Verbindung über https", "Diese Seite wurde verschlüsselt geladen.")
	} else {
		add("warn", "Verbindung über https", "Diese Seite wurde unverschlüsselt geladen. Ohne https gilt keine HSTS-Vorgabe; Passwörter laufen im Klartext durchs Netz.")
	}
	if c.CSRF {
		add("ok", "Schutz vor Anfragen fremder Seiten (CSRF)", "Schreibende Anfragen aus dem Browser müssen von dieser Seite kommen.")
	} else {
		add("bad", "Schutz vor Anfragen fremder Seiten (CSRF)", "Abgeschaltet (Notbremse). Jede fremde Webseite kann im Namen angemeldeter Personen schreiben. Bald wieder einschalten.")
	}
	switch c.CSP {
	case "enforce":
		add("ok", "Content-Security-Policy", "Die Grundregeln werden durchgesetzt.")
	case "off":
		add("bad", "Content-Security-Policy", "Aus. Auch der Schutz vor fremdem Einbetten fehlt (Clickjacking).")
	case "frame":
		add("ok", "Content-Security-Policy", "Fremdes Einbetten ist gesperrt (nur diese Seite und die eingetragenen Herkünfte); die übrigen Grundregeln werden nur gemeldet.")
	default:
		add("warn", "Content-Security-Policy", "Nur melden: Es wird nichts gesperrt. Verstöße gegen die Grundregeln und fremdes Einbetten werden nur gezählt.")
	}
	switch c.CSPScript {
	case cspScriptOff:
		add("info", "Strenge Skript-Regel", "Aus. Es wird nicht geprüft, wie weit die Seiten ohne Inline-Skripte auskommen.")
	case cspScriptReportAll:
		add("info", "Strenge Skript-Regel", "Nur melden (Skript-Blöcke und Ereignis-Attribute). Es wird nichts gesperrt; Verstöße stehen unten bei script-src-elem und script-src-attr.")
	default:
		add("info", "Strenge Skript-Regel", "Nur melden (Skript-Blöcke). Es wird nichts gesperrt; Verstöße stehen unten bei script-src-elem.")
	}
	switch c.Uploads {
	case "enforce":
		add("ok", "Dateien unter /uploads", "Nur mit Anmeldung und nur, wenn die Person den zugehörigen Vorgang oder Datensatz sehen darf.")
	case "off":
		add("bad", "Dateien unter /uploads", "Aus (Notbremse). Jede Datei ist mit ihrer Adresse ohne Anmeldung abrufbar. Bald wieder einschalten.")
	default:
		add("warn", "Dateien unter /uploads", "Nur melden: Es wird nichts gesperrt. Abrufe ohne Anmeldung oder ohne Sicht werden nur gezählt (Einzelheiten unten).")
	}
	if cspN > 0 {
		add("info", "Meldungen der letzten 7 Tage", "Die Content-Security-Policy hat %d Verstöße gemeldet (Einzelheiten unten).", cspN)
	} else {
		add("ok", "Meldungen der letzten 7 Tage", "Keine Verstöße gegen die Content-Security-Policy gemeldet.")
	}
	if c.HSTS && requestHTTPS(r) {
		add("ok", "HSTS (Browser merkt sich https)", "Wird über https mitgeschickt (180 Tage).")
	} else if !c.HSTS {
		add("info", "HSTS (Browser merkt sich https)", "Aus (Vorgabe). Erst einschalten, wenn alle Zugänge über https laufen.")
	} else {
		add("info", "HSTS (Browser merkt sich https)", "Eingeschaltet; wird nur über https mitgeschickt.")
	}
	if c.HealthAll {
		add("warn", "Adresse /health", "Version und Stand der Migrationen sind für jeden lesbar.")
	} else {
		add("ok", "Adresse /health", "Von außen nur „ok“; Version und Stand nur aus dem eigenen Netz.")
	}
	if len(h.jwtSecret) < secJWTMinLen {
		add("bad", "Schlüssel für Anmeldungen (JWT)", "Der Schlüssel ist kürzer als 32 Zeichen. Bitte in den Server-Einstellungen einen langen Zufallswert setzen.")
	} else {
		add("ok", "Schlüssel für Anmeldungen (JWT)", "Länge in Ordnung.")
	}
	add("info", "Kennwort-Verschlüsselung (bcrypt)", "Kostenfaktor %d (ältere Kennwörter werden bei der nächsten Anmeldung angehoben).", users.PasswordCost)
	add("ok", "Sitzungs-Cookie (HttpOnly, Secure)", "Das Anmelde-Cookie ist für Skripte unsichtbar (HttpOnly) und wird über https nur verschlüsselt gesendet (Secure).")
	if len(c.CORS) == 0 {
		add("ok", "CORS", "Nur die App-Schnittstelle ist für fremde Herkünfte offen; sonst keine CORS-Kopfzeilen.")
	} else {
		add("info", "CORS", "%d eingetragene Herkünfte dürfen die Schnittstellen aus dem Browser aufrufen (ohne Anmeldedaten).", len(c.CORS))
	}
	if c.BodyMB == 0 {
		add("warn", "Größengrenze für Anfragen", "Aus: JSON- und Formularanfragen sind unbegrenzt.")
	} else {
		add("ok", "Größengrenze für Anfragen", "JSON- und Formularanfragen bis %d MB; Dateien und Fotos haben eigene Grenzen.", c.BodyMB)
	}
	add("ok", "Rücksprung-Adressen", "„Zurück“-Adressen werden zentral geprüft; fremde Adressen führen auf die Startseite.")
	return rows
}

// SecuritySave: POST /admin/security.
func (h *Handler) SecuritySave(w http.ResponseWriter, r *http.Request) {
	if foreignSite(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if !h.securityAllowed(w, r) {
		return
	}
	back := func(code string) {
		http.Redirect(w, r, "/admin/security?msg="+url.QueryEscape(code), http.StatusSeeOther)
	}
	if h.Mirror().On || h.db == nil {
		back("mirror")
		return
	}
	_ = r.ParseForm()
	on := func(name string) string {
		if r.FormValue(name) == "on" {
			return "on"
		}
		return "off"
	}
	frame, cors, hosts := secSplitList(r.FormValue("frame_origins")), secSplitList(r.FormValue("cors_origins")), secSplitList(r.FormValue("trusted_hosts"))
	for _, e := range frame {
		if cleanOrigin(e) == "" {
			back("frame")
			return
		}
	}
	for _, e := range cors {
		if cleanOrigin(e) == "" {
			back("cors")
			return
		}
	}
	for _, e := range hosts {
		if cleanHost(e) == "" {
			back("hosts")
			return
		}
	}
	body := strings.TrimSpace(r.FormValue("max_body_mb"))
	if n, err := strconv.Atoi(body); err != nil || n < 0 || n > secMaxBodyMB {
		back("body")
		return
	}
	sysDays := strings.TrimSpace(r.FormValue("system_session_days"))
	if sysDays != "" { // fehlt das Feld (ältere Seite, Skript), bleibt der Wert wie er ist
		if n, err := strconv.Atoi(sysDays); err != nil || n < 1 || n > systemSessionDaysMax {
			back("days")
			return
		}
	}
	csp := r.FormValue("csp_mode")
	if csp != "off" && csp != "report" && csp != "frame" && csp != "enforce" {
		back("invalid")
		return
	}
	// fehlt das Feld (ältere Seite, Skript), bleibt der Modus der Dateien unter /uploads wie er ist
	uploads := r.FormValue("uploads_mode")
	if uploads == "" {
		uploads = h.secCfg().Uploads
	}
	if uploads != "off" && uploads != "report" && uploads != "enforce" {
		back("invalid")
		return
	}
	// fehlt das Feld (ältere Seite, Skript), bleibt die Skript-Regel wie sie ist
	script := r.FormValue("csp_script_mode")
	if script == "" {
		script = h.secCfg().CSPScript
	}
	if script != cspScriptOff && script != cspScriptReport && script != cspScriptReportAll {
		back("invalid")
		return
	}
	health := "intern"
	if r.FormValue("health") == "alle" {
		health = "alle"
	}
	vals := map[string]string{
		keySecCSRF: on("csrf"), keySecCSP: csp, keySecUploads: uploads, keySecScript: script, keySecHSTS: on("hsts"), keySecHealth: health, keySecBodyMB: body,
		keySecFrame: strings.Join(splitOrigins(strings.Join(frame, "\n")), "\n"),
		keySecCORS:  strings.Join(splitOrigins(strings.Join(cors, "\n")), "\n"),
		keySecHosts: strings.Join(splitHosts(strings.Join(hosts, "\n")), "\n"),
	}
	if sysDays != "" {
		vals[systemSessionDaysKey] = sysDays
	}
	// Leitstand-Schalter: „nicht festgelegt“ löscht den Eintrag, damit das bisherige Verhalten bleibt.
	boardKeys := map[string]string{keyBoardPick: "board_pick_without_card", keyBoardPub: "board_public", keyBoardOuter: "board_public_outside"}
	for k, form := range boardKeys {
		if v := secTriState(r.FormValue(form)); v != "" {
			vals[k] = v
		}
	}
	old := h.secCfg()
	// Alles oder nichts: eine Transaktion, damit nach einem Fehler keine halb gespeicherte Schutzschicht bleibt.
	fail := func(err error, k, what string) {
		componentLog("sicherheit").Error().Err(err).Str("schluessel", k).Msg(what)
		h.secForget()
		back("error")
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		fail(err, "", "sicherheitseinstellungen speichern: transaktion")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()
	for k := range boardKeys {
		if _, set := vals[k]; !set {
			if _, err := tx.Exec(r.Context(), `DELETE FROM app_settings WHERE key = $1`, k); err != nil {
				fail(err, k, "sicherheitseinstellung löschen")
				return
			}
		}
	}
	for k, v := range vals {
		if _, err := tx.Exec(r.Context(), `
			INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, NOW())
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`, k, v); err != nil {
			fail(err, k, "sicherheitseinstellung speichern")
			return
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		fail(err, "", "sicherheitseinstellungen speichern: commit")
		return
	}
	h.secForget()
	if u := getUser(r); u != nil {
		componentLog("sicherheit").Info().Str("user", u.ID).Bool("csrf_vorher", old.CSRF).Str("csrf", vals[keySecCSRF]).
			Str("csp", csp).Str("skript_regel", script).Str("uploads", uploads).Msg("sicherheitseinstellungen geändert")
	}
	back("saved")
}

// ── Sammelweg für Meldungen der Content-Security-Policy ─────────────────────

// CSPReport: POST /security/csp-report – ohne Anmeldung (der Browser schickt die Meldung selbst). Gezählt wird
// nur je Tag, verletzter Regel und blockierter Quelle (Rechnername, nie die ganze Adresse). Je Absender höchstens
// 30 Meldungen je Minute, höchstens 300 Arten je Tag, Nachricht höchstens 8 KB; immer 204.
func (h *Handler) CSPReport(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusNoContent)
	if h.db == nil || h.Mirror().On || !h.cspRateOK(r) {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, secCSPMaxBody))
	if err != nil {
		return
	}
	for _, rep := range parseCSPReports(raw) {
		h.cspStore(rep.Directive, rep.Blocked)
	}
}

type cspReport struct{ Directive, Blocked string }

// parseCSPReports: das alte Format {"csp-report": {…}} und die Liste des Report-To-Verfahrens.
func parseCSPReports(raw []byte) []cspReport {
	var out []cspReport
	var legacy struct {
		R struct {
			Eff     string `json:"effective-directive"`
			Viol    string `json:"violated-directive"`
			Blocked string `json:"blocked-uri"`
		} `json:"csp-report"`
	}
	if json.Unmarshal(raw, &legacy) == nil && (legacy.R.Eff != "" || legacy.R.Viol != "") {
		d := legacy.R.Eff
		if d == "" {
			d = legacy.R.Viol
		}
		return []cspReport{{cspDirective(d), cspBlocked(legacy.R.Blocked)}}
	}
	var list []struct {
		Type string `json:"type"`
		Body struct {
			Eff     string `json:"effectiveDirective"`
			Blocked string `json:"blockedURL"`
		} `json:"body"`
	}
	if json.Unmarshal(raw, &list) == nil {
		for i, e := range list {
			if i >= 10 {
				break
			}
			if e.Type == "csp-violation" && e.Body.Eff != "" {
				out = append(out, cspReport{cspDirective(e.Body.Eff), cspBlocked(e.Body.Blocked)})
			}
		}
	}
	return out
}

func cspDirective(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(strings.ToLower(s)), " ")
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || r == '-' || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 || b.Len() > 40 {
		return "unbekannt"
	}
	return b.String()
}

// cspBlocked: Schlüsselwörter (inline, eval, data, blob …) bleiben, Adressen werden auf den Rechnernamen gekürzt.
func cspBlocked(s string) string {
	s = strings.TrimSpace(s)
	switch s {
	case "":
		return "(leer)"
	case "inline", "eval", "data", "blob", "self", "wasm-eval", "trusted-types-policy", "trusted-types-sink":
		return s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		if u != nil && u.Scheme != "" && len(u.Scheme) < 20 {
			return strings.ToLower(u.Scheme) + ":"
		}
		return "(andere)"
	}
	host := strings.ToLower(u.Scheme + "://" + u.Host)
	if len(host) > 80 {
		host = host[:80]
	}
	return host
}

// cspRateOK: je Absender (IPv6 je /64) höchstens secCSPPerMinute und alle zusammen secCSPGlobalPerMinute Meldungen
// je Minute. Der Zähler liegt im Speicher; ein Überlauf der Zuordnung setzt nur ihn zurück, nie die Tabelle.
func (h *Handler) cspRateOK(r *http.Request) bool {
	o, _ := originAddr(r)
	key := o.String()
	if o.Is6() && !o.Is4In6() {
		if p, err := o.Prefix(64); err == nil {
			key = p.String()
		}
	}
	s := &h.sec
	s.cspMu.Lock()
	defer s.cspMu.Unlock()
	now := time.Now()
	if now.Sub(s.cspGlobal.from) > time.Minute {
		s.cspGlobal = cspRate{from: now}
	}
	s.cspGlobal.n++
	if s.cspGlobal.n > secCSPGlobalPerMinute {
		return false
	}
	if s.cspSeen == nil || len(s.cspSeen) > 2000 {
		s.cspSeen = map[string]cspRate{}
	}
	e := s.cspSeen[key]
	if now.Sub(e.from) > time.Minute {
		e = cspRate{from: now}
	}
	e.n++
	s.cspSeen[key] = e
	return e.n <= secCSPPerMinute
}

// cspStore: nur im Speicher sammeln (kein Schreibzugriff je Anfrage); höchstens alle 60 s schreibt ein Hintergrundlauf
// alles gebündelt (cspFlush).
func (h *Handler) cspStore(directive, blocked string) {
	s := &h.sec
	s.cspMu.Lock()
	if s.cspBuf == nil {
		s.cspBuf = map[[2]string]int{}
	}
	k := [2]string{directive, blocked}
	if _, known := s.cspBuf[k]; known || len(s.cspBuf) < secCSPMaxKeys {
		s.cspBuf[k]++
	}
	due := !s.cspFlushing && time.Since(s.cspFlushAt) >= secCSPFlushEvery
	if due {
		s.cspFlushing = true
	}
	s.cspMu.Unlock()
	if due {
		go h.cspFlush()
	}
}

// cspFlush schreibt die gesammelten Meldungen mit einer Anweisung und räumt dabei Tage über 30 Tage weg
// (nie die ganze Tabelle). Neue Arten gibt es je Tag nur bis secCSPMaxKeys, bekannte zählen immer weiter.
func (h *Handler) cspFlush() {
	s := &h.sec
	s.cspMu.Lock()
	buf := s.cspBuf
	s.cspBuf = nil
	s.cspFlushAt = time.Now()
	s.cspMu.Unlock()
	defer func() {
		s.cspMu.Lock()
		s.cspFlushing = false
		s.cspMu.Unlock()
	}()
	if h.db == nil || len(buf) == 0 {
		return
	}
	ds, bs, ns := make([]string, 0, len(buf)), make([]string, 0, len(buf)), make([]int32, 0, len(buf))
	for k, n := range buf {
		ds, bs, ns = append(ds, k[0]), append(bs, k[1]), append(ns, int32(n))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := h.db.Exec(ctx, `
		INSERT INTO security_csp_reports (day, directive, blocked, hits)
		SELECT CURRENT_DATE, n.d, n.b, n.c FROM unnest($1::text[], $2::text[], $3::int[]) AS n(d, b, c)
		 WHERE EXISTS (SELECT 1 FROM security_csp_reports r WHERE r.day = CURRENT_DATE AND r.directive = n.d AND r.blocked = n.b)
		    OR (SELECT count(*) FROM security_csp_reports WHERE day = CURRENT_DATE) < $4
		ON CONFLICT (day, directive, blocked) DO UPDATE SET hits = security_csp_reports.hits + EXCLUDED.hits`, ds, bs, ns, secCSPMaxKeys)
	if err != nil {
		componentLog("sicherheit").Debug().Err(err).Msg("csp-meldungen speichern")
		return
	}
	_, _ = h.db.Exec(ctx, `DELETE FROM security_csp_reports WHERE day < CURRENT_DATE - 30`)
}
