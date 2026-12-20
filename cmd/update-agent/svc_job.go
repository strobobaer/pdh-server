package main

// Zusatzdienste: der Auftrag „Dienst aktualisieren“ (Knopf) und der Lauf nach dem PDH-Update (Haken).
//
// Ablauf: prüfen (Ziel nur aus der Erkennung des Agenten, nie aus der Anfrage) → neues Image laden → Dienst anhalten →
// Daten sichern (tar der Volumes und Ordner nach /var/lib/pdh/svc-backup) → austauschen → prüfen (Dienst läuft 60 s ohne
// Neustart, Gesundheitsadresse antwortet, das Image ist das Ziel) → bei einem Fehler SELBST zurück: alter Container bzw.
// alte Image-Angabe, Daten aus der Sicherung. Gescheiterte Ziele merkt sich der Agent und versucht sie nie automatisch
// erneut. Alles, was etwas verändert, läuft über svcExec (systemd-run, feste Programme mit festen Argumenten, Ausgabe in
// eine Datei); ins Journal gehen nur feste Texte. Der Stand steht vor jeder Veränderung in svc-job.json; wird der Agent
// mitten im Austausch beendet, stellt svcResume den vorigen Stand wieder her. Eine einzige gemeinsame Sperre (lockService)
// schließt PDH-Update, Betriebssystem-Update, Netzänderung und cloudflared-Update aus.

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	spath "path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	svcBackupRoot       = "/var/lib/pdh/svc-backup"
	svcKeepBackups      = 2
	svcMinFree          = int64(1) << 30
	svcMinArchive       = int64(1024) // kleiner kann ein gültiges tar-Archiv (mit Endblock) nicht sein
	svcStartPolls       = 36 // so oft auf den Start warten (36 × 5 s = 180 s)
	svcStablePolls      = 12 // so oft danach prüfen, dass er läuft (12 × 5 s = 60 s)
	svcPoll             = 5 * time.Second
	svcAutoDelayDefault = 20 * time.Second
	svcAutoLockTries    = 40
	svcAutoLockWait     = 15 * time.Second

	svcSrcButton = "knopf"
	svcSrcAuto   = "haken"

	svcPhPrep    = "vorbereitung" // noch nichts verändert
	svcPhChanged = "geaendert"    // etwas ist verändert: bei einem Abbruch wird zurückgestellt
	svcPhDone    = "fertig"
	svcPhBack    = "zurueck" // gescheitert, alter Stand wieder da
	svcPhBroken  = "fehler"  // gescheitert und der Rückfall auch – von Hand prüfen
)

// svcJob: der Auftrag (svc-job.json, 0600). Nur geprüfte Werte; nie Umgebungswerte, nie Config.Cmd.
type svcJob struct {
	ID      string `json:"id"`
	Service string `json:"service"` // Containername
	Title   string `json:"title"`
	Art     string `json:"art"`
	Script  string `json:"script"`
	Source  string `json:"source"`
	By      string `json:"by"`
	From    string `json:"from"`
	Target  string `json:"target"`
	Moving  bool   `json:"moving"`

	Phase     string    `json:"phase"`
	Step      string    `json:"step"`
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
	OK        bool      `json:"ok"`
	Result    string    `json:"result"`

	// Wiederherstellung
	OldImageID string          `json:"old_image_id"`
	OldImage   string          `json:"old_image"`
	NewImage   string          `json:"new_image"`
	Held       string          `json:"held"` // Name, unter dem der alte Container (Skript-Dienste) zur Seite gestellt wird
	Project    string          `json:"project"`
	ComposeSvc string          `json:"compose_svc"`
	WorkDir    string          `json:"work_dir"`
	Files      []string        `json:"files"`
	EditFile   string          `json:"edit_file"` // Compose-Datei, deren Image-Zeile geändert wird
	EditCopy   string          `json:"edit_copy"` // Kopie des Originals
	Edited     bool            `json:"edited"`
	BackupDir  string          `json:"backup_dir"`
	Backups    []svcBackupItem `json:"backups"`
	Swapped    bool            `json:"swapped"` // der Austausch hat begonnen: im Fehlerfall werden die Daten zurückgespielt
	Port       int             `json:"port"`
	HealthURL  string          `json:"health_url"`
	OldPin     string          `json:"old_pin"` // Skript-Dienste: vorige Festlegung der Version ("" = keine)
	PgDB       string          `json:"pg_db"`   // n8n mit lokaler Postgres-Datenbank: Name (nie das Kennwort)
	PgPort     int             `json:"pg_port"`
	DBDump     string          `json:"db_dump"` // geprüfte Sicherung der Datenbank (erst gesetzt, wenn sie in Ordnung ist)
	DBSHA      string          `json:"db_sha"`  // SHA-256 des Dumps beim Sichern: bindet ihn an den Auftrag
	PgUser     string          `json:"pg_user"` // Rolle, der die Datenbank gehören muss
	ContainerID string         `json:"container_id"` // Container-ID beim Start des Auftrags (Prüfung „läuft nicht“)
}

// Die Datenbank wird als Superuser „postgres“ gesichert und zurückgespielt (runuser, kein Kennwort). Die Datei öffnet die
// Shell als root (Sicherungsordner 0700), darum Umleitung statt Dateiargument. Name, Port und Pfad kommen nur als
// Positionsargumente, nie als Teil des Skripttexts.
const (
	svcPgDumpScript    = `umask 077; runuser -u postgres -- pg_dump -p "$1" -Fc "$2" > "$3"`
	svcPgListScript    = `runuser -u postgres -- pg_restore -l < "$1" > /dev/null`
	svcPgRestoreScript = `runuser -u postgres -- pg_restore -p "$1" --clean --if-exists --single-transaction -d "$2" < "$3"`
	// Die Datenbank muss es geben, darf keine Systemdatenbank sein und muss der Rolle des Dienstes gehören; sonst endet
	// die Abfrage mit einem Fehler (Division durch null bei ON_ERROR_STOP) und damit mit einem Exit-Code ≠ 0.
	svcPgOwnerScript = `printf '%s\n' "SELECT 1/count(*) FROM pg_database WHERE datname = :'db' AND datname NOT IN ('postgres','template0','template1') AND pg_get_userbyid(datdba) = :'owner';" | runuser -u postgres -- psql -p "$1" -X -q -v ON_ERROR_STOP=1 -v db="$2" -v owner="$3" -f - > /dev/null`
)

var (
	svcCIDRe = regexp.MustCompile(`^[0-9a-f]{12,64}$`)
	svcShaRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// svcPgOK: sind Datenbankname, Rolle, Port, Container-ID und Pfad der Sicherung in einem Auftrag gültig?
func (a *updateAgent) svcPgOK(j svcJob) bool {
	if j.PgDB == "" {
		return j.DBDump == "" && j.PgPort == 0 && j.DBSHA == "" && j.PgUser == "" && j.ContainerID == ""
	}
	if !svcPgDBRe.MatchString(j.PgDB) || svcPgSystemDB[j.PgDB] || !svcPgDBRe.MatchString(j.PgUser) || j.PgPort < 1 || j.PgPort > 65535 || !svcCIDRe.MatchString(j.ContainerID) {
		return false
	}
	if j.DBSHA != "" && !svcShaRe.MatchString(j.DBSHA) {
		return false
	}
	return j.DBDump == "" || (j.BackupDir != "" && j.DBDump == j.BackupDir+"/db.dump" && svcSafePath(j.DBDump))
}

// svcPgStopped: ist der Dienst nachweislich nicht mehr am Schreiben? Weder der Container mit der gespeicherten ID noch ein
// Container mit dem Namen des Dienstes noch einer mit demselben Compose-Projekt und -Dienst läuft (auch nicht neu startend).
// Lässt sich das nicht feststellen, gilt der Dienst als nicht gestoppt.
func (a *updateAgent) svcPgStopped(ctx context.Context, j *svcJob) bool {
	cs, err := a.svcOpsOf().Containers(ctx)
	if err != nil || !svcCIDRe.MatchString(j.ContainerID) {
		return false
	}
	for _, c := range cs {
		same := (c.ID != "" && (c.ID == j.ContainerID || strings.HasPrefix(c.ID, j.ContainerID) || strings.HasPrefix(j.ContainerID, c.ID))) ||
			c.Name == j.Service || (c.Project == j.Project && c.Service == j.ComposeSvc && j.Project != "")
		if same && (c.Running || c.Restarting) {
			return false
		}
	}
	return true
}

func (j svcJob) open() bool { return j.ID != "" && (j.Phase == svcPhPrep || j.Phase == svcPhChanged) }

// svcJobView: die Anzeige des Auftrags auf der Karte.
type svcJobView struct {
	Active    bool      `json:"active"`
	Service   string    `json:"service"`
	Title     string    `json:"title"`
	From      string    `json:"from"`
	Target    string    `json:"target"`
	Step      string    `json:"step"`
	Phase     string    `json:"phase"`
	OK        bool      `json:"ok"`
	Result    string    `json:"result"`
	Source    string    `json:"source"`
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
}

func svcJobFile() string { return filepath.Join(drStateDir(), "svc-job.json") }

func (a *updateAgent) svcBackupBase() string {
	if a.svcBackupDir != "" {
		return a.svcBackupDir
	}
	return svcBackupRoot
}

func (a *updateAgent) svcJobSnapshot() svcJob {
	a.svc.jobMu.Lock()
	defer a.svc.jobMu.Unlock()
	return a.svc.job
}

func (a *updateAgent) svcJobOpen() bool { return a.svcJobSnapshot().open() }

// svcJobPut übernimmt den Stand des Auftrags und speichert ihn (0600).
// Der Fehler wird protokolliert und zurückgegeben; an den Stellen, an denen der Wiederanlauf vom gespeicherten Stand
// abhängt (Sicherung fertig, Austausch beginnt), bricht der Aufrufer ab.
func (a *updateAgent) svcJobPut(j svcJob) error {
	a.svc.jobSaveMu.Lock()
	defer a.svc.jobSaveMu.Unlock()
	a.svc.jobMu.Lock()
	a.svc.job = j
	a.svc.jobMu.Unlock()
	if err := a.writeState(svcJobFile(), j); err != nil {
		log.Printf("zusatzdienste: svc-job.json nicht gespeichert (%s)", svcErrKind(err))
		return err
	}
	return nil
}

func (a *updateAgent) svcJobViewNow() *svcJobView {
	j := a.svcJobSnapshot()
	if j.ID == "" {
		return nil
	}
	return &svcJobView{Active: j.open(), Service: j.Service, Title: j.Title, From: j.From, Target: j.Target, Step: j.Step, Phase: j.Phase,
		OK: j.OK, Result: j.Result, Source: j.Source, StartedAt: j.StartedAt, EndedAt: j.EndedAt}
}

// svcStep setzt den Satz für die Anzeige (fester Text) und speichert.
func (a *updateAgent) svcStep(j *svcJob, text string) {
	j.Step = text
	a.svcJobPut(*j)
}

// ── Fehler und Rückfragen ─────────────────────────────────────────────────

// svcNeedConfirm: die Karte soll zuerst nachfragen (Hauptversion, früher gescheitert).
type svcNeedConfirm struct{ Reason string }

func (e *svcNeedConfirm) Error() string { return e.Reason }

var (
	errSvcBusy      = svcFixed("Ein Update eines Zusatzdienstes läuft bereits")
	errSvcNotManage = svcFixed("Dieser Dienst wird vom PDH nur gemeldet, nicht aktualisiert – bitte von Hand (Handbuch, Kapitel „Updates der Zusatzdienste“)")
	errSvcStale     = svcFixed("Die Karte hat eine andere Version gezeigt – bitte neu laden")
	errSvcCluster   = svcFixed("Im Verbund gilt die Karte nur als Anzeige – bitte von Hand aktualisieren, zuerst den passiven Server")
)

// ── Prüfung, ob und wie der Dienst aktualisiert werden kann ───────────────

// svcManaged: Art des Dienstes, die das PDH selbst aktualisieren kann; sonst der Grund ("" = ja). Unabhängig von einer
// neuen Version.
func (a *updateAgent) svcManaged(s svcService) string {
	repo := a.repoDir
	switch s.Art {
	case svcArtScript:
		if s.Script != "grafana" && s.Script != "codeserver" {
			return "Dieser Dienst wird vom PDH nur gemeldet."
		}
		if s.C.Name != "pdh-grafana" && s.C.Name != "pdh-codeserver" {
			return "Dieser Dienst wird vom PDH nur gemeldet."
		}
		if !svcSafePath(repo) {
			return "Der Ordner des PDH ist dem Update-Agenten nicht bekannt."
		}
	case svcArtCompose:
		if s.Script == svcScriptCodeBuild {
			return "Das Image dieses Dienstes wird lokal gebaut – das PDH aktualisiert es nicht."
		}
		if spec, ok := svcSpecOf(s.Ref); !ok || !s.RefOK || !svcUpdatableTitle[spec.Title] {
			return "Das PDH aktualisiert nur bekannte Dienste (n8n, pgAdmin, Grafana, code-server)."
		}
		if !svcSafeName(s.C.Project) || !svcSafeName(s.C.Service) || !svcComposeFilesOK(s.C.WorkingDir, s.C.ConfigFiles) {
			return "Ordner und Dateien des Compose-Projekts sind nicht eindeutig bekannt."
		}
	default:
		return "Dieser Dienst wird vom PDH nur gemeldet."
	}
	if !svcSafeName(s.C.Name) || !svcImageIDRe.MatchString(s.C.ImageID) {
		return "Der Container ist nicht eindeutig erkannt."
	}
	if s.C.ExtDB {
		return "Die Datenbank liegt außerhalb des Dienstes – bitte erst die Datenbank sichern und den Dienst dann von Hand aktualisieren (Befehle unten)."
	}
	if s.C.PgDB != "" && (s.Art != svcArtCompose || !svcIsN8NImage(s.C.Image) || !svcCIDRe.MatchString(s.C.ID)) {
		return "Die Datenbank dieses Dienstes lässt sich vom PDH nicht sichern – bitte erst die Datenbank sichern und den Dienst dann von Hand aktualisieren (Befehle unten)."
	}
	x := a.svcXOf()
	src, p := svcPickMounts(s.C.Mounts, repo, x.Stat, x.NotReal)
	if p != "" {
		return p + "."
	}
	if a.svcSharesMount(s, src) {
		return "Ein Ordner des Dienstes wird auch von einem anderen Container benutzt – das PDH würde dessen Daten beim Rückfall überschreiben."
	}
	if svcHealthURL(s) == "" && s.C.Health == "" {
		return "Für diesen Dienst ist weder eine Gesundheitsadresse noch eine Gesundheitsprüfung von Docker bekannt – das PDH könnte den Start nicht prüfen."
	}
	return ""
}

// svcUpdatableTitle: die Dienste, die das PDH selbst aktualisieren darf (Ollama und andere nie).
var svcUpdatableTitle = map[string]bool{"Grafana": true, "code-server": true, "n8n": true, "pgAdmin": true}

// svcSharesMount: benutzt ein anderer Container einen der Ordner oder Volumes dieses Dienstes (auch lesend)?
func (a *updateAgent) svcSharesMount(s svcService, src []string) bool {
	if len(src) == 0 {
		return false
	}
	a.svc.statMu.Lock()
	others := a.svc.statSvcs
	a.svc.statMu.Unlock()
	for _, o := range others {
		if o.C.Name == s.C.Name || o.C.Name == s.C.Name+"-pdhold" {
			continue
		}
		for _, m := range o.C.Mounts {
			for _, p := range src {
				if m.Source != "" && (m.Source == p || strings.HasPrefix(m.Source, p+"/") || strings.HasPrefix(p, m.Source+"/")) {
					return true
				}
			}
		}
	}
	return false
}

// svcNewImage: die Image-Angabe des Ziels – nur Tag oder Version ändern sich, nie Registry oder Repository.
func svcNewImage(s svcService, target string) (string, bool) {
	if s.Script == "codeserver" {
		return "pdh-codeserver:local", svcVerStrictRe.MatchString(target)
	}
	moving := strings.HasPrefix(target, "digest:")
	img := s.C.Image
	if !moving {
		if !svcTagNameRe.MatchString(target) {
			return "", false
		}
		img = svcImageWithTag(s.C.Image, s.Ref.Tag, target)
	}
	ref, ok := svcParseImage(img)
	if !ok || ref.Registry != s.Ref.Registry || ref.Repo != s.Ref.Repo || (!moving && ref.Tag != target) {
		return "", false
	}
	return img, true
}

// svcPlanEdit: bei festem Tag wird die Image-Zeile in der Compose-Datei geändert. Liefert Datei und neuen Inhalt; ohne
// Änderung (beweglicher Tag, Skript-Dienst) file == "". Reason ≠ "": nicht möglich.
func (a *updateAgent) svcPlanEdit(s svcService, target string) (file, edited, reason string) {
	if s.Art != svcArtCompose || strings.HasPrefix(target, "digest:") {
		return "", "", ""
	}
	newImg, ok := svcNewImage(s, target)
	if !ok {
		return "", "", "Das Ziel lässt sich nicht als Image-Angabe schreiben."
	}
	x := a.svcXOf()
	contents := map[string]string{}
	for _, f := range s.C.ConfigFiles {
		b, err := x.ReadFile(f)
		if err != nil {
			return "", "", "Die Compose-Datei ist nicht lesbar."
		}
		contents[f] = string(b)
	}
	f, e, ok := svcPlanComposeEdit(contents, s.C.ConfigFiles, s.C.Service, s.C.Image, newImg)
	if !ok {
		return "", "", "Die Version steht in der Compose-Datei nicht eindeutig (Variable oder mehrere Stellen) – bitte von Hand aktualisieren."
	}
	return f, e, ""
}

// svcCanUpdate: gilt für Knopf und Haken – ist der Dienst verwaltet, läuft er, hat er ein Ziel, lässt sich die Datei ändern?
// Rückgabe: Dienst verwaltet (Haken möglich), kann jetzt aktualisiert werden, Grund (wenn nicht).
func (a *updateAgent) svcCanUpdate(s svcService, v svcItemView) (managed, can bool, why string) {
	if why = a.svcManaged(s); why != "" {
		return false, false, why
	}
	if v.Target == "" || (v.State != svcStNeu && v.State != svcStHaupt) {
		return true, false, ""
	}
	if !s.C.Running || s.C.Restarting {
		return true, false, "Der Dienst läuft nicht – es gibt nichts zu aktualisieren."
	}
	if _, ok := svcNewImage(s, v.Target); !ok {
		return true, false, "Das Ziel lässt sich nicht als Image-Angabe schreiben."
	}
	if _, _, r := a.svcPlanEdit(s, v.Target); r != "" {
		return true, false, r
	}
	return true, true, ""
}

// ── Auftrag anlegen ───────────────────────────────────────────────────────

type svcUpdateReq struct {
	Service string
	Expect  string // das Ziel, das die Karte gezeigt hat (nur zum Vergleich, nie als Ziel)
	Confirm bool
	By      string
	Source  string
}

type svcPlan struct {
	job    svcJob
	s      svcService
	edited string
}

// svcPlanFor prüft alles und legt den Auftrag an (noch nicht gespeichert). Die Sperre hält der Aufrufer.
func (a *updateAgent) svcPlanFor(ctx context.Context, s svcService, req svcUpdateReq) (*svcPlan, error) {
	x := a.svcXOf()
	st := a.svcSnapshot()
	e := st.Services[s.Key]
	v := a.svcView(s, e)
	if why := a.svcManaged(s); why != "" {
		return nil, svcFixed(why)
	}
	if v.Target == "" || (v.State != svcStNeu && v.State != svcStHaupt) {
		return nil, svcFixedf("%s ist aktuell – es gibt nichts zu aktualisieren", s.Title)
	}
	if req.Expect != "" && req.Expect != v.Target {
		return nil, errSvcStale
	}
	managed, can, why := a.svcCanUpdate(s, v)
	if !managed || !can {
		return nil, svcFixed(firstNonEmptyStr(why, "Der Dienst lässt sich jetzt nicht aktualisieren."))
	}
	target := v.Target
	var reasons []string
	moving := s.Moving || strings.HasPrefix(target, "digest:") || !svcNumberedTagRe.MatchString(s.Ref.Tag)
	if req.Source == svcSrcAuto && (moving || v.Major) {
		// Der Haken fasst nur feste, nummerierte Tags und nur Neben- und Korrekturversionen an.
		return nil, svcFixed("Beweglicher Tag oder Hauptversion – nur per Knopf")
	}
	if moving {
		reasons = append(reasons, "Der Dienst läuft mit einem beweglichen Tag – das PDH weiß vorher nicht, welcher Stand geladen wird.")
	}
	if v.Major {
		reasons = append(reasons, "Das ist ein Hauptversionssprung – Hinweise des Herstellers vorher lesen, Daten können umgebaut werden.")
	}
	if e != nil {
		if why, bad := e.Failed[target]; bad {
			reasons = append(reasons, "Diese Version ist schon einmal gescheitert ("+why+").")
		}
	}
	if len(reasons) > 0 {
		if req.Source == svcSrcAuto {
			return nil, svcFixed("Hauptversion oder früher gescheitert – nur per Knopf")
		}
		if !req.Confirm {
			return nil, &svcNeedConfirm{Reason: strings.Join(reasons, " ") + " Trotzdem aktualisieren?"}
		}
	}
	newImg, _ := svcNewImage(s, target)
	editFile, edited, _ := a.svcPlanEdit(s, target)
	src, _ := svcPickMounts(s.C.Mounts, a.repoDir, x.Stat, x.NotReal)
	var total int64
	for _, p := range src {
		n, err := x.DirSize(ctx, p)
		if err != nil {
			return nil, svcFixed("Die Größe der Daten des Dienstes ließ sich nicht lesen – nichts wurde verändert")
		}
		total += n
	}
	base := a.svcBackupBase()
	space := base
	for {
		if ex, _ := x.Stat(space); ex {
			break
		}
		parent := spath.Dir(space)
		if parent == space { // Wurzel erreicht (auch unter Windows im Test)
			break
		}
		space = parent
	}
	if free, known := a.freeSpaceFn()(space); known && free < total+svcMinFree {
		return nil, svcFixedf("Zu wenig freier Platz für die Sicherung (%s frei, %s nötig)", svcFmtSize(free), svcFmtSize(total+svcMinFree))
	}
	if s.Script != "" { // Skript des Dienstes muss da sein
		name := "install-grafana.sh"
		if s.Script == "codeserver" {
			name = "install-code-server.sh"
		}
		if ex, dir := x.Stat(spath.Join(a.repoDir, "scripts", name)); !ex || dir {
			return nil, svcFixed("Das Installationsskript des Dienstes fehlt im PDH-Ordner")
		}
		if err := a.svcScriptsClean(ctx, s.Script); err != nil {
			return nil, err
		}
	}
	now := a.now()
	id := strconv.FormatInt(now.UnixNano(), 36) + "-" + strconv.FormatInt(a.svc.jobSeq.Add(1), 10)
	j := svcJob{ID: id, Service: s.Key, Title: s.Title, Art: s.Art, Script: s.Script, Source: req.Source, By: req.By,
		From: s.Installed, Target: target, Moving: strings.HasPrefix(target, "digest:"), Phase: svcPhPrep, Step: "Wird geprüft", StartedAt: now,
		OldImageID: s.C.ImageID, OldImage: s.C.Image, NewImage: newImg, Held: s.Key + "-pdhold", Project: s.C.Project, ComposeSvc: s.C.Service,
		WorkDir: s.C.WorkingDir, Files: s.C.ConfigFiles, EditFile: editFile,
		BackupDir: spath.Join(base, svcSanitize(s.Key), now.UTC().Format("20060102-150405"))}
	if spec, ok := svcSpecOf(s.Ref); ok || s.Script == "codeserver" {
		if s.Script == "codeserver" {
			spec = svcKnown["codercom/code-server"]
		}
		j.Port = svcPortOf(s, spec)
	}
	j.HealthURL = svcHealthURL(s)
	if s.Art == svcArtCompose && s.C.PgDB != "" {
		j.PgDB, j.PgUser, j.PgPort, j.ContainerID = s.C.PgDB, s.C.PgUser, s.C.PgPort, s.C.ID
	}
	if s.Script != "" {
		pin := "/etc/pdh/grafana.image"
		if s.Script == "codeserver" {
			pin = "/etc/pdh/code-server.version"
		}
		if b, err := x.ReadFile(pin); err == nil {
			if p := strings.TrimSpace(string(b)); svcTagishRe.MatchString(p) {
				j.OldPin = p
			}
		}
	}
	return &svcPlan{job: j, s: s, edited: edited}, nil
}

// svcNumberedTagRe: ein fester, nummerierter Tag („1.70.0“, „v8.12“, „11.2.0-ubuntu“), kein „latest“ und keine bloße Zahl.
var svcNumberedTagRe = regexp.MustCompile(`^v?[0-9]+\.[0-9]+(?:\.[0-9]+)*(?:[-_.][A-Za-z0-9._-]+)?$`)

// svcScriptsClean: Das Installationsskript (und für code-server das Dockerfile) läuft als root, kann aber von code-server aus
// (Arbeitskopie des PDH) geändert werden. Deshalb muss es vorher dem Stand der Versionsverwaltung (HEAD) entsprechen.
func (a *updateAgent) svcScriptsClean(ctx context.Context, script string) error {
	files := []string{"scripts/install-grafana.sh"}
	if script == "codeserver" {
		files = []string{"scripts/install-code-server.sh", "Dockerfile"}
	}
	argv := append([]string{"git", "-c", "safe.directory=" + a.repoDir, "-C", a.repoDir, "diff", "--quiet", "HEAD", "--"}, files...)
	if err := a.svcXOf().Run(ctx, "skript-pruefen", nil, argv...); err != nil {
		return svcFixed("Das Installationsskript oder das Dockerfile im PDH-Ordner weicht vom Stand der Versionsverwaltung ab – aus Sicherheitsgründen wird nichts ausgeführt")
	}
	return nil
}

var svcTagishRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,200}$`)

func svcSanitize(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

func svcFmtSize(n int64) string {
	switch {
	case n >= 1<<30:
		return strconv.FormatFloat(float64(n)/(1<<30), 'f', 1, 64) + " GB"
	case n >= 1<<20:
		return strconv.FormatInt(n>>20, 10) + " MB"
	}
	return "weniger als 1 MB"
}

// svcAvailableForJob: im Docker-Betrieb und im Verbund gibt es keine Aufträge.
func (a *updateAgent) svcAvailableForJob(ctx context.Context) error {
	if a.mode != "systemd" {
		return svcFixed(dockerNotAvailMsg)
	}
	_, cluster, err := a.haCluster(ctx)
	if err != nil {
		return svcFixed("pdh-ha nicht erreichbar")
	}
	if cluster {
		return errSvcCluster
	}
	return nil
}

// svcStart (Knopf): prüft, nimmt die Sperre, legt den Auftrag an und startet ihn im Hintergrund.
func (a *updateAgent) svcStart(ctx context.Context, req svcUpdateReq) (*svcJobView, error) {
	req.Source = svcSrcButton
	a.svc.startMu.Lock()
	defer a.svc.startMu.Unlock()
	if err := a.svcAvailableForJob(ctx); err != nil {
		return nil, err
	}
	if a.svcJobOpen() {
		return nil, errSvcBusy
	}
	a.mu.RLock()
	running := a.status.Running
	a.mu.RUnlock()
	switch {
	case a.singleJobActive() || running:
		return nil, svcFixed("Ein PDH-Update läuft – bitte danach erneut versuchen")
	case a.osJobOpen():
		return nil, svcFixed(osBusyOSMsg)
	case a.osNetBusy():
		return nil, svcFixed(osNetPendingMsg)
	}
	if !svcSafeName(req.Service) {
		return nil, errSvcNotManage
	}
	release, busy := a.lockTryExclusive(lockService)
	if busy != "" {
		return nil, newLockBusy(busy)
	}
	held := true
	defer func() {
		if held {
			release()
		}
	}()
	svcs, err := a.svcDetect(ctx, true)
	if err != nil {
		return nil, svcFixed("Docker lässt sich nicht abfragen – bitte später erneut versuchen")
	}
	var s svcService
	found := false
	for _, c := range svcs {
		if c.Key == req.Service {
			s, found = c, true
		}
	}
	if !found {
		return nil, errSvcNotManage
	}
	plan, err := a.svcPlanFor(ctx, s, req)
	if err != nil {
		return nil, err
	}
	a.svcJobPut(plan.job)
	log.Printf("zusatzdienste: Auftrag für %s (%s)", s.Key, req.Source)
	held = false
	run := func() {
		defer release()
		a.svcExecute(context.Background(), plan)
	}
	if a.jobManual { // Tests: der Aufruf läuft im Vordergrund
		run()
	} else {
		go run()
	}
	return a.svcJobViewNow(), nil
}

// ── Ausführung ────────────────────────────────────────────────────────────

func svcCompose(j svcJob) []string {
	args := []string{"docker", "compose", "-p", j.Project, "--project-directory", j.WorkDir}
	for _, f := range j.Files {
		args = append(args, "-f", f)
	}
	return args
}

// svcValidJob: die Werte des Auftrags (auch nach dem Lesen aus der Datei) – alles, was als Argument dient.
func (a *updateAgent) svcValidJob(j svcJob) bool {
	if !svcSafeName(j.Service) || !svcSafeName(j.Held) || !svcImageIDRe.MatchString(j.OldImageID) {
		return false
	}
	if j.Art == svcArtCompose && (!svcSafeName(j.Project) || !svcSafeName(j.ComposeSvc) || !svcComposeFilesOK(j.WorkDir, j.Files)) {
		return false
	}
	if j.Art == svcArtScript && !svcSafePath(a.repoDir) {
		return false
	}
	if j.EditFile != "" && !svcComposeFilesOK(j.WorkDir, []string{j.EditFile}) {
		return false
	}
	if j.BackupDir != "" && !strings.HasPrefix(j.BackupDir, a.svcBackupBase()+"/") {
		return false
	}
	if !a.svcPgOK(j) || (j.PgDB != "" && (j.Art != svcArtCompose || !svcIsN8NImage(j.OldImage))) {
		return false
	}
	return true
}

// svcFail merkt den Fehlschlag; der Aufrufer macht danach den Rückfall.
type svcStepErr struct{ step string }

func (e *svcStepErr) Error() string { return "Schritt „" + e.step + "“ fehlgeschlagen" }

// svcExecute führt den Auftrag aus (Sperre gehalten); bei einem Fehler geht es selbst zurück.
func (a *updateAgent) svcExecute(ctx context.Context, p *svcPlan) {
	j := p.job
	err := a.svcDoUpdate(ctx, &j, p)
	if err == nil {
		a.svcFinishOK(&j)
		return
	}
	var se *svcStepErr
	reason := "Der Dienst antwortet nach dem Update nicht"
	if errors.As(err, &se) {
		reason = "Schritt „" + se.step + "“ fehlgeschlagen"
	}
	a.svcStep(&j, "Rückfall auf die vorige Version")
	if rerr := a.svcRollback(ctx, &j); rerr != nil {
		a.svcFinishFail(&j, svcPhBroken, reason+" – der Rückfall ist ebenfalls fehlgeschlagen, bitte von Hand prüfen (Sicherung: "+j.BackupDir+")")
		return
	}
	a.svcFinishFail(&j, svcPhBack, reason+" – die vorige Version läuft wieder")
}

func (a *updateAgent) svcDoUpdate(ctx context.Context, j *svcJob, p *svcPlan) error {
	x := a.svcXOf()
	if !a.svcValidJob(*j) {
		return &svcStepErr{"Prüfung"}
	}
	run := func(step, label string, argv ...string) error {
		if err := x.Run(ctx, label, nil, argv...); err != nil {
			return &svcStepErr{step}
		}
		return nil
	}
	// 1. Ordner der Sicherung (nur für root lesbar), Kopie der Compose-Datei, neue Image-Zeile
	a.svc.unitMu.Lock()
	a.svc.units = nil
	a.svc.unitMu.Unlock()
	if j.Script != "" { // das Skript läuft als root: es muss dem Stand der Versionsverwaltung entsprechen
		if err := a.svcScriptsClean(ctx, j.Script); err != nil {
			return &svcStepErr{"Prüfung der Skripte"}
		}
	}
	a.svcStep(j, "Sicherung wird vorbereitet")
	if err := run("Sicherung vorbereiten", "mkdir", "install", "-d", "-m", "0700", "--", a.svcBackupBase(), spath.Join(a.svcBackupBase(), svcSanitize(j.Service)), j.BackupDir); err != nil {
		return err
	}
	if j.EditFile != "" {
		j.EditCopy = spath.Join(j.BackupDir, "compose-orig.yml")
		if err := run("Compose-Datei sichern", "cp-orig", "cp", "-p", "--", j.EditFile, j.EditCopy); err != nil {
			return err
		}
		staged, err := x.Stage("svc-"+svcSanitize(j.ID)+".yml", []byte(p.edited))
		if err != nil {
			return &svcStepErr{"Compose-Datei ändern"}
		}
		j.Phase = svcPhChanged
		j.Edited = true
		a.svcJobPut(*j)
		err = run("Compose-Datei ändern", "cp-neu", "cp", "--", staged, j.EditFile)
		_ = x.Run(ctx, "zwischen-weg", nil, "rm", "-f", "--", staged) // die Zwischendatei bleibt nicht liegen
		if err != nil {
			return err
		}
	}
	// 2. neues Image laden; das alte Image behalten (docker kann es sonst nach dem Austausch entfernen)
	a.svcStep(j, "Neues Image wird geladen")
	keep := "pdh-svc-keep/" + svcSanitize(j.Service) + ":prev"
	if err := run("Altes Image behalten", "tag-alt", "docker", "tag", j.OldImageID, keep); err != nil {
		return err
	}
	switch {
	case j.Art == svcArtCompose:
		if err := run("Neues Image laden", "pull", append(svcCompose(*j), "pull", "--", j.ComposeSvc)...); err != nil {
			return err
		}
	case j.Script == "grafana":
		if err := run("Neues Image laden", "pull", "docker", "pull", j.NewImage); err != nil {
			return err
		}
	}
	// 3. anhalten und Daten sichern
	j.Phase = svcPhChanged
	a.svcStep(j, "Dienst wird angehalten")
	if err := run("Dienst anhalten", "stop", "docker", "stop", "-t", "60", j.Service); err != nil {
		return err
	}
	a.svcStep(j, "Daten werden gesichert")
	// Die Auswahl gilt nach dem Anhalten noch einmal; ein Problem (Ordner fehlt, ist ein Symlink geworden) bricht ab,
	// bevor etwas ausgetauscht wird – der Rückfall startet dann den alten Dienst wieder.
	src, pickProblem := svcPickMounts(p.s.C.Mounts, a.repoDir, x.Stat, x.NotReal)
	if pickProblem != "" {
		return &svcStepErr{"Daten sichern"}
	}
	for i, dir := range src {
		tar := spath.Join(j.BackupDir, strconv.Itoa(i)+".tar")
		if err := run("Daten sichern", "tar", "tar", "--numeric-owner", "-C", dir, "-cpf", tar, "."); err != nil {
			return err
		}
		if err := run("Sicherung prüfen", "tar-pruefen", "tar", "-tf", tar); err != nil {
			return err
		}
		j.Backups = append(j.Backups, svcBackupItem{Src: dir, Tar: tar})
		if err := a.svcJobPut(*j); err != nil {
			return &svcStepErr{"Auftrag speichern"}
		}
	}
	// 3b. lokale Datenbank (n8n mit Postgres auf diesem Server): sichern und prüfen, solange der Dienst steht. Scheitert
	// etwas, bricht der Auftrag ab, bevor etwas ausgetauscht wird; der Rückfall startet nur den alten Dienst.
	if j.PgDB != "" {
		a.svcStep(j, "Datenbank wird gesichert")
		dump := spath.Join(j.BackupDir, "db.dump")
		port := strconv.Itoa(j.PgPort)
		// Die Datenbank muss es geben, keine Systemdatenbank sein und der Rolle des Dienstes gehören.
		if err := run("Datenbank prüfen", "db-besitzer", "/bin/sh", "-c", svcPgOwnerScript, "sh", port, j.PgDB, j.PgUser); err != nil {
			return err
		}
		if err := run("Datenbank sichern", "db-sichern", "/bin/sh", "-c", svcPgDumpScript, "sh", port, j.PgDB, dump); err != nil {
			return err
		}
		if ex, dir := x.Stat(dump); !ex || dir {
			return &svcStepErr{"Datenbank sichern"}
		}
		if n, err := x.DirSize(ctx, dump); err != nil || n < 1 {
			return &svcStepErr{"Datenbank sichern"}
		}
		if err := run("Datenbanksicherung prüfen", "db-pruefen", "/bin/sh", "-c", svcPgListScript, "sh", dump); err != nil {
			return err
		}
		// Der Dump gehört zu diesem Auftrag: Prüfsumme merken, Datenbankname im Kopf muss stimmen.
		sha, err := x.FileSHA256(ctx, dump)
		if err != nil || !svcShaRe.MatchString(sha) {
			return &svcStepErr{"Datenbank sichern"}
		}
		if name, err := x.DumpDBName(ctx, dump); err != nil || name != j.PgDB {
			return &svcStepErr{"Datenbanksicherung prüfen"}
		}
		j.DBDump, j.DBSHA = dump, sha
		if err := a.svcJobPut(*j); err != nil {
			return &svcStepErr{"Auftrag speichern"}
		}
	}
	// 4. austauschen – erst, wenn „Swapped“ gespeichert ist (sonst überspränge ein Wiederanlauf die Wiederherstellung)
	a.svcStep(j, "Neue Version wird eingerichtet")
	j.Swapped = true
	if err := a.svcJobPut(*j); err != nil {
		j.Swapped = false // nichts ist ausgetauscht: der Rückfall startet nur den alten Dienst
		return &svcStepErr{"Auftrag speichern"}
	}
	switch j.Art {
	case svcArtCompose:
		if err := run("Austausch", "up", append(svcCompose(*j), "up", "-d", "--no-deps", "--force-recreate", "--", j.ComposeSvc)...); err != nil {
			return err
		}
	default:
		// Der alte Container bleibt unter einem anderen Namen stehen (angehalten); das Skript legt den Dienst unter dem
		// alten Namen neu an.
		if err := run("Alten Container zur Seite stellen", "rename", "docker", "rename", j.Service, j.Held); err != nil {
			return err
		}
		script := spath.Join(a.repoDir, "scripts", "install-grafana.sh")
		env := []string{"PDH_GRAFANA_IMAGE=" + j.NewImage}
		if j.Script == "codeserver" {
			script = spath.Join(a.repoDir, "scripts", "install-code-server.sh")
			env = []string{"PDH_CODESERVER_VERSION=" + j.Target}
			if j.Port > 0 {
				env = append(env, "PDH_CODESERVER_PORT="+strconv.Itoa(j.Port))
			}
		}
		if err := a.svcScriptsClean(ctx, j.Script); err != nil { // noch einmal unmittelbar vor dem Lauf
			return &svcStepErr{"Prüfung der Skripte"}
		}
		if err := x.Run(ctx, "skript", env, "/bin/bash", script); err != nil {
			return &svcStepErr{"Austausch"}
		}
	}
	// 5. prüfen
	a.svcStep(j, "Neue Version wird geprüft")
	if err := a.svcVerify(ctx, j); err != nil {
		return err
	}
	return nil
}

// svcFind: der Container mit diesem Namen aus der Erkennung.
func (a *updateAgent) svcFindContainer(ctx context.Context, name string) (svcContainer, bool, error) {
	cs, err := a.svcOpsOf().Containers(ctx)
	if err != nil {
		return svcContainer{}, false, err
	}
	for _, c := range cs {
		if c.Name == name {
			return c, true, nil
		}
	}
	return svcContainer{}, false, nil
}

// svcVerify: läuft der Dienst mit dem Ziel, antwortet er, bleibt er 60 s ohne Neustart stehen?
func (a *updateAgent) svcVerify(ctx context.Context, j *svcJob) error {
	bad := &svcStepErr{"Prüfung der neuen Version"}
	sleep := a.sleepFn()
	var first svcContainer
	healthy := func(c svcContainer) bool {
		if c.Health == "unhealthy" || c.Health == "starting" {
			return false
		}
		if j.HealthURL == "" {
			return c.Health == "healthy"
		}
		hctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		code, _, err := a.svcOpsOf().HTTPGet(hctx, j.HealthURL)
		return err == nil && code == 200
	}
	started := false
	for i := 0; i < svcStartPolls && !started; i++ {
		c, ok, err := a.svcFindContainer(ctx, j.Service)
		if err == nil && ok && c.Running && !c.Restarting && a.svcIsTarget(j, c) && healthy(c) {
			first, started = c, true
			break
		}
		sleep(svcPoll)
	}
	if !started {
		return bad
	}
	for i := 0; i < svcStablePolls; i++ {
		sleep(svcPoll)
		c, ok, err := a.svcFindContainer(ctx, j.Service)
		if err != nil || !ok || !c.Running || c.Restarting || c.StartedAt != first.StartedAt || c.Restarts != first.Restarts || !a.svcIsTarget(j, c) {
			return bad
		}
	}
	if c, ok, err := a.svcFindContainer(ctx, j.Service); err != nil || !ok || !healthy(c) {
		return bad
	}
	return nil
}

// svcIsTarget: das läuft wirklich das Ziel (Image-Angabe bzw. neues Image bei beweglichem Tag, Version von code-server).
func (a *updateAgent) svcIsTarget(j *svcJob, c svcContainer) bool {
	if c.ImageID == j.OldImageID {
		return false
	}
	if j.Script == "codeserver" {
		v, err := a.svcOpsOf().CodeServerPackage(context.Background(), c.Name)
		return err == nil && svcFirstVersion(v) == j.Target
	}
	if j.Moving {
		return true
	}
	return c.Image == j.NewImage
}

// ── Rückfall ──────────────────────────────────────────────────────────────

// svcRollback stellt den Stand vor dem Auftrag wieder her (mehrfach aufrufbar). Fehler: der Rückfall ist unvollständig.
func (a *updateAgent) svcRollback(ctx context.Context, j *svcJob) error {
	x := a.svcXOf()
	if !a.svcValidJob(*j) {
		return errors.New("ungültiger Auftrag")
	}
	// Frischer Kontext, unabhängig davon, warum der Auftrag abbrach (Zeitablauf!), und erst wenn keine Einheit des
	// Auftrags mehr läuft: Der Rückfall überlappt nie mit einem noch laufenden Schritt.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Hour)
	defer cancel()
	x.WaitIdle(ctx)
	var firstErr error
	note := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	run := func(label string, ignore bool, argv ...string) {
		if err := x.Run(ctx, label, nil, argv...); err != nil && !ignore {
			note(err)
		}
	}
	// restoreData spielt die Sicherung zurück. Erst werden alle Archive und Pfade geprüft, erst danach wird irgendein
	// Ordner geleert. false: die Wiederherstellung ist nicht gelungen (bei Prüffehlern ohne etwas zu leeren) – der Aufrufer startet den alten
	// Dienst dann nicht auf halb zurückgespielten oder bereits migrierten Daten.
	restoreData := func() bool {
		if !j.Swapped {
			return true
		}
		// Die Datenbanksicherung wird vor allem anderen geprüft: vorhanden, nicht leer, von pg_restore lesbar.
		if j.PgDB != "" {
			if j.DBDump == "" || j.DBSHA == "" || !a.svcPgOK(*j) {
				note(errors.New("Datenbanksicherung fehlt – bitte von Hand prüfen (Sicherung: " + j.BackupDir + ")"))
				return false
			}
			if ex, dir := x.Stat(j.DBDump); !ex || dir {
				note(errors.New("Datenbanksicherung fehlt – bitte von Hand prüfen (Sicherung: " + j.BackupDir + ")"))
				return false
			}
			if n, err := x.DirSize(ctx, j.DBDump); err != nil || n < 1 {
				note(errors.New("Datenbanksicherung leer – bitte von Hand prüfen (Sicherung: " + j.BackupDir + ")"))
				return false
			}
			if err := x.Run(ctx, "db-pruefen-rueck", nil, "/bin/sh", "-c", svcPgListScript, "sh", j.DBDump); err != nil {
				note(errors.New("Datenbanksicherung nicht lesbar – bitte von Hand prüfen (Sicherung: " + j.BackupDir + ")"))
				return false
			}
			// Der Dump muss genau der sein, der in diesem Auftrag gesichert wurde (Prüfsumme) und zur Datenbank des Auftrags gehören.
			if sha, err := x.FileSHA256(ctx, j.DBDump); err != nil || sha != j.DBSHA {
				note(errors.New("Datenbanksicherung stimmt nicht mit dem Auftrag überein – bitte von Hand prüfen (Sicherung: " + j.BackupDir + ")"))
				return false
			}
			if name, err := x.DumpDBName(ctx, j.DBDump); err != nil || name != j.PgDB {
				note(errors.New("Datenbanksicherung gehört zu einer anderen Datenbank – bitte von Hand prüfen (Sicherung: " + j.BackupDir + ")"))
				return false
			}
			// Die Datenbank gibt es noch, ist keine Systemdatenbank und gehört weiterhin der Rolle des Dienstes.
			if err := x.Run(ctx, "db-besitzer-rueck", nil, "/bin/sh", "-c", svcPgOwnerScript, "sh", strconv.Itoa(j.PgPort), j.PgDB, j.PgUser); err != nil {
				note(errors.New("Datenbank oder Eigentümer stimmt nicht – bitte von Hand prüfen (Sicherung: " + j.BackupDir + ")"))
				return false
			}
		}
		for _, b := range j.Backups {
			if !(svcDataPathOK(b.Src, a.repoDir)) || !strings.HasPrefix(b.Tar, j.BackupDir+"/") || !svcSafePath(b.Tar) {
				note(errors.New("ungültiger Eintrag der Sicherung"))
				return false
			}
			// Kein Symlink in irgendeiner Pfadkomponente (sonst träfe das Leeren ein anderes Verzeichnis des Rechners)
			if x.NotReal(b.Src) {
				note(errors.New("Datenordner ist (oder liegt hinter) einem Symlink"))
				return false
			}
			ex, _ := x.Stat(b.Tar)
			if !ex {
				note(errors.New("Sicherung fehlt"))
				return false
			}
			if n, err := x.DirSize(ctx, b.Tar); err != nil || n < svcMinArchive {
				note(errors.New("Sicherung zu klein"))
				return false
			}
			if err := x.Run(ctx, "tar-pruefen-rueck", nil, "tar", "-tf", b.Tar); err != nil {
				note(errors.New("Sicherung nicht lesbar"))
				return false
			}
		}
		// Erst die Datenbank (eine Transaktion: ganz oder gar nicht), danach die Ordner. Scheitert sie, bleiben die Ordner
		// unberührt und der Dienst gestoppt.
		if j.PgDB != "" {
			if err := x.Run(ctx, "db-zurueck", nil, "/bin/sh", "-c", svcPgRestoreScript, "sh", strconv.Itoa(j.PgPort), j.PgDB, j.DBDump); err != nil {
				note(errors.New("Datenbank ließ sich nicht zurückspielen – bitte von Hand prüfen (Sicherung: " + j.BackupDir + ")"))
				return false
			}
		}
		ok := true
		for _, b := range j.Backups {
			// -xdev: nie über eine Einhängegrenze hinweg löschen
			if err := x.Run(ctx, "daten-leeren", nil, "find", b.Src, "-xdev", "-mindepth", "1", "-delete"); err != nil {
				note(err)
				return false
			}
			if err := x.Run(ctx, "daten-zurueck", nil, "tar", "--numeric-owner", "-C", b.Src, "-xpf", b.Tar); err != nil {
				note(err)
				ok = false
			}
		}
		return ok
	}
	// Compose-Datei zuerst, damit der Neustart das alte Image meint
	if j.Edited && j.EditCopy != "" && j.EditFile != "" {
		run("compose-zurueck", false, "cp", "--", j.EditCopy, j.EditFile)
	}
	switch j.Art {
	case svcArtCompose:
		if j.Swapped {
			// Läuft der neue Container nach dem Anhalten-Versuch noch (oder lässt sich das nicht feststellen), wird nichts
			// geleert und nichts gestartet: die Daten blieben sonst unter einem laufenden Dienst gelöscht.
			stopped := true
			if err := x.Run(ctx, "neu-anhalten", nil, "docker", "stop", "-t", "60", j.Service); err != nil {
				c, found, ferr := a.svcFindContainer(ctx, j.Service)
				if ferr != nil || (found && c.Running) {
					note(errors.New("Dienst ließ sich nicht anhalten – bitte von Hand: docker stop " + j.Service + ", dann Daten aus der Sicherung zurückspielen"))
					stopped = false
				}
			}
			if stopped && j.PgDB != "" {
				// Mit Datenbank gilt „gestoppt“ nur, wenn es belegt ist: nie zurückspielen unter einem laufenden n8n.
				if !a.svcPgStopped(ctx, j) {
					note(errors.New("Dienst läuft noch – bitte von Hand: docker stop " + j.Service + ", dann Daten und Datenbank aus der Sicherung zurückspielen (Sicherung: " + j.BackupDir + ")"))
					stopped = false
				}
			}
			if stopped && restoreData() {
				run("tag-zurueck", false, "docker", "tag", j.OldImageID, j.OldImage)
				run("alt-start", false, append(svcCompose(*j), "up", "-d", "--no-deps", "--force-recreate", "--pull", "never", "--", j.ComposeSvc)...)
			}
		} else {
			run("alt-start", true, "docker", "start", j.Service)
		}
	default:
		cur, curOK, _ := a.svcFindContainer(ctx, j.Service)
		held, heldOK, _ := a.svcFindContainer(ctx, j.Held)
		switch {
		case heldOK && held.ImageID == j.OldImageID:
			removed := true
			if curOK && cur.ImageID != j.OldImageID {
				// nur der neue Container, nie der alte; scheitert das Entfernen, wird nichts geleert und nichts gestartet
				if err := x.Run(ctx, "neu-entfernen", nil, "docker", "rm", "-f", j.Service); err != nil {
					note(errors.New("neuer Container ließ sich nicht entfernen – bitte von Hand: docker rm -f " + j.Service))
					removed = false
				}
			}
			if removed && restoreData() {
				run("alt-umbenennen", false, "docker", "rename", j.Held, j.Service)
				run("alt-start", false, "docker", "start", j.Service)
			}
		case curOK && cur.ImageID == j.OldImageID:
			if restoreData() {
				run("alt-start", false, "docker", "start", j.Service)
			}
		default:
			note(errors.New("alter Container nicht gefunden"))
		}
		if j.Swapped && j.Script != "" {
			// Die Festlegung der Version wird ohne das Skript zurückgesetzt (das Skript läuft nur nach der Prüfung der Dateien).
			pinFile := "/etc/pdh/grafana.image"
			if j.Script == "codeserver" {
				pinFile = "/etc/pdh/code-server.version"
			}
			switch {
			case j.OldPin == "":
				run("pin-zurueck", false, "rm", "-f", "--", pinFile)
			case svcTagishRe.MatchString(j.OldPin):
				if staged, err := x.Stage("svc-pin-"+svcSanitize(j.ID), []byte(j.OldPin+"\n")); err != nil {
					note(err)
				} else {
					run("pin-zurueck", false, "cp", "--", staged, pinFile)
					run("zwischen-weg", true, "rm", "-f", "--", staged)
				}
			default:
				note(errors.New("ungültige Festlegung"))
			}
		}
	}
	// läuft der alte Stand wieder?
	if firstErr == nil {
		ok := false
		for i := 0; i < 12 && !ok; i++ {
			c, found, err := a.svcFindContainer(ctx, j.Service)
			ok = err == nil && found && c.Running && !c.Restarting && c.ImageID == j.OldImageID
			if !ok {
				a.sleepFn()(svcPoll)
			}
		}
		if !ok {
			firstErr = errors.New("der alte Dienst läuft nicht")
		}
	}
	return firstErr
}

// ── Abschluss ─────────────────────────────────────────────────────────────

func (a *updateAgent) svcFinishOK(j *svcJob) {
	x := a.svcXOf()
	if j.Art == svcArtScript {
		// der zur Seite gestellte alte Container wird nicht mehr gebraucht – nur, wenn es wirklich der alte ist
		if h, ok, _ := a.svcFindContainer(context.Background(), j.Held); ok && h.ImageID == j.OldImageID {
			_ = x.Run(context.Background(), "alt-entfernen", nil, "docker", "rm", j.Held)
		}
	}
	a.svcPruneBackups(j)
	j.Phase, j.OK, j.EndedAt, j.Step = svcPhDone, true, a.now(), "Fertig"
	j.Result = "Auf " + svcShow(j) + " aktualisiert"
	a.svcJobPut(*j)
	a.svcStateUpdate(func(st *svcState) {
		e := a.svcEntryOf(st, j.Service)
		delete(e.Failed, j.Target)
		e.Check = svcCheckRes{} // neu prüfen: die laufende Version hat sich geändert
		e.Last = &svcLastRun{At: j.EndedAt, From: j.From, Target: svcShow(j), OK: true, Source: j.Source, Message: j.Result}
	})
	log.Printf("zusatzdienste: %s aktualisiert (%s)", j.Service, j.Source)
}

func svcShow(j *svcJob) string {
	if j.Moving {
		return "neuer Stand"
	}
	return j.Target
}

func (a *updateAgent) svcFinishFail(j *svcJob, phase, reason string) {
	j.Phase, j.OK, j.EndedAt, j.Step, j.Result = phase, false, a.now(), "Gescheitert", reason
	a.svcJobPut(*j)
	a.svcStateUpdate(func(st *svcState) {
		e := a.svcEntryOf(st, j.Service)
		if e.Failed == nil {
			e.Failed = map[string]string{}
		}
		e.Failed[j.Target] = reason
		e.Last = &svcLastRun{At: j.EndedAt, From: j.From, Target: svcShow(j), OK: false, Source: j.Source, Message: reason}
	})
	log.Printf("zusatzdienste: Update von %s gescheitert (%s)", j.Service, phase)
}

var svcStampRe = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}$`)

// svcPruneBackups: je Dienst bleiben die letzten svcKeepBackups Sicherungen.
func (a *updateAgent) svcPruneBackups(j *svcJob) {
	x := a.svcXOf()
	dir := spath.Join(a.svcBackupBase(), svcSanitize(j.Service))
	names, err := x.ReadDir(dir)
	if err != nil {
		return
	}
	var stamps []string
	for _, n := range names {
		if svcStampRe.MatchString(n) {
			stamps = append(stamps, n)
		}
	}
	sort.Strings(stamps)
	for len(stamps) > svcKeepBackups {
		old := spath.Join(dir, stamps[0])
		stamps = stamps[1:]
		if old == j.BackupDir {
			continue
		}
		_ = x.Run(context.Background(), "sicherung-alt", nil, "rm", "-rf", "--", old)
	}
}

// ── Wiederanlauf nach Neustart des Agenten ────────────────────────────────

// svcResume: beim Start des Agenten. Ein offener Auftrag wird zurückgestellt (der Agent weiß nicht, wie weit der Austausch
// kam); ein Lauf für die Dienste mit Haken, der nach einem PDH-Update noch anstand, wird verworfen und vermerkt.
func (a *updateAgent) svcResume() {
	b, err := os.ReadFile(svcJobFile())
	if err == nil {
		var j svcJob
		if json.Unmarshal(b, &j) == nil {
			a.svc.jobMu.Lock()
			a.svc.job = j
			a.svc.jobMu.Unlock()
			if j.open() {
				log.Printf("zusatzdienste: Auftrag für %s war offen – der vorige Stand wird wiederhergestellt", j.Service)
				go a.svcResumeJob(j)
			}
		}
	}
	if a.svcSnapshot().AutoPending { // der Lauf wird nicht nachgeholt, sondern verworfen und vermerkt
		a.svcAutoDiscard("Der Agent wurde vor dem Lauf neu gestartet – bitte den Dienst per Knopf aktualisieren")
	}
}

func (a *updateAgent) svcResumeJob(j svcJob) {
	var release func()
	for i := 0; i < 240; i++ {
		r, busy := a.lockTryExclusive(lockService)
		if busy == "" {
			release = r
			break
		}
		a.sleepFn()(30 * time.Second)
	}
	if release == nil {
		return
	}
	defer release()
	ctx := context.Background()
	if err := a.svcRollback(ctx, &j); err != nil {
		a.svcFinishFail(&j, svcPhBroken, "Der Agent wurde während des Updates beendet, der Rückfall ist fehlgeschlagen – bitte von Hand prüfen (Sicherung: "+j.BackupDir+")")
		return
	}
	a.svcFinishFail(&j, svcPhBack, "Der Agent wurde während des Updates beendet – die vorige Version läuft wieder")
}

// ── Haken: nach dem PDH-Update ────────────────────────────────────────────

// svcAfterPDHUpdate: ein PDH-Update ist erfolgreich beendet – die Dienste mit Haken folgen. Der Lauf wird nur in diesem
// Agenten und nur einmal versucht: Wird er ausgelassen (Sperre belegt, Docker nicht lesbar) oder der Agent startet vorher
// neu, wird er verworfen und je Dienst unter „Zuletzt“ vermerkt – er läuft nie Tage später von selbst nach.
func (a *updateAgent) svcAfterPDHUpdate() {
	if a.mode != "systemd" {
		return
	}
	want := false
	for _, e := range a.svcSnapshot().Services {
		if e.Auto {
			want = true
		}
	}
	if !want {
		return
	}
	a.svcStateUpdate(func(st *svcState) { st.AutoPending = true })
	if a.jobManual {
		return // Tests rufen svcAutoRun selbst
	}
	go a.svcAutoRun()
}

// svcAutoDiscard: der Lauf nach dem PDH-Update findet nicht statt – verwerfen und bei den Diensten mit Haken vermerken.
func (a *updateAgent) svcAutoDiscard(reason string) {
	log.Printf("zusatzdienste: Lauf nach dem PDH-Update ausgelassen")
	now := a.now()
	a.svcStateUpdate(func(st *svcState) {
		st.AutoPending = false
		for k, e := range st.Services {
			if e != nil && e.Auto {
				a.svcEntryOf(st, k).Last = &svcLastRun{At: now, OK: false, Source: svcSrcAuto, Message: "Nicht aktualisiert: " + reason}
			}
		}
	})
}

// svcAutoOK: darf der Haken diesen Dienst anfassen? Nur feste, nummerierte Tags, nur Neben- und Korrekturversionen,
// nichts, was schon einmal gescheitert ist.
func svcAutoOK(s svcService, v svcItemView, e *svcEntry) bool {
	if v.Target == "" || v.State != svcStNeu || v.Major || s.Moving || strings.HasPrefix(v.Target, "digest:") || !svcNumberedTagRe.MatchString(s.Ref.Tag) {
		return false
	}
	if _, bad := e.Failed[v.Target]; bad {
		return false
	}
	return true
}

// svcAutoRun aktualisiert nacheinander alle Dienste mit Haken, die ein neues Ziel nach svcAutoOK haben. Ein Fehler
// stoppt nie das PDH-Update (es ist längst fertig) und rollt nur den betroffenen Dienst zurück; das Ergebnis steht je
// Dienst in „Last“.
func (a *updateAgent) svcAutoRun() {
	if !a.svc.autoMu.TryLock() {
		return
	}
	defer a.svc.autoMu.Unlock()
	d := a.svcAutoDelay
	if d == 0 {
		d = svcAutoDelayDefault
	}
	a.sleepFn()(d)
	var release func()
	for i := 0; i < svcAutoLockTries; i++ {
		r, busy := a.lockTryExclusive(lockService)
		if busy == "" {
			release = r
			break
		}
		a.sleepFn()(svcAutoLockWait)
	}
	if release == nil {
		a.svcAutoDiscard("Die Sperre war belegt (anderes Update) – bitte den Dienst per Knopf aktualisieren")
		return
	}
	defer release()
	if a.svcJobOpen() { // ein offener Auftrag wird nie überschrieben (svc-job.json)
		a.svcAutoDiscard("Ein anderer Auftrag war noch offen – bitte den Dienst per Knopf aktualisieren")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Hour)
	defer cancel()
	if a.svcAvailableForJob(ctx) != nil {
		a.svcStateUpdate(func(st *svcState) { st.AutoPending = false })
		return
	}
	_, _ = a.svcCheck(ctx, true)
	svcs, err := a.svcDetect(ctx, true)
	if err != nil {
		a.svcAutoDiscard("Docker war nicht abfragbar – bitte den Dienst per Knopf aktualisieren")
		return
	}
	for _, s := range svcs {
		st := a.svcSnapshot()
		e := st.Services[s.Key]
		if e == nil || !e.Auto {
			continue
		}
		v := a.svcView(s, e)
		if !svcAutoOK(s, v, e) {
			continue
		}
		if a.svcJobOpen() {
			break
		}
		plan, err := a.svcPlanFor(ctx, s, svcUpdateReq{Service: s.Key, Expect: v.Target, By: "PDH-Update", Source: svcSrcAuto})
		if err != nil {
			reason := svcErrText(err)
			a.svcStateUpdate(func(st *svcState) {
				en := a.svcEntryOf(st, s.Key)
				en.Last = &svcLastRun{At: a.now(), From: s.Installed, Target: v.Target, OK: false, Source: svcSrcAuto, Message: "Nicht aktualisiert: " + reason}
			})
			continue
		}
		a.svcJobPut(plan.job)
		a.svcExecute(ctx, plan)
	}
	a.svcStateUpdate(func(st *svcState) { st.AutoPending = false })
}
