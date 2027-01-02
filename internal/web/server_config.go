package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/modules/faults"
	"pdh/pkg/config"
	"pdh/pkg/database"
	"pdh/pkg/logger"
)

// Verwaltung -> Server-Einstellungen: alle Werte, die frueher nur in der
// .env-Datei standen, in der Oberflaeche pflegen. Gespeichert wird in der
// Einstellungsdatei (config.EnvFilePath()); von aussen gesetzte Werte
// (Docker compose, systemd, Shell) haben Vorrang und sind hier nur lesbar.

type envField struct {
	Key, Label, Help, Type, Default string
	Options                         []string // fuer Type "select"
	Secret                          bool
	Restart                         bool // wirkt erst nach Neustart
	Fixed                           bool // nur per Installationsskript (Update-Agent), hier nicht änderbar
}

type envGroup struct {
	Key, Label, Icon, Intro string
	Fields                  []envField
}

var envGroups = []envGroup{
	{"server", "Server", "ti-server", "Adresse und Betriebsart des PDH-Servers.", []envField{
		{Key: "PDH_PUBLIC_URL", Label: "Öffentliche Adresse", Help: "Wie Benutzer das PDH erreichen, z. B. https://pdh.firma.de – für Links in E-Mails und QR-Codes auf Etiketten.", Type: "url"},
		{Key: appURLKey, Label: "Adresse der Web-App", Help: "Zweite Adresse desselben PDH, z. B. https://app.firma.de. Sie öffnet direkt den Startbildschirm (Cockpit). Leer = aus.", Type: "url"},
		{Key: "PDH_SERVER_HOST", Label: "Lauscht auf", Help: "0.0.0.0 = alle Netzwerkkarten, 127.0.0.1 = nur lokal (hinter einem Reverse-Proxy).", Type: "text", Default: "0.0.0.0", Restart: true},
		{Key: "PDH_SERVER_PORT", Label: "Port", Type: "number", Default: "8090", Restart: true},
		{Key: "PDH_SERVER_ENV", Label: "Betriebsart", Help: "production = knappere Protokolle.", Type: "select", Options: []string{"production", "development"}, Default: "development", Restart: true},
	}},
	{"database", "Datenbank", "ti-database", "PostgreSQL-Verbindung. Änderungen werden vor dem Speichern getestet.", []envField{
		{Key: "PDH_DATABASE_HOST", Label: "Server", Type: "text", Default: "localhost", Restart: true},
		{Key: "PDH_DATABASE_PORT", Label: "Port", Type: "number", Default: "5432", Restart: true},
		{Key: "PDH_DATABASE_NAME", Label: "Datenbank", Type: "text", Restart: true},
		{Key: "PDH_DATABASE_USER", Label: "Benutzer", Type: "text", Restart: true},
		{Key: "PDH_DATABASE_PASSWORD", Label: "Passwort", Help: "Nach einer Änderung im PDH-Ordner einmal sudo ./install-update-agent.sh ausführen: Der Update-Agent hat eine eigene Kopie der Zugangsdaten (/etc/pdh/update-agent.env).", Type: "text", Secret: true, Restart: true},
		{Key: "PDH_DATABASE_SSLMODE", Label: "Verschlüsselung (SSL)", Type: "select", Options: []string{"disable", "prefer", "require", "verify-ca", "verify-full"}, Default: "disable", Restart: true},
	}},
	{"security", "Sicherheit", "ti-shield-lock", "Schlüssel für Anmeldung und gespeicherte Passwörter.", []envField{
		{Key: "PDH_AUTH_JWTSECRET", Label: "Anmelde-Schlüssel (JWT)", Help: "Mindestens 32 Zeichen. Ein neuer Schlüssel meldet alle Benutzer ab. Ist der Schlüssel für Portal-Passwörter leer, gilt zusätzlich, was dort steht – auch für ESPPDH-Geräte: Sie behalten ihren Zugang am Broker, brauchen aber vor dem nächsten Bau der Firmware je ein neues MQTT-Kennwort. Das Kennwort der Broker-Verbindung danach neu eintragen – sonst startet der Broker nicht.", Type: "text", Secret: true, Restart: true},
		{Key: "PDH_AUTH_TOKENDURATION", Label: "Anmeldung gültig (Stunden)", Type: "number", Default: "24", Restart: true},
		{Key: "PDH_CREDENTIALS_KEY", Label: "Schlüssel für Portal-Passwörter", Help: "Leer = aus dem Anmelde-Schlüssel abgeleitet. Nach dem ersten Speichern von Portal-Zugangsdaten NICHT mehr ändern – sonst sind sie unlesbar. ESPPDH-Geräte behalten nach einem Wechsel ihren Zugang am Broker, brauchen aber vor dem nächsten Bau der Firmware je ein neues MQTT-Kennwort. Das Kennwort der Broker-Verbindung danach neu eintragen – sonst startet der Broker nicht.", Type: "text", Secret: true},
	}},
	{"mail", "E-Mail", "ti-mail", "E-Mail-Versand, z. B. für den täglichen Bestellvorschlag – über einen SMTP-Server oder Microsoft 365.", []envField{
		{Key: "PDH_MAIL_TRANSPORT", Label: "Versandweg", Help: "smtp = SMTP-Server (Felder unten); graph = Microsoft 365 über die App aus dem Reiter Microsoft 365 (Anwendungsberechtigung Mail.Send) – SMTP-Server, Benutzer und Passwort bleiben dann leer.", Type: "select", Options: []string{"smtp", "graph"}, Default: "smtp"},
		{Key: "PDH_SMTP_HOST", Label: "SMTP-Server", Type: "text"},
		{Key: "PDH_SMTP_PORT", Label: "Port", Help: "Leer = der übliche Port zur Verschlüsselung (starttls 587, tls 465, none 25).", Type: "number"},
		{Key: "PDH_SMTP_TLS", Label: "Verschlüsselung", Help: "starttls = Port 587, tls = Port 465.", Type: "select", Options: []string{"starttls", "tls", "none"}, Default: "starttls"},
		{Key: "PDH_SMTP_INSECURE", Label: "Anmeldung ohne TLS erlauben", Help: "Nur noch ein Übergangswert: Er wird einmalig als Einstellung übernommen; danach zählt allein die Einstellung unter Verwaltung › Server › Security (dort auch der aktuelle Stand und der Knopf zum Einschalten der TLS-Prüfung). Diese Variable zu ändern bewirkt dann nichts mehr.", Type: "bool", Default: "false"},
		{Key: "PDH_SMTP_USER", Label: "Benutzer", Type: "text"},
		{Key: "PDH_SMTP_PASSWORD", Label: "Passwort", Type: "text", Secret: true},
		{Key: "PDH_SMTP_FROM", Label: "Absender", Help: "Bei Microsoft 365 (graph) die Adresse des Postfachs, aus dem gesendet wird.", Type: "email"},
		{Key: "PDH_MAIL_BRIDGE_ADDR", Label: "Mail-Brücke für Nextcloud", Help: "Lokale Adresse, auf der das PDH Mails von Nextcloud annimmt und über den Versandweg oben weitergibt. Nur 127.0.0.1 oder ::1 ist erlaubt. „aus“ schaltet die Brücke ab.", Type: "text", Default: "127.0.0.1:2525", Restart: true},
	}},
	{"copilot", "Copilot (KI)", "ti-brain", "KI-Analyse von Störungen – lokal (Ollama) oder in der Cloud (Anthropic).", []envField{
		{Key: "PDH_COPILOT_BACKEND", Label: "Anbieter", Type: "select", Options: []string{"ollama", "anthropic"}, Default: "ollama", Restart: true},
		{Key: "PDH_COPILOT_OLLAMAURL", Label: "Ollama-Adresse", Type: "url", Default: "http://localhost:11434", Restart: true},
		{Key: "PDH_COPILOT_MODEL", Label: "Ollama-Modell", Type: "text", Default: "llama3.2", Restart: true},
		{Key: "PDH_COPILOT_ANTHROPICKEY", Label: "Anthropic-API-Schlüssel", Type: "text", Secret: true, Restart: true},
		{Key: "PDH_COPILOT_ANTHROPICMODEL", Label: "Anthropic-Modell", Type: "text", Default: "claude-opus-5-5", Restart: true},
		{Key: "PDH_COPILOT_ANTHROPICWORKSPACE", Label: "Anthropic-Workspace-ID", Help: "Nur nötig, wenn der API-Schlüssel keinem Workspace zugeordnet ist (Fehler „anthropic-workspace-id header“). Die ID steht in der Claude Console unter Settings → Workspaces.", Type: "text", Restart: true},
	}},
	{"translate", "Übersetzung", "ti-language", "Dienst für die Live-Übersetzung, die jeder Benutzer im Benutzerstamm einschalten kann.", []envField{
		{Key: "PDH_TRANSLATE_PROVIDER", Label: "Dienst", Help: "auto = DeepL, wenn ein Schlüssel eingetragen ist und DeepL die Sprache kann, sonst der Copilot-Anbieter; deepl = nur DeepL; copilot = nur Copilot (Claude oder Ollama).", Type: "select", Options: []string{"auto", "deepl", "copilot"}, Default: "auto"},
		{Key: "PDH_DEEPL_KEY", Label: "DeepL-API-Schlüssel", Help: "Aus dem DeepL-Konto (Account → API Keys). Schlüssel der kostenlosen API enden auf :fx.", Type: "text", Secret: true},
	}},
	{"microsoft", "Microsoft 365", "ti-brand-windows", "Anmeldung mit Microsoft, Teams-Benachrichtigungen und Organisationsabgleich.", []envField{
		{Key: "PDH_MICROSOFT_TENANT_ID", Label: "Tenant-ID", Type: "text"},
		{Key: "PDH_MICROSOFT_CLIENT_ID", Label: "Client-ID", Type: "text"},
		{Key: "PDH_MICROSOFT_CLIENT_SECRET", Label: "Client-Secret", Type: "text", Secret: true},
		{Key: "PDH_MICROSOFT_REDIRECT_URL", Label: "Redirect-URL", Type: "url"},
		{Key: "PDH_MICROSOFT_TEAMS_SENDER_USER_ID", Label: "Teams: Absender-Benutzer-ID", Type: "text"},
		{Key: "PDH_MICROSOFT_TEAMS_ID", Label: "Teams: Team-ID", Type: "text"},
		{Key: "PDH_MICROSOFT_TEAMS_CHANNEL_ID", Label: "Teams: Kanal-ID", Type: "text"},
	}},
	{"nextcloud", "Nextcloud", "ti-cloud", "Dateiablage, Anmeldung und Deck-Karten in Nextcloud.", []envField{
		{Key: "PDH_NEXTCLOUD_ENABLED", Label: "Nextcloud-Ablage aktiv", Type: "bool", Restart: true},
		{Key: "PDH_NEXTCLOUD_BASEURL", Label: "Nextcloud-Adresse", Type: "url", Restart: true},
		{Key: "PDH_NEXTCLOUD_USERNAME", Label: "Benutzer", Type: "text", Restart: true},
		{Key: "PDH_NEXTCLOUD_PASSWORD", Label: "App-Passwort", Type: "text", Secret: true, Restart: true},
		{Key: "PDH_NEXTCLOUD_ROOTPATH", Label: "Stammordner", Type: "text", Restart: true},
		{Key: "PDH_NEXTCLOUD_SSO_SECRET", Label: "SSO-Schlüssel", Type: "text", Secret: true, Restart: true},
		{Key: "PDH_NEXTCLOUD_DECK_ENABLED", Label: "Deck-Abgleich aktiv", Type: "bool", Restart: true},
		{Key: "PDH_NEXTCLOUD_DECK_BOARD_ID", Label: "Deck: Board-ID", Type: "number", Restart: true},
		{Key: "PDH_NEXTCLOUD_DECK_STACK_TICKETS_ID", Label: "Deck: Stapel Tickets", Type: "number", Restart: true},
		{Key: "PDH_NEXTCLOUD_DECK_STACK_FAULTS_ID", Label: "Deck: Stapel Störungen", Type: "number", Restart: true},
		{Key: "PDH_NEXTCLOUD_DECK_STACK_MAINTENANCE_ID", Label: "Deck: Stapel Wartung", Type: "number", Restart: true},
	}},
	{"faults", "Störungen", "", "Abläufe rund um Störungen.", []envField{
		{Key: "PDH_FAULT_CREATE_TICKET", Label: "Ticket zu jeder Störung anlegen", Help: "Aus = Störungen bleiben ohne Ticket (Standard). An = zu jeder neuen Störung entsteht ein Ticket, sobald sie einer Person oder Gruppe zugewiesen ist.", Type: "bool"},
	}},
	{"cloudflare", "Cloudflare-Tunnel", "ti-cloud-lock", "Das PDH sicher aus dem Internet erreichbar machen – ohne offene Ports in der Firewall. Anleitung und Installationsskript unten.", []envField{
		{Key: "PDH_CLOUDFLARE_TUNNEL_TOKEN", Label: "Tunnel-Token", Help: "Aus dem Cloudflare-Dashboard (Networks → Tunnels → Tunnel → Configure). Der ganze Befehl „cloudflared service install …“ darf eingefügt werden.", Type: "text", Secret: true},
		{Key: "PDH_CLOUDFLARE_HOSTNAME", Label: "Öffentlicher Hostname", Help: "Unter dieser Adresse ist das PDH erreichbar, z. B. pdh.firma.de – wie im Dashboard unter Public Hostname eingetragen.", Type: "text"},
		{Key: "PDH_CLOUDFLARE_ORIGIN", Label: "Ziel im Tunnel", Help: "Wo cloudflared das PDH auf dem Server erreicht – im Dashboard als Service eintragen.", Type: "url", Default: "http://127.0.0.1:8090"},
		{Key: "PDH_CLOUDFLARE_API_TOKEN", Label: "API-Token", Help: "Für DNS, Proxy und Tunnel-Ziele im PDH. Im Cloudflare-Dashboard unter Mein Profil → API-Tokens anlegen, mit den Rechten Zone lesen, DNS bearbeiten, Zonen-Einstellungen bearbeiten und Cloudflare Tunnel bearbeiten – nur für diese Domain.", Type: "text", Secret: true},
		{Key: "PDH_CLOUDFLARE_ZONE", Label: "Domain", Help: "Die Domain bei Cloudflare, z. B. firma.de. Leer = aus dem öffentlichen Hostnamen abgeleitet.", Type: "text"},
	}},
	{"logging", "Protokoll", "ti-file-analytics", "Wie ausführlich das PDH protokolliert. Das Protokoll selbst findest du im Reiter „Protokoll ansehen“.", []envField{
		{Key: "PDH_LOG_LEVEL", Label: "Protokollstufe", Help: "debug = sehr ausführlich (auch statische Dateien), info = Normalbetrieb, warn/error = nur Probleme.", Type: "select", Options: []string{"info", "debug", "warn", "error"}, Default: "info"},
		{Key: "PDH_LOG_REQUESTS", Label: "Seitenaufrufe protokollieren", Help: "all = jede Anfrage mit Benutzer, Dauer und Status; errors = nur fehlerhafte (4xx/5xx).", Type: "select", Options: []string{"all", "errors", "off"}, Default: "all"},
		{Key: "PDH_LOG_RETENTION_DAYS", Label: "Aufbewahrung (Tage)", Type: "number", Default: "14"},
		{Key: "PDH_LOG_DIR", Label: "Protokollordner", Help: "Tagesdateien pdh-JJJJ-MM-TT.jsonl.", Type: "text", Default: "logs"},
	}},
	{"system", "Updates & Sicherung", "ti-refresh", "Update-Agent und Sicherungsordner.", []envField{
		{Key: "PDH_UPDATE_AGENT_URL", Label: "Update-Agent-Adresse", Help: "Setzt install-update-agent.sh. Das PDH liest sie aus seiner .env.", Type: "url", Fixed: true},
		{Key: "PDH_UPDATE_AGENT_TOKEN", Label: "Update-Agent-Token", Help: "Setzt install-update-agent.sh. Das PDH liest das Token aus seiner .env, der Update-Agent aus /etc/pdh/update-agent.env – beide müssen übereinstimmen. Bei „401 Unauthorized“: sudo bash scripts/repair-update-agent-token.sh", Type: "text", Secret: true, Fixed: true},
		{Key: "PDH_BACKUP_DIR", Label: "Sicherungsordner", Type: "text", Default: "backups"},
	}},
}

func envFieldByKey(key string) (envField, bool) {
	for _, g := range envGroups {
		for _, f := range g.Fields {
			if f.Key == key {
				return f, true
			}
		}
	}
	return envField{}, false
}

// SetRestartFunc: main.go stellt den Neustart bereit.
func (h *Handler) SetRestartFunc(fn func()) { h.restartFn = fn }

func (h *Handler) canServerConfig(r *http.Request) bool {
	return h.actorIsAdmin(r) && h.hasPerm(r, "system.server_config")
}

// ── Seite ────────────────────────────────────────────────────

type envFieldView struct {
	envField
	Value      string // nur fuer nicht geheime Felder
	IsSet      bool
	Source     string // env | file | default
	ReadOnly   bool
	StillInEnv bool // in die Datenbank uebernommen, steht aber noch in .env.docker (env_takeover.go)
}

type envGroupView struct {
	Key, Label, Icon, Intro string
	Fields                  []envFieldView
	External                int
	// Übernahme aus .env.docker und Test (env_takeover.go)
	TestWhat     string
	TestRecorded bool
	Test         *envTestResult
	TakeOver     []string // kommt aus der Umgebung, kann in die Datenbank
	Removable    []string // übernommen, steht noch in .env.docker
	EnvStays     []string // muss in der Umgebung bleiben (Docker/Bootstrap)
	CanRemove    bool
}

type ServerConfigData struct {
	BaseData
	Tab            string
	Groups         []envGroupView
	EnvFile        string
	FileWritable   bool
	FileProblem    string // warum nicht beschreibbar (envfile_check.go)
	FileFix        string // Befehl zur Abhilfe am Server
	FileExposed    string // Warnung: für andere Benutzer lesbar
	FileExposedFix string
	RestartPending []string
	PendingImport  []string // Werte in der Datei, noch nicht in der Datenbank
	Undecryptable  []string
	ImportedAt     string
	ImportedCount  int
	CanRestart     bool
	CanLogs        bool
	Msg, Err       string
	CF             *CloudflareView // Reiter „Cloudflare-Tunnel“ (cloudflare_tunnel.go)
	VPN            vpnView         // Reiter „VPN“: WireGuard auf dem Host (vpn.go)
	Unifi          unifiTab        // Reiter „UniFi“: Anbindung an die UDM Pro (certs_lan.go), nur mit system.unifi
	Omada          omadaTab        // Reiter „Omada“: Anbindung an den Omada-Controller (omada_web.go), nur mit system.omada
	SNMP           snmpTab         // Reiter „SNMP“: Zugangsprofile für den Netz-Abgleich (snmp_web.go), nur mit system.snmp
	DR             drView          // Reiter „Ausfallschutz“ (dr.go), nur geladen wenn geöffnet
	Origin         string          // „Du kommst gerade aus“ (widgets/origin_hint.gohtml)
	ESPPDH         esppdhPanel     // Reiter „ESPPDH“ (esppdh_settings.go), nur geladen wenn geöffnet
	Vault          vaultPanel      // Reiter „Kennwort-Tresor“ (vault.go), nur mit vault.view; Stand nur geladen wenn geöffnet
	Cache          cachePanel      // Reiter „Zwischenspeicher“ (cache_valkey.go), nur geladen wenn geöffnet
	InternetCan    bool            // Recht ohne Abteilungsgrenze
	Internet       *inetPanel      // Reiter „Internetzugang“ (internet_access.go)
	AgentReady     bool            // Update-Agent kann .env.docker bereinigen
	NCTheme        ncTheme         // Reiter Nextcloud: Erscheinungsbild übernehmen (nextcloud_theming.go)
	NCAdmin        ncAdminView     // Reiter Nextcloud: Dienstkonto des PDH (nextcloud_admin.go)
	NCMail         ncMailView      // Reiter Nextcloud: Mail-Brücke (mail_bridge.go)
	NCSync         ncSyncView      // Reiter Nextcloud: Abgleich Benutzer, Gruppen, Laufwerke (nextcloud_sync.go)
	TakeOverTotal  int             // Werte aus .env.docker, die noch nicht in der Datenbank sind
	// Reiter „Passwörter“ (password_policy.go)
	PortFallback    *portFallbackView // Start auf anderem Port als eingestellt (listen_port.go)
	Policy          *users.PasswordPolicy
	PasswordPending int
	DataKey         DataKeyStatus // Karte „Datenschlüssel“ (secret_rewrite.go), nur im Reiter „Server“
	Syslog          *syslogStatusView // Karte „Geräte-Meldungen“ (syslog_web.go), nur neuer Rahmen im Reiter „Protokoll“
}

// ActiveTab: der Reiter, den die Seite im neuen Rahmen zeigt (dort gibt es keine Reiterleiste,
// die Reiter sind Blätter im Einstellbaum). Ein bekannter Reiter aus ?tab= gilt, sonst – wie
// klassisch das Skript (recTab: erster Reiter) und der Einstellbaum (srv:server) – die erste
// Gruppe. UniFi, Omada und SNMP gibt es nur mit ihrem Recht.
func (d ServerConfigData) ActiveTab() string {
	switch d.Tab {
	case "branding", "passwords", "vpn", "esppdh", "dr", "cache":
		return d.Tab
	case "internet": // nur im neuen Rahmen
		if d.NewFrame && d.InternetCan {
			return d.Tab
		}
	case "unifi":
		if d.Unifi.Can {
			return d.Tab
		}
	case "omada":
		if d.Omada.Can {
			return d.Tab
		}
	case "snmp":
		if d.SNMP.Can {
			return d.Tab
		}
	case "vault":
		if d.Vault.Can {
			return d.Tab
		}
	default:
		for _, g := range d.Groups {
			if g.Key == d.Tab && d.Tab != "" {
				return d.Tab
			}
		}
	}
	if len(d.Groups) > 0 {
		return d.Groups[0].Key
	}
	return ""
}

func (h *Handler) ServerConfigPage(w http.ResponseWriter, r *http.Request) {
	if !h.canServerConfig(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	q := r.URL.Query()
	path := config.EnvFilePath()
	file, _ := config.ReadEnvFile(path)
	d := ServerConfigData{
		BaseData: h.baseData(r, "server-config", "Server-Einstellungen", "Server"),
		Tab:      q.Get("tab"), EnvFile: path, RestartPending: h.restartPending, CanRestart: h.restartFn != nil, CanLogs: h.canViewLogs(r),
		Msg: q.Get("msg"), Err: q.Get("err"),
	}
	if abs, err := absPath(path); err == nil {
		d.EnvFile = abs
	}
	st := checkEnvFile(path)
	d.FileWritable, d.FileProblem, d.FileFix, d.FileExposed, d.FileExposedFix = st.Writable, st.Problem, st.Fix, st.Exposed, st.ExposedFix
	dbVals := map[string]config.DBSetting{}
	if h.db != nil {
		if v, err := config.LoadDBSettings(r.Context(), h.db); err == nil {
			dbVals = v
		}
	}
	for k := range file {
		if strings.HasPrefix(k, "PDH_") && !config.BootstrapKey(k) && !config.AgentKey(k) && !config.FromProcessEnv(k) {
			if _, ok := dbVals[k]; !ok {
				d.PendingImport = append(d.PendingImport, k)
			}
		}
	}
	sort.Strings(d.PendingImport)
	d.PortFallback = portFallbackHint()
	var firstImport time.Time
	for _, s := range dbVals {
		if s.DecryptErr != nil {
			d.Undecryptable = append(d.Undecryptable, s.Key)
		}
		if s.Source == "env_import" {
			d.ImportedCount++
			if firstImport.IsZero() || s.UpdatedAt.Before(firstImport) {
				firstImport = s.UpdatedAt
			}
		}
	}
	if !firstImport.IsZero() {
		d.ImportedAt = firstImport.Local().Format("02.01.2006 15:04")
	}
	sort.Strings(d.Undecryptable)
	for _, g := range envGroups {
		gv := envGroupViewOf(g)
		for _, f := range g.Fields {
			v := envFieldView{envField: f}
			cur := os.Getenv(f.Key)
			_, inFile := file[f.Key]
			dbv, inDB := dbVals[f.Key]
			switch {
			case config.FromProcessEnv(f.Key):
				v.Source, v.ReadOnly = "env", true
				gv.External++
			case f.Fixed:
				v.Source, v.ReadOnly = "file", true
			case inDB && dbv.DecryptErr == nil:
				v.Source = "db"
			case inFile:
				v.Source = "file"
			default:
				v.Source = "default"
			}
			v.IsSet = cur != ""
			if !f.Secret {
				v.Value = cur
				if v.Value == "" && v.Source == "default" {
					v.Value = f.Default
				}
			}
			gv.Fields = append(gv.Fields, v)
		}
		d.Groups = append(d.Groups, gv)
	}
	d.CF = h.cloudflareView(r.Context())
	d.CF.CanAPI = h.canCloudflare(r)
	d.CF.CanCerts = h.certCanManage(r)      // nur der Knopf – die Karte lädt erst auf Klick
	d.Unifi = h.unifiTabFor(r.Context(), r) // liest nur Einstellungen, fragt das Gerät nicht
	d.Omada = h.omadaTabFor(r.Context(), r) // ebenso: keine Anfrage an den Controller
	d.SNMP = h.snmpTabFor(r.Context(), r)   // liest nur die Profile, fragt kein Gerät
	if d.NewFrame {
		st := h.syslogStatus(r.Context())
		d.Syslog = &st
	}
	if h.db != nil {
		show := ""
		if d.Tab == "vpn" {
			show = q.Get("show")
		}
		vpnMode := h.sortMode(r, "vpn")
		d.VPN = h.vpnLoadView(r.Context(), getUser(r).ID, true, show, vpnMode)
		d.VPN.NewFrame = d.NewFrame
		d.VPN.EventsBar = h.sortBar(r, "vpn", vpnMode, r.URL.Path+"?tab=vpn", "")
		if d.Tab == "vpn" && vpnZipIDsOK(q.Get("zip")) {
			d.VPN.ZipIDs = q.Get("zip")
		}
	}
	if d.Tab == "dr" { // fragt den Update-Agenten – nur wenn der Reiter offen ist
		d.DR = h.drLoadView(r.Context())
		d.DR.NewFrame = d.NewFrame
		d.DR.HA = h.haLoadView(r.Context()) // Betriebsart: pdh-ha über den Socket (ha.go)
		d.DR.HA.NewFrame = d.NewFrame
		if d.DR.HA.Status.Configured {
			d.DR.HA.SwapNote = h.sshSwapNote(r)
		}
		h.maintFillView(r.Context(), &d.DR, time.Now())
		noWin := !h.maintMayWindow(r, permMaintWindow)
		d.DR.HA.NoWindowPerm, d.DR.Single.NoPerm = noWin, noWin
		u := getUser(r)
		d.DR.HA.CanConfirmUpdate, d.DR.HA.CanAbortUpdate = h.maintMayAct(u)
		d.DR.HA.MirrorCan, d.DR.HA.MirrorAdmin = h.maintMayWindow(r, permFileMirror), h.maintMayWindow(r, permFileMirrorAdmin)
	}
	d.Vault.Can = h.vaultMaySee(r)
	if d.Tab == "vault" && d.Vault.Can { // fragt den Update-Agenten – nur wenn der Reiter offen ist
		d.Vault = h.vaultPanelFor(r)
	}
	d.InternetCan = h.inetMay(r)
	if d.Tab == "internet" && d.NewFrame && d.InternetCan { // fragt den Update-Agenten – nur wenn der Reiter offen ist
		d.Internet = h.inetPanelFor(r.Context(), r)
		h.inetProxySuggest(r.Context(), d.Internet)
	}
	if d.Tab == "cache" { // fragt Valkey und den Update-Agenten – nur wenn der Reiter offen ist
		d.Cache = h.cachePanelFor(r.Context())
	}
	if d.Tab == "esppdh" { // ruft „esphome version“ auf – nur wenn der Reiter offen ist
		d.ESPPDH = h.esppdhPanelFor(r.Context())
	}
	h.fillEnvTakeover(r.Context(), &d)
	d.NCTheme = h.nextcloudTheme()
	d.NCAdmin = h.ncAdminViewFor(r.Context())
	d.NCMail = h.ncMailViewFor(r.Context())
	d.NCSync = h.ncSyncViewFor(r.Context(), h.hasPerm(r, permNCSync))
	if h.db != nil {
		p := h.users.Policy(r.Context())
		d.Policy = &p
		_ = h.db.QueryRow(r.Context(), `SELECT COUNT(*) FROM users WHERE active AND must_change_password`).Scan(&d.PasswordPending)
	}
	d.Origin = h.requestOrigin(r).Label(h.requestLang(r))
	if d.ActiveTab() == "server" {
		if h.mayDataKey(r) {
			d.DataKey = h.dataKeyStatus(r.Context())
			d.DataKey.Insecure = h.mailInsecureWarnings()
		}
	}
	h.render(w, "server_config", d)
}

// mayDataKey: Karte „Datenschlüssel“ sehen und bedienen – Server-Einstellungen und das Recht
// „Security“ überall (dieselbe Regel wie die Seite Security: das Format gilt für alle Abteilungen).
func (h *Handler) mayDataKey(r *http.Request) bool {
	return h.canServerConfig(r) && h.hasPermEverywhere(r, permSecurity)
}

// DataKeyWeb: POST /admin/server-config/datakey (action=enable|disable) – Geheimnisse auf das
// neue Format (Unterschlüssel je Zweck) umstellen bzw. zurück auf das alte (secret_rewrite.go).
// Die Arbeit läuft im Hintergrund (startDataKeyJob); die Seite zeigt den Stand.
func (h *Handler) DataKeyWeb(w http.ResponseWriter, r *http.Request) {
	if !h.mayDataKey(r) || h.db == nil {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	on := r.FormValue("action") != "disable"
	if err := h.startDataKeyJob(on, h.chatUserName(r.Context(), getUser(r).ID)); err != nil {
		serverConfigRedirect(w, r, "server", "", err)
		return
	}
	serverConfigRedirect(w, r, "server", "Die Umstellung läuft im Hintergrund – der Stand steht auf dieser Karte.", nil)
}

// ServerConfigImportWeb: POST /admin/server-config/import - Werte aus der
// Einstellungsdatei, die noch nicht in der Datenbank stehen, uebernehmen.
func (h *Handler) ServerConfigImportWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canServerConfig(r) || h.db == nil {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	keys, err := config.ImportEnvFileToDB(ctx, h.db, config.EnvFilePath(), IsSecretSetting)
	if err == nil {
		_, err = config.ApplyDBSettings(ctx, h.db)
	}
	if err != nil {
		serverConfigRedirect(w, r, "server", "", err)
		return
	}
	if len(keys) == 0 {
		serverConfigRedirect(w, r, "server", "Alle Werte der Einstellungsdatei stehen bereits in der Datenbank.", nil)
		return
	}
	for _, k := range keys {
		if f, ok := envFieldByKey(k); ok && f.Restart && !containsStr(h.restartPending, f.Label) {
			h.restartPending = append(h.restartPending, f.Label)
		}
	}
	h.reloadLiveConfig(ctx)
	h.notifyAdmins(ctx, "⚙️ **Server-Einstellungen** aus der .env in die Datenbank übernommen von "+h.chatUserName(ctx, getUser(r).ID)+": "+strings.Join(keys, ", "))
	serverConfigRedirect(w, r, "server", fmt.Sprintf("%d Wert(e) aus der Einstellungsdatei in die Datenbank übernommen; in der Datei auskommentiert (Sicherungskopie *.bak-… daneben).", len(keys)), nil)
}

func serverConfigRedirect(w http.ResponseWriter, r *http.Request, tab, msg string, err error) {
	v := url.Values{"tab": {tab}}
	if err != nil {
		v.Set("err", err.Error())
	} else if msg != "" {
		v.Set("msg", msg)
	}
	http.Redirect(w, r, "/admin/server-config?"+v.Encode(), http.StatusSeeOther)
}

// collectEnvUpdates liest das Formular einer Gruppe und prueft die Werte.
func collectEnvUpdates(r *http.Request, g envGroup) (map[string]string, error) {
	updates := map[string]string{}
	for _, f := range g.Fields {
		if config.FromProcessEnv(f.Key) {
			continue // von aussen vorgegeben
		}
		if f.Fixed {
			continue // nur per Installationsskript (Update-Agent)
		}
		raw, present := r.Form[f.Key]
		val := ""
		if present && len(raw) > 0 {
			val = strings.TrimSpace(raw[len(raw)-1])
		}
		if f.Type == "bool" {
			if r.FormValue(f.Key) == "true" {
				val = "true"
			} else {
				val = "false"
			}
		} else if f.Secret {
			if r.FormValue("clear_"+f.Key) == "1" {
				updates[f.Key] = ""
				continue
			}
			if val == "" {
				continue // leer = unveraendert
			}
		} else if !present {
			continue
		}
		val = normalizeEnvValue(f, val)
		if err := validateEnvValue(f, val); err != nil {
			return nil, err
		}
		if val != os.Getenv(f.Key) {
			updates[f.Key] = val
		}
	}
	return updates, nil
}

func validateEnvValue(f envField, v string) error {
	if strings.ContainsAny(v, "\n\r") {
		return fmt.Errorf("%s: keine Zeilenumbrüche erlaubt", f.Label)
	}
	if v == "" {
		return nil
	}
	switch f.Type {
	case "number":
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("%s: bitte eine Zahl eingeben", f.Label)
		}
		if strings.HasSuffix(f.Key, "_PORT") && (n < 1 || n > 65535) {
			return fmt.Errorf("%s: Port zwischen 1 und 65535", f.Label)
		}
	case "url":
		u, err := url.Parse(v)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("%s: bitte eine vollständige Adresse mit http:// oder https:// eingeben", f.Label)
		}
	case "email":
		if !strings.Contains(v, "@") {
			return fmt.Errorf("%s: bitte eine E-Mail-Adresse eingeben", f.Label)
		}
	case "select":
		for _, o := range f.Options {
			if o == v {
				return nil
			}
		}
		return fmt.Errorf("%s: ungültige Auswahl", f.Label)
	}
	if err := validateCloudflare(f, v); err != nil {
		return err
	}
	if f.Key == "PDH_AUTH_JWTSECRET" && len(v) < 32 {
		return errors.New("Der Anmelde-Schlüssel muss mindestens 32 Zeichen lang sein")
	}
	return nil
}

// ServerConfigSaveWeb: POST /admin/server-config/{group}
func (h *Handler) ServerConfigSaveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canServerConfig(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	key := r.FormValue("group")
	var group *envGroup
	for i := range envGroups {
		if envGroups[i].Key == key {
			group = &envGroups[i]
		}
	}
	if group == nil {
		serverConfigRedirect(w, r, "server", "", errors.New("unbekannter Bereich"))
		return
	}
	updates, err := collectEnvUpdates(r, *group)
	if err == nil {
		err = h.warpAddressErr(r.Context(), updates)
	}
	if err == nil {
		err = h.appAddressErr(h.requestLang(r), updates)
	}
	if err == nil && group.Key == "security" && r.FormValue("new_jwt") == "1" && !config.FromProcessEnv("PDH_AUTH_JWTSECRET") {
		updates["PDH_AUTH_JWTSECRET"] = config.RandomSecret(32)
	}
	if err == nil && group.Key == "database" && len(updates) > 0 && r.FormValue("force") != "1" {
		err = testDBWith(r.Context(), updates)
	}
	if err == nil && group.Key == "server" {
		err = checkListenSettings(h.requestLang(r), updates)
	}
	if err != nil {
		serverConfigRedirect(w, r, group.Key, "", err)
		return
	}
	if len(updates) == 0 {
		serverConfigRedirect(w, r, group.Key, "Keine Änderungen.", nil)
		return
	}
	msg, err := h.applyEnvUpdates(r.Context(), updates, getUser(r).ID)
	serverConfigRedirect(w, r, group.Key, msg, err)
}

// applyEnvUpdates schreibt die Datei, uebernimmt die Werte sofort, soweit
// moeglich, und merkt sich, was erst nach einem Neustart wirkt.
func (h *Handler) applyEnvUpdates(ctx context.Context, updates map[string]string, userID string) (string, error) {
	// Datenbank-Zugang und Schluessel bleiben in der Datei, alles andere
	// liegt in der Datenbank (server_settings).
	fileUpd, dbUpd := map[string]string{}, map[string]string{}
	for k, v := range updates {
		if config.BootstrapKey(k) || h.db == nil {
			fileUpd[k] = v
		} else {
			dbUpd[k] = v
		}
	}
	path := config.EnvFilePath()
	if len(fileUpd) > 0 {
		if err := config.WriteEnvFile(path, fileUpd); err != nil {
			return "", fmt.Errorf("Einstellungsdatei %s nicht beschreibbar: %w", path, err)
		}
		if err := config.ApplyEnvFile(path); err != nil {
			return "", err
		}
	}
	if len(dbUpd) > 0 {
		if err := config.SaveDBSettings(ctx, h.db, dbUpd, IsSecretSetting, "ui", userID); err != nil {
			return "", fmt.Errorf("Speichern in der Datenbank: %w", err)
		}
		if _, err := config.ApplyDBSettings(ctx, h.db); err != nil {
			return "", err
		}
	}
	var keys, restart []string
	for k := range updates {
		keys = append(keys, k)
		if f, ok := envFieldByKey(k); ok && f.Restart {
			restart = append(restart, f.Label)
		}
	}
	sort.Strings(keys)
	sort.Strings(restart)
	for _, l := range restart {
		if !containsStr(h.restartPending, l) {
			h.restartPending = append(h.restartPending, l)
		}
	}
	h.reloadLiveConfig(ctx)
	componentLog("konfiguration").Info().Strs("keys", keys).Str("user", userID).Msg("server-einstellungen geaendert")
	if h.db != nil { // Sicherheits-Hinweis an alle Admins (ohne Werte)
		who := "dem PDH selbst" // ohne Person: automatische Einrichtung
		if userID != "" {
			who = h.chatUserName(ctx, userID)
		}
		h.notifyAdmins(ctx, "⚙️ **Server-Einstellungen geändert** von "+who+": "+strings.Join(keys, ", "))
	}
	msg := fmt.Sprintf("Gespeichert (%d Wert(e)).", len(keys))
	if len(restart) > 0 {
		msg += " Wirksam nach einem Neustart: " + strings.Join(restart, ", ") + "."
	} else {
		msg += " Sofort wirksam."
	}
	return msg, nil
}

// reloadLiveConfig uebernimmt Werte, die ohne Neustart wirken.
func (h *Handler) reloadLiveConfig(ctx context.Context) {
	cfg, err := config.Load()
	if err != nil {
		componentLog("konfiguration").Warn().Err(err).Msg("server-einstellungen: neu laden")
		return
	}
	logger.Init(cfg.Server.Env) // Protokollstufe/-ordner sofort uebernehmen
	h.ConfigureMail(cfg.Mail)
	h.ConfigureUpdates(cfg.Update.AgentURL, cfg.Update.AgentToken, h.buildCommit)
	h.ConfigureMicrosoft(MicrosoftOAuthConfig{
		ClientID: cfg.Microsoft.ClientID, ClientSecret: cfg.Microsoft.ClientSecret, RedirectURL: cfg.Microsoft.RedirectURL,
		TenantID: cfg.Microsoft.TenantID, TeamsSenderUserID: cfg.Microsoft.TeamsSenderUserID,
		TeamsID: cfg.Microsoft.TeamsID, TeamsChannelID: cfg.Microsoft.TeamsChannelID,
	})
	if h.db != nil {
		h.StartPurchaseReportSchedule(ctx)
	}
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// dbConfigWith: aktuelle Datenbank-Einstellungen mit geaenderten Werten.
func dbConfigWith(updates map[string]string) *config.DatabaseConfig {
	get := func(k, def string) string {
		if v, ok := updates[k]; ok {
			return v
		}
		if v := os.Getenv(k); v != "" {
			return v
		}
		return def
	}
	port, _ := strconv.Atoi(get("PDH_DATABASE_PORT", "5432"))
	return &config.DatabaseConfig{
		Host: get("PDH_DATABASE_HOST", "localhost"), Port: port, User: get("PDH_DATABASE_USER", ""),
		Password: get("PDH_DATABASE_PASSWORD", ""), Name: get("PDH_DATABASE_NAME", ""), SSLMode: get("PDH_DATABASE_SSLMODE", "disable"),
	}
}

func testDBWith(ctx context.Context, updates map[string]string) error {
	if err := database.TestConnection(ctx, dbConfigWith(updates)); err != nil {
		return fmt.Errorf("Verbindungstest fehlgeschlagen – nicht gespeichert (%v). Mit „Trotzdem speichern“ lässt sich das übergehen", err)
	}
	return nil
}

// ServerConfigTestWeb: POST /admin/server-config/test/{what} (database|mail) - htmx
func (h *Handler) ServerConfigTestWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canServerConfig(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	what := r.URL.Query().Get("what")
	group := envTestGroup(what)
	record := envTests[group].Record
	ok := func(msg string) {
		if record {
			h.recordEnvTest(r.Context(), group, true, msg)
		}
		fmt.Fprintf(w, `<span style="color:var(--green)"><i class="ti ti-circle-check"></i> %s</span>`, esc(msg))
	}
	fail := func(err error) {
		if record {
			h.recordEnvTest(r.Context(), group, false, err.Error())
		}
		fmt.Fprintf(w, `<span style="color:var(--red)"><i class="ti ti-alert-circle"></i> %s</span>`, esc(err.Error()))
	}
	formValues := func() map[string]string {
		for _, g := range envGroups {
			if g.Key == group {
				if u, err := collectEnvUpdates(r, g); err == nil {
					return u
				}
			}
		}
		return map[string]string{}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	switch what {
	case "microsoft", "nextcloud", "deepl":
		test := map[string]func(context.Context, map[string]string) (string, error){"microsoft": testMicrosoft, "nextcloud": testNextcloud, "deepl": testDeepL}[what]
		if msg, err := test(ctx, formValues()); err != nil {
			fail(err)
		} else {
			ok(msg)
		}
	case "database":
		g := envGroups[1]
		updates, err := collectEnvUpdates(r, g)
		if err != nil {
			fail(err)
			return
		}
		cfg := dbConfigWith(updates)
		if err := database.TestConnection(r.Context(), cfg); err != nil {
			fail(fmt.Errorf("keine Verbindung zu %s:%d/%s: %v", cfg.Host, cfg.Port, cfg.Name, err))
			return
		}
		ok(fmt.Sprintf("Verbindung zu %s:%d/%s als %s erfolgreich.", cfg.Host, cfg.Port, cfg.Name, cfg.User))
	case "mail":
		if !h.mailConfigured() {
			fail(errors.New("E-Mail ist noch nicht vollständig eingerichtet – zuerst speichern"))
			return
		}
		u := getUser(r)
		var to string
		_ = h.db.QueryRow(r.Context(), `SELECT COALESCE(email, '') FROM users WHERE id = $1::uuid`, u.ID).Scan(&to)
		if to == "" {
			fail(errors.New("dein Benutzerkonto hat keine E-Mail-Adresse"))
			return
		}
		if err := h.sendMailBy([]string{to}, "PDH – Testnachricht", "<p>Diese Testnachricht bestätigt, dass der E-Mail-Versand des PDH funktioniert.</p><p>Gesendet "+time.Now().Format("02.01.2006 15:04")+"</p>", u.ID); err != nil {
			fail(err)
			return
		}
		ok("Testnachricht an " + to + " gesendet.")
	case "copilot":
		h.copilotDiagnose(w, r)
	case "cloudflared":
		h.cloudflaredDiagnose(w, r)
	default:
		fail(errors.New("unbekannter Test"))
	}
}

// nextStartValue: Wert und Herkunft, mit denen der Server beim naechsten
// Start laeuft (von aussen gesetzt > Datenbank > Einstellungsdatei).
func (h *Handler) nextStartValue(ctx context.Context, key string) (string, string) {
	if config.FromProcessEnv(key) {
		return os.Getenv(key), "Umgebung (Docker .env.docker, systemd oder Shell)"
	}
	if h.db != nil {
		if vals, err := config.LoadDBSettings(ctx, h.db); err == nil {
			if s, ok := vals[key]; ok {
				if s.DecryptErr != nil {
					return "", "Datenbank – nicht entschlüsselbar (" + s.DecryptErr.Error() + ")"
				}
				return s.Value, "Datenbank"
			}
		}
	}
	if file, err := config.ReadEnvFile(config.EnvFilePath()); err == nil {
		if v, ok := file[key]; ok {
			return v, "Einstellungsdatei"
		}
	}
	return "", "nicht gesetzt"
}

// copilotDiagnose: welcher Anthropic-Schluessel laeuft, woher kommt er, ist
// ein Neustart faellig, und nimmt Anthropic ihn an?
func (h *Handler) copilotDiagnose(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	line := func(icon, color, html string) {
		fmt.Fprintf(w, `<div style="color:%s"><i class="ti %s"></i> %s</div>`, color, icon, html)
	}
	cp := h.faults.Copilot()
	key, src := h.nextStartValue(ctx, "PDH_COPILOT_ANTHROPICKEY")
	ws, _ := h.nextStartValue(ctx, "PDH_COPILOT_ANTHROPICWORKSPACE")
	model, _ := h.nextStartValue(ctx, "PDH_COPILOT_ANTHROPICMODEL")
	fmt.Fprint(w, `<div style="display:flex;flex-direction:column;gap:4px;margin-top:6px">`)
	defer fmt.Fprint(w, `</div>`)
	active := cp.ActiveKeyHint()
	if active == "" {
		active = "keiner (Copilot läuft mit Ollama)"
	}
	line("ti-player-play", "var(--text)", "Läuft gerade mit: <code>"+esc(active)+"</code>")
	line("ti-database", "var(--text)", "Eingestellt: <code>"+esc(faults.MaskAPIKey(key))+"</code> – Quelle: <b>"+esc(src)+"</b>")
	if strings.HasPrefix(src, "Umgebung") && h.db != nil {
		if vals, err := config.LoadDBSettings(ctx, h.db); err == nil {
			if s, ok := vals["PDH_COPILOT_ANTHROPICKEY"]; ok && s.DecryptErr == nil && s.Value != "" && strings.TrimSpace(s.Value) != strings.TrimSpace(key) {
				line("ti-alert-triangle", "var(--amber)", "In der Datenbank steht ein <b>anderer</b> Schlüssel (<code>"+esc(faults.MaskAPIKey(s.Value))+"</code>), er wird aber <b>nicht verwendet</b>: Die Umgebungsvariable hat Vorrang. Den Eintrag <code>PDH_COPILOT_ANTHROPICKEY</code> in <code>.env.docker</code> bzw. der systemd-Unit entfernen und den Server neu starten.")
			}
		}
	}
	if cp.ActiveKeyHint() != "" && key != "" && !cp.SameKey(key) {
		line("ti-refresh-alert", "var(--amber)", "Der eingestellte Schlüssel ist <b>noch nicht aktiv</b> – Server neu starten.")
	}
	if cp.ActiveKeyHint() != "" {
		if msg, err := cp.CheckActive(ctx); err != nil {
			line("ti-alert-circle", "var(--red)", "Aktiver Schlüssel: "+esc(err.Error()))
		} else {
			line("ti-circle-check", "var(--green)", "Aktiver Schlüssel: "+esc(msg))
		}
	}
	if key != "" && !cp.SameKey(key) {
		if msg, err := faults.CheckAnthropicKey(ctx, key, ws, model); err != nil {
			line("ti-alert-circle", "var(--red)", "Eingestellter Schlüssel: "+esc(err.Error()))
		} else {
			line("ti-circle-check", "var(--green)", "Eingestellter Schlüssel: "+esc(msg)+" Nach dem Neustart aktiv.")
		}
	}
	if key == "" && cp.ActiveKeyHint() == "" {
		line("ti-info-circle", "var(--muted)", "Kein Anthropic-Schlüssel hinterlegt.")
	}
}

// ServerRestartWeb: POST /admin/server-config/restart
func (h *Handler) ServerRestartWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canServerConfig(r) || h.restartFn == nil {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	u := getUser(r)
	componentLog("konfiguration").Warn().Str("user", u.ID).Msg("neustart ueber server-einstellungen angefordert")
	if h.db != nil {
		h.notifyAdmins(r.Context(), "🔄 **Server-Neustart** angefordert von "+strings.TrimSpace(u.FirstName+" "+u.LastName)+" – das PDH ist gleich wieder erreichbar.")
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<!doctype html><meta charset="utf-8"><title>Neustart</title>
<body style="font-family:system-ui,sans-serif;display:flex;align-items:center;justify-content:center;height:100vh;margin:0;background:#0f172a;color:#e2e8f0">
<div style="text-align:center"><h2>PDH startet neu …</h2><p id="s">Bitte einen Moment Geduld.</p></div>
<script>
let n=0;function p(){fetch('/health',{cache:'no-store'}).then(r=>{if(r.ok&&n>2){location.href='/admin/server-config?msg='+encodeURIComponent('Neustart abgeschlossen.')}else{n++;setTimeout(p,1500)}}).catch(()=>{n++;setTimeout(p,1500)})}
setTimeout(p,2500);
</script>`)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	go func() {
		time.Sleep(700 * time.Millisecond)
		h.restartFn()
	}()
}

func absPath(p string) (string, error) {
	if strings.HasPrefix(p, "/") {
		return p, nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return p, err
	}
	return wd + string(os.PathSeparator) + p, nil
}

// IsSecretSetting: geheimer Wert laut Katalog (bzw. Namens-Heuristik).
func IsSecretSetting(key string) bool {
	if f, ok := envFieldByKey(key); ok {
		return f.Secret
	}
	return config.SecretKey(key)
}

// envGroupViewOf: Kopf einer Einstellungsgruppe (ohne Felder). Die Gruppe „Störungen“ trägt das
// Symbol der Vorgangsart aus dem Register.
func envGroupViewOf(g envGroup) envGroupView {
	icon := g.Icon
	if g.Key == "faults" {
		icon = recordIcon("fault")
	}
	return envGroupView{Key: g.Key, Label: g.Label, Icon: icon, Intro: g.Intro}
}
