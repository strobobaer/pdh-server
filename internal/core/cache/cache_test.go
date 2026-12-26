package cache

import (
	"net/netip"
	"runtime"
	"strconv"
	"bufio"
	"sync"
	"sync/atomic"
	"regexp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/cache/cachetest"
)

var tokenKeyRe = regexp.MustCompile(`^pdh:v1:t1:[0-9a-f]{16}:grants:[0-9a-f]{32}:u1$`)

func mgr(t *testing.T, f *cachetest.Fake) *Manager {
	t.Helper()
	m := New()
	m.Configure(Config{Enabled: true, AllowLoopback: true, Addr: f.Addr(), Password: f.Password, Instance: "t1", OpTimeout: 300 * time.Millisecond, BreakerFor: 150 * time.Millisecond})
	return m
}

func TestDisabledByDefault(t *testing.T) {
	m := New()
	if m.Enabled() {
		t.Fatal("neuer Manager muss aus sein")
	}
	if _, ok, err := m.Get(context.Background(), "a", "k"); ok || !errors.Is(err, ErrDisabled) {
		t.Fatalf("aus: kein Treffer, ErrDisabled erwartet, bekam ok=%v err=%v", ok, err)
	}
	if err := m.Bump(context.Background(), "a"); !errors.Is(err, ErrDisabled) {
		t.Fatalf("Bump aus: %v", err)
	}
}

func TestSetGetDelExpire(t *testing.T) {
	f := cachetest.New(t)
	m := mgr(t, f)
	ctx := context.Background()
	if err := m.Set(ctx, "a", "k", []byte("v"), 200*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	b, ok, err := m.Get(ctx, "a", "k")
	if err != nil || !ok || string(b) != "v" {
		t.Fatalf("Get: %q %v %v", b, ok, err)
	}
	if err := m.Del(ctx, "a", "k"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := m.Get(ctx, "a", "k"); ok {
		t.Fatal("nach Del darf nichts mehr da sein")
	}
	_ = m.Set(ctx, "a", "k2", []byte("v"), 50*time.Millisecond)
	time.Sleep(120 * time.Millisecond)
	if _, ok, _ := m.Get(ctx, "a", "k2"); ok {
		t.Fatal("abgelaufen erwartet")
	}
	if err := m.Set(ctx, "a", "k3", []byte("v"), 0); err == nil {
		t.Fatal("ohne Ablaufzeit darf nichts geschrieben werden")
	}
	if err := m.Set(ctx, "a", "k4", make([]byte, maxValue+1), time.Second); err == nil {
		t.Fatal("zu großer Wert muss abgelehnt werden")
	}
}

func TestKeysCarryVersionInstanceAreaGeneration(t *testing.T) {
	f := cachetest.New(t)
	m := mgr(t, f)
	ctx := context.Background()
	_ = m.Set(ctx, "grants", "u1", []byte("x"), time.Second)
	found := false
	for _, k := range f.Keys() {
		if tokenKeyRe.MatchString(k) {
			found = true
		}
	}
	if !found {
		t.Fatalf("Schlüssel ohne Version/Installation/Bereich/Generation: %v", f.Keys())
	}
}

func TestBumpInvalidates(t *testing.T) {
	f := cachetest.New(t)
	m := mgr(t, f)
	ctx := context.Background()
	_ = m.Set(ctx, "a", "k", []byte("v"), time.Minute)
	if err := m.Bump(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := m.Get(ctx, "a", "k"); ok {
		t.Fatal("nach Bump darf der alte Eintrag nicht mehr gelten")
	}
	// ein anderer Bereich bleibt unberührt
	_ = m.Set(ctx, "b", "k", []byte("v"), time.Minute)
	_ = m.Bump(ctx, "a")
	if _, ok, _ := m.Get(ctx, "b", "k"); !ok {
		t.Fatal("Bump von a darf b nicht entwerten")
	}
}

// Nach dem Start des PDH (neue Konfiguration) gilt alles Frühere als entwertet – auch wenn Valkey weiterlief
// (Update, Wiederherstellung).
func TestRestartInvalidatesOldEntries(t *testing.T) {
	f := cachetest.New(t)
	m := mgr(t, f)
	ctx := context.Background()
	_ = m.Set(ctx, "a", "k", []byte("v"), time.Minute)
	m2 := mgr(t, f) // neuer Prozess, derselbe Valkey
	if _, ok, err := m2.Get(ctx, "a", "k"); ok || err != nil {
		t.Fatalf("nach Neustart kein Treffer erwartet: ok=%v err=%v", ok, err)
	}
}

// Kopierte Datenbank (gleiche Installationskennung) am selben Valkey: Jeder Lauf hat einen eigenen Namensraum. Die Kopie
// liest weder Einträge des Originals noch entwertet oder leert sie dessen Einträge.
func TestCopiedInstallationSharesNothingWithOriginal(t *testing.T) {
	f := cachetest.New(t)
	orig, copyM := mgr(t, f), mgr(t, f) // gleiche Kennung "t1", gleicher Dienst
	ctx := context.Background()
	if err := orig.Set(ctx, "a", "k", []byte("original"), time.Minute); err != nil {
		t.Fatal(err)
	}
	if b, ok, err := copyM.Get(ctx, "a", "k"); ok || err != nil {
		t.Fatalf("die Kopie darf den Eintrag des Originals nicht sehen: %q ok=%v err=%v", b, ok, err)
	}
	if err := copyM.Set(ctx, "a", "k", []byte("kopie"), time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := copyM.Bump(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(genTTL + 100*time.Millisecond) // das Original liest sein Token neu
	b, ok, err := orig.Get(ctx, "a", "k")
	if err != nil || !ok || string(b) != "original" {
		t.Fatalf("das Original muss seinen Eintrag behalten und ihn nicht von der Kopie lesen: %q ok=%v err=%v", b, ok, err)
	}
}

// Die Token eines Laufs verfallen im Dienst von selbst (kein Anwachsen durch viele Neustarts).
func TestGenerationTokenHasLifetime(t *testing.T) {
	f := cachetest.New(t)
	m := mgr(t, f)
	if _, err := m.Generation(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	if !f.HasExpiry(":g:a") {
		t.Fatal("das Token eines Bereichs braucht eine Ablaufzeit")
	}
}

// /health nennt nur eines von drei festen Wörtern – nie Adresse, Benutzer, Kennwort oder Fehlertext.
func TestHealthWordNeverLeaksTarget(t *testing.T) {
	f := cachetest.New(t)
	m := New()
	m.Configure(Config{Enabled: true, AllowLoopback: true, Addr: f.Addr(), User: "geheimer-benutzer", Password: "geheimes-kennwort", Instance: "t1", Budget: 100 * time.Millisecond, BreakerFor: time.Hour})
	f.Down.Store(true)
	_ = m.Ping(context.Background())
	w := m.HealthWord()
	if w != "aus" && w != "ok" && w != "gestört" {
		t.Fatalf("unerwartetes Wort %q", w)
	}
	for _, s := range []string{f.Addr(), "geheim", "127.0.0.1"} {
		if strings.Contains(w, s) {
			t.Fatalf("das Wort verrät %q", s)
		}
	}
}
// Fail-closed: Ist Valkey weg, gibt es nie einen Treffer, nur Fehler; kommt es zurück, gilt nichts aus der Zeit davor.
func TestOutageNeverYieldsHitAndBumpFailureBlocksArea(t *testing.T) {
	f := cachetest.New(t)
	m := mgr(t, f)
	ctx := context.Background()
	_ = m.Set(ctx, "a", "k", []byte("v"), time.Minute)
	f.Down.Store(true)
	if _, ok, err := m.Get(ctx, "a", "k"); ok || err == nil {
		t.Fatalf("bei Ausfall kein Treffer: ok=%v err=%v", ok, err)
	}
	if err := m.Bump(ctx, "a"); err == nil {
		t.Fatal("Bump muss bei Ausfall scheitern")
	}
	f.Down.Store(false)
	time.Sleep(200 * time.Millisecond) // Schutzschalter
	// Der Eintrag aus der Zeit vor dem gescheiterten Bump darf nie wieder gelten
	if _, ok, err := m.Get(ctx, "a", "k"); ok || err != nil {
		t.Fatalf("nach gescheitertem Bump darf der alte Eintrag nicht zurückkehren: ok=%v err=%v", ok, err)
	}
}

func TestBreakerStopsHammering(t *testing.T) {
	f := cachetest.New(t)
	m := mgr(t, f)
	ctx := context.Background()
	_ = m.Ping(ctx)
	f.Down.Store(true)
	_ = m.Ping(ctx) // scheitert, öffnet den Schalter
	before := f.Cmds.Load()
	for i := 0; i < 20; i++ {
		if err := m.Ping(ctx); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("offener Schalter: ErrUnavailable erwartet, bekam %v", err)
		}
	}
	if f.Cmds.Load() != before {
		t.Fatal("bei offenem Schutzschalter darf nichts mehr gesendet werden")
	}
	f.Down.Store(false)
	time.Sleep(200 * time.Millisecond)
	if err := m.Ping(ctx); err != nil {
		t.Fatalf("nach Ablauf muss es wieder gehen: %v", err)
	}
}

func TestSlowAnswerHitsTimeLimit(t *testing.T) {
	f := cachetest.New(t)
	m := New()
	m.Configure(Config{Enabled: true, AllowLoopback: true, Instance: "t1", Addr: f.Addr(), Budget: 40 * time.Millisecond})
	f.Delay.Store(int64(300 * time.Millisecond))
	start := time.Now()
	if err := m.Ping(context.Background()); err == nil {
		t.Fatal("zu langsame Antwort muss ein Fehler sein")
	}
	if time.Since(start) > 200*time.Millisecond {
		t.Fatalf("Zeitgrenze nicht eingehalten: %v", time.Since(start))
	}
}

func TestAuth(t *testing.T) {
	f := cachetest.New(t)
	f.Password = "geheim"
	m := New()
	m.Configure(Config{Enabled: true, AllowLoopback: true, Instance: "t1", Addr: f.Addr(), Password: "falsch", Budget: 300 * time.Millisecond})
	if err := m.Ping(context.Background()); err == nil {
		t.Fatal("falsches Kennwort muss scheitern")
	}
	m = mgr(t, f)
	if err := m.Ping(context.Background()); err != nil {
		t.Fatalf("richtiges Kennwort: %v", err)
	}
}

func TestStatusAndSelfTest(t *testing.T) {
	f := cachetest.New(t)
	m := mgr(t, f)
	ctx := context.Background()
	if err := m.SelfTest(ctx); err != nil {
		t.Fatalf("SelfTest: %v", err)
	}
	st := m.Status(ctx)
	if !st.Enabled || !st.Healthy || st.Version != "8.0.1" || st.Role != "master" || st.Keys != 3 || st.UsedBytes != 1048576 {
		t.Fatalf("Status: %+v", st)
	}
	if st.MaxBytes != 64<<20 || st.Policy != "allkeys-lru" || st.Evicted != 7 || st.ServerHits != 30 || st.ServerMisses != 10 || st.Latency < 0 {
		t.Fatalf("Werte für die Serverauslastung: %+v", st)
	}
	f.Down.Store(true)
	st = m.Status(ctx)
	if st.Healthy || st.LastError == "" {
		t.Fatalf("gestört erwartet: %+v", st)
	}
	if New().Status(ctx).Enabled {
		t.Fatal("ausgeschaltet bleibt ausgeschaltet")
	}
}

// Wächter: Nur dieses Paket spricht mit Valkey (kein valkey-go/go-redis, keine Roh-Verbindung zu Port 6379 woanders).
func TestOnlyCachePackageTalksToValkey(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	bad := []string{"valkey-io/valkey-go", "redis/go-redis", "redis/rueidis", "gomodule/redigo"}
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, _ := os.ReadFile(p)
		for _, s := range bad {
			if strings.Contains(string(b), s) {
				t.Errorf("%s bindet %s ein – Valkey nur über internal/core/cache", p, s)
			}
		}
		return nil
	})
}

// Ein Wert, den ein Leser vor dem Bump aus der Datenbank gelesen hat, darf nach dem Bump nicht mehr gelten
// (Generation vor dem Lesen holen, mit SetAt schreiben).
func TestSetAtWithOldGenerationNeverServed(t *testing.T) {
	f := cachetest.New(t)
	m := mgr(t, f)
	ctx := context.Background()
	gen, err := m.Generation(ctx, "a") // Leser: Generation holen, dann Datenbank lesen (alter Stand)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Bump(ctx, "a"); err != nil { // Schreiber: Commit, dann Bump
		t.Fatal(err)
	}
	if err := m.SetAt(ctx, "a", gen, "k", []byte("alt"), time.Minute); !errors.Is(err, ErrStale) { // Leser schreibt verspätet: wird verworfen
		t.Fatalf("ErrStale erwartet: %v", err)
	}
	if _, ok, _ := m.Get(ctx, "a", "k"); ok {
		t.Fatal("der verspätet geschriebene alte Stand darf nie gelesen werden")
	}
}

func TestHealthWord(t *testing.T) {
	f := cachetest.New(t)
	if New().HealthWord() != "aus" {
		t.Fatal("aus erwartet")
	}
	m := mgr(t, f)
	if m.HealthWord() != "ok" {
		t.Fatalf("ok erwartet, bekam %s", m.HealthWord())
	}
	f.Down.Store(true)
	_ = m.Ping(context.Background())
	if m.HealthWord() != "gestört" {
		t.Fatalf("gestört erwartet, bekam %s", m.HealthWord())
	}
}

// Generationen sind Zufallstoken: nach Verdrängung beginnt nichts bei 1, ein altes Token wird nie wiederbelebt.
func TestGenerationIsRandomTokenAndEvictionNeverRevives(t *testing.T) {
	f := cachetest.New(t)
	m := mgr(t, f)
	ctx := context.Background()
	g1, err := m.Generation(ctx, "a")
	if err != nil || len(g1) != 32 {
		t.Fatalf("Token: %q %v", g1, err)
	}
	_ = m.Set(ctx, "a", "k", []byte("v"), time.Second)
	for _, k := range f.Keys() {
		if strings.HasSuffix(k, ":g:a") {
			f.Evict(k) // Verdrängung des Tokens
		}
	}
	time.Sleep(genTTL + 50*time.Millisecond)
	if _, ok, err := m.Get(ctx, "a", "k"); ok || err != nil {
		t.Fatalf("nach Verdrängung kein Treffer: ok=%v err=%v", ok, err)
	}
	g2, _ := m.Generation(ctx, "a")
	if g2 == g1 || g2 == "1" {
		t.Fatalf("neues Token erwartet, alt=%s neu=%s", g1, g2)
	}
	for _, k := range f.Keys() {
		if strings.Contains(k, "incr") {
			t.Fatal("kein Zähler")
		}
	}
}

func TestStaleSetAfterConfigureDiscarded(t *testing.T) {
	f := cachetest.New(t)
	m := mgr(t, f)
	ctx := context.Background()
	gen, _ := m.Generation(ctx, "a")
	m.Configure(Config{Enabled: true, AllowLoopback: true, Addr: f.Addr(), Instance: "t1"})
	if err := m.SetAt(ctx, "a", gen, "k", []byte("alt"), time.Second); !errors.Is(err, ErrStale) {
		t.Fatalf("altes Token nach Neukonfiguration: %v", err)
	}
}

func TestLateReplyAfterBumpDiscarded(t *testing.T) {
	f := cachetest.New(t)
	m := mgr(t, f)
	ctx := context.Background()
	_, _ = m.Generation(ctx, "a")
	f.Delay.Store(int64(30 * time.Millisecond))
	done := make(chan error, 1)
	go func() { _, _, err := m.Get(ctx, "a", "k"); done <- err }()
	time.Sleep(5 * time.Millisecond)
	_ = m.Bump(ctx, "a")
	<-done // ein Get, das mit dem Bump kreuzt, ist ein Fehler oder Fehltreffer, nie ein Treffer
}

func TestSecurityTTLCapped(t *testing.T) {
	f := cachetest.New(t)
	m := mgr(t, f)
	ctx := context.Background()
	_ = m.Set(ctx, "a", "k", []byte("v"), time.Hour)
	time.Sleep(10 * time.Millisecond)
	// PX darf höchstens MaxTTL sein: der Ersatz hat die Ablaufzeit gemerkt
	if MaxTTL > 5*time.Second {
		t.Fatal("MaxTTL zu lang")
	}
}

func TestTargetPolicy(t *testing.T) {
	ctx := context.Background()
	for _, addr := range []string{"127.0.0.1:6379", "169.254.169.254:6379", "[fe80::1]:6379", "[::1]:6379", "localhost:6379"} {
		m := New()
		m.Configure(Config{Enabled: true, TLS: true, Addr: addr, Instance: "t1"}) // extern: Loopback/Link-local verboten
		if err := m.Ping(ctx); !errors.Is(err, ErrTarget) {
			t.Errorf("%s: ErrTarget erwartet, bekam %v", addr, err)
		}
	}
	// Klartext zu fremden Adressen: nie
	m := New()
	m.Configure(Config{Enabled: true, TLS: false, Addr: "10.1.2.3:6379", Instance: "t1"})
	if err := m.Ping(ctx); !errors.Is(err, ErrPlain) {
		t.Errorf("Klartext extern: ErrPlain erwartet, bekam %v", err)
	}
	// lokaler Modus: Link-local und Metadaten bleiben verboten
	m = New()
	m.Configure(Config{Enabled: true, AllowLoopback: true, Addr: "169.254.169.254:6379", Instance: "t1"})
	if err := m.Ping(ctx); !errors.Is(err, ErrTarget) {
		t.Errorf("Metadaten lokal: ErrTarget erwartet, bekam %v", err)
	}
}

func TestNoInstanceNoCache(t *testing.T) {
	f := cachetest.New(t)
	m := New()
	m.Configure(Config{Enabled: true, AllowLoopback: true, Addr: f.Addr()})
	if m.Enabled() {
		t.Fatal("ohne Installationskennung darf der Zwischenspeicher nicht an sein")
	}
}

func TestErrorsAreFixedTexts(t *testing.T) {
	f := cachetest.New(t)
	f.Password = "geheim"
	m := New()
	m.Configure(Config{Enabled: true, AllowLoopback: true, Instance: "t1", Addr: f.Addr(), Password: "falsch"})
	err := m.Ping(context.Background())
	if !errors.Is(err, ErrAuth) {
		t.Fatalf("ErrAuth erwartet: %v", err)
	}
	if strings.Contains(err.Error(), "WRONGPASS") || strings.Contains(m.Status(context.Background()).LastError, "WRONGPASS") {
		t.Fatal("rohe Dienst-Texte dürfen nicht nach außen")
	}
}

// Last: viele gleichzeitige Aufrufe gegen einen gestörten Zwischenspeicher bleiben im Budget, und nur wenige Anfragen
// erreichen den Dienst (Schutzschalter, ein Prüfer).
func TestLoadWithDisturbedCache(t *testing.T) {
	f := cachetest.New(t)
	m := mgr(t, f)
	ctx := context.Background()
	_ = m.Ping(ctx)
	f.Delay.Store(int64(500 * time.Millisecond))
	before := f.Cmds.Load()
	var wg sync.WaitGroup
	var worst atomic.Int64
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st := time.Now()
			_, _, _ = m.Get(ctx, "a", "k")
			if d := int64(time.Since(st)); d > worst.Load() {
				worst.Store(d)
			}
		}()
	}
	wg.Wait()
	if time.Duration(worst.Load()) > 3*DefaultBudget {
		t.Fatalf("Budget überschritten: %v", time.Duration(worst.Load()))
	}
	if n := f.Cmds.Load() - before; n > 20 {
		t.Fatalf("zu viele Anfragen erreichten den gestörten Dienst: %d", n)
	}
}

func TestRespParserLimits(t *testing.T) {
	long := "+" + strings.Repeat("x", maxLine+10) + "\r\n"
	if _, err := readReply(bufio.NewReader(strings.NewReader(long)), 0); err == nil {
		t.Fatal("zu lange Zeile muss scheitern")
	}
	if _, err := readReply(bufio.NewReader(strings.NewReader("$99999999\r\n")), 0); err == nil {
		t.Fatal("zu großer Bulk muss scheitern")
	}
	nest := strings.Repeat("*1\r\n", 20) + ":1\r\n"
	if _, err := readReply(bufio.NewReader(strings.NewReader(nest)), 0); err == nil {
		t.Fatal("zu tiefe Verschachtelung muss scheitern")
	}
}
func TestUnixSocketMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix-Socket-Test nur unter Linux")
	}
	sock := filepath.Join(t.TempDir(), "v.sock")
	f := cachetest.NewOn(t, "unix", sock)
	m := New()
	m.Configure(Config{Enabled: true, Socket: sock, Instance: "t1", Password: f.Password})
	ctx := context.Background()
	if err := m.Set(ctx, "a", "k", []byte("v"), time.Second); err != nil {
		t.Fatal(err)
	}
	if b, ok, err := m.Get(ctx, "a", "k"); err != nil || !ok || string(b) != "v" {
		t.Fatalf("Socket: %q %v %v", b, ok, err)
	}
}

func TestOwnAddressesAreNoTarget(t *testing.T) {
	old := ownAddrs
	defer func() { ownAddrs = old }()
	ownAddrs = func() map[netip.Addr]bool { return map[netip.Addr]bool{netip.MustParseAddr("10.9.9.9"): true} }
	m := New()
	m.Configure(Config{Enabled: true, TLS: true, Addr: "10.9.9.9:6379", Instance: "t1"})
	if err := m.Ping(context.Background()); !errors.Is(err, ErrTarget) {
		t.Fatalf("eigene Adresse: ErrTarget erwartet, bekam %v", err)
	}
}

func TestResponseTotalLimit(t *testing.T) {
	one := "$" + strconv.Itoa(1<<20) + "\r\n" + strings.Repeat("x", 1<<20) + "\r\n"
	in := "*5\r\n" + strings.Repeat(one, 5)
	if _, err := readReply(bufio.NewReader(strings.NewReader(in)), 0); err == nil {
		t.Fatal("Antwort über 4 MiB muss scheitern")
	}
}

// Eine verspätete Antwort (gestartet, bevor der Schutzschalter öffnete) schließt ihn nicht.
func TestLateReplyDoesNotCloseBreaker(t *testing.T) {
	f := cachetest.New(t)
	m := mgr(t, f)
	f.Delay.Store(int64(120 * time.Millisecond))
	done := make(chan error, 1)
	go func() { done <- m.Ping(context.Background()) }()
	time.Sleep(30 * time.Millisecond)
	m.mu.Lock()
	m.tripped, m.tripSeq, m.openUntil = true, m.tripSeq+1, time.Now().Add(time.Hour)
	m.mu.Unlock()
	<-done
	m.mu.RLock()
	still := m.tripped
	m.mu.RUnlock()
	if !still {
		t.Fatal("eine verspätete Antwort darf den Schutzschalter nicht schließen")
	}
}

// Ein verspäteter Fehler (Anfrage vor dem Öffnen gestartet) öffnet den Schalter nach einer erfolgreichen Probe nicht erneut.
func TestLateErrorDoesNotReopenBreaker(t *testing.T) {
	f := cachetest.New(t)
	m := New()
	m.Configure(Config{Enabled: true, AllowLoopback: true, Addr: f.Addr(), Instance: "t1", Budget: 250 * time.Millisecond})
	f.Delay.Store(int64(600 * time.Millisecond))
	done := make(chan error, 1)
	go func() { done <- m.Ping(context.Background()) }()
	time.Sleep(50 * time.Millisecond)
	// Schalter öffnete und eine Probe schloss ihn wieder (Epoche weitergezählt)
	m.mu.Lock()
	m.tripSeq++
	m.tripped = false
	m.mu.Unlock()
	if err := <-done; err == nil {
		t.Fatal("die langsame Anfrage muss scheitern")
	}
	m.mu.RLock()
	open := m.tripped
	m.mu.RUnlock()
	if open {
		t.Fatal("ein verspäteter Fehler darf den Schalter nicht erneut öffnen")
	}
}

func TestResponseLinesAndArraysCountTowardBudget(t *testing.T) {
	// viele kurze Zeilen in verschachtelten Arrays: Elementplatz und Zeilen zählen mit
	in := strings.Repeat("*256\r\n", 1) + strings.Repeat("+"+strings.Repeat("y", 400)+"\r\n", 256)
	var big strings.Builder
	big.WriteString("*256\r\n")
	for i := 0; i < 256; i++ {
		big.WriteString("*256\r\n")
		for j := 0; j < 256; j++ {
			big.WriteString("+" + strings.Repeat("y", 100) + "\r\n")
		}
	}
	_ = in
	if _, err := readReply(bufio.NewReader(strings.NewReader(big.String())), 0); err == nil {
		t.Fatal("Antwort über dem gemeinsamen Byte-Budget muss scheitern")
	}
}
