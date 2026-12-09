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
}

const svcCmdUnsafe = "Befehl nicht sicher darstellbar"

// svcQuoter setzt Werte in einfache Anführungszeichen. Steuerzeichen, Zeilenumbrüche und ungültiges UTF-8 machen den
// ganzen Befehl unbrauchbar (bad).
type svcQuoter struct{ bad bool }

func (q *svcQuoter) q(s string) string {
	if s == "" || !utf8.ValidString(s) {
		q.bad = true
		return "''"
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == 0x85 || r == 0x2028 || r == 0x2029 {
			q.bad = true
			return "''"
		}
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

var (
	svcVerStrictRe = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+){1,3}$`)
	svcFileSafeRe  = regexp.MustCompile(`[^a-z0-9._-]+`)
)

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

// svcSaveMounts: beschreibbare Ordner und Volumes, die in der Sicherung stehen; die übrigen beschreibbaren nennt der
// zweite Wert (Hinweis).
func svcSaveMounts(c svcContainer, repoDir string) (save []string, skipped []string) {
	for _, m := range c.Mounts {
		if !m.RW || m.Dest == "/var/run/docker.sock" || strings.HasSuffix(m.Source, ".sock") {
			continue
		}
		if m.Type != "volume" && m.Type != "bind" {
			skipped = append(skipped, m.Dest)
			continue
		}
		if !svcCleanAbs(m.Source) || m.Source == "/" {
			skipped = append(skipped, m.Dest)
			continue
		}
		big := false
		for _, bad := range []string{"/etc", "/usr", "/var", "/home", "/root", "/run", "/proc", "/sys", "/dev", "/opt", "/boot", "/bin", "/lib"} {
			if m.Source == bad {
				big = true
			}
		}
		if big {
			skipped = append(skipped, m.Dest)
			continue
		}
		if repoDir != "" && (m.Source == repoDir || strings.HasPrefix(repoDir, m.Source+"/")) {
			continue // das PDH selbst gehört nicht in die Sicherung eines Zusatzdienstes
		}
		save = append(save, m.Source)
	}
	return save, skipped
}

// svcBackupStep: Sicherung der Daten als tar (optional). stopCmd hält den Dienst vorher an; das Update startet ihn wieder.
func (a *updateAgent) svcBackupStep(q *svcQuoter, c svcContainer, stopCmd string) svcCmdStep {
	save, skipped := svcSaveMounts(c, a.repoDir)
	st := svcCmdStep{Label: "Sicherung der Daten (empfohlen)", Optional: true}
	if len(save) == 0 {
		st.Text = "Der Dienst hat keine beschreibbaren Ordner oder Volumes, die sich sichern lassen – eine Sicherung ist nicht nötig."
		return st
	}
	name := svcFileSafeRe.ReplaceAllString(strings.ToLower(c.Name), "-")
	if name == "" || strings.Trim(name, "-.") == "" {
		name = "dienst"
	}
	parts := []string{stopCmd, "sudo tar -czf " + q.q("/var/backups/pdh-svc-"+name+"-") + `"$(date +%F)"` + q.q(".tar.gz") + " -C /"}
	for _, p := range save {
		parts[1] += " " + q.q(strings.TrimPrefix(p, "/"))
	}
	st.Cmd = strings.Join(parts, " && ")
	st.Text = "Hält den Dienst an und packt seine Daten nach /var/backups. Das Update unten startet den Dienst wieder."
	if len(skipped) > 0 {
		st.Text += " Nicht gesichert (zu groß oder nicht eindeutig): " + strings.Join(skipped, ", ") + "."
	}
	return st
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
			{Label: "Ollama auf Version " + target + " bringen", Cmd: "curl -fsSL https://ollama.com/install.sh | OLLAMA_VERSION=" + q.q(target) + " sh",
				Text: "Das ist der offizielle Weg des Herstellers (ollama.com). Die Modelle bleiben erhalten. Das Skript fragt bei Bedarf nach dem sudo-Kennwort."},
			{Label: "Dienst neu starten", Cmd: "sudo systemctl restart ollama"},
			{Label: "Prüfen", Cmd: "ollama --version", Optional: true},
		}
	case svcArtCompose:
		if c.WorkingDir == "" || !strings.HasPrefix(c.WorkingDir, "/") || c.Project == "" || c.Service == "" {
			return nil, "Der Arbeitsordner des Compose-Projekts ist nicht bekannt – bitte von Hand nach dem Handbuch aktualisieren"
		}
		base := "cd " + q.q(c.WorkingDir) + " && sudo docker compose -p " + q.q(c.Project)
		for _, f := range c.ConfigFiles {
			if !strings.HasPrefix(f, "/") {
				return nil, "Die Compose-Dateien sind nicht eindeutig bekannt – bitte von Hand nach dem Handbuch aktualisieren"
			}
			base += " -f " + q.q(f)
		}
		svc := q.q(c.Service)
		steps = append(steps, a.svcBackupStep(q, c, base+" stop "+svc))
		if moving {
			steps = append(steps, svcCmdStep{Label: "Neue Version eintragen",
				Text: "Nicht nötig: das Image " + c.Image + " ist ein beweglicher Tag, ‚pull‘ holt den neuen Stand."})
		} else {
			neu := svcImageWithTag(c.Image, s.Ref.Tag, target)
			files := "der Compose-Datei"
			if len(c.ConfigFiles) > 0 {
				files = "der Compose-Datei (" + strings.Join(c.ConfigFiles, " bzw. ") + ")"
			}
			steps = append(steps, svcCmdStep{Label: "Neue Version eintragen",
				Text: "Ändere in " + files + " beim Dienst " + c.Service + " die Zeile ‚image: " + c.Image + "‘ in ‚image: " + neu + "‘. Steht dort eine Variable (z. B. aus .env), ändere diese."})
		}
		steps = append(steps,
			svcCmdStep{Label: "Neues Image laden und Dienst neu starten", Cmd: base + " pull " + svc + " && sudo docker compose -p " + q.q(c.Project) + composeFiles(q, c) + " up -d " + svc},
			svcCmdStep{Label: "Prüfen", Cmd: base + " ps " + svc, Optional: true})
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
			steps = append(steps, a.svcBackupStep(q, c, "sudo docker stop "+q.q(c.Name)))
			steps = append(steps, svcCmdStep{Label: "Grafana mit dem neuen Image neu einrichten",
				Cmd:  cd + "sudo env PDH_GRAFANA_IMAGE=" + q.q(img) + " bash scripts/install-grafana.sh",
				Text: "Das Installationsskript des PDH legt den Container mit dem Image " + img + " neu an. Kennwörter und Daten bleiben. Die Version gilt nur für diesen Lauf – ein späteres Installieren ohne diese Angabe nimmt wieder die Vorgabe des PDH."})
		case "codeserver":
			if moving || !svcVerStrictRe.MatchString(target) {
				return nil, svcCmdUnsafe
			}
			steps = append(steps, a.svcBackupStep(q, c, "sudo docker stop "+q.q(c.Name)))
			steps = append(steps,
				svcCmdStep{Label: "Version im Dockerfile eintragen",
					Cmd:  cd + "sudo sed -i " + q.q("s|^FROM codercom/code-server:[0-9.]* AS codeserver|FROM codercom/code-server:"+target+" AS codeserver|") + " Dockerfile",
					Text: "Ändert nur die Zeile ‚FROM codercom/code-server:… AS codeserver‘ in der Datei Dockerfile des PDH-Ordners. Ein späteres PDH-Update kann diese Zeile wieder auf die Vorgabe des PDH setzen."},
				svcCmdStep{Label: "code-server neu bauen und starten", Cmd: cd + "sudo bash scripts/install-code-server.sh",
					Text: "Das Skript behält den bisherigen Port und die Einstellungen (Volume pdh_codeserver)."},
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
			{Label: "Neues Image laden", Cmd: "sudo docker pull " + q.q(img)},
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
