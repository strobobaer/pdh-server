package web

import (
	"context"
	"errors"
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
	cache.Default().Configure(cache.Config{Enabled: true, AllowLoopback: true, Addr: f.Addr(), Instance: "test", Budget: 300 * time.Millisecond, BreakerFor: 100 * time.Millisecond})
	t.Cleanup(func() {
		cache.Default().Configure(cache.Config{})
		adminHomeRevoke("u-cache", "")
	})
	return f
}

func TestCacheConfigLocalAndExternal(t *testing.T) {
	loc := cacheConfig(cacheStored{Mode: cacheModeLocal, Addr: "fremd:1", User: "x", Password: "pw", Instance: "0123456789abcdef"}, true)
	if loc.Addr != "127.0.0.1:6380" || loc.User != "pdh" || loc.TLS || !loc.Enabled || loc.Password != "pw" || !loc.AllowLoopback {
		t.Fatalf("lokal muss immer 127.0.0.1 und Benutzer pdh sein: %+v", loc)
	}
	ext := cacheConfig(cacheStored{Mode: cacheModeExternal, Addr: "valkey.firma.local:6379", User: "u", Password: "pw", TLS: true}, true)
	if ext.Addr != "valkey.firma.local:6379" || ext.User != "u" || !ext.TLS || ext.AllowLoopback {
		t.Fatalf("extern: %+v", ext)
	}
	if cacheConfig(cacheStored{Mode: cacheModeOff}, false).Enabled {
		t.Fatal("aus muss aus bleiben")
	}
}

const testInst = "0123456789abcdef"

func TestCacheConfigOK(t *testing.T) {
	if cacheConfigOK(cacheStored{Mode: cacheModeExternal, Addr: "10.0.0.5:6379", Instance: testInst}) {
		t.Fatal("extern ohne TLS ist nicht zulässig")
	}
	if cacheConfigOK(cacheStored{Mode: cacheModeLocal, Password: "x"}) {
		t.Fatal("ohne Installationskennung nie")
	}
	if cacheConfigOK(cacheStored{Mode: cacheModeLocal, Instance: testInst}) {
		t.Fatal("lokal ohne Kennwort ist nicht einsatzbereit")
	}
	if !cacheConfigOK(cacheStored{Mode: cacheModeLocal, Password: "x", Instance: testInst}) {
		t.Fatal("lokal mit Kennwort ist einsatzbereit")
	}
	for _, bad := range []string{"", "nurhost", "host:0", "host:99999", "host:abc", ":6379"} {
		if cacheConfigOK(cacheStored{Mode: cacheModeExternal, Addr: bad, TLS: true, Instance: testInst}) {
			t.Errorf("Adresse %q darf nicht gelten", bad)
		}
	}
	if !cacheConfigOK(cacheStored{Mode: cacheModeExternal, Addr: "10.0.0.5:6379", TLS: true, Instance: testInst}) {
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

// Freigaben der Abteilungsgrenze liegen nie im Zwischenspeicher: auch bei eingeschaltetem Valkey gilt nur der Speicher
// des Servers, und ein Ausfall von Valkey ändert nichts (Zurückziehen hängt nicht von Valkey ab).
func TestAdminGrantsNeverTouchValkey(t *testing.T) {
	f := useFakeCache(t)
	before := f.Cmds.Load()
	adminHomeGrant("u-cache", "fp1", "dept-1")
	if got, until := adminHomeGrantedUntil("u-cache", "fp1"); len(got) != 1 || got[0] != "dept-1" || !until.After(time.Now()) {
		t.Fatalf("Freigabe aus dem Speicher des Servers erwartet, bekam %v %v", got, until)
	}
	f.Down.Store(true)
	if got, _ := adminHomeGrantedUntil("u-cache", "fp1"); len(got) != 1 {
		t.Fatal("Valkey-Ausfall darf die Freigabe nicht berühren")
	}
	adminHomeRevoke("u-cache", "fp1")
	if got, _ := adminHomeGrantedUntil("u-cache", "fp1"); len(got) != 0 {
		t.Fatal("Zurückziehen muss ohne Valkey wirken")
	}
	f.Down.Store(false)
	if f.Cmds.Load() != before {
		t.Fatalf("Freigaben haben Valkey angesprochen (%d Befehle)", f.Cmds.Load()-before)
	}
	for _, k := range f.Keys() {
		if strings.Contains(k, "grant") {
			t.Fatalf("Freigabe im Zwischenspeicher: %s", k)
		}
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

func TestCacheBindTiesPasswordToTarget(t *testing.T) {
	a := cacheBind(cacheModeExternal, "valkey.firma.local:6379", "u")
	if a == cacheBind(cacheModeExternal, "andere.firma.local:6379", "u") || a == cacheBind(cacheModeExternal, "valkey.firma.local:6379", "v") ||
		a == cacheBind(cacheModeLocal, "valkey.firma.local:6379", "u") {
		t.Fatal("Adresse, Benutzer und Modus müssen das Kennwort binden")
	}
	if cacheBind(cacheModeLocal, "x:1", "y") != cacheBind(cacheModeLocal, "", "") {
		t.Fatal("lokal ist das Ziel fest")
	}
}

func TestCacheErrorTextsAreFixed(t *testing.T) {
	for _, e := range []error{cache.ErrAuth, cache.ErrTarget, cache.ErrPlain, cache.ErrProtocol, cache.ErrTimeout, cache.ErrUnavailable,
		errors.New("WRONGPASS invalid password 10.0.0.9:6379 geheim")} {
		got := cacheTestMsg(e).Error()
		if strings.Contains(got, "WRONGPASS") || strings.Contains(got, "10.0.0.9") || strings.Contains(got, "geheim") {
			t.Errorf("rohe Daten in der Anzeige: %q", got)
		}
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
	_ = cache.Default().Set(context.Background(), cacheAreaUploads, "k", []byte("0"), time.Second)
	for _, k := range f.Keys() {
		if !strings.HasPrefix(k, "pdh:v1:test:") {
			t.Errorf("Schlüssel ohne Version und Installation: %s", k)
		}
		if strings.Contains(k, "Kennwort") || strings.Contains(k, "password") {
			t.Errorf("Schlüssel enthält Klartext: %s", k)
		}
	}
}
