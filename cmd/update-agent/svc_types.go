package main

// Updates der Zusatzdienste (Stufe 1): Typen, Zustand (svc-state.json, svc-job.json) und die Nähte zu Docker,
// Systemd und den Registries. Alles, was nach außen greift, steht hinter svcOps und svcSource – Tests setzen
// Attrappen ein (svc_fake_test.go), es läuft nie ein echtes Docker und nie ein Netzzugriff.
//
// Stufe 1: aktualisiert werden nur die vom PDH installierten Dienste (Grafana, code-server) und das Programm Ollama.
// Alle anderen Dienste (auch Compose-Projekte wie n8n oder pgAdmin) werden nur gemeldet – der Agent liest und
// schreibt keine Compose-Dateien.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	svcArtCompose  = "compose"    // Container eines Compose-Projekts: nur melden, Update von Hand (Handbuch)
	svcArtBinary   = "binary"     // Programm (Ollama)
	svcArtReportOn = "nur-melden" // alles andere: nur Anzeige
)

// svcUpdatable: Arten, die das PDH per Knopf aktualisiert.
func svcUpdatable(art string) bool { return art == svcArtScript || art == svcArtBinary }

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
	svcStepBackup:  "Kopiere die Daten",
	svcStepSwap:    "Tausche die Version aus",
	svcStepVerify:  "Prüfe, ob der Dienst läuft",
	svcStepRevert:  "Stelle die vorige Version wieder her",
	svcStepRestore: "Setze auf die vorige Version zurück",
}

// svcMsgErr: ein Fehler mit festem, für Anwender bestimmtem Satz. Nur solche Fehler erreichen die Karte
// (svcErrText); alles andere wird zu einem allgemeinen Satz, der Wortlaut steht maskiert im Protokoll.
type svcMsgErr struct{ msg string }

func (e *svcMsgErr) Error() string { return e.msg }

func svcFixed(msg string) error { return &svcMsgErr{msg: msg} }

func svcFixedf(format string, a ...any) error { return &svcMsgErr{msg: fmt.Sprintf(format, a...)} }

// svcMount: ein eingehängter Ordner oder ein Volume eines Containers.
type svcMount struct {
	Type   string `json:"type"` // volume | bind
	Name   string `json:"name"`
	Source string `json:"source"`
	Dest   string `json:"dest"`
	RW     bool   `json:"rw"`
	SHA    string `json:"sha,omitempty"` // SHA-256 des Archivs (nur im Manifest der Kopie)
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
	Untag(ctx context.Context, ref string) error
	Stop(ctx context.Context, name string) error
	Start(ctx context.Context, name string) error
	Exec(ctx context.Context, name string, args ...string) (string, error)
	ImageVersion(ctx context.Context, imageID string) (string, error)                       // Version von code-server aus dem Image (auch bei gestopptem Dienst)
	Unsaved(ctx context.Context, mounts []svcMount) ([]string, error)                        // beschreibbare Einhängungen, die sich nicht kopieren lassen
	Backup(ctx context.Context, dir string, mounts []svcMount) (unsaved []string, err error) // kopiert alles Kopierbare (nur zur Ansicht, wird nie zurückgespielt)
	ImageID(ctx context.Context, ref string) (string, error)
	ImageLabel(ctx context.Context, ref, label string) (string, error)
	Build(ctx context.Context, repoDir, version, digest, tag string) (string, error) // code-server: Image auf dem Digest der Basis bauen, ID liefern
	RunScript(ctx context.Context, script string, env map[string]string) (string, error)
	UnitActive(ctx context.Context, unit string) (bool, error) // läuft die transiente Einheit (active/activating/deactivating)?
	EnvSave(ctx context.Context, dir, key string) error        // Zeilen „key=…“ aus pdh.env exakt in dir merken
	EnvRestore(ctx context.Context, dir, key string) error     // gemerkte Zeilen wieder einsetzen (atomar); fehlte der Schlüssel: entfernen
	HTTPGet(ctx context.Context, url string) (int, string, error)
	FreeSpace(path string) (int64, bool)
	Ollama(ctx context.Context) (svcOllama, error)
	OllamaBackup(ctx context.Context, dir, prefix string) (sha string, err error)
	OllamaInstall(ctx context.Context, archive, prefix, sha string) error // prüft Prüfsumme und Kopfzeilen, entpackt daneben, tauscht erst dann
	Systemctl(ctx context.Context, args ...string) (string, error)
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

// svcPrev: das Zurück-Ziel des letzten erfolgreichen Updates. „Zurück“ stellt nur das alte Image bzw. die alte
// Programmversion wieder her – Daten werden nie zurückgespielt.
type svcPrev struct {
	Version string    `json:"version"`
	Ref     string    `json:"ref"`      // alte Image-Angabe (Tag)
	ImageID string    `json:"image_id"` // lokales Image vor dem Update
	Backup  string    `json:"backup"`   // Ordner der Kopie (Daten, alte .env-Zeile, Programmdateien)
	Art     string    `json:"art"`
	At      time.Time `json:"at"`
	To      string    `json:"to"`       // Version, die danach lief
	ToKey   string    `json:"to_key"`   // Schlüssel des Ziels (Version bzw. digest:…) – bei „Zurück“ als gescheitert vermerkt
	Keep    string    `json:"keep"`     // pdh-svc-keep/<dienst>:prev
	EnvKey  string    `json:"env_key"`  // Schlüssel in pdh.env, dessen alte Zeile im Ordner der Kopie liegt
	Prefix  string    `json:"prefix"`   // Ollama: Ordner des Programms
	ProgSHA string    `json:"prog_sha"` // Ollama: Prüfsumme der gesicherten Programmdateien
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
	ToDigest  string      `json:"to_digest"` // voller Digest des Ziels (Docker-Dienste)
	Step      string      `json:"step"`
	By        string      `json:"by"`
	Source    string      `json:"source"`
	Backup    string      `json:"backup"`
	Phase     string      `json:"phase"`         // "" | geaendert – ab „geaendert“ übernimmt der Wiederanlauf die Wiederherstellung
	Swapped   bool        `json:"swapped"`       // der Austausch hat begonnen (davor genügt „wieder starten“)
	FromRef   string      `json:"from_ref"`      // alte Image-Angabe (Text)
	FromID    string      `json:"from_id"`       // alte Image-ID
	WantID    string      `json:"want_id"`       // Image-ID, die nach dem Austausch laufen muss
	Keep      string      `json:"keep"`          // behaltenes altes Image (je Auftrag, wird erst nach Erfolg zu :prev)
	Prefix    string      `json:"prefix"`        // Ollama: Ordner des Programms
	ProgSHA   string      `json:"prog_sha"`      // Ollama: Prüfsumme der Programmkopie
	Archive   string      `json:"archive"`       // Ollama: geladenes Archiv
	ArchSHA   string      `json:"arch_sha"`      // Ollama: Prüfsumme des Archivs
	ToText    string      `json:"to_text"`       // Image-Text der Zielversion
	EnvKey    string      `json:"env_key"`       // Schlüssel in pdh.env, dessen alte Zeile gemerkt ist
	Note      string      `json:"note"`          // Hinweis auf nicht kopierte Daten – steht in jeder Meldung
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
	resuming            atomic.Bool
	jobSeq              atomic.Int64
	statMu              sync.Mutex
	statAt              time.Time
	statSvcs            []svcService
	logDay              string
	confMu              sync.Mutex
	conf                map[string]svcConfirm
	verMu               sync.Mutex
	verCache            map[string]string // Image-ID → Version (code-server bei gestopptem Dienst)
}

// svcConfirm: ein Einmal-Token, das der Agent bei einer Rückfrage ausgibt (gebunden an Aktion, Dienst und Ziel samt
// vollständigem Digest und Inhalt der Hinweise).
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
		log.Printf("zusatzdienste: svc-state.json nicht gespeichert: %s", svcMask(err.Error()))
	}
}

// svcPutJob schreibt den Auftrag dauerhaft und veröffentlicht ihn erst, wenn das Schreiben gelungen ist. Scheitert
// das Schreiben, bleibt der zuletzt gespeicherte Stand der gültige.
func (a *updateAgent) svcPutJob(j svcJob) error {
	a.svc.saveMu.Lock()
	defer a.svc.saveMu.Unlock()
	if err := a.writeState(svcJobFile(), j); err != nil {
		log.Printf("zusatzdienste: svc-job.json nicht gespeichert: %s", svcMask(err.Error()))
		return svcFixed("Der Zustand ließ sich nicht dauerhaft speichern")
	}
	a.svc.mu.Lock()
	a.svc.job = j
	a.svc.mu.Unlock()
	return nil
}

// svcPutJobEnd: Abschluss eines Auftrags. Der Ausgang gilt im Speicher auch dann, wenn die Datei nicht beschreibbar ist
// (sonst bliebe der Auftrag für immer offen); der Fehler steht im Protokoll.
func (a *updateAgent) svcPutJobEnd(j svcJob) {
	if err := a.svcPutJob(j); err != nil {
		a.svc.mu.Lock()
		a.svc.job = j
		a.svc.mu.Unlock()
	}
}

// svcLoad: beim Start des Agenten. Ein offener Auftrag ohne Eingriff endet als „unklar“ mit dem Hinweis, den Dienst zu
// prüfen; ein Auftrag mit Eingriff (Phase) bleibt offen – svcResume stellt die vorige Version wieder her.
func (a *updateAgent) svcLoad() {
	if b, err := os.ReadFile(svcStateFile()); err == nil {
		var st svcState
		if err := json.Unmarshal(b, &st); err != nil {
			log.Printf("zusatzdienste: svc-state.json nicht lesbar")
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
		log.Printf("zusatzdienste: svc-job.json nicht lesbar")
		return
	}
	if j.open() && j.Phase != "" && j.Svc != nil {
		a.svc.mu.Lock()
		a.svc.job = j
		a.svc.mu.Unlock()
		return
	}
	if j.open() {
		now := a.now()
		j.Outcome, j.EndedAt = svcOutUnclear, now
		j.Result = "Der Update-Agent wurde während des Updates neu gestartet – bitte den Dienst prüfen. Die Kopie der Daten liegt unter " + j.Backup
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

var _ = errors.New
