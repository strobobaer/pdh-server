package cfaccess

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type fake struct {
	mu    sync.Mutex
	keys  map[string]*rsa.PrivateKey
	down  bool
	calls atomic.Int32
}

func (f *fake) RoundTrip(r *http.Request) (*http.Response, error) {
	f.calls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, errors.New("weg")
	}
	if r.URL.String() != "https://firma.cloudflareaccess.com/cdn-cgi/access/certs" {
		return nil, errors.New("falsche Adresse " + r.URL.String())
	}
	var list []map[string]string
	for kid, k := range f.keys {
		list = append(list, map[string]string{"kid": kid, "kty": "RSA", "alg": "RS256", "use": "sig",
			"n": base64.RawURLEncoding.EncodeToString(k.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(k.E)).Bytes())})
	}
	b, _ := json.Marshal(map[string]any{"keys": list})
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(b))), Request: r}, nil
}

func newKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func setup(t *testing.T) (*Verifier, *fake, *rsa.PrivateKey, *time.Time) {
	k := newKey(t)
	f := &fake{keys: map[string]*rsa.PrivateKey{"k1": k}}
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	v := New("firma")
	v.Client = &http.Client{Transport: f}
	var mu sync.Mutex
	v.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	return v, f, k, &now
}

func good(now time.Time) jwt.MapClaims {
	return jwt.MapClaims{"iss": "https://firma.cloudflareaccess.com", "aud": []string{"aud1"}, "email": "Person@Firma.example", "type": "app", "sub": "s1",
		"iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(time.Hour).Unix()}
}

func sign(t *testing.T, k *rsa.PrivateKey, kid string, c jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, c)
	tok.Header["kid"] = kid
	s, err := tok.SignedString(k)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestVerify(t *testing.T) {
	v, _, k, now := setup(t)
	ctx := context.Background()
	c, err := v.Verify(ctx, sign(t, k, "k1", good(*now)), "aud1")
	if err != nil || c.Email != "person@firma.example" || c.Subject != "s1" {
		t.Fatalf("gültiger Nachweis: %+v %v", c, err)
	}
	with := func(key string, val any) jwt.MapClaims {
		m := good(*now)
		if val == nil {
			delete(m, key)
		} else {
			m[key] = val
		}
		return m
	}
	bad := map[string]string{
		"andere Anwendung":       sign(t, k, "k1", with("aud", []string{"aud2"})),
		"ohne Empfänger":         sign(t, k, "k1", with("aud", nil)),
		"andere Organisation":    sign(t, k, "k1", with("iss", "https://fremd.cloudflareaccess.com")),
		"abgelaufen":             sign(t, k, "k1", with("exp", now.Add(-2*time.Minute).Unix())),
		"ohne Ablauf":            sign(t, k, "k1", with("exp", nil)),
		"noch nicht gültig":      sign(t, k, "k1", with("nbf", now.Add(5*time.Minute).Unix())),
		"Sitzung statt Freigabe": sign(t, k, "k1", with("type", "org")),
		"Dienst-Token":           sign(t, k, "k1", with("sub", "")),
		"ohne Person":            sign(t, k, "k1", with("email", nil)),
		"fremder Schlüssel":      sign(t, newKey(t), "k1", good(*now)),
		"unbekannte Kennung":     sign(t, k, "k9", good(*now)),
		"ohne Kennung":           sign(t, k, "", good(*now)),
		"Unsinn":                 "a.b.c",
		"zu lang":                strings.Repeat("x", maxToken+1),
	}
	hs := jwt.NewWithClaims(jwt.SigningMethodHS256, good(*now))
	hs.Header["kid"] = "k1"
	bad["HS256"], _ = hs.SignedString(k.N.Bytes())
	none := jwt.NewWithClaims(jwt.SigningMethodNone, good(*now))
	none.Header["kid"] = "k1"
	bad["ohne Signatur"], _ = none.SignedString(jwt.UnsafeAllowNoneSignatureType)
	rs5 := jwt.NewWithClaims(jwt.SigningMethodRS512, good(*now))
	rs5.Header["kid"] = "k1"
	bad["RS512"], _ = rs5.SignedString(k)
	for name, tok := range bad {
		if _, err := v.Verify(ctx, tok, "aud1"); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := v.Verify(ctx, "", "aud1"); !errors.Is(err, ErrMissing) {
		t.Errorf("fehlend: %v", err)
	}
	if _, err := v.Verify(ctx, sign(t, k, "k1", good(*now)), ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("ohne eigene Kennung: %v", err)
	}
	// kleine Abweichung der Uhren ist erlaubt
	if _, err := v.Verify(ctx, sign(t, k, "k1", with("nbf", now.Add(30*time.Second).Unix())), "aud1"); err != nil {
		t.Errorf("Uhr geht 30 s nach: %v", err)
	}
}

func TestKeyRotation(t *testing.T) {
	v, f, k, now := setup(t)
	ctx := context.Background()
	if _, err := v.Verify(ctx, sign(t, k, "k1", good(*now)), "aud1"); err != nil {
		t.Fatal(err)
	}
	k2 := newKey(t)
	f.mu.Lock()
	f.keys["k2"] = k2
	f.mu.Unlock()
	if _, err := v.Verify(ctx, sign(t, k2, "k2", good(*now)), "aud1"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("innerhalb der Bremse: %v", err)
	}
	*now = now.Add(retryAfter)
	if _, err := v.Verify(ctx, sign(t, k2, "k2", good(*now)), "aud1"); err != nil {
		t.Fatalf("neuer Schlüssel: %v", err)
	}
	if _, err := v.Verify(ctx, sign(t, k, "k1", good(*now)), "aud1"); err != nil {
		t.Fatalf("alter Schlüssel gilt noch: %v", err)
	}
	f.mu.Lock()
	delete(f.keys, "k1")
	f.mu.Unlock()
	*now = now.Add(freshFor)
	_, _ = v.Verify(ctx, sign(t, k2, "k2", good(*now)), "aud1") // stößt das Nachsehen an
	for i := 0; ; i++ {
		*now = now.Add(retryAfter)
		if _, err := v.Verify(ctx, sign(t, k, "k1", good(*now)), "aud1"); errors.Is(err, ErrInvalid) {
			break
		} else if i > 50 {
			t.Fatalf("zurückgezogener Schlüssel gilt weiter: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	n := f.calls.Load()
	for range 20 {
		_, _ = v.Verify(ctx, sign(t, k, "k7", good(*now)), "aud1")
	}
	if d := f.calls.Load() - n; d > 1 {
		t.Errorf("unbekannte Kennungen: %d Abrufe", d)
	}
}

func TestKeysUnreachable(t *testing.T) {
	v, f, k, now := setup(t)
	ctx := context.Background()
	f.down = true
	if _, err := v.Verify(ctx, sign(t, k, "k1", good(*now)), "aud1"); !errors.Is(err, ErrKeys) {
		t.Fatalf("ohne Schlüssel: %v", err)
	}
	f.mu.Lock()
	f.down = false
	f.mu.Unlock()
	*now = now.Add(retryAfter)
	if _, err := v.Verify(ctx, sign(t, k, "k1", good(*now)), "aud1"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.down = true
	f.mu.Unlock()
	*now = now.Add(keepFor - time.Minute)
	if _, err := v.Verify(ctx, sign(t, k, "k1", good(*now)), "aud1"); err != nil {
		t.Fatalf("bekannter Schlüssel während eines Ausfalls: %v", err)
	}
	*now = now.Add(2 * time.Minute)
	if _, err := v.Verify(ctx, sign(t, k, "k1", good(*now)), "aud1"); !errors.Is(err, ErrKeys) {
		t.Fatalf("nach einer Viertelstunde Ausfall: %v", err)
	}
}

func TestParseKeys(t *testing.T) {
	small, _ := rsa.GenerateKey(rand.Reader, 1024)
	n := ""
	if small != nil {
		n = base64.RawURLEncoding.EncodeToString(small.N.Bytes())
	}
	for _, raw := range []string{``, `{}`, `{"keys":[]}`, `{"keys":[{"kid":"a","kty":"EC"}]}`, `{"keys":[{"kid":"a","kty":"RSA","n":"` + n + `","e":"AQAB"}]}`,
		`{"keys":[{"kid":"","kty":"RSA","n":"AAAA","e":"AQAB"}]}`} {
		if _, err := parseKeys([]byte(raw)); err == nil {
			t.Errorf("angenommen: %.60s", raw)
		}
	}
}
