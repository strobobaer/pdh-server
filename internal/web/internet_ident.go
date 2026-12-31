package web

// Internetzugang, eigenes Zertifikat am Proxy. Die Datei öffnet das PDH beim „Prüfen“ im Speicher, verwirft ihr Kennwort und gibt
// Zertifikat und Schlüssel sofort an den Update-Agenten. Zurück kommen nur öffentliche Angaben (inet.Cert).

import (
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"pdh/internal/inet"
)

// inetIdentIn: die Eingaben zum eigenen Zertifikat.
type inetIdentIn struct {
	secret string // Zertifikat samt Schlüssel, geheim
	off    bool   // eingetragenes entfernen
	given  bool   // es war eine Datei dabei
}

var errIdentSize = trErrorf("Die Datei ist zu groß für ein Zertifikat mit Schlüssel (höchstens 64 KB).")

// errIdentPlain: Hochladen nur über https:// (Entscheidung des Anwenders vom 31.12.2026).
var errIdentPlain = trErrorf("Zertifikat und Schlüssel nimmt das PDH nur über https:// an. Über http:// wären sie auf dem Weg zum Server lesbar. Öffne das PDH über seine Adresse mit https:// und wähle die Datei dort.")

// inetIdentForm liest die Dateien. Der Rumpf ist kleiner als der Speicher für ParseMultipartForm: Nichts landet auf dem Datenträger.
func inetIdentForm(w http.ResponseWriter, r *http.Request) (in inetIdentIn, err error) {
	r.Body = http.MaxBytesReader(w, r.Body, 3*inet.MaxIdentFile)
	if err := r.ParseMultipartForm(4 * inet.MaxIdentFile); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		if !requestIsHTTPS(r) {
			return in, errIdentPlain
		}
		return in, inField("proxy_cert", errIdentSize)
	}
	in.off = r.FormValue("proxy_cert_off") == "1"
	if !requestIsHTTPS(r) && (r.FormValue("proxy_cert_pass") != "" || r.MultipartForm != nil && len(r.MultipartForm.File) > 0 || r.FormValue("proxy_cert") != "" || r.FormValue("proxy_key") != "") {
		return in, errIdentPlain // trotz fehlender Felder gesendet: nichts davon wird gelesen oder weitergegeben
	}
	var files [][]byte
	for _, name := range []string{"proxy_cert", "proxy_key"} {
		f, _, err := r.FormFile(name)
		if err != nil {
			continue // keine Datei gewählt
		}
		raw, err := io.ReadAll(io.LimitReader(f, inet.MaxIdentFile+1))
		f.Close()
		if err != nil {
			return in, inField(name, trErrorf("Die Datei ist beschädigt oder unvollständig. Bitte beim Betreuer neu anfordern."))
		}
		in.given = true
		files = append(files, raw)
	}
	pass := r.FormValue("proxy_cert_pass")
	switch {
	case in.off && in.given:
		return in, inField("proxy_cert_off", trErrorf("Entweder eine neue Datei wählen oder das Zertifikat entfernen, nicht beides."))
	case !in.given && pass != "":
		return in, inField("proxy_cert", trErrorf("Zum Kennwort der Datei fehlt die Datei."))
	case !in.given:
		return in, nil
	}
	id, err := inet.ParseIdent(files, pass, time.Now())
	if err != nil {
		field := "proxy_cert"
		if strings.Contains(err.Error(), "Kennwort der Datei") {
			field = "proxy_cert_pass"
		}
		return in, inField(field, inetTextErr(err))
	}
	in.secret = id.Secret
	return in, nil
}

// own: das eigene Zertifikat für die Anzeige; nil = keines.
func (s *inetProxyState) own(lang string, now time.Time) *inetCertRow {
	if s == nil || s.Cert == nil {
		return nil
	}
	c := *s.Cert
	if c.NotAfter.IsZero() { // hinterlegt, aber nicht lesbar
		return &inetCertRow{Cert: c, Kind: "err", Note: tr(lang, "nicht lesbar")}
	}
	return &inetCertRows(lang, []inet.Cert{c}, now)[0]
}

// inetUnasked: Der Proxy lässt einen Server durch, ohne nach dem Zertifikat zu fragen. all = jeden geprüften, self | peer = nur diesen.
func inetUnasked(res []inet.Result, peer *inet.PeerProbe) string {
	free := func(l []inet.Result) bool {
		return slices.ContainsFunc(l, func(r inet.Result) bool { return r.Unasked })
	}
	self, other := free(res), peer != nil && free(peer.Results)
	switch {
	case self && (other || peer == nil):
		return "all"
	case self:
		return "self"
	case other:
		return "peer"
	}
	return ""
}

// inetIdentExpiry: Meldung vor dem Ablauf des eigenen Zertifikats.
func inetIdentExpiry(c inet.Cert, stage string) string {
	day := c.NotAfter.Local().Format("02.01.2006")
	if stage == "ab" {
		return "Internetzugang: Das eigene Zertifikat „" + c.Name + "“ für den Proxy ist seit " + day + " abgelaufen. Nimmt der Proxy es nicht mehr an, kommt der Server nicht ins Internet. Bitte das neue unter Server-Einstellungen › Internetzugang › Proxy eintragen."
	}
	return "Internetzugang: Das eigene Zertifikat „" + c.Name + "“ für den Proxy läuft am " + day + " ab. Danach kommt der Server womöglich nicht mehr ins Internet. Bitte beim Betreuer der Firewall das neue anfordern und unter Server-Einstellungen › Internetzugang › Proxy eintragen. Es ersetzt das alte."
}
