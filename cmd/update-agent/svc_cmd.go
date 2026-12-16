package main

// Zusatzdienste: der fertige Befehl zum Aktualisieren von Hand. Der Agent führt ihn NIE selbst aus – er baut ihn nur als
// Text für die Karte: genau für diesen Server, genau für die gemeldete Zielversion, ohne Platzhalter. Jeder Wert aus der
// Erkennung (Namen, Pfade, Image-Angaben) steht in einfachen Anführungszeichen; enthält ein Wert Steuerzeichen oder
// Zeilenumbrüche, wird der Befehl nicht gezeigt („Befehl nicht sicher darstellbar“). Zugangsdaten, Umgebungswerte und
// Config.Cmd kommen nie hinein.

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// svcCmdStep: ein Schritt der Anleitung. Cmd ist ein Befehl zum Kopieren; Text allein ist eine Anweisung (z. B. „ändere
// die Zeile …“).
type svcCmdStep struct {
	Label    string `json:"label"`
	Cmd      string `json:"cmd,omitempty"`
	Text     string `json:"text,omitempty"`
	Optional bool   `json:"optional,omitempty"`
	Manual   bool   `json:"manual,omitempty"` // Pflichtschritt von Hand (nicht kopierbar), vor den Befehlen darunter
}

const svcCmdUnsafe = "Befehl nicht sicher darstellbar"

// svcComposeHint: Ordner und Dateien des Befehls stammen aus den Angaben (Labels) des Containers.
const svcComposeHint = "Ordner und Dateien stammen aus den Angaben des Containers – vor dem Ausführen prüfen."

// svcQuoter setzt Werte in einfache Anführungszeichen. Steuerzeichen, Zeilenumbrüche und ungültiges UTF-8 machen den
// ganzen Befehl unbrauchbar (bad).
type svcQuoter struct{ bad bool }

func (q *svcQuoter) q(s string) string {
	if s == "" || !utf8.ValidString(s) {
		q.bad = true
		return "''"
	}
	for _, r := range s {
		if svcUnsafeRune(r) {
			q.bad = true
			return "''"
		}
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// svcUnsafeRune: Zeichen, die in einem angezeigten Befehl täuschen oder umbrechen können – Steuerzeichen (auch C1),
// Zeilen-/Absatztrenner, unsichtbare Zeichen (Zero-Width, Richtungsmarken, Bidi-Steuerung, BOM).
func svcUnsafeRune(r rune) bool {
	switch {
	case r < 0x20, r > 0x7e: // nur druckbares ASCII
		return true
	case r == 0x061C, r == 0x180E, r >= 0x200B && r <= 0x200F, r == 0x2028, r == 0x2029, r >= 0x202A && r <= 0x202E,
		r >= 0x2060 && r <= 0x206F, r == 0xFEFF, r >= 0xFFF9 && r <= 0xFFFB:
		return true
	}
	return false
}

// arg: ein Wert, der als Operand (Name, Image) hinter einem Befehl steht – darf nie mit „-“ beginnen, sonst läse der
// Befehl ihn als Option.
func (q *svcQuoter) arg(s string) string {
	if strings.HasPrefix(s, "-") {
		q.bad = true
		return "''"
	}
	return q.q(s)
}

var (
	svcVerStrictRe = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+){1,3}$`)
	svcFileSafeRe  = regexp.MustCompile(`[^a-z0-9._-]+`)
)

// svcMovingHint: Hinweis bei beweglichem Tag (gilt für Compose, Grafana und docker-run-Container).
func svcMovingHint(tag string) string {
	return "Der Tag ‚" + tag + "‘ ist beweglich: Das Image wird erst bei der Ausführung geladen – das kann ein neuerer Stand sein als der gemeldete."
}

// svcImageWithTag: die Image-Angabe mit neuem Tag (Text wie angelegt: die Registry bleibt, wie sie dort steht).
func svcImageWithTag(old, oldTag, newTag string) string {
	if oldTag != "" && strings.HasSuffix(old, ":"+oldTag) {
		return strings.TrimSuffix(old, ":"+oldTag) + ":" + newTag
	}
	if !strings.Contains(old[strings.LastIndex(old, "/")+1:], ":") { // ohne Tag angelegt („n8nio/n8n“)
		return old + ":" + newTag
	}
	return old
}

// svcSteps liefert die Schritte für einen Dienst mit neuer Version (target = Version bzw. „digest:…“ bei beweglichem
// Tag). Zweiter Wert: Grund, warum nichts angezeigt wird.
func (a *updateAgent) svcSteps(s svcService, target string) ([]svcCmdStep, string) {
	q := &svcQuoter{}
	moving := strings.HasPrefix(target, "digest:")
	if !moving && !svcTagNameRe.MatchString(target) {
		return nil, svcCmdUnsafe
	}
	var steps []svcCmdStep
	var errMsg string
	c := s.C
	switch s.Art {
	case svcArtBinary:
		if !svcVerStrictRe.MatchString(target) {
			return nil, svcCmdUnsafe
		}
		steps = []svcCmdStep{
			{Label: "Ollama auf Version " + target + " bringen und Dienst neu starten", Cmd: `( f="$(mktemp)" && trap 'rm -f "$f"' EXIT && curl --proto '=https' --proto-redir '=https' -fsSL -o "$f" https://ollama.com/install.sh && OLLAMA_VERSION=` + q.q(target) + ` sh "$f" && sudo systemctl restart ollama )`,
				Text: "Das ist der offizielle Weg des Herstellers (ollama.com). Das Installationsskript wird erst beim Ausführen geladen – das PDH hat es nicht geprüft und kann nicht wissen, ob es sich seit dieser Meldung geändert hat. Wer das nicht möchte, lädt Archiv und Prüfsumme von GitHub selbst und prüft sie. Es wird nur über https in eine Datei geladen und nur bei Erfolg ausgeführt (die Datei wird in jedem Fall wieder gelöscht); der Neustart folgt nur, wenn alles davor gelungen ist – scheitert ein Teil, endet der Befehl mit einem Fehler und Ollama bleibt, wie es war. Die Modelle bleiben erhalten. Das Skript fragt bei Bedarf nach dem sudo-Kennwort."},
			{Label: "Prüfen", Cmd: "ollama --version", Optional: true},
		}
	case svcArtCompose:
		if c.WorkingDir == "" || !strings.HasPrefix(c.WorkingDir, "/") || c.Project == "" || c.Service == "" {
			return nil, "Der Arbeitsordner des Compose-Projekts ist nicht bekannt – bitte von Hand nach dem Handbuch aktualisieren"
		}
		for _, f := range c.ConfigFiles {
			if !strings.HasPrefix(f, "/") {
				return nil, "Die Compose-Dateien sind nicht eindeutig bekannt – bitte von Hand nach dem Handbuch aktualisieren"
			}
		}
		// „--project-directory“ legt fest, wo Compose relative Pfade und die .env-Datei sucht; „--“ trennt den Dienstnamen
		// von den Optionen.
		cmp := "sudo docker compose -p " + q.arg(c.Project) + " --project-directory " + q.q(c.WorkingDir) + composeFiles(q, c)
		base := "cd " + q.q(c.WorkingDir) + " && " + cmp
		svc := q.arg(c.Service)
		if s.Script == svcScriptCodeBuild {
			if moving || !svcVerStrictRe.MatchString(target) {
				return nil, svcCmdUnsafe
			}
			steps = []svcCmdStep{
				{Label: "Zuerst: Dockerfile ansehen", Manual: true,
					Text: "Der Dienst muss in der Compose-Datei noch mit ‚build:‘ gebaut werden – steht dort inzwischen nur ‚image:‘, nimm diese Befehle nicht. Steht in der Dockerfile des Dienstes eine feste Version (‚FROM codercom/code-server:x.y.z‘), trage dort ‚" + target + "‘ ein – sonst bleibt die alte. Steht dort ‚:latest‘ oder kein Tag, ist nichts zu tun. Installiert die Dockerfile code-server selbst mit einem RUN-Befehl, hänge beim Bauen ‚--no-cache‘ an."},
				{Label: "code-server neu bauen und Dienst neu starten", Cmd: base + " build --pull -- " + svc + " && " + cmp + " up -d --no-deps -- " + svc,
					Text: svcComposeHint + " Das Image wird aus der Dockerfile des Dienstes neu gebaut; „--pull“ holt dabei das neueste Basis-Image. Welche Version dabei herauskommt, bestimmt die Dockerfile – prüfe sie danach. Der Neustart folgt nur, wenn das Bauen gelungen ist."},
				{Label: "Prüfen: Version muss " + target + " sein", Cmd: base + " exec -T " + svc + " code-server --version", Optional: true},
			}
			break
		}
		pull := svcCmdStep{Label: "Neues Image laden und Dienst neu starten", Cmd: base + " pull -- " + svc + " && " + cmp + " up -d --no-deps -- " + svc}
		pull.Text = svcComposeHint
		if moving {
			pull.Text += " " + svcMovingHint(s.Ref.Tag)
		} else {
			neu := svcImageWithTag(c.Image, s.Ref.Tag, target)
			files := "der Compose-Datei"
			if len(c.ConfigFiles) > 0 {
				files = "der Compose-Datei (" + strings.Join(c.ConfigFiles, " bzw. ") + ")"
			}
			// Die Datei ändert das PDH nicht, und der Wortlaut der Zeile ist nicht sicher bekannt (Variable, Anführungszeichen,
			// mehrere Dateien) – deshalb ein Pflichtschritt von Hand VOR dem Neuladen.
			steps = append(steps, svcCmdStep{Label: "Zuerst: neue Version eintragen", Manual: true,
				Text: "Pflicht, von Hand: Ändere in " + files + " beim Dienst " + c.Service + " die Zeile ‚image: " + c.Image + "‘ in ‚image: " + neu + "‘. Steht dort eine Variable (z. B. aus .env), ändere diese. Ohne diese Änderung lädt der Befehl darunter die alte Version wieder."})
		}
		steps = append(steps, pull, svcCmdStep{Label: "Prüfen", Cmd: base + " ps -- " + svc, Optional: true})
	case svcArtScript:
		repo := a.repoDir
		if repo == "" || !strings.HasPrefix(repo, "/") {
			return nil, "Der Ordner des PDH ist dem Update-Agenten nicht bekannt – bitte von Hand nach dem Handbuch aktualisieren"
		}
		cd := "cd " + q.q(repo) + " && "
		switch s.Script {
		case "grafana":
			img := c.Image
			if !moving {
				img = svcImageWithTag(c.Image, s.Ref.Tag, target)
			}
			grafText := "Das Installationsskript des PDH legt den Container mit dem Image " + img + " neu an. Kennwörter und Daten bleiben. Die Version gilt nur für diesen Lauf – ein späteres Installieren ohne diese Angabe nimmt wieder die Vorgabe des PDH."
			if moving {
				grafText += " " + svcMovingHint(s.Ref.Tag)
			}
			steps = append(steps, svcCmdStep{Label: "Grafana mit dem neuen Image neu einrichten",
				Cmd:  cd + "sudo env PDH_GRAFANA_IMAGE=" + q.q(img) + " bash scripts/install-grafana.sh",
				Text: grafText})
		case "codeserver":
			if moving || !svcVerStrictRe.MatchString(target) {
				return nil, svcCmdUnsafe
			}
			from := "^FROM codercom/code-server:[0-9.]* AS codeserver"
			// EIN Befehl: jeder Teil läuft nur, wenn der davor gelungen ist; vor dem Start prüft er, dass das gebaute Image die
			// Zielversion meldet (exakter Vergleich des ersten Feldes von code-server --version), bevor das Skript startet.
			steps = append(steps,
				svcCmdStep{Label: "code-server auf Version " + target + " bringen",
					Cmd: cd + "grep -q " + q.q(from) + " Dockerfile && sudo sed -i " + q.q("s|"+from+"|FROM codercom/code-server:"+target+" AS codeserver|") + " Dockerfile" +
						" && grep -q " + q.q("^FROM codercom/code-server:"+target+" AS codeserver") + " Dockerfile" +
						" && sudo docker build -q --target codeserver -t pdh-codeserver:pruefung . >/dev/null" +
						" && v=\"$(sudo docker run --rm --entrypoint code-server pdh-codeserver:pruefung --version)\" && f=\"$(printf '%s\\n' \"$v\" | awk 'NR==1{print $1}')\" && [ \"$f\" = " + q.q(target) + " ]",
					Text: "Ändert die Zeile ‚FROM codercom/code-server:… AS codeserver‘ in der Datei Dockerfile des PDH-Ordners, baut ein Prüf-Abbild und vergleicht VOR dem Start genau die Version: Das erste Feld von code-server --version muss " + target + " sein (dafür läuft kurz ein Wegwerf-Container). Der Exit-Code von docker run geht nicht verloren (erst die Zuweisung, dann das erste Feld, auch bei Tabulatoren); jeder Teil läuft nur, wenn der davor gelungen ist. Findet er die Zeile im Dockerfile nicht oder stimmt die Version nicht, endet er mit einem Fehler und das laufende code-server bleibt unberührt. Ein späteres PDH-Update kann die Zeile wieder auf die Vorgabe des PDH setzen."},
				svcCmdStep{Label: "Dann: code-server neu starten", Cmd: cd + "sudo bash scripts/install-code-server.sh",
					Text: "Erst ausführen, wenn der Schritt davor ohne Fehler endete. Das Skript baut aus derselben Dockerfile (der Zwischenspeicher macht das schnell) und startet code-server neu; es behält den Port und die Einstellungen, Volume pdh_codeserver. Es nutzt nicht das Abbild des Prüfschritts, sondern baut ein eigenes aus derselben Datei – ändere die Dockerfile deshalb zwischen den beiden Schritten nicht. Die Daten liegen im Volume und bleiben erhalten; sichere sie vorher nach dem Handbuch."},
				svcCmdStep{Label: "Falls ein PDH-Update wegen der geänderten Datei Dockerfile meldet", Cmd: cd + "sudo git checkout -- Dockerfile", Optional: true})
		default:
			return nil, "Für diesen Dienst gibt es keinen fertigen Befehl – bitte nach dem Handbuch aktualisieren"
		}
	default: // docker run o. Ä.
		img := c.Image
		if !moving {
			img = svcImageWithTag(c.Image, s.Ref.Tag, target)
		}
		steps = []svcCmdStep{
			{Label: "Neues Image laden", Cmd: "sudo docker pull -- " + q.arg(img), Text: func() string {
				if moving {
					return svcMovingHint(s.Ref.Tag)
				}
				return ""
			}()},
			{Label: "Container neu anlegen",
				Text: "Der Container ‚" + c.Name + "‘ wurde nicht mit Docker Compose angelegt. Das PDH kennt die Optionen seines Aufrufs (Ports, Ordner, Umgebung) nicht – lege ihn mit denselben Optionen neu an, nur mit dem neuen Image."},
		}
	}
	if q.bad {
		return nil, svcCmdUnsafe
	}
	return steps, errMsg
}

// composeFiles: die „-f“-Angaben des Projekts (für den zweiten Aufruf einer Befehlsfolge).
func composeFiles(q *svcQuoter, c svcContainer) string {
	var b strings.Builder
	for _, f := range c.ConfigFiles {
		b.WriteString(" -f " + q.q(f))
	}
	return b.String()
}
