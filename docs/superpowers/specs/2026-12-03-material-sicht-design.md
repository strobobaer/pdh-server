# Lager-Schnittstelle schützen, Materialauswahl am Vorgang (0.82.104) – Entwurf, 03.12.2026

Anlass: AGENTS.md Punkt 44 und 47 („Lesewege `/api/v1/inventory` und `/api/v1/storage` ohne Recht und
Abteilung“). Weg A vom Anwender gewählt (03.12.2026: „A“).

## 1. Worum es geht

Heute liest jeder angemeldete Benutzer über die Schnittstelle alle Ersatzteile mit Preisen, Beständen und
Bewegungen und alle Lagerorte – auch ein Betrachter und aus jeder Abteilung. Die Lagerseiten sind seit
0.82.100 geschützt, die Schnittstelle nicht.

Dieselben Listen nutzt die Materialauswahl in Störung, Ticket, Aufgabe, im Fertigstellen-Assistenten und beim
Fertigmelden am Leitstand mit Karte. Manager, Techniker und Werker haben oft gar kein Lager-Recht und buchen
trotzdem Material am Vorgang. Das muss weiter gehen.

**Ziel:** Lagerdaten sieht nur, wer sie sehen darf. Wer einen Vorgang bearbeitet, kann dort weiter Material
nehmen, sieht aber nur, was er dafür braucht.

**Nicht-Ziele:** neue Rechte; Änderungen an „Material buchen“, Umbuchen, Inventur; die übrigen Module der
Schnittstelle; Material aus dem Lager einer fremden Abteilung auf Ausnahme.

**Wäre ein Fehlschlag:** Ein Techniker ohne Lager-Recht kann einen Vorgang mit Material nicht mehr
abschließen, oder ein Betrachter liest weiter Preise.

## 2. Geprüfte Wege

- **A (gewählt):** eigene, schmale Materialauswahl am Vorgang; alle anderen Lesewege mit Lager-Recht.
- B: „Lager ansehen“ an alle, die Vorgänge bearbeiten – sie sähen Lagerseiten samt Preisen.
- C: nur Preise und Bewegungen schützen – Teile und Lagerorte fremder Abteilungen blieben lesbar.

## 3. Materialauswahl am Vorgang

**Wer:** Auswahl, Reservieren und Entfernen einer Reservierung folgen einer gemeinsamen Regel (heute sind es
vier verschiedene, wer den Assistenten öffnen darf, scheitert teils beim Reservieren). Erlaubt ist, wer
- das Bearbeiten-Recht der Art in der Abteilung des Vorgangs hat, oder
- beteiligt ist (zugewiesen, verantwortlich, Gruppe, Melder), oder
- den Vorgang im Assistenten fertig melden darf (auch herrenlose Vorgänge), oder
- am Leitstand oder Anlagenterminal genau diesen Vorgang fertig meldet (mit Karte oder mit gewählter Person –
  es zählt immer die Person, nicht das Gerät).

Betrachter dürfen es nie, auch nicht als Melder (*Frage 1*). Für Störung, Ticket, Aufgabe und Wartungsauftrag,
nur an Vorgängen, die man sehen darf.

**Nur an offenen Vorgängen** (*Frage 2*): An einem erledigten Vorgang bliebe eine Reservierung für immer
liegen, weil nur der Abschluss sie verbraucht. Meldung: „Der Vorgang ist schon erledigt. Zum Nachtragen von
Material bitte wieder öffnen.“ Entfernen bleibt an erledigten Vorgängen erlaubt, an archivierten nicht.

**Entfernen prüft den Vorgang:** Heute löscht der Weg eine Reservierung nur nach ihrer Kennung. Wer irgendeinen
Vorgang bearbeiten darf, kann so die Reservierung eines fremden Vorgangs zurückbuchen. Künftig muss sie zu dem
Vorgang in der Adresse gehören, sonst „nicht gefunden“.

**Was man sieht:** Teilenummer, Name, Einheit und je Lagerort den Pfad und die freie Menge. Keine Preise, kein
Lieferant, kein Mindestbestand, keine Bewegungen, keine Beschreibung.

**Welche Teile und Orte:** nur Orte, an denen das Teil gerade mit Menge über 0 liegt, und davon
1. Orte ohne Abteilung – immer, egal zu welcher Anlage das Teil gehört (sonst verschwänden mit dem Update Teile
   aus der Auswahl, obwohl kein Lagerort eine Abteilung hat),
2. Orte der Abteilung des Vorgangs (Abteilung seiner Anlage),
3. Orte der Abteilung der Person laut Benutzerstamm – sonst käme der Techniker der Instandhaltung an einer
   Anlage der Produktion nicht an das Lager der Instandhaltung,
4. Orte, an denen die Person ohnehin buchen darf.

Bei 2. und 3. zählen die Abteilung selbst, ihre Unterabteilungen und **alle übergeordneten** (*Frage 3*), keine
Nachbarabteilungen: „Elektro“ unter „Instandhaltung“ kommt an das Lager der Instandhaltung, nicht an das der
Schlosserei. Das gilt nur für diese Auswahl; alle übrigen Lagerrechte bleiben bei der heutigen Regel. Pfade
nennen nie den Namen eines Lagerorts, den die Person nach dieser Regel nicht sehen darf. Hat der Vorgang keine
Anlage oder die Anlage keine Abteilung, entfällt 2.; hat die Person keine Abteilung, entfällt 3.

Solange auf einem Server kein Lagerort eine Abteilung hat, ändert sich an der Auswahl nichts, außer dass Teile
ohne Bestand nicht mehr erscheinen (sie ließen sich auch bisher nicht reservieren).

**Bedienung:** Suche ab zwei Zeichen (Nummer, Name, EAN, Herstellernummer) oder Scan des Etiketts; höchstens
20 Treffer. Nach der Wahl des Teils zeigt die Auswahl „Lagerort“ nur die Orte, an denen es liegt, mit Menge;
ist es nur einer, ist er vorgewählt. Vier Fassungen desselben Skripts (Störung, Ticket, Aufgabe, Assistent)
werden ein gemeinsames. Das gilt in beiden Rahmen; am klassischen Rahmen ändert sich nur dieses Fenster.
Findet die Suche nichts: „Kein Teil mit Bestand gefunden, das du hier nehmen darfst.“

**Beim Reservieren prüft der Server dieselbe Regel.** Heute kann man am Vorgang Material aus jedem Lagerort
jeder Abteilung nehmen. Meldung: „Aus diesem Lagerort darfst du für diesen
Vorgang kein Material nehmen.“ Schon vorhandene Reservierungen bleiben gültig und lassen sich wie bisher
entfernen und beim Abschluss verbrauchen. Die Liste der vorgemerkten Teile am Vorgang sieht weiter jeder, der
den Vorgang sieht.

## 4. Lesewege der Schnittstelle

Für `/api/v1/inventory…` und `/api/v1/storage…` (lesen):
- **Recht:** eines der Lager-Rechte, die auch die Seite Ersatzteile öffnen. Ohne → 403.
- **Abteilung:** wie auf den Seiten. Listen enthalten nur sichtbare Teile bzw. Orte (Baum ohne fremde Äste,
  Kennzahlen nur über Sichtbares). Ein fremdes oder unbekanntes Teil bzw. ein fremder Ort → 404, gleich
  lautend.
- **Bestände und Bewegungen eines sichtbaren Teils:** Alle Zeilen bleiben sichtbar (wie auf der Teileseite),
  ein Ort einer fremden Abteilung heißt „Lagerort einer anderen Abteilung“ ohne Kennung.
- **Vorgänge im Text einer Bewegung:** Der Text „Referenz“ enthält oft den Titel des Vorgangs. Darf man den
  Vorgang nicht sehen, steht dort nur die Art („Störung“). Das gilt für die Schnittstelle **und** für
  Lagerbewegungen (samt Suche und Export), Teileseite (Bewegungen, Reservierungen, Verwendung) und Kurzansicht
  – dort ist der Titel heute ohne Prüfung zu sehen.
- **Baum der Lagerorte:** Hängt ein sichtbarer Ort unter einem fremden, verweist er auf den nächsten sichtbaren
  darüber oder auf keinen; die Kennung des fremden erscheint nicht.
- **Feldsätze und Felddefinitionen:** nur das Recht, keine Abteilung.
- Inventur-Wege bleiben, wie sie seit 0.82.103 sind.
- Das Fertigmelden am Leitstand und am Anlagenterminal (mit Karte oder gewählter Person) darf die beiden ganzen
  Listen nicht mehr lesen, nur noch die Auswahl dieses Vorgangs.
- **Anlage eines Teils über die Schnittstelle** (`POST /api/v1/inventory` und `/api/v1/inventory/{id}`): dieselben
  Prüfungen wie in der Oberfläche – Recht an der neuen Anlage, Leeren nur mit Recht überall. Heute lässt sich
  ein Teil darüber in eine fremde Abteilung schieben oder für alle sichtbar machen; fehlt das Feld, bleibt die
  Anlage künftig, wie sie ist (in AGENTS.md Punkt 44 für dieses Paket vorgesehen).
- Fehler beim Laden von Rechten oder Abteilungen heißen „nicht sichtbar“, nie „alles“.
- Die Form der Antworten (Feldnamen) bleibt gleich; Fremdprogramme mit Lager-Recht arbeiten weiter, ohne
  Lager-Recht bekommen sie 403. Das steht im Änderungsprotokoll.

Keine Migration, kein neues Recht.

## 5. Kleine Befunde aus 0.82.103, im selben Paket

1. Menüband im Bereich Material bei 1366 px: Bänder und Suchfeld passen nebeneinander, kein Band abgeschnitten
   oder verdeckt; passt es nicht, schieben sich die Bänder statt unter das Suchfeld zu laufen (gilt für alle
   Bereiche, 1024 bis 1366 px, 100 bis 130 % Größe).
2. Lehnt PDH das Löschen oder Deaktivieren eines Lagerorts ab, steht der Text in der Statusleiste, nicht HTML.
3. Bewegungen aus Reservierungen und aus dem Abschluss nennen beim Bezug Art und Titel des Vorgangs bzw. den
   Namen der Anlage statt der rohen Kennung, auch bei alten Buchungen (bei der Anzeige aufgelöst, keine
   Änderung alter Daten) und nur, wenn man den Bezug sehen darf (Abschnitt 4).
4. Meldungen aus dem Buchungskern beginnen auf den Lagerseiten groß.
5. Die Statusleiste zeigt bei einer Ablehnung den Grund, nicht „HTTP 409“ mit 100-%-Balken.

## 6. Version

**0.82.104.** Handbuch (Material am Vorgang, Schnittstelle), Änderungsprotokoll (`### Sicherheit`,
`### Geändert`, `### Behoben`), AGENTS.md Punkte 44 und 47.

## 7. Geprüft werden muss

- Rolle ohne Lager-Recht: Material an Störung, Ticket, Aufgabe, Wartung, im Assistenten, am Leitstand (Karte und
  gewählte Person) und am Anlagenterminal reservieren und abschließen; ebenso an einem herrenlosen Vorgang ohne
  Bearbeiten-Recht und mit Recht nur in einer anderen Abteilung.
- Abteilungsbaum: eigene, unter- und übergeordnete Abteilung ja, Nachbarabteilung nein.
- Reservierung eines fremden Vorgangs lässt sich nicht entfernen.
- Betrachter: alle Lesewege 403. Rolle mit Lager-Recht nur in einer Abteilung: nur deren Teile und Orte.
- Reservieren mit fremdem Lagerort über die Schnittstelle abgelehnt.
- Klassisches Inventur-Fenster und Ersatzteilliste arbeiten weiter.

## 8. Dem Bauenden überlassen

Adresse und Form der neuen Auswahl, Aufteilung der Dateien, wie die Sichtregel in die Module kommt (wie bei
`InventoryBookAllowed`: Prüffunktionen aus dem Web, ohne Verdrahtung wird abgelehnt).

## 9. Fragen an den Anwender

1. **Betrachter:** Heute darf ein Betrachter Material reservieren, wenn er den Vorgang gemeldet hat.
   *Empfehlung:* künftig nie.
2. **Erledigte Vorgänge:** Soll man an einem erledigten, noch nicht archivierten Vorgang Material nachtragen
   können, ohne ihn wieder zu öffnen? *Empfehlung:* nein, erst wieder öffnen. Andernfalls müsste PDH das Material
   dort sofort als verbraucht buchen.
3. **Übergeordnete Abteilung:** Darf man am Vorgang auch aus dem Lager der übergeordneten Abteilung nehmen?
   *Empfehlung:* ja, sonst kommt „Elektro“ nicht an das Lager der „Instandhaltung“.

## 10. Festlegungen aus der Entwurfsprüfung (03.12.2026)

Vom Verfasser entschieden: eine gemeinsame Regel für Auswahl, Reservieren und Entfernen; Ort ohne Abteilung in der
Auswahl immer offen; Leitstand und Terminal mit und ohne Karte gleich; Entfernen nur am eigenen Vorgang; Anlage
eines Teils über die Schnittstelle geprüft; Vorgangstitel in Bewegungen überall nur mit Sicht auf den Vorgang.
