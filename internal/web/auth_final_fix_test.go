package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"pdh/internal/core/users"
	"pdh/pkg/database"
)

// Korrekturwelle der Schlussprüfung (0.82.112): je Punkt F1–F10 die Tests.

// ---- F1: IPv6-Absender je /64, Hinweise zu unbekannten Namen begrenzt ----

func TestSenderKeyIPv6OutsideUsesPrefix(t *testing.T) {
	out := func(s string) requestOrigin { return classifyOrigin(mustAddr(s), viaProxy, authNetConfig{}) }
	a, b := senderKey(out("2001:db8:1:2::5")), senderKey(out("2001:db8:1:2:ffff:1:2:3"))
	if a != b || a != "absender:2001:db8:1:2::/64" {
		t.Fatalf("gleiches /64 von außen: %q %q", a, b)
	}
	if c := senderKey(out("2001:db8:1:3::5")); c == a {
		t.Errorf("anderes /64 muss anders zählen: %q", c)
	}
	if got := senderKey(out("203.0.113.7")); got != "absender:203.0.113.7" {
		t.Errorf("IPv4 bleibt die volle Adresse: %q", got)
	}
	// im Firmennetz, im Tailnet und Link-Local: volle Adresse (ein /64 ist dort ein ganzes Netz)
	for _, s := range []string{"fd00:20::5", "fd7a:115c:a1e0:ab12::5", "fe80::1"} {
		o := classifyOrigin(mustAddr(s), viaDirect, authNetConfig{})
		if got := senderKey(o); got != "absender:"+s {
			t.Errorf("%s: %q", s, got)
		}
	}
	if got := senderKey(requestOrigin{}); got != "absender:unbekannt" {
		t.Errorf("ohne Adresse: %q", got)
	}
}

// Wechselnde Adressen aus demselben /64 teilen sich die Absenderbremse.
func TestCheckPasswordSenderLimitIPv6Rotation(t *testing.T) {
	h, _, _ := authTestHandler(t)
	for i := 0; i < senderMaxFails; i++ {
		ip := fmt.Sprintf("2001:db8:7:7:%x::1", i+1)
		if out := h.checkPassword(outsideReq(ip), fmt.Sprintf("zz-rot-%d", i), "falsch", "passwort"); out.Blocked() {
			t.Fatalf("Versuch %d schon gebremst", i+1)
		}
	}
	if out := h.checkPassword(outsideReq("2001:db8:7:7:abcd::9"), "zz-brems", "richtig", "passwort"); out.OK || !out.Blocked() {
		t.Fatalf("neue Adresse im selben /64 muss gesperrt sein: %+v", out)
	}
	if out := h.checkPassword(outsideReq("2001:db8:7:8::1"), "zz-brems", "richtig", "passwort"); !out.OK {
		t.Fatalf("anderes /64 bleibt frei: %+v", out)
	}
}

// Hinweise an die Administratoren zu unbekannten Anmeldenamen: höchstens einer je Stunde, egal wie
// viele Namen. Bekannte Konten melden weiter je Konto.
func TestAuthBrakeNoticeUnknownNamesLimited(t *testing.T) {
	h, _, now := authTestHandler(t)
	var mu sync.Mutex
	var bodies []string
	h.authNoticeFn = func(_ context.Context, body string) {
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
	}
	fail := func(ip, id string) {
		for i := 0; i < throttleFreeFails; i++ {
			h.checkPassword(outsideReq(ip), id, "falsch", "passwort")
		}
	}
	for i := 0; i < 3; i++ {
		fail(fmt.Sprintf("203.0.113.%d", 30+i), fmt.Sprintf("zz-gibtsnicht-%d", i))
	}
	if len(bodies) != 1 || !strings.Contains(bodies[0], "unbekannte Anmeldenamen") {
		t.Fatalf("Hinweise für drei unbekannte Namen: %q", bodies)
	}
	fail("203.0.113.40", "zz-brems")
	if len(bodies) != 2 || !strings.Contains(bodies[1], "Max Muster") {
		t.Fatalf("bekanntes Konto meldet weiter: %q", bodies)
	}
	*now = now.Add(61 * time.Minute)
	fail("203.0.113.41", "zz-gibtsnicht-neu")
	if len(bodies) != 3 {
		t.Fatalf("nach einer Stunde wieder ein Sammelhinweis: %q", bodies)
	}
}

// ---- F2: Spiegel antwortet auf richtiges und falsches Passwort gleich ----

func TestMirrorLoginSameAnswer(t *testing.T) {
	type resp struct {
		code   int
		hdr    http.Header
		body   string
		cookie int
	}
	call := func(h *Handler, fn func(*Handler, http.ResponseWriter, *http.Request), body string) resp {
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = "10.20.30.5:4000"
		rec := httptest.NewRecorder()
		fn(h, rec, req)
		return resp{rec.Code, rec.Header(), rec.Body.String(), len(rec.Result().Cookies())}
	}
	same := func(name string, a, b resp) {
		t.Helper()
		if a.code != b.code || a.body != b.body || a.cookie != b.cookie || fmt.Sprint(a.hdr) != fmt.Sprint(b.hdr) {
			t.Errorf("%s: Antworten unterscheiden sich:\n%d %v %q\n%d %v %q", name, a.code, a.hdr, a.body, b.code, b.hdr, b.body)
		}
	}
	h := mirrorLoginHandler(false)
	ct := &countingThrottle{throttleStore: &memThrottle{}}
	h.throttleFn = func() throttleStore { return ct }
	right := call(h, (*Handler).LoginPost, "email=max&password=geheim&next=%2Ftickets")
	wrong := call(h, (*Handler).LoginPost, "email=max&password=falsch&next=%2Ftickets")
	unknown := call(h, (*Handler).LoginPost, "email=niemand&password=x&next=%2Ftickets")
	same("richtig/falsch", right, wrong)
	same("richtig/unbekannt", right, unknown)
	if right.code != http.StatusFound || right.hdr.Get("Location") != mirrorLoginURL || right.cookie != 0 {
		t.Fatalf("Spiegel-Antwort: %+v", right)
	}
	// auch beim Zählen kein Unterschied: jeder Versuch zählt, keiner setzt zurück
	if ct.failAccount != 3 || ct.failSender != 3 || ct.resets != 0 {
		t.Errorf("Zählung: Konto %d, Absender %d, Rücksetzen %d", ct.failAccount, ct.failSender, ct.resets)
	}
	// Karte: bekannte Karte eines Nicht-Administrators und unbekannte Karte antworten gleich
	h = mirrorLoginHandler(false)
	same("Karte bekannt/unbekannt", call(h, (*Handler).LoginRFIDWeb, "uid=AB12&next=%2Ftickets"), call(h, (*Handler).LoginRFIDWeb, "uid=ZZ99&next=%2Ftickets"))
	// Administrator mit falschem Passwort: dieselbe Antwort wie alle anderen
	ha := mirrorLoginHandler(true)
	same("Administrator falsch", right, call(ha, (*Handler).LoginPost, "email=max&password=falsch&next=%2Ftickets"))
	// Hinweis auf der Anmeldeseite nennt beide Möglichkeiten
	if got := renderLogin(t, LoginData{Mirror: true, MirrorURL: "http://192.0.2.17:8090/"}); !strings.Contains(got, msgMirrorLogin) {
		t.Errorf("Hinweis fehlt: %s", got)
	}
}

// ---- F3: eigene Meldung bei voller Warteschlange, Einzahl bei einer Minute ----

func TestAuthWaitTexts(t *testing.T) {
	i18nDir = filepath.Join("..", "..", "web", "i18n")
	if got := (authOutcome{Kind: authWait, Wait: 30 * time.Second}).Text("de"); got != "Zu viele Fehlversuche. Bitte in einer Minute erneut versuchen." {
		t.Errorf("eine Minute: %q", got)
	}
	if got := (authOutcome{Kind: authWait, Wait: 3 * time.Minute}).Text("de"); got != "Zu viele Fehlversuche. Bitte in 3 Minuten erneut versuchen." {
		t.Errorf("drei Minuten: %q", got)
	}
	q := authOutcome{Kind: authWait, Wait: time.Minute, Reason: authReasonQueue}
	if got := q.Text("de"); got != msgAuthBusy {
		t.Errorf("Warteschlange: %q", got)
	}
	if got := q.Text("en"); got == msgAuthBusy || got == "" {
		t.Errorf("Warteschlange englisch nicht übersetzt: %q", got)
	}
}

// ---- F4: ein ausgeführter Vergleich zählt auch, wenn die Anfrage danach abbricht ----

// ctxThrottle verhält sich wie die Datenbank: mit beendetem Kontext wird nichts geschrieben.
type ctxThrottle struct{ *countingThrottle }

func (c ctxThrottle) FailAccount(ctx context.Context, key string, now time.Time) (throttleState, error) {
	if err := ctx.Err(); err != nil {
		return throttleState{}, err
	}
	return c.countingThrottle.FailAccount(ctx, key, now)
}

func (c ctxThrottle) FailSender(ctx context.Context, key string, now time.Time) (throttleState, error) {
	if err := ctx.Err(); err != nil {
		return throttleState{}, err
	}
	return c.countingThrottle.FailSender(ctx, key, now)
}

func (c ctxThrottle) FailBoth(ctx context.Context, akey, skey string, now time.Time) (throttleState, throttleState, error) {
	if err := ctx.Err(); err != nil {
		return throttleState{}, throttleState{}, err
	}
	if _, ok := ctx.Deadline(); !ok {
		return throttleState{}, throttleState{}, errors.New("ohne Zeitlimit")
	}
	return c.countingThrottle.FailBoth(ctx, akey, skey, now)
}

func TestCheckPasswordCountsAfterCancel(t *testing.T) {
	h, ct, _ := authTestHandler(t)
	h.throttleFn = func() throttleStore { return ctxThrottle{ct} }
	ctx, cancel := context.WithCancel(context.Background())
	h.verifyFn = func(hash, pw string) bool {
		cancel() // die Person schließt die Seite, während verglichen wird
		return false
	}
	out := h.checkPassword(outsideReq("203.0.113.7").WithContext(ctx), "zz-brems", "falsch", "passwort")
	if out.OK || out.Kind != authBad {
		t.Fatalf("Ausgang: %+v", out)
	}
	if ct.failBoth != 1 || ct.failAccount != 1 || ct.failSender != 1 {
		t.Errorf("Zählung nach Abbruch: beide %d, Konto %d, Absender %d", ct.failBoth, ct.failAccount, ct.failSender)
	}
}

// ---- F5: gestörte Netz-Einstellung sperrt Karte und Auswahl ----

func TestCardPlaceRuleBroken(t *testing.T) {
	broken := authNetConfig{Broken: true}
	for name, c := range map[string]struct {
		o      requestOrigin
		paired bool
	}{
		"gekoppelt außen":   {requestOrigin{}, true},
		"gekoppelt Tailnet": {requestOrigin{Tailnet: true}, true},
		"Kartennetz":        {requestOrigin{CardNet: true, Inside: true}, false},
	} {
		ok, why := cardPlaceRule(broken, c.o, c.paired)
		if ok || why != msgCardBroken {
			t.Errorf("%s: ok=%v Grund %q", name, ok, why)
		}
	}
	// checkCard nennt den Grund und zählt nichts
	h, ct, _ := cardTestHandler(t)
	h.authNetsFn = func(context.Context) authNetConfig { return broken }
	out := h.checkCard(cardReq("10.20.30.5"), "ZZ-K1", "rfid")
	if out.OK || !out.Place() || out.Msg != msgCardBroken || out.Text("de") != msgCardBroken {
		t.Fatalf("gestört: %+v", out)
	}
	if ct.failSender != 0 {
		t.Errorf("gezählt: %d", ct.failSender)
	}
	// das Passwort bleibt unberührt
	hp, _, _ := authTestHandler(t)
	hp.authNetsFn = func(context.Context) authNetConfig { return broken }
	if out := hp.checkPassword(insideReq("10.20.30.5"), "zz-brems", "richtig", "passwort"); !out.OK {
		t.Fatalf("Passwort bei gestörter Netz-Einstellung: %+v", out)
	}
}

// ---- F6: Länge begrenzt, Schlüssel fester Länge, Speicher am Spiegel begrenzt ----

func TestAccountKeyUnknownIsHashed(t *testing.T) {
	k := accountKey("aussen", "", " Erika@Firma.DE ")
	if k != accountKey("aussen", "", "erika@firma.de") {
		t.Fatal("Schreibweise darf den Schlüssel nicht ändern")
	}
	if !strings.HasPrefix(k, "konto:aussen:n:") || len(k) != len("konto:aussen:n:")+64 || strings.Contains(k, "erika") {
		t.Fatalf("Schlüssel: %q", k)
	}
	if long := accountKey("aussen", "", strings.Repeat("x", 5000)); len(long) != len(k) {
		t.Errorf("langer Name: %d Zeichen", len(long))
	}
	if got := accountKey("innen", "u1", "x"); got != "konto:innen:u1" {
		t.Errorf("mit Konto: %q", got)
	}
}

func TestCheckPasswordLongIdentifier(t *testing.T) {
	h, ct, _ := authTestHandler(t)
	var lookups, cmps int
	inner := h.userLookupFn
	h.userLookupFn = func(ctx context.Context, id string) (*users.User, error) { lookups++; return inner(ctx, id) }
	h.verifyFn = func(hash, pw string) bool { cmps++; return users.VerifyPassword(hash, pw) }
	out := h.checkPassword(outsideReq("203.0.113.7"), strings.Repeat("a", authIdentMax+1), "x", "passwort")
	if out.OK || out.Kind != authBad || out.Msg != msgAuthBad {
		t.Fatalf("zu lang: %+v", out)
	}
	if lookups != 0 || cmps != 0 || ct.failSender != 1 || ct.failAccount != 0 {
		t.Errorf("Nachschlagen %d, Vergleiche %d, Absender %d, Konto %d", lookups, cmps, ct.failSender, ct.failAccount)
	}
	// genau an der Grenze geht es normal weiter
	if out := h.checkPassword(outsideReq("203.0.113.8"), strings.Repeat("a", authIdentMax), "x", "passwort"); lookups != 1 || out.Kind != authBad {
		t.Errorf("an der Grenze: Nachschlagen %d %+v", lookups, out)
	}
}

func TestCheckCardLongUID(t *testing.T) {
	h, ct, lookups := cardTestHandler(t)
	out := h.checkCard(cardReq("10.20.30.5"), strings.Repeat("9", authCardMax+1), "rfid")
	if out.OK || out.Kind != authBad || out.Msg != msgCardUnknown {
		t.Fatalf("zu lang: %+v", out)
	}
	if *lookups != 0 || ct.failSender != 1 {
		t.Errorf("Nachschlagen %d, Absender %d", *lookups, ct.failSender)
	}
}

func TestMemThrottleBounded(t *testing.T) {
	ctx := context.Background()
	m := &memThrottle{}
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	for i := 0; i < throttleFreeFails; i++ {
		m.FailAccount(ctx, "konto:aussen:gesperrt", now)
	}
	for i := 0; i < memThrottleMax+50; i++ {
		m.FailAccount(ctx, fmt.Sprintf("konto:aussen:n:%d", i), now.Add(time.Duration(i)*time.Millisecond))
	}
	if n := m.size(); n > memThrottleMax {
		t.Fatalf("Einträge: %d, höchstens %d", n, memThrottleMax)
	}
	if until, _ := m.Blocked(ctx, "konto:aussen:gesperrt", now.Add(time.Second)); until.IsZero() {
		t.Error("eine laufende Sperre darf nicht zuerst verdrängt werden")
	}
	// alte Einträge räumt die Bereinigung (höchstens einmal je Minute) weg
	m2 := &memThrottle{}
	m2.FailAccount(ctx, "alt", now)
	m2.FailAccount(ctx, "neu", now.Add(throttleKeepRows+time.Hour))
	if n := m2.size(); n != 1 {
		t.Errorf("nach der Bereinigung: %d Einträge", n)
	}
}

// ---- F7: Kartennetze ausdrücklich gewählt, aber keines mehr da ----

func TestClassifyOriginCardsExplicitWithoutNets(t *testing.T) {
	cfg := authNetConfig{CardsExplicit: true}
	if !cfg.AnyCards() {
		t.Fatal("ausdrücklich gewählt zählt als eingestellt")
	}
	o := classifyOrigin(mustAddr("10.20.30.5"), viaDirect, cfg)
	if o.CardNet || !o.Inside {
		t.Fatalf("privat ohne Kartennetz: %+v", o)
	}
	if ok, _ := cardPlaceRule(cfg, o, false); ok {
		t.Error("ohne Kopplung keine Karte")
	}
	if ok, _ := cardPlaceRule(cfg, o, true); !ok {
		t.Error("gekoppeltes Terminal darf weiter")
	}
}

// ---- F8: Tailnet über IPv6 wie über IPv4 ----

func TestClassifyOriginTailnetIPv6LikeIPv4(t *testing.T) {
	for _, s := range []string{"100.101.1.2", "fd7a:115c:a1e0:ab12:4843:cd96:6258:b240"} {
		o := classifyOrigin(mustAddr(s), viaDirect, authNetConfig{})
		if o.Inside || o.CardNet || !o.Tailnet || o.Zone() != "aussen" {
			t.Errorf("%s: %+v", s, o)
		}
		if got := o.Label("de"); got != "Tailnet ("+s+")" {
			t.Errorf("%s: %q", s, got)
		}
	}
	// andere private IPv6-Adressen bleiben ohne Haken innen
	if o := classifyOrigin(mustAddr("fd00:20::5"), viaDirect, authNetConfig{}); !o.Inside || !o.CardNet {
		t.Errorf("ULA: %+v", o)
	}
}

// ---- F9: erfolgreiche Anmeldung an der Schnittstelle im Anmeldeprotokoll ----

type syncBuf struct {
	mu sync.Mutex
	sb strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sb.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sb.String()
}

func TestAPILoginSuccessInAuthLog(t *testing.T) {
	buf := &syncBuf{}
	old := log.Logger
	log.Logger = zerolog.New(buf)
	t.Cleanup(func() { log.Logger = old })

	h, _, _ := authTestHandler(t)
	term := &users.User{ID: "u-term", Username: "zz-term", FirstName: "Terminal", Active: true, IsSystemUser: true, PasswordHash: authTestHash("richtig")}
	h.userLookupFn = func(_ context.Context, id string) (*users.User, error) {
		if id == "zz-term" {
			return term, nil
		}
		return nil, pgx.ErrNoRows
	}
	uh := users.NewHandler(h.users, nil)
	uh.LoginCheck = h.apiLoginCheck
	uh.LoginLog = h.apiLoginLog
	r := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(`{"email":"zz-term","password":"richtig"}`))
	r.RemoteAddr = "10.20.30.5:5000"
	rec := httptest.NewRecorder()
	uh.Login(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("Anmeldung: %d %s", rec.Code, rec.Body.String())
	}
	n := 0
	for _, l := range strings.Split(buf.String(), "\n") {
		if strings.Contains(l, `"message":"anmeldung erfolgreich"`) {
			n++
			if !strings.Contains(l, `"verfahren":"api"`) || !strings.Contains(l, `"request_id"`) || !strings.Contains(l, `"user":"u-term"`) || !strings.Contains(l, `"login":"zz-term"`) {
				t.Errorf("Eintrag unvollständig: %s", l)
			}
		}
	}
	if n != 1 {
		t.Errorf("Erfolgsmeldungen: %d, erwartet genau eine\n%s", n, buf.String())
	}
}

// ---- F10: Fehler für Anwender ohne Wortlaut der Datenbank ----

func TestBoardActorDBErrorIsGeneral(t *testing.T) {
	h := &Handler{users: users.NewService(nil, "test-geheim", 24)}
	pgErr := &pgconn.PgError{Code: "57P01", Message: "terminating connection due to administrator command"}
	h.userByIDFn = func(context.Context, string) (*users.User, error) { return nil, pgErr }
	r := httptest.NewRequest(http.MethodPost, "/global/action", nil)
	r.RemoteAddr = "10.20.30.5:5000"
	_, _, err := h.boardActor(r, "a1b2c3d4-0000-0000-0000-000000000001", "")
	if err == nil || err.Error() != database.GeneralText {
		t.Fatalf("Datenbankfehler: %v", err)
	}
	h.userByIDFn = func(context.Context, string) (*users.User, error) { return nil, pgx.ErrNoRows }
	if _, _, err = h.boardActor(r, "a1b2c3d4-0000-0000-0000-000000000001", ""); err == nil || err.Error() != "Bitte eine Person aus Instandhaltung oder IT auswählen" {
		t.Fatalf("unbekannte Person: %v", err)
	}
}

func TestAccountPasswordErrText(t *testing.T) {
	policy := errors.New("Das Passwort muss mindestens 12 Zeichen lang sein.")
	if got := accountPasswordErrText("de", policy); got != policy.Error() {
		t.Errorf("Richtlinie: %q", got)
	}
	pgErr := fmt.Errorf("speichern: %w", &pgconn.PgError{Code: "23505", Message: "duplicate key value violates unique constraint"})
	if got := accountPasswordErrText("de", pgErr); got != database.GeneralText {
		t.Errorf("Datenbank: %q", got)
	}
}
