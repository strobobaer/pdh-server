package web

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/mail"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"pdh/internal/modules/document"
)

var testLogo = mailImage{CID: sigLogoCID, Name: "logo.png", Mime: "image/png", Data: bytes.Repeat([]byte{1, 2, 3}, 100)}

// Was die Designer-Seite schickt: „eigene“, „automatisch“ und die ältere Seite ohne die neue Angabe.
func TestMergeDocMailSignature(t *testing.T) {
	def, _ := document.DefaultDefinition(document.KindMailGeneral)
	sig := document.DefaultSignature()
	own, err := mergeDocMail(def, document.KindMailGeneral, docSaveIn{Mail: &document.MailSpec{Footer: true, Signature: &sig}, SignatureMode: "own"})
	if err != nil || own.Mail.Signature == nil {
		t.Fatalf("eigene Signatur: %v", err)
	}
	if def.Mail.Signature != nil {
		t.Fatal("die alte Fassung wurde mitgeändert")
	}
	kept, err := mergeDocMail(own, document.KindMailGeneral, docSaveIn{Mail: &document.MailSpec{Footer: false}})
	if err != nil || !reflect.DeepEqual(kept.Mail.Signature, own.Mail.Signature) {
		t.Errorf("ältere Seite löscht die Signatur: %v", err)
	}
	auto, err := mergeDocMail(own, document.KindMailGeneral, docSaveIn{Mail: &document.MailSpec{Footer: true, Signature: &sig}, SignatureMode: "auto"})
	if err != nil || auto.Mail.Signature != nil {
		t.Errorf("automatisch: %v", err)
	}
	test, _ := document.DefaultDefinition(document.KindMailTest)
	for name, c := range map[string]struct {
		def  document.Definition
		kind document.Kind
		in   docSaveIn
	}{
		"ohne Bausteine": {def, document.KindMailGeneral, docSaveIn{Mail: &document.MailSpec{}, SignatureMode: "own"}},
		"unbekannt":      {def, document.KindMailGeneral, docSaveIn{Mail: &document.MailSpec{}, SignatureMode: "x"}},
		"andere Mail":    {test, document.KindMailTest, docSaveIn{Mail: &document.MailSpec{Signature: &sig}, SignatureMode: "own"}},
	} {
		if _, err := mergeDocMail(c.def, c.kind, c.in); err == nil {
			t.Errorf("%s: wird angenommen", name)
		}
	}
}

// Mail mit PDF und Logo: Text und Logo stehen zusammen in einem Teil, das PDF daneben.
func TestProtocolMIMEWithLogo(t *testing.T) {
	raw, err := protocolMIME("a@b.de", []string{"c@d.de"}, "Betreff", `<img src="cid:`+sigLogoCID+`">`, "p.pdf", []byte("%PDF"), testLogo)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	parts := func(contentType string, r io.Reader) (out []*multipart.Part, bodies [][]byte) {
		_, p, err := mime.ParseMediaType(contentType)
		if err != nil {
			t.Fatal(err)
		}
		mr := multipart.NewReader(r, p["boundary"])
		for {
			part, err := mr.NextPart()
			if err == io.EOF {
				return out, bodies
			}
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(part)
			out, bodies = append(out, part), append(bodies, b)
		}
	}
	outer, bodies := parts(msg.Header.Get("Content-Type"), msg.Body)
	if len(outer) != 2 || !strings.HasPrefix(outer[0].Header.Get("Content-Type"), "multipart/related") || !strings.HasPrefix(outer[1].Header.Get("Content-Type"), "application/pdf") {
		t.Fatalf("Aufbau: %d Teile", len(outer))
	}
	inner, data := parts(outer[0].Header.Get("Content-Type"), bytes.NewReader(bodies[0]))
	if len(inner) != 2 || inner[1].Header.Get("Content-Id") != "<"+sigLogoCID+">" {
		t.Fatalf("Text und Logo: %d Teile", len(inner))
	}
	logo, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(string(data[1]), "\r\n", ""))
	if err != nil || !bytes.Equal(logo, testLogo.Data) {
		t.Errorf("Logo verändert: %v", err)
	}
}

func TestSendMailGraphWithLogo(t *testing.T) {
	h, got := graphTestHandler(t, http.StatusAccepted, "")
	if err := h.sendMailGraphImages(t.Context(), []string{"x@y.de"}, "B", "<p>", []mailImage{testLogo}); err != nil {
		t.Fatal(err)
	}
	files, _ := (*got)["message"].(map[string]any)["attachments"].([]any)
	if len(files) != 1 {
		t.Fatalf("Anhänge: %v", files)
	}
	f := files[0].(map[string]any)
	if f["isInline"] != true || f["contentId"] != sigLogoCID || f["contentBytes"] != base64.StdEncoding.EncodeToString(testLogo.Data) {
		t.Errorf("Logo: %v", f)
	}
	if err := h.sendMailGraph(t.Context(), []string{"x@y.de"}, "B", "<p>"); err != nil {
		t.Fatal(err)
	}
	if _, ok := (*got)["message"].(map[string]any)["attachments"]; ok {
		t.Error("ohne Logo darf kein Anhang dabei sein")
	}
}

// Der Editor für Microsoft 365 bekommt nur Platzhalter, die er kennt; Angaben ohne Wert entfallen samt Beschriftung.
func TestSignatureForExchange(t *testing.T) {
	known := map[string]bool{}
	for _, f := range sigFields {
		known[f.Key] = true
	}
	s := document.DefaultSignature()
	s.Blocks = append(s.Blocks, document.SignatureBlock{Type: document.SigText, Text: "{Firma} {Website}"}, document.SignatureBlock{Type: document.SigLogo})
	got := signatureForExchange(s, companyProfile{Name: "Muster GmbH", City: "Ort", Website: "https://x.de"})
	for _, m := range regexp.MustCompile(`\{([^{}]+)\}`).FindAllStringSubmatch(got, -1) {
		if !known[m[1]] {
			t.Errorf("unbekannter Platzhalter %s", m[0])
		}
	}
	for _, want := range []string{"{Name}", "{E-Mail}", "{Firma}", "{Website}"} {
		if !strings.Contains(got, want) {
			t.Errorf("%s fehlt: %s", want, got)
		}
	}
	if strings.Contains(got, "{Firmentelefon}") || strings.Contains(got, "<img") {
		t.Errorf("Angabe ohne Wert oder Logo: %s", got)
	}
}
