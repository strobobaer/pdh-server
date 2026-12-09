package main

// Updates der Zusatzdienste: Erkennung („alle und neu dazukommende“), Abfrage neuer Versionen und Stand für die
// Karte. Der Agent listet bei jeder Statusabfrage (Zwischenspeicher svcStatTTL) alle Docker-Container außer denen mit
// eigenem Update und kurzlebigen, dazu Ollama als Programm.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	svcStatTTL    = 5 * time.Second
	svcCheckTTL   = 6 * time.Hour    // je Dienst höchstens so oft bei der Registry fragen
	svcCheckMin   = 60 * time.Second // Knopf „Jetzt prüfen“: Mindestabstand
	svcOllamaName = "ollama"
)

// svcCompose: Lage eines Compose-Dienstes.
type svcCompose struct {
	Files   []string
	Project string
	Service string
	Dir     string
}

type svcService struct {
	Key         string // Containername bzw. „ollama“
	Title       string
	Art         string
	Reason      string // bei „nur melden“ und bei Einschränkungen
	C           svcContainer
	Ref         svcImageRef
	RefOK       bool
	Script      string // grafana | codeserver
	Compose     svcCompose
	Ollama      svcOllama
	Moving      bool
	Installed   string // Anzeige: Tag bzw. Version
	ProgVersion string // vom Programm gemeldet (falls bekannt)
	ComposeLine bool   // image:-Zeile ließ sich eindeutig finden (nur bei festem Tag)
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

// svcHealthURL: Adresse für die Gesundheitsprüfung; "" = keine bekannt.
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
	a.svc.statMu.Lock()
	defer a.svc.statMu.Unlock()
	now := a.now()
	if !fresh && !a.svc.statAt.IsZero() && now.Sub(a.svc.statAt) >= 0 && now.Sub(a.svc.statAt) < svcStatTTL {
		return a.svc.statSvcs, nil
	}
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
			s := svcService{Key: svcOllamaName, Title: "Ollama", Art: svcArtBinary, Ollama: o, Installed: o.Version, ProgVersion: o.Version,
				C: svcContainer{Running: o.Active}}
			if o.Version == "" {
				s.Art, s.Reason = svcArtReportOn, "Die Version von Ollama ist nicht lesbar."
			}
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Title) < strings.ToLower(out[j].Title) })
	a.svc.statSvcs, a.svc.statAt = out, now
	return out, nil
}

const svcReportReason = "Dieser Container wurde nicht vom PDH angelegt (z. B. mit docker run) – das PDH zeigt nur die Version an."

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
		out, err := ops.Exec(ctx, c.Name, "code-server", "--version")
		v := svcFirstVersion(out)
		if err != nil || v == "" {
			s.Art, s.Reason = svcArtReportOn, "Die Version von code-server ist nicht lesbar."
			s.Installed = ""
			return
		}
		s.Ref.Tag, s.Installed, s.ProgVersion, s.Moving = v, v, v, false
		return
	}
	if !s.RefOK {
		s.Reason = "Die Image-Angabe ist nicht auswertbar (Digest oder Variable) – nur Anzeige."
		return
	}
	if s.Ref.Registry == "localhost" || strings.HasPrefix(s.Ref.Registry, "localhost:") || s.Ref.Tag == "local" {
		s.Reason = "Das Image wird lokal gebaut – das PDH kann es nicht aktualisieren."
		return
	}
	if c.Project != "" && c.Service != "" && len(c.ConfigFiles) > 0 {
		ok := svcCleanAbs(c.WorkingDir) || c.WorkingDir == ""
		for _, f := range c.ConfigFiles {
			ok = ok && svcCleanAbs(f)
		}
		if !svcNameRe.MatchString(c.Project) || !svcNameRe.MatchString(c.Service) {
			ok = false
		}
		if !ok {
			s.Reason = "Der Pfad der Compose-Datei ist nicht eindeutig – das PDH aktualisiert diesen Dienst nicht."
			return
		}
		// Nur vertrauenswürdige Projekte: Dateien und Ordner bis „/“ gehören root oder dem Dienstbenutzer, sind
		// für andere nicht beschreibbar und keine Verweise. Sonst nur Anzeige.
		if reason, terr := ops.Trusted(ctx, svcTrustPaths(c)); terr != nil || reason != "" {
			if reason == "" {
				reason = "Die Compose-Dateien lassen sich nicht prüfen – das PDH aktualisiert diesen Dienst nicht."
			}
			s.Reason = reason
			return
		}
		s.Compose = svcCompose{Files: c.ConfigFiles, Project: c.Project, Service: c.Service, Dir: c.WorkingDir}
		if !s.Moving {
			line := false
			for _, f := range c.ConfigFiles {
				if b, err := ops.ReadFile(ctx, f); err == nil && svcImageLineOK(string(b), c.Service, c.Image) {
					line = true
					s.Compose.Files = []string{f}
					s.ComposeLine = true
					break
				}
			}
			if !line {
				s.Reason = "Die image:-Zeile ist in der Compose-Datei nicht eindeutig zu finden (Variable oder mehrfach) – nur Anzeige."
				return
			}
		} else if len(c.ConfigFiles) > 1 {
			s.Compose.Files = c.ConfigFiles
		}
		s.Art = svcArtCompose
		if body := a.svcHealthBody(ctx, ops, *s); body != "" {
			s.ProgVersion = body
		}
		return
	}
	s.Reason = svcReportReason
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

var errSvcJustChecked = errors.New("Gerade erst geprüft")

// svcCheck fragt Registry bzw. GitHub für alle Dienste. force = Knopf (Mindestabstand svcCheckMin), sonst nur,
// was älter als svcCheckTTL ist. Ohne Internet: Fehler im Eintrag, keine Zeile im Protokoll außer einer je Tag.
func (a *updateAgent) svcCheck(ctx context.Context, force bool) (string, error) {
	a.svc.checkMu.Lock()
	defer a.svc.checkMu.Unlock()
	now := a.now()
	if force && !a.svc.checkAt.IsZero() && now.Sub(a.svc.checkAt) >= 0 && now.Sub(a.svc.checkAt) < svcCheckMin {
		return "Gerade erst geprüft", nil
	}
	svcs, err := a.svcDetect(ctx, true)
	if err != nil {
		return "", err
	}
	a.svc.checkAt = now
	_, st := a.svcSnapshot()
	src := a.svcSrcOf()
	var releases []svcRelease
	relDone, relErr := false, error(nil)
	type tagKey struct{ reg, repo string }
	tagCache := map[tagKey][]svcTag{}
	tagErr := map[tagKey]error{}
	for _, s := range svcs {
		if ctx.Err() != nil {
			break
		}
		if !force {
			if e := st.Services[s.Key]; e != nil && !e.Check.At.IsZero() && now.Sub(e.Check.At) < svcCheckTTL && e.Check.Err == "" {
				continue
			}
		}
		res := svcCheckRes{At: now}
		switch {
		case s.Art == svcArtBinary:
			if !relDone {
				releases, relErr = src.OllamaReleases(ctx, a.svcArch())
				relDone = true
			}
			if relErr != nil {
				res.Err = relErr.Error()
				break
			}
			a.svcPickRelease(s, releases, &res)
		case s.RefOK && !(s.Art == svcArtReportOn && s.Reason != svcReportReason && s.Reason != ""):
			if s.Moving {
				d, err := src.ManifestDigest(ctx, s.Ref)
				if err != nil {
					res.Err = err.Error()
					break
				}
				res.Moving, res.NewDigest = true, d
				if ld, err := a.svcOpsOf().LocalDigest(ctx, s.Ref.String()); err == nil {
					res.LocalDig = ld
				}
				break
			}
			k := tagKey{s.Ref.Registry, s.Ref.Repo}
			tags, ok := tagCache[k]
			if !ok && tagErr[k] == nil {
				tags, err = src.Tags(ctx, s.Ref)
				if err != nil {
					tagErr[k] = err
				} else {
					tagCache[k] = tags
				}
			}
			if e := tagErr[k]; e != nil {
				res.Err = e.Error()
				break
			}
			p := svcPickLatest(s.Ref.Tag, tags)
			res.Latest, res.LatestAt, res.Major = p.Latest.Name, p.Latest.Updated, p.Major
			res.SameMajor, res.SameAt = p.SameMajor.Name, p.SameMajor.Updated
		default:
			continue
		}
		key, res := s.Key, res
		a.svcStateUpdate(func(sst *svcState) {
			e := a.svcEntryOf(sst, key)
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
			if res.Err != "" { // eine Fehlmeldung ersetzt das letzte gute Ergebnis nicht
				e.Check.At, e.Check.Err = res.At, res.Err
				return
			}
			e.Check = res
		})
	}
	return "", nil
}

// svcPickRelease wählt die neueste Version von Ollama nach der installierten.
func (a *updateAgent) svcPickRelease(s svcService, rels []svcRelease, res *svcCheckRes) {
	rv, ok := svcParseVer(s.Installed)
	if !ok {
		return
	}
	var best, bestSame svcVer
	for _, r := range rels {
		v, ok := svcParseVer(r.Version)
		if !ok || r.URL == "" || r.SHA256 == "" || !svcVerLess(rv, v) {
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
	svcStAktuell     = "aktuell"
	svcStNeu         = "neu"
	svcStHaupt       = "hauptversion"
	svcStGescheitert = "gescheitert"
	svcStMelden      = "nur-melden"
	svcStUngeprueft  = "ungeprueft"
	svcStLaeuft      = "laeuft"
	svcStGestoppt    = "gestoppt"
	svcStGestoert    = "gestoert"
)

type svcFailedView struct {
	Version string    `json:"version"`
	Reason  string    `json:"reason"`
	At      time.Time `json:"at"`
}

type svcItemView struct {
	Key         string         `json:"key"`
	Title       string         `json:"title"`
	Art         string         `json:"art"`
	Reason      string         `json:"reason"`
	Image       string         `json:"image"`
	Running     bool           `json:"running"`
	Installed   string         `json:"installed"`
	ProgVersion string         `json:"prog_version"`
	Latest      string         `json:"latest"`
	LatestAt    time.Time      `json:"latest_at"`
	Target      string         `json:"target"`      // Version, die der Knopf einspielt
	AutoTarget  string         `json:"auto_target"` // Version, die die Automatik nimmt
	Moving      bool           `json:"moving"`
	Major       bool           `json:"major"`
	State       string         `json:"state"`
	Auto        bool           `json:"auto"`
	AutoAt      time.Time      `json:"auto_at"` // frühestens ab
	Waiting     bool           `json:"waiting"` // Karenz läuft noch
	Failed      *svcFailedView `json:"failed"`
	Previous    string         `json:"previous"`
	CheckedAt   time.Time      `json:"checked_at"`
	CheckErr    string         `json:"check_err"`
	LastRun     *svcLastRun    `json:"last_run"`
}

type svcJobView struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Service   string    `json:"service"`
	Title     string    `json:"title"`
	Step      string    `json:"step"`
	StepText  string    `json:"step_text"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	StartedAt time.Time `json:"started_at"`
}

type svcStatusResp struct {
	OK        bool          `json:"ok"`
	Available bool          `json:"available"`
	Cluster   bool          `json:"cluster"`
	Docker    bool          `json:"docker"`
	Reason    string        `json:"reason"`
	Items     []svcItemView `json:"items"`
	Job       *svcJobView   `json:"job"`
	LastRun   *svcLastRun   `json:"last_run"`
	Broken    []string      `json:"broken"` // Titel der Dienste, die nach einem Update gestört sind
	Newer     int           `json:"newer"`  // Zahl der Dienste mit neuer Version (für das Schild)
	Err       string        `json:"err"`
	CheckedAt time.Time     `json:"checked_at"`
}

// svcAutoOn: Schalter „automatisch“ (Vorgabe: an für vom PDH installierte Dienste).
func svcAutoOn(e *svcEntry, art string) bool {
	if e != nil && e.AutoSet {
		return e.Auto
	}
	return art == svcArtScript
}

// svcReleased: Erscheinungsdatum der Version, sonst der Zeitpunkt des ersten Sehens.
func svcReleased(e *svcEntry, version string, published time.Time) time.Time {
	if !published.IsZero() && published.Year() > 2000 {
		return published
	}
	if e != nil {
		return e.FirstSeen[version]
	}
	return time.Time{}
}

func (a *updateAgent) svcView(s svcService, e *svcEntry, job svcJob) svcItemView {
	v := svcItemView{Key: s.Key, Title: s.Title, Art: s.Art, Reason: s.Reason, Image: s.Ref.String(), Running: s.C.Running,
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
	v.Auto = svcAutoOn(e, s.Art)
	v.LastRun = e.LastRun
	if e.Previous != nil && s.Art != svcArtReportOn && e.Previous.To == s.Installed && e.Previous.Backup != "" {
		v.Previous = e.Previous.Version
	}
	failedOf := func(ver string) *svcFailedView {
		for _, f := range e.Failed {
			if f.Version == ver {
				return &svcFailedView{Version: f.Version, Reason: f.Reason, At: f.At}
			}
		}
		return nil
	}
	now := a.now()
	switch {
	case ck.Moving:
		if ck.NewDigest != "" && ck.LocalDig != "" && ck.NewDigest != ck.LocalDig {
			v.Latest = "neuer Stand von " + s.Ref.Tag
			v.Target = "digest:" + svcShortDigest(ck.NewDigest)
			v.AutoTarget = v.Target
			v.LatestAt = e.FirstSeen[v.Target]
			v.Failed = failedOf(v.Target)
		}
	case ck.Latest != "":
		v.Latest, v.LatestAt, v.Major = ck.Latest, ck.LatestAt, ck.Major
		if v.LatestAt.IsZero() {
			v.LatestAt = e.FirstSeen[ck.Latest]
		}
		v.Target = ck.Latest
		v.Failed = failedOf(v.Target)
		if ck.SameMajor != "" && failedOf(ck.SameMajor) == nil {
			v.AutoTarget = ck.SameMajor
		}
	}
	if v.AutoTarget != "" {
		rel := e.FirstSeen[v.AutoTarget]
		if v.AutoTarget == ck.SameMajor {
			rel = svcReleased(e, ck.SameMajor, ck.SameAt)
		}
		v.AutoAt = rel.Add(svcKarenz)
		v.Waiting = !svcAutoOK(rel, now)
	}
	switch {
	case job.open() && job.Service == s.Key:
		v.State = svcStLaeuft
	case s.Art == svcArtReportOn && v.Target == "":
		v.State = svcStMelden
	case !s.C.Running && s.Art != svcArtBinary && !s.C.Restarting:
		v.State = svcStGestoppt
	case s.Art == svcArtBinary && !s.C.Running:
		v.State = svcStGestoppt
	case v.Target != "" && v.Failed != nil:
		v.State = svcStGescheitert
	case v.Target != "" && v.Major && v.AutoTarget == "":
		v.State = svcStHaupt
	case v.Target != "":
		v.State = svcStNeu
	case ck.At.IsZero():
		v.State = svcStUngeprueft
	case s.Art == svcArtReportOn:
		v.State = svcStMelden
	default:
		v.State = svcStAktuell
	}
	if lr := e.LastRun; lr != nil && (lr.Outcome == svcOutBroken || lr.Outcome == svcOutUnclear) && v.State != svcStLaeuft {
		if !s.C.Running {
			v.State = svcStGestoert
		}
	}
	return v
}

func svcJobViewOf(j svcJob, title string) *svcJobView {
	if !j.open() {
		return nil
	}
	return &svcJobView{ID: j.ID, Kind: j.Kind, Service: j.Service, Title: title, Step: j.Step, StepText: svcStepTexts[j.Step],
		From: j.From, To: j.To, StartedAt: j.StartedAt}
}

// svcAvailable: Docker-Betrieb und Verbund sind ausgeschlossen (wie cloudflared).
func (a *updateAgent) svcAvailable(ctx context.Context) (ok bool, reason string, cluster bool) {
	if a.mode != "systemd" {
		return false, dockerNotAvailMsg, false
	}
	_, cl, err := a.haCluster(ctx)
	switch {
	case err != nil:
		return false, "pdh-ha antwortet nicht – bitte später erneut", false
	case cl:
		return false, "Im Verbund kommt das Update der Zusatzdienste mit einer späteren Version.", true
	}
	return true, "", false
}

// svcBuildStatus baut den Stand. Ohne Auftrag und bei veralteter Prüfung stößt er im Hintergrund eine Abfrage an.
func (a *updateAgent) svcBuildStatus(ctx context.Context, short bool) svcStatusResp {
	j, st := a.svcSnapshot()
	r := svcStatusResp{OK: true, Items: []svcItemView{}, Broken: []string{}}
	if a.mode != "systemd" {
		r.Docker, r.Reason = true, dockerNotAvailMsg
		return r
	}
	ok, reason, cluster := a.svcAvailable(ctx)
	r.Available, r.Reason, r.Cluster = ok, reason, cluster
	svcs, err := a.svcDetect(ctx, j.open())
	if err != nil {
		r.Err = "Docker lässt sich nicht abfragen: " + svcErrText(err)
		if j.open() {
			r.Job = svcJobViewOf(j, j.Service)
		}
		return r
	}
	var newest time.Time
	due := false
	for _, s := range svcs {
		e := st.Services[s.Key]
		v := a.svcView(s, e, j)
		if v.State == svcStGestoert {
			r.Broken = append(r.Broken, s.Title)
		}
		if (v.State == svcStNeu || v.State == svcStHaupt) && s.Art != svcArtReportOn {
			r.Newer++
		}
		if v.CheckedAt.After(newest) {
			newest = v.CheckedAt
		}
		// Fällig je Dienst (nicht nach dem jüngsten Zeitpunkt aller): ein frisch geprüfter Dienst hält neue oder
		// überfällige nicht zurück.
		if checkable := s.Art == svcArtBinary || (s.RefOK && !(s.Art == svcArtReportOn && s.Reason != svcReportReason && s.Reason != "")); checkable &&
			(v.CheckedAt.IsZero() || a.now().Sub(v.CheckedAt) > svcCheckTTL) {
			due = true
		}
		if j.open() && j.Service == s.Key {
			r.Job = svcJobViewOf(j, s.Title)
		}
		if !short {
			r.Items = append(r.Items, v)
		}
	}
	if j.open() && r.Job == nil {
		r.Job = svcJobViewOf(j, j.Service)
	}
	r.CheckedAt = newest
	if !j.open() {
		var last *svcLastRun
		for _, e := range st.Services {
			if e.LastRun != nil && (last == nil || e.LastRun.At.After(last.At)) {
				last = e.LastRun
			}
		}
		r.LastRun = last
		if ok && due && a.svc.bgChecking.CompareAndSwap(false, true) {
			go func() {
				defer a.svc.bgChecking.Store(false)
				cctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
				defer cancel()
				if _, err := a.svcCheck(cctx, false); err != nil {
					a.svcLogOnce("Abfrage fehlgeschlagen: " + err.Error())
				}
			}()
		}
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

func svcTitleOf(svcs []svcService, key string) string {
	for _, s := range svcs {
		if s.Key == key {
			return s.Title
		}
	}
	return key
}

var _ = fmt.Sprintf
