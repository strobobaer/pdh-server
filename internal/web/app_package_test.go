package web

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/golang-jwt/jwt/v5"
)

// testManifest baut ein kleines binäres AndroidManifest.xml mit Paketname und Version.
func testManifest(id, version string, utf8 bool) []byte {
	le := binary.LittleEndian
	strs := []string{"package", "versionName", id, version}
	var data []byte
	var offs []uint32
	for _, s := range strs {
		offs = append(offs, uint32(len(data)))
		if utf8 {
			data = append(append(append(data, byte(len(s)), byte(len(s))), s...), 0)
			continue
		}
		data = le.AppendUint16(data, uint16(len(s)))
		for _, u := range utf16.Encode([]rune(s)) {
			data = le.AppendUint16(data, u)
		}
		data = le.AppendUint16(data, 0)
	}
	flags := uint32(0)
	if utf8 {
		flags = 0x100
	}
	start := uint32(28 + 4*len(strs))
	pool := le.AppendUint32([]byte{1, 0, 28, 0}, start+uint32(len(data)))
	for _, v := range append([]uint32{uint32(len(strs)), 0, flags, start, 0}, offs...) {
		pool = le.AppendUint32(pool, v)
	}
	pool = append(pool, data...)
	el := le.AppendUint32([]byte{2, 1, 16, 0}, 36+2*20)
	for _, v := range []uint32{1, ^uint32(0), ^uint32(0), 0} {
		el = le.AppendUint32(el, v)
	}
	for _, v := range []uint16{20, 20, 2, 0, 0, 0} {
		el = le.AppendUint16(el, v)
	}
	for i := uint32(0); i < 2; i++ {
		for _, v := range []uint32{^uint32(0), i, i + 2, 0x03000008, i + 2} {
			el = le.AppendUint32(el, v)
		}
	}
	return append(append(le.AppendUint32([]byte{3, 0, 8, 0}, uint32(8+len(pool)+len(el))), pool...), el...)
}

func testAPK(t *testing.T, manifest []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, err := z.Create("AndroidManifest.xml")
	if err == nil {
		_, err = w.Write(manifest)
	}
	if err == nil {
		err = z.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestAppPackageStore(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, utf8 := range []bool{true, false} {
		p, err := appPackageStore(bytes.NewReader(testAPK(t, testManifest("de.pdh.app", "1.2.0", utf8))))
		if err != nil || p.Version != "1.2.0" || !appPackageFileRe.MatchString(p.File) || p.Size == 0 {
			t.Fatalf("utf8=%v: %+v %v", utf8, p, err)
		}
		_ = os.Remove(p.path())
	}
	for name, raw := range map[string][]byte{
		"kein ZIP":       []byte("hallo"),
		"andere App":     testAPK(t, testManifest("com.example.x", "1.2.0", true)),
		"Version falsch": testAPK(t, testManifest("de.pdh.app", `1"; x`, true)),
		"kein Manifest":  testAPK(t, []byte("<manifest/>")),
	} {
		if p, err := appPackageStore(bytes.NewReader(raw)); err != errAppPackageBad {
			t.Errorf("%s: %+v %v", name, p, err)
		}
	}
	if left, _ := os.ReadDir("uploads/" + appPackageDir); len(left) != 0 {
		t.Errorf("abgewiesene Dateien blieben liegen: %d", len(left))
	}
}

// Beschädigte Dateien dürfen den Leser nie zum Absturz bringen.
func TestApkManifestDamaged(t *testing.T) {
	good := testManifest("de.pdh.app", "1.2.0", true)
	for i := range good {
		apkManifest(good[:i])
		for _, v := range []byte{0, 0x7f, 0xff} {
			bad := bytes.Clone(good)
			bad[i] = v
			apkManifest(bad)
		}
	}
}

func TestAppPackageToken(t *testing.T) {
	h := &Handler{jwtSecret: "geheim"}
	k, err := h.appPackageToken()
	if err != nil || !h.appPackageTokenOK(k) {
		t.Fatalf("eigener Schlüssel abgelehnt: %v", err)
	}
	old, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"exp": time.Now().Add(-time.Minute).Unix()}).SignedString(h.appPackageKey())
	forever, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{}).SignedString(h.appPackageKey())
	session, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte(h.jwtSecret))
	for name, bad := range map[string]string{"leer": "", "abgelaufen": old, "ohne Ablauf": forever, "Sitzungsschlüssel": session, "verändert": strings.ToUpper(k)} {
		if h.appPackageTokenOK(bad) {
			t.Errorf("%s: angenommen", name)
		}
	}
}
