package main

// Eigene Umgebungsdatei des Update-Agenten (Sicherheitspaket 3).
//
// Der Agent läuft als root. Früher lud seine systemd-Einheit die .env des PDH (EnvironmentFile=<Ordner>/.env) –
// eine Datei, die der Dienstbenutzer des PDH selbst schreibt: Wer sie ändert (z. B. LD_PRELOAD, PATH, GOCACHE, die
// Datenbank-Zugangsdaten), steuert damit einen root-Prozess. Jetzt liest die Einheit /etc/pdh/update-agent.env
// (root:root, 0600, angelegt von install-update-agent.sh) und meldet das mit PDH_UPDATE_AGENT_ENV. Ist die Datei
// vertrauenswürdig, liest der Agent nichts mehr aus der .env des PDH – außer drei unkritischen, geprüften Werten
// (Update-Zweig, Adresse und Port des PDH für die Gesundheitsprüfung). Fehlt sie (ältere Einrichtung), läuft der Agent
// wie bisher weiter und warnt laut im Protokoll, damit das erste Update mit dem alten Skript nicht bricht.

import (
	"log"
	"os"
	"strings"
)

// agentEnvKeysFromPDH sind die einzigen Werte, die ein vertrauenswürdig eingerichteter Agent weiter aus der .env des PDH
// liest. Alle drei werden vor der Verwendung geprüft (Zweigname, Adresse, Port) und können keinen Prozess steuern.
var agentEnvKeysFromPDH = map[string]bool{
	"PDH_UPDATE_BRANCH": true,
	"PDH_SERVER_HOST":   true,
	"PDH_SERVER_PORT":   true,
}

// agentEnvTrusted prüft die Umgebungsdatei des Agenten: normale Datei (kein Link), root als Besitzer, nur root darf
// lesen und schreiben. Liefert den Grund, wenn nicht.
func agentEnvTrusted(path string) (bool, string) {
	fi, err := os.Lstat(path)
	if err != nil {
		return false, "nicht lesbar: " + err.Error()
	}
	if !fi.Mode().IsRegular() {
		return false, "keine normale Datei (symbolischer Link?)"
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return false, "Rechte " + fi.Mode().Perm().String() + " – erlaubt ist nur 0600"
	}
	if !ownedByRoot(fi) {
		return false, "gehört nicht root"
	}
	return true, ""
}

// setupAgentEnv wertet beim Start aus, ob der Agent seine eigene Datei nutzt. Gibt true zurück, wenn ja.
// Nur als root im systemd-Betrieb sinnvoll; sonst (Docker, Tests) bleibt alles wie bisher.
func setupAgentEnv(mode string) bool {
	if mode != "systemd" || os.Geteuid() != 0 {
		return false
	}
	path := strings.TrimSpace(os.Getenv("PDH_UPDATE_AGENT_ENV"))
	if path == "" {
		log.Printf("WARNUNG (Sicherheit): Der Update-Agent läuft als root und liest noch die .env des PDH (PDH_UPDATE_AGENT_ENV nicht gesetzt). " +
			"Bitte einmalig auf dem Server im PDH-Ordner ausführen: sudo ./install-update-agent.sh – das legt /etc/pdh/update-agent.env an.")
		return false
	}
	ok, why := agentEnvTrusted(path)
	if !ok {
		log.Printf("WARNUNG (Sicherheit): %s ist nicht vertrauenswürdig (%s) – der Agent liest weiter die .env des PDH. "+
			"Bitte sudo ./install-update-agent.sh erneut ausführen.", path, why)
		return false
	}
	log.Printf("Update-Agent: Umgebung aus %s (root:root, 0600); die .env des PDH wird nur für Update-Zweig und PDH-Adresse gelesen.", path)
	return true
}
