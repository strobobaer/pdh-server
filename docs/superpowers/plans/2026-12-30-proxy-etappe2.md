# Bauplan: Internetzugang, Etappe 2 – Proxy-Adresse und Anmeldung (vorläufig 0.82.514)

Entwurf: `../specs/2026-12-29-proxy-zertifikat-design.md`. Nur Einzelserver, nur neuer Rahmen, keine Migration. Die Anmeldung mit
Benutzer und Kennwort (dort Etappe 4) kommt auf Wunsch des Auftraggebers schon jetzt mit; Etappe 3 ist das eigene Zertifikat des PDH,
Etappe 4 der Verbund.

## Aufbau

1. **`internal/inet/proxy.go`**: Adresse und Ausnahmen prüfen, daraus je Verbraucher die fertigen Dateien erzeugen (`env`, `apt`, `nc`,
   `conf`, `login`, `unit`). Alles steht in `/etc/pdh-internet` (root, 0700), neben `/etc/pdh`: außerhalb von Sicherung und Spiegelung. Das Skript kopiert nur – so gehen Rücknahme und
   Notausgang ohne PDH und Agent.
2. **Vermittler** (`internal/inet/relay.go`, `pdh-update-agent internet-vermittler`, Einheit `pdh-internet.service`): nur bei Anmeldung oder
   `https://`-Proxy. Lauscht auf `127.0.0.1`, eigener Benutzer ohne Rechte, Kennwort über `LoadCredential`. Alle Programme kennen nur
   `http://127.0.0.1:<Port>`; das Kennwort steht nie in Umgebung, Aufruf, Docker oder Nextcloud. Nur Port 80 und 443, nie Ziele im Haus: Namen löst
   der Server vorher selbst auf, der Proxy bekommt weiter den Namen (Freigabelisten arbeiten mit Namen). Kennt der Server keine
   Internetnamen, entscheidet der Proxy. Das Programm ist eine eigene Kopie in `/usr/local/lib/pdh-internet`, die ein Rückweg des PDH nicht
   berührt; nach einem Update gleicht der Agent sie ab (`pdh-internet abgleich`).
3. **Agent**: `POST /v1/internet/proxy/check` prüft die Angaben in frischem Prozess (Angaben über die Standardeingabe) und merkt sie sich
   zehn Minuten im Speicher; `POST /v1/internet/apply` mit `proxy_set` nimmt nur diesen geprüften Entwurf. So geht das Kennwort genau
   einmal vom Browser zum Agenten und nie zurück.
4. **Vorhandenes**: Proxy-Angaben von Hand oder aus `pdh-install.sh` (Einheiten, `proxy.env`, apt, Docker, git) erkennt der Agent, zeigt sie ohne
   Anmeldung und lehnt das Eintragen ab. Nextcloud: ein eigener Proxy dort bleibt, mit Hinweis; bei den Ausnahmen verwaltet das PDH nur
   seine eigenen Einträge.
5. **Skript**: Zertifikate und Proxy sind ein gemeinsamer Stand (Sicherung, Wecker, Rücknahme wie Etappe 1). `/etc/pdh/internet` verschwindet nur
   noch, wenn es leer ist. Der Vermittler startet vor den Diensten und endet erst nach ihrem Neustart.
6. **Lücken**: Versionsprüfung der Zusatzdienste über den Proxy, ESPHome-Einrichtung (auch beim Update), Bau von code-server mit Vermittler,
   `pdh-install.sh` richtet nichts Zweites ein. Sicherung und Spiegelung nehmen den Proxy nicht mit.
7. **Oberfläche**: Karte „Proxy“ auf der Seite Internetzugang, Zeile im Widget, Handbuch, vier Sprachen, `gateRules`.

## Grenzen

- Container selbst (n8n-Abläufe) bekommen den Proxy nicht; nur ihre Abbilder lädt Docker darüber. Die Seite sagt das.
- Nur „Basic“. Verlangt der Proxy eine andere Anmeldeart, nennt die Prüfung das.

## Proben

Labor `deploy/lab/proxy` mit zwei Proxys (ohne und mit Anmeldung) und gesperrtem direktem Weg: `labor-proxy.sh`.
