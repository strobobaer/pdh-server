package mqttbroker

import (
	"net"
	"strings"
	"sync"
	"time"
)

// Speicher der letzten Nachrichten unter CachePrefix (ESPPDH-Geräte), je Broker.
// Das PDH zeigt daraus letzte Werte und den Handshake an (Reiter an der Anlage,
// Terminal, Schnellübersicht). Er hängt am laufenden Broker und verschwindet mit
// ihm; nach einem Neustart füllen ihn die Geräte von selbst wieder.
//
// Bewusst kein eigenes Abo über SubscribeTopic: reconcileMqttConsumer ruft bei
// jeder Änderung an den Zuordnungen UnsubscribeAllTopics und nähme es mit.

// CachePrefix: nur Themen darunter werden gemerkt.
const CachePrefix = "esppdh/"

const (
	topicCacheMax   = 10000 // höchstens so viele Themen je Broker; die ältesten fallen weg
	topicPayloadMax = 256   // längere Inhalte werden für die Anzeige gekürzt (Messwerte sind kurz)

	topicFullMax  = 64 << 10 // so lange Inhalte stehen zusätzlich ganz da (JSON) …
	topicFullRoom = 32 << 20 // … je Broker zusammen höchstens so viel
)

// TopicValue: letzter Inhalt eines Themas, wann er ankam und in welcher Verbindung.
type TopicValue struct {
	Topic, Payload string
	At             time.Time
	// Session zählt die Verbindungen am Broker (0 = unbekannt): Zwei Inhalte derselben Verbindung kommen vom selben Lauf des
	// Geräts, also von derselben Firmware. Nach jedem Neustart und jeder Neuverbindung ist es eine andere.
	Session uint64
	Cut     bool   // Payload ist gekürzt
	Full    string // dann der ganze Inhalt, leer = zu lang
}

// Content: der ganze Inhalt. ok falsch, wenn er für den Speicher zu lang war.
func (v TopicValue) Content() (s string, ok bool) {
	if v.Cut {
		return v.Full, v.Full != ""
	}
	return v.Payload, true
}

type topicCache struct {
	mu    sync.Mutex
	items map[string]*TopicValue
	order []string // Reihenfolge des ersten Auftretens – zum Verdrängen der ältesten
	full  int      // Länge aller ganzen Inhalte
}

func newTopicCache() *topicCache { return &topicCache{items: map[string]*TopicValue{}} }

func (c *topicCache) put(topic, payload string, at time.Time, session uint64) {
	next := TopicValue{Topic: topic, Payload: payload, At: at, Session: session}
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.items[topic]
	if ok {
		c.full -= len(v.Full)
	} else if len(c.order) >= topicCacheMax { // zuerst Platz machen, dann das Budget prüfen
		oldest := c.order[0]
		c.order = c.order[1:]
		c.full -= len(c.items[oldest].Full)
		delete(c.items, oldest)
	}
	if len(payload) > topicPayloadMax {
		next.Payload, next.Cut = strings.Clone(payload[:topicPayloadMax]), true // sonst bliebe die ganze Nachricht im Speicher
		if len(payload) <= topicFullMax && c.full+len(payload) <= topicFullRoom {
			next.Full = payload
			c.full += len(payload)
		}
	}
	if ok {
		*v = next
		return
	}
	c.items[topic] = &next
	c.order = append(c.order, topic)
}

func (c *topicCache) values(prefix string) []TopicValue {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []TopicValue
	for _, t := range c.order {
		if strings.HasPrefix(t, prefix) {
			out = append(out, *c.items[t])
		}
	}
	return out
}

// TopicValues: letzte Nachrichten des Brokers id unter prefix (in der Reihenfolge,
// in der die Themen zuerst auftraten). false, wenn unter id kein Broker läuft.
func (m *Manager) TopicValues(id, prefix string) ([]TopicValue, bool) {
	m.mu.Lock()
	rb, ok := m.brokers[id]
	m.mu.Unlock()
	if !ok {
		return nil, false
	}
	return rb.cache.values(prefix), true
}

// ClientRemoteIP: Absenderadresse (ohne Port) des verbundenen Clients mit diesem
// Benutzernamen. false, wenn kein Broker läuft oder kein solcher Client verbunden ist.
func (m *Manager) ClientRemoteIP(id, username string) (string, bool) {
	m.mu.Lock()
	rb, ok := m.brokers[id]
	m.mu.Unlock()
	if !ok || username == "" {
		return "", false
	}
	for _, cl := range rb.server.Clients.GetAll() {
		if cl.Closed() || string(cl.Properties.Username) != username {
			continue
		}
		host, _, err := net.SplitHostPort(cl.Net.Remote)
		if err != nil {
			host = cl.Net.Remote
		}
		if net.ParseIP(host) == nil {
			continue
		}
		return host, true
	}
	return "", false
}
