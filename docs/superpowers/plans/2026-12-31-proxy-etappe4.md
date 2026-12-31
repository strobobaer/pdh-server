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
| `/etc/pdh-internet/ident` (root, 0600) | Zertifikatskette und Schlüssel; an den Vermittler nur über `LoadCredential` |
| Verbund | über den vorhandenen gesicherten Weg Agent → `pdh-ha` → Agent, dort nur im Speicher |

In `conf` steht nur der Fingerabdruck (`cert=`). Nicht in Datenbank, Umgebung, Protokoll, Auftrag oder Aufrufparametern.

## Schritte

1. `internal/inet`: `client.go` (lesen, prüfen), Vermittler mit Ausweis, Gründe und Einstufungen, `ProbeVia`, `Bundle`/`NodeInfo`/`ProbeAsk`.
2. Update-Agent: Annahme, Entwurf, Dateien, Dienst des Vermittlers, Skript (`ident` in `PROXYFILES`, kein alter Schlüssel nach dem Bestätigen).
3. `pdh-ha`: Ein Partner, der das Zertifikat noch nicht kennt, bekommt keinen Auftrag damit.
4. Seite, Widget, Ablaufwarnung, Texte in vier Sprachen, Handbuch, Änderungsprotokoll.
5. Wächtertest: Schlüssel und P12-Kennwort in keiner Antwort, keinem Protokoll und keiner anderen Datei.
6. Labor `deploy/lab/proxy`: Proxy mit TLS, der ein Zertifikat verlangt; Einzelserver und Verbund.

## Grenzen

- Eine Version vor 0.82.532 kennt das Zertifikat nicht: Nach einem Rückweg dorthin weist sich der Server nicht mehr aus.
- Durchgereicht (Firewall ohne eingetragenen Proxy) gibt es keinen Ausweis: Der gilt nur gegenüber einem Proxy mit Adresse.
- In Sicherungen steht der Schlüssel nicht; nach einer Neuinstallation ist er neu einzutragen.
