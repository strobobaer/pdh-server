# Werkzeugarchiv: Sägen, Fräser, Bohrer, Zerspaner – Entwurf

Stand: 28.12.2026, `main` 0.82.469. **Bestätigt mit den Antworten in Abschnitt 17 (Anwender 28.12.2026); sie gehen den übrigen Abschnitten vor.** Versions- und Migrationsnummern werden beim Bau vergeben.
**[F]** = Festlegung im Entwurf, nicht vom Anwender genannt; bitte beim Lesen prüfen. Offene Fragen: Abschnitt 16.

## 1. Zweck
Jedes Werkzeug hat eine Akte: Wo ist es, wie lange lief es, wie oft wurde es geschärft, warum kam es weg? Daraus folgt, wann der nächste Wechsel fällig ist und welcher Hersteller am längsten hält.

**Ziele**
- Eigener Bereich für Sägebänder, Sägeblätter, Forstnerbohrer, Fräser und Zerspaner, nach Hersteller.
- Einsatzort, Beginn, Ende und letzter Wechsel mit Datum und Benutzer; außerplanmäßige Wechsel mit Grund.
- Schärfen intern (zugewiesen, mit Zeit) und extern (Versand, Rückkehr, Ausmusterung dort).
- Laufzeit und Laufleistung in frei wählbaren Einheiten, Erinnerung an fällige Wechsel, Auswertungen.
- Ein Assistent für den Wechsel, der auch bei mehreren Wechseln am Tag schnell genug ist.

**Nicht dabei:** Schärfprogramme und Schleifmaschinen ansteuern, Werkzeugverleih an Personen (macht das Betriebsmittel-Lager), Handmaschinen (Bereich Betriebsmittel), Bestellwesen (macht Material), Einbau in die Flutter-App.

## 2. Begriffe
| Begriff | Bedeutung |
|---|---|
| Werkzeugart | z. B. „Sägeband“. Legt Einheiten, Intervall, Schärfgrenze und zusätzliche Felder fest |
| Werkzeug | ein Einzelstück mit eigener Nummer (`WZ-00001` …) und Akte |
| Kleinteil | gleiche Teile ohne eigene Nummer, als Menge geführt |
| Einsatzstelle | Platz an einer Anlage, an dem ein Werkzeug sitzt, z. B. „Bandsäge 1 – Band“, „Zerspaner – Kopf links“ |
| Einsatz | Zeitraum vom Einbau bis zum Ausbau an einer Einsatzstelle |
| Laufzeit, Laufleistung | Betriebsstunden bzw. m³, Laufmeter, Schnitte, Stück … im Einsatz |
| Standzeit | Laufzeit oder Laufleistung seit dem letzten Schärfen (neu: seit dem ersten Einbau) |

**Mitgelieferte Arten [F]:** Sägeband, Sägeblatt, Forstnerbohrer, Fräser, Zerspanerkopf, Zerspanermesser. Eigene Arten legt man mit „+“ an. Je Art einstellbar:
- **Führung:** Einzelstück, Menge oder beides zur Wahl *(Paket 5; bis dahin nur Einzelstücke)*.
- **Einheiten:** beliebig viele aus h, m³, lfm, m², Stück, Schnitte und eigenen; eine davon ist die Hauptgröße.
- **Schärfen:** ja/nein, Intervall je Einheit und/oder in Tagen (was zuerst eintritt), höchste Zahl der Schärfungen, Mindestmaß (z. B. Restbreite des Bandes).
- **Felder:** Maße, Zähnezahl, Drehrichtung usw. über die vorhandenen Feldsätze.

## 3. Das einzelne Werkzeug
| Feld | Pflicht | Hinweis |
|---|---|---|
| Nummer | automatisch | dazu „Eingravierte Nummer“, falls schon eine vorhanden ist; die Suche findet beide |
| Art, Bezeichnung | ja | |
| Hersteller, Typ/Artikelnummer | Hersteller ja | aus dem vorhandenen Herstellerverzeichnis; „unbekannt“ ist erlaubt |
| Lieferant, Kaufdatum, Preis, Seriennummer, Maße, Bild | nein | ohne Preis keine Kosten je Einheit in der Auswertung |
| Lagerort | ja, außer im Einsatz | vorhandener Lagerbaum |
| Abteilung | nein | leer = die des Einsatzorts, sonst die des Lagerorts |
| Intervall, Schärfgrenze | nein | leer = Vorgabe der Art |
| Anfangsstand | nein | bisherige Schärfungen, Laufzeit und Laufleistung bei gebrauchten Werkzeugen |

Beim Anlegen geht auch „5 gleiche anlegen“. Liegt das neue Werkzeug schon als Ersatzteil im Lager, übernimmt „Aus dem Lager“ Hersteller und Preis und bucht das Stück dort aus. So zählt es nicht doppelt. **[F]** *(„Aus dem Lager“ kommt mit Paket 5.)*

## 4. Lebenslauf
```
           Einbau                 Ausbau
  Lager ----------> im Einsatz ----------> wartet auf Schärfen
 (scharf)                                     |          |
    ^                                 Auftrag |          | Versand
    |                                         v          v
    +------------ geschärft ---- beim Schärfen intern / extern
                    zurück
  Ausmustern ist aus jedem Zustand möglich.
```

| Schritt | erlaubt aus | was erfasst wird |
|---|---|---|
| Einbau | Lager | Einsatzstelle, Beginn, Benutzer, Zählerstand |
| Ausbau | im Einsatz | Ende, Benutzer, Zählerstand, planmäßig oder außerplanmäßig mit Grund, wohin danach |
| Ohne Schärfen ins Lager | im Einsatz, wartet | Bemerkung; die Standzeit läuft beim nächsten Einbau weiter |
| Schärfauftrag intern | wartet, Lager | zuständige Person oder Gruppe, Termin |
| Versand extern | wartet, Lager | Schärfdienst, Versanddatum, erwartete Rückkehr, Sendungsnummer |
| Geschärft zurück | beim Schärfen | Datum, Maß nach dem Schärfen, Kosten, Lagerort; Zähler der Schärfungen +1, Standzeit wieder 0 |
| Ungeschärft zurück | beim Schärfen | Grund, Lagerort; zurück auf „wartet“ |
| Ausmustern | jeder Zustand | Grund, Datum, Benutzer; „intern“ oder „extern beim Schärfdienst“; aus dem Einsatz nur mit Ausbau |
- „Zurück“ ist ein Ereignis, kein eigener Zustand: Danach liegt das Werkzeug im Lager. **[F]**
- Mehrere Einsätze zwischen zwei Schärfungen sind möglich; ihre Standzeit wird zusammengezählt.
- Das Datum darf in der Vergangenheit liegen, aber nicht in der Zukunft und nicht vor dem vorherigen Schritt. Gespeichert wird immer beides: wann es geschah und wer es wann eingetragen hat.
- **Irrtum:** Der jeweils letzte Schritt lässt sich mit Grund zurücknehmen. Er bleibt durchgestrichen im Verlauf. Eine Ausmusterung nimmt nur der Bereichsadministrator zurück. **[F]**
- Endgültig löschen darf nur der Bereichsadministrator und nur Werkzeuge ohne Einsatz und ohne Schärfung. **[F]**

**Gründe** sind je eine Liste, erweiterbar mit „+“. Vorgaben **[F]**: außerplanmäßiger Wechsel – Nagel/Metall im Holz, Riss, Zahnausbruch, Bruch, schlechtes Schnittbild, überhitzt; Ausmusterung – Schärfgrenze erreicht, Riss, Bruch, Grundkörper verzogen, nicht wirtschaftlich, verloren.

Umrüsten auf ein anderes Werkzeug zählt als planmäßig. Beim außerplanmäßigen Wechsel kann man eine Störung verknüpfen oder neu anlegen; Pflicht ist es nicht.

## 5. Kleinteile als Menge
Zerspanermesser, Wendeplatten oder einfache Bohrer bleiben **Ersatzteile im vorhandenen Lager**. Das Werkzeugarchiv führt keinen zweiten Bestand, sondern ergänzt Einsatz und Schärfen. **[F]**
- Das Teil bekommt eine Werkzeugart. Es erscheint dann im Werkzeugarchiv mit „scharf / im Einsatz / stumpf / außer Haus“.
- Diese vier Zahlen sind **Lagerorte**: Je Abteilung legt man fest, welcher Lagerort „stumpf“, „im Einsatz“ und „außer Haus“ ist; alles andere gilt als scharf. Ein Wechsel ist damit eine Umbuchung, der Gesamtbestand bleibt richtig, auch bei der Inventur.
- Erst beim Ausmustern wird die Menge als Verbrauch auf die Anlage gebucht, an der sie zuletzt lief.
- Arten ohne Schärfen: Der Ausbau ist gleich der Verbrauch.
- Laufzeit und Laufleistung gibt es je Einsatz („24 Messer, 180 h“), nicht je Stück. Wer es je Stück braucht, führt Einzelstücke.

## 6. Zerspaner: Kopf, Messer, Satz
Beim Anlegen wählt man die Ausführung *(Auswahl und Vorgabe je Art kommen mit Paket 5; bis dahin ist alles „Einzelnes Werkzeug“)*:

| Ausführung | Bedeutung |
|---|---|
| Einzelnes Werkzeug | wie ein Sägeblatt |
| Messersatz | mehrere Messer mit **einer** Nummer; wird zusammen eingebaut und geschärft |
| Kopf | hat Plätze für einen Messersatz oder für lose Messer (Menge) |
- Der Kopf sitzt an der Einsatzstelle, der Messersatz im Kopf. Wird der Kopf ein- oder ausgebaut, geht sein Inhalt mit.
- Wird nur der Satz gewechselt, bleibt der Kopf in der Anlage. Beide haben ihre eigene Laufzeit und eigene Schärfungen.
- Einzelne Messer eines Satzes ersetzen: mit Anzahl und Grund in der Akte des Satzes; seine Nummer bleibt.

## 7. Laufzeit und Laufleistung
**Woher der Wert kommt.** Je Einsatzstelle ordnet man jeder Einheit eine Quelle zu:
1. **Zähler der Anlage** (Reiter „Messwerte“): Betriebsstunden, m³ … – auch Werte, die automatisch von der Steuerung kommen.
2. **Von Hand:** Beim Ausbau trägt man die Leistung dieses Einsatzes ein.
3. **Geschätzt** (nur Stunden, Frage 1): Produktionszeit der Anlage laut Arbeitszeiten abzüglich gebuchter Stillstände.

Beim Wechsel schlägt der Assistent den letzten Zählerstand vor und zeigt, wie alt er ist; man bestätigt oder tippt den aktuellen. Ein getippter Stand wird auch bei der Anlage gespeichert, mit denselben Prüfungen wie dort (nicht rückwärts, Rückfrage bei ungewöhnlichem Anstieg). Für die der Einsatzstelle zugeordneten Zähler genügt dafür das Wechselrecht. **[F]**

**So wird gerechnet**
- Ohne Zählertausch: Stand beim Ausbau minus Stand beim Einbau.
- Mit Zählertausch: Summe der Abschnitte. Beispiel: Einbau bei 9.800 h, alter Zähler zuletzt 9.950 h, neuer beginnt bei 0 h, Ausbau bei 40 h → 150 + 40 = 190 h.
- Verbrauchs-Messgrößen (je Eintrag eine Menge): Summe der Einträge während des Einsatzes.
- Läuft der Einsatz noch, gilt der letzte bekannte Stand mit Datum: „142 h (Stand 27.12.)“.
- Fehlt ein Stand, bleibt der Wert **leer**, nie 0. Er lässt sich nachtragen. Von Hand eingetragene Werte gehen vor.
- Jeder Wert trägt seine Herkunft: Zähler, von Hand, geschätzt, Anfangsstand. Geschätztes steht mit „≈“.
- Wird ein verwendeter Zählerstand ungültig gesetzt, zeigt der Einsatz „Stand prüfen“, statt still falsch zu rechnen.

## 8. Schärfen
**Intern.** Stumpfe Werkzeuge sammeln sich unter „Wartet auf Schärfen“. Man markiert eines oder mehrere und legt einen **Schärfauftrag** an. Dahinter steht eine normale Aufgabe: mit Zuweisung, Termin (an Arbeitstagen), Benachrichtigung, Zeiterfassung am PC und Terminal, Material und Kommentaren. Neu ist nur die Liste der Werkzeuge darin.
- Beim Fertigstellen fragt der vorhandene Assistent zusätzlich je Werkzeug: geschärft / nicht möglich / ausgemustert, dazu das Maß. „Alle geschärft“ ist ein Knopf.
- Die gebuchte Zeit gehört zum Auftrag. Auf die Werkzeuge wird sie gleichmäßig verteilt; Kleinteile zählen als eine Position. **[F]**
- Die Anlage der Aufgabe ist der letzte Einsatzort, wenn alle Werkzeuge denselben haben, sonst bleibt sie leer. **[F]**
- Wird die Aufgabe auf anderem Weg geschlossen (Board, App, KI-Zugang), bleiben die Werkzeuge „beim Schärfen“ und stehen unter „Ergebnis fehlt“. Wird sie gelöscht, gehen sie zurück auf „wartet“.

**Extern.** „Versenden“ fasst Werkzeuge zu einer Sendung zusammen: Schärfdienst (Partner mit neuem Kennzeichen „Schärfdienst“), Versanddatum, erwartete Rückkehr, Sendungsnummer, Lieferschein als PDF. Die Rückkehr bucht man je Werkzeug, auch in Teilen: geschärft, ungeschärft zurück oder **extern ausgemustert** mit Grund und Datum. Kosten je Stück oder als Gesamtbetrag, der gleichmäßig verteilt wird.

## 9. Assistent „Werkzeugwechsel“
Gleiche Machart wie „Neu anlegen“ und „Fertigstellen“. Start: Menüband, Scan am Werkzeug, Anlagenseite, Terminal.

```
 1 Wo?            2 Raus             3 Rein            4 Stand            5 Prüfen
┌──────────────────────────────────────────────────────────────────────────────┐
│ Werkzeugwechsel                                                 Schritt 2/5  │
│ Bandsäge 1 – Band                                                            │
│ Im Einsatz: WZ-00017 Sägeband 260x1,4 · seit 27.12. 14:10                    │
│                                                                              │
│ Warum?     (•) planmäßig   ( ) außerplanmäßig  Grund: [ Nagel/Metall   v][+] │
│ Wohin?     (•) wartet auf Schärfen  ( ) Lager  ( ) ausmustern                │
│ Bemerkung  [______________________________]   [Foto]                         │
│                                                    [Zurück]  [Weiter]        │
└──────────────────────────────────────────────────────────────────────────────┘
```
1. **Wo?** Anlage über den vorhandenen Auswahlbaum samt Lageplan, dann die Einsatzstelle. Hat die Anlage nur eine, entfällt die Frage.
2. **Raus.** Das eingebaute Werkzeug steht schon da. Grund ist bei „außerplanmäßig“ und „ausmustern“ Pflicht.
3. **Rein.** Scannen oder wählen; angeboten werden nur scharfe Werkzeuge der passenden Art. „Nichts einbauen“ ist möglich.
4. **Stand.** Zählerstand bestätigen oder eintippen, Zeitpunkt (Vorgabe jetzt). „Weiß ich nicht“ ist erlaubt.
5. **Prüfen.** Zusammenfassung, Speichern. Danach: „Schärfauftrag anlegen“, „Störung melden“, „Nächster Wechsel“.
- Wird der Assistent von der Einsatzstelle aus oder per Scan des neuen Werkzeugs gestartet, sind die bekannten Schritte ausgefüllt.
- Aus- und Einbau werden zusammen gespeichert, ganz oder gar nicht. Doppeltes Absenden bucht nur einmal. Haben zwei Personen gleichzeitig gewechselt, bekommt die zweite den neuen Stand gezeigt.
- Nach demselben Muster, nur kürzer: Werkzeug anlegen, Schärfauftrag, Versand, Rückkehr, Ausmustern.

## 10. Seiten, Menüband, Anlagenstamm, Terminal
Bereich **„Werkzeuge“** nach „Betriebsmittel“, nur im neuen Rahmen. Die Leiste hat heute 13 Bereiche, dann 14. **[F]**

| Seite | Inhalt |
|---|---|
| Übersicht | Widgets des Bereichs |
| Werkzeuge | links Baum nach Art und Hersteller (umschaltbar: nach Einsatzort), Mitte Liste und Akte |
| Einsatzstellen | was sitzt wo, seit wann, Standzeit, Rest bis zum Wechsel; fällige zuerst |
| Schärfen | Wartet · Intern · Außer Haus · Ergebnis fehlt |
| Auswertung | Abschnitt 13 |

**Akte:** Reiter Übersicht, Stammdaten, Einsätze, Schärfungen, Buchungen (Zeit, Material, Kosten; Summe und Einzelbuchungen), Dokumente, Änderungen.
**Menüband:** Neu, Wechsel, Schärfauftrag, Versenden, Rückkehr, Ausmustern, Etikett, Export; ohne Recht ausgegraut. Arten, Gründe und Lagerorte stehen unter „Einstellungen“.

**Anlagenstamm** (alles Buchbare ist im Stamm sichtbar): neuer Reiter „Werkzeuge“ mit Einsatzstellen, aktueller Bestückung, Einsätzen, Zahl der planmäßigen und außerplanmäßigen Wechsel und Schärfkosten, samt Unteranlagen. Einsatzstellen werden hier gepflegt. Die Schärfzeit erscheint über die Aufgabe schon im Reiter „Zeitbuchungen“ und wird hier nur verlinkt. Schärfdienst und Hersteller zeigen ihre Werkzeuge und Sendungen, der Lagerort die dort liegenden Werkzeuge.

**Terminal:** neue Kachel „Werkzeugwechsel“, je Terminal einschaltbar, Vorgabe aus. Nur mit Karte, damit der Benutzer feststeht. **[F]** Angeboten werden die Einsatzstellen am Standort des Terminals; große Tasten, Scan mit Handscanner oder Kamera. Schärfaufträge erscheinen wie andere Aufgaben unter „Vorgänge“; das Ergebnis je Werkzeug wird dort abgefragt.

**Etikett und QR:** neue Etikettenart „Werkzeug“ im Designer. Der Scan öffnet die Akte. Für Werkzeuge, auf denen kein Etikett hält, zählt die eingravierte Nummer.

## 11. Rechte
| Recht | erlaubt | schließt ein | bekommt zum Start **[F]** |
|---|---|---|---|
| `bereich.werkzeuge` | Bereich in der Leiste | – | wer `bereich.anlagen` hat |
| `tooling.view` | Akten, Einsatzstellen, Auswertung sehen | – (Leserecht, eigenständig) | wer `infrastructure.view` hat |
| `tooling.change` | Wechsel buchen | view | wer `infrastructure.edit` hat |
| `tooling.sharpen` | Schärfauftrag, Versand, Rückkehr | view | wer `infrastructure.edit` hat |
| `tooling.retire` | ausmustern | view | wer `infrastructure.edit` hat |
| `tooling.edit` | Werkzeuge, Arten, Gründe, Einsatzstellen pflegen | view | wer `infrastructure.edit` hat |
| `tooling.cost_view` | Arbeitszeit in Euro und Kosten je Einheit in der Auswertung (Abschnitt 23) | – (eigenständig) | wer `projects.budget_view` hat |
| `tooling.admin` | alles im Bereich, Ausmusterung zurücknehmen, endgültig löschen | alle außer `tooling.cost_view` | wer `infrastructure.admin` hat |
- Alle gelten mit Abteilungsebene. Einzelrechte und Sperren werden bei der Migration mit derselben Abteilung übernommen.
- **Wirksame Abteilung:** die des Werkzeugs, sonst die des Einsatzorts, sonst die des Lagerorts. Außer Haus zählt der letzte Einsatzort. Ohne Abteilung sieht es jeder mit dem Leserecht. Ein Wechsel prüft Werkzeug **und** Anlage.
- Arten, Gründe und Einheiten gelten für alle Abteilungen und verlangen `tooling.edit` ohne Abteilungsgrenze.
- **Zwei-Faktor:** alle in die Liste „ohne zweiten Faktor nur in der Stammabteilung“, wie bei Messmitteln.
- Kleinteile buchen verlangt zusätzlich das vorhandene Recht zum Materialbuchen am Lagerort.
- Namen: Den letzten Wechsler sehen alle mit Leserecht. Einzelne Zeitbuchungen anderer nur mit dem Recht für fremde Buchungen.

## 12. Widgets und Erinnerungen
**Widgets:** Fällige Wechsel · Wartet auf Schärfen (mit „Außer Haus, überfällig“) · Werkzeuge nach Zustand (Zahlen) · Letzte Wechsel mit Sprung zum Assistenten · Außerplanmäßige Wechsel der letzten 30 Tage. Gleiche Sicht wie die Seiten.

| Anlass | wann | wer |
|---|---|---|
| Wechsel bald fällig | ab 90 % des Intervalls (je Art änderbar) | Zuständige der Einsatzstelle, sonst der Art |
| Wechsel fällig | bei 100 % | dieselben; auf Wunsch entsteht eine Aufgabe (Frage 4) |
| Schärfgrenze erreicht | bei der Rückkehr und beim Versand | Hinweis im Assistenten |
| Rückkehr überfällig | am Tag nach dem erwarteten Datum | wer versandt hat |
| Zählerstand fehlt | Zähler 7 Tage ohne neuen Wert, Werkzeug im Einsatz | Zuständige der Einsatzstelle |

Je Anlass und Einsatz kommt genau eine Meldung. Intervalle in Tagen und die erwartete Rückkehr folgen der Regel „fällig nur an Arbeitstagen“. Intervalle nach Zähler haben keinen Kalendertag und werden dort nicht verschoben.

## 13. Auswertungen
Filter: Zeitraum, Art, Hersteller, Typ, Anlage/Einsatzstelle, Abteilung. Gruppieren nach Hersteller, Typ, Art oder Anlage. Ausgabe als CSV sowie als Druckblatt mit PDF, Word und Excel. **Grundregel:** Ein Einsatz zählt in dem Zeitraum, in dem er **endete**.

| Kennzahl | Definition |
|---|---|
| Laufzeit | Summe der Stunden aller beendeten Einsätze |
| Laufleistung | dasselbe je Einheit; verschiedene Einheiten werden nie zusammengezählt |
| Standzeit je Schärfung | Laufleistung zwischen zwei Schärfungen; Durchschnitt und mittlerer Wert (Median). Zählt im Zeitraum der Schärfung |
| Zahl der Wechsel | Ausbauten im Zeitraum, getrennt nach planmäßig und außerplanmäßig |
| Anteil außerplanmäßig | außerplanmäßige geteilt durch alle Ausbauten, dazu Rangliste der Gründe |
| Schärfungen | Ergebnis „geschärft“ im Zeitraum, intern und extern getrennt; nicht mögliche gesondert |
| Schärfzeit | gebuchte, abgeschlossene Zeit der Schärfaufträge; je Werkzeug nach der Verteilung aus Abschnitt 8 |
| Durchlaufzeit | Kalendertage vom Versand (intern: Auftrag angelegt) bis zur Rückkehr |
| Lebensdauer | Laufleistung und Schärfungen vom ersten Einbau bis zur Ausmusterung, samt Anfangsstand; nur ausgemusterte Werkzeuge |
| Schärfkosten | externe Kosten plus interne Zeit mal Stundensatz der Kostenstelle; ohne Satz „Satz fehlt“ |
| Kosten je Einheit | (Kaufpreis + Schärfkosten) geteilt durch Laufleistung; nur ausgemusterte Werkzeuge mit Preis |
| Ausmusterungen | Zahl nach Grund, intern und extern getrennt |
- Zu jeder Zahl steht, wie viele Einsätze dahinterstehen und wie viele ohne Wert fehlen. Unter 5 Einsätzen: „wenige Daten“. **[F]**
- Geschätzte Werte lassen sich ausblenden. Einsätze im Kopf und im Satz zählen je Art getrennt, nie zusammen.
- Es gibt **keine** Auswertung nach Personen. **[F]**

## 14. Bauwege, Datenmodell, Wiederverwendung
| Weg | Dafür | Dagegen |
|---|---|---|
| **A Eigener Stamm auf vorhandenen Bausteinen (Empfehlung)** | passt zum Lebenslauf; Vorbild Messmittel ist erprobt | eigene Tabellen und Seiten |
| B Werkzeug als Anlage im Infrastrukturbaum | Messwerte, Zeit und Historie sofort da | hunderte Einträge im Baum, wandern ständig; Ein-/Ausbau und Außer Haus fehlen trotzdem |
| C Werkzeug als Ersatzteil mit Zusatzfeldern | Bestand, Einkauf und Etikett sofort da | Lager kennt nur Mengen, keine Akte je Stück; für Kleinteile aber richtig (Abschnitt 5) |

**Tabellen (grob):** `tooling_kinds`, `tooling_kind_units`, `tooling_reasons`, `tooling_items` (Werkzeuge, mit Zustand und Kopf), `tooling_places` (Einsatzstellen), `tooling_place_sources` (Einheit → Messgröße), `tooling_uses` (Einsätze, auch Mengen), `tooling_use_values` (Wert, Einheit, Stand, Herkunft), `tooling_orders` (Schärfauftrag → Aufgabe oder Sendung), `tooling_order_items` (Ergebnis je Werkzeug), `tooling_events` (Verlauf); Sicht `tooling_department`. Je Einsatzstelle und je Werkzeug höchstens ein offener Einsatz (eindeutiger Index). Bilder und Dokumente über die vorhandenen Anhänge.

| Baustein | Beleg im Code | Nutzung |
|---|---|---|
| Messmittel als Vorbild | `internal/web/gauges*.go`, Migration 269, 275 | Nummer, Zustand, Sicht, Versand, Fristenlauf, Kennzeichen am Partner |
| Assistenten | `create_wizard.go`, `completion.go`, Vorlagen `widgets/create_wizard.gohtml`, `completion_wizard.gohtml` | Stil und Ablauf; Ergebnisfrage nach dem Muster `completion_obligation.go`, heute nur Wartung – für Aufgaben neu |
| Anlagenauswahl, Lageplan | `widgets/infra_tree_picker.gohtml`, `siteplan_web.go`, `pdh-siteplan.js` | unverändert |
| Zähler und Messwerte | `internal/core/readings` (`Write`, `Last`), `measure_sources.go`, `readings_capture.go` | Stand lesen und schreiben. `CounterUsage` nicht nehmen: lässt 4 h nach dem Startzeitpunkt aus |
| Produktionszeit | `production_time.go`, `production_duration.go` | Schätzung der Stunden |
| Aufgaben, Zuweisung | `internal/modules/tasks`, `internal/core/assignees` | Schärfauftrag; Löschen nur über `tasks.DeleteIn` |
| Zeit | `internal/core/timecheck` (`Writer`) | Buchung läuft auf die Aufgabe; kein neues Buchungsziel |
| Lager | `internal/modules/inventory` (`Transfer`, `BookInTx`, `BookBatch`) | Kleinteile. `Transfer` hat keine Anlage; der Bezug steht am Einsatz |
| Hersteller, Schärfdienst | `business_partners` (Migration 064, 067), `partners.go` | Auswahl und Kennzeichen |
| Fälligkeit | `internal/core/duedate/kinds.go` | zwei neue Arten: Wechsel nach Tagen, erwartete Rückkehr |
| Etikett, Scan, Terminal | `label_fields.go`, `label_docs.go`, `scan.go`, `terminal_functions.go`, `terminal_erfassen.go` | neue Etikettenart, neues Scan-Ziel, neuer Schalter |
| Felder, „+“ | `fieldsets.go`, `widgets/select_add.gohtml` | neues Modul „Werkzeuge“ |
| Export, Vorlagen, Kosten | `office_export.go`, `internal/modules/document`, `costcenter_rates.go` | Lieferschein und Druckblatt als mitgelieferte Vorlage, hoch und quer; Stundensatz |
| Bereich, Rechte | `nav_areas.go`, `area_overview.go`, `perm_gate.go`, `admin_home_gate.go`, `rbac/hierarchy.go`, `rbac/twofa.go` | überall eintragen |

## 15. Pakete
Jedes Paket ist für sich nutzbar und enthält Handbuch, Änderungsprotokoll, Rechteprüfung, Widget und Tests (Sicht je Abteilung, gleichzeitiger Wechsel, Migration zweimal auf leerer Datenbank).

| Nr. | Inhalt | Nutzen danach |
|---|---|---|
| 1 | Bereich, Rechte, Arten, Akte, Einsatzstellen, Assistent Wechsel, einfache Buchung „geschärft zurück“, Ausmustern, Reiter an der Anlage, Suche | Archiv läuft: wo, seit wann, wer, warum |
| 2 | Einheiten, Zähler der Anlage als Vorschlag, Handeingabe, Intervalle, Erinnerungen, Einsatzstellen nach Fälligkeit | Laufzeit und fällige Wechsel |
| 3 | Schärfauftrag mit Zuweisung und Zeit, Versand und Rückkehr, Lieferschein, Kosten | Schärfen lückenlos |
| 4 | Terminal, Scan, Etikett „Werkzeug“ | Wechsel direkt an der Maschine |
| 5 | Kleinteile als Menge, Kopf/Messer/Satz; je Art „Führung“ (Einzelstück, Menge oder beides) und „Ausführung“; „Aus dem Lager übernehmen“ beim Anlegen | Zerspaner vollständig, kein doppelter Bestand |
| 6 | Auswertungen mit Export und Druckblatt | Herstellervergleich, Kosten |

Die Reihenfolge ist auch die Abhängigkeit: 2 bis 6 brauchen 1, 6 braucht 2 und 3. Paket 4 und 5 sind tauschbar. Daten für die Auswertung sammeln sich ab Paket 1.

## 16. Offene Fragen an den Anwender
1. **Anlagen ohne Betriebsstundenzähler:** Soll das PDH die Laufzeit aus den Arbeitszeiten der Anlage abzüglich der Stillstände schätzen? *Empfehlung: ja, immer mit „≈“ gekennzeichnet und in Auswertungen ausblendbar.*
2. **Wann entsteht ein interner Schärfauftrag?** Bei jedem Ausbau von selbst oder gesammelt von Hand? *Empfehlung: gesammelt von Hand; je Art einschaltbar „ab n wartenden Werkzeugen von selbst“.*
3. **Wer darf ausmustern?** Jeder, der wechselt, oder nur mit eigenem Recht? *Empfehlung: eigenes Recht. Wer es nicht hat, schlägt das Ausmustern im Assistenten vor; das Werkzeug wartet dann auf die Entscheidung.*
4. **Fälliger Wechsel:** Nur Meldung und Liste, oder zusätzlich eine Aufgabe? *Empfehlung: Meldung und Liste; die Aufgabe je Art einschaltbar, Vorgabe aus – bei täglichen Bandwechseln wären es sonst zu viele.*
5. **Vorhandene Liste:** Gibt es heute schon eine Liste der Sägen (Excel, Papier, Nummern auf den Werkzeugen)? *Empfehlung: wenn ja, bitte ein Muster geben; dann kommt eine einmalige Übernahme aus CSV in Paket 1.*

## 17. Antworten des Anwenders (28.12.2026)
1. **Laufzeit:** keine Schätzung. „Es gibt dann einen manuell einzutragenden Wert, eigentlich immer“: Die Handeingabe beim Ausbau ist immer möglich und der Regelfall, ein Zähler der Anlage ist nur ein Vorschlag. Abschnitt 7 Punkt 3 und das „≈“ entfallen.
2. **Schärfauftrag:** gesammelt von Hand, je Art einschaltbar „ab n wartenden Werkzeugen von selbst“.
3. **Ausmustern:** eigenes Recht; alle anderen schlagen es im Assistenten vor, das Werkzeug wartet auf die Entscheidung.
4. **Fälliger Wechsel:** Meldung und Liste, Aufgabe je Art einschaltbar, Vorgabe aus.
5. **Vorhandene Liste:** nur auf Papier. Kein CSV-Import; „mehrere gleiche anlegen“, eingravierte Nummer und Anfangsstand müssen das Abtippen schnell machen (schnelle Reihenerfassung).

## 18. Festlegungen aus der Prüfung von Paket 1 und 2 (28.12.2026)
Sie gehen den Abschnitten 7, 9 und 12 vor.
- **Reihenfolge im Assistenten:** Raus, Wann, Laufleistung, Rein, Prüfen. Der Vorschlag gilt zum gewählten Zeitpunkt.
- **Zähler:** Gezählt wird ab dem ersten Stand nach dem Einbau bzw. nach dem letzten Handwert, mit „mindestens“ und dem Datum beider Stände. Voll zählt nur ein Stand genau zum Einbau. Wählbar sind nur Zähler in derselben Einheit; umgerechnet wird nicht.
- **Fällig** wird ein Wechsel nur aus eingetragenen Werten. Der Zähler allein führt zu „laut Zähler voraussichtlich fällig“: eigene Anzeige, eigene Meldung, keine Aufgabe. „Stand fehlt“ bleibt daneben stehen.
- **Veralteter Stand:** Jedes Formular schickt den gesehenen Stand mit. Passt er nicht mehr, wird nichts gebucht und das Formular leer neu gezeigt.
- **Stillgelegte Anlage:** lesen und ausbauen ja, einbauen nein, keine Meldungen.
- **Aufgabe oder Meldung:** Wer über die Aufgabe zuständig ist, bekommt keine Meldung. Sieht jemand davon die Anlage nicht, entsteht die Aufgabe ohne Zuständige.
- **Ausbau zurücknehmen:** Wurde die Laufleistung danach geändert, wird abgelehnt, bis dort wieder die Angabe vom Ausbau steht. Derselbe Wert als Endstand nachgetragen gilt als Änderung; stand beim Ausbau nichts oder nur ein Zwischenstand, wird das Feld geleert. Inzwischen gelöschte Bezüge (Lagerort, letzte Anlage, Grund, Person) werden leer übernommen.
- **Rückdatierter Ausbau:** Ein späterer Zwischenstand ist kein Endstand; die Person muss einen Wert angeben. Vollständig ist nur ein Wert, der für den Ausbau eingetragen wurde.
- **Dieselbe Minute** gilt nur dann als derselbe Zeitpunkt, wenn Einbau oder Ablesung auf die volle Minute steht.
- **„Stand fehlt“** wird unabhängig von der Fälligkeit gezeigt und gemeldet. Nur eine offene Aufgabe ersetzt die Meldung.
- **Sicht (zu Abschnitt 11):** „Den letzten Wechsler sehen alle mit Leserecht“ meint das Leserecht an Werkzeug **und** Anlage. Zu Einsätzen an einer Anlage, die die Person nicht sieht, gehen nur der allgemeine Ortshinweis und die Art des Schritts an die Seite, keine Zeiten, Personen, Notizen, Einzelwerte und Zählervorschläge. Summen über das Werkzeug und die Zahl der Wechsel bleiben.
- **Sperren:** Anlagen und Lagerorte samt übergeordneten (FOR SHARE), Einsatzstellen, Aufgaben (seit Paket 3), Werkzeuge, Einsätze, eingravierte Nummern. Rechte werden vorher geprüft, ihre Grundlage unter der Sperre erneut gelesen.

## 19. Festlegungen aus Paket 3 (29.12.2026)
- **Sicht auf Aufträge:** Ein Auftrag ist sichtbar, sobald die Person eines seiner Werkzeuge sieht. Die übrigen stehen nur als Anzahl da. Titel und Text der Aufgabe nennen weder Werkzeug noch Anlage; gehören die Werkzeuge zu mehreren Abteilungen, auch keine Arten und Mengen. Sieht eine von Hand gewählte zuständige Person nicht alle Werkzeuge, ist das erlaubt, beim Anlegen steht aber ein Hinweis.
- **Ergebnis im Assistenten:** Es wird erst nach dem Abschluss der Aufgabe gebucht. Vorher läuft dieselbe Buchung deshalb einmal zur Probe und wird zurückgerollt. Zur Wahl stehen nur Lagerorte, an denen die Person schärfen darf. Die Aufgabenseite verweist auf den Auftrag.
- **Ausmustern im Ergebnis** ohne das Recht dafür wird ein Vorschlag.
- **Kosten** sieht, wer am Werkzeug schärfen oder es pflegen darf. Ein eigenes Kostenrecht gibt es nicht. **[F]**
- **Automatik** je Art und Abteilung, im 15-Minuten-Lauf. Nicht dabei: Werkzeuge an der Schärfgrenze, ungeschärft zurückgekommene und solche aus einem gelöschten oder zurückgenommenen Auftrag. Zuständige nur, wenn sie alle Werkzeuge sehen. **[F]**
- **Überfällige Rückkehr:** eine Meldung je erwartetem Tag an die Person, die verschickt hat. **[F]**
- **Lieferschein** nur, wenn die Person alle Werkzeuge der Sendung sieht; ohne Kosten, Anlagen und Lagerorte.
- **Aufgabe gelöscht:** Der Schritt „Schärfauftrag gelöscht“ lässt sich nicht zurücknehmen. Löschen darf die Aufgabe nur, wer an allen Werkzeugen ohne Ergebnis schärfen darf (`tasks.Service.DeleteGuard`, Löschantrag der KI in `mcpDeleteMay`); Läufe ohne Person bleiben frei. Geht die Aufgabe nur ins Archiv, behält der Auftrag den Verweis.
- **Zeitanteil:** gleichmäßig; übrige Minuten bekommen die ersten Werkzeuge nach Kennung. Die Summe stimmt immer, auch mit nicht sichtbaren Werkzeugen.
- **Kosten nachtragen** (Rechnung kommt später): für Paket 4 vorgemerkt, siehe Abschnitt 20. Der Eintrag im Verlauf (wer, wann) braucht einen neuen Schritt in `tooling_events` und damit eine Migration.

## 20. Festlegungen aus Paket 4 (29.12.2026)
- **Terminal:** Schalter „Werkzeugwechsel“ je Terminal, Grundwert aus, nur im PDH einstellbar. Gebucht wird nur mit Karte und mit den Rechten der Person; ein eigenes Recht gibt es nicht. Zur Wahl stehen Einsatzstellen an der Anlage des Terminals und darunter. Wechselt die Karte beim Ausfüllen, wird nichts gebucht. **[F]**
- **Nur am PC:** neue Gründe, Zurücknehmen, Fotos. **[F]**
- **Eine Buchung für beide:** PC und Terminal nutzen dieselben Schritte, Feldnamen, Prüfungen und denselben gesehenen Stand (`toolingChangeBook`).
- **Scannen:** Erkannt werden der QR-Code (Adresse der Akte), die Werkzeugnummer und die Gravur, ohne Groß- und Kleinschreibung. Die Werkzeugnummer geht vor. Haben mehrere dieselbe Gravur, wählt die Person. Hat ein Ersatzteil dieselbe Nummer wie eine Gravur, öffnet das allgemeine Scannen das Ersatzteil; im Wechsel zählen nur Werkzeuge. **[F]**
- **Etikett:** eigene Art „Werkzeug“ im Etiketten-Designer mit QR-Code, Bezeichnung, Art und Maßen, Nummer und Gravur. Drucken darf, wer Werkzeuge ansehen darf. Im Rückfall auf die alten Etikettenvorlagen gibt es nur die mitgelieferte Gestaltung.
- **Kosten nachtragen:** Der Betrag steht weiter am Ergebnis und wird dort geändert. Ein eigener Schritt `cost` hält fest, wer ihn wann geändert hat und was vorher dort stand. Er ändert keinen Zustand, zählt nie als letzter Schritt und in keiner Summe. Wird das Ergebnis zurückgenommen, gilt auch der Nachtrag nicht mehr. Eintragen darf, wer die Kosten sieht. **[F]**
- **Gesamtbetrag** ist die ganze Rechnung: Schon eingetragene Beträge werden abgezogen, der Rest verteilt sich centgenau auf die Werkzeuge ohne Betrag. Ist der Rest kleiner als 0, hat jedes Werkzeug schon einen Betrag oder darf die Person nicht bei allen Werkzeugen des Auftrags Kosten eintragen, wird abgelehnt. Bliebe für ein Werkzeug 0,00, ebenso: 0 trägt nur die Person ein. Leer heißt unbekannt, 0 heißt kostenlos. **[F]**
- **Fremde Änderung an einem Betrag:** Der neue Betrag steht im Feld, die abgewiesene Eingabe darunter. Ist ein gezeigtes Ergebnis weggefallen, wird nichts gebucht. Wer sie trotzdem will, trägt sie noch einmal ein.
- **Kosten beim Buchen der Rückkehr** gelten nur für diese Rückkehr und kommen zu schon eingetragenen dazu; der Hinweis am Feld nennt die Summe nur, wer alle Kosten des Auftrags sieht. Haben sich die Kosten des Auftrags seit dem Anzeigen geändert, wird ein Gesamtbetrag nicht gebucht (`tooling.CostStamp`, unter der Sperre des Auftrags verglichen); ohne Gesamtbetrag stört das nicht. **[F]**
- **Scan ohne eindeutigen Treffer:** Jede bisherige Auswahl fällt weg, auch ein angetipptes Werkzeug mit derselben Gravur, und der Assistent bleibt beim Schritt „Rein“.
- **Widget „Schärfkosten fehlen“:** Sendungen mit Rückkehr in den letzten zwölf Monaten; Schärfen im Haus zählt nicht als fehlend. **[F]**

## 21. Festlegungen aus Paket 5a (30.12.2026)
- **Zustand = Lagerort:** Je Abteilung oder für alle gibt es höchstens einen Ort für „im Einsatz“, „stumpf“ und „außer Haus“; ein Ort steht nur für einen Zustand, Unterorte erben ihn. Gesucht wird bei der Abteilung der Anlage, dann bei den übergeordneten, dann „für alle“. **[F]**
- **Ändern eines solchen Orts** nur, solange dort keine Kleinteile liegen. „Im Einsatz“ geht nur an einem leeren Ort. **[F]**
- **Schärfauftrag** nur für Einzelstücke; Mengen werden ohne Auftrag versendet und zurückgebucht. **[F]**
- **Terminal** lehnt Kleinteile ab. **[F]**
- **Aufteilen beim Ausbau:** Vorgabe ist „alles stumpf“, bei Arten ohne Schärfen „alles verbraucht“. Ohne das Recht zum Ausmustern gibt es bei Mengen keinen Vorschlag; die Teile werden als stumpf eingetragen. **[F]**
- **Zurücknehmen** statt Storno im Lager. Eine Ausmusterung nimmt nur der Bereichsadministrator zurück. **[F]**
- **Zurücknehmen geht nur**, solange der Herkunftsort noch für denselben Zustand steht wie beim Buchen; das Werkzeugrecht gilt dabei an jedem Lagerort wie beim Buchen.
- **Bestand „im Einsatz“** ändern nur Einbau und Ausbau. Das Lager lehnt andere Buchungen, Umlagerungen und Reservierungen dort ab, außer sie verkleinern eine Abweichung zur eingebauten Menge. Inventur und Gesamtinventur buchen, was gezählt wurde; der Einsatz bleibt dabei stehen, das Kleinteil zeigt die Abweichung, und der Ausbau verlangt bei zu wenig Bestand erst die Korrektur. Was wirklich fehlt, wird beim Ausbau ausgemustert. **[F]**
- **Laufleistung:** Intervalle zählen bei Mengen nur im laufenden Einsatz, nicht über das einzelne Stück.
- **Kosten** des Schärfens stehen am Kleinteil, nicht in der Summe der Anlage: Dort ist nicht bekannt, welche Stücke geschärft wurden. **[F]**
- **Rechte:** kein neues. Kleinteile sieht, wer Werkzeuge ansehen und das Ersatzteil im Lager sehen darf; Buchen braucht zusätzlich „Lager buchen“ an jedem beteiligten Ort. **[F]**
- **Aus dem Lager übernehmen:** nur von Orten für scharfe Teile, ein Stück je Werkzeug, nicht in der Reihenerfassung. Löschen des Werkzeugs bucht das Stück zurück und braucht dafür das Lagerrecht. **[F]**
- **Mindestbestand** zählt jedes Stück im Besitz, auch eingebaute, stumpfe und versendete (Anwender 30.12.2026).
- **Warnung „zu wenig einsatzbereit“** (Anwender 30.12.2026): je Art einschaltbar mit Mindestzahl, ab Werk aus; sie gilt für jedes Teil einzeln. Am Teil: leer = Zahl der Art, 0 = keine Warnung. Ist die Art aus, warnt auch eine Zahl am Teil nicht. Gezählt wird der scharfe Bestand aller Lagerorte, Reserviertes ist dort schon abgebucht; gewarnt wird, wenn weniger da ist als die Zahl. Die Nachricht geht an die Zuständigen der Art, sonst an den Einkäufer des Teils, einmal je Unterschreiten. **[F]** für Empfänger und Zählweise.
- Kopf, Messersatz und einzelne Messer im Kopf: Abschnitt 22.

## 22. Festlegungen aus Paket 5b (30.12.2026)
- **Ausführung** (Werkzeug, Messersatz, Kopf) steht am Werkzeug, die Art gibt sie nur vor. Ändern geht, solange es nicht eingebaut ist und es noch keinen Messertausch gab. **[F]**
- **Inhalt eines Kopfs:** höchstens ein Satz oder eine Sorte loser Messer. Welche Art hineingehört, steht an der Art des Kopfs. **[F]**
- **Laufleistung:** Der Inhalt hat einen eigenen Einsatz (`parent_use_id`); Kopf und Messer zählen und werden fällig jeder für sich.
- **Ausbau eines Kopfs:** Vorgabe „ins Lager“. Der Ausbau fragt nichts zur Schärfe und sperrt nichts (Anwender 30.12.2026). Die Messer bleiben im Kopf, ihr Stand und ihre Laufleistung laufen nach dem nächsten Einbau weiter.
- **Sperre ab dem Messertausch** (Anwender 30.12.2026: „Kopf gesperrt ab Tausch“): Kommen neue Messer in einen Kopf, auch in einen leeren, lässt er sich nicht einbauen, bis sie mit „Messer scharf melden“ gemeldet sind (`knives_open`, Schritt `knives_sharp`, Migration 643). Das gilt auch für Messer, die nicht geschärft werden.
- **Tausch am eingebauten Kopf:** Er bleibt eingebaut und ist als „nicht als scharf gemeldet“ markiert. Melden geht auch dort; ohne Meldung sperrt der nächste Einbau. Strengere Fassung, der Anwender kann widersprechen.
- **Melden** braucht „Schärfen buchen“ am Kopf und an seinen Messern und lässt sich wie jeder letzte Schritt zurücknehmen. „Geschärft zurück“ am Satz im Kopf zählt die Schärfung, ersetzt die Meldung aber nicht. Werden alle Messer herausgenommen, ist der leere Kopf nicht gesperrt.
- **Messertausch** nur am PC. Das Terminal wechselt den Kopf samt Inhalt. **[F]**
- **Satz im Kopf** lässt sich dort schärfen, sonst nicht einzeln bewegen, beauftragen, versenden, ausmustern oder löschen. Sein Lagerort bleibt der Stammplatz. **[F]**
- **Einzelne Messer ersetzen:** Der Satz behält Laufleistung und Zahl der Schärfungen. **[F]** Steckt er in einem Kopf, ist dieser danach gesperrt wie nach einem Messertausch, bei jeder Anzahl. Der Schritt steht auch im Verlauf des Kopfs, hängt an dem des Satzes und geht nur dort zurück; nötig ist das Wechselrecht auch am Kopf.
- **Rechte:** kein neues. Für mitgehende Messer genügt das Wechselrecht am Kopf; Herausnehmen und Einsetzen verlangt es auch an den Messern, bei losen Messern dazu „Lager buchen“. **[F]**
- **Zurücknehmen** nur am Kopf, immer Kopf und Messer zusammen. Wurden dabei lose Messer ausgemustert, nur der Bereichsadministrator (ein ausgemusterter Satz: zuerst in seiner Akte). Die Messer müssen nach Art und Plätzen noch in den Kopf passen.
- **Laufleistung mitgehender Messer** trägt nur ein, wer sie an diesen Messern auch nachtragen dürfte; ausbauen lässt sich der Kopf ohne diese Angabe.
- **Lose Messer** laufen nach dem nächsten Einbau weiter: Es zählen alle Einsätze in diesem Kopf seit dem Einsetzen, in Einheiten und in Tagen.
- **Fremde Messer beim Ausbau des Kopfs** (PC und Terminal): Wer nur den Kopf wechseln darf, trägt für die Messer keine Laufleistung ein; sie bleibt leer. Sehen allein genügt nicht, auch nicht beim Nachtragen.
- **Satz im ausgebauten Kopf** heißt „Im Kopf“, nicht „scharf im Lager“, und steht nicht unter „Wartet auf Schärfen“.
- **Kachel „Werkzeuge nach Zustand“:** Ein Satz in einem Kopf zählt nicht als „scharf im Lager“.
- **Messertausch zählt**, wenn Messer heraus und andere hinein kamen; nur Einsetzen oder nur Herausnehmen zählt nicht.

## 23. Festlegungen aus Paket 6 (31.12.2026)
Alle Punkte sind beim Bau festgelegt **[F]**; der Anwender kann widersprechen.
- **Zeilen:** immer je Art und Ausführung (Werkzeug, Kopf, Satz, Kleinteile), nie eine Summe über mehrere Arten oder Einheiten. Vorgabe: letzte 12 Monate, gruppiert nach Hersteller, höchstens 5 Jahre.
- **Nur Endstände zählen.** Ein Zwischenstand gilt als „ohne Wert“. Geschätzte Werte gibt es nicht (Abschnitt 17), deshalb auch keinen Filter dafür.
- **Kopf und Messer:** Der Inhalt hat eigene Laufleistung, aber keinen eigenen Wechsel. Ein Messertausch zählt am Kopf, und nur, wenn Messer heraus und andere hinein kamen.
- **Standzeit** nur zwischen zwei gebuchten Schärfungen; die Zeit vor der ersten zählt nicht. Fehlt ein Wert, entfällt der ganze Abschnitt.
- **Anlage** einer Schärfung oder Ausmusterung ist die des letzten Einsatzes davor. Ohne einen solchen heißt die Gruppe „ohne Anlage“. Durchlaufzeit gilt für jedes Ergebnis, auch „nicht möglich“.
- **Kosten je Einheit** nur, wenn Kaufpreis, alle Laufleistungen, Beträge und Sätze bekannt sind und es vor dem Archiv keine Schärfungen gab. Eine Schärfung im Haus ohne gebuchte Zeit kostet nach Abschnitt 13 (Zeit mal Satz) 0 € und wird mit ihrer Zahl genannt; sonst hätte jedes im Haus ohne Auftrag geschärfte Werkzeug nie einen Wert.
- **Schärfkosten** sind nur Beträge von Ergebnissen beim Schärfen (auch „nicht möglich“ und als Ergebnis eines Schärfauftrags ausgemustert), nie der Preis neuer Messer und nie der Betrag einer Ausmusterung ohne Schärfauftrag, auch nicht auswärts (z. B. Entsorgung). Bei Kleinteilen gibt es keine Schärfaufträge: Der Betrag beim Ausmustern zählt dort nie. Dieselbe Regel (`tooling.SharpCost`, `SharpCostSQL`) gilt für die Summen in der Akte, an der Anlage und am Kleinteil; berichtigen lässt sich jeder Betrag weiter.
- **Außerplanmäßiger Messertausch** zählt als „Messer getauscht“ am Kopf, nicht beim Anteil und nicht bei den Gründen.
- **Kleinteile:** ein Schritt zählt als eine Position; keine Standzeit, Lebensdauer oder Kosten je Einheit, weil das einzelne Stück nicht bekannt ist. Schärfungen haben keine Anlage: Gruppe „ohne Anlage“; beim Filter nach Anlage fehlen sie mit Hinweis und Zahl. Der Filter nach Abteilung nimmt die Abteilungen der Lagerorte (wie die Rechte am Teil), nicht die der Anlage. Beim Messertausch am Kopf Ausgemustertes zählt an der Anlage des Kopfs.
- **„wenige Daten“** unter 5 bei Durchschnitten, Summen und Anteilen, nicht bei bloßen Anzahlen.
- **Sicht:** Einsätze, Schärfungen und Ausmusterungen an nicht sichtbaren Anlagen zählen im Zeitraum nicht (mit Hinweis), ebenso die Standzeit und Lebensdauer, die mit ihnen enden. Endet ein Werkzeug an einer sichtbaren Anlage, stecken frühere fremde Einsätze in Standzeit und Lebensdauer. Ein Filter in der Adresse, den die Person nicht wählen kann, gilt nicht: Die Seite sagt es, CSV und Druckblatt lehnen ab.
- **Kosten** sieht, wer das Werkzeug schärfen oder pflegen darf – eingetragene Beträge und den Kaufpreis. Ohne dieses Recht steht nur „nicht sichtbar“, nie, ob ein Kaufpreis hinterlegt ist.
- **Arbeitszeit in Euro** (Anwender 31.12.2026: „Eigenes Recht“): Arbeitszeit in Euro, die Summe Schärfkosten, „Satz fehlt“ und Kosten je Einheit gibt es nur mit `tooling.cost_view`, zusätzlich zum Recht Schärfen oder Pflegen am Werkzeug. Sonst stehen Minuten und „Eingetragene Beträge“ da, mit dem Hinweis „Arbeitszeit nicht bewertet“. Gilt für Seite, CSV, PDF, Word und Excel; das Widget zeigt keine Kosten.
- **Rechte:** `tooling.cost_view` mit Abteilungsebene (Migration 690), eigenständig: schließt nichts ein, und `tooling.admin` schließt es nicht ein. Zum Start bekommt es, wer `projects.budget_view` wirksam hat (auch über `projects.admin`), Rollen und Einzelrechte samt Verboten in derselben Abteilung. Maßgeblich ist, was für die Person am Ende gilt: Engt ein eigener Eintrag die Rolle ein, gilt das auch hier; niemand bekommt mehr als sein Projektbudget. Bei zwei verschiedenen Abteilungen bleibt nur eine (eine Zeile je Recht). Druckblatt, Word und Excel brauchen zusätzlich „Formulare drucken“.
