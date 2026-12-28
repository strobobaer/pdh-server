# Betriebsmittel Teil 3: Tägliche Datei „Fuhrpark“ für das Energiemanagement – Bauplan

**Ziel:** Export-Art „Fuhrpark-CSV“: eine Datei je Ortstag mit Betriebsstunden, Kilometern und getankten Litern je Fahrzeug.

**Spec:** `docs/superpowers/specs/2026-12-27-betriebsmittel-rest-design.md` (Abschnitte 6, 8, 10 Punkt 3).

## Festlegungen

- Version 0.82.472, Migration 540. Kein neues Recht: einrichten, testen, auslösen mit `export.write`, ansehen mit `export.read`.
- **Ein Exporter:** `energie.Exporter` bekommt je Verbindung wahlweise eine Tagesquelle (`ExportConfig.Daily`). Zustellung, Sperren,
  Protokoll und Aufräumen sind dieselben wie bei Efficio; Efficio-Läufe gehen unverändert durch `generate`.
- **Neu erzeugen ohne Haken an den Schreibwegen:** Jeder Lauf rechnet die letzten 31 abgeschlossenen Ortstage aus `asset_readings` und
  vergleicht sie mit den gemerkten Zeilen der Datei (`energy_export_lines`). Weicht ein Wert ab (Nachtrag, Berichtigung,
  Ungültigsetzen – egal über welchen Weg), entsteht die Datei neu und gilt wieder als nicht zugestellt. Gleiche Werte: nichts.
- Bleibt von selbst richtig nach Rollentausch: Stand, Dateien, Zeilen und Zustellvermerk stehen in der Datenbank; jeder Lauf nimmt
  zuerst die Zeilensperre des Zustands (auf einer nur lesbaren Datenbank scheitert er, bevor etwas hinausgeht).
- **Zeitstempel** 23:59 Ortszeit des Tages: eindeutig dieser Tag, „Ende des Tages“. 00:00 würde bei Efficio schon zum Folgetag zählen.
- **Erste Dateien** in der Nacht nach dem Einrichten (Zeit, die Kennungen zu prüfen), sofort mit „Jetzt exportieren“ – das ganze
  Fenster von 31 Tagen, soweit es Werte gibt.
- **Kennungen** gelten je Gerät und Größe überall (`equipment_export_keys`), werden beim ersten Lauf vergeben und hängen dann nicht mehr
  am Namen. Eindeutig untereinander, gegen Messstellen-IDs und gegen Kennungen in noch aufbewahrten Dateien. In alten Dateien
  bleibt die damalige Kennung.
- Fällt ein Gerät aus dem Export (Typ, Abteilung, stillgelegt), bleiben seine Zeilen in alten Dateien stehen und folgen Berichtigungen
  (die Zeile merkt sich ihr Feld, `field_id`); bei einem gelöschten Gerät bleiben sie unverändert.
- **Abteilung:** Einstellung „Nur Abteilung“ (samt Unterabteilungen). „Alle“ nur, wer Export, Betriebsmittel und Anlagen überall
  darf; sonst nur eine Abteilung in der eigenen Reichweite. Dieselbe Prüfung für Seite, Herunterladen, Lauf, Test, Schlüssel,
  An/Aus, Löschen und Widget. Anlagen im Bau sind nicht dabei.
- Aufbewahrung mindestens 32 Tage, damit das Neuerzeugen nie auf aufgeräumte Dateien trifft.

## Schritte (je Test zuerst, dann Code, dann Commit)

1. Migration 540, Tageswerte und Neuerzeugen im Paket `energie`.
2. Kennungen (Vorschlag, Vergabe, Ändern, Sperre gegen Messstellen-IDs).
3. Verbindung „Fuhrpark-CSV“: Einrichten, Abteilungsgrenze, Seite „Dateien & Protokoll“ samt Kennungen, Takt.
4. Widget „Energie-Exporte“ (Efficio und Fuhrpark).
5. Handbuch, Änderungsprotokoll, Version, Übersetzungen, AGENTS.md, Prüfläufe.

## Nachgezogen nach der Prüfung (28.12.2026)

- **Andere Abteilung am Export:** Dateien, Zeilen und Stand werden in derselben Transaktion verworfen, der Export beginnt neu.
- **Ein Stand für Prüfung und Nutzung:** Rechte gelten an der geladenen Einrichtung; wer ändert, sperrt sie, und der Exporter prüft sie
  vor dem Schreiben und vor jeder Zustellung (`ExportConfig.Check`). Sperrreihenfolge: Verbindung → Zustand → Kennungen.
- **Gleiches Ziel und gleicher Dateiname** bei zwei Fuhrpark-Exporten wird beim Speichern abgelehnt.
- **Format** steht an der Datei (`csv_format`); ein anderes Format erzeugt das Fenster neu.
- **Takt** der Neurechnung 15 Minuten (`dailyEvery`), auch bei nicht erreichbarem Ziel; von Hand sofort.
