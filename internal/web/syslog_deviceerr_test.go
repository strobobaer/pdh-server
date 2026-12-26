package web

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"pdh/internal/core/syslog"
)

// Das Alter wird auch beim Nachschlagen geprüft, nicht nur nach einem Ladefehler.
func TestSyslogLookupStale(t *testing.T) {
	h := &Handler{}
	a := netip.MustParseAddr("10.0.0.1")
	h.syslogSendersLoaded(map[netip.Addr][]string{a: {"x"}}, time.Now().Add(-11*time.Minute))
	if len(h.syslogLookup(a)) != 0 {
		t.Error("veraltete Liste wird noch benutzt")
	}
}

// Eine nach der Frist abgebrochene Zählung gilt nicht als vollständig.
func TestDeviceErrorsTimeoutIsPartial(t *testing.T) {
	st := syslog.NewStore(t.TempDir(), syslog.StoreOptions{})
	defer st.Close()
	st.Add(syslog.Record{Time: time.Now(), Assets: []string{"x"}, Level: "error", Msg: "x"})
	st.Flush(context.Background())
	old := deviceErrorsTimeout
	deviceErrorsTimeout = time.Nanosecond
	defer func() { deviceErrorsTimeout = old }()
	h := &Handler{}
	if _, partial := h.deviceErrors(context.Background(), st); !partial {
		t.Error("abgebrochen, aber als vollständig gemeldet")
	}
	if _, partial := h.deviceErrors(context.Background(), st); !partial {
		t.Error("aus dem Zwischenspeicher als vollständig gemeldet")
	}
}
