# Lageplan-Auswahl – Entwurf

Stand: 27.12.2026, vom Anwender bestätigt; Stufe 1 gebaut (0.82.459).

## Ziel

Anlagen über Bilder finden statt über Namen: Am Anfang steht das Firmengelände, ein Klick auf eine Fläche geht eine
Ebene tiefer (Halle, Linie, Maschine), bis die Anlage gewählt ist. Die Flächen zeichnet man in einem Editor und ordnet
ihnen Einträge aus dem Infrastrukturstamm zu. Die Auswahl steht überall bereit, wo heute eine Anlage gewählt wird
(Störung, Ticket, Aufgabe, Wartung, neue Anlage unter einer anderen …).

Nicht Ziel: CAD- oder Maßstabspläne, 3D, Live-Zustände auf dem Plan, Wegweiser. Der Anlagenbaum bleibt und bleibt die
Vorgabe; niemand muss Pläne pflegen.

## Wege

| Weg | Inhalt | Abwägung |
|---|---|---|
| **A (gewählt)** | Jede Ebene hat ein eigenes Bild mit Flächen | zeigt das Innere der Hallen und Stockwerke; mehrere Bilder nötig |
| B | ein großes Bild zum Hineinzoomen | ein Upload; kein Innenleben, keine Stockwerke, sehr große Datei |
| C | ohne Fotos, Kästen selbst zeichnen | keine Bilder nötig; mehr Arbeit, schwer wiederzuerkennen |

## So funktioniert es

**Pläne.** Ein Plan ist ein Bild mit Flächen. Es gibt genau einen **Geländeplan** (Startbild, gehört zu keiner Anlage)
und höchstens einen Plan je Eintrag des Infrastrukturstamms. Bilder: PNG, JPG oder WebP, höchstens 10 MB, kein SVG.
Sie liegen in der Datenbank, damit Sicherung und Spiegelung sie erfassen, und werden nur über einen Weg
ausgeliefert, der die Sicht prüft.

**Flächen.** Rechteck oder Vieleck, gespeichert in Anteilen des Bildes (0–1), damit sie bei jeder Bildschirmgröße
passen. Jede Fläche zeigt auf genau einen Eintrag: im Geländeplan auf einen beliebigen, in einem Anlagenplan auf einen
Untereintrag (auch tiefer liegende). Eine Anlage darf mehrere Flächen haben.

- **Stillgelegt** (gelöscht wird im PDH nicht): Flächen und Plan werden ausgeblendet, aber behalten; beim Wiederaktivieren
  sind sie wieder da. Beim Bauteiltausch gehen die Flächen auf den Nachfolger über.
- **Im Baum verschoben:** Liegt das Ziel nicht mehr unter dem Plan, wird die Fläche nicht angezeigt; der Editor führt sie
  als „liegt nicht mehr darunter“ zum Neuzuordnen oder Löschen.

**Auswahl.** Der gemeinsame Auswahlbaustein bekommt neben „Nach Standort“ und „Nach Kostenstelle“ die Ansicht
**„Lageplan“**, nur wenn es einen Geländeplan gibt und nur in der neuen Oberfläche – auch in der kompakten Form der
Filterleisten. Einfache Auswahllisten, die den Baustein nicht nutzen (Protokolle und Protokollregeln, Stücklisten,
Stillstandsfilter, Betriebsmittelausgabe, Häkchenliste der Anlagen-Schnellübersicht), bleiben unverändert.

- Klick auf eine Fläche: Hat der Eintrag einen Plan oder Untereinträge, geht es eine Ebene tiefer, sonst ist er gewählt.
- Auf jeder Ebene gibt es „Diese auswählen“ für die Ebene selbst und einen Pfad zum Zurückgehen.
- Ohne eigenen Plan erscheint die Liste der Untereinträge. So reicht am Anfang allein das Geländefoto.
- Untereinträge ohne Fläche stehen unter dem Bild als Liste, damit nichts unerreichbar ist.
- Schränkt eine Auswahl die Arten ein (z. B. nur Maschinen), kann man durch die anderen hindurchgehen, sie aber nicht wählen.
- Flächen haben eine Beschriftung, sind mit Tastatur und Finger bedienbar und in hell, dunkel, Fiori und Fluent lesbar.

**Editor.** Reiter „Lageplan“ auf der Seite eines Eintrags: Bild hochladen oder ersetzen, Fläche aufziehen oder Ecken
setzen, Eintrag aus dem Baum zuordnen, verschieben, löschen. Den Geländeplan öffnet man im Menüband der Infrastruktur.
Beim Ersetzen eines Bildes bleiben die Flächen erhalten; der Editor weist darauf hin, sie zu prüfen.

**Widget.** „Lageplan“ fürs Dashboard: Geländeplan mit denselben Klicks; die gewählte Anlage öffnet ihre Seite.

## Rechte und Sicht

- Sehen: **genau wie im Auswahlbaum daneben.** Wer eine Anlage auswählen darf, sieht auch den Lageplan; außer der Stammabteilung eines Administrators kommt keine
  zusätzliche Grenze dazu. Flächen zu Einträgen, die der Baum dieser Person nicht zeigt, werden nicht ausgeliefert, auch
  nicht ihr Name; ihren Plan gibt es für sie nicht. Das Widget öffnet Anlagenseiten und braucht deshalb zusätzlich das
  Ansehen der Anlagen.
- **Das Bild selbst wird nicht zensiert:** Wer das Geländefoto sieht, sieht alles, was darauf abgebildet ist.
- Pflegen: wer den Eintrag bearbeiten darf (`hasPermRec`, Abteilung). Geländeplan: nur mit dem Bearbeitungsrecht
  ohne Abteilungsbeschränkung. Kein neues Recht.

## Stufen

1. Pläne, Editor, Auswahl am PC und Handy, Widget, Handbuch.
2. Terminal und Kiosk (Fingertipp, große Flächen). Vom Anwender freigegeben 28.12.2026, gebaut mit 0.82.484
   (`plans/2026-12-28-lageplan-stufe2.md`).

## Offen für den Bau

Tabellen und Migrationsnummer, Aufteilung der Dateien, Zeichentechnik im Browser (ohne neue Fremdbibliothek),
Zwischenspeicherung der Bilder.
