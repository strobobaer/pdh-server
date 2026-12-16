# InfluxDB: Messwerte schreiben und lesen – Entwurf

Stand 16.12.2026. Status: **Vorschlag, noch nicht bestätigt.** Entschieden vom Anwender: InfluxDB läuft
auf einem zweiten Server, den er selbst einrichtet („es sollte einfach nur vorbereitet sein“);
**beides, mit dem Schreiben zuerst**. Früher festgelegt (22.11.2026): alle Versionen (1.x InfluxQL,
2.x Flux, 3.x SQL).

## 1. Ziel und Bestand

Das PDH soll Messwerte minütlich zusätzlich in eine InfluxDB schreiben (Teil 1) und später daraus
lesen (Teil 2). Es installiert und verwaltet die InfluxDB nicht. Ohne InfluxDB ändert sich nichts.

Weiter benutzt wird:

- **Zuordnungen** unter Import/Export (MQTT, OPC UA, Modbus, SQL, Web, Excel/CSV, berechnete Werte):
  jede hält den letzten Wert und dessen Zeit.
- **Export-Verbindungen:** InfluxDB wird eine neue Art davon – mit „Testen“, Ein/Aus, verschlüsselten
  Zugangsdaten (Token bzw. Kennwort gehen nie in den Browser) und den vorhandenen Rechten.
- **Abfragen mit Intervall** (Teil 2): kein eigener Abrufdienst.

**Wichtig:** Nur MQTT empfängt laufend. OPC UA und Modbus liefern nur dann jede Minute neue Werte, wenn
an der Verbindung eine **Abfrage mit Intervall 1 Minute** eingerichtet ist (Web/REST: Abruf-Intervall).
Ohne sie steht in InfluxDB nichts Neues. Die Verbindungsseite weist darauf hin.

## 2. Teil 1 – Schreiben

### So geht's

1. InfluxDB auf dem zweiten Server einrichten (Abschnitt 5).
2. Unter Export eine Verbindung „InfluxDB“ anlegen: Version, Adresse, Ziel (Datenbank bzw.
   Organisation und Bucket), Token oder Benutzer und Kennwort. „Testen“.
3. Wählen, welche Werte geschrieben werden: **ganze Import-Verbindungen** (neue Zuordnungen kommen von
   selbst dazu), einzelne Zuordnungen lassen sich ab- oder dazuwählen.
4. Einschalten.

### Was geschrieben wird

- Einmal je Minute: je ausgewählter Zuordnung der letzte Wert, **wenn seit dem vorigen Lauf einer
  eingetroffen ist**, mit dem Zeitpunkt des Empfangs. Das PDH erfindet keine Werte; Lücken füllt bei
  Bedarf die Anzeige („letzten Wert halten“).
- Es ist kein Verlauf im Sekundentakt: Kommen in einer Minute mehrere Werte, zählt der letzte.
- Zahlen (auch mit Komma) als Zahl, Ja/Nein als 1/0, alles andere als Text in einem eigenen Feld.
- Jeder Punkt trägt die feste Kennung der Zuordnung, dazu Bezeichnung, Anlagenpfad und Verbindung zum
  Filtern. Nach Umbenennen oder Verschieben beginnt für die neuen Namen eine neue Reihe; über die
  Kennung bleibt alles zusammen.

### Sicher und ohne Störung

- Der Minutenlauf **liest nur** die gespeicherten Werte. In die Werteübernahme (`storeMappingValue`)
  wird nichts eingehängt – eine langsame oder ausgefallene InfluxDB kann sie nicht aufhalten.
- **Puffer:** Die Punkte liegen in der PDH-Datenbank, bis InfluxDB sie angenommen hat, und werden nach
  einem Ausfall nachgeliefert. Grenze 7 Tage bzw. 2 Millionen Punkte; darüber fallen die ältesten weg
  und werden gezählt. (Zum Vergleich: 500 Werte je Minute sind rund 720 000 Punkte am Tag.)
- **Spiegel und Wartung:** Es schreibt nur der aktive Server. Wird nach einem Rollentausch etwas
  doppelt gesendet, überschreibt InfluxDB den gleichen Punkt; es entsteht kein zweiter.
- **Netz:** Das Ziel im Firmennetz ist erlaubt, wie bei den Datenbank-Verbindungen (der Schutz der
  Bildsuche, der interne Adressen sperrt, passt hier nicht). Weg direkt, VPN oder Datennetz;
  Weiterleitungen werden nicht befolgt, damit das Token nirgends sonst landet; Zeitlimit je Aufruf.
- **Zustand** an der Verbindung: letzter erfolgreicher Lauf, wartende und verworfene Punkte, letzter
  Fehler in Klartext.

## 3. Teil 2 – Lesen

- InfluxDB als Verbindungsart im **Import**: Messungen und Felder ansehen, Abfrage (InfluxQL, Flux oder
  SQL) speichern, Spalte einer Anlage zuordnen, Intervall wählen.
- Damit funktionieren ohne weitere Änderung: berechnete Werte, Export und die **Messwert-Quelle** an der
  Anlage (0.82.212, Branch `feature/messwert-quelle`; dort schon so vorgesehen).
- Alte Werte gelten nicht als neu: Übernommen wird ein Punkt nur, wenn er jünger als der zuletzt
  übernommene und höchstens eine Stunde alt ist. Sonst bliebe eine stille Quelle scheinbar aktiv.
- Nur lesen: Abfragen, die schreiben oder löschen können, werden abgelehnt. Dazu ein Zugang mit reinem
  Leserecht empfehlen (bei 3 Core nach heutigem Stand unsicher, siehe Abschnitt 5).

## 4. Rechte

Kein neues Recht. Schreiben: Export ansehen bzw. verwalten (`export.read`, `export.write`). Lesen:
`import.read`, `import.write`; Messwert-Quelle wie dort beschrieben. InfluxDB kennt keine Abteilungen:
Wer dort Zugang hat, sieht alles, was das PDH hinschreibt.

## 5. Was du auf dem zweiten Server tust

Für alle Versionen: Version fest wählen (bei Docker **nie** `latest` – die Marke soll laut Hersteller
auf 3 Core umgestellt worden sein), Datenträger und Datensicherung vorsehen, Uhr per NTP, HTTPS
einrichten, Port nur für **beide** PDH-Server (und Grafana) freigeben. Zugangsdaten trägst du selbst im
PDH ein.

**2.x (empfohlen), Port 8086**

1. Paket `influxdb2` aus der InfluxData-Paketquelle installieren
   ([Anleitung](https://docs.influxdata.com/influxdb/v2/install/)), Dienst `influxdb` starten.
2. Weboberfläche öffnen, Ersteinrichtung: Benutzer, Organisation, Bucket `pdh`, Aufbewahrung.
3. Unter „API Tokens“ ein Token anlegen, das nur in den Bucket `pdh` **schreiben** darf; für Teil 2 und
   Grafana ein zweites nur zum **Lesen**. Token sofort notieren, es wird nicht wieder angezeigt.

**3.x Core, Port 8181**

1. Paket `influxdb3-core` installieren
   ([Anleitung](https://docs.influxdata.com/influxdb3/core/install/)), Dienst starten.
2. `influxdb3 create token --admin`, dann `influxdb3 create database pdh` (Befehle beim Einrichten
   gegen die Anleitung prüfen).
3. Unsicher: Ob Core Token mit eingeschränkten Rechten anbietet, war nicht zu klären; dokumentiert sind
   Administrator-Token.

**1.x, Port 8086** – nur, wenn schon vorhanden: in der Konfiguration die Anmeldung einschalten
(`auth-enabled = true`), Datenbank `pdh` und einen Benutzer mit Schreibrecht anlegen.

## 6. Bewusst nicht dabei

- Keine Installation, Aktualisierung oder Sicherung der InfluxDB durch das PDH.
- Keine Grafana-Datenquelle und keine fertigen Dashboards (vorhanden ist nur die Quelle auf die
  PDH-Datenbank; InfluxDB legst du in Grafana selbst an).
- Kein Nachfüllen früherer Werte; die berechneten Minutenwerte der Energie-Messstellen erst bei Bedarf.
- Kein Sekundentakt, kein Löschen oder Ändern von Daten in InfluxDB.

## 7. Teilpakete

1. **Schreiben** (1.x, 2.x, 3.x – alle nehmen dasselbe Zeilenformat an): Verbindung, Auswahl,
   Minutenlauf, Puffer, Zustand, Handbuch.
2. **Lesen 2.x** (Flux) bzw. der Version, die du installierst.
3. **Lesen der übrigen Versionen** (InfluxQL, SQL).

Migrations- und Versionsnummern werden beim Bau vergeben. Ohne echte InfluxDB je Version ist nichts
abgenommen; zum Testen dient ein Container im Labor.

## 8. Fragen an den Anwender

1. **Welche Version installierst du?** Empfehlung: **2.x (2.10, feste Versionsnummer)**. Gründe: lange
   Verläufe ohne Abfragegrenze, Weboberfläche, Token nur zum Schreiben. 3 Core ist die neue Generation,
   begrenzt laut Dokumentation aber eine Abfrage auf etwa
   [72 Stunden](https://docs.influxdata.com/influxdb3/core/get-started/query/) – für Jahresverläufe
   ungeeignet (die Grenze hängt wohl an der Dateizahl; Stand vor dem Bau prüfen). Nachteil 2.x: Der
   Hersteller führt es als Vorgängergeneration; ein Ende der Pflege war nicht zu finden.
2. **Welche Werte?** Empfehlung: ganze Verbindungen wählen (zunächst MQTT, OPC UA, Modbus, berechnete
   Werte), Einzelnes abwählen.
3. **Nur neue Werte oder jede Minute den letzten Stand?** Empfehlung: nur neue.
4. **Wie lange aufheben?** Empfehlung: in InfluxDB 2 Jahre (stellst du dort ein), Puffer im PDH 7 Tage.
5. **HTTPS zum zweiten Server?** Empfehlung: ja, auch im Haus; ein eigenes Zertifikat lässt sich in der
   Verbindung hinterlegen. Sonst gehen Token und Werte offen durchs Netz.
