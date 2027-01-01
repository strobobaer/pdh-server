# Schnittstelle: Anmeldung am PC per QR-Code bestätigen (ab Server 0.82.542)

Für die App-Entwicklung. Quelle im Server: `internal/web/qr_login_app.go`.

## 1. Ablauf

1. Die Person schaltet die Funktion in der App einmal ein (`link`) und gibt dabei einen Code aus ihrer Authenticator-App
   ein. Erst dann zeigt die Anmeldeseite ihr einen QR-Code.
2. Am PC: Benutzername und Kennwort. Es erscheinen ein QR-Code und eine zweistellige Zahl.
3. Die App scannt den Code, lädt die Angaben (`request`) und zeigt sie an.
4. Die Person tippt die Zahl vom PC ein. Danach verlangt die App Fingerabdruck, Gesicht oder PIN und sendet `approve`.
5. Der PC meldet sich von selbst an.

**Pflichten der App** – der Server kann sie nicht prüfen:

- Fingerabdruck, Gesicht oder PIN **vor jedem** `approve` und vor dem Einschalten. Der Geräteschlüssel muss davon abhängen.
- Die Zahl nie vorgeben, nie raten, nie anzeigen: Der Server nennt sie nicht, sie steht nur am PC.
- Bei `same_network: false` deutlich warnen: „Der PC ist nicht im selben Netz wie dein Handy.“
- Nach `reject` den Hinweis zeigen: „Warst du das nicht, ändere sofort dein Kennwort.“
- Bei `app_qr_used` nach `reject` deutlich warnen: Der PC ist schon angemeldet.
- Den QR-Code und den Code aus der Authenticator-App nicht speichern und nicht protokollieren.

## 2. Grundlagen

Basis `/api/app/v1/login-qr`, Anmeldung und Signatur wie bei allen App-Wegen. Schreibende Aufrufe brauchen `X-PDH-Once`
(UUID). Nicht offline sammeln: Ein QR-Code gilt zwei Minuten.

Geeignet sind nur **persönliche** Geräte, die aus einer Anmeldung **mit Zwei-Faktor** freigegeben wurden. Team-Geräte nie.

`GET /api/app/v1/me` nennt unter `features.qr_login`, ob die Funktion eingeschaltet und dieses Gerät geeignet ist.
Ein Server vor 0.82.542 kennt das Merkmal nicht.

Der QR-Code enthält `pdh-login:` und 43 Zeichen. Die App sendet den gescannten Text unverändert als `code`.

## 3. Wege

### `GET /login-qr`

`{"enabled": true, "possible": true, "linked": false}` – eingeschaltet, Gerät geeignet, an diesem Gerät eingeschaltet.

### `POST /login-qr/link`

`{"on": true, "totp": "123456"}` oder `{"on": false}` → `{"linked": true}` bzw. `{"linked": false}`.

`totp` ist der 6-stellige Code aus der **Authenticator-App der Person** und beim Einschalten Pflicht. Grund: Die Freigabe
eines Geräts kann auch ein Verwalter erteilt haben; erst der Code belegt, dass die Person selbst davor sitzt. Ersatzcodes
und das Kennwort gelten hier nicht (`app_qr_totp`, ein Ersatzcode wird dabei nicht verbraucht). Jeder Code gilt nur einmal;
ein falscher zählt als Fehlversuch. Ist die Funktion am Gerät schon eingeschaltet, wird der Code nicht geprüft.

Ausschalten geht ohne Code. Dabei verlieren alle offenen QR-Codes und noch nicht eingelösten Bestätigungen der Person ihre
Gültigkeit.

Die Person bekommt eine Nachricht. Ersatzcode, Zurücksetzen von
Zwei-Faktor und Sperren des Geräts schalten von selbst aus.

### `GET /login-qr/request?code=…`

Dieser Weg, `approve` und `reject` gehen nur, wenn die Funktion an diesem Gerät eingeschaltet ist, sonst
`app_qr_not_linked`.

```json
{"user": "m.muster", "browser": "Edge", "os": "Windows", "ip": "10.10.0.50", "same_network": true,
 "at": "2027-01-01T10:00:00Z", "expires_at": "2027-01-01T10:02:00Z"}
```

`browser`, `os` und `ip` können leer sein. Sie stammen vom PC und sind nur ein Anhaltspunkt.
`same_network` ist nur bei gleicher Adresse oder gleichem Netz wahr (eigenes IPv4-Netz: /24, IPv6: /64), auch wenn beide im
Haus sind.

### `POST /login-qr/approve`

`{"code": "pdh-login:…", "number": "47"}` → `{"state": "approved"}`. `number` ist Text. Dieselbe Bestätigung vom selben Gerät
noch einmal antwortet wieder mit `approved`. Eine falsche Zahl verbraucht den QR-Code.

### `POST /login-qr/reject`

`{"code": "pdh-login:…"}` → `{"state": "rejected"}`. Geht auch kurz nach `approve`, solange der PC noch nicht angemeldet ist.
Ist er es schon, kommt `app_qr_used`. Für abgelaufene oder ersetzte QR-Codes kommt `app_qr_expired`.

## 4. Fehler

Form wie überall: `{"error": "Text", "code": "…"}`.

| Status | `code` | Bedeutung |
| --- | --- | --- |
| 403 | `app_qr_device` | Team-Gerät oder ohne Zwei-Faktor freigegeben |
| 403 | `app_qr_not_linked` | an diesem Gerät nicht eingeschaltet |
| 404 | `app_qr_unknown` | kein Anmelde-Code oder nicht für diese Person |
| 409 | `app_qr_off` | Funktion am Server ausgeschaltet |
| 409 | `app_qr_rejected` | schon abgelehnt |
| 409 | `app_qr_used` | zu spät abgelehnt: Der PC ist bereits angemeldet |
| 410 | `app_qr_expired` | abgelaufen, ersetzt oder schon von einem anderen Gerät bestätigt |
| 422 | `app_qr_number` | falsche Zahl; am PC einen neuen QR-Code holen |
| 422 | `app_qr_totp` | Code aus der Authenticator-App fehlt, ist falsch, schon benutzt oder ein Ersatzcode |
| 422 | `app_invalid_input` | Angaben fehlen oder sind unlesbar |
| 429 | `app_rate_limited` | zu viele Fehlversuche, später erneut |
| 503 | `app_unavailable` | vorübergehend, erneut versuchen |
