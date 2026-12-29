// Package snmp fragt einzelne Geräte im Haus über SNMP ab (nur lesen, kein SET, keine
// Traps). Fünf Arten sind wählbar (Modes): v1, v2c sowie v3 ohne Anmeldung, mit Anmeldung
// und mit Anmeldung samt Verschlüsselung – Letzteres ist die Vorgabe. Unsichere Arten und
// Verfahren tragen einen Warnhinweis. Adressen müssen bei jeder Art im eigenen Netz liegen.
//
// Zwei Abfragen: Ping (eine Anfrage, „ist das Gerät da?“) und Detail (Name, Modell,
// Seriennummer, Firmware, MAC, Anschlüsse). Fehler tragen eine Art (Kind), aus der der
// Abgleich den Zustand ableitet: Nur KindTimeout heißt „offline“. Ein abgelehnter Zugang
// (KindAuth) heißt, dass das Gerät lebt – es darf nie als Ausfall gelten.
package snmp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/gosnmp/gosnmp"
)

// Grenzen und Zeitlimits.
const (
	DefaultPort = 161
	// MaxPorts: höchstens so viele Anschlüsse liefert Detail je Gerät.
	MaxPorts = 512

	reqTimeout  = 2 * time.Second // Wartezeit je Anfrage
	reqRetries  = 1               // eine Wiederholung = 2 Versuche
	pingLimit   = 10 * time.Second
	detailLimit = 30 * time.Second
	lookupLimit = 3 * time.Second

	maxRepetitions = 25   // Zeilen je Antwort beim Tabellen-Durchlauf
	maxIfRows      = 4096 // höchstens so viele Zeilen einer Spalte der ifTable werden gelesen
	maxEntRows     = 4096 // dito ENTITY-MIB

	minPassLen = 8 // Vorgabe des Protokolls (RFC 3414)
	maxPassLen = 128
	maxUserLen = 32 // Vorgabe des Protokolls

	// maxCommunityLen: gosnmp (v1.47.0) schreibt die Länge der Community in ein einziges
	// Byte; ab 128 entstünde ein kaputtes Paket.
	maxCommunityLen = 127

	// v1 kennt kein GetBulk – jede Tabellenzeile ist eine eigene Anfrage (Prefetch liest dabei
	// mehrere Spalten auf einmal). Damit eine Abfrage
	// im Zeitlimit bleibt, ist nach so vielen Zeilen je Spalte Schluss.
	maxRowsV1 = 512
)

// Arten der Abfrage. Die Schlüssel stehen so in der Datenbank.
const (
	ModeV1       = "v1"
	ModeV2c      = "v2c"
	ModeV3NoAuth = "v3_noauth" // noAuthNoPriv
	ModeV3Auth   = "v3_auth"   // authNoPriv
	ModeV3Priv   = "v3_priv"   // authPriv

	DefaultMode = ModeV3Priv
)

// Mode: eine wählbare Art und welche Angaben sie braucht. Short steht in Listen, Warn ist
// der Warnhinweis ("" = keine Bedenken).
type Mode struct {
	Key, Name, Short, Warn string
	Community              bool // Community statt Benutzer
	Auth, Priv             bool // Anmelde- bzw. Verschlüsselungs-Kennwort
}

// User: Die Art braucht einen Benutzer (alle v3-Arten).
func (m Mode) User() bool { return !m.Community }

const warnCommunity = "Unsicher: Community und Werte gehen unverschlüsselt durchs Netz, jeder im selben Netz kann mitlesen. Nur für Geräte, die kein SNMP v3 können, und nur mit einer Community, die ausschließlich lesen darf."

var modes = []Mode{
	{Key: ModeV1, Name: "SNMP v1 – Community", Short: "v1", Community: true, Warn: warnCommunity},
	{Key: ModeV2c, Name: "SNMP v2c – Community", Short: "v2c", Community: true, Warn: warnCommunity},
	{Key: ModeV3NoAuth, Name: "SNMP v3 ohne Anmeldung (noAuthNoPriv)", Short: "v3 ohne Anmeldung",
		Warn: "Unsicher: Es wird kein Kennwort geprüft und nichts verschlüsselt. Wer den Benutzernamen kennt, kann das Gerät abfragen."},
	{Key: ModeV3Auth, Name: "SNMP v3 mit Anmeldung (authNoPriv)", Short: "v3 mit Anmeldung", Auth: true,
		Warn: "Die Werte gehen unverschlüsselt durchs Netz. Wenn das Gerät es kann, besser „mit Anmeldung und Verschlüsselung“ nehmen."},
	{Key: ModeV3Priv, Name: "SNMP v3 mit Anmeldung und Verschlüsselung (authPriv)", Short: "v3 verschlüsselt", Auth: true, Priv: true},
}

// Modes: die wählbaren Arten.
func Modes() []Mode { return append([]Mode(nil), modes...) }

// ModeOf liefert die Art zum Schlüssel. Ohne Angabe gilt die Vorgabe – die sicherste Art.
func ModeOf(key string) (Mode, bool) {
	if key == "" {
		key = DefaultMode
	}
	for _, m := range modes {
		if m.Key == key {
			return m, true
		}
	}
	return Mode{}, false
}

// Vorschlag für neue Profile.
const (
	DefaultAuthProto = "sha256"
	DefaultPrivProto = "aes128"
)

// Proto: ein wählbares Verfahren. Key ist der stabile Schlüssel (so steht er in der
// Datenbank), Name der Anzeigename.
type Proto struct {
	Key, Name string
}

var (
	authProtos = []Proto{{"sha1", "SHA-1"}, {"sha224", "SHA-224"}, {"sha256", "SHA-256"}, {"sha384", "SHA-384"}, {"sha512", "SHA-512"}, {"md5", "MD5"}}
	privProtos = []Proto{{"aes128", "AES-128"}, {"aes192", "AES-192"}, {"aes256", "AES-256"}, {"des", "DES"}}
)

// AuthProtos: die erlaubten Anmelde-Verfahren; MD5 nur für alte Geräte (Insecure).
func AuthProtos() []Proto { return append([]Proto(nil), authProtos...) }

// PrivProtos: die erlaubten Verschlüsselungs-Verfahren; DES nur für alte Geräte (Insecure).
func PrivProtos() []Proto { return append([]Proto(nil), privProtos...) }

// Deprecated meldet, ob ein Verfahren als veraltet gilt (SHA-1). Es bleibt wählbar, weil
// viele ältere Geräte nichts anderes können; die Oberfläche zeigt dann einen Hinweis.
func Deprecated(key string) bool { return key == "sha1" }

// Insecure meldet Verfahren, die als gebrochen gelten (MD5, DES). Sie sind nur für alte
// Geräte da, die nichts Besseres können; die Oberfläche warnt.
func Insecure(key string) bool { return key == "md5" || key == "des" }

// ProtoName liefert den Anzeigenamen eines Verfahrens ("" wenn unbekannt).
func ProtoName(key string) string {
	for _, list := range [][]Proto{authProtos, privProtos} {
		for _, p := range list {
			if p.Key == key {
				return p.Name
			}
		}
	}
	return ""
}

func known(list []Proto, key string) bool {
	for _, p := range list {
		if p.Key == key {
			return true
		}
	}
	return false
}

// ── Fehlerarten ──────────────────────────────────────────────

// Kind: Art eines Fehlers.
type Kind int

const (
	KindNone    Kind = iota // kein Fehler
	KindTimeout             // keine Antwort – das Gerät gilt als offline
	KindAuth                // Zugang abgelehnt (Benutzer, Kennwort, Verfahren, Zeitfenster) – das Gerät lebt
	KindResolve             // Name nicht auflösbar
	KindConfig              // ungültige Einstellung oder Adresse nicht im eigenen Netz
	KindOther               // alles andere (unverständliche Antwort, abgebrochen …)
)

func (k Kind) String() string {
	switch k {
	case KindNone:
		return "none"
	case KindTimeout:
		return "timeout"
	case KindAuth:
		return "auth"
	case KindResolve:
		return "resolve"
	case KindConfig:
		return "config"
	}
	return "other"
}

// Error: Fehler einer Abfrage. Msg ist kurzer Klartext für Anwender (ohne Kennwörter, ohne
// Texte der Bibliothek), Err die Ursache. Field nennt bei einer abgelehnten Einstellung das
// Formularfeld (mode, username, community, auth_proto, auth_pass, priv_proto, priv_pass,
// host, port).
type Error struct {
	Kind  Kind
	Msg   string
	Field string
	Err   error
}

func (e *Error) Error() string { return e.Msg }
func (e *Error) Unwrap() error { return e.Err }

// Is: errors.Is(err, ErrTimeout) usw. vergleicht die Art.
func (e *Error) Is(target error) bool {
	switch target {
	case ErrTimeout:
		return e.Kind == KindTimeout
	case ErrAuth:
		return e.Kind == KindAuth
	case ErrResolve:
		return e.Kind == KindResolve
	case ErrConfig:
		return e.Kind == KindConfig
	}
	return false
}

// Je Art ein fester Fehler für errors.Is.
var (
	ErrTimeout = &Error{Kind: KindTimeout, Msg: "Keine Antwort"}
	ErrAuth    = &Error{Kind: KindAuth, Msg: "Zugang abgelehnt – Profil prüfen"}
	ErrResolve = &Error{Kind: KindResolve, Msg: "Name nicht auflösbar"}
	ErrConfig  = &Error{Kind: KindConfig, Msg: "Ungültige Einstellung"}

	// ErrNotHouse: die Adresse liegt nicht im eigenen Netz (Art KindConfig).
	ErrNotHouse = errors.New("Die Adresse liegt nicht im eigenen Netz. Geräte werden nur unter einer privaten Adresse im Haus abgefragt")
)

// Interne Kennzeichen der Sitzung.
var (
	// errSilent: Das Gerät hat die Suche nach seiner Kennung (Engine-ID) beantwortet, die
	// angemeldete Anfrage danach aber nicht. Manche Geräte schweigen bei falschem Benutzer
	// oder Kennwort, statt abzulehnen – das Gerät lebt also.
	errSilent   = errors.New("snmp: Kennung beantwortet, angemeldete Anfrage nicht")
	errNoAccess = errors.New("snmp: authorizationError")
	errReport   = errors.New("snmp: Report statt Antwort")
	// errMute: v1/v2c, gar keine Antwort. Eine falsche Community lehnt kein Gerät ab, es
	// schweigt – das ist von einem ausgeschalteten Gerät nicht zu unterscheiden.
	errMute = errors.New("snmp: keine Antwort auf die Community")
	// errOdd: Die Antwort gehört nicht zur Frage (andere SNMP-Version, keine Antwort-Nachricht).
	errOdd = errors.New("snmp: unpassende Antwort")
	// errTooBig: Ein einzelner Wert ist größer, als das Gerät in einer Antwort senden kann (tooBig).
	// Das Gerät lebt, der Wert fehlt; was sonst gelesen wurde, gilt.
	errTooBig = errors.New("snmp: Wert zu groß für eine Antwort")
)

func errMode() error {
	return configErr("mode", "Art der Abfrage unbekannt – bitte aus der Liste wählen")
}

func configErr(field, msg string) error { return &Error{Kind: KindConfig, Msg: msg, Field: field} }

// Field nennt das Formularfeld eines Fehlers aus Validate ("" = keines).
func Field(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Field
	}
	return ""
}

// Classify liefert die Art eines Fehlers – auch für Fehler, die nicht aus diesem Paket
// stammen (dann nach den Regeln für die Fehler der Bibliothek).
func Classify(err error) Kind {
	if err == nil {
		return KindNone
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	k, _ := classifyRaw(err, DefaultMode)
	return k
}

// Message liefert kurzen deutschen Klartext für Anwender ("" ohne Fehler).
func Message(err error) string {
	if err == nil {
		return ""
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Msg
	}
	_, msg := classifyRaw(err, DefaultMode)
	return msg
}

// wrap macht aus einem Fehler der Bibliothek oder des Netzes einen *Error; der Klartext
// richtet sich nach der Art der Abfrage.
func (c *Client) wrap(err error) error {
	if err == nil {
		return nil
	}
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	k, msg := classifyRaw(err, c.cfg.Mode)
	return &Error{Kind: k, Msg: msg, Err: err}
}

// Hinweise zu einer Antwort, die kein Fehler ist (Detail.Partial, Detail.Empty).
const (
	MsgPartial = "Das Gerät antwortet, ist aber zu langsam – die Angaben sind unvollständig"
	MsgTooBig  = "Das Gerät antwortet, kann aber mindestens einen Wert nicht senden (zu groß für eine Antwort) – die Angaben sind unvollständig"
	// MsgMute: v1/v2c, gar keine Antwort (errMute).
	MsgMute  = "Keine Antwort – Gerät aus, SNMP nicht eingeschaltet oder Community falsch (bei falscher Community schweigt das Gerät)"
	MsgEmpty = "Das Gerät antwortet, gibt aber nichts frei – Leserecht am Gerät prüfen"
)

const (
	msgAuth  = "Zugang abgelehnt – Profil prüfen"
	msgLocal = "Abfrage nicht möglich – Netzfehler am PDH-Server"
)

// Klartext, der von der Art abhängt; ohne Eintrag gilt der Text der Vorgabe (authPriv).
var (
	msgLevel = map[string]string{
		ModeV3NoAuth: "Gerät verlangt für diesen Benutzer eine Anmeldung",
		ModeV3Auth:   "Gerät erlaubt dem Benutzer diese Art nicht – meist verlangt es Verschlüsselung",
		ModeV3Priv:   "Gerät erlaubt dem Benutzer keine verschlüsselte Abfrage",
	}
	msgNoAccess = map[string]string{
		ModeV1:       "der Community fehlt das Leserecht am Gerät",
		ModeV2c:      "der Community fehlt das Leserecht am Gerät",
		ModeV3NoAuth: "dem Benutzer fehlt am Gerät das Leserecht ohne Anmeldung",
		ModeV3Auth:   "dem Benutzer fehlt am Gerät das Leserecht ohne Verschlüsselung",
		ModeV3Priv:   "dem Benutzer fehlt das Leserecht am Gerät",
	}
	msgSilent = map[string]string{
		ModeV3NoAuth: "Gerät erreichbar, beantwortet die Abfrage ohne Anmeldung aber nicht – Benutzer und Art am Gerät prüfen",
		ModeV3Auth:   "Gerät erreichbar, beantwortet die angemeldete Abfrage aber nicht – Benutzer, Anmelde-Kennwort und -Verfahren prüfen",
		ModeV3Priv:   "Gerät erreichbar, beantwortet die verschlüsselte Abfrage aber nicht – meist Verschlüsselungs-Kennwort oder -Verfahren",
	}
)

func modeText(m map[string]string, mode string) string {
	if s := m[mode]; s != "" {
		return s
	}
	return m[DefaultMode]
}

// classifyRaw deutet die Fehler von gosnmp (Stand v1.47.0) und des Netzes.
//
// So meldet gosnmp einen abgelehnten Zugang (am Labor-Dienst net-snmp 5.9 nachgemessen):
//
//   - Falscher Benutzer, falsches Anmelde-Kennwort oder -Verfahren: Das Gerät antwortet mit
//     einem Report (usmStatsUnknownUserNames/WrongDigests). Der Report kann selbst nicht
//     angemeldet sein; gosnmp verwirft ihn deshalb seit der Härtung (GHSA-w96x-5v55-24xx)
//     und meldet nur den Text „incoming packet is not authentic, discarding“ – die festen
//     Fehler ErrUnknownUsername/ErrWrongDigest kommen in diesem Fall nicht mehr an. Für den
//     Text gibt es keinen festen Fehler, deshalb der Vergleich über den Wortlaut.
//   - Falsches Verschlüsselungs-Kennwort oder -Verfahren: net-snmp schweigt. Das erkennt die
//     Sitzung daran, dass die Suche nach der Kennung beantwortet wurde, die angemeldete
//     Anfrage aber nicht (errSilent) – sonst sähe es wie ein Ausfall aus.
//   - Andere Geräte und Reports: ErrDecryption, ErrNotInTimeWindow, ErrUnknownEngineID,
//     ErrUnknownSecurityLevel sowie ErrUnknownUsername/ErrWrongDigest.
//
// Eine echte Zeitüberschreitung trägt ErrMaxRetriesExceeded oder ist eine Zeitüberschreitung
// des Netzes; „Port abgewiesen“ und „Gerät nicht erreichbar“ zählen dazu (isTimeout). Die
// Reihenfolge zählt: erst alles, was eine Antwort des Geräts belegt.
//
// Bei v1/v2c gibt es keine Ablehnung: Auf eine falsche Community antwortet ein Gerät nicht.
// Das bleibt KindTimeout, der Text nennt die Community als mögliche Ursache (errMute).
func classifyRaw(err error, mode string) (Kind, string) {
	text := err.Error()
	switch {
	case errors.Is(err, ErrNotHouse):
		return KindConfig, ErrNotHouse.Error()
	case errors.Is(err, gosnmp.ErrUnknownUsername):
		return KindAuth, msgAuth + " (Benutzer am Gerät unbekannt)"
	case errors.Is(err, gosnmp.ErrWrongDigest):
		return KindAuth, msgAuth + " (Anmelde-Kennwort oder -Verfahren)"
	case strings.Contains(text, "not authentic"):
		return KindAuth, msgAuth + " (Benutzer, Anmelde-Kennwort oder -Verfahren)"
	case errors.Is(err, gosnmp.ErrDecryption), strings.Contains(text, "error decrypting"):
		return KindAuth, msgAuth + " (Verschlüsselungs-Kennwort oder -Verfahren)"
	case errors.Is(err, gosnmp.ErrNotInTimeWindow), errors.Is(err, gosnmp.ErrUnknownEngineID):
		return KindAuth, msgAuth + " (Zeitfenster oder Kennung des Geräts passt nicht – später erneut prüfen)"
	case errors.Is(err, gosnmp.ErrUnknownSecurityLevel):
		return KindAuth, msgAuth + " (" + modeText(msgLevel, mode) + ")"
	case errors.Is(err, errNoAccess):
		return KindAuth, msgAuth + " (" + modeText(msgNoAccess, mode) + ")"
	case errors.Is(err, errSilent):
		return KindAuth, msgAuth + " (" + modeText(msgSilent, mode) + ")"
	case errors.Is(err, errReport),
		errors.Is(err, gosnmp.ErrUnknownSecurityModels), errors.Is(err, gosnmp.ErrInvalidMsgs),
		errors.Is(err, gosnmp.ErrUnknownPDUHandlers), errors.Is(err, gosnmp.ErrUnknownReportPDU):
		if mode == ModeV3NoAuth || mode == ModeV3Auth {
			return KindOther, "Das Gerät lehnt die Abfrage ab (Art der Abfrage am Gerät prüfen)"
		}
		return KindOther, "Das Gerät lehnt die Abfrage ab (kein SNMP v3 mit Anmeldung und Verschlüsselung?)"
	case errors.Is(err, context.Canceled):
		return KindOther, "Abfrage abgebrochen"
	case errors.Is(err, errMute):
		return KindTimeout, MsgMute
	case isTimeout(err):
		return KindTimeout, "Keine Antwort"
	case isNetErr(err):
		// Der PDH-Server selbst kann nicht senden (kein Weg ins Netz, keine Adresse, keine
		// freien Mittel …). Das sagt nichts über das Gerät – es darf nicht als offline gelten.
		return KindOther, msgLocal
	}
	return KindOther, "Antwort des Geräts unverständlich"
}

// goneErrnos: Meldungen des Netzes, die das Gerät selbst betreffen – der Port ist zu
// (SNMP-Dienst aus) oder das Gerät ist im Netz nicht zu finden. Unter Windows tragen sie
// andere Nummern (WSAECONNREFUSED 10061, WSAEHOSTUNREACH 10065); ein abgewiesenes
// UDP-Paket meldet Windows beim Lesen als WSAECONNRESET (10054). Die Zahlen stehen hier
// ausgeschrieben, damit die Liste auf jeder Plattform baut.
var goneErrnos = []syscall.Errno{syscall.ECONNREFUSED, syscall.EHOSTUNREACH,
	syscall.Errno(10061), syscall.Errno(10065), syscall.Errno(10054)}

// isTimeout: keine Antwort des Geräts – Zeit abgelaufen, alle Versuche verbraucht, Port
// abgewiesen oder Gerät im Netz nicht erreichbar. Alle anderen Netzfehler (kein Weg ins
// Netz, Adresse nicht verfügbar, nicht erlaubt, zu viele offene Dateien …) entstehen am
// PDH-Server und zählen nicht dazu.
func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) ||
		errors.Is(err, gosnmp.ErrMaxRetriesExceeded) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	return isGone(err)
}

// isGone: Der Port ist zu oder das Gerät ist im Netz nicht zu finden (goneErrnos).
func isGone(err error) bool {
	var se syscall.Errno
	if errors.As(err, &se) {
		for _, e := range goneErrnos {
			if se == e {
				return true
			}
		}
	}
	return false
}

// isNetErr: irgendein Fehler des Netzes oder des Betriebssystems.
func isNetErr(err error) bool {
	var ne net.Error
	var se syscall.Errno
	return errors.As(err, &ne) || errors.As(err, &se)
}

// ── Einstellungen ────────────────────────────────────────────

// Config: Zugang zu einem Gerät. Host ist eine IP-Adresse oder ein Name im Haus; Mode ist
// ein Schlüssel aus Modes (leer = Vorgabe), AuthProto/PrivProto sind Schlüssel aus
// AuthProtos/PrivProtos. Angaben, die die Art nicht braucht, werden nicht beachtet.
type Config struct {
	Host      string
	Port      int
	Mode      string
	Community string // Geheimnis (v1/v2c)
	User      string
	AuthProto string
	AuthPass  string
	PrivProto string
	PrivPass  string
}

// String verbirgt Community und Kennwörter (für %v und Protokolle).
func (c Config) String() string {
	return fmt.Sprintf("snmp.Config{%s:%d %s %s %s/%s}", c.Host, c.Port, c.Mode, c.User, c.AuthProto, c.PrivProto)
}

// GoString verbirgt Community und Kennwörter auch bei %#v.
func (c Config) GoString() string { return c.String() }

var hostRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)

// allowLoopback: nur in Tests – erlaubt 127.0.0.1/::1 als Ziel (Labor-Gegenstelle).
var allowLoopback = false

// houseIP: private Adresse (RFC 1918, RFC 4193 fc00::/7). Anders als bei den Controllern
// (UniFi/Omada) gelten Loopback und Link-Local hier nicht: Ein Gerät im Netz hat keine
// solche Adresse.
func houseIP(ip net.IP) bool {
	if ip == nil || ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	if ip.IsLoopback() {
		return allowLoopback
	}
	return ip.IsPrivate()
}

// ValidateHost prüft nur die Adresse: private IP-Adresse oder Name (ohne Schema, Port, Pfad).
// Wohin ein Name zeigt, wird bei jeder Abfrage geprüft.
func ValidateHost(host string) error {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return configErr("host", "Adresse fehlt")
	}
	if ip := net.ParseIP(host); ip != nil {
		if !houseIP(ip) {
			return &Error{Kind: KindConfig, Msg: ErrNotHouse.Error(), Field: "host", Err: ErrNotHouse}
		}
		return nil
	}
	if len(host) > 253 || !hostRe.MatchString(host) || isDotted(host) {
		return configErr("host", "Adresse: bitte eine IP-Adresse (z. B. 192.168.1.20) oder einen Namen im Haus eingeben – ohne http://, Port oder Pfad")
	}
	return nil
}

// isDotted: nur Ziffern und Punkte, aber keine gültige IP-Adresse (z. B. "192.168.1").
func isDotted(host string) bool {
	return strings.Trim(host, "0123456789.") == ""
}

// Validate prüft die Einstellungen, ohne das Gerät zu fragen.
func (c Config) Validate() error {
	if err := ValidateHost(c.Host); err != nil {
		return err
	}
	if c.Port < 1 || c.Port > 65535 {
		return configErr("port", "Port: bitte eine Zahl von 1 bis 65535 eingeben (üblich: 161)")
	}
	m, ok := ModeOf(c.Mode)
	if !ok {
		return errMode()
	}
	if m.Community {
		return validCommunity(c.Community)
	}
	user := strings.TrimSpace(c.User)
	if user == "" {
		return configErr("username", "Benutzer fehlt")
	}
	if len(user) > maxUserLen || strings.ContainsFunc(user, isCtrl) {
		return configErr("username", "Benutzer: höchstens 32 Zeichen, keine Steuerzeichen")
	}
	if m.Auth && !known(authProtos, c.AuthProto) {
		return configErr("auth_proto", "Anmelde-Verfahren unbekannt (erlaubt: "+protoNames(authProtos)+")")
	}
	if m.Priv && !known(privProtos, c.PrivProto) {
		return configErr("priv_proto", "Verschlüsselungs-Verfahren unbekannt (erlaubt: "+protoNames(privProtos)+")")
	}
	if n := utf8.RuneCountInString(c.AuthPass); m.Auth && (n < minPassLen || len(c.AuthPass) > maxPassLen) {
		return configErr("auth_pass", "Anmelde-Kennwort: mindestens 8, höchstens 128 Zeichen")
	}
	if n := utf8.RuneCountInString(c.PrivPass); m.Priv && (n < minPassLen || len(c.PrivPass) > maxPassLen) {
		return configErr("priv_pass", "Verschlüsselungs-Kennwort: mindestens 8, höchstens 128 Zeichen")
	}
	return nil
}

func isCtrl(r rune) bool { return r < 0x20 || r == 0x7f }

// validCommunity: Der Fehlertext nennt nie den Inhalt. Ein Leerzeichen am Rand ist fast
// immer ein Fehler beim Einfügen; es wird gemeldet statt still entfernt.
func validCommunity(s string) error {
	switch {
	case s == "":
		return configErr("community", "Community fehlt")
	case len(s) > maxCommunityLen || strings.ContainsFunc(s, isCtrl):
		return configErr("community", "Community: höchstens 127 Zeichen (Umlaute zählen doppelt), keine Steuerzeichen")
	case strings.TrimSpace(s) != s:
		return configErr("community", "Community: am Anfang oder Ende steht ein Leerzeichen – bitte entfernen")
	}
	return nil
}

func protoNames(list []Proto) string {
	names := make([]string, len(list))
	for i, p := range list {
		names[i] = p.Name
	}
	return strings.Join(names, ", ")
}

// ── Client ───────────────────────────────────────────────────

// Client fragt ein Gerät ab. Jede Abfrage öffnet eine eigene Verbindung; ein Client darf
// von mehreren Stellen gleichzeitig benutzt werden.
type Client struct {
	cfg Config
	// open baut die Sitzung zur geprüften Adresse (in Tests austauschbar).
	open func(ctx context.Context, ip net.IP, cfg Config) session
}

// New baut einen Client. Die Einstellungen werden bei jeder Abfrage geprüft.
func New(cfg Config) *Client {
	cfg.Host = strings.ToLower(strings.TrimSpace(cfg.Host))
	cfg.User = strings.TrimSpace(cfg.User)
	if cfg.Mode == "" {
		cfg.Mode = DefaultMode
	}
	return &Client{cfg: cfg, open: openGoSNMP}
}

// String verbirgt die Kennwörter (für %v und Protokolle).
func (c *Client) String() string { return "snmp.Client{" + c.cfg.Host + "}" }

// GoString verbirgt die Kennwörter auch bei %#v.
func (c *Client) GoString() string { return c.String() }

// lookupIP löst einen Namen auf (in Tests austauschbar).
var lookupIP = func(ctx context.Context, host string) ([]net.IP, error) {
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	out := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, a.IP)
	}
	return out, nil
}

// resolve liefert die Adresse, an die gefragt wird. Ein Name wird hier – und nur hier –
// aufgelöst; zeigt auch nur eine seiner Adressen nach außen, wird nicht gefragt. Die Sitzung
// verbindet sich mit genau der geprüften Adresse (kein zweites Auflösen).
func (c *Client) resolve(ctx context.Context) (net.IP, error) {
	if err := c.cfg.Validate(); err != nil {
		return nil, err
	}
	if ip := net.ParseIP(c.cfg.Host); ip != nil {
		return ip, nil
	}
	lctx, cancel := context.WithTimeout(ctx, lookupLimit)
	defer cancel()
	ips, err := lookupIP(lctx, c.cfg.Host)
	if err != nil || len(ips) == 0 {
		if ctx.Err() != nil {
			return nil, c.wrap(ctx.Err())
		}
		return nil, &Error{Kind: KindResolve, Msg: "Name " + c.cfg.Host + " nicht auflösbar", Err: err}
	}
	var pick net.IP
	for _, ip := range ips {
		if !houseIP(ip) {
			return nil, &Error{Kind: KindConfig, Msg: ErrNotHouse.Error(), Err: ErrNotHouse}
		}
		if pick == nil || (pick.To4() == nil && ip.To4() != nil) {
			pick = ip // IPv4 bevorzugt
		}
	}
	return pick, nil
}

// connect prüft Einstellungen und Adresse und öffnet die Sitzung.
func (c *Client) connect(ctx context.Context) (session, net.IP, error) {
	ip, err := c.resolve(ctx)
	if err != nil {
		return nil, nil, err
	}
	s := c.open(ctx, ip, c.cfg)
	if err := s.Connect(); err != nil {
		_ = s.Close()
		return nil, nil, c.wrap(err)
	}
	return s, ip, nil
}

// Ping fragt die Laufzeit des Geräts ab (sysUpTime) – eine Anfrage, 2 s Wartezeit,
// 2 Versuche. Kein Fehler heißt: Das Gerät hat auf die gewählte Art geantwortet.
func (c *Client) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, pingLimit)
	defer cancel()
	s, _, err := c.connect(ctx)
	if err != nil {
		return err
	}
	defer s.Close()
	if _, err := s.Get([]string{oidSysUpTime}); err != nil && !errors.Is(err, errTooBig) {
		return c.wrap(err)
	}
	return nil
}
