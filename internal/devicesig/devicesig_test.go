package devicesig

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testID = "01890000-0000-7000-8000-000000000001"

type fixture struct {
	priv ed25519.PrivateKey
	id   *Identity
	v    *Verifier
	now  time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	f := &fixture{priv: priv, now: now}
	f.id = &Identity{ID: testID, Art: "schoner-pc", Name: "schoner-test.pipinet", PubCur: pub, FPCur: Fingerprint(pub), ExpiresAt: now.Add(90 * 24 * time.Hour)}
	f.v = NewVerifier(func(_ context.Context, id string) (*Identity, error) {
		if id != f.id.ID {
			return nil, nil
		}
		c := *f.id
		return &c, nil
	})
	f.v.Now = func() time.Time { return f.now }
	f.v.Started = now.Add(-time.Hour)
	return f
}

type countingBody struct{ reads int }

func (c *countingBody) Read(p []byte) (int, error) { c.reads++; return 0, io.EOF }
func (c *countingBody) Close() error               { return nil }

// Eine Flut mit erfundenen Kennungen oder Fingerabdrücken fragt weder die Datenbank (Lookup) noch liest sie den Körper.
func TestUnknownCostsNothing(t *testing.T) {
	f := newFixture(t)
	lookups := 0
	inner := f.v.Lookup
	f.v.Lookup = func(ctx context.Context, id string) (*Identity, error) { lookups++; return inner(ctx, id) }
	f.v.Known = func(id, fp string, _ time.Time) bool { return id == f.id.ID && fp == f.id.FPCur }
	_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	for i := 0; i < 200; i++ {
		body := &countingBody{}
		r := httptest.NewRequest("POST", "/x", nil)
		r.Body = body
		Sign(r, otherPriv, fmt.Sprintf("01890000-0000-7000-8000-%012x", i), nil, f.now)
		if _, fail := f.v.Verify(r); kind(fail) != "unbekannt" {
			t.Fatalf("erfundene Kennung: %q", kind(fail))
		}
		if body.reads != 0 {
			t.Fatal("Körper einer unbekannten Kennung gelesen")
		}
	}
	// bekannte Kennung, falscher Fingerabdruck
	r := httptest.NewRequest("POST", "/x", nil)
	body := &countingBody{}
	r.Body = body
	Sign(r, otherPriv, testID, nil, f.now)
	if _, fail := f.v.Verify(r); kind(fail) != "unbekannt" || body.reads != 0 {
		t.Fatalf("falscher Fingerabdruck: %q, Körper gelesen %d", kind(fail), body.reads)
	}
	if lookups != 0 {
		t.Fatalf("%d Datenbankabfragen für unbekannte Anfragen", lookups)
	}
	// ein bekanntes Gerät geht durch
	if _, fail := f.v.Verify(f.req(t, "POST", "/x", `{}`, f.now)); fail != nil || lookups != 1 {
		t.Fatalf("bekanntes Gerät: %v, Abfragen %d", fail, lookups)
	}
}

// Steht die Startzeit in der Zukunft (Uhr zurückgestellt), sperrt „neustart“ nicht alle Geräte aus.
func TestStartedInFutureIgnored(t *testing.T) {
	f := newFixture(t)
	f.v.Started = f.now.Add(time.Hour)
	if _, fail := f.v.Verify(f.req(t, "GET", "/x", "", f.now)); fail != nil {
		t.Fatalf("bei zurückgestellter Uhr: %v", fail)
	}
}

// Nach einem Neustart ist der Nonce-Speicher leer: eine davor signierte Anfrage wird abgewiesen, eine danach signierte gilt.
func TestRestartRejectsOlderSignatures(t *testing.T) {
	f := newFixture(t)
	f.v.Started = f.now.Add(-time.Minute)
	if _, fail := f.v.Verify(f.req(t, "GET", "/x", "", f.now.Add(-2*time.Minute))); kind(fail) != "neustart" {
		t.Fatalf("vor dem Start signiert: erwartet neustart, bekam %q", kind(fail))
	}
	if _, fail := f.v.Verify(f.req(t, "GET", "/x", "", f.now.Add(-30*time.Second))); fail != nil {
		t.Fatalf("nach dem Start signiert muss gehen: %v", fail)
	}
}

func (f *fixture) req(t *testing.T, method, uri, body string, at time.Time) *http.Request {
	t.Helper()
	r := httptest.NewRequest(method, uri, strings.NewReader(body))
	Sign(r, f.priv, testID, []byte(body), at)
	return r
}

func kind(f *Failure) string {
	if f == nil {
		return ""
	}
	return f.Kind
}

func TestVerifyOK(t *testing.T) {
	f := newFixture(t)
	id, fail := f.v.Verify(f.req(t, "POST", "/screensaver/v1/login", `{"a":1}`, f.now), "schoner-pc")
	if fail != nil || id == nil || id.UsedFP != f.id.FPCur {
		t.Fatalf("erwartet gültig, bekam %v", fail)
	}
}

func TestReplayRejected(t *testing.T) {
	f := newFixture(t)
	r1 := f.req(t, "POST", "/x", `{}`, f.now)
	if _, fail := f.v.Verify(r1); fail != nil {
		t.Fatal(fail)
	}
	// identische Anfrage (gleiche Kopfzeilen) noch einmal
	r2 := httptest.NewRequest("POST", "/x", strings.NewReader(`{}`))
	for _, h := range []string{HdrDevice, HdrFP, HdrTime, HdrNonce, HdrSig} {
		r2.Header.Set(h, r1.Header.Get(h))
	}
	if _, fail := f.v.Verify(r2); kind(fail) != "wiederholt" {
		t.Fatalf("Wiederholung muss abgewiesen werden, bekam %q", kind(fail))
	}
}

func TestTimeWindow(t *testing.T) {
	f := newFixture(t)
	for _, d := range []time.Duration{-MaxSkew - time.Second, MaxSkew + time.Second} {
		if _, fail := f.v.Verify(f.req(t, "GET", "/x", "", f.now.Add(d))); kind(fail) != "zeit" {
			t.Fatalf("Abweichung %v: erwartet zeit, bekam %q", d, kind(fail))
		}
	}
	if _, fail := f.v.Verify(f.req(t, "GET", "/x", "", f.now.Add(-MaxSkew+time.Second))); fail != nil {
		t.Fatalf("knapp im Fenster muss gehen: %v", fail)
	}
}

func TestPathAndBodyBound(t *testing.T) {
	f := newFixture(t)
	r := f.req(t, "POST", "/a?x=1", `{"v":1}`, f.now)
	// anderer Pfad mit denselben Kopfzeilen
	r2 := httptest.NewRequest("POST", "/b?x=1", strings.NewReader(`{"v":1}`))
	r3 := httptest.NewRequest("POST", "/a?x=1", strings.NewReader(`{"v":2}`))
	r4 := httptest.NewRequest("POST", "/a?x=2", strings.NewReader(`{"v":1}`))
	r5 := httptest.NewRequest("GET", "/a?x=1", strings.NewReader(`{"v":1}`))
	for i, x := range []*http.Request{r2, r3, r4, r5} {
		for _, h := range []string{HdrDevice, HdrFP, HdrTime, HdrNonce, HdrSig} {
			x.Header.Set(h, r.Header.Get(h))
		}
		if _, fail := f.v.Verify(x); kind(fail) != "unbekannt" {
			t.Fatalf("Fall %d: veränderte Anfrage muss abgewiesen werden, bekam %q", i, kind(fail))
		}
	}
	if _, fail := f.v.Verify(r); fail != nil {
		t.Fatalf("das Original muss gehen: %v", fail)
	}
}

func TestWrongKeyAndUnknown(t *testing.T) {
	f := newFixture(t)
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	r := httptest.NewRequest("GET", "/x", nil)
	Sign(r, other, testID, nil, f.now)
	if _, fail := f.v.Verify(r); kind(fail) != "unbekannt" {
		t.Fatalf("fremder Schlüssel: %q", kind(fail))
	}
	r = httptest.NewRequest("GET", "/x", nil)
	Sign(r, f.priv, "01890000-0000-7000-8000-0000000000ff", nil, f.now)
	if _, fail := f.v.Verify(r); kind(fail) != "unbekannt" {
		t.Fatalf("unbekannte Kennung: %q", kind(fail))
	}
	// gesperrt/abgelaufen/Art werden erst nach gültiger Signatur offen gemeldet; mit falscher Signatur bleibt es „unbekannt“
	f.id.Revoked = true
	r = httptest.NewRequest("GET", "/x", nil)
	Sign(r, other, testID, nil, f.now)
	if _, fail := f.v.Verify(r); kind(fail) != "unbekannt" {
		t.Fatalf("gesperrt darf ohne gültige Signatur nicht verraten werden: %q", kind(fail))
	}
}

func TestRevokedExpiredArt(t *testing.T) {
	f := newFixture(t)
	f.id.Revoked = true
	if _, fail := f.v.Verify(f.req(t, "GET", "/x", "", f.now)); kind(fail) != "gesperrt" {
		t.Fatalf("gesperrt: %q", kind(fail))
	}
	f.id.Revoked = false
	f.id.ExpiresAt = f.now.Add(-time.Second)
	if _, fail := f.v.Verify(f.req(t, "GET", "/x", "", f.now)); kind(fail) != "abgelaufen" {
		t.Fatalf("abgelaufen: %q", kind(fail))
	}
	f.id.ExpiresAt = f.now.Add(time.Hour)
	if _, fail := f.v.Verify(f.req(t, "GET", "/x", "", f.now), "terminal"); kind(fail) != "art" || fail.Status != http.StatusForbidden {
		t.Fatalf("Art: %v", fail)
	}
}

func TestPreviousKeyWindow(t *testing.T) {
	f := newFixture(t)
	oldPriv := f.priv
	newPub, newPriv, _ := ed25519.GenerateKey(rand.Reader)
	f.id.PubPrev, f.id.FPPrev = f.id.PubCur, f.id.FPCur
	f.id.PubCur, f.id.FPCur = newPub, Fingerprint(newPub)
	f.id.PrevValidUntil = f.now.Add(7 * 24 * time.Hour)
	// alter Schlüssel gilt noch
	if _, fail := f.v.Verify(f.req(t, "GET", "/x", "", f.now)); fail != nil {
		t.Fatalf("vorheriger Schlüssel im Fenster: %v", fail)
	}
	// neuer Schlüssel gilt
	f.priv = newPriv
	if _, fail := f.v.Verify(f.req(t, "GET", "/x", "", f.now)); fail != nil {
		t.Fatalf("neuer Schlüssel: %v", fail)
	}
	// nach dem Fenster ist der alte Schlüssel tot
	f.priv = oldPriv
	f.now = f.now.Add(8 * 24 * time.Hour)
	f.id.ExpiresAt = f.now.Add(time.Hour)
	if _, fail := f.v.Verify(f.req(t, "GET", "/x", "", f.now)); kind(fail) != "unbekannt" {
		t.Fatalf("alter Schlüssel nach dem Fenster: %q", kind(fail))
	}
}

func TestNonceStoreLimits(t *testing.T) {
	s := NewNonceStore()
	now := time.Now()
	for i := 0; i < nonceMaxPerDev; i++ {
		if s.Use("dev", NewNonce(), now.Add(time.Hour), now) != nonceNew {
			t.Fatal("erwartet neu")
		}
	}
	if s.Use("dev", NewNonce(), now.Add(time.Hour), now) != nonceFull {
		t.Fatal("Grenze je Gerät muss abweisen")
	}
	if s.Use("other", NewNonce(), now.Add(time.Hour), now) != nonceNew {
		t.Fatal("ein anderes Gerät darf nicht mitbetroffen sein")
	}
	// abgelaufene Einträge werden freigegeben
	if s.Use("dev", NewNonce(), now.Add(3*time.Hour), now.Add(2*time.Hour)) != nonceNew {
		t.Fatal("nach Ablauf muss wieder Platz sein")
	}
}

func TestBodyLimit(t *testing.T) {
	f := newFixture(t)
	body := strings.Repeat("a", MaxBody+10)
	if _, fail := f.v.Verify(f.req(t, "POST", "/x", body, f.now)); kind(fail) != "zu-gross" {
		t.Fatalf("zu großer Körper: %q", kind(fail))
	}
}

func TestProofOfPossession(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	p := ProofOfPossession(priv, "pair", testID)
	if !CheckProof(pub, "pair", testID, p) {
		t.Fatal("Beweis muss gelten")
	}
	if CheckProof(pub, "renew", testID, p) || CheckProof(pub, "pair", "01890000-0000-7000-8000-000000000002", p) {
		t.Fatal("Zweck und Gerät sind gebunden")
	}
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	if CheckProof(other, "pair", testID, p) {
		t.Fatal("falscher Schlüssel")
	}
}
