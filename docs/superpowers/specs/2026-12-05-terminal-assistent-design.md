# Anlagenterminal als Assistent auf einem Bildschirm – Entwurf

Stand 05.12.2026, Branch `feature/terminal-assistent` (Stand `main` 0.82.110).
Mit **Vorschlag** markierte Punkte hat Claude festgelegt; sie stehen in Abschnitt 9.
**Vom Anwender am 05.12.2026 bestätigt („Passt, Plan und Bau“)**; seine Antworten auf die
Fragen aus Abschnitt 9 stehen in Abschnitt 11. Bauplan Paket 1:
`docs/superpowers/plans/2026-12-05-terminal-assistent-paket1.md`.

## 1. Anlass und Ziel

Wunsch des Anwenders vom 05.12.2026:

> „Term 1 – Bedienung als Assistent umsetzen, sodass immer nur eine Seite benötigt wird.“
> „Es muss auch an den Terminals noch etwas gebastelt werden, wäre gut wenn diese bis dahin auch fertig sind.“

„Bis dahin“ ist die Vorstellung am **12.12.2026**.

**Ziel:** Jede Funktion am Anlagenterminal läuft als Folge von Schritten auf **einem**
Bildschirm – ohne Seitenwechsel, ohne Scrollen, je Schritt eine Frage, große Tasten, unten
„Zurück“, „Weiter“/„Fertig“, „Abbrechen“, am Ende von selbst zurück zum Start. Vorbild ist
der Easy-Modus (`web/templates/easy.gohtml`).

**Nicht-Ziele:** keine neuen Fachfunktionen, keine neuen Rechte, keine Änderung an der
Terminal-Software auf dem Gerät (Raspberry Pi, Windows). Globales Terminal (Folienschau),
Kiosk-Terminal, Leitstand und Easy-Modus bleiben, wie sie sind.

**Das Paket ist gescheitert, wenn …**
- eine halb ausgefüllte Meldung beim Vorhalten oder Wechseln der Karte verloren geht,
- ein Fehler des Servers die Eingaben löscht (heute der Fall, siehe 2),
- ein Schritt bei 800×480 quer oder 480×800 hoch nicht ganz auf den Bildschirm passt,
- die Bildschirmtastatur das Feld oder die Taste „Weiter“ verdeckt,
- eine Meldung nach „Keine Verbindung – nochmal“ doppelt angelegt wird,
- jemand am Terminal mehr darf als heute (Rechte, Betriebsart, Funktionsschalter).

## 2. Bestand (Erhebung 05.12.2026)

Seiten: `internal/web/terminal_page.go` (Routen Zeile 119–162), eine Vorlage
`web/templates/terminal.gohtml` (Modus über `.Mode`), Skript `web/static/terminal.js`.
Ablauf: Schoner `/terminal` → Startseite `/terminal/info` (Taste „Neu“) → Kacheln
`/terminal/neu` → Funktion. Jede Funktion hat einen Schalter `fn_*`; aus = 404.

| Funktion | Seiten heute | Eingaben | Karte nötig | Problem |
|---|---|---|---|---|
| Störung / Ticket (`terminal_report.go`) | Neu → je Anlagenebene ein Seitenaufruf → Formular → Neu | Anlage, Kürzel (ohne Karte), Meldetext oder Text, Art, Zustand, Foto | nein | Formular scrollt; Fehler leitet um (`?m=input`) – alle Eingaben und die Anlagenwahl sind weg; Art aus dem Meldetext wird nicht genutzt |
| Rüsten (`terminal_setup.go`) | Neu → Ebenen → Rüsttasten; „Nachtragen“ eigene Ansicht | Anlage, Kürzel, Rüsttaste; Nachtragen: Taste, Beginn, Dauer | nein | Nachtragen mit drei Tastenrastern scrollt; Seite hat keine Taste „Zurück“ |
| Stillstand (`terminal_downtime.go`) | Neu → Ebenen → Grund (Tippen beginnt) bzw. „Ende“ | Anlage, Kürzel, Grund | nein | viele Gründe scrollen |
| HMI (`terminal_hmi.go`) | Neu → Liste → Viewer | HMI, Ansehen/Bedienen | je Einstellung am HMI | Liste scrollt; „Zurück“ führt zur Liste |
| Wartungen (`terminal_wartung.go`) | Neu → Liste → „Öffnen“ verlässt das Terminal (PDH) | – | ja | Bearbeiten nur im PDH |
| Vorgänge (`terminal_vorgaenge.go`) | Neu → Liste → Fenster (`?sel=`, Seitenaufruf) → Abschluss-Assistent (Fenster) | Vorgang, Personen, Aktion | je Betriebsart | Liste und Fenster scrollen (`max-height:92vh`) |
| Vorgangsleiste (`terminal_leiste.go`) | Startseite → Fenster je Aktion (`?sel=&act=`, Seitenaufruf) | Text, Person, Aktion | je Betriebsart | wie Vorgänge |
| Zeiterfassung (`terminal_zeit.go`, `_ziel.go`) | Zeit → `?wer=` → Buchen; „Arbeit beginnen“: `?arbeit=1` → `?ziel=` → Ebenen → Formular (2–7 Aufrufe) | Person, Buchungsart, Personen, Ziel, Tätigkeit, Notiz | je Betriebsart | Fenster scrollen; jede Wahl lädt neu |
| Schichtplan (`terminal_schichtplan.go`) | eine Seite; Abteilung, Plan, Woche je Seitenaufruf | – (Anzeige) | nein | Wochentabelle scrollt waagrecht und senkrecht |
| Material | Sprung ins PDH `/inventory/book` | Teile, Mengen | je Betriebsart | verlässt den Terminal-Rahmen |

Querschnitt (gilt für alle Funktionen):
- **Kartenwechsel lädt neu:** `terminal.js` (Zeile 625) ruft bei jeder An- oder Abmeldung
  `location.reload()` – auf Störung, Rüsten, Stillstand, Vorgänge, Zeit. Eingaben sind weg.
- **Leerlauf ohne Warnung:** nach `data-idle` s (Vorgabe 120) hart zum Schoner; die
  Kartensitzung endet nach 2 min ohne Aktivität (`terminal_card_store.go`).
- **Höhe:** Kartenleiste (`.t-card`) und Anmeldefeld mit Ziffernblock (`.t-login`) liegen
  unten und nehmen bei 800×480 fast die halbe Höhe. `.t-rz`/`.t-list` scrollen (`overflow-y`).
  Die Bildschirmtastatur kommt vom Gerät (`/api/keyboard/show`). Stil: nur hell/dunkel.
- **Easy-Modus:** Schritte in einer Seite, Zustand im Browser, „Antippen = weiter“, Art aus
  dem Meldetext überspringt einen Schritt, Fotos auf 1600 px verkleinert, Senden per
  `fetch`, Fehler im Schritt, Eingaben bleiben – fast eins zu eins übernehmbar.
- **Fertigstellen-Assistent** (`widgets/completion_wizard.gohtml`) ist schon ein Assistent
  (Checkliste → Material → Zeit → Wer war dabei? → Kommentar → Abschluss), am Terminal ein
  Fenster mit Einmal-Token (5 min, an die Kartenperson gebunden).

## 3. Das Muster „Assistent auf einem Bildschirm“

Fester Aufbau, für alle Funktionen gleich:
- **Kopf** (eine Zeile, hoch zwei): Funktion, Anlage, angemeldete Person mit „Abmelden“
  (ersetzt die Kartenleiste unten), Schrittanzeige als Punkte („Schritt 3 von 5“), Uhr.
- **Mitte:** genau eine Frage mit ihren Antworten als große Tasten.
- **Fuß:** links „Abbrechen“, rechts „Zurück“ und „Weiter“ (im letzten Schritt „Melden“,
  „Starten“ o. ä.). Wo eine Antwort genügt, ist „Antippen = weiter“ (wie im Easy-Modus).

```
Querformat (z. B. 1024 x 600)
+----------------------------------------------------------------------------+
| Störung melden · Presse 3 > Hydraulik    o o * o o   M. Muster [x]   14:32 |
+----------------------------------------------------------------------------+
|  Art der Störung?                                                          |
|  [          elektrisch          ]   [          mechanisch          ]       |
+----------------------------------------------------------------------------+
| [ Abbrechen ]                                    [ < Zurück ] [ Weiter > ] |
+----------------------------------------------------------------------------+

Hochformat (z. B. 600 x 1024)
+--------------------------------+
| Störung melden          14:32  |
| Presse 3 · M. Muster [x]  3/5  |
+--------------------------------+
| Art der Störung?               |
| [         elektrisch         ] |
| [         mechanisch         ] |
+--------------------------------+
| [ < Zurück ]      [ Weiter > ] |
| [ Abbrechen ]                  |
+--------------------------------+
```

Regeln:
1. **Kein Scrollen.** Lange Listen **blättern seitenweise** („< 1 / 3 >“); wie viele Tasten
   passen, rechnet das Skript aus der freien Fläche. Anlagen bleiben Ebene für Ebene, aber
   ohne Seitenaufruf: der Baum (höchstens 300 Knoten, `terminalPlantTree`) kommt mit der Seite.
2. **Vorbelegung:** Anlage des Terminals gewählt (ohne Unteranlagen entfällt der Schritt),
   Kartenperson überall vorgewählt.
3. **Tastatur:** Textschritte haben das Feld oben; Enter im einzeiligen Feld = „Weiter“.
4. **Foto:** freiwilliger Schritt, bis 3 Fotos, im Browser verkleinert; ohne Kamera entfällt er.
5. **Fehler am Schritt:** Prüfung je Schritt; Fehler des Servers springen zum betroffenen
   Schritt. Die Eingaben bleiben immer stehen.
6. **Keine Doppelmeldung:** Jeder Abschluss trägt eine Einmal-Kennung.
7. **Leerlauf:** 20 s vor der Rückkehr „Noch da?“ mit „Weitermachen“; danach verworfen,
   nichts Halbes gespeichert. Jede Berührung hält die Kartensitzung wach.
8. **Kartenwechsel:** kein Neuladen. Kopf und „Wer?“ zeigen die neue Person, Eingaben bleiben;
   fehlt dann ein Recht, steht das am Schritt. Nur der Fertigstellen-Assistent endet (sein
   Token gilt für die Kartenperson); der Vorgang bleibt unverändert.
9. **Anmelden ohne Kartenleser:** Das Feld unten entfällt; „Anmelden“ im Kopf öffnet
   Kartennummer, PIN und Ziffernfeld als Fenster.
10. **Start und Ende:** Schoner, Startseite und Kacheln bleiben (**Vorschlag**, Frage 2).
    Nach dem letzten Schritt 3 s „Danke“, dann die Startseite (heute: die Kacheln).

## 4. Schritte je Funktion

**Störung und Ticket** (Ticket fragt „Was wird gebraucht?“):

| Schritt | Frage/Inhalt | Vorbelegung | weiter mit |
|---|---|---|---|
| 1 Wo? | Anlage Ebene für Ebene, Taste „<Anlage> wählen“ | Terminal-Anlage; entfällt ohne Unteranlagen | Antippen eines Blatts |
| 2 Was ist los? | Meldetexte der Anlage als Tasten, dazu „Eigener Text“ | – ; entfällt ohne Meldetexte | Antippen |
| 3 Beschreibung | Textfeld (Pflicht ab 3 Zeichen ohne Meldetext, sonst freiwillig) | leer | Weiter |
| 4 Art | elektrisch / mechanisch | entfällt, wenn der Meldetext die Art vorgibt | Antippen |
| 5 Zustand | Anlage läuft / Anlage steht | – | Antippen |
| 6 Foto | bis 3 Fotos, Vorschau | – | Weiter / „Ohne Foto weiter“ |
| 7 Prüfen | Zusammenfassung; ohne Karte „Kürzel/Name (freiwillig)“ | Kartenperson | „Melden“ → Danke → Start |

**Rüsten:** 1 Wo? (wie oben) · 2 Läuft eine Rüstzeit: Text, ggf. „Höchstdauer
überschritten“, Taste „Fertig“; sonst Rüsttasten (blättern, laufende gesperrt), Feld Kürzel
(ohne Karte) und Taste „Nachtragen“ – Antippen einer Rüsttaste startet (wie heute) → Danke.
Nachtragen: 3 Rüsttaste · 4 Beginn (vor 15 min … vor 8 h) · 5 Dauer (5 min … 2 h, nur Werte
bis zum Beginn) · 6 Prüfen mit Kürzel → „Nachtragen“. Jede Wahl ist „Antippen = weiter“.

**Stillstand:** 1 Wo? (wie oben) · 2 Läuft ein Stillstand: Grund, „seit 14:02 Uhr“, Taste
„Ende“; sonst Gründe (blättern) mit Feld Kürzel, Antippen beginnt (wie heute) → Danke.

**HMI:** 1 Welches HMI? (entfällt bei genau einem) · 2 Ansehen / Bedienen (entfällt, wenn nur
Ansehen erlaubt) → **Viewer**. Der Viewer braucht die ganze Fläche und bleibt ein eigener
Vollbild-Bildschirm mit schmalem Kopf; „Schließen“ führt zum Start, nicht zur Liste.

**Vorgänge und Vorgangsleiste** (Paket 2): 1 Vorgang wählen (Reiter Meine / Störungen /
Tickets / Aufgaben, blättern; aus der Leiste vorbelegt) · 2 Was tun? (Starten, Warten,
Fertig melden, Ergänzen – nur, was erlaubt ist; sonst „Nur Ansicht – Karte vorhalten“) ·
3a Starten: Wer arbeitet daran? (Mehrfachwahl) → Starten · 3b Ergänzen: Text → Wer? (ohne
Karte) → Senden · 3c Fertig melden: Wer meldet fertig? (ohne Karte) → **Fertigstellen-
Assistent**. „Warten“ geht mit einem Tippen. Die Fenster der Leiste (`?sel=&act=`) entfallen.

**Fertigstellen-Assistent:** dieselbe Vorlage wie im PDH; am Terminal füllt er die Mitte des
Rahmens statt eines Fensters, seine Schrittanzeige wandert in den Kopf, lange Listen
(Material-Treffer, Personen) blättern. Logik, Token und Schreibwege bleiben.

**Wartungen** (Paket 2, Karte nötig): 1 Wartung wählen · 2 Was tun? Heute nur „In PDH
öffnen“; **Vorschlag** (Frage 4): auch Starten und Fertig melden – die Schreibwege gibt es
schon in der Vorgangsleiste (Art `maintenance`).

**Zeiterfassung** (Paket 2): 1 Wer bist du? (ohne Karte; Personen blättern; Taste „Wer ist
da?“ zeigt den Stand) · 2 Was buchen? Kommen, Gehen, Pause Beginn, Pause Ende (Antippen
bucht → Danke), Arbeit beginnen, Arbeit beenden · 3 Wer arbeitet mit? · 4 Woran? (Vorgänge
der Anlage, Anlage, IT-Asset, Sonstiges) · 5 Anlage (Ebenen) bzw. IT-Asset (Suche, Liste)
bzw. Text · 6 Tätigkeit (entfällt ohne Katalog) · 7 Notiz und Prüfen → Starten.

**Schichtplan** (Paket 2): kein Assistent, eine **Anzeige** im selben Rahmen. Abteilung,
Plan und Woche als Reiter über der Mitte (ohne Seitenaufruf). Die Wochentabelle blättert
nach Personen, im Hochformat zusätzlich nach Tagen. Fuß: nur „Zum Start“.

**Material:** bleibt in diesem Paket der Sprung in die PDH-Seite „Material buchen“ mit
„Zurück zum Terminal“ (**Vorschlag**, Frage 3). Ein eigener Assistent „Entnahme“ (Teil
scannen → Menge → Buchen) wäre ein eigenes Paket.

## 5. Wege zum Bauen

**A – Schritte im Browser auf einer gerenderten Seite (wie Easy-Modus).** Je Funktion eine
Seite mit allen Schritten und Daten; ein gemeinsames Skript zeigt Schritt für Schritt und
sendet am Ende per `fetch` an die **bestehenden** POST-Routen, die bei `Accept:
application/json` JSON liefern (wie schon `/terminal/vorgaenge/beenden`). Was von der
Unteranlage abhängt (Meldetexte, Rüsttasten, Gründe), holt eine kleine Leseroute.
*Vorteil:* kein Seitenaufruf je Schritt (schnell am Pi), kein Neuladen bei Kartenwechsel,
Eingaben bleiben, Muster erprobt, Server-Prüfungen bleiben. *Nachteil:* mehr Skript
(`terminal.js` hat schon 80 KB), Prüfung doppelt (Browser und Server), Skripttests mit node.

**B – Hülle, die Schritte per htmx nachlädt.** *Vorteil:* Logik bleibt in Go und ist dort
testbar. *Nachteil:* htmx ist am Terminal nicht geladen; je Schritt ein Weg zum Server (am Pi
spürbar); Zwischenstand in versteckten Feldern; Kartenwechsel und Leerlauf brauchen trotzdem
Skript; viele neue Teilvorlagen und Routen.

**C – Seiten zusammenlegen ohne Schrittlogik.** Formulare enger setzen, Anlagenwahl
aufklappbar. *Vorteil:* kleinste Änderung. *Nachteil:* kein Assistent; passt bei 800×480
nicht; Scrollen bleibt; Fehler und Kartenwechsel löschen weiter die Eingaben.

**Empfehlung: A.** Nur A löst die drei Hauptfehler (Neuladen, Fehler-Umleitung, Scrollen)
ohne zusätzliche Wege zum Server und baut auf zwei erprobten Teilen auf: dem Easy-Modus und
den bestehenden Schreibwegen samt ihren Rechteprüfungen.

## 6. Rechte, Daten, Tests

**Rechte:** kein neues Recht. Es bleiben die Prüfungen der heutigen Routen: `faults.edit`,
`tickets.edit`, `setup.edit`, `downtime.edit` des Terminal-Benutzers in der Abteilung der
Anlage (bzw. „Freier Terminal-Benutzer“), `hmi.view`/`hmi.control`, `maintenance.view` der
Kartenperson, Vorgangsrechte je Betriebsart, Gerätesitzung, `terminalForeignPost`, Schalter
`fn_*`. Die neue Leseroute hängt am selben Schalter und Tor (`terminalFnRoute`,
`terminalSetupGate`) und prüft dasselbe Recht wie die Seite.

**Daten:** keine Migration. Der Zwischenstand lebt nur im Browser. Die Einmal-Kennung nutzt
die vorhandene `request_once` (im Bauplan prüfen, ob `reportCreate` sie schon aufnehmen kann).

**Tests neu:** Skripttests (node): Schrittfolge mit allen Auslassungen, Blättern nach Fläche,
Leerlauf-Hinweis, Kartenwechsel ohne Verlust. Vorlagentests: Kopf, Mitte, Fuß, Schritte;
Wächter gegen `overflow` zum Scrollen im Assistenten. Integration (`newATEnv`): JSON der
POST-Routen (Erfolg, 422 mit Schritt, 409), Leseroute nur mit Recht und Schalter,
Einmal-Kennung. Bestehende Terminal-Tests bleiben grün; feste Farben in `terminal.gohtml`
dürfen nicht steigen (`TestColorLiteralsRatchet`, heute 95).

**Browserprüfung** (Edge mit Touch-Nachbildung, Prüfskript unter `deploy/lab/`): je Schritt
`scrollHeight ≤ clientHeight`, quer und hoch bei 800×480, 1024×600, 1280×800, 1920×1080 und
um 820 px; hell und dunkel. Fiori/Fluent gibt es am Terminal nicht (geprüft wird nur, dass
die Wahl im PDH nichts ändert). Am echten Gerät (Anwender): Tastatur, Kartenleser, Berührung.

**Handbuch:** Kapitel „Anlagenterminal“ (`id="terminal"`): betroffene Abschnitte als „So
geht's“-Schritte neu, Skizze `hb-fig-terminal` anpassen; kein neues Kapitel. `CHANGELOG.md`
unter „Geändert“.

## 7. Schnitt mit Blick auf den 12.12.

**Paket 1 (nächste Korrekturversion, bis 12.12.):** Muster (Rahmen, Blättern, Fehler am
Schritt, Leerlauf-Hinweis, Kartenwechsel ohne Neuladen, Anmelden im Kopf, Einmal-Kennung),
Anlagenwahl als Schritt, **Störung, Ticket, Stillstand, Rüsten samt Nachtragen** – die
Funktionen mit den meisten Seitenaufrufen und dem Datenverlust bei Fehlern. Schätzung:
5–6 Arbeitstage samt Prüfung (Claude, Codex), Browserprüfung und Testverbund. Das reicht
bis zum 12.12. nur, wenn der Entwurf bis 06.12. bestätigt ist. Erst Muster, Störung und
Ticket; wird es knapp, wandern Stillstand und Rüsten in Paket 2.

**Paket 2 (danach, 5–7 Arbeitstage):** Vorgänge, Vorgangsleiste, Fertigstellen-Assistent im
Rahmen, Wartungen, Zeiterfassung, HMI-Auswahl, Schichtplan als Anzeige.

## 8. Nicht dabei

Material als eigener Assistent (Frage 3); Fiori/Fluent am Terminal (bleibt hell/dunkel);
globales Terminal, Folienschau, Kiosk, Leitstand, Easy-Modus; Terminal-Software auf dem
Gerät; Übersetzung der Terminalseiten (heute nur Deutsch); Zwischenstand speichern und an
einem anderen Gerät fortsetzen.

## 9. Festlegungen und offene Fragen

**Festlegungen (technisch, von Claude):**
1. Weg A; eigenes Skript `web/static/terminal-wizard.js`, ausgeliefert wie `terminal.js`.
2. Die POST-Routen bleiben und antworten zusätzlich JSON; das alte Formular mit Umleitung
   geht weiter (offene Seiten während eines Updates).
3. Meldetexte, Rüsttasten und Gründe einer Unteranlage über eine Leseroute je Anlage.
4. Die Art aus dem Meldetext gilt wie im Easy-Modus (ein Schritt weniger).
5. Leerlauf-Hinweis 20 s vor der Rückkehr; die eingestellte Rückkehrzeit bleibt.
6. Neue Regeln nur mit den Farbvariablen der Terminalseite, keine festen Farben.

**Fragen an den Anwender** (am 05.12.2026 beantwortet – die Antworten stehen in Abschnitt 11
und gehen den Vorschlägen hier vor):
1. **Was muss am 12.12. laufen?** Vorschlag: Störung, Ticket, Stillstand, Rüsten als
   Assistent (Paket 1); Vorgänge, Zeiterfassung, Wartungen, HMI, Schichtplan danach.
2. **Start:** Sollen die Kacheln weiter nach „Neu“ kommen, oder gleich auf der Startseite
   stehen (ein Tippen weniger, aber weniger Platz für die offenen Störungen)? Vorschlag:
   wie heute; nach „Fertig“ zurück zur Startseite.
3. **Material:** weiter der Sprung ins PDH (Vorschlag) oder später ein eigener kurzer
   Assistent „Entnahme für diese Anlage“?
4. **Wartungen:** nur Liste und „In PDH öffnen“ wie heute, oder auch Starten und Fertig
   melden am Terminal wie bei den Vorgängen? Vorschlag: ja, in Paket 2.
5. **Ein Tippen startet:** Rüsttaste und Stillstandsgrund starten heute sofort. So lassen
   (Vorschlag: ja, schnell an der Linie) oder einen Schritt „Prüfen“ davor?

## 10. Klarstellungen nach der Gegenprüfung (Festlegungen von Claude)

Ein Prüfer hat den Entwurf wie ein Bauender gelesen. Seine Fragen sind so beantwortet:

1. **Kartenwechsel:** Beim Absenden zählt die Person, die **jetzt** angemeldet ist (Token zum
   Zeitpunkt des Absendens), nicht die, die begonnen hat – so wie heute ein Formular mit der
   gerade gültigen Anmeldung abgeschickt wird. Der Schritt „Prüfen“ zeigt immer die aktuelle
   Person; fehlt ihr ein Recht, steht das dort. Damit darf niemand mehr als heute.
2. **Leseroute:** Meldetexte, Rüsttasten und Gründe kommen **beim Antippen einer Anlage** als
   kleines JSON (einmal je Anlage im Browser gemerkt), nicht vorab für den ganzen Baum. Der
   Anlagenbaum selbst kommt wie heute mit der Seite.
3. **Einmal-Kennung:** Die Tabelle `request_once` gibt es seit 0.82.97 (Material buchen). Die
   fünf Schreibwege bekommen die Kennung als Formularfeld; eine Migration ist dafür nicht
   nötig. Wie viel Umbau `reportCreate` braucht, klärt der Bauplan.
4. **Fehler am Schritt:** Jede POST-Route liefert bei `Accept: application/json` ein Feld
   `step` (Schlüssel des Schritts, z. B. `wo`, `text`, `art`) und den Text. Die Zuordnung
   Fehler → Schritt steht je Route im Code; ohne Schlüssel bleibt der Assistent am Schritt
   „Prüfen“ und zeigt den Text dort.
5. **Zeitplan:** Reihenfolge verbindlich: Muster → Störung → Ticket → Stillstand → Rüsten →
   Nachtragen. Wird es knapp, fallen zuerst Nachtragen, dann Rüsten, dann Stillstand in
   Paket 2 (dort bleibt die heutige Seite).
6. **Leerlauf:** Jede Berührung setzt den Rückkehr-Zähler und die Kartensitzung zurück. Ohne
   Antwort auf „Noch da?“ geht es zum Schoner, der Zwischenstand wird verworfen, die Karte
   abgemeldet (wie heute nach Ablauf).
7. **Neuladen:** Der Zwischenstand lebt nur im Arbeitsspeicher der Seite. Neuladen, Update
   oder Absturz verwerfen ihn (hingenommen). „Keine Verbindung“ lädt nicht neu, sondern
   bleibt am Schritt mit „Nochmal“.
8. **Bildschirmtastatur:** Ändert sich die sichtbare Höhe (`visualViewport`), rechnet das
   Skript neu: das Feld steht oben, der Fuß bleibt sichtbar, notfalls wird die Mitte kleiner.
   Ob das am echten Gerät reicht, prüft der Anwender.
9. **Alte Formulare:** bleiben als Rückweg bis zur nächsten Nebenversion, werden vom neuen
   Weg aus nicht mehr verlinkt; ihre Tests bleiben.
10. **Ohne Antwort auf die Fragen 2 und 5** gilt der Vorschlag: Kacheln wie heute, Rüsttaste
    und Stillstandsgrund starten mit einem Tippen.

## 11. Vom Anwender entschieden (05.12.2026)

Antwort „Passt, Plan und Bau“ – Plan und Bau ohne erneutes Vorlegen. Zu den fünf Fragen aus
Abschnitt 9:

1. **Am 12.12. muss Paket 1 laufen:** Störung, Ticket, Stillstand und Rüsten als Assistent.
   Wird es knapp, bleiben in dieser Reihenfolge erst **Nachtragen**, dann **Rüsten**, dann
   **Stillstand** auf der heutigen Seite (Bauordnung aus Abschnitt 10 Punkt 5: Muster →
   Störung → Ticket → Stillstand → Rüsten → Nachtragen).
2. **Start:** Die Kacheln kommen wie heute nach „Neu“; nach „Fertig“ geht es zurück zur
   **Startseite** (`/terminal/info`).
3. **Material:** später ein **eigener kurzer Assistent „Entnahme für diese Anlage“** – nicht
   in Paket 1. In Paket 1 bleibt der Sprung in die PDH-Seite „Material buchen“.
4. **Wartungen:** Starten und Fertig melden am Terminal – in **Paket 2**.
5. **Ein Tippen startet:** Rüsttaste und Stillstandsgrund starten weiter mit einem Tippen,
   ohne Schritt „Prüfen“ davor.