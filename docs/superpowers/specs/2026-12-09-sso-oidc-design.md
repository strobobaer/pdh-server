# Entwurf: Anmeldung per SSO (OpenID Connect) – 0.82.143

Stand: 09.12.2026, überarbeitet nach drei Prüfungen (Bau, Sicherheit, Betrieb) ·
Branch `feature/sso-oidc` (Arbeitsordner `D:/pdh-sso`, ab `origin/main` 0.82.136)
Geplante Version **0.82.143**, Migration **357** (gebaut als 276, dann 355 und 356) (höchste auf `origin/main` am 09.12.2026
nachgelesen: `270_bm_ausgabe`; 271–275 sind reserviert). Erster Bauschritt: `git fetch`,
`VERSION` und `migrations/` erneut gegen `origin/main` prüfen.

Entscheidungen des Anwenders (09.12.2026, wörtlich gewählt):

1. **„Allgemein OIDC, Microsoft vorbelegt“**
2. **„Abweisen, Admin legt an“**
3. **„Beides, je Firma abschaltbar“**

Festlegungen beim Entwurf sind im Text mit **(FE n)** markiert und am Ende in Abschnitt 15
gesammelt. Offene Fragen an den Anwender stehen in Abschnitt 12.

---

## 1. Zweck

Mitarbeiter melden sich mit dem Konto an, das sie ohnehin haben (Microsoft 365 / Entra ID,
Keycloak, Authentik, Google Workspace …), statt mit einem eigenen PDH-Kennwort. Ein Klick auf
„Mit Microsoft anmelden“, beim Anbieter anmelden (oft schon geschehen), zurück im PDH.
Die Firma kann die Kennwort-Anmeldung für normale Benutzer abschalten („Nur SSO“).

**Was „Nur SSO“ beim Austritt leistet – und was nicht:** Wird das Konto beim Anbieter
gesperrt, entsteht keine neue Anmeldung im Browser mehr. Weiter gültig bleiben aber:
RFID-Karte und PIN (Entscheidung 3), gekoppelte Geräte der PDH-App, KI-Zugangsschlüssel (MCP,
30–365 Tage) und eine laufende Sitzung bis zu ihrem Ablauf (Standard 24 h). Beim Austritt
deshalb **immer auch das PDH-Konto deaktivieren** – das beendet sofort alle Sitzungen
(`GetByID` liefert nur aktive, `internal/core/users/repository.go:107`; Schnittstelle über
`SetAccountCheck`, `pkg/middleware/middleware.go:59–68`). Das Handbuch nennt diese Schritte.
Die automatische Deaktivierung über den Verzeichnisabgleich ist als spätere Erweiterung vorgemerkt.

## 2. Ziele und Nicht-Ziele

**Ziele**

- Standard OpenID Connect: Authorization Code Flow mit PKCE (S256), `state`, `nonce`,
  Prüfung des ID-Tokens über Discovery (`/.well-known/openid-configuration`) und JWKS.
- Microsoft Entra ID mit einem Klick: Tenant, Client-ID und Secret aus den Server-Einstellungen
  (Reiter Microsoft 365) werden wiederverwendet, nichts doppelt eintragen.
- Weitere Anbieter über dieselbe Einstellung: Aussteller-Adresse, Client-ID, Secret.
- Nur vorhandene, aktive PDH-Benutzer. Wer kein Konto hat, wird abgewiesen; der Administrator
  legt Konten an wie bisher.
- Sichere Zuordnung Konto ↔ Anbieter-Identität, ohne Kontoübernahme über eine gleiche oder
  untergeschobene E-Mail.
- Kennwort-Anmeldung bleibt; Firmenschalter „Nur SSO“ mit festen Ausnahmen.
- Läuft im Verbund (beide Server, Spiegel nur lesen) und hinter dem Cloudflare-Tunnel.
- **SSO ist optional:** Das PDH startet und arbeitet ohne Anbieter, ohne Internet und ohne
  Microsoft-Einrichtung genau wie heute (AGENTS: Integrationen optional).

**Nicht-Ziele (dieses Paket)**

- Kein SAML.
- Kein automatisches Anlegen von Benutzern beim ersten SSO-Login.
- Kein Abgleich von Rollen oder Abteilungen aus Gruppen/Claims des Anbieters.
- Kein Back-Channel-Logout (Anbieter meldet Abmeldung ans PDH).
- Keine SSO-Anmeldung in der PDH-App und an Anlagenterminals/Kiosk (App-Geräte werden weiter im
  Browser gekoppelt – der Browser darf dafür per SSO angemeldet sein).
- **Keine Zuordnung einer fremden Identität durch Dritte** (kein „Identität von Hand eintragen“
  durch Administratoren) – siehe 5 und **(FE 1)**. Erlaubt bleibt das Vormerken einer erwarteten Kennung
  (Entscheidung des Anwenders vom 16.12.2026, FE 1).

**Spätere Erweiterungen** (nur genannt): Rollen/Abteilungen aus Entra-Gruppen; automatisches
Anlegen mit Vorgaberolle; PDH-Konto deaktivieren, wenn der Verzeichnisabgleich
`accountEnabled = false` meldet; „Sitzungen dieser Person überall beenden“; Back-Channel-Logout;
SAML; SSO in der PDH-App (AppAuth + PKCE mit System-Browser).

## 3. Bestand (mit Belegen)

### 3.1 Anmeldung und Sitzung

- Routen: `GET/POST /login`, `/login/rfid`, `/logout` – `internal/web/handler.go:1585–1595`.
- Kennwort-Anmeldung `LoginPost` – `handler.go:2844–2879`: Prüfung über
  `checkPasswordAt` (`auth_check.go:159`, zentral mit Bremse gegen Raten, `verifyPassword`
  ab `auth_check.go:227`; Wächter `TestCredentialChecksCentral`, Kommentar `auth_check.go:15–20`),
  Spiegel-Regel (`mirrorLoginRefused`, `mirror.go:456–463`), Pflichtwechsel des Kennworts,
  dann `issueSession(user, "pwd", out.Origin)` (`handler.go:2869`), Cookie `pdh_token` über
  `setSessionCookie` (`handler.go:2875`, zentral in `session_cookie.go:20–46`, Wächter
  `TestSessionCookieWritesCentral`), Weiterleitung über `loginNext` (`handler.go:2836–2842`,
  nur lokale Pfade; blockt `//`, Backslash, Steuerzeichen, `/login…`).
- **`verifyPassword` im Einzelnen** (`auth_check.go:227–359`): Absender-Sperre, Konto
  nachschlagen, Konto-Sperre, dann wird der Haken `accept` (Spiegel) **vor** dem Vergleich und
  unabhängig von dessen Ergebnis ausgewertet (`:321–326`, damit die Laufzeit nichts verrät).
  Bei `match && !allowed` zählt der Versuch als Fehlversuch an Konto und Absender (`FailBoth`,
  `:349`) und kann `authBrakeNotice` auslösen (`:357–358`).
- Auch `checkCurrentPassword` (Kennwort ändern unter Mein Konto, Verfahren
  `"passwort-aendern"`, `auth_check.go:174–179`) und `checkPersonPassword` (Bildschirmschoner,
  `:186–191`) laufen durch `verifyPassword`.
- Token: `issueSession` / `issueSessionWith` (`auth_check.go:637–648`) setzen `amr` und `loc`
  (Zone); `issueSessionWith` nimmt zusätzliche Claims (`extra`) schon an. Laufzeit
  `sessionTTL` (`auth_check.go:629–634`) – normal `PDH_AUTH_TOKENDURATION` (Standard 24 h,
  `server_config.go:57`), **Systembenutzer im Haus 10 Jahre** (`systemSessionTTL`, `:625`).
  `users.Service.IssueToken` (`internal/core/users/service.go:123–143`) setzt `sub`, `role`,
  `exp`, `iat` und die zufällige `jti`. `amr` wird nur vom Bildschirmschoner (Wert `pwd`)
  ausgewertet – `sso` hat dort keine Nebenwirkung.
- Prüfung je Anfrage: `parseSessionToken` (`handler.go:3021–3056`, nur HS256),
  `sessionUser` (`handler.go:3066–3090`) lädt den Benutzer neu – ein deaktivierter Benutzer
  verliert sofort jede Sitzung. `authMiddleware` (`handler.go:3092–3177`) lässt `/login` und
  alles unter `/login/` ohne Sitzung durch (`handler.go:3101`).
- Schnittstelle: `middleware.Auth` (`pkg/middleware/middleware.go:128–186`, nur HMAC) nimmt
  Bearer oder Cookie; Rückzug über `SetSessionRevokedCheck` (`middleware.go:47`).
- Abmelden: `Logout` (`handler.go:2928–2941`) zieht genau dieses Token zurück
  (`revokeRequestSession`, `session_revoke.go:128`) und leitet auf `/global/`.
- Neue Sitzung löscht den Ausweis des Bildschirmschoners (`setSessionCookie` →
  `clearSaverPassCookie`, `session_cookie.go:20–23`).
- Protokoll: `authLog` (`request_log.go:194`); die Anfrage-Protokollierung maskiert Parameter
  per Teilstring (`token`, `code`, `secret` …, `request_log.go:61–79`). `id_token` ist durch
  `token` schon abgedeckt; **`state`, `sig`, `nonce`, `error_description` nicht**.
- Herkunft/Zonen: `requestOrigin` (`auth_nets.go:413`, wertet die Herkunft hinter Cloudflare
  aus), `Zone()` = server/innen/aussen (`auth_nets.go:374–398`).
- MCP verlangt https oder Firmennetz und hat eine geprüfte Proxy-Regel: `mcpSecure`
  (`mcp.go:87–117`) – Vorbild für Secure-Cookie und Adressregel.

### 3.2 Alle Wege, auf denen heute eine Sitzung entsteht

| Weg | Beleg | Prüfung |
|---|---|---|
| Anmeldeseite, Kennwort | `handler.go:2846`, `2869` | `checkPasswordAt` |
| Anmeldeseite, Karte | `handler.go:2893`, `2916` | `checkCardAt` |
| Schnittstelle `POST /api/v1/users/login` | `internal/core/users/handler.go:65`, `90–134`; `auth_check.go:653–673` | `checkPasswordAt` (Verfahren `api`) |
| Wartung (`/wartung/anmelden`) | `maint_lock.go:631–664` | `checkPassword`, nur mit Abbruch-Recht |
| Kennwort-Pflichtwechsel | `password_policy.go:146` | eigenes Wechsel-Token |
| Override am Terminal (Karte/Kennwort) | `handler.go:4784`, `4810`, `4845` | `checkCard`/`checkPassword` |
| Bildschirmschoner entsperren | `screensaver_unlock.go:92`, `101`, `145` | `checkPersonPassword`/`checkCardAt` |
| Anlagenterminal (Karte, Karte+PIN, Kennwort) | `terminal_login.go:104` ff. | `checkPassword`/`checkCard` |
| Gerätesitzung Anlagenterminal | `terminal_devices.go:293` | Geräte-Geheimnis |
| PDH-Sitzung am Terminal | `terminal_pdh.go:283` | Übergabe |
| Kurzbesuch aus dem Leitstand (Karte) | `global_dashboard_open.go:80` | Karte |
| PDH-App | `app_auth.go:120` ff. | Gerätetoken + Signatur, Kopplung im Browser |
| KI-Zugang (MCP) | `handler.go:3111`, `mcp.go` | Zugangsschlüssel |
| Nextcloud-Start (`/sso/nextcloud`) | `cmd/server/main.go:546`, `nextcloud_sso.go:27–87` | HMAC-Link |
| Leitstand `/global/`, Easy-Mode `/e/` | `handler.go:3106`, `3166` | ohne Anmeldung |

Einen eigenen „Gäste-Link“ oder „Notfall-Administrator“ gibt es im Code nicht (Suche nach
`gast`, `notfall`, `emergency`, `break glass` in `internal/web` ohne Treffer dieser Art).

### 3.3 Vorhandenes SSO aus Nextcloud – Lücken

`NextcloudSSOHandler` (`nextcloud_sso.go:27–87`), am 09.12.2026 nachgelesen:

- HMAC über Benutzer und Zeit, ±2 Minuten gültig (`:48–52`), **nicht einmalig**.
- Zuordnung `nextcloud_user_id = $1 OR username = $1` (`:100`), `LIMIT 1` – ein Nextcloud-Konto,
  dessen Kennung einem PDH-Benutzernamen gleicht, wird zu diesem PDH-Konto (auch Administratoren);
  Systembenutzer sind nicht ausgeschlossen. `nextcloud_user_id` setzt jeder, der den Benutzer
  bearbeiten darf (`UserSaveWeb`, `handler.go:4197`).
- Stellt das Token selbst aus, ohne `amr`/`loc`, immer 24 h (`:66–73`); kein `authLog`,
  keine Spiegel-Regel, keine Bremse, kein Rückzug-tauglicher Weg über `issueSession`.
- `safeLocalPath` (`:115–121`) prüft keinen Backslash: `next=/\evil.com` wird im Browser zu
  `//evil.com` (offene Weiterleitung; `loginNext` prüft das richtig).
- `sig` steht nicht in `sensitiveParams` und landet im Anfrage-Protokoll.
- Bei „Nur SSO“ käme man über ein lokales Nextcloud-Kennwort trotzdem ins PDH.

→ Wird in diesem Paket behoben (B9, **(FE 2)**); ob der Weg bei „Nur SSO“ offen bleibt, ist
Frage F2.

### 3.4 Microsoft-Verbindungen (getrennte Zwecke!)

- Konfiguration `MicrosoftOAuthConfig` (`microsoft_account.go:44–52`): ClientID, ClientSecret,
  RedirectURL, TenantID, Teams-Felder; gesetzt aus `cfg.Microsoft` (`cmd/server/main.go:346–350`,
  `server_config.go:601–603`). Felder in den Server-Einstellungen, Reiter „Microsoft 365“
  (`server_config.go:82–90`). **`PDH_MICROSOFT_TENANT_ID` ist freier Text** (`server_config.go:83`)
  – GUID, Domänenname (`firma.onmicrosoft.com`) oder sogar `common`/`organizations`.
- **Kalender/Teams** je Benutzer (`microsoft_account.go:179–323`): PKCE + `state` in
  `microsoft_oauth_states`, Authority **`common`** bzw. `consumers` (`:29–34`), Callback
  `/account/microsoft/callback` setzt eine angemeldete Person voraus (`:254`). Zweck: Graph mit
  Refresh-Token – **keine Anmeldung**. Wird nicht wiederverwendet, nur die App-Registrierung.
- **Verzeichnisabgleich** (`microsoft_directory_sync.go:323–396`): App-Token per
  `client_credentials` (`:423–430`); liest **alle** Benutzer, auch Gäste (`$select` ohne
  `userType`, `:331`); ordnet über `mail` bzw. UPN mit `lower(trim(email)) … LIMIT 1` zu
  (`:350–353`, bei Mehrdeutigkeit zufällig); `ON CONFLICT … DO UPDATE SET pdh_user_id=…`
  (`:366–367`) überschreibt jeden Lauf. `tenant_id` ist der **eingetragene Text**, nicht die
  GUID (`:376`).
- **Manuelle Zuordnung** `MicrosoftDirectoryAssignWeb` (`:218–256`): verlangt nur
  `system.manage_roles`, schreibt eine beliebige Objekt-ID zu einer beliebigen `pdh_user_id`,
  setzt `account_enabled = true` fest, ohne Rangprüfung.
- Folge für SSO: **`microsoft_directory_users` ist keine vertrauenswürdige Quelle für eine
  Erstbindung** – sonst könnte, wer Rollen verwalten darf, seine eigene Objekt-ID beim Konto
  eines Administrators eintragen und sich als dieser anmelden. **(FE 1)**
- **Nextcloud mit Microsoft** (`microsoft_directory_sync.go:68–112`) betrifft Nextcloud, nicht das PDH.

### 3.5 Einstellungen und Geheimnisse

- Server-Einstellungen in `server_settings`, Rangfolge Umgebung > Datenbank > Datei
  (`pkg/config/dbstore.go:21–25`) – **gilt nur für `server_settings`**. Geheimnisse AES-GCM mit
  `PDH_SETTINGS_KEY` (`dbstore.go:76–126`, Präfix `enc:v1:`). Die Datenbank ist im Verbund gemeinsam.
- Firmen-/Programmeinstellungen in `app_settings` (`core_settings.go:562–592`).
- Öffentliche Adresse `PDH_PUBLIC_URL` (`server_config.go:42`), Rückfall auf Host der Anfrage
  in `publicBaseURL` (`labels.go:79–91`; wertet `X-Forwarded-Proto` ungeprüft aus).
- Beide Server und der Spiegel haben denselben JWT-Schlüssel – sonst startet der Spiegel nicht
  (`cmd/server/mirror_start.go:128`).

### 3.6 Spiegel und Wartung

- Der Spiegel nimmt nur ausgewählte Schreibanfragen an (`mirror.go:43–53`); seine Datenbank
  ist nur lesbar. Lässt er gerade nur Administratoren zu, gilt eine richtige Anmeldung eines
  anderen wie eine falsche (`mirrorLoginAccept`, `mirror.go:399–409`).
- Während der Wartung melden sich nur Inhaber des Abbruch-Rechts mit Kennwort an
  (`maint_lock.go:627–664`).

### 3.7 Benutzerverwaltung

- `UserSaveWeb` (`handler.go:4161` ff.) setzt in `common` u. a. `Email`, `NextcloudUserID` und
  **`IsSystemUser` direkt aus dem Formular** (`:4196–4202`) – auch für Personen, die Benutzer nur
  in einer Abteilung bearbeiten dürfen.
- `Register` erlaubt ein leeres Kennwort (`internal/core/users/service.go:33`);
  `checkPersonPassword` behandelt ein leeres Kennwort wie falsch.

### 3.8 Rechte und Bibliotheken

- Kategorien `permCategoryOrder` (`rbac_guard.go:71–76`), passende: „System & Sicherheit“.
  Muster für die Vergabe per Migration: `migrations/237_mcp_tokens.up.sql:26–36`.
- `go.mod`: `go 1.27.4`, `github.com/golang-jwt/jwt/v5 v5.2.1`, `golang.org/x/oauth2 v0.37.0
  // indirect`. **`github.com/coreos/go-oidc` und `go-jose` fehlen.**

## 4. Ablauf aus Sicht des Anwenders

### 4.1 Anmelden

1. Anmeldeseite: unter dem Kennwort-Formular je **angebotenem** Anbieter ein Knopf
   „Mit Microsoft anmelden“ (bzw. „Mit <Name> anmelden“), mit Symbol. Angeboten ist ein Anbieter
   nur, wenn er eingeschaltet **und vollständig eingerichtet** ist (bei Entra: Tenant, Client-ID
   und Secret vorhanden); sonst kein Knopf, dafür Warnung auf `/admin/sso` und im
   Server-Protokoll. Ist „Nur SSO“ an, steht der Knopf **oben**, das Kennwort-Formular ist
   eingeklappt unter „Mit Kennwort anmelden (nur Ausnahmen)“.
2. Klick → Anbieter (Kontoauswahl, siehe 7.7) → zurück ins PDH → Startseite bzw. `?next=`.
3. **Ablehnung ohne Konto:** „Für dieses Microsoft-Konto gibt es im PDH kein aktives Konto.
   Bitte wende dich an deinen PDH-Administrator.“ – mit dem Namen/der Adresse, die der Anbieter
   gemeldet hat. Der Administrator sieht den Versuch im Anmeldeprotokoll.
4. Weitere Meldungen (feste Texte, Grund nur im Protokoll): „Anmeldung abgebrochen“,
   „Anmeldung abgelaufen – bitte noch einmal“, „Anmeldung mit Microsoft gerade nicht erreichbar“
   (Zeitlimit oder Fehler bei Discovery/Token-Abruf, 10 s; solange „Nur SSO“ aus ist mit dem
   Zusatz „bitte mit Kennwort anmelden“), „Die Uhrzeit des Servers weicht ab – bitte den
   Administrator verständigen“, „Am Spiegelserver ist die erste Anmeldung mit Microsoft nicht
   möglich – bitte den aktiven Server verwenden“, „Während der Wartung nicht möglich“,
   „Zu viele Versuche“.
5. Ist „Nur SSO“ an, zeigt „Kennwort vergessen“ allgemein (nicht je Konto): „Anmeldung mit
   Microsoft – das Kennwort kann hier nur für Ausnahmen zurückgesetzt werden.“ **(FE 3)**
6. Am Anlagenterminal, im Kiosk und für Systembenutzer gibt es **keinen** SSO-Knopf (Test).

### 4.2 Einrichten (Verwaltung → Anmeldung per SSO)

Neue Seite `/admin/sso` (Seitenkennung `sso`, Vorlage Einstellungen), Recht `system.sso`.
Am Spiegel nur lesen (Hinweis oben auf der Seite; „Prüfen“, „Bindung lösen“, Speichern sind
dort gesperrt, weil sie schreiben).

- **Karte „Microsoft (Entra ID)“**: zeigt, ob Tenant, Client-ID und Secret in den
  Server-Einstellungen stehen (Link dorthin). Schalter „Anmeldung mit Microsoft anbieten“. Die
  Zeile in `sso_providers` entsteht beim ersten Speichern (Upsert über `sso_providers_one_entra`).
  **(FE 4)** Darunter **alle Redirect-URIs zum Eintragen in Entra** (siehe 7.3) mit
  Kopier-Knopf und kurzer Anleitung (App-Registrierung → Authentifizierung → Plattform „Web“ →
  Redirect-URIs; Token-Konfiguration → optionale Claims `email` und `acct`).
- **Karte „Weiterer Anbieter (OpenID Connect)“** (Keycloak, Authentik, Google Workspace …):
  Anzeigename, Aussteller-Adresse (Issuer), Client-ID, Client-Secret, Schalter „Kontoauswahl
  erzwingen“ (Vorgabe an), „Zuordnung über E-Mail“ (**Vorgabe aus**), erlaubte E-Mail-Domänen
  (**Pflicht**, sobald die E-Mail-Zuordnung an ist), Schalter „anbieten“.
- **Weitere Adressen** (optional, für alle Anbieter): zusätzliche Basis-Adressen, unter denen das
  PDH im Haus erreichbar ist (z. B. die Adresse ohne Tunnel). **(FE 5)**
- Je Anbieter Schalter „Beim Abmelden auch beim Anbieter abmelden“ (Vorgabe aus). **(FE 6)**
- **Knopf „Prüfen“** je Anbieter: lädt Discovery und JWKS, prüft Issuer (genau gleich),
  https, `code_challenge_methods_supported` enthält `S256`, Unterstützung von `iss` in der
  Antwort (RFC 9207, nur Anzeige), Redirect-URIs, Uhrzeit (Abweichung zum `Date`-Kopf des
  Anbieters **und** zur Uhr des Partner-Servers im Verbund) und zeigt das Ergebnis. Bei Entra
  wird dabei die Tenant-GUID ermittelt (7.1). Antworttexte fremder Server werden nicht
  angezeigt, nur ein Ergebnis je Punkt. Grün setzt `checked_at` und speichert den Fingerabdruck
  der geprüften Werte.
- **Knopf „Anmeldung testen“** (Formular per POST mit CSRF von `/admin/sso`): führt den echten
  Ablauf im Testmodus durch. Im Cookie `__Host-pdh_sso` stehen `mode=test` und die Kennung der
  startenden Person. Der Callback legt **keine** Sitzung und **keine** Bindung an – auch dann
  nicht, wenn die getestete Identität schon gebunden ist – und zeigt: gemeldete Angaben (Name,
  E-Mail, bestätigt ja/nein, Tenant, Gast ja/nein) und welches PDH-Konto zugeordnet würde und
  warum. Er verlangt kein Recht am Zielhost (die startende Person kann die Seite über eine
  andere Adresse geöffnet haben), zeigt aber nur das Ergebnis dieses einen Tests. **(FE 7)**
- **Karte „Nur SSO“**: Schalter „Kennwort-Anmeldung nur noch für Ausnahmen“. Einschalten nur,
  wenn (a) mindestens ein Anbieter angeboten und geprüft ist, (b) die einschaltende Person selbst
  gebunden oder Ausnahme ist, (c) mindestens ein aktiver Benutzer mit `system.sso` Ausnahme ist
  und (d) der Notfallschalter (7.18) nicht gesetzt ist. Darunter die Liste der Ausnahmen und eine
  Warnung, wenn ein Inhaber des Wartungs-Abbruch-Rechts keine Ausnahme ist (7.15). Ist der
  Notfallschalter gesetzt, steht hier „durch den Server abgeschaltet“.

### 4.3 Benutzer

- **Mein Konto** (`/account`, `AccountPage`, `microsoft_account.go:120`), in beiden Rahmen:
  Karte „Anmeldung per SSO“ – gebunden an „Microsoft – max@firma.de, seit 09.12.2026, zuletzt …“,
  Knopf **„Mit Microsoft verbinden“** (bzw. „Mit <Name> verbinden“) für eine eigene Bindung,
  während man angemeldet ist (`bound_via = 'self'`, **(FE 1)**), und Knopf „Bindung lösen“ (mit
  Nachfrage; bei „Nur SSO“ Hinweis, dass die nächste Anmeldung neu bindet bzw. ohne Ausnahme nur
  noch per SSO geht).
- **Benutzerverwaltung** (Benutzer bearbeiten): dieselbe Anzeige, „Bindung lösen“ für
  Berechtigte (8), Haken „Ausnahme: darf sich mit Kennwort anmelden“ (nur `system.sso`).
- Bei „Nur SSO“ ist das Kennwortfeld beim Anlegen eines Benutzers Kür, mit dem Hinweis
  „Anmeldung per SSO“; ohne „Nur SSO“ bleibt alles wie bisher. **(FE 8)** „Kennwort setzen“
  bleibt möglich; das Kennwort ändern unter Mein Konto ist von „Nur SSO“ nicht betroffen (7.16).

## 5. Zuordnung PDH-Konto ↔ Anbieter-Identität (gegen Kontoübernahme)

Grundsatz: Eine **gespeicherte Bindung** an eine stabile Kennung des Anbieters:

- **Entra:** Tenant-GUID `tid` + Objekt-ID `oid` (in `issuer` steht der Aussteller mit GUID,
  in `subject` die `oid`). `sub` ist bei Entra je App verschieden („pairwise“) und würde bei
  einer neuen App-Registrierung alle Bindungen entwerten; `oid` bleibt im Tenant gleich. **(FE 9)**
- **Andere Anbieter:** `iss` + `sub` aus dem geprüften ID-Token.

E-Mail dient höchstens **einmal** zum Finden des Kontos beim ersten Login; danach zählt nur die
Bindung. Eine gebundene Identität zeigt nie auf ein anderes Konto, ein Konto hat je Anbieter
höchstens eine Bindung.

Reihenfolge beim Callback (nach der Token-Prüfung aus 7.6):

1. **Bindung vorhanden** → dieses Konto. Inaktiv oder Systembenutzer → abweisen.
2. **Entra, keine Bindung:**
   a. `tid` = ermittelte Tenant-GUID (7.1) und `acct` = 0 (Mitglied). Fehlt `acct`, entscheidet
      die Graph-Prüfung in b.
   b. **Graph-Prüfung** mit dem App-Token (`microsoftDirectoryToken`,
      `microsoft_directory_sync.go:423`): `GET /users/{oid}` mit
      `userType, accountEnabled, mail, userPrincipalName`. Nur wenn `userType = Member` (keine
      `#EXT#`-UPN), `accountEnabled = true` und `mail` bzw. UPN **genau einem** aktiven
      PDH-Benutzer entspricht (Vergleich 7.10). Der Claim `email` des Tokens zählt bei Entra
      **nie** allein. Ist der App-Token nicht verfügbar → kein Rückfall, Ablehnung mit Hinweis
      „Konto unter Mein Konto selbst verbinden oder Administrator fragen“.
   c. `microsoft_directory_users` wird **nicht** als Quelle einer Bindung genutzt – nur in
      „Anmeldung testen“ als Hinweis angezeigt. **(FE 1)**
3. **Anderer Anbieter, keine Bindung**, nur wenn „Zuordnung über E-Mail“ an:
   `email_verified = true` (fehlend = nein), Domäne nach dem letzten `@` **exakt** in der
   Liste (kein Endungs-Treffer), bei Google zusätzlich `hd` exakt in der Liste, genau ein aktiver
   PDH-Benutzer mit dieser E-Mail.
4. **Konten mit hohen Rechten werden nie über E-Mail gebunden** (Schritt 2b und 3), sondern nur
   über „Mit … verbinden“ unter Mein Konto: Rolle `admin` oder eines der Rechte
   `system.sso`, `system.manage_roles`, `system.manage_users`, `system.server_config` überall.
   Sonst könnte, wer die E-Mail eines solchen Kontos ändern darf, die erste Bindung lenken.
   **(FE 10)**
5. Das gefundene Konto darf an diesen Anbieter **noch keine** Bindung haben.
6. Gefunden → **Bindung speichern** (`bound_via` = `email` bzw. `self`, E-Mail zum Zeitpunkt
   der Bindung) und im Anmeldeprotokoll „SSO-Bindung angelegt“ vermerken. Nicht gefunden,
   mehrdeutig oder hohe Rechte → abweisen (4.1 Nr. 3).

**Selbst verbinden** (Mein Konto): Start nur per POST mit CSRF aus einer Sitzung; im Cookie
`mode=link` und die Kennung der Person. Der Callback verlangt dieselbe angemeldete Person
(gleiches `pdh_token` am selben Host, deshalb führt der Knopf auf die Adresse der Seite, wenn sie
in der Liste aus 7.3 steht, sonst zuerst zum Anmelden unter `PDH_PUBLIC_URL`), prüft Gast/Tenant
wie in 2a und dass die Identität noch nirgends gebunden ist. Keine neue Sitzung.

Weitere Regeln:

- Ändert sich die E-Mail beim Anbieter oder im PDH, bleibt die Bindung.
- Jede Änderung der E-Mail eines Benutzers im PDH, der noch keine Bindung hat, steht im
  Anmeldeprotokoll („E-Mail geändert, durch …“). **(FE 11)**
- **Gebundene Konten werden nie über E-Mail neu gebunden.**
- **Wechsel von Issuer oder Tenant** eines Anbieters: Die Seite fragt nach und löscht beim
  Speichern alle Bindungen dieses Anbieters (sonst Abbruch); `checked_at` wird zurückgesetzt.
  Ohne das wären alle gebundenen Personen ausgesperrt (Eindeutigkeit `provider_id, user_id`).
  **(FE 12)**
- Bindung lösen: danach greift beim nächsten Login wieder 2./3. bzw. „Mit … verbinden“.
- Systembenutzer (`is_system_user`) werden nie gebunden und nie per SSO angemeldet.

## 6. Datenmodell (Migration 357 `357_sso_oidc`, gebaut als 276, dann 355 und 356)

```sql
-- Anbieter. kind 'entra' nimmt Tenant/Client-ID/Secret aus den Server-Einstellungen
-- (PDH_MICROSOFT_*), kind 'oidc' hat eigene Werte.
CREATE TABLE sso_providers (
    id             uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    kind           text NOT NULL CHECK (kind IN ('entra','oidc')),
    label          text NOT NULL,                  -- „Microsoft“, „Keycloak“ …
    issuer         text NOT NULL DEFAULT '',       -- bei 'entra' aus der Tenant-GUID gebildet
    tenant_guid    text NOT NULL DEFAULT '',       -- nur 'entra': beim Prüfen ermittelt
    client_id      text NOT NULL DEFAULT '',
    client_secret  text NOT NULL DEFAULT '',       -- enc:v1:… (PDH_SETTINGS_KEY), nie im Klartext
    scopes         text NOT NULL DEFAULT 'openid profile email',
    email_match    boolean NOT NULL DEFAULT false, -- nur 'oidc'
    email_domains  text NOT NULL DEFAULT '',       -- kommagetrennt; Pflicht, wenn email_match
    prompt_login   boolean NOT NULL DEFAULT true,  -- Kontoauswahl/neu anmelden erzwingen
    rp_logout      boolean NOT NULL DEFAULT false, -- beim Abmelden auch beim Anbieter
    enabled        boolean NOT NULL DEFAULT false,
    sort           int NOT NULL DEFAULT 0,
    checked_at     timestamptz,                    -- letzter grüner „Prüfen“
    checked_fp     text NOT NULL DEFAULT '',       -- Fingerabdruck der geprüften Werte
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    updated_by     uuid REFERENCES users(id) ON DELETE SET NULL
);
CREATE UNIQUE INDEX sso_providers_one_entra ON sso_providers (kind) WHERE kind = 'entra';

-- Bindung PDH-Konto ↔ Identität beim Anbieter (Entra: issuer mit Tenant-GUID, subject = oid).
CREATE TABLE sso_identities (
    id             uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    provider_id    uuid NOT NULL REFERENCES sso_providers(id) ON DELETE CASCADE,
    issuer         text NOT NULL,
    subject        text NOT NULL,
    user_id        uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    bound_via      text NOT NULL CHECK (bound_via IN ('email','self')),
    email_at_bind  text NOT NULL DEFAULT '',
    display_name   text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    last_login_at  timestamptz,
    UNIQUE (issuer, subject),
    UNIQUE (provider_id, user_id)
);

-- Weitere Basis-Adressen für die Rückkehr (7.3), eine je Zeile.
-- app_settings Schlüssel 'sso_extra_urls' (kein eigenes Schema nötig).

-- Ausnahme von „Nur SSO“ je Benutzer.
ALTER TABLE users ADD COLUMN IF NOT EXISTS sso_password_exempt boolean NOT NULL DEFAULT false;

-- Recht
INSERT INTO permissions (key, label, category) VALUES
  ('system.sso', 'Anmeldung per SSO einrichten, „Nur SSO“ schalten, Ausnahmen festlegen', 'System & Sicherheit')
ON CONFLICT (key) DO NOTHING;
-- an alle Rollen, die system.server_config überall haben (wie 237 mit manage_roles)
INSERT INTO role_permissions (role_id, permission_id)
SELECT DISTINCT r.id, p.id FROM roles r CROSS JOIN permissions p
WHERE p.key = 'system.sso' AND EXISTS (
  SELECT 1 FROM role_permissions rp JOIN permissions o ON o.id = rp.permission_id
  WHERE rp.role_id = r.id AND rp.department_id IS NULL AND o.key = 'system.server_config')
ON CONFLICT DO NOTHING;

-- Damit niemand ausgesperrt wird: aktive Benutzer mit Rolle admin sind zunächst Ausnahme.
UPDATE users SET sso_password_exempt = true WHERE active AND role = 'admin';
```

- Firmenschalter „Nur SSO“: `app_settings` Schlüssel `auth_sso_only` = `1`/`0`
  (`core_settings.go:578`). Gelesen **nur** über `ssoOnly(ctx)` (7.18).
- `checked_at`/`checked_fp`: Jede Änderung an Issuer, Client-ID oder Secret setzt `checked_at`
  auf NULL; bei Entra vergleicht `ssoOnly`/die Anmeldeseite den Fingerabdruck von
  `PDH_MICROSOFT_TENANT_ID`, `…_CLIENT_ID`, `…_CLIENT_SECRET` mit `checked_fp` – weicht er ab,
  gilt der Anbieter als ungeprüft (Warnung). **(FE 4)**
- Die Migration in `migrations/checksums.txt` eintragen (`PDH_MIGRATIONS_APPEND=1 go test
  ./pkg/database -run TestMigrationsFrozen`). Kennungen über `pdh_uuid_v7()` (UUID-Regel).
- Keine Zustandstabelle für laufende Anmeldungen (7.2) – geht damit auch am Spiegel.

## 7. Sicherheit

1. **Discovery und Issuer.**
   - **Entra:** immer der Tenant-Endpunkt `https://login.microsoftonline.com/<Tenant>/v2.0`,
     nie `common`. `PDH_MICROSOFT_TENANT_ID` darf GUID oder Domänenname sein; `common`,
     `organizations`, `consumers` werden beim „Prüfen“ abgelehnt. „Prüfen“ lädt die Discovery
     einmal mit dem eingetragenen Text, liest die GUID aus `issuer` und speichert sie
     (`tenant_guid`); danach gilt der Issuer `https://login.microsoftonline.com/<GUID>/v2.0`.
     Vorlagen mit `{tenantid}` werden nie übernommen. `tid` muss die GUID sein. **Gäste**
     kommen über den Tenant-Endpunkt durch (sie bekommen `tid` des eigenen Tenants) – deshalb
     `acct` und die Graph-Prüfung in 5.2. Token-Endpunkt bei Entra **fest gebildet**, nicht aus
     der Discovery. **(FE 9)**
   - **Andere Anbieter:** Issuer aus der Einstellung, muss exakt dem `issuer` der Discovery
     entsprechen.
   - Discovery und JWKS **erst bei Bedarf** laden, nie beim Start des Servers; je Server
     zwischenspeichern (JWKS bei unbekanntem `kid` einmal neu laden, höchstens alle 5 min).
     Nach einem Abruffehler den letzten guten Stand bis zu 24 h weiter nutzen. **(FE 13)**
   - Abrufe über einen eigenen http-Client: nur https (Ausnahme 7.4), keine Weiterleitung auf
     http, Ziele mit Loopback-, Link-local- und Metadaten-Adressen gesperrt, Zeitlimit 10 s,
     Antwort höchstens 1 MiB, Proxy aus der Umgebung. Der Client wird go-oidc und `x/oauth2`
     ausdrücklich übergeben (`oidc.ClientContext`). **(FE 14)**
2. **PKCE, state, nonce an Cookie gebunden.** `GET /login/sso/start?p=<anbieter>&next=…` erzeugt
   `state`, `nonce`, `code_verifier` (je 32 Byte) und legt sie mit Anbieter-ID, Redirect-URI,
   Issuer, `next`, Modus (`login`/`test`/`link`), ggf. Personenkennung und Zeit in ein
   **verschlüsseltes, kurzlebiges Cookie `__Host-pdh_sso`** (AES-GCM, Schlüssel abgeleitet aus
   dem JWT-Schlüssel mit Zweck „pdh/sso-state/v1“, wie `encryptMicrosoftToken`,
   `microsoft_account.go:395`; `HttpOnly`, `Secure`, `Path=/`, `SameSite=Lax`, 10 min). Das
   Präfix `__Host-` verhindert, dass eine Nachbar-Subdomain (z. B. Nextcloud) ein eigenes Cookie
   unterschiebt (Login-CSRF). `Secure` folgt dem Schema der Basis-Adresse (7.3) bzw. der
   Proxy-Regel von `mcpSecure`, nie ungeprüft `X-Forwarded-Proto`. **(FE 15)** Der Callback
   vergleicht `state` zeitkonstant, löscht das Cookie immer und prüft `nonce`. Kein
   Datenbankeintrag → beide Server und der Spiegel können den Callback bedienen (gleicher
   JWT-Schlüssel, 3.5) – auch wenn zwischen Start und Rückkehr die Rollen tauschen.
3. **Rückkehradressen (Mix-up-Schutz).** Je Anbieter eine eigene Rückkehradresse
   `<Basis>/login/sso/callback/<anbieter-id>` (RFC 9700 §4.4.2: bei mehr als einem Anbieter
   Pflicht). Der Callback verlangt, dass die Anbieter-ID im Pfad der im Cookie gleicht; meldet
   die Discovery `authorization_response_iss_parameter_supported`, muss `iss` in der Antwort dem
   Issuer im Cookie gleichen (RFC 9207). Token-Endpunkt immer aus dem Anbieter im Cookie, nie aus
   der Anfrage. **(FE 16)**
   **Basis-Adressen:** `PDH_PUBLIC_URL` plus die „weiteren Adressen“ von `/admin/sso`. Liegt der
   Host der Anfrage in dieser Liste, bleibt die Anmeldung dort (Cookie und Sitzung am selben
   Host, Zone wie im Haus); sonst führt der Knopf zuerst auf `<PDH_PUBLIC_URL>/login/sso/start`.
   Ohne `PDH_PUBLIC_URL` und ohne weitere Adressen kein SSO (Prüfen meldet es). „Prüfen“ zeigt
   alle daraus entstehenden URIs zum Eintragen. Läuft die Rückkehr über den Cloudflare-Tunnel,
   hat die Sitzung die Zone „aussen“ – das steht im Handbuch. **(FE 5)**
   `next` wird mit `loginNext` (`handler.go:2836`) auf lokale Pfade begrenzt.
4. **Nur https oder Firmennetz** (wie `mcpSecure`): Basis-Adressen und Issuer müssen https sein;
   http nur, wenn der Host eine private Adresse bzw. ein Name im Firmennetz ist (Keycloak im
   Labor, Testverbund). Entra verlangt für Web-Apps ohnehin https (außer `localhost`).
5. **Antwortweg:** `response_mode=query` fest (bei `form_post` käme das Cookie mit
   `SameSite=Lax` nicht mit). Der Callback endet immer sofort mit 302 – auch Fehler werden erst
   nach einer Weiterleitung angezeigt, damit `code` nicht in einer gerenderten Seite steht;
   `Referrer-Policy: no-referrer`. Protokolle von nginx/cloudflared vor dem PDH speichern die
   volle Adresse samt `code`; PKCE macht ihn dort wertlos (Handbuch).
6. **ID-Token-Prüfung** mit go-oidc und eigenen Ergänzungen (go-oidc v3 prüft weder `nonce`
   noch `azp` noch das Alter von `iat`; `exp` ohne Toleranz, `nbf` mit fest 5 min):
   - `SupportedSigningAlgs = {RS256, PS256, ES256}` ausdrücklich (kein `none`, kein HS*).
   - go-oidc mit `SkipExpiryCheck`; danach selbst: `exp` + 2 min > jetzt, `iat` nicht älter als
     10 min und nicht mehr als 2 min in der Zukunft, `nonce` gleich, `azp` = Client-ID, wenn
     vorhanden, bei Entra `tid` und `acct`. Eine Ablehnung wegen der Zeit bekommt im Protokoll
     den eigenen Grund „uhrzeit weicht ab“. **(FE 17)**
   - Access- und Refresh-Token werden nicht verwendet und nicht gespeichert.
7. **Kontoauswahl:** Microsoft mit `prompt=select_account`, andere Anbieter `prompt=login`
   (abschaltbar, `prompt_login`) – damit an einem gemeinsam genutzten PC nicht still die vorige
   Person angemeldet wird.
8. **PDH-Sitzung wie die normale Anmeldung:** gemeinsamer Abschluss
   `ssoFinish(w, r, user, amr, extra)` → `issueSessionWith(user, sessionTTL, "sso", origin,
   {"sso": <Anbieter-ID>})` → `setSessionCookie` → `authLog` → `loginNext`. Gleiche Laufzeit,
   `jti`, Rückzug beim Abmelden. `ssoFinish` braucht keine Anbieter-Claims, damit auch
   `/sso/nextcloud` ihn nutzt. Die Laufzeit des ID-Tokens verlängert die Sitzung nicht.
9. **Abmelden:** lokal wie heute. Mit `rp_logout` zusätzlich Weiterleitung an den
   `end_session_endpoint` mit `client_id` und `post_logout_redirect_uri` (ohne `id_token_hint`,
   das ID-Token wird nicht gespeichert). Vorgabe aus. **(FE 6)**
10. **E-Mail-Vergleich:** Unicode NFC, dann ASCII-Kleinschreibung nur für A–Z, Leerraum
    entfernt; Adressen mit Nicht-ASCII-Zeichen im lokalen Teil werden nie zugeordnet (Go- und
    PostgreSQL-`lower()` unterscheiden sich bei ß und İ). **(FE 18)**
11. **Deaktivierte Benutzer:** beim Callback abgewiesen; bestehende Sitzungen enden bei der
    nächsten Anfrage. Gesperrt beim Anbieter → keine neue Anmeldung; laufende Sitzung bis zum
    Ablauf (siehe 1).
12. **Protokoll ohne Geheimnisse:** `authLog(r, ok, "sso", <Anbieter: E-Mail oder sub>, …)`,
    nie Code, Token, `state`, `nonce`. `sensitiveParams` (`request_log.go:61`, Teilstring) um
    `state`, `nonce`, `sig`, `error_description` ergänzen (`id_token` ist über `token` schon
    abgedeckt). Fehlermeldungen des Anbieters gekürzt nur im Protokoll.
13. **Bremse:** gescheiterte Callbacks (falscher `state`, ungültiges Token, kein Konto) zählen
    als Fehlversuch des Absenders (`authSenderBlocked`/`authFailSender`, `auth_check.go:250–262`);
    gesperrter Absender bekommt keinen Start. `/login/sso/start` je Absender höchstens 20 je
    Minute.
14. **Spiegel:** Bindung vorhanden → Anmeldung möglich, Spiegel-Regel wie bei Kennwort
    (`mirrorLoginAccept`/`mirrorLoginRefused`); `last_login_at` wird dort nicht geschrieben.
    Erste Bindung, „Mit … verbinden“ und „Prüfen“ am Spiegel → abweisen mit Hinweis auf den
    aktiven Server. `/login/sso/*` sind GET-Routen ohne Eintrag in `mirrorAllowedWrite`; die
    POST-Starts für Test und Verbinden schreiben nicht.
15. **Wartung:** Start **und** Callback prüfen die Wartungssperre (sie kann dazwischen beginnen).
    Während der Wartung gilt nur `/wartung/anmelden` mit Kennwort für Inhaber des Abbruch-Rechts
    (`maint_lock.go:631`) – diese müssen bei „Nur SSO“ Ausnahme sein; die Seite warnt sonst.
16. **„Nur SSO“ zentral in `verifyPassword`, vor dem Vergleich.** Die Prüfung sitzt im selben
    Schritt wie `accept` (`auth_check.go:321–326`): vor `verify`, unabhängig von dessen
    Ergebnis, und wird mit `accept` verknüpft – auch wenn `accept == nil` ist (Override,
    Wartung, Terminal). Ist „Nur SSO“ an und das Konto weder Ausnahme noch Systembenutzer (mit
    der Einschränkung in 17), gilt ein richtiges Kennwort wie ein falsches: gleiche Antwort,
    gleiches Zählen wie beim Spiegel, Grund im Protokoll „nur sso“. **(FE 19)** Damit sind alle
    Kennwort-Wege aus 3.2 abgedeckt (Anmeldeseite, Schnittstelle, Wartung, Override, Terminal,
    Bildschirmschoner) – siehe Frage F1. **Ausgenommen** ist nur das Verfahren
    `"passwort-aendern"` (Mein Konto): Kennwort ändern bleibt möglich. Karten, PIN,
    Gerätesitzungen, App, MCP, Leitstand, Easy-Mode bleiben unberührt (Entscheidung 3).
    „Kennwort vergessen/zurücksetzen“ schickt für Nicht-Ausnahmen keine Mail (gleiche Antwort,
    Hinweis aus 4.1 Nr. 5). Wächter-Test: jeder Aufrufer von `verifyPassword` steht in einer
    Liste der `method`-Strings mit „gilt“/„ausgenommen“.
    Folge: Wer bei „Nur SSO“ aus Gewohnheit sein Kennwort eingibt, sammelt Fehlversuche an
    seinem Konto (nur der Kennwort-Weg wird gebremst). Die Anmeldeseite zeigt deshalb bei
    „Nur SSO“ das Kennwortfeld eingeklappt mit „nur Ausnahmen“.
17. **Systembenutzer und „Nur SSO“:** Systembenutzer sind von „Nur SSO“ ausgenommen (Terminals,
    Wandbildschirme). Damit daraus kein Umweg wird: Ist „Nur SSO“ an, darf `is_system_user` nur
    setzen oder entfernen, wer `system.sso` hat; jede Änderung steht im Anmeldeprotokoll
    (`UserSaveWeb` und Schnittstelle). **(FE 20)**
18. **Notfallweg:** `ssoOnly(ctx)` liest **zuerst die
    Prozess-Umgebung** `PDH_AUTH_SSO_ONLY` (nur `os.Getenv`, nicht die Kopie in
    `server_settings`): `off` schaltet „Nur SSO“ ab und sperrt das Einschalten auf der Seite;
    danach `app_settings.auth_sso_only`. Zusätzlich wirkt „Nur SSO“ nur, solange mindestens ein
    Anbieter **angeboten** ist (4.1 Nr. 1) – fällt die Microsoft-Einrichtung weg, ist die
    Kennwort-Anmeldung von selbst wieder offen (Warnung im Protokoll). **(FE 21)** Weitere
    Sperre: Die letzte aktive Ausnahme mit `system.sso` kann nicht deaktiviert, entfernt,
    herabgestuft oder aus den Ausnahmen genommen werden, solange „Nur SSO“ an ist. **(FE 22)**
    Handbuch: Einzelserver (`.env` ändern, `systemctl restart pdh`) und Verbund (in beiden
    `.env`, beide Server neu starten). Ein Befehl ohne Neustart (z. B. `pdh-ha sso off`) ist
    nicht Teil dieses Pakets.
19. **Client-Secret:** für `oidc` verschlüsselt in `sso_providers.client_secret` mit derselben
    Verschlüsselung wie die Server-Einstellungen (Hilfen in `pkg/config` exportieren), im
    Formular nie zurückgegeben („gesetzt“ / leer lassen = unverändert). Für `entra` keine Kopie.
20. **Sitzungen nach Änderungen:** „Bindung lösen“, Abschalten eines Anbieters und Einschalten
    von „Nur SSO“ beenden laufende Sitzungen nicht (bis zu deren Ablauf). Im Handbuch genannt;
    „Sitzungen einer Person beenden“ ist eine spätere Erweiterung.

## 8. Rechte

- Neu: **`system.sso`** („System & Sicherheit“), nur überall (in `gateRules` mit
  `gateEverywhere`), per Migration an alle Rollen mit `system.server_config` überall. Prüft:
  Seite `/admin/sso`, Anbieter anlegen/ändern/prüfen/testen/löschen, „Nur SSO“ schalten,
  Ausnahmen setzen, Bindungen anderer lösen, `is_system_user` ändern bei „Nur SSO“ (7.17).
- **Bindung lösen** bei sich selbst: jeder angemeldete Benutzer (Mein Konto). Bei anderen:
  `system.sso` **oder** `system.manage_users` am Benutzer (`hasPermRec`), aber nur bei Konten,
  deren Rechte man selbst hat (wie `mayGrant`).
- **Selbst verbinden:** jeder angemeldete Benutzer, nur für sich.
- Kein Recht erlaubt, einer anderen Person eine Identität zuzuordnen (5, **(FE 1)**).
- Rechte weitergeben nur, wer sie hat (`mayGrant`) – unverändert.
- **Anbieter löschen:** System hat kein eigenes `.admin`-Recht; endgültiges Löschen eines
  Anbieters samt Bindungen mit `system.sso` und Nachfrage (Anzahl der Bindungen wird genannt);
  nicht möglich, solange er der letzte angebotene Anbieter bei „Nur SSO“ ist. **(FE 23)**
- Handbuch „Administration“ und `### Sicherheit` im Änderungsprotokoll nachziehen.

## 9. Handbuch, Oberfläche und Änderungsprotokoll

- `web/templates/help.gohtml`: im Kapitel `users` Abschnitt „Mit Microsoft anmelden“ (So
  geht's, Ablehnung ohne Konto, selbst verbinden, Bindung lösen); im Kapitel `admin` Abschnitt
  „Anmeldung per SSO einrichten“ (Entra mit einem Klick, Keycloak/andere, Prüfen, Anmeldung
  testen, weitere Adressen, Nur SSO, Ausnahmen, Notfallweg für Einzelserver und Verbund,
  Austritt: auch im PDH deaktivieren, Meldung „AADSTS50011“ = Redirect-URI fehlt in Entra,
  abgelaufenes Secret, Ausfall des Anbieters, Uhrzeit/NTP, Zone „aussen“ bei Rückkehr über den
  Tunnel, nichts am Cloudflare-Tunnel zu ändern, solange derselbe Name gilt). Seitenkennung `sso`
  in `data-pages` des Kapitels `admin` (`TestHelpCoversAllPages`); Bildschirmfoto-Bereiche
  mitpflegen (`TestHelpChaptersMatch`).
- Navigation: `sso` in den Bereich Verwaltung (`nav_areas.go:35`), Seitenvorlage
  „Einstellungen“ (`page_templates.go`, `TestEveryPageExactlyOneTemplate`), Menüband.
- Beide Rahmen: `/admin/sso` und die Karte unter Mein Konto im klassischen (`base.gohtml`,
  Goldens `TestClassicTopbarUnchanged`, `classic_admin_*` unverändert) und im neuen Rahmen.
  Die Ecke „Anmelden“ für Gäste und der Knopf „Anmelden“ im Leitstand führen auf `/login` und
  damit auf die Regel aus 7.3.
- `login.gohtml` hat einen eigenen Kopf: Knöpfe in Fiori und Fluent, hell/dunkel, Farben aus
  `tokens.css` (`TestColorLiteralsRatchet`); Anbietersymbole als SVG im Repository
  (`TestNoExternalAssets`).
- Texte über `t`/`pdhT` mit Übersetzungen (alle Sprachdateien).
- Skizze in `widgets/help_figures.gohtml` für die Anmeldeseite anpassen.
- `CHANGELOG.md` `## [0.82.143] – <Datum>`:
  - Neu: Anmelden mit Microsoft oder einem anderen Anbieter (OpenID Connect) …
  - Neu: Seite „Anmeldung per SSO“ unter Verwaltung …
  - Sicherheit: Schalter „Nur SSO“ …; neues Recht „Anmeldung per SSO einrichten“ für alle
    Rollen mit Server-Einstellungen; Administratoren sind zunächst Ausnahme.
  - Sicherheit: Start aus Nextcloud nur noch einmal je Link, nur über die eingetragene
    Nextcloud-Kennung (nicht mehr über den Benutzernamen), mit Anmeldeprotokoll und Bremse.
    Wer in Nextcloud startet und im PDH keine Nextcloud-Kennung eingetragen hat, muss sie
    eintragen lassen.

## 10. Ansätze

**A – `github.com/coreos/go-oidc/v3` + `golang.org/x/oauth2` (empfohlen).**
Bewährte Prüfung von Discovery, JWKS-Wechsel, Signaturverfahren, `iss`/`aud`; PKCE über
`oauth2.GenerateVerifier`/`S256ChallengeOption`. `x/oauth2` wird direkt, `go-oidc` (mit
`go-jose/v4`) neu – beim Bau jeweils die neueste Version. Eigener Code bleibt: Zuordnung,
Cookie, Zeit-/`nonce`-/`azp`-Prüfung (7.6), Rechte, Oberfläche. Lizenz Apache-2.0, in
`THIRD_PARTY_LICENSES.md` eintragen.

**B – Eigene Prüfung mit `golang-jwt/v5`.** Keine neue Abhängigkeit, aber JWKS-Abruf,
Schlüsselwechsel, RSA/EC-Schlüssel aus JWK, `kid`-Suche und alle Grenzfälle selbst. Nicht
empfohlen.

**C – Über Nextcloud (`user_oidc` + `/sso/nextcloud`).** Setzt eine Nextcloud voraus und hat
die Lücken aus 3.3. Nicht geeignet.

**Empfehlung: A.**

## 11. Risiken

- **Falsch eingerichtete Entra-App** (Redirect-URI, Secret abgelaufen) → niemand kommt per SSO
  rein. Gegenmittel: Prüfen-Knopf, Handbuch (AADSTS50011, Secret), Ausnahmen, Notfallweg.
- **Anbieter oder Internet fällt aus, während „Nur SSO“ an ist** → Büro-Arbeitsplätze ohne
  Ausnahme kommen nicht hinein; Karten/PIN, Terminals und Leitstand laufen weiter. Gegenmittel:
  zwischengespeicherte Discovery/JWKS (7.1), Ausnahmen, Notfallweg; siehe Frage F3.
- **Aussperren bei „Nur SSO“**: Bedingungen beim Einschalten (4.2), letzte Ausnahme geschützt
  (7.18), Admins als Ausnahme per Migration, `PDH_AUTH_SSO_ONLY=off`, „Nur SSO“ wirkt nur mit
  angebotenem Anbieter.
- **Gemeinsam genutzte PCs**: stille Anmeldung als Vorgänger → Kontoauswahl (7.7).
- **Sitzung überlebt Sperre beim Anbieter** bis zum Ablauf → Handbuch: PDH-Konto deaktivieren.
- **Zeitabweichung** > 2 min → Tokens abgelehnt; Prüfen zeigt die Abweichung beider Server und
  zum Anbieter; Handbuch NTP/chrony; eigener Protokollgrund.
- **Rollentausch zwischen Start und Rückkehr**: trägt, weil der Zustand im Cookie liegt;
  Erst-Bindungen am Spiegel scheitern mit Hinweis.
- **Verwechslung mit der Kalender-Verbindung**: gleiche App, andere Zwecke und Routen.
- **Neue Abhängigkeiten** (Ansatz A): Sicherheitsmeldungen verfolgen.

## 12. Entscheidungen des Anwenders zu den offenen Fragen (09.12.2026)

- **F1 „Terminal ausnehmen“:** Bei „Nur SSO“ gilt das Kennwort normaler Benutzer nicht mehr
  (Anmeldeseite, Schnittstelle `POST /api/v1/users/login`, Wartung), **außer** am
  Anlagenterminal (Benutzer und Kennwort, Override) und beim Entsperren des Bildschirmschoners –
  dort gilt es weiter. Karte und PIN bleiben immer. Umsetzung: die `method`-Strings dieser
  Wege stehen in der Liste „ausgenommen“ des Wächter-Tests (7.16).
- **F2 „Eigener Schalter, Vorgabe aus“:** Schalter „Start aus Nextcloud bei Nur SSO erlauben“
  (`app_settings.sso_nextcloud_allowed`), Vorgabe aus.
- **F3 „Ja, mit Hinweis“ – vorsichtig gebaut:** Bei „Nur SSO“ öffnet das PDH die
  Kennwort-Anmeldung von selbst wieder, wenn der Anbieter nicht erreichbar ist. Festlegungen:
  - Zählt nur ein **echter Verbindungsfehler** (Netz, Zeitlimit, TLS) oder **HTTP 5xx** bei
    Discovery, JWKS oder Token-Endpunkt. Nie bei Prüffehlern von Tokens, nie bei 4xx, falscher
    Signatur, falschem `state` o. Ä.
  - Festgestellt nur durch einen **Hintergrund-Prüflauf** (alle 60 s, nur am aktiven Server,
    je angebotenem Anbieter ein Abruf der Discovery). Anfragen von außen lösen nichts aus.
  - Erst wenn der Ausfall **mindestens 5 Minuten durchgehend** bestätigt ist (jeder Lauf in der
    Zeit schlägt mit Verbindungsfehler/5xx fehl); ein einziger Erfolg setzt den Zähler zurück.
    Der Stand liegt in der Datenbank (`app_settings.sso_outage_since`, `sso_outage_open`), damit
    beide Server dasselbe sehen.
  - Sobald der Anbieter wieder erreichbar ist, schließt der nächste Lauf die Kennwort-Anmeldung
    **sofort** wieder.
  - Meldung an Inhaber von `system.sso` (Statusleiste über `/health`-Meldungen der Seite, und
    Mail), Protokolleintrag bei Beginn und Ende.
  - Je Firma abschaltbar: „Kennwort bei Ausfall des Anbieters öffnen“
    (`app_settings.sso_outage_open_enabled`), **Vorgabe an**.
  - Die Ausnahmen gelten ohnehin immer weiter.
  - Mehrere Anbieter: offen erst, wenn **alle** angebotenen Anbieter ausgefallen sind.
## 13. Grobe Bauaufgaben

- **B0** `git fetch`, `VERSION` und `migrations/` gegen `origin/main` prüfen.
- **B1** Migration 357 + `checksums.txt`; Recht; `users.sso_password_exempt`.
- **B2** Abhängigkeiten `go-oidc/v3`, `x/oauth2` direkt, neueste Versionen;
  `THIRD_PARTY_LICENSES.md`.
- **B3** `internal/web/sso_provider.go`: Anbieter laden (Entra aus `microsoftCfg`, Tenant-GUID,
  Fingerabdruck), „angeboten“, Discovery-/JWKS-Zwischenspeicher je Server, eigener http-Client
  (7.1), Verschlüsselung des Secrets.
- **B4** `internal/web/sso_login.go`: Start, Callback je Anbieter, Cookie `__Host-pdh_sso`,
  Prüfung (7.6), Zuordnung (5), Bremse, Spiegel, Wartung, gemeinsamer Abschluss `ssoFinish`.
- **B5** „Nur SSO“: `ssoOnly(ctx)` mit Umgebung zuerst, Prüfung in `verifyPassword` vor dem
  Vergleich, Ausnahme `passwort-aendern`, `LoginForgotPost`, Schutz der letzten Ausnahme,
  `is_system_user` nur mit `system.sso`; Wächter-Test über die `method`-Strings.
- **B6** Seite `/admin/sso` (Karten, weitere Adressen, Prüfen, Anmeldung testen, Nur SSO,
  Ausnahmen, Löschen); Navigation, Seitenvorlage, Menüband, beide Rahmen.
- **B7** Mein Konto und Benutzerverwaltung: Bindung anzeigen, selbst verbinden, lösen, Haken
  Ausnahme; Kennwort beim Anlegen Kür bei „Nur SSO“; Protokoll der E-Mail-Änderung.
- **B8** `login.gohtml`: Knöpfe, Meldungen, Nur-SSO-Darstellung, Hinweis bei „Kennwort
  vergessen“; Fiori/Fluent, hell/dunkel; kein Knopf an Terminal/Kiosk.
- **B9** `/sso/nextcloud`: einmalige Links (verbrauchte Signaturen bis zum Ablauf in der
  Datenbank, am Spiegel abweisen), Zuordnung nur über `nextcloud_user_id`, keine
  Systembenutzer, `loginNext` statt `safeLocalPath`, Abschluss über `ssoFinish`, Schalter aus F2.
- **B10** `sensitiveParams` um `state`, `nonce`, `sig`, `error_description` ergänzen.
- **B11** Handbuch, Skizze, Übersetzungen, `CHANGELOG.md`, `VERSION`.
- **B12** Labor `deploy/lab/keycloak` (siehe Testplan).

## 14. Testplan

**Automatisch (ohne Netz):** ein OIDC-Anbieter im Test (`httptest` mit erzeugtem RSA- und
EC-Schlüssel, Discovery, JWKS, Token-Endpunkt) und ein nachgebildeter Graph:

- Gutfall: Bindung über E-Mail, zweiter Login über Bindung, Sitzung mit `amr=sso`, `jti`,
  Laufzeit wie Kennwort; `next` nur lokal; Selbst verbinden.
- Abweisung: falscher/fehlender `state`, fehlendes/abgelaufenes/fremdes Cookie, Anbieter-ID im
  Pfad ≠ Cookie, `iss`-Parameter fremd, `nonce` falsch, `aud` fremd, `azp` fremd, `iss` fremd,
  `exp` abgelaufen (mit/ohne 2 min Toleranz), `iat` zu alt, `alg: none`, HS256 mit dem
  öffentlichen Schlüssel, unbekannter `kid` (JWKS neu laden, dann ablehnen), `email_verified`
  false/fehlend, Domäne nicht erlaubt bzw. nur Endungs-Treffer, `hd` falsch, zwei PDH-Konten mit
  derselben E-Mail, Konto schon an andere Identität gebunden, Konto mit hohen Rechten über
  E-Mail, inaktiver Benutzer, Systembenutzer, `error=access_denied`.
- Entra: Tenant als Domänenname → GUID; `common`/`organizations` abgelehnt; fremder `tid`;
  `acct = 1`; Gast (`userType = Guest`, `#EXT#`); `accountEnabled = false`; App-Token nicht
  verfügbar; Zeile in `microsoft_directory_users` allein bindet nicht; Bindung über `oid`
  überlebt eine neue Client-ID.
- Issuer-/Tenant-Wechsel: Nachfrage, Bindungen gelöscht, `checked_at` leer.
- Testmodus: keine Sitzung, keine Bindung, auch bei gebundener Identität.
- Spiegel: Bindung vorhanden → Anmeldung; keine Bindung → Hinweis, nichts geschrieben;
  Regel C (nur Admins); Start an Server A, Rückkehr an Server B (gleicher Schlüssel).
- Wartung: beginnt zwischen Start und Callback → abgewiesen.
- „Nur SSO“: jeder Kennwort-Weg aus 3.2 mit Ausnahme/ohne; Kennwort ändern unter Mein Konto
  geht; Laufzeit unabhängig vom Kennwort (Prüfung vor dem Vergleich); Karte und PIN unberührt;
  `PDH_AUTH_SSO_ONLY=off` (Umgebung schlägt Datenbank, Einschalten gesperrt); kein angebotener
  Anbieter → Kennwort offen; letzte Ausnahme mit `system.sso` geschützt; `is_system_user` ohne
  `system.sso` abgelehnt; Einschalten ohne geprüften Anbieter bzw. ohne eigene Bindung
  abgelehnt; Kennwort vergessen schickt keine Mail.
- Ohne Anbieter und ohne Netz: Server startet, Kennwort-Anmeldung geht.
- Kein SSO-Knopf an Terminal und Kiosk.
- Nextcloud: Link zweimal → zweites Mal abgewiesen; Zuordnung über `username` nicht mehr;
  `next=/\evil.com` → `/`.
- Rechte: `/admin/sso` ohne `system.sso` 403; Bindung lösen fremd ohne Recht 403, bei höherem
  Konto 403, in fremder Abteilung mit `system.manage_users` nur dort.
- Protokoll: kein Code, Token, `state`, `nonce`, `sig` in `authLog` und Anfrage-Protokoll.
- Abmelden: Token zurückgezogen wie bei Kennwort.

**Labor (Integration, `-tags integration`):** `deploy/lab/keycloak/compose.yaml` mit
`quay.io/keycloak/keycloak` (`start-dev --import-realm`, `KC_HOSTNAME` fest gesetzt, damit der
Aussteller für Server und Browser gleich ist). Realm-Datei im Repository: Client `pdh`
vertraulich, Redirect `http://localhost:8090/login/sso/callback/*`, weitere Redirects für den
Testverbund werden beim Einrichten per Umgebungsvariable ergänzt (keine internen Adressen im
Repository); Benutzer mit bestätigter und unbestätigter E-Mail, einer mit gleicher E-Mail wie ein
PDH-Konto, einer ohne PDH-Konto. http-Aussteller mit privater Adresse ist nach 7.4 erlaubt.
Test `TestSSOKeycloakLab` meldet sich per HTTP-Client am Keycloak-Formular an und durchläuft den
Callback gegen die Labor-Datenbank; übersprungen, wenn Keycloak nicht läuft. Vor dem Test die Uhr
des Containers prüfen (Docker Desktop/WSL2 geht nach dem Ruhezustand oft nach).

**Browser:** lokal und am Testverbund mit Keycloak. Am Testverbund vorher nur lesend
feststellen, welche `PDH_PUBLIC_URL` gilt; die Adresse des Testverbunds wird als „weitere
Adresse“ eingetragen. Vorher prüfen, dass beide Server den Keycloak auf dem Windows-Rechner
erreichen (Firewall). Anmeldeseite, `/admin/sso`, Mein Konto, Benutzer bearbeiten in beiden
Rahmen, Fiori/Fluent, hell/dunkel, 320–1366 px, 120–160 %; Nur SSO an/aus; Prüfkonto danach
sperren. **Microsoft Entra ist am Testverbund nicht prüfbar** (Entra verlangt https, der
Testverbund läuft über http) – **Microsoft echt** nur durch den Anwender (Redirect-URIs in Entra
eintragen, Anmeldung testen, dann einschalten), auf 10.10.0.202 nur mit Sicherung.

## 15. Festlegungen beim Entwurf

- **FE 1** Keine Bindung durch Dritte: `microsoft_directory_users` ist keine Quelle einer Bindung
  (manuelle Zuordnung ohne Rangprüfung); dafür „Mit … verbinden“ unter Mein Konto
  (`bound_via = 'self'`); `bound_via = 'admin'` entfällt.
  **Ergänzt (Anwender 16.12.2026: „Ja“):** Das **Vormerken** einer erwarteten Kennung durch Administratoren
  (`sso_expected`, `bound_via = 'expected'`) bleibt. Es bindet nicht selbst, sondern erst die erste Anmeldung mit
  genau dieser Kennung; Bedingungen: Recht `system.sso` überall, höherer Rang, Bestätigung mit Kennwort oder frischer
  Sitzung, 30 Tage gültig, Ersteller wird beim Verbrauch erneut geprüft, Rollen-/Rechtewechsel löscht die Vormerkung,
  Beförderung löst so entstandene Bindungen.
- **FE 2** `/sso/nextcloud` wird im selben Paket sicher gemacht (B9) – Sicherheitsfehler, keine
  Wahlfrage; offen bleibt nur F2.
- **FE 3** „Kennwort vergessen“ bei „Nur SSO“ zeigt einen allgemeinen Hinweis, keine Antwort je Konto.
- **FE 4** Entra-Zeile entsteht beim ersten Speichern; `checked_at` wird bei Änderungen leer,
  bei Entra über einen Fingerabdruck der drei `PDH_MICROSOFT_*`-Werte.
- **FE 5** Weitere Basis-Adressen für die Rückkehr (Vorgabe leer); Anmeldung bleibt am Host der
  Anfrage, wenn er in der Liste steht; Zone „aussen“ über den Tunnel wird dokumentiert.
- **FE 6** Abmelden beim Anbieter je Anbieter einschaltbar, Vorgabe aus (alte F2).
- **FE 7** „Anmeldung testen“ startet per POST mit CSRF, Modus und Person im Cookie, nie Sitzung
  oder Bindung.
- **FE 8** Bei „Nur SSO“ ist das Kennwort beim Anlegen eines Benutzers Kür.
- **FE 9** Entra: Tenant-GUID über die Discovery ermitteln, Bindung an `tid` + `oid`,
  Token-Endpunkt fest gebildet, `common`/`organizations`/`consumers` abgelehnt.
- **FE 10** Konten mit hohen Rechten werden nie über E-Mail gebunden, nur selbst.
- **FE 11** Änderung der E-Mail eines ungebundenen Kontos steht im Anmeldeprotokoll.
- **FE 12** Wechsel von Issuer oder Tenant löscht nach Nachfrage alle Bindungen des Anbieters.
- **FE 13** Discovery/JWKS erst bei Bedarf, letzter guter Stand bis 24 h weiter nutzbar.
- **FE 14** Eigener http-Client für alle Abrufe (https, keine internen Ziele, 10 s, 1 MiB).
- **FE 15** Cookie `__Host-pdh_sso` mit `Path=/`, `Secure` nach Schema der Basis-Adresse.
- **FE 16** Eine Rückkehradresse je Anbieter, `iss` in der Antwort prüfen, wenn angeboten.
- **FE 17** go-oidc mit `SkipExpiryCheck`, `exp`/`iat`/`nonce`/`azp`/`tid`/`acct` selbst geprüft;
  eigener Protokollgrund „uhrzeit weicht ab“.
- **FE 18** E-Mail-Vergleich NFC + ASCII-Kleinschreibung; Nicht-ASCII nie zugeordnet; bei
  E-Mail-Zuordnung sind Domänen Pflicht, Vorgabe der E-Mail-Zuordnung aus.
- **FE 19** „Nur SSO“ wird vor dem Kennwortvergleich geprüft und zählt wie ein falsches Kennwort
  (wie beim Spiegel); Kennwort ändern unter Mein Konto ausgenommen.
- **FE 20** Bei „Nur SSO“ ändert nur `system.sso` den Haken Systembenutzer, mit Protokoll.
- **FE 21** `PDH_AUTH_SSO_ONLY=off` wird zuerst aus der Prozess-Umgebung gelesen und sperrt das
  Einschalten; „Nur SSO“ wirkt nur, solange ein Anbieter angeboten ist.
- **FE 22** Die letzte aktive Ausnahme mit `system.sso` ist bei „Nur SSO“ geschützt.
- **FE 23** Anbieter löschen mit `system.sso` und Nachfrage, kein eigenes `.admin`-Recht (alte F5);
  Admins sind per Migration zunächst Ausnahme und können später verringert werden (alte F3).
