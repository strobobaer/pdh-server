// Package inet: Internetzugang des Servers – Stammzertifikate einer Firewall prüfen, die Ziele des PDH und die
// Probe, wie eine Verbindung dorthin ankommt. Ohne Datenbank und ohne Oberfläche; genutzt vom Update-Agenten
// (cmd/update-agent/internet.go) und von der Seite „Internetzugang“ (internal/web/internet_access.go).
package inet

import (
	"bytes"
	"crypto/dsa" //nolint:staticcheck // nur zum Ablehnen
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"strings"
	"time"
)

const (
	MaxCertFile = 256 << 10 // größte angenommene Datei
	MaxCerts    = 10        // höchstens so viele Stammzertifikate nebeneinander
)

// Cert: ein geprüftes Stammzertifikat, nur öffentliche Angaben.
type Cert struct {
	Name        string    `json:"name"`
	Issuer      string    `json:"issuer"`
	SelfSigned  bool      `json:"self_signed"`
	NotBefore   time.Time `json:"not_before"`
	NotAfter    time.Time `json:"not_after"`
	Fingerprint string    `json:"fingerprint"` // SHA-256, 64 Zeichen klein
	Key         string    `json:"key"`         // z. B. „RSA 4096“
	PEM         string    `json:"pem"`
}

// Pretty: Fingerabdruck in Zweiergruppen, wie ihn Browser und Firewalls zeigen.
func (c Cert) Pretty() string { return PrettyFingerprint(c.Fingerprint) }

func PrettyFingerprint(fp string) string {
	fp = strings.ToUpper(fp)
	var b strings.Builder
	for i := 0; i+2 <= len(fp); i += 2 {
		if i > 0 {
			b.WriteByte(':')
		}
		b.WriteString(fp[i : i+2])
	}
	return b.String()
}

// ParseCerts liest eine Datei mit einem oder mehreren Stammzertifikaten (PEM oder DER) und prüft jedes. Schon ein
// ungeeignetes Zertifikat lehnt die ganze Datei ab – mit einem Satz, der sagt, was stattdessen gebraucht wird.
func ParseCerts(raw []byte, now time.Time) ([]Cert, error) {
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, textErr("Die Datei ist leer. Bitte die Zertifikatsdatei des Betreuers wählen (.crt, .cer oder .pem).")
	}
	if len(raw) > MaxCertFile {
		return nil, textErr("Die Datei ist zu groß für ein Stammzertifikat (höchstens 256 KB).")
	}
	if bytes.Contains(raw, []byte("PRIVATE KEY-----")) {
		return nil, textErr("Die Datei enthält einen privaten Schlüssel. Er gehört nicht hierher: Bitte beim Betreuer nur das Stammzertifikat ohne Schlüssel anfordern.")
	}
	var ders [][]byte
	if bytes.Contains(raw, []byte("-----BEGIN ")) {
		rest := raw
		for {
			var b *pem.Block
			if b, rest = pem.Decode(rest); b == nil {
				break
			}
			if b.Type != "CERTIFICATE" && b.Type != "TRUSTED CERTIFICATE" && b.Type != "X509 CERTIFICATE" {
				return nil, textErr("Die Datei enthält „%s“ statt eines Zertifikats. Gebraucht wird das Stammzertifikat der Firewall.", clean(b.Type))
			}
			ders = append(ders, b.Bytes)
		}
		// Ein beschädigter Block wird von pem.Decode still übergangen
		if n := bytes.Count(raw, []byte("-----BEGIN ")); n != len(ders) {
			return nil, textErr("Die Datei ist beschädigt oder unvollständig. Bitte das Zertifikat neu herunterladen.")
		}
	} else {
		// Binär (DER): Das letzte Byte kann wie Leerraum aussehen, deshalb zählt die Länge aus der Datei selbst.
		var v asn1.RawValue
		if rest, err := asn1.Unmarshal(raw, &v); err == nil && len(bytes.TrimSpace(rest)) == 0 {
			raw = v.FullBytes
		}
		ders = [][]byte{raw}
	}
	if len(ders) > MaxCerts {
		return nil, textErr("Die Datei enthält %d Zertifikate. Mehr als %d auf einmal nimmt das PDH nicht an – gebraucht wird nur das Stammzertifikat der Firewall.", len(ders), MaxCerts)
	}
	var out []Cert
	seen := map[string]bool{}
	for _, der := range ders {
		x, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, textErr("Die Datei ist kein lesbares Zertifikat. Angenommen werden .crt, .cer und .pem (keine .p12/.pfx).")
		}
		c, err := checkRoot(x, now)
		if err != nil {
			return nil, err
		}
		if !seen[c.Fingerprint] {
			seen[c.Fingerprint] = true
			out = append(out, c)
		}
	}
	return out, nil
}

func checkRoot(x *x509.Certificate, now time.Time) (Cert, error) {
	sum := sha256.Sum256(x.Raw)
	c := Cert{Name: CertName(x), Issuer: issuerName(x), SelfSigned: bytes.Equal(x.RawSubject, x.RawIssuer),
		NotBefore: x.NotBefore.UTC(), NotAfter: x.NotAfter.UTC(), Fingerprint: hex.EncodeToString(sum[:]),
		PEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: x.Raw}))}
	fail := func(f string, args ...any) (Cert, error) {
		return Cert{}, textErr(f, append([]any{c.Name}, args...)...)
	}
	if !x.BasicConstraintsValid || !x.IsCA {
		return fail("„%s“: Das ist kein Stammzertifikat, sondern das Zertifikat eines einzelnen Servers oder Geräts. Bitte beim Betreuer das Stammzertifikat (CA) der Firewall anfordern.")
	}
	if x.KeyUsage != 0 && x.KeyUsage&x509.KeyUsageCertSign == 0 {
		return fail("„%s“: Dieses Zertifikat darf keine anderen Zertifikate ausstellen und hilft deshalb nicht. Bitte das Stammzertifikat (CA) der Firewall anfordern.")
	}
	if now.Before(x.NotBefore) {
		return fail("„%s“: Das Zertifikat gilt erst ab %s. Stimmt die Uhr des Servers?", x.NotBefore.Local().Format("02.01.2006 15:04"))
	}
	if !now.Before(x.NotAfter) {
		return fail("„%s“: Das Zertifikat ist am %s abgelaufen. Bitte beim Betreuer das aktuelle anfordern.", x.NotAfter.Local().Format("02.01.2006"))
	}
	switch k := x.PublicKey.(type) {
	case *rsa.PublicKey:
		if c.Key = fmt.Sprintf("RSA %d", k.N.BitLen()); k.N.BitLen() < 2048 {
			return fail("„%s“: Der Schlüssel ist zu kurz (%s). Nötig sind mindestens 2048 Bit.", c.Key)
		}
	case *ecdsa.PublicKey:
		c.Key = "ECDSA " + k.Curve.Params().Name
		if k.Curve == elliptic.P224() {
			return fail("„%s“: Der Schlüssel ist zu schwach (%s).", c.Key)
		}
	case ed25519.PublicKey:
		c.Key = "Ed25519"
	case *dsa.PublicKey:
		return fail("„%s“: Zertifikate mit DSA-Schlüssel nimmt das PDH nicht an.")
	default:
		return fail("„%s“: Die Art des Schlüssels ist unbekannt.")
	}
	// Die Unterschrift eines selbst unterschriebenen Stammzertifikats prüft niemand; bei einem
	// Zwischenzertifikat zählt sie, und dort ist MD5/SHA-1 nicht mehr sicher.
	switch x.SignatureAlgorithm {
	case x509.MD2WithRSA, x509.MD5WithRSA, x509.UnknownSignatureAlgorithm:
		return fail("„%s“: Das Zertifikat ist mit einem veralteten Verfahren unterschrieben.")
	case x509.SHA1WithRSA, x509.ECDSAWithSHA1, x509.DSAWithSHA1:
		if !c.SelfSigned {
			return fail("„%s“: Das Zertifikat ist mit einem veralteten Verfahren (SHA-1) unterschrieben.")
		}
	}
	return c, nil
}

// CertName: Inhaber für die Anzeige – Name, sonst Einheit oder Firma, sonst die Seriennummer.
func CertName(x *x509.Certificate) string {
	return firstClean(x.Subject.CommonName, first(x.Subject.OrganizationalUnit), first(x.Subject.Organization), "Seriennummer "+x.SerialNumber.Text(16))
}

func issuerName(x *x509.Certificate) string {
	return firstClean(x.Issuer.CommonName, first(x.Issuer.OrganizationalUnit), first(x.Issuer.Organization), "ohne Namen")
}

func first(s []string) string {
	if len(s) > 0 {
		return s[0]
	}
	return ""
}

func firstClean(s ...string) string {
	for _, v := range s {
		if v = clean(v); v != "" {
			return v
		}
	}
	return ""
}

// clean: fremder Text (Name aus einem Zertifikat) für Anzeige und Protokoll – ohne Steuerzeichen, höchstens 100 Zeichen.
func clean(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || r >= 0x80 && r < 0xa0 || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, "")))
	if r := []rune(s); len(r) > 100 {
		s = string(r[:99]) + "…"
	}
	return s
}

// Installed liest ein schon eingetragenes Zertifikat für die Anzeige – auch, wenn es inzwischen abgelaufen ist.
func Installed(raw []byte) (Cert, error) {
	b, _ := pem.Decode(raw)
	if b == nil {
		return Cert{}, textErr("nicht lesbar")
	}
	x, err := x509.ParseCertificate(b.Bytes)
	if err != nil {
		return Cert{}, err
	}
	return checkRoot(x, x.NotBefore)
}

// TextError: Satz für Anwender mit Platzhaltern; die Oberfläche übersetzt Text und setzt Args ein.
type TextError struct {
	Text string
	Args []any
}

func (e *TextError) Error() string {
	if len(e.Args) == 0 {
		return e.Text
	}
	return fmt.Sprintf(e.Text, e.Args...)
}

func textErr(text string, args ...any) error { return &TextError{text, args} }
