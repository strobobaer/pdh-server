package web

import "time"

// grafanaLoadReset wartet eine laufende Einrichtung der Datenquelle ab und stellt den Anfangsstand her.
func grafanaLoadReset() {
	grafanaLoadMu.Lock()
	done := grafanaLoadRunning
	grafanaLoadMu.Unlock()
	if done != nil {
		<-done
	}
	grafanaLoadMu.Lock()
	grafanaLoadNext, grafanaLoadReady = time.Time{}, false
	grafanaLoadMu.Unlock()
}
