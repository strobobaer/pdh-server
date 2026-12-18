# Pipinet ID-1 und ID-2 (Geräteidentität, Schoner-PC) – Ablauf und Festlegungen

Entwurf: `docs/superpowers/specs/2026-12-18-pdh-netz-geraeteidentitaet-design.md` (vom Anwender am 18.12.2026 bestätigt,
Name „Pipinet“, Namen `<art>-<name>.pipinet`). Branch `feature/geraeteidentitaet`, Arbeitsordner `D:\pdh-id1`, lokal.

## Aufbau

- **0.82.248 (ID-1 und Server von ID-2):** Migration 401 `device_identities` (+ Ereignisse, Recht `devices.admin`),
  Paket `internal/devicesig` (Anfrage-Signatur, Besitzbeweis, Nonce-Speicher), `device_identity.go` (Ausstellen, Erneuern,
  Sperren, Nachtlauf, Zone), `device_identity_page.go` + Vorlage (Verwaltung → Geräteidentitäten), Schoner-Wege
  `/screensaver/v1/{pair,upgrade,login,logout,datei/{code}}` und `/id/v1/renew`, Handbuchkapitel „pipinet“, Übersetzungen.
- **0.82.249 (ID-2, Programm):** `cmd/pdh-schoner` 1.1.0 (Schlüssel, `id1.<Kennung>.<Startwert>` statt Geheimnis, signierte
  Anmeldung, Nachrüsten, Erneuern, Fallback auf alte Wege bei 404).

## Festlegungen

1. Fingerabdruck = SHA-256 des PKIX-Schlüssels (Ed25519). Signiert: Version, Methode, RequestURI, Kennung, Fingerabdruck,
   Zeit, Nonce, SHA-256 des Körpers. Zeitfenster ±5 min, Nonce je Server (200 000 gesamt, 2 000 je Gerät, voll = abweisen).
2. Fehlerarten werden erst nach gültiger Signatur offen gemeldet (gesperrt, abgelaufen, falsche Art); davor immer „unbekannt“.
3. Koppeln und Nachrüsten nur aus dem Firmennetz; Anmelden, Abmelden, Erneuern und Download unabhängig vom Netzort.
   Die Identität zählt für Folien als „innen“ (`saverPassZone`, nur wenn die Identität gültig ist).
4. Erneuern ab 30 Tage vor Ablauf, mit dem aktuellen oder vorherigen Schlüssel; der benutzte Schlüssel wird `prev` (7 Tage);
   bedingtes UPDATE gegen Wettläufe (genau eine gleichzeitige Erneuerung gewinnt).
5. Namen sind unveränderlich und werden nie wiederverwendet (Trigger). Erneutes Koppeln desselben PCs mit gültigem
   Beweis der früheren Identität führt Name und Kennung weiter (nur wenn nicht von Hand gesperrt).
6. Von Hand gesperrt bleibt gesperrt: Sperre der Identität setzt die Zeile des PCs auf „hand“; Aufheben nur per Entfernen
   und neu Koppeln. Der Trigger lässt weder Aufheben noch Löschen noch Umbenennen zu.
7. Spiegel: Anmelden erlaubt (nur lesend, kein „zuletzt gesehen“), alles andere 503.
8. Testkopie sperrt alle Geräteidentitäten.

## Bekannte Grenzen

- Nonce-Speicher je Server: dieselbe Anfrage beim anderen Server innerhalb von etwa 11 Minuten wird nicht erkannt.
- Zertifikat wird ausgestellt (CA des PDH) und dem Gerät mitgegeben, aber nicht von einem Server als Gegenstelle geprüft;
  maßgeblich ist die Zeile in der Datenbank (Schlüssel und Sperre).
- Sperre wirkt mit der nächsten Anfrage (Lookup je Anfrage); der Ausweis eines Schoner-PCs (Cookie) endet nach höchstens
  einer Stunde bzw. mit der Prüfung der Gerätezeile (30 s Zwischenspeicher).
- Handbuch-Absatz zum Programm steht schon in 0.82.248 (Programm folgt mit 0.82.249).

## Opus-Sicherheitsprüfung (18.12.2026): 1 kritisch, 3 wichtig, 13 klein – behoben

- K1 eigene Pipinet-CA (`pipinet_ca.go`, Einstellungen `pipinet.ca_cert/ca_key`, beim ersten Ausstellen angelegt, am Spiegel nie), Gerätezertifikate nur von ihr, öffentliche Adressen `/pipinet/ca.crt` und `/pipinet/crl.pem` (Sperrliste mit den Seriennummern gesperrter Identitäten), Karte auf der Zertifikatsseite mit Fingerabdruck; Test `TestIDPipinetCASeparate` (PDH-CA validiert kein Gerätezertifikat und umgekehrt).
- W1 Fehlversuche je ermittelte Absenderadresse (`failKey` = `senderKey(requestOrigin)`), bei Geräteanfragen je (Gerätekennung, Absender) 10 und je Absender 60 in 5 min; Tests `TestIDFailCountersBehindProxy`, `TestIDDeviceFailPerID`. Ist der Absender hinter dem Proxy nicht bestimmbar, teilen sich diese Anfragen einen Schlüssel (nur außerhalb des Firmennetzes, Koppeln dort ohnehin abgewiesen).
- W2 Sperre von Hand über eine automatisch gesperrte Identität (Grund wird „hand“, Zeile des PCs auch), Knopf bleibt bei Grund ≠ hand; Auslöser: „hand“ unumkehrbar, auch mit den Ausnahmen (K11). Test `TestIDHandRevokeOverAutomatic`.
- W3 Rückfall auf die alten Wege nie mit dem Schlüsselmaterial (`errNoIDWay`); Programm 1.1.1; Test `TestPairFallbackNeverSendsIDSecret`.
- Klein 1 Erneuern mit dem vorherigen Schlüssel nur, solange der aktuelle noch nie benutzt wurde (`cur_used_at`); Wiederholung ist nie „zu früh“ und verlängert die Frist des vorherigen Schlüssels nicht (Test des echten Falls in `TestIDRenew`).
- Klein 2 `PrevProof` an neuen Schlüssel und Verteilcode gebunden (`devicesig.PrevBinding`).
- Klein 3 ersetzte Identitäten werden gesperrt, `lockStalePCs` sperrt PC und Identität in einer Anweisung, Abteilung zieht bei Umhängen, Profilwechsel und Löschen eines Profils nach (ohne eigenen Test).
- Klein 4 Nachrüsten sperrt die Zeile des PCs (`FOR UPDATE`) und prüft darunter erneut.
- Klein 5 Gerätenamen: ab dem 21. Treffer zufälliger Zusatz statt Zähler, nie „erschöpft“; sonst 409 statt 500 (`TestIDNamesManyCollisions`).
- Klein 6 Nonce-Speicher: je Gerät begrenzt (war schon), Aufräumen höchstens einmal je Minute (voll: je Sekunde).
- Klein 10 Migration: nur Inhaber von `system.network_admin` ohne Abteilungsgrenze, Einzelverbote werden übernommen (`TestIDMigrationShape` prüft die Form, nicht die Altdaten).
- Klein 12 Handbuch: Hinweis zu Link-Scannern beim Download-Code.
- Klein 7, 8, 9, 13 bleiben zurückgestellt (Grenzen im Handbuch-Kapitel „Pipinet“ genannt: Nonce je Server, Proxy-Umschreibung, Link-Scanner, Sperre von Hand).

## Nachprüfung (Opus) – Korrekturen

- W-neu: `deviceGuard` prüft zuerst die Signatur; Bremse (je Kennung, je Absender, je /64 bei öffentlichem IPv6) trifft nur ungültige Anfragen; "zeit" und "neustart" zählen nicht. Test `TestIDValidNeverThrottled`.
- Klein 1: Sperre "hand" gilt auch über eine automatisch gesperrte Identität (`revokeIdentitiesByRef`).
- Klein 2: Bremse je /64, amortisiertes Aufräumen (nicht unter Sperre aller Einträge bei jedem Fehlversuch).
- Klein 3: Neu-Koppeln zieht die Abteilung nach.
- Klein 4: Tabelle `device_identity_serials` (Migration 401) mit Auslöser; Sperrliste nennt alle Seriennummern einer gesperrten Identität. Test `TestIDCRLAllSerials`.
- Klein 5: CA-Schlüssel in `pipinet_ca_keys` (für pdh_grafana gesperrt, Testkopie löscht ihn); `/pipinet/ca.crt` und `crl.pem` legen nie eine CA an (404); Sperrliste 60 s zwischengespeichert, beim Sperren verworfen. Test `TestIDCAKeyTable`.
- Klein 6: Erneuern am Spiegel bleibt verweigert (503 "spiegel"); `cur_used_at` wird am Spiegel nicht geschrieben – deshalb ist der "vorherige" Weg nur am aktiven Server nutzbar. Restrisiko (neuer Schlüssel nur am Spiegel benutzt, dann Erneuern mit altem Schlüssel am aktiven Server, höchstens 7 Tage) bewusst hingenommen, im Handbuch genannt.
- Klein 7: `Verifier.Started`: vor dem Prozessstart signierte Anfragen werden mit Art "neustart" abgewiesen (zählt nicht als Fehlversuch; Programm 1.1.1 behandelt sie als vorübergehend). Test `TestRestartRejectsOlderSignatures`.
- Klein 8: `TestIDRenewRace` verlangt mindestens eine Erneuerung, Rest 409 und einen einheitlichen Endzustand.
- Klein 9: gofmt auf den von mir geänderten LF-Dateien sauber; CRLF-Altdateien (nav.go, handler.go, client.go …) bewusst nicht umformatiert.
- Klein 10: Menüpunkt nur mit Recht überall (`BaseData.devicesAdmin`).
- Klein 11: Handbuchhinweise (Neustart, Spiegel, Sperrliste, Menü).

## Nachprüfung 3 – Korrekturen

- W1: `devicesig.Verifier.Known` (Vorprüfung im Speicher): unbekannte Kennung oder Fingerabdruck wird ohne Datenbank und ohne Körper abgewiesen; Körper wird erst nach bestandenem Lookup gelesen. `deviceDir` lädt höchstens alle 60 s, bei Fehlgriff höchstens alle 5 s (nach Ausstellen/Erneuern 10 s lang alle 0,5 s) neu. Gebremste Absender: höchstens 4 gleichzeitige Prüfungen je Absender, 16 insgesamt (`deviceSlots`); gültig signierte Anfragen bleiben ungebremst. Tests `TestUnknownCostsNothing` (devicesig), `TestIDFloodCostsNothing` (Zähler `deviceLookupCalls`, `deviceDirReloads`).
- K1: `Started` in der Zukunft wird ignoriert (`TestStartedInFutureIgnored`); Handbuchsatz abgeschwächt.
- K2: Gebremste Absender bekommen für alle Ablehnungen außer "unbekannt" die echte Art; Kommentar korrigiert.
- K3: `pipinetCRLDrop` nach dem Commit (Admin-Weg); Zwischenspeicher sonst höchstens 60 s.
- K4: Abteilung beim Neu-Koppeln wird nie geleert (COALESCE) – im Handbuch dokumentiert.
- K6: Handbuchsätze berichtigt.
