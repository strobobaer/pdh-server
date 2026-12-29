package web

import (
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/energie"
	"pdh/internal/modules/it/netsync"
)

func TestDropRecordPaths(t *testing.T) {
	const id = "0190f7d2-1c2d-7abc-8def-0123456789ab"
	for in, want := range map[string]string{
		"a\n/it/" + id + "\n\nb":              "a\n\nb",
		"a\r\n/it/" + id + "\r\nb":            "a\r\nb",
		"/messung/" + id + ":überhitzt":       "/messung/" + id + ":überhitzt",
		"/messung/" + id:                      "/messung/" + id,
		"/it/" + id + ":überhitzt":            "/it/" + id + ":überhitzt",
		"/it/" + id + " prüfen":               "/it/" + id + " prüfen",
		"/infrastructure/" + id + "?tab=docs": "/infrastructure/" + id + "?tab=docs",
		"a\n/energy/meters?q=Halle+1%2FA\nb":  "a\nb",
		"/energy/meters?q=x prüfen":           "/energy/meters?q=x prüfen",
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
	_, desc = alarmTicketText(energie.AlarmEvent{Threshold: energie.Threshold{Name: "Spitze", MeterKey: "Halle 1/Zähler Ä"}, At: time.Now()})
	if got := dropRecordPaths(desc); got == desc || strings.Contains(got, "/energy/meters") {
		t.Errorf("Schwellwert-Ticket druckt den internen Pfad: %q", got)
	}
}
