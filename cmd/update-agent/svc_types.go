package main

// Zusatzdienste (0.82.137): Typen, Zustand (svc-state.json) und die Nähte zu Docker, Systemd und den Registries.
// Alles, was nach außen greift, steht hinter svcOps und svcSource – Tests setzen Attrappen ein (svc_fake_test.go),
// es läuft nie ein echtes Docker und nie ein Netzzugriff.
//
// Der Agent MELDET nur: Er erkennt die Dienste, fragt die neueste Version ab und nennt für jeden Dienst mit neuer Version
// den fertigen Befehl, den der Anwender selbst ausführt (svc_cmd.go). Er ändert nichts am Rechner – kein Update, kein
// Zurück, keine Sicherung, kein Schreiben von Compose- oder .env-Dateien.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Arten je Dienst.
const (
	svcArtScript   = "pdh-script" // vom PDH installierter Container (Grafana, code-server): Befehl ist das Installationsskript
	svcArtCompose  = "compose"    // Container eines Compose-Projekts
	svcArtBinary   = "binary"     // Programm (Ollama)
	svcArtReportOn = "nur-melden" // alles andere: nur Anzeige
)

// svcMsgErr: ein Fehler mit festem, für Anwender bestimmtem Satz. Nur solche Fehler erreichen die Karte
// (svcErrText); alles andere wird zu einem allgemeinen Satz, der Wortlaut steht maskiert im Protokoll.
type svcMsgErr struct{ msg string }

func (e *svcMsgErr) Error() string { return e.msg }

func svcFixed(msg string) error { return &svcMsgErr{msg: msg} }

func svcFixedf(format string, a ...any) error { return &svcMsgErr{msg: fmt.Sprintf(format, a...)} }

// svcErrText: ein fester Satz für die Karte. Nur Fehler mit festem Satz (svcFixed) gehen im Wortlaut durch – und auch
// sie maskiert; Befehlsfehler und alles andere werden zu einem allgemeinen Satz, der Wortlaut steht maskiert im Protokoll.
func svcErrText(err error) string {
	if err == nil {
		return ""
	}
	var me *svcMsgErr
	if errors.As(err, &me) {
		s := svcMask(strings.TrimSpace(me.msg))
		if len(s) > 300 {
			s = s[:300] + " …"
		}
		return s
	}
	var oe *svcOutErr
	if errors.As(err, &oe) {
		return "Ein Befehl auf dem Server ist fehlgeschlagen (Einzelheiten im Protokoll des Update-Agenten)"
	}
	log.Printf("zusatzdienste: Fehler: %s", svcMask(err.Error()))
	return "Ein Schritt ist fehlgeschlagen (Einzelheiten im Protokoll des Update-Agenten)"
}

// svcMount: ein eingehängter Ordner oder ein Volume eines Containers (nur für den Sicherungsbefehl der Anleitung).
type svcMount struct {
	Type   string // volume | bind
	Name   string
	Source string
	Dest   string
	RW     bool
}

// svcContainer: der für die Meldung nötige Teil von „docker inspect“. Umgebungsvariablen werden nie mitgenommen
// (außer dem Port von Grafana, siehe EnvPort) – sie enthalten Kennwörter. Config.Cmd dient nur dem Port von code-server
// und wird nie gespeichert oder weitergegeben.
type svcContainer struct {
	Name          string
	Image         string // Config.Image, wie angelegt
	ImageID       string // ID des laufenden Images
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
	Version string // nie aus dem Programm selbst – nur von der laufenden Instanz (GET /api/version)
	Port    int    // Port der Instanz aus der Umgebung der Einheit (OLLAMA_HOST), 0 = Vorgabe 11434
}

// svcOps: alles, was am Rechner gelesen wird (Docker, Systemd). Die echte Fassung läuft im Host-Namensraum über
// a.hostCommandEnv (svc_ops.go) und verändert nichts.
type svcOps interface {
	Containers(ctx context.Context) ([]svcContainer, error)
	// Digest aus RepoDigests des lokalen Images (Name oder ID) – nur der Eintrag des Repositorys repo; "" = unbekannt
	LocalDigest(ctx context.Context, ref string, repo svcImageRef) (string, error)
	// Version von code-server aus den Labels des Images (nur lesen: kein Container wird gestartet oder befragt)
	ImageVersion(ctx context.Context, imageID string) (string, error)
	HTTPGet(ctx context.Context, url string) (int, string, error)
	Ollama(ctx context.Context) (svcOllama, error)
}

// svcRelease: ein GitHub-Release (Ollama).
type svcRelease struct {
	Version   string
	Published time.Time
	SHA256    string // aus sha256sum.txt der Veröffentlichung (Pflicht: ohne Prüfsumme wird die Version nicht gemeldet)
}

// svcSource: Registries und GitHub.
type svcSource interface {
	// Tags: die Tags des Repositorys. complete=false: die Liste ist gekürzt (Seitengrenze) und enthält den laufenden Tag
	// (ref.Tag) nicht – „nichts Neueres“ ist dann nicht belegt.
	Tags(ctx context.Context, ref svcImageRef) (tags []svcTag, complete bool, err error)
	ManifestDigest(ctx context.Context, ref svcImageRef) (string, error)
	OllamaReleases(ctx context.Context, arch string) ([]svcRelease, error)
}

// ── Zustand ───────────────────────────────────────────────────────────────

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
	ForID     string    `json:"for_id"`   // laufendes Image, mit dem verglichen wurde
	ForInst   string    `json:"for_inst"` // installierte Version bzw. Tag, mit der verglichen wurde
	ForRef    string    `json:"for_ref"`  // volle Image-Angabe (Registry/Repository:Tag), mit der verglichen wurde
}

type svcEntry struct {
	FirstSeen map[string]time.Time `json:"first_seen"`
	Check     svcCheckRes          `json:"check"`
}

type svcState struct {
	Services map[string]*svcEntry `json:"services"`
}

type svcRuntime struct {
	mu, saveMu sync.Mutex
	state      svcState
	checkMu    sync.Mutex
	checkAt    time.Time
	bgChecking atomic.Bool
	statMu     sync.Mutex
	statAt     time.Time
	statSvcs   []svcService
	logDay     string
	verMu      sync.Mutex
	verCache   map[string]svcVerEntry // Image-ID → Version (code-server); Fehlschläge nur kurz gemerkt
}

type svcVerEntry struct {
	V  string
	At time.Time
}

func svcStateFile() string { return filepath.Join(drStateDir(), "svc-state.json") }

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
		out.Services[k] = &c
	}
	return out
}

func (a *updateAgent) svcSnapshot() svcState {
	a.svc.mu.Lock()
	defer a.svc.mu.Unlock()
	return svcCopyState(a.svc.state)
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
		log.Printf("zusatzdienste: svc-state.json nicht gespeichert: %s", svcMask(err.Error()))
	}
}

// svcLoad: beim Start des Agenten den gemerkten Stand der Abfragen lesen.
func (a *updateAgent) svcLoad() {
	b, err := os.ReadFile(svcStateFile())
	if err != nil {
		return
	}
	var st svcState
	if err := json.Unmarshal(b, &st); err != nil {
		log.Printf("zusatzdienste: svc-state.json nicht lesbar")
		return
	}
	a.svc.mu.Lock()
	a.svc.state = st
	a.svc.mu.Unlock()
}
