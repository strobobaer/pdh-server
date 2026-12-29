package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/integrations/snmp"
)

// SNMP – Oberfläche (0.80.22; Auswahl der Art ab 0.82.504). Speicher in snmp_store.go, Abgleich in it_net_snmp.go,
// Vorlagen in web/templates/widgets/snmp.gohtml.
//
// Reiter „SNMP“ der Server-Einstellungen (Zugangsprofile):
//
//	POST /admin/server-config/snmp/profiles              Profil anlegen (system.snmp)
//	POST /admin/server-config/snmp/profiles/{id}         Profil ändern (system.snmp; leeres Kennwort = unverändert)
//	POST /admin/server-config/snmp/profiles/{id}/delete  Profil löschen (nur Bereichsadministrator: system.snmp_admin)
//
// Karte „SNMP-Geräte“ der Seite /it/net (Geräteliste):
//
//	POST /it/net/snmp/targets               Gerät hinzufügen (it.netsync)
//	POST /it/net/snmp/targets/{id}          Adresse, Port, Profil ändern (it.netsync)
//	POST /it/net/snmp/targets/{id}/enabled  Abfrage ein-/ausschalten (it.netsync; on=1|0)
//	POST /it/net/snmp/targets/{id}/check    „Prüfen“: Gerät sofort fragen, nichts speichern (it.netsync)
//	POST /it/net/snmp/targets/{id}/remove   aus der Liste entfernen (nur Bereichsadministrator IT: it.admin)
//
// Kennwörter und Community stehen nie in einer Antwort, einer Meldung oder im Protokoll.

// permSNMPAdmin: Bereichsadministrator der SNMP-Zugangsprofile – als Einziger darf er ein
// Profil endgültig löschen (areaAdminPerm, gateRules). Das Recht allein genügt für den Reiter.
const permSNMPAdmin = "system.snmp_admin"

const (
	snmpCheckTimeout = 25 * time.Second
	// snmpNeutralErr: Meldung bei einem Programm- oder Datenbankfehler (Näheres nur im Protokoll).
	snmpNeutralErr = "Das hat nicht geklappt. Näheres steht im Server-Protokoll."
)

var errSNMPBlocked = snmpInputErr("Am Spiegelserver und während der Wartung lassen sich die SNMP-Zugangsprofile nicht ändern")

// snmpMayDelete: Bereichsadministrator der SNMP-Zugangsprofile?
func (h *Handler) snmpMayDelete(r *http.Request) bool {
	if h.hasPermHook != nil { // nur in Tests
		return h.hasPermHook(r, permSNMPAdmin)
	}
	if h.rbac == nil {
		return false
	}
	return h.isAreaAdmin(r, "snmp", "")
}

// snmpCanManage: Reiter sehen, Profile anlegen und ändern – mit system.snmp oder als
// Bereichsadministrator (system.snmp_admin allein genügt).
func (h *Handler) snmpCanManage(r *http.Request) bool {
	if h.rbac == nil && h.hasPermHook == nil {
		return false
	}
	return h.hasPerm(r, permSNMP) || h.snmpMayDelete(r)
}

// snmpMsg: Erfolgsmeldung aus mehreren Sätzen, je Sprache übersetzt.
type snmpMsg []error

func (m snmpMsg) in(lang string) string {
	out := make([]string, len(m))
	for i, e := range m {
		out[i] = trErr(lang, e)
	}
	return strings.Join(out, " ")
}

// snmpErrText: Klartext für die Oberfläche. Unbekannte Fehler werden nur protokolliert.
func snmpErrText(err error, what string) string {
	if text, ok := snmpUserText(err); ok {
		return text
	}
	componentLog("snmp").Error().Err(err).Str("aktion", what).Msg("snmp")
	return snmpNeutralErr
}

// snmpErrSaid: der Fehler für die Seite. Eine Meldung mit Platzhaltern bleibt übersetzbar, alles
// andere ist der geprüfte Text aus snmpErrText.
func snmpErrSaid(err error, text string) error {
	var te *trError
	if errors.As(err, &te) {
		return te
	}
	return errors.New(text)
}

// ── Reiter „SNMP“ ────────────────────────────────────────────

// snmpProtoOpt: ein Verfahren in der Auswahl.
type snmpProtoOpt struct {
	Key, Name string
	Old       bool // veraltet (SHA-1)
	Bad       bool // unsicher (MD5, DES)
}

// snmpProfileForm: Formularwerte eines Profils – ohne Kennwörter und Community. Has…: Das
// Geheimnis ist schon hinterlegt, das Feld darf beim Ändern leer bleiben.
type snmpProfileForm struct {
	Name, Mode, User, Auth, Priv   string
	HasCommunity, HasAuth, HasPriv bool
	Stand                          string // SNMPProfile.Stand beim Öffnen (nur „Ändern“)
	Refused                        bool   // dieses Formular wurde gerade abgelehnt
	// Benutztes v3-Profil: Geräte, an die nach dem Umstellen auf v1/v2c die Community ginge, und
	// das Kennzeichen dieser Liste (snmpOpenList). Sonst leer.
	OpenTargets []SNMPTarget
	OpenList    string
}

// M: die gewählte Art; bei einer unbekannten die Vorgabe.
func (f snmpProfileForm) M() snmp.Mode {
	m, ok := snmp.ModeOf(f.Mode)
	if !ok {
		m, _ = snmp.ModeOf("")
	}
	return m
}

// ModesFor: die Arten, die eine Angabe brauchen (für data-snmp-for, mit Leerzeichen getrennt).
func (f snmpProfileForm) ModesFor(what string) string {
	var keys []string
	for _, m := range snmp.Modes() {
		if what == "community" && m.Community || what == "user" && m.User() || what == "auth" && m.Auth || what == "priv" && m.Priv {
			keys = append(keys, m.Key)
		}
	}
	return strings.Join(keys, " ")
}

// withDefaults füllt Verfahren vor, die die gespeicherte Art nicht hat – damit beim
// Wechsel der Art der Vorschlag dasteht und nicht das erste der Liste.
func (f snmpProfileForm) withDefaults() snmpProfileForm {
	f.Mode = f.M().Key
	if f.Auth == "" {
		f.Auth = snmp.DefaultAuthProto
	}
	if f.Priv == "" {
		f.Priv = snmp.DefaultPrivProto
	}
	return f
}

// snmpProfileRow: eine Zeile der Profilliste.
type snmpProfileRow struct {
	SNMPProfile
	AuthName, PrivName string
	M                  snmp.Mode       // Art der Abfrage
	AuthOld            bool            // Anmelde-Verfahren gilt als veraltet
	Bad                bool            // MD5 oder DES
	Form               snmpProfileForm // Werte des Formulars „Ändern“
	Open               bool            // Formular „Ändern“ aufgeklappt (nach einem Fehler)
}

// snmpTab: Reiter „SNMP“ (widgets/snmp.gohtml). Kennwörter sind nie darin.
type snmpTab struct {
	Can        bool // system.snmp oder Bereichsadministrator
	CanDelete  bool // Bereichsadministrator (system.snmp_admin)
	Msg, Err   string
	Profiles   []snmpProfileRow
	New        snmpProfileForm // Formular „Neues Profil“
	Modes      []snmp.Mode
	AuthProtos []snmpProtoOpt
	PrivProtos []snmpProtoOpt
	NewFrame   bool // neuer Rahmen: „Ändern“ speichert über das Menüband (data-settings-form), kein Knopf „Speichern“
}

func snmpProtoOpts(list []snmp.Proto) []snmpProtoOpt {
	out := make([]snmpProtoOpt, 0, len(list))
	for _, p := range list {
		out = append(out, snmpProtoOpt{Key: p.Key, Name: p.Name, Old: snmp.Deprecated(p.Key), Bad: snmp.Insecure(p.Key)})
	}
	return out
}

// snmpTabFor liest nur die Datenbank – es geht keine Anfrage an ein Gerät.
func (h *Handler) snmpTabFor(ctx context.Context, r *http.Request) snmpTab {
	t := snmpTab{Can: h.snmpCanManage(r), NewFrame: h.newFrameFor(r)}
	if !t.Can {
		return t
	}
	t.CanDelete = h.snmpMayDelete(r)
	t.AuthProtos, t.PrivProtos = snmpProtoOpts(snmp.AuthProtos()), snmpProtoOpts(snmp.PrivProtos())
	t.Modes = snmp.Modes()
	t.New = snmpProfileForm{}.withDefaults()
	if h.db == nil {
		return t
	}
	list, err := h.snmpProfiles(ctx)
	if err != nil {
		t.Err = snmpErrText(err, "profile lesen")
		return t
	}
	targets, err := h.snmpTargets(ctx)
	if err != nil {
		t.Err = snmpErrText(err, "geräteliste lesen")
		return t
	}
	of := map[string][]SNMPTarget{}
	for _, g := range targets {
		of[g.ProfileID] = append(of[g.ProfileID], g)
	}
	for _, p := range list {
		form := snmpProfileForm{Name: p.Name, Mode: p.Mode, User: p.User, Auth: p.AuthProto, Priv: p.PrivProto, Stand: p.Stand()}.withDefaults()
		m := form.M()
		form.HasCommunity, form.HasAuth, form.HasPriv = m.Community, m.Auth, m.Priv
		if !m.Community && len(of[p.ID]) > 0 {
			form.OpenTargets, form.OpenList = of[p.ID], snmpOpenList(of[p.ID])
		}
		t.Profiles = append(t.Profiles, snmpProfileRow{SNMPProfile: p, M: m,
			AuthName: snmp.ProtoName(p.AuthProto), PrivName: snmp.ProtoName(p.PrivProto), AuthOld: snmp.Deprecated(p.AuthProto),
			Bad: snmp.Insecure(p.AuthProto) || snmp.Insecure(p.PrivProto), Form: form})
	}
	return t
}

func (h *Handler) snmpRender(w http.ResponseWriter, r *http.Request, t snmpTab) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	writePanel(w, func(b io.Writer) error {
		tm, err := h.tmpl.Clone()
		if err != nil {
			return err
		}
		return bindLang(tm, h.requestLang(r)).ExecuteTemplate(b, "snmp-panel", t)
	}, func(err error) string {
		return fmt.Sprintf(`<div id="snmp-panel" class="sc-sub" style="color:var(--red)">SNMP: %s</div>`, esc(err.Error()))
	})
}

func snmpProfileInput(r *http.Request) SNMPProfileInput {
	return SNMPProfileInput{Name: r.FormValue("name"), Mode: r.FormValue("mode"), Community: r.FormValue("community"), User: r.FormValue("username"),
		AuthProto: r.FormValue("auth_proto"), AuthPass: r.FormValue("auth_pass"),
		PrivProto: r.FormValue("priv_proto"), PrivPass: r.FormValue("priv_pass"), Stand: r.FormValue("stand"),
		OpenList: r.FormValue("open_list"), OpenOK: r.FormValue("open_ok") == "1"}
}

// snmpProfileAct: Recht prüfen, Aktion ausführen, protokollieren, melden, Reiter-Karte neu
// zeichnen. Nach einem Fehler behält das betroffene Formular die Eingaben – ohne Kennwörter
// und Community – und die Antwort nennt das Feld (setFieldHead).
func (h *Handler) snmpProfileAct(w http.ResponseWriter, r *http.Request, allowed bool, what, id string,
	do func(ctx context.Context) (snmpMsg, error)) {
	if !allowed {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var said snmpMsg
	var err error
	if h.Mirror().On || h.MaintLocked() {
		err = errSNMPBlocked
	} else {
		said, err = do(ctx)
	}
	msg, lang := said.in(defaultLang), h.requestLang(r) // Protokoll und Nachricht deutsch, die Seite in der Sprache der Person
	uid := getUser(r).ID
	lg := componentLog("snmp")
	errText := ""
	if err != nil {
		errText = snmpErrText(err, what)
		lg.Warn().Str("von", uid).Str("aktion", what).Str("fehler", errText).Msg("snmp")
	} else {
		lg.Info().Str("von", uid).Str("aktion", what).Str("meldung", msg).Msg("snmp")
		if h.itNet.snmpNotify != nil {
			h.itNet.snmpNotify(ctx, msg)
		} else if h.db != nil {
			h.notifyAdmins(ctx, "📡 **SNMP-Zugangsprofile geändert** von "+h.chatUserName(ctx, uid)+": "+msg)
		}
	}
	t := h.snmpTabFor(ctx, r)
	t.Msg = said.in(lang)
	if err != nil {
		said := snmpErrSaid(err, errText)
		t.Err = trErr(lang, said)
		// der Bereich kommt mit 200: die Seite erkennt Fehler und Feld an den Kopfzeilen
		setFieldHead(w, lang, inField(snmpErrField(err), said))
		in := snmpProfileInput(r)
		form := snmpProfileForm{Name: strings.TrimSpace(in.Name), Mode: in.Mode, User: strings.TrimSpace(in.User),
			Auth: in.AuthProto, Priv: in.PrivProto, Refused: true}.withDefaults()
		if id == "" && what == "profil-anlegen" {
			t.New = form
		}
		for i := range t.Profiles {
			if t.Profiles[i].ID == id && what == "profil-aendern" {
				old := t.Profiles[i].Form
				if errors.Is(err, errSNMPStale) { // den aktuellen Stand zeigen, nicht die alten Eingaben
					t.Profiles[i].Form.Refused, t.Profiles[i].Open = true, true
					continue
				}
				form.Stand = in.Stand
				form.HasCommunity, form.HasAuth, form.HasPriv = old.HasCommunity, old.HasAuth, old.HasPriv
				form.OpenTargets, form.OpenList = old.OpenTargets, old.OpenList // die aktuelle Liste, nie schon bestätigt
				t.Profiles[i].Form, t.Profiles[i].Open = form, true
			}
		}
	}
	h.snmpRender(w, r, t)
}

// SNMPProfileCreateWeb: POST /admin/server-config/snmp/profiles
// (name, mode, community, username, auth_proto, auth_pass, priv_proto, priv_pass)
func (h *Handler) SNMPProfileCreateWeb(w http.ResponseWriter, r *http.Request) {
	h.snmpProfileAct(w, r, h.snmpCanManage(r), "profil-anlegen", "", func(ctx context.Context) (snmpMsg, error) {
		in := snmpProfileInput(r)
		if _, err := h.snmpProfileCreate(ctx, in); err != nil {
			return nil, err
		}
		msg := snmpMsg{trErrorf(snmpSaidNew, strings.TrimSpace(in.Name), trWord(snmpModeShort(in.Mode)))}
		return append(msg, snmpStoredText(in)...), nil
	})
}

// Sätze der Erfolgsmeldungen (übersetzt; in snmpSaid für die Prüfung der Sprachdateien).
const (
	snmpSaidNew         = "Zugangsprofil „%s“ angelegt (%s)."
	snmpSaidSaved       = "Zugangsprofil „%s“ gespeichert."
	snmpSaidComStored   = "Die Community ist verschlüsselt gespeichert."
	snmpSaidBothStored  = "Die Kennwörter sind verschlüsselt gespeichert."
	snmpSaidAuthStored  = "Das Kennwort ist verschlüsselt gespeichert."
	snmpSaidComNew      = "Community neu hinterlegt."
	snmpSaidBothNew     = "Beide Kennwörter neu hinterlegt."
	snmpSaidAuthNew     = "Kennwort der Anmeldung neu hinterlegt."
	snmpSaidPrivNew     = "Kennwort der Verschlüsselung neu hinterlegt."
	snmpSaidComSame     = "Die Community bleibt unverändert."
	snmpSaidBothSame    = "Die Kennwörter bleiben unverändert."
	snmpSaidAuthSame    = "Das Kennwort bleibt unverändert."
	snmpSaidMode        = "Art der Abfrage: jetzt %s. Zugangsdaten, die diese Art nicht braucht, sind gelöscht."
	snmpSaidOpenTargets = "Geräte mit diesem Profil: %d. An sie geht die Community ab jetzt unverschlüsselt."
	snmpSaidDeleted     = "Zugangsprofil „%s“ gelöscht."
	snmpSaidInUse1      = "Das Profil „%s“ wird noch von 1 Gerät genutzt und bleibt deshalb bestehen. Gib dem Gerät unter IT-Assets → Netz-Abgleich erst ein anderes Profil oder entferne es aus der Liste."
	snmpSaidInUse       = "Das Profil „%s“ wird noch von %d Geräten genutzt und bleibt deshalb bestehen. Gib den Geräten unter IT-Assets → Netz-Abgleich erst ein anderes Profil oder entferne sie aus der Liste."
	// Geräteliste (Karte „SNMP-Geräte“)
	snmpSaidDevNew   = "Gerät %s hinzugefügt. Mit „Prüfen“ siehst du sofort, ob es antwortet; ein IT-Asset entsteht beim nächsten Abgleich."
	snmpSaidDevSaved = "Gerät %s gespeichert. Das IT-Asset bleibt dasselbe."
	snmpSaidDevOn    = "Abfrage eingeschaltet. Das Gerät wird beim nächsten Abgleich wieder gefragt."
	snmpSaidDevOff   = "Abfrage ausgeschaltet. Das IT-Asset bleibt und steht ab dem nächsten Abgleich auf „unbekannt“ – es entsteht kein Alarm."
	snmpSaidDevGone  = "Gerät aus der Liste entfernt. Das IT-Asset bleibt bestehen und wird nicht mehr abgeglichen."
)

var snmpSaid = []string{snmpSaidNew, snmpSaidSaved, snmpSaidComStored, snmpSaidBothStored, snmpSaidAuthStored, snmpSaidComNew, snmpSaidBothNew,
	snmpSaidAuthNew, snmpSaidPrivNew, snmpSaidComSame, snmpSaidBothSame, snmpSaidAuthSame, snmpSaidMode, snmpSaidOpenTargets,
	snmpSaidDeleted, snmpSaidInUse1, snmpSaidInUse, snmpSaidDevNew, snmpSaidDevSaved, snmpSaidDevOn, snmpSaidDevOff, snmpSaidDevGone}

// snmpModeShort: kurzer Name der Art für Meldungen.
func snmpModeShort(key string) string {
	m, _ := snmp.ModeOf(key)
	return m.Short
}

// snmpStoredText: was beim Anlegen verschlüsselt gespeichert wurde.
func snmpStoredText(in SNMPProfileInput) snmpMsg {
	switch m, _ := snmp.ModeOf(in.Mode); {
	case m.Community:
		return snmpMsg{trErrorf(snmpSaidComStored)}
	case m.Priv:
		return snmpMsg{trErrorf(snmpSaidBothStored)}
	case m.Auth:
		return snmpMsg{trErrorf(snmpSaidAuthStored)}
	}
	return nil
}

// snmpChangedText: was sich beim Ändern an den Zugangsdaten getan hat – nie deren Inhalt.
// old: das Profil vorher.
func snmpChangedText(in SNMPProfileInput, old SNMPProfile) snmpMsg {
	in.forget()
	m, _ := snmp.ModeOf(in.Mode)
	var msg snmpMsg
	say := func(text string, args ...any) { msg = append(msg, trErrorf(text, args...)) }
	switch {
	case in.Community != "":
		say(snmpSaidComNew)
	case in.AuthPass != "" && in.PrivPass != "":
		say(snmpSaidBothNew)
	case in.AuthPass != "":
		say(snmpSaidAuthNew)
	case in.PrivPass != "":
		say(snmpSaidPrivNew)
	case m.Community:
		say(snmpSaidComSame)
	case m.Priv:
		say(snmpSaidBothSame)
	case m.Auth:
		say(snmpSaidAuthSame)
	}
	if old.Mode != "" && old.Mode != m.Key {
		say(snmpSaidMode, trWord(m.Short))
		if was, _ := snmp.ModeOf(old.Mode); m.Community && !was.Community && old.Targets > 0 {
			say(snmpSaidOpenTargets, old.Targets)
		}
	}
	return msg
}

// SNMPProfileUpdateWeb: POST /admin/server-config/snmp/profiles/{id} – leere Kennwörter bleiben
// unverändert; stand nennt den Stand, den das Formular zeigte. Ein benutztes Profil auf v1/v2c umstellen
// schickt die Community an alle seine Geräte: dafür gilt dasselbe Recht wie in snmpBindErr.
func (h *Handler) SNMPProfileUpdateWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	h.snmpProfileAct(w, r, h.snmpCanManage(r), "profil-aendern", id, func(ctx context.Context) (snmpMsg, error) {
		in := snmpProfileInput(r)
		var old SNMPProfile
		if list, err := h.snmpProfiles(ctx); err == nil { // nur für die Meldung
			for _, p := range list {
				if p.ID == id {
					old = p
				}
			}
		}
		if err := h.snmpProfileUpdate(ctx, id, in); err != nil {
			return nil, err
		}
		return append(snmpMsg{trErrorf(snmpSaidSaved, strings.TrimSpace(in.Name))}, snmpChangedText(in, old)...), nil
	})
}

// SNMPProfileDeleteWeb: POST /admin/server-config/snmp/profiles/{id}/delete – endgültig
// löschen darf nur der Bereichsadministrator; nur, solange kein Gerät das Profil benutzt.
func (h *Handler) SNMPProfileDeleteWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	h.snmpProfileAct(w, r, h.snmpMayDelete(r), "profil-loeschen", id, func(ctx context.Context) (snmpMsg, error) {
		name := id
		used := 0
		if list, err := h.snmpProfiles(ctx); err == nil {
			for _, p := range list {
				if p.ID == id {
					name, used = p.Name, p.Targets
				}
			}
		}
		err := h.snmpProfileDelete(ctx, id)
		if errors.Is(err, errSNMPProfileInUse) {
			return nil, snmpProfileInUseErr(name, used)
		}
		if err != nil {
			return nil, err
		}
		return snmpMsg{trErrorf(snmpSaidDeleted, name)}, nil
	})
}

// snmpProfileInUseErr: verständliche Meldung, warum sich ein Profil nicht löschen lässt.
func snmpProfileInUseErr(name string, used int) error {
	switch {
	case used == 1:
		return trErrorf(snmpSaidInUse1, name)
	case used > 1:
		return trErrorf(snmpSaidInUse, name, used)
	}
	return errSNMPProfileInUse
}

// ── Karte „SNMP-Geräte“ auf /it/net ──────────────────────────

// ITNetSNMPRow: eine Zeile der Geräteliste.
type ITNetSNMPRow struct {
	SNMPTarget
	StateLabel, StateClass string
	ModeLabel              string // Art der Abfrage aus dem Profil, z. B. „v2c“
	LastOKText             string
	Open                   bool // Formular „Bearbeiten“ aufgeklappt (nach einem Fehler)
	// CanRemove: it.admin – und hat der Eintrag ein Asset, it.admin für genau dieses Asset
	// (Abteilung), so wie „Quelle trennen“ am Asset je Datensatz prüft.
	CanRemove bool
	// AddrLocked: Adresse und Port sind für diese Person gesperrt (snmpBindErr).
	AddrLocked bool
}

// snmpProfileOpt: ein Profil in der Auswahl der Geräteliste. Locked: v1/v2c ohne das Recht
// dafür – das Gerät darf es behalten, aber nicht neu bekommen (snmpBindErr).
type snmpProfileOpt struct {
	Value, Label string
	Locked       bool
}

// ITNetSNMPCard: Karte „SNMP-Geräte“ (Vorlage itn-snmp in widgets/snmp.gohtml).
type ITNetSNMPCard struct {
	CanSetup    bool // it.netsync
	CanRemove   bool // it.admin – aus der Liste entfernen (je Zeile: ITNetSNMPRow.CanRemove)
	CanProfiles bool // darf den Reiter „SNMP“ öffnen
	Profiles    []snmpProfileOpt
	Usable      bool // mindestens ein Profil ist wählbar
	AnyLocked   bool // mindestens ein Profil ist gesperrt
	Rows        []ITNetSNMPRow
	Max         int
	Msg, Err    string
	// Eingaben des Formulars „Gerät hinzufügen“ nach einem Fehler
	NewHost, NewPort, NewProfile string
	NewRefused                   bool // „Gerät hinzufügen“ wurde gerade abgelehnt
}

// itNetSNMPState: Abzeichen einer Zeile der Geräteliste.
func itNetSNMPState(t SNMPTarget) (string, string) {
	switch {
	case !t.Enabled:
		return "aus", "b-gray"
	case t.DetachedAssetID != "":
		return "Asset getrennt", "b-gray"
	case t.AssetID == "":
		return "noch kein Asset", "b-gray"
	}
	return itNetStateBadge(t.NetState)
}

// itNetSNMPCard baut die Karte aus der Datenbank – es geht keine Anfrage an ein Gerät.
func (h *Handler) itNetSNMPCard(r *http.Request) ITNetSNMPCard {
	ctx := r.Context()
	c := ITNetSNMPCard{CanSetup: h.itNetCan(r, permITNetsync, ""), CanRemove: h.itNetCan(r, itNetPermAdmin, ""),
		CanProfiles: h.itNetCan(r, permSNMP, "") || h.itNetCan(r, permSNMPAdmin, ""), Max: snmpMaxTargets, NewPort: strconv.Itoa(snmp.DefaultPort)}
	if h.db == nil {
		return c
	}
	profiles, err := h.snmpProfiles(ctx)
	if err != nil {
		c.Err = snmpErrText(err, "profile lesen")
		return c
	}
	mayOpen := h.snmpCanManage(r)
	for _, p := range profiles {
		o := snmpProfileOpt{Value: p.ID, Label: p.Name, Locked: !mayOpen && snmpBind{mode: p.Mode}.open()}
		c.Usable, c.AnyLocked = c.Usable || !o.Locked, c.AnyLocked || o.Locked
		c.Profiles = append(c.Profiles, o)
	}
	targets, err := h.snmpTargets(ctx)
	if err != nil {
		c.Err = snmpErrText(err, "geräteliste lesen")
		return c
	}
	visible := h.itVisibleIDs(r) // einmal je Anfrage
	for _, t := range targets {
		row := ITNetSNMPRow{SNMPTarget: t, ModeLabel: snmpModeShort(t.ProfileMode),
			AddrLocked: !mayOpen && snmpBind{mode: t.ProfileMode}.open(), CanRemove: c.CanRemove && h.snmpMayRemove(r, t.anyAssetID())}
		if visible != nil { // Name und Zustand fremder Assets nicht zeigen
			if t.AssetID != "" && !visible[t.AssetID] {
				row.AssetID, row.AssetName, row.NetState = "", "", ""
			}
			if t.DetachedAssetID != "" && !visible[t.DetachedAssetID] {
				row.DetachedAssetID, row.DetachedAssetName = "", ""
			}
		}
		row.StateLabel, row.StateClass = itNetSNMPState(row.SNMPTarget)
		if t.LastOK != nil {
			row.LastOKText = alarmTime(*t.LastOK)
		}
		c.Rows = append(c.Rows, row)
	}
	return c
}

func (h *Handler) itNetSNMPRender(w http.ResponseWriter, r *http.Request, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	tm, err := h.tmpl.Clone()
	if err == nil {
		err = bindLang(tm, h.requestLang(r)).ExecuteTemplate(w, name, data)
	}
	if err != nil {
		itNetLog().Error().Err(err).Str("vorlage", name).Msg("snmp-karte zeichnen")
		fmt.Fprint(w, `<div class="itn-note" role="alert" style="color:var(--red)">Die Anzeige ist fehlgeschlagen. Bitte die Seite neu laden.</div>`)
	}
}

// snmpFormPort: Port aus dem Formular (leer → 0 = Standard 161).
func snmpFormPort(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 65535 {
		return 0, errSNMPPort
	}
	return n, nil
}

// itNetSNMPAct: Recht prüfen, Aktion ausführen, protokollieren, Karte neu zeichnen.
// fail richtet die Karte nach einem Fehler her (Eingaben behalten).
func (h *Handler) itNetSNMPAct(w http.ResponseWriter, r *http.Request, perm, what string,
	do func(ctx context.Context) (snmpMsg, error), fail func(c *ITNetSNMPCard)) {
	if !h.itNetCan(r, perm, "") {
		itNetForbidden(w)
		return
	}
	msg, err := do(r.Context())
	lang := h.requestLang(r)
	uid := getUser(r).ID
	errText := ""
	if err != nil {
		errText = snmpErrText(err, what)
		itNetLog().Warn().Str("von", uid).Str("aktion", what).Str("fehler", errText).Msg("snmp-geräteliste")
	} else {
		itNetLog().Info().Str("von", uid).Str("aktion", what).Str("meldung", msg.in(defaultLang)).Msg("snmp-geräteliste")
	}
	c := h.itNetSNMPCard(r)
	c.Msg = msg.in(lang)
	if err != nil {
		said := snmpErrSaid(err, errText)
		c.Err = trErr(lang, said)
		setFieldHead(w, lang, inField(snmpErrField(err), said))
		if fail != nil {
			fail(&c)
		}
	}
	h.itNetSNMPRender(w, r, "itn-snmp", c)
}

// itNetSNMPID: Geräte-ID aus dem Pfad; ok = false → 404 ist schon geschrieben.
func itNetSNMPID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := chi.URLParam(r, "id")
	if !itNetUUIDRe.MatchString(id) {
		http.NotFound(w, r)
		return "", false
	}
	return id, true
}

// ITNetSNMPTargetCreateWeb: POST /it/net/snmp/targets (host, port, profile).
func (h *Handler) ITNetSNMPTargetCreateWeb(w http.ResponseWriter, r *http.Request) {
	host, rawPort, profile := strings.TrimSpace(r.FormValue("host")), r.FormValue("port"), r.FormValue("profile")
	h.itNetSNMPAct(w, r, permITNetsync, "gerät-hinzufügen", func(ctx context.Context) (snmpMsg, error) {
		port, err := snmpFormPort(rawPort)
		if err != nil {
			return nil, err
		}
		if _, err := h.snmpTargetCreate(ctx, host, port, profile, getUser(r).ID, h.snmpCanManage(r)); err != nil {
			return nil, err
		}
		return snmpMsg{trErrorf(snmpSaidDevNew, host)}, nil
	}, func(c *ITNetSNMPCard) {
		c.NewHost, c.NewPort, c.NewProfile, c.NewRefused = host, strings.TrimSpace(rawPort), profile, true
	})
}

// ITNetSNMPTargetUpdateWeb: POST /it/net/snmp/targets/{id} (host, port, profile).
func (h *Handler) ITNetSNMPTargetUpdateWeb(w http.ResponseWriter, r *http.Request) {
	if !h.itNetCan(r, permITNetsync, "") { // vor der ID-Prüfung: ohne Recht keine Auskunft
		itNetForbidden(w)
		return
	}
	id, ok := itNetSNMPID(w, r)
	if !ok {
		return
	}
	host := strings.TrimSpace(r.FormValue("host"))
	h.itNetSNMPAct(w, r, permITNetsync, "gerät-ändern", func(ctx context.Context) (snmpMsg, error) {
		port, err := snmpFormPort(r.FormValue("port"))
		if err != nil {
			return nil, err
		}
		if err := h.snmpTargetUpdate(ctx, id, host, port, r.FormValue("profile"), h.snmpCanManage(r)); err != nil {
			return nil, err
		}
		return snmpMsg{trErrorf(snmpSaidDevSaved, host)}, nil
	}, func(c *ITNetSNMPCard) {
		for i := range c.Rows {
			c.Rows[i].Open = c.Rows[i].ID == id
		}
	})
}

// ITNetSNMPTargetEnabledWeb: POST /it/net/snmp/targets/{id}/enabled (on=1|0).
func (h *Handler) ITNetSNMPTargetEnabledWeb(w http.ResponseWriter, r *http.Request) {
	if !h.itNetCan(r, permITNetsync, "") {
		itNetForbidden(w)
		return
	}
	id, ok := itNetSNMPID(w, r)
	if !ok {
		return
	}
	on := r.FormValue("on") == "1"
	h.itNetSNMPAct(w, r, permITNetsync, "gerät-ein-aus", func(ctx context.Context) (snmpMsg, error) {
		if err := h.snmpTargetSetEnabled(ctx, id, on); err != nil {
			return nil, err
		}
		if on {
			return snmpMsg{trErrorf(snmpSaidDevOn)}, nil
		}
		return snmpMsg{trErrorf(snmpSaidDevOff)}, nil
	}, nil)
}

// snmpMayRemove: Eintrag aus der Liste entfernen – it.admin; hat der Eintrag ein Asset
// (assetID), dann it.admin für genau dieses Asset in seiner Abteilung. Entfernen trennt das
// Asset vom Abgleich, deshalb gilt dieselbe Prüfung je Datensatz wie bei /it/{id}/net-detach.
func (h *Handler) snmpMayRemove(r *http.Request, assetID string) bool {
	if !h.itNetCan(r, itNetPermAdmin, "") {
		return false
	}
	return assetID == "" || h.itNetCan(r, itNetPermAdmin, assetID)
}

// ITNetSNMPTargetRemoveWeb: POST /it/net/snmp/targets/{id}/remove – nur der
// Bereichsadministrator IT (it.admin), bei einem Eintrag mit Asset für dieses Asset.
// Das IT-Asset bleibt und wird nicht mehr abgeglichen.
func (h *Handler) ITNetSNMPTargetRemoveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.itNetCan(r, itNetPermAdmin, "") {
		itNetForbidden(w)
		return
	}
	id, ok := itNetSNMPID(w, r)
	if !ok {
		return
	}
	// Unbekannter Eintrag oder Datenbankfehler: weiter unten meldet snmpTargetRemove den Grund.
	if asset, err := h.snmpTargetAssetID(r.Context(), id); err == nil && !h.snmpMayRemove(r, asset) {
		itNetForbidden(w)
		return
	}
	h.itNetSNMPAct(w, r, itNetPermAdmin, "gerät-entfernen", func(ctx context.Context) (snmpMsg, error) {
		if err := h.snmpTargetRemove(ctx, id); err != nil {
			return nil, err
		}
		return snmpMsg{trErrorf(snmpSaidDevGone)}, nil
	}, nil)
}

// snmpDetailHint: Hinweis zu einer Antwort mit fehlenden Angaben ("" = vollständig).
func snmpDetailHint(d snmp.Detail) string {
	switch {
	case d.TooBig:
		return snmp.MsgTooBig
	case d.Partial:
		return snmp.MsgPartial
	case d.Empty():
		return snmp.MsgEmpty
	}
	return ""
}

// ITNetSNMPCheckView: Ergebnis von „Prüfen“ (Vorlage itn-snmp-check).
type ITNetSNMPCheckView struct {
	Err    string
	Detail snmp.Detail
	Ports  int
	Up     int
	Switch bool
	Hint   string // Antwort ist da, aber unvollständig oder leer
}

// ITNetSNMPTargetCheckWeb: POST /it/net/snmp/targets/{id}/check – fragt das Gerät sofort
// und zeigt, was es antwortet, oder den Fehler in Klartext. Gespeichert wird nichts.
func (h *Handler) ITNetSNMPTargetCheckWeb(w http.ResponseWriter, r *http.Request) {
	if !h.itNetCan(r, permITNetsync, "") {
		itNetForbidden(w)
		return
	}
	id, ok := itNetSNMPID(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), snmpCheckTimeout)
	defer cancel()
	var v ITNetSNMPCheckView
	d, err := h.snmpTargetCheck(ctx, id)
	if err != nil {
		v.Err = tr(h.requestLang(r), snmpErrText(err, "gerät-prüfen"))
	} else {
		v.Detail, v.Ports, v.Switch = d, len(d.Ports), d.Kind == snmp.DeviceSwitch
		v.Hint = snmpDetailHint(d)
		for _, p := range d.Ports {
			if p.Up {
				v.Up++
			}
		}
	}
	h.itNetSNMPRender(w, r, "itn-snmp-check", v)
}
