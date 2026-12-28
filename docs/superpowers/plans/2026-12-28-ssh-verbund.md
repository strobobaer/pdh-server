# Bauplan: SSH im Verbund, Etappen 1 bis 3

Entwurf: `docs/superpowers/specs/2026-12-28-ssh-verbund-design.md`. Vorläufige Version 0.82.491.
**Etappe 4 wird nicht gebaut:** Die Sperre im Verbund bleibt (`sshClusterOpen` = aus, nur Tests schalten sie um).

## Festlegungen

- **Aufträge für Schlüssel liegen bei `pdh-ha`**, nicht in der Datenbank: Datei `ssh_keys.json` (0600, root) im
  Zustandsordner. Je Fingerabdruck zählt nur der neueste Auftrag (Amtszeit, laufende Nummer), Entfernen bleibt als
  Merkzeichen stehen. So kann Schreibzugriff auf die Datenbank keinen Zugang zum Server geben. Die Tabelle
  `ssh_key_nodes` aus Abschnitt 7 des Entwurfs entfällt damit, **keine Migration**.
- Geschrieben wird `authorized_keys` weiter nur vom Update-Agenten des jeweiligen Servers (`/v1/ssh/key/adopt` und
  `/remove`). `pdh-ha` ruft ihn mit den vorhandenen Zugangsdaten, keine neue sudo-Regel.
- Der Partner nimmt Aufträge nur an: mit Knotenzertifikat, wenn er selbst passiv ist, den Absender als aktiv sieht
  und die Amtszeit passt; ältere oder schon ausgeführte Aufträge ändern nichts.
- Nach einem Rollentausch übernimmt der neue aktive Server vom Partner nur dessen **Entfernen**-Aufträge.
- Rolle und Amtszeit liest das PDH aus dem Status von `pdh-ha`.
- `pdh-ha` bittet das PDH am selben Server, den Zugang zu schließen (`POST /ha/ssh-close`, nur von diesem Rechner,
  signiert mit einem aus dem Agenten-Token abgeleiteten Wert, das Token selbst wird nicht gesendet).
  Fristen: vor dem Abgeben 8 s, bei der Übernahme vor dem Tunnelstart 10 s. Danach geht es ohne Ergebnis weiter.

## Schritte

1. `pdh-ha`: SSH-Stand je Server (Dienst, Schlüssel, öffentliche Host-Schlüssel) im Lebenszeichen und im Status.
2. `pdh-ha`: Auftragsliste, Übertragung an den Partner, Nachholen, Socket-Wege.
3. `pdh-ha`: Haken vor dem Abgeben und vor dem Tunnelstart.
4. PDH: Bindung an Server und Amtszeit, Schließen bei Rollentausch, Nachsehen bei Cloudflare, jede Minute wiederholen.
5. PDH: Karte (Zeile je Server, `known_hosts`, ehrliche Texte), Eintragen und Entfernen an beiden Servern.
6. PDH: Hinweis vor Rollentausch und Verbund-Update, Widget „Server-Zugänge“.
7. Handbuch, Übersetzungen, Änderungsprotokoll, Version, Browserprüfung.

Tests je Schritt zuerst; je Zeile der Tabelle in Abschnitt 4 des Entwurfs ein Fall mit Attrappe für Cloudflare.
