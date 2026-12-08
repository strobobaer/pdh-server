package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"time"
)

// Seite „Tailnet“ (0.82.128): Zustand dieses Servers im Tailnet – nur lesend.
// Das PDH ruft ausschließlich `tailscale status --json` und `tailscale serve status --json` auf,
// ändert nichts und meldet nichts an. Die Ausgabe wird nie ganz gezeigt: nur Name, Anmeldung,
// Adressen und ob „tailscale serve“ https bedient.

const (
	tailnetCmdTimeout = 4 * time.Second
	tailnetMaxOutput  = 8 << 20 // mehr lesen wir nie
)

// tailnetRunner führt `tailscale <args>` aus und liefert die Standardausgabe. In Tests austauschbar.
var tailnetRunner = runTailscale

var errTailscaleMissing = errors.New("tailscale nicht installiert")

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.buf.Len()+len(p) > l.max {
		return 0, errors.New("ausgabe zu groß")
	}
	return l.buf.Write(p)
}

func runTailscale(ctx context.Context, args ...string) ([]byte, error) {
	path, err := exec.LookPath("tailscale")
	if err != nil {
		return nil, errTailscaleMissing
	}
	ctx, cancel := context.WithTimeout(ctx, tailnetCmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = append(cmd.Environ(), "LC_ALL=C")
	out := &limitedBuffer{max: tailnetMaxOutput}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return out.buf.Bytes(), nil
}

// tailnetLocal: das Wenige, das die Seite zeigt.
type tailnetLocal struct {
	Installed  bool     // tailscale gefunden
	Readable   bool     // Abfrage hat geantwortet
	LoggedIn   bool     // BackendState == Running
	State      string   // Zustand wie von Tailscale gemeldet (nur eine Auswahl wird gezeigt)
	Name       string   // Name im Tailnet ohne Punkt am Ende
	Addrs      []string // Tailnet-Adressen
	ServeKnown bool     // serve status gelesen
	ServeHTTPS bool     // https wird durch „tailscale serve“ bedient
}

// SuggestURL: der Name als Vorschlag für das Feld (https://name.ts.net), leer wenn unbrauchbar.
func (t tailnetLocal) SuggestURL() string {
	if t.Name == "" {
		return ""
	}
	v, err := validTailnetURL("https://" + t.Name)
	if err != nil {
		return ""
	}
	return v
}

// StateText: Zustand für die Anzeige; unbekannte Werte erscheinen nie ungeprüft.
func (t tailnetLocal) StateText(lang string) string {
	switch t.State {
	case "Running":
		return tr(lang, "angemeldet")
	case "NeedsLogin", "NeedsMachineAuth":
		return tr(lang, "nicht angemeldet")
	case "Stopped":
		return tr(lang, "gestoppt")
	case "Starting":
		return tr(lang, "startet")
	}
	return tr(lang, "unbekannt")
}

type tsStatusJSON struct {
	BackendState string   `json:"BackendState"`
	TailscaleIPs []string `json:"TailscaleIPs"`
	Self         struct {
		DNSName string `json:"DNSName"`
	} `json:"Self"`
}

type tsServeJSON struct {
	TCP map[string]struct {
		HTTPS bool `json:"HTTPS"`
	} `json:"TCP"`
}

// readTailnetLocal fragt Tailscale dieses Servers ab (Frist wenige Sekunden je Aufruf).
func readTailnetLocal(ctx context.Context) tailnetLocal {
	var t tailnetLocal
	raw, err := tailnetRunner(ctx, "status", "--json")
	if errors.Is(err, errTailscaleMissing) {
		return t
	}
	t.Installed = true
	if err != nil {
		return t
	}
	var st tsStatusJSON
	if json.Unmarshal(raw, &st) != nil {
		return t
	}
	t.Readable = true
	t.State = st.BackendState
	t.LoggedIn = st.BackendState == "Running"
	t.Name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(st.Self.DNSName)), ".")
	for _, a := range st.TailscaleIPs {
		if len(t.Addrs) < 4 && len(a) <= 45 {
			t.Addrs = append(t.Addrs, a)
		}
	}
	if raw, err = tailnetRunner(ctx, "serve", "status", "--json"); err == nil {
		var sv tsServeJSON
		if json.Unmarshal(raw, &sv) == nil {
			t.ServeKnown = true
			// Der Tailnet-Name der Terminals hat keinen Port: gemeint ist https auf Port 443.
			if p, ok := sv.TCP["443"]; ok && p.HTTPS {
				t.ServeHTTPS = true
			}
		}
	}
	return t
}
