package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"pdh/internal/integrations/cloudflare"
)

// Seite „Cloudflare-Geräte“ (/admin/network/cloudflare-geraete). Ansehen: system.network. Schalten und Personen zulassen:
// system.warp und system.cloudflare überall; Ausschalten geht mit system.warp allein. Wer nur ansehen darf, sieht keine Namen.

const warpPath = "/admin/network/cloudflare-geraete"

func (h *Handler) warpMayView(r *http.Request) bool { return h.hasPerm(r, permNetwork) }

func (h *Handler) warpMayClose(r *http.Request) bool {
	return coreOpen(r) && !h.terminalDeviceSession(r) && h.osEverywhere(r, permWarp)
}

func (h *Handler) warpMayAct(r *http.Request) bool {
	return h.warpMayClose(r) && h.osEverywhere(r, permCloudflare)
}

// warpActive: ein- oder ausschaltend oder eingeschaltet (für die Freigabeliste); ein Lesefehler gilt hier als „aus“.
func (h *Handler) warpActive(ctx context.Context) bool {
	for _, l := range h.warpLanes() {
		if c, err := l.warpLoadE(ctx); err == nil && c.Active() {
			return true
		}
	}
	return false
}

type warpPick struct{ ID, Name, Email string }

type warpPageData struct {
	BaseData
	Notice, Err  string
	Path         string
	C            warpState
	Can, CanOff  bool
	ReadOnly     bool // Spiegelserver
	Block        []string
	NeedPassword bool
	LoginHint    string
	Zone         string // Domain fürs Eingabefeld
	HostIn       string
	People       []warpPerson
	PeopleErr    bool
	Count        int // wirksam zugelassen
	Pick         []warpPick
	Seats        int
	Checks       []warpCheckView
	Resting      bool
	Reserved     string // Namen eines ausgeschalteten Zugangs
	Stale        bool   // in der Regel fehlt jemand, der zugelassen ist
	Term         warpLaneView
	Terms        []warpTermView
	TermsErr     bool
	TermPick     []warpPick // gekoppelte Terminals ohne eigenen Zugang
	TermPaired   bool       // es gibt gekoppelte Terminals
}

// warpLaneView: die Karte „Zugang“ eines der beiden Zugänge. On … Free sind die Aktionen seiner Knöpfe.
type warpLaneView struct {
	Term                                bool
	C                                   warpState
	Path, On, Off, Check, Rule, Free    string
	Can, CanOff, ReadOnly, NeedPassword bool
	LoginHint, Zone, HostIn, Reserved   string
	Block                               []string
	Count                               int
	Resting, Stale                      bool
	NewName                             bool // Terminals haben ein Geheimnis für den bisherigen Namen: Ein anderer braucht neue
}

// Dev: die Karte „Zugang“ für Handys und PCs.
func (d warpPageData) Dev() warpLaneView {
	return warpLaneView{C: d.C, Path: d.Path, On: "einschalten", Off: "ausschalten", Check: "pruefen", Rule: "regel", Free: "freigeben",
		Can: d.Can, CanOff: d.CanOff, ReadOnly: d.ReadOnly, NeedPassword: d.NeedPassword, LoginHint: d.LoginHint, Zone: d.Zone, HostIn: d.HostIn,
		Reserved: d.Reserved, Block: d.Block, Count: d.Count, Resting: d.Resting, Stale: d.Stale}
}

// Busy: Einer der Zugänge wird gerade ein- oder ausgeschaltet; die Seite lädt sich nach.
func (d warpPageData) Busy() bool { return d.C.Busy() || d.Term.C.Busy() }

type warpCheckView struct{ State, Icon, Text string }

func warpTimeText(t time.Time) string {
	if t.IsZero() {
		return "–"
	}
	return t.In(workLocation).Format("02.01.2006 15:04")
}

func (c warpState) AtText() string     { return warpTimeText(c.At) }
func (c warpState) CheckText() string  { return warpTimeText(c.CheckAt) }
func (c warpState) RuleText() string   { return warpTimeText(c.RuleAt) }
func (c warpState) ListText() string   { return warpTimeText(c.ListAt) }
func (c warpState) ClosedText() string { return warpTimeText(c.ClosedAt) }

var warpNotices = map[string]string{
	"ein":      "Der Zugang wird eingeschaltet. Das dauert einige Minuten; der Verlauf steht unten.",
	"aus":      "Der Zugang ist geschlossen; Ziel und DNS-Name werden bei Cloudflare entfernt.",
	"geprueft": "Geprüft.",
	"regel":    "Die Zugriffsregel ist neu geschrieben.",
	"person":   "Die Person ist zugelassen.",
	"weg":      "Die Person ist nicht mehr zugelassen.",
	"plaetze":  "Gespeichert.",
	"frei":     "Die Namen sind freigegeben. Das PDH achtet nicht mehr auf sie.",
	"gegeben":  "Das Terminal hat einen Zugang. Es holt ihn bei seiner nächsten Meldung selbst ab.",
	"gesperrt": "Das Terminal ist gesperrt. Es kommt über Cloudflare nicht mehr herein.",
	"wieder":   "Das Terminal ist wieder freigegeben.",
	"ersetzt":  "Der alte Zugang ist gesperrt, das Terminal hat einen neuen. Es holt ihn bei seiner nächsten Meldung selbst ab.",
	"zeile":    "Der gesperrte Zugang steht nicht mehr in der Liste. Bei Cloudflare gibt es den Dienst-Token vielleicht noch; bitte dort von Hand löschen.",
	"erneuert": "Der Zugang ist erneuert. Das Terminal holt das neue Geheimnis selbst ab.",
}

// WarpPage: GET /admin/network/cloudflare-geraete
func (h *Handler) WarpPage(w http.ResponseWriter, r *http.Request) {
	if !h.warpMayView(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	h.warpRender(w, r, "", "")
}

func (h *Handler) warpRender(w http.ResponseWriter, r *http.Request, errText, hostIn string) {
	ctx, lang := r.Context(), h.requestLang(r)
	d := warpPageData{Path: warpPath, Err: errText, HostIn: hostIn,
		Can: h.warpMayAct(r), CanOff: h.warpMayClose(r), Seats: h.warpSeatMax(ctx)}
	if n := warpNotices[r.URL.Query().Get("n")]; n != "" && errText == "" {
		d.Notice = tr(lang, n)
	}
	var err error
	if d.C, err = h.warpLoadE(ctx); err != nil {
		d.Err, d.Can, d.CanOff = firstNonEmpty(d.Err, tr(lang, "Der Stand des Zugangs ist gerade nicht lesbar.")), false, false
	}
	d.ReadOnly = h.Mirror().On
	if d.ReadOnly {
		d.Can, d.CanOff = false, false
	}
	own := strings.HasPrefix(r.URL.Path, warpPath+"/terminal") // die Eingabe gehört zu den Terminals
	if own {
		d.HostIn = ""
	}
	d.Resting = d.C.Resting(time.Now())
	if !d.C.Active() {
		d.Reserved = strings.Join(d.C.reserved(), ", ")
	}
	people, err := h.warpPeople(ctx)
	d.PeopleErr = err != nil
	ok := warpEmails(people)
	d.Count = len(ok)
	d.Stale = d.C.Open() && slices.ContainsFunc(ok, func(e string) bool { return !slices.Contains(d.C.Emails, e) })
	if d.Can {
		d.People = people
		d.NeedPassword, d.LoginHint = h.itDelConfirmWay(r, getUser(r))
		if d.Pick, err = h.warpPickList(ctx); err != nil {
			d.PeopleErr = true
		}
		if !d.C.Active() {
			d.Block = h.warpDev().warpBlock(context.WithValue(ctx, langCtxKey{}, lang), people)
		}
	}
	if a, err := h.warpAccess(ctx); err == nil {
		d.Zone = a.zone
	}
	h.warpTermRender(context.WithValue(ctx, langCtxKey{}, lang), &d, hostIn, own)
	icons := map[string]string{"ok": "ti-circle-check", "warn": "ti-alert-triangle", "err": "ti-circle-x", "unknown": "ti-help-circle"}
	for _, c := range d.C.List {
		if t := c.Text(lang); t != "" {
			d.Checks = append(d.Checks, warpCheckView{c.State, icons[c.State], t})
		}
	}
	if h.warpShow != nil {
		h.warpShow(w, d)
		return
	}
	d.BaseData = h.baseData(r, "warp", "Cloudflare-Geräte", "Server")
	h.render(w, "warp", d)
}

// warpPickList: aktive Konten mit E-Mail-Adresse, die noch nicht (oder mit einer alten Adresse) zugelassen sind.
func (h *Handler) warpPickList(ctx context.Context) ([]warpPick, error) {
	if h.db == nil {
		return nil, nil
	}
	rows, err := h.db.Query(ctx, `SELECT u.id::text, COALESCE(NULLIF(TRIM(CONCAT(u.first_name, ' ', u.last_name)), ''), u.username), LOWER(TRIM(u.email))
		FROM users u LEFT JOIN warp_people p ON p.user_id = u.id
		WHERE u.active AND NOT u.is_system_user AND u.id <> $1::uuid AND u.email LIKE '%_@_%._%' AND p.email IS DISTINCT FROM LOWER(TRIM(u.email))
		ORDER BY 2, 1 LIMIT 2000`, pdhSystemUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []warpPick
	for rows.Next() {
		var p warpPick
		if err := rows.Scan(&p.ID, &p.Name, &p.Email); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// warpConfirm: Kennwort der angemeldeten Person, oder eine frische Anmeldung, wenn für sie kein Kennwort gilt.
func (h *Handler) warpConfirm(r *http.Request) error {
	lang, u := h.requestLang(r), getUser(r)
	password, hint := h.itDelConfirmWay(r, u)
	switch {
	case hint != "":
		return errors.New(tr(lang, hint))
	case !password:
		return nil
	case r.PostFormValue("password") == "":
		return errors.New(tr(lang, "Bitte gib zur Bestätigung dein Kennwort ein."))
	}
	if out := h.checkPersonPassword(r, u, r.PostFormValue("password"), "cloudflare-geraete", nil); !out.OK {
		if out.Kind == authWait || out.Kind == authDown {
			return errors.New(out.Text(lang))
		}
		return errors.New(tr(lang, "Das Kennwort stimmt nicht."))
	}
	return nil
}

// WarpActWeb: POST /admin/network/cloudflare-geraete/{einschalten|ausschalten|pruefen|regel|person|entfernen|plaetze} und für die
// Terminals {terminalein|terminalaus|terminalpruefen|terminalregel|terminalfrei|terminalgeben|terminalsperren|terminalerneuern|
// terminalwieder|terminalersetzen|terminalzeile}.
// Ausschalten und Sperren gehen mit system.warp allein.
func (h *Handler) WarpActWeb(w http.ResponseWriter, r *http.Request) {
	act := strings.TrimPrefix(r.URL.Path, warpPath+"/")
	may := h.warpMayAct(r)
	if act == "ausschalten" || act == "terminalaus" || act == "terminalsperren" {
		may = h.warpMayClose(r)
	}
	if !may || foreignSite(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if h.Mirror().On {
		h.warpRender(w, r, tr(h.requestLang(r), "Dies ist der Spiegelserver: Hier ist alles nur zum Lesen. Am aktiven Server ändern."), "")
		return
	}
	_ = r.ParseForm()
	ctx := context.WithValue(r.Context(), langCtxKey{}, h.requestLang(r))
	lg := componentLog("warp").Info().Str("benutzer", getUser(r).ID)
	var err error
	notice := ""
	switch act {
	case "einschalten":
		notice, err = "ein", h.warpOpenStart(ctx, getUser(r).ID, r.PostFormValue("host"), func() error { return h.warpConfirm(r) })
	case "ausschalten":
		notice, err = "aus", h.warpCloseStart(ctx, "")
	case "freigeben":
		notice, err = "frei", h.warpRelease(ctx, func() error { return h.warpConfirm(r) })
	case "pruefen":
		notice, err = "geprueft", h.warpCheckNow(ctx)
	case "regel":
		notice, err = "regel", h.warpRewrite(ctx)
	case "person":
		notice, err = "person", h.warpDev().warpAdd(ctx, getUser(r).ID, r.PostFormValue("user"), func() error { return h.warpConfirm(r) })
	case "entfernen":
		notice, err = "weg", h.warpDev().warpRemove(ctx, r.PostFormValue("user"))
	case "terminalein":
		notice, err = "ein", h.warpTerm().warpOpenStart(ctx, getUser(r).ID, r.PostFormValue("host"), func() error { return h.warpConfirm(r) })
	case "terminalaus":
		notice, err = "aus", h.warpTerm().warpCloseStart(ctx, "")
	case "terminalfrei":
		notice, err = "frei", h.warpTerm().warpRelease(ctx, func() error { return h.warpConfirm(r) })
	case "terminalpruefen":
		notice, err = "geprueft", h.warpTerm().warpCheckNow(ctx)
	case "terminalregel":
		notice, err = "regel", h.warpTerm().warpRewrite(ctx)
	case "terminalgeben":
		notice, err = "gegeben", h.warpTerm().warpTermGive(ctx, getUser(r).ID, r.PostFormValue("terminal"), func() error { return h.warpConfirm(r) })
	case "terminalsperren":
		notice, err = "gesperrt", h.warpTerm().warpTermBlock(ctx, r.PostFormValue("zugang"))
	case "terminalerneuern":
		notice, err = "erneuert", h.warpTerm().warpTermRenewNow(ctx, r.PostFormValue("zugang"))
	case "terminalwieder":
		notice, err = "wieder", h.warpTerm().warpTermAgain(ctx, r.PostFormValue("zugang"), func() error { return h.warpConfirm(r) })
	case "terminalersetzen":
		notice, err = "ersetzt", h.warpTerm().warpTermReplace(ctx, getUser(r).ID, r.PostFormValue("zugang"), func() error { return h.warpConfirm(r) })
	case "terminalzeile":
		notice, err = "zeile", h.warpTerm().warpTermUnlist(ctx, r.PostFormValue("zugang"))
	case "plaetze":
		n, cerr := strconv.Atoi(strings.TrimSpace(r.PostFormValue("seats")))
		if notice = "plaetze"; cerr != nil || n < 1 || n > 100000 {
			err = warpErr(ctx, "Plätze: bitte eine Zahl zwischen 1 und 100000 eingeben.")
		} else {
			err = h.setAppSetting(ctx, warpSeats, strconv.Itoa(n))
		}
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		h.warpRender(w, r, tr(h.requestLang(r), plainErr(err)), r.PostFormValue("host"))
		return
	}
	lg.Str("aktion", act).Msg("cloudflare-geräte")
	http.Redirect(w, r, warpPath+"?n="+notice, http.StatusSeeOther)
}

// warpLocked führt fn unter warpMu mit dem gespeicherten Stand aus; läuft gerade etwas, heißt es „bitte warten“.
func (h *warpLane) warpLocked(ctx context.Context, fn func(ctx context.Context, c *warpState) error) error {
	if !h.warpMu.TryLock() {
		return warpErr(ctx, errWarpBusy.Error())
	}
	defer h.warpMu.Unlock()
	c, err := h.warpLoadE(ctx)
	if err != nil {
		return warpErr(ctx, "Der Stand des Zugangs ist gerade nicht lesbar.")
	}
	if err := h.warpMine(ctx); err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute) // auch wenn die Seite zugeht
	defer cancel()
	defer func() { h.warpWarnSet(c) }()
	return fn(wctx, &c)
}

// warpCheckNow: „Jetzt prüfen“ – Regel, Probe von außen, Prüfliste und Reste.
func (h *warpLane) warpCheckNow(ctx context.Context) error {
	return h.warpLocked(ctx, func(ctx context.Context, c *warpState) error {
		if c.Busy() {
			return warpErr(ctx, errWarpBusy.Error())
		}
		if _, err := h.warpAccess(ctx); err != nil {
			return err
		}
		now := time.Now()
		if c.Open() {
			if h.warpRuleCheck(ctx, c, now); c.Open() {
				h.warpProbeNote(ctx, c, now)
			}
			if !c.Open() {
				return warpErr(ctx, "Der Schutz stimmte nicht mehr. Der Zugang wurde deshalb geschlossen.")
			}
		}
		if c.term() {
			h.warpTermKeep(ctx, *c, now, true)
		} else {
			h.warpListNote(ctx, c, now)
		}
		h.warpRestNote(ctx, c, now)
		if c.Open() && c.RuleErr != "" {
			return errors.New(c.RuleErr)
		}
		return nil
	})
}

// warpWriteAll (unter warpMu) schreibt die ganze Personenliste des PDH in die Zugriffsregel. Bei Terminals lässt der Eingang neue erst
// herein, wenn die Regel nachgelesen und danach von außen geprobt ist. extra: ein Token, der erst danach wieder gelten soll.
func (h *warpLane) warpWriteAll(ctx context.Context, c *warpState, extra ...string) error {
	ps, err := h.warpPeople(ctx)
	if err != nil {
		return warpErr(ctx, "Die Liste der Zugelassenen ist gerade nicht lesbar.")
	}
	a, err := h.warpAccess(ctx)
	if err != nil {
		return err
	}
	if g := h.warpReadRule(ctx, a, *c, true); g.err != nil {
		return g.err
	} else if g.bad != "" {
		_ = h.warpClose(ctx, c, "Der Schutz bei Cloudflare ist verändert worden. "+g.bad)
		return warpErr(ctx, "Der Schutz stimmte nicht mehr. Der Zugang wurde deshalb geschlossen.")
	}
	want := append(warpEmailsIn(ps, c.Account), extra...)
	slices.Sort(want)
	want = slices.Compact(want)
	if err := h.warpWriteRule(ctx, a, c, want); err != nil || !h.term() {
		return err
	}
	return h.warpProve(ctx, a, c, want)
}

// warpProve (unter warpMu) liest die eben geschriebene Regel nach, probt von außen und lässt erst dann die Terminals daraus herein.
func (h *warpLane) warpProve(ctx context.Context, a *cfAccess, c *warpState, want []string) error {
	var g warpRule
	for n := range 3 { // Cloudflare kann kurz noch die alte Regel nennen
		if n > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(warpEvery):
			}
		}
		if g = h.warpReadRule(ctx, a, *c, true); g.err == nil && g.bad == "" && g.note == "" {
			break
		}
	}
	closed := func() error {
		return warpErr(ctx, "Der Schutz stimmte nicht mehr. Der Zugang wurde deshalb geschlossen.")
	}
	switch {
	case g.err != nil:
		return g.err
	case g.bad != "":
		_ = h.warpClose(ctx, c, "Der Schutz bei Cloudflare ist verändert worden. "+g.bad)
		return closed()
	case g.note != "":
		return errors.New(g.note)
	}
	now := time.Now()
	c.RuleAt, c.RuleErr = now, ""
	if h.warpProbeNote(ctx, c, now); !c.Open() {
		return closed()
	}
	if c.CheckErr != "" {
		return errors.New(tr(ctxLang(ctx), "Die Probe von außen gelingt nicht:") + " " + tr(ctxLang(ctx), c.CheckErr) + ". " + tr(ctxLang(ctx), "Bitte später „Regel neu schreiben“ drücken."))
	}
	c.Proven = warpBoth(g.who, want)
	return h.warpSave(ctx, c)
}

// warpRelease gibt die reservierten Namen eines ausgeschalteten Zugangs frei und entfernt bei Cloudflare die Anwendungen und Regeln,
// die bis dahin davor stehen. Dafür muss das PDH bei Cloudflare nachsehen können: im Konto und in der Domain, in denen sie angelegt
// sind, im Tunnel von damals und im jetzigen. Steht unter einem der Namen noch ein Ziel oder DNS-Eintrag, bleibt alles, wie es ist.
func (h *warpLane) warpRelease(ctx context.Context, passwordOK func() error) error {
	return h.warpLocked(ctx, func(ctx context.Context, c *warpState) error {
		if c.Active() {
			return warpErr(ctx, "Der Zugang ist schon eingeschaltet oder wird gerade geschlossen.")
		}
		a, _, recs, cfg, err := h.cfLookAround(ctx)
		switch {
		case err != nil:
			return err
		case a == nil:
			return warpErr(ctx, "Zum Freigeben muss das PDH bei Cloudflare nachsehen. Bitte dafür API-Token, Domain und Tunnel-Token eintragen (Server-Einstellungen › Cloudflare-Tunnel).")
		}
		names := c.reserved()
		look := func(in []cloudflare.Ingress, recs []cloudflare.Record) []string {
			return append(warpPaths(names, in, recs), warpWild(names, in, recs)...)
		}
		left := look(cfg.Ingress, recs)
		for _, k := range c.Kept {
			if k.Account != a.account { // dort gälte alles als „nicht vorhanden“
				return warpErr(ctx, "%s ist in einem anderen Cloudflare-Konto eingerichtet als dem jetzigen. Bitte zum Freigeben die Zugangsdaten des früheren Kontos eintragen.", k.Host)
			}
			if k.Tunnel != a.tunnel {
				old, err := a.client.TunnelConfig(ctx, k.Account, k.Tunnel)
				if err == nil {
					left = append(left, look(old.Ingress, nil)...)
				} else if !errors.Is(err, cloudflare.ErrNotFound) { // im eigenen Konto nicht gefunden: Den Tunnel gibt es nicht mehr
					return err
				}
			}
			if !cfSameHost(k.Zone, a.zone) {
				zone, err := a.client.ZoneByName(ctx, k.Zone)
				if err != nil {
					return err
				}
				more, err := a.client.Records(ctx, zone.ID)
				if err != nil {
					return err
				}
				left = append(left, look(nil, more)...)
			}
		}
		if len(left) > 0 {
			return warpErr(ctx, "Bei Cloudflare steht unter einem der Namen noch etwas: %s. Bitte zuerst dort entfernen.", strings.Join(uniqueStrings(left), ", "))
		}
		if err := passwordOK(); err != nil {
			return err
		}
		if err := h.warpStill(ctx, *c); err != nil {
			return err
		}
		began := false
		rest, err := h.warpUnguard(ctx, a, c.Kept, func() error {
			for i := range c.Kept {
				c.Kept[i].Cut = c.Kept[i].Mark != ""
			}
			err := h.warpSave(ctx, c)
			began = err == nil
			return err
		})
		if err != nil {
			if !began { // noch nichts geändert
				return err
			}
			return h.warpUnguardErr(ctx, a, c.Kept, err)
		}
		kept := c.Kept
		c.Host, c.Names, c.Kept, c.Rest, c.RestAt = "", nil, nil, rest, time.Time{}
		if err := h.warpSave(ctx, c); err != nil {
			return h.warpUnguardErr(ctx, a, kept, err)
		}
		return nil
	})
}

func (h *warpLane) warpRewrite(ctx context.Context) error {
	return h.warpLocked(ctx, func(ctx context.Context, c *warpState) error {
		if !c.Open() {
			return warpErr(ctx, "Der Zugang ist nicht eingeschaltet.")
		}
		return h.warpWriteAll(ctx, c)
	})
}

// warpAdd lässt eine Person zu. Ist der Zugang offen, braucht es die Bestätigung, und die Regel bei Cloudflare folgt gleich.
func (h *warpLane) warpAdd(ctx context.Context, by, id string, passwordOK func() error) error {
	if !isUUIDString(id) {
		return warpErr(ctx, "Bitte eine Person auswählen.")
	}
	return h.warpLocked(ctx, func(ctx context.Context, c *warpState) error {
		if c.Busy() {
			return warpErr(ctx, errWarpBusy.Error())
		}
		if c.Open() {
			if err := passwordOK(); err != nil {
				return err
			}
		}
		tag, err := h.db.Exec(ctx, `INSERT INTO warp_people (user_id, email, added_by)
			SELECT u.id, LOWER(TRIM(u.email)), $2::uuid FROM users u
			WHERE u.id = $1::uuid AND u.active AND NOT u.is_system_user AND u.id <> $3::uuid AND u.email LIKE '%_@_%._%'
			ON CONFLICT (user_id) DO UPDATE SET email = EXCLUDED.email, added_by = EXCLUDED.added_by, added_at = NOW()`, id, by, pdhSystemUserID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return warpErr(ctx, "Diese Person hat kein aktives Konto mit E-Mail-Adresse.")
		}
		h.warpGateForget()
		if !c.Open() {
			return nil
		}
		if err := h.warpWriteAll(ctx, c); err != nil {
			return errors.New(tr(ctxLang(ctx), "Die Person ist im PDH zugelassen, in der Zugriffsregel bei Cloudflare steht sie aber noch nicht:") + " " + plainErr(err))
		}
		return nil
	})
}

// warpRemove nimmt eine Person heraus. Im PDH gilt das sofort; die Regel bei Cloudflare folgt gleich oder beim nächsten Lauf.
func (h *warpLane) warpRemove(ctx context.Context, id string) error {
	if !isUUIDString(id) {
		return warpErr(ctx, "Bitte eine Person auswählen.")
	}
	if _, err := h.db.Exec(ctx, `DELETE FROM warp_people WHERE user_id = $1::uuid`, id); err != nil {
		return err
	}
	h.warpGateForget()
	_ = h.warpLocked(ctx, func(ctx context.Context, c *warpState) error {
		if c.Open() {
			h.warpRuleCheck(ctx, c, time.Now())
		}
		return nil
	})
	return nil
}

// loadStatWarp: Widget „Cloudflare-Geräte“ – derselbe Stand wie auf der Seite (Recht „Netzwerk“).
func loadStatWarp(h *Handler, ctx context.Context, _ string, _ WidgetInstance, _ func(string) bool) (any, error) {
	c, err := h.warpLoadE(ctx)
	if err != nil {
		return nil, err
	}
	ps, err := h.warpPeople(ctx)
	if err != nil {
		return nil, err
	}
	return warpStat(ctxLang(ctx), c, len(warpEmails(ps)), h.warpSeatMax(ctx), time.Now()), nil
}

// loadStatWarpTerms: Widget „Terminals über Cloudflare“ – derselbe Stand wie auf der Seite (Recht „Netzwerk“), ohne Namen.
func loadStatWarpTerms(h *Handler, ctx context.Context, _ string, _ WidgetInstance, _ func(string) bool) (any, error) {
	c, err := h.warpTerm().warpLoadE(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := h.warpTermRows(ctx)
	if err != nil {
		return nil, err
	}
	return warpTermStat(ctxLang(ctx), c, rows, time.Now()), nil
}

func warpTermStat(lang string, c warpState, rows []warpTermRow, now time.Time) statData {
	d := warpStat(lang, c, 0, 0, now)
	ok, soon, bad := 0, 0, 0
	for _, r := range rows {
		if r.OK(now) {
			ok++
			if r.Soon(now) {
				soon++
			}
		}
		if r.Problem() || r.Blocked.IsZero() && !r.OK(now) {
			bad++
		}
	}
	if d.Alert { // ruht
		return d
	}
	if c.Open() || ok > 0 {
		d.Sub = tr(lang, "%d Terminals freigegeben", ok)
	}
	switch {
	case bad > 0:
		d.Warn, d.Sub = true, tr(lang, "%d Terminals mit Problem", bad)
	case soon > 0:
		d.Warn, d.Sub = true, tr(lang, "%d Terminals laufen bald ab", soon)
	}
	return d
}

// warpTermView: ein Terminal in der Liste.
type warpTermView struct {
	warpTermRow
	State, Icon, Text                       string
	CanRenew, CanAgain, CanReplace, CanDrop bool
}

func (r warpTermRow) ExpiresText() string { return warpTimeText(r.Expires) }
func (r warpTermRow) SeenText() string    { return warpTimeText(r.Seen) }

func warpTermShow(lang string, r warpTermRow, now time.Time) warpTermView {
	v := warpTermView{warpTermRow: r, CanRenew: r.OK(now) && r.settled(), CanAgain: r.again(now), CanDrop: r.Stuck(),
		CanReplace: r.Blocked.IsZero() && r.Active && r.TokenID != "" && (r.Off || slices.Contains(warpTermSwap, r.Err))}
	set := func(state, icon, text string) { v.State, v.Icon, v.Text = state, icon, tr(lang, text) }
	switch {
	case !r.Blocked.IsZero():
		set("err", "ti-ban", "gesperrt, wird bei Cloudflare noch gelöscht")
		if v.CanDrop {
			set("err", "ti-ban", "gesperrt, bei Cloudflare löscht das PDH ihn nicht")
		}
		if r.Why != "" {
			v.Text += " (" + tr(lang, r.Why) + ")"
		}
	case r.TokenID == "":
		set("unknown", "ti-loader", "wird angelegt")
	case !r.Active:
		set("err", "ti-ban", "nicht mehr gekoppelt, zählt nicht")
	case r.Off:
		set("err", "ti-circle-x", "bei Cloudflare abgeschaltet, zählt nicht")
	case !now.Before(r.Expires):
		set("err", "ti-circle-x", "abgelaufen")
	case r.Waiting && r.Fetched.IsZero() && r.Version > 1:
		set("warn", "ti-hourglass", "erneuert, das Terminal hat das neue Geheimnis noch nicht abgeholt")
	case r.Waiting && r.Fetched.IsZero():
		set("warn", "ti-hourglass", "wartet darauf, dass das Terminal den Zugang abholt")
	case r.Waiting:
		set("warn", "ti-hourglass", "abgeholt, vom Terminal noch nicht bestätigt")
	case r.Soon(now):
		set("warn", "ti-alert-triangle", "läuft bald ab")
	case r.Problem():
		set("warn", "ti-alert-triangle", "eingerichtet")
	default:
		set("ok", "ti-circle-check", "eingerichtet")
	}
	if r.Soon(now) && r.Waiting && r.Active && !r.Off && now.Before(r.Expires) {
		v.Text += " · " + tr(lang, "läuft bald ab")
	}
	return v
}

// warpTermRender füllt den Teil der Seite für die Terminals. Namen sieht wie bei Personen nur, wer schalten darf.
func (h *Handler) warpTermRender(ctx context.Context, d *warpPageData, hostIn string, own bool) {
	l, lang, now := h.warpTerm(), ctxLang(ctx), time.Now()
	v := warpLaneView{Term: true, Path: d.Path, On: "terminalein", Off: "terminalaus", Check: "terminalpruefen", Rule: "terminalregel", Free: "terminalfrei",
		Can: d.Can, CanOff: d.CanOff, ReadOnly: d.ReadOnly, NeedPassword: d.NeedPassword, LoginHint: d.LoginHint, Zone: d.Zone}
	if own {
		v.HostIn = hostIn
	}
	var err error
	if v.C, err = l.warpLoadE(ctx); err != nil {
		d.Err, v.Can, v.CanOff = firstNonEmpty(d.Err, tr(lang, "Der Stand des Zugangs ist gerade nicht lesbar.")), false, false
	}
	v.Resting = v.C.Resting(now)
	if !v.C.Active() {
		v.Reserved = strings.Join(v.C.reserved(), ", ")
	}
	rows, err := h.warpTermRows(ctx)
	d.TermsErr = err != nil
	ps, _ := l.warpTermPeople(ctx, now)
	ok := warpEmails(ps)
	v.Count = len(ok)
	v.Stale = v.C.Open() && len(warpBoth(ok, v.C.Proven)) != len(ok)
	if v.Can {
		if !v.C.Active() {
			// Einen bisherigen Namen gibt es, wenn er noch dasteht oder nach dem Ausschalten freigegeben wurde
			v.NewName = (v.C.Host != "" || !v.C.ClosedAt.IsZero()) && slices.ContainsFunc(rows, func(r warpTermRow) bool {
				return r.Blocked.IsZero() && (!r.Fetched.IsZero() || !r.Confirmed.IsZero() || r.Version > 1)
			})
			v.Block = l.warpBlock(ctx, ps)
		}
		if d.TermPick, err = h.warpTermPick(ctx); err != nil {
			d.TermsErr = true
		}
		if d.TermPaired = len(d.TermPick) > 0; !d.TermPaired && err == nil && h.db != nil { // alle versorgt oder keines da?
			if err = h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM terminal_devices d JOIN users u ON u.id = d.user_id WHERE `+deviceActiveSQL+`)`).Scan(&d.TermPaired); err != nil {
				d.TermsErr = true
			}
		}
	}
	if d.CanOff { // sperren darf auch, wer nur ausschalten darf
		for _, r := range rows {
			t := warpTermShow(lang, r, now)
			ask := v.Can && !v.C.Busy()
			t.CanRenew, t.CanAgain, t.CanReplace, t.CanDrop = t.CanRenew && v.Can, t.CanAgain && ask, t.CanReplace && ask, t.CanDrop && v.Can
			d.Terms = append(d.Terms, t)
		}
	}
	d.Term = v
}

// warpTermPick: gekoppelte Terminals ohne gültigen eigenen Zugang.
func (h *Handler) warpTermPick(ctx context.Context) ([]warpPick, error) {
	if h.db == nil {
		return nil, nil
	}
	rows, err := h.db.Query(ctx, `SELECT d.id::text, d.name, COALESCE(NULLIF(TRIM(CONCAT(u.first_name, ' ', u.last_name)), ''), u.username)
		FROM terminal_devices d JOIN users u ON u.id = d.user_id
		WHERE `+deviceActiveSQL+` AND NOT EXISTS (SELECT 1 FROM warp_terminals w WHERE w.device_id = d.id AND w.blocked_at IS NULL AND w.expires_at > NOW())
		ORDER BY 2, 1 LIMIT 2000`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []warpPick
	for rows.Next() {
		var p warpPick
		if err := rows.Scan(&p.ID, &p.Name, &p.Email); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func warpStat(lang string, c warpState, people, seats int, now time.Time) statData {
	d := statData{URL: warpPath, Color: "blue", Value: tr(lang, "aus")}
	switch {
	case c.Resting(now):
		d.Value, d.Alert, d.Color, d.Sub = tr(lang, "ruht"), true, "red", tr(lang, "Zugriffsregel nicht lesbar")
	case c.Open():
		d.Value, d.Color, d.Sub = tr(lang, "an"), "green", tr(lang, "%d Personen zugelassen", people)
		if c.Seats > 0 {
			d.Sub += " · " + tr(lang, "%d von %d Plätzen belegt", c.Seats, seats)
			d.Warn = warpSeatState(c.Seats, seats) != "ok"
		}
		if c.RuleNote != "" || c.CheckBad >= 3 {
			d.Warn = true
		}
	case c.Phase == warpOpening:
		d.Value = tr(lang, "wird eingeschaltet")
	case c.Phase == warpClosing:
		d.Value, d.Warn = tr(lang, "wird abgebaut"), true
	}
	return d
}
