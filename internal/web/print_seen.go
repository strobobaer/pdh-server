package web

// Gezeigter Stand: Die Vorschau hebt die gezeigte PDF kurz auf. Gedruckt und gespeichert wird genau diese Datei – ändern
// sich die Daten dazwischen, weicht der Ausdruck nicht vom Bild ab. Der Handler läuft beim Bestätigen trotzdem noch
// einmal: Er prüft die Rechte und meldet die Vermerke an. Ist der Stand abgelaufen, verlangt die Bestätigung eine neue Vorschau.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

const (
	printStandParam = "stand" // Kennung des gezeigten Standes (Adresse der PDF und Feld der Bestätigung)
	printSeenTTL    = 30 * time.Minute
	printSeenTotal  = 96 << 20 // alles zusammen; die ältesten fallen heraus
	printSeenFile   = 32 << 20 // größere Dateien werden nicht aufgehoben, sondern neu erzeugt
)

const msgPrintStale = "Die Vorschau ist nicht mehr aktuell. Bitte neu laden, ansehen und dann drucken."

type printSeen struct {
	user, key string
	hd        http.Header
	body      []byte
	at        time.Time
}

type printSeenStore struct {
	mu   sync.Mutex
	m    map[string]*printSeen
	size int
}

var printSeenPages = &printSeenStore{m: map[string]*printSeen{}}

func (s *printSeenStore) drop(id string) {
	if p := s.m[id]; p != nil {
		s.size -= len(p.body)
		delete(s.m, id)
	}
}

// put hebt die Datei auf; "" = zu groß.
func (s *printSeenStore) put(user, key string, hd http.Header, body []byte) string {
	if len(body) > printSeenFile {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for id, p := range s.m {
		if now.Sub(p.at) > printSeenTTL {
			s.drop(id)
		}
	}
	for s.size+len(body) > printSeenTotal {
		oldest := ""
		for id, p := range s.m {
			if oldest == "" || p.at.Before(s.m[oldest].at) {
				oldest = id
			}
		}
		s.drop(oldest)
	}
	id := newPrintJob()
	s.m[id] = &printSeen{user: user, key: key, hd: hd.Clone(), body: body, at: now}
	s.size += len(body)
	return id
}

// get: nur für dieselbe Person und dieselbe Adresse samt Auswahl.
func (s *printSeenStore) get(id, user, key string) *printSeen {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.m[id]
	if p == nil || p.user != user || p.key != key || time.Since(p.at) > printSeenTTL {
		return nil
	}
	return p
}

// dataStand: Prüfsumme der Daten eines Ausdrucks. "" = nicht zu bilden, dann wird nicht verglichen.
func dataStand(v ...any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

// labelStand: Daten und Gestaltung der Etiketten, ohne die daraus gezeichneten Teile.
func labelStand(items []labelItem, layouts labelLayouts, size labelSize) string {
	plain := make([]labelItem, len(items))
	for i, it := range items {
		it.Parts, it.QR = nil, ""
		plain[i] = it
	}
	return dataStand(plain, layouts, size)
}

// standStale: Die Bestätigung nennt einen Stand, der nicht mehr gilt.
func standStale(r *http.Request, now string) bool {
	seen := r.PostFormValue(printStandParam)
	return seen != "" && now != "" && seen != now
}
