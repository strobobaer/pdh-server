# Messmittel und Kalibrierung (0.82.135) – Entwurf

Vom Anwender am 09.12.2026 bestätigt (Weg B „Passt“, Umfang: Messmittelliste mit Fristen, Kalibrierschein + Ergebnis, Ausgabe an Personen, externe Kalibrierstelle, „Als eigenen Reiter im infrastamm und wie Fuhrpark und Material als eigenständiges“, „Sofort, vor dem 12.12.“, parallel zur Betriebsmittelausgabe).

## Ansätze
- A: Messmittel als Anlagentyp im Infrastrukturbaum – verworfen (Hunderte Kleinteile im Anlagenbaum, Ausgabe/Versand passen nicht).
- **B (gewählt): eigener Stamm wie das Material**, Verbindung zur Anlage über den Einsatzort.

## Datenmodell (Migration 269 `269_gauges`, Kennungen `pdh_uuid_v7()`)
- `gauge_kinds` (id, name eindeutig, active) – Messmittelart, Auswahl mit „+“ (Recht `gauges.edit`).
- `gauges`: id, `number` (MM-00001 aus Sequenz, eindeutig), name, kind_id, manufacturer_id (business_partners, NULL), serial_no, range_text, resolution_text, accuracy_text, infrastructure_id (Einsatzort, NULL), storage_node_id (Aufbewahrungsort, NULL), department_id (NULL = aus Einsatz-/Aufbewahrungsort, sonst fest), responsible_to (users), interval_months (int > 0, Vorgabe 12), lead_days (Vorgabe 30), calib_partner_id (business_partners, NULL = intern), status ('available','issued','external','retired'), issued_to (users), issued_at, external_since, last_calibrated (date), next_due (date), calib_task_id (offene Aufgabe), active, hidden_at, created/updated_at/by. „Gesperrt“ ist kein gespeicherter Status: gilt, wenn `next_due < heute` (Ortstag über `localDate`) und nicht ausgemustert.
- `gauge_calibrations`: id, gauge_id, done_on (date), result ('ok','out_of_tolerance','not_calibratable'), performed_by (Text), partner_id (NULL = intern), values jsonb (Liste {soll, ist, abweichung, einheit}), note, task_id, created_by/at. Kalibrierschein = Anhang `ref_type 'gauge_calibration'`.
- `gauge_moves`: id, gauge_id, action ('issue','return','send','receive','retire'), person_id (Empfänger, NULL), note, created_by/at – Verlauf „wer, wann, an wen“.
- Rechte (Kategorie „Messmittel“ in `permCategoryOrder`, mit Abteilungsebene): `gauges.view`, `gauges.edit`, `gauges.issue`, `gauges.calibrate`, `gauges.admin` (Bereichsadministrator, endgültig löschen). Vergabe in der Migration: view an Rollen mit `inventory.view`; edit/issue/calibrate an Rollen mit `inventory.edit`; admin an Rollen mit `inventory.admin` – jeweils mit derselben Abteilungsebene.

## Abläufe
- **Frist:** next_due = done_on + interval_months. Ein Lauf (wie Prüfpflicht-Erinnerungen, alle 6 h, nicht am Spiegel, nicht in Wartung) legt ab `next_due − lead_days ≤ heute` eine **Aufgabe** „Kalibrierung fällig: MM-… <Name>“ an (zuständig responsible_to, Anlage = Einsatzort, fällig next_due), höchstens eine offene je Messmittel (calib_task_id + Sperre). Ohne Verantwortlichen: Aufgabe ohne Zuständigen, Hinweis in der Liste.
- **Kalibrierung erfassen** (`gauges.calibrate`): Ergebnis, Messwerte, Schein, Notiz → neue Frist, offene Aufgabe erledigt (mit Verweis), Status von „extern“ zurück auf „verfügbar“. „Außerhalb der Toleranz“: Hinweis + Knopf „Ticket anlegen“ (vorausgefüllt). „Nicht kalibrierbar“: Status „ausgemustert“.
- **Ausgeben/Zurücknehmen** (`gauges.issue`): Person per Namenssuche oder RFID-Karte; gesperrte, externe oder ausgemusterte nicht ausgebbar (Server prüft unter Zeilensperre).
- **Versenden an Kalibrierstelle** (`gauges.issue`): Status „extern seit …“, Partner aus dem Firmenverzeichnis; Rücklauf über „Kalibrierung erfassen“ oder „Zurück ohne Kalibrierung“.

## Oberfläche
- Eigener **Bereich „Messmittel“** in der Bereichsleiste (`nav_areas.go`), Seite `/gauges`: Baum nach Einsatzort (Anlagenpfad) bzw. Aufbewahrungsort, dazu Gruppen „Extern bei Kalibrierstelle“ und „Ohne Ort“; Liste mit Filter (Suche, Status inkl. gesperrt, fällig bis); Kurzansicht unter der Zeile; Menüband: Neu, Ausgeben, Zurücknehmen, Kalibrierung erfassen, Versenden, Export/Drucken (Baustein Liste). Detailseite `/gauges/{id}` mit Reitern Übersicht, Stammdaten, Kalibrierungen, Ausgaben & Verlauf, Dokumente, Historie. Im klassischen Rahmen Menüeintrag unter Material.
- **Reiter „Messmittel“ an der Anlage** (`infra_detail.gohtml`): Messmittel der Anlage und ihrer Unteranlagen, nur mit `gauges.view`.
- Strg+K findet Messmittel (Nummer, Name, Seriennummer). Startseiten-Widget „Fällige Messmittel“ (überfällig rot, im Vorlauf gelb).
- Jede Seite im Seitenvorlagen-Register; Handbuch-Kapitel „Messmittel“ (neu, in `helpChapterIDs`); beide Rahmen, Fiori/Fluent, hell/dunkel, 320–1366 px.

## Nicht dabei
Prüfmittelfähigkeit (MSA, Cg/Cgk), Etikett mit Prüfplakette, Zeitraum-Buchung von Messmitteln.

## Reihenfolge im Bau
1. Stamm, Rechte, Bereich, Liste/Baum/Detail, Reiter an der Anlage. 2. Kalibrierung, Fristen, Aufgaben, Widget. 3. Ausgabe, Versand, Verlauf. Wird es bis 12.12. knapp, kommt Teil 3 danach.
