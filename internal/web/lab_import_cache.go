package web

import (
	"sync"
	"time"
)

// Die Vorschau eines Imports hält die gelesene Tabelle kurz auf dem Server. „Übernehmen“ schickt nur
// die Kennung zurück – so bleibt das Formular klein, egal wie groß die Datei war (Grenze des Schreibnetzes
// 4 MiB). Der Eintrag gehört einer Person und einem Auftrag und verfällt nach 30 Minuten.
const (
	labImportCacheTTL     = 30 * time.Minute
	labImportCacheMax     = 40 // Einträge insgesamt
	labImportCachePerUser = 4
)

type labImportEntry struct {
	table   [][]string
	orderID string
	userID  string
	expires time.Time
}

type labImportStore struct {
	mu      sync.Mutex
	entries map[string]labImportEntry
	used    map[string]time.Time // schon übernommene Kennungen (bis zum Ablauf), damit ein zweiter Versuch nichts mehr schreibt
}

var labImports = &labImportStore{entries: map[string]labImportEntry{}, used: map[string]time.Time{}}

// put legt die Tabelle ab und liefert die Kennung. Ältere Einträge derselben Person (über dem Limit) und
// abgelaufene fallen weg.
func (s *labImportStore) put(now time.Time, userID, orderID string, table [][]string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purgeLocked(now)
	per := 0
	oldest, oldestID := time.Time{}, ""
	for id, e := range s.entries {
		if e.userID == userID {
			per++
			if oldestID == "" || e.expires.Before(oldest) {
				oldest, oldestID = e.expires, id
			}
		}
	}
	if per >= labImportCachePerUser && oldestID != "" {
		delete(s.entries, oldestID)
	}
	if len(s.entries) >= labImportCacheMax { // der älteste insgesamt
		oldest, oldestID = time.Time{}, ""
		for id, e := range s.entries {
			if oldestID == "" || e.expires.Before(oldest) {
				oldest, oldestID = e.expires, id
			}
		}
		delete(s.entries, oldestID)
	}
	id := randomHex(16)
	s.entries[id] = labImportEntry{table: table, orderID: orderID, userID: userID, expires: now.Add(labImportCacheTTL)}
	return id
}

// get liefert die Tabelle nur der Person und dem Auftrag, für die sie abgelegt wurde.
func (s *labImportStore) get(now time.Time, id, userID, orderID string) ([][]string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[id]
	if !ok || !now.Before(e.expires) || e.userID != userID || e.orderID != orderID {
		return nil, false
	}
	return e.table, true
}

// drop entfernt den Eintrag (nach dem erfolgreichen Übernehmen).
func (s *labImportStore) drop(id string) {
	s.mu.Lock()
	delete(s.entries, id)
	s.mu.Unlock()
}

func (s *labImportStore) purgeLocked(now time.Time) {
	for id, e := range s.entries {
		if !now.Before(e.expires) {
			delete(s.entries, id)
		}
	}
	for id, until := range s.used {
		if !now.Before(until) {
			delete(s.used, id)
		}
	}
}

// Take-Ergebnisse
const (
	labTakeOK   = iota // Tabelle entnommen – der Eintrag ist jetzt für alle anderen weg
	labTakeGone        // unbekannt, abgelaufen oder von einer anderen Person/einem anderen Auftrag
	labTakeUsed        // wurde schon übernommen
)

// take entnimmt den Eintrag atomar: genau ein Aufruf bekommt die Tabelle, ein zweiter mit derselben Kennung
// erfährt „schon übernommen“. Wer danach scheitert, bevor etwas geschrieben wurde, legt sie mit restore zurück.
func (s *labImportStore) take(now time.Time, id, userID, orderID string) ([][]string, labImportEntry, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purgeLocked(now)
	e, ok := s.entries[id]
	if !ok {
		if _, done := s.used[id]; done {
			return nil, labImportEntry{}, labTakeUsed
		}
		return nil, labImportEntry{}, labTakeGone
	}
	if e.userID != userID || e.orderID != orderID {
		return nil, labImportEntry{}, labTakeGone
	}
	delete(s.entries, id)
	s.used[id] = e.expires
	return e.table, e, labTakeOK
}

// restore legt einen entnommenen Eintrag zurück (nur wenn nichts geschrieben wurde).
func (s *labImportStore) restore(id string, e labImportEntry) {
	s.mu.Lock()
	delete(s.used, id)
	s.entries[id] = e
	s.mu.Unlock()
}