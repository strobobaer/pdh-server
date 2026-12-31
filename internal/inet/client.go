package inet

// Eigenes Zertifikat des PDH mit Schlüssel: Damit weist sich der Vermittler am Proxy aus. „Ausweis“ (ident) ist ein Text aus
// Zertifikat, Zwischenzertifikaten und Schlüssel (PEM); er ist geheim und steht nur im Speicher und in ProxyDir/conf (stand.go).

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strings"
	"time"

	"software.sslmate.com/src/go-pkcs12"
)

const (
	MaxIdentFile = 64 << 10 // größte angenommene Datei
	maxIdent     = 64 << 10 // größter Ausweis

	maxP12Rounds = 5_000_000        // Runden aller Teile einer .p12 zusammen; üblich sind 2000 bis 1 Million
	maxP12Time   = 20 * time.Second // für verschachtelte Teile, deren Rundenzahl vorher niemand sieht
)

// Ident: ein geprüfter Ausweis. Cert enthält nur Öffentliches; Secret nie anzeigen, protokollieren oder ablegen.
type Ident struct {
	Cert
	Secret string `json:"-"`
}

// errIdentHTTP: Ohne verschlüsselten Aufbau zum Proxy fragt niemand nach einem Zertifikat.
var errIdentHTTP = textErr("Ein eigenes Zertifikat geht nur mit einem Proxy, dessen Adresse mit https:// beginnt. Bei http:// kann sich der Server nicht damit ausweisen.")

// IdentFits: Passt die Adresse zu einem eigenen Zertifikat?
func (p Proxy) IdentFits() error {
	if !strings.HasPrefix(p.URL, "https://") {
		return errIdentHTTP
	}
	return nil
}

type identParts struct {
	certs []*x509.Certificate
	keys  []crypto.PrivateKey
}

// ParseIdent liest Zertifikat und Schlüssel aus einer oder zwei Dateien (.p12/.pfx, PEM oder DER) und prüft sie. pass öffnet
// nur die .p12-Datei; danach braucht es niemand mehr.
func ParseIdent(files [][]byte, pass string, now time.Time) (Ident, error) {
	var p identParts
	for _, raw := range files {
		if len(raw) > MaxIdentFile {
			return Ident{}, textErr("Die Datei ist zu groß für ein Zertifikat mit Schlüssel (höchstens 64 KB).")
		}
		if err := p.read(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")), pass); err != nil {
			return Ident{}, err
		}
	}
	switch {
	case len(p.certs) == 0 && len(p.keys) == 0:
		return Ident{}, textErr("Die Datei ist leer. Bitte die Datei des Betreuers wählen (.p12, .pfx oder .pem).")
	case len(p.keys) == 0:
		return Ident{}, textErr("Der Schlüssel fehlt. Bitte eine .p12/.pfx-Datei wählen oder die Schlüsseldatei dazu.")
	case len(p.certs) == 0:
		return Ident{}, textErr("Das Zertifikat fehlt: Die Datei enthält nur einen Schlüssel.")
	case len(p.keys) > 1:
		return Ident{}, textErr("Die Dateien enthalten mehrere Schlüssel. Gebraucht wird genau einer.")
	}
	return p.build(now)
}

func (p *identParts) read(raw []byte, pass string) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if !bytes.Contains(raw, []byte("-----BEGIN ")) {
		return p.readBinary(raw, pass)
	}
	n := 0
	for rest := raw; ; n++ {
		var b *pem.Block
		if b, rest = pem.Decode(rest); b == nil {
			break
		}
		switch {
		case b.Type == "ENCRYPTED PRIVATE KEY" || strings.Contains(b.Headers["Proc-Type"], "ENCRYPTED"):
			return textErr("Der Schlüssel in der PEM-Datei ist mit einem Kennwort geschützt. Bitte eine .p12- oder .pfx-Datei verwenden, die öffnet das PDH mit Kennwort.")
		case b.Type == "CERTIFICATE" || b.Type == "X509 CERTIFICATE":
			x, err := x509.ParseCertificate(b.Bytes)
			if err != nil {
				return textErr("Die Datei ist beschädigt oder unvollständig. Bitte beim Betreuer neu anfordern.")
			}
			p.certs = append(p.certs, x)
		case strings.HasSuffix(b.Type, "PRIVATE KEY"):
			k := parseKey(b.Bytes)
			if k == nil {
				return textErr("Der Schlüssel ist nicht lesbar oder von unbekannter Art.")
			}
			p.keys = append(p.keys, k)
		case b.Type == "EC PARAMETERS":
		default:
			return textErr("Die Datei enthält „%s“. Gebraucht werden Zertifikat und Schlüssel.", clean(b.Type))
		}
	}
	if n != bytes.Count(raw, []byte("-----BEGIN ")) { // Beschädigtes übergeht pem.Decode still
		return textErr("Die Datei ist beschädigt oder unvollständig. Bitte beim Betreuer neu anfordern.")
	}
	return nil
}

func (p *identParts) readBinary(raw []byte, pass string) error {
	if x, err := x509.ParseCertificate(raw); err == nil {
		p.certs = append(p.certs, x)
		return nil
	}
	if k := parseKey(raw); k != nil {
		p.keys = append(p.keys, k)
		return nil
	}
	key, leaf, chain, err := openP12(raw, pass)
	switch {
	case errors.Is(err, errP12Slow):
		return errP12Slow
	case errors.Is(err, pkcs12.ErrIncorrectPassword) || errors.Is(err, pkcs12.ErrDecryption):
		if pass == "" {
			return textErr("Die Datei ist mit einem Kennwort geschützt. Bitte das Kennwort der Datei eintragen.")
		}
		return textErr("Das Kennwort der Datei stimmt nicht.")
	case err != nil: // der Fehlertext könnte Teile der Datei nennen
		return textErr("Die Datei ist nicht lesbar. Angenommen werden .p12 und .pfx mit einem Zertifikat samt Schlüssel, oder .pem.")
	}
	p.keys = append(p.keys, key)
	p.certs = append(append(p.certs, leaf), chain...)
	return nil
}

var (
	errP12Slow  = textErr("Die Datei ist so verschlüsselt, dass das Öffnen zu lange dauert. Bitte beim Betreuer mit einer üblichen Rundenzahl neu anfordern (höchstens 1 Million).")
	errP12Crash = errors.New("p12: Absturz beim Lesen")
	p12Decode   = pkcs12.DecodeChain     // Tests
	p12Slot     = make(chan struct{}, 1) // eine nach der anderen; auch eine, auf die niemand mehr wartet, zählt bis zu ihrem Ende
)

// openP12 öffnet die Datei. Wie oft das Kennwort durchgerechnet wird, bestimmt die Datei selbst: Eine übertriebene Zahl hielte den Server fest.
func openP12(raw []byte, pass string) (key any, leaf *x509.Certificate, chain []*x509.Certificate, err error) {
	if n, _ := p12Rounds(raw, 0); n > maxP12Rounds {
		return nil, nil, nil, errP12Slow
	}
	late := time.NewTimer(maxP12Time)
	defer late.Stop()
	select {
	case p12Slot <- struct{}{}:
	case <-late.C:
		return nil, nil, nil, errP12Slow
	}
	type result struct {
		key   any
		leaf  *x509.Certificate
		chain []*x509.Certificate
		err   error
	}
	done := make(chan result, 1)
	go func() {
		defer func() { <-p12Slot }()
		r := result{err: errP12Crash}
		defer func() {
			if recover() != nil { // sonst risse eine kaputte Datei das ganze PDH mit
				r = result{err: errP12Crash}
			}
			done <- r
		}()
		r.key, r.leaf, r.chain, r.err = p12Decode(raw, pass)
	}()
	select {
	case r := <-done:
		return r.key, r.leaf, r.chain, r.err
	case <-late.C:
		return nil, nil, nil, errP12Slow
	}
}

// p12Rounds zählt die Runden, die schon vor dem Öffnen zu sehen sind: In jedem Verfahren (PBKDF2, PKCS#12, MAC) steht die Zahl
// direkt hinter dem Salz. whole = der Inhalt ist vollständig als DER lesbar.
func p12Rounds(der []byte, depth int) (sum int64, whole bool) {
	add := func(n int64) { sum = min(sum+n, math.MaxInt32) }
	salt := false
	for len(der) > 0 {
		var v asn1.RawValue
		rest, err := asn1.Unmarshal(der, &v)
		if err != nil {
			return sum, false
		}
		der = rest
		own := v.Class == asn1.ClassUniversal
		switch {
		case own && v.Tag == asn1.TagInteger && salt:
			n := new(big.Int).SetBytes(v.Bytes)
			if !n.IsInt64() || n.Int64() > math.MaxInt32 {
				n.SetInt64(math.MaxInt32)
			}
			add(n.Int64())
		case v.IsCompound && depth < 40:
			n, _ := p12Rounds(v.Bytes, depth+1)
			add(n)
		case own && v.Tag == asn1.TagOctetString && depth < 40:
			if n, ok := p12Rounds(v.Bytes, depth+1); ok {
				add(n)
			}
		}
		salt = own && v.Tag == asn1.TagOctetString
	}
	return sum, true
}

func parseKey(der []byte) crypto.PrivateKey {
	if k, err := x509.ParsePKCS8PrivateKey(der); err == nil {
		return k
	}
	if k, err := x509.ParsePKCS1PrivateKey(der); err == nil {
		return k
	}
	if k, err := x509.ParseECPrivateKey(der); err == nil {
		return k
	}
	return nil
}

func (p *identParts) build(now time.Time) (id Ident, err error) {
	signer, ok := p.keys[0].(crypto.Signer)
	if !ok {
		return id, textErr("Der Schlüssel ist nicht lesbar oder von unbekannter Art.")
	}
	pub, ok := signer.Public().(interface{ Equal(crypto.PublicKey) bool })
	if !ok {
		return id, textErr("Der Schlüssel ist nicht lesbar oder von unbekannter Art.")
	}
	var leaf *x509.Certificate
	for _, x := range p.certs {
		if pub.Equal(x.PublicKey) && (leaf == nil || x.NotAfter.After(leaf.NotAfter)) {
			leaf = x
		}
	}
	if leaf == nil {
		return id, textErr("Zertifikat und Schlüssel gehören nicht zusammen.")
	}
	if id.Cert, err = checkIdent(leaf, now); err != nil {
		return Ident{}, err
	}
	key, err := x509.MarshalPKCS8PrivateKey(p.keys[0])
	if err != nil {
		return Ident{}, textErr("Der Schlüssel ist nicht lesbar oder von unbekannter Art.")
	}
	var b strings.Builder
	b.WriteString(id.PEM)
	for _, x := range chainOf(leaf, p.certs) {
		_ = pem.Encode(&b, &pem.Block{Type: "CERTIFICATE", Bytes: x.Raw})
	}
	_ = pem.Encode(&b, &pem.Block{Type: "PRIVATE KEY", Bytes: key})
	if b.Len() > maxIdent {
		return Ident{}, textErr("Die Datei ist zu groß für ein Zertifikat mit Schlüssel (höchstens 64 KB).")
	}
	id.Secret = b.String()
	return id, nil
}

// chainOf: Zwischenzertifikate in der Reihenfolge der Ausstellung, ohne das Stammzertifikat – das muss der Proxy selbst haben.
func chainOf(leaf *x509.Certificate, all []*x509.Certificate) (out []*x509.Certificate) {
	for cur := leaf; len(out) < 8; {
		var next *x509.Certificate
		for _, x := range all {
			if bytes.Equal(x.RawSubject, cur.RawIssuer) && !bytes.Equal(x.RawSubject, x.RawIssuer) && cur.CheckSignatureFrom(x) == nil {
				next = x
			}
		}
		if next == nil {
			break
		}
		out, cur = append(out, next), next
	}
	return out
}

func checkIdent(x *x509.Certificate, now time.Time) (Cert, error) {
	c := identCert(x)
	fail := func(f string, args ...any) (Cert, error) {
		return Cert{}, textErr(f, append([]any{c.Name}, args...)...)
	}
	if x.IsCA {
		return fail("„%s“: Das ist ein Stammzertifikat. Gebraucht wird das Zertifikat, das der Betreuer für diesen Server ausgestellt hat. Das Stammzertifikat der Firewall gehört in die Karte darüber.")
	}
	if n := len(x.ExtKeyUsage) + len(x.UnknownExtKeyUsage); n > 0 {
		ok := false
		for _, u := range x.ExtKeyUsage {
			ok = ok || u == x509.ExtKeyUsageClientAuth || u == x509.ExtKeyUsageAny
		}
		if !ok {
			return fail("„%s“: Dieses Zertifikat ist nicht für eine Anmeldung zugelassen. Bitte beim Betreuer ein Zertifikat für „Clientauthentifizierung“ anfordern.")
		}
	}
	if x.KeyUsage != 0 && x.KeyUsage&x509.KeyUsageDigitalSignature == 0 {
		return fail("„%s“: Dieses Zertifikat ist nicht für eine Anmeldung zugelassen. Bitte beim Betreuer ein Zertifikat für „Clientauthentifizierung“ anfordern.")
	}
	if now.Before(x.NotBefore) {
		return fail("„%s“: Das Zertifikat gilt erst ab %s. Stimmt die Uhr des Servers?", x.NotBefore.Local().Format("02.01.2006 15:04"))
	}
	if !now.Before(x.NotAfter) {
		return fail("„%s“: Das Zertifikat ist am %s abgelaufen. Bitte beim Betreuer das aktuelle anfordern.", x.NotAfter.Local().Format("02.01.2006"))
	}
	switch k := x.PublicKey.(type) {
	case *rsa.PublicKey:
		if k.N.BitLen() < 2048 {
			return fail("„%s“: Der Schlüssel ist zu kurz (%s). Nötig sind mindestens 2048 Bit.", c.Key)
		}
	case *ecdsa.PublicKey:
		if k.Curve == elliptic.P224() {
			return fail("„%s“: Der Schlüssel ist zu schwach (%s).", c.Key)
		}
	case ed25519.PublicKey:
	default:
		return fail("„%s“: Die Art des Schlüssels ist unbekannt.")
	}
	return c, nil
}

func identCert(x *x509.Certificate) Cert {
	c := Cert{Name: CertName(x), Issuer: issuerName(x), SelfSigned: bytes.Equal(x.RawSubject, x.RawIssuer), NotBefore: x.NotBefore.UTC(), NotAfter: x.NotAfter.UTC(),
		Fingerprint: fingerprint(x), PEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: x.Raw}))}
	switch k := x.PublicKey.(type) {
	case *rsa.PublicKey:
		c.Key = fmt.Sprintf("RSA %d", k.N.BitLen())
	case *ecdsa.PublicKey:
		c.Key = "ECDSA " + k.Curve.Params().Name
	case ed25519.PublicKey:
		c.Key = "Ed25519"
	}
	return c
}

// IdentInfo: öffentliche Angaben eines hinterlegten Ausweises, auch eines abgelaufenen.
func IdentInfo(secret []byte) (Cert, error) {
	if len(secret) > maxIdent {
		return Cert{}, textErr("nicht lesbar")
	}
	b, _ := pem.Decode(secret)
	if b == nil || b.Type != "CERTIFICATE" {
		return Cert{}, textErr("nicht lesbar")
	}
	x, err := x509.ParseCertificate(b.Bytes)
	if err != nil {
		return Cert{}, err
	}
	return identCert(x), nil
}

// identPair: für den Verbindungsaufbau. Der Fehler nennt nie den Inhalt.
func identPair(secret string) (*tls.Certificate, error) {
	if secret == "" {
		return nil, nil
	}
	if len(secret) > maxIdent {
		return nil, errors.New("eigenes Zertifikat zu groß")
	}
	c, err := tls.X509KeyPair([]byte(secret), []byte(secret))
	if err != nil {
		return nil, errors.New("eigenes Zertifikat unbrauchbar")
	}
	return &c, nil
}
