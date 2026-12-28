package main

import (
	"context"
	"net"
	"strconv"
	"time"

	"github.com/rs/zerolog/log"

	"pdh/internal/core/listenport"
	"pdh/pkg/database"
)

// keyListenPortOK: app_settings, zuletzt funktionierender eingestellter Port.
const keyListenPortOK = "server.listen_port_ok"

// portWait: so lange wird ein belegter Port erneut versucht (der alte Prozess hält ihn nach
// einem Neustart noch kurz).
const portWait = 10 * time.Second

type portStore interface {
	load() int
	save(int)
}

type dbPortStore struct {
	db       *database.DB
	readOnly bool // Spiegel
}

func (s dbPortStore) load() int {
	n, _ := strconv.Atoi(startupAppSetting(s.db, keyListenPortOK))
	return n
}

func (s dbPortStore) save(p int) {
	if s.readOnly || s.load() == p {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := s.db.Pool.Exec(ctx, `INSERT INTO app_settings (key, value) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, keyListenPortOK, portText(p)); err != nil {
		log.Warn().Err(err).Msg("zuletzt funktionierenden port nicht gemerkt")
	}
}

func portText(p int) string { return strconv.Itoa(p) }

// openServerPort öffnet den Port des PDH. Lässt er sich nicht öffnen und ist er nicht von außen
// vorgegeben (fixed: PDH_SERVER_PORT aus systemd/Docker – pdh-ha, Update-Agent, nginx und Tunnel
// fragen genau diesen ab), startet das PDH auf dem zuletzt funktionierenden Port bzw. 8090.
func openServerPort(host string, port int, fixed bool, st portStore, dir string, wait time.Duration) (net.Listener, error) {
	// Zuerst zählt, worauf dieser Server zuletzt lief; die Datenbank kommt im Verbund auch vom Partner.
	last, _ := strconv.Atoi(listenport.RuntimePort(dir))
	if last == 0 || last == port {
		last = st.load()
	}
	listenport.ClearRuntimePort(dir)
	l, res, err := listenport.Open(listenport.Options{
		Host: host, Port: port, Fixed: fixed, LastOK: last, Fallback: listenport.Default,
		Wait: wait, Step: 500 * time.Millisecond,
	})
	if err != nil {
		return nil, err
	}
	listenport.SetActive(res)
	if res.Failed == 0 {
		st.save(res.Port)
	} else {
		log.Error().Err(res.Reason).Int("eingestellt", res.Failed).Int("läuft_auf", res.Port).
			Msg("EINGESTELLTER PORT NICHT NUTZBAR – PDH läuft auf einem anderen Port; bitte unter Server-Einstellungen → Server korrigieren")
	}
	if err := listenport.WriteRuntimePort(dir, res.Port); err != nil {
		log.Warn().Err(err).Msg("port-datei für update-agent und pdh-ha nicht geschrieben")
	}
	return l, nil
}
