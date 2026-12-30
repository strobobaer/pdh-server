package web

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"time"

	"github.com/go-pdf/fpdf"
	"rsc.io/qr"
)

// Netzwerkdrucker: IPP/IPPS (Port 631, Standard bei allen aktuellen
// Buero-Druckern, "AirPrint"/"Mopria") oder RAW/JetDirect (Port 9100).
// Gedruckt wird PDF; IPP liefert ausserdem Zustand, Toner und Formate.

// ── IPP (RFC 8010/8011), nur was das PDH braucht ─────────────

const (
	ippOpPrintJob         = 0x0002
	ippOpGetPrinterAttrs  = 0x000B
	ippTagOperation       = 0x01
	ippTagJob             = 0x02
	ippTagEnd             = 0x03
	ippTagInteger         = 0x21
	ippTagBoolean         = 0x22
	ippTagEnum            = 0x23
	ippTagText            = 0x41
	ippTagName            = 0x42
	ippTagKeyword         = 0x44
	ippTagURI             = 0x45
	ippTagCharset         = 0x47
	ippTagNaturalLanguage = 0x48
	ippTagMimeMediaType   = 0x49
)

type ippValue struct {
	Tag byte
	Raw []byte
}

func (v ippValue) String() string { return string(v.Raw) }

func (v ippValue) Int() int {
	if len(v.Raw) == 4 {
		return int(int32(binary.BigEndian.Uint32(v.Raw)))
	}
	if len(v.Raw) == 1 {
		return int(v.Raw[0])
	}
	return 0
}

type ippWriter struct{ bytes.Buffer }

func (w *ippWriter) attr(tag byte, name string, value []byte) {
	w.WriteByte(tag)
	_ = binary.Write(w, binary.BigEndian, uint16(len(name)))
	w.WriteString(name)
	_ = binary.Write(w, binary.BigEndian, uint16(len(value)))
	w.Write(value)
}

func (w *ippWriter) str(tag byte, name, value string) { w.attr(tag, name, []byte(value)) }

func (w *ippWriter) integer(tag byte, name string, n int) {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, uint32(int32(n)))
	w.attr(tag, name, b)
}

func ippHeader(op uint16, reqID uint32, printerURI, user string) *ippWriter {
	w := &ippWriter{}
	w.Write([]byte{0x02, 0x00}) // IPP 2.0
	_ = binary.Write(w, binary.BigEndian, op)
	_ = binary.Write(w, binary.BigEndian, reqID)
	w.WriteByte(ippTagOperation)
	w.str(ippTagCharset, "attributes-charset", "utf-8")
	w.str(ippTagNaturalLanguage, "attributes-natural-language", "de")
	w.str(ippTagURI, "printer-uri", printerURI)
	w.str(ippTagName, "requesting-user-name", user)
	return w
}

// parseIPPResponse liefert Statuscode und alle Attribute (Name → Werte).
func parseIPPResponse(b []byte) (uint16, map[string][]ippValue, error) {
	if len(b) < 9 {
		return 0, nil, errors.New("IPP-Antwort zu kurz")
	}
	status := binary.BigEndian.Uint16(b[2:4])
	attrs := map[string][]ippValue{}
	p, last := 8, ""
	for p < len(b) {
		tag := b[p]
		p++
		if tag == ippTagEnd {
			break
		}
		if tag < 0x10 { // Beginn einer Attributgruppe
			continue
		}
		if p+2 > len(b) {
			return status, attrs, errors.New("IPP-Antwort beschädigt")
		}
		nl := int(binary.BigEndian.Uint16(b[p:]))
		p += 2
		if p+nl+2 > len(b) {
			return status, attrs, errors.New("IPP-Antwort beschädigt")
		}
		name := string(b[p : p+nl])
		p += nl
		vl := int(binary.BigEndian.Uint16(b[p:]))
		p += 2
		if p+vl > len(b) {
			return status, attrs, errors.New("IPP-Antwort beschädigt")
		}
		if name == "" { // weiterer Wert desselben Attributs
			name = last
		}
		attrs[name] = append(attrs[name], ippValue{Tag: tag, Raw: append([]byte(nil), b[p:p+vl]...)})
		last = name
		p += vl
	}
	return status, attrs, nil
}

type ippTarget struct {
	HTTPURL, PrinterURI string
	Insecure            bool
}

func ippTargetFrom(config map[string]string) ippTarget {
	host := strings.TrimSpace(config["host"])
	port := firstNonEmpty(strings.TrimSpace(config["port"]), "631")
	path := firstNonEmpty(strings.TrimSpace(config["ipp_path"]), "/ipp/print")
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	hp := host + ":" + port
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") { // IPv6
		hp = "[" + host + "]:" + port
	}
	if config["protocol"] == "ipps" {
		return ippTarget{"https://" + hp + path, "ipps://" + hp + path, config["tls_insecure"] == "true"}
	}
	return ippTarget{"http://" + hp + path, "ipp://" + hp + path, false}
}

func ippDo(ctx context.Context, t ippTarget, body io.Reader) (uint16, map[string][]ippValue, error) {
	connected := false // erst danach geht etwas an den Drucker
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected = true }})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.HTTPURL, body)
	if err != nil {
		return 0, nil, printerFault{msg: "Die Druckeradresse ist ungültig"}
	}
	req.Header.Set("Content-Type", "application/ipp")
	client := firmennetzClient(printerPolicy(), 60*time.Second)
	if t.Insecure {
		// Drucker haben fast immer selbst signierte Zertifikate
		if tr, ok := client.Transport.(*http.Transport); ok {
			tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		if !connected {
			return 0, nil, printerUnreached(err)
		}
		componentLog("druck").Warn().Err(err).Msg("ipp-anfrage")
		return 0, nil, printerFault{msg: msgPrinterBroken, sent: true}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, nil, printerFault{"Der Drucker antwortet mit HTTP %d – IPP-Pfad prüfen (meist /ipp/print)", []any{resp.StatusCode}, !httpRefused(resp.StatusCode)}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		componentLog("druck").Warn().Err(err).Msg("ipp-antwort")
		return 0, nil, printerFault{msg: msgPrinterBroken, sent: true}
	}
	status, attrs, err := parseIPPResponse(b)
	if err != nil {
		componentLog("druck").Warn().Err(err).Msg("ipp-antwort")
		return 0, nil, printerFault{msg: msgPrinterAnswer, sent: true}
	}
	return status, attrs, nil
}

// httpRefused: Antworten, mit denen der Drucker die Anfrage eindeutig ablehnt, ohne sie anzusehen. Bei jeder anderen kann der
// Auftrag schon weitergegeben sein (Proxy davor, Fehler mittendrin).
func httpRefused(code int) bool {
	switch code {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusRequestEntityTooLarge, http.StatusUpgradeRequired:
		return true
	}
	return false
}

type ippPrinterInfo struct {
	State           int // 3 bereit, 4 druckt, 5 angehalten
	Reasons         []string
	MakeModel, Name string
	Accepting       bool
	Formats         []string
	Markers         []string // "Schwarz 45 %"
	QueuedJobs      int
}

func ippGetPrinter(ctx context.Context, t ippTarget) (ippPrinterInfo, error) {
	w := ippHeader(ippOpGetPrinterAttrs, 1, t.PrinterURI, "pdh")
	for i, a := range []string{"printer-state", "printer-state-reasons", "printer-make-and-model", "printer-name", "printer-is-accepting-jobs",
		"document-format-supported", "marker-names", "marker-levels", "queued-job-count"} {
		name := "requested-attributes"
		if i > 0 {
			name = ""
		}
		w.str(ippTagKeyword, name, a)
	}
	w.WriteByte(ippTagEnd)
	status, attrs, err := ippDo(ctx, t, bytes.NewReader(w.Bytes()))
	if err != nil {
		return ippPrinterInfo{}, err
	}
	if status > 0x00FF {
		return ippPrinterInfo{}, ippFault(status, attrs)
	}
	info := ippPrinterInfo{Accepting: true}
	if v := attrs["printer-state"]; len(v) > 0 {
		info.State = v[0].Int()
	}
	for _, v := range attrs["printer-state-reasons"] {
		if s := v.String(); s != "none" {
			info.Reasons = append(info.Reasons, s)
		}
	}
	if v := attrs["printer-make-and-model"]; len(v) > 0 {
		info.MakeModel = v[0].String()
	}
	if v := attrs["printer-name"]; len(v) > 0 {
		info.Name = v[0].String()
	}
	if v := attrs["printer-is-accepting-jobs"]; len(v) > 0 {
		info.Accepting = v[0].Int() == 1
	}
	for _, v := range attrs["document-format-supported"] {
		info.Formats = append(info.Formats, v.String())
	}
	names, levels := attrs["marker-names"], attrs["marker-levels"]
	for i := range names {
		if i < len(levels) {
			l := levels[i].Int()
			if l >= 0 {
				info.Markers = append(info.Markers, fmt.Sprintf("%s %d %%", names[i].String(), l))
			}
		}
	}
	if v := attrs["queued-job-count"]; len(v) > 0 {
		info.QueuedJobs = v[0].Int()
	}
	return info, nil
}

// ippStateReasonsDE: verstaendliche Texte fuer haeufige Meldungen.
var ippStateReasonsDE = map[string]string{
	"media-empty": "Papier leer", "media-jam": "Papierstau", "media-needed": "Papier einlegen", "toner-low": "Toner fast leer",
	"toner-empty": "Toner leer", "marker-supply-low": "Verbrauchsmaterial fast leer", "marker-supply-empty": "Verbrauchsmaterial leer",
	"door-open": "Klappe offen", "cover-open": "Abdeckung offen", "paused": "angehalten", "offline": "offline", "input-tray-missing": "Fach fehlt",
	"output-area-full": "Ablage voll", "spool-area-full": "Speicher voll",
}

func ippReasonText(r string) string {
	base := r
	for _, suf := range []string{"-report", "-warning", "-error"} {
		base = strings.TrimSuffix(base, suf)
	}
	if t, ok := ippStateReasonsDE[base]; ok {
		return t
	}
	return r
}

// ippStatusDE: häufige Ablehnungen; der Wortlaut des Druckers (meist englisch) steht nur im Protokoll.
var ippStatusDE = map[uint16]string{
	0x0401: "Der Drucker verlangt eine Anmeldung oder erlaubt dem PDH das Drucken nicht", 0x0402: "Der Drucker verlangt eine Anmeldung oder erlaubt dem PDH das Drucken nicht",
	0x0403: "Der Drucker verlangt eine Anmeldung oder erlaubt dem PDH das Drucken nicht", 0x0406: "Der Drucker kennt den IPP-Pfad nicht (meist /ipp/print)",
	0x0408: "Der Auftrag ist dem Drucker zu groß", 0x040A: "Der Drucker kann kein PDF direkt drucken",
	0x0502: "Der Drucker ist gerade nicht bereit", 0x0506: "Der Drucker nimmt gerade keine Aufträge an", 0x0507: "Der Drucker ist beschäftigt",
}

// ippFault: Status ab 0x0100. Nur „client-error“ (0x04xx) ist eine eindeutige Ablehnung; bei allem anderen kann schon Papier
// gelaufen sein. Ausnahme: „kann ich nicht“ und „nehme keine Aufträge an“ (0x0501, 0x0503, 0x0506).
func ippFault(status uint16, attrs map[string][]ippValue) error {
	why := ""
	if v := attrs["status-message"]; len(v) > 0 {
		why = v[0].String()
	}
	componentLog("druck").Warn().Str("status", fmt.Sprintf("0x%04X", status)).Str("meldung", why).Msg("ipp abgelehnt")
	sent := status>>8 != 0x04 && status != 0x0501 && status != 0x0503 && status != 0x0506
	if m := ippStatusDE[status]; m != "" {
		return printerFault{msg: m, sent: sent}
	}
	return printerFault{"Der Drucker hat den Auftrag abgelehnt (IPP-Status %s)", []any{fmt.Sprintf("0x%04X", status)}, sent}
}

// ippPrintPDF: checkCopies = angenommen, aber der Drucker hat Angaben des Auftrags ignoriert oder ersetzt (Status 1 und 2)
// und es ging um mehrere Exemplare.
func ippPrintPDF(ctx context.Context, t ippTarget, jobName string, pdf []byte, copies int) (checkCopies bool, err error) {
	w := ippHeader(ippOpPrintJob, 2, t.PrinterURI, "pdh")
	w.str(ippTagName, "job-name", jobName)
	w.str(ippTagMimeMediaType, "document-format", "application/pdf")
	if copies > 1 {
		w.WriteByte(ippTagJob)
		w.integer(ippTagInteger, "copies", copies)
	}
	w.WriteByte(ippTagEnd)
	status, attrs, err := ippDo(ctx, t, io.MultiReader(bytes.NewReader(w.Bytes()), bytes.NewReader(pdf)))
	if err != nil {
		return false, err
	}
	if status > 0x00FF {
		return false, ippFault(status, attrs)
	}
	if checkCopies = copies > 1 && (status == 0x0001 || status == 0x0002); checkCopies {
		componentLog("druck").Warn().Str("status", fmt.Sprintf("0x%04X", status)).Int("anzahl", copies).Msg("ipp: angaben des auftrags nicht übernommen")
	}
	return checkCopies, nil
}

const msgPrinterCopies = "Der Drucker hat Angaben des Auftrags nicht übernommen. Bitte am Drucker prüfen, ob die Anzahl stimmt."

// sendToNetworkPrinter: PDF per IPP oder RAW 9100. checkCopies: siehe ippPrintPDF.
func sendToNetworkPrinter(ctx context.Context, config map[string]string, jobName string, pdf []byte, copies int) (checkCopies bool, err error) {
	if config["protocol"] == "raw" {
		port := firstNonEmpty(strings.TrimSpace(config["port"]), "9100")
		for i := 0; i < max(1, copies); i++ {
			if err := rawSend(ctx, strings.TrimSpace(config["host"]), port, pdf); err != nil {
				var f printerFault
				if errors.As(err, &f) && i > 0 { // die ersten Exemplare sind schon beim Drucker
					f.sent = true
					return false, f
				}
				return false, err
			}
		}
		return false, nil
	}
	return ippPrintPDF(ctx, ippTargetFrom(config), jobName, pdf, copies)
}

// ── PDF ──────────────────────────────────────────────────────

func paperSize(config map[string]string) string {
	switch config["paper"] {
	case "A5", "Letter":
		return config["paper"]
	}
	return "A4"
}

func newPDF(orientation, unit, size string, w, h float64) *fpdf.Fpdf {
	var p *fpdf.Fpdf
	if size == "" {
		p = fpdf.NewCustom(&fpdf.InitType{OrientationStr: orientation, UnitStr: unit, Size: fpdf.SizeType{Wd: w, Ht: h}})
	} else {
		p = fpdf.New(orientation, unit, size, "")
	}
	p.SetAutoPageBreak(false, 0)
	p.SetMargins(0, 0, 0)
	return p
}

// pdfText: für die Kernschriften von fpdf, Typografisches durch einfache Zeichen ersetzt.
func pdfText(p *fpdf.Fpdf, s string) string {
	s = strings.NewReplacer("–", "-", "—", "-", "„", "\"", "“", "\"", "”", "\"", "‚", "'", "‘", "'", "’", "'", "…", "...", "›", ">", "×", "x", "•", "-").Replace(s)
	return p.UnicodeTranslatorFromDescriptor("")(s)
}

// labelPDFText: wie pdfText, aber Gedankenstriche bleiben stehen (Etiketten und Aushänge; die Kernschriften haben sie).
func labelPDFText(p *fpdf.Fpdf, s string) string {
	s = strings.NewReplacer("„", "\"", "“", "\"", "”", "\"", "‚", "'", "‘", "'", "’", "'", "…", "...", "›", ">", "×", "x", "•", "-").Replace(s)
	return p.UnicodeTranslatorFromDescriptor("")(s)
}

// labelSplitPDF bricht einen Text nach Breite um. SplitText schlägt Zeichen als Zahl nach: Gedankenstriche gehen dafür als 0x96 und 0x97
// hinein (ihr Platz in der Schrift), alles andere über pdfLatin1.
func labelSplitPDF(p *fpdf.Fpdf, s string, w float64) []string {
	lines := p.SplitText(pdfLatin1(strings.NewReplacer("–", "\u0096", "—", "\u0097").Replace(s)), w)
	for i, ln := range lines {
		lines[i] = strings.NewReplacer("\u0096", "–", "\u0097", "—").Replace(ln)
	}
	return lines
}

// pdfLatin1: wie pdfText, aber als UTF-8 für Aufrufe, die Zeichen als Zahl nachschlagen (SplitText): Typografisches wird
// ersetzt, alles außerhalb von Latin-1 wird zu „?“. pdfText selbst bleibt unverändert, damit bestehende PDF gleich bleiben.
func pdfLatin1(s string) string {
	s = strings.NewReplacer("–", "-", "—", "-", "„", "\"", "“", "\"", "”", "\"", "‚", "'", "‘", "'", "’", "'", "…", "...", "›", ">", "×", "x", "•", "-").Replace(s)
	return strings.Map(func(r rune) rune {
		if r > 255 {
			return '?'
		}
		return r
	}, s)
}

func pdfQR(p *fpdf.Fpdf, text string, x, y, size float64) { pdfQRMargin(p, text, x, y, size, 1) }

// pdfQRQuiet: wie die Browser-Ansicht (qrSVG) auf weißem Grund mit Ruhezone, für einen QR-Code über einem Bild.
func pdfQRQuiet(p *fpdf.Fpdf, text string, x, y, size float64, quiet int) {
	p.SetFillColor(255, 255, 255)
	p.Rect(x, y, size, size, "F")
	pdfQRMargin(p, text, x, y, size, quiet)
}

func pdfQRMargin(p *fpdf.Fpdf, text string, x, y, size float64, margin int) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return
	}
	n := float64(code.Size + 2*margin)
	mod := size / n
	p.SetFillColor(0, 0, 0)
	for yy := 0; yy < code.Size; yy++ {
		for xx := 0; xx < code.Size; xx++ {
			if code.Black(xx, yy) {
				p.Rect(x+float64(xx+margin)*mod, y+float64(yy+margin)*mod, mod, mod, "F")
			}
		}
	}
}

// networkTestPDF: Testseite mit Rahmen, Schrift, Grauverlauf und QR-Code.
func networkTestPDF(printerName, location, url string, config map[string]string) ([]byte, error) {
	p := newPDF("P", "mm", paperSize(config), 0, 0)
	p.AddPage()
	pw, ph := p.GetPageSize()
	p.SetDrawColor(0, 0, 0)
	p.SetLineWidth(0.6)
	p.Rect(10, 10, pw-20, ph-20, "D")
	p.SetFont("Helvetica", "B", 22)
	p.SetXY(20, 22)
	p.CellFormat(pw-40, 10, pdfText(p, "PDH – Testseite"), "", 1, "L", false, 0, "")
	p.SetFont("Helvetica", "", 12)
	lines := []string{
		"Drucker: " + printerName,
		"Standort: " + firstNonEmpty(location, "-"),
		"Gedruckt: " + time.Now().Format("02.01.2006 15:04:05"),
		"Papier: " + paperSize(config),
		"",
		"Wenn diese Seite vollständig und scharf gedruckt ist, funktioniert der Drucker mit dem PDH.",
		"Umlaute: ÄÖÜ äöü ß",
	}
	for _, l := range lines {
		p.SetX(20)
		p.MultiCell(pw-40, 7, pdfText(p, l), "", "L", false)
	}
	y := p.GetY() + 8
	for i := 0; i < 10; i++ { // Graustufen
		g := 255 - i*25
		p.SetFillColor(g, g, g)
		p.Rect(20+float64(i)*15, y, 15, 12, "FD")
	}
	y += 20
	p.SetFont("Helvetica", "", 9)
	p.SetXY(20, y)
	p.CellFormat(pw-40, 5, pdfText(p, "Graustufen von weiß nach schwarz – alle zehn Felder sollten unterscheidbar sein."), "", 1, "L", false, 0, "")
	if url != "" {
		pdfQR(p, url, pw-20-40, ph-20-40, 40)
		p.SetXY(20, ph-30)
		p.CellFormat(pw-80, 5, pdfText(p, url), "", 0, "L", false, 0, "")
	}
	var buf bytes.Buffer
	err := p.Output(&buf)
	return buf.Bytes(), err
}

// labelsPDF: Etiketten wie die Druckansicht – A4-Bogen oder Rolle (eine
// Seite je Etikett).
func labelsPDF(items []labelItem, size labelSize, copies, start int, showCat bool, layouts labelLayouts) ([]byte, error) {
	var flat []*labelItem
	if size.Sheet {
		for i := 0; i < start; i++ {
			flat = append(flat, nil)
		}
	}
	for i := range items {
		for c := 0; c < max(1, copies); c++ {
			flat = append(flat, &items[i])
		}
	}
	var p *fpdf.Fpdf
	if size.Sheet {
		p = newPDF("P", "mm", "A4", 0, 0)
	} else {
		p = newPDF("P", "mm", "", size.W, size.H) // Breite und Höhe sind schon richtig herum; „L“ würde sie vertauschen
	}
	per := 1
	if size.Sheet {
		per = size.Cols * size.Rows
	}
	left := size.MarginLeft
	if size.Sheet && left == 0 {
		left = (210 - float64(size.Cols)*size.W) / 2
	}
	for i, it := range flat {
		if i%per == 0 {
			p.AddPage()
		}
		if it == nil {
			continue
		}
		x, y := 0.0, 0.0
		if size.Sheet {
			k := i % per
			x = left + float64(k%size.Cols)*size.W
			y = size.MarginTop + float64(k/size.Cols)*size.H
		}
		if l := layouts.of(*it); l != nil {
			drawLayoutPDF(p, l, *it, x, y)
		} else {
			drawLabelPDF(p, *it, x, y, size, showCat)
		}
	}
	if len(flat) == 0 {
		return nil, errors.New("keine Etiketten für diese Auswahl")
	}
	var buf bytes.Buffer
	err := p.Output(&buf)
	return buf.Bytes(), err
}

// drawLabelPDF: Etikett ohne eigene Vorlage – die mitgelieferte Gestaltung (label_rows.go).
func drawLabelPDF(p *fpdf.Fpdf, it labelItem, x, y float64, size labelSize, showCat bool) {
	it = builtinItem(it)
	drawLayoutPDF(p, builtinLabelLayout(it, size, showCat), it, x, y)
}

// drawPathPDF setzt den ganzen Lagerpfad: erst kleiner, dann in zwei Zeilen.
// Danach steht p.GetY() unter der letzten Zeile.
func drawPathPDF(p *fpdf.Fpdf, t string, x, y, w float64, maxLines int, maxH float64) {
	avail := w - 2*p.GetCellMargin()
	fits := func(s string) bool { return p.GetStringWidth(labelPDFText(p, s)) <= avail }
	size := 5.5
	p.SetFont("Helvetica", "", size)
	for size > 4 && !fits(t) {
		size -= 0.25
		p.SetFontSize(size)
	}
	lines := []string{t}
	if !fits(t) {
		for size = 4.5; ; size -= 0.25 {
			p.SetFontSize(size)
			lines = pathLines(t, fits)
			if size <= 3 || len(lines) <= 2 && (maxH == 0 || float64(len(lines))*size*0.3528*1.1 <= maxH) {
				break
			}
		}
	}
	lines = capLines(lines, maxLines, fits)
	lh := size * 0.3528 * 1.1 // pt → mm, Zeilenabstand
	for _, ln := range lines {
		p.SetXY(x, y)
		p.CellFormat(w, lh, labelPDFText(p, ln), "", 1, "L", false, 0, "")
		y += lh
	}
	p.SetY(y)
}

// fitPDF kuerzt Text auf die verfuegbare Breite (mit "…" als "...").
func fitPDF(p *fpdf.Fpdf, s string, w float64) string {
	if p.GetStringWidth(s) <= w {
		return s
	}
	r := []rune(s)
	for len(r) > 1 && p.GetStringWidth(string(r)+"...") > w {
		r = r[:len(r)-1]
	}
	return string(r) + "..."
}

func parsePort(s, def string) string {
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && n > 0 && n < 65536 {
		return strconv.Itoa(n)
	}
	return def
}
