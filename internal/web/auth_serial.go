package web

import (
	"context"
	"sync"
)

// authQueueMax: so viele Anfragen dürfen an einem Schlüssel warten (der Halter zählt nicht mit).
// Wer als Neunter kommt, wird sofort als „gebremst“ abgewiesen.
const authQueueMax = 8

// keyedLock lässt Anfragen je Schlüssel nacheinander laufen. Die Passwortprüfung nimmt sie je
// Absender und je Konto: Ohne sie kämen viele gleichzeitige Anfragen alle an der Bremse vorbei,
// bevor der erste Fehlversuch gezählt ist, und jede bekäme einen echten Vergleich.
// Der Nullwert ist benutzbar. Einträge verschwinden nach der letzten Freigabe.
type keyedLock struct {
	mu sync.Mutex
	m  map[string]*keyedEntry
}

type keyedEntry struct {
	sem chan struct{} // Fassungsvermögen = Zahl der Plätze: wer sendet, hält einen Platz
	n   int           // Halter und Wartende
}

// authNetSlots, authNetQueueMax: Je /64 einer öffentlichen IPv6-Adresse von außen laufen höchstens
// authNetSlots Prüfungen gleichzeitig, authNetQueueMax weitere dürfen warten (auth_check.go). Die
// Warteschlange je Adresse (authQueueMax) allein hielte viele Adressen eines /64 nicht auf.
const (
	authNetSlots    = 16
	authNetQueueMax = 32
)

// acquire wartet auf die Sperre des Schlüssels. ok ist false, wenn schon authQueueMax Anfragen
// warten oder der Kontext endet; dann ist nichts zu entsperren.
func (k *keyedLock) acquire(ctx context.Context, key string) (release func(), ok bool) {
	return k.acquireN(ctx, key, 1, authQueueMax)
}

// acquireN wie acquire, mit slots gleichzeitigen Haltern und höchstens queue Wartenden. Ein Schlüssel
// wird immer mit denselben Werten genommen.
func (k *keyedLock) acquireN(ctx context.Context, key string, slots, queue int) (release func(), ok bool) {
	if ctx.Err() != nil {
		return nil, false
	}
	k.mu.Lock()
	if k.m == nil {
		k.m = map[string]*keyedEntry{}
	}
	e := k.m[key]
	if e == nil {
		e = &keyedEntry{sem: make(chan struct{}, slots)}
		k.m[key] = e
	}
	if e.n >= slots+queue {
		k.mu.Unlock()
		return nil, false
	}
	e.n++
	k.mu.Unlock()

	leave := func() {
		k.mu.Lock()
		if e.n--; e.n == 0 {
			delete(k.m, key)
		}
		k.mu.Unlock()
	}
	select {
	case e.sem <- struct{}{}:
	case <-ctx.Done():
		leave()
		return nil, false
	}
	return func() {
		<-e.sem
		leave()
	}, true
}

// waiting: Zahl der Halter und Wartenden am Schlüssel (für Tests).
func (k *keyedLock) waiting(key string) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	if e := k.m[key]; e != nil {
		return e.n
	}
	return 0
}

func (k *keyedLock) size() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.m)
}
