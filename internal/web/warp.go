package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/integrations/cloudflare"
)

// Geräte über Cloudflare (Cloudflare One, früher WARP), Etappe 1: Handys und PCs mit der Cloudflare-App erreichen das PDH unter
// einem eigenen internen Namen über den vorhandenen Tunnel. Entwurf 2026-12-30-cloudflare-warp-design.md, Plan
// 2026-12-30-cloudflare-warp-etappe1.md. Diese Datei: gespeicherter Stand, Personen, was bei Cloudflare als eigen gilt. Eingang
// im PDH: warp_gate.go. Ein- und Ausschalten und der Lauf: warp_run.go. Probe von außen: warp_outside.go. Prüfliste: warp_checks.go.
//
// Grundsätze:
//   - Ab Werk aus. Eingeschaltet wird nur von Hand; was von selbst läuft, schließt oder verengt nur.
//   - Zwei Tore: die Zugriffsregel bei Cloudflare (Person und Gerät) und der Eingang im PDH (signierter Nachweis und Personenliste).
//   - Einschalten: Regel und Anwendung, DNS-Name, Probe von außen, erst dann Ziel im Tunnel, zweite Probe, zuletzt der Eingang.
//     Ausschalten: zuerst der Eingang, dann bei Cloudflare.
//   - Bei Cloudflare wird nur geändert und gelöscht, was belegt vom PDH stammt. Unklares wird nur gemeldet.
//   - Der Stand gilt für beide Server im Verbund; ein Rollentausch wartet nie auf Cloudflare.

const (
	permWarp    = "system.warp"
	warpSetting = "warp.access"
	warpSeats   = "warp.seats" // Plätze laut Vertrag
	warpSeatDef = 50           // kostenloser Umfang

	warpNamePrefix = "PDH: WARP "          // Anwendung und Regel, dahinter Name und Marke
	warpMarkPrefix = "PDH: WARP · "        // Geräteprüfung und DNS-Vermerk, dahinter die Marke
	warpTermPrefix = "PDH: WARP-Terminal " // dasselbe für den Zugang der Terminals
	warpTermMark   = "PDH: WARP-Terminal · "

	warpOpening = "oeffnet"
	warpOpen    = "offen"
	warpClosing = "schliesst"

	warpRuleMax  = 15 * time.Minute // so lange gilt die zuletzt gelesene Zugriffsregel; bis dahin wird jede Minute wiederholt
	warpProbeMax = 3                // so viele misslungene Proben von außen in Folge
)

// warpState: app_settings warp.access bzw. warp.terminals. Keine Geheimnisse.
type warpState struct {
	Kind    string   `json:"kind,omitempty"`  // warpKindTerm = Terminals (warp_lane.go)
	Rev     int64    `json:"rev,omitempty"`   // zählt jedes Speichern; warpSave ersetzt nur den Stand, der gelesen wurde
	Phase   string   `json:"phase,omitempty"` // "" = aus
	Host    string   `json:"host,omitempty"`  // bleibt nach dem Ausschalten reserviert
	Names   []string `json:"names,omitempty"` // frühere Namen, ebenfalls reserviert (bis „Namen freigeben“)
	Zone    string   `json:"zone,omitempty"`
	Account string   `json:"account,omitempty"`
	Tunnel  string   `json:"tunnel,omitempty"`
	Team    string   `json:"team,omitempty"`
	Mark    string   `json:"mark,omitempty"` // zufällig, steht vor dem ersten Schreiben bei Cloudflare fest

	AppID     string `json:"app_id,omitempty"`
	AUD       string `json:"aud,omitempty"`
	PolicyID  string `json:"policy_id,omitempty"`
	PostureID string `json:"posture_id,omitempty"`
	// Was das PDH angelegt hat oder gerade anlegt
	App     bool `json:"app,omitempty"`
	Policy  bool `json:"policy,omitempty"`
	Posture bool `json:"posture,omitempty"` // false: eine vorhandene Geräteprüfung wird mitbenutzt
	DNS     bool `json:"dns,omitempty"`
	Ingress bool `json:"ingress,omitempty"`

	Emails []string `json:"emails,omitempty"` // so zuletzt in die Regel geschrieben; bei Terminals die Kennungen ihrer Dienst-Token
	// Nur Terminals: Dienst-Token, die nach dem Schreiben in der Regel nachgelesen und danach von außen geprobt sind. Nur sie lässt der
	// Eingang herein. Von selbst wird die Liste nur kürzer.
	Proven []string `json:"proven,omitempty"`

	Binding string    `json:"binding,omitempty"` // „Server:Amtszeit“ des Einschaltens, im Verbund
	By      string    `json:"by,omitempty"`
	At      time.Time `json:"at,omitzero"`
	Step    string    `json:"step,omitempty"`
	Why     string    `json:"why,omitempty"` // warum geschlossen wird

	CloseErr  string `json:"close_err,omitempty"`
	CloseTold bool   `json:"close_told,omitempty"`

	RuleAt   time.Time `json:"rule_at,omitzero"` // zuletzt gelesen und in Ordnung
	RuleTry  time.Time `json:"rule_try,omitzero"`
	RuleErr  string    `json:"rule_err,omitempty"`  // zuletzt nicht lesbar
	RuleNote string    `json:"rule_note,omitempty"` // Personenliste bei Cloudflare weicht ab
	RuleTold bool      `json:"rule_told,omitempty"`

	CheckAt  time.Time `json:"check_at,omitzero"` // Probe von außen
	CheckErr string    `json:"check_err,omitempty"`
	CheckBad int       `json:"check_bad,omitempty"`

	Err       string    `json:"err,omitempty"`
	ClosedAt  time.Time `json:"closed_at,omitzero"`
	ClosedWhy string    `json:"closed_why,omitempty"` // leer = von Hand

	Rest   []string  `json:"rest,omitempty"` // unklare Reste bei Cloudflare
	RestAt time.Time `json:"rest_at,omitzero"`

	List   []warpCheck `json:"list,omitempty"` // Prüfliste
	ListAt time.Time   `json:"list_at,omitzero"`
	Seats  int         `json:"seats,omitempty"`     // belegte Plätze, -1 = nicht lesbar
	SeatAt bool        `json:"seat_told,omitempty"` // knappe Plätze sind gemeldet

	OldAUD []string `json:"old_aud,omitempty"` // Kennungen früherer eigener Anwendungen
	// Anwendung, Regel und Geräteprüfung ausgeschalteter Zugänge. Sie bleiben als Schutz vor den reservierten Namen stehen, bis
	// jemand „Namen freigeben“ drückt; Wiedereinschalten benutzt sie weiter.
	// Ein Eintrag ohne Marke nennt nur einen früheren Ort (Tunnel und Domain), an dem beim Freigeben auch nachzusehen ist.
	Kept []warpState `json:"kept,omitempty"`
	Cut  bool        `json:"cut,omitempty"` // nur in Kept: Das Freigeben hat bei Cloudflare schon begonnen
}

func (c warpState) Active() bool { return c.Phase != "" }
func (c warpState) Open() bool   { return c.Phase == warpOpen }
func (c warpState) Busy() bool   { return c.Phase == warpOpening || c.Phase == warpClosing }
func (c warpState) URL() string  { return "https://" + c.Host }

// Resting: Der Eingang ruht, weil sich der Schutz bei Cloudflare mehrmals nicht prüfen ließ. Er geht erst nach einer gelungenen
// Prüfung wieder auf; ein kurzer Aussetzer schließt noch nicht.
func (c warpState) Resting(now time.Time) bool {
	return c.Open() && (now.Sub(c.RuleAt) >= warpRuleMax || c.RuleAt.Sub(now) > 5*time.Minute || c.CheckBad >= warpProbeMax)
}

// reserved: alle Namen, unter denen das PDH nie ohne geprüften Nachweis antwortet, auch nach dem Ausschalten.
func (c warpState) reserved() []string {
	var out []string
	for _, n := range append([]string{c.Host}, c.Names...) {
		if n = strings.ToLower(n); n != "" && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// keep: was nach dem Ausschalten als Schutz des Namens stehen bleibt.
func (c warpState) keep() []warpState {
	out := slices.Clone(c.Kept)
	if c.App || c.Policy || c.Posture {
		out = append(out, warpState{Kind: c.Kind, Host: c.Host, Zone: c.Zone, Account: c.Account, Tunnel: c.Tunnel, Mark: c.Mark, AppID: c.AppID, AUD: c.AUD,
			PolicyID: c.PolicyID, PostureID: c.PostureID, App: c.App, Policy: c.Policy, Posture: c.Posture})
	}
	return out
}

// place: nur der Ort eines früheren Zugangs.
func (c warpState) place() warpState {
	return warpState{Kind: c.Kind, Host: c.Host, Zone: c.Zone, Account: c.Account, Tunnel: c.Tunnel}
}

// Cutting: Ein Freigeben ist nicht fertig geworden.
func (c warpState) Cutting() bool {
	return slices.ContainsFunc(c.Kept, func(k warpState) bool { return k.Cut })
}

func (c warpState) term() bool { return c.Kind == warpKindTerm }

func (c warpState) namePrefix() string { return warpText(c.term(), warpNamePrefix, warpTermPrefix) }
func (c warpState) markPrefix() string { return warpText(c.term(), warpMarkPrefix, warpTermMark) }
func (c warpState) appName() string    { return c.namePrefix() + c.Host + " · " + c.Mark }
func (c warpState) markName() string   { return c.markPrefix() + c.Mark }

// ── Was gehört dem PDH? ───────────────────────────────────────────────────

func (c warpState) ownApp(x cloudflare.AccessApp) bool {
	host, path := sshDomainSplit(x.Domain)
	return c.Mark != "" && x.Name == c.appName() && cfSameHost(host, c.Host) && path == ""
}

// onlyOurs: die eigene Anwendung, und sie gilt für keinen weiteren Namen. Nur dann darf das PDH sie löschen; sonst verlöre ein
// fremdes Ziel seine Anmeldung.
func (c warpState) onlyOurs(x cloudflare.AccessApp) bool {
	return c.ownApp(x) && c.warpScope(x) == "" && (c.AppID == "" || x.ID == c.AppID) && (c.AUD == "" || x.AUD == c.AUD)
}

func (c warpState) ownPolicy(p cloudflare.ReusablePolicy) bool {
	return c.Mark != "" && p.Name == c.appName()
}

func (c warpState) ownPosture(p cloudflare.PostureRule) bool {
	return c.Mark != "" && p.Name == c.markName() && p.Type == cloudflare.PostureGateway
}

func (c warpState) ownRecord(r cloudflare.Record) bool {
	return c.Mark != "" && r.Type == "CNAME" && cfSameHost(r.Name, c.Host) && r.Comment == c.markName() && cfSameHost(r.Content, c.Tunnel+cfTunnelSuffix)
}

// ownIngress: Name und Kennung (AUD) der eigenen Anwendung. Wohin das Ziel führt, spielt keine Rolle.
func (c warpState) ownIngress(x cloudflare.Ingress) bool {
	return c.AUD != "" && cfSameHost(x.Hostname, c.Host) && x.Path == "" && sshRuleOfApp(x, cloudflare.AccessApp{ID: "eigene", AUD: c.AUD})
}

// warpIngressOf erkennt Ziele des jetzigen und früherer Zugänge für Geräte (raw = app_settings warp.access).
func warpIngressOf(raw string) func(cloudflare.Ingress) bool {
	var c warpState
	if raw == "" || json.Unmarshal([]byte(raw), &c) != nil {
		return func(cloudflare.Ingress) bool { return false }
	}
	auds := append([]string{c.AUD}, c.OldAUD...)
	return func(x cloudflare.Ingress) bool {
		return slices.ContainsFunc(x.Access().AudTag, func(a string) bool { return a != "" && slices.Contains(auds, a) })
	}
}

// ── Speicher ──────────────────────────────────────────────────────────────

// warpLoadE liest den Stand; ein Lesefehler gilt nie als „aus“.
func (h *warpLane) warpLoadE(ctx context.Context) (c warpState, err error) {
	defer func() { c.Kind = h.kind }()
	if h.warpStore != nil {
		return h.warpStore(nil)
	}
	if h.db == nil {
		return c, nil
	}
	var raw string
	err = h.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, h.setting()).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && raw == "" {
		return c, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &c)
	}
	return c, err
}

var (
	errWarpSave  = errors.New("Der Stand des Zugangs ließ sich nicht speichern")
	errWarpMoved = errors.New("Der Stand des Zugangs hat sich gerade geändert. Bitte die Seite neu laden.")
)

// warpSave ersetzt genau den Stand, der gelesen wurde (Rev); hat ihn inzwischen jemand geändert, auch der andere Server, kommt
// errWarpMoved und nichts wird geschrieben. Die Frist ist eigen: auch dann noch, wenn die für Cloudflare um ist. Der Eingang sieht
// den neuen Stand sofort.
func (h *warpLane) warpSave(ctx context.Context, p *warpState) (err error) {
	c := *p
	c.Kind = h.kind
	c.Rev++
	defer func() {
		if err == nil {
			*p = c
			h.warpGateKnow(c)
		}
		h.warpGateForget()
	}()
	if h.warpStore != nil {
		_, err := h.warpStore(&c)
		return err
	}
	if h.db == nil || h.Mirror().On {
		return errors.New("Hier lässt sich nichts speichern")
	}
	sctx, cancel := sshSaveCtx(ctx)
	defer cancel()
	b, err := json.Marshal(c)
	done := false
	if err == nil {
		done, err = h.warpSwap(sctx, string(b), p.Rev)
	}
	if err == nil && !done {
		return errWarpMoved
	}
	if err != nil {
		componentLog("warp").Error().Err(err).Msg("stand des geräte-zugangs speichern")
		return errWarpSave
	}
	return nil
}

// warpSwap: bedingter Übergang in einem Schritt der Datenbank.
func (h *warpLane) warpSwap(ctx context.Context, val string, rev int64) (bool, error) {
	tag, err := h.db.Exec(ctx, `INSERT INTO app_settings (key, value, updated_at)
		SELECT $1::text, $2::text, NOW() WHERE $3::bigint = 0 OR EXISTS (SELECT 1 FROM app_settings WHERE key = $1::text)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()
		WHERE CASE WHEN app_settings.value = '' THEN 0 ELSE COALESCE((app_settings.value::jsonb ->> 'rev')::bigint, 0) END = $3::bigint`, h.setting(), val, rev)
	return err == nil && tag.RowsAffected() == 1, err
}

// warpMine: Darf dieser Server gerade etwas ändern? Im Verbund nur der sicher aktive, und nie beim Abgeben der Rolle.
func (h *Handler) warpMine(ctx context.Context) error {
	if h.sshGiving() {
		return warpErr(ctx, "Der Server gibt gerade die Rolle ab.")
	}
	if node := h.sshHAState(ctx); node.Cluster && !node.Sure() {
		return warpErr(ctx, "Dieser Server ist im Ausfallschutz-Verbund nicht sicher der aktive.")
	}
	return nil
}

// warpStill liest vor einem Schreiben bei Cloudflare Rolle und Stand neu.
func (h *warpLane) warpStill(ctx context.Context, c warpState) error {
	if err := h.warpMine(ctx); err != nil {
		return err
	}
	cur, err := h.warpLoadE(ctx)
	if err == nil && cur.Rev != c.Rev {
		err = errWarpMoved
	}
	return err
}

// ── Personen ──────────────────────────────────────────────────────────────

// warpPerson: eine zugelassene Person. Es zählt die Adresse, die beim Zulassen galt.
type warpPerson struct {
	ID, Name string
	Email    string // beim Zulassen
	Now      string // heute am Konto
	Active   bool
	AddedAt  time.Time
	// Terminals: Email und Now sind die Kennung des Dienst-Tokens
	Client  string // Client-ID, so nennt sie der Nachweis
	Device  string // terminal_devices.id
	Account string // Cloudflare-Konto des Dienst-Tokens
}

// OK: aktives Konto mit unveränderter Adresse.
func (p warpPerson) OK() bool { return p.Active && p.Email != "" && p.Email == p.Now }

func (h *warpLane) warpPeople(ctx context.Context) ([]warpPerson, error) {
	if h.term() {
		return h.warpTermPeople(ctx, time.Now())
	}
	if h.warpPeopleHook != nil {
		return h.warpPeopleHook(), nil
	}
	if h.db == nil {
		return nil, nil
	}
	rows, err := h.db.Query(ctx, `SELECT u.id::text, COALESCE(NULLIF(TRIM(CONCAT(u.first_name, ' ', u.last_name)), ''), u.username), p.email,
			LOWER(TRIM(COALESCE(u.email, ''))), u.active AND NOT (u.is_external AND u.valid_until IS NOT NULL AND u.valid_until < CURRENT_DATE), p.added_at
		FROM warp_people p JOIN users u ON u.id = p.user_id ORDER BY 2, 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []warpPerson
	for rows.Next() {
		var p warpPerson
		if err := rows.Scan(&p.ID, &p.Name, &p.Email, &p.Now, &p.Active, &p.AddedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// warpEmails: die wirksamen Adressen, sortiert und ohne Doppelte.
func warpEmails(ps []warpPerson) []string {
	var out []string
	for _, p := range ps {
		if p.OK() {
			out = append(out, p.Email)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// warpEmailsIn: wie warpEmails, bei Terminals nur Dienst-Token aus diesem Konto.
func warpEmailsIn(ps []warpPerson, account string) []string {
	return warpEmails(slices.DeleteFunc(slices.Clone(ps), func(p warpPerson) bool { return p.Client != "" && p.Account != account }))
}

// warpBoth: was in beiden Listen steht.
func warpBoth(a, b []string) []string {
	return slices.DeleteFunc(slices.Clone(a), func(s string) bool { return !slices.Contains(b, s) })
}

// warpWho: je wirksamer Adresse, auf welcher Zulassung sie beruht (Konto und Zeitpunkt).
func warpWho(ps []warpPerson) map[string]string {
	out := map[string]string{}
	for _, p := range ps {
		if p.OK() {
			out[p.Email] += p.ID + " " + p.AddedAt.UTC().Format(time.RFC3339Nano) + ";"
		}
	}
	return out
}

// ── Zugriffsregel ─────────────────────────────────────────────────────────

func (c warpState) policy(emails []string) cloudflare.AccessPolicy {
	if c.term() { // „Service Auth“: genau diese Token, keine Person
		p := cloudflare.AccessPolicy{Name: c.appName(), Decision: "non_identity"}
		for _, id := range emails {
			p.Include = append(p.Include, cloudflare.ServiceTokenRule(id))
		}
		return p
	}
	p := cloudflare.AccessPolicy{Name: c.appName(), Decision: "allow", Require: []cloudflare.AccessRule{cloudflare.PostureUse(c.PostureID)}}
	for _, e := range emails {
		p.Include = append(p.Include, cloudflare.EmailRule(e))
	}
	return p
}

func (c warpState) policyBad(ps []cloudflare.AccessPolicy) (bad string, who []string) {
	if c.term() {
		return warpTermPolicyBad(ps)
	}
	return warpPolicyBad(ps, c.PostureID)
}

// warpTermPolicyBad: warum die Regeln mehr zulassen als einzelne Dienst-Token. who: Kennungen der zugelassenen Token.
func warpTermPolicyBad(ps []cloudflare.AccessPolicy) (bad string, who []string) {
	for _, p := range ps {
		if strings.EqualFold(p.Decision, "deny") {
			continue
		}
		if !strings.EqualFold(p.Decision, "non_identity") {
			return "Die Regel „" + p.Name + "“ lässt nicht nur Terminals zu", nil
		}
		if len(p.Include) == 0 {
			return "Die Regel „" + p.Name + "“ nennt keine Terminals", nil
		}
		for _, r := range p.Include {
			id := r.ServiceTokenOf()
			if len(r) != 1 || id == "" {
				return "Die Regel „" + p.Name + "“ lässt mehr als einzelne Terminals zu", nil
			}
			who = append(who, id)
		}
	}
	if len(who) == 0 {
		return "Es gibt keine Regel mehr, die ein Terminal zulässt", nil
	}
	slices.Sort(who)
	return "", slices.Compact(who)
}

// warpPolicyBad: warum die Regeln einer Anwendung mehr zulassen als „diese Personen mit einem Gerät der Organisation“; "" = streng
// genug. emails: wen sie zulassen.
func warpPolicyBad(ps []cloudflare.AccessPolicy, posture string) (bad string, emails []string) {
	allow := 0
	for _, p := range ps {
		switch strings.ToLower(p.Decision) {
		case "deny":
			continue
		case "allow":
		default:
			return "Die Regel „" + p.Name + "“ lässt ohne Anmeldung hinein", nil
		}
		allow++
		if len(p.Include) == 0 {
			return "Die Regel „" + p.Name + "“ nennt keine Personen", nil
		}
		for _, r := range p.Include {
			e := strings.ToLower(strings.TrimSpace(r.EmailOf()))
			if len(r) != 1 || e == "" {
				return "Die Regel „" + p.Name + "“ lässt mehr als einzelne Personen zu", nil
			}
			emails = append(emails, e)
		}
		if posture == "" || !slices.ContainsFunc(p.Require, func(r cloudflare.AccessRule) bool { return len(r) == 1 && r.PostureOf() == posture }) {
			return "Die Regel „" + p.Name + "“ verlangt kein Gerät der Organisation mehr", nil
		}
	}
	if allow == 0 {
		return "Es gibt keine Regel mehr, die jemanden zulässt", nil
	}
	slices.Sort(emails)
	return "", slices.Compact(emails)
}

// warpAppBad: Gilt die Anwendung nur für genau diesen Namen?
func (c warpState) warpAppBad(x cloudflare.AccessApp) string {
	if why := c.warpScope(x); why != "" {
		return why
	}
	if x.Type != "self_hosted" {
		return "Die Anwendung hat eine andere Art bekommen"
	}
	if x.AUD == "" || c.AUD != "" && x.AUD != c.AUD {
		return "Die Anwendung hat eine andere Kennung bekommen"
	}
	return ""
}

// warpScope nennt den ersten fremden Namen, für den die Anwendung gilt.
func (c warpState) warpScope(x cloudflare.AccessApp) string {
	names := []string{x.Domain}
	names = append(names, x.SelfHostedDomains...)
	for _, d := range x.Destinations {
		names = append(names, d.URI)
	}
	for _, n := range names {
		if host, path := sshDomainSplit(n); !cfSameHost(host, c.Host) || path != "" {
			return "Die Anwendung gilt auch für „" + n + "“"
		}
	}
	return ""
}

// ── Voraussetzungen ───────────────────────────────────────────────────────

// warpHostIn prüft den internen Namen: genau eine Ebene unter der Domain, sonst fehlt das Zertifikat von Cloudflare.
func warpHostIn(lang, in, zone string) (string, error) {
	if strings.TrimSpace(in) == "" {
		in = "intern"
	}
	host, err := cfFullName(strings.TrimSpace(in), zone)
	label, ok := strings.CutSuffix(host, "."+zone)
	if err != nil || !ok || !cfHostRe.MatchString(host) || strings.ContainsAny(label, ".*") {
		return "", errors.New(tr(lang, "Name: bitte genau einen Namen vor der Domain eingeben, z. B. intern.%s", zone))
	}
	return host, nil
}

// warpBlock: was dem Einschalten entgegensteht. Fragt nur, was hier bekannt ist, nicht Cloudflare.
func (h *warpLane) warpBlock(ctx context.Context, people []warpPerson) (out []string) {
	lang := ctxLang(ctx)
	add := func(bad bool, msg string) {
		if bad {
			out = append(out, tr(lang, msg))
		}
	}
	node := h.sshHAState(ctx)
	add(h.Mirror().On, "Dies ist der Spiegelserver: Hier ist alles nur zum Lesen. Am aktiven Server ändern.")
	add(h.MaintLocked(), "Während der Wartung lässt sich nichts einschalten.")
	add(node.Cluster && !node.Sure(), "Dieser Server ist im Ausfallschutz-Verbund nicht sicher der aktive.")
	add(h.sshGiving(), "Der Server gibt gerade die Rolle ab.")
	switch a, err := h.warpAccess(ctx); {
	case err != nil:
		add(true, warpNoSetup)
	case a.tunnel == "":
		add(true, "Es ist noch kein Tunnel-Token eingetragen (Server-Einstellungen › Cloudflare-Tunnel).")
	}
	add(len(warpEmails(people)) == 0, warpText(h.term(), "Es ist noch niemand zugelassen. Bitte zuerst Personen hinzufügen.", warpTermNobody))
	return out
}

const warpNoSetup = "Cloudflare ist noch nicht eingerichtet: API-Token und Domain fehlen (Server-Einstellungen › Cloudflare-Tunnel)."

// warpAccess: wie sshAccess, mit einem Hinweis, der auf jeder Seite stimmt („oben eintragen“ gilt nur in den Server-Einstellungen).
func (h *Handler) warpAccess(ctx context.Context) (*cfAccess, error) {
	a, err := h.sshAccess(ctx)
	if _, no := errors.AsType[cfNotSetUp](err); no {
		err = warpErr(ctx, warpNoSetup)
	}
	return a, err
}

// warpAddressErr: Ein Name der Cloudflare-Geräte lässt sich nicht als Adresse des PDH eintragen; dort käme niemand herein.
func (h *Handler) warpAddressErr(ctx context.Context, updates map[string]string) error {
	for _, k := range []string{cfHostKey, "PDH_PUBLIC_URL", appURLKey} {
		host := updates[k]
		if u, err := url.Parse(host); err == nil && u.Hostname() != "" {
			host = u.Hostname()
		}
		if host == "" {
			continue
		}
		if err := h.warpGuard(ctx, host, ""); err != nil {
			return err
		}
	}
	return nil
}

// warpHostTaken: Der Name darf keiner sein, unter dem das PDH oder ein anderer Dienst schon läuft.
func (h *warpLane) warpHostTaken(ctx context.Context, host string) bool {
	names := []string{h.sshManagedHost(ctx)}
	if v, _ := h.nextStartValue(ctx, cfHostKey); v != "" {
		names = append(names, v)
	}
	if h.db != nil {
		for _, b := range h.ssoBases(ctx) {
			n, _ := sshDomainSplit(b)
			n, _, _ = strings.Cut(n, ":")
			names = append(names, n)
		}
	}
	// Kennwort-Tresor: sein gespeicherter Name, der am Server eingerichtete und der seines Zugangs von außen
	c, err := h.vaultCFLoadE(ctx)
	if err != nil { // nicht lesbar = belegt
		return true
	}
	rec := h.vaultCFRecord(ctx)
	names = append(names, rec.Name, c.Host)
	o, err := h.other().warpLoadE(ctx) // Personen und Terminals nie unter demselben Namen
	if err != nil {
		return true
	}
	names = append(names, o.reserved()...)
	if rec.Setup {
		if st, err := h.vaultStatusGet(ctx); err == nil {
			names = append(names, st.State.Name)
		}
	}
	return slices.ContainsFunc(names, func(n string) bool { return n != "" && cfSameHost(n, host) })
}
