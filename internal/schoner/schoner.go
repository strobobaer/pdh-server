// Package schoner enthält die Teile, die der PDH-Server und das Windows-Programm
// des Bildschirmschoners (cmd/pdh-schoner) gemeinsam nutzen.
package schoner

// ProgramVersion ist die eigene Version des Windows-Programms. Sie steigt nur, wenn
// sich das Programm selbst ändert (erzwungen durch TestSchonerSourceVersion).
const ProgramVersion = "1.1.3"

// FileName ist der Dateiname des Bildschirmschoners.
const FileName = "pdh-bildschirmschoner.scr"

// Wege des PDH, die das Programm anspricht.
const (
	PathPair    = "/schoner/pc/koppeln"
	PathLogin   = "/schoner/pc/anmelden"
	PathLogout  = "/schoner/pc/abmelden"
	PathProgram = "/schoner/pc/programm"
	PathShow    = "/schoner?pc=1"
)

// Wege mit Geräteidentität (Pipinet, 0.82.249): signierte Anfragen unter /screensaver, unabhängig vom Netzort.
// Die alten Wege oben bleiben für PCs mit altem Geheimnis noch eine Nebenversion lang.
const (
	PathIDPair     = "/screensaver/v1/pair"
	PathIDUpgrade  = "/screensaver/v1/upgrade"
	PathIDLogin    = "/screensaver/v1/login"
	PathIDLogout   = "/screensaver/v1/logout"
	PathIDDownload = "/screensaver/v1/datei/" // + Einmal-Code
	PathIDRenew    = "/id/v1/renew"
)

// PairRequest koppelt einen PC mit einem Verteilcode.
type PairRequest struct {
	Code    string `json:"code"`
	Name    string `json:"name"`
	Version string `json:"version"`
	OS      string `json:"os"`
	// freiwillig: frühere (z. B. gesperrte) Kopplung dieses PCs, wird ersetzt
	PrevDeviceID string `json:"prev_device_id"`
	PrevSecret   string `json:"prev_secret"`
	// Pipinet: öffentlicher Schlüssel (Ed25519, base64url) mit Besitzbeweis; PrevProof ersetzt PrevSecret bei einer
	// früheren Identität (Signatur mit deren Schlüssel)
	PublicKey string `json:"public_key,omitempty"`
	PoP       string `json:"pop,omitempty"`
	PrevProof string `json:"prev_proof,omitempty"`
}

// PairResponse ist die Antwort auf die Kopplung.
type PairResponse struct {
	DeviceID string `json:"device_id"`
	Secret   string `json:"secret"`
	Profile  string `json:"profile"`
	// Pipinet (nur bei PublicKey in der Anfrage)
	IdentityID string `json:"identity_id,omitempty"`
	Name       string `json:"name,omitempty"`
	CertPEM    string `json:"cert_pem,omitempty"`
	CAPEM      string `json:"ca_pem,omitempty"`
	ExpiresAt  int64  `json:"expires_at,omitempty"`
}

// UpgradeRequest: ein PC mit altem Geheimnis holt sich eine Identität (öffentlicher Schlüssel samt Besitzbeweis).
type UpgradeRequest struct {
	Secret    string `json:"secret"`
	PublicKey string `json:"public_key"`
	PoP       string `json:"pop"`
	Version   string `json:"version"`
	OS        string `json:"os"`
}

// LoginRequest meldet einen gekoppelten PC an.
type LoginRequest struct {
	Secret  string `json:"secret"`
	Version string `json:"version"`
	OS      string `json:"os"`
}

// LoginResponse enthält den Ausweis für die Folienseite.
type LoginResponse struct {
	Pass       string       `json:"pass"`
	Exp        int64        `json:"exp"`
	RenewAfter int          `json:"renew_after"` // Sekunden
	Profile    string       `json:"profile"`
	Server     string       `json:"server_version"`
	Allow      []string     `json:"allow"` // zusätzliche Adress-Anfänge (Website-/Grafana-Folien)
	Program    *ProgramInfo `json:"program,omitempty"`
}

// ProgramInfo beschreibt die auf dem Server liegende (signierte) Programmdatei.
type ProgramInfo struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
	Signed  bool   `json:"signed"`
}

// ErrCodeLocked: das Gerät wurde von Hand gesperrt (nicht durch die automatische 180-Tage-Sperre). Der Server
// antwortet damit (403) auf eine Kopplung, die eine solche Zeile über PrevDeviceID ersetzen will, und auf eine
// Kopplung, deren Computername zu einem von Hand gesperrten Gerät gehört. Das Programm koppelt dann nicht neu.
const ErrCodeLocked = "locked"

// ErrorResponse ist die Fehlerantwort; Kind: "code" | "aussen" | "spiegel" | "gesperrt" | "voll" | ErrCodeLocked.
type ErrorResponse struct {
	Error string `json:"error"`
	Kind  string `json:"kind"`
}
