package main

// Zusatzdienste: Erkennung („alle und neu dazukommende“), Abfrage neuer Versionen und Stand für die Karte. Der Agent
// listet bei jeder Statusabfrage (Zwischenspeicher svcStatTTL) alle Docker-Container außer denen mit eigenem Update und
// kurzlebigen, dazu Ollama als Programm. Erkennung und Abfrage verändern nichts; das Aktualisieren steht in svc_job.go.

import (
	"context"
	"encoding/json"
	"log"
	"path"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	svcStatTTL    = 5 * time.Second
	svcCheckTTL   = 6 * time.Hour    // je Dienst höchstens so oft bei der Registry fragen
	svcCheckMin   = 60 * time.Second // Knopf „Jetzt prüfen“: Mindestabstand
	svcCheckWait  = 45 * time.Second // Knopf „Jetzt prüfen“: so lange auf eine laufende Prüfung warten
	svcOllamaName = "ollama"
)

type svcService struct {
	Key         string // Containername bzw. „ollama“
	Title       string
	Art         string
	Reason      string // bei „nur melden“ und bei Einschränkungen
	C           svcContainer
	Ref         svcImageRef
	RefOK       bool
	Script      string // grafana | codeserver
	Ollama      svcOllama
	Moving      bool
	Installed   string // Anzeige: Tag bzw. Version
	ProgVersion string // vom Programm gemeldet (falls bekannt)
}

var svcComposePathRe = regexp.MustCompile(`^/[A-Za-z0-9_./+@%=, -]+$`)

func svcCleanAbs(p string) bool {
	return p != "" && p == path.Clean(p) && svcComposePathRe.MatchString(p) && !strings.Contains(p, "..")
}

// svcOwnContainer: Container, die ein eigenes Update haben oder zum PDH selbst gehören.
func (a *updateAgent) svcOwnContainer(c svcContainer, ref svcImageRef, refOK bool) bool {
	n := strings.ToLower(c.Name)
	img := strings.ToLower(c.Image)
	switch {
	case n == "pdh-update-job" || n == ncJobName || strings.HasPrefix(n, "pdh-ha-witness") || strings.HasPrefix(n, "pdh-esphome"):
		return true
	case c.Project != "" && (c.Project == a.project || strings.HasPrefix(c.Project, "pdh-ha")):
		return true
	}
	for _, w := range []string{"nextcloud", "cloudflared", "esphome"} {
		if strings.Contains(n, w) || strings.Contains(img, w) {
			return true
		}
	}
	return false
}

// svcPortOf: Port des Dienstes am Host (host-Netz: Umgebung, Aufruf, Vorgabe; sonst der veröffentlichte Port).
func svcPortOf(s svcService, spec svcHealthSpec) int {
	c := s.C
	if c.HostNet {
		if spec.PortFrom != "" && c.EnvPort > 0 {
			return c.EnvPort
		}
		for i, arg := range c.Cmd {
			v := ""
			if arg == "--bind-addr" && i+1 < len(c.Cmd) {
				v = c.Cmd[i+1]
			} else if rest, ok := strings.CutPrefix(arg, "--bind-addr="); ok {
				v = rest
			}
			if j := strings.LastIndex(v, ":"); j >= 0 {
				if n, err := strconv.Atoi(v[j+1:]); err == nil && n > 0 && n < 65536 {
					return n
				}
			}
		}
		return spec.DefPort
	}
	return c.Ports[spec.CPort]
}

// svcHealthURL: Adresse für die Versionsabfrage beim Programm selbst; "" = keine bekannt.
func svcHealthURL(s svcService) string {
	spec, ok := svcSpecOf(s.Ref)
	if s.Script == "codeserver" {
		spec, ok = svcKnown["codercom/code-server"], true
	}
	if !ok || spec.Path == "" {
		return ""
	}
	port := svcPortOf(s, spec)
	if port <= 0 {
		return ""
	}
	p := spec.Path
	if s.Script == "grafana" {
		p = "/grafana" + p
	}
	return "http://127.0.0.1:" + strconv.Itoa(port) + p
}

func (a *updateAgent) svcOpsOf() svcOps {
	if a.svcOps != nil {
		return a.svcOps
	}
	return svcShell{a: a}
}

func (a *updateAgent) svcSrcOf() svcSource {
	if a.svcSrc != nil {
		return a.svcSrc
	}
	return svcNewHTTPSource()
}

func (a *updateAgent) svcArch() string {
	if a.svcGoArch != "" {
		return a.svcGoArch
	}
	return runtime.GOARCH
}

// svcDetect erkennt alle Dienste (höchstens alle svcStatTTL neu; fresh erzwingt).
func (a *updateAgent) svcDetect(ctx context.Context, fresh bool) ([]svcService, error) {
	// statMu schützt nur den Zwischenspeicher – nie eine Abfrage bei Docker oder dem Programm (die kann dauern).
	a.svc.statMu.Lock()
	now := a.now()
	if !fresh && !a.svc.statAt.IsZero() && now.Sub(a.svc.statAt) >= 0 && now.Sub(a.svc.statAt) < svcStatTTL {
		cached := a.svc.statSvcs
		a.svc.statMu.Unlock()
		return cached, nil
	}
	a.svc.statMu.Unlock()
	ops := a.svcOpsOf()
	var out []svcService
	cs, err := ops.Containers(ctx)
	if err != nil {
		return nil, err
	}
	haveOllamaContainer := false
	for _, c := range cs {
		ref, refOK := svcParseImage(c.Image)
		if a.svcOwnContainer(c, ref, refOK) {
			continue
		}
		if !c.Running && !c.Restarting && (c.RestartPolicy == "" || c.RestartPolicy == "no") {
			continue // kurzlebig
		}
		s := svcService{Key: c.Name, C: c, Ref: ref, RefOK: refOK, Art: svcArtReportOn}
		s.Title = svcTitle(c.Name, ref, refOK)
		s.Installed = ref.Tag
		if refOK && ref.Repo == "ollama/ollama" {
			haveOllamaContainer = true
		}
		a.svcClassify(ctx, ops, &s)
		out = append(out, s)
	}
	if !haveOllamaContainer {
		if o, err := ops.Ollama(ctx); err == nil && o.Present {
			// Die installierte Version wird nie abgefragt: Eine Antwort auf 127.0.0.1:11434 beweist nicht, dass sie von
			// diesem Programm stammt (jeder Benutzer kann dort lauschen), und das Programm wird nie gestartet.
			s := svcService{Key: svcOllamaName, Title: "Ollama", Art: svcArtBinary, Ollama: o, C: svcContainer{Running: o.Active}}
			s.Reason = "Die installierte Version von Ollama wird nicht geprüft – nicht sicher prüfbar. Die neueste Version und der Befehl stehen trotzdem da."
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Title) < strings.ToLower(out[j].Title) })
	a.svc.statMu.Lock()
	a.svc.statSvcs, a.svc.statAt = out, now
	a.svc.statMu.Unlock()
	return out, nil
}

const svcReportReason = "Dieser Container wurde nicht mit Docker Compose oder vom PDH angelegt (z. B. mit docker run) – das PDH zeigt die Version und die neueste Version an."

// svcClassify setzt Art, Grund und Anzeige.
func (a *updateAgent) svcClassify(ctx context.Context, ops svcOps, s *svcService) {
	c := s.C
	s.Moving = !s.RefOK || svcIsMovingTag(s.Ref.Tag)
	switch {
	case c.Name == "pdh-grafana" && s.RefOK:
		s.Art, s.Script, s.Title = svcArtScript, "grafana", "Grafana"
		if body := a.svcHealthBody(ctx, ops, *s); body != "" {
			s.ProgVersion = body
		}
		return
	case c.Name == "pdh-codeserver":
		s.Art, s.Script, s.Title = svcArtScript, "codeserver", "code-server"
		s.Ref = svcImageRef{Registry: "docker.io", Repo: "codercom/code-server"}
		s.RefOK = true
		v := a.svcCodeServerVersion(ctx, ops, c)
		if v == "" {
			s.Art, s.Reason = svcArtReportOn, "Die Version von code-server ist unbekannt – weder das Image noch die Programmdatei im Container nennen sie; das PDH führt dafür nichts aus."
			s.Installed = ""
			return
		}
		s.Ref.Tag, s.Installed, s.ProgVersion, s.Moving = v, v, v, false
		return
	}
	if a.svcBuiltByCompose(ctx, ops, c) {
		// Selbst gebautes Image: bei keiner Registry zu finden. code-server als Basis erkennt das PDH an seiner
		// package.json und vergleicht dann mit dem Basis-Image.
		v := a.svcCodeServerBuiltVersion(ctx, ops, c)
		if v == "" {
			s.Reason = svcBuiltReason
			return
		}
		s.Art, s.Script, s.Title = svcArtCompose, svcScriptCodeBuild, "code-server"
		s.Ref = svcImageRef{Registry: "docker.io", Repo: "codercom/code-server", Tag: v}
		s.Installed, s.ProgVersion, s.Moving = v, v, false
		return
	}
	if !s.RefOK {
		s.Reason = "Die Image-Angabe ist nicht auswertbar (Digest oder Variable) – nur Anzeige."
		return
	}
	if s.Ref.Registry == "localhost" || strings.HasPrefix(s.Ref.Registry, "localhost:") || s.Ref.Tag == "local" {
		s.Reason = "Das Image wird lokal gebaut – dafür gibt es keine Abfrage neuer Versionen."
		return
	}
	if c.Project != "" && c.Service != "" {
		s.Art = svcArtCompose
		if body := a.svcHealthBody(ctx, ops, *s); body != "" {
			s.ProgVersion = body
		}
		return
	}
	s.Reason = svcReportReason
}

// svcScriptCodeBuild: Compose-Dienst, dessen eigenes Image auf code-server aufbaut.
const svcScriptCodeBuild = "codeserver-build"

const svcBuiltReason = "Das Image wird lokal gebaut – dafür gibt es keine Abfrage neuer Versionen."

// svcBuiltByCompose: Das Image trägt die Compose-Labels genau dieses Projekts und Dienstes, wurde also hier gebaut.
func (a *updateAgent) svcBuiltByCompose(ctx context.Context, ops svcOps, c svcContainer) bool {
	if c.Project == "" || c.Service == "" || c.ImageID == "" {
		return false
	}
	key := c.ImageID + "|" + c.Project + "|" + c.Service
	a.svc.verMu.Lock()
	b, ok := a.svc.builtCache[key]
	a.svc.verMu.Unlock()
	if ok {
		return b
	}
	p, s, err := ops.ImageBuiltBy(ctx, c.ImageID)
	if err != nil {
		return false // nicht merken: beim nächsten Mal neu fragen
	}
	b = p == c.Project && s == c.Service
	a.svc.verMu.Lock()
	if a.svc.builtCache == nil {
		a.svc.builtCache = map[string]bool{}
	}
	a.svc.builtCache[key] = b
	a.svc.verMu.Unlock()
	return b
}

// svcHealthBody: Version, die das Programm selbst meldet (Grafana /api/health, Ollama /api/version); "" = unbekannt.
func (a *updateAgent) svcHealthBody(ctx context.Context, ops svcOps, s svcService) string {
	u := svcHealthURL(s)
	if u == "" || (s.Ref.Repo != "grafana/grafana-oss" && s.Ref.Repo != "grafana/grafana" && s.Ref.Repo != "ollama/ollama") {
		return ""
	}
	hctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	code, body, err := ops.HTTPGet(hctx, u)
	if err != nil || code != 200 {
		return ""
	}
	var m struct {
		Version string `json:"version"`
	}
	if json.Unmarshal([]byte(body), &m) != nil {
		return ""
	}
	return svcFirstVersion(m.Version)
}

// ── Abfrage neuer Versionen ───────────────────────────────────────────────

// svcCheckable: Dienste, für die es eine Abfrage gibt (alle mit auswertbarem Image außer lokal gebauten und solchen mit
// einem anderen Grund, sowie Ollama als Programm).
func svcCheckable(s svcService) bool {
	return s.Art == svcArtBinary || (s.RefOK && !(s.Art == svcArtReportOn && s.Reason != svcReportReason && s.Reason != ""))
}

// svcWaitLock: wartet höchstens d auf den Mutex (ohne ctx-Abbruch); true = gesperrt.
func svcWaitLock(ctx context.Context, mu *sync.Mutex, d time.Duration) bool {
	dl := time.NewTimer(d)
	defer dl.Stop()
	tk := time.NewTicker(50 * time.Millisecond)
	defer tk.Stop()
	for {
		if mu.TryLock() {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-dl.C:
			return false
		case <-tk.C:
		}
	}
}

// svcCheck fragt Registry bzw. GitHub für alle Dienste. force = Knopf (Mindestabstand svcCheckMin), sonst nur,
// was älter als svcCheckTTL ist. Ohne Internet: Fehler im Eintrag, keine Zeile im Protokoll außer einer je Tag.
func (a *updateAgent) svcCheck(ctx context.Context, force bool) (string, error) {
	// Läuft schon eine Prüfung (z. B. im Hintergrund), wartet der Knopf (mit Zeitlimit) auf deren Ende und prüft dann
	// selbst; der Hintergrundlauf wartet nicht.
	if !a.svc.checkMu.TryLock() {
		if !force || !svcWaitLock(ctx, &a.svc.checkMu, svcCheckWait) {
			if ctx.Err() != nil {
				return "Prüfung abgebrochen", nil
			}
			return "Eine Prüfung läuft noch – die Anzeige wird gleich aktualisiert", nil
		}
	}
	defer a.svc.checkMu.Unlock()
	now := a.now()
	if force && !a.svc.checkAt.IsZero() && now.Sub(a.svc.checkAt) >= 0 && now.Sub(a.svc.checkAt) < svcCheckMin {
		return "Gerade erst geprüft (vor " + strconv.Itoa(int(now.Sub(a.svc.checkAt).Seconds())) + " s) – die Anzeige zeigt diesen Stand", nil
	}
	svcs, err := a.svcDetect(ctx, true)
	if err != nil {
		return "", err
	}
	st := a.svcSnapshot()
	src := a.svcSrcOf()
	var releases []svcRelease
	relDone, relErr := false, error(nil)
	// Die Liste hängt vom laufenden Tag ab (ob sie ihn enthält, entscheidet, ob sie vollständig genug ist) – deshalb gehört
	// er zum Schlüssel, nicht nur das Repository.
	type tagKey struct{ reg, repo, tag string }
	type tagRes struct {
		tags     []svcTag
		complete bool
		err      error
	}
	tagCache := map[tagKey]tagRes{}
	aborted := false
	type svcDone struct {
		key string
		res svcCheckRes
	}
	var done []svcDone
	for _, s := range svcs {
		if ctx.Err() != nil {
			aborted = true
			break
		}
		forRef := svcRefKey(s)
		if !force {
			if e := st.Services[s.Key]; e != nil && !e.Check.At.IsZero() && now.Sub(e.Check.At) < svcCheckTTL && e.Check.Err == "" &&
				e.Check.ForInst == s.Installed && e.Check.ForRef == forRef && (!e.Check.Moving || e.Check.ForID == s.C.ImageID) {
				continue
			}
		}
		res := svcCheckRes{At: now, ForInst: s.Installed, ForID: s.C.ImageID, ForRef: forRef}
		switch {
		case s.Art == svcArtBinary:
			if !relDone {
				releases, relErr = src.OllamaReleases(ctx, a.svcArch())
				relDone = true
			}
			if relErr != nil {
				res.Err = svcErrText(relErr)
				break
			}
			if len(releases) == 0 {
				res.Err = "Von GitHub kam keine lesbare Veröffentlichung von Ollama – nicht sicher prüfbar"
				break
			}
			a.svcPickRelease(s, releases, &res)
		case svcCheckable(s):
			if s.Moving {
				d, err := src.ManifestDigest(ctx, s.Ref)
				if err != nil {
					res.Err = svcErrText(err)
					break
				}
				res.Moving, res.NewDigest = true, d
				// Verglichen wird mit dem Image, das wirklich läuft (nicht mit dem lokalen Namen, der inzwischen auf ein
				// anderes Image zeigen kann).
				if s.C.ImageID == "" {
					res.Err = "Das laufende Image ist nicht eindeutig bestimmbar – nicht sicher prüfbar"
					break
				}
				// Nur der Digest des Repositorys, aus dem das Image stammt; mehrere verschiedene → nicht eindeutig.
				ld, lerr := a.svcOpsOf().LocalDigest(ctx, s.C.ImageID, s.Ref)
				if lerr != nil || ld == "" {
					res.Err = "Der Stand des laufenden Images lässt sich nicht eindeutig bestimmen (lokal gebaut, nicht aus dieser Registry oder mehrere Stände) – nicht sicher prüfbar"
					break
				}
				res.LocalDig = ld
				break
			}
			k := tagKey{s.Ref.Registry, s.Ref.Repo, s.Ref.Tag}
			tr, ok := tagCache[k]
			if !ok {
				tr.tags, tr.complete, tr.err = src.Tags(ctx, s.Ref)
				tagCache[k] = tr
			}
			if tr.err != nil {
				res.Err = svcErrText(tr.err)
				break
			}
			if len(tr.tags) == 0 {
				res.Err = "Die Registry nennt keine Versionen für dieses Image"
				break
			}
			p := svcPickLatest(s.Ref.Tag, tr.tags)
			res.Latest, res.LatestAt, res.Major = p.Latest.Name, p.Latest.Updated, p.Major
			res.SameMajor, res.SameAt = p.SameMajor.Name, p.SameMajor.Updated
			// „Nichts Neueres“ gilt nur, wenn die Liste das auch belegt: vollständig (oder bis über den laufenden Tag
			// hinaus gelesen) und mit Tags derselben Art. Sonst ist der Dienst „nicht sicher prüfbar“, nie „aktuell“.
			if p.Latest.Name == "" {
				switch {
				case !p.Comparable:
					res.Err = "Der laufende Tag ‚" + s.Ref.Tag + "‘ lässt sich nicht mit den Tags der Registry vergleichen – nicht sicher prüfbar"
				case !tr.complete:
					res.Err = "Die Liste der Versionen ist unvollständig (Seitengrenze erreicht) – nicht sicher prüfbar"
				}
			}
		default:
			continue
		}
		if ctx.Err() != nil { // Abbruch (Zeitlimit oder Aufrufer): der gespeicherte Zustand bleibt unverändert
			aborted = true
			break
		}
		done = append(done, svcDone{s.Key, res})
	}
	if ctx.Err() != nil { // auch der Abbruch während der letzten Abfrage zählt
		aborted = true
	}
	if !aborted && len(done) > 0 {
		// Alles oder nichts: gespeichert wird erst, wenn der ganze Lauf durch ist; waren zur Zeit der letzten Prüfung von
		// ctx alle Dienste geprüft, ist der Lauf vollständig und das Speichern richtig – ein Abbruch erst nach dem
		// Prüfen unter der Sperre (unmittelbar vor writeState) zählt nicht mehr als Abbruch.
		if !a.svcStateUpdateCtx(ctx, func(sst *svcState) {
			for _, d := range done {
				res := d.res
				e := a.svcEntryOf(sst, d.key)
				if res.Err != "" {
					// Ein Fehlschlag ersetzt das frühere Ergebnis ganz (kein altes Ziel, kein Schild, keine Befehle) und
					// ändert nichts an FirstSeen.
					e.Check = svcCheckRes{At: res.At, Err: res.Err, ForInst: res.ForInst, ForID: res.ForID, ForRef: res.ForRef}
					continue
				}
				for _, v := range []string{res.Latest, res.SameMajor} {
					if v != "" {
						if _, seen := e.FirstSeen[v]; !seen {
							e.FirstSeen[v] = now
						}
					}
				}
				if res.NewDigest != "" && res.NewDigest != res.LocalDig {
					dk := "digest:" + svcShortDigest(res.NewDigest)
					if _, seen := e.FirstSeen[dk]; !seen {
						e.FirstSeen[dk] = now
					}
				}
				e.Check = res
			}
		}) {
			aborted = true
		}
	}
	if force && !aborted { // der Mindestabstand gilt nur für eine vollständige Prüfung per Knopf
		a.svc.checkAt = now
	}
	if aborted {
		// nicht alle Dienste sind geprüft – ehrlich melden (der Rest bleibt „ungeprüft“ bzw. auf altem Stand)
		return "Die Prüfung wurde abgebrochen – nicht alle Dienste sind geprüft", nil
	}
	return "", nil
}

// svcRefKey: die volle Image-Angabe, auf die sich ein Ergebnis bezieht (Registry, Repository und Tag; Ollama: Programm).
func svcRefKey(s svcService) string {
	if s.Art == svcArtBinary {
		return "programm:ollama"
	}
	return s.Ref.Registry + "/" + s.Ref.Repo + ":" + s.Ref.Tag
}

// svcPickRelease wählt die neueste Version von Ollama nach der installierten.
func (a *updateAgent) svcPickRelease(s svcService, rels []svcRelease, res *svcCheckRes) {
	if s.Installed == "" {
		// Installierte Version unbekannt: nur die neueste Veröffentlichung nennen (der Zustand bleibt „nicht sicher prüfbar“).
		var best svcVer
		for _, r := range rels {
			if v, ok := svcParseVer(r.Version); ok && (res.Latest == "" || svcVerLess(best, v)) {
				res.Latest, res.LatestAt, best = r.Version, r.Published, v
			}
		}
		if res.Latest == "" {
			res.Err = "Von GitHub kam keine lesbare Veröffentlichung von Ollama – nicht sicher prüfbar"
		}
		return
	}
	rv, ok := svcParseVer(s.Installed)
	if !ok {
		res.Err = "Die installierte Version von Ollama ist nicht lesbar"
		return
	}
	var best, bestSame svcVer
	for _, r := range rels {
		v, ok := svcParseVer(r.Version)
		if !ok || !svcVerLess(rv, v) {
			continue
		}
		if res.Latest == "" || svcVerLess(best, v) {
			res.Latest, res.LatestAt, best = r.Version, r.Published, v
		}
		if v.Parts[0] == rv.Parts[0] && (res.SameMajor == "" || svcVerLess(bestSame, v)) {
			res.SameMajor, res.SameAt, bestSame = r.Version, r.Published, v
		}
	}
	if res.Latest != "" {
		res.Major = best.Parts[0] > rv.Parts[0]
	}
}

// ── Stand für die Karte ───────────────────────────────────────────────────

const (
	svcStAktuell    = "aktuell"
	svcStNeu        = "neu"
	svcStHaupt      = "hauptversion"
	svcStMelden     = "nur-melden"
	svcStUngeprueft = "ungeprueft"
	svcStFehler     = "pruefung-fehlgeschlagen"
	svcStGestoppt   = "gestoppt"
)

type svcItemView struct {
	Key         string       `json:"key"`
	Title       string       `json:"title"`
	Art         string       `json:"art"`
	Reason      string       `json:"reason"`
	Image       string       `json:"image"`
	Running     bool         `json:"running"`
	Installed   string       `json:"installed"`
	ProgVersion string       `json:"prog_version"`
	Latest      string       `json:"latest"`
	LatestAt    time.Time    `json:"latest_at"`
	Target      string       `json:"target"` // Version, auf die der Befehl lautet
	Moving      bool         `json:"moving"`
	Major       bool         `json:"major"`
	State       string       `json:"state"`
	CheckedAt   time.Time    `json:"checked_at"`
	CheckErr    string       `json:"check_err"`
	Steps       []svcCmdStep `json:"steps"`     // fertiger Befehl bzw. Schritte (nur bei neuer Version)
	StepsErr    string       `json:"steps_err"` // z. B. „Befehl nicht sicher darstellbar“

	// Aktualisieren durch das PDH (svc_job.go)
	Managed   bool        `json:"managed"`    // das PDH kann diese Art Dienst selbst aktualisieren (Haken möglich)
	CanUpdate bool        `json:"can_update"` // jetzt: neue Version da und alle Voraussetzungen erfüllt (Knopf)
	NoUpdate  string      `json:"no_update"`  // warum nicht (fester Satz)
	Auto      bool        `json:"auto"`       // Haken „beim PDH-Update mit aktualisieren“
	FailedWhy string      `json:"failed_why"` // das aktuelle Ziel ist schon einmal gescheitert
	Last      *svcLastRun `json:"last"`
}

type svcStatusResp struct {
	OK        bool          `json:"ok"`
	Available bool          `json:"available"`
	Cluster   bool          `json:"cluster"`
	Docker    bool          `json:"docker"`
	Reason    string        `json:"reason"`
	Items     []svcItemView `json:"items"`
	Newer     int           `json:"newer"`   // Zahl der Dienste mit neuer Version (für den Hinweis)
	Pending   []string      `json:"pending"` // deren Titel (für den Hinweis in der Statusleiste)
	Total     int           `json:"total"`   // alle erkannten Dienste
	Unsure    int           `json:"unsure"`  // davon nicht (sicher) geprüft: ungeprüft, Prüfung fehlgeschlagen, nur Anzeige
	Err       string        `json:"err"`
	CheckedAt time.Time     `json:"checked_at"`
	Job       *svcJobView   `json:"job"` // laufender oder zuletzt beendeter Auftrag
}

// svcVerRetry: ein Fehlschlag beim Lesen der Image-Version wird so lange gemerkt, bevor der Agent noch einmal fragt.
const svcVerRetry = 10 * time.Minute

// svcCodeServerVersion: die Version des vom PDH angelegten code-server – aus den Labels des laufenden Images, sonst aus
// der package.json im Container. Es wird nichts gestartet oder ausgeführt. "" = unbekannt.
func (a *updateAgent) svcCodeServerVersion(ctx context.Context, ops svcOps, c svcContainer) string {
	return a.svcCachedVersion(ctx, c, "cs:"+svcContainerKey(c), func() (string, error) {
		v, err := ops.ImageVersion(ctx, c.ImageID)
		if err == nil && svcFirstVersion(v) != "" {
			return v, nil
		}
		return ops.CodeServerPackage(ctx, c.Name)
	})
}

// svcCodeServerBuiltVersion: wie oben für selbst gebaute Images – nur die package.json zählt (ein Versions-Label könnte
// von einem ganz anderen Basis-Image stammen).
func (a *updateAgent) svcCodeServerBuiltVersion(ctx context.Context, ops svcOps, c svcContainer) string {
	return a.svcCachedVersion(ctx, c, "pkg:"+svcContainerKey(c), func() (string, error) { return ops.CodeServerPackage(ctx, c.Name) })
}

// svcContainerKey: die package.json gehört zum Container, nicht zum Image (zwei Container desselben Images können
// verschiedene Dateien haben).
func svcContainerKey(c svcContainer) string { return c.Name + "|" + c.ImageID + "|" + c.StartedAt }

// svcCachedVersion: je Container gemerkt; ein Fehlschlag nur svcVerRetry lang, ein Abbruch der Anfrage gar nicht.
func (a *updateAgent) svcCachedVersion(ctx context.Context, c svcContainer, key string, read func() (string, error)) string {
	if c.ImageID == "" {
		return ""
	}
	now := a.now()
	a.svc.verMu.Lock()
	e, ok := a.svc.verCache[key]
	a.svc.verMu.Unlock()
	if ok && (e.V != "" || now.Sub(e.At) < svcVerRetry) {
		return e.V
	}
	out, err := read()
	v := ""
	if err == nil {
		v = svcFirstVersion(out)
	}
	if v == "" && ctx.Err() != nil {
		return ""
	}
	a.svc.verMu.Lock()
	if a.svc.verCache == nil {
		a.svc.verCache = map[string]svcVerEntry{}
	}
	a.svc.verCache[key] = svcVerEntry{V: v, At: now}
	a.svc.verMu.Unlock()
	return v
}

func (a *updateAgent) svcView(s svcService, e *svcEntry) svcItemView {
	image := s.Ref.String()
	if s.Script == svcScriptCodeBuild { // anzeigen, was wirklich läuft – verglichen wird mit dem Basis-Image
		image = s.C.Image + " (selbst gebaut, Basis code-server)"
	}
	v := svcItemView{Key: s.Key, Title: s.Title, Art: s.Art, Reason: s.Reason, Image: image, Running: s.C.Running,
		Installed: s.Installed, ProgVersion: s.ProgVersion, Moving: s.Moving}
	if !s.RefOK {
		v.Image = ""
	}
	if s.Art == svcArtBinary {
		v.Image = "Programm"
	}
	if e == nil {
		e = &svcEntry{FirstSeen: map[string]time.Time{}}
	}
	ck := e.Check
	v.CheckedAt, v.CheckErr = ck.At, ck.Err
	// Ein Ergebnis gilt nur für das, womit verglichen wurde: lief inzwischen eine andere Version bzw. ein anderes
	// Image, ist es veraltet (kein „aktuell“ und keine alte Anleitung).
	stale := !ck.At.IsZero() && (ck.ForInst != s.Installed || ck.ForRef != svcRefKey(s) || (ck.Moving && ck.ForID != s.C.ImageID))
	if stale {
		ck = svcCheckRes{}
		v.CheckedAt, v.CheckErr = time.Time{}, ""
	}
	switch {
	case ck.Moving:
		if ck.NewDigest != "" && ck.LocalDig != "" && ck.NewDigest != ck.LocalDig {
			v.Latest = "neuer Stand von " + s.Ref.Tag
			v.Target = "digest:" + svcShortDigest(ck.NewDigest)
			v.LatestAt = e.FirstSeen[v.Target]
		}
	case ck.Latest != "":
		v.Latest, v.LatestAt, v.Major = ck.Latest, ck.LatestAt, ck.Major
		if v.LatestAt.IsZero() {
			v.LatestAt = e.FirstSeen[ck.Latest]
		}
		v.Target = ck.Latest
	}
	switch {
	case v.Target != "" && v.Major:
		v.State = svcStHaupt
	case v.Target != "":
		v.State = svcStNeu
	case ck.At.IsZero():
		v.State = svcStUngeprueft
		if s.Art == svcArtReportOn && !svcCheckable(s) {
			v.State = svcStMelden
		}
	case ck.Err != "":
		v.State = svcStFehler
	case s.Art == svcArtReportOn && !svcCheckable(s):
		v.State = svcStMelden
	case !s.C.Running && !s.C.Restarting:
		v.State = svcStGestoppt
	default:
		v.State = svcStAktuell
	}
	if s.Art == svcArtBinary && s.Installed == "" && v.Target != "" {
		v.State = svcStMelden // neueste Version und Befehl stehen da; „aktuell“ oder „Update verfügbar“ sagt die Karte nicht
	}
	if v.Target != "" {
		v.Steps, v.StepsErr = a.svcSteps(s, v.Target)
		v.FailedWhy = e.Failed[v.Target]
	}
	v.Managed, v.CanUpdate, v.NoUpdate = a.svcCanUpdate(s, v)
	v.Auto, v.Last = e.Auto, e.Last
	return v
}

// svcAvailable: im Docker-Betrieb gibt es keine Meldung (wie cloudflared); im Verbund gilt sie für diesen Server.
func (a *updateAgent) svcAvailable(ctx context.Context) (ok bool, reason string, cluster bool) {
	if a.mode != "systemd" {
		return false, dockerNotAvailMsg, false
	}
	if _, cl, err := a.haCluster(ctx); err == nil && cl {
		cluster = true
	}
	return true, "", cluster
}

// svcBuildStatus baut den Stand. Bei veralteter Prüfung stößt er im Hintergrund eine Abfrage an.
func (a *updateAgent) svcBuildStatus(ctx context.Context, short bool) svcStatusResp {
	st := a.svcSnapshot()
	r := svcStatusResp{OK: true, Items: []svcItemView{}, Pending: []string{}}
	if a.mode != "systemd" {
		r.Docker, r.Reason = true, dockerNotAvailMsg
		return r
	}
	ok, reason, cluster := a.svcAvailable(ctx)
	r.Available, r.Reason, r.Cluster = ok, reason, cluster
	svcs, err := a.svcDetect(ctx, false)
	if err != nil {
		r.Err = "Docker lässt sich nicht abfragen: " + svcErrText(err)
		return r
	}
	var newest time.Time
	due := false
	for _, s := range svcs {
		e := st.Services[s.Key]
		v := a.svcView(s, e)
		if v.State == svcStNeu || v.State == svcStHaupt { // jedes erkannte Update zählt – auch bei „nur Anzeige“
			r.Newer++
			r.Pending = append(r.Pending, s.Title)
		}
		r.Total++
		if v.State == svcStUngeprueft || v.State == svcStFehler || v.State == svcStMelden {
			r.Unsure++ // nicht (sicher) geprüft: zählt nie als „aktuell“
		}
		if v.CheckedAt.After(newest) {
			newest = v.CheckedAt
		}
		// Fällig je Dienst (nicht nach dem jüngsten Zeitpunkt aller): ein frisch geprüfter Dienst hält neue oder
		// überfällige nicht zurück.
		if svcCheckable(s) && (v.CheckedAt.IsZero() || a.now().Sub(v.CheckedAt) > svcCheckTTL) {
			due = true
		}
		if !short {
			r.Items = append(r.Items, v)
		}
	}
	r.CheckedAt = newest
	r.Job = a.svcJobViewNow()
	if due && a.svc.bgChecking.CompareAndSwap(false, true) {
		go func() {
			defer a.svc.bgChecking.Store(false)
			cctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			if _, err := a.svcCheck(cctx, false); err != nil {
				a.svcLogOnce("Abfrage fehlgeschlagen: " + svcErrText(err))
			}
		}()
	}
	return r
}

// svcLogOnce: höchstens eine Zeile je Tag und Text (ohne Internet kein Protokoll-Lärm).
func (a *updateAgent) svcLogOnce(msg string) {
	day := a.now().Format("2006-01-02")
	a.svc.mu.Lock()
	same := a.svc.logDay == day+msg
	a.svc.logDay = day + msg
	a.svc.mu.Unlock()
	if !same {
		log.Printf("zusatzdienste: %s", msg)
	}
}
