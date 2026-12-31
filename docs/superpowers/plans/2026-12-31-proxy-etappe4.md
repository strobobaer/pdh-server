# Proxy und Zertifikate, Etappe 4: eigenes Zertifikat des PDH

Entwurf: `docs/superpowers/specs/2026-12-29-proxy-zertifikat-design.md`, Abschnitte 3 bis 6. Zweig `proxy-etappe4`, Version 0.82.532, keine Migration.
Der Betreuer der Firewall hat noch nicht bestätigt, dass sie so arbeitet. Der Anwender will es trotzdem jetzt; Seite und Handbuch sagen, dass es
an seiner Firewall ungeprüft ist.

## Was entsteht

- In der Karte „Proxy“ lässt sich zu einer Adresse mit `https://` ein eigenes Zertifikat samt Schlüssel wählen: `.p12`/`.pfx` mit Kennwort oder PEM in
  einer oder zwei Dateien. Bei `http://` gibt es keinen verschlüsselten Aufbau zum Proxy, also auch keinen Ausweis: Das lehnt das PDH mit einem Satz ab.
- Geprüft wird: Schlüssel passt, gültig, für die Anmeldung zugelassen, kein Stammzertifikat, Schlüssel stark genug.
- Den Ausweis zeigt nur der Vermittler, und nur dem Proxy. Kein Programm des Servers und kein Ziel im Internet bekommt ihn zu sehen.
- Neue Ergebnisse der Prüfung: Der Proxy verlangt ein Zertifikat, er nimmt dieses nicht an, der Server vertraut dem Proxy nicht, der Proxy hat gar nicht
  danach gefragt.
- Ablauf: Meldung 60, 30 und 7 Tage vorher wie bei den Stammzertifikaten, dazu eine Zeile im Widget.

## Wo das Geheimnis liegt

| Ort | Inhalt |
|---|---|
| Browser → PDH | Dateien und P12-Kennwort, einmal beim „Prüfen“ |
| PDH (Speicher) | öffnet die Datei, verwirft das Kennwort, gibt Zertifikat und Schlüssel sofort weiter |
| Update-Agent (Speicher) | Entwurf, höchstens 10 Minuten |
| `/etc/pdh-internet/conf` (root, 0600), letzte Zeile `ident=` | Zertifikatskette und Schlüssel; an den Vermittler nur über `LoadCredential` |
| `/run/credentials/pdh-internet.service/conf` | Kopie von systemd im Arbeitsspeicher, nur solange der Vermittler läuft, lesbar nur für root und den Dienst |
| `/run/pdh-internet/neu`, `/var/lib/pdh-internet/alt*` (root) | nur während einer Änderung bzw. bis zum Bestätigen, für die Rücknahme |
| Verbund | über den vorhandenen gesicherten Weg Agent → `pdh-ha` → Agent, dort nur im Speicher |

Aufgeräumt wird bei Ablehnung, Abschluss, Rücknahme, durch den Wecker und beim Start des Agenten (`inetTidy`). Nicht in Datenbank, Umgebung, Protokoll, Auftrag oder Aufrufparametern.

## Schritte

1. `internal/inet`: `client.go` (lesen, prüfen), Vermittler mit Ausweis, Gründe und Einstufungen, `ProbeVia`, `Bundle`/`NodeInfo`/`ProbeAsk`.
2. Update-Agent: Annahme, Entwurf, Dateien, Dienst des Vermittlers, Skript (kein alter Schlüssel nach dem Bestätigen).
3. `pdh-ha`: Ein Partner, der das Zertifikat noch nicht kennt, bekommt keinen Auftrag damit.
4. Seite, Widget, Ablaufwarnung, Texte in vier Sprachen, Handbuch, Änderungsprotokoll.
5. Wächtertest: Schlüssel und P12-Kennwort in keiner Antwort, keinem Protokoll und keiner anderen Datei.
6. Labor `deploy/lab/proxy`: Proxy mit TLS, der ein Zertifikat verlangt; Einzelserver und Verbund.

## Grenzen

- Rückgang auf eine Version vor 0.82.532: Der Ausweis bleibt, denn ihr Skript kopiert `conf` bei jeder Änderung an Stammzertifikaten mit, und
  der Dienst startet aus einer eigenen Programmkopie (`/usr/local/lib/pdh-internet/ausweis`), die sie nicht ersetzt. Ändert dort jemand den Proxy, fällt das
  Zertifikat weg, und in `/var/lib/pdh-internet/alt` kann bis zur nächsten Änderung mit einer neuen Fassung eine Kopie des Schlüssels liegen (nur root). Soll er vorher vom Server: Zertifikat oder Proxy
  vor dem Rückgang entfernen.
- Eine `.p12` mit zusammen mehr als 5 Millionen Runden wird abgelehnt, das Öffnen endet spätestens nach 20 Sekunden.
- Durchgereicht (Firewall ohne eingetragenen Proxy) gibt es keinen Ausweis: Der gilt nur gegenüber einem Proxy mit Adresse.
- In Sicherungen steht der Schlüssel nicht; nach einer Neuinstallation ist er neu einzutragen.

## Nachbesserung nach zwei Prüfungen (31.12.2026)

- Ein Stand auf einmal: Adresse, Kennwort und Ausweis kommen aus `inet.ReadProxyStand` (ein geöffneter Ordner, danach geprüft, ob er noch derselbe
  ist). So geht nie ein neues Kennwort an eine alte Adresse. Alle Dateien werden nur begrenzt gelesen.
- Eine Prüfung für alle: `ProxyStand.Secrets()` (Anzeige, Lebenszeichen, Versand) und `Whole()` (Anwenden, Vermittler; das Skript fragt sie über
  `internet-angaben` ab). Ein beschädigter Ausweis gilt nie als lesbarer Stand.
- Reparieren und Entfernen gehen auch mit beschädigtem Ausweis, am Einzelserver und im Verbund; dieselbe Datei und eine andere Kette werden angenommen.
- Lief der Vermittler schon vor einer Änderung nicht, scheitert die Rücknahme nicht daran.
- Abgelaufenes Zertifikat des Proxys und unpassende Schlüsselart haben eigene Meldungen; „nicht gefragt“ wertet auch den anderen Server aus.
- Hochladen von Zertifikat und Schlüssel nur über https (Entscheidung des Anwenders vom 31.12.2026); maßgeblich ist `requestIsHTTPS`.
- Ist `conf` vor `cert=` abgeschnitten, startet der Vermittler nicht: Das Programm `ausweis` verlangt immer ein Zertifikat.
