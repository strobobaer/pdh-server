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
	"Die Verbindung zum Proxy läuft nicht, wie schon vor der Änderung.",
	"Bitte am Server noch einmal aufrufen:",
	"Seit über 24 Stunden gelingt das nicht. Updates und Sicherungen starten wieder; bitte am Server nachsehen.",
	"Ein Dienst ist nicht neu gestartet.",
	"Die Rücknahme läuft.",

	"Der Server wartet mit dem Neustart, bis ein laufender Auftrag fertig ist.",
	"Es läuft schon eine Änderung am Internetzugang.",
	"Eine Änderung wartet noch auf Bestätigung.",
	"Bitte gleich noch einmal.",

	"Das Eintragen ist gescheitert.",
	"Die Verbindung zum Proxy startet auf diesem Server nicht (z. B. in einem LXC-Container).",
	"Das Anwenden wurde unterbrochen (z. B. durch einen Neustart des Servers).",
	"Der Zustand ließ sich nicht speichern.",
	"Die Uhr des Servers wurde zurückgestellt.",
	"Die Änderung wurde nicht rechtzeitig bestätigt.",
	"Die Änderung wurde von Hand zurückgenommen.",
	"Die Änderung wurde zurückgenommen.",
	"Alle Stammzertifikate und der Proxy des PDH wurden entfernt.",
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
	"Bis dahin lädt es womöglich keine neuen Abbilder.",
	"Nextcloud benutzt noch die bisherige Einstellung für den Proxy.",
	"Nextcloud hat schon einen eigenen Proxy eingetragen, dort ändert das PDH nichts.",

	"Der Wecker für den Rückweg ließ sich nicht stellen.",
	"Auf dem Server fehlt das Paket „ca-certificates“.",
	"Der Auftrag ist unvollständig.",
	"Der Update-Agent wurde nicht gefunden.",
	"Die Prüfung vor dem Anwenden ist gescheitert.",
	"Die Sicherung ist gescheitert.",
	"Der Verbund wurde gerade erst eingerichtet. Bitte noch einmal versuchen.",
	"Ein Zertifikat oder eine Angabe zum Proxy ist unbrauchbar.",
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
	"Dieser Server gehört zu keinem Verbund.",
	"Nextcloud ließ sich nicht abgleichen.",
	"Der Ausfallschutz antwortet nicht. Bitte zuerst am Server nachsehen: systemctl status pdh-ha",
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
	"Im Docker-Testsystem lassen sich weder Zertifikate noch ein Proxy eintragen",
	"Am Server ist schon ein Proxy von Hand eingetragen. Das PDH ändert daran nichts. Bitte die genannten Stellen am Server bereinigen, dann lässt er sich hier eintragen.",
	"Die geprüften Angaben gelten nicht mehr. Bitte noch einmal prüfen.",
	"Diese Adresse gehört dem PDH selbst. Bitte die Adresse des Proxys eintragen.",
	"Bitte das Kennwort eintragen. Das gespeicherte gilt nur für die bisherige Adresse und den bisherigen Benutzer.",
	"Das gespeicherte Kennwort ist nicht lesbar. Bitte neu eintragen.",
	"Diese Angaben sind schon eingetragen.",
	"Das eigene Zertifikat gilt nur für die bisherige Adresse. Bitte die Datei noch einmal wählen oder „Eigenes Zertifikat entfernen“ ankreuzen.",
	"Das gespeicherte Zertifikat ist nicht lesbar. Bitte die Datei noch einmal wählen.",
	"Ein eigenes Zertifikat geht nur mit einem Proxy, dessen Adresse mit https:// beginnt. Bei http:// kann sich der Server nicht damit ausweisen.",
	"Es ist kein Proxy eingetragen",
	"Für die Verbindung zum Proxy ist kein Port frei (3129 bis 3148).",
	"Die Angaben zum Proxy sind am Server nicht lesbar.",
	"Mehr als 10 Stammzertifikate nebeneinander nimmt das PDH nicht an. Bitte zuerst ein altes entfernen.",

	// Verbund (cmd/pdh-ha/inet_job.go)
	"Am anderen Server nicht angewendet:",
	"An diesem Server nicht angewendet:",
	"Beide Server behalten den vorigen Stand.",
	"Der andere Server hat noch eine ältere Version des PDH. Bitte zuerst dort das Update einspielen.",
	"Der andere Server ist nicht erreichbar.",
	"Der andere Server ist nicht rechtzeitig fertig geworden.",
	"Dieser Server ist nicht rechtzeitig fertig geworden.",
	"Der Ausfallschutz wurde neu gestartet.",
	"Die Rollen im Verbund haben gewechselt. Jeder Server nimmt eine unbestätigte Änderung von selbst zurück.",
	"An diesem Server gilt die Änderung. Am anderen Server fehlt sie noch und wird nachgeholt.",
	"An diesem Server gilt die Änderung. Der andere Server hat sie zurückgenommen:",
	"Der andere Server hat jetzt denselben Stand.",
	"Der aktive Server ist während der Änderung ausgefallen. Sie gilt jetzt an keinem der beiden Server, bitte neu eintragen.",
	"An diesem Server ist nicht alles eingetragen, was hinterlegt ist. Bitte zuerst die Rollen tauschen und dann angleichen.",
	"Die Einrichtung des Verbunds ist an diesem Server nicht lesbar.",
	"Die Rollen im Verbund haben gewechselt.",
	"Der Verbund ist gerade nicht bereit:",
	"Ein PDH-Update läuft – bitte danach erneut versuchen",
	"Die Angaben zum Internetzugang sind am Server nicht lesbar.",
	"Der Auftrag ließ sich nicht speichern.",
	"Beide Server haben schon denselben Stand.",
	"Der Update-Agent antwortet nicht.",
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
