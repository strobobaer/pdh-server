# Kleinpaket (vorläufig 0.82.487, Migration 559)

Vier vom Anwender am 28.12.2026 bestätigte Punkte. Je Punkt: Test zuerst, Code, Handbuch, Commit.

## 1. Ersatzcode meldet auch die PDH-App ab

- Vorhanden: `totpCheck` entfernt Passkeys und beendet Anmeldungen; `directoryEndAccess` sperrt App-Geräte.
- Neu: gemeinsamer Baustein `endAppDevices` (alle Zeilen in `app_devices`, auch freigegeben und noch nicht abgeholt),
  aufgerufen in derselben Transaktion; Zwischenspeicher der Geräte erst nach dem Commit leeren.
- Verlaufseintrag je Gerät, Anmeldeprotokoll, Hinweis an die Person, Handbuch.
- Zurücksetzen durch einen Administrator bleibt wie bisher (App bleibt gekoppelt, verliert „mit zweitem Faktor“) → Bericht.

## 2. „Folie duplizieren“ prüft die Sicht

- `slideDataProblem` (wie Export und Import) für jedes Datenobjekt, auch verdeckte, **vor** dem Anlegen der Kopie.
- Eine Meldung für „gibt es nicht“ und „darfst du nicht sehen“; Datenbankfehler ist ein Fehler, kein „nein“.

## 3. Tägliche Datei für weitere Betriebsmittel

- Neue Einstellung `equipment_types` (Anlagentypen der Gruppen Fuhrpark, Druckluft/Hydraulik, Gebäude). Leer = Fahrzeuge
  und Anhänger, so bleiben gespeicherte Einrichtungen und ihre Dateien unverändert.
- Dieselbe Rechteprüfung (`fleetScope`), derselbe Weg zum Speichern (`fleetSave`) und dieselbe Abteilungsauswahl.
- Andere Auswahl: keine Dateien löschen (die Abteilungsgrenze ist dieselbe); Zeilen abgewählter Arten bleiben in schon
  erzeugten Dateien, neue Arten kommen in die letzten 31 Tage dazu.

## 4. Aufräum-Seite „Anhänge gelöschter Vorgänge“

- Seite `/admin/anhaenge`, Recht `system.attachments_cleanup` (Migration 559, nur Rolle Administrator); zusätzlich Rolle
  „admin“ und keine Stammabteilungsgrenze: Ein verwaister Anhang hat keine feststellbare Abteilung mehr.
- Verwaist ist nur, was sicher ist: feste Liste bekannter Vorgangsarten, kein Vorgang mit dieser Kennung (auch nicht als
  umgewandelter), älter als ein Tag, kein Inventurnachweis, kein Verweis aus Protokoll, Formular, Mail oder Teil.
- Löschen: Auswahl, Rückfrage, je Anhang eigene Transaktion mit Tabellensperre und erneuter Prüfung; Datei nach dem Commit
  über `attachments.RemoveFiles` (bleibt, wenn eine andere Zeile sie nennt). Kein automatischer Lauf.
- Widget „Verwaiste Anhänge“, Handbuch, Menü „Verwaltung“, Menüband.

## Schluss

VERSION, CHANGELOG, vier Übersetzungen, AGENTS (Punkte 6, 13, 21, 22, 24), Migration zweimal auf frischer Datenbank, Browserprüfung.
