package web

// Gezeigter Stand: Die Vorschau hebt die gezeigte PDF kurz auf. Gedruckt und gespeichert wird genau diese Datei – ändern
// sich die Daten dazwischen, weicht der Ausdruck nicht vom Bild ab. Der Handler läuft beim Bestätigen trotzdem noch
// einmal: Er prüft die Rechte und meldet die Vermerke an. Fehlt die gezeigte Datei (abgelaufen, anderer Server im Verbund),
// gibt es weder Bild noch Ausdruck, sondern „Vorschau neu laden“ – nie eine andere Datei als die gezeigte.

import (
	"context"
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
)

var printSeenFile = 32 << 20 // größere Dateien lehnt die Vorschau ab

const msgPrintTooBig = "Diese Unterlage ist zu groß für die Druckvorschau (höchstens %d MB). Bitte weniger auf einmal auswählen."

const msgPrintBigOne = "Diese Unterlage ist zu groß für die Druckvorschau (höchstens %d MB). Du kannst sie trotzdem öffnen oder speichern und aus der geöffneten Datei drucken."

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
	s.m[id] = &printSeen{user: user, key: key, hd: hd.Clone(), body: body, at: time.Now()}
	s.size += len(body)
	time.AfterFunc(printSeenTTL, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.drop(id)
	})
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

// dataStand: Prüfsumme der Daten eines Ausdrucks. "" = nicht zu bilden, dann wird nichts gedruckt.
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

// standStale: Die Bestätigung nennt keinen Stand oder einen, der nicht mehr gilt.
func standStale(r *http.Request, now string) bool {
	return now == "" || r.PostFormValue(printStandParam) != now
}

// printRenderSlots: So viele Ausdrucke werden gleichzeitig erzeugt; jeder steht dabei ganz im Speicher. Fürs Senden gelten sie nicht
// (printerSlot).
var printRenderSlots = make(chan struct{}, 4)

const msgPrintBusy = "Gerade werden viele Ausdrucke zusammengestellt. Bitte gleich noch einmal versuchen."

// printSlot wartet auf einen Platz; free darf mehrmals kommen. nil = keiner frei geworden.
func printSlot(ctx context.Context) (free func()) {
	wait, cancel := context.WithTimeout(ctx, protoBulkWait)
	defer cancel()
	select {
	case printRenderSlots <- struct{}{}:
		return sync.OnceFunc(func() { <-printRenderSlots })
	case <-wait.Done():
		return nil
	}
}

// printBigSlots: So viele Unterlagen über printSeenFile werden gleichzeitig übertragen; jede steht bis zum Ende im Speicher.
var (
	printBigSlots = make(chan struct{}, 3)
	printBigWait  = 5 * time.Second
)

const msgPrintBigBusy = "Gerade werden mehrere große Unterlagen übertragen. Bitte gleich noch einmal versuchen."

func printBigFree() { <-printBigSlots }

// printBigTry nimmt einen Platz, wenn gerade einer frei ist; sonst nil.
func printBigTry() (free func()) {
	select {
	case printBigSlots <- struct{}{}:
		return printBigFree
	default:
		return nil
	}
}

// printBigSlot wartet kurz auf einen Platz; nil = keiner frei geworden.
func printBigSlot(ctx context.Context) (free func()) {
	wait, cancel := context.WithTimeout(ctx, printBigWait)
	defer cancel()
	select {
	case printBigSlots <- struct{}{}:
		return printBigFree
	case <-wait.Done():
		return nil
	}
}

// printerPlaces: je Drucker läuft höchstens eine Sendung. Einer, der nicht antwortet, hält so nur sich selbst auf.
var (
	printerPlaces sync.Map // Kennung des Druckers → chan struct{} mit einem Platz
	printerWait   = 5 * time.Second
)

const msgPrinterBusy = "Der Drucker „%s“ ist gerade beschäftigt oder antwortet nicht. Es wurde nichts gesendet. Bitte gleich noch einmal versuchen."

// printerSlot wartet kurz, bis der Drucker frei ist; sonst printReject – die Kennung bleibt dann frei.
func printerSlot(ctx context.Context, lang string, p printerView) (free func(), err error) {
	c, _ := printerPlaces.LoadOrStore(p.ID, make(chan struct{}, 1))
	place := c.(chan struct{})
	wait, cancel := context.WithTimeout(ctx, printerWait)
	defer cancel()
	select {
	case place <- struct{}{}:
		return func() { <-place }, nil
	case <-wait.Done():
		return nil, printReject{http.StatusServiceUnavailable, tr(lang, msgPrinterBusy, p.Name), ""}
	}
}
