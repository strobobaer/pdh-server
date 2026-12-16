# Bauplan: Gesamtinventur (0.82.196, Migration 346)

Entwurf: `docs/superpowers/specs/2026-12-14-gesamtinventur-design.md` (freigegeben 14.12.2026).
Branch `feature/gesamtinventur`, `origin/main` 0.82.194 eingearbeitet. Version vorläufig 0.82.196
(0.82.195 gehört der Sitzung „Importe löschen“), Migration 346 (main endet bei 340, die andere
Sitzung nimmt 341; 346 hält Abstand).

Grundsatz: Ein Teil ist eine Inventur wie heute (`inventory_sessions`, Sperre, Buchung, Protokoll,
Siegel). Die Klammer (Kampagne) und die Teile liegen in eigenen Tabellen; alles Neue steht in neuen
Dateien, bestehende Wege bekommen nur schmale Einhängepunkte.

## Aufgaben

1. **Migration 346** (`migrations/346_gesamtinventur.up.sql`, `checksums.txt`): Tabellen
   `inventory_campaigns`, `_parts`, `_part_nodes`, `_samples`, `_events` (append-only),
   `inventory_sessions.campaign_part_id`, Zählherkunft `review`, `pdh_open_stocktake_for` nimmt je Ort
   die nächstliegende Inventur (Teile der Gesamtinventur sperren nur ihre eigenen, einzeln
   aufgeführten Orte), Recht `inventory.review` (Admin, Lager-Administratoren mit Abteilungsebene).
   Test: `pkg/database` (`TestMigrationsFrozen`, Wiederholbarkeit).
2. **Kern Klammer** (`internal/modules/inventory/campaign.go`): anlegen mit Zuschnitt nach
   wirksamer Abteilung der Lagerorte (`storage_department`), Einstellungen (Wertgrenze, Anteil; nur
   solange kein Teil abgegeben ist, mit Verlauf), Verlauf. Test: Zuschnitt, Einstellungen.
3. **Kern Teil starten und abgeben** (`campaign_part.go`): Start legt die Inventur über die Orte des
   Teils an (Soll wird erst jetzt festgehalten; Ort in anderer offener Inventur → Ablehnung mit
   Ortsnamen), Stichtagsfenster ±10 Tage mit Begründung, Zählsperre ab Abgeben
   (`ensureCountable` in Zählen und Ergänzen), Abgeben (alles gezählt, Zählende bestätigt) lost die
   Stichprobe genau einmal. Auslassen mit Grund. Test: Start, Sperre, Abgeben, Ziehung.
4. **Kern Stichprobe und Prüfung** (`campaign_review.go`): Ziehung (Wert = Menge × Stammpreis, größere
   Menge aus Soll und gezählt, Anteil aufgerundet), blinde Prüfliste, Prüfmenge speichern (nicht für
   selbst Gezähltes), Positionen von Hand, Zurückgeben (Prüfmengen verfallen), Einhängen in Buchen
   (Prüfung vollständig, wirksame Menge gilt, Teil → gebucht) sowie Abbrechen und Stornieren (Teil
   wieder offen). Test: alle Fälle.
5. **Kern Beenden und Gesamtprotokoll** (`campaign_finish.go`): ab Stichtag, alle Teile gebucht oder
   ausgelassen, nächster Termin und Vorlauf, Bestand zum Stichtag (`pdh_stock_at`), „unvollständig“ mit
   Grund je nicht gezähltem Ort, Prüfsumme; Erinnerung (Benachrichtigung) mit `inventory.review`
   überall. Test: Beenden, Bericht, Erinnerung.
6. **Web** (`internal/web/stocktake_campaign.go`, `web/templates/inventory_campaign*.gohtml`):
   Übersicht und Anlegen, Seite der Gesamtinventur (Teile, Stichprobe, Beenden, Termin), Prüfseite
   (blind), Gesamtprotokoll (Druckansicht); Rechte (`inventory.review` überall bzw. in der Abteilung
   des Teils, Zählen wie bisher), Routen, Seitenvorlagen-Register, Gate-Regeln, Menüband, Hinweis an
   der Zählliste. Test: Seiten, Rechte, Wächter.
7. **Handbuch, Änderungsprotokoll, Version, Übersetzungen** (`help.gohtml`, `CHANGELOG.md`,
   `VERSION`, `web/i18n/*.json` nur anhängen).
8. **Schlussprüfung**: `go vet`, `go build`, betroffene Pakete mit Integration, voller Lauf im
   Hintergrund.

## Festlegungen des Bauenden (Entwurf ließ offen)

- Teil mit mehreren getrennten Ästen: die Sitzung bekommt alle Orte des Zuschnitts einzeln
  (`inventory_session_nodes`), `from_node_id`/`to_node_id` = erster Ort (nur Anzeige).
- Abgeben setzt voraus: jede Zeile gezählt, jede zählende Person hat bestätigt. Ausnahmegrund beim
  Abgeben statt beim Buchen (Entwurf); der Grund wird im Verlauf festgehalten.
- Der unterschriebene Scan hängt wie heute an der Inventur (`/inventory/stocktake/{id}/scan`).
- Die Prüfung nimmt Zählmengen des Teils nur aus Zeilen mit Teil (leere Plätze ohne Teil sind nie
  in der Stichprobe).
- Gesamtprotokoll: Druckansicht aus einem beim Beenden festgeschriebenen Bericht
  (`report`, SHA-256); PDF mit Original/Kopie wird geparkt.
