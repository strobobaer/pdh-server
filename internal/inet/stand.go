package inet

// Hinterlegter Stand des Proxys. „conf“ enthält Adresse, Benutzer und Ausnahmen, mit eigenem Zertifikat auch dieses samt
// Schlüssel – dann ist die ganze Datei geheim. Es steht mit Absicht nicht in einer eigenen Datei: Fassungen vor 0.82.532 kopieren
// nur die Dateien, die sie kennen, und verlören es bei jeder Änderung an den Stammzertifikaten. Aus demselben Grund startet der Vermittler
// dann aus einer eigenen Programmkopie (RelayExeIdent), die diese Fassungen nicht anfassen.

import (
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

const maxStandFile = 128 << 10

// ProxyStand: alles aus einem einzigen Stand. Pass und Ident sind geheim.
type ProxyStand struct {
	Proxy
	Pass, Ident string
	Files       map[string]string // Name → Inhalt, was da ist
}

// ReadProxyStand liest den Stand dieses Servers; root = "" am Server. os.ErrNotExist = kein Proxy.
func ReadProxyStand(root string) (ProxyStand, error) {
	return ReadProxyStandDir(rooted(root, ProxyDir))
}

var errMoved = errors.New("der Stand wurde gerade ersetzt")

// ReadProxyStandDir: wie ReadProxyStand aus einem anderen Ordner. Das Skript ersetzt immer den ganzen Ordner; gelesen wird deshalb nur
// aus dem einmal geöffneten. Sonst träfe ein altes Kennwort auf eine neue Adresse.
func ReadProxyStandDir(dir string) (s ProxyStand, err error) {
	for i := range 5 {
		if i > 0 {
			time.Sleep(20 * time.Millisecond)
		}
		if s, err = readStandOnce(dir); !errors.Is(err, errMoved) {
			break
		}
	}
	return s, err
}

func readStandOnce(dir string) (s ProxyStand, err error) {
	d, err := os.OpenRoot(dir)
	if err != nil {
		return s, err
	}
	defer d.Close()
	s.Files = map[string]string{}
	for _, n := range ProxyFiles {
		raw, err := readMax(d, n, maxStandFile)
		switch {
		case errors.Is(err, os.ErrNotExist):
		case errors.Is(err, errTooBig) && n == "conf": // Adresse und Benutzer stehen vorn: So bleibt der Proxy erkennbar und entfernbar
			s.Proxy, _ = ReadProxyConf(raw)
		case errors.Is(err, errTooBig):
		case err != nil:
			return ProxyStand{}, err
		default:
			s.Files[n] = string(raw)
		}
	}
	if standRead != nil {
		standRead()
	}
	was, err := d.Stat(".")
	if err != nil {
		return ProxyStand{}, err
	}
	if now, err := os.Stat(dir); err != nil || !os.SameFile(was, now) {
		return ProxyStand{}, errMoved
	}
	if conf, ok := s.Files["conf"]; ok {
		s.Proxy, _ = ReadProxyConf([]byte(conf))
		s.Ident = confIdent(conf)
	}
	if s.URL == "" {
		return s, os.ErrNotExist
	}
	s.Pass = s.Files["login"]
	return s, nil
}

var standRead func() // Tests

var errTooBig = errors.New("Datei zu groß")

func readMax(d *os.Root, name string, most int64) ([]byte, error) {
	f, err := d.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, most+1))
	if err == nil && int64(len(raw)) > most {
		return raw[:most], errTooBig
	}
	return raw, err
}

// IdentLost: Der Dienst gehört zu einem Stand mit eigenem Zertifikat, „conf“ nennt aber keines (abgeschnitten).
func (s ProxyStand) IdentLost() bool {
	return s.Cert == "" && strings.Contains(s.Files["unit"], "\nExecStart="+RelayExeIdent+" ")
}

// Secrets: Sind Kennwort und eigenes Zertifikat vollständig? Dieselbe Prüfung vor Standmeldung, Versand, Anwenden und Start des Vermittlers.
func (s ProxyStand) Secrets() error {
	if _, ok := s.Files["conf"]; !ok {
		return errors.New("conf unvollständig")
	}
	if _, ok := s.Files["login"]; !ok && s.User != "" {
		return errors.New("Kennwort fehlt")
	}
	if s.IdentLost() {
		return errors.New("Zertifikat fehlt")
	}
	return s.CheckIdent(s.Ident)
}

// Whole: Secrets, dazu alle Dateien für die Programme und ein Port für den Vermittler.
func (s ProxyStand) Whole() error {
	for _, n := range ProxyFiles {
		if _, ok := s.Files[n]; !ok && (!ProxyFileOptional(n) || n == "unit" && s.NeedsRelay()) {
			return errors.New(n + " fehlt")
		}
	}
	if s.NeedsRelay() && s.Port == 0 {
		return errors.New("Port fehlt")
	}
	return s.Secrets()
}

// confProxy: die Zeilen von „conf“. Der Ausweis steht in einer Zeile, „|“ statt Zeilenende.
func confProxy(p Proxy, ident string) string {
	own := ""
	if p.Cert != "" {
		own = "cert=" + p.Cert + "\nident=" + strings.ReplaceAll(ident, "\n", "|") + "\n"
	}
	return "url=" + p.URL + "\nuser=" + p.User + "\ndirect=" + strings.Join(p.Direct, " ") + "\nport=" + strconv.Itoa(p.Port) + "\nid=" + p.ID + "\n" + own
}

func confIdent(conf string) string {
	for line := range strings.SplitSeq(conf, "\n") {
		if v, ok := strings.CutPrefix(line, "ident="); ok {
			return strings.ReplaceAll(v, "|", "\n")
		}
	}
	return ""
}
