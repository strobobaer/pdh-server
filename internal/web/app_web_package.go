package web

// Oberfläche der Web-App: derselbe Code wie die App auf Handy und Tablet, fürs Web gebaut. Der Bau liegt nicht im PDH,
// sondern wird wie die APK (app_package.go) hochgeladen, als ZIP mit index.html an oberster Stelle.
//
//	POST /app/web-package     ZIP ablegen oder entfernen (nur Administrator mit system.server_config)
//	GET  /app/web/            die App, für angemeldete Personen
//	GET  /app/web/b/<Bau>/…   ihre Dateien; der Bau steht im Pfad, deshalb darf der Browser sie behalten
//
// Jeder Bau hat einen eigenen Ordner unter uploads/app-web. Große Dateien liegen zusätzlich gepackt daneben (.gz):
// Die App ist sonst am Handy spürbar langsamer da.

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	appWebDir       = "app-web" // unter uploads
	appWebPackage   = "pdh_app" // package_name in version.json
	appWebMax       = 100 << 20 // ZIP
	appWebMaxOpen   = 250 << 20 // ausgepackt
	appWebMaxFiles  = 2000
	appWebGzipFrom  = 2 << 10
	keyAppWeb       = "app.package.web"
	msgAppWebBad    = "Die Datei ist keine PDH-Web-App (ZIP)."
	msgAppWebBig    = "Die Datei ist zu groß (höchstens 100 MB)."
	msgAppWebEmpty  = "Bitte eine ZIP-Datei auswählen."
	appWebBaseTag   = `<base href="` + appWebBase + `">`
	appWebBuildPath = appWebBase + "b/"
)

var (
	errAppWebBad   = errors.New(msgAppWebBad)
	errAppWebBig   = errors.New(msgAppWebBig)
	errAppWebEmpty = errors.New(msgAppWebEmpty)
	appWebIDRe     = regexp.MustCompile(`^[0-9a-f]{16}$`)
	// appWebTypes: Endungen eines Flutter-Baus; alles andere geht als Datenstrom hinaus. Nicht aus der Liste des
	// Systems: Auf manchen Servern fehlt dort wasm, und ohne den richtigen Typ startet die App langsamer.
	appWebTypes = map[string]string{".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8",
		".mjs": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8", ".json": "application/json", ".wasm": "application/wasm",
		".png": "image/png", ".jpg": "image/jpeg", ".svg": "image/svg+xml", ".ico": "image/x-icon", ".ttf": "font/ttf", ".otf": "font/otf",
		".woff2": "font/woff2", ".txt": "text/plain; charset=utf-8", ".frag": "application/octet-stream"}
	appWebPacked = map[string]bool{".html": true, ".js": true, ".mjs": true, ".css": true, ".json": true, ".wasm": true, ".svg": true,
		".ttf": true, ".otf": true, ".txt": true}
)

// appWebBuild: der abgelegte Bau.
type appWebBuild struct {
	ID       string    `json:"id"`
	Version  string    `json:"version"`
	Size     int64     `json:"size"`
	Uploaded time.Time `json:"uploaded"`
}

func (b *appWebBuild) SizeText() string { return fmt.Sprintf("%d MB", max(1, (b.Size+1<<19)>>20)) }
func (b *appWebBuild) Date() string     { return b.Uploaded.Local().Format(appTimeLayout) }
func (b *appWebBuild) dir() string      { return filepath.Join("uploads", appWebDir, b.ID) }

// appWebBuild: der abgelegte Bau oder nil.
func (h *Handler) appWebBuild(ctx context.Context) *appWebBuild {
	if h.db == nil {
		return nil
	}
	var b appWebBuild
	if json.Unmarshal([]byte(h.appSetting(ctx, keyAppWeb, "")), &b) != nil || !appWebIDRe.MatchString(b.ID) {
		return nil
	}
	return &b
}

// appHome: Startseite der App-Ansicht – die Web-App, ersatzweise der Startbildschirm des PDH.
func (h *Handler) appHome(ctx context.Context) string {
	if b := h.appWebBuild(ctx); b != nil {
		if _, err := os.Stat(filepath.Join(b.dir(), "index.html")); err == nil {
			return appWebBase
		}
	}
	return startURL
}

// AppWebPage: GET /app/web/ und /app/web/b/<Bau>/…
func (h *Handler) AppWebPage(w http.ResponseWriter, r *http.Request) {
	b := h.appWebBuild(r.Context())
	if b == nil || !h.appIsPerson(r) {
		http.Redirect(w, r, startURL, http.StatusFound)
		return
	}
	if r.URL.Path == appWebBase {
		page, err := os.ReadFile(filepath.Join(b.dir(), "index.html"))
		if err != nil {
			componentLog("app").Error().Err(err).Msg("web-app: öffnen")
			http.Redirect(w, r, startURL, http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", appWebTypes[".html"])
		w.Header().Set("Cache-Control", "private, no-store")
		page = bytes.Replace(page, []byte(appWebBaseTag), []byte(`<base href="`+appWebBuildPath+b.ID+`/">`), 1)
		page = bytes.Replace(page, []byte("</head>"), []byte(h.branding().startHead()+"</head>"), 1)
		_, _ = w.Write(bytes.Replace(page, []byte("</body>"), []byte(h.appWebUserSwitch(r)+"</body>"), 1))
		return
	}
	id, name, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, appWebBuildPath), "/")
	if !strings.HasPrefix(r.URL.Path, appWebBuildPath) || name == "" || name == "index.html" {
		http.Redirect(w, r, appWebBase, http.StatusFound) // neu geladen: immer über die Startadresse
		return
	}
	if id != b.ID || !fs.ValidPath(name) { // alter Bau: die Seite lädt sich beim nächsten Öffnen neu
		w.Header().Set("Cache-Control", "no-store")
		http.NotFound(w, r)
		return
	}
	full := filepath.Join(b.dir(), filepath.FromSlash(name))
	ext := strings.ToLower(path.Ext(name))
	ct := appWebTypes[ext]
	if ct == "" {
		ct = "application/octet-stream"
	}
	hd := w.Header()
	hd.Set("Content-Type", ct)
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Cache-Control", "private, max-age=31536000, immutable")
	if appWebPacked[ext] {
		hd.Add("Vary", "Accept-Encoding")
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") && r.Header.Get("Range") == "" {
			if f, err := os.Open(full + ".gz"); err == nil {
				defer f.Close()
				hd.Set("Content-Encoding", "gzip")
				http.ServeContent(w, r, "", b.Uploaded, f)
				return
			}
		}
	}
	f, err := os.Open(full)
	if err != nil {
		hd.Set("Cache-Control", "no-store")
		hd.Set("Content-Type", "text/plain; charset=utf-8")
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.IsDir() {
		hd.Set("Cache-Control", "no-store")
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, "", b.Uploaded, f)
}

// appWebUserSwitch: unsichtbarer Verweis „Benutzer wechseln“ wie im Benutzermenü. pdh-users.js merkt sich daran die Person
// dieses Geräts, und die App löst ihn aus (app_view.go: knownUsersOn).
func (h *Handler) appWebUserSwitch(r *http.Request) string {
	u := getUser(r)
	if u == nil || !h.knownUsersOn(r) {
		return ""
	}
	return `<a hidden href="/logout?wechsel=1" data-user-switch data-login="` + html.EscapeString(totpAccountName(u)) + `" data-name="` +
		html.EscapeString(displayUserName(u.FirstName, u.LastName, u.Username)) + `"></a><script src="` + uiURL("pdh-users.js") + `"></script>`
}

// AppWebPackageSaveWeb: POST /app/web-package – Datei „file“ ablegen oder mit remove=1 entfernen.
func (h *Handler) AppWebPackageSaveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canServerConfig(r) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	noTransferDeadline(w)
	ctx := r.Context()
	old := h.appWebBuild(ctx)
	b, err := appWebReceive(w, r)
	switch {
	case errors.Is(err, errAppWebBad), errors.Is(err, errAppWebBig), errors.Is(err, errAppWebEmpty):
		h.renderAppDevices(w, r, http.StatusUnprocessableEntity, nil, tr(h.requestLang(r), err.Error()))
		return
	case err == nil:
		value := ""
		if b != nil {
			var raw []byte
			raw, err = json.Marshal(b)
			value = string(raw)
		}
		if err == nil {
			err = h.setAppSetting(ctx, keyAppWeb, value)
		}
		if err != nil && b != nil {
			_ = os.RemoveAll(b.dir())
		}
	}
	if err != nil {
		componentLog("app").Error().Err(err).Msg("web-app: ablegen")
		http.Error(w, "Speichern derzeit nicht möglich", http.StatusInternalServerError)
		return
	}
	if old != nil {
		_ = os.RemoveAll(old.dir())
	}
	ev, msg := componentLog("app").Info().Str("von", getUser(r).ID), "web-removed"
	if b == nil {
		ev.Msg("web-app: entfernt")
	} else {
		ev.Str("version", b.Version).Int64("bytes", b.Size).Msg("web-app: abgelegt")
		msg = "web-saved"
	}
	http.Redirect(w, r, "/app/devices?package="+msg, http.StatusSeeOther)
}

// appWebReceive nimmt die hochgeladene Datei an. nil ohne Fehler = entfernen gewünscht.
func appWebReceive(w http.ResponseWriter, r *http.Request) (*appWebBuild, error) {
	r.Body = http.MaxBytesReader(w, r.Body, appWebMax+1<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, errAppWebEmpty
	}
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return nil, errAppWebEmpty
		}
		if err != nil {
			return nil, appWebReadErr(err)
		}
		switch {
		case part.FormName() == "remove":
			return nil, nil
		case part.FormName() == "file" && part.FileName() != "":
			return appWebStore(part)
		}
	}
}

func appWebReadErr(err error) error {
	var big *http.MaxBytesError
	if errors.As(err, &big) {
		return errAppWebBig
	}
	return err
}

// appWebStore legt das ZIP kurz ab, prüft es und packt es in einen neuen Ordner aus.
func appWebStore(src io.Reader) (*appWebBuild, error) {
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return nil, err
	}
	root := filepath.Join("uploads", appWebDir)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(root, "upload-*.zip")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	n, err := io.Copy(tmp, io.LimitReader(src, appWebMax+1))
	if err != nil {
		return nil, appWebReadErr(err)
	}
	if n > appWebMax {
		return nil, errAppWebBig
	}
	zr, err := zip.NewReader(tmp, n)
	if err != nil {
		return nil, errAppWebBad
	}
	b := &appWebBuild{ID: hex.EncodeToString(rnd[:]), Size: n, Uploaded: time.Now().UTC().Truncate(time.Second)}
	if b.Version, err = appWebCheck(zr); err != nil {
		return nil, err
	}
	if err := appWebUnpack(zr, b.dir()); err != nil {
		_ = os.RemoveAll(b.dir())
		return nil, err
	}
	return b, nil
}

// appWebCheck: ist das ein Web-Bau der PDH-App, für /app/web/ gebaut? Liefert seine Version.
func appWebCheck(zr *zip.Reader) (string, error) {
	var open uint64
	if len(zr.File) > appWebMaxFiles {
		return "", errAppWebBad
	}
	for _, f := range zr.File {
		if !fs.ValidPath(strings.TrimSuffix(f.Name, "/")) || strings.ContainsAny(f.Name, `\:`) || !f.Mode().IsRegular() && !f.Mode().IsDir() {
			return "", errAppWebBad
		}
		if open += f.UncompressedSize64; open > appWebMaxOpen || f.UncompressedSize64 > appWebMaxOpen {
			return "", errAppWebBig
		}
	}
	read := func(name string) []byte {
		f, err := zr.Open(name)
		if err != nil {
			return nil
		}
		defer f.Close()
		raw, _ := io.ReadAll(io.LimitReader(f, 1<<20))
		return raw
	}
	var v struct {
		Name    string `json:"package_name"`
		Version string `json:"version"`
	}
	if json.Unmarshal(read("version.json"), &v) != nil || v.Name != appWebPackage || !bytes.Contains(read("index.html"), []byte(appWebBaseTag)) {
		return "", errAppWebBad
	}
	if _, ok := appVersionParts(v.Version); !ok {
		return "", errAppWebBad
	}
	return v.Version, nil
}

func appWebUnpack(zr *zip.Reader, dir string) error {
	left := int64(appWebMaxOpen) // die Angaben im ZIP können falsch sein
	for _, f := range zr.File {
		to := filepath.Join(dir, filepath.FromSlash(f.Name))
		if f.Mode().IsDir() {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		n, err := appWebUnpackFile(f, to, left)
		if err != nil {
			return err
		}
		if left -= n; left < 0 {
			return errAppWebBig
		}
	}
	return nil
}

func appWebUnpackFile(f *zip.File, to string, left int64) (int64, error) {
	src, err := f.Open()
	if err != nil {
		return 0, errAppWebBad
	}
	defer src.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		if errors.Is(err, fs.ErrExist) { // zweimal derselbe Name
			return 0, errAppWebBad
		}
		return 0, err
	}
	defer out.Close()
	if f.UncompressedSize64 >= appWebGzipFrom && appWebPacked[strings.ToLower(path.Ext(f.Name))] {
		gf, err := os.OpenFile(to+".gz", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
		if err != nil {
			return 0, errors.Join(errAppWebBad, err)
		}
		defer gf.Close()
		gz, _ := gzip.NewWriterLevel(gf, gzip.BestCompression)
		n, err := io.Copy(io.MultiWriter(out, gz), io.LimitReader(src, left+1))
		if err != nil {
			return n, errAppWebBad
		}
		return n, errors.Join(gz.Close(), gf.Sync(), out.Sync())
	}
	n, err := io.Copy(out, io.LimitReader(src, left+1))
	if err != nil {
		return n, errAppWebBad
	}
	return n, out.Sync()
}
