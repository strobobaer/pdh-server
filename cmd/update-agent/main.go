package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pdh/internal/hostnet"
	"pdh/internal/inet"
)

type jobStatus struct {
	Running    bool      `json:"running"`
	Success    bool      `json:"success"`
	Output     string    `json:"output"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	Commit     string    `json:"commit"` // Ziel des Laufs (--commit/--rollback), sonst leer
	Op         string    `json:"op"`     // Art: install[_norestart], rollback[_norestart], finish; leer = ohne Schalter
}

type updateAgent struct {
	dr        drState                                                                   // Ausfallschutz (dr.go), eigener Mutex
	drApply   func(context.Context, drConfig) (bool, error)                             // nil = drApplyPostgres
	drSysID   func(context.Context) (string, error)                                     // nil = psql (dr_owner.go)
	drTLI     func(context.Context) uint32                                              // nil = psql (dr_timeline.go)
	drProbe   func(context.Context) (drPG, error)                                       // nil = psql (dr_guard.go)
	drRefresh func(context.Context, drConfig) error                                     // nil = drRefreshScript
	drPlain   func() error                                                              // nil = drPlainScript (dr_rollback.go)
	drPartner func(context.Context) bool                                                // nil = pdh-ha-Status (dr_timeline.go)
	ha        haJob                                                                     // pdh-ha-Installation (ha.go)
	haRun     func(context.Context, string, map[string]string, io.Writer) error         // nil = hostCommandEnv
	valkey    haJob                                                                     // Valkey installieren/entfernen (valkey.go)
	valkeyRun func(context.Context, string, map[string]string, string, io.Writer) error // nil = hostCommandEnv
	vault     vaultRuntime                                                              // Kennwort-Tresor (vault.go)
	// Valkey einstellen (valkey_tune.go): Pfade, leer = Betrieb
	valkeyConfPath, valkeyUnitPath, valkeyHistPath, meminfoPath, valkeyPendingPath string

	ncLoad      ncLoadState                                                      // Nextcloud-Werte der Serverauslastung (nextcloud_load.go)
	ncLoadRun   func(context.Context, string, map[string]string) ([]byte, error) // nil = hostCommandEnv
	ncStatePath string                                                           // "" = <drStateDir>/nextcloud-load.json
	esppdh      esppdhJob                                                        // ESPHome-Einrichtung (esppdh.go)
	esppdhRun   func(context.Context, string, map[string]string) (string, error) // nil = hostCommandEnv (esppdh.go)

	tsMu  sync.Mutex                                                        // „tailscale serve“ einrichten (tailscale.go), immer nur einmal
	tsRun func(ctx context.Context, args ...string) ([]byte, []byte, error) // nil = tailscale am Server; Test-Haken

	netJob      netJob                                                           // Netzwerk dieses Servers (net.go)
	netStateDir string                                                           // "" = /var/lib/pdh-net
	netRun      func(context.Context, string, map[string]string) (string, error) // nil = hostCommandEnv
	netCollect  func(context.Context) hostnet.Summary                            // nil = hostnet.Collect über a.run
	netProbe    func(ctx context.Context, server string) error                   // nil = hostnet.ProbeDNS

	inetRoot  string                                                                     // "" = Betrieb; Ordner statt / in Tests (internet.go)
	inetProbe func(context.Context, inetProbeReq) ([]inet.Result, error)                 // nil = eigener Prozess
	inetHAFn  func(ctx context.Context, method, path string, body, out any) (int, error) // nil = pdh-ha am Socket (nur Internetzugang)
	inetDraft inetDraft                                                                  // geprüfte, noch nicht angewendete Proxy-Angaben (nur im Speicher)

	mountUnitShow func(context.Context) (string, error) // nil = „systemctl show pdh -p User -p Group“ (mounts.go)

	vmu            sync.Mutex                                            // Versionsordner und Zeiger (esppdh_versions.go)
	esphomeVersion func(ctx context.Context, bin string) (string, error) // nil = „bin version“ ausführen; Test-Haken
	esppdhBusy     func(ctx context.Context) bool                        // nil = läuft eine Einrichtung? (systemd); Test-Haken

	mu      sync.RWMutex
	status  jobStatus
	token   string
	repoDir string
	logDir  string                                                                                      // "" = /var/log; Test-Haken
	logRun  func(ctx context.Context, name string, args ...string) (io.ReadCloser, func() error, error) // nil = exec; Test-Haken
	mode    string
	project string
	envOwn  bool // der Agent hat seine eigene Umgebungsdatei (agentenv.go): die .env des PDH liefert nur noch agentEnvKeysFromPDH

	updateRun func(args []string) // nil = runUpdate (install_update.sh); Test-Haken

	win       winRuntime                                                // Wartungsfenster (window.go)
	sj        jobRuntime                                                // Update auf dem Einzelserver (job.go)
	gitRun    func(ctx context.Context, args ...string) (string, error) // nil = git im repoDir; Test-Haken
	clock     func() time.Time                                          // nil = time.Now; Test-Haken
	freeSpace func(path string) (int64, bool)                           // nil = freeSpaceOS; Test-Haken
	sleep     func(time.Duration)                                       // nil = time.Sleep; Test-Haken
	jobManual bool                                                      // Tests: Schritte des Auftrags von Hand

	certs certRuntime // Zertifikate (certs.go); ohne Nutzung läuft nichts

	os              osRuntime                                                // Betriebssystem-Updates und gemeinsame Sperre (os_update.go)
	osj             osJobRuntime                                             // Auftrag „Betriebssystem“ des Einzelservers (os_job.go)
	osBeforeInstall func()                                                   // Test-Haken: vor dem Umschalten auf „install“ (os_job.go)
	osRun           func(ctx context.Context, action string) ([]byte, error) // nil = systemd-run; Test-Haken
	osCmd           func(name string, args ...string) *exec.Cmd              // nil = exec.Command; Test-Haken
	osUnitActive    func(ctx context.Context, unit string) bool              // nil = systemctl is-active; Test-Haken
	bootID          func() string                                            // nil = /proc/sys/kernel/random/boot_id; Test-Haken
	updRelease      func()                                                   // Sperre des laufenden PDH-Updates (a.mu)
	updGuard        []string                                                 // Einspielschutz für den nächsten Lauf (a.mu)
	osOutDir        string                                                   // Ausgabeordner der Einheiten; leer = /run/pdh-os; Test-Haken
	lockInstall     func() (func(), error)                                   // nil = lockInstallOS (start_lock_linux.go); Test-Haken
	stateWrite      func(path string, v any) error                           // nil = writeStateJSON; Test-Haken

	cfd              cfdRuntime // cloudflared-Update: Auftrag, Zustand, Sperre (cfd_job.go)
	cfdBeforeInstall func()     // Test-Haken: im Schritt „laden“ direkt vor dem Umschalten auf „einspielen“ (cfd_job.go)

	// cloudflared-Update (cfd_*.go): Nähte und Pfade, alle leer = Betrieb
	cfdCmd       func(ctx context.Context, name string, args ...string) ([]byte, error) // nil = exec.CommandContext (LC_ALL=C, 30 s)
	cfdUnit      func(ctx context.Context, c unitCall) ([]byte, error)                  // nil = execUnit
	cfdUsrBin    string                                                                 // "" = /usr/bin/cloudflared
	cfdBinDir    string                                                                 // "" = /usr/local/bin
	cfdGoArch    string                                                                 // "" = runtime.GOARCH
	cfdOutDir    string                                                                 // "" = /run/pdh-cfd
	cfdUnitSeq   atomic.Int64                                                           // Zähler für Einheitsnamen, getrennt von osNewUnit
	cfdAPIBase   string                                                                 // "" = https://api.github.com/repos/cloudflare/cloudflared; nur im Code gesetzt
	cfdDLBase    string                                                                 // "" = https://github.com/cloudflare/cloudflared/releases/download
	cfdHTTP      *http.Client                                                           // nil = eigener Client (Abfrage 20 s, Herunterladen 10 min)
	cfdAllowHost func(host string) bool                                                 // nil = github.com und deren Ablage; gilt nur fürs Herunterladen
	cfdCacheDir  string                                                                 // "" = /var/cache/pdh-updater/cloudflared
	cfdMaxBytes  int64                                                                  // 0 = 100 MB
	cfdPorts     []int                                                                  // Ports von /ready; nil = 20241–20245
	cfdHost      string                                                                 // "" = 127.0.0.1
	cfdPortsOf   func(pid int) ([]int, error)                                           // nil = über /proc (fd, net/tcp, tcp6)
	cfdProcRoot  string                                                                 // "" = /proc
	cfdExeOf     func(pid int) string                                                   // nil = Readlink(<procRoot>/<pid>/exe)

	// Zusatzdienste (svc_*.go): nur neue Versionen melden; Zustand und Nähte, alle leer = Betrieb
	svc          svcRuntime
	svcOps       svcOps        // nil = svcShell (Docker, systemd im Host-Namensraum)
	svcSrc       svcSource     // nil = Registries und GitHub
	svcGoArch    string        // "" = runtime.GOARCH
	svcX         svcExec       // nil = systemd-run außerhalb der Sandbox (svc_exec.go); Test-Haken
	svcAutoDelay time.Duration // Wartezeit vor dem Lauf nach dem PDH-Update; 0 = svcAutoDelayDefault
	svcBackupDir string        // "" = /var/lib/pdh/svc-backup; Test-Haken

	// Terminal zum Linux-Host (term_*.go): Sitzungen und Nähte, alle leer = Betrieb
	term      termRuntime
	termStart func(ctx context.Context, s termSpec) (termProc, error) // nil = termStartSystemd (systemd-run --pty)
	termUser  func(ctx context.Context) (termAccount, error)          // nil = Benutzer der Einheit pdh
	termClock func() time.Time                                        // nil = time.Now
	termTick  time.Duration                                           // 0 = 5 s (Prüftakt der Zeitlimits)
}

type limitedBuffer struct {
	bytes.Buffer
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	originalLength := len(p)
	const outputLimit = 64 * 1024
	remaining := outputLimit - b.Len()
	if remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
		}
		_, _ = b.Buffer.Write(p)
	}
	return originalLength, nil
}

func main() {
	if handled, code := inetCommand(os.Args[1:]); handled { // Prüfung in frischem Prozess (internet.go)
		os.Exit(code)
	}
	token := strings.TrimSpace(os.Getenv("PDH_UPDATE_AGENT_TOKEN"))
	if len(token) < 32 {
		log.Fatal("PDH_UPDATE_AGENT_TOKEN must be at least 32 characters")
	}
	repoDir := strings.TrimSpace(os.Getenv("PDH_UPDATE_REPO_DIR"))
	if repoDir == "" {
		repoDir = "/repo"
	}
	mode := strings.TrimSpace(os.Getenv("PDH_UPDATE_MODE"))
	if mode != "docker" && mode != "systemd" {
		log.Fatal("PDH_UPDATE_MODE must be docker or systemd")
	}
	listen := strings.TrimSpace(os.Getenv("PDH_UPDATE_LISTEN"))
	if listen == "" {
		listen = "127.0.0.1:8091"
	}

	project := strings.TrimSpace(os.Getenv("PDH_COMPOSE_PROJECT_NAME"))
	if project == "" {
		project = "pdh-server"
	}
	agent := &updateAgent{token: token, repoDir: repoDir, mode: mode, project: project, envOwn: setupAgentEnv(mode)}
	if mode == "systemd" {
		agent.loadUpdateStatus() // Ergebnis des letzten Laufs überlebt den Neustart des Agenten
		agent.windowLoad()
		agent.loadOSState()                                // Haken „beim PDH-Update mit aktualisieren“ (os_update.go)
		agent.loadSingleJob()                              // offener Auftrag (Einzelserver) läuft weiter
		go agent.startLockLoop(context.Background())       // liegen gebliebene Startsperre prüfen (start_lock.go)
		agent.loadOSJob()                                  // offener Auftrag „Betriebssystem“ läuft weiter (os_job.go)
		agent.cfdLoad()                                    // offener cloudflared-Auftrag läuft weiter (cfd_job.go)
		agent.svcLoad()                                    // Zusatzdienste: gemerkter Stand der Versionsabfrage (svc_types.go)
		agent.svcResume()                                  // Zusatzdienste: offener Auftrag wird zurückgestellt, ein offener Haken-Lauf wird verworfen (svc_job.go)
		go agent.pruneVersionOrphans(context.Background()) // verwaiste ESPHome-Kandidaten (esppdh_versions.go)
		go agent.netResume(context.Background())           // wartende Netzwerk-Änderung nach Neustart (net.go)
		go agent.inetSyncLoop(context.Background())        // Vermittler zum Proxy auf das Programm dieses Stands bringen (internet_proxy.go)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.Handle("GET /v1/status", agent.authorized(http.HandlerFunc(agent.statusHandler)))
	mux.Handle("POST /v1/update", agent.authorized(http.HandlerFunc(agent.updateHandler)))
	mux.Handle("GET /v1/logs", agent.authorized(http.HandlerFunc(agent.logsHandler)))
	mux.Handle("GET /v1/containers", agent.authorized(http.HandlerFunc(agent.containersHandler)))
	mux.Handle("GET /v1/mounts", agent.authorized(http.HandlerFunc(agent.mountsHandler)))
	mux.Handle("POST /v1/mounts/mount", agent.authorized(http.HandlerFunc(agent.mountHandler)))
	mux.Handle("POST /v1/mounts/unmount", agent.authorized(http.HandlerFunc(agent.unmountHandler)))
	mux.Handle("POST /v1/env/remove", agent.authorized(http.HandlerFunc(agent.envRemoveHandler)))
	mux.Handle("POST /v1/nextcloud/check", agent.authorized(http.HandlerFunc(agent.ncCheckHandler)))
	mux.Handle("POST /v1/nextcloud/update", agent.authorized(http.HandlerFunc(agent.ncUpdateHandler)))
	mux.Handle("GET /v1/nextcloud/status", agent.authorized(http.HandlerFunc(agent.ncStatusHandler)))
	mux.Handle("POST /v1/nextcloud/oidc", agent.authorized(http.HandlerFunc(agent.ncOIDCHandler)))
	mux.Handle("POST /v1/nextcloud/service-account", agent.authorized(http.HandlerFunc(agent.ncServiceHandler)))
	mux.Handle("POST /v1/nextcloud/mail", agent.authorized(http.HandlerFunc(agent.ncMailHandler)))
	mux.Handle("POST /v1/nextcloud/drives", agent.authorized(http.HandlerFunc(agent.ncDrivesHandler)))
	mux.Handle("POST /v1/nextcloud/apps", agent.authorized(http.HandlerFunc(agent.ncAppsHandler)))
	// Zertifikate (Let's Encrypt) ablegen und in nginx einbinden (certs.go)
	mux.Handle("POST /v1/certs/install", agent.authorized(http.HandlerFunc(agent.certInstallHandler)))
	mux.Handle("POST /v1/certs/remove", agent.authorized(http.HandlerFunc(agent.certRemoveHandler)))
	mux.Handle("GET /v1/certs/status", agent.authorized(http.HandlerFunc(agent.certStatusHandler)))
	// Firewall (ufw): Ports des eingebauten MQTT-Brokers nachsehen und öffnen (firewall.go)
	mux.Handle("POST /v1/firewall/ports", agent.authorized(http.HandlerFunc(agent.firewallHandler)))
	// Tailnet-Zugang: „tailscale serve“ für https auf das PDH (tailscale.go)
	mux.Handle("POST /v1/tailscale/serve", agent.authorized(http.HandlerFunc(agent.tailscaleServeHandler)))
	// ESPPDH: Python-Umgebung mit ESPHome einrichten (esppdh.go)
	mux.Handle("POST /v1/esppdh/install", agent.authorized(http.HandlerFunc(agent.esppdhInstallHandler)))
	mux.Handle("GET /v1/esppdh/install", agent.authorized(http.HandlerFunc(agent.esppdhStatusHandler)))
	// ESPPDH: ESPHome-Versionen nebeneinander – umschalten, verwerfen, zurück (esppdh_versions.go)
	mux.Handle("GET /v1/esppdh/versions", agent.authorized(http.HandlerFunc(agent.versionsGetHandler)))
	mux.Handle("POST /v1/esppdh/versions", agent.authorized(http.HandlerFunc(agent.versionsPostHandler)))
	// Netzwerk dieses Servers: Zustand, Adresse fest einstellen bzw. DNS ändern, bestätigen (net.go)
	mux.Handle("GET /v1/net/status", agent.authorized(http.HandlerFunc(agent.netStatusHandler)))
	mux.Handle("POST /v1/net/apply", agent.authorized(http.HandlerFunc(agent.netApplyHandler)))
	mux.Handle("POST /v1/net/confirm", agent.authorized(http.HandlerFunc(agent.netConfirmHandler)))
	// Ausfallschutz – Einzelbetrieb (dr.go)
	if err := agent.drLoad(); err != nil {
		log.Printf("ausfallschutz: state.json nicht lesbar: %v", err)
		agent.drFail("state", fmt.Errorf("Zustand nicht lesbar (Einstellungen im PDH erneut speichern): %w", err))
	}
	mux.Handle("GET /v1/dr/status", agent.authorized(http.HandlerFunc(agent.drStatusHandler)))
	mux.Handle("POST /v1/dr/config", agent.authorized(http.HandlerFunc(agent.drConfigHandler)))
	mux.Handle("POST /v1/dr/run", agent.authorized(http.HandlerFunc(agent.drRunHandler)))
	go agent.drLoop(context.Background())
	// Ausfallschutz mit zwei Servern – pdh-ha (ha.go)
	mux.Handle("POST /v1/ha/install", agent.authorized(http.HandlerFunc(agent.haInstallHandler)))
	mux.Handle("GET /v1/ha/install", agent.authorized(http.HandlerFunc(agent.haInstallStatusHandler)))
	// Zwischenspeicher Valkey: installieren, entfernen, Stand (valkey.go)
	mux.Handle("POST /v1/valkey/install", agent.authorized(http.HandlerFunc(agent.valkeyInstallHandler)))
	mux.Handle("POST /v1/valkey/remove", agent.authorized(http.HandlerFunc(agent.valkeyRemoveHandler)))
	mux.Handle("GET /v1/valkey/install", agent.authorized(http.HandlerFunc(agent.valkeyStatusHandler)))
	mux.Handle("GET /v1/valkey/tuning", agent.authorized(http.HandlerFunc(agent.valkeyTuningHandler)))
	mux.Handle("POST /v1/valkey/tuning", agent.authorized(http.HandlerFunc(agent.valkeyTuneHandler)))
	agent.vaultRoutes(mux) // Kennwort-Tresor (vault.go)
	// Serverauslastung: Werte der Nextcloud auf diesem Server (nextcloud_load.go)
	mux.Handle("GET /v1/nextcloud/load", agent.authorized(http.HandlerFunc(agent.ncLoadHandler)))
	// Update auf dem Einzelserver und Wartungsfenster (job.go, window.go)
	mux.Handle("GET /v1/update/job", agent.authorized(http.HandlerFunc(agent.jobHandler)))
	mux.Handle("POST /v1/update/job/start", agent.authorized(http.HandlerFunc(agent.jobStartHandler)))
	mux.Handle("POST /v1/update/job/abort", agent.authorized(http.HandlerFunc(agent.jobAbortHandler)))
	mux.Handle("POST /v1/os/job/start", agent.authorized(http.HandlerFunc(agent.osJobStartHandler)))
	// Betriebssystem-Updates: Status, Prüfen, Haken (os_update.go)
	mux.Handle("GET /v1/os/status", agent.authorized(http.HandlerFunc(agent.osStatusHandler)))
	mux.Handle("POST /v1/os/check", agent.authorized(http.HandlerFunc(agent.osCheckHandler)))
	mux.Handle("POST /v1/os/config", agent.authorized(http.HandlerFunc(agent.osConfigHandler)))
	mux.Handle("GET /v1/window", agent.authorized(http.HandlerFunc(agent.windowGetHandler)))
	mux.Handle("POST /v1/window", agent.authorized(http.HandlerFunc(agent.windowPostHandler)))
	mux.Handle("DELETE /v1/window/faulty/{commit}", agent.authorized(http.HandlerFunc(agent.windowFaultyDeleteHandler)))
	agent.cfdRoutes(mux)  // cloudflared aktuell halten (cfd_api.go)
	agent.svcRoutes(mux)  // Zusatzdienste: neue Versionen melden (svc_api.go)
	agent.sshRoutes(mux)  // SSH-Zugang über Cloudflare: sshd nur lesen (ssh_api.go)
	agent.termRoutes(mux) // Terminal zum Linux-Host (term_api.go)
	agent.inetRoutes(mux) // Internetzugang: Stammzertifikate und Prüfung (internet.go)
	if mode == "systemd" {
		go agent.termCleanup(context.Background()) // Shells eines früheren Agenten beenden
	}

	server := &http.Server{
		Addr:              listen,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      60 * time.Second, // Einbinden eines Netzlaufwerks kann dauern
	}
	log.Printf("update agent listening on %s in %s mode", listen, mode)
	go agent.valkeyRecover()
	go agent.vaultLoop(context.Background()) // Kennwort-Tresor: aufräumen, sichern, Sperre und Version prüfen
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

func (a *updateAgent) authorized(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		provided := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if len(provided) != len(a.token) || subtle.ConstantTimeCompare([]byte(provided), []byte(a.token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *updateAgent) statusHandler(w http.ResponseWriter, _ *http.Request) {
	a.mu.RLock()
	status := a.status
	a.mu.RUnlock()
	if a.mode == "docker" {
		if dockerStatus, err := a.dockerJobStatus(); err == nil {
			status = dockerStatus
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(status)
}

func (a *updateAgent) updateHandler(w http.ResponseWriter, r *http.Request) {
	// Rumpf ist optional: leer = bisheriges Verhalten (aktueller Stand des Update-Zweigs).
	var req updateRequest
	if r.Body != nil {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
		if len(bytes.TrimSpace(body)) > 0 {
			if err := json.Unmarshal(body, &req); err != nil {
				writeUpdateJSON(w, http.StatusBadRequest, map[string]string{"error": "ungültiger Rumpf"})
				return
			}
		}
	}
	args, err := req.args()
	var guard []string
	if err == nil {
		guard, err = req.guardEnv()
	}
	if err != nil {
		writeUpdateJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if a.mode == "docker" {
		// Docker-Betrieb nur für Testsysteme: gezielter Stand, Zurückdrehen und
		// Trennen von Bau und Neustart gibt es dort nicht.
		if !req.isEmpty() {
			writeUpdateJSON(w, http.StatusBadRequest, map[string]string{"error": "Gezielte Updates gibt es nur bei systemd-Installationen"})
			return
		}
		if status, err := a.dockerJobStatus(); err == nil && status.Running {
			http.Error(w, "update already running", http.StatusConflict)
			return
		}
		a.mu.Lock()
		if a.status.Running {
			a.mu.Unlock()
			http.Error(w, "update already running", http.StatusConflict)
			return
		}
		a.status = jobStatus{Running: true, StartedAt: time.Now().UTC()}
		a.mu.Unlock()
		if err := a.startDockerJob(); err != nil {
			a.mu.Lock()
			a.status = jobStatus{Success: false, Output: err.Error(), FinishedAt: time.Now().UTC()}
			a.mu.Unlock()
			http.Error(w, "could not start update job", http.StatusInternalServerError)
			return
		}
		a.mu.Lock()
		a.status = jobStatus{}
		a.mu.Unlock()
	} else {
		if a.singleJobActive() {
			// Einzelserver-Auftrag (job.go) führt install_update.sh selbst aus
			writeUpdateJSON(w, http.StatusConflict, map[string]string{"error": "Ein Update-Auftrag läuft bereits"})
			return
		}
		// Hält ein anderer Auftrag die gemeinsame Sperre kurz (Prüfung, ESPHome, Netz), wird bis zu
		// 20 s abgewartet (pdh-ha fragt mit 30 s Frist); danach kommt 423 mit dem Besitzer in der Meldung
		// – nie ein 409 ohne Stand, das pdh-ha als eigenen Lauf missdeuten würde.
		var running jobStatus
		var ok bool
		err := a.waitShortLock(r.Context(), updateLockTries, updateLockStep, func() error {
			running, ok = a.startUpdateNew(req.target(), req.op())
			if ok || running.Running {
				return nil
			}
			return newLockBusy(a.lockHolder())
		})
		if err != nil {
			writeUpdateJSON(w, http.StatusLocked, map[string]string{"error": err.Error()})
			return
		}
		if !ok {
			// Art und Ziel des laufenden Laufs: pdh-ha wartet nur auf das eigene Ergebnis
			writeUpdateJSON(w, http.StatusConflict, map[string]string{"error": "Update läuft bereits", "commit": running.Commit, "op": running.Op})
			return
		}
		a.mu.Lock()
		a.updGuard = guard
		a.mu.Unlock()
		go a.runUpdateHook(args)
	}
	writeUpdateJSON(w, http.StatusAccepted, map[string]string{"status": "started"})
}

func (a *updateAgent) startDockerJob() error {
	hostname, err := os.Hostname()
	if err != nil {
		return err
	}
	_ = exec.Command("docker", "rm", "-f", "pdh-update-job").Run()
	command := exec.Command("docker", "run", "--detach", "--name", "pdh-update-job",
		"--volumes-from", hostname,
		"--env", "PDH_UPDATE_MODE=docker",
		"--env", "PDH_COMPOSE_PROJECT_NAME="+a.project,
		"--entrypoint", "/bin/bash", "pdh-updater:local", "/repo/install_update.sh")
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker job start failed: %s: %w", strings.TrimSpace(string(output)), err)
	}
	return nil
}

func (a *updateAgent) dockerJobStatus() (jobStatus, error) {
	status := jobStatus{}
	command := exec.Command("docker", "inspect", "--format",
		"{{.State.Status}}|{{.State.ExitCode}}|{{.State.StartedAt}}|{{.State.FinishedAt}}", "pdh-update-job")
	output, err := command.Output()
	if err != nil {
		return status, err
	}
	fields := strings.Split(strings.TrimSpace(string(output)), "|")
	if len(fields) != 4 {
		return status, fmt.Errorf("unexpected docker job status")
	}
	status.Running = fields[0] == "running" || fields[0] == "created"
	status.Success = fields[0] == "exited" && fields[1] == "0"
	status.StartedAt, _ = time.Parse(time.RFC3339Nano, fields[2])
	status.FinishedAt, _ = time.Parse(time.RFC3339Nano, fields[3])
	logs := exec.Command("docker", "logs", "--tail", "200", "pdh-update-job")
	logOutput := &limitedBuffer{}
	logs.Stdout = logOutput
	logs.Stderr = logOutput
	_ = logs.Run()
	status.Output = logOutput.String()
	return status, nil
}
