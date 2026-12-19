package web

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/cache"
	"pdh/internal/core/cache/cachetest"
)

// useFakeCache schaltet den Zwischenspeicher dieses Prozesses auf einen Ersatz-Valkey und danach wieder aus.
func useFakeCache(t *testing.T) *cachetest.Fake {
	t.Helper()
	f := cachetest.New(t)
	cache.Default().Configure(cache.Config{Enabled: true, Addr: f.Addr(), Instance: "test", OpTimeout: 300 * time.Millisecond, BreakerFor: 100 * time.Millisecond})
	t.Cleanup(func() {
		cache.Default().Configure(cache.Config{})
		adminHomeRevoke("u-cache", "")
	})
	return f
}

func TestCacheConfigLocalAndExternal(t *testing.T) {
	loc := cacheConfig(cacheStored{Mode: cacheModeLocal, Addr: "fremd:1", User: "x", Password: "pw", Instance: "i"}, true)
	if loc.Addr != "127.0.0.1:6380" || loc.User != "pdh" || loc.TLS || !loc.Enabled || loc.Password != "pw" {
		t.Fatalf("lokal muss immer 127.0.0.1 und Benutzer pdh sein: %+v", loc)
	}
	ext := cacheConfig(cacheStored{Mode: cacheModeExternal, Addr: "valkey.firma.local:6379", User: "u", Password: "pw", TLS: true}, true)
	if ext.Addr != "valkey.firma.local:6379" || ext.User != "u" || !ext.TLS {
		t.Fatalf("extern: %+v", ext)
	}
	if cacheConfig(cacheStored{Mode: cacheModeOff}, false).Enabled {
		t.Fatal("aus muss aus bleiben")
	}
}

func TestCacheConfigOK(t *testing.T) {
	if cacheConfigOK(cacheStored{Mode: cacheModeLocal}) {
		t.Fatal("lokal ohne Kennwort ist nicht einsatzbereit")
	}
	if !cacheConfigOK(cacheStored{Mode: cacheModeLocal, Password: "x"}) {
		t.Fatal("lokal mit Kennwort ist einsatzbereit")
	}
	for _, bad := range []string{"", "nurhost", "host:0", "host:99999", "host:abc", ":6379"} {
		if cacheConfigOK(cacheStored{Mode: cacheModeExternal, Addr: bad}) {
			t.Errorf("Adresse %q darf nicht gelten", bad)
		}
	}
	if !cacheConfigOK(cacheStored{Mode: cacheModeExternal, Addr: "10.0.0.5:6379"}) {
		t.Fatal("gültige Adresse")
	}
}

func TestCacheNewPassword(t *testing.T) {
	re := regexp.MustCompile(`^[A-Za-z0-9]{32}$`)
	a, err := cacheNewPassword()
	if err != nil || !re.MatchString(a) {
		t.Fatalf("Kennwort %q: %v", a, err)
	}
	if b, _ := cacheNewPassword(); a == b {
		t.Fatal("zwei Kennwörter dürfen nicht gleich sein")
	}
}

// Freigaben der Abteilungsgrenze: Mit Zwischenspeicher gilt nur Valkey; jeder Ausfall heißt „keine Freigabe“.
func TestAdminGrantsInValkeyFailClosed(t *testing.T) {
	f := useFakeCache(t)
	adminHomeGrant("u-cache", "fp1", "dept-1")
	got, until := adminHomeGrantedUntil("u-cache", "fp1")
	if len(got) != 1 || got[0] != "dept-1" || !until.After(time.Now()) {
		t.Fatalf("Freigabe aus Valkey erwartet, bekam %v %v", got, until)
	}
	if other, _ := adminHomeGrantedUntil("u-cache", "fp2"); len(other) != 0 {
		t.Fatal("eine andere Sitzung darf die Freigabe nicht sehen")
	}
	if other, _ := adminHomeGrantedUntil("u-fremd", "fp1"); len(other) != 0 {
		t.Fatal("eine andere Person darf die Freigabe nicht sehen")
	}

	// Ausfall: nie eine Freigabe, auch nicht aus dem Speicher des Servers
	f.Down.Store(true)
	if got, _ := adminHomeGrantedUntil("u-cache", "fp1"); len(got) != 0 {
		t.Fatalf("bei Ausfall darf es keine Freigabe geben, bekam %v", got)
	}
	// Zurückziehen während des Ausfalls scheitert in Valkey – nach der Rückkehr darf die Freigabe NICHT wieder gelten
	adminHomeRevoke("u-cache", "fp1")
	f.Down.Store(false)
	time.Sleep(150 * time.Millisecond) // Schutzschalter
	if got, _ := adminHomeGrantedUntil("u-cache", "fp1"); len(got) != 0 {
		t.Fatalf("zurückgezogene Freigabe kehrte nach dem Ausfall zurück: %v", got)
	}
	// und es lässt sich wieder freigeben
	adminHomeGrant("u-cache", "fp1", "dept-2")
	if got, _ := adminHomeGrantedUntil("u-cache", "fp1"); len(got) != 1 || got[0] != "dept-2" {
		t.Fatalf("nach Erholung muss eine neue Freigabe gelten: %v", got)
	}
}

func TestAdminGrantsRevokePersonAndSession(t *testing.T) {
	useFakeCache(t)
	adminHomeGrant("u-cache", "fpA", "d1")
	adminHomeGrant("u-cache", "fpB", "d2")
	adminHomeRevoke("u-cache", "fpA")
	if got, _ := adminHomeGrantedUntil("u-cache", "fpA"); len(got) != 0 {
		t.Fatal("Sitzung A zurückgezogen")
	}
	if got, _ := adminHomeGrantedUntil("u-cache", "fpB"); len(got) != 1 {
		t.Fatal("Sitzung B bleibt")
	}
	adminHomeRevoke("u-cache", "")
	if got, _ := adminHomeGrantedUntil("u-cache", "fpB"); len(got) != 0 {
		t.Fatal("alle Sitzungen der Person zurückgezogen")
	}
}

// Nach einem Neustart des PDH (neue Einrichtung) gelten Freigaben aus der Zeit davor nicht mehr – wie im Speicher.
func TestAdminGrantsDoNotSurviveRestart(t *testing.T) {
	f := useFakeCache(t)
	adminHomeGrant("u-cache", "fp1", "dept-1")
	cache.Default().Configure(cache.Config{Enabled: true, Addr: f.Addr(), Instance: "test", OpTimeout: 300 * time.Millisecond})
	if got, _ := adminHomeGrantedUntil("u-cache", "fp1"); len(got) != 0 {
		t.Fatalf("Freigabe überlebte den Neustart: %v", got)
	}
}

// Ohne Zwischenspeicher bleibt alles wie bisher (Speicher des Servers).
func TestAdminGrantsMemoryWhenCacheOff(t *testing.T) {
	cache.Default().Configure(cache.Config{})
	adminHomeGrant("u-mem", "fp", "dept-1")
	t.Cleanup(func() { adminHomeRevoke("u-mem", "") })
	if got := adminHomeGranted("u-mem", "fp"); len(got) != 1 {
		t.Fatalf("Speicher des Servers erwartet: %v", got)
	}
}

func TestAdminGrantsFlush(t *testing.T) {
	useFakeCache(t)
	adminHomeGrant("u-cache", "fp", "d1")
	adminHomeGrantsFlush()
	if got, _ := adminHomeGrantedUntil("u-cache", "fp"); len(got) != 0 {
		t.Fatal("nach „Leeren“ keine Freigabe")
	}
}

// Sicht auf Dateien: nur eine der drei bekannten Antworten zählt als Treffer; Fehler und Müll = nicht gefunden.
func TestUploadSightFromCacheFailClosed(t *testing.T) {
	f := useFakeCache(t)
	ctx := context.Background()
	key := "u|ticket|1|"
	if _, ok := uploadSightFromCache(ctx, key); ok {
		t.Fatal("leer = kein Treffer")
	}
	g, err := cache.Default().Generation(ctx, cacheAreaUploads)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		val  string
		want uploadSight
		ok   bool
	}{{"0", sightYes, true}, {"1", sightNo, true}, {"2", sightGone, true}, {"9", 0, false}, {"x", 0, false}, {"00", 0, false}} {
		_ = cache.Default().SetAt(ctx, cacheAreaUploads, g, uploadSightCacheKey(key), []byte(c.val), time.Minute)
		got, ok := uploadSightFromCache(ctx, key)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("Wert %q: %v %v, erwartet %v %v", c.val, got, ok, c.want, c.ok)
		}
	}
	_ = cache.Default().SetAt(ctx, cacheAreaUploads, g, uploadSightCacheKey(key), []byte("0"), time.Minute)
	f.Down.Store(true)
	if res, ok := uploadSightFromCache(ctx, key); ok {
		t.Fatalf("bei Ausfall darf es keinen Treffer geben (bekam %v) – „Ja“ nie aus einem Fehlerpfad", res)
	}
}

func TestUploadSightCacheKeyHidesNames(t *testing.T) {
	k := uploadSightCacheKey("user-123|ticket|abc|pub")
	if strings.Contains(k, "user") || strings.Contains(k, "ticket") || len(k) != 32 {
		t.Fatalf("Schlüssel soll ein Hash sein: %s", k)
	}
}

func TestUploadSightLocalTTL(t *testing.T) {
	cache.Default().Configure(cache.Config{})
	if uploadSightLocalTTL() != uploadsSightTTL {
		t.Fatal("ohne Zwischenspeicher gilt die bisherige Dauer")
	}
	useFakeCache(t)
	if uploadSightLocalTTL() > 2*time.Second {
		t.Fatal("mit Zwischenspeicher gilt der Speicher des Servers nur kurz")
	}
}

func TestCacheKeysAreVersionedAndNamespaced(t *testing.T) {
	f := useFakeCache(t)
	adminHomeGrant("u-cache", "fp", "d")
	for _, k := range f.Keys() {
		if !strings.HasPrefix(k, "pdh:v1:test:") {
			t.Errorf("Schlüssel ohne Version und Installation: %s", k)
		}
		if strings.Contains(k, "Kennwort") || strings.Contains(k, "password") {
			t.Errorf("Schlüssel enthält Klartext: %s", k)
		}
	}
}
