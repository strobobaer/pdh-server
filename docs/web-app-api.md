# Web-App: die PDH-App im Browser (ab Server 0.82.549)

Quelle im Server: `internal/web/app_web.go` (Anmeldung), `app_web_package.go` (Ablage), `app_view.go` (Adresse der Web-App).

## 1. Ablage

- Der fertige Web-Bau liegt nicht im Repo. Ein Administrator lädt ihn als ZIP unter Verwaltung → App-Geräte hoch
  (`POST /app/web-package`). Oberste Ebene: `index.html` mit `<base href="/app/web/">` und `version.json` mit
  `package_name` = `pdh_app`.
- Ausgepackt nach `uploads/app-web/<Bau>/`, große Dateien zusätzlich als `.gz`. Über `/uploads/` nicht erreichbar.
- `GET /app/web/` liefert die Startseite (nie im Zwischenspeicher), `/app/web/b/<Bau>/…` die Dateien (dauerhaft).

## 2. Schnittstelle

`/app/web/v1/…` entspricht `/api/app/v1/…` mit denselben Antworten. Unterschiede:

- Es zählt die Sitzung am PDH (Cookie); kein Token, keine Signatur, keine Gerätefreigabe. `X-PDH-App-Version` und
  `X-PDH-Once` bleiben Pflicht wie in der App.
- Schreiben geht nur von der eigenen Seite (Herkunftsprüfung). Terminals und der Leitstand bekommen 401.
- Nicht erreichbar (404): `requests`, `setup`, `crew`, `login-qr`, `departments`.
- `app.use` ist nicht nötig. Melden darf, wer es auch am PC darf. `app.forms` gilt weiter.
- `GET /me` enthält zusätzlich `web`: `desktop` (darf ins volle PDH) und `db_key` (Schlüssel für den Speicher dieser
  Person im Browser; nicht im Browser ablegen).

## 3. Anlage öffnen

`GET /app/web/?a=<Anlagen-ID>` öffnet die Web-App (ab 1.9.1) bei dieser Anlage. Dorthin leitet `/a/<id>`, das Ziel der
QR-Codes, die Instandhaltung an Handy und Tablet weiter (`asset_app.go`). `/a/<id>?ansicht=pdh` zeigt immer die Infoseite. `web.desktop` ist
unter der normalen Adresse des PDH für alle `true`.

## 4. Startbild (ab 0.82.552)

Der Server setzt vor `</head>` der `index.html` die CSS-Variablen `--pdh-start` (Bild, fehlt ohne Bild), `--pdh-start-fit`, `--pdh-start-alpha`,
`--pdh-start-logo` (`none`, sobald es ein Bild gibt), `--pdh-start-in`, `--pdh-start-hold` und `--pdh-start-out`. Die Anmeldeseite unter der Adresse der
Web-App und `index.html` erlauben beide den Übergang zwischen Seiten (`@view-transition`); Browser ohne diese Funktion wechseln ohne Überblendung. Das
Startbild der App (`#laden`) bleibt, bis die App `pdhStartDone()` ruft, spätestens 15 Sekunden nach ihrem Start. Ältere ZIP-Dateien beachten die
Variablen nicht und laufen unverändert weiter.
