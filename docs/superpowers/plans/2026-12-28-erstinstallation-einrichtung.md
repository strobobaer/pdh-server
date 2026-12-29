# Erstinstallation: PDH im Einrichtungsassistenten gilt als laufend (0.82.485)

**Fehler:** Auf einem neuen Server antwortet `/health` absichtlich mit 503 und `{"status":"setup","needdb":false}`.
`pdh-install.sh` wertet das als Ausfall und überspringt Grafana, n8n, pgAdmin, code-server und ESPHome.

**Festlegungen**
- Der HTTP-Status von `/health` bleibt 503 (Update-Agent und Verbund verlassen sich darauf).
- `pdh_state` in `pdh-install.sh` ist die einzige Stelle, die `/health` bewertet: ok, setup, setup-db, fehler, aus.
  Nur ok und setup gelten als laufend.
- Solange der Assistent läuft, starten die Unterskripte das PDH nicht neu (`PDH_OHNE_NEUSTART=1`); der Neustart bleibt
  vermerkt (`PDH_NEUSTART_OFFEN`).
- Am Ende genau ein Neustart – aber nur, wenn noch niemand die Einrichtungsseite geöffnet hat (`"opened":false` in
  `/health`). Sonst bleibt der Neustart offen, als Hinweis „nach der Einrichtung denselben Aufruf wiederholen“.
- Der Einrichtungscode bleibt über einen Neustart gleich (höchstens 24 Stunden).

**Schritte**
1. Assistent: Code behalten, `opened` in `/health` (Test zuerst).
2. `pdh-install.sh` und die drei Unterskripte (Test zuerst, Git Bash mit nachgestelltem `/health`).
3. `pdh-erstinstallation.sh`: Schlussmeldung.
4. Ablauf im Wegwerf-Container (Ubuntu 26.04 und 24.04), danach Handbuch, README, Änderungsprotokoll, Version.
