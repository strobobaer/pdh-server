package cache

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/cache/cachetest"
)

func mgr(t *testing.T, f *cachetest.Fake) *Manager {
	t.Helper()
	m := New()
	m.Configure(Config{Enabled: true, Addr: f.Addr(), Password: f.Password, Instance: "t1", OpTimeout: 300 * time.Millisecond, BreakerFor: 150 * time.Millisecond})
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
		if strings.HasPrefix(k, "pdh:v1:t1:grants:1:u1") {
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

func TestGenerationVisibleAcrossProcessesWithinTTL(t *testing.T) {
	f := cachetest.New(t)
	a, b := mgr(t, f), mgr(t, f)
	ctx := context.Background()
	_ = a.Set(ctx, "x", "k", []byte("v"), time.Minute)
	// b startete nach a und hat den Bereich schon entwertet; a muss nach genTTL die neue Generation sehen
	_, _, _ = b.Get(ctx, "x", "k")
	time.Sleep(genTTL + 100*time.Millisecond)
	if _, ok, _ := a.Get(ctx, "x", "k"); ok {
		t.Fatal("a muss die Entwertung durch b sehen")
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
	m.Configure(Config{Enabled: true, Addr: f.Addr(), OpTimeout: 40 * time.Millisecond})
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
	m.Configure(Config{Enabled: true, Addr: f.Addr(), Password: "falsch", OpTimeout: 300 * time.Millisecond})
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
	if err := m.SetAt(ctx, "a", gen, "k", []byte("alt"), time.Minute); err != nil { // Leser schreibt verspätet
		t.Fatal(err)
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
