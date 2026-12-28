package totp

import (
	"testing"
	"time"
)

// RFC 6238, Anhang B (SHA-1, Geheimnis "12345678901234567890"); 6 Stellen = die letzten 6 der 8 Stellen.
func TestRFC6238Vectors(t *testing.T) {
	secret := []byte("12345678901234567890")
	for _, v := range []struct {
		unix int64
		code string
	}{{59, "287082"}, {1111111109, "081804"}, {1111111111, "050471"}, {1234567890, "005924"}, {2000000000, "279037"}, {20000000000, "353130"}} {
		if got := Code(secret, Step(time.Unix(v.unix, 0))); got != v.code {
			t.Errorf("t=%d: %s statt %s", v.unix, got, v.code)
		}
	}
}

func TestVerifyWindowAndReplay(t *testing.T) {
	secret := []byte("12345678901234567890")
	now := time.Unix(1111111111, 0)
	cur := Step(now)
	for _, d := range []int64{-1, 0, 1} {
		if st, ok := Verify(secret, Code(secret, cur+d), now, 0); !ok || st != cur+d {
			t.Errorf("Schritt %d nicht angenommen", d)
		}
	}
	if _, ok := Verify(secret, Code(secret, cur-2), now, 0); ok {
		t.Error("zu alter Code angenommen")
	}
	if _, ok := Verify(secret, Code(secret, cur), now, cur); ok {
		t.Error("derselbe Code zweimal angenommen")
	}
	if _, ok := Verify(secret, Code(secret, cur-1), now, cur); ok {
		t.Error("älterer Code nach neuerem angenommen")
	}
	if _, ok := Verify(secret, " 050 471 ", now, 0); !ok {
		t.Error("Leerzeichen nicht toleriert")
	}
	for _, bad := range []string{"", "12345", "1234567", "abcdef"} {
		if _, ok := Verify(secret, bad, now, 0); ok {
			t.Errorf("%q angenommen", bad)
		}
	}
}

func TestSecretAndBackupCodes(t *testing.T) {
	s, err := NewSecret()
	if err != nil || len(s) != 20 {
		t.Fatal("Geheimnis", err, len(s))
	}
	back, err := DecodeSecret(EncodeSecret(s))
	if err != nil || string(back) != string(s) {
		t.Fatal("Base32 hin und zurück", err)
	}
	codes, err := NewBackupCodes()
	if err != nil || len(codes) != 10 {
		t.Fatal("10 Ersatzcodes erwartet", err)
	}
	seen := map[string]bool{}
	for _, c := range codes {
		if len(NormalizeBackup(c)) != 10 || seen[c] {
			t.Errorf("Ersatzcode %q", c)
		}
		seen[c] = true
	}
	h := HashBackup("u1", codes[0])
	if h == codes[0] || h != HashBackup("u1", " "+NormalizeBackup(codes[0])+" ") || h == HashBackup("u2", codes[0]) {
		t.Error("Prüfsumme falsch")
	}
}
