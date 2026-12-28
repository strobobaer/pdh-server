# Bauplan: Kopplung mit domainctl und Ausfallwarnung (0.82.472)

Entwurf: `docs/superpowers/specs/2026-12-27-domainctl-schnittstelle-design.md`, Paket 4, dazu der Auftrag des Anwenders vom
28.12.2026 (Kopplung). Aufgesetzt auf der Zwei-Faktor-Anmeldung. Paket 5 (Reservepasswort) und die Übernahme per Knopf
sind nicht Teil: Ohne Reservepasswort gibt es nichts, was die Übernahme öffnen könnte.

## Festlegungen

- Warnzeit und Ticketzeit einstellbar (Vorgabe 24 h, 5 Minuten bis 4 Tage, Ticket nie vor der Warnung); Ende nach 5 Tagen fest.
- Koppeln, gemeinsam lösen und allein löschen: Administrator, eigene Anmeldung mit zweitem Faktor, zweiter Faktor
  eingerichtet (gleiche Regel wie der Schalter der Zwei-Faktor-Anmeldung). Abbrechen und Zeiten: Recht der Seite.
- Code, Fenster und Lösebestätigung stehen nur im Arbeitsspeicher; ein Neustart oder Rollentausch beendet sie.
- Schlüssel des PDH nur als Prüfsumme, Schlüssel für die Geräte verschlüsselt (`directory_coupling.peer_key_enc`).
- Prüflauf jede Minute nur am aktiven Server. Gezählt wird nur Zeit, in der das PDH lief und fragte (`silent_seconds`).
- Schalter aus: keine Abfragen, keine Zählung, Kopplung bleibt.

## Dateien

| Datei | Inhalt |
|---|---|
| `migrations/541_directory_coupling.up.sql` | `directory_coupling` (eine Zeile), `directory_devices` |
| `internal/web/directory_pair.go` | Code, Beweis, Fenster, eigenes Zertifikat, `POST /kopplung`, `…/zertifikat`, `…/loesen`, `PUT /geraete` |
| `internal/web/directory_couple_store.go` | Zustand lesen, koppeln, beenden, Geräteliste |
| `internal/web/directory_alive.go` | Geräte abfragen, Prüflauf, Warnung, Ticket, Ende nach 5 Tagen |
| `internal/web/directory_couple_admin.go` | Knöpfe, Zeiten und Anzeige unter `/admin/domainctl` |

## Schritte (Tests zuerst)

1. Beweis mit Prüfwerten, Code, Fenster (5 Fehlversuche, 120 s, einmal neu), Gerätelisten-Prüfung, Fingerabdruck.
2. Migration, Speicher, Adressen, Spiegel/Wartung 503, Bremse.
3. Verwaltungsseite mit Zwei-Faktor-Hürde.
4. Prüflauf, Warnung, genau ein Ticket, Rückkehr, Ende.
5. Widget, Testkopie, Schlüsselumstellung, Handbuch, Änderungsprotokoll, Übersetzungen, AGENTS.md.
