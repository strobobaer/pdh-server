# App-Schnittstelle: Team-Gerät

Ein Telefon gehört einem Team (Gruppe aus „Abteilungen & Gruppen“). In der App wird gewählt, wer dabei ist. Danach gilt
jede Aktion für alle Gewählten, ohne Bestätigung. Ab Werk ausgeschaltet („App-Geräte“ → „Team-Geräte erlauben“).
Code: `internal/web/app_crew.go`, Tabellen `app_crews`, `app_crew_members` (Migration 568).

## Auswahl

`GET /api/app/v1/me` enthält am Team-Gerät zusätzlich `team`:

```json
"team": {"name": "Schlosser", "max": 10,
         "people": [{"id": "…", "name": "Erika Muster", "ok": true}],
         "crew": {"id": "…", "members": ["…"], "expires_at": "…"}}
```

`people[].ok = false`: Person ist im Team, aber nicht wählbar (kein Recht „App: nutzen“ oder höhere Rolle als die
verantwortliche Person des Telefons). `crew = null`: Es ist niemand gewählt; `user.id` ist dann leer und `perms` enthält
keine Bereiche.

`POST /api/app/v1/crew` `{"members": ["…"]}` legt eine Auswahl an (1 bis 10 Personen, 12 Stunden gültig) und antwortet
wie `team.crew`. Mit derselben `X-PDH-Once` kommt dieselbe Auswahl zurück.

## Kopfzeilen jeder weiteren Anfrage

| Kopfzeile | Bedeutung |
| --- | --- |
| `X-PDH-Crew` | Kennung der Auswahl |
| `X-PDH-Actor` | Person, die gerade handelt; muss gewählt sein. Fehlt sie, ist es die zuerst gewählte |
| `X-PDH-Crew-At` | Zeitpunkt (RFC 3339), zu dem eine ohne Netz erfasste Aktion entstand |

| Antwort | Bedeutung |
| --- | --- |
| 428 `app_crew_required` | keine gültige Auswahl: fehlt, abgelaufen, Person nicht mehr im Team oder nicht mehr aktiv |
| 403 `app_team_off` | Team-Geräte ausgeschaltet oder das Team gibt es nicht mehr |

Eine abgelaufene Auswahl nimmt der Server nur für schreibende Anfragen an, deren `X-PDH-Crew-At` in ihre Zeit fällt
(± 5 Minuten, höchstens 90 Tage alt). So geht nichts verloren, was ohne Netz erfasst wurde.

## Was für wen gilt

- **Rechte:** nur was alle Gewählten dürfen, auch bei Abteilungen. Mit Zwei-Faktor-Anmeldung zählt der zweite Faktor
  jeder Person.
- **Vorgänge:** `/work` zeigt die offenen Vorgänge aller Gewählten, soweit jede Person sie sehen darf. Beginnen,
  Dazukommen und Herausnehmen gelten für alle. Maßnahmen und Kommentare nennen die übrigen („Beteiligt: …“), der Verlauf
  nennt das Team-Gerät.
- **Zeiten:** jede Person bekommt dieselbe Zeit, sofort gültig. Ist jemand belegt, antwortet der Server 409 mit dem
  Namen und bucht für niemanden. `GET /time/day` nennt in `team` die belegten Minuten der übrigen, ohne Titel.
  Die Antwort auf eine Buchung nennt in `entries` je Person `{id, user}`; zurückgenommen wird jeder Eintrag mit dieser
  Person als `X-PDH-Actor`.
- **Text zur Zeit:** Mit `own_text: true` (bei `/time/entries` und `/complete`) bleibt der Text offen: `note` zählt
  nicht, und jede Person trägt ihren Text unter „Zeitbuchungen“ nach (`time_entries.text_open`). Ohne die Angabe gilt
  `note` für alle. Der Kommentar im Abschluss-Assistenten gehört zum Vorgang und bleibt in beiden Fällen Pflicht.
- **Abschluss-Assistent:** die Gewählten sind dabei und stehen nicht mehr in `colleagues`; weitere Kollegen bestätigen
  wie bisher.
- **Material:** wird einmal gebucht, die Namen stehen in der Bemerkung.
- **Formulare:** Der Entwurf gehört der handelnden Person. Eine Unterschrift (`kind=sign`) verlangt `signer=<Person>` in
  der Adresse; nur dieser Name steht darunter.
- **Chat:** nur Unterhaltungen, in denen alle Gewählten Mitglied sind; keine persönlichen Nachrichten. Absender ist die
  handelnde Person.
