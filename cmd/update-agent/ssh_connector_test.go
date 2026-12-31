package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSSHConnector(t *testing.T) {
	const own, other = "11111111-2222-4333-8444-555555555555", "99999999-2222-4333-8444-555555555555"
	serve := func(code int, body string) int {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/ready" {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(code)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)
		return srv.Listener.Addr().(*net.TCPAddr).Port
	}
	ready := func(id string) string { return `{"status":200,"readyConnections":4,"connectorId":"` + id + `"}` }
	mine, foreign := serve(200, ready(own)), serve(200, ready(other))
	waiting := serve(503, `{"status":503,"readyConnections":0,"connectorId":"`+own+`"}`)
	show := "LoadState=loaded\nActiveState=active\nMainPID=812\n"
	for name, c := range map[string]struct {
		show     string
		ports    []int
		err      error
		id, want string
	}{
		"eigener Anschluss":             {show, []int{mine}, nil, own, ""},
		"tcp und tcp6 nennen denselben": {show, []int{mine, mine}, nil, own, ""},
		"noch nicht verbunden":          {show, []int{waiting}, nil, own, ""},
		"weiterer Anschluss ohne ready": {show, []int{mine, serve(404, "")}, nil, own, ""},
		"zwei antworten":                {show, []int{mine, foreign}, nil, "", "unklar"},
		"alte Fassung ohne Kennung":     {show, []int{serve(200, `{"readyConnections":4}`)}, nil, "", "unklar"},
		"leere Kennung":                 {show, []int{serve(200, ready("00000000-0000-0000-0000-000000000000"))}, nil, "", "unklar"},
		"kein Anschluss":                {show, nil, nil, "", "unklar"},
		"Anschlüsse nicht lesbar":       {show, nil, errors.New("kein /proc"), "", "unklar"},
		"Dienst steht":                  {"LoadState=loaded\nActiveState=inactive\nMainPID=0\n", []int{mine}, nil, "", "dienst"},
	} {
		a := &updateAgent{mode: "systemd", cfdHost: "127.0.0.1", cfdPorts: []int{foreign}, // der Fremde antwortet auf einem üblichen Anschluss
			cfdPortsOf: func(pid int) ([]int, error) {
				if pid != 812 {
					t.Errorf("%s: pid %d", name, pid)
				}
				return c.ports, c.err
			},
			cfdCmd: func(context.Context, string, ...string) ([]byte, error) { return []byte(c.show), nil }}
		if got := a.sshConnector(t.Context()); got.Connector != c.id || got.Reason != c.want {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got := (&updateAgent{mode: "docker"}).sshConnector(t.Context()); got.Connector != "" || got.Reason != "docker" {
		t.Errorf("%+v", got)
	}
}

// Zwischen Nachsehen und Antwort wechselt der Prozess oder verliert den Anschluss: keine Kennung.
func TestSSHConnectorChangesMeanwhile(t *testing.T) {
	for _, c := range []struct{ name, show, want string }{
		{"unverändert", "ActiveState=active\nMainPID=812\n", ""},
		{"neuer Prozess", "ActiveState=active\nMainPID=900\n", "unklar"},
		{"Dienst endet", "ActiveState=inactive\nMainPID=0\n", "unklar"},
		{"Anschluss weg", "ActiveState=active\nMainPID=812\n", "unklar"},
		{"Anschlüsse nicht mehr lesbar", "ActiveState=active\nMainPID=812\n", "unklar"},
	} {
		asked := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			asked = true
			_, _ = w.Write([]byte(`{"connectorId":"11111111-2222-4333-8444-555555555555"}`))
		}))
		port := srv.Listener.Addr().(*net.TCPAddr).Port
		a := &updateAgent{mode: "systemd", cfdHost: "127.0.0.1",
			cfdPortsOf: func(int) ([]int, error) {
				switch {
				case asked && c.name == "Anschluss weg":
					return nil, nil
				case asked && c.name == "Anschlüsse nicht mehr lesbar":
					return nil, errors.New("kein /proc")
				}
				return []int{port}, nil
			},
			cfdCmd: func(context.Context, string, ...string) ([]byte, error) {
				if asked {
					return []byte("LoadState=loaded\n" + c.show), nil
				}
				return []byte("LoadState=loaded\nActiveState=active\nMainPID=812\n"), nil
			}}
		if got := a.sshConnector(t.Context()); got.Reason != c.want || (got.Connector == "") != (c.want != "") {
			t.Errorf("%s: %+v", c.name, got)
		}
		srv.Close()
	}
}
