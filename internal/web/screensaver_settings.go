package web

// Bildschirmschoner: Firmeneinstellung, Karte unter Verwaltung → Gestaltung mit Profilen und Geräten und der
// Eintrag "saver" im Datenblock pdh-boot (Aufgabe 5 von Weg 1).
//
// Die Einstellung liegt in app_settings (screensaver.*) und wird je Server 60 s zwischengespeichert: saverBootFor
// läuft bei jedem Seitenaufruf und fragt die Datenbank nur über diesen Zwischenspeicher. Ist die Einstellung nicht
// lesbar, bleibt der Schoner aus (im Zweifel aus); der Seitenaufruf scheitert nie daran. Am anderen Server des
// Verbunds gilt eine Änderung deshalb erst nach bis zu 60 s.
// Geändert wird nur mit system.ui_defaults überall (Handler und Rechte-Sperre, gateEverywhere); am Spiegel und in
// der Wartung sperrt MirrorMiddleware die Schreibwege.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

const (
	keySaverOn   = "screensaver.on"
	keySaverIdle = "screensaver.idle_minutes"
	keySaverLock = "screensaver.lock_minutes"
	keySaverPass = "screensaver.pass_hours"
	keySaverWake = "screensaver.wake"
	keySaverJump = "screensaver.jump_minutes"

	saverCacheTTL    = 60 * time.Second
	saverCacheErrTTL = 10 * time.Second // nach einem Lesefehler: aus, bald neu versuchen
	// saverSettingsRef: ref_id der Firmeneinstellung im Verlauf (es gibt sie nur einmal)
	saverSettingsRef = "00000000-0000-0000-0000-000000000000"
	saverCardTarget  = "/admin/gestaltung?schoner=gespeichert#schoner"
)

var saverSettingKeys = []string{keySaverOn, keySaverIdle, keySaverLock, keySaverPass, keySaverWake, keySaverJump}

type saverSettings struct {
	On        bool
	IdleMin   int  // 1–120, Vorgabe 10
	LockMin   int  // 5–480, Vorgabe 60
	PassHours int  // 1–24, Vorgabe 12
	Wake      bool // Vorgabe true
	JumpMin   int  // 0–119, Vorgabe 0 = kein Rücksprung vor dem Schoner
}

// saverBoot: Eintrag "saver" in pdh-boot (pdh-saver.js).
type saverBoot struct {
	On   bool `json:"on"`
	Idle int  `json:"idle"` // Sekunden = min(Wartezeit, Auto-Logout)
	Wake bool `json:"wake"`
	Lock int  `json:"lock"`           // Sekunden
	Jump int  `json:"jump,omitempty"` // Sekunden bis zum Rücksprung vor dem Schoner (Ziel: idleTarget); fehlt = keiner
}

// saverLimit: Grenzen und Vorgabe einer Zahl der Einstellung.
type saverLimit struct {
	key           string
	def, min, max int
	label         string // Fehlertext beim Speichern
}

var (
	saverIdleLimit = saverLimit{keySaverIdle, 10, 1, 120, "Wartezeit: 1 bis 120 Minuten."}
	saverLockLimit = saverLimit{keySaverLock, 60, 5, 480, "Sperre hält höchstens: 5 bis 480 Minuten."}
	saverPassLimit = saverLimit{keySaverPass, 12, 1, 24, "Ausweis gilt höchstens: 1 bis 24 Stunden."}
	saverJumpLimit = saverLimit{keySaverJump, 0, 0, 119, "Rücksprung vorher: 0 bis 119 Minuten (0 = aus)."}
)

// read: unbekannt oder leer → Vorgabe, sonst auf die Grenzen geklemmt.
func (l saverLimit) read(v string) int {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return l.def
	}
	return min(max(n, l.min), l.max)
}

func parseSaverSettings(get func(string) string) saverSettings {
	on, _ := strconv.ParseBool(strings.TrimSpace(get(keySaverOn))) // unbekannt = aus
	wake, err := strconv.ParseBool(strings.TrimSpace(get(keySaverWake)))
	if err != nil {
		wake = true
	}
	return saverSettings{On: on, Wake: wake, IdleMin: saverIdleLimit.read(get(keySaverIdle)),
		LockMin: saverLockLimit.read(get(keySaverLock)), PassHours: saverPassLimit.read(get(keySaverPass)),
		JumpMin: saverJumpLimit.read(get(keySaverJump))}
}

// values: die Einstellung als Einträge in app_settings.
func (s saverSettings) values() map[string]string {
	return map[string]string{keySaverOn: strconv.FormatBool(s.On), keySaverIdle: strconv.Itoa(s.IdleMin),
		keySaverLock: strconv.Itoa(s.LockMin), keySaverPass: strconv.Itoa(s.PassHours), keySaverWake: strconv.FormatBool(s.Wake),
		keySaverJump: strconv.Itoa(s.JumpMin)}
}

// summary: Klartext für den Verlauf.
func (s saverSettings) summary() string {
	state, wake := "aus", "Bildschirm nicht wach halten"
	if s.On {
		state = "an"
	}
	if s.Wake {
		wake = "Bildschirm wach halten"
	}
	jump := ""
	if s.JumpMin > 0 {
		jump = fmt.Sprintf(", Rücksprung nach %d min", s.JumpMin)
	}
	return fmt.Sprintf("%s, Wartezeit %d min%s, Sperre höchstens %d min, Ausweis höchstens %d h, %s", state, s.IdleMin, jump, s.LockMin, s.PassHours, wake)
}

// saverSettingsCache: Zwischenspeicher der Einstellung je Server. gen zählt jedes set/clear: Ein Leser merkt sich
// den Stand vor dem Lesen (begin) und legt sein Ergebnis nur ab, wenn sich seitdem nichts geändert hat (putIf) –
// sonst schriebe ein Leser von vor dem Speichern den alten Stand für 60 s zurück.
type saverSettingsCache struct {
	mu  sync.Mutex
	val saverSettings
	exp time.Time
	ok  bool
	gen uint64
}

func (c *saverSettingsCache) put(s saverSettings, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.val, c.exp, c.ok = s, time.Now().Add(ttl), true
	c.gen++
}

// set: Wert für 60 s (nach dem Speichern und in Tests).
func (c *saverSettingsCache) set(s saverSettings) { c.put(s, saverCacheTTL) }

func (c *saverSettingsCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ok = false
	c.gen++
}

// begin: Stand vor dem Lesen aus der Datenbank.
func (c *saverSettingsCache) begin() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen
}

// putIf: ablegen, nur wenn seit begin niemand gespeichert oder geleert hat.
func (c *saverSettingsCache) putIf(gen uint64, s saverSettings, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != gen {
		return
	}
	c.val, c.exp, c.ok = s, time.Now().Add(ttl), true
	c.gen++
}

func (c *saverSettingsCache) get() (saverSettings, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.ok || time.Now().After(c.exp) {
		return saverSettings{}, false
	}
	return c.val, true
}

// saverQuerier: Pool oder Transaktion.
type saverQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// saverRowQuerier: Pool oder Transaktion (Rechteprüfung beim Umhängen eines Profils unter der Zeilensperre).
type saverRowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// readSaverSettings: die gespeicherte Einstellung (fehlende Einträge = Vorgabe); Fehler werden gemeldet, nie als Vorgabe.
func readSaverSettings(ctx context.Context, q saverQuerier) (saverSettings, error) {
	rows, err := q.Query(ctx, `SELECT key, value FROM app_settings WHERE key = ANY($1)`, saverSettingKeys)
	if err != nil {
		return saverSettings{}, err
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return saverSettings{}, err
		}
		m[k] = v
	}
	if err := rows.Err(); err != nil {
		return saverSettings{}, err
	}
	return parseSaverSettings(func(k string) string { return m[k] }), nil
}

// currentSaverSettings: die Einstellung aus dem Zwischenspeicher (60 s). Ist sie nicht lesbar, gilt „aus“.
func (h *Handler) currentSaverSettings(ctx context.Context) saverSettings {
	if s, ok := h.saverCache.get(); ok {
		return s
	}
	off := parseSaverSettings(func(string) string { return "" })
	gen := h.saverCache.begin()
	read := h.saverReadFn
	if read == nil {
		if h.db == nil {
			h.saverCache.putIf(gen, off, saverCacheErrTTL)
			return off
		}
		read = func(ctx context.Context) (saverSettings, error) { return readSaverSettings(ctx, h.db) }
	}
	// Ein abgebrochener Seitenaufruf soll den Schoner nicht für alle ausschalten.
	qctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	s, err := read(qctx)
	if err != nil {
		componentLog("schoner").Error().Err(err).Msg("einstellung lesen – schoner bleibt aus")
		h.saverCache.putIf(gen, off, saverCacheErrTTL)
		return off
	}
	h.saverCache.putIf(gen, s, saverCacheTTL)
	return s
}

// saverPathOff: Seiten, auf denen der Schoner nie anspringt (Leitstand klassisch, Terminals).
func saverPathOff(path string) bool {
	seg, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	return seg == "global" || seg == "terminal"
}

// saverBootFor: Eintrag "saver" für pdh-boot. Aus ohne Einstellung, für Gäste und Systembenutzer, in Kurzsitzungen,
// auf dem Leitstand, in Druckansichten und unter /global und /terminal. Die Wartezeit ist höchstens der Auto-Logout.
func (h *Handler) saverBootFor(r *http.Request, d *BaseData) saverBoot {
	u := getUser(r)
	if u == nil || u.ID == "" || u.IsSystemUser || d.IsSystemUser || d.IsOverrideSession || d.IsBoardVisit ||
		d.Page == "leitstand" || r.URL.Query().Get("print") == "1" || saverPathOff(r.URL.Path) {
		return saverBoot{}
	}
	s := h.currentSaverSettings(r.Context())
	if !saverChoiceOn(s.On, h.ownAreaPrefs(r.Context(), u.ID).Saver) {
		return saverBoot{}
	}
	idle := s.IdleMin * 60
	if d.IdleTimeoutMinutes > 0 {
		idle = min(idle, d.IdleTimeoutMinutes*60)
	}
	b := saverBoot{On: true, Idle: idle, Wake: s.Wake, Lock: s.LockMin * 60}
	// Rücksprung vorher nur mit Ziel (start_page.go) und nur, wenn er vor dem Schoner liegt. Die Zeit des Schoners
	// läuft über den Sprung weiter (pdh-saver.js). Im klassischen Rahmen nie zum Leitstand: Die Seite dort lädt
	// pdh-saver.js nicht, der Schoner käme nicht mehr.
	if d.IdleTarget != "" && s.JumpMin*60 < idle && (d.NewFrame || d.IdleTarget != "/leitstand") {
		b.Jump = s.JumpMin * 60
	}
	return b
}

// ── Karte unter Verwaltung → Gestaltung ──────────────────────

type saverDeptOption struct{ ID, Name string }

type saverDeviceRow struct {
	ID, Name, ProfileID string
	LastSeen            string // "" = noch nie
}

// saverCardData: Karte „Bildschirmschoner“ (widgets/screensaver_card.gohtml).
type saverCardData struct {
	CanEdit     bool // system.ui_defaults überall
	LoadErr     bool
	Saved       bool
	Settings    saverSettings
	Profiles    []saverProfile
	Departments []saverDeptOption
	Devices     []saverDeviceRow
}

func (h *Handler) saverCard(r *http.Request) saverCardData {
	c := saverCardData{CanEdit: h.hasPermEverywhere(r, permUIDefaults), Saved: r.URL.Query().Get("schoner") == "gespeichert"}
	if h.db == nil {
		c.LoadErr = true
		return c
	}
	ctx, lg := r.Context(), componentLog("schoner")
	var err error
	if c.Settings, err = readSaverSettings(ctx, h.db); err != nil {
		lg.Error().Err(err).Msg("einstellung lesen")
		c.LoadErr = true
		return c
	}
	if c.Profiles, err = h.listSaverProfiles(ctx); err != nil {
		lg.Error().Err(err).Msg("profile lesen")
		c.LoadErr = true
		return c
	}
	// aktive Abteilungen und die der Profile (auch wenn inzwischen inaktiv – sonst ginge sie beim Speichern verloren)
	rows, err := h.db.Query(ctx, `SELECT id::text, name FROM departments
		WHERE active OR id IN (SELECT department_id FROM screensaver_profiles WHERE department_id IS NOT NULL) ORDER BY lower(name)`)
	if err == nil {
		for rows.Next() {
			var o saverDeptOption
			if err = rows.Scan(&o.ID, &o.Name); err != nil {
				break
			}
			c.Departments = append(c.Departments, o)
		}
		rows.Close()
		if err == nil {
			err = rows.Err()
		}
	}
	if err != nil {
		lg.Error().Err(err).Msg("abteilungen lesen")
		c.LoadErr = true
		return c
	}
	rows, err = h.db.Query(ctx, `SELECT id::text, name, profile_id::text, last_seen_at FROM screensaver_devices ORDER BY lower(name), id`)
	if err == nil {
		for rows.Next() {
			var d saverDeviceRow
			var seen *time.Time
			if err = rows.Scan(&d.ID, &d.Name, &d.ProfileID, &seen); err != nil {
				break
			}
			if seen != nil {
				d.LastSeen = seen.In(time.Local).Format("02.01.2006 15:04")
			}
			c.Devices = append(c.Devices, d)
		}
		rows.Close()
		if err == nil {
			err = rows.Err()
		}
	}
	if err != nil {
		lg.Error().Err(err).Msg("geräte lesen")
		c.LoadErr = true
	}
	return c
}

// ── Schreibwege der Karte ─────────────────────────────────────

// saverDone: zurück zur Karte (htmx: ganze Seite neu laden).
func saverDone(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Redirect", saverCardTarget)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, saverCardTarget, http.StatusSeeOther)
}

// saverFail: Ablehnung mit Satz für die Statusleiste (X-PDH-Error) und als Text.
func saverFail(w http.ResponseWriter, status int, msg string) {
	setErrHead(w, msg)
	http.Error(w, msg, status)
}

// saverAdminAllowed: system.ui_defaults überall (wie die Rechte-Sperre), sonst 403.
func (h *Handler) saverAdminAllowed(w http.ResponseWriter, r *http.Request) bool {
	if !h.hasPermEverywhere(r, permUIDefaults) {
		saverFail(w, http.StatusForbidden, "Keine Berechtigung: dafür brauchst du das Recht „Oberfläche: Vorgaben für Firma und Rollen“ für alle Abteilungen.")
		return false
	}
	if h.db == nil {
		saverFail(w, http.StatusServiceUnavailable, "Die Datenbank ist gerade nicht erreichbar.")
		return false
	}
	return true
}

// saverChanged: Einstellung, Profil oder Gerät geändert – Zwischenspeicher leeren (der der Folien hängt in
// saverSlidesChanged).
func (h *Handler) saverChanged() {
	h.saverCache.clear()
	h.saverSlidesChanged()
}

// SaverSettingsSave: POST /admin/gestaltung/schoner – on=1, idle_minutes, jump_minutes, lock_minutes, pass_hours, wake=1.
// Fehlende Zahlen bleiben, wie sie sind; ungültige lehnt der Server ab (400), gespeichert wird dann nichts.
func (h *Handler) SaverSettingsSave(w http.ResponseWriter, r *http.Request) {
	if !h.saverAdminAllowed(w, r) {
		return
	}
	if err := r.ParseForm(); err != nil {
		saverFail(w, http.StatusBadRequest, "Das Formular konnte nicht gelesen werden.")
		return
	}
	ctx, lg := r.Context(), componentLog("schoner")
	tx, err := h.db.Begin(ctx)
	if err != nil {
		lg.Error().Err(err).Msg("einstellung speichern")
		saverFail(w, http.StatusInternalServerError, "Die Einstellung konnte nicht gespeichert werden.")
		return
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	// gleichzeitiges Speichern nacheinander, damit der Verlauf den richtigen Vorher-Stand nennt
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('screensaver.settings'))`); err != nil {
		lg.Error().Err(err).Msg("einstellung sperren")
		saverFail(w, http.StatusInternalServerError, "Die Einstellung konnte nicht gespeichert werden.")
		return
	}
	cur, err := readSaverSettings(ctx, tx)
	if err != nil {
		lg.Error().Err(err).Msg("einstellung lesen")
		saverFail(w, http.StatusInternalServerError, "Die Einstellung konnte nicht gelesen werden.")
		return
	}
	next := cur
	next.On = r.PostFormValue("on") == "1"
	next.Wake = r.PostFormValue("wake") == "1"
	for _, f := range []struct {
		l   saverLimit
		dst *int
	}{{saverIdleLimit, &next.IdleMin}, {saverLockLimit, &next.LockMin}, {saverPassLimit, &next.PassHours}, {saverJumpLimit, &next.JumpMin}} {
		v := strings.TrimSpace(r.PostFormValue(strings.TrimPrefix(f.l.key, "screensaver.")))
		if v == "" {
			continue
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < f.l.min || n > f.l.max {
			saverFail(w, http.StatusBadRequest, f.l.label)
			return
		}
		*f.dst = n
	}
	if next.JumpMin >= next.IdleMin {
		saverFail(w, http.StatusBadRequest, "Der Rücksprung muss vor dem Bildschirmschoner kommen: eine kürzere Zeit als die Wartezeit eintragen.")
		return
	}
	for k, v := range next.values() {
		if _, err := tx.Exec(ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, NOW())
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`, k, v); err != nil {
			lg.Error().Err(err).Msg("einstellung speichern")
			saverFail(w, http.StatusInternalServerError, "Die Einstellung konnte nicht gespeichert werden.")
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		lg.Error().Err(err).Msg("einstellung speichern")
		saverFail(w, http.StatusInternalServerError, "Die Einstellung konnte nicht gespeichert werden.")
		return
	}
	h.saverChanged()
	// Nur leeren: Ein gleichzeitiges zweites Speichern kann schon danach festgeschrieben sein – der nächste Aufruf
	// liest den Stand der Datenbank statt den dieses Aufrufs.
	h.saverCache.clear()
	if next != cur {
		h.addHistory(ctx, "screensaver", saverSettingsRef, "updated", "", cur.summary(), next.summary(),
			"Einstellung des Bildschirmschoners geändert", getUser(r).ID)
	}
	saverDone(w, r)
}

// saverProfileFail: Fehler beim Anlegen, Ändern oder Löschen eines Profils als Antwort (nie der Wortlaut der Datenbank).
func saverProfileFail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		saverFail(w, http.StatusNotFound, "Profil nicht gefunden.")
	case errors.Is(err, errSaverName), errors.Is(err, errSaverDept), errors.Is(err, errSaverDeptInactive):
		saverFail(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, errSaverGrant):
		saverFail(w, http.StatusForbidden, err.Error())
	case errors.Is(err, errSaverNameTaken), errors.Is(err, errSaverDefault), errors.Is(err, errSaverDefaultDept):
		saverFail(w, http.StatusConflict, err.Error())
	default:
		componentLog("schoner").Error().Err(err).Msg("profil speichern")
		saverFail(w, http.StatusInternalServerError, "Das Profil konnte nicht gespeichert werden.")
	}
}

var (
	errSaverDeptInactive = errors.New("Diese Abteilung ist deaktiviert – bitte eine aktive Abteilung wählen.")
	errSaverGrant        = errors.New("Ein Profil kann nur eine Abteilung bekommen, in der du die Ansichtsrechte selbst vergeben darfst (Störungen, Tickets, Rüstzeiten, Stillstände, Schichten, Wartung, Aufgaben, Projekte und Statistik ansehen).")
)

// saverDeptAllowed: Prüfung einer neuen Abteilung eines Profils. Sie muss aktiv sein, und die Person muss jedes
// Ansichtsrecht, das der Schoner-Benutzer dort bekommt (saverViewPerms), selbst dort vergeben dürfen – wie in
// „Rollen & Rechte“ (mayGrantIn; Administratoren immer). Ein Profil ohne Abteilung bekommt keine Rechte und braucht
// die Prüfung nicht.
func (h *Handler) saverDeptAllowed(r *http.Request) func(q saverRowQuerier, dept string) error {
	return func(q saverRowQuerier, dept string) error {
		var active bool
		err := q.QueryRow(r.Context(), `SELECT active FROM departments WHERE id = $1::uuid`, dept).Scan(&active)
		if errors.Is(err, pgx.ErrNoRows) {
			return errSaverDept
		} else if err != nil {
			return err
		}
		if !active {
			return errSaverDeptInactive
		}
		for _, k := range saverViewPerms {
			if !h.mayGrantIn(r, k, dept) {
				return errSaverGrant
			}
		}
		return nil
	}
}

// SaverProfileSave: POST /admin/gestaltung/schoner/profil – id (leer = neu), name, department_id. Eine mitgeschickte
// Abteilung am Vorgabe-Profil lehnt updateSaverProfile ab (errSaverDefaultDept, 409). Eine neue Abteilung prüft
// saverDeptAllowed (400 bzw. 403), beim Ändern unter der Zeilensperre des Profils.
func (h *Handler) SaverProfileSave(w http.ResponseWriter, r *http.Request) {
	if !h.saverAdminAllowed(w, r) {
		return
	}
	if err := r.ParseForm(); err != nil {
		saverFail(w, http.StatusBadRequest, "Das Formular konnte nicht gelesen werden.")
		return
	}
	dept := strings.TrimSpace(r.PostFormValue("department_id"))
	if dept != "" {
		d, ok := saverNormID(dept)
		if !ok {
			saverFail(w, http.StatusBadRequest, errSaverDept.Error())
			return
		}
		dept = d
	}
	name, uid, allow := r.PostFormValue("name"), getUser(r).ID, h.saverDeptAllowed(r)
	var err error
	if id := strings.TrimSpace(r.PostFormValue("id")); id == "" {
		if dept != "" {
			err = allow(h.db, dept)
		}
		if err == nil {
			_, err = h.createSaverProfile(r.Context(), name, dept, uid)
		}
	} else if nid, ok := saverNormID(id); !ok {
		err = pgx.ErrNoRows
	} else {
		err = h.updateSaverProfileChecked(r.Context(), nid, name, dept, uid, allow)
	}
	if err != nil {
		saverProfileFail(w, err)
		return
	}
	h.saverChanged()
	saverDone(w, r)
}

// SaverProfileDelete: POST /admin/gestaltung/schoner/profil/{id}/delete – Geräte gehen auf die Vorgabe, der
// Schoner-Benutzer wird deaktiviert (deleteSaverProfile). Die Vorgabe lässt sich nicht löschen (409).
func (h *Handler) SaverProfileDelete(w http.ResponseWriter, r *http.Request) {
	if !h.saverAdminAllowed(w, r) {
		return
	}
	id, ok := saverNormID(chi.URLParam(r, "id"))
	if !ok {
		saverFail(w, http.StatusNotFound, "Profil nicht gefunden.")
		return
	}
	if err := h.deleteSaverProfile(r.Context(), id, getUser(r).ID); err != nil {
		saverProfileFail(w, err)
		return
	}
	h.saverChanged()
	saverDone(w, r)
}

// SaverDeviceAdminSave: POST /admin/gestaltung/schoner/geraet/{id} – profile_id: Gerät einem anderen Profil zuordnen.
func (h *Handler) SaverDeviceAdminSave(w http.ResponseWriter, r *http.Request) {
	if !h.saverAdminAllowed(w, r) {
		return
	}
	if err := r.ParseForm(); err != nil {
		saverFail(w, http.StatusBadRequest, "Das Formular konnte nicht gelesen werden.")
		return
	}
	id, ok := saverNormID(chi.URLParam(r, "id"))
	if !ok {
		saverFail(w, http.StatusNotFound, "Gerät nicht gefunden.")
		return
	}
	pid, ok := saverNormID(r.PostFormValue("profile_id"))
	if !ok {
		saverFail(w, http.StatusNotFound, "Profil nicht gefunden.")
		return
	}
	ctx, lg := r.Context(), componentLog("schoner")
	fail := func(err error) {
		lg.Error().Err(err).Msg("gerät zuordnen")
		saverFail(w, http.StatusInternalServerError, "Das Gerät konnte nicht zugeordnet werden.")
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		fail(err)
		return
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	var devName, oldPID, oldProfile, newProfile string
	err = tx.QueryRow(ctx, `SELECT d.name, d.profile_id::text, p.name FROM screensaver_devices d
		JOIN screensaver_profiles p ON p.id = d.profile_id WHERE d.id = $1::uuid FOR UPDATE OF d`, id).Scan(&devName, &oldPID, &oldProfile)
	if errors.Is(err, pgx.ErrNoRows) {
		saverFail(w, http.StatusNotFound, "Gerät nicht gefunden.")
		return
	} else if err != nil {
		fail(err)
		return
	}
	// FOR SHARE: das Profil kann bis zum Ende nicht gelöscht werden
	err = tx.QueryRow(ctx, `SELECT name FROM screensaver_profiles WHERE id = $1::uuid FOR SHARE`, pid).Scan(&newProfile)
	if errors.Is(err, pgx.ErrNoRows) {
		saverFail(w, http.StatusNotFound, "Profil nicht gefunden.")
		return
	} else if err != nil {
		fail(err)
		return
	}
	if oldPID != pid {
		if _, err := tx.Exec(ctx, `UPDATE screensaver_devices SET profile_id = $2::uuid WHERE id = $1::uuid`, id, pid); err != nil {
			fail(err)
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		fail(err)
		return
	}
	if oldPID != pid {
		h.addHistory(ctx, "screensaver_device", id, "updated", "", oldProfile, newProfile,
			"Gerät „"+devName+"“ einem anderen Bildschirmschoner-Profil zugeordnet", getUser(r).ID)
		h.saverChanged()
	}
	saverDone(w, r)
}

// SaverDeviceAdminDelete: POST /admin/gestaltung/schoner/geraet/{id}/delete – Zuordnung des Geräts entfernen.
// Der Browser nutzt danach die Vorgabe (sein Geräte-Cookie passt zu keinem Gerät mehr).
func (h *Handler) SaverDeviceAdminDelete(w http.ResponseWriter, r *http.Request) {
	if !h.saverAdminAllowed(w, r) {
		return
	}
	id, ok := saverNormID(chi.URLParam(r, "id"))
	if !ok {
		saverFail(w, http.StatusNotFound, "Gerät nicht gefunden.")
		return
	}
	var name string
	err := h.db.QueryRow(r.Context(), `DELETE FROM screensaver_devices WHERE id = $1::uuid RETURNING name`, id).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		saverFail(w, http.StatusNotFound, "Gerät nicht gefunden.")
		return
	} else if err != nil {
		componentLog("schoner").Error().Err(err).Msg("gerät entfernen")
		saverFail(w, http.StatusInternalServerError, "Das Gerät konnte nicht entfernt werden.")
		return
	}
	h.addHistory(r.Context(), "screensaver_device", id, "delete", "", name, "", "Gerät vom Bildschirmschoner entfernt", getUser(r).ID)
	h.saverChanged()
	saverDone(w, r)
}
