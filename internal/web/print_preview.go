package web

// Vorschau für alles, was als PDF herauskommt: printRoute hängt einen Weg so ein, dass der Browser zuerst die
// Vorschauseite zeigt. Erst POST <Weg>/drucken liefert die PDF zum Drucken oder Speichern bzw. sendet sie an einen
// Netzwerkdrucker. Beide Wege laufen durch denselben Handler – Rechte und Inhalt sind damit gleich.

import (
	"bytes"
	"context"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
)

const (
	printConfirmSuffix = "/drucken"
	printRawParam      = "roh" // ?roh=1: die PDF der Vorschau selbst (für das Bild und eingebettete Ansichten)
	printTargetPC      = "pc"
	printTargetFile    = "datei"
)

// printRoute hängt GET <pattern> (Vorschau) und POST <pattern>/drucken (Bestätigung) ein.
func (h *Handler) printRoute(r chi.Router, pattern string, inner http.HandlerFunc) {
	r.Get(pattern, h.printPreview(inner))
	r.Post(pattern+printConfirmSuffix, h.printConfirm(inner))
}

// printConfirmRe: die mit printRoute eingehängten Wege samt „/drucken“ (Wächter TestPrintRoutesKnown).
var printConfirmRe = regexp.MustCompile(strings.ReplaceAll(`(?i)^/(?:protocols/(?:druck|U/pdf)|forms/(?:instances/U/pdf|ausgabeschein/(?:bm|messmittel)/U|arbeitsschein/[^/]+/U|`+
	`pruefprotokoll/U/U/U)|documents/U/revisions/\d+/preview\.pdf|planner/pdf|inventory/stocktake/U/(?:countlist|protocol|documents/U)|lab/U/protocol|`+
	`maintenance/tasks/U/protokoll|werkzeuge/auftraege/U/lieferschein|admin/support/pdf/[^/]+)/drucken$`, "U", `[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}`))

// isPrintConfirm: Die Bestätigung ändert keinen Datensatz. Sie braucht dieselben Rechte wie die Vorschau (GET), die der
// Handler prüft; Regeln für schreibende Wege gelten für sie nicht.
func isPrintConfirm(method, path string) bool {
	return method == http.MethodPost && printConfirmRe.MatchString(path)
}

// printShell: Der Browser öffnet eine Seite – nicht das Skript der Vorschau, kein eingebettetes Fenster, kein Programm.
func printShell(r *http.Request) bool {
	if r.URL.Query().Get(printRawParam) == "1" || !strings.Contains(r.Header.Get("Accept"), "text/html") {
		return false
	}
	d := r.Header.Get("Sec-Fetch-Dest")
	return d == "" || d == "document"
}

func isPDFAnswer(hd http.Header) bool {
	t, _, _ := mime.ParseMediaType(hd.Get("Content-Type"))
	return t == "application/pdf"
}

// printBuffer nimmt die Antwort eines Handlers auf. Mit send wird sie beim Flush (spätestens mit close) genau einmal
// verschickt; der Handler erfährt über FlushError, ob es geklappt hat (stServe).
type printBuffer struct {
	hd     http.Header
	status int
	body   bytes.Buffer
	send   func(b *printBuffer) error
	sent   bool
	err    error
}

func newPrintBuffer(send func(b *printBuffer) error) *printBuffer {
	return &printBuffer{hd: http.Header{}, send: send}
}

func (b *printBuffer) Header() http.Header { return b.hd }
func (b *printBuffer) WriteHeader(code int) {
	if b.status == 0 {
		b.status = code
	}
}
func (b *printBuffer) Write(p []byte) (int, error) {
	b.WriteHeader(http.StatusOK)
	return b.body.Write(p)
}

func (b *printBuffer) FlushError() error {
	if b.send == nil || b.sent || b.status != http.StatusOK || !isPDFAnswer(b.hd) {
		return b.err
	}
	b.sent = true
	b.err = b.send(b)
	return b.err
}

func (b *printBuffer) copyTo(w http.ResponseWriter) {
	for k, v := range b.hd {
		w.Header()[k] = v
	}
	if b.status == 0 {
		b.status = http.StatusOK
	}
	w.WriteHeader(b.status)
	_, _ = w.Write(b.body.Bytes())
}

// printFileName: Dateiname laut Antwort, sonst „Ausdruck.pdf“.
func printFileName(hd http.Header) string {
	if _, p, err := mime.ParseMediaType(hd.Get("Content-Disposition")); err == nil {
		if n := strings.TrimSpace(filepath.Base(p["filename"])); n != "" && n != "." {
			if u, err := url.PathUnescape(n); err == nil {
				n = u
			}
			return n
		}
	}
	return "Ausdruck.pdf"
}

// printView: was jede Vorschau braucht (Kopf, Farben, Kennung, Rücksprung).
type printView struct {
	Lang   string
	Brand  Branding
	Look   Appearance
	Job    string
	Mirror bool   // nur lesen: am PC drucken geht, ohne Vermerk
	Back   string // Ziel von „Abbrechen“, wenn sich das Fenster nicht schließen lässt
	Orient bool   // Hoch- oder Querformat in der Leiste wählbar (reine Druckseiten)
}

func (v printView) Language() string { return v.Lang }

func (h *Handler) printViewFor(r *http.Request) printView {
	brand := h.branding()
	return printView{Lang: h.requestLang(r), Brand: brand, Look: h.appearance(r, brand), Job: newPrintJob(), Mirror: h.Mirror().On, Back: printBack(r)}
}

// orientedPrintView: Druckseite, bei der die Person Hoch- oder Querformat wählt.
func (h *Handler) orientedPrintView(r *http.Request) printView {
	v := h.printViewFor(r)
	v.Orient = true
	return v
}

// printBack: die Seite, von der die Person kommt (nur eigene Adressen), sonst die Startseite.
func printBack(r *http.Request) string {
	if ref, err := url.Parse(r.Referer()); err == nil && ref.Host == r.Host && strings.HasPrefix(ref.Path, "/") && !strings.HasPrefix(ref.Path, "//") && ref.Path != r.URL.Path {
		return ref.RequestURI()
	}
	return "/"
}

type printPageData struct {
	printView
	Title, File string
	Raw, Action string
	Note        string
	Printers    []labelPrintOption
	Single      bool
	Choices     []printChoice
	Deposit     *printDeposit
	Extra       *printLink
}

// printQuery: Adresse der Vorschau ohne die eigenen Angaben, ergänzt um add.
func printQuery(r *http.Request, path string, add ...string) string {
	q := r.URL.Query()
	q.Del(printRawParam)
	for i := 0; i+1 < len(add); i += 2 {
		q.Set(add[i], add[i+1])
	}
	if e := q.Encode(); e != "" {
		return path + "?" + e
	}
	return path
}

// networkPrinters: die Netzwerkdrucker, die diese Person benutzen darf (Zebra und DYMO können keine Seiten drucken).
func (h *Handler) networkPrinters(r *http.Request) []labelPrintOption {
	if h.db == nil || h.Mirror().On || !h.hasPerm(r, "printers.use") {
		return nil
	}
	var out []labelPrintOption
	for _, p := range h.usablePrinters(r.Context()) {
		if p.Kind == "network" {
			out = append(out, p)
		}
	}
	return out
}

// printPreview: die Vorschauseite, wenn ein Browser die Adresse öffnet; sonst die PDF der Vorschau. Word und Excel
// (?datei=…) sind Dateien zum Weiterbearbeiten und gehen unverändert durch.
func (h *Handler) printPreview(inner http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get(officeParam) != "" {
			inner(w, r)
			return
		}
		run := &printRun{}
		req := withPrintRun(r, run)
		if !printShell(r) {
			inner(w, req)
			return
		}
		b := newPrintBuffer(nil)
		inner(b, req)
		if b.status != http.StatusOK || !isPDFAnswer(b.hd) {
			b.copyTo(w)
			return
		}
		file := printFileName(b.hd)
		d := printPageData{printView: h.printViewFor(r), File: file, Title: strings.TrimSuffix(file, filepath.Ext(file)),
			Raw: printQuery(r, r.URL.Path, printRawParam, "1"), Action: printQuery(r, r.URL.Path+printConfirmSuffix),
			Note: run.note, Printers: h.networkPrinters(r), Single: run.single, Choices: run.choices, Deposit: run.deposit, Extra: run.extra}
		if d.Mirror {
			d.Deposit = nil
		}
		w.Header().Set("Cache-Control", "no-store")
		h.renderPlain(w, "print_preview", "print-preview-page", d)
	}
}

// printConfirm: POST <Weg>/drucken – job (Kennung), ziel (pc, datei oder ID eines Netzwerkdruckers), anzahl.
func (h *Handler) printConfirm(inner http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		lang := h.requestLang(r)
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		if err := r.ParseForm(); err != nil {
			writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, msgPrintNoJob))
			return
		}
		run := &printRun{confirmed: true}
		// der Handler sieht dieselbe Anfrage wie bei der Vorschau
		asPreview := func(ctx context.Context) *http.Request {
			q := withPrintRun(r.WithContext(ctx), run)
			q.Method, q.Body, q.ContentLength = http.MethodGet, http.NoBody, 0
			q.Form, q.PostForm = nil, nil
			u := *r.URL
			u.Path, u.RawPath = strings.TrimSuffix(u.Path, printConfirmSuffix), ""
			q.URL = &u
			return q
		}
		target := r.PostFormValue("ziel")
		if target == printTargetPC || target == printTargetFile {
			h.printDeliver(w, r, run, asPreview, inner)
			return
		}
		h.printOnce(w, r, target, func(ctx context.Context) (string, map[string]any, error) {
			if !h.hasPerm(r, "printers.use") {
				return "", nil, printReject{http.StatusForbidden, "keine Berechtigung"}
			}
			p, err := h.loadPrinter(ctx, target)
			if err != nil || !p.Enabled || p.Kind != "network" {
				return "", nil, printReject{http.StatusBadRequest, "Bitte einen aktiven Netzwerkdrucker wählen."}
			}
			copies := clampInt(r.PostFormValue("anzahl"), 1, 1, 50)
			b := newPrintBuffer(func(b *printBuffer) error {
				if run.single {
					copies = 1
				}
				return sendToNetworkPrinter(ctx, p.Config, "PDH "+printFileName(b.hd), b.body.Bytes(), copies)
			})
			inner(b, asPreview(ctx))
			err = b.FlushError()
			switch {
			case err != nil:
				return "", nil, errors.New(tr(lang, "Druck auf „%s“ fehlgeschlagen: %s.", p.Name, strings.TrimSuffix(err.Error(), ".")))
			case b.status != http.StatusOK || !b.sent:
				msg := strings.TrimSpace(b.body.String())
				if msg == "" || len(msg) > 300 {
					msg = "Der Ausdruck konnte nicht erzeugt werden."
				}
				return "", nil, printReject{max(b.status, http.StatusBadRequest), msg}
			}
			run.finish()
			h.printTouch(ctx, p.ID)
			return tr(lang, "%d× an „%s“ gesendet", copies, p.Name), nil, nil
		})
	}
}

// printDeliver liefert die PDF zum Drucken am PC oder zum Speichern. Eine wiederholte Kennung bekommt dieselbe Datei
// noch einmal, aber ohne neuen Vermerk (wie eine Vorschau).
func (h *Handler) printDeliver(w http.ResponseWriter, r *http.Request, run *printRun, req func(context.Context) *http.Request, inner http.HandlerFunc) {
	lang := h.requestLang(r)
	job, key := printJobOf(r), r.URL.Path+"|"+printTargetPC // Drucken am PC und Speichern nehmen dieselbe Datei
	if job == "" {
		writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, msgPrintNoJob))
		return
	}
	state, _, err := h.printClaim(r.Context(), job, getUser(r).ID, key)
	if err != nil {
		componentLog("druck").Error().Err(err).Msg("druckauftrag anmelden")
		writeGlobalBoardError(w, http.StatusServiceUnavailable, tr(lang, msgPrintNoDB))
		return
	}
	if state == printStateBad {
		writeGlobalBoardError(w, http.StatusConflict, tr(lang, msgPrintForeign))
		return
	}
	run.confirmed = state == printStateNew
	rec := &statusRecorder{ResponseWriter: w}
	inner(rec, req(r.Context()))
	if state != printStateNew {
		return
	}
	if rec.status != http.StatusOK || !isPDFAnswer(w.Header()) {
		h.printSettle(job, key, printStateNew, "")
		return
	}
	if errors.Is(r.Context().Err(), context.Canceled) { // nie angekommen: kein Vermerk, dieselbe Kennung darf noch einmal
		h.printSettle(job, key, printStateNew, "")
		return
	}
	run.finish()
	h.printSettle(job, key, printStateOK, "")
}
