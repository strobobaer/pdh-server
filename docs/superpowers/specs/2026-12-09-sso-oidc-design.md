# Entwurf: Anmeldung per SSO (OpenID Connect) – 0.82.143

Stand: 09.12.2026 · Branch `feature/sso-oidc` (Arbeitsordner `D:/pdh-sso`, ab `origin/main` 0.82.136)
Geplante Version **0.82.143**, Migration **276** (höchste auf `origin/main`: 270; 271–275 sind
reserviert). Vor dem Bau beides erneut gegen `origin/main` prüfen.

Entscheidungen des Anwenders (09.12.2026, wörtlich gewählt):

1. **„Allgemein OIDC, Microsoft vorbelegt“**
2. **„Abweisen, Admin legt an“**
3. **„Beides, je Firma abschaltbar“**

---

## 1. Zweck

Mitarbeiter melden sich mit dem Konto an, das sie ohnehin haben (Microsoft 365 / Entra ID,
Keycloak, Authentik, Google Workspace …), statt mit einem eigenen PDH-Kennwort. Ein Klick auf
„Mit Microsoft anmelden“, beim Anbieter anmelden (oft schon geschehen), zurück im PDH.
Die Firma kann die Kennwort-Anmeldung für normale Benutzer abschalten („Nur SSO“) – dann
gilt beim Austritt: Konto beim Anbieter sperren, und die Person kommt auch nicht mehr ins PDH.

## 2. Ziele und Nicht-Ziele

**Ziele**

- Standard OpenID Connect: Authorization Code Flow mit PKCE (S256), `state`, `nonce`,
  Prüfung des ID-Tokens über Discovery (`/.well-known/openid-configuration`) und JWKS.
- Microsoft Entra ID mit einem Klick: Tenant, Client-ID und Secret aus den Server-Einstellungen
  (Reiter Microsoft 365) werden wiederverwendet, nichts doppelt eintragen.
- Weitere Anbieter über dieselbe Einstellung: Aussteller-Adresse, Client-ID, Secret.
- Nur vorhandene, aktive PDH-Benutzer. Wer kein Konto hat, wird abgewiesen; der Administrator
  legt Konten an wie bisher.
- Sichere Zuordnung Konto ↔ Anbieter-Identität, ohne Kontoübernahme über eine gleiche E-Mail.
- Kennwort-Anmeldung bleibt; Firmenschalter „Nur SSO“ mit festen Ausnahmen.
- Läuft im Verbund (beide Server, Spiegel nur lesen) und hinter dem Cloudflare-Tunnel.

**Nicht-Ziele (dieses Paket)**

- Kein SAML.
- Kein automatisches Anlegen von Benutzern beim ersten SSO-Login.
- Kein Abgleich von Rollen oder Abteilungen aus Gruppen/Claims des Anbieters.
- Kein Back-Channel-Logout (Anbieter meldet Abmeldung ans PDH).
- Keine SSO-Anmeldung in der PDH-App und an Terminals (App-Geräte werden weiter im Browser
  gekoppelt – der Browser darf dafür per SSO angemeldet sein).

**Spätere Erweiterungen** (nur genannt): Rollen/Abteilungen aus Entra-Gruppen; automatisches
Anlegen mit Vorgaberolle; Sperre der PDH-Sitzungen, wenn der Verzeichnisabgleich
`accountEnabled = false` meldet; Back-Channel-Logout; SAML; SSO in der PDH-App (AppAuth +
PKCE mit System-Browser).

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
  nur lokale Pfade).
- Token: `issueSession` / `issueSessionWith` (`auth_check.go:637–648`) setzen `amr` (Art der
  Anmeldung) und `loc` (Zone); Laufzeit `sessionTTL` (`auth_check.go:629–634`) – normal
  `PDH_AUTH_TOKENDURATION` (Standard 24 h, `server_config.go:57`), Systembenutzer im Haus
  „läuft nicht ab“. `users.Service.IssueToken` (`internal/core/users/service.go:123–143`)
  setzt `sub`, `role`, `exp`, `iat` und die zufällige `jti`.
- Prüfung je Anfrage: `parseSessionToken` (`handler.go:3021–3056`, nur HS256),
  `sessionUser` (`handler.go:3066–3090`) lädt den Benutzer neu – `GetByID` liefert nur
  aktive (`internal/core/users/repository.go:107`), ein deaktivierter Benutzer verliert damit
  sofort jede Sitzung. `authMiddleware` (`handler.go:3092–3177`) lässt `/login` und alles
  unter `/login/` ohne Sitzung durch (`handler.go:3101`).
- Schnittstelle: `middleware.Auth` (`pkg/middleware/middleware.go:128–186`) nimmt Bearer oder
  Cookie; Rückzug über `SetSessionRevokedCheck` (`middleware.go:47`).
- Abmelden: `Logout` (`handler.go:2928–2941`) zieht genau dieses Token zurück
  (`revokeRequestSession`, `session_revoke.go:128`; Fingerabdruck ohne Signatur
  `session_revoke.go:117`; gemeinsam für beide Server, 30 s Zwischenspeicher
  `session_revoke.go:17–30`) und leitet auf `/global/`.
- Protokoll: `authLog` (`request_log.go:194`) schreibt Verfahren, Anmeldename, Grund; die
  Anfrage-Protokollierung maskiert Parameter mit `token`, `code`, `secret` … (`request_log.go:61–79`)
  – `state` und `id_token` sind nicht in der Liste.
- Herkunft/Zonen: `requestOrigin` (`auth_nets.go:413`), `Zone()` = server/innen/aussen
  (`auth_nets.go:374–381`).
- MCP verlangt https oder Firmennetz: `mcpSecure` (`mcp.go:87–115`) – Vorbild für die
  SSO-Regel.

### 3.2 Alle Wege, auf denen heute eine Sitzung entsteht

| Weg | Beleg | Prüfung |
|---|---|---|
| Anmeldeseite, Kennwort | `handler.go:2846`, `2869` | `checkPasswordAt` |
| Anmeldeseite, Karte | `handler.go:2893`, `2916` | `checkCardAt` |
| Schnittstelle `POST /api/v1/users/login` | `internal/core/users/handler.go:65`, `90–134`; `auth_check.go:653–673` | `checkPasswordAt` |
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

### 3.3 Vorhandenes SSO aus Nextcloud

`NextcloudSSOHandler` (`nextcloud_sso.go:27–87`): HMAC über Benutzer und Zeit, 2 Minuten
gültig (`nextcloud_sso.go:48–52`), aber **nicht einmalig**; Zuordnung über
`nextcloud_user_id` **oder `username`** (`nextcloud_sso.go:94–107`); stellt das Token selbst
aus, ohne `amr`/`loc`, immer 24 h (`nextcloud_sso.go:66–73`); kein `authLog`, keine
Spiegel-Regel, keine Bremse. Der Weg geht an `issueSession` vorbei. → Siehe Bauaufgabe B9
(auf den gemeinsamen Abschluss umstellen) und offene Frage F4.

### 3.4 Microsoft-Verbindungen (getrennte Zwecke!)

- Konfiguration `MicrosoftOAuthConfig` (`microsoft_account.go:44–52`): ClientID, ClientSecret,
  RedirectURL, TenantID, Teams-Felder; gesetzt aus `cfg.Microsoft` (`cmd/server/main.go:346–350`,
  `server_config.go:601–603`). Felder in den Server-Einstellungen, Reiter „Microsoft 365“
  (`server_config.go:82–90`, Text dort schon „Anmeldung mit Microsoft …“).
- **Kalender/Teams** je Benutzer (`microsoft_account.go:179–323`): PKCE + `state` in der Tabelle
  `microsoft_oauth_states` (`migrations/050`), Authority **`common`** bzw. `consumers`
  (`microsoft_account.go:29–34`), Callback `/account/microsoft/callback` (`handler.go:656`)
  setzt eine **angemeldete** Person voraus (`microsoft_account.go:254`). Zweck: Zugriff auf
  Graph mit Refresh-Token – **keine Anmeldung**. Wird nicht wiederverwendet, nur die
  App-Registrierung.
- **Verzeichnisabgleich** (`microsoft_directory_sync.go:323–396`): App-Token per
  `client_credentials` am Tenant (`:423–430`), ordnet Entra-Benutzer über
  `lower(trim(email))` einem aktiven PDH-Benutzer zu (`:350–353`) und speichert
  `(tenant_id, microsoft_user_id = Entra-Objekt-ID oid, pdh_user_id)` in
  `microsoft_directory_users` (`migrations/051`: PK `(tenant_id, microsoft_user_id)`,
  `UNIQUE (tenant_id, pdh_user_id)`); manuelle Zuordnung `MicrosoftDirectoryAssignWeb`
  (`:218`). Diese Zuordnung ist die beste Grundlage für den ersten SSO-Login mit Microsoft.
- **Nextcloud mit Microsoft** (`microsoft_directory_sync.go:68–112`): richtet in Nextcloud
  `user_oidc` über den Update-Agenten ein – betrifft Nextcloud, nicht das PDH.

### 3.5 Einstellungen und Geheimnisse

- Server-Einstellungen in `server_settings`, Rangfolge Umgebung > Datenbank > Datei
  (`pkg/config/dbstore.go:21–25`), Geheimnisse AES-GCM mit `PDH_SETTINGS_KEY`
  (`dbstore.go:76–126`, Präfix `enc:v1:`). Die Datenbank ist im Verbund gemeinsam.
- Firmen-/Programmeinstellungen in `app_settings` (`core_settings.go:562–592`).
- Öffentliche Adresse `PDH_PUBLIC_URL` (`server_config.go:42`), Rückfall auf Host der Anfrage
  in `publicBaseURL` (`labels.go:79–91`).

### 3.6 Spiegel und Wartung

- Der Spiegel nimmt nur ausgewählte Schreibanfragen an (`mirror.go:43–53`); seine Datenbank
  ist nur lesbar. Lässt er gerade nur Administratoren zu, gilt eine richtige Anmeldung eines
  anderen wie eine falsche (`mirrorLoginAccept`, `mirror.go:399–409`).
- Während der Wartung melden sich nur Inhaber des Abbruch-Rechts mit Kennwort an
  (`maint_lock.go:627–664`).

### 3.7 Rechte und Bibliotheken

- Kategorien `permCategoryOrder` (`rbac_guard.go:71–76`), passende: „System & Sicherheit“.
  Muster für die Vergabe per Migration: `migrations/237_mcp_tokens.up.sql:26–36`.
- `go.mod`: `go 1.27.4` (Zeile 3), `github.com/golang-jwt/jwt/v5 v5.2.1` (Zeile 14),
  `golang.org/x/oauth2 v0.37.0 // indirect` (Zeile 112). **`github.com/coreos/go-oidc` und
  `go-jose` fehlen.**

## 4. Ablauf aus Sicht des Anwenders

### 4.1 Anmelden

1. Anmeldeseite: unter dem Kennwort-Formular je eingeschaltetem Anbieter ein Knopf
   „Mit Microsoft anmelden“ (bzw. „Mit <Name> anmelden“), mit Symbol des Anbieters.
   Ist „Nur SSO“ an, steht der Knopf **oben**, das Kennwort-Formular ist eingeklappt unter
   „Mit Kennwort anmelden (nur Ausnahmen)“.
2. Klick → Anbieter (Kontoauswahl wird immer angezeigt, siehe 7.6) → zurück ins PDH → Startseite
   bzw. die Seite aus `?next=`.
3. **Ablehnung ohne Konto:** „Für dieses Microsoft-Konto gibt es im PDH kein aktives Konto.
   Bitte wende dich an deinen PDH-Administrator.“ – mit dem Namen/der Adresse, die der Anbieter
   gemeldet hat, damit der Administrator weiß, was er anlegen muss. Der Administrator sieht
   den Versuch im Anmeldeprotokoll.
4. Weitere Meldungen: „Anmeldung abgebrochen“, „Anmeldung abgelaufen – bitte noch einmal“,
   „Am Spiegelserver ist die erste Anmeldung mit Microsoft nicht möglich – bitte den aktiven
   Server verwenden“, „Zu viele Versuche“.

### 4.2 Einrichten (Verwaltung → Anmeldung per SSO)

Neue Seite `/admin/sso` (Seitenkennung `sso`, Vorlage Einstellungen), Recht `system.sso`:

- **Karte „Microsoft (Entra ID)“**: zeigt, ob Tenant, Client-ID und Secret in den
  Server-Einstellungen stehen (Link dorthin). Schalter „Anmeldung mit Microsoft anbieten“.
  Darunter die **Redirect-URI zum Eintragen in Entra** (`https://<öffentliche Adresse>/login/sso/callback`)
  mit Kopier-Knopf und eine kurze Anleitung (App-Registrierung → Authentifizierung → Plattform
  „Web“ → Redirect-URI; Token-Konfiguration → optionaler Claim `email`).
- **Karte „Weiterer Anbieter (OpenID Connect)“** (Keycloak, Authentik, Google Workspace …):
  Anzeigename, Aussteller-Adresse (Issuer), Client-ID, Client-Secret, Zuordnung über E-Mail
  ja/nein, erlaubte E-Mail-Domänen (optional), Schalter „anbieten“.
- **Knopf „Prüfen“** je Anbieter: lädt Discovery und JWKS, prüft Issuer, https, Redirect-URI
  und zeigt das Ergebnis (wie die Tests der Server-Einstellungen, `env_takeover.go:24–79`).
- **Knopf „Anmeldung testen“**: führt den echten Ablauf im Testmodus durch, legt **keine**
  Sitzung und **keine** Bindung an, sondern zeigt: gemeldete Angaben (Name, E-Mail,
  bestätigt ja/nein, Tenant, Gast ja/nein) und welches PDH-Konto zugeordnet würde und warum.
- **Karte „Nur SSO“**: Schalter „Kennwort-Anmeldung nur noch für Ausnahmen“. Einschalten nur,
  wenn (a) mindestens ein Anbieter eingeschaltet und geprüft ist, (b) die einschaltende Person
  selbst gebunden ist oder Ausnahme ist und (c) mindestens ein aktiver Benutzer mit
  `system.sso` Ausnahme ist. Darunter die Liste der Ausnahmen.

### 4.3 Benutzer

- **Mein Konto** (`/account`, `AccountPage`, `microsoft_account.go:120`): Karte
  „Anmeldung per SSO“ – gebunden an „Microsoft – max@firma.de, seit 09.12.2026, zuletzt …“,
  Knopf „Bindung lösen“ (mit Nachfrage; bei „Nur SSO“ Hinweis, dass die nächste Anmeldung
  neu bindet bzw. ohne Ausnahme nur noch per SSO geht).
- **Benutzerverwaltung** (Benutzer bearbeiten): dieselbe Anzeige, „Bindung lösen“ für
  Berechtigte (7.11), Haken „Ausnahme: darf sich mit Kennwort anmelden“ (nur `system.sso`).
- Bei Konten ohne Kennwort (nur SSO) bleibt „Kennwort setzen“ möglich.

## 5. Zuordnung PDH-Konto ↔ Anbieter-Identität (gegen Kontoübernahme)

Grundsatz: **Bindung über Aussteller + `sub`** (`iss`, `sub` aus dem geprüften ID-Token).
E-Mail dient höchstens **einmal** zum Finden des Kontos beim ersten Login; danach zählt nur
noch die gespeicherte Bindung. Eine gebundene Identität kann nie auf ein anderes Konto zeigen,
ein Konto hat je Anbieter höchstens eine Bindung.

Reihenfolge beim Callback:

1. **Bindung vorhanden** (`sso_identities` mit `issuer`, `subject`) → dieses Konto. Ist es
   inaktiv oder Systembenutzer → abweisen.
2. **Microsoft (Entra)**, keine Bindung:
   a. `tid` muss der eingetragene Tenant sein (Issuer ist tenant-gebunden, siehe 7.1).
   b. **Verzeichniszuordnung:** `microsoft_directory_users` mit `tenant_id = tid` und
      `microsoft_user_id = oid` → `pdh_user_id`. Das ist die vom Abgleich bzw. vom
      Administrator festgelegte Zuordnung.
   c. Sonst **Rückfall über E-Mail nur mit Graph-Prüfung:** mit dem vorhandenen App-Token
      (`microsoftDirectoryToken`, `microsoft_directory_sync.go:423`) `GET /users/{oid}` mit
      `userType, accountEnabled, mail, userPrincipalName` lesen. Nur wenn `userType = Member`
      (kein Gast, keine `#EXT#`-UPN), `accountEnabled = true` und `mail` bzw. UPN genau einer
      aktiven PDH-E-Mail entspricht (`lower(trim())`, genau ein Treffer). Der Claim `email`
      des Tokens wird bei Entra **nie** allein verwendet – Entra garantiert seine Bestätigung
      nicht. Ist der App-Token nicht verfügbar → kein Rückfall, Ablehnung mit Hinweis
      „Verzeichnisabgleich ausführen oder Konto zuordnen“.
3. **Anderer Anbieter**, keine Bindung, nur wenn am Anbieter „Zuordnung über E-Mail“ an:
   `email_verified = true` (fehlend = nein), E-Mail-Domäne in der Liste erlaubter Domänen
   (falls gesetzt), genau ein aktiver PDH-Benutzer mit dieser E-Mail, der noch **keine**
   Bindung an diesen Anbieter hat.
4. Gefunden → **Bindung speichern** (`issuer`, `subject`, `user_id`, Art der Zuordnung
   `directory` / `email` / `admin`, E-Mail zum Zeitpunkt der Bindung) und im Anmeldeprotokoll
   „SSO-Bindung angelegt“ vermerken. Nicht gefunden oder mehrdeutig → abweisen (4.1 Nr. 3).

Weitere Regeln:

- Ändert sich später die E-Mail beim Anbieter, bleibt die Bindung (sie hängt an `sub`).
  Ändert der Administrator die E-Mail im PDH, bleibt sie ebenfalls.
- **Gebundene Konten werden nie über E-Mail neu gebunden**: Hat Konto X schon eine Bindung an
  Anbieter A, wird eine zweite Identität von A mit derselben E-Mail abgewiesen (Schutz, wenn
  beim Anbieter ein neues Konto mit alter Adresse entsteht).
- Administratoren können eine Bindung lösen; danach greift beim nächsten Login wieder 2./3.
- Systembenutzer (`is_system_user`) werden nie gebunden und nie per SSO angemeldet
  (vgl. Karte, `auth_check.go:535`).

## 6. Datenmodell (Migration 276 `276_sso_oidc`)

```sql
-- Anbieter. kind 'entra' nimmt Tenant/Client-ID/Secret aus den Server-Einstellungen
-- (PDH_MICROSOFT_*), kind 'oidc' hat eigene Werte.
CREATE TABLE sso_providers (
    id             uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    kind           text NOT NULL CHECK (kind IN ('entra','oidc')),
    label          text NOT NULL,                 -- „Microsoft“, „Keycloak“ …
    issuer         text NOT NULL DEFAULT '',      -- leer bei 'entra' (aus Tenant gebildet)
    client_id      text NOT NULL DEFAULT '',
    client_secret  text NOT NULL DEFAULT '',      -- enc:v1:… (PDH_SETTINGS_KEY), nie im Klartext
    scopes         text NOT NULL DEFAULT 'openid profile email',
    email_match    boolean NOT NULL DEFAULT true, -- nur 'oidc'
    email_domains  text NOT NULL DEFAULT '',      -- kommagetrennt, leer = alle
    enabled        boolean NOT NULL DEFAULT false,
    sort           int NOT NULL DEFAULT 0,
    checked_at     timestamptz,                   -- letzter grüner „Prüfen“
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    updated_by     uuid REFERENCES users(id) ON DELETE SET NULL
);
CREATE UNIQUE INDEX sso_providers_one_entra ON sso_providers (kind) WHERE kind = 'entra';

-- Bindung PDH-Konto ↔ Identität beim Anbieter.
CREATE TABLE sso_identities (
    id             uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    provider_id    uuid NOT NULL REFERENCES sso_providers(id) ON DELETE CASCADE,
    issuer         text NOT NULL,
    subject        text NOT NULL,
    user_id        uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    bound_via      text NOT NULL CHECK (bound_via IN ('directory','email','admin')),
    email_at_bind  text NOT NULL DEFAULT '',
    display_name   text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    last_login_at  timestamptz,
    UNIQUE (issuer, subject),
    UNIQUE (provider_id, user_id)
);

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
  (`core_settings.go:578`). **Notfallweg:** Umgebungsvariable `PDH_AUTH_SSO_ONLY=off` schaltet
  ihn ab, unabhängig von der Datenbank (Server-Einstellungen: Umgebung hat Vorrang,
  `dbstore.go:21–25`) – im Handbuch beschrieben.
- Die Migration in `migrations/checksums.txt` eintragen (`PDH_MIGRATIONS_APPEND=1 go test
  ./pkg/database -run TestMigrationsFrozen`). Kennungen über `pdh_uuid_v7()` (UUID-Regel).
- Keine Zustandstabelle für laufende Anmeldungen (siehe 7.2) – geht damit auch am Spiegel.

## 7. Sicherheit

1. **Discovery und Issuer.** Entra: immer der **Tenant-Endpunkt**
   `https://login.microsoftonline.com/<Tenant>/v2.0` (nicht `common` wie der Kalender,
   `microsoft_account.go:29–34`) – dann ist `iss` fest und nur Konten des eigenen Tenants
   kommen durch; zusätzlich `tid` = Tenant prüfen. Andere Anbieter: Issuer aus der Einstellung,
   muss exakt dem `issuer` der Discovery entsprechen. Discovery und JWKS werden je Server
   zwischengespeichert (JWKS bei unbekanntem `kid` einmal neu laden, höchstens alle 5 min).
   Abrufe nur mit https, Zeitlimit 10 s, Antwort höchstens 1 MiB.
2. **PKCE, state, nonce an Cookie gebunden.** `GET /login/sso/start?p=<anbieter>&next=…` erzeugt
   `state` (32 Byte), `nonce` (32 Byte), `code_verifier` (32 Byte) und legt sie mit Anbieter,
   `next` und Zeit in ein **verschlüsseltes, kurzlebiges Cookie** `pdh_sso` (AES-GCM, Schlüssel
   abgeleitet aus dem JWT-Schlüssel mit eigenem Zweck „pdh/sso-state/v1“, wie
   `encryptMicrosoftToken`, `microsoft_account.go:395`; `HttpOnly`, `Secure` bei https,
   `SameSite=Lax`, `Path=/login/sso`, 10 min). Der Callback vergleicht `state` zeitkonstant,
   löscht das Cookie immer und prüft `nonce` im ID-Token. Kein Datenbankeintrag nötig → beide
   Server und der Spiegel können den Callback bedienen, solange sie denselben JWT-Schlüssel
   haben (im Verbund gegeben).
3. **Redirect-URI fest:** `<PDH_PUBLIC_URL>/login/sso/callback`. Ohne `PDH_PUBLIC_URL` kein
   SSO (Prüfen meldet es). Läuft die Anmeldeseite unter einer anderen Adresse (z. B. der
   gemeinsamen Adresse 10.10.0.15:8090), führt der Knopf zuerst auf
   `<PDH_PUBLIC_URL>/login/sso/start` – sonst läge das `pdh_sso`-Cookie am falschen Host.
   `next` wird wie bisher mit `loginNext` (`handler.go:2836`) auf lokale Pfade begrenzt.
4. **Nur https oder Firmennetz** (wie `mcpSecure`, `mcp.go:87–115`): `PDH_PUBLIC_URL` muss
   https sein; http nur, wenn der Host eine private Adresse bzw. ein Name im Firmennetz ist und
   der Anbieter es erlaubt (Keycloak im Labor). Entra verlangt für Web-Apps ohnehin https.
5. **ID-Token-Prüfung:** Signatur nur mit Schlüsseln aus dem JWKS, erlaubte Verfahren
   RS256/PS256/ES256 (kein `none`, kein HS*), `aud` enthält die Client-ID, bei mehreren
   Zielgruppen `azp` = Client-ID, `exp`/`iat`/`nbf` mit **2 Minuten Toleranz** für
   Zeitabweichung, `iat` nicht älter als 10 min, `nonce` gleich. Das Access-Token wird nicht
   verwendet und nicht gespeichert, auch kein Refresh-Token.
6. **Kontoauswahl:** Microsoft mit `prompt=select_account` (wie der Kalender,
   `microsoft_account.go:232`), andere Anbieter `prompt=login` abschaltbar – damit an einem
   gemeinsam genutzten PC nicht still die vorige Person angemeldet wird.
7. **PDH-Sitzung wie die normale Anmeldung:** `issueSession(user, "sso", origin)` – gleiche
   Laufzeit, gleiche `jti`, gleiche Cookies über `setSessionCookie`, gleicher Rückzug beim
   Abmelden. Zusätzlicher Claim `sso` = Anbieter-ID (für die Anzeige „angemeldet über
   Microsoft“). Die Laufzeit des ID-Tokens beim Anbieter verlängert die Sitzung nicht.
8. **Abmelden:** lokal wie heute (`handler.go:2928`). Option je Anbieter „beim Abmelden auch
   beim Anbieter abmelden“ (RP-initiated Logout über `end_session_endpoint`, mit
   `id_token_hint` – dafür würde das ID-Token gebraucht; deshalb nur `client_id` +
   `post_logout_redirect_uri`), Vorgabe aus (siehe F2).
9. **Deaktivierte Benutzer:** abgewiesen beim Callback; bestehende Sitzungen enden ohnehin
   bei der nächsten Anfrage (`repository.go:107`). Gesperrt beim Anbieter → keine neue
   Anmeldung; eine laufende PDH-Sitzung bleibt bis zum Ablauf (Grenze, siehe Risiken).
10. **Protokoll ohne Geheimnisse:** `authLog(r, ok, "sso", <Anbieter: E-Mail oder sub>, …)`,
    nie Code, Token, `state`, `nonce`. `state` und `id_token` in `sensitiveParams`
    (`request_log.go:61`) ergänzen. Fehlermeldungen des Anbieters (`error`,
    `error_description`) gekürzt und nur im Protokoll, der Person ein fester Text.
11. **Bremse:** gescheiterte Callbacks (falscher `state`, ungültiges Token, kein Konto) zählen
    als Fehlversuch des Absenders über dieselbe Bremse (`authSenderBlocked`/`authFailSender`,
    `auth_check.go:250–260`); gesperrter Absender bekommt keinen Start. `/login/sso/start` je
    Absender höchstens 20 je Minute.
12. **Spiegel:** Bindung vorhanden → Anmeldung möglich, Spiegel-Regel wie bei Kennwort
    (`mirrorLoginAccept`/`mirrorLoginRefused`); `last_login_at` wird dort nicht geschrieben.
    Erste Bindung am Spiegel → abweisen mit Hinweis auf den aktiven Server (der Spiegel kann
    nicht schreiben). `/login/sso/*` sind GET-Routen und brauchen keinen Eintrag in
    `mirrorAllowedWrite`.
13. **Wartung:** SSO steht während einer Wartungssperre nicht zur Verfügung; dort gilt weiter
    nur `/wartung/anmelden` mit Kennwort für Inhaber des Abbruch-Rechts (`maint_lock.go:631`).
    Deshalb müssen diese Personen bei „Nur SSO“ Ausnahme sein – die Seite warnt, wenn nicht.
14. **„Nur SSO“ zentral erzwingen:** in `verifyPassword` (`auth_check.go:227`) nach dem
    erfolgreichen Vergleich: ist „Nur SSO“ an und das Konto weder Systembenutzer noch Ausnahme,
    gilt der Versuch wie ein falscher (gleiche Antwort, gleiches Zählen, Grund im Protokoll
    „nur sso“). Damit sind alle Kennwort-Wege aus 3.2 abgedeckt, ohne jeden Weg einzeln
    anzufassen. Karten, PIN, Gerätesitzungen, App, MCP, Leitstand, Easy-Mode bleiben unberührt
    (Entscheidung 3). „Kennwort vergessen/zurücksetzen“ wird für Nicht-Ausnahmen still nicht
    ausgeführt (gleiche Antwort wie heute, keine Mail). Wächter-Test über alle Aufrufer von
    `checkPassword*`.
15. **Client-Secret:** für `oidc` verschlüsselt in `sso_providers.client_secret` mit derselben
    Verschlüsselung wie die Server-Einstellungen (Hilfen in `pkg/config` exportieren), im
    Formular nie zurückgegeben („gesetzt“ / leer lassen = unverändert). Für `entra` keine
    Kopie – gelesen aus `microsoftCfg()`.

## 8. Rechte

- Neu: **`system.sso`** („System & Sicherheit“), nur überall (keine Abteilungsebene, in
  `gateRules` mit `gateEverywhere`), per Migration an alle Rollen mit `system.server_config`
  überall. Prüft: Seite `/admin/sso`, Anbieter anlegen/ändern/prüfen/testen, „Nur SSO“
  schalten, Ausnahmen setzen, Bindungen anderer lösen.
- **Bindung lösen** bei sich selbst: jeder angemeldete Benutzer (Mein Konto). Bei anderen:
  `system.sso` **oder** `system.manage_users` am Benutzer (`hasPermRec`, wie Benutzer
  bearbeiten).
- Rechte weitergeben nur, wer sie hat (`mayGrant`) – unverändert.
- Bereichsadministrator: System hat kein `system.admin`; endgültiges Löschen eines Anbieters
  (samt Bindungen) nur mit `system.sso` und Nachfrage. Siehe F5.
- Handbuch „Administration“ und `### Sicherheit` im Änderungsprotokoll nachziehen.

## 9. Handbuch, Oberfläche und Änderungsprotokoll

- `web/templates/help.gohtml`: im Kapitel `users` („Benutzer & Mein Konto“) Abschnitt
  „Mit Microsoft anmelden“ (So geht's, Ablehnung ohne Konto, Bindung lösen); im Kapitel
  `admin` Abschnitt „Anmeldung per SSO einrichten“ (Entra mit einem Klick, Keycloak/andere,
  Prüfen, Anmeldung testen, Nur SSO, Ausnahmen, Notfallweg `PDH_AUTH_SSO_ONLY=off`).
  Seitenkennung `sso` in `data-pages` des Kapitels `admin` (`TestHelpCoversAllPages`).
- Navigation: `sso` in den Bereich Verwaltung (`nav_areas.go:35`), Seitenvorlage
  „Einstellungen“ (`page_templates.go`, `TestEveryPageExactlyOneTemplate`).
- `login.gohtml` hat einen eigenen Kopf: Knöpfe in Fiori und Fluent, hell/dunkel, Farben aus
  `tokens.css`; Anbietersymbole als SVG im Repository (keine fremden Adressen,
  `TestNoExternalAssets`).
- Texte über `t`/`pdhT` mit Übersetzungen (alle Sprachdateien).
- Skizze in `widgets/help_figures.gohtml` für die Anmeldeseite anpassen.
- `CHANGELOG.md` `## [0.82.143] – <Datum>`:
  - Neu: Anmelden mit Microsoft oder einem anderen Anbieter (OpenID Connect) …
  - Neu: Seite „Anmeldung per SSO“ unter Verwaltung …
  - Sicherheit: Schalter „Nur SSO“ …; neues Recht „Anmeldung per SSO einrichten“ für alle
    Rollen mit Server-Einstellungen; Administratoren sind zunächst Ausnahme.

## 10. Ansätze

**A – `github.com/coreos/go-oidc/v3` + `golang.org/x/oauth2` (empfohlen).**
Bewährte Prüfung von Discovery, JWKS-Wechsel, Signaturverfahren, `iss`/`aud`/`exp`; PKCE über
`oauth2.GenerateVerifier`/`S256ChallengeOption`. `x/oauth2` ist schon indirekt drin und wird
direkt, `go-oidc` (mit `go-jose/v4`) neu – beim Bau jeweils die neueste Version
(`go get …@latest`, AGENTS: Bibliotheken aktuell). Eigener Code bleibt: Zuordnung, Cookie,
Rechte, Oberfläche. Nachteil: zwei neue Abhängigkeiten (Lizenz Apache-2.0, in
`THIRD_PARTY_LICENSES.md` eintragen).

**B – Eigene Prüfung mit `golang-jwt/v5`.** Keine neue Abhängigkeit, aber JWKS-Abruf,
Schlüsselwechsel, RSA/EC-Schlüssel aus JWK, `kid`-Suche und alle Grenzfälle selbst – genau die
Stelle, an der Fehler zu Kontoübernahme führen. Nicht empfohlen.

**C – Über Nextcloud (`user_oidc` + `/sso/nextcloud`).** Vorhanden, aber setzt eine Nextcloud
voraus (Integrationen sind optional), der HMAC-Link ist 2 min wiederverwendbar, ordnet auch über
`username` zu und umgeht Bremse, Spiegel-Regel und Protokoll (3.3). Als Weg zur PDH-Anmeldung
nicht geeignet.

**Empfehlung: A.**

## 11. Risiken

- **Falsch eingerichtete Entra-App** (Redirect-URI, Secret abgelaufen) → niemand kommt per SSO
  rein. Gegenmittel: Prüfen-Knopf, Ablaufdatum des Secrets nicht abrufbar → Hinweis im
  Handbuch; Ausnahmen + Notfallweg.
- **Aussperren bei „Nur SSO“**: Bedingungen beim Einschalten (4.2), Admins als Ausnahme per
  Migration, `PDH_AUTH_SSO_ONLY=off`.
- **Gemeinsam genutzte PCs**: stille Anmeldung als Vorgänger → `prompt=select_account`; F2.
- **Sitzung überlebt Sperre beim Anbieter** bis zum Ablauf (Standard 24 h). Spätere
  Erweiterung über den Verzeichnisabgleich.
- **Zeitabweichung** am Server > 2 min → Tokens abgelehnt; Prüfen-Knopf vergleicht die
  Serverzeit mit dem `Date`-Kopf des Anbieters.
- **Spiegel nach Rollentausch**: unbekannte Erst-Bindungen scheitern dort – Hinweis im Text.
- **Verwechslung mit der Kalender-Verbindung**: gleiche App, andere Zwecke und Routen; keine
  gemeinsame Tabelle, keine gemeinsamen Tokens.
- **Neue Abhängigkeiten** (Ansatz A): Sicherheitsmeldungen verfolgen.

## 12. Offene Fragen an den Anwender (je mit Empfehlung)

- **F1 Terminal mit Kennwort bei „Nur SSO“:** Am Anlagenterminal kann man sich heute auch mit
  Benutzer und Kennwort anmelden (`terminal_login.go:104`). Soll das bei „Nur SSO“ für normale
  Benutzer gesperrt sein (Karte/PIN bleiben)? *Empfehlung: ja, sperren – sonst bleibt das
  Kennwort doch ein Weg ins PDH.* Gleiches gilt für Bildschirmschoner-Entsperren mit Kennwort
  (dann mit Karte oder neu per SSO).
- **F2 Abmelden auch beim Anbieter:** *Empfehlung: Vorgabe aus* (Mitarbeiter blieben sonst
  auch aus Outlook/Teams abgemeldet), mit `select_account` gegen stille Anmeldung; einschaltbar
  je Anbieter für gemeinsam genutzte PCs.
- **F3 Ausnahmen per Migration:** Alle aktiven Benutzer mit Rolle `admin` werden Ausnahme.
  *Empfehlung: so lassen;* nach dem Einschalten von „Nur SSO“ kann man sie auf zwei
  Notfall-Konten reduzieren.
- **F4 Nextcloud-Start (`/sso/nextcloud`):** auf den gemeinsamen Abschluss umstellen (Bremse,
  Spiegel-Regel, Protokoll, `issueSession`, einmalige Links) und die Zuordnung über `username`
  streichen? *Empfehlung: ja, im selben Paket* – sonst ist er bei „Nur SSO“ der schwächste Weg.
- **F5 Anbieter löschen:** Darf, wer `system.sso` hat, einen Anbieter samt aller Bindungen
  endgültig löschen (sonst nur ausschalten)? *Empfehlung: ja, mit Nachfrage* – ein eigenes
  `.admin`-Recht für diesen einen Fall lohnt nicht.
- **F6 Schnittstelle `POST /api/v1/users/login` bei „Nur SSO“:** nur noch Systembenutzer und
  Ausnahmen? *Empfehlung: ja* (fällt mit 7.14 automatisch so aus; Fremdprogramme sollten
  Systembenutzer oder MCP-Schlüssel nutzen).

## 13. Grobe Bauaufgaben

- **B1** Migration 276 + `checksums.txt`; Recht; `users.sso_password_exempt`.
- **B2** Abhängigkeiten `go-oidc/v3`, `x/oauth2` direkt, neueste Versionen;
  `THIRD_PARTY_LICENSES.md`.
- **B3** `internal/web/sso_provider.go`: Anbieter laden (Entra aus `microsoftCfg`), Discovery-/
  JWKS-Zwischenspeicher je Server, Verschlüsselung des Secrets (Hilfen aus `pkg/config`).
- **B4** `internal/web/sso_login.go`: `GET /login/sso/start`, `GET /login/sso/callback`,
  Cookie `pdh_sso`, Prüfung, Zuordnung (Abschnitt 5), Bremse, Spiegel, gemeinsamer Abschluss
  `ssoFinish` → `issueSession(…, "sso", …)`, `setSessionCookie`, `authLog`.
- **B5** „Nur SSO“ in `verifyPassword` + `LoginForgotPost`; `PDH_AUTH_SSO_ONLY=off`;
  Wächter-Test über alle `checkPassword*`-Aufrufer.
- **B6** Seite `/admin/sso` (Karten, Prüfen, Anmeldung testen im Testmodus, Nur SSO,
  Ausnahmen); Navigation, Seitenvorlage, Menüband.
- **B7** Mein Konto und Benutzerverwaltung: Bindung anzeigen/lösen, Haken Ausnahme.
- **B8** `login.gohtml`: Knöpfe, Meldungen, Nur-SSO-Darstellung; Fiori/Fluent, hell/dunkel.
- **B9** (F4) `/sso/nextcloud` auf `ssoFinish` umstellen.
- **B10** `sensitiveParams` um `state`, `id_token` ergänzen.
- **B11** Handbuch, Skizze, Übersetzungen, `CHANGELOG.md`, `VERSION`.
- **B12** Labor `deploy/lab/keycloak` (siehe Testplan).

## 14. Testplan

**Automatisch (ohne Netz):** ein OIDC-Anbieter im Test (`httptest` mit erzeugtem RSA- und
EC-Schlüssel, Discovery, JWKS, Token-Endpunkt):

- Gutfall: Bindung über E-Mail, zweiter Login über Bindung, Sitzung mit `amr=sso`, `jti`,
  Laufzeit wie Kennwort; `next` nur lokal.
- Abweisung: falscher/fehlender `state`, fehlendes Cookie, abgelaufenes Cookie, `nonce` falsch,
  `aud` fremd, `azp` fremd, `iss` fremd, `exp` abgelaufen (mit/ohne 2 min Toleranz),
  `alg: none`, HS256 mit dem öffentlichen Schlüssel, unbekannter `kid` (JWKS neu laden, dann
  ablehnen), `email_verified` false/fehlend, Domäne nicht erlaubt, zwei PDH-Konten mit
  derselben E-Mail, Konto schon an andere Identität gebunden, inaktiver Benutzer,
  Systembenutzer, `error=access_denied` vom Anbieter.
- Entra-Regeln mit nachgebildetem Graph: Verzeichniszuordnung über `oid`, fremder `tid`,
  Gast (`userType = Guest`, `#EXT#`), `accountEnabled = false`, App-Token nicht verfügbar.
- Spiegel: Bindung vorhanden → Anmeldung; keine Bindung → Hinweis, nichts geschrieben;
  Regel C (nur Admins).
- „Nur SSO“: jeder Kennwort-Weg aus 3.2 (Anmeldeseite, Schnittstelle, Terminal-Kennwort,
  Override, Schoner, Wartung) mit Ausnahme/ohne; Karte und PIN unberührt;
  `PDH_AUTH_SSO_ONLY=off`; Einschalten ohne geprüften Anbieter bzw. ohne eigene Bindung
  abgelehnt; Kennwort vergessen schickt keine Mail.
- Rechte: `/admin/sso` ohne `system.sso` 403; Bindung lösen fremd ohne Recht 403, in fremder
  Abteilung mit `system.manage_users` nur dort.
- Protokoll: kein Code, Token, `state` in `authLog` und Anfrage-Protokoll.
- Abmelden: Token zurückgezogen wie bei Kennwort.

**Labor (Integration, `-tags integration`):** `deploy/lab/keycloak/compose.yaml` mit
`quay.io/keycloak/keycloak` (`start-dev --import-realm`, Realm-Datei im Repository: Client
`pdh` vertraulich, Redirect `http://localhost:8090/login/sso/callback`, Benutzer mit bestätigter
und unbestätigter E-Mail, einer mit gleicher E-Mail wie ein PDH-Konto, einer ohne PDH-Konto).
Test `TestSSOKeycloakLab` meldet sich per HTTP-Client am Keycloak-Formular an und durchläuft den
Callback gegen die Labor-Datenbank; übersprungen, wenn Keycloak nicht läuft (wie
`TestMssqlBrowseLab`). Docker Desktop muss laufen.

**Browser:** lokal und am Testverbund (über den öffentlichen Namen, weil die Redirect-URI fest
ist) mit Keycloak; Anmeldeseite, `/admin/sso`, Mein Konto, Benutzer bearbeiten in Fiori/Fluent,
hell/dunkel, 320–1366 px; Nur SSO an/aus; Prüfkonto danach sperren. **Microsoft echt** nur durch
den Anwender (Redirect-URI in Entra eintragen, Anmeldung testen, dann einschalten) – auf
10.10.0.202 nur mit Sicherung.
