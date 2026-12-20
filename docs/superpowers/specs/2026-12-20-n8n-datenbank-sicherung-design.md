# n8n mit lokaler Datenbank: mitsichern und zurückspielen (0.82.300)

Stand 20.12.2026. Gilt für das Update der Zusatzdienste (Update-Agent, 0.82.296).

## Ziel

n8n mit Postgres auf demselben Server soll vom PDH selbst aktualisiert werden (Knopf und Haken). Bisher galt jede
Datenbank außerhalb des Dienstes als „extern“ und gab nur Befehle zum Kopieren. Neue n8n-Versionen ändern die Datenbank;
ohne Sicherung ließe sich ein Rückfall nicht rückgängig machen.

## Erkennung

- Verwaltet, wenn `DB_TYPE=postgresdb`, `DB_POSTGRESDB_HOST` lokal ist (`127.0.0.1`, `localhost`, `host.docker.internal`,
  `172.17.0.1`) und `DB_POSTGRESDB_DATABASE` streng `^[a-z][a-z0-9_]{0,62}$` entspricht. Port aus `DB_POSTGRESDB_PORT`
  (Vorgabe 5432, 1–65535).
- Alles andere bleibt „extern“ (Befehle wie bisher): Fremd-Host, MySQL/MariaDB, Angaben aus Dateien (`*_FILE`),
  ungültiger Name oder Port.
- Das Kennwort wird nie gelesen oder gespeichert; es gibt keinen Kennwortweg. Gesichert wird als Superuser `postgres`
  über `runuser -u postgres --`.

## Ablauf

1. Nach dem Anhalten und der Sicherung der Ordner: `pg_dump -p <Port> -Fc <db>` nach
   `/var/lib/pdh/svc-backup/n8n/<Zeit>/db.dump` (Ordner 0700, Datei 0600, Umleitung durch eine feste `sh -c`-Zeile;
   Name, Port und Pfad nur als Positionsargumente).
2. Prüfung: Datei vorhanden, Größe > 0, `pg_restore -l` ohne Fehler. Sonst Abbruch **vor** dem Austausch; der Rückfall
   startet nur den alten Dienst (nichts wurde ersetzt).
3. Erst danach „Austausch begonnen“ speichern und austauschen.

## Rückfall

- Der Container muss nachweislich gestoppt sein (Stopp gescheitert oder Container läuft noch: nichts zurückspielen).
- Vor allem anderen wird der Dump geprüft (Pfad im Sicherungsordner, vorhanden, nicht leer, `pg_restore -l`).
- Dann `pg_restore -p <Port> --clean --if-exists --single-transaction -d <db>` (ganz oder gar nichts), danach die Ordner.
- Scheitert etwas, bleibt n8n gestoppt, es folgt kein Start auf halb zurückgespielten Daten; die Karte nennt den Ordner
  der Sicherung („von Hand prüfen“).

## Aufbewahrung und Rechte

Die letzten zwei Sicherungen je Dienst bleiben (der Dump liegt im Ordner der Sicherung und wird mit ihm entfernt). Der
Sicherungsordner ist nur für root lesbar. Knopf und Haken verlangen wie bisher das Recht „Zusatzdienste aktualisieren“.

## Grenzen

Kein Platz-Vorabcheck für den Dump (nur für die Ordner). Nur Postgres, nur n8n (Compose); externe Datenbanken bleiben von Hand.
