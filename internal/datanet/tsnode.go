package datanet

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"sync"

	"github.com/rs/zerolog/log"
	"tailscale.com/envknob"
	"tailscale.com/tsnet"
)

type tsNode struct {
	srv   *tsnet.Server
	login chan struct{} // geschlossen, sobald tsnet eine Anmeldung verlangt
	once  sync.Once
}

// userLog nimmt die Meldungen von tsnet an die Person entgegen. Fehlt die Anmeldung, nennt tsnet alle 5 Sekunden einen
// Anmeldelink: Er gehört in kein Protokoll (wer ihn öffnet, nimmt den Server in sein Tailnet auf), und das PDH zeigt den
// Zustand auf der Seite Datennetz.
func (n *tsNode) userLog(f string, a ...any) {
	if strings.HasPrefix(f, "To start this tsnet server") {
		n.once.Do(func() { close(n.login) })
		return
	}
	logLine("datennetz: "+f, a...)
}

// loginLink erkennt Meldungen mit einem Anmeldelink. tsnet nennt den Anmeldelink auch in seinen Meldungen zur Fehlersuche
// („AuthURL is …“, „control says to open URL …“), bei eigenem Steuerserver mit beliebigem Aufbau.
var loginLink = regexp.MustCompile(`(?i)(auth ?url|open url|newurl|register/|/a/)`)

// logLine schreibt eine Meldung von tsnet, nur zur Fehlersuche. Zeilen, die einen Anmeldelink nennen, fallen ganz weg.
func logLine(f string, a ...any) {
	s := fmt.Sprintf(f, a...)
	if strings.Contains(s, "://") && loginLink.MatchString(s) || strings.Contains(s, "Received auth URL") {
		return
	}
	log.Debug().Msg(s)
}

// NewTSNode erzeugt einen Knoten auf Basis von tsnet. Die Protokollausgabe von
// tsnet ist leise (Debug).
func NewTSNode(cfg NodeConfig) (Node, error) {
	if cfg.Dir == "" {
		return nil, errors.New("datanet: Zustandsverzeichnis fehlt")
	}
	// Keine Protokolle an log.tailscale.com senden (gilt für PDH und Client);
	// vor dem ersten Start des Knotens setzen.
	envknob.SetNoLogsNoSupport()
	n := &tsNode{login: make(chan struct{})}
	n.srv = &tsnet.Server{
		Hostname:   cfg.Hostname,
		Dir:        cfg.Dir,
		AuthKey:    cfg.AuthKey,
		ControlURL: cfg.ControlURL,
		Logf:       func(f string, a ...any) { logLine("tsnet: "+f, a...) },
		UserLogf:   n.userLog,
	}
	return n, nil
}

func (n *tsNode) Up(ctx context.Context) ([]netip.Addr, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { // nicht die ganze Zeitgrenze auf eine Anmeldung warten, die niemand vornimmt
		select {
		case <-n.login:
			cancel()
		case <-ctx.Done():
		}
	}()
	if _, err := n.srv.Up(ctx); err != nil {
		select {
		case <-n.login:
			return nil, ErrNeedsLogin
		default:
		}
		return nil, err
	}
	v4, v6 := n.srv.TailscaleIPs()
	var out []netip.Addr
	if v4.IsValid() {
		out = append(out, v4)
	}
	if v6.IsValid() {
		out = append(out, v6)
	}
	return out, nil
}

func (n *tsNode) Listen(network, addr string) (net.Listener, error) {
	return n.srv.Listen(network, addr)
}

func (n *tsNode) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return n.srv.Dial(ctx, network, addr)
}

func (n *tsNode) PeerTags(ctx context.Context, remoteAddr string) ([]string, error) {
	lc, err := n.srv.LocalClient()
	if err != nil {
		return nil, err
	}
	who, err := lc.WhoIs(ctx, remoteAddr)
	if err != nil {
		return nil, err
	}
	if who.Node == nil {
		return nil, nil
	}
	return who.Node.Tags, nil
}

func (n *tsNode) Close() error { return n.srv.Close() }
