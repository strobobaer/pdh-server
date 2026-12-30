# Kennwort-Tresor, Etappe 2 „Verbund“ – Bauplan

Grundlage: `specs/2026-12-29-kennwort-tresor-design.md`, Abschnitt 6. Vorläufige Version 0.82.508, keine Migration (610 bleibt frei).

**Oberste Regeln:** kein Datenverlust, nie zwei aktive Tresore, ein Rollentausch scheitert nie am Tresor und wartet nicht spürbar auf ihn.

## Gemeinsamer Stand

- Der Stand des Tresors liegt **in PostgreSQL**, nicht in einer Datei. So wandert er mit der Replikation und passt immer zur Datenbank:
  - Kommentar an der Datenbank `pdh_tresor`: `pdh-tresor stand=<Version>`. Er wandert beim Umbenennen (Update, Rückspielen) mit.
  - Kommentar an der Rolle `pdh_tresor`: Zähler `nr`, `soll` (an, aus, entfernt), erreichbar ja/nein, Adresse, Anschluss, Kennungen der Angaben,
    Benutzer- und Gruppennummer, Prüfsumme der `tresor.env`, angekündigte Version. Keine Geheimnisse.
- Weicht der Zähler vom eigenen ab, übernimmt der Agent den Stand der Datenbank, statt ihn zu überschreiben.
- Format und Prüfung stehen in `internal/core/vaultnode`; `pdh-ha` und Update-Agent benutzen dasselbe.
- `tresor.env` (Geheimnisse) und `/var/lib/pdh-tresor` (`rsa_key*`, Anhänge) kommen über die Datei-Spiegelung.

## Startsperre

`pdh-tresor.service` bekommt ein `ExecCondition`. Egal wer startet, der Dienst läuft nur, wenn
1. die Datenbank hier beschreibbar ist (nicht Standby, nicht abgeschottet),
2. `soll=an` gilt,
3. das Programm nicht älter ist als `stand`. Liegt die passende Version bereit, wird sie eingesetzt; sonst startet nichts,
4. kein Auftrag am Tresor läuft, außer dieser Auftrag startet selbst.

## Schritte

1. **Folgepunkte der letzten Prüfung:** 4, 2, dann 1, 3, 5. Mit Tests.
2. **`internal/core/vaultnode`:** Stand lesen und schreiben, Meldung des Servers (`bereit.json`).
3. **Skripte des Agenten:** Startsperre, Kommentare statt Autostart als Merker, Kennung der Spiegelung beim Rückspielen erhalten.
4. **Agent im Verbund (`vault_ha.go`):**
   - Aufträge nur am aktiven Server.
   - Am passiven bereitstellen: Benutzer mit gleicher Nummer, geprüftes Programm, Einheit ohne Autostart, nginx-Seite. Halbe Aufträge verfallen dort,
     die Datenbank folgt ja dem Partner.
   - Nach dem Wechsel: Stand übernehmen, Sperre prüfen, fehlende Anhänge zählen und melden.
   - Tägliche Sicherung an **beiden** Servern, am passiven aus dem Standby gelesen.
   - Update: Version ankündigen, warten bis sie am anderen Server geprüft bereitliegt, dann tauschen.
5. **`pdh-ha`:** Schalter `vault` nach dem Muster Nextcloud.
   - Start zuletzt und ohne zu warten. Stopp neben den anderen Diensten, höchstens 5 s. Fehler sind nur Alarme.
   - Quellen `tresor` und `tresor-etc` mit dem Merkmal `Soft`: zählen nicht zum Erstabgleich, brechen den letzten Abgleich nie ab und haben dort
     zusammen höchstens 5 s.
   - Nummern von `pdh_tresor` prüfen; bei Abweichung oder fehlendem Benutzer ruhen nur diese zwei Quellen.
   - Die Meldung des Servers geht mit dem Lebenszeichen zum Partner.
   - Einrichten des Verbunds auch mit Tresor am ersten Server. Ein beitretender Server mit eigenem Tresor wird weiter abgelehnt, seine Datenbank
     würde ersetzt.
6. **Wiederaufbau und Sicherung außer Haus:** beide Quellen in `dr_apps.go`, Zurückspielen in `pdh-restore.sh`. Die Datenbank steckt in der
   Grundsicherung. Läuft, sobald es wieder ein Netzlaufwerk gibt.
7. **Oberfläche:** Karte zeigt im Verbund, ob der andere Server bereit ist; Wächter meldet, wenn nicht. Handbuch, Änderungsprotokoll, AGENTS.
8. **Probe im Labor** mit zwei Servern (Docker, systemd, PostgreSQL, `pdh-ha`, Agent, echtes Vaultwarden).

## Verhalten je Lage

| Lage | Verhalten |
|---|---|
| Geplanter Tausch | alter Server stoppt, neuer startet nach beschreibbarer Datenbank; Apps zeigen solange den Gerätestand |
| Aktiver fällt aus | wie oben; fehlende Anhänge und veraltete Einstellungen werden gemeldet |
| Alter Server kommt zurück | kein Autostart, Startsperre lehnt ab, Abgleich in die andere Richtung |
| Tausch mitten im Auftrag | der Auftrag bricht ab; am neuen Server gilt der Stand der Datenbank, jede Umstellung dort ist ein einziger Schritt |
| Partner hat das Programm nicht | keine ältere Version auf neuer Datenbank: Tresor bleibt aus, Meldung; der Agent lädt nach |
| Abschalten ohne Datenbank | Dienst stoppt sofort, Merker in `/run`; `soll=aus` wird nachgetragen |
| Spiegelung aus oder Partner älter | Karte und Wächter melden, dass der andere Server nicht übernehmen kann |

## Tests

Gezielt: `internal/core/vaultnode`, `internal/ha`, `cmd/pdh-ha`, `cmd/update-agent`, `internal/web` (Vault, Handbuch, Änderungsprotokoll), Skripte in
Git Bash. Labor: Tausch hin und zurück, harter Ausfall, Rückkehr, Tausch während Update und Rückspielen, hängender Dienst beim Tausch,
Partner ohne Programm, Abschalten mit angehaltener Datenbank.

## Offen für den Anwender (vorsichtige Annahme gilt)

1. Update des Tresors, solange der andere Server fehlt: **abgelehnt**.
2. Tägliche Sicherung an beiden Servern: **ja**.
