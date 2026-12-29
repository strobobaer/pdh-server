package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/integrations/snmp"
	"pdh/internal/modules/it/netsync"
)

// SNMP (Zusatz, 0.80.22; alle Arten ab 0.82.504): Zugangsprofile und Geräteliste in der Datenbank. Die Quelle
// des Netz-Abgleichs steht in it_net_snmp.go, die Abfrage selbst in internal/integrations/snmp.
// Kennwörter und die Community (v1/v2c) liegen nur verschlüsselt in der Datenbank, gehen nie zurück an die Oberfläche
// und stehen nie im Protokoll.

const (
	permSNMP = "system.snmp"

	snmpMaxTargets  = 200 // höchstens so viele Geräte in der Liste
	snmpMaxProfiles = 50
	snmpNameMax     = 80
)

// snmpInputErr: Fehler mit Klartext für Anwender (Eingabe oder Zustand, kein Programmfehler).
type snmpInputErr string

func (e snmpInputErr) Error() string { return string(e) }

var (
	errSNMPNotFound     = snmpInputErr("Eintrag nicht gefunden")
	errSNMPNameTaken    = snmpInputErr("Ein Profil mit diesem Namen gibt es schon")
	errSNMPProfileInUse = snmpInputErr("Das Profil wird noch von Geräten benutzt. Erst den Geräten ein anderes Profil geben oder sie aus der Liste entfernen")
	errSNMPProfileLimit = snmpInputErr("Höchstens 50 Zugangsprofile")
	errSNMPNoProfile    = snmpInputErr("Zugangsprofil nicht gefunden")
	errSNMPTargetTaken  = snmpInputErr("Dieses Gerät (Adresse und Port) steht schon in der Liste")
	errSNMPTargetLimit  = snmpInputErr("Höchstens 200 Geräte in der Liste")
	errSNMPSecretUnread = snmpInputErr("Die hinterlegten Zugangsdaten des Profils sind nicht lesbar – bitte neu eintragen")
	errSNMPNameMissing  = snmpInputErr("Name des Profils fehlt")
	errSNMPNameTooLong  = snmpInputErr("Name des Profils: höchstens 80 Zeichen")
	errSNMPPort         = snmpInputErr("Port: bitte eine Zahl von 1 bis 65535 eingeben (üblich: 161)")
	// Beim Ändern: Die gewählte Art braucht eine Angabe, die im Profil noch fehlt.
	errSNMPNeedCommunity = snmpInputErr("Die gewählte Art braucht eine Community – bitte eingeben")
	errSNMPNeedAuth      = snmpInputErr("Die gewählte Art braucht das Kennwort der Anmeldung – bitte eingeben")
	errSNMPNeedPriv      = snmpInputErr("Die gewählte Art braucht das Kennwort der Verschlüsselung – bitte eingeben")
	// Das Formular beruht auf einem älteren Stand des Profils.
	errSNMPStale = snmpInputErr("Das Profil wurde inzwischen geändert – nichts gespeichert. Das Formular zeigt jetzt den aktuellen Stand, bitte die Änderung noch einmal eintragen.")
	// Community unverschlüsselt an eine Adresse: snmpBindErr.
	errSNMPOpenProfile = snmpInputErr("Bei SNMP v1 und v2c geht die Community unverschlüsselt an die Adresse des Geräts. Ein solches Profil zuweisen darf nur, wer das Recht „SNMP-Zugangsprofile verwalten“ hat.")
	errSNMPOpenAddr    = snmpInputErr("Bei SNMP v1 und v2c geht die Community unverschlüsselt an die Adresse des Geräts. Adresse und Port ändern darf nur, wer das Recht „SNMP-Zugangsprofile verwalten“ hat.")
	// Ein benutztes v3-Profil auf v1/v2c umstellen: snmpOpenList.
	errSNMPNeedOpenOK  = snmpInputErr("Nichts gespeichert: Bitte erst die Adressen der Geräte prüfen und bestätigen, dass die Community unverschlüsselt dorthin gehen darf.")
	errSNMPOpenListNew = snmpInputErr("Nichts gespeichert: Die Geräte mit diesem Profil haben sich inzwischen geändert. Bitte die Adressen noch einmal prüfen und bestätigen.")
	errSNMPNoDB        = errors.New("snmp: keine Datenbank")
)

// snmpValidateHostStub: Platzhalter-Adresse, um ein Profil ohne Gerät zu prüfen.
const snmpValidateHostStub = "10.0.0.1"

// snmpUserText: Klartext für Anwender, wenn der Fehler eine Eingabe oder die Antwort eines
// Geräts betrifft; ok = false bei einem Programm- oder Datenbankfehler (dann nur protokollieren).
func snmpUserText(err error) (text string, ok bool) {
	var in snmpInputErr
	if errors.As(err, &in) {
		return string(in), true
	}
	var se *snmp.Error
	if errors.As(err, &se) {
		return se.Msg, true
	}
	var te *trError // Meldung mit Platzhaltern
	if errors.As(err, &te) {
		return te.Error(), true
	}
	return "", false
}

func snmpPgCode(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		if pe.Code == "23001" { // RESTRICT ab PostgreSQL 18: wie 23503 „noch benutzt“
			return "23503"
		}
		return pe.Code
	}
	return ""
}

// snmpErrField: Name des Formularfelds, zu dem ein Fehler gehört ("" = keines).
func snmpErrField(err error) string {
	if f := errField(err); f != "" {
		return f
	}
	if f := snmp.Field(err); f != "" {
		return f
	}
	for _, m := range []struct {
		err   error
		field string
	}{{errSNMPNameMissing, "name"}, {errSNMPNameTooLong, "name"}, {errSNMPNameTaken, "name"}, {errSNMPPort, "port"},
		{errSNMPTargetTaken, "host"}, {errSNMPNoProfile, "profile"}} {
		if errors.Is(err, m.err) {
			return m.field
		}
	}
	return ""
}

// ── Profile ──────────────────────────────────────────────────

// SNMPProfile: ein Zugangsprofil ohne Kennwörter und Community. Angaben, die die Art nicht
// braucht, sind leer.
type SNMPProfile struct {
	ID, Name, User       string
	Mode                 string // Schlüssel aus snmp.Modes
	AuthProto, PrivProto string // Schlüssel aus snmp.AuthProtos / snmp.PrivProtos
	Targets              int    // so viele Geräte benutzen das Profil
	UpdatedAt            time.Time
}

// Stand kennzeichnet den Inhalt, den ein Formular zeigt; snmpProfileUpdate nimmt nur den
// aktuellen an.
func (p SNMPProfile) Stand() string { return p.UpdatedAt.UTC().Format(time.RFC3339Nano) }

// SNMPProfileInput: Eingabe für Anlegen und Ändern. Beim Ändern heißt ein leeres
// Kennwort (eine leere Community) „unverändert“. Mode "" gilt als v3 mit Anmeldung und
// Verschlüsselung.
type SNMPProfileInput struct {
	Name, User          string
	Mode, Community     string
	AuthProto, AuthPass string
	PrivProto, PrivPass string
	Stand               string // nur beim Ändern: SNMPProfile.Stand, auf dem die Eingabe beruht
	// Nur beim Umstellen eines benutzten v3-Profils auf v1/v2c: die gezeigte Geräteliste
	// (snmpOpenList) und die Bestätigung dazu.
	OpenList string
	OpenOK   bool
}

func (in *SNMPProfileInput) clean() error {
	in.Name, in.User = strings.TrimSpace(in.Name), strings.TrimSpace(in.User)
	if in.Name == "" {
		return errSNMPNameMissing
	}
	if utf8.RuneCountInString(in.Name) > snmpNameMax {
		return errSNMPNameTooLong
	}
	in.forget()
	// Art, Benutzer, Community, Verfahren und Kennwörter prüft das Abfrage-Paket (ohne ein Gerät zu fragen).
	return snmp.Config{Host: snmpValidateHostStub, Port: snmp.DefaultPort, Mode: in.Mode, Community: in.Community, User: in.User,
		AuthProto: in.AuthProto, AuthPass: in.AuthPass, PrivProto: in.PrivProto, PrivPass: in.PrivPass}.Validate()
}

// forget leert alles, was die Art nicht braucht – es wird weder geprüft noch gespeichert.
func (in *SNMPProfileInput) forget() {
	m, ok := snmp.ModeOf(in.Mode)
	if !ok {
		return // Validate lehnt die Art ab
	}
	in.Mode = m.Key
	if !m.Community {
		in.Community = ""
	}
	if !m.User() {
		in.User = ""
	}
	if !m.Auth {
		in.AuthProto, in.AuthPass = "", ""
	}
	if !m.Priv {
		in.PrivProto, in.PrivPass = "", ""
	}
}

// snmpSeal verschlüsselt ein Geheimnis eines Profils; ein leeres bleibt leer.
func (h *Handler) snmpSeal(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	return encryptSecret(h.pkiKey(), plain)
}

// snmpProfiles: alle Profile nach Name.
func (h *Handler) snmpProfiles(ctx context.Context) ([]SNMPProfile, error) {
	if h.db == nil {
		return nil, errSNMPNoDB
	}
	rows, err := h.db.Query(ctx, `SELECT p.id::text, p.name, p.mode, p.username, p.auth_proto, p.priv_proto, p.updated_at,
			(SELECT count(*) FROM it_snmp_targets t WHERE t.profile_id = p.id)
		FROM it_snmp_profiles p ORDER BY lower(p.name), p.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SNMPProfile
	for rows.Next() {
		var p SNMPProfile
		if err := rows.Scan(&p.ID, &p.Name, &p.Mode, &p.User, &p.AuthProto, &p.PrivProto, &p.UpdatedAt, &p.Targets); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// snmpProfileCount: Zahl der Profile (0 auch bei einem Fehler).
func (h *Handler) snmpProfileCount(ctx context.Context) int {
	if h.db == nil {
		return 0
	}
	var n int
	_ = h.db.QueryRow(ctx, `SELECT count(*) FROM it_snmp_profiles`).Scan(&n)
	return n
}

// snmpProfileCreate legt ein Profil an und liefert seine ID.
func (h *Handler) snmpProfileCreate(ctx context.Context, in SNMPProfileInput) (string, error) {
	if h.db == nil {
		return "", errSNMPNoDB
	}
	if err := in.clean(); err != nil {
		return "", err
	}
	community, err := h.snmpSeal(in.Community)
	if err != nil {
		return "", err
	}
	auth, err := h.snmpSeal(in.AuthPass)
	if err != nil {
		return "", err
	}
	priv, err := h.snmpSeal(in.PrivPass)
	if err != nil {
		return "", err
	}
	var id string
	err = h.db.QueryRow(ctx, `INSERT INTO it_snmp_profiles (name, username, auth_proto, auth_secret_enc, priv_proto, priv_secret_enc, mode, community_enc)
		SELECT $1, $2, $3, $4, $5, $6, $8, $9 WHERE (SELECT count(*) FROM it_snmp_profiles) < $7
		RETURNING id::text`, in.Name, in.User, in.AuthProto, auth, in.PrivProto, priv, snmpMaxProfiles, in.Mode, community).Scan(&id)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return "", errSNMPProfileLimit
	case snmpPgCode(err) == "23505":
		return "", errSNMPNameTaken
	}
	return id, err
}

// snmpOpenList kennzeichnet die Geräte eines Profils mit Adresse, Port und „Abfrage aus“. Beim Umstellen auf
// v1/v2c gilt die Bestätigung nur für genau die gezeigte Liste – auch Adressen, die jemand ohne
// system.snmp eingetragen hat, sieht so vorher ein Mensch, der Community verschicken lassen darf.
func snmpOpenList(targets []SNMPTarget) string {
	lines := make([]string, len(targets))
	for i, t := range targets {
		lines[i] = fmt.Sprintf("%s %s %d %t", t.ID, t.Host, t.Port, t.Enabled)
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

// snmpProfileTargetsTx: ID, Adresse, Port und Schalter der Geräte eines Profils. Ist das Profil in tx
// gesperrt, kann bis zum Ende keines dazukommen, seine Adresse ändern (snmpModeLock) oder ein- und
// ausgeschaltet werden (netsync.LockSNMPTargets).
func snmpProfileTargetsTx(ctx context.Context, tx pgx.Tx, profileID string) ([]SNMPTarget, error) {
	rows, err := tx.Query(ctx, `SELECT id::text, host, port, enabled FROM it_snmp_targets WHERE profile_id = $1::uuid`, profileID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (t SNMPTarget, err error) {
		return t, r.Scan(&t.ID, &t.Host, &t.Port, &t.Enabled)
	})
}

// snmpProfileUpdate ändert ein Profil. Ein leeres Kennwort (eine leere Community) bleibt, wie
// es ist. Was die gewählte Art nicht braucht, wird gelöscht; braucht sie etwas, das noch
// nicht hinterlegt ist, wird abgelehnt und nichts geändert. Ebenso, wenn das Profil seit
// in.Stand geändert wurde: Ein altes Formular würde sonst eine sichere Art zurückstufen und
// Kennwörter löschen. Ein benutztes v3-Profil wird nur mit bestätigter Geräteliste zu v1/v2c.
func (h *Handler) snmpProfileUpdate(ctx context.Context, id string, in SNMPProfileInput) error {
	if h.db == nil {
		return errSNMPNoDB
	}
	if !itNetUUIDRe.MatchString(id) {
		return errSNMPNotFound
	}
	tx, err := h.db.Begin(ctx) // mit Sperre: zwei gleichzeitige Änderungen dürfen Art und Geheimnisse nicht mischen
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var comEnc, authEnc, privEnc string
	var now SNMPProfile
	err = tx.QueryRow(ctx, `SELECT community_enc, auth_secret_enc, priv_secret_enc, mode, updated_at FROM it_snmp_profiles WHERE id = $1::uuid FOR UPDATE`, id).
		Scan(&comEnc, &authEnc, &privEnc, &now.Mode, &now.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return errSNMPNotFound
	}
	if err != nil {
		return err
	}
	if in.Stand != now.Stand() {
		return errSNMPStale
	}
	// Leer = unverändert: zum Prüfen das gespeicherte Kennwort einsetzen.
	check := in
	check.forget()
	m, _ := snmp.ModeOf(check.Mode) // unbekannte Art: clean lehnt ab
	for _, f := range []struct {
		need      bool
		pass, enc *string
		field     string
		missing   error
	}{{m.Community, &check.Community, &comEnc, "community", errSNMPNeedCommunity},
		{m.Auth, &check.AuthPass, &authEnc, "auth_pass", errSNMPNeedAuth},
		{m.Priv, &check.PrivPass, &privEnc, "priv_pass", errSNMPNeedPriv}} {
		switch {
		case !f.need:
			*f.enc = ""
		case *f.pass != "":
			if *f.enc, err = h.snmpSeal(*f.pass); err != nil {
				return err
			}
		case *f.enc == "":
			return inField(f.field, f.missing)
		default:
			old, derr := decryptSecret(h.pkiKey(), *f.enc)
			if derr != nil || old == "" {
				return inField(f.field, errSNMPSecretUnread)
			}
			*f.pass = old
		}
	}
	if err := check.clean(); err != nil {
		return err
	}
	if m.Community && !(snmpBind{mode: now.Mode}).open() {
		targets, err := snmpProfileTargetsTx(ctx, tx, id)
		switch {
		case err != nil:
			return err
		case len(targets) == 0:
		case in.OpenList != "" && in.OpenList != snmpOpenList(targets):
			return inField("open_ok", errSNMPOpenListNew)
		case in.OpenList == "" || !in.OpenOK:
			return inField("open_ok", errSNMPNeedOpenOK)
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE it_snmp_profiles SET name = $2, username = $3, auth_proto = $4, auth_secret_enc = $5,
			priv_proto = $6, priv_secret_enc = $7, mode = $8, community_enc = $9,
			updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond') WHERE id = $1::uuid`,
		id, check.Name, check.User, check.AuthProto, authEnc, check.PrivProto, privEnc, check.Mode, comEnc)
	switch {
	case snmpPgCode(err) == "23505":
		return errSNMPNameTaken
	case err != nil:
		return err
	case tag.RowsAffected() == 0:
		return errSNMPNotFound
	}
	return tx.Commit(ctx)
}

// snmpProfileDelete löscht ein Profil – nur, solange kein Gerät es benutzt (errSNMPProfileInUse).
func (h *Handler) snmpProfileDelete(ctx context.Context, id string) error {
	if h.db == nil {
		return errSNMPNoDB
	}
	if !itNetUUIDRe.MatchString(id) {
		return errSNMPNotFound
	}
	tag, err := h.db.Exec(ctx, `DELETE FROM it_snmp_profiles WHERE id = $1::uuid`, id)
	switch {
	case snmpPgCode(err) == "23503":
		return errSNMPProfileInUse
	case err != nil:
		return err
	case tag.RowsAffected() == 0:
		return errSNMPNotFound
	}
	return nil
}

// snmpProfileSecrets: Zugang eines Profils im Klartext – nur für die Abfrage, nie für die Anzeige.
type snmpProfileSecrets struct {
	Name, Mode, User              string
	AuthProto, PrivProto          string
	community, authPass, privPass string
}

// String verbirgt Community und Kennwörter (für %v und Protokolle).
func (p snmpProfileSecrets) String() string {
	return "snmpProfileSecrets{" + p.Name + " " + p.Mode + " " + p.User + "}"
}

// GoString verbirgt sie auch bei %#v.
func (p snmpProfileSecrets) GoString() string { return p.String() }

// snmpProfileCols: Spalten eines Profils (Tabelle p) in der Reihenfolge von snmpProfileEnc.dest.
const snmpProfileCols = `p.name, p.mode, p.username, p.community_enc, p.auth_proto, p.auth_secret_enc, p.priv_proto, p.priv_secret_enc`

// snmpProfileEnc: ein Profil, wie es in der Datenbank steht (Geheimnisse verschlüsselt).
type snmpProfileEnc struct {
	name, mode, user, community, authProto, auth, privProto, priv string
}

func (e *snmpProfileEnc) dest() []any {
	return []any{&e.name, &e.mode, &e.user, &e.community, &e.authProto, &e.auth, &e.privProto, &e.priv}
}

// snmpDecryptProfile entschlüsselt genau die Geheimnisse, die die Art braucht.
func (h *Handler) snmpDecryptProfile(e snmpProfileEnc) (snmpProfileSecrets, error) {
	p := snmpProfileSecrets{Name: e.name, Mode: e.mode, User: e.user, AuthProto: e.authProto, PrivProto: e.privProto}
	m, ok := snmp.ModeOf(e.mode)
	if !ok {
		return p, errSNMPSecretUnread
	}
	for _, f := range []struct {
		need bool
		enc  string
		out  *string
	}{{m.Community, e.community, &p.community}, {m.Auth, e.auth, &p.authPass}, {m.Priv, e.priv, &p.privPass}} {
		if !f.need {
			continue
		}
		var err error
		if *f.out, err = decryptSecret(h.pkiKey(), f.enc); err != nil || *f.out == "" {
			return p, errSNMPSecretUnread
		}
	}
	return p, nil
}

func (p snmpProfileSecrets) config(host string, port int) snmp.Config {
	return snmp.Config{Host: host, Port: port, Mode: p.Mode, Community: p.community, User: p.User, AuthProto: p.AuthProto, AuthPass: p.authPass,
		PrivProto: p.PrivProto, PrivPass: p.privPass}
}

// snmpProfileConfig: Zugang zu einem Gerät über das Profil.
func (h *Handler) snmpProfileConfig(ctx context.Context, profileID, host string, port int) (snmp.Config, error) {
	if h.db == nil {
		return snmp.Config{}, errSNMPNoDB
	}
	if !itNetUUIDRe.MatchString(profileID) {
		return snmp.Config{}, errSNMPNoProfile
	}
	var e snmpProfileEnc
	err := h.db.QueryRow(ctx, `SELECT `+snmpProfileCols+` FROM it_snmp_profiles p WHERE p.id = $1::uuid`, profileID).Scan(e.dest()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return snmp.Config{}, errSNMPNoProfile
	}
	if err != nil {
		return snmp.Config{}, err
	}
	p, err := h.snmpDecryptProfile(e)
	if err != nil {
		return snmp.Config{}, err
	}
	return p.config(host, port), nil
}

// ── Geräte ───────────────────────────────────────────────────

// SNMPTarget: eine Zeile der Geräteliste mit Zustand und Link zum Asset.
type SNMPTarget struct {
	ID, Host    string
	Port        int
	ProfileID   string
	ProfileName string
	ProfileMode string // Art der Abfrage (Schlüssel aus snmp.Modes)
	Enabled     bool
	LastOK      *time.Time // letzte Antwort des Geräts
	LastError   string     // Klartext des letzten Fehlers ("" = keiner)
	Note        string     // Hinweis des Abgleichs, z. B. „schon über UniFi bekannt“
	AssetID     string     // eigenes Asset der Quelle SNMP ("" = noch keines)
	AssetName   string
	NetState    string // online, offline, unknown ("" ohne Asset)
	// DetachedAssetID: Das Asset des Geräts ist vom Abgleich getrennt (AssetID bleibt dann leer).
	DetachedAssetID   string
	DetachedAssetName string
}

// anyAssetID: abgeglichenes oder getrenntes Asset des Eintrags ("" = keines).
func (t SNMPTarget) anyAssetID() string {
	if t.AssetID != "" {
		return t.AssetID
	}
	return t.DetachedAssetID
}

// snmpCleanTarget prüft Adresse und Port (0 → 161).
func snmpCleanTarget(host string, port int) (string, int, error) {
	host = strings.ToLower(strings.TrimSpace(host))
	if port == 0 {
		port = snmp.DefaultPort
	}
	if err := snmp.ValidateHost(host); err != nil {
		return "", 0, err
	}
	if port < 1 || port > 65535 {
		return "", 0, errSNMPPort
	}
	return host, port, nil
}

// snmpTargets: die Geräteliste (Adresse, Port).
func (h *Handler) snmpTargets(ctx context.Context) ([]SNMPTarget, error) {
	if h.db == nil {
		return nil, errSNMPNoDB
	}
	rows, err := h.db.Query(ctx, `SELECT t.id::text, t.host, t.port, t.profile_id::text, p.name, p.mode, t.enabled, t.last_ok, t.last_error, t.note,
			COALESCE(a.id::text, ''), COALESCE(a.name, ''), COALESCE(a.net_state, ''), COALESCE(a.net_detached, false)
		FROM it_snmp_targets t
		JOIN it_snmp_profiles p ON p.id = t.profile_id
		LEFT JOIN it_assets a ON a.net_source = $1 AND a.net_external_id = t.id::text
		ORDER BY lower(t.host), t.port, t.id`, h.itNetSNMPName())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SNMPTarget
	for rows.Next() {
		var t SNMPTarget
		var detached bool
		if err := rows.Scan(&t.ID, &t.Host, &t.Port, &t.ProfileID, &t.ProfileName, &t.ProfileMode, &t.Enabled, &t.LastOK, &t.LastError, &t.Note,
			&t.AssetID, &t.AssetName, &t.NetState, &detached); err != nil {
			return nil, err
		}
		if detached {
			t.DetachedAssetID, t.DetachedAssetName = t.AssetID, t.AssetName
			t.AssetID, t.AssetName, t.NetState = "", "", ""
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// snmpBind: Wohin geht der Zugang welches Profils? Leer (host "") = noch kein Gerät.
type snmpBind struct {
	host          string
	port          int
	profile, mode string
}

func (b snmpBind) open() bool {
	m, _ := snmp.ModeOf(b.mode)
	return m.Community
}

// snmpBindErr ist die eine Stelle für die Regel, wer eine Community verschicken lassen darf
// (vorläufig festgelegt 29.12.2026): Bei v1/v2c geht sie im Klartext an die Adresse des Geräts. Wer
// Adresse und Profil frei verbinden kann, könnte sie an ein eigenes Gerät schicken lassen.
// Deshalb nur mit mayOpen (system.snmp, snmpCanManage): einem Gerät ein v1/v2c-Profil geben und bei
// einem solchen Gerät Adresse oder Port ändern. Alles andere bleibt frei.
func snmpBindErr(mayOpen bool, old, now snmpBind) error {
	if mayOpen || !old.open() && !now.open() {
		return nil
	}
	if now.open() && now.profile != old.profile {
		return inField("profile", errSNMPOpenProfile)
	}
	if now.host != old.host {
		return inField("host", errSNMPOpenAddr)
	}
	if now.port != old.port {
		return inField("port", errSNMPOpenAddr)
	}
	return nil
}

// snmpModeLock liest die Art eines Profils und hält sie bis zum Ende der Transaktion fest: Das
// Profil lässt sich nicht gleichzeitig auf v1/v2c umstellen.
func snmpModeLock(ctx context.Context, tx pgx.Tx, profileID string) (string, error) {
	var mode string
	err := tx.QueryRow(ctx, `SELECT mode FROM it_snmp_profiles WHERE id = $1::uuid FOR SHARE`, profileID).Scan(&mode)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errSNMPNoProfile
	}
	return mode, err
}

// snmpTargetCreate nimmt ein Gerät in die Liste auf (Port 0 → 161) und liefert die ID.
// mayOpen: siehe snmpBindErr.
func (h *Handler) snmpTargetCreate(ctx context.Context, host string, port int, profileID, userID string, mayOpen bool) (string, error) {
	if h.db == nil {
		return "", errSNMPNoDB
	}
	host, port, err := snmpCleanTarget(host, port)
	if err != nil {
		return "", err
	}
	if !itNetUUIDRe.MatchString(profileID) {
		return "", errSNMPNoProfile
	}
	var by *string
	if itNetUUIDRe.MatchString(userID) {
		by = &userID
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	mode, err := snmpModeLock(ctx, tx, profileID)
	if err != nil {
		return "", err
	}
	if err := snmpBindErr(mayOpen, snmpBind{}, snmpBind{host, port, profileID, mode}); err != nil {
		return "", err
	}
	var id string
	err = tx.QueryRow(ctx, `INSERT INTO it_snmp_targets (host, port, profile_id, created_by)
		SELECT $1, $2, $3::uuid, $4::uuid WHERE (SELECT count(*) FROM it_snmp_targets) < $5
		RETURNING id::text`, host, port, profileID, by, snmpMaxTargets).Scan(&id)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return "", errSNMPTargetLimit
	case snmpPgCode(err) == "23505":
		return "", errSNMPTargetTaken
	case snmpPgCode(err) == "23503":
		return "", errSNMPNoProfile
	case err != nil:
		return "", err
	}
	return id, tx.Commit(ctx)
}

// snmpTargetUpdate ändert Adresse, Port und Profil eines Geräts. Das Asset bleibt dasselbe.
// mayOpen: siehe snmpBindErr.
func (h *Handler) snmpTargetUpdate(ctx context.Context, id, host string, port int, profileID string, mayOpen bool) error {
	if h.db == nil {
		return errSNMPNoDB
	}
	if !itNetUUIDRe.MatchString(id) {
		return errSNMPNotFound
	}
	host, port, err := snmpCleanTarget(host, port)
	if err != nil {
		return err
	}
	if !itNetUUIDRe.MatchString(profileID) {
		return errSNMPNoProfile
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var old snmpBind
	err = tx.QueryRow(ctx, `SELECT host, port, profile_id::text FROM it_snmp_targets WHERE id = $1::uuid FOR NO KEY UPDATE`, id).
		Scan(&old.host, &old.port, &old.profile)
	if errors.Is(err, pgx.ErrNoRows) {
		return errSNMPNotFound
	}
	if err != nil {
		return err
	}
	now := snmpBind{host: host, port: port, profile: strings.ToLower(profileID)}
	if old.mode, err = snmpModeLock(ctx, tx, old.profile); err != nil {
		return err
	}
	if now.mode, err = snmpModeLock(ctx, tx, now.profile); err != nil {
		return err
	}
	if err := snmpBindErr(mayOpen, old, now); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE it_snmp_targets SET host = $2, port = $3, profile_id = $4::uuid WHERE id = $1::uuid`,
		id, host, port, profileID)
	switch {
	case snmpPgCode(err) == "23505":
		return errSNMPTargetTaken
	case snmpPgCode(err) == "23503":
		return errSNMPNoProfile
	case err != nil:
		return err
	case tag.RowsAffected() == 0:
		return errSNMPNotFound
	}
	return tx.Commit(ctx)
}

// snmpTargetSetEnabled schaltet die Abfrage eines Geräts ein oder aus. Ausgeschaltet wird
// es nicht mehr gefragt; sein Asset bleibt und steht ab dem nächsten Lauf auf „unbekannt“.
func (h *Handler) snmpTargetSetEnabled(ctx context.Context, id string, on bool) error {
	if h.db == nil {
		return errSNMPNoDB
	}
	if !itNetUUIDRe.MatchString(id) {
		return errSNMPNotFound
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := netsync.LockSNMPTargets(ctx, tx, strings.ToLower(id)); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE it_snmp_targets SET enabled = $2,
			last_error = CASE WHEN $2 THEN last_error ELSE '' END WHERE id = $1::uuid`, id, on)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errSNMPNotFound
	}
	return tx.Commit(ctx)
}

// snmpTargetAssetID: Asset eines Eintrags der Liste – abgeglichen oder getrennt ("" = keines;
// errSNMPNotFound, wenn es den Eintrag nicht gibt).
func (h *Handler) snmpTargetAssetID(ctx context.Context, id string) (string, error) {
	if h.db == nil {
		return "", errSNMPNoDB
	}
	if !itNetUUIDRe.MatchString(id) {
		return "", errSNMPNotFound
	}
	var asset string
	err := h.db.QueryRow(ctx, `SELECT COALESCE((SELECT a.id::text FROM it_assets a
			WHERE a.net_source = $2 AND a.net_external_id = t.id::text), '')
		FROM it_snmp_targets t WHERE t.id = $1::uuid`, id, h.itNetSNMPName()).Scan(&asset)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errSNMPNotFound
	}
	return asset, err
}

// snmpTargetRemove entfernt ein Gerät aus der Liste. Sein Asset bleibt bestehen und wird wie
// bei „Quelle trennen“ nicht mehr abgeglichen und nicht mehr überwacht – es entsteht kein Alarm.
func (h *Handler) snmpTargetRemove(ctx context.Context, id string) error {
	if h.db == nil {
		return errSNMPNoDB
	}
	if !itNetUUIDRe.MatchString(id) {
		return errSNMPNotFound
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `DELETE FROM it_snmp_targets WHERE id = $1::uuid`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errSNMPNotFound
	}
	var asset string
	err = tx.QueryRow(ctx, `SELECT id::text FROM it_assets WHERE net_source = $1 AND net_external_id = $2 FOR UPDATE`,
		h.itNetSNMPName(), id).Scan(&asset)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil {
		if err := itNetDetachTx(ctx, tx, asset); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// ── Prüfen ───────────────────────────────────────────────────

// snmpAPI: was der Abgleich von einem Gerät liest (snmp.Client; in Tests im Speicher).
type snmpAPI interface {
	Ping(context.Context) error
	Detail(context.Context) (snmp.Detail, error)
}

// snmpClient: Abfrage eines Geräts.
func (h *Handler) snmpClient(cfg snmp.Config) snmpAPI {
	if h.itNet.snmpDial != nil {
		return h.itNet.snmpDial(cfg)
	}
	return snmp.New(cfg)
}

// snmpCheck fragt ein Gerät sofort ab (Knopf „Prüfen“, auch vor dem Aufnehmen in die Liste):
// Name, Modell, Firmware, Anschlüsse – oder der Fehler; Klartext über snmpUserText.
// Gespeichert wird nichts. mayOpen: siehe snmpBindErr – ein Gerät der Liste ist schon
// freigegeben (snmpTargetCheck), eine frei gewählte Adresse nicht.
func (h *Handler) snmpCheck(ctx context.Context, host string, port int, profileID string, mayOpen bool) (snmp.Detail, error) {
	host, port, err := snmpCleanTarget(host, port)
	if err != nil {
		return snmp.Detail{}, err
	}
	cfg, err := h.snmpProfileConfig(ctx, profileID, host, port)
	if err != nil {
		return snmp.Detail{}, err
	}
	if err := snmpBindErr(mayOpen, snmpBind{}, snmpBind{host, port, profileID, cfg.Mode}); err != nil {
		return snmp.Detail{}, err
	}
	return h.snmpClient(cfg).Detail(ctx)
}

// snmpTargetCheck: „Prüfen“ für ein Gerät der Liste.
func (h *Handler) snmpTargetCheck(ctx context.Context, id string) (snmp.Detail, error) {
	if h.db == nil {
		return snmp.Detail{}, errSNMPNoDB
	}
	if !itNetUUIDRe.MatchString(id) {
		return snmp.Detail{}, errSNMPNotFound
	}
	var host, profile string
	var port int
	err := h.db.QueryRow(ctx, `SELECT host, port, profile_id::text FROM it_snmp_targets WHERE id = $1::uuid`, id).Scan(&host, &port, &profile)
	if errors.Is(err, pgx.ErrNoRows) {
		return snmp.Detail{}, errSNMPNotFound
	}
	if err != nil {
		return snmp.Detail{}, err
	}
	return h.snmpCheck(ctx, host, port, profile, true)
}
