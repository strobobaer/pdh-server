package main

// Updates der Zusatzdienste: der Auftrag. Ein Auftrag zur Zeit je Rechner (gemeinsame Sperre lockService).
//
// Ablauf eines Updates: prüfen (Vertrauen in die Compose-Dateien, wirksame Konfiguration), das Ziel über seinen
// Digest laden und lokal auf den Tag legen, das alte Image behalten, Konfiguration ändern und noch einmal prüfen,
// sichern (Dienst anhalten, Volumes als tar mit Prüfsumme), austauschen, prüfen (Dienst läuft UND das laufende
// Image ist das Ziel), bei einem Fehler automatisch zurück (Daten aus der Sicherung, altes Image, alte Zeile).
// Vor dem ersten Eingriff steht der Zustand dauerhaft in svc-job.json (Phase); wird der Agent mitten im
// Austausch beendet, stellt svcResume die vorige Version wieder her. Inhalte von Compose- und .env-Dateien kommen
// nie ins Protokoll – nur Dienstname und Image-Angabe; nach außen gehen nur feste Meldungen (svcErrText).

import (
	"context"
	"crypto/rand"
	"encoding/hex"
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
	svcRevertMax   = 15 * time.Minute // eigene Frist für Rückfall und Wiederanlauf (nicht die des Updates)
	svcConfirmTTL  = 5 * time.Minute
	svcWinMinLeft  = 20 * time.Minute // so viel Zeit muss im Wartungsfenster noch bleiben

	svcKindUpdate   = "update"
	svcKindRollback = "rollback"

	svcPhaseChanged = "geaendert" // Konfiguration/Dienst verändert, Sicherung noch nicht vollständig
	svcPhaseBackup  = "gesichert" // Sicherung vollständig, Austausch läuft
	svcVersionLabel = "org.opencontainers.image.version"
)

type svcStartReq struct {
	Kind, Service, Version, By, Source, Token string
	Force                                     bool
	Deadline                                  time.Time // Wartungsfenster: Ende (Null = keins)
}

type svcNeedConfirm struct{ Reason, Token string }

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

// svcKeepRef: Name, unter dem das alte Image behalten wird (je Dienst genau eines).
func svcKeepRef(key string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(key) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return "pdh-svc-keep/" + b.String() + ":prev"
}

// svcBase: Image-Name ohne Tag (für repo@digest).
func svcBase(r svcImageRef) string { return strings.TrimSuffix(r.String(), ":"+r.Tag) }

// svcTrustPaths: Compose-Dateien und Arbeitsordner, die vertrauenswürdig sein müssen.
func svcTrustPaths(c svcContainer) []string {
	out := append([]string(nil), c.ConfigFiles...)
	if c.WorkingDir != "" {
		out = append(out, c.WorkingDir)
	}
	return out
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
	if !ok {
		return false
	}
	delete(a.svc.conf, tok)
	return a.now().Before(c.Exp) && c.Kind == kind && c.Service == service && c.Target == target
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
	if req.Kind == svcKindUpdate && !s.C.Running {
		return none, svcService{}, nil, errors.New("Der Dienst läuft nicht – es gibt nichts zu aktualisieren")
	}
	ops := a.svcOpsOf()
	_, st := a.svcSnapshot()
	e := st.Services[s.Key]
	if e == nil {
		e = &svcEntry{FirstSeen: map[string]time.Time{}}
	}
	if req.Source == srcWindow {
		if !svcAutoOn(e, s.Art) {
			return none, svcService{}, nil, errors.New("Die Automatik ist für diesen Dienst ausgeschaltet")
		}
		if !req.Deadline.IsZero() && req.Deadline.Sub(a.now()) < svcWinMinLeft {
			return none, svcService{}, nil, errors.New("Das Wartungsfenster endet bald – kein neuer Auftrag")
		}
	}
	view := a.svcView(s, e, svcJob{})
	j := svcJob{ID: strconv.FormatInt(a.now().UnixNano(), 36) + "-" + strconv.FormatInt(a.svc.jobSeq.Add(1), 10), Kind: req.Kind,
		Service: s.Key, Art: s.Art, By: req.By, Source: req.Source, StartedAt: a.now(), Step: svcStepCheck}
	var parts []string
	confTarget := ""
	switch req.Kind {
	case svcKindUpdate:
		target := strings.TrimSpace(req.Version)
		if req.Source == srcWindow {
			target = view.AutoTarget
		} else if target == "" {
			target = view.Target
		}
		confTarget = target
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
		} else {
			// Vollständigkeit der Sicherung und Abhängigkeiten – vor dem ersten Eingriff.
			var deps []string
			if s.Art == svcArtCompose {
				if reason, terr := ops.Trusted(ctx, svcTrustPaths(s.C)); terr != nil || reason != "" {
					if reason == "" {
						reason = "Die Compose-Dateien lassen sich nicht prüfen – Update nur von Hand."
					}
					return none, svcService{}, nil, errors.New(reason)
				}
				cfg, cerr := ops.ComposeConfig(ctx, s.C)
				if cerr != nil {
					return none, svcService{}, nil, errors.New("Die wirksame Compose-Konfiguration lässt sich nicht lesen – Update nur von Hand.")
				}
				deps = cfg.Deps
			}
			unsaved, uerr := ops.Unsaved(ctx, s.C.Mounts)
			if uerr != nil {
				return none, svcService{}, nil, errors.New(svcErrText(uerr))
			}
			var note []string
			if len(unsaved) > 0 {
				note = append(note, "Nicht gesichert: "+strings.Join(unsaved, ", ")+". Ein Rückfall kann diese Daten nicht zurücksetzen.")
			}
			for _, d := range deps {
				note = append(note, "Die Datenbank bzw. der gemeinsame Speicher "+d+" wird nicht gesichert; ein Rückfall kann ihn nicht zurücksetzen.")
			}
			if len(note) > 0 {
				if req.Source == srcWindow {
					return none, svcService{}, nil, errors.New("Die Daten lassen sich nicht vollständig sichern – nur mit dem Knopf")
				}
				j.Note = strings.Join(note, " ")
				parts = append(parts, j.Note)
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
		confTarget = p.Version
		parts = append(parts, "Alles, was der Dienst seit dem Update geändert oder gespeichert hat, geht dabei verloren – die Daten werden aus der Sicherung vor dem Update zurückgespielt.")
		j.From, j.To, j.ToRef, j.Backup = s.Installed, p.Version, p.Version, p.Backup
		j.Step = svcStepRestore
	}
	if len(parts) > 0 {
		if !req.Force || !a.svcConfirmTake(req.Token, req.Kind, s.Key, confTarget) {
			verb := "aktualisieren"
			if req.Kind == svcKindRollback {
				verb = "zurücksetzen"
			}
			return none, svcService{}, nil, &svcNeedConfirm{Reason: strings.Join(parts, " ") + " Trotzdem " + verb + "?", Token: a.svcConfirmIssue(req.Kind, s.Key, confTarget)}
		}
	}
	if free, ok := ops.FreeSpace(a.svcBackupBase()); ok && free < svcMinFree {
		return none, svcService{}, nil, fmt.Errorf("Zu wenig freier Platz für die Sicherung (%s frei, mindestens %s nötig)", svcFmtSize(free), svcFmtSize(svcMinFree))
	}
	release, busy := a.lockTryExclusive(lockService)
	if busy != "" {
		return none, svcService{}, nil, newLockBusy(busy)
	}
	if err := a.svcPutJob(j); err != nil {
		release()
		return none, svcService{}, nil, errors.New("Der Auftrag ließ sich nicht speichern – nichts wurde verändert")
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
// nicht gesicherte Daten steht in jeder Meldung.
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
	_ = a.svcPutJob(*j)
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

// svcErrText: ein fester Satz. Fehler von Befehlen auf dem Server (*svcOutErr) tragen nie ihre Rohausgabe nach außen
// (die steht maskiert im Journal des Agenten); eigene, feste Meldungen gehen unverändert durch.
func svcErrText(err error) string {
	if err == nil {
		return ""
	}
	var oe *svcOutErr
	if errors.As(err, &oe) {
		return "Ein Befehl auf dem Server ist fehlgeschlagen (Einzelheiten im Protokoll des Update-Agenten)"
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

// svcFreshCtx: eigene Frist für Rückfall und Wiederanlauf.
func svcFreshCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), svcRevertMax)
}

// svcPullTarget lädt das Ziel über seinen Digest (repo@sha256:…), legt es lokal auf den Tag und liefert die Image-ID.
// Ein beweglicher Tag, der seit der Prüfung auf einen anderen Digest zeigt, lässt die Wartezeit neu beginnen.
func (a *updateAgent) svcPullTarget(ctx context.Context, ops svcOps, s svcService, j svcJob, newText string) (id string, reason string, mark bool) {
	src := a.svcSrcOf()
	moving := strings.HasPrefix(j.ToRef, "digest:")
	ref := s.Ref
	if !moving {
		ref.Tag = j.ToRef
	}
	d, err := src.ManifestDigest(ctx, ref)
	if err != nil || !strings.HasPrefix(d, "sha256:") {
		return "", "Der Stand des neuen Images ließ sich nicht von der Registry lesen.", true
	}
	if moving {
		_, st := a.svcSnapshot()
		e := st.Services[s.Key]
		if e == nil || e.Check.NewDigest == "" || d != e.Check.NewDigest || "digest:"+svcShortDigest(d) != j.ToRef {
			now := a.now()
			a.svcStateUpdate(func(st *svcState) {
				e := a.svcEntryOf(st, s.Key)
				e.Check.NewDigest = d
				e.FirstSeen["digest:"+svcShortDigest(d)] = now
			})
			return "", "Der Tag hat sich seit der Prüfung bewegt – die Wartezeit beginnt neu.", false
		}
	}
	pr := svcBase(s.Ref) + "@" + d
	if err := ops.Pull(ctx, pr); err != nil {
		return "", "Das neue Image ließ sich nicht laden.", true
	}
	id, err = ops.ImageID(ctx, pr)
	if err != nil || id == "" {
		return "", "Die Kennung des geladenen Images ist nicht lesbar.", true
	}
	if err := ops.TagImage(ctx, id, newText); err != nil {
		return "", "Das geladene Image ließ sich nicht benennen.", true
	}
	return id, "", false
}

func (a *updateAgent) svcDoUpdate(ctx context.Context, j svcJob, s svcService) {
	ops := a.svcOpsOf()
	moving := strings.HasPrefix(j.ToRef, "digest:")
	newText := svcNewRef(s, j.ToRef)
	var archive, prefix, wantID string
	at := a.now()
	failed := func(msg string, mark bool) {
		a.svcFinish(&j, s, svcOutFailed, msg+" Nichts wurde verändert.", func(e *svcEntry) {
			if mark {
				svcMarkFailed(e, j.ToRef, msg, at)
			}
		})
	}
	// 1. Prüfen und laden – noch nichts verändert
	a.svcStep(&j, svcStepCheck)
	var cfg0 svcComposeCfg
	if s.Art == svcArtCompose {
		if reason, err := ops.Trusted(ctx, svcTrustPaths(s.C)); err != nil || reason != "" {
			failed("Die Compose-Dateien sind nicht vertrauenswürdig oder nicht prüfbar.", false)
			return
		}
		var err error
		if cfg0, err = ops.ComposeConfig(ctx, s.C); err != nil || cfg0.Image != s.C.Image {
			failed("Die wirksame Compose-Konfiguration passt nicht zum laufenden Dienst.", false)
			return
		}
	}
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
		if err == nil && !svcCacheNameOK(rel.Name) {
			err = errors.New("Ungültiger Dateiname des Archivs")
		}
		if err == nil {
			archive = filepath.ToSlash(filepath.Join(a.svcCacheBase(), "ollama-"+rel.Version+"-"+rel.Name))
			err = a.svcSrcOf().Download(ctx, rel.URL, archive, rel.SHA256)
		}
		if err != nil {
			failed("Das Archiv ließ sich nicht laden und prüfen.", true)
			return
		}
	case svcArtScript:
		if s.Script == "grafana" {
			id, reason, mark := a.svcPullTarget(ctx, ops, s, j, newText)
			if reason != "" {
				failed(reason, mark)
				return
			}
			wantID = id
		}
	default:
		id, reason, mark := a.svcPullTarget(ctx, ops, s, j, newText)
		if reason != "" {
			failed(reason, mark)
			return
		}
		wantID = id
	}
	// Bewegliche Tags automatisch nur, wenn die Hauptversion belegbar gleich bleibt (Label des Herstellers).
	if moving && j.Source == srcWindow && wantID != "" {
		ol, _ := ops.ImageLabel(ctx, s.C.ImageID, svcVersionLabel)
		nl, _ := ops.ImageLabel(ctx, wantID, svcVersionLabel)
		ov, ok1 := svcParseVer(ol)
		nv, ok2 := svcParseVer(nl)
		if !ok1 || !ok2 || len(ov.Parts) == 0 || len(nv.Parts) == 0 || ov.Parts[0] != nv.Parts[0] {
			failed("Die Hauptversion lässt sich bei diesem beweglichen Tag nicht belegen – nur mit dem Knopf.", true)
			return
		}
	}

	// 2. Vorbereiten: altes Image behalten, Zustand dauerhaft schreiben, Konfiguration ändern und prüfen
	a.svcStep(&j, svcStepBackup)
	dir := path.Join(a.svcBackupBase(), s.Key, a.now().UTC().Format("20060102-150405"))
	j.Backup, j.FromRef, j.FromID, j.ToText, j.Prefix = dir, s.C.Image, s.C.ImageID, newText, prefix
	sc := s
	j.Svc = &sc
	if s.Art != svcArtBinary {
		j.Keep = svcKeepRef(s.Key)
		if err := ops.TagImage(ctx, s.C.ImageID, j.Keep); err != nil {
			failed("Das alte Image ließ sich nicht behalten.", true)
			return
		}
	}
	file := ""
	if s.Art == svcArtCompose && s.ComposeLine && !moving {
		file = s.Compose.Files[0]
		j.File = file
	}
	j.Phase = svcPhaseChanged
	if err := a.svcPutJob(j); err != nil {
		j.Phase = ""
		failed("Der Zustand ließ sich nicht dauerhaft speichern.", false)
		return
	}
	if file != "" {
		if err := a.svcChangeLine(ctx, ops, s, file, s.C.Image, newText); err != nil {
			_ = a.svcRestoreLine(ctx, ops, file, s.Compose.Service, newText, s.C.Image)
			failed("Die image:-Zeile der Compose-Datei ließ sich nicht ändern.", true)
			return
		}
		cfg1, err := ops.ComposeConfig(ctx, s.C)
		if err != nil || cfg1.Image != newText || cfg1.Rest != cfg0.Rest {
			_ = a.svcRestoreLine(ctx, ops, file, s.Compose.Service, newText, s.C.Image)
			failed("Die Änderung hätte mehr als die image:-Zeile verändert.", true)
			return
		}
	}
	undo := func() { // vor vollständiger Sicherung: Zeile zurück, Dienst wieder starten
		rctx, cancel := svcFreshCtx()
		defer cancel()
		if file != "" {
			_ = a.svcRestoreLine(rctx, ops, file, s.Compose.Service, newText, s.C.Image)
		}
		a.svcStartAgain(rctx, s)
	}

	// 3. Sichern (Dienst anhalten, Daten als tar mit Prüfsumme)
	var err error
	if s.Art == svcArtBinary {
		if err = svcCtl(ctx, ops, "stop"); err == nil {
			err = ops.OllamaBackup(ctx, dir, prefix)
		}
	} else if err = ops.Stop(ctx, s.C.Name); err == nil {
		var unsaved []string
		unsaved, err = ops.Backup(ctx, dir, s.C.Mounts)
		if err == nil && len(unsaved) > 0 && j.Note == "" {
			err = errors.New("Die Sicherung ist nicht mehr vollständig")
		}
	}
	if err != nil {
		undo()
		failed("Die Sicherung ist fehlgeschlagen – der Dienst läuft mit der alten Version weiter.", true)
		return
	}
	j.Phase = svcPhaseBackup
	if err := a.svcPutJob(j); err != nil {
		undo()
		failed("Der Zustand ließ sich nicht dauerhaft speichern.", false)
		return
	}

	// 4. Austauschen und prüfen
	a.svcStep(&j, svcStepSwap)
	err = a.svcSwap(ctx, ops, s, j, archive, prefix, moving, newText)
	if err == nil && s.Art == svcArtScript && s.Script == "codeserver" {
		wantID, _ = ops.ImageID(ctx, s.C.Image)
	}
	if err == nil {
		a.svcStep(&j, svcStepVerify)
		err = a.svcWaitHealthy(ctx, s, j.ToRef, wantID)
	}
	if err != nil {
		reason := svcErrText(err)
		a.svcStep(&j, svcStepRevert)
		rctx, cancel := svcFreshCtx()
		rerr := a.svcRevertJob(rctx, ops, s, j)
		cancel()
		at = a.now()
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
	prev := &svcPrev{Version: j.From, Ref: s.C.Image, ImageID: s.C.ImageID, Backup: dir, Art: s.Art, At: a.now(), To: svcInstalledAfter(j.ToRef, j.To), File: file,
		ToKey: j.ToRef, Keep: j.Keep}
	a.svcFinish(&j, s, svcOutOK, msg, func(e *svcEntry) { e.Previous = prev })
	a.svcPrune(ctx, ops, s.Key)
}

// svcChangeLine ersetzt in der Compose-Datei genau die image:-Zeile des Dienstes.
func (a *updateAgent) svcChangeLine(ctx context.Context, ops svcOps, s svcService, file, oldText, newText string) error {
	orig, err := ops.ReadFile(ctx, file)
	if err != nil {
		return err
	}
	out, err := svcReplaceImageLine(string(orig), s.Compose.Service, oldText, newText)
	if err != nil {
		return err
	}
	return ops.WriteFile(ctx, file, []byte(out))
}

// svcRestoreLine stellt die alte image:-Zeile her. Steht dort etwas anderes (weder die neue noch die alte Angabe),
// bleibt die Datei unberührt und es kommt ein Fehler.
func (a *updateAgent) svcRestoreLine(ctx context.Context, ops svcOps, file, service, toText, fromText string) error {
	b, err := ops.ReadFile(ctx, file)
	if err != nil {
		return errors.New("Die Compose-Datei ist nicht lesbar")
	}
	if svcImageLineOK(string(b), service, fromText) {
		return nil // schon die alte Angabe
	}
	out, err := svcReplaceImageLine(string(b), service, toText, fromText)
	if err != nil {
		return errors.New("Die Compose-Datei wurde inzwischen geändert – sie bleibt unberührt, bitte von Hand prüfen")
	}
	return ops.WriteFile(ctx, file, []byte(out))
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
func (a *updateAgent) svcSwap(ctx context.Context, ops svcOps, s svcService, j svcJob, archive, prefix string, moving bool, newText string) error {
	switch s.Art {
	case svcArtBinary:
		if err := ops.OllamaInstall(ctx, archive, prefix); err != nil {
			return err
		}
		return svcCtl(ctx, ops, "start")
	case svcArtScript:
		return a.svcRunScript(ctx, ops, s, j.ToRef, newText, j.ID)
	}
	return ops.ComposeUp(ctx, s.C)
}

// ── Skripte der vom PDH installierten Dienste ─────────────────────────────

// Die transiente Einheit hat eine Laufzeitgrenze; der Agent hält sie nach dem Lauf auf jeden Fall an, bevor die Sperre
// frei wird. Die Skripte schreiben die neue Version erst nach eigenem erfolgreichem Start in die Einstellungen und
// starten das PDH nur neu, wenn sich außer dem Image etwas ändert (PDH_SVC_NO_RESTART).
const svcScriptWrap = `set -euo pipefail
script="$PDH_SVC_REPO/scripts/$PDH_SVC_SCRIPT"
[ -f "$script" ] || { echo "Skript fehlt: $PDH_SVC_SCRIPT" >&2; exit 1; }
if command -v systemd-run >/dev/null 2>&1; then
    exec systemd-run --wait --pipe --collect --quiet --unit="$PDH_SVC_UNIT" -p RuntimeMaxSec=1800 \
        --setenv=PDH_SVC_REPO --setenv=PDH_GRAFANA_IMAGE --setenv=PDH_CODESERVER_VERSION --setenv=PDH_CODESERVER_PORT \
        --setenv=PDH_SVC_NO_RESTART --setenv=PDH_SVC_NOPULL bash "$script"
fi
exec bash "$script"
`

const svcUnitStop = `systemctl stop "$PDH_SVC_UNIT" >/dev/null 2>&1 || true`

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

// svcRunScript: Installationsskript mit der Zielversion (Grafana: Image-Angabe, code-server: Version der Basis).
func (a *updateAgent) svcRunScript(ctx context.Context, ops svcOps, s svcService, version, imageText, jobID string) error {
	unit := svcUnitName(jobID)
	env := map[string]string{"PDH_SVC_REPO": a.repoDir, "PDH_GRAFANA_IMAGE": "", "PDH_CODESERVER_VERSION": "", "PDH_CODESERVER_PORT": "",
		"PDH_SVC_UNIT": unit, "PDH_SVC_NO_RESTART": "1", "PDH_SVC_NOPULL": "1"}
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
	out, err := ops.RunScript(ctx, svcScriptWrap, env)
	// Die Einheit hält der Agent auf jeden Fall an, bevor die Sperre frei wird (eigene kurze Frist).
	sctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	_, _ = ops.RunScript(sctx, svcUnitStop, map[string]string{"PDH_SVC_UNIT": unit})
	cancel()
	if err != nil {
		log.Printf("zusatzdienste: Installationsskript fehlgeschlagen: %s", svcMask(osLastLines(out, 5)))
		return errors.New("Das Installationsskript ist fehlgeschlagen")
	}
	return nil
}

// ── Rückfall und Zurück ───────────────────────────────────────────────────

// svcRevertArgs: alles, was der Rückfall braucht (steht in svc-job.json bzw. in svcPrev).
type svcRevertArgs struct {
	Dir, File, ToText, FromRef, Keep, Prefix, FromVer, JobID string
	Data                                                     bool   // Daten aus der Sicherung zurückspielen
	WantID                                                   string // erwartete Image-ID danach ("" = unbekannt)
}

func svcArgsOf(j svcJob) svcRevertArgs {
	return svcRevertArgs{Dir: j.Backup, File: j.File, ToText: j.ToText, FromRef: j.FromRef, Keep: j.Keep, Prefix: j.Prefix, FromVer: j.From, JobID: j.ID,
		Data: j.Phase == svcPhaseBackup, WantID: j.FromID}
}

// svcRevertJob: Rückfall nach den Angaben des Auftrags, danach prüfen und aufräumen.
func (a *updateAgent) svcRevertJob(ctx context.Context, ops svcOps, s svcService, j svcJob) error {
	ra := svcArgsOf(j)
	if s.Art == svcArtScript && s.Script == "codeserver" {
		ra.WantID = "" // wird neu gebaut: die ID kann abweichen
	}
	return a.svcRevertAndVerify(ctx, ops, s, ra)
}

func (a *updateAgent) svcRevertAndVerify(ctx context.Context, ops svcOps, s svcService, ra svcRevertArgs) error {
	if err := a.svcRevert(ctx, ops, s, ra); err != nil {
		return err
	}
	if err := a.svcWaitHealthy(ctx, s, ra.FromVer, ra.WantID); err != nil {
		return err
	}
	if ra.Data && s.Art != svcArtBinary {
		if err := ops.RestoreDone(ctx, ra.Dir, nil); err != nil {
			log.Printf("zusatzdienste: alte Daten von %s nicht aufgeräumt", s.Key)
		}
	}
	return nil
}

// svcRevert stellt die vorige Version her: Dienst anhalten (und nachweisen, dass er nicht läuft), Daten aus der
// Sicherung (geprüft, vorbereitet, getauscht), altes Image/alte Zeile/altes Programm, starten.
func (a *updateAgent) svcRevert(ctx context.Context, ops svcOps, s svcService, ra svcRevertArgs) error {
	if s.Art == svcArtBinary {
		if err := svcCtl(ctx, ops, "stop"); err != nil {
			return errors.New("Ollama ließ sich nicht anhalten – es wurde nichts zurückgespielt")
		}
		if ra.Data {
			if err := ops.OllamaRestore(ctx, ra.Dir, ra.Prefix); err != nil {
				return err
			}
		}
		return svcCtl(ctx, ops, "start")
	}
	_ = ops.Stop(ctx, s.C.Name)
	mounts := s.C.Mounts
	if c, err := ops.Inspect(ctx, s.C.Name); err == nil {
		if c.Running || c.Restarting {
			return errors.New("Der Dienst läuft noch – es wurde nichts zurückgespielt")
		}
		mounts = c.Mounts
	}
	if ra.Data {
		if err := ops.Restore(ctx, ra.Dir, mounts); err != nil {
			return err
		}
	}
	if ra.Keep != "" && ra.FromRef != "" {
		if err := ops.TagImage(ctx, ra.Keep, ra.FromRef); err != nil {
			return errors.New("Das alte Image ließ sich nicht wiederherstellen")
		}
	}
	switch s.Art {
	case svcArtScript:
		return a.svcRunScript(ctx, ops, s, ra.FromVer, ra.FromRef, ra.JobID)
	}
	if ra.File != "" {
		if err := a.svcRestoreLine(ctx, ops, ra.File, s.Compose.Service, ra.ToText, ra.FromRef); err != nil {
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
	sc := s
	j.Svc, j.FromRef, j.FromID, j.ToText, j.Keep, j.File, j.Prefix = &sc, p.Ref, p.ImageID, s.C.Image, p.Keep, p.File, s.Ollama.Prefix
	j.Phase = svcPhaseBackup
	if err := a.svcPutJob(j); err != nil {
		j.Phase = ""
		a.svcFinish(&j, s, svcOutFailed, "Der Zustand ließ sich nicht dauerhaft speichern. Nichts wurde verändert.", nil)
		return
	}
	a.svcStep(&j, svcStepRestore)
	rctx, cancel := svcFreshCtx() // eigene Frist
	defer cancel()
	ra := svcArgsOf(j)
	ra.FromVer = p.Version
	if s.Art == svcArtScript && s.Script == "codeserver" {
		ra.WantID = ""
	}
	a.svcStep(&j, svcStepVerify)
	rerr := a.svcRevertAndVerify(rctx, ops, s, ra)
	a.svcFinishRollback(&j, s, p, rerr)
}

// svcFinishRollback beendet „Zurück“ einheitlich: gescheiterte Ziele über den Digest-Schlüssel, Zurück-Ziel verbraucht.
func (a *updateAgent) svcFinishRollback(j *svcJob, s svcService, p svcPrev, rerr error) {
	at := a.now()
	if rerr != nil {
		a.svcFinish(j, s, svcOutBroken, "Das Zurücksetzen auf "+p.Version+" hat nicht geklappt ("+svcErrText(rerr)+"). Die Sicherung liegt unter "+p.Backup+".", nil)
		return
	}
	key := p.ToKey
	if key == "" {
		key = s.Installed
	}
	a.svcFinish(j, s, svcOutRollback, s.Title+" läuft wieder mit "+p.Version+" (Daten aus der Sicherung).", func(e *svcEntry) {
		svcMarkFailed(e, key, "von Hand zurückgesetzt", at)
		e.Previous = nil
	})
}

// svcResume: der Agent wurde mitten im Austausch beendet. Die vorige Version wird wiederhergestellt (nur mit
// vollständiger Sicherung werden Daten zurückgespielt), danach „zurück“ bzw. „gestört“ gemeldet – nicht nur „unklar“.
func (a *updateAgent) svcResume() {
	j, _ := a.svcSnapshot()
	if !j.open() || j.Phase == "" || j.Svc == nil {
		return
	}
	release, busy := a.lockTryExclusive(lockService)
	if busy != "" {
		a.svcFinish(&j, *j.Svc, svcOutUnclear, "Der Update-Agent wurde während des Updates neu gestartet – bitte den Dienst prüfen. Die Sicherung liegt unter "+j.Backup+".", nil)
		return
	}
	defer release()
	s := *j.Svc
	ops := a.svcOpsOf()
	log.Printf("zusatzdienste: Wiederanlauf für %s nach Neustart des Agenten", s.Key)
	ctx, cancel := svcFreshCtx()
	defer cancel()
	a.svcStep(&j, svcStepRevert)
	if j.Phase == svcPhaseChanged && s.Art != svcArtScript { // Sicherung nicht fertig: nur Zeile zurück und starten
		var err error
		if j.File != "" {
			err = a.svcRestoreLine(ctx, ops, j.File, s.Compose.Service, j.ToText, j.FromRef)
		}
		if err == nil {
			a.svcStartAgain(ctx, s)
			err = a.svcWaitHealthy(ctx, s, j.From, "")
		}
		if err != nil {
			a.svcFinish(&j, s, svcOutBroken, "Der Agent wurde beim Update neu gestartet und die vorige Version ließ sich nicht wieder starten ("+svcErrText(err)+").", nil)
			return
		}
		a.svcFinish(&j, s, svcOutBack, "Der Agent wurde beim Update neu gestartet. Die vorige Version "+j.From+" läuft wieder.", nil)
		return
	}
	if j.Kind == svcKindRollback {
		_, st := a.svcSnapshot()
		p := svcPrev{Version: j.To, Backup: j.Backup}
		if e := st.Services[s.Key]; e != nil && e.Previous != nil {
			p = *e.Previous
		}
		ra := svcArgsOf(j)
		ra.FromVer = p.Version
		if s.Art == svcArtScript && s.Script == "codeserver" {
			ra.WantID = ""
		}
		a.svcFinishRollback(&j, s, p, a.svcRevertAndVerify(ctx, ops, s, ra))
		return
	}
	at := a.now()
	if err := a.svcRevertJob(ctx, ops, s, j); err != nil {
		a.svcFinish(&j, s, svcOutBroken, "Der Agent wurde beim Update neu gestartet; der Rückfall auf "+j.From+" hat nicht geklappt ("+svcErrText(err)+"). Die Sicherung liegt unter "+j.Backup+".",
			func(e *svcEntry) { svcMarkFailed(e, j.ToRef, "Agent während des Updates neu gestartet", at) })
		return
	}
	a.svcFinish(&j, s, svcOutBack, "Der Agent wurde beim Update neu gestartet. Die vorige Version "+j.From+" läuft wieder.",
		func(e *svcEntry) { svcMarkFailed(e, j.ToRef, "Agent während des Updates neu gestartet", at) })
}

// svcWaitHealthy: bis zu svcWaitStart warten, bis der Dienst läuft (Container läuft, Healthcheck gesund, bekannte
// Adresse antwortet, laufendes Image = wantID), dann svcWaitStable beobachten: kein Neustart, nicht „unhealthy“.
// Eine Antwort 401/403 gilt nur zusammen mit der geprüften Image-ID als „antwortet“.
func (a *updateAgent) svcWaitHealthy(ctx context.Context, s svcService, want, wantID string) error {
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
		if wantID != "" && c.ImageID != wantID {
			return false, "", nil
		}
		if url != "" {
			code, _, err := ops.HTTPGet(ctx, url)
			if err != nil || !(code >= 200 && code < 400 || (wantID != "" && (code == 401 || code == 403))) {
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
			return errors.New("Die Zeit für die Prüfung ist abgelaufen")
		}
		ok, cur, _ := ready()
		if ok {
			id, started = cur, true
			break
		}
		sleep(svcPollEvery)
	}
	if !started {
		return errors.New("Der Dienst läuft nach 3 Minuten nicht richtig oder startet nicht mit dem erwarteten Image")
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
