package web

// Bildschirmschoner Weg 2: die Programmdatei für Windows.
//
//   - Das Update baut die unsignierte Datei und hält SHA-256, Commit und Pfad als root fest (install_update.sh,
//     screensaver_pc_record.go). Signiert und ausgeliefert wird nur genau dieser Bau.
//   - Das PDH hat ein eigenes Code-Signatur-Zertifikat (Seite „Zertifikate“, Karte „Code-Signatur“): selbst
//     ausgestellt, nur Verwendung „Codesignatur“, ohne Sperrliste. Bewusst NICHT von der PDH-Zertifizierungsstelle:
//     die CA hat keine Namens- oder Verwendungsbeschränkung – wer ihr auf einem PC als Stammzertifizierungsstelle
//     vertraut, vertraut ihr auch für beliebige Web-Adressen. Ein selbst ausgestelltes Zertifikat nur für
//     Codesignatur kann auf dem PC nichts anderes beglaubigen.
//   - Liegt osslsigncode auf dem Server, signiert das PDH die Datei selbst (Authenticode, SHA-256, Zeitstempel wenn
//     erreichbar) und legt die signierte Fassung in screensaver_pc_programs ab – nachts und auf Knopfdruck, nie am
//     Spiegel. Der private Schlüssel liegt verschlüsselt in code_sign_keys (für Grafana nicht lesbar), wird nie angezeigt, nie ausgeliefert und nur
//     für die Dauer des Signierens in eine Datei mit Rechten 0600 in einem eigenen Ordner geschrieben.
//   - Gekoppelte PCs holen nur die signierte Fassung (GET /schoner/pc/programm mit PC-Ausweis) und setzen sie nur
//     ein, wenn Windows der Signatur vertraut und der Unterzeichner derselbe ist wie bei der laufenden Datei.
//   - Für die Erstinstallation (und für PCs, die nicht von selbst aktualisieren) erzeugt die Verwaltungsseite einen
//     PowerShell-Befehl mit einem Einmal-Code (15 Minuten, genau einmal): GET /schoner/pc/datei/{code}; der Befehl
//     vergleicht den SHA-256 und legt die Datei nur bei Übereinstimmung ab.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // nur Anzeige des Windows-Fingerabdrucks
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/schoner"
)

const (
	codeSignYears     = 10
	pcProgramMaxSize  = 32 << 20
	pcDownloadTTL     = 15 * time.Minute
	pcDownloadCodeLen = 24
)

// osslsigncodeName: Name bzw. Pfad des Signierwerkzeugs (Tests setzen eine Attrappe).
var osslsigncodeName = "osslsigncode"

// codeSignTSA: Zeitstempeldienst (RFC 3161). PDH_CODESIGN_TSA ersetzt ihn, „aus“ schaltet ihn ab. Ohne Zeitstempel
// gilt die Signatur nur bis zum Ablauf des Zertifikats (10 Jahre).
func codeSignTSA() string {
	switch v := strings.TrimSpace(os.Getenv("PDH_CODESIGN_TSA")); v {
	case "":
		return "http://timestamp.digicert.com"
	case "aus", "off":
		return ""
	default:
		return v
	}
}

var pcSignMu sync.Mutex // ein Signierlauf zur Zeit (Knopf und Nachtlauf)

var (
	errPCNoBuild    = errors.New("Auf diesem Server liegt kein Bildschirmschoner (Bau beim letzten Update fehlgeschlagen).")
	errPCNoCodeSign = errors.New("Es gibt noch kein Code-Signatur-Zertifikat.")
	errPCNoTool     = errors.New("Das Signierwerkzeug osslsigncode fehlt auf diesem Server.")
	errPCSignFailed = errors.New("Signieren fehlgeschlagen – Einzelheiten im Server-Protokoll.")
)

// codeSign: das Code-Signatur-Zertifikat des PDH.
type codeSign struct {
	Cert    *x509.Certificate
	Key     *rsa.PrivateKey
	CertPEM []byte
	SHA256  string // Fingerabdruck SHA-256 (so prüft ihn das Programm)
	SHA1    string // Fingerabdruck SHA-1 (so zeigt ihn Windows in der Zertifikatsverwaltung)
}

// newCodeSignCert: selbst ausgestellt, RSA 3072, nur „Codesignatur“, ohne Sperrliste und OCSP (das Programm hält die
// Widerrufsprüfung dann für nicht anwendbar), 10 Jahre. Keine Basiseinschränkungen – wie Windows'
// New-SelfSignedCertificate -Type CodeSigningCert.
func newCodeSignCert(app string, now time.Time) (certPEM, keyPEM []byte, err error) {
	if strings.TrimSpace(app) == "" {
		app = "PDH"
	}
	key, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		return nil, nil, err
	}
	serial, err := pkiSerial()
	if err != nil {
		return nil, nil, err
	}
	name := pkix.Name{CommonName: app + " Bildschirmschoner (Codesignatur)", Organization: []string{app}}
	tpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      name,
		Issuer:       name,
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(codeSignYears, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), nil
}

func parseCodeSign(certPEM, keyPEM []byte) (*codeSign, error) {
	ca, err := parseCA(certPEM, keyPEM) // gleiche Form (Zertifikat + PKCS#1)
	if err != nil {
		return nil, err
	}
	s256 := sha256.Sum256(ca.Cert.Raw)
	return &codeSign{Cert: ca.Cert, Key: ca.Key, CertPEM: certPEM, SHA256: hex.EncodeToString(s256[:]), SHA1: certSHA1(ca.Cert.Raw)}, nil
}

// certSHA1: Fingerabdruck, wie Windows ihn als „Fingerabdruck“ zeigt (nur zur Anzeige, nie zur Prüfung).
func certSHA1(der []byte) string {
	sum := sha1.Sum(der)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

// codeSignRead liest Zertifikat und verschlüsselten Schlüssel aus code_sign_keys (eigene Tabelle statt app_settings:
// die Grafana-Rolle liest app_settings ganz, die Schlüsselspalte von code_sign_keys aber nicht – Migration 356).
func (h *Handler) codeSignRead(ctx context.Context) (certPEM, keyEnc string, err error) {
	err = h.db.QueryRow(ctx, `SELECT cert_pem, private_key_enc FROM code_sign_keys WHERE id = 1`).Scan(&certPEM, &keyEnc)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil
	}
	return certPEM, keyEnc, err
}

// codeSignLoad: das Zertifikat oder nil (noch keins).
func (h *Handler) codeSignLoad(ctx context.Context) (*codeSign, error) {
	certPEM, keyEnc, err := h.codeSignRead(ctx)
	if err != nil {
		return nil, err
	}
	if certPEM == "" || keyEnc == "" {
		return nil, nil
	}
	keyPEM, err := decryptSecret(h.pkiKey(), keyEnc)
	if err != nil {
		return nil, errors.New("Schlüssel der Code-Signatur nicht lesbar – wurde PDH_AUTH_JWTSECRET bzw. PDH_CREDENTIALS_KEY geändert?")
	}
	return parseCodeSign([]byte(certPEM), []byte(keyPEM))
}

// codeSignCertPublic: nur der öffentliche Teil (für Seite und Download), ohne den Schlüssel zu entschlüsseln.
func (h *Handler) codeSignCertPublic(ctx context.Context) (*x509.Certificate, bool) {
	var certPEM string
	if err := h.db.QueryRow(ctx, `SELECT cert_pem FROM code_sign_keys WHERE id = 1`).Scan(&certPEM); err != nil {
		return nil, false
	}
	b, _ := pem.Decode([]byte(certPEM))
	if b == nil {
		return nil, false
	}
	c, err := x509.ParseCertificate(b.Bytes)
	return c, err == nil
}

// codeSignCreate legt das Zertifikat an oder erneuert es (der alte Schlüssel ist danach verloren). Nie am Spiegel.
func (h *Handler) codeSignCreate(ctx context.Context) (*codeSign, error) {
	if h.Mirror().On {
		return nil, errMirrorNotCreated
	}
	pkiMu.Lock()
	defer pkiMu.Unlock()
	certPEM, keyPEM, err := newCodeSignCert(h.branding().AppName, time.Now())
	if err != nil {
		return nil, err
	}
	enc, err := encryptSecret(h.pkiKey(), string(keyPEM))
	if err != nil {
		return nil, err
	}
	if _, err := h.db.Exec(ctx, `INSERT INTO code_sign_keys (id, cert_pem, private_key_enc, created_at)
		VALUES (1, $1, $2, NOW())
		ON CONFLICT (id) DO UPDATE SET cert_pem = EXCLUDED.cert_pem, private_key_enc = EXCLUDED.private_key_enc,
		    created_at = EXCLUDED.created_at`, string(certPEM), enc); err != nil {
		return nil, err
	}
	cs, err := parseCodeSign(certPEM, keyPEM)
	if err == nil {
		componentLog("zertifikate").Info().Str("sha256", cs.SHA256).Msg("code-signatur-zertifikat angelegt")
	}
	return cs, err
}

// codeSignTool: Pfad des Signierwerkzeugs, "" wenn es fehlt (Tests ersetzen die Funktion).
var codeSignTool = func() string {
	p, err := exec.LookPath(osslsigncodeName)
	if err != nil {
		return ""
	}
	return p
}

// pcSignDirPrefix: Name der Arbeitsordner beim Signieren (darin liegt kurz der Schlüssel).
const pcSignDirPrefix = "pdh-signatur-"

// removeStaleSignDirs löscht beim Start Arbeitsordner früherer Signierläufe in dir (bleiben nur nach einem Absturz
// oder hartem Beenden mitten im Signieren liegen). Unter der Signiersperre, damit kein laufender Ordner verschwindet.
func removeStaleSignDirs(dir string) int {
	pcSignMu.Lock()
	defer pcSignMu.Unlock()
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range ents {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), pcSignDirPrefix) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			componentLog("schoner").Warn().Err(err).Str("ordner", e.Name()).Msg("alter signierordner nicht entfernt")
			continue
		}
		n++
	}
	if n > 0 {
		componentLog("schoner").Warn().Int("anzahl", n).Msg("alte signierordner entfernt")
	}
	return n
}

// pcSignFile: das Signieren (Tests ersetzen es durch eine Attrappe).
var pcSignFile = signWithOsslsigncode

// signWithOsslsigncode signiert in (Authenticode, SHA-256). Mit tsa zuerst mit Zeitstempel; scheitert das, ohne.
// Der Schlüssel liegt nur während des Aufrufs in einer Datei (0600, eigener Ordner 0700), danach wird alles gelöscht.
func signWithOsslsigncode(ctx context.Context, tool string, cs *codeSign, in []byte, tsa string) (out []byte, timestamped bool, err error) {
	dir, err := os.MkdirTemp("", pcSignDirPrefix)
	if err != nil {
		return nil, false, err
	}
	defer os.RemoveAll(dir)
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, false, err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(cs.Key)})
	files := map[string][]byte{"schluessel.pem": keyPEM, "zertifikat.pem": cs.CertPEM, "ein.exe": in}
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			return nil, false, err
		}
	}
	run := func(withTS bool) ([]byte, error) {
		outPath := filepath.Join(dir, "aus.exe")
		_ = os.Remove(outPath)
		args := []string{"sign", "-certs", filepath.Join(dir, "zertifikat.pem"), "-key", filepath.Join(dir, "schluessel.pem"),
			"-h", "sha256", "-n", "PDH Bildschirmschoner"}
		if withTS {
			args = append(args, "-ts", tsa)
		}
		args = append(args, "-in", filepath.Join(dir, "ein.exe"), "-out", outPath)
		cctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cctx, tool, args...)
		cmd.Dir = dir
		var msg bytes.Buffer
		cmd.Stdout, cmd.Stderr = &msg, &msg
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("osslsigncode: %w: %s", err, strings.TrimSpace(lastLines(msg.String(), 3)))
		}
		return os.ReadFile(outPath)
	}
	if tsa != "" {
		if out, err := run(true); err == nil && signedLooksValid(in, out) {
			return out, true, nil
		} else if err != nil {
			componentLog("schoner").Warn().Err(err).Msg("signieren mit zeitstempel gescheitert – ohne zeitstempel")
		}
	}
	out, err = run(false)
	if err != nil {
		return nil, false, err
	}
	if !signedLooksValid(in, out) {
		return nil, false, errors.New("osslsigncode lieferte keine signierte Datei")
	}
	return out, false, nil
}

// signedLooksValid: die Ausgabe ist eine Programmdatei, größer als die Eingabe (Signatur angehängt) und beginnt mit
// demselben Kopf. Die Signatur selbst prüft Windows auf dem PC.
func signedLooksValid(in, out []byte) bool {
	return len(out) > len(in) && len(out) <= pcProgramMaxSize && bytes.HasPrefix(out, []byte("MZ")) &&
		len(in) >= 64 && bytes.Equal(in[:64], out[:64])
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}

// saverBuild: der unsignierte Serverbau, wie das Update ihn festgehalten hat.
type saverBuild struct {
	saverBuildRecord
	Size int64
}

// saverPCBuildInfo: der festgehaltene Bau, nur wenn die Datei am festgehaltenen Pfad genau den festgehaltenen
// SHA-256 hat. Fehler: errPCNoRecord, errPCRecordUntrusted, errPCNoBuild, errPCBuildMismatch.
func saverPCBuildInfo() (saverBuild, error) {
	rec, err := readSaverBuildRecord()
	if err != nil {
		return saverBuild{}, err
	}
	fi, err := os.Lstat(rec.Path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() <= 0 || fi.Size() > pcProgramMaxSize {
		return saverBuild{}, errPCNoBuild
	}
	if sha := dataNetSHA256(rec.Path, fi); sha != rec.SHA256 {
		componentLog("schoner").Error().Str("datei", rec.Path).Str("erwartet", rec.SHA256).Str("gefunden", sha).
			Msg("programmdatei weicht vom festgehaltenen bau ab")
		return saverBuild{}, errPCBuildMismatch
	}
	return saverBuild{saverBuildRecord: rec, Size: fi.Size()}, nil
}

// saverPCBuild: SHA-256 und Größe des festgehaltenen Serverbaus.
func saverPCBuild() (sha string, size int64, ok bool) {
	b, err := saverPCBuildInfo()
	if err != nil {
		return "", 0, false
	}
	return b.SHA256, b.Size, true
}

// readSaverBuild liest die Datei des festgehaltenen Baus und prüft den Inhalt gegen den festgehaltenen SHA-256.
func readSaverBuild() (saverBuild, []byte, error) {
	b, err := saverPCBuildInfo()
	if err != nil {
		return b, nil, err
	}
	data, err := os.ReadFile(b.Path)
	if err != nil {
		return b, nil, err
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != b.SHA256 {
		return b, nil, errPCBuildMismatch
	}
	return b, data, nil
}

// pcProgram: die Datei, die PCs bekommen.
type pcProgram struct {
	Version, SHA256         string
	Size                    int64
	Signed, Timestamped     bool
	CertSHA256, BuildSHA256 string
	SignedAt                time.Time
	fromDB                  bool
}

// signedPCProgram: die signierte Fassung der aktuellen Programmversion (ok = false: keine).
func (h *Handler) signedPCProgram(ctx context.Context) (pcProgram, bool) {
	p := pcProgram{Version: schoner.ProgramVersion, Signed: true, fromDB: true}
	err := h.db.QueryRow(ctx, `SELECT sha256, size, build_sha256, cert_sha256, timestamped, uploaded_at
		FROM screensaver_pc_programs WHERE version = $1`, schoner.ProgramVersion).Scan(
		&p.SHA256, &p.Size, &p.BuildSHA256, &p.CertSHA256, &p.Timestamped, &p.SignedAt)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			componentLog("schoner").Warn().Err(err).Msg("signierte programmdatei nicht lesbar")
		}
		return pcProgram{}, false
	}
	return p, true
}

// currentPCProgram: signierte Fassung, wenn sie zum Serverbau passt (oder kein Serverbau da ist), sonst der
// unsignierte Serverbau. ok = false: gar keine Datei.
func (h *Handler) currentPCProgram(ctx context.Context) (pcProgram, bool) {
	buildSHA, buildSize, haveBuild := saverPCBuild()
	if s, ok := h.signedPCProgram(ctx); ok && (!haveBuild || s.BuildSHA256 == buildSHA) {
		return s, true
	}
	if !haveBuild {
		return pcProgram{}, false
	}
	return pcProgram{Version: schoner.ProgramVersion, SHA256: buildSHA, Size: buildSize, BuildSHA256: buildSHA}, true
}

// saverPCProgramInfo: Angebot an angemeldete PCs – nur eine signierte Fassung (sonst nil).
func (h *Handler) saverPCProgramInfo(ctx context.Context) *schoner.ProgramInfo {
	p, ok := h.currentPCProgram(ctx)
	if !ok || !p.Signed {
		return nil
	}
	return &schoner.ProgramInfo{Version: p.Version, SHA256: p.SHA256, Size: p.Size, Signed: true}
}

// pcSignState: was der Signierlauf braucht und was fehlt (für die Seite).
type pcSignState struct {
	HaveBuild, HaveCert, HaveTool, Current bool
	Missing                                string // erster fehlender Teil in Klartext
}

func (h *Handler) pcSignStatus(ctx context.Context) pcSignState {
	var st pcSignState
	build, buildErr := saverPCBuildInfo()
	buildSHA, haveBuild := build.SHA256, buildErr == nil
	st.HaveBuild = haveBuild
	cert, haveCert := h.codeSignCertPublic(ctx)
	st.HaveCert = haveCert
	st.HaveTool = codeSignTool() != ""
	if s, ok := h.signedPCProgram(ctx); ok && haveCert {
		sum := sha256.Sum256(cert.Raw)
		st.Current = (!haveBuild || s.BuildSHA256 == buildSHA) && s.CertSHA256 == hex.EncodeToString(sum[:])
	}
	switch {
	case !haveBuild:
		st.Missing = buildErr.Error()
		if !isPCBuildErr(buildErr) {
			st.Missing = errPCNoBuild.Error()
		}
	case !haveCert:
		st.Missing = errPCNoCodeSign.Error()
	case !st.HaveTool:
		st.Missing = errPCNoTool.Error()
	}
	return st
}

// ensureSignedPCProgram signiert den Serverbau, wenn die gespeicherte Fassung fehlt oder nicht mehr zu Bau oder
// Zertifikat passt. changed = neu signiert. Nie am Spiegel.
func (h *Handler) ensureSignedPCProgram(ctx context.Context, by string) (changed bool, err error) {
	if h.db == nil || h.Mirror().On {
		return false, nil
	}
	pcSignMu.Lock()
	defer pcSignMu.Unlock()
	build, err := saverPCBuildInfo()
	if err != nil {
		if !isPCBuildErr(err) {
			componentLog("schoner").Error().Err(err).Msg("festgehaltener bau nicht lesbar")
			return false, errPCNoBuild
		}
		return false, err
	}
	buildSHA := build.SHA256
	cs, err := h.codeSignLoad(ctx)
	if err != nil {
		return false, err
	}
	if cs == nil {
		return false, errPCNoCodeSign
	}
	tool := codeSignTool()
	if tool == "" {
		return false, errPCNoTool
	}
	if s, ok := h.signedPCProgram(ctx); ok && s.BuildSHA256 == buildSHA && s.CertSHA256 == cs.SHA256 {
		return false, nil
	}
	build2, in, err := readSaverBuild()
	if err != nil {
		if isPCBuildErr(err) {
			return false, err
		}
		return false, errPCNoBuild
	}
	if build2.SHA256 != buildSHA {
		return false, errors.New("Serverbau hat sich während des Lesens geändert")
	}
	out, ts, err := pcSignFile(ctx, tool, cs, in, codeSignTSA())
	if err != nil {
		componentLog("schoner").Error().Err(err).Msg("bildschirmschoner signieren")
		return false, errPCSignFailed
	}
	sum := sha256.Sum256(out)
	if _, err := h.db.Exec(ctx, `INSERT INTO screensaver_pc_programs
			(version, sha256, size, data, build_sha256, cert_sha256, timestamped, uploaded_by, uploaded_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, '')::uuid, NOW())
		ON CONFLICT (version) DO UPDATE SET sha256 = EXCLUDED.sha256, size = EXCLUDED.size, data = EXCLUDED.data,
			build_sha256 = EXCLUDED.build_sha256, cert_sha256 = EXCLUDED.cert_sha256, timestamped = EXCLUDED.timestamped,
			uploaded_by = EXCLUDED.uploaded_by, uploaded_at = NOW()`,
		schoner.ProgramVersion, hex.EncodeToString(sum[:]), int64(len(out)), out, buildSHA, cs.SHA256, ts, by); err != nil {
		return false, err
	}
	if _, err := h.db.Exec(ctx, `DELETE FROM screensaver_pc_programs WHERE version <> $1`, schoner.ProgramVersion); err != nil {
		componentLog("schoner").Warn().Err(err).Msg("alte programmfassungen nicht entfernt")
	}
	signedSHA := hex.EncodeToString(sum[:])
	who := by
	if who == "" {
		who = "automatisch"
	}
	componentLog("schoner").Warn().Str("version", schoner.ProgramVersion).Bool("zeitstempel", ts).
		Str("bau_sha256", buildSHA).Str("commit", build.Commit).Str("signiert_sha256", signedSHA).
		Str("zertifikat_sha256", cs.SHA256).Str("durch", who).Msg("bildschirmschoner signiert")
	h.notifyPCSigned(ctx, by, build, signedSHA, cs.SHA256)
	return true, nil
}

// isPCBuildErr: Fehler mit Klartext für die Seite (sonst allgemein „kein Bau“).
func isPCBuildErr(err error) bool {
	return errors.Is(err, errPCNoBuild) || errors.Is(err, errPCNoRecord) || errors.Is(err, errPCRecordUntrusted) ||
		errors.Is(err, errPCBuildMismatch)
}

// pcSignNotify: Meldung an die Berechtigten (Tests ersetzen sie).
var pcSignNotify = func(h *Handler, ctx context.Context, ids []string, body string) { h.systemNotify(ctx, ids, body) }

// notifyPCSigned meldet jedes Signieren an alle, die den Bildschirmschoner für Windows verwalten, und an die
// Administratoren – mit Commit und Prüfwerten, damit ein unerwartetes Signieren auffällt.
func (h *Handler) notifyPCSigned(ctx context.Context, by string, build saverBuild, signedSHA, certSHA string) {
	if h.db == nil {
		return
	}
	ids := append(h.usersWithPerm(ctx, permSaverWindows, ""), h.adminIDs(ctx)...)
	who := "automatisch (Nachtlauf bzw. nach dem Start)"
	if by != "" {
		var name string
		if err := h.db.QueryRow(ctx, `SELECT COALESCE(NULLIF(TRIM(first_name || ' ' || last_name), ''), username) FROM users WHERE id = $1::uuid`, by).Scan(&name); err == nil {
			who = name
		}
	}
	body := fmt.Sprintf("Bildschirmschoner für Windows neu signiert (Version %s, Commit %s) – von %s.\nSHA-256 des Baus: %s\nSHA-256 der signierten Datei: %s\nZertifikat (SHA-256): %s\nWar das nicht erwartet, bitte sofort unter Verwaltung › Bildschirmschoner (Windows) prüfen.",
		schoner.ProgramVersion, build.Commit, who, build.SHA256, signedSHA, certSHA)
	pcSignNotify(h, ctx, ids, body)
}

// pcProgramBytes: Inhalt der Datei mit diesem SHA-256 (signierte Fassung oder Serverbau); ok = false: keine solche.
func (h *Handler) pcProgramBytes(ctx context.Context, sha string) ([]byte, bool, error) {
	var data []byte
	err := h.db.QueryRow(ctx, `SELECT data FROM screensaver_pc_programs WHERE sha256 = $1`, sha).Scan(&data)
	if err == nil {
		return data, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, false, err
	}
	if buildSHA, _, ok := saverPCBuild(); ok && buildSHA == sha {
		build, b, err := readSaverBuild()
		if err != nil || build.SHA256 != sha {
			return nil, false, nil // inzwischen ein anderer Bau
		}
		return b, true, nil
	}
	return nil, false, nil
}

// servePCProgram liefert die Datei (nie zwischengespeichert, ETag = SHA-256).
func servePCProgram(w http.ResponseWriter, r *http.Request, data []byte, sha string, mod time.Time) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+schoner.FileName+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("ETag", `"`+sha+`"`)
	http.ServeContent(w, r, schoner.FileName, mod, bytes.NewReader(data))
}

// SaverPCProgram: GET /schoner/pc/programm – signierte Fassung für einen gekoppelten PC (Ausweis als Cookie).
// Ohne Ausweis 401, Ausweis eines Browsers 403, PC gesperrt 401, keine signierte Fassung 404. If-Match mit einem
// anderen SHA-256 → 412 (die Datei hat sich seit der Anmeldung geändert).
func (h *Handler) SaverPCProgram(w http.ResponseWriter, r *http.Request) {
	pass, ok, perr := h.saverPassFrom(r)
	if perr != nil {
		saverPCFail(w, http.StatusServiceUnavailable, "", "Derzeit nicht möglich.")
		return
	}
	if !ok {
		saverPCFail(w, http.StatusUnauthorized, "gesperrt", "Nicht angemeldet.")
		return
	}
	dev, isPC := strings.CutPrefix(pass.Device, saverPCDevicePrefix)
	if !isPC {
		saverPCFail(w, http.StatusForbidden, "", "Nur für gekoppelte PCs.")
		return
	}
	ctx := r.Context()
	if _, active, err := h.saverPCProfile(ctx, dev); err != nil {
		saverPCFail(w, http.StatusServiceUnavailable, "", "Derzeit nicht möglich.")
		return
	} else if !active {
		saverPCFail(w, http.StatusUnauthorized, "gesperrt", msgPCRevoked)
		return
	}
	p, ok := h.currentPCProgram(ctx)
	if !ok || !p.Signed {
		saverPCFail(w, http.StatusNotFound, "", "Keine signierte Programmdatei vorhanden.")
		return
	}
	if im := strings.TrimSpace(r.Header.Get("If-Match")); im != "" && im != "*" && strings.Trim(im, `"`) != p.SHA256 {
		saverPCFail(w, http.StatusPreconditionFailed, "", "Die Programmdatei hat sich geändert.")
		return
	}
	data, found, err := h.pcProgramBytes(ctx, p.SHA256)
	if err != nil || !found {
		saverPCFail(w, http.StatusNotFound, "", "Keine signierte Programmdatei vorhanden.")
		return
	}
	servePCProgram(w, r, data, p.SHA256, p.SignedAt)
}

var pcDownloadCodeRe = regexp.MustCompile(`^[A-Za-z0-9-]{20,40}$`)

func hashPCDownload(c string) string {
	sum := sha256.Sum256([]byte("pdh-schoner-datei:" + normalizePairingCode(c)))
	return hex.EncodeToString(sum[:])
}

// createPCDownload: Einmal-Code für genau die Datei fileSHA (15 Minuten). Recht und Herkunft prüft der Aufrufer.
func (h *Handler) createPCDownload(ctx context.Context, fileSHA, by string) (string, error) {
	b := make([]byte, pcDownloadCodeLen)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	for i := range b {
		b[i] = pairingAlphabet[b[i]%32]
	}
	code := string(b)
	_, err := h.db.Exec(ctx, `INSERT INTO screensaver_pc_downloads (code_sha256, file_sha256, created_by, created_at, expires_at)
		VALUES ($1, $2, NULLIF($3, '')::uuid, NOW(), NOW() + $4::interval)`,
		hashPCDownload(code), fileSHA, by, fmt.Sprintf("%d seconds", int(pcDownloadTTL/time.Second)))
	if err != nil {
		return "", err
	}
	_, _ = h.db.Exec(ctx, `DELETE FROM screensaver_pc_downloads WHERE expires_at < NOW() - interval '1 day'`)
	return code, nil
}

// SaverPCDownload: GET /schoner/pc/datei/{code} – Download für den PowerShell-Befehl. Nur aus dem Firmennetz, Code
// genau einmal und 15 Minuten gültig (Fehlversuche bremsen wie die Kopplung), nicht am Spiegel (der Code wird
// verbraucht). Liefert genau die Datei, deren SHA-256 der Befehl prüft; gibt es sie nicht mehr, 410.
func (h *Handler) SaverPCDownload(w http.ResponseWriter, r *http.Request) { h.saverPCDownload(w, r, true) }

// SaverIDDownload: GET /screensaver/v1/datei/{code} – derselbe Download ohne Netzort-Bedingung (Pipinet):
// berechtigt ist allein der Einmal-Code (15 Minuten, genau einmal, nur für die Datei, deren SHA-256 der Befehl prüft).
func (h *Handler) SaverIDDownload(w http.ResponseWriter, r *http.Request) { h.saverPCDownload(w, r, false) }

func (h *Handler) saverPCDownload(w http.ResponseWriter, r *http.Request, insideOnly bool) {
	key := limiterKey(clientIP(r))
	if terminalFailLimit.blocked(key, time.Now()) {
		http.Error(w, msgPairBlocked, http.StatusTooManyRequests)
		return
	}
	if insideOnly && !saverZoneInside(h.requestOrigin(r).Zone()) {
		http.Error(w, msgPCOutside, http.StatusForbidden)
		return
	}
	if h.Mirror().On {
		http.Error(w, msgPCMirror, http.StatusServiceUnavailable)
		return
	}
	code := chi.URLParam(r, "code")
	ctx := r.Context()
	var fileSHA string
	err := errors.New("ungültig")
	if pcDownloadCodeRe.MatchString(code) {
		err = h.db.QueryRow(ctx, `UPDATE screensaver_pc_downloads SET used_at = NOW()
			WHERE code_sha256 = $1 AND used_at IS NULL AND expires_at > NOW() RETURNING file_sha256`, hashPCDownload(code)).Scan(&fileSHA)
	}
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) && err.Error() != "ungültig" {
			componentLog("schoner").Error().Err(err).Msg("download-code")
			http.Error(w, "Derzeit nicht möglich.", http.StatusServiceUnavailable)
			return
		}
		terminalFailLimit.fail(key, time.Now())
		authLog(r, false, "schoner-pc-download", "", "", "", "Download-Code ungültig, abgelaufen oder schon benutzt")
		http.Error(w, "Der Code ist ungültig, abgelaufen oder schon benutzt. Bitte im PDH einen neuen Befehl erzeugen.", http.StatusNotFound)
		return
	}
	data, found, err := h.pcProgramBytes(ctx, fileSHA)
	if err != nil {
		componentLog("schoner").Error().Err(err).Msg("download lesen")
		http.Error(w, "Derzeit nicht möglich.", http.StatusServiceUnavailable)
		return
	}
	if !found {
		http.Error(w, "Die Programmdatei hat sich inzwischen geändert. Bitte im PDH einen neuen Befehl erzeugen.", http.StatusGone)
		return
	}
	servePCProgram(w, r, data, fileSHA, time.Time{})
}

// psQuote: Zeichenkette in einfachen Anführungszeichen für PowerShell. PowerShell wertet neben ' auch die
// typografischen einfachen Anführungszeichen ‘ ’ ‚ ‛ als Ende der Zeichenkette – alle werden verdoppelt.
func psQuote(s string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range s {
		switch r {
		case '\'', '‘', '’', '‚', '‛':
			b.WriteRune(r)
		}
		b.WriteRune(r)
	}
	b.WriteByte('\'')
	return b.String()
}

// pcCommandURLOK: Adresse für einen Befehl – nur https und nur druckbare ASCII-Zeichen ohne Leerzeichen (keine
// Steuerzeichen, keine typografischen Zeichen, die PowerShell anders liest).
func pcCommandURLOK(u string) bool {
	if !strings.HasPrefix(u, "https://") || len(u) <= len("https://") || len(u) > 2048 {
		return false
	}
	for i := 0; i < len(u); i++ {
		if c := u[i]; c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

// pcThumbprintRe: Fingerabdruck SHA-1 wie Windows ihn zeigt (40 Hex-Zeichen, groß).
var pcThumbprintRe = regexp.MustCompile(`^[0-9A-F]{40}$`)

// pcInstallCommand: PowerShell-Befehl für einen PC (ohne Administratorrechte, für den angemeldeten Benutzer): lädt die
// Datei, vergleicht den SHA-256 und legt sie nur bei Übereinstimmung unter %LOCALAPPDATA%\Programs\PDH ab. thumbprint
// = Fingerabdruck (SHA-1) des Zertifikats, mit dem die Datei signiert ist: dann prüft der Befehl zusätzlich die
// Signatur (gültig und genau dieser Unterzeichner); "" = unsignierte Datei, nur die Prüfsumme. first =
// Erstinstallation: danach öffnet Windows die Bildschirmschoner-Einstellungen mit dem PDH ausgewählt.
func pcInstallCommand(url, sha, thumbprint string, first bool) string {
	var b strings.Builder
	b.WriteString("$ErrorActionPreference = 'Stop'\n")
	b.WriteString("[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor 3072\n")
	b.WriteString("$u = " + psQuote(url) + "\n")
	b.WriteString("$h = " + psQuote(strings.ToUpper(sha)) + "\n")
	b.WriteString("$d = Join-Path $env:LOCALAPPDATA 'Programs\\PDH'\n")
	b.WriteString("New-Item -ItemType Directory -Force -Path $d | Out-Null\n")
	b.WriteString("$z = Join-Path $d " + psQuote(schoner.FileName) + "\n")
	b.WriteString("$t = \"$z.befehl\"\n")
	b.WriteString("Invoke-WebRequest -UseBasicParsing -Uri $u -OutFile $t\n")
	b.WriteString("if ((Get-FileHash -Algorithm SHA256 -LiteralPath $t).Hash -ne $h) { Remove-Item -LiteralPath $t; throw 'Prüfsumme stimmt nicht – Datei verworfen, nichts installiert.' }\n")
	if thumbprint != "" {
		b.WriteString("$s = Get-AuthenticodeSignature -LiteralPath $t\n")
		b.WriteString("if ($s.Status -ne 'Valid' -or $null -eq $s.SignerCertificate -or $s.SignerCertificate.Thumbprint -ne " + psQuote(strings.ToUpper(thumbprint)) + ") { Remove-Item -LiteralPath $t; throw 'Signatur ungültig oder fremder Unterzeichner – Datei verworfen, nichts installiert. Erst dem Zertifikat des PDH vertrauen (Fingerabdruck vergleichen).' }\n")
	} else {
		b.WriteString("Write-Host 'Hinweis: Die Datei ist nicht signiert – geprüft wurde nur die Prüfsumme.'\n")
	}
	b.WriteString("Move-Item -Force -LiteralPath $t -Destination $z\n")
	if first {
		b.WriteString("Start-Process rundll32.exe -ArgumentList ('desk.cpl,InstallScreenSaver ' + $z)\n")
	} else {
		b.WriteString("Write-Host 'Bildschirmschoner aktualisiert.'\n")
	}
	return b.String()
}

// pcCodeSignEKU: einzige erlaubte Verwendung des Zertifikats (Codesignatur).
const pcCodeSignEKU = "1.3.6.1.5.5.7.3.3"

// pcTrustCommand: PowerShell-Befehl, der dem Code-Signatur-Zertifikat als Stammzertifikat vertraut – nur im Speicher
// „Vertrauenswürdige Stammzertifizierungsstellen“, nie unter „Vertrauenswürdige Herausgeber“ (das Programm prüft den
// Unterzeichner selbst; ein Herausgeber-Eintrag würde jedes so signierte Skript und jede Installation ohne Nachfrage
// zulassen). machine = für alle Benutzer (als Administrator, bewusst gewählte Variante), sonst nur für den
// angemeldeten Benutzer (Windows fragt beim Stammzertifikat nach). Vor dem Import prüft der Befehl den Fingerabdruck
// und dass das Zertifikat nur „Codesignatur“ erlaubt und keine Zertifizierungsstelle ist – sonst bricht er ab.
func pcTrustCommand(certDER []byte, machine bool) string {
	store := "CurrentUser"
	if machine {
		store = "LocalMachine"
	}
	var b strings.Builder
	b.WriteString("$ErrorActionPreference = 'Stop'\n")
	b.WriteString("$b = [Convert]::FromBase64String(" + psQuote(base64.StdEncoding.EncodeToString(certDER)) + ")\n")
	b.WriteString("$c = New-Object System.Security.Cryptography.X509Certificates.X509Certificate2 -ArgumentList (,$b)\n")
	b.WriteString("if ($c.Thumbprint -ne " + psQuote(certSHA1(certDER)) + ") { throw 'Fingerabdruck stimmt nicht – nichts importiert.' }\n")
	b.WriteString("$e = @($c.Extensions | Where-Object { $_ -is [System.Security.Cryptography.X509Certificates.X509EnhancedKeyUsageExtension] } | ForEach-Object { $_.EnhancedKeyUsages } | ForEach-Object { $_.Value })\n")
	b.WriteString("if ($e.Count -ne 1 -or $e[0] -ne " + psQuote(pcCodeSignEKU) + ") { throw 'Das Zertifikat ist nicht nur für Codesignatur – nichts importiert.' }\n")
	b.WriteString("$bc = $c.Extensions | Where-Object { $_ -is [System.Security.Cryptography.X509Certificates.X509BasicConstraintsExtension] }\n")
	b.WriteString("if ($bc -and $bc.CertificateAuthority) { throw 'Das Zertifikat ist eine Zertifizierungsstelle – nichts importiert.' }\n")
	b.WriteString("$f = Join-Path $env:TEMP 'pdh-codesignatur.cer'\n")
	b.WriteString("[IO.File]::WriteAllBytes($f, $b)\n")
	b.WriteString("Import-Certificate -FilePath $f -CertStoreLocation Cert:\\" + store + "\\Root | Out-Null\n")
	b.WriteString("Remove-Item -LiteralPath $f\n")
	b.WriteString("Write-Host ('Zertifikat importiert: ' + $c.Thumbprint)\n")
	return b.String()
}
