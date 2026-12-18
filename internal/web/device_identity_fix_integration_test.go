//go:build integration

package web

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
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
