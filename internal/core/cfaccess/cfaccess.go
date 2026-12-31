// Package cfaccess prüft den signierten Nachweis, den Cloudflare Access jeder zugelassenen Anfrage mitgibt
// (Cf-Access-Jwt-Assertion). Im Zweifel gilt er nicht: falsche oder fehlende Angaben, abgelaufen, unbekannter Schlüssel und
// nicht erreichbare Schlüsseladresse ergeben immer einen Fehler.
package cfaccess

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Header: Kopfzeile mit dem Nachweis. Dass sie da ist, sagt nichts; erst Verify zählt.
const Header = "Cf-Access-Jwt-Assertion"

const (
	Leeway     = time.Minute      // Abweichung der Uhren
	freshFor   = time.Hour        // so lange gelten geladene Schlüssel ohne Nachsehen
	keepFor    = 75 * time.Minute // danach zählt ohne erfolgreiches Nachladen keiner mehr (15 Minuten Wiederholungen)
	retryAfter = 30 * time.Second // Bremse fürs Nachladen
	fetchWait  = 6 * time.Second
	maxToken   = 16 << 10
	maxKeys    = 256 << 10
)

var (
	ErrMissing = errors.New("kein Nachweis von Cloudflare")
	ErrInvalid = errors.New("der Nachweis von Cloudflare gilt nicht")
	ErrKeys    = errors.New("die Schlüssel von Cloudflare sind nicht abrufbar")
)

// Claims: was der Nachweis über die Person oder den Dienst-Token sagt.
type Claims struct {
	Email   string
	Service string // Client-ID des Dienst-Tokens (VerifyService), sonst leer
	Subject string
	Until   time.Time // Ende der Gültigkeit samt Uhr-Toleranz: So lange nimmt Verify den Nachweis an
}

// Verifier prüft Nachweise einer Organisation. Er ist für gleichzeitige Nutzung gedacht.
type Verifier struct {
	Team   string // <team>.cloudflareaccess.com
	Client *http.Client
	Now    func() time.Time

	mu      sync.Mutex
	keys    map[string]*rsa.PublicKey
	at      time.Time // zuletzt geladen
	tried   time.Time // zuletzt versucht
	loading chan struct{}
}

func New(team string) *Verifier {
	return &Verifier{Team: team, Now: time.Now, Client: &http.Client{Timeout: fetchWait,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (v *Verifier) issuer() string { return "https://" + v.Team + ".cloudflareaccess.com" }

type claims struct {
	jwt.RegisteredClaims
	Email string `json:"email"`
	Type  string `json:"type"`
	Name  string `json:"common_name"` // Client-ID eines Dienst-Tokens
}

// Verify prüft Signatur (nur RS256), Aussteller, Empfänger (genau die Anwendung aud), Gültigkeit und dass eine Person
// angemeldet ist. Dienst-Token zählen hier nicht.
func (v *Verifier) Verify(ctx context.Context, token, aud string) (Claims, error) {
	c, err := v.check(ctx, token, aud)
	if err != nil {
		return Claims{}, err
	}
	if c.Subject == "" || strings.TrimSpace(c.Email) == "" {
		return Claims{}, fmt.Errorf("%w: keine angemeldete Person", ErrInvalid)
	}
	return Claims{Email: strings.ToLower(strings.TrimSpace(c.Email)), Subject: c.Subject, Until: c.ExpiresAt.Add(Leeway)}, nil
}

// VerifyService wie Verify, aber nur für Dienst-Token: Der Nachweis nennt die Client-ID und keine Person.
func (v *Verifier) VerifyService(ctx context.Context, token, aud string) (Claims, error) {
	c, err := v.check(ctx, token, aud)
	if err != nil {
		return Claims{}, err
	}
	if c.Name == "" || c.Subject != "" || c.Email != "" {
		return Claims{}, fmt.Errorf("%w: kein Dienst-Token", ErrInvalid)
	}
	return Claims{Service: c.Name, Until: c.ExpiresAt.Add(Leeway)}, nil
}

func (v *Verifier) check(ctx context.Context, token, aud string) (c claims, err error) {
	if token == "" {
		return c, ErrMissing
	}
	if v.Team == "" || aud == "" || len(token) > maxToken {
		return c, ErrInvalid
	}
	var keyErr error
	_, err = jwt.ParseWithClaims(token, &c, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		if kid == "" {
			return nil, ErrInvalid
		}
		var k *rsa.PublicKey
		k, keyErr = v.key(ctx, kid)
		return k, keyErr
	}, jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(v.issuer()), jwt.WithAudience(aud), jwt.WithLeeway(Leeway),
		jwt.WithExpirationRequired(), jwt.WithTimeFunc(v.Now))
	switch {
	case errors.Is(keyErr, ErrKeys):
		return c, ErrKeys
	case err != nil:
		return c, fmt.Errorf("%w: %v", ErrInvalid, err)
	case c.Type != "app":
		return c, fmt.Errorf("%w: andere Art", ErrInvalid)
	}
	return c, nil
}

// key liefert den Schlüssel zur Kennung. Ein unbekannter lädt nach (Schlüsselwechsel), höchstens alle 30 Sekunden. Nach einer
// Stunde wird im Hintergrund nachgesehen; gelingt das eine weitere Viertelstunde lang nicht, gilt auch ein bekannter nicht mehr.
func (v *Verifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	age := v.Now().Sub(v.at)
	k := v.keys[kid]
	usable := !v.at.IsZero() && age < keepFor && age > -Leeway
	if k != nil && usable {
		if age >= freshFor {
			v.startLocked()
		}
		v.mu.Unlock()
		return k, nil
	}
	wait := v.startLocked()
	v.mu.Unlock()
	if wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ErrKeys
		}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if age = v.Now().Sub(v.at); v.at.IsZero() || age >= keepFor || age <= -Leeway {
		return nil, ErrKeys
	}
	if k = v.keys[kid]; k == nil {
		return nil, ErrInvalid
	}
	return k, nil
}

// startLocked (unter mu) stößt das Laden an und liefert, worauf zu warten ist (nil = gerade gebremst).
func (v *Verifier) startLocked() chan struct{} {
	if v.loading != nil {
		return v.loading
	}
	now := v.Now()
	if d := now.Sub(v.tried); !v.tried.IsZero() && d >= 0 && d < retryAfter {
		return nil
	}
	v.tried = now
	done := make(chan struct{})
	v.loading = done
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fetchWait)
		keys, err := v.fetch(ctx)
		cancel()
		v.mu.Lock()
		if err == nil {
			v.keys, v.at = keys, v.Now()
		}
		v.loading = nil
		v.mu.Unlock()
		close(done)
	}()
	return done
}

func (v *Verifier) fetch(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.issuer()+"/cdn-cgi/access/certs", nil)
	if err != nil {
		return nil, err
	}
	resp, err := v.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxKeys))
	if err != nil {
		return nil, err
	}
	return parseKeys(raw)
}

// parseKeys nimmt nur RSA-Schlüssel für Signaturen ab 2048 Bit; ohne einen brauchbaren ist die Antwort ein Fehler.
func parseKeys(raw []byte) (map[string]*rsa.PublicKey, error) {
	var set struct {
		Keys []struct{ Kid, Kty, Alg, Use, N, E string } `json:"keys"`
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		return nil, err
	}
	out := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		if k.Kid == "" || k.Kty != "RSA" || (k.Alg != "" && k.Alg != "RS256") || (k.Use != "" && k.Use != "sig") {
			continue
		}
		n, err1 := base64.RawURLEncoding.DecodeString(strings.TrimRight(k.N, "="))
		e, err2 := base64.RawURLEncoding.DecodeString(strings.TrimRight(k.E, "="))
		if err1 != nil || err2 != nil || len(e) == 0 || len(e) > 4 {
			continue
		}
		pub := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
		if pub.N.BitLen() < 2048 || pub.E < 3 || pub.E%2 == 0 {
			continue
		}
		out[k.Kid] = pub
	}
	if len(out) == 0 {
		return nil, errors.New("keine brauchbaren Schlüssel")
	}
	return out, nil
}
