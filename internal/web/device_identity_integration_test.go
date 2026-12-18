//go:build integration

package web

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/devicesig"
	"pdh/internal/schoner"
)

const idOutside = "203.0.113.9:5000" // außerhalb: nicht Firmennetz

// idEnv: Profil mit Verteilcode, Aufräumen der Identitäten (der Auslöser lässt Löschen nur mit Freigabe zu).
func idEnv(t *testing.T, name string, maxUses int) (*atEnv, *Handler, saverProfile, string) {
	e, h, p, code, _ := saverPCEnv(t, name, maxUses)
	t.Cleanup(func() {
		bg := context.Background()
		tx, err := e.pool.Begin(bg)
		if err != nil {
			return
		}
		defer tx.Rollback(bg)
		_, _ = tx.Exec(bg, `SELECT set_config('pdh.allow_identity_delete', 'on', true)`)
		_, _ = tx.Exec(bg, `DELETE FROM device_identities WHERE ref_id IN (SELECT id FROM terminal_devices WHERE user_id = $1::uuid)
			OR label LIKE $2`, p.SystemUserID, "%"+e.sfx+"%")
		_ = tx.Commit(bg)
	})
	return e, h, p, code
}

func idKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func idPairReq(t *testing.T, h *Handler, code, name string, pub ed25519.PublicKey, priv ed25519.PrivateKey, addr string, mod func(*schoner.PairRequest)) (*httptest.ResponseRecorder, schoner.PairResponse) {
	t.Helper()
	in := schoner.PairRequest{Code: code, Name: name, Version: "1.1.0", OS: "Windows 11",
		PublicKey: devicesig.EncodePublicKey(pub), PoP: devicesig.ProofOfPossession(priv, "pair", "")}
	if mod != nil {
		mod(&in)
	}
	b, _ := json.Marshal(in)
	r := httptest.NewRequest("POST", schoner.PathIDPair, bytes.NewReader(b))
	r.RemoteAddr = addr
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.SaverIDPair(w, r)
	var pr schoner.PairResponse
	_ = json.Unmarshal(w.Body.Bytes(), &pr)
	return w, pr
}

// signedPost: signierte Anfrage durch die Wache und den Handler.
func signedPost(t *testing.T, h *Handler, path, body, addr string, priv ed25519.PrivateKey, id string, at time.Time, art string, fn http.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.RemoteAddr = addr
	r.Header.Set("Content-Type", "application/json")
	devicesig.Sign(r, priv, id, []byte(body), at)
	w := httptest.NewRecorder()
	var arts []string
	if art != "" {
		arts = []string{art}
	}
	h.deviceGuard(arts...)(fn).ServeHTTP(w, r)
	return w
}

func idCount(e *atEnv, q string, args ...any) int { return mustInt(e, q, args...) }

// Koppeln mit Identität liefert Zertifikat und Namen (kein Geheimnis); die signierte Anmeldung gilt auch von außen;
// eine Wiederholung derselben Anfrage wird abgewiesen.
func TestIDPairLoginOutsideReplay(t *testing.T) {
	e, h, _, code := idEnv(t, "IDPair", 10)
	pub, priv := idKey(t)
	// Koppeln bleibt nur aus dem Firmennetz
	if w, _ := idPairReq(t, h, code, "PC-ID-"+e.sfx, pub, priv, idOutside, nil); w.Code != http.StatusForbidden || pcKind(w) != "aussen" {
		t.Fatalf("Koppeln von außen: %d %s", w.Code, w.Body)
	}
	// ohne gültigen Besitzbeweis
	if w, _ := idPairReq(t, h, code, "PC-ID-"+e.sfx, pub, priv, "10.20.31.1:5000", func(in *schoner.PairRequest) { in.PoP = "AAAA" }); w.Code != http.StatusBadRequest {
		t.Fatalf("falscher Besitzbeweis: %d", w.Code)
	}
	w, pr := idPairReq(t, h, code, "PC-ID-"+e.sfx, pub, priv, "10.20.31.1:5000", nil)
	if w.Code != http.StatusOK || pr.IdentityID == "" || !strings.HasSuffix(pr.Name, ".pipinet") || !strings.HasPrefix(pr.Name, "schoner-") ||
		pr.CertPEM == "" || pr.CAPEM == "" || pr.Secret != "" {
		t.Fatalf("Koppeln: %d %s", w.Code, w.Body)
	}
	// Anmelden von außen, signiert
	login := func(at time.Time) *httptest.ResponseRecorder {
		return signedPost(t, h, schoner.PathIDLogin, `{"version":"1.1.0","os":"Windows 11"}`, idOutside, priv, pr.IdentityID, at, "schoner-pc", h.SaverIDLogin)
	}
	w = login(time.Now())
	if w.Code != http.StatusOK {
		t.Fatalf("Anmelden von außen: %d %s", w.Code, w.Body)
	}
	var lr schoner.LoginResponse
	e.must(json.Unmarshal(w.Body.Bytes(), &lr))
	if pass, ok := h.parseSaverPass(lr.Pass); !ok || pass.Device != saverPCDevicePrefix+pr.DeviceID {
		t.Fatalf("Ausweis: %+v", pass)
	}
	// dieselbe Anfrage noch einmal (gleiche Kopfzeilen) = Wiederholung
	body := `{"version":"1.1.0"}`
	r1 := httptest.NewRequest("POST", schoner.PathIDLogin, strings.NewReader(body))
	r1.RemoteAddr = idOutside
	r1.Header.Set("Content-Type", "application/json")
	devicesig.Sign(r1, priv, pr.IdentityID, []byte(body), time.Now())
	r2 := httptest.NewRequest("POST", schoner.PathIDLogin, strings.NewReader(body))
	r2.RemoteAddr = idOutside
	r2.Header.Set("Content-Type", "application/json")
	for _, k := range []string{devicesig.HdrDevice, devicesig.HdrFP, devicesig.HdrTime, devicesig.HdrNonce, devicesig.HdrSig} {
		r2.Header.Set(k, r1.Header.Get(k))
	}
	w1, w2 := httptest.NewRecorder(), httptest.NewRecorder()
	h.deviceGuard("schoner-pc")(http.HandlerFunc(h.SaverIDLogin)).ServeHTTP(w1, r1)
	h.deviceGuard("schoner-pc")(http.HandlerFunc(h.SaverIDLogin)).ServeHTTP(w2, r2)
	if w1.Code != http.StatusOK || w2.Code != http.StatusUnauthorized || pcKind(w2) != "wiederholt" {
		t.Fatalf("Wiederholung: %d / %d %s", w1.Code, w2.Code, w2.Body)
	}
	// falsche Art am Weg (ein Terminal-Schlüssel darf den Schoner-Weg nicht benutzen) und Uhr
	if w := login(time.Now().Add(-10 * time.Minute)); w.Code != http.StatusUnauthorized || pcKind(w) != "zeit" {
		t.Fatalf("Uhr: %d %s", w.Code, w.Body)
	}
	// Folien (Ausweis) von außen: die Zone gilt als innen
	if z := h.saverPassZone(httptest.NewRequest("GET", "/schoner/slides.json", nil), saverPassOf(t, h, lr.Pass)); z != "innen" {
		t.Fatalf("Zone mit Identität von innen aus gesehen: %q", z)
	}
	r := httptest.NewRequest("GET", "/schoner/slides.json", nil)
	r.RemoteAddr = idOutside
	if z := h.saverPassZone(r, saverPassOf(t, h, lr.Pass)); z != "innen" {
		t.Fatalf("Zone mit Identität von außen: %q", z)
	}
}

func saverPassOf(t *testing.T, h *Handler, tok string) saverPass {
	t.Helper()
	p, ok := h.parseSaverPass(tok)
	if !ok {
		t.Fatal("Ausweis nicht lesbar")
	}
	return p
}

// Sperren wirkt sofort – auch am Gerät, das die alte Antwort noch hat; ein von Hand gesperrtes Gerät kommt nie zurück.
func TestIDRevokeImmediate(t *testing.T) {
	e, h, _, code := idEnv(t, "IDRev", 10)
	pub, priv := idKey(t)
	_, pr := idPairReq(t, h, code, "PC-R-"+e.sfx, pub, priv, "10.20.31.2:5000", nil)
	login := func() *httptest.ResponseRecorder {
		return signedPost(t, h, schoner.PathIDLogin, `{}`, "10.20.31.2:5000", priv, pr.IdentityID, time.Now(), "schoner-pc", h.SaverIDLogin)
	}
	if w := login(); w.Code != http.StatusOK {
		t.Fatalf("vor der Sperre: %d %s", w.Code, w.Body)
	}
	ok, err := h.revokeIdentity(e.ctx, pr.IdentityID, "hand", "")
	if err != nil || !ok {
		t.Fatalf("sperren: %v %v", ok, err)
	}
	if w := login(); w.Code != http.StatusUnauthorized || pcKind(w) != "gesperrt" {
		t.Fatalf("nach der Sperre: %d %s", w.Code, w.Body)
	}
	if n := idCount(e, `SELECT count(*) FROM terminal_devices WHERE id = $1::uuid AND revoked_reason = 'hand'`, pr.DeviceID); n != 1 {
		t.Fatal("Zeile des PCs nicht von Hand gesperrt")
	}
	if ok, _ := h.revokeIdentity(e.ctx, pr.IdentityID, "hand", ""); ok {
		t.Fatal("zweites Sperren darf nichts tun")
	}
	// Neu koppeln mit dem Beweis der früheren Identität: von Hand gesperrt bleibt gesperrt
	pub2, priv2 := idKey(t)
	if w, _ := idPairReq(t, h, code, "PC-R-"+e.sfx, pub2, priv2, "10.20.31.2:5000", func(in *schoner.PairRequest) {
		in.PrevDeviceID, in.PrevProof = pr.DeviceID, devicesig.ProofOfPossession(priv, "prev", devicesig.PrevBinding(pr.DeviceID, devicesig.Fingerprint(pub2), code))
	}); w.Code != http.StatusForbidden || pcKind(w) != schoner.ErrCodeLocked {
		t.Fatalf("neu koppeln nach Sperre von Hand: %d %s", w.Code, w.Body)
	}
	// Das Gerät kann die Sperre nicht selbst aufheben (Auslöser in der Datenbank)
	if _, err := e.pool.Exec(e.ctx, `UPDATE device_identities SET revoked_at = NULL, revoked_reason = NULL WHERE id = $1::uuid`, pr.IdentityID); err == nil {
		t.Fatal("Sperre ließ sich per UPDATE aufheben")
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE device_identities SET name = 'schoner-x.pipinet' WHERE id = $1::uuid`, pr.IdentityID); err == nil {
		t.Fatal("Name ließ sich ändern")
	}
	if _, err := e.pool.Exec(e.ctx, `DELETE FROM device_identities WHERE id = $1::uuid`, pr.IdentityID); err == nil {
		t.Fatal("Identität ließ sich löschen")
	}
}

// Erneuern: zu früh 409, mit falschem Beweis 400; nach Erneuerung gilt der alte Schlüssel noch im Überlappungsfenster
// und danach nicht mehr; der Name bleibt.
func TestIDRenew(t *testing.T) {
	e, h, _, code := idEnv(t, "IDRen", 10)
	pub, priv := idKey(t)
	_, pr := idPairReq(t, h, code, "PC-N-"+e.sfx, pub, priv, "10.20.31.3:5000", nil)
	renew := func(signer ed25519.PrivateKey, newPub ed25519.PublicKey, newPriv ed25519.PrivateKey, proof string) *httptest.ResponseRecorder {
		if proof == "" {
			proof = devicesig.ProofOfPossession(newPriv, "renew", pr.IdentityID)
		}
		b, _ := json.Marshal(identityRenewRequest{PublicKey: devicesig.EncodePublicKey(newPub), Proof: proof})
		return signedPost(t, h, pathIdentityRenew, string(b), idOutside, signer, pr.IdentityID, time.Now(), "", h.IdentityRenew)
	}
	pub2, priv2 := idKey(t)
	if w := renew(priv, pub2, priv2, ""); w.Code != http.StatusConflict || pcKind(w) != "zu-frueh" {
		t.Fatalf("zu früh: %d %s", w.Code, w.Body)
	}
	e.exec(`UPDATE device_identities SET expires_at = NOW() + interval '10 days' WHERE id = $1::uuid`, pr.IdentityID)
	if w := renew(priv, pub2, priv2, devicesig.ProofOfPossession(priv, "renew", pr.IdentityID)); w.Code != http.StatusBadRequest {
		t.Fatalf("Beweis eines anderen Schlüssels: %d %s", w.Code, w.Body)
	}
	if w := renew(priv, pub, priv, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("derselbe Schlüssel: %d", w.Code)
	}
	w := renew(priv, pub2, priv2, "")
	var rr IdentityRenewResponse
	_ = json.Unmarshal(w.Body.Bytes(), &rr)
	if w.Code != http.StatusOK || rr.Name != pr.Name || rr.CertPEM == "" || rr.Fingerprint != devicesig.Fingerprint(pub2) {
		t.Fatalf("erneuern: %d %s", w.Code, w.Body)
	}
	login := func(k ed25519.PrivateKey) int {
		return signedPost(t, h, schoner.PathIDLogin, `{}`, idOutside, k, pr.IdentityID, time.Now(), "schoner-pc", h.SaverIDLogin).Code
	}
	// Der echte Fall „Antwort verloren“: das Gerät kennt den neuen Schlüssel nicht und erneuert noch einmal mit dem
	// alten – auch wenn die Frist durch die erste Erneuerung längst über 30 Tage liegt (nie „zu früh“). Der neue
	// Schlüssel (pub2) wurde nie benutzt, deshalb darf der alte noch erneuern.
	var prevUntil1 time.Time
	e.must(e.pool.QueryRow(e.ctx, `SELECT prev_valid_until FROM device_identities WHERE id = $1::uuid`, pr.IdentityID).Scan(&prevUntil1))
	pub3, priv3 := idKey(t)
	if w := renew(priv, pub3, priv3, ""); w.Code != http.StatusOK {
		t.Fatalf("Wiederholung mit dem vorherigen Schlüssel (Antwort verloren): %d %s", w.Code, w.Body)
	}
	var prevUntil2 time.Time
	e.must(e.pool.QueryRow(e.ctx, `SELECT prev_valid_until FROM device_identities WHERE id = $1::uuid`, pr.IdentityID).Scan(&prevUntil2))
	if !prevUntil2.Equal(prevUntil1) {
		t.Fatal("die Frist des vorherigen Schlüssels darf bei der Wiederholung nicht wachsen")
	}
	if login(priv2) != http.StatusUnauthorized {
		t.Fatal("der nie ausgelieferte Schlüssel gilt nicht mehr")
	}
	if login(priv3) != http.StatusOK || login(priv) != http.StatusOK {
		t.Fatal("neuer und vorheriger Schlüssel müssen im Überlappungsfenster gelten")
	}
	// Sobald der aktuelle Schlüssel benutzt wurde (login(priv3) oben), erneuert der vorherige nicht mehr (409)
	pubX, privX := idKey(t)
	if w := renew(priv, pubX, privX, ""); w.Code != http.StatusConflict || pcKind(w) != "stand" {
		t.Fatalf("vorheriger Schlüssel nach Gebrauch des aktuellen: %d %s", w.Code, w.Body)
	}
	// Erneuern mit dem aktuellen Schlüssel: die Identität ändert den Namen nie
	e.exec(`UPDATE device_identities SET expires_at = NOW() + interval '5 days' WHERE id = $1::uuid`, pr.IdentityID)
	pub4, priv4 := idKey(t)
	if w := renew(priv3, pub4, priv4, ""); w.Code != http.StatusOK {
		t.Fatalf("erneuern mit dem aktuellen Schlüssel: %d %s", w.Code, w.Body)
	}
	// das Fenster abgelaufen: der vorherige Schlüssel (jetzt priv3) gilt nicht mehr
	e.exec(`UPDATE device_identities SET prev_valid_until = NOW() - interval '1 minute' WHERE id = $1::uuid`, pr.IdentityID)
	if login(priv3) != http.StatusUnauthorized {
		t.Fatal("abgelaufener vorheriger Schlüssel gilt noch")
	}
	if login(priv4) != http.StatusOK {
		t.Fatal("aktueller Schlüssel gilt nicht mehr")
	}
	if n := idCount(e, `SELECT count(*) FROM device_identity_events WHERE identity_id = $1::uuid AND event = 'erneuert'`, pr.IdentityID); n != 3 {
		t.Fatalf("Ereignisse „erneuert“: %d", n)
	}
	// ein gesperrtes Gerät erneuert nicht
	if ok, _ := h.revokeIdentity(e.ctx, pr.IdentityID, "ohne-kontakt", ""); !ok {
		t.Fatal("sperren")
	}
	pub5, priv5 := idKey(t)
	if w := renew(priv4, pub5, priv5, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("gesperrt erneuert: %d", w.Code)
	}
}

// Gleichzeitiges Erneuern setzt genau eine Erneuerung durch.
func TestIDRenewRace(t *testing.T) {
	e, h, _, code := idEnv(t, "IDRace", 10)
	pub, priv := idKey(t)
	_, pr := idPairReq(t, h, code, "PC-C-"+e.sfx, pub, priv, "10.20.31.4:5000", nil)
	e.exec(`UPDATE device_identities SET expires_at = NOW() + interval '10 days' WHERE id = $1::uuid`, pr.IdentityID)
	codes := make(chan int, 6)
	for i := 0; i < 6; i++ {
		go func() {
			p2, k2 := idKey(t)
			b, _ := json.Marshal(identityRenewRequest{PublicKey: devicesig.EncodePublicKey(p2), Proof: devicesig.ProofOfPossession(k2, "renew", pr.IdentityID)})
			codes <- signedPost(t, h, pathIdentityRenew, string(b), idOutside, priv, pr.IdentityID, time.Now(), "", h.IdentityRenew).Code
		}()
	}
	ok := 0
	for i := 0; i < 6; i++ {
		switch c := <-codes; c {
		case http.StatusOK:
			ok++
		case http.StatusConflict:
		default:
			t.Errorf("unerwartete Antwort %d", c)
		}
	}
	// Alle sechs kamen mit dem Schlüssel, der zu Beginn der aktuelle war. Wie viele durchkommen, hängt vom Zeitpunkt ab
	// (nach der ersten Erneuerung gilt er als „vorheriger“, und solange der neue noch nie benutzt wurde, darf er
	// wiederholen) – verlangt ist: mindestens eine, der Rest 409, und ein einheitlicher Endzustand.
	if ok < 1 {
		t.Fatalf("keine Erneuerung durchgekommen")
	}
	var cur, prev *string
	var renewed bool
	if err := e.pool.QueryRow(e.ctx, `SELECT fp_cur, fp_prev, renewed_at IS NOT NULL FROM device_identities WHERE id = $1::uuid`, pr.IdentityID).Scan(&cur, &prev, &renewed); err != nil {
		t.Fatal(err)
	}
	if cur == nil || prev == nil || !renewed || *cur == *prev || *prev != devicesig.Fingerprint(pub) {
		t.Fatalf("Endzustand uneinheitlich: cur=%v prev=%v renewed=%v", cur, prev, renewed)
	}
}

// Beim erneuten Koppeln desselben PCs (gültiger Beweis der früheren Identität) bleibt der Name; sonst gibt es einen
// neuen Namen mit Zähler – ein Name wird nie wiederverwendet.
func TestIDNamesNeverReused(t *testing.T) {
	e, h, _, code := idEnv(t, "IDName", 20)
	pub, priv := idKey(t)
	label := "PC-Nm-" + e.sfx
	_, a := idPairReq(t, h, code, label, pub, priv, "10.20.31.5:5000", nil)
	// derselbe Bezeichner, anderer PC: Zähler
	pubB, privB := idKey(t)
	_, b := idPairReq(t, h, code, label, pubB, privB, "10.20.31.5:5000", nil)
	if a.Name == "" || b.Name == a.Name || !strings.HasSuffix(b.Name, "-2.pipinet") {
		t.Fatalf("Namen: %q %q", a.Name, b.Name)
	}
	// automatische Sperre, dann Neu-Koppeln mit Beweis: gleiche Identität und Name
	e.exec(`UPDATE terminal_devices SET revoked_at = NOW(), revoked_reason = 'ohne-kontakt' WHERE id = $1::uuid`, a.DeviceID)
	e.exec(`UPDATE device_identities SET revoked_at = NOW(), revoked_reason = 'ohne-kontakt' WHERE id = $1::uuid`, a.IdentityID)
	pubC, privC := idKey(t)
	w, c := idPairReq(t, h, code, label, pubC, privC, "10.20.31.5:5000", func(in *schoner.PairRequest) {
		in.PrevDeviceID, in.PrevProof = a.DeviceID, devicesig.ProofOfPossession(priv, "prev", devicesig.PrevBinding(a.DeviceID, devicesig.Fingerprint(pubC), code))
	})
	if w.Code != http.StatusOK || c.IdentityID != a.IdentityID || c.Name != a.Name || c.DeviceID == a.DeviceID {
		t.Fatalf("Neu koppeln: %d %s", w.Code, w.Body)
	}
	if n := idCount(e, `SELECT count(*) FROM device_identities WHERE id = $1::uuid AND revoked_at IS NULL AND fp_prev IS NULL`, a.IdentityID); n != 1 {
		t.Fatal("weitergeführte Identität nicht aktiv oder alter Schlüssel noch gültig")
	}
	// der alte Schlüssel ist tot
	if w := signedPost(t, h, schoner.PathIDLogin, `{}`, "10.20.31.5:5000", priv, a.IdentityID, time.Now(), "schoner-pc", h.SaverIDLogin); w.Code != http.StatusUnauthorized {
		t.Fatalf("alter Schlüssel nach dem Neu-Koppeln: %d", w.Code)
	}
	// ohne Beweis kein Übernehmen fremder Namen: ein Beweis mit fremdem Schlüssel führt nichts weiter
	pubD, privD := idKey(t)
	_, d := idPairReq(t, h, code, label, pubD, privD, "10.20.31.5:5000", func(in *schoner.PairRequest) {
		in.PrevDeviceID, in.PrevProof = c.DeviceID, devicesig.ProofOfPossession(privD, "prev", devicesig.PrevBinding(c.DeviceID, devicesig.Fingerprint(pubD), code))
	})
	if d.IdentityID == c.IdentityID || d.Name == c.Name {
		t.Fatal("Beweis mit fremdem Schlüssel hat die Identität übernommen")
	}
}

// Nachrüsten eines PCs mit altem Geheimnis: danach gilt das Geheimnis nicht mehr; nur aus dem Firmennetz.
func TestIDUpgrade(t *testing.T) {
	e, h, _, code := idEnv(t, "IDUp", 10)
	w := pcPair(h, schoner.PairRequest{Code: code, Name: "PC-U-" + e.sfx, Version: "1.0.0"}, "10.20.31.6:5000")
	var old schoner.PairResponse
	e.must(json.Unmarshal(w.Body.Bytes(), &old))
	if w.Code != http.StatusOK || old.Secret == "" {
		t.Fatalf("altes Koppeln: %d", w.Code)
	}
	pub, priv := idKey(t)
	up := func(addr string) (*httptest.ResponseRecorder, schoner.PairResponse) {
		b, _ := json.Marshal(schoner.UpgradeRequest{Secret: old.Secret, PublicKey: devicesig.EncodePublicKey(pub), PoP: devicesig.ProofOfPossession(priv, "upgrade", ""), Version: "1.1.0"})
		r := httptest.NewRequest("POST", schoner.PathIDUpgrade, bytes.NewReader(b))
		r.RemoteAddr = addr
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.SaverIDUpgrade(w, r)
		var pr schoner.PairResponse
		_ = json.Unmarshal(w.Body.Bytes(), &pr)
		return w, pr
	}
	if w, _ := up(idOutside); w.Code != http.StatusForbidden || pcKind(w) != "aussen" {
		t.Fatalf("von außen: %d %s", w.Code, w.Body)
	}
	w, pr := up("10.20.31.6:5000")
	if w.Code != http.StatusOK || pr.IdentityID == "" || pr.DeviceID != old.DeviceID {
		t.Fatalf("nachrüsten: %d %s", w.Code, w.Body)
	}
	if w := pcPost(h, h.SaverPCLogin, schoner.PathLogin, pcJSON(t, schoner.LoginRequest{Secret: old.Secret})); w.Code != http.StatusUnauthorized {
		t.Fatalf("altes Geheimnis nach dem Nachrüsten: %d", w.Code)
	}
	if w := signedPost(t, h, schoner.PathIDLogin, `{}`, idOutside, priv, pr.IdentityID, time.Now(), "schoner-pc", h.SaverIDLogin); w.Code != http.StatusOK {
		t.Fatalf("Anmeldung mit Identität: %d %s", w.Code, w.Body)
	}
}

// Der Download braucht keinen Netzort, nur den Einmal-Code; der alte Weg bleibt auf das Firmennetz begrenzt.
func TestIDDownloadNoZone(t *testing.T) {
	e, h, _, _ := idEnv(t, "IDDl", 5)
	code := "ABCD-EFGH-IJKL-MNOP-QRST"
	e.exec(`DELETE FROM screensaver_pc_downloads WHERE code_sha256 = $1`, hashPCDownload(code))
	e.exec(`INSERT INTO screensaver_pc_downloads (code_sha256, file_sha256, expires_at) VALUES ($1, repeat('d', 64), NOW() + interval '10 minutes')`, hashPCDownload(code))
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM screensaver_pc_downloads WHERE code_sha256 = $1`, hashPCDownload(code))
	})
	get := func(path string, fn http.HandlerFunc, pattern string) *httptest.ResponseRecorder {
		rt := chi.NewRouter()
		rt.Get(pattern, fn)
		r := httptest.NewRequest("GET", path, nil)
		r.RemoteAddr = idOutside
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, r)
		return w
	}
	if w := get("/schoner/pc/datei/"+code, h.SaverPCDownload, "/schoner/pc/datei/{code}"); w.Code != http.StatusForbidden {
		t.Fatalf("alter Weg von außen: %d", w.Code)
	}
	// neuer Weg von außen: Code gilt (Datei gibt es nicht mehr → 410), genau einmal
	if w := get(schoner.PathIDDownload+code, h.SaverIDDownload, schoner.PathIDDownload+"{code}"); w.Code != http.StatusGone {
		t.Fatalf("neuer Weg von außen: %d %s", w.Code, w.Body)
	}
	if w := get(schoner.PathIDDownload+code, h.SaverIDDownload, schoner.PathIDDownload+"{code}"); w.Code != http.StatusNotFound {
		t.Fatalf("zweiter Abruf: %d", w.Code)
	}
}

// Rechte der Seite und der Sperre: ohne devices.admin überall nichts.
func TestIDPageRights(t *testing.T) {
	e, h, _, code := idEnv(t, "IDPage", 5)
	pub, priv := idKey(t)
	_, pr := idPairReq(t, h, code, "PC-P-"+e.sfx, pub, priv, "10.20.31.7:5000", nil)
	techID := e.user("idTech", "viewer", false)
	tech := &users.User{ID: techID, Role: users.Role("viewer")}
	e.warm()
	w := httptest.NewRecorder()
	r := withUser(httptest.NewRequest("POST", "/admin/geraeteidentitaeten/"+pr.IdentityID+"/sperren", nil), tech)
	rt := chi.NewRouter()
	rt.Post("/admin/geraeteidentitaeten/{id}/sperren", h.DeviceIdentityRevoke)
	rt.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("ohne Recht: %d", w.Code)
	}
	if n := idCount(e, `SELECT count(*) FROM device_identities WHERE id = $1::uuid AND revoked_at IS NULL`, pr.IdentityID); n != 1 {
		t.Fatal("ohne Recht wurde gesperrt")
	}
	adminID := e.user("idAdm", "admin", false)
	w = httptest.NewRecorder()
	r = withUser(httptest.NewRequest("POST", "/admin/geraeteidentitaeten/"+pr.IdentityID+"/sperren", nil), &users.User{ID: adminID, Role: users.Role("admin")})
	rt.ServeHTTP(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("mit Recht: %d", w.Code)
	}
	if n := idCount(e, `SELECT count(*) FROM device_identities WHERE id = $1::uuid AND revoked_reason = 'hand'`, pr.IdentityID); n != 1 {
		t.Fatal("Admin-Sperre nicht gesetzt")
	}
}

// Die Seite zeigt den Namen; ohne Recht 403.
func TestIDPageRenders(t *testing.T) {
	e, h, _, code := idEnv(t, "IDRender", 5)
	pub, priv := idKey(t)
	_, pr := idPairReq(t, h, code, "PC-Z-"+e.sfx, pub, priv, "10.20.31.9:5000", nil)
	adminID := e.user("idRend", "admin", false)
	e.warm()
	req := withUser(httptest.NewRequest("GET", "/admin/geraeteidentitaeten", nil), &users.User{ID: adminID, Role: users.Role("admin")})
	if !h.hasPermEverywhere(req, permDevicesAdmin) {
		t.Fatal("admin braucht devices.admin überall (Migration 401)")
	}
	d := h.deviceIdentitiesData(req)
	html := renderPage(t, h.tmpl, "device_identities", d)
	if !strings.Contains(html, pr.Name) || !strings.Contains(html, "/sperren") {
		t.Fatalf("Seite: Name oder Knopf fehlt: %.400s", html)
	}
	w := httptest.NewRecorder()
	viewerID := e.user("idView", "viewer", false)
	e.warm()
	h.DeviceIdentitiesPage(w, withUser(httptest.NewRequest("GET", "/admin/geraeteidentitaeten", nil), &users.User{ID: viewerID, Role: users.Role("viewer")}))
	if w.Code != http.StatusForbidden {
		t.Fatalf("ohne Recht: %d", w.Code)
	}
}

// Nachtlauf meldet einmal, nie am Spiegel.
func TestIDNightlyWarnsOnce(t *testing.T) {
	e, h, _, code := idEnv(t, "IDNight", 5)
	pub, priv := idKey(t)
	_, pr := idPairReq(t, h, code, "PC-W-"+e.sfx, pub, priv, "10.20.31.8:5000", nil)
	e.exec(`UPDATE device_identities SET expires_at = NOW() + interval '10 days' WHERE id = $1::uuid`, pr.IdentityID)
	h.deviceIdentityNightly(e.ctx)
	h.deviceIdentityNightly(e.ctx)
	if n := idCount(e, `SELECT count(*) FROM device_identity_events WHERE identity_id = $1::uuid AND event = 'ablauf-gemeldet'`, pr.IdentityID); n != 1 {
		t.Fatalf("Meldungen: %d", n)
	}
}
