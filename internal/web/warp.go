package web

import (
	"context"
	"encoding/json"
	"errors"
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

	warpNamePrefix = "PDH: WARP "   // Anwendung und Regel, dahinter Name und Marke
	warpMarkPrefix = "PDH: WARP · " // Geräteprüfung und DNS-Vermerk, dahinter die Marke

	warpOpening = "oeffnet"
	warpOpen    = "offen"
	warpClosing = "schliesst"

	warpRuleMax = 2 * time.Hour // so lange gilt die zuletzt gelesene Zugriffsregel
)

// warpState: app_settings warp.access. Keine Geheimnisse.
type warpState struct {
	Phase   string `json:"phase,omitempty"` // "" = aus
	Host    string `json:"host,omitempty"`
	Zone    string `json:"zone,omitempty"`
	Account string `json:"account,omitempty"`
	Tunnel  string `json:"tunnel,omitempty"`
	Team    string `json:"team,omitempty"`
	Mark    string `json:"mark,omitempty"` // zufällig, steht vor dem ersten Schreiben bei Cloudflare fest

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

	Emails []string `json:"emails,omitempty"` // so zuletzt in die Regel geschrieben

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
}

func (c warpState) Active() bool { return c.Phase != "" }
func (c warpState) Open() bool   { return c.Phase == warpOpen }
func (c warpState) Busy() bool   { return c.Phase == warpOpening || c.Phase == warpClosing }
func (c warpState) URL() string  { return "https://" + c.Host }

// Resting: Der Eingang ruht, weil die Zugriffsregel zu lange nicht nachgelesen werden konnte.
func (c warpState) Resting(now time.Time) bool {
	return c.Open() && (now.Sub(c.RuleAt) >= warpRuleMax || c.RuleAt.Sub(now) > 5*time.Minute)
}

func (c warpState) appName() string  { return warpNamePrefix + c.Host + " · " + c.Mark }
func (c warpState) markName() string { return warpMarkPrefix + c.Mark }

// ── Was gehört dem PDH? ───────────────────────────────────────────────────

func (c warpState) ownApp(x cloudflare.AccessApp) bool {
	host, path := sshDomainSplit(x.Domain)
	return c.Mark != "" && x.Name == c.appName() && cfSameHost(host, c.Host) && path == ""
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

// warpGuard: Die allgemeine Pflege der Tunnel-Ziele lässt den Namen des Geräte-Zugangs in Ruhe.
func (h *Handler) warpGuard(ctx context.Context, host, old string) error {
	c, err := h.warpLoadE(ctx)
	if err != nil {
		return errors.New(tr(ctxLang(ctx), "Der Stand des Zugangs für Cloudflare-Geräte ist gerade nicht lesbar. Bitte gleich noch einmal versuchen."))
	}
	if c.Active() && (cfSameHost(host, c.Host) || old != "" && cfSameHost(old, c.Host)) {
		return errors.New(tr(ctxLang(ctx), "%s gehört zum Zugang für Cloudflare-Geräte und lässt sich nur dort ändern oder entfernen (Netzwerk › Cloudflare-Geräte).", c.Host))
	}
	return nil
}

// ── Speicher ──────────────────────────────────────────────────────────────

// warpLoadE liest den Stand; ein Lesefehler gilt nie als „aus“.
func (h *Handler) warpLoadE(ctx context.Context) (c warpState, err error) {
	if h.warpStore != nil {
		return h.warpStore(nil)
	}
	if h.db == nil {
		return c, nil
	}
	var raw string
	err = h.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, warpSetting).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && raw == "" {
		return c, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &c)
	}
	return c, err
}

var errWarpSave = errors.New("Der Stand des Zugangs ließ sich nicht speichern")

// warpSave speichert mit eigener Frist: auch dann noch, wenn die für Cloudflare um ist. Der Eingang sieht den neuen Stand sofort.
func (h *Handler) warpSave(ctx context.Context, c warpState) error {
	defer h.warpGateForget()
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
	if err == nil {
		err = h.setAppSetting(sctx, warpSetting, string(b))
	}
	if err != nil {
		componentLog("warp").Error().Err(err).Msg("stand des geräte-zugangs speichern")
		return errWarpSave
	}
	return nil
}

// ── Personen ──────────────────────────────────────────────────────────────

// warpPerson: eine zugelassene Person. Es zählt die Adresse, die beim Zulassen galt.
type warpPerson struct {
	ID, Name string
	Email    string // beim Zulassen
	Now      string // heute am Konto
	Active   bool
	AddedAt  time.Time
}

// OK: aktives Konto mit unveränderter Adresse.
func (p warpPerson) OK() bool { return p.Active && p.Email != "" && p.Email == p.Now }

func (h *Handler) warpPeople(ctx context.Context) ([]warpPerson, error) {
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

// ── Zugriffsregel ─────────────────────────────────────────────────────────

func (c warpState) policy(emails []string) cloudflare.AccessPolicy {
	p := cloudflare.AccessPolicy{Name: c.appName(), Decision: "allow", Require: []cloudflare.AccessRule{cloudflare.PostureUse(c.PostureID)}}
	for _, e := range emails {
		p.Include = append(p.Include, cloudflare.EmailRule(e))
	}
	return p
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
	if x.Type != "self_hosted" {
		return "Die Anwendung hat eine andere Art bekommen"
	}
	if x.AUD == "" || c.AUD != "" && x.AUD != c.AUD {
		return "Die Anwendung hat eine andere Kennung bekommen"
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
func (h *Handler) warpBlock(ctx context.Context, people []warpPerson) (out []string) {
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
	switch a, err := h.sshAccess(ctx); {
	case err != nil:
		add(true, "Cloudflare ist noch nicht eingerichtet: API-Token und Domain fehlen (Server-Einstellungen › Cloudflare-Tunnel).")
	case a.tunnel == "":
		add(true, "Es ist noch kein Tunnel-Token eingetragen (Server-Einstellungen › Cloudflare-Tunnel).")
	}
	add(len(warpEmails(people)) == 0, "Es ist noch niemand zugelassen. Bitte zuerst Personen hinzufügen.")
	return out
}

// warpHostTaken: Der Name darf keiner sein, unter dem das PDH oder ein anderer Dienst schon läuft.
func (h *Handler) warpHostTaken(ctx context.Context, host string) bool {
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
	return slices.ContainsFunc(names, func(n string) bool { return n != "" && cfSameHost(n, host) })
}
