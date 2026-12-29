package web

import (
	"testing"
	"time"

	"pdh/internal/modules/it/netsync"
)

func TestDropRecordPaths(t *testing.T) {
	const id = "0190f7d2-1c2d-7abc-8def-0123456789ab"
	for in, want := range map[string]string{
		"a\n/it/" + id + "\n\nb":              "a\n\nb",
		"a\r\n/it/" + id + "\r\nb":            "a\r\nb",
		"/infrastructure/" + id + "?tab=docs": "",
		"siehe /it/" + id + " im Schrank":     "siehe /it/" + id + " im Schrank",
		"/dev/ttyUSB0 prüfen":                 "/dev/ttyUSB0 prüfen",
		"/it/uebersicht":                      "/it/uebersicht",
	} {
		if got := dropRecordPaths(in); got != want {
			t.Errorf("%q: %q statt %q", in, got, want)
		}
	}
	_, desc := itNetAlarmText(netsync.AlarmAsset{ID: id, Name: "Switch", IP: "192.0.2.1", OfflineSince: time.Now()})
	if got := dropRecordPaths(desc); got == desc || recordPathLine.MatchString(got) {
		t.Errorf("Ausfall-Ticket druckt den internen Pfad: %q", got)
	}
}
