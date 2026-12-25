# Baum: Stammdaten beim Klick, Hintergrundbild, sortierbarer Verwaltungsbaum

Stand 24.12.2026. Entscheidungen des Anwenders vom selben Tag.

## Ziel

Die Bäume der neuen Oberfläche sollen sich einheitlich verhalten: unterster Eintrag angeklickt heißt Stammdaten
bearbeiten; wo nichts zu zeigen ist, steht ein ruhiges Firmenbild statt leerer Fläche; die Ordnung der Verwaltung
bestimmt die Firma selbst.

## Teil 0 – Nur ein Ast offen (Ergänzung 24.12.2026)

- Gilt für **alle** Bäume, auch den Verwaltungsbaum.
- Beim Öffnen einer Seite ist nur die oberste Ebene (Hauptgruppen) zu sehen.
- Wird ein Ast aufgeklappt, klappt der bisher offene zu. Offen ist immer nur ein Weg von oben nach unten: die
  Eltern bleiben offen, Geschwister und alles andere schließen.
- Ist schon ein Eintrag gewählt (Seite direkt geöffnet), ist genau sein Weg offen.
- Suche und Filter im Baum zeigen wie bisher alle Treffer; nach dem Leeren gilt wieder die Regel.

## Teil 1 – Klick auf einen Eintrag: erst die Übersicht (geändert 24.12.2026)

- Gilt für alle Bäume mit Datensätzen (Anlagen, Benutzer, Lager, Ersatzteile, Messmittel, Prüfpläne, IT und weitere),
  für die unterste Ebene wie für Einträge mit Untereinträgen.
- Der Klick öffnet immer die **Übersicht** des Datensatzes. Keine Seite startet von selbst im Bearbeiten-Modus.
- Bearbeitet wird nur über das **Bearbeiten-Symbol (Stift)**; ohne Recht fehlt es oder ist mit Grund ausgegraut.
- Der Benutzerbaum öffnet die Personenseite statt der Liste mit aufgeklappter Zeile (`/users?open=…`).
- Reine Gliederungsknoten (Ränge, Kategorien, Systeme, Knoten, die nur eine Liste filtern) bleiben unverändert;
  ebenso Vorgangsbäume (Störungen, Tickets, Aufgaben, Projekte, Prüfaufträge, KVP).
- Auf- und Zuklappen bleibt, wie Teil 0 es regelt.
- Klassische Oberfläche unverändert.

## Teil 2 – Hintergrundbild, wenn nichts anzuzeigen ist

- Der Bearbeitungsbereich zeigt es, solange nichts gewählt ist oder die Wahl keinen Inhalt hat.
- **Server-Einstellungen → Erscheinungsbild:** eigenes Bild hochladen und **Transparenz** einstellen (0–100 %,
  Vorgabe 85 %). Ohne eigenes Bild gilt das Hintergrundbild der Anmeldeseite, ohne beides bleibt die Fläche wie heute.
- Regeln für die Datei wie beim Anmeldebild (höchstens 2 MB, nur Bilder), Recht wie beim Erscheinungsbild.
- Das Bild liegt hinter dem Inhalt, stört keine Klicks und wird nicht gedruckt. Hell und dunkel, Fiori und Fluent.

## Teil 3 – Verwaltungsbaum sortieren

- Wer das Recht hat, ordnet Gruppen und Einträge per Ziehen und schiebt Einträge in eine andere Gruppe. Am Handy und
  ohne Maus gehen dafür Knöpfe „nach oben / nach unten / in Gruppe …“.
- Die Ordnung gilt **für alle**. **Zurücksetzen** stellt die Vorgabe wieder her.
- Keine neuen Gruppen, kein Umbenennen.
- Sicht und Rechte ändern sich nicht: Verschieben macht nichts sichtbar, was die Person nicht schon sehen darf.
- Neue Seiten späterer Updates erscheinen in ihrer Vorgabe-Gruppe am Ende, auch wenn die Ordnung geändert wurde.
- Neues Recht „Verwaltungsbaum ordnen“, an die Rollen mit „Oberfläche: Vorgaben für Firma und Rollen“.

## Wege

1. **Gespeicherte Ordnung als Liste in den Firmeneinstellungen** (gewählt): Die feste Liste im Programm bleibt die
   Quelle für Namen, Adressen und Rechte; gespeichert wird nur „Schlüssel → Gruppe und Platz“. Klein und
   updatefest.
2. Baum ganz in die Datenbank: mehr Freiheit, aber jede neue Seite bräuchte eine Migration.

## Reihenfolge

Vier Pakete, je eigene Version: Teil 0, Teil 1, Teil 2, Teil 3 (Entwurf vom Anwender bestätigt). Gebaut wird nach der Auslieferung des laufenden Stands.
