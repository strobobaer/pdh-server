//go:build integration

package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"pdh/internal/schoner"
)

// saverPCEnv: Profil mit Verteilcode für die PC-Tests.
func saverPCEnv(t *testing.T, name string, maxUses int) (*atEnv, *Handler, saverProfile, string, string) {
	e := newATEnv(t)
	h := e.saverH()
	e.setting("screensaver.on", "true")
	admin := e.user(name+"Adm", "admin", false)
	p, err := h.createSaverProfile(e.ctx, name+" "+e.sfx, e.dept(name), admin)
	e.must(err)
	e.saverCleanup(p)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM terminal_devices WHERE client_kind = 'schoner-pc' AND user_id = $1::uuid`, p.SystemUserID)
		_, _ = e.pool.Exec(bg, `DELETE FROM screensaver_pc_codes WHERE profile_id = $1::uuid`, p.ID)
		_ = h.deleteSaverProfile(bg, p.ID, admin)
	})
	code, _, err := h.createPCCode(e.ctx, p.ID, maxUses, 1, admin)
	e.must(err)
	return e, h, p, code, admin
}

func pcJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func pcPair(h *Handler, in schoner.PairRequest, addr string) *httptest.ResponseRecorder {
	b, _ := json.Marshal(in)
	r := httptest.NewRequest("POST", schoner.PathPair, bytes.NewReader(b))
	r.RemoteAddr = addr
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.SaverPCPair(w, r)
	return w
}

func pcKind(w *httptest.ResponseRecorder) string {
	var er schoner.ErrorResponse
	_ = json.Unmarshal(w.Body.Bytes(), &er)
	return er.Kind
}

// Höchstens max_uses Kopplungen, auch gleichzeitig; danach „voll“ (kein Fehlversuch); falscher Code 422 „code“.
func TestSaverPCPair(t *testing.T) {
	e, h, p, code, _ := saverPCEnv(t, "PCPair", 50)
	var mu sync.Mutex
	got := map[int]int{}
	var wg sync.WaitGroup
	for i := 0; i < 60; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			w := pcPair(h, schoner.PairRequest{Code: formatPCCode(code), Name: fmt.Sprintf("PC-%s-%02d", e.sfx, i), Version: "1.0.0", OS: "Windows 11"},
				fmt.Sprintf("10.20.31.%d:5000", i+1))
			mu.Lock()
			got[w.Code]++
			mu.Unlock()
			if w.Code == http.StatusOK {
				var pr schoner.PairResponse
				if err := json.Unmarshal(w.Body.Bytes(), &pr); err != nil || pr.DeviceID == "" || len(pr.Secret) < 20 || pr.Profile != p.Name {
					t.Errorf("Antwort: %s", w.Body)
				}
				if len(w.Result().Cookies()) != 0 {
					t.Error("Kopplung setzt Cookie")
				}
			} else if w.Code == http.StatusConflict && pcKind(w) != "voll" {
				t.Errorf("409 ohne voll: %s", w.Body)
			}
		}(i)
	}
	wg.Wait()
	if got[http.StatusOK] != 50 || got[http.StatusConflict] != 10 {
		t.Fatalf("Ergebnisse %v, want 50×200 und 10×409", got)
	}
	if n := mustInt(e, `SELECT count(*) FROM terminal_devices WHERE client_kind = 'schoner-pc' AND user_id = $1::uuid AND client_os = 'Windows 11'`, p.SystemUserID); n != 50 {
		t.Fatalf("%d PCs, want 50", n)
	}
	if w := pcPair(h, schoner.PairRequest{Code: "AAAA-BBBB-CCCC", Name: "PC-falsch"}, "10.20.32.1:5000"); w.Code != http.StatusUnprocessableEntity || pcKind(w) != "code" {
		t.Fatalf("falscher Code: %d %s", w.Code, w.Body)
	}
	if w := pcPair(h, schoner.PairRequest{Code: code, Name: "PC-außen"}, "203.0.113.9:5000"); w.Code != http.StatusForbidden || pcKind(w) != "aussen" {
		t.Fatalf("von außen: %d %s", w.Code, w.Body)
	}
}

// Von Hand gesperrte PCs kommen weder über die frühere Kopplung noch über den Rechnernamen zurück; eine vom PC selbst
// aufgehobene Kopplung wird ersetzt.
func TestSaverPCPairLocked(t *testing.T) {
	e, h, p, code, _ := saverPCEnv(t, "PCLock", 10)
	pair := func(name, prevID, prevSecret string) (*httptest.ResponseRecorder, schoner.PairResponse) {
		w := pcPair(h, schoner.PairRequest{Code: code, Name: name, Version: "1.0.0", PrevDeviceID: prevID, PrevSecret: prevSecret}, "10.20.33.1:5000")
		var pr schoner.PairResponse
		_ = json.Unmarshal(w.Body.Bytes(), &pr)
		return w, pr
	}
	w, a := pair("PC-A-"+e.sfx, "", "")
	if w.Code != http.StatusOK {
		t.Fatalf("A: %d %s", w.Code, w.Body)
	}
	e.exec(`UPDATE terminal_devices SET revoked_at = NOW(), revoked_reason = 'hand' WHERE id = $1::uuid`, a.DeviceID)
	if w, _ := pair("PC-A2-"+e.sfx, a.DeviceID, a.Secret); w.Code != http.StatusForbidden || pcKind(w) != schoner.ErrCodeLocked {
		t.Fatalf("frühere Kopplung von Hand gesperrt: %d %s", w.Code, w.Body)
	}
	if w, _ := pair(" pc-a-"+strings.ToUpper(e.sfx)+" ", "", ""); w.Code != http.StatusForbidden || pcKind(w) != schoner.ErrCodeLocked {
		t.Fatalf("Name eines von Hand gesperrten PCs: %d %s", w.Code, w.Body)
	}
	if n := mustInt(e, `SELECT uses FROM screensaver_pc_codes WHERE profile_id = $1::uuid`, p.ID); n != 1 {
		t.Fatalf("abgelehnte Kopplungen verbrauchen den Code: uses=%d", n)
	}
	w, b := pair("PC-B-"+e.sfx, "", "")
	if w.Code != http.StatusOK {
		t.Fatalf("B: %d", w.Code)
	}
	e.exec(`UPDATE terminal_devices SET revoked_at = NOW(), revoked_reason = 'ohne-kontakt' WHERE id = $1::uuid`, b.DeviceID)
	w, b2 := pair("PC-B-"+e.sfx, b.DeviceID, b.Secret)
	if w.Code != http.StatusOK || b2.DeviceID == b.DeviceID {
		t.Fatalf("Neu koppeln nach automatischer Sperre: %d %s", w.Code, w.Body)
	}
	if n := mustInt(e, `SELECT count(*) FROM terminal_devices WHERE id = $1::uuid`, b.DeviceID); n != 0 {
		t.Fatal("frühere Kopplung nicht ersetzt")
	}
	// Ein Terminal wird nie ersetzt, auch wenn Kennung und Geheimnis passen
	uid := e.user("pcLockTerm", "terminal", true)
	var termID string
	e.must(e.pool.QueryRow(e.ctx, `INSERT INTO terminal_devices (user_id, name, secret_sha256) VALUES ($1::uuid, 'Terminal', $2) RETURNING id::text`,
		uid, hashDeviceSecret("terminal-geheimnis-"+e.sfx)).Scan(&termID))
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM terminal_devices WHERE id = $1::uuid`, termID)
	})
	if w, _ := pair("PC-C-"+e.sfx, termID, "terminal-geheimnis-"+e.sfx); w.Code != http.StatusOK {
		t.Fatalf("C: %d", w.Code)
	}
	if n := mustInt(e, `SELECT count(*) FROM terminal_devices WHERE id = $1::uuid`, termID); n != 1 {
		t.Fatal("Terminal durch eine PC-Kopplung entfernt")
	}
}

func pcPost(h *Handler, fn http.HandlerFunc, path, body string) *httptest.ResponseRecorder {
	r := saverHTTP("POST", path, body)
	w := httptest.NewRecorder()
	fn(w, r)
	return w
}

// Anmelden gibt den Ausweis aus Weg 1 (Gerät „pc-<Kennung>“); er öffnet Folien nur, solange der PC gekoppelt ist.
// Abmelden sperrt mit Grund „selbst“; ein von Hand gesperrter PC bleibt gesperrt (403 locked, Zeile bleibt).
func TestSaverPCLoginPass(t *testing.T) {
	e, h, p, code, _ := saverPCEnv(t, "PCLogin", 5)
	w := pcPair(h, schoner.PairRequest{Code: code, Name: "PC-L-" + e.sfx, Version: "1.0.0", OS: "Windows 10"}, "10.20.34.1:5000")
	var pr schoner.PairResponse
	e.must(json.Unmarshal(w.Body.Bytes(), &pr))
	w = pcPost(h, h.SaverPCLogin, schoner.PathLogin, pcJSON(t, schoner.LoginRequest{Secret: pr.Secret, Version: "1.0.1", OS: "Windows 11"}))
	if w.Code != http.StatusOK || len(w.Result().Cookies()) != 0 {
		t.Fatalf("anmelden: %d %s", w.Code, w.Body)
	}
	var lr schoner.LoginResponse
	e.must(json.Unmarshal(w.Body.Bytes(), &lr))
	pass, ok := h.parseSaverPass(lr.Pass)
	if !ok || pass.Device != saverPCDevicePrefix+pr.DeviceID || lr.Profile != p.Name || lr.RenewAfter != 1800 || lr.Allow == nil || lr.Program != nil {
		t.Fatalf("Ausweis: %+v %+v", pass, lr)
	}
	if n := mustInt(e, `SELECT count(*) FROM terminal_devices WHERE id = $1::uuid AND client_version = '1.0.1' AND client_os = 'Windows 11'`, pr.DeviceID); n != 1 {
		t.Fatal("Version und Windows nicht nachgeführt")
	}
	slides := func() int {
		w := httptest.NewRecorder()
		h.SaverSlidesJSON(w, saverHTTP("GET", "/schoner/slides.json", "", &http.Cookie{Name: saverPassCookie, Value: lr.Pass}))
		return w.Code
	}
	if c := slides(); c != http.StatusOK {
		t.Fatalf("Folien mit PC-Ausweis: %d", c)
	}
	// falsches Geheimnis: 401 gesperrt
	if w := pcPost(h, h.SaverPCLogin, schoner.PathLogin, `{"secret":"falsch"}`); w.Code != http.StatusUnauthorized || pcKind(w) != "gesperrt" {
		t.Fatalf("falsches Geheimnis: %d %s", w.Code, w.Body)
	}
	// von Hand sperren: Folien 401 (sofort nach forget), Anmelden und Abmelden 403 locked, Zeile bleibt
	e.exec(`UPDATE terminal_devices SET revoked_at = NOW(), revoked_reason = 'hand' WHERE id = $1::uuid`, pr.DeviceID)
	saverPCDevices.forget(pr.DeviceID)
	if c := slides(); c != http.StatusUnauthorized {
		t.Fatalf("Folien nach Sperre: %d", c)
	}
	for _, fn := range []http.HandlerFunc{h.SaverPCLogin, h.SaverPCLogout} {
		if w := pcPost(h, fn, schoner.PathLogin, pcJSON(t, schoner.LoginRequest{Secret: pr.Secret})); w.Code != http.StatusForbidden || pcKind(w) != schoner.ErrCodeLocked {
			t.Fatalf("gesperrt: %d %s", w.Code, w.Body)
		}
	}
	if n := mustInt(e, `SELECT count(*) FROM terminal_devices WHERE id = $1::uuid AND revoked_reason = 'hand'`, pr.DeviceID); n != 1 {
		t.Fatal("von Hand gesperrte Zeile verändert")
	}
	// zweiter PC meldet sich selbst ab
	w = pcPair(h, schoner.PairRequest{Code: code, Name: "PC-M-" + e.sfx}, "10.20.34.2:5000")
	var pr2 schoner.PairResponse
	e.must(json.Unmarshal(w.Body.Bytes(), &pr2))
	if w := pcPost(h, h.SaverPCLogout, schoner.PathLogout, pcJSON(t, schoner.LoginRequest{Secret: pr2.Secret})); w.Code != http.StatusNoContent {
		t.Fatalf("abmelden: %d %s", w.Code, w.Body)
	}
	if n := mustInt(e, `SELECT count(*) FROM terminal_devices WHERE id = $1::uuid AND revoked_reason = 'selbst'`, pr2.DeviceID); n != 1 {
		t.Fatal("Abmelden nicht als „selbst“ gesperrt")
	}
	if w := pcPost(h, h.SaverPCLogin, schoner.PathLogin, pcJSON(t, schoner.LoginRequest{Secret: pr2.Secret})); w.Code != http.StatusUnauthorized || pcKind(w) != "gesperrt" {
		t.Fatalf("anmelden nach Abmelden: %d %s", w.Code, w.Body)
	}
	// Schoner aus: 409
	h.saverCache.set(saverSettings{On: false, IdleMin: 10, LockMin: 60, PassHours: 12})
	w = pcPair(h, schoner.PairRequest{Code: code, Name: "PC-N-" + e.sfx}, "10.20.34.3:5000")
	var pr3 schoner.PairResponse
	e.must(json.Unmarshal(w.Body.Bytes(), &pr3))
	if w := pcPost(h, h.SaverPCLogin, schoner.PathLogin, pcJSON(t, schoner.LoginRequest{Secret: pr3.Secret})); w.Code != http.StatusConflict {
		t.Fatalf("Schoner aus: %d %s", w.Code, w.Body)
	}
}

// Programmdatei: Signieren mit einer Attrappe, Angebot in der Anmeldung nur signiert, Auslieferung an PCs, Download
// mit Einmal-Code genau einmal.
func TestSaverPCProgram(t *testing.T) {
	e, h, _, code, admin := saverPCEnv(t, "PCProg", 5)
	dir := t.TempDir()
	// Der Ordner der Daten-Clients zählt nie: dort liegt eine andere Datei, signiert wird nur der festgehaltene Bau.
	t.Setenv("PDH_DATA_CLIENT_DIR", dir)
	e.must(os.WriteFile(filepath.Join(dir, schoner.FileName), []byte("MZ-fremd"), 0o644))
	build := append([]byte("MZ"), bytes.Repeat([]byte{0x11}, 4000)...)
	buildPath := filepath.Join(dir, "bau", schoner.FileName)
	e.must(os.MkdirAll(filepath.Dir(buildPath), 0o755))
	e.must(os.WriteFile(buildPath, build, 0o644))
	bsum := sha256.Sum256(build)
	buildSHA := hex.EncodeToString(bsum[:])
	recPath := filepath.Join(dir, "bildschirmschoner.txt")
	e.must(os.WriteFile(recPath, []byte("sha256="+buildSHA+"\ncommit=abc1234\ndatei="+buildPath+"\n"), 0o644))
	oldRec, oldTrust, oldNotify := saverBuildRecordPath, saverRecordTrusted, pcSignNotify
	t.Cleanup(func() { saverBuildRecordPath, saverRecordTrusted, pcSignNotify = oldRec, oldTrust, oldNotify })
	saverBuildRecordPath = recPath
	saverRecordTrusted = func(string) error { return nil }
	var notes []string
	var noteIDs []string
	pcSignNotify = func(_ *Handler, _ context.Context, ids []string, body string) {
		notes = append(notes, body)
		noteIDs = append(noteIDs, ids...)
	}
	bg := context.Background()
	t.Cleanup(func() {
		_, _ = e.pool.Exec(bg, `DELETE FROM screensaver_pc_programs`)
		_, _ = e.pool.Exec(bg, `DELETE FROM code_sign_keys`)
		_, _ = e.pool.Exec(bg, `DELETE FROM screensaver_pc_downloads WHERE created_by = $1::uuid`, admin)
	})
	_, _ = e.pool.Exec(e.ctx, `DELETE FROM screensaver_pc_programs`)
	_, _ = e.pool.Exec(e.ctx, `DELETE FROM code_sign_keys`)
	oldTool, oldSign := codeSignTool, pcSignFile
	t.Cleanup(func() { codeSignTool, pcSignFile = oldTool, oldSign })
	codeSignTool = func() string { return "" }
	signed := 0
	pcSignFile = func(_ context.Context, tool string, cs *codeSign, in []byte, tsa string) ([]byte, bool, error) {
		signed++
		if cs == nil || cs.Key == nil || tool != "attrappe" {
			return nil, false, fmt.Errorf("falscher Aufruf")
		}
		return append(append([]byte(nil), in...), []byte("SIGNATUR-"+cs.SHA256)...), false, nil
	}
	if p, ok := h.currentPCProgram(e.ctx); !ok || p.Signed || p.SHA256 != buildSHA {
		t.Fatalf("Serverbau: %+v %v", p, ok)
	}
	if _, err := h.ensureSignedPCProgram(e.ctx, admin); err != errPCNoCodeSign {
		t.Fatalf("ohne Zertifikat: %v", err)
	}
	cs, err := h.codeSignCreate(e.ctx)
	e.must(err)
	if cs.Cert.IsCA || len(cs.Cert.ExtKeyUsage) != 1 || len(cs.Cert.CRLDistributionPoints) != 0 || len(cs.Cert.OCSPServer) != 0 {
		t.Fatalf("Zertifikat: CA=%v EKU=%v CRL=%v", cs.Cert.IsCA, cs.Cert.ExtKeyUsage, cs.Cert.CRLDistributionPoints)
	}
	// K3: Schlüssel verschlüsselt in code_sign_keys, nicht in app_settings (die Grafana ganz lesen darf)
	var keyEnc string
	e.must(e.pool.QueryRow(e.ctx, `SELECT private_key_enc FROM code_sign_keys WHERE id = 1`).Scan(&keyEnc))
	if keyEnc == "" || strings.Contains(keyEnc, "PRIVATE KEY") {
		t.Fatal("Schlüssel nicht verschlüsselt gespeichert")
	}
	if n := mustInt(e, `SELECT count(*) FROM app_settings WHERE key LIKE 'pki.codesign%'`); n != 0 {
		t.Fatal("Code-Signatur liegt in app_settings")
	}
	if _, err := h.ensureSignedPCProgram(e.ctx, admin); err != errPCNoTool {
		t.Fatalf("ohne Werkzeug: %v", err)
	}
	codeSignTool = func() string { return "attrappe" }
	if changed, err := h.ensureSignedPCProgram(e.ctx, admin); err != nil || !changed || signed != 1 {
		t.Fatalf("signieren: %v %v %d", changed, err, signed)
	}
	if changed, err := h.ensureSignedPCProgram(e.ctx, admin); err != nil || changed || signed != 1 {
		t.Fatalf("zweites Mal: %v %v %d", changed, err, signed)
	}
	// W2: jedes Signieren wird gemeldet – mit Commit, Prüfwerten und an die Berechtigten
	if len(notes) != 1 || !strings.Contains(notes[0], "abc1234") || !strings.Contains(notes[0], buildSHA) || !strings.Contains(notes[0], cs.SHA256) {
		t.Fatalf("Meldung: %q", notes)
	}
	if !slices.Contains(noteIDs, admin) {
		t.Fatalf("Meldung nicht an den Administrator: %v", noteIDs)
	}
	p, ok := h.currentPCProgram(e.ctx)
	if !ok || !p.Signed || p.BuildSHA256 != buildSHA || p.CertSHA256 != cs.SHA256 {
		t.Fatalf("signierte Fassung: %+v", p)
	}
	if st := h.pcSignStatus(e.ctx); !st.Current || st.Missing != "" {
		t.Fatalf("Status: %+v", st)
	}
	// Anmeldung bietet die signierte Fassung an
	w := pcPair(h, schoner.PairRequest{Code: code, Name: "PC-P-" + e.sfx}, "10.20.35.1:5000")
	var pr schoner.PairResponse
	e.must(json.Unmarshal(w.Body.Bytes(), &pr))
	w = pcPost(h, h.SaverPCLogin, schoner.PathLogin, pcJSON(t, schoner.LoginRequest{Secret: pr.Secret}))
	var lr schoner.LoginResponse
	e.must(json.Unmarshal(w.Body.Bytes(), &lr))
	if lr.Program == nil || !lr.Program.Signed || lr.Program.SHA256 != p.SHA256 || lr.Program.Version != schoner.ProgramVersion {
		t.Fatalf("Angebot: %+v", lr.Program)
	}
	get := func(path string, hdr map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		r := saverHTTP("GET", path, "", cookies...)
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.Routes().ServeHTTP(w, r)
		return w
	}
	passC := &http.Cookie{Name: saverPassCookie, Value: lr.Pass}
	w = get(schoner.PathProgram, nil, passC)
	if w.Code != http.StatusOK || w.Header().Get("ETag") != `"`+p.SHA256+`"` || int64(w.Body.Len()) != p.Size {
		t.Fatalf("Programm: %d %q %d", w.Code, w.Header().Get("ETag"), w.Body.Len())
	}
	if w := get(schoner.PathProgram, map[string]string{"If-Match": `"` + buildSHA + `"`}, passC); w.Code != http.StatusPreconditionFailed {
		t.Fatalf("If-Match anders: %d", w.Code)
	}
	// Download mit Einmal-Code: genau einmal, nur die Datei mit dem SHA-256 aus dem Befehl
	dl, err := h.createPCDownload(e.ctx, p.SHA256, admin)
	e.must(err)
	w = get("/schoner/pc/datei/"+dl, nil)
	if w.Code != http.StatusOK || w.Body.Len() != int(p.Size) {
		t.Fatalf("Download: %d %d", w.Code, w.Body.Len())
	}
	if w := get("/schoner/pc/datei/"+dl, nil); w.Code != http.StatusNotFound {
		t.Fatalf("zweiter Download: %d", w.Code)
	}
	dl2, err := h.createPCDownload(e.ctx, strings.Repeat("a", 64), admin)
	e.must(err)
	if w := get("/schoner/pc/datei/"+dl2, nil); w.Code != http.StatusGone {
		t.Fatalf("Download einer nicht mehr vorhandenen Datei: %d", w.Code)
	}
	// Neues Zertifikat → neu signiert
	cs2, err := h.codeSignCreate(e.ctx)
	e.must(err)
	if changed, err := h.ensureSignedPCProgram(e.ctx, admin); err != nil || !changed {
		t.Fatalf("nach Erneuern: %v %v", changed, err)
	}
	if p2, _ := h.currentPCProgram(e.ctx); p2.CertSHA256 != cs2.SHA256 {
		t.Fatal("nicht mit dem neuen Zertifikat signiert")
	}
	// W2: ausgetauschte Datei am festgehaltenen Pfad → nichts signiert, nichts ausgeliefert
	e.must(os.WriteFile(buildPath, append(build, 'x'), 0o644))
	_, _ = e.pool.Exec(e.ctx, `DELETE FROM screensaver_pc_programs`)
	signedBefore := signed
	if _, err := h.ensureSignedPCProgram(e.ctx, admin); !errors.Is(err, errPCBuildMismatch) || signed != signedBefore {
		t.Fatalf("ausgetauschter Bau: %v (signiert %d)", err, signed-signedBefore)
	}
	if _, ok := h.currentPCProgram(e.ctx); ok {
		t.Fatal("ausgetauschter Bau wird angeboten")
	}
	// nicht geschützte Angaben → nichts signiert
	e.must(os.WriteFile(buildPath, build, 0o644))
	saverRecordTrusted = func(string) error { return errors.New("gehört nicht root") }
	if _, err := h.ensureSignedPCProgram(e.ctx, admin); !errors.Is(err, errPCRecordUntrusted) || signed != signedBefore {
		t.Fatalf("ungeschützte Angaben: %v", err)
	}
	saverRecordTrusted = func(string) error { return nil }
	// Befehle: Prüfsumme und Einmal-Code stehen im Befehl, der Schlüssel nie
	cmd := pcInstallCommand("https://pdh.example.com/schoner/pc/datei/"+dl, p.SHA256, cs2.SHA1, true)
	if !strings.Contains(cmd, strings.ToUpper(p.SHA256)) || !strings.Contains(cmd, "Get-FileHash") || !strings.Contains(cmd, "InstallScreenSaver") {
		t.Fatalf("Befehl: %s", cmd)
	}
	if tc := pcTrustCommand(cs2.Cert.Raw, false); strings.Contains(tc, "PRIVATE") || !strings.Contains(tc, `Cert:\CurrentUser\Root`) {
		t.Fatalf("Vertrauensbefehl: %s", tc)
	}
}

// PCs ohne Kontakt seit 180 Tagen werden gesperrt (Grund „ohne-kontakt“), andere nicht.
func TestSaverPCStaleLock(t *testing.T) {
	e, h, _, code, _ := saverPCEnv(t, "PCStale", 3)
	var ids []string
	for i := 0; i < 2; i++ {
		w := pcPair(h, schoner.PairRequest{Code: code, Name: fmt.Sprintf("PC-S%d-%s", i, e.sfx)}, "10.20.36.1:5000")
		var pr schoner.PairResponse
		e.must(json.Unmarshal(w.Body.Bytes(), &pr))
		ids = append(ids, pr.DeviceID)
	}
	e.exec(`UPDATE terminal_devices SET last_seen_at = NOW() - interval '181 days' WHERE id = $1::uuid`, ids[0])
	if _, err := h.lockStalePCs(e.ctx); err != nil {
		t.Fatal(err)
	}
	if n := mustInt(e, `SELECT count(*) FROM terminal_devices WHERE id = $1::uuid AND revoked_reason = 'ohne-kontakt'`, ids[0]); n != 1 {
		t.Fatal("alter PC nicht gesperrt")
	}
	if n := mustInt(e, `SELECT count(*) FROM terminal_devices WHERE id = $1::uuid AND revoked_at IS NULL`, ids[1]); n != 1 {
		t.Fatal("aktiver PC gesperrt")
	}
}
