package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/syslog"
	"pdh/pkg/logger"
)

func TestSyslogAddrs(t *testing.T) {
	for in, want := range map[string]string{
		"10.0.0.5":             "10.0.0.5",
		" 10.0.0.5/24 ":        "10.0.0.5",
		"::ffff:10.0.0.5":      "10.0.0.5",
		"10.0.0.5, 10.0.0.6":   "10.0.0.5 10.0.0.6",
		"FE80::1%eth0":         "fe80::1",
		"dhcp":                 "",
		"":                     "",
		"0.0.0.0; 127.000.0.1": "",
		"[2001:db8::2]":        "2001:db8::2",
	} {
		var got []string
		for _, a := range syslogAddrs(in) {
			got = append(got, a.String())
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%q: %q, erwartet %q", in, strings.Join(got, " "), want)
		}
	}
}

type errText514 string

func (e errText514) Error() string { return string(e) }

func TestSyslogPortError(t *testing.T) {
	if m := syslogListenError(514, errText514("listen udp :514: bind: permission denied")); !strings.Contains(m, "install-update-agent.sh") || !strings.Contains(m, "5514") {
		t.Errorf("Recht: %s", m)
	}
	if m := syslogListenError(514, errText514("listen udp :514: bind: address already in use")); !strings.Contains(m, "belegt") {
		t.Errorf("belegt: %s", m)
	}
}

// Quelle „Geräte im Netz“ der Protokollseite: ohne ausdrückliche Sicht (Anfrage) nichts.
func TestSyslogLogSourceFailsClosed(t *testing.T) {
	st := syslog.NewStore(t.TempDir(), syslog.StoreOptions{})
	defer st.Close()
	st.Add(syslog.Record{Time: time.Now(), Assets: []string{"a1"}, Sender: "10.0.0.5", Level: "error", App: "sshd", Msg: "password=Geheim9 falsch"})
	h := &Handler{}
	h.syslog.store = st
	f := logger.Filter{From: time.Now().Add(-time.Hour), Limit: 10}
	if got, _ := h.collectLogs(context.Background(), []string{"syslog"}, f); len(got) != 0 {
		t.Fatalf("ohne Sicht: %v", got)
	}
	all := context.WithValue(context.Background(), syslogAllowKey{}, func([]string) bool { return true })
	got, notes := h.collectLogs(all, []string{"syslog"}, f)
	if len(got) != 1 || len(notes) != 0 || got[0].Component() != "Geräte im Netz" || got[0].Str("ip") != "10.0.0.5" {
		t.Fatalf("%v %v", got, notes)
	}
	if strings.Contains(got[0].Raw+got[0].Msg, "Geheim9") { // auch Altbestand wird bei der Anzeige unkenntlich
		t.Fatal("Kennwort sichtbar")
	}
	for _, f := range []logger.Filter{{Text: "sshd"}, {Text: "10.0.0.5"}, {Component: "Geräte im Netz"}, {Text: "5] sshd:"}} {
		if got, _ := h.collectLogs(all, []string{"syslog"}, f); len(got) != 1 {
			t.Errorf("%+v: %d", f, len(got))
		}
	}
	for _, f := range []logger.Filter{{User: "x"}, {Path: "/x"}, {Status: "500"}, {Component: "auth"}} {
		if got, _ := h.collectLogs(all, []string{"syslog"}, f); len(got) != 0 {
			t.Errorf("%+v: %d", f, len(got))
		}
	}
	f.Text = "Geheim9"
	if got, _ := h.collectLogs(all, []string{"syslog"}, f); len(got) != 0 {
		t.Fatal("Suche nach dem Geheimnis trifft")
	}
}

func TestSyslogNotInAgentSources(t *testing.T) {
	v, _ := url.ParseQuery("src=syslog")
	if got := strings.Join(parseLogSources(v), ","); got != "syslog" {
		t.Fatal(got)
	}
	d, ok := widgetDef("list_device_errors")
	if !ok || d.Perm != permITMessages || d.load == nil {
		t.Fatalf("Widget: %v %q", ok, d.Perm)
	}
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	if data, err := d.load(h, context.Background(), "u1", WidgetInstance{}, func(string) bool { return false }); err != nil || len(data.([]listItem)) != 0 {
		t.Fatal(data, err)
	}
}
