package web

// Seite „Bildschirmschoner für Windows“ (/admin/schoner-windows, Recht screensaver.windows): Verteilcodes je Profil,
// gekoppelte PCs (Version, Windows, zuletzt gesehen, Sperrgrund; umhängen, sperren, entfernen), die Programmdatei
// (signiert oder nicht, „Jetzt signieren“) und fertige PowerShell-Befehle – Installieren bzw. Aktualisieren mit einem
// Einmal-Code und Vertrauen in das Code-Signatur-Zertifikat (für den Benutzer, für alle Benutzer, per Richtlinie).
// Das Code-Signatur-Zertifikat selbst liegt bei den anderen Zertifikaten (Core-Einstellungen → Zertifikate).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/schoner"
)

const saverWinPath = "/admin/schoner-windows"

// saverWinPC: ein PC in der Liste.
type saverWinPC struct {
	ID, Name, ProfileID, ProfileName, Version, OS, LastSeen, Reason string
	Revoked, Outdated                                               bool
}

// ReasonLabel: Grund der Sperre in Klartext.
func (p saverWinPC) ReasonLabel() string {
	switch p.Reason {
	case "hand":
		return "von Hand gesperrt"
	case "selbst":
		return "am PC entkoppelt"
	case "ohne-kontakt":
		return "180 Tage ohne Kontakt"
	case "testkopie":
		return "in der Testkopie gesperrt"
	}
	if p.Revoked {
		return "gesperrt"
	}
	return ""
}

// SaverWindowsData: Seite „Bildschirmschoner für Windows“.
type SaverWindowsData struct {
	BaseData
	Msg, Err                                    string
	LoadErr                                     bool
	Profiles                                    []saverProfile // Profile, die die Person verwalten darf
	Codes                                       []pcCode
	NewCode, NewCodeProfile, NewCodeUntil       string
	NewCodeUses                                 int
	PCs                                         []saverWinPC
	ProgramVersion                              string
	Program                                     pcProgram
	HaveProgram                                 bool
	Sign                                        pcSignState
	CertPresent                                 bool
	CertName, CertValid, CertSHA256, CertSHA1   string
	CanSign, CanCert, Inside, OnMirror, SaverOn bool
	Secure, BaseOK                              bool // Seite verschlüsselt aufgerufen; Adresse taugt für Befehle
	Command, CommandUntil                       string
	CommandFirst, CommandUnsigned               bool
	TrustUser, TrustMachine                     string
	BaseURL                                     string
	Addrs                                       []saverWinAddr // wählbare Verbindungen für den Befehl
	ToolInstall                                 string
}

// saverWinProfiles: Profile, für die die Person Codes und PCs verwalten darf.
func (h *Handler) saverWinProfiles(r *http.Request) ([]saverProfile, error) {
	all, err := h.listSaverProfiles(r.Context())
	if err != nil {
		return nil, err
	}
	var out []saverProfile
	for _, p := range all {
		if h.saverWindowsMay(r, p) {
			out = append(out, p)
		}
	}
	return out, nil
}

// saverWinPCs: PCs der Profile (neueste Meldung zuerst).
func (h *Handler) saverWinPCs(ctx context.Context, profiles []saverProfile) ([]saverWinPC, error) {
	if len(profiles) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(profiles))
	for _, p := range profiles {
		ids = append(ids, p.ID)
	}
	rows, err := h.db.Query(ctx, `SELECT d.id::text, d.name, p.id::text, p.name, d.client_version, COALESCE(d.client_os, ''),
			d.last_seen_at, COALESCE(d.revoked_reason, ''), d.revoked_at IS NOT NULL
		FROM terminal_devices d JOIN screensaver_profiles p ON p.system_user_id = d.user_id
		WHERE d.client_kind = 'schoner-pc' AND p.id = ANY($1::uuid[])
		ORDER BY (d.revoked_at IS NULL) DESC, lower(d.name) LIMIT 2000`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []saverWinPC
	for rows.Next() {
		var p saverWinPC
		var seen *time.Time
		if err := rows.Scan(&p.ID, &p.Name, &p.ProfileID, &p.ProfileName, &p.Version, &p.OS, &seen, &p.Reason, &p.Revoked); err != nil {
			return nil, err
		}
		p.LastSeen = saverPCSeenLabel(seen)
		p.Outdated = !p.Revoked && p.Version != schoner.ProgramVersion
		out = append(out, p)
	}
	return out, rows.Err()
}

// saverWinBase: Grundadresse für die Befehle (eingestellte öffentliche Adresse, sonst Cloudflare-Name); "" = keine.
func (h *Handler) saverWinBase(r *http.Request) string {
	return h.saverWinBaseFor(r, "")
}

// saverWinAddr: eine Verbindung, über die der PC das PDH erreicht (Auswahl im Formular).
type saverWinAddr struct {
	Key, Label, Base string
}

// saverWinAddrs: die wählbaren Wege – intern (eingestellte öffentliche Adresse), Tailnet (Name aus den
// Core-Einstellungen) und Cloudflare. Nie aus dem Host-Kopf der Anfrage.
func (h *Handler) saverWinAddrs(r *http.Request) []saverWinAddr {
	var out []saverWinAddr
	add := func(key, label, base string) {
		if base = strings.TrimRight(strings.TrimSpace(base), "/"); base != "" {
			out = append(out, saverWinAddr{Key: key, Label: label, Base: base})
		}
	}
	cf := ""
	if h.db != nil {
		cf = h.cloudflareSettings(r.Context()).Host
	}
	addrs, _ := directLinkAddrs(h.mailConfig().PublicURL, cf, r)
	for _, a := range addrs {
		switch a.Key {
		case "public":
			add("intern", "Intern (Firmennetz, eingestellte Adresse)", a.Base)
		case "cloudflare":
			add("cloudflare", "Cloudflare (von außen)", a.Base)
		}
	}
	if h.db != nil {
		add("tailnet", "Tailnet (Tailscale)", h.terminalTailnetURL(r.Context()))
	}
	return out
}

// saverWinBaseFor: Grundadresse für den gewählten Weg; leer oder unbekannt = wie bisher (öffentliche Adresse,
// sonst Cloudflare-Name).
func (h *Handler) saverWinBaseFor(r *http.Request, want string) string {
	addrs := h.saverWinAddrs(r)
	if want != "" { // gewählter Weg fehlt: nie still auf einen anderen ausweichen
		for _, a := range addrs {
			if a.Key == want {
				return a.Base
			}
		}
		return ""
	}
	for _, key := range []string{"intern", "cloudflare"} {
		for _, a := range addrs {
			if a.Key == key {
				return a.Base
			}
		}
	}
	return ""
}

// saverWinSecure: die Seite kam verschlüsselt an – https am PDH selbst oder an einem Proxy auf diesem Rechner (nginx,
// Cloudflare-Tunnel), der X-Forwarded-Proto: https setzt. Sonst ließen sich Befehle und Fingerabdruck unterwegs
// austauschen; Zertifikats- und Installationsbefehle zeigt die Seite dann nicht.
func saverWinSecure(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback() && strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

// fillSaverWindows: alles außer Meldungen und frisch erzeugten Codes/Befehlen.
func (h *Handler) fillSaverWindows(r *http.Request, d *SaverWindowsData) {
	ctx := r.Context()
	d.ProgramVersion = schoner.ProgramVersion
	d.Inside = saverZoneInside(h.requestOrigin(r).Zone())
	d.OnMirror = h.Mirror().On
	d.CanSign = h.hasPermEverywhere(r, permSaverWindows)
	d.CanCert = h.corePKI(r)
	d.BaseURL = h.saverWinBase(r)
	d.Addrs = h.saverWinAddrs(r)
	d.Secure = saverWinSecure(r)
	d.BaseOK = pcCommandURLOK(d.BaseURL)
	d.ToolInstall = "sudo apt-get install -y osslsigncode"
	if h.db == nil {
		d.LoadErr = true
		return
	}
	d.SaverOn = h.currentSaverSettings(ctx).On
	profiles, err := h.saverWinProfiles(r)
	if err != nil {
		componentLog("schoner").Error().Err(err).Msg("windows-seite: profile")
		d.LoadErr = true
		return
	}
	d.Profiles = profiles
	ids := make([]string, 0, len(profiles))
	for _, p := range profiles {
		ids = append(ids, p.ID)
	}
	if d.Codes, err = h.listPCCodes(ctx, ids); err != nil {
		componentLog("schoner").Error().Err(err).Msg("windows-seite: codes")
		d.LoadErr = true
	}
	if d.PCs, err = h.saverWinPCs(ctx, profiles); err != nil {
		componentLog("schoner").Error().Err(err).Msg("windows-seite: pcs")
		d.LoadErr = true
	}
	d.Program, d.HaveProgram = h.currentPCProgram(ctx)
	d.Sign = h.pcSignStatus(ctx)
	if c, ok := h.codeSignCertPublic(ctx); ok {
		d.CertPresent = true
		d.CertName, d.CertValid = c.Subject.CommonName, c.NotAfter.Local().Format("02.01.2006")
		d.CertSHA256 = strings.ToUpper(pkiFingerprintRaw(c.Raw))
		d.CertSHA1 = certSHA1(c.Raw)
		if d.Secure {
			d.TrustUser, d.TrustMachine = pcTrustCommand(c.Raw, false), pcTrustCommand(c.Raw, true)
		}
	}
}

// SaverWindowsPage: GET /admin/schoner-windows.
func (h *Handler) SaverWindowsPage(w http.ResponseWriter, r *http.Request) {
	if h.rbac == nil || !h.hasPerm(r, permSaverWindows) {
		saverFail(w, http.StatusForbidden, "Keine Berechtigung: dafür brauchst du das Recht „Bildschirmschoner für Windows einrichten und PCs verwalten“.")
		return
	}
	d := SaverWindowsData{BaseData: h.baseData(r, "saver-windows", "Bildschirmschoner für Windows", "Bildschirmschoner")}
	d.Msg, d.Err = saverWinNote(r.URL.Query().Get("ok")), saverWinNote(r.URL.Query().Get("fehler"))
	h.fillSaverWindows(r, &d)
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "saver_windows", d)
}

// saverWinNotes: feste Meldungen für den Rücksprung (nie freier Text aus der Adresse).
var saverWinNotes = map[string]string{
	"widerrufen":     "Verteilcode zurückgezogen.",
	"umgehaengt":     "PC umgehängt. Er zeigt die Folien des neuen Profils nach spätestens einer Minute.",
	"gesperrt":       "PC gesperrt. Er zeigt nach spätestens einer Minute nur noch Uhr und Logo und koppelt sich nicht von selbst neu.",
	"entfernt":       "PC entfernt. Er kann mit einem neuen Verteilcode wieder gekoppelt werden.",
	"signiert":       "Programmdatei signiert.",
	"aktuell":        "Die Programmdatei ist schon mit dem aktuellen Zertifikat signiert.",
	"fremd":          "Das darfst du für dieses Profil nicht.",
	"unbekannt":      "Nicht gefunden – vielleicht schon entfernt.",
	"spiegel":        "Dies ist der Spiegelserver (nur lesen). Das geht nur am aktiven Server.",
	"fehler":         "Das hat nicht geklappt – Einzelheiten im Server-Protokoll.",
	"kein-bau":       errPCNoBuild.Error(),
	"kein-eintrag":   errPCNoRecord.Error(),
	"bau-offen":      errPCRecordUntrusted.Error(),
	"bau-anders":     errPCBuildMismatch.Error(),
	"nur-https":      "Befehle gibt es nur, wenn diese Seite verschlüsselt (https) aufgerufen wird.",
	"adresse":        "Für den Befehl braucht das PDH eine https-Adresse ohne Leer- und Sonderzeichen (öffentliche Adresse oder Cloudflare-Name in den Server-Einstellungen).",
	"neu-signieren":  "Die Programmdatei ist mit einem anderen als dem aktuellen Zertifikat signiert. Bitte erst „Jetzt signieren“.",
	"kein-zert":      errPCNoCodeSign.Error(),
	"kein-werkzeug":  errPCNoTool.Error(),
	"signieren":      errPCSignFailed.Error(),
	"profil":         "Bitte ein Profil wählen.",
	"keine-datei":    "Auf diesem Server liegt noch keine Programmdatei.",
	"nur-innen":      "Verteilcodes nur aus dem Firmennetz.",
	"zert-erneuert":  "Neues Code-Signatur-Zertifikat erstellt. Die Programmdatei wird damit neu signiert. Bitte auf den PCs dem neuen Zertifikat vertrauen und den Bildschirmschoner neu installieren.",
	"zert-angelegt":  "Code-Signatur-Zertifikat erstellt.",
	"zert-bestaetig": "Bitte das Erneuern ausdrücklich bestätigen.",
}

func saverWinNote(k string) string { return saverWinNotes[k] }

func saverWinBack(w http.ResponseWriter, r *http.Request, key string, ok bool) {
	q := "fehler"
	if ok {
		q = "ok"
	}
	http.Redirect(w, r, saverWinPath+"?"+q+"="+url.QueryEscape(key), http.StatusSeeOther)
}

// SaverWindowsCode: POST /admin/schoner-windows/code – Verteilcode erzeugen (profile_id, max_uses, hours). Der Code
// steht nur in dieser Antwort; nur aus dem Firmennetz, nie am Spiegel.
func (h *Handler) SaverWindowsCode(w http.ResponseWriter, r *http.Request) {
	if h.rbac == nil || !h.hasPerm(r, permSaverWindows) {
		saverFail(w, http.StatusForbidden, "Keine Berechtigung.")
		return
	}
	if h.Mirror().On {
		saverWinBack(w, r, "spiegel", false)
		return
	}
	if !saverZoneInside(h.requestOrigin(r).Zone()) {
		saverWinBack(w, r, "nur-innen", false)
		return
	}
	_ = r.ParseForm()
	pid, ok := saverNormID(r.PostFormValue("profile_id"))
	if !ok {
		saverWinBack(w, r, "profil", false)
		return
	}
	ctx := r.Context()
	p, err := h.saverProfileByID(ctx, pid)
	if err != nil {
		saverWinBack(w, r, "unbekannt", false)
		return
	}
	if !h.saverWindowsMay(r, p) {
		saverWinBack(w, r, "fremd", false)
		return
	}
	uses, _ := strconv.Atoi(r.PostFormValue("max_uses"))
	hours, _ := strconv.Atoi(r.PostFormValue("hours"))
	code, _, err := h.createPCCode(ctx, p.ID, uses, hours, getUser(r).ID)
	if err != nil {
		if errors.Is(err, errPCCodeUses) || errors.Is(err, errPCCodeHours) {
			d := SaverWindowsData{BaseData: h.baseData(r, "saver-windows", "Bildschirmschoner für Windows", "Bildschirmschoner"), Err: err.Error()}
			h.fillSaverWindows(r, &d)
			w.Header().Set("Cache-Control", "no-store")
			h.render(w, "saver_windows", d)
			return
		}
		componentLog("schoner").Error().Err(err).Msg("verteilcode")
		saverWinBack(w, r, "fehler", false)
		return
	}
	d := SaverWindowsData{BaseData: h.baseData(r, "saver-windows", "Bildschirmschoner für Windows", "Bildschirmschoner")}
	d.NewCode, d.NewCodeProfile, d.NewCodeUses = formatPCCode(code), p.Name, uses
	d.NewCodeUntil = time.Now().Add(time.Duration(hours) * time.Hour).Local().Format("02.01.2006 15:04")
	h.fillSaverWindows(r, &d)
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "saver_windows", d)
}

// SaverWindowsCodeRevoke: POST /admin/schoner-windows/code/{id}/revoke.
func (h *Handler) SaverWindowsCodeRevoke(w http.ResponseWriter, r *http.Request) {
	if h.rbac == nil || !h.hasPerm(r, permSaverWindows) {
		saverFail(w, http.StatusForbidden, "Keine Berechtigung.")
		return
	}
	id, ok := saverNormID(chi.URLParam(r, "id"))
	if !ok {
		saverWinBack(w, r, "unbekannt", false)
		return
	}
	ctx := r.Context()
	var pid string
	if err := h.db.QueryRow(ctx, `SELECT profile_id::text FROM screensaver_pc_codes WHERE id = $1::uuid`, id).Scan(&pid); err != nil {
		saverWinBack(w, r, "unbekannt", false)
		return
	}
	p, err := h.saverProfileByID(ctx, pid)
	if err != nil || !h.saverWindowsMay(r, p) {
		saverWinBack(w, r, "fremd", false)
		return
	}
	if err := h.revokePCCode(ctx, id, getUser(r).ID); err != nil {
		saverWinBack(w, r, "unbekannt", false)
		return
	}
	saverWinBack(w, r, "widerrufen", true)
}

// SaverWindowsPC: POST /admin/schoner-windows/pc/{id} – aktion=umhaengen (profile_id) | sperren | entfernen.
// Recht am jetzigen Profil des PCs und (beim Umhängen) am Ziel. Sperren setzt den Grund „hand“ – der PC koppelt sich
// dann nie von selbst neu; erst Entfernen gibt den Rechnernamen wieder frei.
func (h *Handler) SaverWindowsPC(w http.ResponseWriter, r *http.Request) {
	if h.rbac == nil || !h.hasPerm(r, permSaverWindows) {
		saverFail(w, http.StatusForbidden, "Keine Berechtigung.")
		return
	}
	if h.Mirror().On {
		saverWinBack(w, r, "spiegel", false)
		return
	}
	id, ok := saverNormID(chi.URLParam(r, "id"))
	if !ok {
		saverWinBack(w, r, "unbekannt", false)
		return
	}
	_ = r.ParseForm()
	ctx := r.Context()
	uid := getUser(r).ID
	tx, err := h.db.Begin(ctx)
	if err != nil {
		saverWinBack(w, r, "fehler", false)
		return
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	var name, pid string
	err = tx.QueryRow(ctx, `SELECT d.name, p.id::text FROM terminal_devices d JOIN screensaver_profiles p ON p.system_user_id = d.user_id
		WHERE d.id = $1::uuid AND d.client_kind = 'schoner-pc' FOR UPDATE OF d`, id).Scan(&name, &pid)
	if errors.Is(err, pgx.ErrNoRows) {
		saverWinBack(w, r, "unbekannt", false)
		return
	}
	if err != nil {
		componentLog("schoner").Error().Err(err).Msg("pc bearbeiten")
		saverWinBack(w, r, "fehler", false)
		return
	}
	cur, err := h.saverProfileByID(ctx, pid)
	if err != nil || !h.saverWindowsMay(r, cur) {
		saverWinBack(w, r, "fremd", false)
		return
	}
	var note, msg string
	switch r.PostFormValue("aktion") {
	case "umhaengen":
		tid, ok := saverNormID(r.PostFormValue("profile_id"))
		if !ok {
			saverWinBack(w, r, "profil", false)
			return
		}
		locked, err := lockSaverProfiles(ctx, tx, []string{tid})
		target, found := locked[tid]
		if err != nil || !found {
			saverWinBack(w, r, "unbekannt", false)
			return
		}
		if !h.saverWindowsMay(r, target) {
			saverWinBack(w, r, "fremd", false)
			return
		}
		if _, err := tx.Exec(ctx, `UPDATE terminal_devices SET user_id = $2::uuid WHERE id = $1::uuid`, id, target.SystemUserID); err != nil {
			saverWinBack(w, r, "fehler", false)
			return
		}
		if _, err := tx.Exec(ctx, `UPDATE device_identities SET department_id = NULLIF($2, '')::uuid WHERE ref_id = $1::uuid AND art = 'schoner-pc'`,
				id, target.DepartmentID); err != nil {
				saverWinBack(w, r, "fehler", false)
				return
			}
			note, msg = "umgehaengt", "PC „"+name+"“ auf Profil „"+target.Name+"“ umgehängt"
	case "sperren":
		if _, err := tx.Exec(ctx, `UPDATE terminal_devices SET revoked_at = COALESCE(revoked_at, NOW()), revoked_reason = 'hand' WHERE id = $1::uuid`, id); err != nil {
			saverWinBack(w, r, "fehler", false)
			return
		}
		revokeIdentitiesByRef(ctx, tx, id, "hand")
		note, msg = "gesperrt", "PC „"+name+"“ von Hand gesperrt"
	case "entfernen":
		if _, err := tx.Exec(ctx, `DELETE FROM terminal_devices WHERE id = $1::uuid`, id); err != nil {
			saverWinBack(w, r, "fehler", false)
			return
		}
		revokeIdentitiesByRef(ctx, tx, id, "entfernt")
		note, msg = "entfernt", "PC „"+name+"“ entfernt"
	default:
		saverWinBack(w, r, "unbekannt", false)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		saverWinBack(w, r, "fehler", false)
		return
	}
	saverPCDevices.forget(id)
	pipinetCRLDrop() // nach dem Commit: die Sperrliste neu erstellen lassen
	h.addHistory(ctx, "screensaver_profile", pid, "pc_"+note, "", "", "", msg, uid)
	saverWinBack(w, r, note, true)
}

// SaverWindowsSign: POST /admin/schoner-windows/signieren – Programmdatei jetzt (neu) signieren. Recht überall.
func (h *Handler) SaverWindowsSign(w http.ResponseWriter, r *http.Request) {
	if h.rbac == nil || !h.hasPermEverywhere(r, permSaverWindows) {
		saverFail(w, http.StatusForbidden, "Keine Berechtigung: dafür brauchst du das Recht „Bildschirmschoner für Windows“ ohne Abteilungsgrenze.")
		return
	}
	if h.Mirror().On {
		saverWinBack(w, r, "spiegel", false)
		return
	}
	changed, err := h.ensureSignedPCProgram(r.Context(), getUser(r).ID)
	switch {
	case errors.Is(err, errPCNoBuild):
		saverWinBack(w, r, "kein-bau", false)
	case errors.Is(err, errPCNoRecord):
		saverWinBack(w, r, "kein-eintrag", false)
	case errors.Is(err, errPCRecordUntrusted):
		saverWinBack(w, r, "bau-offen", false)
	case errors.Is(err, errPCBuildMismatch):
		saverWinBack(w, r, "bau-anders", false)
	case errors.Is(err, errPCNoCodeSign):
		saverWinBack(w, r, "kein-zert", false)
	case errors.Is(err, errPCNoTool):
		saverWinBack(w, r, "kein-werkzeug", false)
	case errors.Is(err, errPCSignFailed):
		saverWinBack(w, r, "signieren", false)
	case err != nil:
		componentLog("schoner").Error().Err(err).Msg("signieren")
		saverWinBack(w, r, "fehler", false)
	case changed:
		saverWinBack(w, r, "signiert", true)
	default:
		saverWinBack(w, r, "aktuell", true)
	}
}

// SaverWindowsCommand: POST /admin/schoner-windows/befehl (art=installieren|aktualisieren) – PowerShell-Befehl mit
// einem Einmal-Code (15 Minuten) für genau die aktuelle Programmdatei. Der Code steht nur in dieser Antwort.
func (h *Handler) SaverWindowsCommand(w http.ResponseWriter, r *http.Request) {
	if h.rbac == nil || !h.hasPerm(r, permSaverWindows) {
		saverFail(w, http.StatusForbidden, "Keine Berechtigung.")
		return
	}
	if h.Mirror().On {
		saverWinBack(w, r, "spiegel", false)
		return
	}
	if !saverWinSecure(r) {
		saverWinBack(w, r, "nur-https", false)
		return
	}
	_ = r.ParseForm()
	base := h.saverWinBaseFor(r, r.PostFormValue("weg"))
	if !pcCommandURLOK(base) {
		saverWinBack(w, r, "adresse", false)
		return
	}
	ctx := r.Context()
	p, ok := h.currentPCProgram(ctx)
	if !ok {
		saverWinBack(w, r, "keine-datei", false)
		return
	}
	thumb := ""
	if p.Signed {
		c, ok := h.codeSignCertPublic(ctx)
		var sum [32]byte
		if ok {
			sum = sha256.Sum256(c.Raw)
		}
		if !ok || hex.EncodeToString(sum[:]) != p.CertSHA256 || !pcThumbprintRe.MatchString(certSHA1(c.Raw)) {
			saverWinBack(w, r, "neu-signieren", false)
			return
		}
		thumb = certSHA1(c.Raw)
	}
	code, err := h.createPCDownload(ctx, p.SHA256, getUser(r).ID)
	if err != nil {
		componentLog("schoner").Error().Err(err).Msg("download-code")
		saverWinBack(w, r, "fehler", false)
		return
	}
	d := SaverWindowsData{BaseData: h.baseData(r, "saver-windows", "Bildschirmschoner für Windows", "Bildschirmschoner")}
	h.fillSaverWindows(r, &d)
	_ = r.ParseForm()
	d.CommandFirst = r.PostFormValue("art") != "aktualisieren"
	d.CommandUnsigned = !p.Signed
	d.Command = pcInstallCommand(base+schoner.PathIDDownload+code, p.SHA256, thumb, d.CommandFirst)
	d.CommandUntil = time.Now().Add(pcDownloadTTL).Local().Format("15:04")
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "saver_windows", d)
}

// SaverWindowsCert: GET /admin/schoner-windows/zertifikat.cer – öffentlicher Teil des Code-Signatur-Zertifikats
// (DER, für Windows und die Gruppenrichtlinie). Nie der Schlüssel.
func (h *Handler) SaverWindowsCert(w http.ResponseWriter, r *http.Request) {
	if h.rbac == nil || (!h.hasPerm(r, permSaverWindows) && !h.corePKI(r)) {
		saverFail(w, http.StatusForbidden, "Keine Berechtigung.")
		return
	}
	c, ok := h.codeSignCertPublic(r.Context())
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/pkix-cert")
	w.Header().Set("Content-Disposition", `attachment; filename="pdh-codesignatur.cer"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(c.Raw)
}

// PKICodeSignWeb: POST /core/settings/pki/codesign – Code-Signatur-Zertifikat anlegen bzw. erneuern (renew=1 mit
// Bestätigung confirm=1). Recht wie die übrigen Zertifikate (corePKI, überall).
func (h *Handler) PKICodeSignWeb(w http.ResponseWriter, r *http.Request) {
	if !h.corePKI(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	back := "/core/settings/pki"
	if h.Mirror().On {
		pkiBack(w, r, back, "", "", errors.New(saverWinNotes["spiegel"]))
		return
	}
	_ = r.ParseForm()
	ctx := r.Context()
	_, exists := h.codeSignCertPublic(ctx)
	if exists && r.PostFormValue("confirm") != "1" {
		pkiBack(w, r, back, "", "", errors.New(saverWinNotes["zert-bestaetig"]))
		return
	}
	if _, err := h.codeSignCreate(ctx); err != nil {
		componentLog("zertifikate").Error().Err(err).Msg("code-signatur-zertifikat")
		pkiBack(w, r, back, "", "", errors.New(saverWinNotes["fehler"]))
		return
	}
	componentLog("zertifikate").Info().Str("benutzer", getUser(r).ID).Bool("erneuert", exists).Msg("code-signatur-zertifikat erstellt")
	// gleich neu signieren (fehlt etwas, nennt es die Seite des Bildschirmschoners)
	if _, err := h.ensureSignedPCProgram(ctx, getUser(r).ID); err != nil && !errors.Is(err, errPCNoBuild) && !errors.Is(err, errPCNoRecord) &&
		!errors.Is(err, errPCNoTool) && !errors.Is(err, errPCNoCodeSign) {
		componentLog("schoner").Error().Err(err).Msg("nach neuem zertifikat signieren")
	}
	if exists {
		pkiBack(w, r, back, "", saverWinNotes["zert-erneuert"], nil)
		return
	}
	pkiBack(w, r, back, "", saverWinNotes["zert-angelegt"], nil)
}

// pkiFingerprintRaw: SHA-256 über DER als hex (klein).
func pkiFingerprintRaw(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}
