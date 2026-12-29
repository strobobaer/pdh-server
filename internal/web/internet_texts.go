package web

import (
	"slices"
	"strings"
)

// inetAgentTexts: Sätze, die der Update-Agent und das Skript pdh-internet melden (cmd/update-agent/internet.go,
// internet_script.sh). Sie kommen auf Deutsch an und werden hier für die Anzeige übersetzt; fehlt einer, bleibt er deutsch
// (TestInetAgentTextsKnown). „: “ am Ende: Danach stehen Rechnernamen.
var inetAgentTexts = []string{
	"Es wurde nichts geändert.",
	"Der vorige Stand ließ sich noch nicht herstellen.",
	"Der Neustart steht noch aus, ein Auftrag läuft.",
	"Der Zustand ließ sich nicht speichern (Datenträger voll?).",
	"Der Server versucht es weiter.",
	"Bitte am Server noch einmal aufrufen:",
	"Seit über 24 Stunden gelingt das nicht. Updates und Sicherungen starten wieder; bitte am Server nachsehen.",
	"Ein Dienst ist nicht neu gestartet.",
	"Die Rücknahme läuft.",

	"Der Server wartet mit dem Neustart, bis ein laufender Auftrag fertig ist.",
	"Es läuft schon eine Änderung am Internetzugang.",
	"Eine Änderung wartet noch auf Bestätigung.",
	"Bitte gleich noch einmal.",

	"Das Eintragen ist gescheitert.",
	"Das Anwenden wurde unterbrochen (z. B. durch einen Neustart des Servers).",
	"Der Zustand ließ sich nicht speichern.",
	"Die Uhr des Servers wurde zurückgestellt.",
	"Die Änderung wurde nicht rechtzeitig bestätigt.",
	"Die Änderung wurde von Hand zurückgenommen.",
	"Die Änderung wurde zurückgenommen.",
	"Alle Stammzertifikate des PDH wurden entfernt.",
	"Docker ist nach der Änderung nicht mehr gestartet.",
	"Nach dem Neustart antwortet ein Dienst nicht.",
	"Nach der Änderung war weniger erreichbar als vorher:",
	"Prüfung gescheitert",

	"Docker ist nicht neu gestartet.",
	"Docker übernimmt das erst mit seinem nächsten Neustart.",
	"Die Datei 45-pdh-internet.conf stammt nicht vom PDH und bleibt unverändert.",
	"Nextcloud vertraut dem Zertifikat noch.",
	"Nextcloud: Das Verzeichnis gehört root oder ist eine Verknüpfung, dort ändert das PDH nichts.",
	"Nextcloud: Der Ordner über dem Verzeichnis gehört nicht root, dort ändert das PDH nichts.",
	"Der Server versucht es noch etwa einen Tag lang weiter.",
	"Ein entferntes Zertifikat gilt weiter, weil es am Server noch an anderer Stelle eingetragen ist.",
	"Nextcloud antwortet nicht: Dort ist die Änderung nicht eingetragen.",
	"Nextcloud: Das Zertifikat wurde nicht angenommen.",

	"Der Wecker für den Rückweg ließ sich nicht stellen.",
	"Auf dem Server fehlt das Paket „ca-certificates“.",
	"Der Auftrag ist unvollständig.",
	"Der Update-Agent wurde nicht gefunden.",
	"Die Prüfung vor dem Anwenden ist gescheitert.",
	"Die Sicherung ist gescheitert.",
	"Dieser Server gehört zu einem Verbund. Stammzertifikate lassen sich dort noch nicht eintragen.",
	"Ein Zertifikat ist unbrauchbar.",
	"Kein Platz für die Sicherung.",
	"/usr/local/sbin/pdh-internet ist nicht beschreibbar.",

	"Die Frist ist abgelaufen, die Änderung wird zurückgenommen.",
	"Die Änderung wird gerade angewendet oder zurückgenommen. Bitte gleich noch einmal.",
	"Diese Änderung wartet nicht mehr auf Bestätigung.",
	"Das Anwenden ließ sich nicht starten.",
	"Das Bestätigen ist gescheitert – bitte noch einmal versuchen",
	"Die Prüfung ist am Server gescheitert – bitte noch einmal versuchen",
	"Die Rücknahme ließ sich nicht starten. Ohne Bestätigung nimmt der Server die Änderung nach Ablauf der Frist selbst zurück.",
	"Die Zertifikate passen nicht zum verglichenen Fingerabdruck.",
	"Dieser Server gehört zu einem Verbund. Stammzertifikate lassen sich dort noch nicht eintragen – „Verbindung prüfen“ und die Freigabeliste gehen.",
	"Nextcloud wird gerade aktualisiert – bitte danach erneut versuchen",
	"Eine Sicherung läuft gerade – bitte danach erneut versuchen",
	"Der Zwischenspeicher (Valkey) wird gerade eingerichtet – bitte danach erneut versuchen",
	"Der Ausfallschutz wird gerade eingerichtet – bitte danach erneut versuchen",
	"Dieses Zertifikat ist nicht eingetragen",
	"Dieses Zertifikat ist schon eingetragen",
	"Eine Änderung am Internetzugang läuft gerade – bitte kurz warten",
	"Eine Änderung am Internetzugang wartet noch auf Bestätigung",
	"Eine Rücknahme am Internetzugang ist noch nicht fertig",
	"Es wartet keine Änderung auf Bestätigung",
	"Im Docker-Testsystem lassen sich keine Zertifikate eintragen",
	"Mehr als 10 Stammzertifikate nebeneinander nimmt das PDH nicht an. Bitte zuerst ein altes entfernen.",
}

// inetAgentText übersetzt eine Meldung aus einem oder mehreren dieser Sätze.
func inetAgentText(lang, s string) string {
	if lang == defaultLang || s == "" {
		return s
	}
	for _, t := range inetTextsLongFirst {
		if strings.Contains(s, t) {
			s = strings.ReplaceAll(s, t, tr(lang, t))
		}
	}
	return s
}

// die längsten zuerst: „… ließ sich nicht speichern“ darf keinen längeren Satz zerteilen
var inetTextsLongFirst = func() []string {
	l := slices.Clone(inetAgentTexts)
	slices.SortStableFunc(l, func(a, b string) int { return len(b) - len(a) })
	return l
}()
