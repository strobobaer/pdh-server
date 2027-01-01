# Bauplan: Anmeldung per QR-Code, Schritt 1

Entwurf: `specs/2027-01-01-qr-anmeldung-design.md`. Version 0.82.542, Migration 770. Schritt 2 (PDH-App) nutzt die
Schnittstelle aus `docs/app-qr-anmeldung-api.md`.

## Entscheidungen

- **Verknüpftes Handy** ist ausdrücklich eingeschaltet, nie stillschweigend:
  - installierte Webseite: ein Passkey der Person wird markiert (`login_qr_phones`, hängt an `user_passkeys`). Ersatzcode,
    Zurücksetzen, Abschalten und „Passkey entfernen“ nehmen es damit von selbst mit;
  - PDH-App: `app_devices.qr_login_at`, gesetzt von der App. Zählt nur bei persönlichem Gerät mit `mfa`, nicht gesperrt.
    Ohne diese Meldung zeigt die Anmeldeseite keinen QR-Code – sonst sähe ihn jeder mit einer App, die noch nicht scannen kann.
- **Anfrage** (`login_qr_requests`): Prüfsumme des Codes, Prüfsumme der halben Anmeldung, Zahl, Browser und Betriebssystem
  (nur die Namen), Adresse, Frist. Stände: `open` → `approved` → `used`; Enden: `rejected`, `wrong`, `replaced`.
  „Abgelaufen“ ergibt sich aus der Frist (Uhr der Datenbank, gilt an beiden Servern gleich).
- **Bindung an den Browser:** Der Ausweis der halben Anmeldung (`pdh_2fa`) bekommt eine Zufallskennung. Ohne sie wären zwei
  Anmeldungen derselben Person in derselben Sekunde derselbe Ausweis – wer das Passwort kennt, könnte sich an eine fremde
  Bestätigung hängen.
- **Abschluss** nur über `POST /login/qr` mit dem Ausweis: in einer Transaktion Konto (aktiv, `TokenStale`), Handy noch gültig,
  Anfrage `approved` → `used`. Danach `loginWithFactor` wie bei Code und Passkey.
- **Bremse:** Bestätigen (Passkey und Zahl) und Abschließen laufen hinter `factorBrake`. Eine falsche Zahl zählt als Fehlversuch
  und verbraucht die Anfrage. Die Statusabfrage nennt nur den Stand der eigenen Anfrage und prüft nichts.
- **Höchstens 20 QR-Codes** je Person in gut zehn Minuten; danach bleibt der Code aus der App.
- **Sperrreihenfolge:** `users` → `user_totp` → Handy → Anfrage.
- **Nicht** am Spiegel, am Terminal (Gerätesitzung, Terminal über Cloudflare), beim Pflicht-Einrichten und auf einem Handy als
  anfragendem Gerät (es kann den eigenen Bildschirm nicht scannen).
- Aufräumen: Jeder neue QR-Code löscht, was seit mehr als zehn Minuten abgelaufen ist; Ausschalten leert die Tabelle.
- Schalter `security.qr_login`, ab Werk aus: Recht „Security“, selbst mit Zwei-Faktor angemeldet, Einschalten mit Nachweis.
- Kein neues Recht: Jede Person handelt nur am eigenen Konto, wie bei Passkeys.

## Wege

| Weg | Zweck |
| --- | --- |
| `POST /login/qr/start` | neuer QR-Code samt Zahl (JSON), ersetzt den vorigen dieser halben Anmeldung |
| `GET /login/qr/status?id=` | Stand: `open`, `scanned`, `approved`, `rejected`, `wrong`, `expired` |
| `POST /login/qr` | abschließen |
| `GET /am-pc-anmelden` | Seite am Handy: scannen; ein Code in der Adresse zählt nicht |
| `POST /am-pc-anmelden` | gescannter Code, nur von einer Seite des PDH: Angaben ansehen |
| `POST /am-pc-anmelden/bestaetigen`, `/ablehnen` | mit Passkey und Zahl bzw. ohne |
| `POST /zwei-faktor/handy/verknuepfen`, `/zwei-faktor/handy/{art}/{id}/entfernen`, `/zwei-faktor/qr-schalter` | Verwaltung |
| `/api/app/v1/login-qr…` | dasselbe für die PDH-App |

## Dateien

`internal/web/qr_login.go` (Speicher, Regeln), `qr_login_pc.go` (Anmeldeseite), `qr_login_phone.go` (Handy, Zwei-Faktor-Seite),
`qr_login_app.go` (App), `web/static/ui/pdh-qr-login.js`, `web/templates/qr_approve.gohtml`.

## Prüfungen

Ablauf beider Wege; fremde Person, fremder Browser, falsche Zahl, abgelaufen, doppelt bestätigen und abschließen (gleichzeitig),
Passwortwechsel und Sperre dazwischen, Ersatzcode und Zurücksetzen, Team-Gerät, Gerät ohne `mfa`, Spiegel, Schalter aus,
Bremse, Antworten ohne halbe Anmeldung.
