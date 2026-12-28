package web

// PDH-App für Android aus dem PDH laden, ohne Store.
//
//	POST /app/package             APK ablegen oder entfernen (nur Administrator mit system.server_config)
//	GET  /app/setup/android.apk   die APK laden (ohne Anmeldung, nur mit gültigem Ladeschlüssel)
//
// Den Ladeschlüssel stellt die Seite „App installieren“ aus (app.use), er steckt im QR-Code und gilt eine Stunde: Das
// Telefon ist beim ersten Mal noch nicht angemeldet, Fremde sollen die Datei aber nicht laden können.
//
// Es gibt immer nur eine Datei (uploads/app-packages, in Sicherung und Abgleich enthalten, unter /uploads gesperrt); ihre
// Beschreibung steht in app_settings. „Neueste Version“ ändert sich durch das Ablegen nicht – sie sperrt ältere Apps aus.

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/golang-jwt/jwt/v5"
)

const (
	appPackageDir      = "app-packages" // unter uploads
	appPackageID       = "de.pdh.app"
	appPackageMax      = 300 << 20
	appPackageTTL      = time.Hour
	appPackagePath     = "/app/setup/android.apk"
	keyAppPackage      = "app.package.android"
	appManifestMax     = 1 << 20
	msgAppPackageBad   = "Die Datei ist keine PDH-App für Android (APK)."
	msgAppPackageBig   = "Die Datei ist zu groß (höchstens 300 MB)."
	msgAppPackageEmpty = "Bitte eine APK-Datei auswählen."
)

var (
	errAppPackageBad   = errors.New(msgAppPackageBad)
	errAppPackageBig   = errors.New(msgAppPackageBig)
	errAppPackageEmpty = errors.New(msgAppPackageEmpty)
	appPackageFileRe   = regexp.MustCompile(`^pdh-app-[0-9a-f]{16}\.apk$`)
)

// appPackage: die abgelegte Datei.
type appPackage struct {
	File     string    `json:"file"`
	Version  string    `json:"version"`
	Size     int64     `json:"size"`
	Uploaded time.Time `json:"uploaded"`
}

func (p *appPackage) SizeText() string { return fmt.Sprintf("%d MB", max(1, (p.Size+1<<19)>>20)) }
func (p *appPackage) Date() string     { return p.Uploaded.Local().Format(appTimeLayout) }
func (p *appPackage) path() string     { return filepath.Join("uploads", appPackageDir, p.File) }

// appPackage: die abgelegte APK oder nil.
func (h *Handler) appPackage(ctx context.Context) *appPackage {
	var p appPackage
	if json.Unmarshal([]byte(h.appSetting(ctx, keyAppPackage, "")), &p) != nil || !appPackageFileRe.MatchString(p.File) {
		return nil
	}
	return &p
}

func (h *Handler) appPackageKey() []byte { return []byte("pdh/app-package/" + h.jwtSecret) }

func (h *Handler) appPackageToken() (string, error) {
	return jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"exp": time.Now().Add(appPackageTTL).Unix()}).SignedString(h.appPackageKey())
}

func (h *Handler) appPackageTokenOK(raw string) bool {
	t, err := jwt.Parse(raw, func(*jwt.Token) (interface{}, error) { return h.appPackageKey(), nil },
		jwt.WithExpirationRequired(), jwt.WithValidMethods([]string{"HS256"}))
	return err == nil && t.Valid
}

// AppPackageDownload: GET /app/setup/android.apk?k=…
func (h *Handler) AppPackageDownload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	k := r.URL.Query().Get("k")
	if !h.appPackageTokenOK(k) { // die Einrichtungsseite erklärt, wie es weitergeht
		http.Redirect(w, r, "/app/setup", http.StatusSeeOther)
		return
	}
	p := h.appPackage(r.Context())
	if p == nil {
		http.Redirect(w, r, "/app/setup", http.StatusSeeOther)
		return
	}
	f, err := os.Open(p.path())
	if err != nil {
		componentLog("app").Error().Err(err).Msg("app: apk öffnen")
		http.Error(w, "Die App ist gerade nicht verfügbar.", http.StatusServiceUnavailable)
		return
	}
	defer f.Close()
	noTransferDeadline(w)
	w.Header().Set("Content-Type", "application/vnd.android.package-archive")
	w.Header().Set("Content-Disposition", `attachment; filename="PDH-App-`+p.Version+`.apk"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "", p.Uploaded, f)
}

// AppPackageSaveWeb: POST /app/package – Datei „file“ ablegen oder mit remove=1 entfernen.
func (h *Handler) AppPackageSaveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canServerConfig(r) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	noTransferDeadline(w)
	r.Body = http.MaxBytesReader(w, r.Body, appPackageMax+1<<20)
	ctx := r.Context()
	old := h.appPackage(ctx)
	var p *appPackage
	mr, err := r.MultipartReader()
	if err != nil {
		err = errAppPackageEmpty
	} else {
		p, err = appPackageReceive(mr)
	}
	switch {
	case errors.Is(err, errAppPackageBad), errors.Is(err, errAppPackageBig), errors.Is(err, errAppPackageEmpty):
		h.renderAppDevices(w, r, http.StatusUnprocessableEntity, nil, tr(h.requestLang(r), err.Error()))
		return
	case err == nil:
		value := ""
		if p != nil {
			var raw []byte
			raw, err = json.Marshal(p)
			value = string(raw)
		}
		if err == nil {
			err = h.setAppSetting(ctx, keyAppPackage, value)
		}
		if err != nil && p != nil {
			_ = os.Remove(p.path())
		}
	}
	if err != nil {
		componentLog("app").Error().Err(err).Msg("app: apk ablegen")
		http.Error(w, "Speichern derzeit nicht möglich", http.StatusInternalServerError)
		return
	}
	if old != nil {
		_ = os.Remove(old.path())
	}
	ev := componentLog("app").Info().Str("von", getUser(r).ID)
	if p == nil {
		ev.Msg("app: apk entfernt")
		http.Redirect(w, r, "/app/devices?package=removed", http.StatusSeeOther)
		return
	}
	ev.Str("version", p.Version).Int64("bytes", p.Size).Msg("app: apk abgelegt")
	http.Redirect(w, r, "/app/devices?package=saved", http.StatusSeeOther)
}

// appPackageReceive legt die hochgeladene APK ab und prüft sie. nil ohne Fehler = entfernen gewünscht.
func appPackageReceive(mr *multipart.Reader) (*appPackage, error) {
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return nil, errAppPackageEmpty
		}
		if err != nil {
			return nil, appPackageReadErr(err)
		}
		switch {
		case part.FormName() == "remove":
			return nil, nil
		case part.FormName() == "file" && part.FileName() != "":
			return appPackageStore(part)
		}
	}
}

func appPackageReadErr(err error) error {
	var big *http.MaxBytesError
	if errors.As(err, &big) {
		return errAppPackageBig
	}
	return err
}

func appPackageStore(src io.Reader) (*appPackage, error) {
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return nil, err
	}
	p := &appPackage{File: "pdh-app-" + hex.EncodeToString(rnd[:]) + ".apk", Uploaded: time.Now().UTC().Truncate(time.Second)}
	if err := os.MkdirAll(filepath.Dir(p.path()), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(p.path(), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return nil, err
	}
	p.Size, err = io.Copy(f, io.LimitReader(src, appPackageMax+1))
	if err != nil {
		err = appPackageReadErr(err)
	} else if p.Size > appPackageMax {
		err = errAppPackageBig
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		p.Version, err = appPackageVersion(p.path())
	}
	if err != nil {
		_ = os.Remove(p.path())
		return nil, err
	}
	return p, nil
}

// appPackageVersion liest die Version aus der APK und weist alles ab, was nicht die PDH-App ist.
func appPackageVersion(path string) (string, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return "", errAppPackageBad
	}
	defer zr.Close()
	f, err := zr.Open("AndroidManifest.xml")
	if err != nil {
		return "", errAppPackageBad
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, appManifestMax))
	if err != nil {
		return "", errAppPackageBad
	}
	id, version := apkManifest(raw)
	if _, ok := appVersionParts(version); id != appPackageID || !ok {
		return "", errAppPackageBad
	}
	return version, nil
}

// apkManifest: Paketname und Version aus dem binären AndroidManifest.xml (Zeichenketten und Merkmale des ersten
// Elements). Leer, wenn die Datei anders aufgebaut ist.
func apkManifest(b []byte) (id, version string) {
	le := binary.LittleEndian
	if len(b) < 8 || le.Uint16(b) != 0x0003 {
		return "", ""
	}
	var pool []byte
	for pos := 8; pos+8 <= len(b); {
		size := int(le.Uint32(b[pos+4:]))
		if size < 8 || size > len(b)-pos {
			return "", ""
		}
		chunk := b[pos : pos+size]
		switch le.Uint16(chunk) {
		case 0x0001:
			pool = chunk
		case 0x0102: // erstes Element: <manifest>
			if len(chunk) < 36 {
				return "", ""
			}
			step, n := int(le.Uint16(chunk[26:])), int(le.Uint16(chunk[28:]))
			at := 16 + int(le.Uint16(chunk[24:]))
			for ; n > 0 && step >= 20 && at+step <= len(chunk); n, at = n-1, at+step {
				value := ""
				if chunk[at+15] == 0x03 {
					value = apkString(pool, le.Uint32(chunk[at+16:]))
				}
				switch apkString(pool, le.Uint32(chunk[at+4:])) {
				case "package":
					id = value
				case "versionName":
					version = value
				}
			}
			return id, version
		}
		pos += size
	}
	return "", ""
}

// apkString: Eintrag i der Zeichenkettentabelle (UTF-8 oder UTF-16); hier reichen kurze Texte bis 127 Zeichen.
func apkString(pool []byte, i uint32) string {
	le := binary.LittleEndian
	if len(pool) < 28 || i >= le.Uint32(pool[8:]) || 28+4*int(i)+4 > len(pool) {
		return ""
	}
	at := int64(le.Uint32(pool[20:])) + int64(le.Uint32(pool[28+4*int(i):]))
	if at+2 > int64(len(pool)) {
		return ""
	}
	s := pool[at:]
	if le.Uint32(pool[16:])&0x100 != 0 {
		if n := int(s[1]); n < 0x80 && len(s) >= 2+n {
			return string(s[2 : 2+n])
		}
		return ""
	}
	n := int(le.Uint16(s))
	if n >= 0x80 || len(s) < 2+2*n {
		return ""
	}
	u := make([]uint16, n)
	_ = binary.Read(bytes.NewReader(s[2:]), le, u)
	return string(utf16.Decode(u))
}

// appPackageLink: Adresse zum Laden mit diesem Schlüssel.
func appPackageLink(k string) string {
	return appPackagePath + "?k=" + url.QueryEscape(strings.TrimSpace(k))
}
