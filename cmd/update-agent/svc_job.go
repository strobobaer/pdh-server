package main

// Updates der Zusatzdienste (Stufe 1): der Auftrag. Ein Auftrag zur Zeit je Rechner (gemeinsame Sperre lockService).
//
// Aktualisiert werden nur Grafana und code-server (vom PDH installiert, Installationsskript) und das Programm Ollama.
// Ablauf eines Updates: prüfen (Ziel über seinen vollständigen Digest bzw. die Prüfsumme der Veröffentlichung), das Ziel
// laden und gebunden verwenden, das alte Image behalten, die alte pdh.env-Zeile merken, die Daten kopieren (nur eine
// Kopie – sie wird nie zurückgespielt), austauschen, prüfen (Dienst läuft UND das laufende Image ist das Ziel), bei einem
// Fehler automatisch zurück auf das alte Image bzw. die alte Programmversion. Vor dem ersten Eingriff steht der Zustand
// dauerhaft in svc-job.json (Phase); wird der Agent mitten im Austausch beendet, stellt svcResume die vorige Version
// wieder her. Inhalte von .env-Dateien kommen nie ins Protokoll; nach außen gehen nur feste Meldungen (svcErrText).

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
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
	svcRevertMax   = 15 * time.Minute // eigene Frist für Rückfall und Wiederanlauf (nicht die des Updates)
	svcConfirmTTL  = 5 * time.Minute
	svcResumeEvery = 30 * time.Second // Wiederanlauf bei belegter Sperre: so oft neu versuchen
	svcResumeTries = 240              // … höchstens zwei Stunden lang

	svcKindUpdate   = "update"
	svcKindRollback = "rollback"

	svcPhaseChanged = "geaendert" // es wurde etwas verändert (altes Image behalten, Dienst angehalten …)
)

type svcStartReq struct {
	Kind, Service, Version, By, Source, Token string
	Force                                     bool
}

type svcNeedConfirm struct{ Reason, Token string }

func (e *svcNeedConfirm) Error() string { return e.Reason }

var (
	errSvcRunning = svcFixed("Ein Update eines Zusatzdienstes läuft bereits")
	errSvcNoPrev  = svcFixed("Es gibt keine vorige Version zum Zurückgehen")
	errSvcTarget  = svcFixed("Die Karte hat eine andere Version gezeigt – bitte neu laden")
	errSvcConfirm = svcFixed("Die Bestätigung gilt nicht (mehr) – bitte neu laden und noch einmal bestätigen")
	errSvcManual  = svcFixed("Dieser Dienst wird vom PDH nur gemeldet, nicht aktualisiert – bitte von Hand (Handbuch, Kapitel „Updates der Zusatzdienste“)")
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

// svcImageText: die Image-Angabe mit neuem Tag (Text wie bisher angelegt: Registry bleibt, wie sie dort steht).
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

// svcKeepRef: Name, unter dem das alte Image nach einem erfolgreichen Update bleibt (je Dienst genau eines).
func svcKeepRef(key string) string { return "pdh-svc-keep/" + svcSanitize(key) + ":prev" }

// svcKeepJobRef: Name, unter dem das alte Image während eines Updates festgehalten wird. Das :prev des vorigen Updates
// bleibt unberührt, bis dieses Update erfolgreich zu Ende ist.
func svcKeepJobRef(key, jobID string) string { return "pdh-svc-keep/" + svcSanitize(key) + ":job-" + svcSanitize(jobID) }

// svcBase: Image-Name ohne Tag (für repo@digest).
func svcBase(r svcImageRef) string { return strings.TrimSuffix(r.String(), ":"+r.Tag) }

// svcEnvKeyOf: der Schlüssel in pdh.env, den das Installationsskript des Dienstes schreibt.
func svcEnvKeyOf(s svcService) string {
	switch s.Script {
	case "grafana":
		return "PDH_GRAFANA_IMAGE"
	case "codeserver":
		return "PDH_CODESERVER_VERSION"
	}
	return ""
}

// svcErrText: ein fester Satz für die Karte. Nur Fehler mit festem Satz (svcFixed) gehen im Wortlaut durch – und auch
// sie maskiert; Befehlsfehler und alles andere werden zu einem allgemeinen Satz, der Wortlaut steht maskiert im Protokoll.
func svcErrText(err error) string {
	if err == nil {
		return ""
	}
	var nc *svcNeedConfirm
	if errors.As(err, &nc) {
		return svcMask(nc.Reason)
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

// ── Einmal-Token der Rückfrage ────────────────────────────────────────────

func (a *updateAgent) svcConfirmIssue(kind, service, target string) string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	tok := hex.EncodeToString(b)
	a.svc.confMu.Lock()
	defer a.svc.confMu.Unlock()
	if a.svc.conf == nil {
		a.svc.conf = map[string]svcConfirm{}
	}
	now := a.now()
	for k, v := range a.svc.conf {
		if now.After(v.Exp) {
			delete(a.svc.conf, k)
		}
	}
	a.svc.conf[tok] = svcConfirm{Kind: kind, Service: service, Target: target, Exp: now.Add(svcConfirmTTL)}
	return tok
}

// svcConfirmTake verbraucht das Token, wenn es zu dieser Aktion passt und noch gilt.
func (a *updateAgent) svcConfirmTake(tok, kind, service, target string) bool {
	a.svc.confMu.Lock()
	defer a.svc.confMu.Unlock()
	c, ok := a.svc.conf[tok]
	if !ok || tok == "" {
		return false
	}
	delete(a.svc.conf, tok)
	return a.now().Before(c.Exp) && c.Kind == kind && c.Service == service && c.Target == target
}

// svcPartsHash: Fingerabdruck der Hinweise – ändern sie sich zwischen Rückfrage und Bestätigung, gilt das Token nicht.
func svcPartsHash(parts []string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(h[:8])
}

// svcPrepare prüft alles, legt den Auftrag an und nimmt die Sperre. Der Aufrufer führt svcRun aus.
func (a *updateAgent) svcPrepare(ctx context.Context, req svcStartReq) (svcJob, svcService, func(), error) {
	a.svc.startMu.Lock()
	defer a.svc.startMu.Unlock()
	none := svcJob{}
	if req.Kind != svcKindUpdate && req.Kind != svcKindRollback {
		return none, svcService{}, nil, svcFixed("Unbekannte Aktion")
	}
	if ok, reason, _ := a.svcAvailable(ctx); !ok {
		return none, svcService{}, nil, svcFixed(reason)
	}
	if cur, _ := a.svcSnapshot(); cur.open() {
		return none, svcService{}, nil, errSvcRunning
	}
	a.mu.RLock()
	running := a.status.Running
	a.mu.RUnlock()
	switch {
	case a.singleJobActive():
		return none, svcService{}, nil, svcFixed("Ein Update-Auftrag läuft bereits")
	case running:
		return none, svcService{}, nil, svcFixed("Ein Update läuft bereits")
	case a.osNetBusy():
		return none, svcService{}, nil, svcFixed(osNetPendingMsg)
	}
	if h := a.lockHolder(); h != "" {
		return none, svcService{}, nil, newLockBusy(h)
	}
	svcs, err := a.svcDetect(ctx, true)
	if err != nil {
		return none, svcService{}, nil, svcFixed("Docker lässt sich nicht abfragen – bitte später erneut versuchen")
	}
	s, ok := svcFind(svcs, req.Service)
	if !ok || !svcUpdatable(s.Art) {
		return none, svcService{}, nil, errSvcManual
	}
	if req.Kind == svcKindUpdate && !s.C.Running {
		return none, svcService{}, nil, svcFixed("Der Dienst läuft nicht – es gibt nichts zu aktualisieren")
	}
	ops := a.svcOpsOf()
	_, st := a.svcSnapshot()
	e := st.Services[s.Key]
	if e == nil {
		e = &svcEntry{FirstSeen: map[string]time.Time{}}
	}
	view := a.svcView(s, e, svcJob{})
	j := svcJob{ID: strconv.FormatInt(a.now().UnixNano(), 36) + "-" + strconv.FormatInt(a.svc.jobSeq.Add(1), 10), Kind: req.Kind,
		Service: s.Key, Art: s.Art, By: req.By, Source: req.Source, StartedAt: a.now(), Step: svcStepCheck}
	var parts []string
	confTarget := ""
	switch req.Kind {
	case svcKindUpdate:
		target := strings.TrimSpace(req.Version)
		if target == "" {
			target = view.Target
		}
		if target == "" || target != view.Target {
			return none, svcService{}, nil, errSvcTarget
		}
		if target == s.Installed {
			return none, svcService{}, nil, svcFixedf("%s ist schon auf Version %s", s.Title, s.Installed)
		}
		rel := svcReleased(e, target, svcCheckPublished(e.Check, target))
		if strings.HasPrefix(target, "digest:") {
			rel = e.FirstSeen[target]
		}
		for _, f := range e.Failed {
			if f.Version == target {
				parts = append(parts, "Version "+f.Version+" ist schon einmal gescheitert ("+f.Reason+").")
			}
		}
		if view.Major {
			parts = append(parts, "Das ist ein Hauptversionssprung – Hinweise des Herstellers vorher lesen, Daten können umgebaut werden.")
		}
		if !svcAutoOK(rel, a.now()) {
			parts = append(parts, "Die Version ist erst seit kurzem erschienen.")
		}
		confTarget = target
		if s.Art == svcArtBinary {
			if !svcOllamaPrefixOK(s.Ollama.Prefix) {
				return none, svcService{}, nil, svcFixed("Ollama liegt nicht unter /usr oder /usr/local – das PDH aktualisiert es nicht")
			}
		} else {
			// Das Ziel wird über seinen vollständigen Digest gebunden: Prüfung, Rückfrage und Pull meinen dasselbe Image.
			ref := s.Ref
			moving := strings.HasPrefix(target, "digest:")
			if !moving {
				ref.Tag = target
			}
			d, derr := a.svcSrcOf().ManifestDigest(ctx, ref)
			if derr != nil || !strings.HasPrefix(d, "sha256:") || !svcSHARe.MatchString(strings.TrimPrefix(d, "sha256:")) {
				return none, svcService{}, nil, svcFixed("Der Stand des neuen Images ließ sich nicht von der Registry lesen – bitte später erneut versuchen")
			}
			if moving && "digest:"+svcShortDigest(d) != target {
				return none, svcService{}, nil, errSvcTarget
			}
			j.ToDigest = d
			confTarget += "|" + d
			unsaved, uerr := ops.Unsaved(ctx, s.C.Mounts)
			if uerr != nil {
				return none, svcService{}, nil, svcFixed(svcErrText(uerr))
			}
			if len(unsaved) > 0 {
				j.Note = "Nicht kopiert: " + strings.Join(unsaved, ", ") + "."
				parts = append(parts, j.Note+" Ein Rückfall setzt ohnehin nie Daten zurück, nur die Version.")
			}
		}
		j.From, j.To = s.Installed, target
		if strings.HasPrefix(target, "digest:") {
			j.To = s.Ref.Tag + " (neuer Stand)"
		}
		j.ToRef = target
	case svcKindRollback:
		p := e.Previous
		if p == nil || p.To != s.Installed || (p.Keep == "" && p.ProgSHA == "") {
			return none, svcService{}, nil, errSvcNoPrev
		}
		if v := strings.TrimSpace(req.Version); v == "" || v != p.Version {
			return none, svcService{}, nil, errSvcTarget
		}
		confTarget = p.Version + "|" + p.ImageID + "|" + p.ProgSHA
		parts = append(parts, "Der Dienst startet wieder mit der vorigen Version. Seine Daten werden dabei nicht zurückgesetzt – hat die neuere Version das Datenformat geändert, kann die ältere damit unter Umständen nicht umgehen. Die Kopie der Daten vom Update liegt unter "+p.Backup+" (nur zum Nachsehen von Hand).")
		j.From, j.To, j.ToRef, j.Backup = s.Installed, p.Version, p.Version, p.Backup
		j.Step = svcStepRestore
	}
	confTarget += "|" + svcPartsHash(parts)
	if len(parts) > 0 || req.Force {
		switch {
		case req.Force && a.svcConfirmTake(req.Token, req.Kind, s.Key, confTarget):
			// gültige Bestätigung für genau diese Grundlage
		case len(parts) > 0:
			verb := "aktualisieren"
			if req.Kind == svcKindRollback {
				verb = "zurücksetzen"
			}
			return none, svcService{}, nil, &svcNeedConfirm{Reason: strings.Join(parts, " ") + " Trotzdem " + verb + "?", Token: a.svcConfirmIssue(req.Kind, s.Key, confTarget)}
		default:
			return none, svcService{}, nil, errSvcConfirm
		}
	}
	if free, ok := ops.FreeSpace(a.svcBackupBase()); ok && free < svcMinFree {
		return none, svcService{}, nil, svcFixedf("Zu wenig freier Platz für die Kopie der Daten (%s frei, mindestens %s nötig)", svcFmtSize(free), svcFmtSize(svcMinFree))
	}
	release, busy := a.lockTryExclusive(lockService)
	if busy != "" {
		return none, svcService{}, nil, newLockBusy(busy)
	}
	if err := a.svcPutJob(j); err != nil {
		release()
		return none, svcService{}, nil, svcFixed("Der Auftrag ließ sich nicht speichern – nichts wurde verändert")
	}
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
	_ = a.svcPutJob(*j)
}

// svcFinish beendet den Auftrag und schreibt den letzten Lauf, die Zustände und die Protokollzeile. Der Hinweis auf
// nicht kopierte Daten steht in jeder Meldung.
func (a *updateAgent) svcFinish(j *svcJob, s svcService, outcome, msg string, mutate func(*svcEntry)) {
	now := a.now()
	if j.Note != "" && !strings.Contains(msg, j.Note) {
		msg += " " + j.Note
	}
	j.Outcome, j.Result, j.EndedAt, j.Phase = outcome, msg, now, ""
	ok := outcome == svcOutOK || outcome == svcOutRollback
	lr := &svcLastRun{ID: j.ID, Kind: j.Kind, From: j.From, To: j.To, Outcome: outcome, Message: msg, At: now, OK: ok, Source: j.Source}
	a.svcStateUpdate(func(st *svcState) {
		e := a.svcEntryOf(st, s.Key)
		e.LastRun = lr
		if mutate != nil {
			mutate(e)
		}
	})
	a.svcPutJobEnd(*j)
	a.svc.statMu.Lock()
	a.svc.statAt = time.Time{}
	a.svc.statMu.Unlock()
	log.Printf("zusatzdienste: %s %s %s → %s: %s", j.Kind, s.Key, j.From, j.To, outcome)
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

// svcNewRef: die Image-Angabe der Zielversion (Text) für das Skript.
func svcNewRef(s svcService, target string) string {
	if strings.HasPrefix(target, "digest:") {
		return s.C.Image // gleiche Angabe, neuer Inhalt
	}
	return svcImageText(s.C.Image, s.Ref.Tag, target)
}

// svcFreshCtx: eigene Frist für Rückfall und Wiederanlauf.
func svcFreshCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), svcRevertMax)
}

// svcCSTag: lokaler Name der Basis von code-server, die das Dockerfile verwendet.
func svcCSBaseTag(version string) string { return "codercom/code-server:" + version }

const svcCSImage = "pdh-codeserver:local"

// svcPullTarget lädt das Ziel über den in der Prüfung gebundenen Digest (repo@sha256:…) und liefert die Image-ID, die
// nach dem Austausch laufen muss. Grafana: das geladene Image bekommt den Zieltext als lokalen Namen. code-server: die
// Basis wird über den Digest geladen und das Image darauf gebaut (Dockerfile mit „@sha256:…“).
func (a *updateAgent) svcPullTarget(ctx context.Context, ops svcOps, s svcService, j svcJob, newText string) (id string, reason string) {
	if !strings.HasPrefix(j.ToDigest, "sha256:") {
		return "", "Der Stand des neuen Images ist nicht gebunden."
	}
	pr := svcBase(s.Ref) + "@" + j.ToDigest
	if err := ops.Pull(ctx, pr); err != nil {
		return "", "Das neue Image ließ sich nicht laden."
	}
	pulled, err := ops.ImageID(ctx, pr)
	if err != nil || !svcImageIDRe.MatchString(pulled) {
		return "", "Die Kennung des geladenen Images ist nicht lesbar."
	}
	if s.Script == "codeserver" {
		built, err := ops.Build(ctx, a.repoDir, j.ToRef, j.ToDigest, svcCSImage)
		if err != nil || !svcImageIDRe.MatchString(built) {
			return "", "Das Image von code-server ließ sich nicht bauen."
		}
		return built, ""
	}
	if err := ops.TagImage(ctx, pulled, newText); err != nil {
		return "", "Das geladene Image ließ sich nicht benennen."
	}
	return pulled, ""
}

func (a *updateAgent) svcDoUpdate(ctx context.Context, j svcJob, s svcService) {
	ops := a.svcOpsOf()
	newText := svcNewRef(s, j.ToRef)
	at := a.now()
	failed := func(msg string, mark bool) {
		a.svcFinish(&j, s, svcOutFailed, msg+" Nichts wurde verändert.", func(e *svcEntry) {
			if mark {
				svcMarkFailed(e, j.ToRef, msg, at)
			}
		})
	}
	dir := path.Join(a.svcBackupBase(), svcSanitize(s.Key), a.now().UTC().Format("20060102-150405"))
	j.Backup, j.FromRef, j.FromID, j.ToText = dir, s.C.Image, s.C.ImageID, newText
	sc := s
	j.Svc = &sc

	// 1. Prüfen und laden – noch nichts verändert
	a.svcStep(&j, svcStepCheck)
	switch s.Art {
	case svcArtBinary:
		j.Prefix = s.Ollama.Prefix
		rels, err := a.svcSrcOf().OllamaReleases(ctx, a.svcArch())
		var rel svcRelease
		if err == nil {
			err = svcFixed("Die Version ist bei GitHub nicht mehr zu finden")
			for _, r := range rels {
				if r.Version == j.ToRef {
					rel, err = r, nil
				}
			}
		}
		if err == nil && (!svcCacheNameOK(rel.Name) || !svcSHARe.MatchString(rel.SHA256)) {
			err = svcFixed("Ungültiger Dateiname oder fehlende Prüfsumme des Archivs")
		}
		if err == nil {
			j.Archive = filepath.ToSlash(filepath.Join(a.svcCacheBase(), "ollama-"+rel.Version+"-"+rel.Name))
			j.ArchSHA = rel.SHA256
			err = a.svcSrcOf().Download(ctx, rel.URL, j.Archive, rel.SHA256)
		}
		if err != nil {
			failed("Das Archiv ließ sich nicht laden und prüfen.", true)
			return
		}
	default:
		id, reason := a.svcPullTarget(ctx, ops, s, j, newText)
		if reason != "" {
			failed(reason, true)
			return
		}
		j.WantID = id
	}

	// 2. Vorbereiten: altes Image bzw. Programm behalten, alte pdh.env-Zeile merken, Zustand dauerhaft schreiben
	a.svcStep(&j, svcStepBackup)
	cleanKeep := func() {
		if j.Keep != "" {
			if err := ops.Untag(context.Background(), j.Keep); err != nil {
				log.Printf("zusatzdienste: Name des alten Images nicht entfernt")
			}
		}
	}
	if s.Art == svcArtBinary {
		sum, err := ops.OllamaBackup(ctx, dir, j.Prefix)
		if err != nil {
			failed("Die Kopie von Ollama ist fehlgeschlagen.", true)
			return
		}
		j.ProgSHA = sum
	} else {
		j.Keep = svcKeepJobRef(s.Key, j.ID)
		if err := ops.TagImage(ctx, s.C.ImageID, j.Keep); err != nil {
			j.Keep = ""
			failed("Das alte Image ließ sich nicht behalten.", true)
			return
		}
		j.EnvKey = svcEnvKeyOf(s)
		if err := ops.EnvSave(ctx, dir, j.EnvKey); err != nil {
			failed("Die alte Einstellung ließ sich nicht merken.", true)
			cleanKeep()
			return
		}
	}
	j.Phase = svcPhaseChanged
	if err := a.svcPutJob(j); err != nil {
		j.Phase = ""
		failed("Der Zustand ließ sich nicht dauerhaft speichern.", false)
		cleanKeep()
		return
	}
	undo := func() error { // vor dem Austausch: den Dienst wieder starten und prüfen
		rctx, cancel := svcFreshCtx()
		defer cancel()
		if err := a.svcStartAgain(rctx, s); err != nil {
			return err
		}
		return a.svcWaitHealthy(rctx, s, j.From, "")
	}
	// Ein Rückfall vor dem Austausch: Dienst läuft wieder, sonst „gestört“ (nie „läuft weiter“ ohne Nachweis).
	abortBefore := func(msg string, mark bool) {
		if uerr := undo(); uerr != nil {
			a.svcFinish(&j, s, svcOutBroken, msg+" Und der Dienst ließ sich nicht wieder starten ("+svcErrText(uerr)+"). Die Kopie der Daten liegt unter "+dir+".",
				func(e *svcEntry) {
					if mark {
						svcMarkFailed(e, j.ToRef, msg, at)
					}
				})
			return
		}
		cleanKeep()
		failed(msg, mark)
	}

	// 3. Kopieren (Dienst anhalten, Daten als tar mit Prüfsumme – nur eine Kopie, nie zurückgespielt)
	var err error
	if s.Art == svcArtBinary {
		err = svcCtl(ctx, ops, "stop")
		if err == nil {
			err = a.svcProveOllamaStopped(ctx, ops)
		}
	} else if err = ops.Stop(ctx, s.C.Name); err == nil {
		var unsaved []string
		unsaved, err = ops.Backup(ctx, dir, s.C.Mounts)
		if err == nil && len(unsaved) > 0 && j.Note == "" {
			err = svcFixed("Die Kopie ist nicht mehr vollständig")
		}
	}
	if err != nil {
		abortBefore("Das Anhalten und Kopieren ist fehlgeschlagen – der Dienst läuft mit der alten Version weiter.", true)
		return
	}
	j.Swapped = true
	if err := a.svcPutJob(j); err != nil {
		j.Swapped = false
		abortBefore("Der Zustand ließ sich nicht dauerhaft speichern.", false)
		return
	}

	// 4. Austauschen und prüfen
	a.svcStep(&j, svcStepSwap)
	err = a.svcSwap(ctx, ops, s, j, newText)
	if err == nil {
		a.svcStep(&j, svcStepVerify)
		err = a.svcWaitHealthy(ctx, s, j.ToRef, j.WantID)
	}
	if err != nil {
		reason := svcErrText(err)
		a.svcStep(&j, svcStepRevert)
		rctx, cancel := svcFreshCtx()
		rerr := a.svcRevertJob(rctx, ops, s, j)
		cancel()
		at = a.now()
		if rerr == nil {
			cleanKeep()
			a.svcFinish(&j, s, svcOutBack, "Das Update auf "+j.To+" ist gescheitert ("+reason+"). Die vorige Version "+j.From+" läuft wieder.",
				func(e *svcEntry) { svcMarkFailed(e, j.ToRef, reason, at) })
			return
		}
		a.svcFinish(&j, s, svcOutBroken, "Das Update auf "+j.To+" ist gescheitert ("+reason+"), und der Rückfall auf "+j.From+" hat nicht geklappt ("+svcErrText(rerr)+"). Die Kopie liegt unter "+dir+".",
			func(e *svcEntry) { svcMarkFailed(e, j.ToRef, reason, at) })
		return
	}

	// 5. Erfolg: das alte Image wird erst jetzt zum „:prev“ (das vorige :prev bleibt bis hierher unberührt)
	prev := &svcPrev{Version: j.From, Ref: s.C.Image, ImageID: s.C.ImageID, Backup: dir, Art: s.Art, At: a.now(), To: svcInstalledAfter(j.ToRef, j.To),
		ToKey: j.ToRef, EnvKey: j.EnvKey, Prefix: j.Prefix, ProgSHA: j.ProgSHA}
	extra := ""
	if s.Art != svcArtBinary {
		keep := svcKeepRef(s.Key)
		if err := ops.TagImage(ctx, s.C.ImageID, keep); err != nil {
			prev, extra = nil, " „Zurück“ ist nicht möglich: das alte Image ließ sich nicht behalten."
		} else {
			prev.Keep = keep
		}
		cleanKeep()
	}
	msg := s.Title + " " + j.From + " → " + j.To + ", läuft. Die Daten wurden vorher nur kopiert (" + dir + ") – das PDH spielt diese Kopie nie zurück." + extra
	a.svcFinish(&j, s, svcOutOK, msg, func(e *svcEntry) { e.Previous = prev })
	a.svcPrune(ctx, ops, svcSanitize(s.Key))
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

// svcProveOllamaStopped: Ollama muss nachweislich angehalten sein (vor dem Tausch der Programmdateien).
func (a *updateAgent) svcProveOllamaStopped(ctx context.Context, ops svcOps) error {
	out, _ := ops.Systemctl(ctx, "is-active", "ollama")
	switch strings.TrimSpace(out) {
	case "active", "activating", "deactivating", "reloading":
		return svcFixed("Ollama läuft noch")
	}
	return nil
}

// svcStartAgain: den Dienst nach einem Abbruch vor dem Austausch wieder starten.
func (a *updateAgent) svcStartAgain(ctx context.Context, s svcService) error {
	ops := a.svcOpsOf()
	if s.Art == svcArtBinary {
		return svcCtl(ctx, ops, "start")
	}
	return ops.Start(ctx, s.C.Name)
}

// svcSwap tauscht die Version aus.
func (a *updateAgent) svcSwap(ctx context.Context, ops svcOps, s svcService, j svcJob, newText string) error {
	if s.Art == svcArtBinary {
		if err := ops.OllamaInstall(ctx, j.Archive, j.Prefix, j.ArchSHA); err != nil {
			return err
		}
		return svcCtl(ctx, ops, "start")
	}
	return a.svcRunScript(ctx, ops, s, j.ToRef, newText, j.ID, j.WantID, false)
}

// ── Skripte der vom PDH installierten Dienste ─────────────────────────────

// Die Skripte laufen nur in einer transienten systemd-Einheit mit Laufzeitgrenze (ohne systemd-run gar nicht); der Agent
// hält die Einheit nach dem Lauf an und weist ihren Stillstand nach, bevor die Sperre frei wird oder ein Rückfall beginnt.
// Die Skripte schreiben die neue Version erst nach eigenem erfolgreichem Start in pdh.env (außer bei PDH_SVC_NOPERSIST) und
// starten das PDH nur neu, wenn sich außer dem Image etwas ändert (PDH_SVC_NO_RESTART).
const svcScriptWrap = `set -euo pipefail
script="$PDH_SVC_REPO/scripts/$PDH_SVC_SCRIPT"
[ -f "$script" ] || { echo "Skript fehlt: $PDH_SVC_SCRIPT" >&2; exit 1; }
command -v systemd-run >/dev/null 2>&1 || { echo "systemd-run fehlt – das Skript wird nicht ohne Einheit gestartet" >&2; exit 1; }
exec systemd-run --wait --pipe --collect --quiet --unit="$PDH_SVC_UNIT" -p RuntimeMaxSec=1800 \
    --setenv=PDH_SVC_REPO --setenv=PDH_GRAFANA_IMAGE --setenv=PDH_CODESERVER_VERSION --setenv=PDH_CODESERVER_PORT \
    --setenv=PDH_SVC_NO_RESTART --setenv=PDH_SVC_NOPULL --setenv=PDH_SVC_NOBUILD --setenv=PDH_SVC_WANT_ID --setenv=PDH_SVC_NOPERSIST \
    bash "$script"
`

const svcUnitStop = `systemctl stop "$PDH_SVC_UNIT.service" >/dev/null 2>&1 || true`

// svcUnitName: Name der transienten Einheit zu einem Auftrag (nur Buchstaben, Ziffern, Minus).
func svcUnitName(id string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(id) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return "pdh-svc-update-" + b.String()
}

// svcUnitDown hält die Einheit an und weist nach, dass sie nicht mehr läuft (mehrere Versuche).
func (a *updateAgent) svcUnitDown(ops svcOps, unit string) error {
	sctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_, _ = ops.RunScript(sctx, svcUnitStop, map[string]string{"PDH_SVC_UNIT": unit})
	sleep := a.sleepFn()
	for i := 0; i < 12; i++ {
		active, err := ops.UnitActive(sctx, unit)
		if err == nil && !active {
			return nil
		}
		if i == 0 {
			_, _ = ops.RunScript(sctx, svcUnitStop, map[string]string{"PDH_SVC_UNIT": unit})
		}
		sleep(5 * time.Second)
	}
	return svcFixed("Das Installationsskript läuft noch oder sein Stillstand ist nicht nachweisbar")
}

// svcRunScript: Installationsskript mit der Zielversion (Grafana: Image-Angabe, code-server: Version und fertiges Image).
// revert = Rückfall: nichts in pdh.env schreiben, nichts laden oder bauen.
func (a *updateAgent) svcRunScript(ctx context.Context, ops svcOps, s svcService, version, imageText, jobID, wantID string, revert bool) error {
	unit := svcUnitName(jobID)
	env := map[string]string{"PDH_SVC_REPO": a.repoDir, "PDH_GRAFANA_IMAGE": "", "PDH_CODESERVER_VERSION": "", "PDH_CODESERVER_PORT": "",
		"PDH_SVC_UNIT": unit, "PDH_SVC_NO_RESTART": "1", "PDH_SVC_NOPULL": "1", "PDH_SVC_NOBUILD": "", "PDH_SVC_WANT_ID": "", "PDH_SVC_NOPERSIST": ""}
	if revert {
		env["PDH_SVC_NOPERSIST"] = "1"
	}
	switch s.Script {
	case "grafana":
		env["PDH_SVC_SCRIPT"] = "install-grafana.sh"
		env["PDH_GRAFANA_IMAGE"] = imageText
	case "codeserver":
		env["PDH_SVC_SCRIPT"] = "install-code-server.sh"
		env["PDH_CODESERVER_VERSION"] = version
		env["PDH_SVC_NOBUILD"], env["PDH_SVC_WANT_ID"] = "1", wantID
		if p := svcPortOf(s, svcKnown["codercom/code-server"]); p > 0 && s.C.HostNet {
			env["PDH_CODESERVER_PORT"] = strconv.Itoa(p)
		}
	default:
		return svcFixed("Unbekanntes Installationsskript")
	}
	out, err := ops.RunScript(ctx, svcScriptWrap, env)
	// Die Einheit hält der Agent auf jeden Fall an und weist ihren Stillstand nach, bevor es weitergeht.
	downErr := a.svcUnitDown(ops, unit)
	if err != nil {
		log.Printf("zusatzdienste: Installationsskript fehlgeschlagen: %s", svcMask(osLastLines(out, 5)))
		return svcFixed("Das Installationsskript ist fehlgeschlagen")
	}
	return downErr
}

// ── Rückfall und Zurück ───────────────────────────────────────────────────

// svcRevertArgs: alles, was der Rückfall braucht (steht in svc-job.json bzw. in svcPrev).
type svcRevertArgs struct {
	Dir, FromRef, FromID, Keep, Prefix, FromVer, JobID, EnvKey, ProgSHA string
}

func svcArgsOf(j svcJob) svcRevertArgs {
	return svcRevertArgs{Dir: j.Backup, FromRef: j.FromRef, FromID: j.FromID, Keep: j.Keep, Prefix: j.Prefix, FromVer: j.From, JobID: j.ID, EnvKey: j.EnvKey, ProgSHA: j.ProgSHA}
}

// svcRevertJob: Rückfall nach den Angaben des Auftrags, danach prüfen.
func (a *updateAgent) svcRevertJob(ctx context.Context, ops svcOps, s svcService, j svcJob) error {
	return a.svcRevertAndVerify(ctx, ops, s, svcArgsOf(j))
}

func (a *updateAgent) svcRevertAndVerify(ctx context.Context, ops svcOps, s svcService, ra svcRevertArgs) error {
	if err := a.svcRevert(ctx, ops, s, ra); err != nil {
		return err
	}
	return a.svcWaitHealthy(ctx, s, ra.FromVer, ra.FromID)
}

// svcRevert stellt die vorige Version her – nur das alte Image bzw. die alte Programmversion, nie Daten: erst
// Stillstand der Skript-Einheit nachweisen, das behaltene Image prüfen (Kennung), dann Dienst anhalten, altes Image
// wieder auf seinen Namen legen, Skript im Rückfall-Modus (nichts laden, nichts bauen, nichts in pdh.env schreiben),
// die alte pdh.env-Zeile exakt wieder einsetzen.
func (a *updateAgent) svcRevert(ctx context.Context, ops svcOps, s svcService, ra svcRevertArgs) error {
	if s.Art == svcArtBinary {
		if err := svcCtl(ctx, ops, "stop"); err != nil {
			return svcFixed("Ollama ließ sich nicht anhalten – es wurde nichts zurückgesetzt")
		}
		if err := a.svcProveOllamaStopped(ctx, ops); err != nil {
			return svcFixed("Ollama ließ sich nicht anhalten – es wurde nichts zurückgesetzt")
		}
		if err := ops.OllamaInstall(ctx, path.Join(ra.Dir, "ollama-prog.tar"), ra.Prefix, ra.ProgSHA); err != nil {
			return err
		}
		return svcCtl(ctx, ops, "start")
	}
	if err := a.svcUnitDown(ops, svcUnitName(ra.JobID)); err != nil {
		return err
	}
	if ra.Keep == "" || ra.FromRef == "" {
		return svcFixed("Das alte Image ist nicht bekannt")
	}
	if id, err := ops.ImageID(ctx, ra.Keep); err != nil || id != ra.FromID {
		return svcFixed("Das alte Image ist nicht mehr vorhanden – es wurde nichts zurückgesetzt")
	}
	_ = ops.Stop(ctx, s.C.Name) // das Skript entfernt den Container ohnehin; ein Fehler hier ist kein Grund abzubrechen
	target := ra.FromRef
	if s.Script == "codeserver" {
		target = svcCSImage
	}
	if err := ops.TagImage(ctx, ra.Keep, target); err != nil {
		return svcFixed("Das alte Image ließ sich nicht wiederherstellen")
	}
	if err := a.svcRunScript(ctx, ops, s, ra.FromVer, ra.FromRef, ra.JobID, ra.FromID, true); err != nil {
		return err
	}
	if ra.EnvKey != "" {
		if err := ops.EnvRestore(ctx, ra.Dir, ra.EnvKey); err != nil {
			return svcFixed("Die alte Einstellung in pdh.env ließ sich nicht wiederherstellen")
		}
	}
	return nil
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
	sc := s
	j.Svc, j.FromRef, j.FromID, j.ToText, j.Keep, j.Prefix, j.ProgSHA, j.EnvKey, j.Backup = &sc, p.Ref, p.ImageID, s.C.Image, p.Keep, p.Prefix, p.ProgSHA, p.EnvKey, p.Backup
	if j.Prefix == "" {
		j.Prefix = s.Ollama.Prefix
	}
	j.Phase, j.Swapped = svcPhaseChanged, true
	if err := a.svcPutJob(j); err != nil {
		j.Phase, j.Swapped = "", false
		a.svcFinish(&j, s, svcOutFailed, "Der Zustand ließ sich nicht dauerhaft speichern. Nichts wurde verändert.", nil)
		return
	}
	a.svcStep(&j, svcStepRestore)
	rctx, cancel := svcFreshCtx() // eigene Frist
	defer cancel()
	ra := svcArgsOf(j)
	ra.FromVer = p.Version
	a.svcStep(&j, svcStepVerify)
	rerr := a.svcRevertAndVerify(rctx, ops, s, ra)
	a.svcFinishRollback(&j, s, p, rerr)
}

// svcFinishRollback beendet „Zurück“ einheitlich: gescheiterte Ziele über den Schlüssel, Zurück-Ziel verbraucht.
func (a *updateAgent) svcFinishRollback(j *svcJob, s svcService, p svcPrev, rerr error) {
	at := a.now()
	if rerr != nil {
		a.svcFinish(j, s, svcOutBroken, "Das Zurücksetzen auf "+p.Version+" hat nicht geklappt ("+svcErrText(rerr)+"). Die Kopie liegt unter "+p.Backup+".", nil)
		return
	}
	key := p.ToKey
	if key == "" {
		key = s.Installed
	}
	if p.Keep != "" {
		if err := a.svcOpsOf().Untag(context.Background(), p.Keep); err != nil {
			log.Printf("zusatzdienste: Name des alten Images nicht entfernt")
		}
	}
	a.svcFinish(j, s, svcOutRollback, s.Title+" läuft wieder mit "+p.Version+" (Daten unverändert, nur die Version wurde zurückgesetzt).", func(e *svcEntry) {
		svcMarkFailed(e, key, "von Hand zurückgesetzt", at)
		e.Previous = nil
	})
}

// svcResume: der Agent wurde mitten im Austausch beendet. Ist die Sperre belegt, bleibt der Auftrag offen und der
// Versuch wiederholt sich (alle 30 s, bis zu zwei Stunden) – er endet nie stillschweigend als „unklar“.
func (a *updateAgent) svcResume() {
	if a.svcResumeOnce() {
		return
	}
	sleep := a.sleepFn()
	for i := 0; i < svcResumeTries; i++ {
		sleep(svcResumeEvery)
		if a.svcResumeOnce() {
			return
		}
	}
	log.Printf("zusatzdienste: Wiederanlauf nach Neustart nicht möglich (Sperre belegt) – Auftrag bleibt offen")
}

// svcResumeOnce: ein Versuch. true = erledigt oder nichts zu tun, false = Sperre belegt (Auftrag bleibt offen).
func (a *updateAgent) svcResumeOnce() bool {
	j, _ := a.svcSnapshot()
	if !j.open() || j.Phase == "" || j.Svc == nil {
		return true
	}
	release, busy := a.lockTryExclusive(lockService)
	if busy != "" {
		a.svcLogOnce("Wiederanlauf wartet: " + busy)
		return false
	}
	defer release()
	s := *j.Svc
	ops := a.svcOpsOf()
	log.Printf("zusatzdienste: Wiederanlauf für %s nach Neustart des Agenten", s.Key)
	ctx, cancel := svcFreshCtx()
	defer cancel()
	a.svcStep(&j, svcStepRevert)
	if j.Kind == svcKindRollback {
		_, st := a.svcSnapshot()
		p := svcPrev{Version: j.To, Backup: j.Backup}
		if e := st.Services[s.Key]; e != nil && e.Previous != nil {
			p = *e.Previous
		}
		ra := svcArgsOf(j)
		ra.FromVer = p.Version
		a.svcFinishRollback(&j, s, p, a.svcRevertAndVerify(ctx, ops, s, ra))
		return true
	}
	at := a.now()
	if !j.Swapped { // vor dem Austausch: der Dienst wurde nur angehalten
		err := a.svcStartAgain(ctx, s)
		if err == nil {
			err = a.svcWaitHealthy(ctx, s, j.From, "")
		}
		if err != nil {
			a.svcFinish(&j, s, svcOutBroken, "Der Agent wurde beim Update neu gestartet und die vorige Version ließ sich nicht wieder starten ("+svcErrText(err)+").", nil)
			return true
		}
		a.svcDropKeep(ops, j)
		a.svcFinish(&j, s, svcOutBack, "Der Agent wurde beim Update neu gestartet. Die vorige Version "+j.From+" läuft wieder.", nil)
		return true
	}
	if err := a.svcRevertJob(ctx, ops, s, j); err != nil {
		a.svcFinish(&j, s, svcOutBroken, "Der Agent wurde beim Update neu gestartet; der Rückfall auf "+j.From+" hat nicht geklappt ("+svcErrText(err)+"). Die Kopie liegt unter "+j.Backup+".",
			func(e *svcEntry) { svcMarkFailed(e, j.ToRef, "Agent während des Updates neu gestartet", at) })
		return true
	}
	a.svcDropKeep(ops, j)
	a.svcFinish(&j, s, svcOutBack, "Der Agent wurde beim Update neu gestartet. Die vorige Version "+j.From+" läuft wieder.",
		func(e *svcEntry) { svcMarkFailed(e, j.ToRef, "Agent während des Updates neu gestartet", at) })
	return true
}

// svcDropKeep entfernt den Auftragsnamen des alten Images (das :prev des vorigen Updates bleibt).
func (a *updateAgent) svcDropKeep(ops svcOps, j svcJob) {
	if j.Keep != "" && j.Kind == svcKindUpdate {
		if err := ops.Untag(context.Background(), j.Keep); err != nil {
			log.Printf("zusatzdienste: Name des alten Images nicht entfernt")
		}
	}
}

// svcWaitHealthy: bis zu svcWaitStart warten, bis der Dienst läuft (Container läuft, Healthcheck gesund, bekannte
// Adresse antwortet, laufendes Image = wantID), dann svcWaitStable beobachten: kein Neustart, nicht „unhealthy“.
// Eine Antwort 401/403 gilt nur zusammen mit der geprüften Image-ID als „antwortet“.
func (a *updateAgent) svcWaitHealthy(ctx context.Context, s svcService, want, wantID string) error {
	ops := a.svcOpsOf()
	sleep := a.sleepFn()
	url := svcHealthURL(s)
	ready := func() (ok bool, id string) {
		if s.Art == svcArtBinary {
			out, err := ops.Systemctl(ctx, "is-active", "ollama")
			if err != nil || strings.TrimSpace(out) != "active" {
				return false, ""
			}
			code, body, err := ops.HTTPGet(ctx, "http://127.0.0.1:11434/api/version")
			if err != nil || code != 200 {
				return false, ""
			}
			if want != "" && svcFirstVersion(body) != want {
				return false, ""
			}
			return true, "ollama"
		}
		c, err := ops.Inspect(ctx, s.C.Name)
		if err != nil {
			return false, ""
		}
		if !c.Running || c.Restarting || c.Health == "starting" || c.Health == "unhealthy" {
			return false, ""
		}
		if wantID != "" && c.ImageID != wantID {
			return false, ""
		}
		if url != "" {
			code, _, err := ops.HTTPGet(ctx, url)
			if err != nil || !(code >= 200 && code < 400 || (wantID != "" && (code == 401 || code == 403))) {
				return false, ""
			}
		}
		return true, c.StartedAt + "|" + strconv.Itoa(c.Restarts)
	}
	polls := int(svcWaitStart / svcPollEvery)
	var id string
	started := false
	for i := 0; i < polls; i++ {
		if ctx.Err() != nil {
			return svcFixed("Die Zeit für die Prüfung ist abgelaufen")
		}
		ok, cur := ready()
		if ok {
			id, started = cur, true
			break
		}
		sleep(svcPollEvery)
	}
	if !started {
		return svcFixed("Der Dienst läuft nach 3 Minuten nicht richtig oder startet nicht mit dem erwarteten Image")
	}
	for i := 0; i < int(svcWaitStable/svcPollEvery); i++ {
		sleep(svcPollEvery)
		ok, cur := ready()
		if !ok || cur != id {
			return svcFixed("Der Dienst startet immer wieder neu oder antwortet nicht mehr")
		}
	}
	return nil
}

// svcCacheNameOK: Dateiname des Archivs aus GitHub.
func svcCacheNameOK(n string) bool {
	return n != "" && !strings.ContainsAny(n, "/\\ ") && strings.HasPrefix(n, "ollama-linux-") && (strings.HasSuffix(n, ".tgz") || strings.HasSuffix(n, ".tar.zst"))
}

// svcPrune: ältere Kopien löschen (die letzten svcKeepBackups bleiben).
func (a *updateAgent) svcPrune(ctx context.Context, ops svcOps, key string) {
	if p, ok := ops.(interface {
		Prune(ctx context.Context, dir string, keep int) error
	}); ok {
		if err := p.Prune(ctx, path.Join(a.svcBackupBase(), key), svcKeepBackups); err != nil {
			log.Printf("zusatzdienste: alte Kopien von %s nicht aufgeräumt", key)
		}
	}
}
