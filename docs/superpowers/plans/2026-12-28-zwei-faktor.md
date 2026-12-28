# Zwei-Faktor-Anmeldung – Bauplan

Zum Entwurf `../specs/2026-12-28-zwei-faktor-design.md` (bindend), samt Nachtrag „installierte Web-App am Handy“.

## Befund

- Rechte laufen fast alle über `rbac.Service.Scope(userID, rolle, recht)`; die Rolle kommt vom Benutzerobjekt der
  Anfrage (`userByID`), von `middleware.Auth` (`apiAccount`) oder wird aus der Datenbank nachgelesen.
- `admin_home_gate.go` gilt nur für Administratoren, kennt Freigaben per Kennwort und lässt Rechte ohne
  Abteilungsbezug unberührt. Für „ohne 2FA“ reicht das nicht.
- Web-Sitzung: JWT 24 h (`auth.token_hours`), Cookie `MaxAge` 86400; Erneuerung nur nach Kennwortänderung.

## Bau

1. **Eine Stelle:** Eine Sitzung ohne zweiten Faktor bekommt eine markierte Rolle (`rbac.Limit`). `Scope` rechnet
   dann nur Abteilungsrechte, geschnitten mit der Stammabteilung. Jedes Recht steht in `rbac/twofa.go` als erlaubt
   oder gesperrt (`TestTwoFactorCoversAllPermissions`); ohne Eintrag wirkt es nicht. Kurzschlüsse `Rolle == admin`,
   die etwas **erlauben**, greifen für markierte Rollen nicht. Vergleiche, die etwas **einschränken** (Stammabteilung
   eines Administrators), nehmen die Grundrolle (`rbac.BaseRole`, `Role.Base()`), ebenso SQL mit `roles.key`.
   Personen und Rollen einer Anfrage lädt nur `twofa_person.go` (`loadPerson`, `roleOf`; Ziele: `loadAccount`),
   bewacht von `TestPersonsLoadedInOnePlace`.
2. **Wer ist beschränkt:** Kopf-Middleware liest Cookie und Bearer (Claim `mfa`); Karte und Kennwort ohne Code
   merken die Person in der Anfrage vor; App-Geräte, KI-Zugang und Terminals nach ihrer Spalte `mfa`. Anfragen
   ohne persönliche Sitzung laden Personen immer beschränkt.
3. `internal/core/totp` (RFC 6238, Testvektoren), Geheimnis verschlüsselt, Ersatzcodes als Prüfsumme, Code nur
   einmal (`last_step`, `used_steps`), Bremse in der Zeile und je Absender (`totpCheckAt`). Ging die Uhr des Servers
   vor, entscheidet `used_steps`. Am Spiegel laufen Bremse und benutzte Schritte im Speicher. **Bekannte Grenze:** Ein am
   Spiegel benutzter Code gilt am aktiven Server in seinem Zeitfenster (höchstens 90 Sekunden) noch einmal.
4. Migration 536: `user_totp`, `user_totp_backup`, Spalten `mfa`, Schalter (Werk: aus), Schutz des letzten
   Administrators mit 2FA als Datenbank-Auslöser.

## Alle Anmelde- und Zugangswege

| Weg | Regel |
|---|---|
| Web: Anmeldeseite mit Kennwort | Mit 2FA erst Code, vorher keine Sitzung und kein Token. Ohne 2FA: beschränkte Sitzung. |
| Web: Pflichtwechsel des Kennworts | erst der Code (oder das Pflicht-Einrichten), dann das neue Kennwort; danach keine zweite Frage |
| Web: Wartungsseite | Code im selben Formular; ohne gültigen Code keine Sitzung |
| Schnellanmeldung (Override) mit Kennwort | Code im selben Formular |
| Schnellanmeldung (Override) mit Karte | beschränkt |
| Entsperren des Bildschirmschoners | Kennwort: mit 2FA auch Code; Karte: beschränkt |
| „Passwort vergessen“ | setzt nur das Kennwort, keine Sitzung; 2FA bleibt |
| Gemerktes Gerät | nie bei Konten mit 2FA; nie in der installierten Web-App; sonst beschränkt |
| Schnittstelle `/api/v1/users/login` | Konto mit 2FA: abgewiesen. Sonst beschränktes Token |
| Bearer/Cookie an `/api/v1` | Claim `mfa` des Tokens; sonst beschränkt |
| Basic-Anmeldung | gibt es nicht |
| SSO (Microsoft, OIDC) | gilt als zweiter Faktor, Sitzung fest 24 h |
| Start aus Nextcloud | kein zweiter Faktor: mit 2FA Code nachfragen, sonst beschränkt; kein frischer Nachweis |
| Karte (Anmeldeseite, Leitstand, Messmittel, Betriebsmittel, Terminal) | beschränkt |
| Leitstand: Name gewählt, Fertigmelde-Token (auf jedem Pfad), Kurzsitzung | beschränkt |
| Gast: Meldeseite (`/e/`), Leitstand ohne Anmeldung | keine Person, unverändert |
| Terminal: Kennwort am Gerät | Konto mit 2FA: abgewiesen (Karte nehmen); beschränkt |
| Terminal: PDH-Sitzung der Kartenperson | beschränkt |
| Terminal-Gerät (Systembenutzer, gekoppelt) | `terminal_devices.mfa`: nur wenn der Kopplungscode aus einer 2FA-Sitzung kam |
| Bildschirmschoner-PC | Gerät ohne Benutzerrechte; `mfa` = false |
| PDH-App (gekoppeltes Gerät) | `app_devices.mfa`: Freigabe aus 2FA-Sitzung (für andere nur, wenn die Person 2FA hat) |
| KI-Zugang: Schlüssel, OAuth/Connector, Token-Erneuerung | `mcp_tokens.mfa`: aus 2FA-Sitzung angelegt bzw. zugestimmt; Erneuerung ändert nichts |
| Add-ins | laufen über Schnittstelle bzw. KI-Zugang (siehe dort) |
| Web-Push | keine Anmeldung |
| pgAdmin, Terminal zum Host, Grafana | aus der laufenden Web-Sitzung (Rechte beschränkt) |
| Mail-Brücke, MQTT, Datennetz, ESPPDH, Verbund/Spiegel, Verzeichnis-Schlüssel (domainctl) | Maschinenschlüssel ohne Person – unverändert |
| Messenger | beschränkt, auch in Funktionen, die nur die Benutzer-ID bekommen |
| Kommandozeile `pdh 2fa-reset`, `pdh 2fa-aus` | nur direkt am Server; ohne Nachricht an die Person (Protokoll) |

## Installierte Web-App

Anmeldung mit Cookie `pdh_app=1` (vom Browser bei `display-mode: standalone` gesetzt) ergibt Claim `pwa`:
Token 24 h, verlängert nur durch `POST /session/aktiv` (nur nach Tipp/Taste). Eine Fälschung ergibt höchstens
die gleitende statt der festen Frist. Abmelden zieht die ganze Kette zurück (Claim `sid`).
