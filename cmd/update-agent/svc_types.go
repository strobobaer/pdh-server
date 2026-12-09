package main

// Updates der Zusatzdienste: Typen, Zustand (svc-state.json, svc-job.json) und die Nähte zu Docker, Systemd und
// den Registries. Alles, was nach außen greift, steht hinter svcOps und svcSource – Tests setzen Attrappen ein
// (svc_fake_test.go), es läuft nie ein echtes Docker und nie ein Netzzugriff.

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

const lockService = "Dienst-Update"

// Arten des Updates je Dienst.
const (
	svcArtScript   = "pdh-script" // vom PDH installierter Container: Update über das Installationsskript
	svcArtCompose  = "compose"    // Container eines Compose-Projekts: nur dieser Dienst
	svcArtBinary   = "binary"     // Programm (Ollama)
	svcArtReportOn = "nur-melden" // alles andere: nur Anzeige
)

// Ausgänge eines Auftrags.
const (
	svcOutOK       = "ok"
	svcOutBack     = "zurueck"        // Update gescheitert, vorige Version wieder in Betrieb
	svcOutBroken   = "gestoert"       // Update gescheitert und der Rückfall hat nicht geklappt
	svcOutUnclear  = "unklar"         // Agent wurde währenddessen neu gestartet
	svcOutFailed   = "fehlgeschlagen" // vor dem Austausch abgebrochen, nichts verändert
	svcOutRollback = "zurueckgesetzt" // „Zurück zur vorigen Version“ ausgeführt
)

// Schritte.
const (
	svcStepCheck   = "pruefen"
	svcStepBackup  = "sichern"
	svcStepSwap    = "austauschen"
	svcStepVerify  = "verifizieren"
	svcStepRevert  = "rueckfall"
	svcStepRestore = "zuruecksetzen"
)

var svcStepTexts = map[string]string{
	svcStepCheck:   "Prüfe und lade die neue Version",
	svcStepBackup:  "Sichere die Daten",
	svcStepSwap:    "Tausche die Version aus",
	svcStepVerify:  "Prüfe, ob der Dienst läuft",
	svcStepRevert:  "Stelle die vorige Version wieder her",
	svcStepRestore: "Setze auf die vorige Version zurück",
}

// svcMount: ein eingehängter Ordner oder ein Volume eines Containers.
type svcMount struct {
	Type   string `json:"type"` // volume | bind
	Name   string `json:"name"`
	Source string `json:"source"`
	Dest   string `json:"dest"`
	RW     bool   `json:"rw"`
	SHA    string `json:"sha,omitempty"` // SHA-256 des Archivs (nur im Manifest der Sicherung)
}

// svcContainer: der für das Update nötige Teil von „docker inspect“. Umgebungsvariablen werden nie mitgenommen
// (außer dem Port von Grafana, siehe EnvPort) – sie enthalten Kennwörter.
type svcContainer struct {
	Name          string
	Image         string // Config.Image, wie angelegt
	ImageID       string
	Running       bool
	Restarting    bool
	StartedAt     string
	Restarts      int
	Health        string // "", starting, healthy, unhealthy
	RestartPolicy string
	HostNet       bool
	Ports         map[int]int // Port im Container → Port am Host
	Cmd           []string
	EnvPort       int // GF_SERVER_HTTP_PORT, wenn gesetzt
	Project       string
	Service       string
	WorkingDir    string
	ConfigFiles   []string
	Mounts        []svcMount
}

// svcOllama: Stand des Programms Ollama.
type svcOllama struct {
	Present bool
	Active  bool
	Prefix  string // /usr/local oder /usr
	Version string
}

// svcOps: alles, was am Rechner geschieht (Docker, Systemd, Dateien). Die echte Fassung läuft im Host-Namensraum
// über a.hostCommandEnv (svc_ops.go).
type svcOps interface {
	Containers(ctx context.Context) ([]svcContainer, error)
	Inspect(ctx context.Context, name string) (svcContainer, error)
	LocalDigest(ctx context.Context, ref string) (string, error) // Digest aus RepoDigests des lokalen Images, "" = unbekannt
	Pull(ctx context.Context, ref string) error
	TagImage(ctx context.Context, imageID, ref string) error
	Stop(ctx context.Context, name string) error
	Start(ctx context.Context, name string) error
	Exec(ctx context.Context, name string, args ...string) (string, error)
	ReadFile(ctx context.Context, path string) ([]byte, error)
	WriteFile(ctx context.Context, path string, data []byte) error
	Unsaved(ctx context.Context, mounts []svcMount) ([]string, error)                        // beschreibbare Einhängungen, die sich nicht sichern lassen
	Backup(ctx context.Context, dir string, mounts []svcMount) (unsaved []string, err error) // sichert alles Sicherbare, nennt den Rest
	Restore(ctx context.Context, dir string, mounts []svcMount) error                        // prüft, bereitet vor und tauscht (altes Verzeichnis bleibt als .pdh-old)
	RestoreDone(ctx context.Context, dir string, mounts []svcMount) error                    // räumt .pdh-old nach erfolgreichem Start auf
	Trusted(ctx context.Context, files []string) (string, error)                             // "" = vertrauenswürdig, sonst der Grund
	ComposeConfig(ctx context.Context, c svcContainer) (svcComposeCfg, error)
	ImageID(ctx context.Context, ref string) (string, error)
	ImageLabel(ctx context.Context, ref, label string) (string, error)
	ComposeUp(ctx context.Context, c svcContainer) error
	RunScript(ctx context.Context, script string, env map[string]string) (string, error)
	HTTPGet(ctx context.Context, url string) (int, string, error)
	FreeSpace(path string) (int64, bool)
	Ollama(ctx context.Context) (svcOllama, error)
	OllamaBackup(ctx context.Context, dir, prefix string) error
	OllamaInstall(ctx context.Context, archive, prefix string) error
	OllamaRestore(ctx context.Context, dir, prefix string) error
	Systemctl(ctx context.Context, args ...string) (string, error)
}

// svcComposeCfg: Auszug aus "docker compose config": Image des Dienstes und der Rest der wirksamen Konfiguration
// (kanonisches JSON ohne dieses Feld, nur zum Vergleichen – wird nie ausgegeben).
type svcComposeCfg struct {
	Image string
	Rest  string
	Deps  []string // Dienste, von denen dieser abhängt und die Daten halten (Datenbanken), sowie Dienste, die ein Volume teilen
}

// svcRelease: ein GitHub-Release (Ollama).
type svcRelease struct {
	Version   string
	Published time.Time
	URL       string
	Name      string
	SHA256    string
}

// svcSource: Registries und GitHub.
type svcSource interface {
	Tags(ctx context.Context, ref svcImageRef) ([]svcTag, error)
	ManifestDigest(ctx context.Context, ref svcImageRef) (string, error)
	OllamaReleases(ctx context.Context, arch string) ([]svcRelease, error)
	Download(ctx context.Context, url, dest, wantSHA256 string) error
}

// ── Zustand ───────────────────────────────────────────────────────────────

type svcFailed struct {
	Version string    `json:"version"`
	Reason  string    `json:"reason"`
	At      time.Time `json:"at"`
}

// svcPrev: das Zurück-Ziel des letzten erfolgreichen Updates.
type svcPrev struct {
	Version string    `json:"version"`
	Ref     string    `json:"ref"`      // alte Image-Angabe (Tag)
	ImageID string    `json:"image_id"` // lokales Image vor dem Update
	Backup  string    `json:"backup"`   // Ordner der Sicherung
	Art     string    `json:"art"`
	At      time.Time `json:"at"`
	To      string    `json:"to"`     // Version, die danach lief
	File    string    `json:"file"`   // geänderte Compose-Datei (Sicherung: compose.bak)
	ToKey   string    `json:"to_key"` // Schlüssel des Ziels (Version bzw. digest:…) – bei „Zurück“ als gescheitert vermerkt
	Keep    string    `json:"keep"`   // pdh-svc-keep/<dienst>:prev
}

type svcCheckRes struct {
	At        time.Time `json:"at"`
	Err       string    `json:"err"`
	Latest    string    `json:"latest"`
	LatestAt  time.Time `json:"latest_at"`
	SameMajor string    `json:"same_major"`
	SameAt    time.Time `json:"same_at"`
	Major     bool      `json:"major"`
	Moving    bool      `json:"moving"`
	NewDigest string    `json:"new_digest"`
	LocalDig  string    `json:"local_digest"`
}

type svcLastRun struct {
	ID      string    `json:"id"`
	Kind    string    `json:"kind"`
	From    string    `json:"from"`
	To      string    `json:"to"`
	Outcome string    `json:"outcome"`
	Message string    `json:"message"`
	At      time.Time `json:"at"`
	OK      bool      `json:"ok"`
	Source  string    `json:"source"`
}

type svcEntry struct {
	Auto      bool                 `json:"auto"`
	AutoSet   bool                 `json:"auto_set"`
	FirstSeen map[string]time.Time `json:"first_seen"`
	Failed    []svcFailed          `json:"failed"`
	Previous  *svcPrev             `json:"previous,omitempty"`
	Check     svcCheckRes          `json:"check"`
	LastRun   *svcLastRun          `json:"last_run,omitempty"`
}

type svcState struct {
	Services map[string]*svcEntry `json:"services"`
}

type svcJob struct {
	ID        string      `json:"id"`
	Kind      string      `json:"kind"` // update | rollback
	Service   string      `json:"service"`
	Art       string      `json:"art"`
	From      string      `json:"from"`
	To        string      `json:"to"`
	ToRef     string      `json:"to_ref"`
	Step      string      `json:"step"`
	By        string      `json:"by"`
	Source    string      `json:"source"`
	Backup    string      `json:"backup"`
	Phase     string      `json:"phase"`         // "" | gesichert | getauscht – ab „gesichert“ übernimmt der Wiederanlauf den Rückfall
	FromRef   string      `json:"from_ref"`      // alte Image-Angabe (Text)
	FromID    string      `json:"from_id"`       // alte Image-ID
	Keep      string      `json:"keep"`          // behaltenes altes Image
	File      string      `json:"file"`          // geänderte Compose-Datei
	Prefix    string      `json:"prefix"`        // Ollama: Ordner des Programms
	ToText    string      `json:"to_text"`       // Image-Text der Zielversion (so steht er in der Compose-Datei)
	Note      string      `json:"note"`          // Hinweis auf nicht gesicherte Daten – steht in jeder Meldung
	Svc       *svcService `json:"svc,omitempty"` // Dienst zum Zeitpunkt des Starts (für den Wiederanlauf nach einem Neustart)
	Outcome   string      `json:"outcome"`
	Result    string      `json:"result"`
	StartedAt time.Time   `json:"started_at"`
	StepAt    time.Time   `json:"step_at"`
	EndedAt   time.Time   `json:"ended_at"`
}

func (j svcJob) open() bool { return j.ID != "" && j.Outcome == "" }

type svcRuntime struct {
	startMu, mu, saveMu sync.Mutex
	state               svcState
	job                 svcJob
	checkMu             sync.Mutex
	checkAt             time.Time
	bgChecking          atomic.Bool
	winRunning          atomic.Bool
	jobSeq              atomic.Int64
	statMu              sync.Mutex
	statAt              time.Time
	statSvcs            []svcService
	logDay              string
	confMu              sync.Mutex
	conf                map[string]svcConfirm
}

// svcConfirm: ein Einmal-Token, das der Agent bei einer Rückfrage ausgibt (gebunden an Aktion, Dienst und Ziel).
type svcConfirm struct {
	Kind, Service, Target string
	Exp                   time.Time
}

func svcStateFile() string { return filepath.Join(drStateDir(), "svc-state.json") }
func svcJobFile() string   { return filepath.Join(drStateDir(), "svc-job.json") }

func (a *updateAgent) svcEntryOf(s *svcState, key string) *svcEntry {
	if s.Services == nil {
		s.Services = map[string]*svcEntry{}
	}
	e := s.Services[key]
	if e == nil {
		e = &svcEntry{}
		s.Services[key] = e
	}
	if e.FirstSeen == nil {
		e.FirstSeen = map[string]time.Time{}
	}
	return e
}

func svcCopyState(s svcState) svcState {
	out := svcState{Services: make(map[string]*svcEntry, len(s.Services))}
	for k, e := range s.Services {
		c := *e
		c.FirstSeen = make(map[string]time.Time, len(e.FirstSeen))
		for v, t := range e.FirstSeen {
			c.FirstSeen[v] = t
		}
		c.Failed = append([]svcFailed(nil), e.Failed...)
		if e.Previous != nil {
			p := *e.Previous
			c.Previous = &p
		}
		if e.LastRun != nil {
			l := *e.LastRun
			c.LastRun = &l
		}
		out.Services[k] = &c
	}
	return out
}

func (a *updateAgent) svcSnapshot() (svcJob, svcState) {
	a.svc.mu.Lock()
	defer a.svc.mu.Unlock()
	return a.svc.job, svcCopyState(a.svc.state)
}

// svcStateUpdate ändert den Zustand und speichert ihn (0600).
func (a *updateAgent) svcStateUpdate(fn func(*svcState)) {
	a.svc.saveMu.Lock()
	defer a.svc.saveMu.Unlock()
	a.svc.mu.Lock()
	fn(&a.svc.state)
	st := svcCopyState(a.svc.state)
	a.svc.mu.Unlock()
	if err := a.writeState(svcStateFile(), st); err != nil {
		log.Printf("zusatzdienste: svc-state.json nicht gespeichert: %v", err)
	}
}

func (a *updateAgent) svcPutJob(j svcJob) error {
	a.svc.saveMu.Lock()
	defer a.svc.saveMu.Unlock()
	a.svc.mu.Lock()
	a.svc.job = j
	a.svc.mu.Unlock()
	err := a.writeState(svcJobFile(), j)
	if err != nil {
		log.Printf("zusatzdienste: svc-job.json nicht gespeichert: %v", err)
	}
	return err
}

// svcLoad: beim Start des Agenten. Ein offener Auftrag lässt sich nicht fortsetzen (die Schritte laufen in einem
// Zug): er endet als „unklar“ mit dem Hinweis, den Dienst zu prüfen; die Sicherung bleibt liegen.
func (a *updateAgent) svcLoad() {
	if b, err := os.ReadFile(svcStateFile()); err == nil {
		var st svcState
		if err := json.Unmarshal(b, &st); err != nil {
			log.Printf("zusatzdienste: svc-state.json nicht lesbar: %v", err)
		} else {
			a.svc.mu.Lock()
			a.svc.state = st
			a.svc.mu.Unlock()
		}
	}
	b, err := os.ReadFile(svcJobFile())
	if err != nil {
		return
	}
	var j svcJob
	if err := json.Unmarshal(b, &j); err != nil {
		log.Printf("zusatzdienste: svc-job.json nicht lesbar: %v", err)
		return
	}
	if j.open() && j.Phase != "" && j.Svc != nil {
		// Der Agent wurde mitten im Austausch beendet: svcResume stellt die vorige Version wieder her.
		a.svc.mu.Lock()
		a.svc.job = j
		a.svc.mu.Unlock()
		return
	}
	if j.open() {
		now := a.now()
		j.Outcome, j.EndedAt = svcOutUnclear, now
		j.Result = "Der Update-Agent wurde während des Updates neu gestartet – bitte den Dienst prüfen. Die Sicherung liegt unter " + j.Backup
		lr := &svcLastRun{ID: j.ID, Kind: j.Kind, From: j.From, To: j.To, Outcome: j.Outcome, Message: j.Result, At: now, Source: j.Source}
		a.svcStateUpdate(func(s *svcState) { a.svcEntryOf(s, j.Service).LastRun = lr })
	}
	a.svc.mu.Lock()
	a.svc.job = j
	a.svc.mu.Unlock()
	if !j.open() {
		_ = a.writeState(svcJobFile(), j)
	}
}
