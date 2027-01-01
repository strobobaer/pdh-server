package document

// Vererbung (Dokumenten-Designer D3, Entwurf Abschnitt 8): Eine Firmenvorlage kann Teile sperren,
// eine Ableitung (Abteilung oder Person) speichert nur ihre Abweichungen (Overlay) und verweist auf die
// Basis. Gesperrte Teile kommen beim Erzeugen immer aus der aktuellen Basis, freie aus dem Overlay.
//
// Sperrbare Teile: das Seitenformat, die Ausgabearten, der Dokumentenkopf, die Master (Kopf, Fuß, Ränder),
// der Seitenaufbau (Zahl der Seiten und ihr Master) und einzelne Objekte (Element.Lock). Eine
// befristete Ausnahme hebt Sperren einer Ableitung auf; der Pflichtteil des Dokumentenkopfs bleibt immer.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"

	"pdh/internal/modules/protocol"
)

// Teile, die eine Firmenvorlage sperren kann (Definition.Locked) und eine Ausnahme aufheben kann.
const (
	LockFormat  = "format"
	LockOutputs = "outputs"
	LockHeader  = "doc_header"
	LockMasters = "masters"
	LockPages   = "pages"
)

// ExceptionObjects hebt die Sperre einzelner Objekte auf, ExceptionStandalone erlaubt ein eigenständiges
// Dokument trotz verbindlicher Firmenvorlage. Beide gibt es nur als Ausnahme.
const (
	ExceptionObjects    = "objects"
	ExceptionStandalone = "standalone"
)

// LockTokens: die sperrbaren Teile in fester Reihenfolge.
var LockTokens = []string{LockFormat, LockOutputs, LockHeader, LockMasters, LockPages}

// ExceptionTokens: was eine Ausnahme aufheben darf.
var ExceptionTokens = []string{LockFormat, LockOutputs, LockHeader, LockMasters, LockPages, ExceptionObjects, ExceptionStandalone}

// MandatoryHeaderFields bleiben im Dokumentenkopf immer stehen (Entwurf 8.4: nicht ausnehmbar).
var MandatoryHeaderFields = []string{"doc_number", "doc_rev", "doc_state", "doc_released"}

// TokenLabel: Beschriftung eines Teils für Menschen.
func TokenLabel(t string) string {
	switch t {
	case LockFormat:
		return "Seitenformat"
	case LockOutputs:
		return "Ausgabearten"
	case LockHeader:
		return "Dokumentenkopf"
	case LockMasters:
		return "Master (Kopf, Fuß, Ränder)"
	case LockPages:
		return "Seitenaufbau"
	case ExceptionObjects:
		return "Gesperrte Objekte"
	case ExceptionStandalone:
		return "Eigenständiges Dokument"
	}
	return t
}

// Open: die Teile, die für eine Ableitung gerade nicht gesperrt sind (befristete Ausnahmen,
// „Abteilung darf abweichen“ an der Basis).
type Open map[string]bool

// OpenAll: alle Teile frei („Abteilung darf abweichen“).
func OpenAll() Open {
	o := Open{}
	for _, t := range ExceptionTokens {
		o[t] = true
	}
	return o
}

// Overlay: die Abweichungen einer Ableitung von ihrer Basis. Nur was abweicht, steht darin; Pages
// enthält je Seite den Master und nur die freien Objekte (die gesperrten kommen aus der Basis).
type Overlay struct {
	Format  *Format       `json:"format,omitempty"`
	Outputs *[]string     `json:"outputs,omitempty"`
	Header  *HeaderSpec   `json:"doc_header,omitempty"`
	Masters []Master      `json:"masters,omitempty"`
	// Wahl Firmenkopf/eigener/ohne; nil = wie die Basis ("" heißt Firmenkopf). Gesperrt zusammen mit den Mastern.
	HeadMode *string       `json:"head_mode,omitempty"`
	FootMode *string       `json:"foot_mode,omitempty"`
	Pages    []OverlayPage `json:"pages,omitempty"`
	// „Alle Seiten drucken“; nil = wie die Basis. Gesperrt zusammen mit dem Seitenaufbau.
	AllPages *bool `json:"all_pages,omitempty"`
	// „Abschnitte drucken“; wie AllPages.
	Sessions *bool `json:"sessions,omitempty"`
	// Format der Basis, auf dem die eigenen Objekte entstanden sind. Fehlt es, war es A4 hoch: bis 0.82.466 das einzige Format
	// aller ableitbaren Arten, und so bleiben Abweichungen auf A4 hoch gespeichert wie bisher. Mit eigenem Format gilt dieses.
	BaseFormat *Format `json:"base_format,omitempty"`
}

// madeFor: die Seitenbreite, für die Lage und Breite der eigenen Objekte gelten.
func (o Overlay) madeFor() float64 {
	switch {
	case o.Format != nil:
		return Definition{Format: *o.Format}.width()
	case o.BaseFormat != nil:
		return Definition{Format: *o.BaseFormat}.width()
	}
	return A4Portrait.W
}

// formatDrift: Stehen in der Ableitung eigene Objekte, die für eine andere Seitenbreite entstanden sind als die, die jetzt gilt?
// Die Firmenvorlage hat dann ihr Format umgestellt (oder gesperrt). masters: Kopf und Fuß der Ableitung gelten.
func formatDrift(o Overlay, now Format, masters bool) bool {
	if o.madeFor() == (Definition{Format: now}).width() {
		return false
	}
	for _, p := range o.Pages {
		if len(p.Body) > 0 {
			return true
		}
	}
	for _, m := range o.Masters {
		if masters && len(m.Header)+len(m.Footer) > 0 {
			return true
		}
	}
	return false
}

// OverlayPage: eine Seite des Overlays.
type OverlayPage struct {
	Master string             `json:"master"`
	Body   []protocol.Element `json:"body"`
	// Locked: die gesperrten Objekte der Basisseite zum Zeitpunkt des Speicherns. Ändert die Basis ihre Sperren,
	// erkennt Compatible den Unterschied („bitte prüfen“).
	Locked []protocol.Element `json:"locked"`
	// When: eigene Seitenbedingung; fehlt = die der Firmenvorlage.
	When *string `json:"when,omitempty"`
}

// Empty: weicht nichts ab.
func (o Overlay) Empty() bool {
	return o.Format == nil && o.Outputs == nil && o.Header == nil && len(o.Masters) == 0 && o.HeadMode == nil && o.FootMode == nil && len(o.Pages) == 0 && o.AllPages == nil && o.Sessions == nil
}

// sameElem: gleiches Objekt, ohne das Merkmal „gesperrt“ und ohne die Kennung zu vergleichen (der Designer vergibt sie beim
// Speichern an freie Objekte; gedruckt ändert sie nichts).
func sameElem(a, b protocol.Element) bool {
	a.Lock, b.Lock = false, false
	a.ID, b.ID = "", ""
	return sameJSON(a, b)
}

// takeElem entfernt aus list das erste Objekt, das want (ohne Sperrmerkmal) gleicht.
func takeElem(list []protocol.Element, want protocol.Element) ([]protocol.Element, bool) {
	for i, e := range list {
		if sameElem(e, want) {
			return append(list[:i:i], list[i+1:]...), true
		}
	}
	return list, false
}

// mergeBody: die Objekte einer Seite aus Basisseite bp und Overlay-Seite op. Die Objekte der Basis sind die Untergrenze:
// gesperrte stehen immer an ihrer Stelle (bei der Ausnahme „Objekte“ darf die Überlagerung sie ändern, nicht entfernen),
// ein früher freies Objekt, das die Basis inzwischen sperrt, steht nie doppelt, ein von der Basis entsperrtes bleibt erhalten.
func mergeBody(bp Page, op OverlayPage, objectsOpen bool) []protocol.Element {
	var body []protocol.Element
	if objectsOpen {
		body = append(body, op.Body...)
		have := 0
		for _, e := range body {
			if e.Lock {
				have++
			}
		}
		k := 0
		for idx, e := range bp.Body {
			if !e.Lock {
				continue
			}
			if k >= have {
				body = slices.Insert(body, min(idx, len(body)), e)
			}
			k++
		}
		return body
	}
	lockedNow := lockedObjects(bp)
	pending := append([]protocol.Element(nil), lockedNow...)
	for _, e := range op.Body {
		if e.Lock {
			continue
		}
		var dup bool
		if pending, dup = takeElem(pending, e); dup {
			continue // die Basis sperrt dieses Objekt inzwischen: es gilt die Fassung der Basis
		}
		body = append(body, e)
	}
	// Von der Basis inzwischen entsperrte Objekte bleiben stehen (die Basis ist die Untergrenze).
	remaining := append([]protocol.Element(nil), lockedNow...)
	for _, s := range op.Locked {
		var still bool
		if remaining, still = takeElem(remaining, s); still {
			continue
		}
		for idx, e := range bp.Body {
			if !e.Lock && sameElem(e, s) {
				if _, has := takeElem(append([]protocol.Element(nil), body...), e); !has {
					body = slices.Insert(body, min(idx, len(body)), e)
				}
				break
			}
		}
	}
	for idx, e := range bp.Body {
		if e.Lock {
			body = slices.Insert(body, min(idx, len(body)), e)
		}
	}
	return body
}

// lockDrift meldet, wenn die Basis ihre gesperrten Objekte seit dem Speichern des Overlays geändert hat.
func lockDrift(base Definition, ov Overlay) []Problem {
	var out []Problem
	for i, op := range ov.Pages {
		if i >= len(base.Pages) {
			break
		}
		if !sameJSON(nz(op.Locked), nz(lockedObjects(base.Pages[i]))) {
			out = append(out, Problem{fmt.Sprintf("pages[%d].body", i), "Die Firmenvorlage hat die gesperrten Objekte dieser Seite geändert – bitte prüfen."})
		}
	}
	return out
}

// DecodeOverlay liest ein gespeichertes Overlay (leer oder NULL = keine Abweichung).
func DecodeOverlay(raw []byte) (Overlay, error) {
	var o Overlay
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return o, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&o); err != nil {
		return Overlay{}, fmt.Errorf("overlay lesen: %w", err)
	}
	return o, nil
}

// LockedError: eine Änderung berührt gesperrte Teile. Sie wird nie gespeichert.
type LockedError struct{ Problems []Problem }

func (e LockedError) Error() string {
	if len(e.Problems) == 0 {
		return "gesperrte Teile geändert"
	}
	return "gesperrte Teile geändert: " + e.Problems[0].Error()
}

// IsLocked: gilt der Teil für diese Basis und diese Ausnahmen als gesperrt?
func IsLocked(base Definition, token string, open Open) bool {
	return slices.Contains(base.Locked, token) && !open[token]
}

func normMasters(ms []Master) []Master {
	out := make([]Master, len(ms))
	for i, m := range ms {
		m.Header, m.Footer = nz(m.Header), nz(m.Footer)
		out[i] = m
	}
	return out
}

func normPages(ps []Page) []Page {
	out := make([]Page, len(ps))
	for i, p := range ps {
		p.Body = nz(p.Body)
		out[i] = p
	}
	return out
}

func jsonOf(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "?" + err.Error()
	}
	return string(b)
}

func sameJSON(a, b any) bool { return jsonOf(a) == jsonOf(b) }

func sameOutputs(a, b []string) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return slices.Equal(a, b)
}

func clone(d Definition) Definition {
	b, _ := json.Marshal(d)
	var out Definition
	_ = json.Unmarshal(b, &out)
	return out
}

// lockedObjects: die gesperrten Objekte einer Seite (in der Reihenfolge der Basis).
func lockedObjects(p Page) []protocol.Element {
	var out []protocol.Element
	for _, e := range p.Body {
		if e.Lock {
			out = append(out, e)
		}
	}
	return out
}

// takeLocked entfernt aus body je gesperrtem Basisobjekt ein gleiches Objekt; den Rest und den Anteil,
// der gefehlt hat, liefert es zurück.
func takeLocked(body, locked []protocol.Element) (rest, missing []protocol.Element) {
	rest = append([]protocol.Element(nil), body...)
	for _, want := range locked {
		found := -1
		for i, e := range rest {
			if sameJSON(e, want) {
				found = i
				break
			}
		}
		if found < 0 {
			missing = append(missing, want)
			continue
		}
		rest = append(rest[:found], rest[found+1:]...)
	}
	return rest, missing
}

func hasMandatory(h HeaderSpec) bool {
	if len(h.Fields) == 0 {
		return true
	}
	for _, f := range MandatoryHeaderFields {
		if !slices.Contains(h.Fields, f) {
			return false
		}
	}
	return true
}

// enforceMandatory: der Pflichtteil des Dokumentenkopfs der Basis bleibt, auch bei einer Ausnahme.
func enforceMandatory(base Definition, out *Definition) {
	if base.Header.Style == HeaderOff {
		return
	}
	if out.Header.Style == HeaderOff || out.Header.Style == "" {
		out.Header = base.Header
	}
	if !hasMandatory(out.Header) {
		fields := append([]string(nil), out.Header.Fields...)
		for _, f := range MandatoryHeaderFields {
			if !slices.Contains(fields, f) {
				fields = append(fields, f)
			}
		}
		out.Header.Fields = fields
	}
}

// CheckLocked prüft eine gespeicherte oder eingereichte Definition einer Ableitung gegen die Sperrliste der
// Basis. Leer = in Ordnung. Das gilt auch für die Schnittstelle: Es gibt keinen Weg an der Prüfung vorbei,
// weil SaveDraft sie aufruft.
func CheckLocked(base, def Definition, open Open) []Problem {
	var out []Problem
	add := func(path, format string, a ...any) { out = append(out, Problem{path, fmt.Sprintf(format, a...)}) }
	if IsLocked(base, LockFormat, open) && !sameJSON(base.Format, def.Format) {
		add("format", "Das Seitenformat ist von der Firmenvorlage gesperrt.")
	}
	if IsLocked(base, LockOutputs, open) && !sameOutputs(base.Outputs, def.Outputs) {
		add("outputs", "Die Ausgabearten sind von der Firmenvorlage gesperrt.")
	}
	if IsLocked(base, LockHeader, open) && !sameJSON(base.Header, def.Header) {
		add("doc_header", "Der Dokumentenkopf ist von der Firmenvorlage gesperrt.")
	}
	if IsLocked(base, LockMasters, open) && !sameJSON(normMasters(base.Masters), normMasters(def.Masters)) {
		add("masters", "Kopf, Fuß und Ränder (Master) sind von der Firmenvorlage gesperrt.")
	}
	if IsLocked(base, LockMasters, open) && (base.HeadMode != def.HeadMode || base.FootMode != def.FootMode) {
		add("head_mode", "Die Wahl für Kopf und Fuß ist mit den Mastern von der Firmenvorlage gesperrt.")
	}
	if IsLocked(base, LockPages, open) {
		ok := len(base.Pages) == len(def.Pages)
		for i := 0; ok && i < len(base.Pages); i++ {
			ok = base.Pages[i].Master == def.Pages[i].Master && base.Pages[i].When == def.Pages[i].When
		}
		if !ok {
			add("pages", "Der Seitenaufbau (Zahl der Seiten und ihr Master) ist von der Firmenvorlage gesperrt.")
		}
		if base.AllPages != def.AllPages {
			add("all_pages", "Welche Seiten gedruckt werden, ist mit dem Seitenaufbau von der Firmenvorlage gesperrt.")
		}
		if base.Sessions != def.Sessions {
			add("sessions", "Ob die Abschnitte gedruckt werden, ist mit dem Seitenaufbau von der Firmenvorlage gesperrt.")
		}
	}
	if base.Header.Style != HeaderOff {
		if def.Header.Style == HeaderOff || def.Header.Style == "" || !hasMandatory(def.Header) {
			add("doc_header", "Der Dokumentenkopf mit Nummer, Revision, Stand und Freigeber bleibt immer stehen.")
		}
	}
	if open[ExceptionObjects] {
		// Mit der Ausnahme dürfen gesperrte Objekte geändert, aber nicht entfernt werden.
		for i, bp := range base.Pages {
			want := len(lockedObjects(bp))
			have := 0
			if i < len(def.Pages) {
				have = len(lockedObjects(def.Pages[i]))
			}
			if have < want {
				add(fmt.Sprintf("pages[%d].body", i), "Ein von der Firmenvorlage gesperrtes Objekt fehlt.")
			}
		}
	}
	if !open[ExceptionObjects] {
		for i, bp := range base.Pages {
			locked := lockedObjects(bp)
			var body []protocol.Element
			if i < len(def.Pages) {
				body = def.Pages[i].Body
			}
			rest, missing := takeLocked(body, locked)
			for range missing {
				add(fmt.Sprintf("pages[%d].body", i), "Ein von der Firmenvorlage gesperrtes Objekt fehlt oder wurde geändert.")
			}
			for _, e := range rest {
				if e.Lock {
					add(fmt.Sprintf("pages[%d].body", i), "Eigene Objekte können nicht gesperrt werden.")
					break
				}
			}
		}
		for i := len(base.Pages); i < len(def.Pages); i++ {
			for _, e := range def.Pages[i].Body {
				if e.Lock {
					add(fmt.Sprintf("pages[%d].body", i), "Eigene Objekte können nicht gesperrt werden.")
					break
				}
			}
		}
	}
	return out
}

// Diff bildet das Overlay: nur das, was von der Basis abweicht. Setzt voraus, dass CheckLocked leer war.
func Diff(base, def Definition, open Open) Overlay {
	var ov Overlay
	if !sameJSON(base.Format, def.Format) {
		f := def.Format
		ov.Format = &f
	}
	if !sameOutputs(base.Outputs, def.Outputs) {
		o := append([]string{}, def.Outputs...)
		ov.Outputs = &o
	}
	if !sameJSON(base.Header, def.Header) {
		h := def.Header
		ov.Header = &h
	}
	if !sameJSON(normMasters(base.Masters), normMasters(def.Masters)) {
		ov.Masters = normMasters(def.Masters)
	}
	if base.HeadMode != def.HeadMode {
		m := def.HeadMode
		ov.HeadMode = &m
	}
	if base.FootMode != def.FootMode {
		m := def.FootMode
		ov.FootMode = &m
	}
	if base.AllPages != def.AllPages {
		a := def.AllPages
		ov.AllPages = &a
	}
	if base.Sessions != def.Sessions {
		s := def.Sessions
		ov.Sessions = &s
	}
	if !sameJSON(normPages(base.Pages), normPages(def.Pages)) {
		for i, p := range def.Pages {
			body := nz(p.Body)
			if !open[ExceptionObjects] && i < len(base.Pages) {
				body, _ = takeLocked(body, lockedObjects(base.Pages[i]))
				body = nz(body)
			}
			var snap []protocol.Element
			if i < len(base.Pages) {
				snap = lockedObjects(base.Pages[i])
			}
			op := OverlayPage{Master: p.Master, Body: body, Locked: nz(snap)}
			baseWhen := ""
			if i < len(base.Pages) {
				baseWhen = base.Pages[i].When
			}
			if p.When != baseWhen {
				op.When = &p.When
			}
			ov.Pages = append(ov.Pages, op)
		}
	}
	if ov.Format == nil && base.width() != A4Portrait.W && (len(ov.Pages) > 0 || len(ov.Masters) > 0) {
		f := base.Format
		ov.BaseFormat = &f
	}
	return ov
}

// Resolve: die wirksame Definition einer Ableitung aus der aktuellen Basis und ihrem Overlay. Gesperrte Teile
// kommen aus der Basis, freie aus dem Overlay. Hat die Basis inzwischen ein anderes Format, werden die eigenen Objekte
// umgerechnet, damit der Entwurf brauchbar aufgeht; gedruckt wird so nichts, bis jemand geprüft hat (Compatible).
func Resolve(base Definition, ov Overlay, open Open) Definition {
	out := clone(base)
	out.Masters, out.Pages = normMasters(out.Masters), normPages(out.Pages)
	if ov.Format != nil && !IsLocked(base, LockFormat, open) {
		out.Format = *ov.Format
	}
	if ov.Outputs != nil && !IsLocked(base, LockOutputs, open) {
		out.Outputs = append([]string(nil), *ov.Outputs...)
	}
	if ov.Header != nil && !IsLocked(base, LockHeader, open) {
		out.Header = *ov.Header
	}
	mastersFree := !IsLocked(base, LockMasters, open)
	drift := formatDrift(ov, out.Format, mastersFree)
	from, to := ov.madeFor(), out.width()
	if ov.Masters != nil && mastersFree {
		out.Masters = normMasters(ov.Masters)
		for i, m := range out.Masters {
			if drift {
				out.Masters[i].Header = reformatList(m.Header, from-2*m.Margin, to-2*m.Margin)
				out.Masters[i].Footer = reformatList(m.Footer, from-2*m.Margin, to-2*m.Margin)
			}
		}
	}
	if ov.HeadMode != nil && !IsLocked(base, LockMasters, open) {
		out.HeadMode = *ov.HeadMode
	}
	if ov.FootMode != nil && !IsLocked(base, LockMasters, open) {
		out.FootMode = *ov.FootMode
	}
	if ov.AllPages != nil && !IsLocked(base, LockPages, open) {
		out.AllPages = *ov.AllPages
	}
	if ov.Sessions != nil && !IsLocked(base, LockPages, open) {
		out.Sessions = *ov.Sessions
	}
	if ov.Pages != nil {
		pagesLocked := IsLocked(base, LockPages, open)
		var pages []Page
		for i, op := range ov.Pages {
			var bp *Page
			if i < len(base.Pages) {
				bp = &base.Pages[i]
			}
			if pagesLocked && bp == nil {
				continue
			}
			pg := Page{Master: op.Master}
			if bp != nil {
				pg.When = bp.When
			}
			if op.When != nil && !pagesLocked {
				pg.When = *op.When
			}
			if pagesLocked {
				pg.Master = bp.Master
			}
			if drift {
				m := 0.0
				for _, x := range out.Masters {
					if x.Key == pg.Master {
						m = x.Margin
					}
				}
				op.Body = reformatList(op.Body, from-2*m, to-2*m)
				op.Locked = reformatList(op.Locked, from-2*m, to-2*m) // zum Wiedererkennen inzwischen entsperrter Objekte
			}
			var body []protocol.Element
			if bp != nil {
				body = mergeBody(*bp, op, open[ExceptionObjects])
			} else {
				body = append(body, op.Body...)
			}
			pg.Body = nz(body)
			pages = append(pages, pg)
		}
		if pagesLocked {
			for i := len(pages); i < len(base.Pages); i++ {
				pages = append(pages, out.Pages[i])
			}
		}
		out.Pages = pages
	}
	out.Locked = append([]string(nil), base.Locked...)
	enforceMandatory(base, &out)
	return out
}

// Compatible prüft, ob ein Overlay auf der (neuen) Basis noch eine gültige Definition ergibt.
func Compatible(k Kind, base Definition, ov Overlay, open Open) []Problem {
	eff := Resolve(base, ov, open)
	var out []Problem
	if formatDrift(ov, eff.Format, !IsLocked(base, LockMasters, open)) {
		out = append(out, Problem{"format", "Die Firmenvorlage hat ein anderes Seitenformat – bitte die eigenen Objekte dieser Ableitung in einer neuen Revision prüfen."})
	}
	out = append(out, Validate(k, eff)...)
	// Neue gesperrte Objekte oder Seiten der Basis müssen in der wirksamen Fassung ankommen.
	out = append(out, CheckLocked(base, eff, open)...)
	return append(out, lockDrift(base, ov)...)
}

// RevFingerprint ist der Fingerabdruck, den eine Revision mit dieser wirksamen Definition trüge.
func RevFingerprint(def Definition, ov Overlay) (string, error) { return revFingerprint(def, ov) }

// revFingerprint: der Fingerabdruck einer Revision. Bei einer Ableitung zählt neben der wirksamen Definition auch ihr
// Overlay, damit sich beides nach dem Einreichen nicht mehr unbemerkt ändert.
func revFingerprint(def Definition, ov Overlay) (string, error) {
	fp, err := Fingerprint(def)
	if err != nil || ov.Empty() {
		return fp, err
	}
	sum := sha256.Sum256([]byte(fp + "|" + jsonOf(ov)))
	return hex.EncodeToString(sum[:]), nil
}
