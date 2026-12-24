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

## Teil 1 – Klick auf den untersten Eintrag

- Gilt für alle Bäume mit Datensätzen (Anlagen, Benutzer, Rollen, Lager, Fuhrpark, IT und weitere).
- Der Klick öffnet im Bearbeitungsbereich den Reiter **Stammdaten** zum Bearbeiten.
- Ohne Bearbeitungsrecht an diesem Datensatz öffnet er die Übersicht (nur lesen).
- Heute abweichend: Der Benutzerbaum zeigt nur die Liste mit aufgeklappter Zeile (`/users?open=…`), künftig die
  Personenseite.
- Bäume, deren Einträge Vorgänge sind (Störungen, Tickets, Aufgaben, Projekte), bleiben wie bisher.
- Ein Eintrag mit Untereinträgen klappt wie bisher auf; „unterste Ebene“ heißt: Eintrag ohne Untereinträge.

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
