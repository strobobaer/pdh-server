package web

// Klänge (0.82.302): Willkommensklang nach der Anmeldung und Störungsklang bei einer neuen Störung.
//
// Je Benutzer (Mein Konto, users.ui_areas Schlüssel sndw/sndf – wie Menübandtext und Startseite):
//   - Willkommen: bei jeder Anmeldung (Vorgabe) | einmal am Tag | aus
//   - Störung: aus (Vorgabe) | alle Störungen, die ich sehen darf | nur Instandhaltung (mir zugewiesen, meiner Gruppe
//     oder noch ohne Zuständigen, wenn ich zu den Verteilern der Störungen gehöre)
//
// Firmenweit (Verwaltung → Gestaltung, Recht branding.sounds überall): eigene Klangdateien (mp3, ogg, wav, höchstens
// 1 MB) statt der mitgelieferten Standardklänge (web/static/ui/pdh-welcome.wav, pdh-fault.wav). Die Dateien liegen
// wie die Logos unter uploads/branding/ (öffentlich lesbar) und werden am Inhalt, nicht am Dateinamen erkannt.
//
// Wiedergabe nur im Browser (web/static/ui/pdh-sounds.js, Daten aus pdh-boot "sound"); nie auf Terminals, am
// Leitstand, in eingebetteten Ansichten und in Druckansichten. Eine neue Störung erkennt der Browser über
// GET /api/klang/stoerung (alle 30 s, nur bei sichtbarer Seite und nur mit eingeschaltetem Störungsklang); der Weg
// liefert nur Störungen, die die Person auch in der Liste sieht (Abteilung, Kategorie – dieselbe Abfrage wie die
// Störungsliste). Berechtigungsentscheidungen liegen nie im Browser oder Zwischenspeicher.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

const (
	permBrandingSounds = "branding.sounds"

	keySoundWelcomeFile = "branding.sound.welcome"
	keySoundFaultFile   = "branding.sound.fault"

	soundMaxBytes = 1 << 20

	soundWelcomeLogin = "login" // Vorgabe
	soundWelcomeDay   = "day"
	soundWelcomeOff   = "off"

	soundFaultOff   = "off" // Vorgabe
	soundFaultAll   = "all"
	soundFaultMaint = "maint"

	soundPollWindow  = 15 * time.Minute // ältere Störungen läuten nie nach (z. B. nach langem Schlaf des Geräts)
	soundCardPath    = "/admin/gestaltung"
	soundCardAnchor  = "#klaenge"
	soundCookieLogin = "pdh_welcome" // gesetzt bei jeder Anmeldung, vom Skript nach dem Abspielen gelöscht
)

// soundSlot: ein Platz für eine Klangdatei.
type soundSlot struct {
	Key, Label, Setting, Default string
}

var soundSlots = []soundSlot{
	{"welcome", "Willkommensklang", keySoundWelcomeFile, "pdh-welcome.wav"},
	{"fault", "Störungsklang", keySoundFaultFile, "pdh-fault.wav"},
}

func soundSlotByKey(k string) (soundSlot, bool) {
	for _, s := range soundSlots {
		if s.Key == k {
			return s, true
		}
	}
	return soundSlot{}, false
}

// normWelcome / normFault: gespeicherter Wert → wirksame Wahl (unbekannt = Vorgabe).
func normWelcome(v string) string {
	if v == soundWelcomeDay || v == soundWelcomeOff {
		return v
	}
	return soundWelcomeLogin
}

func normFault(v string) string {
	if v == soundFaultAll || v == soundFaultMaint {
		return v
	}
	return soundFaultOff
}

// soundFileURL: URL einer hochgeladenen Klangdatei – nur ein einfacher Dateiname unter /uploads/branding/ mit
// Klangendung; sonst "" (dann gilt der Standardklang).
func soundFileURL(u string) string {
	const pre = "/" + brandingDir + "/"
	if !strings.HasPrefix(u, pre) {
		return ""
	}
	name := u[len(pre):]
	if name == "" || len(name) > 80 || strings.HasPrefix(name, ".") {
		return ""
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return ""
		}
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp3", ".ogg", ".wav":
		return u
	}
	return ""
}

// validateSound prüft eine hochgeladene Klangdatei am Inhalt: wav (RIFF/WAVE), ogg (OggS) oder mp3 (ID3 oder
// Rahmenkopf), höchstens 1 MB. Der Dateiname zählt nicht.
func validateSound(data []byte) (string, error) {
	switch {
	case len(data) == 0:
		return "", errors.New("Keine Datei ausgewählt.")
	case len(data) > soundMaxBytes:
		return "", errors.New("Die Klangdatei darf höchstens 1 MB groß sein.")
	case len(data) >= 44 && bytes.HasPrefix(data, []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WAVE")):
		return ".wav", nil
	case len(data) >= 64 && bytes.HasPrefix(data, []byte("OggS")):
		return ".ogg", nil
	case len(data) >= 64 && (bytes.HasPrefix(data, []byte("ID3")) || data[0] == 0xFF && data[1]&0xE0 == 0xE0):
		return ".mp3", nil
	}
	return "", errors.New("Bitte eine Klangdatei als MP3, OGG oder WAV hochladen.")
}

// ── Browser-Daten ─────────────────────────────────────────────

// soundBoot: Eintrag "sound" in pdh-boot. Leer = keine Wiedergabe (Gast, Terminal, Leitstand, Druck).
type soundBoot struct {
	Welcome    string `json:"welcome,omitempty"` // login | day | off
	Fault      string `json:"fault,omitempty"`   // off | all | maint
	WelcomeURL string `json:"welcomeURL,omitempty"`
	FaultURL   string `json:"faultURL,omitempty"`
}

// soundURLFor: Adresse des wirksamen Klangs (eigene Datei, sonst Standard).
func soundURLFor(custom string, s soundSlot) string {
	if u := soundFileURL(custom); u != "" {
		return u
	}
	return uiURL(s.Default)
}

// soundBootFor: Eintrag "sound" für pdh-boot. Keine Wiedergabe für Gäste, Systembenutzer (Terminals, Handscanner),
// Kurzsitzungen, den Leitstand, Standorte von Terminals, Druckansichten und unter /global und /terminal.
func (h *Handler) soundBootFor(r *http.Request, d *BaseData, own uiAreaPrefs) soundBoot {
	u := getUser(r)
	if u == nil || u.ID == "" || u.IsSystemUser || d.IsSystemUser || d.IsOverrideSession || d.IsBoardVisit ||
		d.Page == "leitstand" || d.TerminalInfraID != "" || d.TestTerminal != "" ||
		r.URL.Query().Get("print") == "1" || saverPathOff(r.URL.Path) {
		return soundBoot{}
	}
	b := d.Brand
	return soundBoot{
		Welcome: normWelcome(own.SndWelcome), Fault: normFault(own.SndFault),
		WelcomeURL: soundURLFor(b.SoundWelcome, soundSlots[0]), FaultURL: soundURLFor(b.SoundFault, soundSlots[1]),
	}
}

// markWelcome: merkt für den Browser, dass gerade eine Anmeldung stattgefunden hat (Cookie ohne HttpOnly, damit
// das Skript es nach dem Abspielen löschen kann; enthält nichts Geheimes).
func markWelcome(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: soundCookieLogin, Value: "1", Path: "/", MaxAge: 300, SameSite: http.SameSiteLaxMode})
}

// ── eigene Wahl (Mein Konto) ──────────────────────────────────

// setOwnSounds merkt nur die beiden Schlüssel sndw/sndf; alles andere in ui_areas bleibt. Vorgaben werden nicht
// gespeichert.
func (h *Handler) setOwnSounds(ctx context.Context, uid, welcome, fault string) error {
	welcome, fault = normWelcome(welcome), normFault(fault)
	if welcome == soundWelcomeLogin {
		welcome = ""
	}
	if fault == soundFaultOff {
		fault = ""
	}
	if h.db == nil { // nur Tests ohne Datenbank
		p := h.ownAreaPrefs(ctx, uid)
		p.SndWelcome, p.SndFault = welcome, fault
		return h.setOwnAreaPrefs(ctx, uid, p)
	}
	_, err := h.db.Exec(ctx, `UPDATE users SET ui_areas = NULLIF(
		(COALESCE(ui_areas, '{}'::jsonb) - 'sndw' - 'sndf')
		|| CASE WHEN $2::text <> '' THEN jsonb_build_object('sndw', $2::text) ELSE '{}'::jsonb END
		|| CASE WHEN $3::text <> '' THEN jsonb_build_object('sndf', $3::text) ELSE '{}'::jsonb END, '{}'::jsonb)
		WHERE id = $1::uuid`, uid, welcome, fault)
	return err
}

// SoundsSaveWeb: POST /account/sounds (welcome=login|day|off, fault=off|all|maint) – jede angemeldete Person für
// sich, kein Recht nötig.
func (h *Handler) SoundsSaveWeb(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	if u.ID == "" || u.IsSystemUser {
		http.Error(w, "nicht möglich", http.StatusForbidden)
		return
	}
	if err := h.setOwnSounds(r.Context(), u.ID, r.FormValue("welcome"), r.FormValue("fault")); err != nil {
		http.Error(w, friendlyDBError(err), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/account#account-sounds", http.StatusSeeOther)
}

// ── neue Störung erkennen ─────────────────────────────────────

// soundFaultAnswer: Antwort von GET /api/klang/stoerung.
type soundFaultAnswer struct {
	Now int64    `json:"now"` // Unix-Millisekunden der Datenbank, nächstes „seit“ (der Browser zieht eine Minute Überlappung ab)
	IDs []string `json:"ids"` // neue Störungen, die die Person sehen darf und die zu ihrer Wahl passen
}

// soundMaySeeFaults: Leserecht für Störungen wie der Menüeintrag in nav.go.
func (h *Handler) soundMaySeeFaults(r *http.Request) bool {
	return h.hasPerm(r, "faults.view") || h.hasPerm(r, "faults.edit") || h.hasPerm(r, "faults.resolve")
}

// SoundFaultPoll: GET /api/klang/stoerung?seit=<ms>. Ohne „seit“ oder bei ausgeschaltetem Störungsklang kommt nur die
// Zeit zurück. Sichtbarkeit wie in der Störungsliste (workCards: Abteilung, Kategorie); eigene Meldungen zählen
// nicht. „Nur Instandhaltung“ = mir zugewiesen oder an meine Gruppe, oder noch ohne Zuständigen, wenn ich Verteiler
// der Störungen bin.
func (h *Handler) SoundFaultPoll(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	w.Header().Set("Cache-Control", "no-store")
	if u.ID == "" || u.IsSystemUser || h.db == nil {
		http.Error(w, "nicht möglich", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	ans := soundFaultAnswer{IDs: []string{}}
	var nowMs int64
	if err := h.db.QueryRow(ctx, `SELECT (extract(epoch FROM clock_timestamp()) * 1000)::bigint`).Scan(&nowMs); err != nil {
		nowMs = time.Now().UnixMilli()
	}
	ans.Now = nowMs
	mode := normFault(h.ownAreaPrefs(ctx, u.ID).SndFault)
	since, _ := strconv.ParseInt(r.URL.Query().Get("seit"), 10, 64)
	// Leserecht für Störungen wie der Menüeintrag (nav.go): ohne Recht kommt nur die Zeit zurück
	if !h.soundMaySeeFaults(r) {
		mode = soundFaultOff
	}
	if mode != soundFaultOff && since > 0 {
		if oldest := nowMs - soundPollWindow.Milliseconds(); since < oldest {
			since = oldest
		}
		k := workKinds["fault"]
		where := `r.archived_at IS NULL AND r.status::text IN (` + quotedList(k.OpenStatuses) + `)
			AND r.created_at > to_timestamp(` + strconv.FormatInt(since, 10) + `/1000.0) AND r.created_by IS DISTINCT FROM $1::uuid`
		cards := h.workCards(r, k, where, `r.created_at`, false)
		broker := false
		if mode == soundFaultMaint {
			broker = slices.Contains(h.brokerIDsByColumn(ctx, k.BrokerColumn), u.ID)
		}
		for _, c := range cards {
			if mode == soundFaultAll || c.Mine || (broker && c.Unassigned) {
				ans.IDs = append(ans.IDs, c.ID)
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(ans)
}

// ── Karte „Klänge“ unter Verwaltung → Gestaltung ──────────────

// soundCardMsgs: Meldungen der Karte (Schlüssel in ?klaenge=).
var soundCardMsgs = map[string]struct {
	Text string
	Err  bool
}{
	"gespeichert": {"Klang gespeichert.", false},
	"entfernt":    {"Eigener Klang entfernt – es gilt wieder der Standardklang.", false},
	"leer":        {"Keine Datei empfangen (höchstens 1 MB).", true},
	"format":      {"Bitte eine Klangdatei als MP3, OGG oder WAV hochladen.", true},
	"gross":       {"Die Klangdatei darf höchstens 1 MB groß sein.", true},
	"fehler":      {"Der Klang konnte nicht gespeichert werden.", true},
}

// soundCardRow: ein Platz der Karte.
type soundCardRow struct {
	Key, Label string
	URL        string // wirksamer Klang (zum Anhören)
	Custom     bool   // eigene Datei hochgeladen
}

// soundCardData: Karte „Klänge“ (widgets/sounds_card.gohtml).
type soundCardData struct {
	CanEdit bool // branding.sounds überall
	Msg     string
	MsgErr  bool
	Rows    []soundCardRow
}

func (h *Handler) soundCard(r *http.Request) soundCardData {
	c := soundCardData{CanEdit: h.hasPermEverywhere(r, permBrandingSounds)}
	if m, ok := soundCardMsgs[r.URL.Query().Get("klaenge")]; ok {
		c.Msg, c.MsgErr = m.Text, m.Err
	}
	b := h.branding()
	for _, s := range soundSlots {
		custom := b.SoundWelcome
		if s.Key == "fault" {
			custom = b.SoundFault
		}
		c.Rows = append(c.Rows, soundCardRow{Key: s.Key, Label: s.Label, URL: soundURLFor(custom, s), Custom: soundFileURL(custom) != ""})
	}
	return c
}

func soundCardDone(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, soundCardPath+"?klaenge="+url.QueryEscape(code)+soundCardAnchor, http.StatusSeeOther)
}

// SoundUploadWeb: POST /admin/gestaltung/klaenge/{slot} (Datei im Feld „sound“, welcome | fault).
func (h *Handler) SoundUploadWeb(w http.ResponseWriter, r *http.Request) {
	if !h.hasPermEverywhere(r, permBrandingSounds) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	slot, ok := soundSlotByKey(chi.URLParam(r, "slot"))
	if !ok || h.db == nil {
		http.Error(w, "unbekannt", http.StatusNotFound)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, soundMaxBytes+(1<<20))
	file, _, err := r.FormFile("sound")
	if err != nil {
		soundCardDone(w, r, "leer")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, soundMaxBytes+1))
	if err != nil {
		soundCardDone(w, r, "fehler")
		return
	}
	ext, verr := validateSound(data)
	if verr != nil {
		code := "format"
		if len(data) > soundMaxBytes {
			code = "gross"
		} else if len(data) == 0 {
			code = "leer"
		}
		soundCardDone(w, r, code)
		return
	}
	ctx, lg := r.Context(), componentLog("konfiguration")
	if err := os.MkdirAll(brandingDir, 0o755); err != nil {
		lg.Error().Err(err).Msg("klang speichern")
		soundCardDone(w, r, "fehler")
		return
	}
	name := "sound-" + slot.Key + "-" + randomHex(8) + ext
	if err := os.WriteFile(filepath.Join(brandingDir, name), data, 0o644); err != nil {
		lg.Error().Err(err).Msg("klang speichern")
		soundCardDone(w, r, "fehler")
		return
	}
	old := h.appSetting(ctx, slot.Setting, "")
	if err := h.setAppSetting(ctx, slot.Setting, "/"+brandingDir+"/"+name); err != nil {
		lg.Error().Err(err).Msg("klang speichern")
		_ = os.Remove(filepath.Join(brandingDir, name))
		soundCardDone(w, r, "fehler")
		return
	}
	if old = soundFileURL(old); old != "" {
		_ = os.Remove(brandFile(old))
	}
	resetBrandingCache()
	lg.Info().Str("klang", slot.Key).Str("user", getUser(r).ID).Msg("klang hochgeladen")
	soundCardDone(w, r, "gespeichert")
}

// SoundDeleteWeb: POST /admin/gestaltung/klaenge/{slot}/delete – zurück zum Standardklang.
func (h *Handler) SoundDeleteWeb(w http.ResponseWriter, r *http.Request) {
	if !h.hasPermEverywhere(r, permBrandingSounds) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	slot, ok := soundSlotByKey(chi.URLParam(r, "slot"))
	if !ok || h.db == nil {
		http.Error(w, "unbekannt", http.StatusNotFound)
		return
	}
	ctx := r.Context()
	old := soundFileURL(h.appSetting(ctx, slot.Setting, ""))
	if err := h.setAppSetting(ctx, slot.Setting, ""); err != nil {
		componentLog("konfiguration").Error().Err(err).Msg("klang entfernen")
		soundCardDone(w, r, "fehler")
		return
	}
	if old != "" {
		_ = os.Remove(brandFile(old))
	}
	resetBrandingCache()
	soundCardDone(w, r, "entfernt")
}
