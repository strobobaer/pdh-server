# ESPPDH-Vorlagen, Etappe 1 – Bauplan

Entwurf: `../specs/2026-12-28-esppdh-vorlagen-design.md` (bestätigt 28.12.2026). Version vorläufig 0.82.490,
Migration 565. Nicht dabei: neue Sensoren, Kalibrierung, eigene Vorlagen, das Recht `esppdh.templates`.

## Rechenweg (vor dem Bau geprüft)

Zähler (S0) und Stückzahl beginnen nach einem Neustart des Geräts bei 0. Eine Messstelle direkt auf diesem Wert ist
damit nicht auswertbar: Der Unterschied zweier Stände wird negativ. Das Energiemanagement kann es schon richtig, wenn eine
**berechnete Zähler-Messstelle** `[ROHSTAND]` darüber liegt: Sie addiert nur Zuwächse und setzt nach einem Rücksprung neu
an. Deshalb legt die Vorlage je Zählwert **zwei** Messstellen an: „… Rohstand“ (Quelle) und den auswertbaren Zählerstand (Formel).

Grenze: Was zwischen dem letzten Minutenwert vor und dem ersten nach dem Neustart gezählt wurde, fehlt. Es wird nie
zu viel gezählt. `TestDeviceRestart…` in `internal/modules/energie` prüft einen, mehrere und in einer Lücke versteckte Neustarts.

## Festlegungen

- **Vorlagen** als JSON unter `internal/modules/esppdh/templates/`, eingebettet, mit Schlüssel und Fassung; beim Laden gegen
  Bausteine und Platinen geprüft. Vier Stück: `energie` (PZEM), `zaehler` (S0), `maschine` (SCT-013), `stueckzahl` (Kontakt).
- **Assistent** `/import/esppdh/vorlage`, fünf Schritte, am Server gerechnet (geht ohne Skript). Die Angaben laufen als
  Formularfelder mit, nie Kennwörter. Das Anschlussbild liefert der Server erst nach der Bestätigung „Elektrofachkraft“;
  dieselbe Bestätigung ist Bedingung beim Anlegen und wird mit Person und Zeit gespeichert.
- **Anlegen in einer Transaktion:** Gerät, Baustein, Zuordnungen, berechneter Wert, Messstellen. Broker und Verbindung
  werden erst nach dem Commit abgeglichen. Eine einmalige Kennung (`create_token`, eindeutig) verhindert doppeltes Anlegen.
- **Messstellen:** Neue entstehen über `energie.Store.Create` (neu: wie `Save`, ändert aber nie eine vorhandene).
  `CheckVersion`/`SaveVersion` gelten für Formeln **vorhandener** Messstellen; solche fasst das Paket nicht an.
- **Rechte:** `esppdh.edit` an der Anlage; Zuordnung und berechneter Wert mit `import.write`, Messstellen mit `energy.edit`. Fehlt
  eines, entsteht der Rest trotzdem, und die Seite nennt, was fehlt und welches Recht es braucht. „Fehlendes ergänzen“ holt es nach.
- **Ampel** aus dem letzten Wert am Broker und den Grenzen des Geräts. Bei der Stückzahl zählt „Stück in der letzten Stunde“
  aus der auswertbaren Messstelle (bei Lücken keine Aussage).
- **Meldung** je Gerät zuschaltbar, ab Werk aus; einmal je Überschreitung, höchstens einmal je Stunde; an die für die Anlage
  verantwortliche Person und die, die sie eingeschaltet hat – jeweils nur, wer die Werte dort sehen darf. Kein Ticket.

## Schritte (je ein Commit)

1. Test des Rechenwegs mit Neustarts und Lücken; `Create` und Betrieb der beiden Speicher in einer fremden Transaktion.
2. Vorlagen als geprüfte Dateien, Mustergeräte in `samples.go` samt Erwartungsdateien.
3. Migration 565, Speichern in einer Transaktion, Anlegen aus Vorlage (Rechte, Wiederholung, Abbruch).
4. Assistent im neuen Rahmen, Menüband „Aus Vorlage“.
5. Ampel, Inbetriebnahme, Grenzwerte an Geräteseite, Anlage und Liste.
6. Meldung im Hintergrund.
7. Widget „Messgeräte“.
8. Handbuch, Skizze, Änderungsprotokoll, Version, Übersetzungen; Prüfungen und Browser.
