// Package schoner enthält die Teile, die der PDH-Server und das Windows-Programm
// des Bildschirmschoners (cmd/pdh-schoner) gemeinsam nutzen.
package schoner

// ProgramVersion ist die eigene Version des Windows-Programms. Sie steigt nur, wenn
// sich das Programm selbst ändert (erzwungen durch TestSchonerSourceVersion).
const ProgramVersion = "1.0.0"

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

// PairRequest koppelt einen PC mit einem Verteilcode.
type PairRequest struct {
	Code    string `json:"code"`
	Name    string `json:"name"`
	Version string `json:"version"`
	OS      string `json:"os"`
	// freiwillig: frühere (z. B. gesperrte) Kopplung dieses PCs, wird ersetzt
	PrevDeviceID string `json:"prev_device_id"`
	PrevSecret   string `json:"prev_secret"`
}

// PairResponse ist die Antwort auf die Kopplung.
type PairResponse struct {
	DeviceID string `json:"device_id"`
	Secret   string `json:"secret"`
	Profile  string `json:"profile"`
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
