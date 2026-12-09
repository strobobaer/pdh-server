# Dokumente an der Anlage als Baum (0.82.134) – Entwurf

Vom Anwender am 09.12.2026 bestätigt („passt“).

## Wunsch (wörtlich)
„Unter Dokumenten soll eine Sortierung nach Datum und Art aufgeführt und gefiltert werden können z.b wartungsprotokolle und dann das neueste ganz oben als Listen Darstellung zum aufklappen bei übergeordneten Anlagen, Linien... auch die unteranlagen dann geht es so Art/ unteranlagen/Datum wie ein Baum“
Entscheidungen: jetzt bauen (vor 12.12.); Umfang „Anlage + Vorgänge“.

## Bestand
- Reiter „Dokumente“ der Anlage (`web/templates/infra_detail.gohtml`, `data-attach-ref="infrastructure:<id>"`) zeigt nur Dateien direkt an der Anlage, ungeordnet.
- Tabelle `attachments` (`ref_type`, `ref_id`, `filename`, `mimetype`, `caption`, `created_at`, `doc_kind` mit 'datasheet'|'manual').
- Wartungsprotokolle: `internal/web/maintenance_protocol.go` legt sie an Wartungsauftrag an (`caption` „Wartungsprotokoll: …“, `application/pdf`), ohne Kennzeichnung.

## Lösung
```
Dokumente   [Alle Arten ▾] [von … bis …] [Suche Dateiname]   Sortierung: neueste zuerst ⇅
▾ Wartungsprotokolle (14)
   ▾ Linie 2 › Presse 3 (6)
       09.12.2026  Wartungsprotokoll Hydraulik.pdf   · Wartung „Ölwechsel“
   ▸ Linie 2 › Förderband (8)
▸ Fotos (31)
▸ Datenblätter (3)  ▸ Handbücher (2)  ▸ Sonstige Dokumente (5)
```
- Baum Art › (Unter-)Anlage mit Pfad › Dateien nach Datum (neueste oben), alles aufklappbar. Bei übergeordneten Anlagen/Linien alle Unteranlagen (ganzer Teilbaum).
- Arten: Wartungsprotokoll (`doc_kind = 'protocol'`), Foto (`mimetype` image/*), Datenblatt, Handbuch, Sonstiges.
- Migration 268: neue Protokolle bekommen `doc_kind = 'protocol'`; vorhandene einmalig über `caption LIKE 'Wartungsprotokoll:%'` nachgetragen.
- Quellen: Anhänge der Anlage und aller Unteranlagen sowie ihrer Störungen, Tickets, Aufgaben, Wartungsaufträge und Rüstzeiten (Zuordnung über die Anlage des Vorgangs). Jede Zeile nennt die Herkunft (Anlage bzw. Vorgangsart + Titel, mit Link) und öffnet die Datei.
- Filter Art, Zeitraum (von/bis), Dateiname; Sortierung neueste/älteste zuerst umschaltbar.
- Rechte: nur Unteranlagen, die die Person sehen darf (wie übrige Anlagenansichten, inkl. Bau-Sperre); Vorgangs-Anhänge nur mit Ansichtsrecht der Art in der Abteilung des Vorgangs (wie Lesebereich/Anlagen-Historie). Kein neues Recht. Datei öffnen über den vorhandenen, geprüften Anhang-Weg.
- Hochladen und bisherige Bilderleiste der Anlage bleiben über dem Baum.
- Je Art zuerst die neuesten 200, darunter „Weitere laden“.
- Beide Rahmen, Fiori/Fluent, hell/dunkel, 320–1366 px.
