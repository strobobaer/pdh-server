package web

// Port-Schutz (Server-Einstellungen → Server): vor dem Speichern prüfen, ob das PDH auf Adresse
// und Port lauschen kann; Hinweis, wenn der Start ausweichen musste (cmd/server/listen.go).

import (
	"errors"
	"os"
	"strconv"

	"pdh/internal/core/listenport"
)

func listenValue(updates map[string]string, key, def string) string {
	v, ok := updates[key]
	if !ok {
		v = os.Getenv(key)
	}
	if v == "" {
		return def
	}
	return v
}

// checkListenSettings: nil, wenn Port und Adresse unverändert bleiben oder nutzbar sind.
func checkListenSettings(lang string, updates map[string]string) error {
	_, hostChanged := updates["PDH_SERVER_HOST"]
	_, portChanged := updates["PDH_SERVER_PORT"]
	if !hostChanged && !portChanged {
		return nil
	}
	host := listenValue(updates, "PDH_SERVER_HOST", "0.0.0.0")
	port, _ := strconv.Atoi(listenValue(updates, "PDH_SERVER_PORT", strconv.Itoa(listenport.Default)))
	err := listenport.Check(host, port, listenport.Active().Port)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, listenport.ErrRange):
		return errors.New(tr(lang, "Port: bitte eine Zahl zwischen 1 und 65535 eingeben. Nicht gespeichert."))
	case errors.Is(err, listenport.ErrInUse):
		return errors.New(tr(lang, "Port %d ist auf diesem Server schon von einem anderen Programm belegt (z. B. nginx auf 80 und 443). Nicht gespeichert – bitte einen freien Port wählen, üblich ist 8090.", port))
	case errors.Is(err, listenport.ErrDenied):
		return errors.New(tr(lang, "Das PDH darf Port %d nicht öffnen (Ports unter 1024 brauchen ein besonderes Recht). Nicht gespeichert – bitte einen Port ab 1024 wählen, üblich ist 8090.", port))
	case errors.Is(err, listenport.ErrBadHost):
		return errors.New(tr(lang, "„%s“ ist keine Adresse dieses Servers. Nicht gespeichert – 0.0.0.0 steht für alle Netzwerkkarten, 127.0.0.1 für nur lokal.", host))
	default:
		componentLog("konfiguration").Warn().Err(err).Int("port", port).Msg("port-prüfung fehlgeschlagen")
		return errors.New(tr(lang, "Port %d lässt sich nicht öffnen. Nicht gespeichert – Einzelheiten stehen im Server-Protokoll.", port))
	}
}

type portFallbackView struct{ Failed, Active int }

// portFallbackHint: solange der Wert noch eingestellt ist, mit dem der Start gescheitert ist.
func portFallbackHint() *portFallbackView {
	r := listenport.Active()
	if r.Failed == 0 || listenValue(nil, "PDH_SERVER_PORT", strconv.Itoa(listenport.Default)) != strconv.Itoa(r.Failed) {
		return nil
	}
	return &portFallbackView{Failed: r.Failed, Active: r.Port}
}
