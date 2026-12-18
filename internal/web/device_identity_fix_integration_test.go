//go:build integration

package web

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"pdh/internal/devicesig"
	"pdh/internal/schoner"
)

func idParseCert(t *testing.T, certPEM string) *x509.Certificate {
	t.Helper()
	b, _ := pem.Decode([]byte(certPEM))
	if b == nil {
		t.Fatal("kein Zertifikat")
	}
	c, err := x509.ParseCertificate(b.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// K1: Gerätezertifikate kommen aus einer eigenen Pipinet-CA. Die PDH-CA (Nextcloud/nginx) vertraut ihnen nicht und
// umgekehrt; die Sperrliste der Pipinet-CA nennt gesperrte Seriennummern.
func TestIDPipinetCASeparate(t *testing.T) {
	e, h, _, code := idEnv(t, "IDCA", 10)
	pub, priv := idKey(t)
	w, pr := idPairReq(t, h, code, "PC-CA-"+e.sfx, pub, priv, "10.20.31.40:5000", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("koppeln: %d %s", w.Code, w.Body)
	}
	dev := idParseCert(t, pr.CertPEM)
	pipCA := idParseCert(t, pr.CAPEM)
	pdhCA, err := h.pkiLoadCA(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pipCA.Subject.CommonName == pdhCA.Cert.Subject.CommonName || pipCA.Equal(pdhCA.Cert) {
		t.Fatal("die Pipinet-CA ist dieselbe wie die PDH-CA")
	}
	opts := func(root *x509.Certificate) x509.VerifyOptions {
		pool := x509.NewCertPool()
		pool.AddCert(root)
		return x509.VerifyOptions{Roots: pool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	}
	if _, err := dev.Verify(opts(pipCA)); err != nil {
		t.Fatalf("Gerätezertifikat gegen die Pipinet-CA: %v", err)
	}
	if _, err := dev.Verify(opts(pdhCA.Cert)); err == nil {
		t.Fatal("die PDH-CA (Nextcloud-Zertifikatspflicht) validiert ein Gerätezertifikat")
	}
	// umgekehrt: ein von der PDH-CA ausgestelltes Zertifikat gilt gegenüber der Pipinet-CA nicht
	pdhCertPEM, _, _, err := pkiSignDevice(pdhCA, pub, pr.IdentityID, pr.Name, "schoner-pc", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	other := idParseCert(t, string(pdhCertPEM))
	if _, err := other.Verify(opts(pdhCA.Cert)); err != nil {
		t.Fatalf("Gegenprobe: %v", err)
	}
	if _, err := other.Verify(opts(pipCA)); err == nil {
		t.Fatal("die Pipinet-CA validiert ein Zertifikat der PDH-CA")
	}
	// Sperrliste: nach dem Sperren steht die Seriennummer drin, signiert von der Pipinet-CA
	if ok, err := h.revokeIdentity(e.ctx, pr.IdentityID, "hand", ""); err != nil || !ok {
		t.Fatalf("sperren: %v %v", ok, err)
	}
	rec := httptest.NewRecorder()
	h.PipinetCRLWeb(rec, httptest.NewRequest("GET", "/pipinet/crl.pem", nil))
	b, _ := pem.Decode(rec.Body.Bytes())
	if rec.Code != http.StatusOK || b == nil {
		t.Fatalf("Sperrliste: %d", rec.Code)
	}
	crl, err := x509.ParseRevocationList(b.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if err := crl.CheckSignatureFrom(pipCA); err != nil {
		t.Fatalf("Sperrliste nicht von der Pipinet-CA signiert: %v", err)
	}
	if err := crl.CheckSignatureFrom(pdhCA.Cert); err == nil {
		t.Fatal("Sperrliste ist von der PDH-CA signiert")
	}
	found := false
	for _, ent := range crl.RevokedCertificateEntries {
		if ent.SerialNumber.Cmp(dev.SerialNumber) == 0 {
			found = true
		}
	}
	if !found {
		t.Fatal("Seriennummer fehlt in der Sperrliste")
	}
	// die CA-Adresse liefert dieselbe CA
	rec = httptest.NewRecorder()
	h.PipinetCACertWeb(rec, httptest.NewRequest("GET", "/pipinet/ca.crt", nil))
	if got := idParseCert(t, rec.Body.String()); !got.Equal(pipCA) {
		t.Fatal("/pipinet/ca.crt liefert eine andere CA")
	}
}

func idProxied(method, path string, body []byte, xff string) *http.Request {
	r := httptest.NewRequest(method, path, bytes.NewReader(body))
	r.RemoteAddr = "127.0.0.1:41000" // der Proxy auf diesem Rechner
	r.Header.Set("X-Forwarded-For", xff)
	r.Header.Set("Content-Type", "application/json")
	return r
}

// W1: Fehlversuche zählen je Absender hinter dem Proxy – ein Absender mit falschem Code sperrt die anderen nicht aus.
func TestIDFailCountersBehindProxy(t *testing.T) {
	e, h, _, code := idEnv(t, "IDProxy", 20)
	pub, priv := idKey(t)
	bad := func(xff string) int {
		in := schoner.PairRequest{Code: strings.Repeat("A", pcCodeLen), Name: "PC-X-" + e.sfx, Version: "1.1.0",
			PublicKey: devicesig.EncodePublicKey(pub), PoP: devicesig.ProofOfPossession(priv, "pair", "")}
		b, _ := json.Marshal(in)
		w := httptest.NewRecorder()
		h.SaverIDPair(w, idProxied("POST", schoner.PathIDPair, b, xff))
		return w.Code
	}
	for i := 0; i < 5; i++ {
		if c := bad("10.20.31.201"); c != http.StatusUnprocessableEntity {
			t.Fatalf("Fehlversuch %d: %d", i, c)
		}
	}
	if c := bad("10.20.31.201"); c != http.StatusTooManyRequests {
		t.Fatalf("der Absender mit Fehlversuchen ist nicht gebremst: %d", c)
	}
	// ein anderer Absender hinter demselben Proxy (127.0.0.1) wird nicht mitgebremst und koppelt mit dem richtigen Code
	in := schoner.PairRequest{Code: code, Name: "PC-Y-" + e.sfx, Version: "1.1.0",
		PublicKey: devicesig.EncodePublicKey(pub), PoP: devicesig.ProofOfPossession(priv, "pair", "")}
	b, _ := json.Marshal(in)
	w := httptest.NewRecorder()
	h.SaverIDPair(w, idProxied("POST", schoner.PathIDPair, b, "10.20.31.202"))
	if w.Code != http.StatusOK {
		t.Fatalf("anderer Absender hinter dem Proxy: %d %s", w.Code, w.Body)
	}
}

// W1: Anonyme Fehler bei Geräteanfragen zählen je behaupteter Gerätekennung: erfundene Kennungen sperren kein echtes
// Gerät aus, dieselbe erfundene Kennung wird gebremst.
func TestIDDeviceFailPerID(t *testing.T) {
	e, h, _, code := idEnv(t, "IDDevFail", 10)
	pub, priv := idKey(t)
	_, pr := idPairReq(t, h, code, "PC-F-"+e.sfx, pub, priv, "10.20.31.60:5000", nil)
	_, fake := idKey(t)
	fakeID := "01890000-0000-7000-8000-000000000f01"
	for i := 0; i < 12; i++ {
		body := `{}`
		r := idProxied("POST", schoner.PathIDLogin, []byte(body), "10.20.31.61")
		devicesig.Sign(r, fake, fakeID, []byte(body), time.Now())
		w := httptest.NewRecorder()
		h.deviceGuard("schoner-pc")(http.HandlerFunc(h.SaverIDLogin)).ServeHTTP(w, r)
		want := http.StatusUnauthorized
		if i >= 10 {
			want = http.StatusTooManyRequests
		}
		if w.Code != want {
			t.Fatalf("Fehlversuch %d mit erfundener Kennung: %d, erwartet %d", i, w.Code, want)
		}
	}
	// das echte Gerät hinter demselben Proxy und von demselben Absender ist nicht ausgesperrt
	body := `{}`
	r := idProxied("POST", schoner.PathIDLogin, []byte(body), "10.20.31.61")
	devicesig.Sign(r, priv, pr.IdentityID, []byte(body), time.Now())
	w := httptest.NewRecorder()
	h.deviceGuard("schoner-pc")(http.HandlerFunc(h.SaverIDLogin)).ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("echtes Gerät nach erfundenen Kennungen: %d %s", w.Code, w.Body)
	}
}

// Gültig signierte Anfragen werden nie gebremst: auch nicht, wenn derselbe Absender zuvor mehr als die erlaubten 60
// ungültigen Anfragen (mit je anderer erfundener Kennung) geschickt hat. Ungültige bekommen dann 429, die Uhrabweichung
// einer echten Anfrage zählt nicht als Fehlversuch.
func TestIDValidNeverThrottled(t *testing.T) {
	e, h, _, code := idEnv(t, "IDValid", 10)
	pub, priv := idKey(t)
	_, pr := idPairReq(t, h, code, "PC-V-"+e.sfx, pub, priv, "10.20.31.62:5000", nil)
	_, fake := idKey(t)
	send := func(key ed25519.PrivateKey, id string, at time.Time) int {
		body := `{}`
		r := idProxied("POST", schoner.PathIDLogin, []byte(body), "10.20.31.63")
		devicesig.Sign(r, key, id, []byte(body), at)
		w := httptest.NewRecorder()
		h.deviceGuard("schoner-pc")(http.HandlerFunc(h.SaverIDLogin)).ServeHTTP(w, r)
		return w.Code
	}
	for i := 0; i < 65; i++ {
		id := fmt.Sprintf("01890000-0000-7000-8000-%012x", 0xa000+i)
		want := http.StatusUnauthorized
		if i >= 60 {
			want = http.StatusTooManyRequests
		}
		if got := send(fake, id, time.Now()); got != want {
			t.Fatalf("ungültige Anfrage %d: %d, erwartet %d", i, got, want)
		}
	}
	if got := send(priv, pr.IdentityID, time.Now()); got != http.StatusOK {
		t.Fatalf("gültig signierte Anfrage nach 60 ungültigen desselben Absenders: %d", got)
	}
	// eine Anfrage mit falscher Uhr zählt nicht und bekommt auch als gebremster Absender die echte Ablehnungsart
	if got := send(priv, pr.IdentityID, time.Now().Add(-10*time.Minute)); got != http.StatusUnauthorized {
		t.Fatalf("falsche Uhr eines gebremsten Absenders: %d (erwartet 401 „zeit“)", got)
	}
	if got := send(priv, pr.IdentityID, time.Now()); got != http.StatusOK {
		t.Fatalf("gültig signiert danach: %d", got)
	}
}

type idCountBody struct{ reads int }

func (c *idCountBody) Read(p []byte) (int, error) { c.reads++; return 0, io.EOF }
func (c *idCountBody) Close() error               { return nil }

// Eine Flut mit erfundenen Kennungen löst weder Abfragen einzelner Identitäten noch das Lesen des Körpers aus, das
// Verzeichnis lädt höchstens einmal neu; gebremste Absender prüfen nur wenige Anfragen gleichzeitig.
func TestIDFloodCostsNothing(t *testing.T) {
	e, h, _, code := idEnv(t, "IDFlood", 10)
	pub, priv := idKey(t)
	_, pr := idPairReq(t, h, code, "PC-FL-"+e.sfx, pub, priv, "10.20.31.80:5000", nil)
	_, fake := idKey(t)
	guard := h.deviceGuard("schoner-pc")(http.HandlerFunc(h.SaverIDLogin))
	// das Verzeichnis kennt das Gerät (der erste Aufruf lädt es)
	r := idProxied("POST", schoner.PathIDLogin, []byte(`{}`), "10.20.31.81")
	devicesig.Sign(r, priv, pr.IdentityID, []byte(`{}`), time.Now())
	if w := httptest.NewRecorder(); func() int { guard.ServeHTTP(w, r); return w.Code }() != http.StatusOK {
		t.Fatal("echtes Gerät nicht durchgekommen")
	}
	lookups, reloads := deviceLookupCalls.Load(), deviceDirReloads.Load()
	for i := 0; i < 300; i++ {
		body := &idCountBody{}
		r := idProxied("POST", schoner.PathIDLogin, nil, fmt.Sprintf("10.20.%d.%d", 40+i/200, 100+i%200))
		r.Body = body
		devicesig.Sign(r, fake, fmt.Sprintf("01890000-0000-7000-8000-%012x", 0xb000+i), nil, time.Now())
		w := httptest.NewRecorder()
		guard.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("erfundene Kennung %d: %d", i, w.Code)
		}
		if body.reads != 0 {
			t.Fatal("Körper einer erfundenen Kennung gelesen")
		}
	}
	if d := deviceLookupCalls.Load() - lookups; d != 0 {
		t.Fatalf("%d Abfragen einzelner Identitäten für erfundene Kennungen", d)
	}
	if d := deviceDirReloads.Load() - reloads; d > 1 {
		t.Fatalf("Verzeichnis %d-mal neu geladen", d)
	}
	// Gleichzeitige Prüfungen gebremster Absender sind begrenzt
	for i := 0; i < deviceSlotsSender; i++ {
		if !deviceSlots.acquire("10.20.99.1") {
			t.Fatalf("Platz %d nicht frei", i)
		}
	}
	if deviceSlots.acquire("10.20.99.1") {
		t.Fatal("mehr als erlaubt gleichzeitig")
	}
	for i := 0; i < deviceSlotsSender; i++ {
		deviceSlots.release("10.20.99.1")
	}
	if !deviceSlots.acquire("10.20.99.1") {
		t.Fatal("Platz nach Freigabe nicht frei")
	}
	deviceSlots.release("10.20.99.1")
}

// Die Sperrliste nennt alle Seriennummern einer gesperrten Identität – auch die des früheren Zertifikats.
func TestIDCRLAllSerials(t *testing.T) {
	e, h, _, code := idEnv(t, "IDCRLSer", 10)
	pub, priv := idKey(t)
	_, pr := idPairReq(t, h, code, "PC-S-"+e.sfx, pub, priv, "10.20.31.64:5000", nil)
	old := idParseCert(t, pr.CertPEM)
	e.exec(`UPDATE device_identities SET expires_at = NOW() + interval '10 days' WHERE id = $1::uuid`, pr.IdentityID)
	p2, k2 := idKey(t)
	b, _ := json.Marshal(identityRenewRequest{PublicKey: devicesig.EncodePublicKey(p2), Proof: devicesig.ProofOfPossession(k2, "renew", pr.IdentityID)})
	rw := signedPost(t, h, pathIdentityRenew, string(b), idOutside, priv, pr.IdentityID, time.Now(), "", h.IdentityRenew)
	if rw.Code != http.StatusOK {
		t.Fatalf("erneuern: %d %s", rw.Code, rw.Body)
	}
	var rr IdentityRenewResponse
	if err := json.Unmarshal(rw.Body.Bytes(), &rr); err != nil {
		t.Fatal(err)
	}
	renewed := idParseCert(t, rr.CertPEM)
	if renewed.SerialNumber.Cmp(old.SerialNumber) == 0 {
		t.Fatal("gleiche Seriennummer nach dem Erneuern")
	}
	if ok, err := h.revokeIdentity(e.ctx, pr.IdentityID, "hand", ""); err != nil || !ok {
		t.Fatalf("sperren: %v %v", ok, err)
	}
	rec := httptest.NewRecorder()
	h.PipinetCRLWeb(rec, httptest.NewRequest("GET", "/pipinet/crl.pem", nil))
	blk, _ := pem.Decode(rec.Body.Bytes())
	if rec.Code != http.StatusOK || blk == nil {
		t.Fatalf("Sperrliste: %d", rec.Code)
	}
	crl, err := x509.ParseRevocationList(blk.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, ent := range crl.RevokedCertificateEntries {
		seen[ent.SerialNumber.String()] = true
	}
	if !seen[old.SerialNumber.String()] || !seen[renewed.SerialNumber.String()] {
		t.Fatalf("Sperrliste nennt nicht beide Seriennummern (früher %v, jetzt %v)", seen[old.SerialNumber.String()], seen[renewed.SerialNumber.String()])
	}
}

// Der Schlüssel der Pipinet-CA liegt in eigener Tabelle, nicht in app_settings; der Grafana-Rolle ist die Schlüsselspalte gesperrt.
func TestIDCAKeyTable(t *testing.T) {
	e, h, _, code := idEnv(t, "IDCAKey", 10)
	pub, priv := idKey(t)
	idPairReq(t, h, code, "PC-K-"+e.sfx, pub, priv, "10.20.31.65:5000", nil)
	if n := idCount(e, `SELECT count(*) FROM pipinet_ca_keys WHERE id = 1 AND private_key_enc <> '' AND cert_pem <> ''`); n != 1 {
		t.Fatal("CA-Schlüssel nicht in pipinet_ca_keys")
	}
	if n := idCount(e, `SELECT count(*) FROM app_settings WHERE key LIKE 'pipinet.ca_%'`); n != 0 {
		t.Fatal("CA-Schlüssel steht noch in app_settings")
	}
	b, err := os.ReadFile("../../migrations/401_device_identities.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"REVOKE ALL ON pipinet_ca_keys FROM pdh_grafana", "GRANT SELECT (id, cert_pem, created_at) ON pipinet_ca_keys TO pdh_grafana"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("Migration 401 fehlt: %s", want)
		}
	}
}

// W2: Von Hand sperren geht auch bei einer schon automatisch gesperrten Identität; danach ist sie nicht mehr
// koppelbar, auch nicht über die Ausnahmen in der Datenbank.
func TestIDHandRevokeOverAutomatic(t *testing.T) {
	e, h, _, code := idEnv(t, "IDHand", 10)
	pub, priv := idKey(t)
	_, pr := idPairReq(t, h, code, "PC-H-"+e.sfx, pub, priv, "10.20.31.70:5000", nil)
	e.exec(`UPDATE terminal_devices SET revoked_at = NOW(), revoked_reason = 'ohne-kontakt' WHERE id = $1::uuid`, pr.DeviceID)
	if ok, err := h.revokeIdentity(e.ctx, pr.IdentityID, "ohne-kontakt", ""); err != nil || !ok {
		t.Fatalf("automatisch sperren: %v %v", ok, err)
	}
	if ok, err := h.revokeIdentity(e.ctx, pr.IdentityID, "hand", ""); err != nil || !ok {
		t.Fatalf("von Hand über die automatische Sperre: %v %v", ok, err)
	}
	if n := idCount(e, `SELECT count(*) FROM device_identities WHERE id = $1::uuid AND revoked_reason = 'hand'`, pr.IdentityID); n != 1 {
		t.Fatal("Grund nicht auf „hand“ gestellt")
	}
	if n := idCount(e, `SELECT count(*) FROM terminal_devices WHERE id = $1::uuid AND revoked_reason = 'hand'`, pr.DeviceID); n != 1 {
		t.Fatal("Zeile des PCs nicht auf „hand“ gestellt")
	}
	pub2, priv2 := idKey(t)
	if w, _ := idPairReq(t, h, code, "PC-H-"+e.sfx, pub2, priv2, "10.20.31.70:5000", func(in *schoner.PairRequest) {
		in.PrevDeviceID = pr.DeviceID
		in.PrevProof = devicesig.ProofOfPossession(priv, "prev", devicesig.PrevBinding(pr.DeviceID, devicesig.Fingerprint(pub2), code))
	}); w.Code != http.StatusForbidden || pcKind(w) != schoner.ErrCodeLocked {
		t.Fatalf("neu koppeln nach „von Hand“: %d %s", w.Code, w.Body)
	}
	// auch mit den Ausnahmen (Neu-Koppeln, Tests) lässt sich eine Sperre von Hand nie aufheben
	tx, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(e.ctx)
	_, _ = tx.Exec(e.ctx, `SELECT set_config('pdh.allow_identity_reuse', 'on', true)`)
	if _, err := tx.Exec(e.ctx, `UPDATE device_identities SET revoked_at = NULL, revoked_reason = NULL WHERE id = $1::uuid`, pr.IdentityID); err == nil {
		t.Fatal("Sperre von Hand ließ sich mit der Ausnahme aufheben")
	}
	tx2, _ := e.pool.Begin(e.ctx)
	defer tx2.Rollback(e.ctx)
	if _, err := tx2.Exec(e.ctx, `UPDATE device_identities SET revoked_reason = 'ersetzt' WHERE id = $1::uuid`, pr.IdentityID); err == nil {
		t.Fatal("der Grund „hand“ ließ sich umstellen")
	}
	// ein zweites Sperren von Hand tut nichts
	if ok, _ := h.revokeIdentity(e.ctx, pr.IdentityID, "hand", ""); ok {
		t.Fatal("zweites Sperren von Hand darf nichts tun")
	}
}

// K10: Das Recht wird nur an Inhaber von system.network_admin ohne Abteilungsgrenze gegeben (Migration). Hier: die
// Migration hat die Spalte für den Gebrauch des aktuellen Schlüssels und das Recht angelegt.
func TestIDMigrationShape(t *testing.T) {
	e, _, _, _ := idEnv(t, "IDMig", 1)
	if n := idCount(e, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'device_identities' AND column_name = 'cur_used_at'`); n != 1 {
		t.Fatal("Spalte cur_used_at fehlt")
	}
	if n := idCount(e, `SELECT count(*) FROM permissions WHERE key = 'devices.admin'`); n != 1 {
		t.Fatal("Recht devices.admin fehlt")
	}
	// kein Abteilungs-Recht wird zu „überall“ aufgeweitet: Rollen mit devices.admin haben keine Abteilungsgrenze
	if n := idCount(e, `SELECT count(*) FROM role_permissions rp JOIN permissions p ON p.id = rp.permission_id
		WHERE p.key = 'devices.admin' AND rp.department_id IS NOT NULL`); n != 0 {
		t.Fatalf("devices.admin mit Abteilungsgrenze: %d", n)
	}
}

// Name erschöpft nie mit 500: viele gleiche Bezeichnungen laufen auf zufällige Zusätze, nie auf einen Fehler.
func TestIDNamesManyCollisions(t *testing.T) {
	e, h, _, code := idEnv(t, "IDMany", 40)
	label := "PC-M-" + e.sfx
	seen := map[string]bool{}
	for i := 0; i < 25; i++ {
		pub, priv := idKey(t)
		w, pr := idPairReq(t, h, code, label, pub, priv, "10.20.31.80:5000", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("Kopplung %d: %d %s", i, w.Code, w.Body)
		}
		if seen[pr.Name] {
			t.Fatalf("Name doppelt vergeben: %s", pr.Name)
		}
		seen[pr.Name] = true
	}
}
