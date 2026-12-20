package main

// Zusatzdienste (0.82.138): Typen, Zustand (svc-state.json) und die Nähte zu Docker, Systemd und den Registries.
// Alles, was nach außen greift, steht hinter svcOps und svcSource – Tests setzen Attrappen ein (svc_fake_test.go),
// es läuft nie ein echtes Docker und nie ein Netzzugriff.
//
// Der Agent erkennt die Dienste, fragt die neueste Version ab und nennt für jeden Dienst mit neuer Version den fertigen
// Befehl zum Kopieren (svc_cmd.go). Grafana, code-server, n8n (mit lokaler Postgres-Datenbank wird sie mitgesichert; sonst nicht mit externer) und pgAdmin aktualisiert er auf
// Knopfdruck oder per Haken selbst (svc_job.go: Sicherung, Austausch, Prüfung, Rückfall); alles andere und der Verbund
// bleiben bei der Meldung. Erkennung und Abfrage der Versionen verändern nichts am Rechner.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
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
	var he *svcHTTPErr
	if errors.As(err, &he) {
		return "Registry antwortet mit Fehler (HTTP " + strconv.Itoa(he.Code) + ")"
	}
	var oe *svcOutErr
	if errors.As(err, &oe) {
		return "Ein Befehl auf dem Server ist fehlgeschlagen (Einzelheiten im Protokoll des Update-Agenten)"
	}
	// Unerwartete Fehler: nur ein fester Text nach Fehlerart – nie der Wortlaut (er kann Adressen, Pfade oder Werte nennen).
	kind := svcErrKind(err)
	log.Printf("zusatzdienste: Fehler (%s)", kind)
	return "Ein Schritt ist fehlgeschlagen (" + kind + ")"
}

// svcErrKind: die Art eines unerwarteten Fehlers als fester Text.
func svcErrKind(err error) string {
	var ne net.Error
	var je *json.SyntaxError
	var jt *json.UnmarshalTypeError
	var pe *fs.PathError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "Zeitüberschreitung"
	case errors.Is(err, context.Canceled):
		return "abgebrochen"
	case errors.As(err, &ne):
		return "Netzwerk"
	case errors.As(err, &je), errors.As(err, &jt):
		return "Antwort ungültig"
	case errors.As(err, &pe):
		return "Datei"
	}
	return "unbekannt"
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
	ID            string // Container-ID (docker inspect „Id“)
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
	EnvPort       int  // GF_SERVER_HTTP_PORT, wenn gesetzt
	ExtDB         bool // n8n u. a.: die Datenbank liegt außerhalb des Dienstes (nur Ja/Nein, nie ein Wert aus der Umgebung)
	PgDB          string // n8n mit Postgres auf diesem Server: Name der Datenbank (nie das Kennwort); dann ist ExtDB false
	PgUser        string // Rolle, der die Datenbank gehören muss (DB_POSTGRESDB_USER, nie ein Kennwort)
	PgPort        int
	Project      string
	Service       string
	WorkingDir   string
	ConfigFiles   []string
	Mounts        []svcMount
}

// svcOllama: Stand des Programms Ollama.
type svcOllama struct {
	Present bool
	Active  bool
	Version string // nie aus dem Programm selbst – nur von der laufenden Instanz (GET /api/version)
}

// svcOps: alles, was am Rechner gelesen wird (Docker, Systemd). Die echte Fassung läuft im Host-Namensraum über
// a.hostCommandEnv (svc_ops.go) und verändert nichts.
type svcOps interface {
	Containers(ctx context.Context) ([]svcContainer, error)
	// Digest aus RepoDigests des lokalen Images (Name oder ID) – nur der Eintrag des Repositorys repo; "" = unbekannt
	LocalDigest(ctx context.Context, ref string, repo svcImageRef) (string, error)
	// Version von code-server aus den Labels des Images (nur lesen: kein Container wird gestartet oder befragt)
	ImageVersion(ctx context.Context, imageID string) (string, error)
	// Version von code-server aus seiner package.json im Container („docker cp“: nur lesen, nichts wird ausgeführt);
	// "" = der Container enthält kein code-server
	CodeServerPackage(ctx context.Context, name string) (string, error)
	// Compose-Projekt und -Dienst aus den Labels des Images; leer = nicht mit Compose gebaut
	ImageBuiltBy(ctx context.Context, imageID string) (project, service string, err error)
	HTTPGet(ctx context.Context, url string) (int, string, error)
	Ollama(ctx context.Context) (svcOllama, error)
}

// svcRelease: ein GitHub-Release (Ollama).
type svcRelease struct {
	Version   string
	Published time.Time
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

// svcLastRun: Ergebnis des letzten Updates eines Dienstes (für die Karte). Nur feste Texte.
type svcLastRun struct {
	At      time.Time `json:"at"`
	From    string    `json:"from"`
	Target  string    `json:"target"`
	OK      bool      `json:"ok"`
	Source  string    `json:"source"` // knopf | haken
	Message string    `json:"message"`
}

type svcEntry struct {
	FirstSeen map[string]time.Time `json:"first_seen"`
	Check     svcCheckRes          `json:"check"`
	Auto      bool                 `json:"auto"`   // Haken „beim PDH-Update mit aktualisieren“ (Vorgabe: aus)
	Failed    map[string]string    `json:"failed"` // gescheiterte Ziele (Version bzw. digest:…) → fester Grund; nie automatisch erneut
	Last      *svcLastRun          `json:"last"`
}

type svcState struct {
	Services    map[string]*svcEntry `json:"services"`
	AutoPending bool                 `json:"auto_pending"` // nach einem PDH-Update stehen die Dienste mit Haken noch an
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
	builtCache map[string]bool        // Image-ID|Projekt|Dienst → mit Compose gebaut
	verCache   map[string]svcVerEntry // Image-ID → Version (code-server); Fehlschläge nur kurz gemerkt

	// Aufträge (svc_job.go): höchstens einer; Stand in svc-job.json
	startMu   sync.Mutex
	jobMu     sync.Mutex
	job       svcJob
	jobSaveMu sync.Mutex
	jobSeq    atomic.Int64
	autoMu    sync.Mutex // höchstens ein Lauf „nach dem PDH-Update“
	unitMu    sync.Mutex // Einheiten (pdh-svc-…) dieses Auftrags: der Rückfall wartet auf sie
	units     []string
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
	out := svcState{Services: make(map[string]*svcEntry, len(s.Services)), AutoPending: s.AutoPending}
	for k, e := range s.Services {
		c := *e
		c.FirstSeen = make(map[string]time.Time, len(e.FirstSeen))
		for v, t := range e.FirstSeen {
			c.FirstSeen[v] = t
		}
		if e.Failed != nil {
			c.Failed = make(map[string]string, len(e.Failed))
			for v, r := range e.Failed {
				c.Failed[v] = r
			}
		}
		if e.Last != nil {
			l := *e.Last
			c.Last = &l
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
		log.Printf("zusatzdienste: svc-state.json nicht gespeichert (%s)", svcErrKind(err))
	}
}

// svcBeforeSave: Haken für Tests (Abbruch genau vor dem Speichern); im Betrieb nil.
var svcBeforeSave func()

// svcStateUpdateCtx wie svcStateUpdate, schreibt aber nur, wenn ctx bis zuletzt (unter den Sperren, unmittelbar vor der
// Änderung) nicht abgebrochen ist; sonst bleibt alles wie vorher. true = gespeichert.
func (a *updateAgent) svcStateUpdateCtx(ctx context.Context, fn func(*svcState)) bool {
	if svcBeforeSave != nil {
		svcBeforeSave()
	}
	a.svc.saveMu.Lock()
	defer a.svc.saveMu.Unlock()
	a.svc.mu.Lock()
	if ctx.Err() != nil {
		a.svc.mu.Unlock()
		return false
	}
	fn(&a.svc.state)
	st := svcCopyState(a.svc.state)
	a.svc.mu.Unlock()
	if err := a.writeState(svcStateFile(), st); err != nil {
		log.Printf("zusatzdienste: svc-state.json nicht gespeichert (%s)", svcErrKind(err))
	}
	return true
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
