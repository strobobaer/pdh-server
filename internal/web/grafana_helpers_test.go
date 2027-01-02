package web

import (
	"bytes"
	"time"
)

// grafanaTestPlaceholder: angelegte Platzhalter-Quelle eines Fachbereichs – sie entsteht nebenbei, sobald jemand Grafana öffnet.
func grafanaTestPlaceholder(body []byte) bool {
	for _, def := range grafanaAreas {
		if bytes.Contains(body, []byte(`"uid":"`+def.ds+`"`)) {
			return true
		}
	}
	return false
}

// grafanaLoadReset wartet eine laufende Einrichtung der Datenquelle ab und stellt den Anfangsstand her.
func grafanaLoadReset() {
	for _, s := range []*grafanaSetupState{&grafanaLoadState, &grafanaAreaState} {
		s.mu.Lock()
		done := s.running
		s.mu.Unlock()
		if done != nil {
			<-done
		}
		s.mu.Lock()
		s.next, s.ready = time.Time{}, false
		s.mu.Unlock()
	}
}
