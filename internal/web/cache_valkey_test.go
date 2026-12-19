package web

import (
	"context"
	"os"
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
	if loc.Socket != "/run/pdh-valkey/valkey.sock" || loc.Addr != "" || loc.User != "pdh" || loc.TLS || !loc.Enabled || loc.Password != "pw" || loc.AllowLoopback {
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
// Wächter: Berechtigungsentscheidungen liegen nie im Zwischenspeicher. Nur cache_valkey.go (und /health in cmd/server) darf
// das Cache-Paket ansprechen; vor allem diese Dateien dürfen es nie.
func TestNoPermissionDecisionsInCache(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") || n == "cache_valkey.go" {
			continue
		}
		b, _ := os.ReadFile(n)
		if strings.Contains(string(b), "pdh/internal/core/cache") || strings.Contains(string(b), "cacheOn()") || strings.Contains(string(b), "cache.Default()") {
			t.Errorf("%s nutzt den Zwischenspeicher – Berechtigungsentscheidungen (Freigaben, Dateisicht, Netze, Rechte) dürfen dort nie liegen", n)
		}
	}
	for _, n := range []string{"uploads_sight.go", "auth_nets.go", "admin_home.go", "perm_gate.go"} {
		if _, err := os.Stat(n); err != nil {
			t.Errorf("%s fehlt: Wächter ist veraltet", n)
		}
	}
}

func TestCacheKeysAreVersionedAndNamespaced(t *testing.T) {
	f := useFakeCache(t)
	_ = cache.Default().Set(context.Background(), cacheAreaGeneral, "k", []byte("0"), time.Second)
	for _, k := range f.Keys() {
		if !strings.HasPrefix(k, "pdh:v1:test:") {
			t.Errorf("Schlüssel ohne Version und Installation: %s", k)
		}
		if strings.Contains(k, "Kennwort") || strings.Contains(k, "password") {
			t.Errorf("Schlüssel enthält Klartext: %s", k)
		}
	}
}
