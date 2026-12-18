package web

import (
	"errors"

	"github.com/emersion/go-sasl"
)

// LOGIN-Anmeldung für die Mail-Brücke. Die Bibliothek go-sasl hat den Server für LOGIN entfernt (veraltetes Verfahren);
// manche Altgeräte (Drucker, Scanner, Altsysteme) können aber nur LOGIN. Verhalten wie der frühere Server der Bibliothek
// (draft-murchison-sasl-login): erst „Username:“, dann „Password:“, dann prüft die übergebene Funktion beide Werte.

type bridgeLoginState int

const (
	bridgeLoginNotStarted bridgeLoginState = iota
	bridgeLoginWaitingUsername
	bridgeLoginWaitingPassword
)

type bridgeLoginServer struct {
	state              bridgeLoginState
	username, password string
	authenticate       func(username, password string) error
}

var errBridgeLoginUnexpected = errors.New("sasl: unexpected client response")

func newBridgeLoginServer(authenticate func(username, password string) error) sasl.Server {
	return &bridgeLoginServer{authenticate: authenticate}
}

func (a *bridgeLoginServer) Next(response []byte) (challenge []byte, done bool, err error) {
	switch a.state {
	case bridgeLoginNotStarted:
		// Anfangsantwort (RFC 4422, Abschnitt 3): ohne sie zuerst nach dem Benutzernamen fragen.
		if response == nil {
			challenge = []byte("Username:")
			break
		}
		a.state++
		fallthrough
	case bridgeLoginWaitingUsername:
		a.username = string(response)
		challenge = []byte("Password:")
	case bridgeLoginWaitingPassword:
		a.password = string(response)
		err = a.authenticate(a.username, a.password)
		done = true
	default:
		err = errBridgeLoginUnexpected
	}
	a.state++
	return
}
