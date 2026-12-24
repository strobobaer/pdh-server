package web

// Bildschirmschoner Weg 1: diesen Browser einem Schoner-Profil zuordnen (Aufgabe 9).
//
//	GET  /schoner/geraet   Seite „Bildschirmschoner dieses Geräts“ (Vorlage Einstellungen)
//	POST /schoner/geraet   profile_id, name – den Browser dem Profil zuordnen
//
// Beide Wege laufen hinter der Sitzungsprüfung (nicht in saverPublicPath). Das Gate verlangt für POST
// screensaver.assign irgendwo; der Handler prüft zusätzlich das Recht am gewählten Profil (Abteilung samt
// Unterabteilungen, Profil ohne Abteilung nur mit dem Recht überall) und die Herkunft (nur Firmennetz).
// Das Geräte-Cookie pdh_saver_device ("<Kennung>.<Geheimnis>", nur /schoner, HttpOnly) wählt nur das Profil
// (saverProfileFor) – es ist keine Anmeldung und gibt keine Rechte. In der Datenbank steht nur
// saverDeviceHash(Geheimnis); das Geheimnis steht nie in einer Antwortseite, einer Adresse oder im Protokoll.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// saverDeviceCookieLife: so lange gilt das Geräte-Cookie (Browser behalten Cookies höchstens 400 Tage).
const saverDeviceCookieLife = 400 * 24 * time.Hour

// saverDeviceTarget: Seite nach dem Zuordnen.
const saverDeviceTarget = "/schoner/geraet?gespeichert=1"

// saverAssignDenied: Ablehnung eines Profils – gleich für fremde und unbekannte Profile (verrät nicht, ob es ein
// Profil einer anderen Abteilung gibt).
const saverAssignDenied = "Dieses Profil darfst du nicht zuordnen."

// saverRehangDenied: Umhängen eines Browsers, dessen bisheriges Profil die Person nicht zuordnen darf (ohne
// Namen von Profil oder Gerät).
const saverRehangDenied = "Dieser Browser ist einem Profil einer anderen Abteilung oder der Vorgabe zugeordnet – umhängen kann nur, wer dort zuordnen darf."

// saverDeviceOption: ein Profil in der Auswahl der Seite.
type saverDeviceOption struct {
	ID, Name, DepartmentName string
	IsDefault, Selected      bool
}

// SaverDeviceData: Seite „Bildschirmschoner dieses Geräts“.
type SaverDeviceData struct {
	BaseData
	Profiles       []saverDeviceOption // nur Profile, die die Person zuordnen darf
	Assigned       bool                // dieser Browser ist einem Gerät zugeordnet
	DeviceName     string              // Name des Geräts (Vorschlag im Formular)
	CurrentName    string              // Profil des Geräts, wenn die Person es zuordnen darf
	CurrentForeign bool                // Profil des Geräts, das die Person nicht zuordnen darf (ohne Namen)
	Inside         bool                // Anfrage aus dem Firmennetz (sonst kein Formular); Spiegel: BaseData.Mirror
	SaverOn        bool                // Bildschirmschoner eingeschaltet
	Saved          bool
	LoadErr        bool
}

// saverInside: Der Windows-Bildschirmschoner (Zuordnen, Verteilcode, Koppeln, Anmelden) geht aus dem Firmennetz
// (auch von diesem Server) und aus dem Tailnet, nie von außerhalb (0.82.396). Tailnet setzt classifyOrigin nur
// bei direktem Zugriff oder über den eigenen Proxy, nie über Cloudflare.
func saverInside(o requestOrigin) bool { return o.Inside || o.Tailnet }

// saverMayAssign: darf die Person diesen Browser dem Profil zuordnen? Recht in der Abteilung des Profils (samt
// Unterabteilungen); ein Profil ohne Abteilung – auch die Vorgabe – nur mit dem Recht überall (sonst gälte ein
// abteilungsbegrenztes Recht wie überall). Die Abteilung kommt aus dem gelesenen Profil (beim Speichern unter
// der Zeilensperre), nicht aus einer zweiten Abfrage.
func (h *Handler) saverMayAssign(r *http.Request, p saverProfile) bool {
	if h.rbac == nil || !h.hasPerm(r, permSaverAssign) {
		return false
	}
	if p.DepartmentID == "" {
		return h.stockPermAll(r, permSaverAssign)
	}
	return h.hasPermIn(r, permSaverAssign, []string{p.DepartmentID})
}

// saverDeviceCookieParts: Kennung und Geheimnis aus dem Geräte-Cookie (nur in gültiger Form).
func saverDeviceCookieParts(r *http.Request) (id, secret string, ok bool) {
	c, err := r.Cookie(saverDeviceCookie)
	if err != nil {
		return "", "", false
	}
	id, secret, ok = strings.Cut(c.Value, ".")
	if !ok || !slideUUIDRe.MatchString(id) || !saverDeviceSecretRe.MatchString(secret) {
		return "", "", false
	}
	return id, secret, true
}

// saverOwnDevice: das Gerät dieses Browsers (nur mit dem richtigen Geheimnis).
type saverOwnDevice struct{ ID, Name, ProfileID, ProfileName string }

const saverDeviceByCookie = `SELECT d.id::text, d.name, d.profile_id::text, p.name FROM screensaver_devices d
	JOIN screensaver_profiles p ON p.id = d.profile_id WHERE d.id = $1::uuid AND d.secret_hash = $2`

// setSaverDeviceCookie: Geräte-Cookie für 400 Tage, nur unter /schoner, HttpOnly, SameSite=Strict. Kein
// Sitzungs-Cookie – es wird nie über die Hilfen in session_cookie.go geschrieben und nie als Anmeldung gelesen.
func setSaverDeviceCookie(w http.ResponseWriter, r *http.Request, value string) {
	http.SetCookie(w, &http.Cookie{Name: saverDeviceCookie, Value: value, Path: saverPassPath,
		MaxAge: int(saverDeviceCookieLife / time.Second), Expires: time.Now().Add(saverDeviceCookieLife).UTC(),
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: saverPassSecure(r)})
}

// newSaverDeviceSecret: 32 Byte aus crypto/rand, Base64-URL ohne Füllzeichen (43 Zeichen).
func newSaverDeviceSecret() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// fillSaverDevice: Inhalt der Seite – jetziges Gerät und Profil, Auswahl nur der erlaubten Profile.
func (h *Handler) fillSaverDevice(r *http.Request, d *SaverDeviceData) {
	ctx, lg := r.Context(), componentLog("schoner")
	d.Inside = saverInside(h.requestOrigin(r))
	d.Saved = r.URL.Query().Get("gespeichert") == "1"
	if h.db == nil {
		d.LoadErr = true
		return
	}
	d.SaverOn = h.currentSaverSettings(ctx).On
	var dev saverOwnDevice
	if id, secret, ok := saverDeviceCookieParts(r); ok {
		err := h.db.QueryRow(ctx, saverDeviceByCookie, id, saverDeviceHash(secret)).Scan(&dev.ID, &dev.Name, &dev.ProfileID, &dev.ProfileName)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			lg.Error().Err(err).Msg("gerät lesen")
			d.LoadErr = true
			return
		}
	}
	all, err := h.listSaverProfiles(ctx)
	if err != nil {
		lg.Error().Err(err).Msg("profile lesen")
		d.LoadErr = true
		return
	}
	d.Assigned, d.DeviceName = dev.ID != "", dev.Name
	for _, p := range all {
		if !h.saverMayAssign(r, p) {
			continue
		}
		o := saverDeviceOption{ID: p.ID, Name: p.Name, DepartmentName: p.DepartmentName, IsDefault: p.IsDefault,
			Selected: d.Assigned && p.ID == dev.ProfileID}
		if o.Selected {
			d.CurrentName = p.Name
		}
		d.Profiles = append(d.Profiles, o)
	}
	d.CurrentForeign = d.Assigned && d.CurrentName == ""
	if d.CurrentForeign {
		d.DeviceName = "" // Name eines fremden Geräts nicht zeigen; Umhängen geht hier ohnehin nicht
	}
}

// lockSaverProfiles: Profile mit den Kennungen ids lesen und in fester Reihenfolge (nach Kennung) mit FOR SHARE
// sperren. Unbekannte Kennungen fehlen im Ergebnis.
func lockSaverProfiles(ctx context.Context, tx pgx.Tx, ids []string) (map[string]saverProfile, error) {
	rows, err := tx.Query(ctx, saverProfileSelect+` WHERE p.id = ANY($1::uuid[]) ORDER BY p.id FOR SHARE OF p`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]saverProfile, len(ids))
	for rows.Next() {
		p, err := scanSaverProfile(rows)
		if err != nil {
			return nil, err
		}
		out[p.ID] = p
	}
	return out, rows.Err()
}

// SaverDevicePage: GET /schoner/geraet – ohne screensaver.assign in keiner Abteilung 403 (kein leeres Formular).
func (h *Handler) SaverDevicePage(w http.ResponseWriter, r *http.Request) {
	if h.rbac == nil || !h.hasPerm(r, permSaverAssign) {
		saverFail(w, http.StatusForbidden, "Keine Berechtigung: dafür brauchst du das Recht „Browser einem Bildschirmschoner-Profil zuordnen“.")
		return
	}
	d := SaverDeviceData{BaseData: h.baseData(r, "saver-device", "Bildschirmschoner dieses Geräts", "Bildschirmschoner")}
	h.fillSaverDevice(r, &d)
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "saver_device", d)
}

// SaverDeviceSave: POST /schoner/geraet – profile_id, name. Nur von innen (403 „Zuordnen nur aus dem
// Firmennetz.“), nur Profile, die die Person zuordnen darf (fremde und unbekannte gleich: 403). Ein vorhandenes
// gültiges Geräte-Cookie wird umgehängt (Profil und Name, Kennung und Geheimnis bleiben), sonst entsteht ein neues
// Gerät mit neuem Geheimnis. Ablehnungen setzen kein Cookie.
func (h *Handler) SaverDeviceSave(w http.ResponseWriter, r *http.Request) {
	if h.rbac == nil || !h.hasPerm(r, permSaverAssign) {
		saverFail(w, http.StatusForbidden, "Keine Berechtigung: dafür brauchst du das Recht „Browser einem Bildschirmschoner-Profil zuordnen“.")
		return
	}
	if !saverInside(h.requestOrigin(r)) {
		saverFail(w, http.StatusForbidden, "Zuordnen nur aus dem Firmennetz oder dem Tailnet.")
		return
	}
	if h.db == nil {
		saverFail(w, http.StatusServiceUnavailable, "Die Datenbank ist gerade nicht erreichbar.")
		return
	}
	if err := r.ParseForm(); err != nil {
		saverFail(w, http.StatusBadRequest, "Das Formular konnte nicht gelesen werden.")
		return
	}
	name, err := saverCleanName(r.PostFormValue("name"))
	if err != nil {
		saverFail(w, http.StatusBadRequest, "Bitte einen Namen für dieses Gerät eintragen (1–100 Zeichen).")
		return
	}
	pid, ok := saverNormID(r.PostFormValue("profile_id"))
	if !ok {
		saverFail(w, http.StatusForbidden, saverAssignDenied)
		return
	}
	ctx, lg, uid := r.Context(), componentLog("schoner"), getUser(r).ID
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
	// Reihenfolge der Sperren wie SaverDeviceAdminSave: erst das Gerät, dann das Profil
	var dev saverOwnDevice
	cookieID, secret, hasCookie := saverDeviceCookieParts(r)
	if hasCookie {
		err := tx.QueryRow(ctx, saverDeviceByCookie+` FOR UPDATE OF d`, cookieID, saverDeviceHash(secret)).
			Scan(&dev.ID, &dev.Name, &dev.ProfileID, &dev.ProfileName)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			fail(err)
			return
		}
	}
	// Neues und (beim Umhängen) bisheriges Profil in einer Abfrage, nach Kennung sortiert gesperrt – zwei
	// gleichzeitige Umhängungen in Gegenrichtung warten aufeinander statt sich zu verklemmen. FOR SHARE: kein
	// Profil kann bis zum Ende gelöscht oder in eine andere Abteilung gelegt werden.
	ids := []string{pid}
	if dev.ID != "" && dev.ProfileID != pid {
		ids = append(ids, dev.ProfileID)
	}
	locked, err := lockSaverProfiles(ctx, tx, ids)
	if err != nil {
		fail(err)
		return
	}
	p, found := locked[pid]
	if !found || !h.saverMayAssign(r, p) {
		saverFail(w, http.StatusForbidden, saverAssignDenied)
		return
	}
	// Umhängen nur mit Recht auch am bisherigen Profil (die Abteilung des Geräts kommt über sein Profil)
	if dev.ID != "" && dev.ProfileID != pid {
		if old, ok := locked[dev.ProfileID]; !ok || !h.saverMayAssign(r, old) {
			saverFail(w, http.StatusForbidden, saverRehangDenied)
			return
		}
	}
	value, action := "", ""
	if dev.ID != "" {
		if dev.ProfileID != p.ID || dev.Name != name {
			if _, err := tx.Exec(ctx, `UPDATE screensaver_devices SET profile_id = $2::uuid, name = $3 WHERE id = $1::uuid`, dev.ID, p.ID, name); err != nil {
				fail(err)
				return
			}
			action = "updated"
		}
		value = dev.ID + "." + secret
	} else {
		sec, err := newSaverDeviceSecret()
		if err != nil {
			fail(err)
			return
		}
		if err := tx.QueryRow(ctx, `INSERT INTO screensaver_devices (profile_id, name, secret_hash, created_by)
			VALUES ($1::uuid, $2, $3, $4::uuid) RETURNING id::text`, p.ID, name, saverDeviceHash(sec), uid).Scan(&dev.ID); err != nil {
			fail(err)
			return
		}
		value, action = dev.ID+"."+sec, "created"
	}
	if err := tx.Commit(ctx); err != nil {
		fail(err)
		return
	}
	switch action {
	case "created":
		h.addHistory(ctx, "screensaver_device", dev.ID, "created", "", "", p.Name,
			"Browser „"+name+"“ dem Bildschirmschoner-Profil zugeordnet", uid)
	case "updated":
		h.addHistory(ctx, "screensaver_device", dev.ID, "updated", "", dev.Name+" · "+dev.ProfileName, name+" · "+p.Name,
			"Browser „"+name+"“ einem anderen Bildschirmschoner-Profil zugeordnet", uid)
	}
	if action != "" {
		h.saverChanged()
	}
	setSaverDeviceCookie(w, r, value)
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Redirect", saverDeviceTarget)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, saverDeviceTarget, http.StatusSeeOther)
}
