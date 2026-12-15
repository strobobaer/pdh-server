package web

import (
	"bufio"
	"net"
	"strings"
	"testing"

	"pdh/pkg/config"
)

// lostSMTP beantwortet eine Sitzung; atEnd bestimmt, was nach dem Ende der Daten
// passiert ("" = Verbindung ohne Antwort schließen). QUIT bleibt unbeantwortet.
func lostSMTP(t *testing.T, atEnd string) *Handler {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		reply := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
		reply("220 test")
		in := bufio.NewScanner(conn)
		data := false
		for in.Scan() {
			line := strings.ToUpper(in.Text())
			switch {
			case data && line == ".":
				if atEnd == "" {
					return
				}
				data = false
				reply(atEnd)
			case data:
			case strings.HasPrefix(line, "DATA"):
				data = true
				reply("354 los")
			case strings.HasPrefix(line, "QUIT"):
				return
			default:
				reply("250 ok")
			}
		}
	}()
	h := &Handler{}
	h.ConfigureMail(config.MailConfig{Transport: "smtp", Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port,
		From: "pdh@firma.de", TLSMode: "none"})
	return h
}

// Überlappende Empfängerlisten: alles oder nichts, nie gegenseitig halb belegt.
func TestProtoClaimSend(t *testing.T) {
	release, ok := protoClaimSend("p1", []string{"a@x.de", "b@x.de"})
	if !ok {
		t.Fatal("erste Belegung abgewiesen")
	}
	if _, ok := protoClaimSend("p1", []string{"c@x.de", "A@x.de"}); ok {
		t.Error("belegter Empfänger erneut vergeben")
	}
	other, ok := protoClaimSend("p1", []string{"c@x.de"}) // c blieb frei
	if !ok {
		t.Fatal("abgewiesene Liste hat einen Empfänger belegt")
	}
	other()
	release()
	if again, ok := protoClaimSend("p1", []string{"a@x.de"}); !ok {
		t.Error("nach dem Freigeben noch belegt")
	} else {
		again()
	}
}

func TestSMTPResultClasses(t *testing.T) {
	for _, c := range []struct {
		name, atEnd     string
		failed, unclear bool
	}{
		{"angenommen, QUIT bleibt aus", "250 ok", false, false},
		{"abgelehnt", "554 nein", true, false},
		{"Verbindung weg nach den Daten", "", true, true},
	} {
		h := lostSMTP(t, c.atEnd)
		err := h.sendRawSMTP("pdh@firma.de", []string{"a@firma.de"}, []byte("Subject: x\r\n\r\ny\r\n"))
		if (err != nil) != c.failed || mailUnclear(err) != c.unclear {
			t.Errorf("%s: %v (unklar %v)", c.name, err, mailUnclear(err))
		}
	}
}
