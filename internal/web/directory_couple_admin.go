package web

// Kopplung mit domainctl: Knöpfe, Zeiten und Anzeige unter Verwaltung → Abgleich mit domainctl. Koppeln, lösen und
// allein löschen nur als Administrator mit nachgewiesenem zweiten Faktor – geprüft am Server, nicht nur in der Anzeige.

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// dirDeviceView: ein Gerät auf der Seite.
type dirDeviceView struct {
	Name, State, LastOK string
	OK, Main, DomainBad bool
}

// DirectoryPairData: der Teil „Kopplung“ der Seite.
type DirectoryPairData struct {
	Coupled             bool
	CoupledAt, Device   string
	MayPair             bool
	Code                string // nur für Personen, die koppeln dürfen
	CodeRest            int
	WindowOpen          bool
	Seen                string // Fingerabdruck zum Vergleichen (nach „unklar“)
	ReleaseRest         int    // im PDH bestätigt, warte auf domainctl
	WantRest            int    // domainctl möchte lösen
	Devices             []dirDeviceView
	MainMissing         bool
	LastAlive, Silent   string
	Warned              bool
	TicketID            string
	WarnN, TicketN      int
	WarnHours, TickHour bool
	Watch               string // Zustand für die Abfrage der Seite; "" = nicht nachsehen
}

// directoryMayPair: Administrator, eigene Anmeldung mit zweitem Faktor und selbst eingerichtet – dieselbe Regel wie
// beim Einschalten der Zwei-Faktor-Anmeldung (twofa_page.go).
func (h *Handler) directoryMayPair(r *http.Request) bool {
	u, _, own := h.twoFactorActor(r)
	if !own || !h.actorIsAdmin(r) || !tfaIsFull(r.Context(), u.ID) {
		return false
	}
	active, err := h.totpActive(r.Context(), u.ID)
	return err == nil && active
}

func splitMinutes(m int) (n int, hours bool) {
	if m%60 == 0 {
		return m / 60, true
	}
	return m, false
}

func (h *Handler) directoryPairData(r *http.Request) (d DirectoryPairData) {
	ctx, now := r.Context(), time.Now()
	st, err := h.directoryCoupling(ctx, h.db)
	if err != nil {
		componentLog("domainctl").Error().Err(err).Msg("kopplung lesen")
		return d
	}
	warn, ticket := h.directoryTimes(ctx)
	d.WarnN, d.WarnHours = splitMinutes(warn)
	d.TicketN, d.TickHour = splitMinutes(ticket)
	d.MayPair = h.directoryMayPair(r)
	d.Coupled, d.Device = st.Coupled(), st.Device
	h.dir.mu.Lock()
	code, _ := h.dir.windowLocked(now)
	d.WindowOpen = code != "" && !d.Coupled
	if d.WindowOpen {
		d.CodeRest = secondsLeft(h.dir.until, now)
		if d.MayPair {
			d.Code, d.Seen = directoryCodeShow(code), h.dir.seen
		}
	}
	if d.Coupled {
		d.ReleaseRest, d.WantRest = secondsLeft(h.dir.releaseUntil, now), secondsLeft(h.dir.wantUntil, now)
	}
	h.dir.mu.Unlock()
	if d.Coupled {
		d.CoupledAt, d.LastAlive = dirTime(st.CoupledAt), dirTime(st.LastAlive)
		if st.Silent >= 2*time.Minute {
			d.Silent = directorySpanIn(h.requestLang(r), st.Silent)
		}
		d.Warned, d.TicketID = st.WarnedAt != nil, st.TicketID
		devs, err := h.directoryDeviceRows(ctx, h.db)
		if err != nil {
			componentLog("domainctl").Error().Err(err).Msg("geräte lesen")
		}
		d.MainMissing = directoryMainMissing(devs)
		for _, x := range devs {
			d.Devices = append(d.Devices, dirDeviceView{Name: x.Name, State: dirStateText[x.State], LastOK: dirTime(x.LastOK),
				OK: x.State == dirOK, Main: x.Main, DomainBad: x.State == dirOK && !x.Domain})
		}
	}
	if d.Coupled || d.WindowOpen {
		d.Watch = d.watchState()
	}
	return d
}

// watchState fasst zusammen, was die Seite neu laden lässt (ohne Code und ohne Restzeiten).
func (d DirectoryPairData) watchState() string {
	var devs []string
	for _, x := range d.Devices {
		devs = append(devs, x.Name+"="+x.State)
	}
	return sha256Hex([]byte(fmt.Sprint(d.Coupled, d.CoupledAt, d.WindowOpen, d.Seen, d.ReleaseRest > 0, d.WantRest > 0, d.Warned, d.TicketID, d.MainMissing, devs)))[:16]
}

// DirectoryAdminState: GET /admin/domainctl/stand – hat sich an der Kopplung etwas geändert?
func (h *Handler) DirectoryAdminState(w http.ResponseWriter, r *http.Request) {
	if !h.mayDirectoryAdmin(w, r) {
		return
	}
	directoryJSON(w, http.StatusOK, map[string]string{"stand": h.directoryPairData(r).Watch})
}

var directoryErrs = map[string]string{
	"gekoppelt":   "Das PDH ist schon gekoppelt. Nichts geändert.",
	"ungekoppelt": "Es besteht keine Kopplung. Nichts geändert.",
	"lebt":        "domainctl antwortet noch. Bitte die Kopplung gemeinsam lösen.",
	"aus":         "Die Schnittstelle ist ausgeschaltet. Zum gemeinsamen Lösen bitte erst einschalten.",
	"zeiten":      "Erlaubt sind 5 Minuten bis 4 Tage (96 Stunden), und das Ticket darf nicht vor der Warnung kommen.",
}

// directoryPairAction führt die Knöpfe der Kopplung aus. known = false: keine Aktion der Kopplung.
func (h *Handler) directoryPairAction(w http.ResponseWriter, r *http.Request, action string) (known bool) {
	ctx, now, log := r.Context(), time.Now(), componentLog("domainctl")
	back := func(key, value string) {
		http.Redirect(w, r, "/admin/domainctl?"+key+"="+url.QueryEscape(value), http.StatusSeeOther)
	}
	broken := func(err error, what string) {
		log.Error().Err(err).Msg(what)
		http.Error(w, "Das hat nicht geklappt. Bitte erneut versuchen.", http.StatusInternalServerError)
	}
	switch action {
	case "pair", "release", "drop":
		if !h.directoryMayPair(r) {
			log.Warn().Str("von", getUser(r).ID).Str("aktion", action).Msg("kopplung: ohne administrator mit zwei-faktor abgelehnt")
			http.Error(w, "Das darf nur ein Administrator, der mit Zwei-Faktor angemeldet ist.", http.StatusForbidden)
			return true
		}
	case "pair-cancel", "release-cancel", "times":
	default:
		return false
	}
	if h.MaintLocked() {
		http.Error(w, "Während einer Wartung wird nichts geändert", http.StatusConflict)
		return true
	}
	st, err := h.directoryCoupling(ctx, h.db)
	if err != nil {
		broken(err, "kopplung lesen")
		return true
	}
	by := getUser(r).ID
	switch action {
	case "pair":
		if st.Coupled() {
			back("err", "gekoppelt")
			return true
		}
		code, err := newDirectoryCode()
		if err != nil {
			broken(err, "code erzeugen")
			return true
		}
		h.dir.open(code, now)
		log.Info().Str("von", by).Msg("koppeln aktiviert (120 s)")
		back("note", "fenster")
	case "pair-cancel":
		h.dir.close()
		log.Info().Str("von", by).Msg("koppeln abgebrochen")
		back("note", "abgebrochen")
	case "release":
		switch {
		case !st.Coupled():
			back("err", "ungekoppelt")
		case !h.directoryOn(ctx):
			back("err", "aus")
		default:
			h.dir.mu.Lock()
			h.dir.releaseUntil = now.Add(directoryPairFor)
			h.dir.mu.Unlock()
			log.Info().Str("von", by).Msg("lösen bestätigt (120 s)")
			back("note", "loesen")
		}
	case "release-cancel":
		h.dir.mu.Lock()
		h.dir.releaseUntil = time.Time{}
		h.dir.mu.Unlock()
		log.Info().Str("von", by).Msg("lösen zurückgenommen")
		back("note", "abgebrochen")
	case "drop":
		if !st.Coupled() {
			back("err", "ungekoppelt")
			return true
		}
		alive, err := h.directoryAnswersNow(ctx, st)
		if err != nil {
			broken(err, "geräte fragen")
			return true
		}
		if alive {
			back("err", "lebt")
			return true
		}
		if err := h.directoryUncouple(ctx, false, "Die Kopplung wurde im PDH allein gelöscht ("+ssoActorName(getUser(r))+")."); err != nil {
			broken(err, "kopplung löschen")
			return true
		}
		h.dir.mu.Lock()
		h.dir.releaseUntil, h.dir.wantUntil = time.Time{}, time.Time{}
		h.dir.mu.Unlock()
		log.Warn().Str("von", by).Msg("kopplung allein gelöscht")
		back("note", "geloescht")
	case "times":
		warn, ok1 := formMinutes(r, "warn")
		ticket, ok2 := formMinutes(r, "ticket")
		if !ok1 || !ok2 || directoryTimesOK(warn, ticket) != nil {
			back("err", "zeiten")
			return true
		}
		err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
			if err := putSetting(ctx, tx, keyDirectoryWarnMin, strconv.Itoa(warn)); err != nil {
				return err
			}
			return putSetting(ctx, tx, keyDirectoryTicketMin, strconv.Itoa(ticket))
		})
		if err != nil {
			broken(err, "zeiten speichern")
			return true
		}
		log.Info().Str("von", by).Int("warnung", warn).Int("ticket", ticket).Msg("zeiten der ausfallwarnung geändert")
		back("note", "zeiten")
	}
	return true
}

// formMinutes: Zahl <name>_n in der Einheit <name>_u (min, h).
func formMinutes(r *http.Request, name string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue(name + "_n")))
	if err != nil || n < 1 || n > directorySilentMax {
		return 0, false
	}
	if r.PostFormValue(name+"_u") == "h" {
		n *= 60
	}
	return n, true
}

// directoryAnswersNow: Antwortet domainctl in diesem Moment? Nicht erreichbar, anderes Zertifikat, 401 und 404 heißen
// nein, alles andere ja. Ohne Geräteliste zählt eine gültige Anfrage aus den letzten Minuten.
func (h *Handler) directoryAnswersNow(ctx context.Context, st directoryCoupling) (bool, error) {
	devs, err := h.directoryDeviceRows(ctx, h.db)
	if err != nil {
		return false, err
	}
	if len(devs) == 0 {
		return h.dir.alive.Load() || (st.Silent < 3*time.Minute && st.LastAlive != nil && st.CoupledAt != nil &&
			st.LastAlive.After(*st.CoupledAt) && time.Since(*st.LastAlive) < 3*time.Minute), nil
	}
	key, err := decryptSecret(h.directoryPeerKey(), st.PeerEnc)
	if err != nil {
		componentLog("domainctl").Error().Err(err).Msg("schlüssel für die geräte nicht lesbar")
		key = "" // dann lehnt ein lebendes Gerät ab wie bei einer Neuinstallation
	}
	for _, p := range h.directoryProbeAll(ctx, devs, key) {
		switch p.State {
		case dirGone, dirOtherCert, dirDenied, dirUncoupled:
		default:
			return true, nil
		}
	}
	return false, nil
}
