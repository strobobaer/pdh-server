package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/integrations/cloudflare"
)

// Kennwort-Tresor, Etappe 3b: Zugang von außen über den Cloudflare-Tunnel (Entwurf 2026-12-29-kennwort-tresor-design.md,
// Abschnitt 4). Diese Datei: gespeicherter Stand, Voraussetzungen, was bei Cloudflare als eigen gilt. Öffnen, Schließen und der
// Lauf stehen in vault_cf_run.go, die Prüfung von außen in vault_cf_outside.go.
//
// Grundsätze:
//   - Ab Werk aus. Geöffnet wird nur von Hand; alles, was von selbst läuft, schließt nur.
//   - Der Eingang am Server gehört dem Update-Agenten (cmd/update-agent/vault_tunnel.go) und ist auf 127.0.0.1 beschränkt. /admin
//     und /api/public sind dort gesperrt; „offen“ heißt es erst, wenn das auch von außen gemessen ist.
//   - Beim Schließen zuerst der Eingang am Server, dann Ziel im Tunnel, DNS-Name, Sperrregel; erst danach gilt „zu“.
//   - Der Zugang gilt für einen Server und eine Amtszeit. Nach einem Rollentausch bleibt er zu; der Rollentausch wartet nicht.
//   - Bei Cloudflare wird nur geändert und gelöscht, was belegt vom PDH stammt. Unklares wird gemeldet.

const (
	vaultSetCF = "vault.cf"

	vaultCFComment = "PDH: Tresor"  // Vermerk am DNS-Eintrag
	vaultCFRule    = "PDH: Tresor " // Beschreibung der Sperrregel, dahinter der Name

	vaultCFOpening = "oeffnet"
	vaultCFOpen    = "offen"
	vaultCFClosing = "schliesst"

	vaultPortFrom = 8222 // Dienst 8222–8299, Eingang für den Tunnel 8300–8399 (cmd/update-agent)
	vaultPortTo   = 8399

	vaultCFStale     = 30 * time.Minute // so alt darf der Stand der Personen beim Öffnen sein
	vaultCFFailAlarm = 30               // Fehlanmeldungen in einer Stunde
	vaultCFOldAfter  = 7 * 24 * time.Hour
)

// vaultCF: app_settings vault.cf. Keine Geheimnisse.
type vaultCF struct {
	Phase   string `json:"phase,omitempty"` // "" = zu
	Host    string `json:"host,omitempty"`
	Zone    string `json:"zone,omitempty"`
	Account string `json:"account,omitempty"`
	Tunnel  string `json:"tunnel,omitempty"`
	Port    int    `json:"port,omitempty"` // Eingang am Server
	// Was das PDH bei Cloudflare angelegt hat (oder gerade anlegt)
	Ingress bool `json:"ingress,omitempty"`
	DNS     bool `json:"dns,omitempty"`
	Rule    bool `json:"rule,omitempty"`

	Binding string    `json:"binding,omitempty"` // „Server:Amtszeit“, im Verbund
	By      string    `json:"by,omitempty"`
	At      time.Time `json:"at,omitzero"`
	Why     string    `json:"why,omitempty"` // warum geschlossen wird

	CloseErr  string `json:"close_err,omitempty"`  // was beim Schließen noch offen ist
	CloseTold bool   `json:"close_told,omitempty"` // … und schon gemeldet wurde

	Step     string    `json:"step,omitempty"`      // woran gerade gearbeitet wird
	RuleNote string    `json:"rule_note,omitempty"` // warum die Sperrregel fehlt
	CheckAt  time.Time `json:"check_at,omitzero"`   // letzte Prüfung von außen
	CheckErr string    `json:"check_err,omitempty"`
	CheckBad int       `json:"check_bad,omitempty"` // so oft hintereinander nicht gelungen
	BadSince time.Time `json:"bad_since,omitzero"`  // … und seit wann

	Err       string    `json:"err,omitempty"` // letzter Fehler beim Öffnen oder Schließen
	ClosedAt  time.Time `json:"closed_at,omitzero"`
	ClosedWhy string    `json:"closed_why,omitempty"` // leer = von Hand

	Swept   string   `json:"swept,omitempty"`   // „Server:Amtszeit“, für die bei Cloudflare nachgesehen ist
	Rest    []string `json:"rest,omitempty"`    // Namen mit unklaren Resten
	Foreign []string `json:"foreign,omitempty"` // fremde Tunnel-Ziele, die am Eingang vorbei zum Tresor führen
	Left    *vaultCF `json:"left,omitempty"`    // Zugang, dessen Sperrregel noch bei Cloudflare steht; sie sperrt nur
}

func (c vaultCF) Active() bool { return c.Phase != "" }
func (c vaultCF) Open() bool   { return c.Phase == vaultCFOpen }

// Busy: Es wird gerade geöffnet oder geschlossen.
func (c vaultCF) Busy() bool { return c.Phase == vaultCFOpening || c.Phase == vaultCFClosing }

// Stuck: Das Schließen kommt nicht voran.
func (c vaultCF) Stuck() bool { return c.Phase == vaultCFClosing && c.CloseErr != "" }

func (c vaultCF) URL() string { return "https://" + c.Host }

func (c vaultCF) AtText() string     { return vaultTime(c.At) }
func (c vaultCF) CheckText() string  { return vaultTime(c.CheckAt) }
func (c vaultCF) ClosedText() string { return vaultTime(c.ClosedAt) }
func (c vaultCF) RestText() string   { return strings.Join(c.Rest, ", ") }
func (c vaultCF) ForeignText() string {
	return strings.Join(c.Foreign, ", ")
}

// vaultCFLoadE liest den Stand; ein Lesefehler gilt nie als „zu“.
func (h *Handler) vaultCFLoadE(ctx context.Context) (c vaultCF, err error) {
	if h.vaultCFStore != nil {
		return h.vaultCFStore(nil)
	}
	if h.db == nil {
		return c, nil
	}
	var raw string
	err = h.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, vaultSetCF).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && raw == "" {
		return c, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &c)
	}
	return c, err
}

func (h *Handler) vaultCFLoad(ctx context.Context) vaultCF {
	c, _ := h.vaultCFLoadE(ctx)
	return c
}

// vaultCFSave speichert mit eigener Frist: auch dann noch, wenn die für Cloudflare um ist.
func (h *Handler) vaultCFSave(ctx context.Context, c vaultCF) error {
	if h.vaultCFStore != nil {
		_, err := h.vaultCFStore(&c)
		return err
	}
	if h.db == nil || h.Mirror().On {
		return errors.New("Hier lässt sich nichts speichern")
	}
	sctx, cancel := sshSaveCtx(ctx)
	defer cancel()
	b, _ := json.Marshal(c)
	if err := h.setAppSetting(sctx, vaultSetCF, string(b)); err != nil {
		componentLog("tresor").Error().Err(err).Msg("stand des zugangs von außen speichern")
		return errVaultSave
	}
	return nil
}

// ── Was gehört dem Tresor? ────────────────────────────────────────────────

var vaultCFServiceRe = regexp.MustCompile(`^http://127\.0\.0\.1:83\d\d$`)

// vaultCFService: So schreibt das PDH das Ziel des Tresors – nur auf den Eingang für den Tunnel (8300–8399).
func vaultCFService(service string) bool { return vaultCFServiceRe.MatchString(service) }

// vaultPorts: worauf der Tresor an diesem Server lauscht – sein Dienst und, wenn offen, der Eingang für den Tunnel.
func (st vaultStatus) vaultPorts() (out []int) {
	for _, p := range []int{st.Port, st.Tunnel} {
		if p > 0 {
			out = append(out, p)
		}
	}
	return out
}

// vaultPortService: Führt ein Ziel zu einem dieser Anschlüsse an diesem Server?
func vaultPortService(service string, ports []int) bool {
	u, err := url.Parse(strings.ToLower(strings.TrimSpace(service)))
	if err != nil {
		return false
	}
	p, err := strconv.Atoi(u.Port())
	if err != nil || !slices.Contains(ports, p) {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) || u.Hostname() == "localhost" || strings.HasSuffix(u.Hostname(), ".localhost")
}

func (c vaultCF) service() string { return fmt.Sprintf("http://127.0.0.1:%d", c.Port) }

// ownIngress: Ist der Anschluss gemerkt, zählt nur genau dieser.
func (c vaultCF) ownIngress(x cloudflare.Ingress) bool {
	return cfSameHost(x.Hostname, c.Host) && x.Path == "" && vaultCFService(x.Service) && (c.Port == 0 || x.Service == c.service())
}

func (c vaultCF) ownRecord(r cloudflare.Record) bool {
	return r.Type == "CNAME" && cfSameHost(r.Name, c.Host) && r.Comment == vaultCFComment && cfSameHost(r.Content, c.Tunnel+cfTunnelSuffix)
}

// vaultCFBlockRule: Sperrregel bei Cloudflare. Sie ist die zweite Schranke; die erste ist der Eingang am Server.
func vaultCFBlockRule(host string) cloudflare.CustomRule {
	on := true
	return cloudflare.CustomRule{Description: vaultCFRule + host, Action: "block", Enabled: &on,
		Expression: `http.host eq "` + host + `" and (starts_with(lower(http.request.uri.path), "/admin") or starts_with(lower(http.request.uri.path), "/api/public"))`}
}

func (c vaultCF) ownRule(x cloudflare.CustomRule) bool {
	w := vaultCFBlockRule(c.Host)
	return x.Description == w.Description && x.Action == w.Action && x.Expression == w.Expression
}

// vaultCFGuard: Die allgemeine Pflege der Tunnel-Ziele lässt den Tresor in Ruhe und führt nie an seinem Eingang vorbei zu ihm.
func (h *Handler) vaultCFGuard(ctx context.Context, host, old, action, service string) error {
	if c := h.vaultCFLoad(ctx); c.Active() && (cfSameHost(host, c.Host) || old != "" && cfSameHost(old, c.Host)) {
		return errors.New(tr(ctxLang(ctx), "%s gehört zum Kennwort-Tresor und lässt sich nur dort ändern oder entfernen (Server-Einstellungen › Kennwort-Tresor, „Zugang von außen“).", c.Host))
	}
	if action == "delete" {
		return nil
	}
	rec := h.vaultCFRecord(ctx)
	if !rec.Setup {
		return nil
	}
	ports := []int{}
	if st, err := h.vaultStatusGet(ctx); err == nil {
		ports = st.vaultPorts()
	} else { // nicht bekannt: der ganze Bereich
		for p := vaultPortFrom; p <= vaultPortTo; p++ {
			ports = append(ports, p)
		}
	}
	if vaultPortService(service, ports) || rec.Name != "" && cfSameHost(host, rec.Name) {
		return errors.New(tr(ctxLang(ctx), "Ein Ziel zum Kennwort-Tresor lässt sich hier nicht anlegen. Nutze dort „Zugang von außen“ – nur so bleibt seine Verwaltungsseite gesperrt."))
	}
	return nil
}

// vaultCFPast: Ein Ziel im Tunnel führt unmittelbar zum Dienst, ohne die Sperre des Eingangs.
func vaultCFPast(foreign []string) string {
	return "Im Cloudflare-Tunnel führt ein Ziel an der Sperre vorbei zum Tresor: " + strings.Join(foreign, ", ")
}

// Brief: ein Grund auf der Karte. Das Ziel am Tresor vorbei nennt dort schon der eigene Hinweis, samt Rat.
func (c vaultCF) Brief(why string) string {
	if len(c.Foreign) > 0 && strings.HasPrefix(why, vaultCFPast(nil)) {
		return "ein anderes Ziel im Tunnel, siehe unten"
	}
	return why
}

// vaultCFForeign: solche Ziele, auch die Auffangregel ohne Namen.
func vaultCFForeign(list []cloudflare.Ingress, c vaultCF, ports []int) (out []string) {
	for _, x := range list {
		if vaultPortService(x.Service, ports) && !c.ownIngress(x) {
			out = append(out, firstNonEmpty(x.Hostname, "Auffangregel ohne Namen")+" ("+x.Service+")")
		}
	}
	slices.Sort(out)
	return out
}

// ── Voraussetzungen ───────────────────────────────────────────────────────

// vaultCFPeopleBad: Voraussetzungen bei den Personen, ohne die der Zugang auch später nicht offen bleibt; "" = erfüllt.
func vaultCFPeopleBad(p vaultPeopleState) string {
	switch {
	case p.OKAt.IsZero(): // noch nie gemessen
		return ""
	case len(p.PolMiss) > 0:
		return "Diese Richtlinien wirken im Tresor nicht: " + strings.Join(p.PolMiss, ", ")
	case p.Kept > 0: // wer ausgeschieden ist, zählt nicht als Hauptverwalter und käme von außen weiter hinein
		return "Der letzte Hauptverwalter mit der Rolle „Besitzer“ ist ausgeschieden und noch nicht gesperrt"
	case p.Owners == 0:
		return "Im Tresor gibt es keinen bestätigten Hauptverwalter"
	case p.OwnersOpen > 0:
		return "Nicht jeder Hauptverwalter hat einen zweiten Faktor eingerichtet"
	}
	return ""
}

// vaultCFBlock: was dem Einschalten noch entgegensteht. Fragt nur, was schon bekannt ist, nicht Cloudflare.
func (h *Handler) vaultCFBlock(ctx context.Context, st vaultStatus, node sshHA, c vaultCF, p vaultPeopleState, now time.Time) (out []string) {
	add := func(bad bool, msg string) {
		if bad {
			out = append(out, msg)
		}
	}
	add(h.MaintLocked(), "Während der Wartung lässt sich nichts einschalten.")
	add(node.Cluster && !node.Sure(), "Dieser Server ist im Ausfallschutz-Verbund nicht sicher der aktive.")
	add(node.Sure() && c.Swept != node.Key(), "Nach dem Serverwechsel sieht das PDH bei Cloudflare noch nach. Das dauert etwa eine Minute.")
	add(h.sshGiving(), "Der Server gibt gerade die Rolle ab.")
	add(len(c.Rest) > 0, "Bei Cloudflare steht noch etwas, das sich nicht eindeutig zuordnen lässt: "+c.RestText()+". Bitte dort prüfen und entfernen.")
	add(len(c.Foreign) > 0, "Im Cloudflare-Tunnel steht noch ein anderes Ziel zum Tresor. Bitte zuerst entfernen.")
	if !st.Installed || !st.Running || !st.State.Live || st.State.GateOpen {
		return append(out, "Der Tresor ist noch nicht eingeschaltet (Schritt 5).")
	}
	add(st.State.GateErr != "", "Die letzte Sperrprüfung ist nicht gelungen. Bitte „Jetzt prüfen“ drücken.")
	switch bad := vaultCFPeopleBad(p); {
	case p.OKAt.IsZero() || now.Sub(p.OKAt) > vaultCFStale:
		out = append(out, "Der Abgleich der Personen ist nicht aktuell. Näheres steht unter „Tresor verwalten“.")
	case len(p.Halt) > 0 || p.Err != "":
		out = append(out, "Der Abgleich der Personen ist angehalten oder gestört. Näheres steht unter „Tresor verwalten“.")
	case p.Org == "":
		out = append(out, "Im Tresor ist noch keine Organisation verbunden (Schritt 6).")
	case bad != "":
		out = append(out, bad+".")
	}
	a, err := h.sshAccess(ctx)
	switch name := st.State.Name; {
	case err != nil:
		out = append(out, "Cloudflare ist noch nicht eingerichtet: "+err.Error()+" (Server-Einstellungen › Cloudflare-Tunnel).")
	case a.tunnel == "":
		out = append(out, "Es ist noch kein Tunnel-Token eingetragen (Server-Einstellungen › Cloudflare-Tunnel).")
	case !strings.HasSuffix(name, "."+a.zone):
		out = append(out, fmt.Sprintf("Der Tresor heißt %s, bei Cloudflare ist aber die Domain %s eingetragen.", name, a.zone))
	}
	if err := h.warpGuard(ctx, st.State.Name, ""); err != nil {
		out = append(out, err.Error())
	}
	return out
}

// vaultCFView: der Abschnitt „Zugang von außen“ der Karte.
type vaultCFView struct {
	C            vaultCF
	Can          bool // schalten darf, wer auch Cloudflare verwalten darf
	Block        []string
	NeedPassword bool
	LoginHint    string
	Running      bool // Öffnen oder Schließen läuft gerade in diesem Programm
}

func (h *Handler) vaultCFViewFor(r *http.Request, p vaultPanel) (v vaultCFView) {
	ctx := r.Context()
	c, err := h.vaultCFLoadE(ctx)
	if err != nil {
		v.Block = []string{"Der Stand des Zugangs ist gerade nicht lesbar."}
		return v
	}
	v.C, v.Can, v.Running = c, p.CanAct && h.canCloudflare(r), c.Busy()
	if !v.Can || c.Active() || p.Mirror {
		return v
	}
	v.Block = h.vaultCFBlock(ctx, p.St, h.sshHAState(ctx), c, h.vaultPeopleLoad(ctx), time.Now())
	if u := getUser(r); u != nil && len(v.Block) == 0 {
		v.NeedPassword, v.LoginHint = h.itDelConfirmWay(r, u)
	}
	return v
}

// vaultOutsideOn: Ist der Tresor gerade von außen erreichbar? (für die Seite „Kennwörter“ und das Widget)
func (h *Handler) vaultOutsideOn(ctx context.Context) bool { return h.vaultCFLoad(ctx).Open() }

// ── Nachsehen bei Cloudflare ──────────────────────────────────────────────

// vaultCFScan sucht im eigenen Tunnel nach Zugängen des Tresors. own: Name mit dem DNS-Vermerk des PDH auf diesen Tunnel und
// höchstens einem Ziel, das so aussieht, wie das PDH es schreibt. rest: Namen, bei denen etwas davon nicht eindeutig ist; das
// wird nur gemeldet. foreign: Ziele, die unmittelbar zum Dienst führen (ports), an der Sperre vorbei.
func (h *Handler) vaultCFScan(ctx context.Context, active vaultCF, ports []int) (own []vaultCF, rest, foreign []string, err error) {
	a, zone, recs, cfg, err := h.cfLookAround(ctx)
	if err != nil || a == nil {
		return nil, nil, nil, err
	}
	type seen struct {
		mark, other bool // DNS: unser Eintrag, ein weiterer
		rules, far  int  // Ziele: unsere, andere
	}
	hosts := map[string]*seen{}
	at := func(host string) *seen {
		host = strings.ToLower(strings.TrimSuffix(host, "."))
		if hosts[host] == nil {
			hosts[host] = &seen{}
		}
		return hosts[host]
	}
	for _, r := range recs {
		if r.Type != "A" && r.Type != "AAAA" && r.Type != "CNAME" {
			continue
		}
		if c := (vaultCF{Host: r.Name, Tunnel: a.tunnel}); c.ownRecord(r) {
			at(r.Name).mark = true
		} else {
			at(r.Name).other = true
		}
	}
	for _, x := range cfg.Ingress {
		if x.Hostname == "" {
			continue
		}
		if c := (vaultCF{Host: x.Hostname}); c.ownIngress(x) {
			at(x.Hostname).rules++
			continue
		}
		at(x.Hostname).far++
	}
	for host, s := range hosts {
		switch {
		case active.Active() && cfSameHost(host, active.Host): // gehört zum bekannten Zugang
		case s.mark && !s.other && s.far == 0 && s.rules <= 1:
			own = append(own, vaultCF{Host: host, Zone: zone.Name, Account: a.account, Tunnel: a.tunnel, Ingress: s.rules == 1, DNS: true, Rule: true})
		case s.mark || s.rules > 0:
			rest = append(rest, host)
		}
	}
	slices.SortFunc(own, func(x, y vaultCF) int { return strings.Compare(x.Host, y.Host) })
	slices.Sort(rest)
	if !active.Active() {
		active = vaultCF{}
	}
	return own, rest, vaultCFForeign(cfg.Ingress, active, ports), nil
}
