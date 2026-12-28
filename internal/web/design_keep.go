package web

// Sperren, Ableitungen und mehrere Seitengestaltungen im Designer (Designer-Umzug Paket 3, 0.82.465).
//
// Was gesperrt ist, entscheidet weiter allein der Speicher (document.Store.SaveDraft → CheckLocked, wie beim bisherigen
// Editor). Diese Datei sorgt nur dafür, dass die Zeichenfläche dabei nichts verfälscht:
//   - designKeep: Unveränderte Objekte bleiben wörtlich (in Ableitungen alle, sonst die gesperrten). Neue Kennungen an
//     gesperrten Objekten hießen für Ableitungen „Basis geändert“, neue Kennungen in einer Ableitung wären Abweichungen.
//   - designKeep: Außerhalb der Firmenvorlage kommt „gesperrt“ nur vom gespeicherten Objekt, nie aus der Anfrage.
//   - mergeFrames: Seitengestaltungen (Master) und ihre Zuordnung je Seite.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

const (
	designMaxMasters = 20
	msgBaseMoved     = "Die Firmenvorlage hat sich geändert. Bitte neu laden."
)

// docDerivableKind: lässt sich von einer Firmenvorlage dieser Art ableiten (nur dann gibt es Sperren)? Wie DocumentDerive.
func docDerivableKind(k document.Kind) bool {
	return !document.IsLetterhead(k) && !document.IsLabel(k) && !document.IsSpecial(k) && k != document.KindSlide &&
		(document.IsFill(k) || document.DesignKind(k) == document.DesignCanvas)
}

// designOpenDef: die Definition, wie die Zeichenfläche sie öffnet. Eine Ableitung wird auf der wirksamen Fassung bearbeitet.
// Fehlen Gestaltung, Seite, Plan- oder Mailangaben, kommen die Vorgaben dazu, mit denen das PDH ohnehin druckt und versendet
// – so öffnet der Designer jede Vorlage. Gespeichert wird davon erst, wenn die Person speichert.
func (h *Handler) designOpenDef(ctx context.Context, doc *document.Document, rev *document.Revision) {
	rev.Stamp = h.draftStamp(ctx, h.db, rev) // vor der wirksamen Fassung lesen (DraftStamp)
	if doc.BaseID != "" && rev.State == document.StateDraft {
		// Inhalt und Revision der Firmenvorlage aus demselben Stand; bei einem Fehler bleibt BaseRev 0 und Speichern wird abgelehnt.
		rev.BaseRev = 0
		if def, n, err := h.docStore().EffectiveDefRev(ctx, h.db, doc, rev); err == nil {
			rev.Def, rev.BaseRev = def, n
		} else {
			componentLog("design").Error().Err(err).Str("dokument", doc.ID).Msg("wirksame fassung der ableitung laden")
		}
	}
	kind := document.Kind(doc.Kind)
	def := rev.Def
	switch {
	case document.IsFill(kind) || document.DesignKind(kind) == document.DesignCanvas:
		if len(def.Masters) == 0 {
			def.Masters = []document.Master{{Key: "standard", Margin: 15, Header: []protocol.Element{}, Footer: []protocol.Element{}}}
		}
		if len(def.Pages) == 0 {
			def.Pages = []document.Page{{Master: def.Masters[0].Key, Body: []protocol.Element{}}}
		}
	case document.DesignKind(kind) == document.DesignPlan && def.Plan == nil:
		p := document.DefaultPlanSpec()
		def.Plan = &p
	case document.DesignKind(kind) == document.DesignMail && def.Mail == nil:
		m := document.DefaultMailSpec(kind)
		def.Mail = &m
	}
	rev.Def = def
}

// mergeFrames setzt die Seiten samt ihrer Gestaltung. Ohne masters in der Anfrage (eine Gestaltung für alle Seiten) wie bisher:
// Kopf, Fuß und Maße gehen an die eine Gestaltung der Fläche.
func mergeFrames(def *document.Definition, old document.Definition, in formSaveIn, bodies [][]protocol.Element,
	conv func([]protocol.Element) []protocol.Element) ([]document.Page, error) {
	pages := make([]document.Page, len(bodies))
	for i, b := range bodies {
		pages[i] = document.Page{Body: nzEls(b)}
		if i < len(old.Pages) {
			pages[i].Master = old.Pages[i].Master
		}
	}
	if in.Masters == nil {
		mi := designMasterIdx(*def)
		if mi < 0 {
			return nil, errors.New("Die Seiten haben verschiedene Gestaltungen. Bitte die Seite neu laden.")
		}
		m := &def.Masters[mi]
		for i := range pages {
			if i >= len(old.Pages) {
				pages[i].Master = m.Key
			}
		}
		m.Header, m.Footer = nzEls(conv(in.Header)), nzEls(conv(in.Footer))
		keepMM(&m.Margin, in.Margin)
		keepMM(&m.HeaderH, in.HeaderH)
		keepMM(&m.FooterH, in.FooterH)
		return pages, nil
	}
	if len(in.Masters) == 0 || len(in.Masters) > designMaxMasters {
		return nil, errors.New("Die Zahl der Seitengestaltungen ist ungültig.")
	}
	byKey := map[string]document.Master{}
	for _, m := range def.Masters {
		byKey[m.Key] = m
	}
	seen := map[string]bool{}
	out := make([]document.Master, 0, len(in.Masters))
	for _, mi := range in.Masters {
		if strings.TrimSpace(mi.Key) == "" || len([]rune(mi.Key)) > 60 || strings.ContainsAny(mi.Key, "\x00\r\n") || seen[mi.Key] {
			return nil, errors.New("Die Seitengestaltung braucht einen eindeutigen Namen.")
		}
		seen[mi.Key] = true
		m := byKey[mi.Key]
		if src, ok := byKey[mi.From]; ok && mi.From != "" {
			// Neue Kopie: Hintergrund und Schrift der Vorlage gehen mit – auch, wenn sie den Namen einer eben entfernten trägt.
			m = src
			byKey[mi.Key] = m // auch eine Kopie dieser Kopie findet sie
		}
		m.Key = mi.Key
		m.Header, m.Footer = nzEls(conv(mi.Header)), nzEls(conv(mi.Footer))
		keepMM(&m.Margin, mi.Margin)
		keepMM(&m.HeaderH, mi.HeaderH)
		keepMM(&m.FooterH, mi.FooterH)
		out = append(out, m)
	}
	def.Masters = out
	for i := range pages {
		if i < len(in.Pages) && in.Pages[i].Master != nil {
			pages[i].Master = *in.Pages[i].Master
		} else if pages[i].Master == "" {
			pages[i].Master = out[0].Key
		}
		if !seen[pages[i].Master] {
			return nil, errors.New("Eine Seite verweist auf eine Seitengestaltung, die es nicht gibt.")
		}
	}
	return pages, nil
}

// keepMM: ein Maß der Gestaltung übernehmen; der gespeicherte Wert bleibt, wenn die Fläche ihn nicht geändert hat.
func keepMM(dst *float64, in *float64) {
	if in != nil && fround(*in, 2) != fround(*dst, 2) {
		*dst = fround(*in, 2)
	}
}

// designComparable: ein Objekt, so weit die Zeichenfläche es zurückgibt (Name, Drehung und „ausgeblendet“ schickt sie nicht).
func designComparable(e protocol.Element) protocol.Element {
	e.Name, e.Rot, e.Hidden = "", 0, false
	return e
}

// keepRules: was designKeep an dieser Vorlage beachtet.
type keepRules struct {
	company  bool            // Firmenvorlage: darf Objekte im Inhalt sperren und freigeben
	derived  bool            // Ableitung: alles Unveränderte bleibt wörtlich
	masters  bool            // Kopf und Fuß sind als Teil gesperrt: ihre Objekte bleiben wörtlich
	unlocked map[string]bool // Kennungen, deren Sperre die Anfrage ausdrücklich aufhebt
}

// designKeep: siehe oben. old ist die geöffnete Fassung, def die aus der Anfrage gebaute.
func designKeep(old document.Definition, def *document.Definition, rules keepRules) {
	orig := formMatch(old, formDefIDs(*def))
	used := map[string]bool{}
	keep := func(list []protocol.Element, body bool) {
		for i, e := range list {
			o, ok := orig[e.ID]
			ok = ok && e.ID != "" && !used[e.ID]
			if ok {
				used[e.ID] = true
			}
			wasLocked := ok && o.Lock
			if rules.company && body { // Sperren setzt nur die Firmenvorlage, und nur im Inhalt; ein fehlendes Feld hebt nichts auf
				e.Lock = e.Lock || wasLocked && !rules.unlocked[e.ID]
			} else {
				e.Lock = wasLocked
			}
			list[i] = e
			if !ok || !(rules.derived || o.Lock || rules.masters && !body) {
				continue
			}
			want := designComparable(formFromKern(formToKern(o, e.ID)))
			a, errA := document.Canonical(document.Definition{Pages: []document.Page{{Body: []protocol.Element{want}}}})
			b, errB := document.Canonical(document.Definition{Pages: []document.Page{{Body: []protocol.Element{designComparable(e)}}}})
			if errA == nil && errB == nil && string(a) == string(b) {
				list[i] = o
			}
		}
	}
	for i := range def.Pages {
		keep(def.Pages[i].Body, true)
	}
	for i := range def.Masters {
		keep(def.Masters[i].Header, false)
		keep(def.Masters[i].Footer, false)
	}
}

// designApplyRules: Sperrliste (nur Firmenvorlage) und die Regeln von designKeep auf die gebaute Definition anwenden.
func designApplyRules(doc *document.Document, old document.Definition, def *document.Definition, in formSaveIn) error {
	derived := doc.BaseID != ""
	company := !derived && doc.Scope == document.ScopeCompany
	if company && docDerivableKind(document.Kind(doc.Kind)) && in.Locks != nil {
		var toks []string
		for _, t := range *in.Locks {
			if !slices.Contains(document.LockTokens, t) {
				return errors.New("Unbekannte Sperre.")
			}
			if !slices.Contains(toks, t) {
				toks = append(toks, t)
			}
		}
		// Reihenfolge wie gespeichert, wenn sich an der Menge nichts ändert
		if a, b := slices.Sorted(slices.Values(toks)), slices.Sorted(slices.Values(def.Locked)); !slices.Equal(a, b) {
			def.Locked = toks
		}
	}
	if derived {
		def.Fill = old.Fill // der Bezug kommt immer von der Firmenvorlage (er steht nicht in den Abweichungen)
	}
	unlocked := map[string]bool{}
	for _, p := range in.Pages {
		for _, id := range p.unlocked {
			unlocked[id] = true
		}
	}
	designKeep(old, def, keepRules{company: company, derived: derived, unlocked: unlocked,
		masters: slices.Contains(old.Locked, document.LockMasters) || slices.Contains(def.Locked, document.LockMasters)})
	return designSetFormat(document.Kind(doc.Kind), derived, def, in.Format)
}

// msgFormatLocked: das Umstellen lässt gesperrte Objekte, wie sie sind; passen sie nicht, bleibt das Format.
const msgFormatLocked = "Von der Firmenvorlage gesperrte Objekte passen nicht auf dieses Format. Das Format bleibt."

// msgFormatOutside: im neuen Format läge etwas rechts neben der Seite.
const msgFormatOutside = "Im neuen Format liegen Objekte außerhalb der Seite. Rücke sie auf die Seite und speichere noch einmal."

// designSetFormat: das gewählte Seitenformat übernehmen. Lage und Breite hat die Zeichenfläche schon umgerechnet
// (pdh-designer-form.js, reformatState). Ob das Format gesperrt ist, prüft wie bei allem anderen der Speicher (CheckLocked).
func designSetFormat(kind document.Kind, derived bool, def *document.Definition, key string) error {
	if key == "" || key == document.FormatKey(def.Format) {
		return nil
	}
	f, ok := document.FormatByKey(kind, key)
	if !ok {
		return errors.New("Die Eingabe ist ungültig.")
	}
	def.Format = f
	if derived && document.LockedOverflow(*def, slices.Contains(def.Locked, document.LockMasters)) {
		return errors.New(msgFormatLocked)
	}
	if document.OutsidePage(*def) { // eine Anfrage, die nur das Format nennt und ihre Objekte nicht umgerechnet hat
		return errors.New(msgFormatOutside)
	}
	return nil
}

// formatLabels: Beschriftung der Formate (Schlüssel wie document.FormatKey).
var formatLabels = map[string]string{"a4p": "A4 hoch", "a4l": "A4 quer", "a3l": "A3 quer"}

// formatBoot: die Auswahl „Format“ der Zeichenfläche.
func formatBoot(lang string, boot map[string]any, kind document.Kind, def document.Definition) {
	info, _ := document.Info(kind)
	var list []map[string]any
	for _, f := range info.Formats {
		k := document.FormatKey(f)
		list = append(list, map[string]any{"key": k, "label": tr(lang, formatLabels[k]), "w": f.W, "h": f.H, "orientation": f.Orientation})
	}
	boot["formatKey"], boot["formats"] = document.FormatKey(def.Format), list
}

// designFrameBoot: Angaben der Zeichenfläche zu Seitengestaltungen und Sperren. baseRev: die Revision der Firmenvorlage, aus der def
// zusammengesetzt ist (designOpenDef).
func (h *Handler) designFrameBoot(r *http.Request, boot map[string]any, doc *document.Document, def document.Definition, baseRev int) {
	kind := document.Kind(doc.Kind)
	lang := h.requestLang(r)
	_, masters := formKern(def)
	pageMaster := make([]string, len(def.Pages))
	for i, pg := range def.Pages {
		pageMaster[i] = def.Masters[max(docMasterIndex(&def, pg.Master), 0)].Key
	}
	var list []map[string]any
	for i, m := range def.Masters {
		list = append(list, map[string]any{"key": m.Key, "margin": m.Margin, "headerH": m.HeaderH, "footerH": m.FooterH, "header": masters[i].header, "footer": masters[i].footer})
	}
	boot["masters"], boot["pageMaster"] = list, pageMaster
	formatBoot(lang, boot, kind, def)
	if !document.IsLetterhead(kind) {
		fk := document.FirmenkopfMaster()
		conv := func(els []protocol.Element) []protocol.Element {
			out := make([]protocol.Element, 0, len(els))
			for _, e := range els {
				out = append(out, formToKern(e, ""))
			}
			return out
		}
		boot["firmenkopf"] = map[string]any{"key": fk.Key, "margin": fk.Margin, "headerH": fk.HeaderH, "footerH": fk.FooterH, "header": conv(fk.Header), "footer": conv(fk.Footer)}
	}
	if doc.BaseID == "" {
		if doc.Scope == document.ScopeCompany && docDerivableKind(kind) {
			var toks []map[string]any
			for _, t := range document.LockTokens {
				toks = append(toks, map[string]any{"key": t, "label": tr(lang, document.TokenLabel(t)), "on": slices.Contains(def.Locked, t)})
			}
			boot["lockTokens"], boot["lockObjects"] = toks, true
		}
		return
	}
	lk, err := h.docEditLockState(r, doc)
	if err != nil {
		// Ohne Sperrangaben alles fest: lieber nichts ändern lassen; speichern prüft der Speicher ohnehin.
		componentLog("design").Error().Err(err).Str("dokument", doc.ID).Msg("sperren der ableitung laden")
		lk = docEditLocks{Masters: true, Header: true, Pages: true, Format: true}
	}
	fixed := []string{}
	pages, _, _ := formBody(def)
	if !lk.ObjectsOK {
		for i, pg := range def.Pages {
			for j, e := range pg.Body {
				if e.Lock {
					fixed = append(fixed, pages[i][j].ID)
				}
			}
		}
	}
	if lk.Masters {
		for _, m := range masters {
			for _, e := range append(append([]protocol.Element(nil), m.header...), m.footer...) {
				fixed = append(fixed, e.ID)
			}
		}
	}
	var labels []string
	if li, err := h.docStore().LockInfo(r.Context(), h.db, doc.ID); err == nil && li != nil {
		for _, t := range li.Locked {
			labels = append(labels, tr(lang, document.TokenLabel(t)))
		}
	}
	review := ""
	if doc.BaseReview {
		review = doc.BaseReviewNote
	}
	boot["baseRev"] = baseRev
	boot["derived"] = map[string]any{"base": doc.BaseNumber, "masters": lk.Masters, "header": lk.Header, "pages": lk.Pages, "format": lk.Format,
		"fixed": fixed, "locked": labels, "review": review, "detail": "/documents/" + doc.ID}
}

// designBaseMoved: hat die Firmenvorlage inzwischen eine andere Fassung als baseRev?
func (h *Handler) designBaseMoved(ctx context.Context, q document.Q, doc *document.Document, baseRev int) bool {
	if doc.BaseID == "" {
		return false
	}
	cur, err := h.docStore().CurrentBaseRev(ctx, q, doc.ID)
	return err != nil || cur != baseRev
}
