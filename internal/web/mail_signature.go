package web

// E-Mail-Signatur im Designer (Profil „Mail-Signatur“, Entwurf Folien-Designer 5c b): Das Dokument „Mail: Absender und Fußzeile“
// trägt auf Wunsch eine eigene Signatur aus Bausteinen (document.SignatureSpec). Ohne sie gilt die automatische Fußzeile
// (companyFooterHTML) unverändert. Das Logo geht eingebettet mit (Content-ID), nie als Adresse im Netz.
//
// Die Microsoft-365-Signaturen (mail_signatures, m365_signatures.go) bleiben eigenständig: Der Editor dort kann die freigegebene Signatur
// als Ausgangspunkt einsetzen. Gespeichert und ausgerollt wird weiter nur von Hand.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/imaging"
	"pdh/internal/modules/document"
)

// mailImage: ein eingebettetes Bild einer Mail; im Text steht es als cid:<CID>.
type mailImage struct {
	CID, Name, Mime string
	Data            []byte
}

// sigLogoCID: Kennung des Logos in der Mail.
const sigLogoCID = "pdh-logo@pdh"

// sigLogoEdge: lange Seite des Logos in Pixeln (doppelte Höchstbreite, damit es auf feinen Bildschirmen scharf bleibt).
const sigLogoEdge = 2 * document.MaxSigLogo

// mailRelated: Text und eingebettete Bilder als multipart/related (Kopfzeile Content-Type und Inhalt).
func mailRelated(html string, imgs []mailImage) (contentType string, data []byte, err error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part := func(header textproto.MIMEHeader, raw []byte) error {
		header.Set("Content-Transfer-Encoding", "base64")
		w, err := mw.CreatePart(header)
		if err != nil {
			return err
		}
		enc := base64.StdEncoding.EncodeToString(raw)
		for len(enc) > 76 {
			if _, err := io.WriteString(w, enc[:76]+"\r\n"); err != nil {
				return err
			}
			enc = enc[76:]
		}
		_, err = io.WriteString(w, enc+"\r\n")
		return err
	}
	if err := part(textproto.MIMEHeader{"Content-Type": {"text/html; charset=utf-8"}}, []byte(html)); err != nil {
		return "", nil, err
	}
	for _, img := range imgs {
		if err := part(textproto.MIMEHeader{
			"Content-Type":        {mime.FormatMediaType(img.Mime, map[string]string{"name": img.Name})},
			"Content-Id":          {"<" + img.CID + ">"},
			"Content-Disposition": {mime.FormatMediaType("inline", map[string]string{"filename": img.Name})},
		}, img.Data); err != nil {
			return "", nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("multipart/related; type=\"text/html\"; boundary=%q", mw.Boundary()), buf.Bytes(), nil
}

// sigLogoCache: das verkleinerte Logo zur Datei (Pfad, Zeit und Größe); jede Mail bräuchte es sonst neu.
var sigLogoCache struct {
	sync.Mutex
	path string
	mod  time.Time
	size int64
	data []byte
}

// signatureLogo: das Firmenlogo der Ausdrucke als kleines PNG; nil ohne Logo oder wenn es sich nicht lesen lässt.
func (h *Handler) signatureLogo() []byte {
	path := h.exportLogoFile()
	if path == "" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	c := &sigLogoCache
	c.Lock()
	defer c.Unlock()
	if c.path == path && c.mod.Equal(info.ModTime()) && c.size == info.Size() {
		return c.data
	}
	raw, err := os.ReadFile(path)
	if err == nil {
		raw, _, _, err = imaging.Thumb(raw, sigLogoEdge)
	}
	if err != nil {
		componentLog("mail").Warn().Err(err).Msg("logo der signatur nicht lesbar – mail ohne logo")
		raw = nil
	}
	c.path, c.mod, c.size, c.data = path, info.ModTime(), info.Size(), raw
	return raw
}

// signatureData: Werte der Bausteine aus Firmenstammdaten und Ansprechpartner.
func signatureData(p companyProfile, c *contactPerson, logoSrc string) document.SignatureData {
	d := document.SignatureData{Company: p.Name, Addition: p.NameAddition, Address: companyAddressLine(p), Phone: p.Phone, Mail: p.Email,
		Website: p.Website, Legal: companyLegalLine(p), LogoSrc: logoSrc}
	if c != nil {
		d.Person = &document.SignaturePerson{Name: c.Name, Title: c.Title, Phone: c.Phone, Mobile: c.Mobile, Email: c.Email}
	}
	return d
}

// mailFooterOf: die Fußzeile nach dem Dokument „Absender und Fußzeile“ samt eingebetteter Bilder. Ob sie überhaupt angehängt wird,
// entscheidet der Aufrufer (general.Footer).
func (h *Handler) mailFooterOf(ctx context.Context, general document.MailSpec, actorID string) (template.HTML, []mailImage) {
	company, person := h.company(ctx), h.contactPersonFor(ctx, actorID)
	if general.Signature == nil {
		return companyFooterHTML(company, person), nil
	}
	src := ""
	var imgs []mailImage
	if general.Signature.Has(document.SigLogo) {
		if logo := h.signatureLogo(); logo != nil {
			src = "cid:" + sigLogoCID
			imgs = []mailImage{{CID: sigLogoCID, Name: "logo.png", Mime: "image/png", Data: logo}}
		}
	}
	return template.HTML(document.RenderSignature(*general.Signature, signatureData(company, person, src))), imgs //nolint:gosec // Werte maskiert
}

// mailFooterPreview: dieselbe Fußzeile zum Ansehen; das Logo steht darin als data:-Bild.
func (h *Handler) mailFooterPreview(ctx context.Context, general document.MailSpec, actorID string) template.HTML {
	footer, imgs := h.mailFooterOf(ctx, general, actorID)
	out := string(footer)
	for _, img := range imgs {
		out = strings.Replace(out, `src="cid:`+img.CID+`"`, `src="data:`+img.Mime+`;base64,`+base64.StdEncoding.EncodeToString(img.Data)+`"`, 1)
	}
	return template.HTML(out) //nolint:gosec // siehe mailFooterOf
}

// signatureBoot: Auswahl der Bausteine, Schriften und Variablen für die Seite des Designers.
func (h *Handler) signatureBoot(boot map[string]any) {
	boot["sigBlocks"], boot["sigFields"], boot["sigVars"] = document.SignatureBlocks, document.SignatureContactFields, document.SignatureVars
	boot["sigDefault"] = document.DefaultSignature()
}

// signatureHints: Hinweise zur gezeigten Signatur (keine Fehler).
func (h *Handler) signatureHints(ctx context.Context, lang string, s *document.SignatureSpec) []string {
	hints := []string{}
	company := h.company(ctx)
	if strings.TrimSpace(company.Name) == "" {
		hints = append(hints, tr(lang, "In den Firmenstammdaten fehlt der Firmenname. Bausteine ohne Wert entfallen."))
	}
	if s == nil {
		return hints
	}
	if !s.Has(document.SigLegal) && companyLegalLine(company) != "" {
		hints = append(hints, tr(lang, "Ohne den Baustein „Pflichtangaben“ stehen die Pflichtangaben der Firma in keiner PDH-Mail mehr."))
	}
	if s.Has(document.SigLogo) && h.signatureLogo() == nil {
		hints = append(hints, tr(lang, "Es ist kein Firmenlogo für Ausdrucke hinterlegt. Der Baustein „Logo“ entfällt."))
	}
	return hints
}

// DesignSignaturePreview: POST /design/d/{id}/signature-preview – zeichnet die noch nicht gespeicherte Signatur mit demselben Zeichner wie
// der Versand. Gespeichert wird nichts; Rechte wie beim Gestalten.
func (h *Handler) DesignSignaturePreview(w http.ResponseWriter, r *http.Request) {
	doc, _, ok := h.designDocDoc(w, r, true)
	if !ok {
		return
	}
	lang := h.requestLang(r)
	var in struct {
		Signature *document.SignatureSpec `json:"signature"` // fehlt = automatische Fußzeile
		Person    bool                    `json:"person"`    // Ansprechpartner zeigen (die angemeldete Person)
	}
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in)
	if err != nil || document.Kind(doc.Kind) != document.KindMailGeneral {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": tr(lang, "Die Eingabe ist ungültig.")})
		return
	}
	spec := document.MailSpec{Footer: true}
	if in.Signature != nil {
		s := in.Signature.Normalized()
		spec.Signature = &s
	}
	actor := ""
	if in.Person {
		actor = actorIDOf(r)
	}
	writeJSON(w, http.StatusOK, map[string]any{"html": string(h.mailFooterPreview(r.Context(), spec, actor)), "hints": h.signatureHints(r.Context(), lang, spec.Signature)})
}

// signatureForExchange: die Signatur als HTML mit den Platzhaltern der Microsoft-365-Signaturen. Pflichtangaben, Firmenmail und
// Namenszusatz haben dort keinen Platzhalter und stehen als fester Text; das Logo braucht eine eigene Adresse und bleibt weg.
func signatureForExchange(s document.SignatureSpec, p companyProfile) string {
	d := signatureData(p, &contactPerson{Name: "{Name}", Title: "{Position}", Phone: "{Telefon}", Mobile: "{Mobil}", Email: "{E-Mail}"}, "")
	d.Company = "{Firma}"
	for _, f := range []struct {
		value *string
		key   string
	}{{&d.Address, "{Firmenanschrift}"}, {&d.Phone, "{Firmentelefon}"}, {&d.Website, "{Website}"}} {
		if strings.TrimSpace(*f.value) != "" { // ohne Wert bliebe „Tel. “ stehen
			*f.value = f.key
		}
	}
	return document.RenderSignature(s, d)
}

// M365SignatureDesignWeb: GET /m365/signatures/design – die freigegebene Signatur aus dem Designer für den Editor. Ändert nichts.
func (h *Handler) M365SignatureDesignWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canManageM365(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Keine Berechtigung."})
		return
	}
	def, err := h.specialDefErr(r.Context(), document.KindMailGeneral)
	if err != nil {
		componentLog("microsoft").Warn().Err(err).Msg("signatur aus dem designer nicht lesbar")
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Die Signatur aus dem Designer ist gerade nicht lesbar."})
		return
	}
	if def == nil || def.Mail == nil || def.Mail.Signature == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "Im Designer ist noch keine eigene Signatur freigegeben (Design → „Mail: Absender und Fußzeile“)."})
		return
	}
	s := *def.Mail.Signature
	writeJSON(w, http.StatusOK, map[string]any{"html": signatureForExchange(s, h.company(r.Context())), "logo": s.Has(document.SigLogo)})
}

// loadListMailSignatures: Widget „E-Mail-Signaturen“ – die Signatur der PDH-Mails und, wer sie verwaltet, die aus Microsoft 365.
func loadListMailSignatures(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permDesignView)
	if err != nil || r == nil {
		return nil, err
	}
	lang := ctxLang(ctx)
	var out []listItem
	var id string
	err = h.db.QueryRow(ctx, `SELECT COALESCE((SELECT id::text FROM documents WHERE kind = $1 AND scope = 'company' AND is_default AND archived_at IS NULL LIMIT 1), '')`,
		string(document.KindMailGeneral)).Scan(&id)
	if err != nil {
		return nil, err
	}
	if id != "" {
		d, err := h.docStore().Get(ctx, h.db, id)
		if err != nil {
			return nil, err
		}
		if h.formsHas(r, permFormsView, d) && h.designHas(r, permDesignView, d) {
			spec := h.mailSpecFor(ctx, document.KindMailGeneral)
			state := tr(lang, "automatische Fußzeile")
			switch {
			case !spec.Footer:
				state = tr(lang, "ohne Fußzeile")
			case spec.Signature != nil:
				state = tr(lang, "eigene Signatur")
			}
			open := ""
			if d.OpenRev > 0 {
				open = tr(lang, "Entwurf in Arbeit")
			}
			out = append(out, listItem{Icon: "ti-signature", Title: tr(lang, "Mails des PDH"), URL: designLink("", d.ID), Sub: joinSub(state, open)})
		}
	}
	if h.canManageM365(r) {
		for _, s := range h.loadSignatures(ctx) {
			it := listItem{Icon: "ti-brand-office", Title: s.Name, URL: "/m365?tab=signatures&sig=" + s.ID}
			who := tr(lang, "alle übrigen")
			if s.Department != "" {
				who = s.Department
			}
			state := ""
			if s.Locked {
				state = tr(lang, "übernommen am %s", s.Imported)
			} else if !s.Active {
				state = tr(lang, "inaktiv")
			} else if s.TooLong() {
				state = tr(lang, "zu lang für Exchange")
			}
			it.Sub = joinSub("Microsoft 365", who, state)
			if out = append(out, it); len(out) == 8 {
				break
			}
		}
	}
	return out, nil
}
