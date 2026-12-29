package web

// Zwei-Faktor-Anmeldung (Entwurf 2026-12-28): wer in einer Anfrage mit zweitem Faktor handelt.
//
// Ist der Schalter an, wirken ohne zweiten Faktor nur die Rechte in der eigenen Stammabteilung. Dafür bekommt die
// handelnde Person eine markierte Rolle (rbac.Limit); alle Rechteprüfungen laufen über rbac.Scope und sind damit
// beschränkt. Wer mit zweitem Faktor handelt, merkt sich die Anfrage in einem Merker im Kontext:
//
//   - TwoFactorMiddleware liest Cookie und Bearer (Claim mfa, bei Terminal-Geräten terminal_devices.mfa),
//   - Karte und Kennwort ohne Code (checkCardAt, checkPasswordAt) und die Wege, die eine Person ohne eigene
//     Anmeldung wählen (Terminal, Leitstand, Messenger), merken sie beschränkt vor,
//   - App-Geräte und KI-Zugang nach ihrer Spalte mfa.
//
// Widersprechen sich zwei Angaben, gilt „beschränkt“. Hintergrundläufe (ohne Merker) bleiben unbeschränkt.

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
)

const (
	twoFactorSetting = "security.two_factor" // "off" (Werk) oder "on"
	claimMFA         = "mfa"
)

type twoFactorSwitch struct {
	sync.Mutex
	on  bool
	at  time.Time
	set bool
}

// twoFactorOn: ist die Regel eingeschaltet? Fünf Sekunden zwischengespeichert; ein Lesefehler behält den letzten
// Stand (beim ersten Mal: an – im Zweifel streng).
func (h *Handler) twoFactorOn(ctx context.Context) bool {
	if h.db == nil {
		return false
	}
	s := &h.tfa
	s.Lock()
	defer s.Unlock()
	if s.set && time.Since(s.at) < 5*time.Second {
		return s.on
	}
	var v string
	err := h.db.QueryRow(context.WithoutCancel(ctx), `SELECT COALESCE((SELECT value FROM app_settings WHERE key = $1), 'off')`, twoFactorSetting).Scan(&v)
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("zwei-faktor: schalter nicht lesbar")
		if !s.set {
			return true
		}
		return s.on
	}
	s.on, s.at, s.set = v == "on", time.Now(), true
	return s.on
}

func (h *Handler) twoFactorForget() {
	h.tfa.Lock()
	h.tfa.set = false
	h.tfa.Unlock()
}

// tfaReq: Merker einer Anfrage. limited: handelt ohne zweiten Faktor; full: mit.
type tfaReq struct {
	sync.Mutex
	limited, full map[string]bool
	home          map[string]string
}

type tfaKey struct{}

func withTFA(ctx context.Context) (context.Context, *tfaReq) {
	if m, ok := ctx.Value(tfaKey{}).(*tfaReq); ok {
		return ctx, m
	}
	m := &tfaReq{limited: map[string]bool{}, full: map[string]bool{}, home: map[string]string{}}
	return context.WithValue(ctx, tfaKey{}, m), m
}

func tfaOf(ctx context.Context) *tfaReq {
	m, _ := ctx.Value(tfaKey{}).(*tfaReq)
	return m
}

// tfaLimit: diese Person handelt in der Anfrage ohne zweiten Faktor.
func tfaLimit(ctx context.Context, uid string) {
	if m := tfaOf(ctx); m != nil && uid != "" {
		m.Lock()
		m.limited[uid] = true
		m.Unlock()
	}
}

// tfaFull: der zweite Faktor der Person ist in dieser Anfrage nachgewiesen (Code geprüft, SSO, Gerät mit mfa).
func tfaFull(ctx context.Context, uid string) {
	if m := tfaOf(ctx); m != nil && uid != "" {
		m.Lock()
		m.full[uid] = true
		delete(m.limited, uid)
		m.Unlock()
	}
}

// tfaIsFull: handelt die Person in dieser Anfrage mit zweitem Faktor (für neue Kopplungen und den Schalter)?
func tfaIsFull(ctx context.Context, uid string) bool {
	m := tfaOf(ctx)
	if m == nil {
		return false
	}
	m.Lock()
	defer m.Unlock()
	return m.full[uid] && !m.limited[uid]
}

func (h *Handler) tfaHome(ctx context.Context, m *tfaReq, uid string) string {
	m.Lock()
	home, ok := m.home[uid]
	m.Unlock()
	if ok {
		return home
	}
	if h.db != nil && bareUUIDRe.MatchString(uid) {
		// stillgelegte oder unlesbare Stammabteilung: keine (streng)
		_ = h.db.QueryRow(ctx, `SELECT d.id::text FROM users u JOIN departments d ON d.id = u.department_id AND d.active
			WHERE u.id = $1::uuid`, uid).Scan(&home)
	}
	m.Lock()
	m.home[uid] = home
	m.Unlock()
	return home
}

// limitRole: die Rolle der handelnden Person uid – markiert, wenn sie in dieser Anfrage beschränkt ist. Für jede
// Stelle, die die Rolle selbst aus Token oder Datenbank nimmt.
// Am Team-Gerät trägt sie außerdem die übrigen Gewählten (app_crew.go).
func (h *Handler) limitRole(ctx context.Context, uid, role string) string {
	return crewRole(ctx, uid, h.tfaRole(ctx, uid, role))
}

func (h *Handler) tfaRole(ctx context.Context, uid, role string) string {
	m := tfaOf(ctx)
	if m == nil || role == "" || rbac.IsLimited(role) {
		return role
	}
	m.Lock()
	limited := m.limited[uid]
	m.Unlock()
	if !limited || !h.twoFactorOn(ctx) {
		return role
	}
	return rbac.Limit(role, h.tfaHome(ctx, m, uid))
}

// limitUser: wie limitRole für ein Benutzerobjekt (Kopie, das Original bleibt).
func (h *Handler) limitUser(ctx context.Context, u *users.User) *users.User {
	if u == nil {
		return nil
	}
	role := h.limitRole(ctx, u.ID, string(u.Role))
	if role == string(u.Role) {
		return u
	}
	c := *u
	c.Role = users.Role(role)
	return &c
}

// messengerRole: ein Messenger handelt nie mit zweitem Faktor. Ab hier mit dem gelieferten Kontext weiterarbeiten: Auch
// Funktionen, die nur die Benutzer-ID bekommen (scopeForUserID, roleOf), sind dann beschränkt.
func (h *Handler) messengerRole(ctx context.Context, uid, role string) (context.Context, string) {
	ctx, _ = withTFA(ctx)
	tfaLimit(ctx, uid)
	return ctx, h.limitRole(ctx, uid, role)
}

// jwtClaims: Claims eines gültigen, nicht zweckgebundenen Anmelde-Tokens (nil sonst).
func (h *Handler) jwtClaims(raw string) jwt.MapClaims {
	// parseSessionToken weist zweckgebundene Token ab (z. B. den Ausweis des Bildschirmschoners).
	if raw == "" || h.jwtSecret == "" || h.parseSessionToken(raw).problem != "" {
		return nil
	}
	token, err := jwt.Parse(raw, func(t *jwt.Token) (interface{}, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, jwt.ErrSignatureInvalid
		}
		return []byte(h.jwtSecret), nil
	})
	if err != nil || !token.Valid {
		return nil
	}
	claims, _ := token.Claims.(jwt.MapClaims)
	return claims
}

// tfaFromToken: die Person des Tokens in den Merker – mit zweitem Faktor nur laut Claim, bei Geräte-Token allein
// laut Gerät (ein zurückgesetzter zweiter Faktor wirkt so sofort).
func (h *Handler) tfaFromToken(ctx context.Context, raw string) {
	claims := h.jwtClaims(raw)
	sub, _ := claims["sub"].(string)
	if sub == "" {
		tfaLimit(ctx, h.boardTokenSub(raw)) // Fertigmelde-Token (Karte oder Auswahl): auch Wege, die die Person selbst laden
		return
	}
	full, _ := claims[claimMFA].(bool)
	if dev, _ := claims["device"].(string); dev != "" {
		full = false
		if h.db != nil && bareUUIDRe.MatchString(dev) {
			_ = h.db.QueryRow(ctx, `SELECT mfa FROM terminal_devices WHERE id = $1::uuid AND user_id::text = $2`, dev, sub).Scan(&full)
		}
	}
	if !full {
		tfaLimit(ctx, sub)
		return
	}
	m := tfaOf(ctx)
	m.Lock()
	if !m.limited[sub] {
		m.full[sub] = true
	}
	m.Unlock()
}

// boardTokenSub: Person eines gültigen Fertigmelde-Tokens (scope board-complete), unabhängig vom Pfad; "" sonst.
func (h *Handler) boardTokenSub(raw string) string {
	if raw == "" || h.jwtSecret == "" {
		return ""
	}
	token, err := jwt.Parse(raw, func(t *jwt.Token) (interface{}, error) {
		if t.Method != jwt.SigningMethodHS256 {
			return nil, jwt.ErrSignatureInvalid
		}
		return []byte(h.jwtSecret), nil
	})
	if err != nil || !token.Valid {
		return ""
	}
	claims, _ := token.Claims.(jwt.MapClaims)
	if claims["scope"] != boardCompleteScope {
		return ""
	}
	sub, _ := claims["sub"].(string)
	return sub
}

// TwoFactorMiddleware legt den Merker an (vor allen Toren, die Personen laden).
func (h *Handler) TwoFactorMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, _ := withTFA(r.Context())
		if hd := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(hd, "Bearer ") {
			h.tfaFromToken(ctx, strings.TrimSpace(strings.TrimPrefix(hd, "Bearer ")))
		}
		if c, err := r.Cookie(sessionCookieName); err == nil {
			h.tfaFromToken(ctx, strings.TrimSpace(c.Value))
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
