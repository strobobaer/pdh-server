package web

// Vorschau für alles, was als PDF herauskommt: printRoute hängt einen Weg so ein, dass der Browser zuerst die
// Vorschauseite zeigt. Erst POST <Weg>/drucken liefert die PDF zum Drucken oder Speichern bzw. sendet sie an einen
// Netzwerkdrucker. Beide Wege laufen durch denselben Handler – Rechte und Inhalt sind damit gleich.

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
)

const (
	printConfirmSuffix = "/drucken"
	printRawParam      = "roh"        // ?roh=1: die PDF der Vorschau selbst (für das Bild und eingebettete Ansichten)
	printWholeParam    = "ganz"       // ?ganz=1: Unterlage über der Grenze der Vorschau als Datei speichern
	printBackParam     = "zurueck_zu" // Rücksprung, der einen Wechsel von Vorlage oder Format übersteht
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
	`maintenance/tasks/U/protokoll|werkzeuge/(?:auftraege/U/lieferschein|auswertung/druck)|admin/support/pdf/[^/]+)/drucken$`, "U", `[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}`))

// isPrintConfirm: Die Bestätigung ändert keinen Datensatz. Sie braucht dieselben Rechte wie die Vorschau (GET), die der
// Handler prüft; Regeln für schreibende Wege gelten für sie nicht.
func isPrintConfirm(method, path string) bool {
	return method == http.MethodPost && printConfirmRe.MatchString(path)
}

// printShell: Der Browser öffnet eine Seite – nicht das Skript der Vorschau, kein eingebettetes Fenster, kein Programm.
func printShell(r *http.Request) bool { return printPageWanted(r, r.URL.Query()) }

func printPageWanted(r *http.Request, q url.Values) bool {
	if q.Get(printRawParam) == "1" || !strings.Contains(r.Header.Get("Accept"), "text/html") {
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
	max    int         // Grenze für PDF, 0 = keine (nur ansehen oder speichern, nichts wird aufgehoben)
	big    bool        // PDF über der Grenze: schon beim Schreiben abgebrochen
	claim  func() bool // Platz für eine große Übertragung (printBigSlots); nil = nicht nötig oder schon da
	full   bool        // kein solcher Platz frei: abgebrochen, der Speicher ist wieder frei
	send   func(b *printBuffer) error
	sent   bool
	err    error
}

func newPrintBuffer(send func(b *printBuffer) error) *printBuffer {
	return &printBuffer{hd: http.Header{}, max: printSeenFile, send: send}
}

func (b *printBuffer) Header() http.Header { return b.hd }
func (b *printBuffer) WriteHeader(code int) {
	if b.status == 0 {
		b.status = code
	}
}
func (b *printBuffer) Write(p []byte) (int, error) {
	b.WriteHeader(http.StatusOK)
	size := b.body.Len() + len(p)
	if b.big || b.max > 0 && size > b.max && isPDFAnswer(b.hd) {
		b.big, b.body = true, bytes.Buffer{}
		return 0, errors.New("unterlage zu groß für die druckvorschau")
	}
	if b.full || b.claim != nil && size > printSeenFile && !b.claim() {
		b.full, b.body = true, bytes.Buffer{}
		return 0, errors.New("kein platz für eine große unterlage")
	}
	return b.body.Write(p)
}

func (b *printBuffer) FlushError() error {
	if b.send == nil || b.sent || b.big || b.status != http.StatusOK || !isPDFAnswer(b.hd) {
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

// printBack: die Seite, von der die Person kommt (nur eigene Adressen), sonst die Startseite. Nach einem Wechsel von
// Vorlage oder Format steht sie in der Adresse.
func printBack(r *http.Request) string {
	if to := r.URL.Query().Get(printBackParam); to != "" && !strings.ContainsAny(to, "\\\r\n\t") {
		if u, err := url.Parse(to); err == nil && u.Scheme == "" && u.Host == "" && u.User == nil && strings.HasPrefix(to, "/") && !strings.HasPrefix(to, "//") {
			return to
		}
	}
	if ref, err := url.Parse(r.Referer()); err == nil && ref.Host == r.Host && strings.HasPrefix(ref.Path, "/") && !strings.HasPrefix(ref.Path, "//") && ref.Path != r.URL.Path {
		return ref.RequestURI()
	}
	return "/"
}

type printPageData struct {
	printView
	Title, File string
	Raw, Action string
	Stand       string // Kennung der gezeigten Datei (print_seen.go)
	Note        string
	Printers    []labelPrintOption
	Printer     string // vorgewählt: der Standarddrucker, "" = dieses Gerät
	ViewOnly    bool   // ohne Recht zum Drucken: nur ansehen
	Single      bool
	Choices     []printChoice
	Deposit     *printDeposit
	Extra       *printLink
	Retry       bool // Meldungsseite: „Neu versuchen“
}

// printQuery: Adresse der Vorschau ohne die eigenen Angaben, ergänzt um add.
func printQuery(r *http.Request, path string, add ...string) string {
	q := r.URL.Query()
	for _, k := range []string{printRawParam, printStandParam, printBackParam, printWholeParam, officeParam} {
		q.Del(k)
	}
	for i := 0; i+1 < len(add); i += 2 {
		q.Set(add[i], add[i+1])
	}
	if e := q.Encode(); e != "" {
		return path + "?" + e
	}
	return path
}

const (
	permPrintersUse   = "printers.use"
	permPrintersPages = "printers.pages" // PDF-Unterlagen und Kanban-Karten an Netzwerkdrucker (Migration 580)
)

// printerRight: das Recht, das ein Ausdruck auf einem Drucker dieser Art braucht. pages: Unterlagen und Kanban-Karten.
func printerRight(kind string, pages bool) string {
	if pages && kind == "network" {
		return permPrintersPages
	}
	return permPrintersUse
}

// printersFor: die eingerichteten Drucker, die diese Person dafür benutzen darf; am Ersatzserver keine.
func (h *Handler) printersFor(r *http.Request, pages bool) []labelPrintOption {
	if h.db == nil || h.Mirror().On || !h.hasPerm(r, permPrintersUse) && !(pages && h.hasPerm(r, permPrintersPages)) {
		return nil
	}
	return slices.DeleteFunc(h.usablePrinters(r.Context()), func(p labelPrintOption) bool { return !h.hasPerm(r, printerRight(p.Kind, pages)) })
}

// networkPrinters: Netzwerkdrucker für PDF-Unterlagen (Zebra und DYMO können keine Seiten drucken).
func (h *Handler) networkPrinters(r *http.Request) []labelPrintOption {
	return slices.DeleteFunc(h.printersFor(r, true), func(p labelPrintOption) bool { return p.Kind != "network" })
}

// defaultPrinter: der eingerichtete Standarddrucker der ersten Art, die einen hat; "" = dieses Gerät.
func defaultPrinter(list []labelPrintOption, kinds ...string) string {
	for _, k := range kinds {
		for _, p := range list {
			if p.Kind == k && p.IsDefault {
				return p.ID
			}
		}
	}
	return ""
}

// printPreview: die Vorschauseite, wenn ein Browser die Adresse öffnet; sonst die PDF der Vorschau. Word und Excel
// (?datei=…) sind Dateien zum Weiterbearbeiten und gehen durch – aber nur, wenn der Weg wirklich eine solche Datei liefert.
func (h *Handler) printPreview(inner http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q, uid, key := r.URL.Query(), getUser(r).ID, printQuery(r, r.URL.Path)
		whole := q.Get(printWholeParam) == "1" // gilt wie Word und Excel: gespeichert, sobald die Datei geliefert ist
		shell := printShell(r) && !whole
		busy := func(note string) {
			h.printRefuse(w, r, http.StatusServiceUnavailable, printPageData{Note: tr(h.requestLang(r), note), Retry: true})
		}
		if whole && h.Mirror().On {
			h.printNoSave(w, r, &printRun{})
			return
		}
		var run *printRun
		var b *printBuffer
		var big func() // Platz für eine große Übertragung, bis sie zu Ende ist
		defer func() {
			if big != nil {
				big()
			}
		}()
		// Gewartet wird auf einen solchen Platz immer ohne Datei im Speicher und ohne Platz zum Erzeugen. Zeigt sich die Größe
		// erst beim Erzeugen und ist keiner frei, entsteht die Datei danach ein zweites Mal.
		for wait := false; ; wait = true {
			if wait {
				if big = printBigSlot(r.Context()); big == nil {
					busy(msgPrintBigBusy)
					return
				}
			}
			free := printSlot(r.Context())
			if free == nil {
				busy(msgPrintBusy)
				return
			}
			defer free()
			run = &printRun{office: whole || q.Get(officeParam) != ""}
			b = newPrintBuffer(nil)
			if !shell && q.Get(printStandParam) == "" {
				b.max = 0
			}
			if big == nil {
				b.claim = func() bool {
					if big == nil {
						big = printBigTry()
					}
					return big != nil
				}
			}
			inner(b, withPrintRun(r, run))
			free() // das Senden darf dauern
			if !b.full {
				break
			}
		}
		if b.big {
			h.printTooBig(w, r, run)
			return
		}
		if b.status != http.StatusOK || !isPDFAnswer(b.hd) {
			if run.office && b.status == http.StatusOK {
				run.finish()
			}
			b.copyTo(w)
			return
		}
		if whole {
			if b.body.Len() <= printSeenFile { // passt in die Vorschau: dort speichern
				http.Redirect(w, r, printQuery(r, r.URL.Path), http.StatusSeeOther)
				return
			}
			if run.viewOnly { // die Seite zeigt den Weg dann nicht; hier gilt es auch für den direkten Aufruf
				h.printNoSave(w, r, run)
				return
			}
			b.hd.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": printFileName(b.hd)}))
			if writePDF(w, r, b.hd, b.body.Bytes()) == nil {
				run.finish()
			}
			return
		}
		if !shell {
			if stand := q.Get(printStandParam); stand != "" && q.Get(printRawParam) == "1" {
				// das Bild zur Hülle: Die Rechte hat der Handler gerade neu geprüft, gezeigt wird die aufgehobene Datei
				s := printSeenPages.get(stand, uid, key)
				if s == nil {
					http.Error(w, tr(h.requestLang(r), msgPrintStale), http.StatusConflict)
					return
				}
				b.body = bytes.Buffer{}
				_ = writePDF(w, r, s.hd, s.body)
				return
			}
			b.copyTo(w)
			return
		}
		stand := printSeenPages.put(uid, key, b.hd, b.body.Bytes())
		if stand == "" {
			h.printTooBig(w, r, run)
			return
		}
		file := printFileName(b.hd)
		d := printPageData{printView: h.printViewFor(r), File: file, Title: strings.TrimSuffix(file, filepath.Ext(file)),
			Stand: stand, Raw: printQuery(r, r.URL.Path, printRawParam, "1", printStandParam, stand), Action: printQuery(r, r.URL.Path+printConfirmSuffix),
			Note: run.note, Printers: h.networkPrinters(r), Single: run.single, Choices: run.choices, Deposit: run.deposit, Extra: run.extra, ViewOnly: run.viewOnly}
		d.Printer = defaultPrinter(d.Printers, "network")
		if d.Mirror || d.ViewOnly {
			d.Deposit = nil
		}
		if d.ViewOnly {
			d.Extra = nil
		}
		w.Header().Set("Cache-Control", "no-store")
		h.renderPlain(w, "print_preview", "print-preview-page", d)
	}
}

// printTooBig: Die Unterlage passt nicht in die Vorschau. Eine Sammelauswahl gibt es auch einzeln (ZIP); eine einzelne
// Unterlage lässt sich unmittelbar öffnen und speichern.
func (h *Handler) printTooBig(w http.ResponseWriter, r *http.Request, run *printRun) {
	lang := h.requestLang(r)
	d := printPageData{Note: tr(lang, msgPrintTooBig, printSeenFile>>20), Extra: run.extra}
	if run.extra == nil {
		d.Note = tr(lang, msgPrintBigOne, printSeenFile>>20)
		d.Raw = printQuery(r, r.URL.Path, printRawParam, "1")
		if !run.viewOnly && !h.Mirror().On {
			d.Action = printQuery(r, r.URL.Path, printWholeParam, "1")
		}
	}
	if run.viewOnly {
		d.Extra, d.Note = nil, d.Note+" "+tr(lang, run.note)
	}
	h.printRefuse(w, r, http.StatusRequestEntityTooLarge, d)
}

// printNoSave: Diese Person darf die große Unterlage nur ansehen, oder der Server ist der Spiegel (kein Vermerk möglich).
func (h *Handler) printNoSave(w http.ResponseWriter, r *http.Request, run *printRun) {
	lang := h.requestLang(r)
	note := tr(lang, "Dieser Server ist der Spiegel und nimmt keine Änderungen an – bitte die gemeinsame Adresse des PDH nutzen.")
	if run.viewOnly {
		note = tr(lang, run.note)
	}
	h.printRefuse(w, r, http.StatusForbidden, printPageData{Note: note, Raw: printQuery(r, r.URL.Path, printRawParam, "1")})
}

// printRefuse: Meldung statt der Vorschau – als Seite mit „Zurück“, für Skripte und eingebettete Ansichten als Text.
func (h *Handler) printRefuse(w http.ResponseWriter, r *http.Request, status int, d printPageData) {
	q := r.URL.Query()
	if d.Retry && q.Get(printStandParam) == "" {
		q.Del(printRawParam) // „PDF öffnen“ im eigenen Fenster: auch dort eine Seite mit neuem Versuch
	}
	if !printPageWanted(r, q) {
		http.Error(w, d.Note, status)
		return
	}
	d.printView = h.printViewFor(r)
	if d.Retry {
		again := r.URL.Query() // derselbe Aufruf, auch „Als PDF speichern“ und „PDF öffnen“
		again.Set(printBackParam, d.Back)
		d.Action = r.URL.Path + "?" + again.Encode()
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	h.renderPlain(w, "print_preview", "print-refused-page", d)
}

// writePDF verschickt die Datei; ein Fehler heißt, sie ist nicht ganz angekommen.
func writePDF(w http.ResponseWriter, r *http.Request, hd http.Header, body []byte) error {
	for k, v := range hd {
		w.Header()[k] = v
	}
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(body); err != nil {
		return err
	}
	if err := http.NewResponseController(w).Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return r.Context().Err()
}

// failure: Meldung eines Handlers, der keine PDF geliefert hat.
func (b *printBuffer) failure(lang string) (int, string) {
	if b.big {
		return http.StatusRequestEntityTooLarge, tr(lang, msgPrintTooBig, printSeenFile>>20)
	}
	msg := strings.TrimSpace(b.body.String())
	if msg == "" || len(msg) > 300 || strings.Contains(msg, "<") {
		msg = "Der Ausdruck konnte nicht erzeugt werden."
	}
	return max(b.status, http.StatusBadRequest), msg
}

// printConfirm: POST <Weg>/drucken – job (Kennung), ziel (pc, datei oder ID eines Netzwerkdruckers), anzahl und stand
// (die gezeigte Datei; ohne sie wird nichts ausgegeben).
func (h *Handler) printConfirm(inner http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		lang := h.requestLang(r)
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		if err := r.ParseForm(); err != nil {
			writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, msgPrintNoJob))
			return
		}
		run := &printRun{confirmed: true}
		preview := strings.TrimSuffix(r.URL.Path, printConfirmSuffix)
		// der Handler sieht dieselbe Anfrage wie bei der Vorschau
		asPreview := func(ctx context.Context) *http.Request {
			q := withPrintRun(r.WithContext(ctx), run)
			q.Method, q.Body, q.ContentLength = http.MethodGet, http.NoBody, 0
			q.Form, q.PostForm = nil, nil
			u := *r.URL
			u.Path, u.RawPath = preview, ""
			v := u.Query()
			v.Del(officeParam)
			u.RawQuery = v.Encode()
			q.URL = &u
			return q
		}
		if printJobOf(r) == "" {
			writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, msgPrintNoJob))
			return
		}
		seen := printSeenPages.get(r.PostFormValue(printStandParam), getUser(r).ID, printQuery(r, preview))
		if seen == nil {
			printFail(w, http.StatusConflict, printStateStale, tr(lang, msgPrintStale))
			return
		}
		// die gezeigte Datei; nur beim Original eines Inventurprotokolls ist die Ausgabe bewusst eine andere als das Bild
		body := func(b *printBuffer) []byte {
			if run.single {
				return b.body.Bytes()
			}
			b.body = bytes.Buffer{} // nur das Bild wird verschickt; der Speicher ist frei, bevor das Senden beginnt
			return seen.body
		}
		target := r.PostFormValue("ziel")
		if target == printTargetPC || target == printTargetFile {
			h.printDeliver(w, r, run, asPreview, inner, body)
			return
		}
		copies, err := printCount(r.PostForm, "anzahl", "Anzahl", 1, 1, 50)
		if err != nil {
			printRefuse(w, lang, err)
			return
		}
		h.printOnce(w, r, target, func(ctx context.Context, _ bool) (printOut, error) {
			if !h.hasPerm(r, permPrintersPages) {
				return printOut{}, printReject{http.StatusForbidden, "Dir fehlt das Recht, Unterlagen an Netzwerkdrucker zu senden.", ""}
			}
			p, err := h.loadPrinter(ctx, target)
			if err != nil || !p.Enabled || p.Kind != "network" {
				return printOut{}, printReject{http.StatusBadRequest, "Bitte einen aktiven Netzwerkdrucker wählen.", ""}
			}
			done, err := printerSlot(ctx, lang, p)
			if err != nil {
				return printOut{}, err
			}
			defer done()
			free := printSlot(ctx)
			if free == nil {
				return printOut{}, printReject{http.StatusServiceUnavailable, msgPrintBusy, ""}
			}
			defer free()
			checkCopies := false
			b := newPrintBuffer(func(b *printBuffer) (err error) {
				if run.single {
					copies = 1
				}
				pdf := body(b)
				free() // ein Drucker, der nicht antwortet, hält nur sich selbst auf
				checkCopies, err = sendToNetworkPrinter(ctx, p.Config, "PDH "+printFileName(b.hd), pdf, copies)
				return err
			})
			inner(b, asPreview(ctx))
			err = b.FlushError()
			switch {
			case err != nil:
				return printOut{}, printerFailed(lang, p.Name, err)
			case b.status != http.StatusOK || !b.sent:
				code, msg := b.failure(lang)
				return printOut{}, printReject{code, msg, ""}
			}
			run.finish()
			h.printTouch(ctx, p.ID)
			msg := tr(lang, "%d× an „%s“ gesendet", copies, p.Name)
			if checkCopies {
				msg += ". " + tr(lang, msgPrinterCopies)
			}
			return printOut{msg: msg}, nil
		})
	}
}

// printDeliver liefert die PDF zum Drucken am PC oder zum Speichern. Eine wiederholte Kennung bekommt dieselbe Datei
// noch einmal, aber ohne neuen Vermerk (wie eine Vorschau).
func (h *Handler) printDeliver(w http.ResponseWriter, r *http.Request, run *printRun, req func(context.Context) *http.Request, inner http.HandlerFunc, body func(*printBuffer) []byte) {
	lang := h.requestLang(r)
	job, key := printJobOf(r), printTarget(r, printTargetPC) // Drucken am PC und Speichern nehmen dieselbe Datei
	if job == "" {
		writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, msgPrintNoJob))
		return
	}
	e, ticket, err := h.printClaim(r.Context(), job, getUser(r).ID, key)
	if err != nil {
		componentLog("druck").Error().Err(err).Msg("druckauftrag anmelden")
		printFail(w, http.StatusServiceUnavailable, printStateFree, tr(lang, msgPrintNoDB))
		return
	}
	if e.state == printStateBad {
		printFail(w, http.StatusConflict, printStateBad, tr(lang, cmp.Or(e.msg, msgPrintForeign)))
		return
	}
	first, settled := e.state == printStateNew, printStateNew
	run.confirmed = first
	defer func() {
		if first { // nichts geliefert oder nie angekommen: kein Vermerk, dieselbe Kennung darf noch einmal
			h.printSettle(ticket, settled, "")
		}
	}()
	free := printSlot(r.Context())
	if free == nil {
		printFail(w, http.StatusServiceUnavailable, printStateFree, tr(lang, msgPrintBusy))
		return
	}
	defer free()
	b := newPrintBuffer(func(b *printBuffer) error {
		pdf := body(b)
		free()
		return writePDF(w, r, b.hd, pdf)
	})
	inner(b, req(r.Context()))
	err = b.FlushError()
	if !b.sent {
		code, msg := b.failure(lang)
		printFail(w, code, printStateFree, tr(lang, msg))
		return
	}
	if first && err == nil {
		run.finish()
		settled = printStateOK
	}
}
