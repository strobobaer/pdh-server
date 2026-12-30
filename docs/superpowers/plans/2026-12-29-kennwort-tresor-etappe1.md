# Kennwort-Tresor, Etappe 1 „Dienst“ – Bauplan, 29.12.2026

Entwurf: `specs/2026-12-29-kennwort-tresor-design.md`. Version vorläufig 0.82.502, Migration ab 585. Nur Etappe 1: kein Verbund (2),
keine Personen, keine Seite „Kennwörter“, kein Widget, kein Cloudflare (3).

## Festlegungen

| Thema | Festlegung |
|---|---|
| Namen | Benutzer, Gruppe, Rolle und Datenbank `pdh_tresor`; Dienst `pdh-tresor.service`; `/opt/pdh-tresor/<Version>`, `current`; Daten `/var/lib/pdh-tresor`; Einstellungen `/etc/pdh-tresor/tresor.env` (0600 root); Besitzmarke, Merker und Journal `/var/lib/pdh-tresor-meta`; Sicherungen `/var/lib/pdh-tresor-sicherung` |
| Datenbank | Anmeldung über den Unix-Socket mit dem gleichnamigen Betriebssystem-Benutzer: Es gibt kein Datenbank-Kennwort. `PUBLIC` verliert den Zugriff |
| Herunterladen | Version von GitHub, Image-Digest von GHCR, Herkunft mit `sigstore-go` (Aussteller, Arbeitsablauf, Tag, Digest genau), dann jede Schicht per SHA-256. Fehlt der Nachweis: Abbruch |
| Schlüssel | Admin-Schlüssel und SMTP-Kennwort versiegelt im PDH; der Agent bekommt sie im Auftrag und legt sie nur in `tresor.env` ab. Der Admin-Schlüssel steht dort nur als Argon2id-Prüfwert |
| Einschalten | erst nach Testmail mit genau diesen SMTP-Angaben, gültigem Zertifikat und bestandener Sperrprüfung |
| Sperre | nginx antwortet auf `/admin` und `/api/public` mit 404; Prüfung mit vielen Schreibweisen nach jeder Änderung und täglich; offen → Seite sofort weg und Alarm |
| Update | stoppen, sichern, tauschen, prüfen; Fehler → Datenbank und Programm zurück. Phase im Journal, nach einem Abbruch räumt der Agent beim Start auf. Nie eine ältere Version auf neuerer Datenbank |
| Entfernen | Dienst, Programm, Einstellungen und nginx-Seite weg; Datenbank, Daten und Sicherungen bleiben |
| Verbund | Einrichten und Einschalten werden abgelehnt; der Verbund lässt sich nicht einrichten, solange der Tresor da ist |
| Rechte | `vault.use` (niemand), `vault.view`, `vault.manage`, `vault.admin` (Administrator); ohne zweiten Faktor alle gesperrt |

## Schritte (je Schritt Tests zuerst, ein Commit)

1. **Paket `internal/core/vaultdist`:** Version, Digest, Herkunftsnachweis, Schichten, sicheres Entpacken.
   Tests: falscher Digest, fremder Arbeitsablauf, fremdes Tag, `..`/Links im Archiv, zu groß; echter Nachweis von 1.38.0 als Testdatei.
2. **Agent, Dienst:** `vault_script.go` (Einrichten, Einstellungen, Sichern, Update, Zurück, Rückspielen, Abschalten, Entfernen, Aufräumen),
   `vault.go` (Zustand, Aufträge, Handler). Tests: keine `systemd`-Ersetzung, Syntax, Einstellungsdatei, Verbundsperre, Eingaben.
3. **Agent, Zugang:** `vault_nginx.go` (Seite, Sperrprüfung), `vault_loop.go` (täglich sichern und prüfen, alle 6 h Version).
4. **Protokollquelle** „Kennwort-Tresor“, nur sichtbar, wenn eingerichtet.
5. **PDH:** Migration 585, Rechte, `vault.go` (Karte, Aktionen, Wächter), Vorlage, Einstellbaum.
6. **Probe im systemd-Container** (Ubuntu, PostgreSQL, nginx, Fangpostfach): einrichten, Testmail, einschalten, Sperre, Update vor und
   zurück, Abbruch mittendrin, rückspielen, abschalten, entfernen. Funde beheben.
7. **Handbuch, Änderungsprotokoll, Übersetzungen, AGENTS.md**, Prüfläufe.

## Festlegungen beim Bau (weichen vom Entwurf ab oder ergänzen ihn)

- Die nginx-Seite schreibt der Tresor-Code selbst (`vault_nginx.go`), nicht eine neue Rolle in `certs.go`; Zertifikat und Prüfung
  „stört die Seite einen anderen Namen?“ kommen aus den vorhandenen Bausteinen.
- Anfragen, die über Cloudflare kommen (`CF-Connecting-IP`), weist die Seite bis Etappe 3 ab.
- Anhänge sind im Tresor aus (Grenze 0), Organisationen legt bis Etappe 3 niemand an (`ORG_CREATION_USERS=none`).
- `vault.use` und `vault.manage` gibt es schon, sie wirken erst mit Etappe 3. Widget und Seite „Kennwörter“ kommen dort.
- Der Testverbund kann den Tresor erst mit Etappe 2 einschalten; bis dahin ist die Probe im Labor die einzige.
