package main

// Updates der Zusatzdienste: der Auftrag. Ein Auftrag zur Zeit je Rechner (gemeinsame Sperre lockService).
// Schritte: prüfen und laden, sichern (Dienst anhalten, Volumes als tar, Compose-Datei), austauschen, prüfen,
// bei einem Fehler automatisch zurück (Daten aus der Sicherung, alte Image-Angabe bzw. Programmdatei). Der
// Auftrag läuft in einem Zug; startet der Agent währenddessen neu, endet er als „unklar“ (svcLoad).
// Inhalte von Compose- und .env-Dateien kommen nie ins Protokoll – nur Dienstname und Image-Angabe.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	svcBackupRoot  = "/var/lib/pdh/svc-backup"
	svcCacheRoot   = "/var/cache/pdh-updater/svc"
	svcKeepBackups = 2
	svcMinFree     = 2 << 30
	svcWaitStart   = 180 * time.Second
	svcWaitStable  = 60 * time.Second
	svcPollEvery   = 5 * time.Second
	svcJobMax      = 45 * time.Minute

	svcKindUpdate   = "update"
	svcKindRollback = "rollback"
)

type svcStartReq struct {
	Kind, Service, Version, By, Source string
	Force                              bool
}

type svcNeedConfirm struct{ Reason string }

func (e *svcNeedConfirm) Error() string { return e.Reason }

var (
	errSvcRunning = errors.New("Ein Update eines Zusatzdienstes läuft bereits")
	errSvcNoPrev  = errors.New("Es gibt keine vorige Version zum Zurückgehen")
	errSvcTarget  = errors.New("Die Karte hat eine andere Version gezeigt – bitte neu laden")
)

func (a *updateAgent) svcBackupBase() string {
	if a.svcBackupDir != "" {
		return a.svcBackupDir
	}
	return svcBackupRoot
}

func (a *updateAgent) svcCacheBase() string {
	if a.svcCacheDir != "" {
		return a.svcCacheDir
	}
	return svcCacheRoot
}

// svcImageText: die Image-Angabe mit neuem Tag (Text wie in der Datei: Registry bleibt, wie sie dort steht).
func svcImageText(old, oldTag, newTag string) string {
	if oldTag != "" && strings.HasSuffix(old, ":"+oldTag) {
		return strings.TrimSuffix(old, ":"+oldTag) + ":" + newTag
	}
	return old + ":" + newTag
}

func svcFind(svcs []svcService, key string) (svcService, bool) {
	for _, s := range svcs {
		if s.Key == key {
			return s, true
		}
	}
	return svcService{}, false
}

// svcPrepare prüft alles, legt den Auftrag an und nimmt die Sperre. Der Aufrufer führt svcRun aus.
func (a *updateAgent) svcPrepare(ctx context.Context, req svcStartReq) (svcJob, svcService, func(), error) {
	a.svc.startMu.Lock()
	defer a.svc.startMu.Unlock()
	none := svcJob{}
	if req.Kind != svcKindUpdate && req.Kind != svcKindRollback {
		return none, svcService{}, nil, errors.New("Unbekannte Aktion")
	}
	if ok, reason, _ := a.svcAvailable(ctx); !ok {
		return none, svcService{}, nil, errors.New(reason)
	}
	if cur, _ := a.svcSnapshot(); cur.open() {
		return none, svcService{}, nil, errSvcRunning
	}
	a.mu.RLock()
	running := a.status.Running
	a.mu.RUnlock()
	switch {
	case a.singleJobActive():
		return none, svcService{}, nil, errors.New("Ein Update-Auftrag läuft bereits")
	case running:
		return none, svcService{}, nil, errors.New("Ein Update läuft bereits")
	case a.osNetBusy():
		return none, svcService{}, nil, errors.New(osNetPendingMsg)
	}
	if h := a.lockHolder(); h != "" {
		return none, svcService{}, nil, newLockBusy(h)
	}
	svcs, err := a.svcDetect(ctx, true)
	if err != nil {
		return none, svcService{}, nil, errors.New("Docker lässt sich nicht abfragen – bitte später erneut versuchen")
	}
	s, ok := svcFind(svcs, req.Service)
	if !ok || s.Art == svcArtReportOn {
		return none, svcService{}, nil, errors.New("Dieser Dienst wird vom PDH nicht aktualisiert")
	}
	if !s.C.Running {
		return none, svcService{}, nil, errors.New("Der Dienst läuft nicht – es gibt nichts zu aktualisieren")
	}
	_, st := a.svcSnapshot()
	e := st.Services[s.Key]
	if e == nil {
		e = &svcEntry{FirstSeen: map[string]time.Time{}}
	}
	view := a.svcView(s, e, svcJob{})
	j := svcJob{ID: strconv.FormatInt(a.now().UnixNano(), 36) + "-" + strconv.FormatInt(a.svc.jobSeq.Add(1), 10), Kind: req.Kind,
		Service: s.Key, Art: s.Art, By: req.By, Source: req.Source, StartedAt: a.now(), Step: svcStepCheck}
	var parts []string
	switch req.Kind {
	case svcKindUpdate:
		target := strings.TrimSpace(req.Version)
		if req.Source == srcWindow {
			target = view.AutoTarget
		} else if target == "" {
			target = view.Target
		}
		if target == "" || (target != view.Target && target != view.AutoTarget) {
			return none, svcService{}, nil, errSvcTarget
		}
		if target == s.Installed {
			return none, svcService{}, nil, fmt.Errorf("%s ist schon auf Version %s", s.Title, s.Installed)
		}
		rel := svcReleased(e, target, svcCheckPublished(e.Check, target))
		if strings.HasPrefix(target, "digest:") {
			rel = e.FirstSeen[target]
		}
		for _, f := range e.Failed {
			if f.Version == target {
				if req.Source == srcWindow {
					return none, svcService{}, nil, errors.New("Version schon einmal gescheitert")
				}
				parts = append(parts, fmt.Sprintf("Version %s ist schon einmal gescheitert (%s).", f.Version, f.Reason))
			}
		}
		if req.Source == srcWindow {
			if !svcAutoOK(rel, a.now()) {
				return none, svcService{}, nil, errors.New("Karenzzeit läuft noch")
			}
		} else {
			if view.Major && target == view.Target && target != view.AutoTarget {
				parts = append(parts, "Das ist ein Hauptversionssprung – Hinweise des Herstellers vorher lesen, Daten können umgebaut werden.")
			}
			if !svcAutoOK(rel, a.now()) {
				parts = append(parts, "Die Version ist erst seit kurzem erschienen.")
			}
		}
		if s.Art == svcArtBinary {
			if !svcOllamaPrefixOK(s.Ollama.Prefix) {
				return none, svcService{}, nil, errors.New("Ollama liegt nicht unter /usr oder /usr/local – das PDH aktualisiert es nicht")
			}
		}
		j.From, j.To = s.Installed, target
		if strings.HasPrefix(target, "digest:") {
			j.To = s.Ref.Tag + " (neuer Stand)"
		}
		j.ToRef = target
	case svcKindRollback:
		p := e.Previous
		if p == nil || p.Backup == "" || p.To != s.Installed {
			return none, svcService{}, nil, errSvcNoPrev
		}
		if v := strings.TrimSpace(req.Version); v == "" || v != p.Version {
			return none, svcService{}, nil, errSvcTarget
		}
		parts = append(parts, "Alles, was der Dienst seit dem Update geändert oder gespeichert hat, geht dabei verloren – die Daten werden aus der Sicherung vor dem Update zurückgespielt.")
		j.From, j.To, j.ToRef, j.Backup = s.Installed, p.Version, p.Version, p.Backup
		j.Step = svcStepRestore
	}
	if len(parts) > 0 && !req.Force {
		verb := "aktualisieren"
		if req.Kind == svcKindRollback {
			verb = "zurücksetzen"
		}
		return none, svcService{}, nil, &svcNeedConfirm{Reason: strings.Join(parts, " ") + " Trotzdem " + verb + "?"}
	}
	if free, ok := a.svcOpsOf().FreeSpace(a.svcBackupBase()); ok && free < svcMinFree {
		return none, svcService{}, nil, fmt.Errorf("Zu wenig freier Platz für die Sicherung (%s frei, mindestens %s nötig)", svcFmtSize(free), svcFmtSize(svcMinFree))
	}
	release, busy := a.lockTryExclusive(lockService)
	if busy != "" {
		return none, svcService{}, nil, newLockBusy(busy)
	}
	a.svcPutJob(j)
	log.Printf("zusatzdienste: Auftrag %s für %s von %s (%s)", req.Kind, s.Key, req.By, req.Source)
	return j, s, release, nil
}

func svcCheckPublished(ck svcCheckRes, version string) time.Time {
	switch version {
	case ck.Latest:
		return ck.LatestAt
	case ck.SameMajor:
		return ck.SameAt
	}
	return time.Time{}
}

// svcStart startet den Auftrag im Hintergrund.
func (a *updateAgent) svcStart(ctx context.Context, req svcStartReq) (svcJob, error) {
	j, s, release, err := a.svcPrepare(ctx, req)
	if err != nil {
		return svcJob{}, err
	}
	if a.svcSync {
		a.svcRun(j, s, release)
	} else {
		go a.svcRun(j, s, release)
	}
	cur, _ := a.svcSnapshot()
	return cur, nil
}

// ── Ausführung ────────────────────────────────────────────────────────────

func (a *updateAgent) svcStep(j *svcJob, step string) {
	j.Step, j.StepAt = step, a.now()
	a.svcPutJob(*j)
}

// svcFinish beendet den Auftrag und schreibt den letzten Lauf, die Zustände und die Protokollzeile.
func (a *updateAgent) svcFinish(j *svcJob, s svcService, outcome, msg string, mutate func(*svcEntry)) {
	now := a.now()
	j.Outcome, j.Result, j.EndedAt = outcome, msg, now
	ok := outcome == svcOutOK || outcome == svcOutRollback
	lr := &svcLastRun{ID: j.ID, Kind: j.Kind, From: j.From, To: j.To, Outcome: outcome, Message: msg, At: now, OK: ok, Source: j.Source}
	a.svcStateUpdate(func(st *svcState) {
		e := a.svcEntryOf(st, s.Key)
		e.LastRun = lr
		if mutate != nil {
			mutate(e)
		}
	})
	a.svcPutJob(*j)
	a.svc.statMu.Lock()
	a.svc.statAt = time.Time{}
	a.svc.statMu.Unlock()
	log.Printf("zusatzdienste: %s %s %s → %s: %s (%s)", j.Kind, s.Key, j.From, j.To, outcome, msg)
}

func svcMarkFailed(e *svcEntry, version, reason string, at time.Time) {
	for i := range e.Failed {
		if e.Failed[i].Version == version {
			e.Failed[i] = svcFailed{Version: version, Reason: reason, At: at}
			return
		}
	}
	e.Failed = append(e.Failed, svcFailed{Version: version, Reason: reason, At: at})
}

// svcErrText: ein Satz ohne Pfade und Rohausgaben (Docker-Ausgaben können Pfade und Namen enthalten).
func svcErrText(err error) string {
	if err == nil {
		return ""
	}
	s := strings.TrimSpace(err.Error())
	if len(s) > 300 {
		s = s[:300] + " …"
	}
	return s
}

// svcRun führt den Auftrag aus und gibt die Sperre am Ende frei.
func (a *updateAgent) svcRun(j svcJob, s svcService, release func()) {
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), svcJobMax)
	defer cancel()
	switch j.Kind {
	case svcKindUpdate:
		a.svcDoUpdate(ctx, j, s)
	case svcKindRollback:
		a.svcDoRollback(ctx, j, s)
	}
}

// svcNewRef: die Image-Angabe der Zielversion (Text) für compose und Skript.
func svcNewRef(s svcService, target string) string {
	if strings.HasPrefix(target, "digest:") {
		return s.C.Image // gleiche Angabe, neuer Inhalt
	}
	return svcImageText(s.C.Image, s.Ref.Tag, target)
}

func (a *updateAgent) svcDoUpdate(ctx context.Context, j svcJob, s svcService) {
	ops := a.svcOpsOf()
	moving := strings.HasPrefix(j.ToRef, "digest:")
	var archive, prefix string
	// 1. Prüfen und laden – noch nichts verändert
	a.svcStep(&j, svcStepCheck)
	switch s.Art {
	case svcArtBinary:
		prefix = s.Ollama.Prefix
		rels, err := a.svcSrcOf().OllamaReleases(ctx, a.svcArch())
		var rel svcRelease
		if err == nil {
			err = errors.New("Die Version ist bei GitHub nicht mehr zu finden")
			for _, r := range rels {
				if r.Version == j.ToRef {
					rel, err = r, nil
				}
			}
		}
		if err == nil {
			if !svcCacheNameOK(rel.Name) {
				err = errors.New("Ungültiger Dateiname des Archivs")
			}
		}
		if err == nil {
			archive = filepath.ToSlash(filepath.Join(a.svcCacheBase(), "ollama-"+rel.Version+"-"+rel.Name))
			err = a.svcSrcOf().Download(ctx, rel.URL, archive, rel.SHA256)
		}
		if err != nil {
			a.svcFinish(&j, s, svcOutFailed, "Das Archiv ließ sich nicht laden und prüfen: "+svcErrText(err)+" – nichts wurde verändert.", nil)
			return
		}
	case svcArtScript:
		if s.Script == "grafana" {
			if err := ops.Pull(ctx, svcNewRef(s, j.ToRef)); err != nil {
				a.svcFinish(&j, s, svcOutFailed, "Das neue Image ließ sich nicht laden: "+svcErrText(err)+" – nichts wurde verändert.", nil)
				return
			}
		}
	default:
		if err := ops.Pull(ctx, svcNewRef(s, j.ToRef)); err != nil {
			a.svcFinish(&j, s, svcOutFailed, "Das neue Image ließ sich nicht laden: "+svcErrText(err)+" – nichts wurde verändert.", nil)
			return
		}
	}

	// 2. Sichern
	a.svcStep(&j, svcStepBackup)
	dir := path.Join(a.svcBackupBase(), s.Key, a.now().UTC().Format("20060102-150405"))
	j.Backup = dir
	a.svcPutJob(j)
	file := ""
	var origCompose []byte
	var note string
	var err error
	if s.Art == svcArtBinary {
		if err = svcCtl(ctx, ops, "stop"); err == nil {
			err = ops.OllamaBackup(ctx, dir, prefix)
		}
	} else {
		if err = ops.Stop(ctx, s.C.Name); err == nil {
			note, err = ops.Backup(ctx, dir, s.C.Mounts)
		}
		if err == nil && s.Art == svcArtCompose && s.ComposeLine {
			file = s.Compose.Files[0]
			if origCompose, err = ops.ReadFile(ctx, file); err == nil {
				err = ops.WriteFile(ctx, path.Join(dir, "compose.bak"), origCompose)
			}
		}
	}
	if err != nil {
		a.svcStartAgain(ctx, s) // nichts verändert: Dienst wieder starten
		a.svcFinish(&j, s, svcOutFailed, "Die Sicherung ist fehlgeschlagen: "+svcErrText(err)+" – der Dienst läuft mit der alten Version weiter.", nil)
		return
	}

	// 3. Austauschen
	a.svcStep(&j, svcStepSwap)
	err = a.svcSwap(ctx, ops, s, j, archive, prefix, file, origCompose, moving)
	if err == nil {
		a.svcStep(&j, svcStepVerify)
		err = a.svcWaitHealthy(ctx, s, j.ToRef)
	}
	if err != nil {
		reason := svcErrText(err)
		a.svcStep(&j, svcStepRevert)
		rerr := a.svcRevert(ctx, ops, s, dir, file, s.Installed, s.C.ImageID, s.C.Image, prefix)
		if rerr == nil {
			rerr = a.svcWaitHealthy(ctx, s, s.Installed)
		}
		at := a.now()
		if rerr == nil {
			a.svcFinish(&j, s, svcOutBack, "Das Update auf "+j.To+" ist gescheitert ("+reason+"). Die vorige Version "+j.From+" läuft wieder.",
				func(e *svcEntry) { svcMarkFailed(e, j.ToRef, reason, at) })
			return
		}
		a.svcFinish(&j, s, svcOutBroken, "Das Update auf "+j.To+" ist gescheitert ("+reason+"), und der Rückfall auf "+j.From+" hat nicht geklappt ("+svcErrText(rerr)+"). Die Sicherung liegt unter "+dir+".",
			func(e *svcEntry) { svcMarkFailed(e, j.ToRef, reason, at) })
		return
	}
	msg := s.Title + " " + j.From + " → " + j.To + ", läuft"
	if note != "" {
		msg += ". " + note
	}
	prev := &svcPrev{Version: j.From, Ref: s.C.Image, ImageID: s.C.ImageID, Backup: dir, Art: s.Art, At: a.now(), To: svcInstalledAfter(j.ToRef, j.To), File: file}
	a.svcFinish(&j, s, svcOutOK, msg, func(e *svcEntry) { e.Previous = prev })
	a.svcPrune(ctx, ops, s.Key)
}

// svcInstalledAfter: was die Karte nach dem Update als „installiert“ zeigt (bei neuem Stand eines beweglichen Tags
// bleibt der Tag, nur der Digest ändert sich – dann gilt der Tag).
func svcInstalledAfter(toRef, to string) string {
	if strings.HasPrefix(toRef, "digest:") {
		return strings.TrimSuffix(to, " (neuer Stand)")
	}
	return toRef
}

// svcCtl: systemctl <verb> ollama.
func svcCtl(ctx context.Context, ops svcOps, verb string) error {
	_, err := ops.Systemctl(ctx, verb, "ollama")
	return err
}

// svcStartAgain: den Dienst nach einem Abbruch vor dem Austausch wieder starten.
func (a *updateAgent) svcStartAgain(ctx context.Context, s svcService) {
	ops := a.svcOpsOf()
	if s.Art == svcArtBinary {
		_ = svcCtl(ctx, ops, "start")
		return
	}
	_ = ops.Start(ctx, s.C.Name)
}

// svcSwap tauscht die Version aus.
func (a *updateAgent) svcSwap(ctx context.Context, ops svcOps, s svcService, j svcJob, archive, prefix, file string, orig []byte, moving bool) error {
	switch s.Art {
	case svcArtBinary:
		if err := ops.OllamaInstall(ctx, archive, prefix); err != nil {
			return err
		}
		return svcCtl(ctx, ops, "start")
	case svcArtScript:
		return a.svcRunScript(ctx, ops, s, j.ToRef, svcNewRef(s, j.ToRef))
	}
	// Compose
	if s.ComposeLine && !moving {
		newText := svcImageText(s.C.Image, s.Ref.Tag, j.ToRef)
		out, err := svcReplaceImageLine(string(orig), s.Compose.Service, s.C.Image, newText)
		if err != nil {
			return err
		}
		if err := ops.WriteFile(ctx, file, []byte(out)); err != nil {
			return err
		}
	}
	return ops.ComposeUp(ctx, s.C)
}

// ── Skripte der vom PDH installierten Dienste ─────────────────────────────

const svcScriptWrap = `set -euo pipefail
script="$PDH_SVC_REPO/scripts/$PDH_SVC_SCRIPT"
[ -f "$script" ] || { echo "Skript fehlt: $PDH_SVC_SCRIPT" >&2; exit 1; }
if command -v systemd-run >/dev/null 2>&1; then
    exec systemd-run --wait --pipe --collect --quiet --unit="pdh-svc-update-$(date +%s)" \
        --setenv=PDH_SVC_REPO --setenv=PDH_GRAFANA_IMAGE --setenv=PDH_CODESERVER_VERSION --setenv=PDH_CODESERVER_PORT bash "$script"
fi
exec bash "$script"
`

// svcRunScript: Installationsskript mit der Zielversion (Grafana: Image-Angabe, code-server: Version der Basis).
func (a *updateAgent) svcRunScript(ctx context.Context, ops svcOps, s svcService, version, imageText string) error {
	env := map[string]string{"PDH_SVC_REPO": a.repoDir, "PDH_GRAFANA_IMAGE": "", "PDH_CODESERVER_VERSION": "", "PDH_CODESERVER_PORT": ""}
	switch s.Script {
	case "grafana":
		env["PDH_SVC_SCRIPT"] = "install-grafana.sh"
		env["PDH_GRAFANA_IMAGE"] = imageText
	case "codeserver":
		env["PDH_SVC_SCRIPT"] = "install-code-server.sh"
		env["PDH_CODESERVER_VERSION"] = version
		if p := svcPortOf(s, svcKnown["codercom/code-server"]); p > 0 && s.C.HostNet {
			env["PDH_CODESERVER_PORT"] = strconv.Itoa(p)
		}
	default:
		return errors.New("Unbekanntes Installationsskript")
	}
	if _, err := ops.RunScript(ctx, svcScriptWrap, env); err != nil {
		return errors.New("Das Installationsskript ist fehlgeschlagen")
	}
	return nil
}

// ── Rückfall und Zurück ───────────────────────────────────────────────────

// svcRevert stellt die vorige Version her: Dienst anhalten, Daten aus der Sicherung, alte Datei/Image/Programm,
// starten. fromVersion ist die Version, auf die zurückgegangen wird; oldImage ihre Image-Angabe (Text).
func (a *updateAgent) svcRevert(ctx context.Context, ops svcOps, s svcService, dir, file, version, imageID, oldImage, prefix string) error {
	if s.Art == svcArtBinary {
		_ = svcCtl(ctx, ops, "stop")
		if err := ops.OllamaRestore(ctx, dir, prefix); err != nil {
			return err
		}
		return svcCtl(ctx, ops, "start")
	}
	_ = ops.Stop(ctx, s.C.Name)
	if err := ops.Restore(ctx, dir, s.C.Mounts); err != nil {
		return err
	}
	switch s.Art {
	case svcArtScript:
		return a.svcRunScript(ctx, ops, s, version, oldImage)
	}
	if file != "" {
		b, err := ops.ReadFile(ctx, path.Join(dir, "compose.bak"))
		if err != nil {
			return errors.New("Die gesicherte Compose-Datei ist nicht lesbar")
		}
		if err := ops.WriteFile(ctx, file, b); err != nil {
			return err
		}
	} else if imageID != "" && oldImage != "" { // beweglicher Tag: den alten Stand wieder auf den Tag legen
		if err := ops.TagImage(ctx, imageID, oldImage); err != nil {
			return err
		}
	}
	return ops.ComposeUp(ctx, s.C)
}

func (a *updateAgent) svcDoRollback(ctx context.Context, j svcJob, s svcService) {
	ops := a.svcOpsOf()
	_, st := a.svcSnapshot()
	e := st.Services[s.Key]
	if e == nil || e.Previous == nil {
		a.svcFinish(&j, s, svcOutFailed, errSvcNoPrev.Error(), nil)
		return
	}
	p := *e.Previous
	a.svcStep(&j, svcStepRestore)
	if s.Art != svcArtBinary && s.Art != svcArtScript {
		// Compose: Datei kommt aus der Sicherung; bei beweglichem Tag das alte Image
	}
	rerr := a.svcRevert(ctx, ops, s, p.Backup, p.File, p.Version, p.ImageID, p.Ref, s.Ollama.Prefix)
	if rerr == nil {
		a.svcStep(&j, svcStepVerify)
		rerr = a.svcWaitHealthy(ctx, s, p.Version)
	}
	at := a.now()
	if rerr != nil {
		a.svcFinish(&j, s, svcOutBroken, "Das Zurücksetzen auf "+p.Version+" hat nicht geklappt ("+svcErrText(rerr)+"). Die Sicherung liegt unter "+p.Backup+".", nil)
		return
	}
	a.svcFinish(&j, s, svcOutRollback, s.Title+" läuft wieder mit "+p.Version+" (Daten aus der Sicherung).", func(e *svcEntry) {
		svcMarkFailed(e, s.Installed, "von Hand zurückgesetzt", at)
		e.Previous = nil
	})
}

// svcWaitHealthy: bis zu svcWaitStart warten, bis der Dienst läuft (Container läuft, Healthcheck gesund, bekannte
// Adresse antwortet), dann svcWaitStable beobachten: kein Neustart, nicht „unhealthy“.
func (a *updateAgent) svcWaitHealthy(ctx context.Context, s svcService, want string) error {
	ops := a.svcOpsOf()
	sleep := a.sleepFn()
	url := svcHealthURL(s)
	ready := func() (ok bool, id string, fatal error) {
		if s.Art == svcArtBinary {
			out, err := ops.Systemctl(ctx, "is-active", "ollama")
			if err != nil || strings.TrimSpace(out) != "active" {
				return false, "", nil
			}
			code, body, err := ops.HTTPGet(ctx, "http://127.0.0.1:11434/api/version")
			if err != nil || code != 200 {
				return false, "", nil
			}
			if want != "" && svcFirstVersion(body) != want {
				return false, "", nil
			}
			return true, "ollama", nil
		}
		c, err := ops.Inspect(ctx, s.C.Name)
		if err != nil {
			return false, "", nil
		}
		if !c.Running || c.Restarting || c.Health == "starting" || c.Health == "unhealthy" {
			return false, "", nil
		}
		if url != "" {
			code, _, err := ops.HTTPGet(ctx, url)
			if err != nil || !(code >= 200 && code < 400 || code == 401 || code == 403) {
				return false, "", nil
			}
		}
		return true, c.StartedAt + "|" + strconv.Itoa(c.Restarts), nil
	}
	polls := int(svcWaitStart / svcPollEvery)
	var id string
	started := false
	for i := 0; i < polls; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		ok, cur, _ := ready()
		if ok {
			id, started = cur, true
			break
		}
		sleep(svcPollEvery)
	}
	if !started {
		return errors.New("Der Dienst läuft nach 3 Minuten nicht richtig")
	}
	for i := 0; i < int(svcWaitStable/svcPollEvery); i++ {
		sleep(svcPollEvery)
		ok, cur, _ := ready()
		if !ok || cur != id {
			return errors.New("Der Dienst startet immer wieder neu oder antwortet nicht mehr")
		}
	}
	return nil
}

// svcCacheNameOK: Dateiname des Archivs aus GitHub.
func svcCacheNameOK(n string) bool {
	return n != "" && !strings.ContainsAny(n, "/\\ ") && strings.HasPrefix(n, "ollama-linux-") && (strings.HasSuffix(n, ".tgz") || strings.HasSuffix(n, ".tar.zst"))
}

// svcPrune: ältere Sicherungen löschen (die letzten svcKeepBackups bleiben).
func (a *updateAgent) svcPrune(ctx context.Context, ops svcOps, key string) {
	if p, ok := ops.(interface {
		Prune(ctx context.Context, dir string, keep int) error
	}); ok {
		if err := p.Prune(ctx, path.Join(a.svcBackupBase(), key), svcKeepBackups); err != nil {
			log.Printf("zusatzdienste: alte Sicherungen von %s nicht aufgeräumt", key)
		}
	}
}
