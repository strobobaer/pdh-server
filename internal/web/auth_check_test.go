package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"

	"pdh/internal/core/users"
)

var (
	authHashMu sync.Mutex
	authHashes = map[string]string{}
)

// authTestHash: Hash mit den kleinsten Kosten (schnell), nur für Tests.
func authTestHash(pw string) string {
	authHashMu.Lock()
	defer authHashMu.Unlock()
	if h, ok := authHashes[pw]; ok {
		return h
	}
	b, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.MinCost)
	if err != nil {
		panic(err)
	}
	authHashes[pw] = string(b)
	return string(b)
}

// countingThrottle zählt die Aufrufe, die schreiben. FailBoth zählt in beiden Zählern mit (ohne
// Konto nur am Absender) und zusätzlich in failBoth.
type countingThrottle struct {
	throttleStore
	mu                      sync.Mutex
	failAccount, failSender int
	failBoth                int
	resets                  int
}

func (c *countingThrottle) FailBoth(ctx context.Context, akey string, skeys []string, now time.Time) (throttleState, throttleState, error) {
	c.mu.Lock()
	c.failBoth++
	if akey != "" {
		c.failAccount++
	}
	c.failSender++
	c.mu.Unlock()
	return c.throttleStore.FailBoth(ctx, akey, skeys, now)
}

func (c *countingThrottle) FailAccount(ctx context.Context, key string, now time.Time) (throttleState, error) {
	c.mu.Lock()
	c.failAccount++
	c.mu.Unlock()
	return c.throttleStore.FailAccount(ctx, key, now)
}

func (c *countingThrottle) FailSender(ctx context.Context, key string, now time.Time) (throttleState, error) {
	c.mu.Lock()
	c.failSender++
	c.mu.Unlock()
	return c.throttleStore.FailSender(ctx, key, now)
}

func (c *countingThrottle) Reset(ctx context.Context, key string) error {
	c.mu.Lock()
	c.resets++
	c.mu.Unlock()
	return c.throttleStore.Reset(ctx, key)
}

type failingThrottle struct{}

var errThrottleDown = errors.New("speicher nicht erreichbar")

func (failingThrottle) Blocked(context.Context, string, time.Time) (time.Time, error) {
	return time.Time{}, errThrottleDown
}
func (failingThrottle) FailAccount(context.Context, string, time.Time) (throttleState, error) {
	return throttleState{}, errThrottleDown
}
func (failingThrottle) FailSender(context.Context, string, time.Time) (throttleState, error) {
	return throttleState{}, errThrottleDown
}
func (failingThrottle) FailBoth(context.Context, string, []string, time.Time) (throttleState, throttleState, error) {
	return throttleState{}, throttleState{}, errThrottleDown
}
func (failingThrottle) Reset(context.Context, string) error { return errThrottleDown }

// authTestHandler: Handler ohne Datenbank mit Speicher-Bremse, stellbarer Uhr und zwei Konten.
func authTestHandler(t *testing.T) (*Handler, *countingThrottle, *time.Time) {
	t.Helper()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	ct := &countingThrottle{throttleStore: &memThrottle{}}
	h := &Handler{}
	h.users = users.NewService(nil, "test-geheim", 24)
	h.throttleFn = func() throttleStore { return ct }
	h.authNowFn = func() time.Time { return now }
	person := &users.User{ID: "u-max", Username: "zz-brems", Email: "zz-brems@x", FirstName: "Max", LastName: "Muster", Active: true,
		PasswordHash: authTestHash("richtig")}
	h.userLookupFn = func(_ context.Context, id string) (*users.User, error) {
		switch strings.ToLower(strings.TrimSpace(id)) {
		case "zz-brems", "zz-brems@x":
			return person, nil
		}
		return nil, errors.New("unbekannt")
	}
	return h, ct, &now
}

func outsideReq(ip string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/login", nil)
	r.RemoteAddr = "127.0.0.1:5000"
	r.Header.Set("X-Forwarded-For", ip)
	return r
}

func insideReq(addr string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/login", nil)
	r.RemoteAddr = addr + ":5000"
	return r
}

func parseClaims(t *testing.T, secret, tok string) jwt.MapClaims {
	t.Helper()
	parsed, err := jwt.Parse(tok, func(*jwt.Token) (interface{}, error) { return []byte(secret), nil })
	if err != nil || !parsed.Valid {
		t.Fatalf("Token nicht lesbar: %v", err)
	}
	return parsed.Claims.(jwt.MapClaims)
}

func TestIssueSessionClaims(t *testing.T) {
	h := &Handler{users: users.NewService(nil, "test-geheim", 24)}
	person := &users.User{ID: "u1", Role: users.RoleTechnician}
	sys := &users.User{ID: "s1", Role: users.RoleTechnician, IsSystemUser: true}
	inside := h.requestOrigin(insideReq("10.10.20.5"))
	outside := h.requestOrigin(outsideReq("203.0.113.7"))
	if inside.Zone() != "innen" || outside.Zone() != "aussen" {
		t.Fatalf("Zonen: %q %q", inside.Zone(), outside.Zone())
	}
	ttlOf := func(c jwt.MapClaims) time.Duration {
		exp, _ := c["exp"].(float64)
		return time.Until(time.Unix(int64(exp), 0))
	}
	near := func(got, want time.Duration) bool { return got > want-time.Minute && got <= want+time.Minute }

	tok, err := h.issueSession(person, "pwd", inside)
	if err != nil {
		t.Fatal(err)
	}
	c := parseClaims(t, "test-geheim", tok)
	if c["amr"] != "pwd" || c["loc"] != "innen" || !near(ttlOf(c), 24*time.Hour) {
		t.Errorf("Person innen: %v (Laufzeit %v)", c, ttlOf(c))
	}
	tok, _ = h.issueSession(person, "pwd", outside)
	if c = parseClaims(t, "test-geheim", tok); c["loc"] != "aussen" || !near(ttlOf(c), 24*time.Hour) {
		t.Errorf("Person außen: %v", c)
	}
	tok, _ = h.issueSession(sys, "pwd", outside)
	if c = parseClaims(t, "test-geheim", tok); c["loc"] != "aussen" || !near(ttlOf(c), 24*time.Hour) {
		t.Errorf("Systembenutzer von außen darf nicht 10 Jahre gelten: %v (Laufzeit %v)", c, ttlOf(c))
	}
	tok, _ = h.issueSession(sys, "pwd", inside)
	if c = parseClaims(t, "test-geheim", tok); c["loc"] != "innen" || !near(ttlOf(c), 10*365*24*time.Hour) {
		t.Errorf("Systembenutzer innen: %v (Laufzeit %v)", c, ttlOf(c))
	}
	// Loopback ohne Kopfzeilen (Zone „server“) zählt wie innen
	tok, _ = h.issueSession(sys, "pwd", h.requestOrigin(insideReq("127.0.0.1")))
	if c = parseClaims(t, "test-geheim", tok); c["loc"] != "server" || !near(ttlOf(c), 10*365*24*time.Hour) {
		t.Errorf("Systembenutzer am Server: %v", c)
	}
}

// Fünf Fehlversuche von außen: die fünfte Antwort bleibt „ungültig“, ab dem sechsten Versuch ist das
// Konto von außen gesperrt – auch mit dem richtigen Passwort. Von innen bleibt es frei. E-Mail und
// Benutzername (auch in Großschrift) zählen in denselben Zähler.
func TestCheckPasswordBrakeMemory(t *testing.T) {
	h, _, _ := authTestHandler(t)
	ids := []string{"zz-brems", "ZZ-Brems@X", "zz-brems@x", " zz-BREMS ", "zz-brems"}
	var out authOutcome
	for i, id := range ids {
		out = h.checkPassword(outsideReq("203.0.113.7"), id, "falsch", "passwort")
		if out.OK || out.Msg != msgAuthBad || out.Blocked() {
			t.Fatalf("Versuch %d: %+v", i+1, out)
		}
	}
	out = h.checkPassword(outsideReq("203.0.113.7"), "zz-brems", "richtig", "passwort")
	if out.OK || !out.Blocked() || out.Wait <= 0 || !strings.HasPrefix(out.Msg, "Zu viele Fehlversuche") {
		t.Fatalf("6. Versuch mit richtigem Passwort: %+v", out)
	}
	if out.Msg != "Zu viele Fehlversuche. Bitte in einer Minute erneut versuchen." {
		t.Errorf("Text: %q", out.Msg)
	}
	// anderer Absender, gleiches Konto, außen: gleiche Sperre (Zähler gehört dem Konto)
	if o := h.checkPassword(outsideReq("203.0.113.9"), "zz-brems", "richtig", "passwort"); o.OK || !o.Blocked() {
		t.Errorf("anderer Absender außen: %+v", o)
	}
	// von innen frei
	if o := h.checkPassword(insideReq("10.10.20.5"), "zz-brems", "richtig", "passwort"); !o.OK || o.User == nil || o.User.ID != "u-max" {
		t.Errorf("innen: %+v", o)
	}
	// unbekanntes Konto: gleicher Ablauf, gleicher Text
	var unk authOutcome
	for i := 0; i < 5; i++ {
		unk = h.checkPassword(outsideReq("203.0.113.20"), "zz-gibtsnicht", "falsch", "passwort")
		if unk.Msg != msgAuthBad {
			t.Fatalf("unbekannt Versuch %d: %+v", i+1, unk)
		}
	}
	unk = h.checkPassword(outsideReq("203.0.113.20"), "zz-gibtsnicht", "falsch", "passwort")
	if !unk.Blocked() || unk.Msg != out.Msg {
		t.Errorf("unbekanntes Konto muss genauso gebremst werden: %q gegen %q", unk.Msg, out.Msg)
	}
}

// Absender: 20 Fehlversuche über verschiedene Konten sperren den Absender 15 Minuten; weitere
// Versuche in dieser Zeit zählen nicht und verlängern oder lösen die Sperre nicht. Ein zweiter
// Absender bleibt frei.
func TestCheckPasswordSenderLimit(t *testing.T) {
	h, _, _ := authTestHandler(t)
	for i := 0; i < 20; i++ {
		out := h.checkPassword(outsideReq("203.0.113.7"), "zz-gibtsnicht-"+string(rune('a'+i)), "falsch", "passwort")
		if out.Blocked() {
			t.Fatalf("Versuch %d schon gebremst", i+1)
		}
	}
	if out := h.checkPassword(outsideReq("203.0.113.7"), "zz-brems", "richtig", "passwort"); out.OK || !out.Blocked() {
		t.Fatalf("21. Versuch mit gültigem Konto muss abgelehnt werden: %+v", out)
	}
	if out := h.checkPassword(outsideReq("203.0.113.8"), "zz-brems", "richtig", "passwort"); !out.OK {
		t.Fatalf("anderer Absender bleibt frei: %+v", out)
	}
}

// Wer gesperrt ist, zählt keinen weiteren Fehlversuch und vergleicht nichts. Sonst begänne nach dem
// Ende des Zählfensters (10 Minuten) ein neues Fenster und gäbe den Absender vor Ablauf der 15
// Minuten Sperre wieder frei.
func TestCheckPasswordBlockedDoesNotCount(t *testing.T) {
	h, ct, now := authTestHandler(t)
	start := *now
	for i := 0; i < 20; i++ {
		h.checkPassword(outsideReq("203.0.113.7"), "zz-gibtsnicht-"+string(rune('a'+i)), "falsch", "passwort")
	}
	if ct.failSender != 20 {
		t.Fatalf("Vorbereitung: %d Absender-Zählungen", ct.failSender)
	}
	// alle zwei Minuten ein Versuch (falsch und richtig im Wechsel) bis 14 Minuten nach Beginn
	for m := 2; m <= 14; m += 2 {
		*now = start.Add(time.Duration(m) * time.Minute)
		pw := "falsch"
		if m%4 == 0 {
			pw = "richtig"
		}
		out := h.checkPassword(outsideReq("203.0.113.7"), "zz-brems", pw, "passwort")
		if out.OK || !out.Blocked() {
			t.Fatalf("nach %d Minuten muss der Absender gesperrt sein: %+v", m, out)
		}
		if want := 15*time.Minute - time.Duration(m)*time.Minute; out.Wait > want+time.Second || out.Wait < want-time.Second {
			t.Errorf("nach %d Minuten: Restzeit %v, erwartet etwa %v (die Sperre darf sich nicht verschieben)", m, out.Wait, want)
		}
	}
	if ct.failSender != 20 || ct.failAccount != 20 {
		t.Errorf("gesperrte Versuche haben gezählt: Absender %d, Konto %d", ct.failSender, ct.failAccount)
	}
	// nach 15 Minuten wieder frei
	*now = start.Add(16 * time.Minute)
	if out := h.checkPassword(outsideReq("203.0.113.7"), "zz-brems", "richtig", "passwort"); !out.OK {
		t.Fatalf("nach Ablauf der Sperre: %+v", out)
	}
}

// Ist das Konto gesperrt, zählt kein weiterer Versuch (weder Konto noch Absender).
func TestCheckPasswordBlockedAccountDoesNotCount(t *testing.T) {
	h, ct, _ := authTestHandler(t)
	for i := 0; i < 5; i++ {
		h.checkPassword(outsideReq("203.0.113.7"), "zz-brems", "falsch", "passwort")
	}
	a, s := ct.failAccount, ct.failSender
	for i := 0; i < 5; i++ {
		if out := h.checkPassword(outsideReq("203.0.113.7"), "zz-brems", "falsch", "passwort"); !out.Blocked() {
			t.Fatalf("gesperrt erwartet: %+v", out)
		}
	}
	if ct.failAccount != a || ct.failSender != s {
		t.Errorf("gesperrte Versuche haben gezählt: Konto %d→%d, Absender %d→%d", a, ct.failAccount, s, ct.failSender)
	}
}

// Kann die Bremse nicht lesen oder schreiben, wird die Anmeldung abgelehnt – nie ohne Bremse zugelassen.
func TestCheckPasswordDBDown(t *testing.T) {
	h, _, _ := authTestHandler(t)
	h.throttleFn = func() throttleStore { return failingThrottle{} }
	out := h.checkPassword(outsideReq("203.0.113.7"), "zz-brems", "richtig", "passwort")
	if out.OK || out.Msg != msgAuthDown || !out.Down() || out.User != nil {
		t.Fatalf("Bremse nicht lesbar: %+v", out)
	}
	// Lesen geht, Schreiben nicht: ein Fehlversuch wird auch dann nicht als „falsch“ gemeldet
	h.throttleFn = func() throttleStore { return writeFailThrottle{&memThrottle{}} }
	out = h.checkPassword(outsideReq("203.0.113.7"), "zz-brems", "falsch", "passwort")
	if out.OK || !out.Down() {
		t.Fatalf("Bremse nicht schreibbar: %+v", out)
	}
	if got := out.Text("de"); got != msgAuthDown {
		t.Errorf("Text: %q", got)
	}
}

type writeFailThrottle struct{ throttleStore }

func (writeFailThrottle) FailAccount(context.Context, string, time.Time) (throttleState, error) {
	return throttleState{}, errThrottleDown
}

func (writeFailThrottle) FailBoth(context.Context, string, []string, time.Time) (throttleState, throttleState, error) {
	return throttleState{}, throttleState{}, errThrottleDown
}

func TestCheckCurrentPassword(t *testing.T) {
	h, _, _ := authTestHandler(t)
	u, _ := h.userLookupFn(context.Background(), "zz-brems")
	if out := h.checkCurrentPassword(insideReq("10.10.20.5"), u, "richtig"); !out.OK {
		t.Fatalf("richtig: %+v", out)
	}
	if out := h.checkCurrentPassword(insideReq("10.10.20.5"), u, "falsch"); out.OK || out.Msg != msgAuthBad {
		t.Fatalf("falsch: %+v", out)
	}
	// Konto ohne Passwort: ein erstes Kennwort nur aus einer frischen Sitzung (sso_reauth.go) – ohne Sitzung abgelehnt
	none := &users.User{ID: "u-leer"}
	if out := h.checkCurrentPassword(insideReq("10.10.20.5"), none, ""); out.OK || !out.Place() {
		t.Fatalf("ohne Passwort, ohne frische Sitzung: %+v", out)
	}
	for i := 0; i < 5; i++ {
		h.checkCurrentPassword(outsideReq("203.0.113.7"), u, "falsch")
	}
	if out := h.checkCurrentPassword(outsideReq("203.0.113.7"), u, "richtig"); out.OK || !out.Blocked() {
		t.Fatalf("gebremst erwartet: %+v", out)
	}
}

func TestWaitMinutes(t *testing.T) {
	for d, want := range map[time.Duration]int{0: 1, time.Second: 1, 30 * time.Second: 1, time.Minute: 1, 61 * time.Second: 2, 15 * time.Minute: 15} {
		if got := waitMinutes(d); got != want {
			t.Errorf("%v: %d, erwartet %d", d, got, want)
		}
	}
	if got := (authOutcome{Kind: authWait, Wait: 90 * time.Second}).Text("de"); got != "Zu viele Fehlversuche. Bitte in 2 Minuten erneut versuchen." {
		t.Errorf("Text: %q", got)
	}
}

// apiLoginCheck: 401 für falsch, 429 mit Retry-After für gebremst, 503 für Bremse gestört.
func TestAPILoginCheckStatus(t *testing.T) {
	h, _, _ := authTestHandler(t)
	uh := users.NewHandler(h.users, nil)
	uh.LoginCheck = h.apiLoginCheck
	post := func(ip, pw string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(`{"email":"zz-brems","password":"`+pw+`"}`))
		r.RemoteAddr = "127.0.0.1:5000"
		r.Header.Set("X-Forwarded-For", ip)
		rec := httptest.NewRecorder()
		uh.Login(rec, r)
		return rec
	}
	if rec := post("203.0.113.7", "falsch"); rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "benutzername oder passwort falsch") {
		t.Fatalf("falsch: %d %s", rec.Code, rec.Body.String())
	}
	for i := 0; i < 4; i++ {
		post("203.0.113.7", "falsch")
	}
	rec := post("203.0.113.7", "richtig")
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" || !strings.Contains(rec.Body.String(), "Zu viele Fehlversuche") {
		t.Fatalf("gebremst: %d %v %s", rec.Code, rec.Header(), rec.Body.String())
	}
	h.throttleFn = func() throttleStore { return failingThrottle{} }
	if rec := post("203.0.113.9", "richtig"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("Bremse gestört: %d %s", rec.Code, rec.Body.String())
	}
	// ohne Prüfer keine Anmeldung
	uh.LoginCheck = nil
	if rec := post("203.0.113.10", "richtig"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("ohne Prüfer: %d", rec.Code)
	}
}

// ---- Serialisierung der Passwortprüfung (auth_serial.go) ----

// lockHandler: Handler mit zählendem Vergleich. Der Vergleich dauert kurz, damit gleichzeitige
// Anfragen wirklich ineinanderlaufen; ohne Sperre käme jede an der Bremse vorbei.
func lockHandler(t *testing.T) (*Handler, *countingThrottle, *int32) {
	t.Helper()
	h, ct, _ := authTestHandler(t)
	var n int32
	h.verifyFn = func(hash, pw string) bool {
		atomic.AddInt32(&n, 1)
		time.Sleep(15 * time.Millisecond)
		return users.VerifyPassword(hash, pw)
	}
	return h, ct, &n
}

func ipN(i int) string { return strconv.Itoa(i) }

// (a) 40 gleichzeitige Fehlversuche auf EIN Konto von 40 Absendern: höchstens so viele echte
// Vergleiche, wie die Kontobremse zulässt.
func TestCheckPasswordParallelOneAccount(t *testing.T) {
	h, ct, cmp := lockHandler(t)
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			h.checkPassword(outsideReq("203.0.113."+ipN(i+1)), "zz-brems", "falsch", "passwort")
		}(i)
	}
	wg.Wait()
	if got := atomic.LoadInt32(cmp); got < 1 || got > throttleFreeFails {
		t.Errorf("Vergleiche = %d, erlaubt höchstens %d", got, throttleFreeFails)
	}
	if ct.failAccount > throttleFreeFails {
		t.Errorf("gezählte Fehlversuche am Konto = %d", ct.failAccount)
	}
	if h.authLock.size() != 0 {
		t.Errorf("Sperrliste nicht leer: %d", h.authLock.size())
	}
}

// (b) 40 gleichzeitige Fehlversuche EINES Absenders auf 40 Konten: höchstens so viele Vergleiche,
// wie die Absenderbremse zulässt.
func TestCheckPasswordParallelOneSender(t *testing.T) {
	h, ct, cmp := lockHandler(t)
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			h.checkPassword(outsideReq("203.0.113.77"), "zz-unbekannt-"+ipN(i), "falsch", "passwort")
		}(i)
	}
	wg.Wait()
	if got := atomic.LoadInt32(cmp); got < 1 || got > senderMaxFails {
		t.Errorf("Vergleiche = %d, erlaubt höchstens %d", got, senderMaxFails)
	}
	if ct.failSender > senderMaxFails {
		t.Errorf("gezählte Fehlversuche am Absender = %d", ct.failSender)
	}
	if h.authLock.size() != 0 {
		t.Errorf("Sperrliste nicht leer: %d", h.authLock.size())
	}
}

// Genau so viele gleichzeitige Anfragen, wie die Warteschlange fasst (Halter + authQueueMax),
// dürfen an die Bremse – mehr nicht. Die überzähligen kommen sofort als „gebremst“ zurück, ohne
// Vergleich und ohne Zählen.
func TestCheckPasswordQueueFull(t *testing.T) {
	h, ct, _ := authTestHandler(t)
	var cmp int32
	gate := make(chan struct{})
	h.verifyFn = func(hash, pw string) bool {
		atomic.AddInt32(&cmp, 1)
		<-gate
		return false
	}
	skey := senderKey(h.requestOrigin(outsideReq("203.0.113.7")))
	var wg sync.WaitGroup
	start := func() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h.checkPassword(outsideReq("203.0.113.7"), "zz-brems", "falsch", "passwort")
		}()
	}
	for i := 0; i < 1+authQueueMax; i++ {
		start()
	}
	deadline := time.Now().Add(5 * time.Second)
	for h.authLock.waiting(skey) < 1+authQueueMax && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if got := h.authLock.waiting(skey); got != 1+authQueueMax {
		t.Fatalf("wartend = %d, erwartet %d", got, 1+authQueueMax)
	}
	begin := time.Now()
	out := h.checkPassword(outsideReq("203.0.113.7"), "zz-brems", "falsch", "passwort")
	if time.Since(begin) > time.Second {
		t.Errorf("Überzählige Anfrage hat gewartet: %v", time.Since(begin))
	}
	if out.OK || out.Kind != authWait || out.Reason != authReasonQueue || out.Wait != time.Minute {
		t.Errorf("Überzählige Anfrage: %+v", out)
	}
	if got := atomic.LoadInt32(&cmp); got != 1 {
		t.Errorf("Vergleiche während der Sperre = %d, erwartet 1 (der Halter)", got)
	}
	if ct.failAccount != 0 || ct.failSender != 0 {
		t.Errorf("Überzählige Anfrage hat gezählt: %d/%d", ct.failAccount, ct.failSender)
	}
	close(gate)
	wg.Wait()
	if h.authLock.size() != 0 {
		t.Errorf("Sperrliste nicht leer: %d", h.authLock.size())
	}
}

// (d) Endet die Anfrage beim Warten, gibt es keinen Vergleich und keinen Zähler.
func TestCheckPasswordCancelledWhileWaiting(t *testing.T) {
	h, ct, _ := authTestHandler(t)
	var cmp int32
	gate := make(chan struct{})
	h.verifyFn = func(hash, pw string) bool {
		atomic.AddInt32(&cmp, 1)
		<-gate
		return false
	}
	skey := senderKey(h.requestOrigin(outsideReq("203.0.113.7")))
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.checkPassword(outsideReq("203.0.113.7"), "zz-brems", "falsch", "passwort")
	}()
	for i := 0; i < 1000 && atomic.LoadInt32(&cmp) == 0; i++ {
		time.Sleep(2 * time.Millisecond)
	}
	ctx, cancel := context.WithCancel(context.Background())
	res := make(chan authOutcome, 1)
	go func() {
		res <- h.checkPassword(outsideReq("203.0.113.7").WithContext(ctx), "zz-brems", "falsch", "passwort")
	}()
	for i := 0; i < 1000 && h.authLock.waiting(skey) < 2; i++ {
		time.Sleep(2 * time.Millisecond)
	}
	cancel()
	var out authOutcome
	select {
	case out = <-res:
	case <-time.After(5 * time.Second):
		t.Fatal("abgebrochene Anfrage wartet weiter")
	}
	if out.OK || out.Kind != authWait || out.Reason != authReasonQueue {
		t.Errorf("abgebrochen: %+v", out)
	}
	if got := atomic.LoadInt32(&cmp); got != 1 {
		t.Errorf("Vergleiche = %d, erwartet 1 (nur der Halter)", got)
	}
	if ct.failAccount != 0 {
		t.Errorf("zu früh gezählt: %d", ct.failAccount)
	}
	close(gate)
	<-done
	if ct.failAccount != 1 || ct.failSender != 1 {
		t.Errorf("nur der Halter zählt: Konto %d, Absender %d", ct.failAccount, ct.failSender)
	}
	if h.authLock.size() != 0 {
		t.Errorf("Sperrliste nicht leer: %d", h.authLock.size())
	}
}

// keyedLock allein: Halter, acht Wartende, der neunte Wartende wird sofort abgewiesen; andere
// Schlüssel sind frei; nach der letzten Freigabe ist die Liste leer.
func TestKeyedLock(t *testing.T) {
	var k keyedLock
	ctx := context.Background()
	rel, ok := k.acquire(ctx, "a")
	if !ok {
		t.Fatal("erster Halter")
	}
	got := make(chan func(), authQueueMax)
	for i := 0; i < authQueueMax; i++ {
		go func() {
			r, ok := k.acquire(ctx, "a")
			if ok {
				got <- r
			} else {
				got <- nil
			}
		}()
	}
	for i := 0; i < 1000 && k.waiting("a") < 1+authQueueMax; i++ {
		time.Sleep(2 * time.Millisecond)
	}
	if k.waiting("a") != 1+authQueueMax {
		t.Fatalf("wartend = %d", k.waiting("a"))
	}
	if r, ok := k.acquire(ctx, "a"); ok || r != nil {
		t.Error("der neunte Wartende muss sofort abgewiesen werden")
	}
	if r, ok := k.acquire(ctx, "b"); !ok {
		t.Error("anderer Schlüssel ist frei")
	} else {
		r()
	}
	rel()
	for i := 0; i < authQueueMax; i++ {
		r := <-got
		if r == nil {
			t.Fatal("Wartender wurde abgewiesen")
		}
		r()
	}
	if k.size() != 0 {
		t.Errorf("Liste nicht leer: %d", k.size())
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, ok := k.acquire(cctx, "c"); ok || k.size() != 0 {
		t.Errorf("abgebrochener Kontext darf keinen Eintrag hinterlassen (size %d)", k.size())
	}
}
