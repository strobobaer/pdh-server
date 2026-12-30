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
	c, err := h.warpLoadE(ctx)
	return err == nil && c.Active()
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
}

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
			d.Block = h.warpBlock(context.WithValue(ctx, langCtxKey{}, lang), people)
		}
	}
	if a, err := h.warpAccess(ctx); err == nil {
		d.Zone = a.zone
	}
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

// WarpActWeb: POST /admin/network/cloudflare-geraete/{einschalten|ausschalten|pruefen|regel|person|entfernen|plaetze}
func (h *Handler) WarpActWeb(w http.ResponseWriter, r *http.Request) {
	act := strings.TrimPrefix(r.URL.Path, warpPath+"/")
	may := h.warpMayAct(r)
	if act == "ausschalten" {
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
		notice, err = "person", h.warpAdd(ctx, getUser(r).ID, r.PostFormValue("user"), func() error { return h.warpConfirm(r) })
	case "entfernen":
		notice, err = "weg", h.warpRemove(ctx, r.PostFormValue("user"))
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
func (h *Handler) warpLocked(ctx context.Context, fn func(ctx context.Context, c *warpState) error) error {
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
func (h *Handler) warpCheckNow(ctx context.Context) error {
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
		h.warpListNote(ctx, c, now)
		h.warpRestNote(ctx, c, now)
		if c.Open() && c.RuleErr != "" {
			return errors.New(c.RuleErr)
		}
		return nil
	})
}

// warpWriteAll (unter warpMu) schreibt die ganze Personenliste des PDH in die Zugriffsregel.
func (h *Handler) warpWriteAll(ctx context.Context, c *warpState) error {
	ps, err := h.warpPeople(ctx)
	if err != nil {
		return warpErr(ctx, "Die zugelassenen Personen sind gerade nicht lesbar.")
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
	return h.warpWriteRule(ctx, a, c, warpEmails(ps))
}

// warpRelease gibt die reservierten Namen eines ausgeschalteten Zugangs frei und entfernt bei Cloudflare die Anwendungen und Regeln,
// die bis dahin davor stehen. Dafür muss das PDH bei Cloudflare nachsehen können: im Konto und in der Domain, in denen sie angelegt
// sind, im Tunnel von damals und im jetzigen. Steht unter einem der Namen noch ein Ziel oder DNS-Eintrag, bleibt alles, wie es ist.
func (h *Handler) warpRelease(ctx context.Context, passwordOK func() error) error {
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

func (h *Handler) warpRewrite(ctx context.Context) error {
	return h.warpLocked(ctx, func(ctx context.Context, c *warpState) error {
		if !c.Open() {
			return warpErr(ctx, "Der Zugang ist nicht eingeschaltet.")
		}
		return h.warpWriteAll(ctx, c)
	})
}

// warpAdd lässt eine Person zu. Ist der Zugang offen, braucht es die Bestätigung, und die Regel bei Cloudflare folgt gleich.
func (h *Handler) warpAdd(ctx context.Context, by, id string, passwordOK func() error) error {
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
func (h *Handler) warpRemove(ctx context.Context, id string) error {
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
