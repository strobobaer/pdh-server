# Schutz vor einem belegten Port (0.82.468)

Anlass: Port 443 in den Server-Einstellungen, nginx hält ihn schon – nach dem Neustart kam das PDH nicht mehr hoch.

## Schritte (je ein Commit, Tests zuerst)

1. `internal/core/listenport`: Prüfen (`Check`), Öffnen mit Wiederholen und Ausweichen (`Open`),
   laufender Port (`SetActive`/`Active`), Port-Datei `logs/listen-port`.
2. Server-Einstellungen: Port und „Lauscht auf“ vor dem Speichern prüfen; Hinweis nach einem Ausweichen;
   Tunnel-Zertifikat und Tailnet-Karte nehmen den laufenden Port.
3. `cmd/server`: Port vor dem Bedienen öffnen, letzten funktionierenden Port merken
   (`app_settings`, `server.listen_port_ok`, keine Migration; am Spiegel nur lesen).
4. Update-Agent und pdh-ha: zusätzlich den Port aus `logs/listen-port` fragen.
5. Handbuch, Änderungsprotokoll, VERSION, Übersetzungen.

## Entscheidungen

- **Port aus der Umgebung (`PDH_SERVER_PORT` in systemd/Docker): kein Ausweichen.** pdh-ha, Update-Agent,
  nginx, Tunnel und die Docker-Portfreigabe fragen genau diesen Port. Ein PDH auf einem anderen Port sähe
  „gestartet“ aus, wäre aber nicht erreichbar; der Verbund bekäme nichts davon mit. Deshalb: einige Sekunden
  wiederholen, dann mit klarer Meldung enden (systemd versucht es erneut). Der Wert ist eine bewusste
  Vorgabe am Server und dort auch zu korrigieren.
- **Nur der Port weicht aus, nicht „Lauscht auf“.** Von 127.0.0.1 auf 0.0.0.0 auszuweichen würde das PDH
  unbemerkt im Netz öffnen.
- **Reihenfolge beim Ausweichen:** eingestellter Port (10 s Wiederholung bei „belegt“), letzter
  funktionierender Port, 8090.
- **Update-Agent/pdh-ha:** Sie lesen den Port aus `.env`/Umgebung, sonst 8090; ein in der Datenbank
  gespeicherter Port ist ihnen unbekannt. Sie fragen erst diesen Port und, wenn dort kein passendes
  `/health` antwortet, den Port aus `logs/listen-port`. Eine veraltete Datei schadet so nicht.
