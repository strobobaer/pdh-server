# Änderungsprotokoll

Alle nennenswerten Änderungen am PDH-Server. Die Versionsnummer steht in der
Datei `VERSION` und folgt [Semantic Versioning](https://semver.org/lang/de/)
(Haupt.Neben.Fehlerkorrektur; vor 1.0 steigt die Nebenversion mit jedem
Funktionspaket). Versionen bis 0.9.0 stammen aus den Commit-Nachrichten, 0.10.0
bis 0.14.0 wurden nachträglich aus der Git-Historie zusammengefasst.

Aufbau je Version: `## [x.y.z] – JJJJ-MM-TT`, darunter `### Neu`, `### Geändert`,
`### Behoben`, `### Sicherheit` mit Stichpunkten. Das Handbuch zeigt diese Datei
im Kapitel „Versionen & Updates“ an.

## [0.82.555] – 2027-01-02

### Neu

- Impressum & Lizenzen: Die neue Seite zeigt jederzeit den Anbieter aus den Firmenstammdaten, was die Lizenz des PDH im Betrieb erlaubt und alle mitgelieferten Bausteine mit ihrem Lizenztext. Du öffnest sie über das Benutzermenü oder im Menüband unter „Hilfe“.
- Impressum & Lizenzen: Bei Diensten und Programmen mit eigenen Bedingungen steht, was im Betrieb frei nutzbar ist, was nur bis zu einer Grenze kostenlos ist und wo ein bezahlter Tarif nötig ist, jeweils mit Link zum Hersteller und Datum.
- Anmeldung: Der Link „Impressum“ zeigt auch ohne Anmeldung Lizenz und Quellcode des PDH, aber keine Version und keine Bausteine.
- Firmenstammdaten: Ein Schalter zeigt auf Wunsch auch die Firmendaten ohne Anmeldung. Ab Werk ist er aus, denn damit werden auch Geschäftsführung, Vorsitz des Aufsichtsrats und USt-IdNr. für jeden sichtbar, der die Anmeldeseite erreicht.
- Firmenstammdaten: Wer das PDH selbst geändert hat, trägt dort die Adresse seines Quellcodes ein; das Impressum verweist dann dorthin.

### Behoben

- Lizenzen: Die Liste der mitgelieferten Bausteine ist wieder vollständig und enthält jetzt auch die Teile, die in anderen Bausteinen stecken, und die Farbvorlagen der Theme-Galerie.
- Theme-Galerie: Die Links zu den Quellen von „Nordic“ und „Caule“ funktionieren wieder.

## [0.82.554] – 2027-01-02

### Neu

- Designer: Unter „Mail: Absender und Fußzeile“ gestaltest du eine eigene Signatur für die Mails des PDH: Ansprechpartner, Firma, Anschrift, Kontakt, Pflichtangaben, Logo, eigener Text und Trennlinie in beliebiger Reihenfolge, mit Vorschau. Ohne eigene Signatur bleibt die bisherige Fußzeile unverändert.
- Vorlagen & Signaturen: Im Editor setzt „Aus dem Designer übernehmen“ die freigegebene Signatur mit Platzhaltern ein. Bestehende Signaturen ändern sich nicht von selbst; gespeichert und nach Microsoft 365 übertragen wird weiter nur von Hand.
- Vorlagen & Signaturen: In den Einstellungen hakst du an, dass die Signaturen in Microsoft 365 gepflegt werden (ab Werk aus). Dann übernimmst du sie ins PDH: aus den Regeln in Exchange mit einem Skript, das nur liest, oder als HTML aus Outlook, CodeTwo und anderen Werkzeugen. Du siehst vorher eine Vorschau und wählst jede Signatur einzeln aus.
- Vorlagen & Signaturen: Übernommene Signaturen sind inaktiv, nur lesbar und tragen das Datum ihres Standes. Solange der Haken gesetzt ist, überträgt das PDH keine Signaturen nach Microsoft 365; die Personenwerte kannst du weiter übertragen.
- Startseite: Das Widget „E-Mail-Signaturen“ zeigt, welche Signatur gerade gilt und ob ein Entwurf in Arbeit ist.

## [0.82.553] – 2027-01-02

### Neu

- Statistik: Das Dashboard „Störungen & Stillstand“ zeigt offene Störungen, die mittlere Bearbeitungszeit und den Stillstand je Anlage und Grund.
- Statistik: Das Dashboard „Wartung & Termine“ zeigt die Termintreue der Wartung sowie überfällige und kommende Termine, auch von Prüfpflichten und Wechselfristen. Kalibrierungen zeigt es mit dem Recht „Messmittel: ansehen“.
- Statistik: Das Dashboard „Material & Lager“ zeigt Teile unter Mindestbestand, Lagerbewegungen, offene Bestellungen und überfällige Lieferungen, ohne Preise und Lieferanten. Dafür brauchst du zusätzlich das Recht „Lager ansehen“, für Bestellungen auch „Beschaffung ansehen“.
- Startseite und Leitstand: Die drei Dashboards und ihre wichtigsten Auswertungen stehen im Widget-Katalog unter „Vorlagen“ bereit.

### Geändert

- Statistik: „Überfällig“ zählt in den Dashboards „Vorgänge“ und „Betrieb gesamt“ jetzt wie im PDH. Wartende Vorgänge zählen nicht mehr, unterbrochene Wartungen schon.

### Sicherheit

- Statistik: Bestände, Lagerbewegungen, Bestellungen und Kalibrierungen zeigt Grafana nur, wer sie auch im PDH sehen darf, und nur für die Abteilungen, für die das Recht gilt. Das gilt auch für selbst geschriebene Abfragen und Momentaufnahmen; an Wandbildschirmen gibt es diese Zahlen nicht.
- Statistik: Freie Abfragen über die Datenquelle „PDH“ liefern Zahlen zu Lager, Bestellungen und Messmitteln nur noch, wenn du das passende Recht überall hast. Eigene Dashboards laufen dann unverändert weiter.
- Statistik: Kaufpreise und Schärfkosten der Werkzeuge, Stundensätze und geplante Arbeitskosten liefert „PDH“ nur noch mit dem Kostenrecht der Werkzeuge. Es muss überall gelten, und du brauchst dazu das Recht, Werkzeuge zu schärfen oder zu bearbeiten.
- Statistik: Öffentliche Dashboards, Alarme und Bilder aus Grafana zeigen keine Zahlen zu Lager, Bestellungen, Messmitteln und Werkzeugkosten aus „PDH“ mehr. Alarmregeln darauf melden einen Fehler.
- Statistik: Momentaufnahmen, bei denen nicht feststeht, woher die Werte stammen, sieht nur noch, wer auch Lager, Bestellungen, Messmittel und Werkzeugkosten sehen darf. Das gilt auch für vorhandene Aufnahmen.

## [0.82.552] – 2027-01-02

### Neu

- App und Web-App: weicher Übergang beim Öffnen. Die Anmeldeseite der Web-App geht in ein Bild über, daraus blendet der Startbildschirm auf. Unter Server-Einstellungen → Erscheinungsbild → „Startbild der App“ stellst du Bild, Eindimmen, Halten, Ausdimmen und Transparenz ein. Ohne eigenes Bild gilt das Hintergrundbild. Die App braucht dafür Version 1.9.2; lade für die Web-App die neue ZIP-Datei hoch.

## [0.82.551] – 2027-01-02

### Geändert

- QR-Code an der Anlage: Wer zur Instandhaltung gehört, angemeldet ist und mit Handy oder Tablet scannt, kommt jetzt direkt zur Anlage in der Web-App, mit ihren offenen Vorgängen zum Bearbeiten. Die gedruckten QR-Codes bleiben gültig. Nötig ist die Web-App ab 1.9.1 unter Verwaltung → App-Geräte. Für alle anderen bleibt es wie bisher: ohne Anmeldung die Meldeseite, sonst die Infoseite.
- Web-App: An der Anlage öffnet „Alles im PDH“ die bisherige Infoseite, z. B. zum Rüsten oder für ein Ticket.

## [0.82.550] – 2027-01-02

### Behoben

- Update auf einem einzelnen Server: Scheitert ein Update, kommen bisheriges Programm und bisherige Datenbank nur noch zusammen zurück. Geht das nicht, bleibt die neue Version mit ihrer Datenbank, und die Meldung nennt den Grund und den nächsten Schritt.
- Fällt beim Zurücksetzen der Strom aus, startet das PDH erst wieder, wenn Programm und Datenbank zusammenpassen. Schon während die Sicherung eingespielt wird, lässt es sich nicht starten, damit keine Buchung verloren geht; das kann bei einer großen Datenbank dauern. Der Update-Agent bringt das von selbst zu Ende; was du sonst tun kannst, steht im Handbuch unter „Versionen & Updates“.
- Bleibt nach einem gescheiterten Update die neue Version, gilt das endgültig: Auch nach einem Stromausfall spielt der Server die Sicherung nicht mehr über das, was inzwischen gebucht wurde.
- Wiederherstellung und Beitritt zum Ausfallschutz: Bricht das Skript mitten im Ersetzen der Datenbank ab, bleibt das PDH gesperrt, bis das Skript noch einmal durchgelaufen ist.

## [0.82.549] – 2027-01-02

### Neu

- Web-App: Unter ihrer Adresse läuft jetzt die PDH-App selbst, mit demselben Aussehen und denselben Funktionen wie auf Handy und Tablet. Die Datei (ZIP) legst du unter Verwaltung → App-Geräte → „Web-App auf diesem Server“ ab. Ohne Datei bleibt dort der Startbildschirm des PDH. Angemeldet wird wie am PDH mit Benutzer und Passwort.
- Web-App: Die Anmeldeseite merkt sich auf diesem Gerät die letzten zehn Benutzer. Namen antippen, Passwort eingeben, fertig. „×“ nimmt jemanden aus der Liste. Gespeichert werden nur Name und Anmeldename im Browser des Geräts, nie ein Passwort.
- Web-App: Im Benutzermenü meldet „Benutzer wechseln“ ab und öffnet gleich die Auswahl. Push-Nachrichten der bisherigen Person kommen auf diesem Gerät dann nicht mehr an.

### Geändert

- Adresse der Web-App: Dort sieht die App jetzt auch an Tablet und PC aus wie am Handy, mit der Leiste unten und den Aktionen als Fußleiste. Ohne Anmeldung öffnet sich die Anmeldeseite statt des Leitstands.

### Sicherheit

- Web-App: Ihre Schnittstelle nimmt nur Anfragen der eigenen Seite an. Was ohne Verbindung entsteht, liegt je Person verschlüsselt im Browser; den Schlüssel gibt das PDH nur der angemeldeten Person.
- Neues Recht „App: zum PDH-Server wechseln“ (`app.desktop`). Unter der Adresse der Web-App öffnet nur damit das volle PDH: am PC direkt, an Handy und Tablet über „Zum PDH-Server“ im Benutzermenü. Ohne das Recht bleibt man dort in der App. Beim Update bekommt es nur die Rolle Administrator. Die normale Adresse des PDH bleibt für alle wie bisher.

## [0.82.548] – 2027-01-02

### Neu

- Server-Einstellungen: Im Reiter „Server“ trägst du unter „Adresse der Web-App“ eine zweite Adresse für dasselbe PDH ein, z. B. `https://app.firma.de`. Wer sie öffnet, landet direkt im Startbildschirm (Cockpit). Ohne Eintrag ändert sich nichts.
- Cloudflare-Tunnel: Ist die Adresse der Web-App eingetragen, steht sie in der Liste der Ziele. Der Knopf „Einrichten“ legt Ziel und DNS-Eintrag an.
- Passkeys: Liegt die Adresse der Web-App unter der öffentlichen Adresse (`app.firma.de` unter `firma.de`), gelten die vorhandenen Passkeys auch dort.

## [0.82.547] – 2027-01-02

### Geändert

- PDH im Browser: Am Handy stehen die Aktionsknöpfe einer Seite, zum Beispiel „Buchen“, „Abschließen“ oder „Neu“, in einer festen Leiste am unteren Rand. Je nach Seite und Berechtigung hat sie ein bis vier Felder. „Neu“ ist immer das rechte Viertel. An Tablet und PC bleiben die Knöpfe, wo sie sind.

## [0.82.546] – 2027-01-02

### Neu

- PDH-App: Neue Kachel „Offene Zuweisungen“ auf dem Startbildschirm. Broker und Administratoren sehen dort die Vorgänge ohne Zuständige und weisen sie in der App einer Person oder Gruppe zu, nach denselben Regeln wie auf der Seite „Zuweisung“.
- PDH-App: Eine neu eingetroffene Störung erscheint beim geöffneten Startbildschirm groß in der Mitte. Solange eine Störung offen ist, ist ihre Kachel rot.
- PDH im Browser: An Handy und Tablet zeigt die Startseite jetzt denselben Startbildschirm wie die App, mit denselben Kacheln und der neuen Störung in der Mitte. Die eigenen Widgets öffnet „Alle Widgets zeigen“. Am PC bleibt die Startseite wie bisher, das Cockpit steht dort unter `/cockpit`.
- Erscheinungsbild: Das eingestellte Hintergrundbild liegt auch hinter dem Startbildschirm, in der App und im Browser. Ist ein Firmenlogo hinterlegt, ist es das Symbol, wenn jemand das PDH am Handy zum Home-Bildschirm hinzufügt.

## [0.82.545] – 2027-01-02

### Neu

- PDH-App: Die App (ab Version 1.8) beginnt mit einem Startbildschirm. Jede Kachel ist ein Knopf und zeigt die wichtigste Zahl, zum Beispiel offene Störungen, fällige Wartungen oder knappes Material.
- PDH-App: Im Benutzermenü gestaltest du unter „Startbildschirm der App“, welche Kacheln die App zeigt und in welcher Reihenfolge. Mit dem Recht „Standards für alle festlegen“ setzt du die Vorgabe für alle.
- PDH-App: Werkzeuge lassen sich ansehen. Werkzeug, Betriebsmittel und Material legst du in der App grob an, auf Wunsch mit Foto. Es gelten dieselben Rechte wie am PC; der Lagerort wird aus dem Baum gewählt.
- Lager: Am Lagerort trägst du unter „Bearbeiten“ eine verantwortliche Person ein. Sie bekommt eine Nachricht, wenn jemand in der App Material oder ein Werkzeug neu anlegt, und vervollständigt es. Der Eintrag gilt auch für die Unterorte; ohne Person bekommen die Bereichsadministratoren die Nachricht.

## [0.82.544] – 2027-01-01

### Neu

- PDH-App: Ist das Einrichten per QR-Code eingeschaltet, richtest du dein Telefon selbst ein. Öffne am PC im Benutzermenü „App installieren“, zeige den QR-Code an und scanne ihn in der App (ab App-Version 1.7). Sie ist dann für dein Konto eingerichtet, ohne Adresse, Anfrage und Freigabe.
- App-Geräte: In den Einstellungen für die App schaltest du das Einrichten per QR-Code ein (ab Werk aus). Ohne diesen Schalter braucht wie bisher jedes Telefon eine Freigabe.

### Geändert

- „App installieren“ steht bei eingeschaltetem Einrichten per QR-Code auch dann im Benutzermenü, wenn noch keine App zum Herunterladen hinterlegt ist.

### Sicherheit

- Das Einrichten per QR-Code ist nach dem Update ausgeschaltet. Eingeschaltet gilt es für alle mit dem Recht „App: nutzen“, und das Telefon bekommt nur die Rechte dieser Person. Der Code gilt zehn Minuten und für ein Telefon. Die Person bekommt eine Nachricht, und das Telefon steht unter „App-Geräte“, wo es sich sperren lässt.

## [0.82.543] – 2027-01-01

### Neu

- Wartungsprotokoll: Im Designer gibt es den Haken „Abschnitte drucken“ (ab Werk aus). Dann steht im PDF, wer wann an welcher Station gearbeitet hat, samt Notiz; im Entwurf dazu die gebuchte Zeit, die du sehen darfst.
- Leitstand: Auch ohne Anmeldung steht an der Anlage der Hinweis „Labor n.i.O.“, ohne Werte, Auftrag und Personen.
- Abteilungen: Unter „Schichten der Abteilung“ wählst du das Schichtmodell, nach dem sich Prüfpläne im Labor richten.
- Bildschirmschoner: Mit „Vorher Rücksprung nach“ springt das PDH bei Ruhe zuerst zum Dashboard oder Leitstand, danach kommt der Schoner zur gewohnten Zeit. Ab Werk ist das aus; mit ungespeicherten Eingaben bleibt die Seite offen. Zum Leitstand springt es nur im neuen Rahmen.
- Startseite: Das Widget „Meine verknüpften Handys“ zeigt, mit welchen Handys du dich am PC per QR-Code anmelden kannst. Ohne Handy führt es zum Einrichten.
- PDH-App: Die Schnittstelle sagt bei jedem Vorgang, ob er überfällig ist, auch bei unterbrochenen Wartungen.

### Geändert

- Labor: „Zu jedem Schichtbeginn“ richtet sich nach den Schichten der Abteilung, zu der die Anlage gehört. Ohne Angabe zählen wie bisher alle aktiven Schichtmodelle.
- Wartung: Ein unterbrochener Auftrag, dessen Termin vorbei ist, zählt als überfällig wie jeder andere. Mit Wiedervorlage erst, wenn auch deren Tag vorbei ist.
- KI-Zugang: Beginnt eine Arbeitszeit im Vormonat, schlägt die KI sie auch beim Abschließen nicht mehr vor. Den Vorgang schließt du dann im PDH ab.

### Sicherheit

- Terminal: Mit „Freier Terminal-Benutzer“ lassen sich bei einem Rundgang, der zu einer fremden Abteilung gehört, die Punkte der Stationen in der Anlage des Terminals eintragen. Alle anderen Stationen, Status, Termin, Personen, Zeiten und der Abschluss bleiben verborgen und gesperrt.

## [0.82.542] – 2027-01-01

### Neu

- Anmeldung per QR-Code: Statt des 2FA-Codes zeigt der PC nach dem Kennwort einen QR-Code und eine Zahl. Du scannst ihn mit deinem verknüpften Handy, tippst die Zahl ein und bestätigst mit Gesicht, Finger oder PIN.
- Zwei-Faktor-Anmeldung: Im installierten PDH am Handy gibt es „Dieses Handy verknüpfen“. Danach steht im Benutzermenü „Am PC anmelden“.
- QR-Code, Passkey und Code aus der App stehen auf der Anmeldeseite nebeneinander. Klappt ein Weg nicht, nennt die Seite den Grund und die anderen Wege.

### Sicherheit

- Die Anmeldung per QR-Code ist ab Werk aus. Einschalten darf sie nur, wer das Recht „Security“ hat und selbst mit Zwei-Faktor angemeldet ist.
- Ein QR-Code gilt zwei Minuten, nur einmal und nur für den Browser, der ihn zeigt. Das Handy zeigt vorher Browser, Adresse und Zeit und warnt, wenn der PC in einem anderen Netz ist.
- In der PDH-App verlangt das Einschalten der QR-Anmeldung einen Code aus deiner Authenticator-App. Ein Gerät, das jemand anderes für dich freigegeben hat, kann deine Anmeldung deshalb nicht bestätigen.
- Entfernst du ein Handy, gelten offene QR-Codes und alte Bestätigungen nicht mehr. Lehnst du zu spät ab, sagt dir das Handy, dass der PC schon angemeldet ist.
- Wird ein Handy verknüpft oder entfernt, bekommst du eine Nachricht. Ersatzcode und Zurücksetzen entfernen auch verknüpfte Handys.

## [0.82.541] – 2027-01-01

### Behoben

- Anmeldeseite: Bei einem dunklen Farbschema standen Benutzername, Passwort und 2FA-Code weiß auf weiß und waren nicht zu lesen.

### Geändert

- Die Anmeldeseite richtet sich nun wie die übrigen Seiten nach Hell oder Dunkel (Wahl im Browser, sonst wie das Gerät).

## [0.82.540] – 2027-01-01

### Neu

- Kennwort-Tresor: Auf der Seite einer Person gibt es „Zum Besitzer machen“. Damit bekommt der Tresor auch dann einen neuen Besitzer, wenn der letzte ausgeschieden ist.

### Behoben

- Wird ein Vorgang umgewandelt, den jemand per E-Mail oder Messenger gemeldet hat, führen die Verweise im Posteingang jetzt zum neuen Vorgang, und Antworten per E-Mail kommen dort an.

### Sicherheit

- „Zum Besitzer machen“ dürfen nur Bereichsadministratoren des Kennwort-Tresors ohne Abteilungsgrenze, mit ihrem Kennwort und nie bei sich selbst. Alle Verwalter des Tresors bekommen eine Nachricht, auch bei ungewissem Ausgang. Fehlt der Person danach der zweite Faktor, nimmt das PDH die Rolle wieder zurück oder sperrt das Konto.

## [0.82.539] – 2027-01-01

### Neu
- Wartung: Wartungen und Rundgänge mit Checkliste lassen sich jederzeit unterbrechen. Das PDH bucht die Zeit bis dahin, und der Auftrag bleibt für die nächste Person offen.
- Wartung: Beim Unterbrechen kannst du eine Notiz für den Nächsten schreiben. Weitermachen geht an jedem Gerät, genau am nächsten offenen Punkt.
- Wartung: Im Auftrag zeigt die Karte „Abschnitte“, wer wann an welcher Station gearbeitet hat, mit Notiz und gebuchter Zeit.
- Wartung: Wer das Unterbrechen vergisst oder ohne Zeit abschließt, verliert keine Zeit: Sie steht unbestätigt in den Zeitbuchungen. War ein Teil schon gebucht, kommt jede freie Lücke als eigener Vorschlag.
- Wartung: Läuft beim Unterbrechen deine Zeit an einem anderen Vorgang, wird sie beendet und voll gebucht.
- Dashboard: Das Widget „Unterbrochene Wartungen“ zeigt Rundgänge und Wartungen, die jemand unterbrochen hat.
- Terminal: Das Terminal zeigt auch Rundgänge, die nur mit einer Station durch seine Anlage führen („Station 3 von 5 hier“), und öffnet die Checkliste gleich an dieser Station. Gezeigt werden sie nur, wenn die Karte oder das Terminal Wartungen der Abteilung sehen darf.
- PDH-App: Der Server liefert der App jetzt Stationen, Übergabe-Notiz und „Unterbrechen“ für Rundgänge. Sichtbar wird das mit der nächsten App-Version.

### Geändert
- Wartung: In Listen, Board, Baum und am Leitstand steht bei einem unterbrochenen Auftrag „unterbrochen“ mit der Station. Der Leitstand zeigt dabei keinen Namen und keine Notiz.
- Wartung: Arbeiten mehrere an einem Auftrag, zeigt der Assistent, wer gerade wo ist, und fragt nach, bevor jemand für alle abschließt.
- Terminal: Wartungen mit Checkliste haben „Unterbrechen“ statt „Warten“ und „Checkliste“ statt „Fertig melden“.
- Terminal: Läuft die Anmeldung mit Karte ab, während du eine Checkliste ausfüllst, bleiben die Eingaben stehen, bis du die Karte erneut vorhältst.
- Terminal: Hält jemand anderes seine Karte vor, bietet das Terminal zuerst an, den laufenden Rundgang zu unterbrechen.

### Sicherheit
- Wartung: Einen Auftrag weiterführen darf jetzt jede Person, die in seiner Abteilung „Wartung abschließen“ hat, auch ohne Zuweisung. Am Terminal genügt dieses Recht auch zum Starten und Ergänzen.
- Terminal: Eine abgelaufene Fertigmeldung wird immer abgewiesen und läuft nie mit den Rechten des Terminals weiter.

## [0.82.538] – 2027-01-01

### Neu
- Labor: Die Produktion kann eine Prüfung beantragen. Das Labor nimmt den Antrag an und fordert die Probe an oder lehnt ihn mit einem Grund ab; die Beteiligten bekommen eine Nachricht.
- Labor: Am Prüfplan steht, welche Gruppe oder Abteilung die Probe bringt. Ist die Probe da, meldet „Probe geliefert“ das dem Labor.
- Labor: Prüfaufträge entstehen auf Wunsch von selbst – täglich, zu jedem Schichtbeginn, wöchentlich, monatlich oder alle N Tage sowie nach dem Rüsten, nach einer Wartung, nach einer Störung und nach dem Anlauf aus einem Stillstand.
- Labor: Messwerte lassen sich auf Knopfdruck aus einer Verbindung übernehmen, zum Beispiel von einer Waage. Denselben Wert übernimmt das PDH nur nach Rückfrage ein zweites Mal.
- Labor: Ist eine Prüfung n.i.O., zeigt das PDH einen Warnhinweis an der Anlage, legt die Nachprüfung an, benachrichtigt die Zuständigen und schlägt ein Ticket vor. Jede Folge lässt sich am Prüfplan abschalten.
- Anlagen: neuer Reiter „Laborprüfungen“ mit allen Prüfungen der Anlage und ihrer Unteranlagen; in der Historie der Anlage stehen sie ebenfalls.
- Leitstand, Schnellübersicht und „Übersicht Anlagen“ zeigen n.i.O.-Ergebnisse aus dem Labor, die noch nicht nachgeprüft sind.
- Startseite: neue Kachel „Labor: Anträge, Proben und Warnhinweise“.

### Geändert
- Prüfaufträge: Fällt eine von Hand gewählte Fälligkeit auf einen freien Tag, fragt das PDH nach; automatische Prüfaufträge werden auf einen Arbeitstag vorverlegt.
- Prüfpläne lassen sich abschalten, ohne sie zu löschen.

### Sicherheit
- Labor: Beantragen, Annehmen, Ablehnen und „Probe geliefert“ prüfen das Recht in der Abteilung des Auftrags; Nachrichten bekommt nur, wer den Prüfauftrag sehen darf; wer einen Antrag gestellt hat, erfährt Annahme oder Ablehnung immer.
- Leitstand: Für Administratoren mit Stammabteilung gilt die Grenze ihrer Abteilung jetzt auch auf der Tafel.

## [0.82.537] – 2027-01-01

### Neu
- Vorgangslisten: Ein Klick auf die Spaltenüberschrift sortiert nach Nummer, Zuständig, Status, Priorität oder Termin, ein zweiter dreht die Richtung um, ein dritter stellt „Dringendes zuerst“ wieder her (neue Oberfläche, auch unter Erledigt und Archiv).
- Kurzansicht und Lesebereich von Vorgängen zeigen jetzt die Herkunft, zum Beispiel App, E-Mail oder das Fremdsystem.
- Anlagen-Historie: Die CSV-Datei hat eine Spalte „Nummer“, und die Suche findet Vorgangsnummern.

### Geändert
- Die Vorgangsnummer steht jetzt auch in den Kacheln der Startseite, im Leitstand (nur für Angemeldete), im Kalender, in der Anlagen-Historie, in der Vorgangsliste der Anlage, im Projektbaum, im Zeitplan, bei den Meilensteinen und in der Prüfliste des Mail-Eingangs.
- Das Logo des Fremdsystems steht jetzt auch in den Kacheln mit den Zahlen offener Tickets und Störungen, bei den Stillständen, in der Kurzansicht und im Lesebereich.

### Behoben
- Rücksprung nach Ruhe: Wird der Bildschirmschoner ausgeschaltet, während eine Seite offen ist, springt sie nach der Ruhezeit jetzt zum eingestellten Ziel, statt die Person abzumelden.

## [0.82.536] – 2026-12-31

### Geändert
- Terminals: Verbindet sich ein Terminal über Cloudflare, steht in den Gerätelisten „Weg Cloudflare“ statt des alten Weges.
- Cloudflare-Geräte: Vor dem Einschalten steht jetzt da, dass bei einem anderen Namen als bisher jedes Terminal ein neues Geheimnis braucht und wie es dazu kommt.

### Sicherheit
- Terminals über Cloudflare: Meldet sich ein gesperrtes oder entkoppeltes Terminal kurz danach noch über Cloudflare, sagt ihm das PDH das eindeutig, damit eine passende Terminal-Software ihr Geheimnis löschen kann. War es das letzte freigegebene Terminal, schließt der Zugang ganz und das Terminal erfährt es meist erst beim nächsten Kontakt im Haus. Herein kommt es in keinem Fall.
- Terminals über Cloudflare: Scheitert „Ersetzen“ beim Speichern, bleibt der bisherige Zugang gültig, statt ohne Ersatz gesperrt zu sein.

## [0.82.535] – 2026-12-31

### Geändert
- Cloudflare-Geräte: Ist noch kein Terminal gekoppelt, steht das jetzt da, mit einem Link zur Anleitung, statt einer leeren Auswahl.
- Anmeldung mit Karte: Die Seiten „Tailnet“ und „Cloudflare-Geräte“ sagen, wann der Schalter für Terminals über Cloudflare erscheint.
- Hilfe in den Server-Einstellungen: Der Hilfe-Reiter zeigt zuerst die Anleitung zum geöffneten Reiter, zum Beispiel zu Cloudflare und SSH.

### Behoben
- Internetzugang: Ein ungültiger Port in der Proxy-Adresse wird als ungültig gemeldet, nicht mehr als fehlend.
- Werkzeugauswertung: Ein falsches Datum, eine unbekannte Gruppierung, vertauschte Tage oder ein zu langer Zeitraum in der Adresse werden genannt statt still ersetzt. Eine Datei gibt es aus so einem Link nicht.
- Handbuch: Farbige Wörter und Abzeichen sind im hellen Design gut lesbar.

## [0.82.534] – 2026-12-31

### Neu
- Cloudflare-Geräte: Anlagenterminals außerhalb des Firmennetzes können das PDH über einen zweiten eigenen Namen bei Cloudflare erreichen, ohne dass sich dort jemand anmeldet. Ab Werk aus; mit einem echten Cloudflare-Konto und an einem echten Terminal noch nicht erprobt, und die Terminal-Software muss es unterstützen.
- Cloudflare-Geräte: Jedes Terminal bekommt einen eigenen Zugang, holt ihn selbst ab und behält ihn: Das PDH erneuert ihn rechtzeitig und warnt 30 Tage vor dem Ablauf. Es genügt, wenn das Terminal im Haus oder über das Tailnet da war.
- Startseite: Neues Widget „Terminals über Cloudflare“ mit Zustand, Zahl der Terminals und Warnung vor dem Ablauf.

### Sicherheit
- Ein Terminal kommt über Cloudflare nur mit gültigem Zugang und Kopplung desselben Terminals herein. Vertauschte Zugänge weist das PDH ab und meldet sie; Sperren und Entkoppeln wirken sofort, auch auf offene Verbindungen und auf ein noch nicht abgeholtes Geheimnis.
- Einen bei Cloudflare abgeschalteten Zugang lässt das PDH nie von selbst wieder zu. Du gibst ihn nach einer Prüfung wieder frei oder ersetzt ihn.
- Terminals: Falsche Codes oder Geheimnisse aus dem Internet sperren nicht mehr die Terminals im Haus. Gezählt wird je Terminal oder Adresse, beim Koppeln über Cloudflare zusätzlich gemeinsam.
- Testkopie: Eine Kopie der Daten übernimmt die Zugänge „Cloudflare-Geräte“ nicht mehr und ändert dort nichts am echten Betrieb.
- Anmeldung mit Karte: Über „Cloudflare-Geräte“ nimmt das PDH von sich aus nie eine Karte an. Neu lässt sie sich dort als zweite Stufe neben „nur Tailnet“ für gekoppelte Terminals mit eigenem Zugang erlauben; Handys, PCs und andere Terminals bleiben ausgeschlossen.
- Das Recht „Cloudflare-Geräte“ gilt jetzt auch für die Zugänge der Terminals und heißt entsprechend; wer es hat, ändert sich nicht.

## [0.82.533] – 2026-12-31

### Neu
- SSH im Verbund: Der befristete SSH-Zugang über Cloudflare lässt sich jetzt auch mit zwei Servern freischalten – nur am aktiven Server und höchstens 24 Stunden. Mit einem echten Cloudflare-Konto ist das noch nicht erprobt; Karte und Handbuch sagen, was du selbst prüfen sollst.
- Widget „Server-Zugänge“: Es zeigt, wann der SSH-Zugang wegen eines Rollentauschs geschlossen wurde.

### Geändert
- SSH über Cloudflare: Der Zugang endet genau mit seiner Frist, nicht erst bis zu fünf Minuten später.
- SSH über Cloudflare: Karte und Handbuch sagen, dass eine laufende SSH-Sitzung nach dem Ausschalten weiterlaufen kann und wie du sie beendest.

### Sicherheit
- SSH im Verbund: Jedes Freischalten braucht dein Kennwort und eine eigene Bestätigung. Der Zugang endet bei jedem Rollentausch und ist danach neu freizuschalten.
- SSH im Verbund: Der Zugang bleibt zu, solange nicht feststeht, dass auch der andere Server ihn schließen könnte: erreichbar, passiv, gleiche Version, gleicher Datenschlüssel, gleicher Tunnel-Token, kein laufendes Update.
- SSH im Verbund: Der Zugang geht nur auf und bleibt nur offen, wenn am Tunnel nachweislich dieser Server hängt. Hängt ein anderer oder ein weiterer Rechner daran, schließt das PDH sofort.
- SSH im Verbund: Die Access-Anwendung legt immer das PDH an; selbst angelegte gehen nur am Einzelserver.
- SSH über Cloudflare: Gelingt das Schließen nicht, versucht es das PDH jede Minute wieder, auch wenn die Datenbank kurz nicht lesbar ist.
- SSH im Verbund: Findet das PDH bei Cloudflare einen eigenen SSH-Zugang, den es nicht als offen kennt, entfernt es ihn und meldet das. Bleibt etwas stehen, das nicht sicher vom PDH stammt, warnt es, dass der Zugang darüber noch offen sein kann.
- SSH im Verbund: Führt im Tunnel schon ein anderes SSH-Ziel zu diesem Server, lässt sich der Zugang nicht freischalten. Die Meldung nennt Name und Ziel und was du bei Cloudflare entfernen musst.
- SSH über Cloudflare: Ein Name, der zu den Cloudflare-Geräten oder zum Kennwort-Tresor gehört, lässt sich nicht für den SSH-Zugang verwenden.

## [0.82.532] – 2026-12-31

### Neu
- Internetzugang: Der Server kann sich an einem Proxy mit https:// mit einem eigenen Zertifikat ausweisen. Du wählst die Datei des Betreuers (.p12, .pfx oder .pem), „Prüfen“ zeigt Inhaber, Ablauf und ob der Proxy sie annimmt. Im Verbund bekommen es beide Server. Erprobt ist es bisher nur im Labor; frag vorher den Betreuer deiner Firewall.
- Internetzugang: 60, 30 und 7 Tage vor dem Ablauf des eigenen Zertifikats bekommen die Administratoren eine Nachricht, auch das Widget zeigt den Ablauf.
- Internetzugang: Die Freigabeliste fragt den Betreuer auch nach dem eigenen Zertifikat.

### Geändert
- Internetzugang: „Prüfen“ sagt bei einem Proxy mit https:// genauer, woran es liegt: Der Server vertraut dem Proxy nicht, der Proxy verlangt ein Zertifikat, oder er nimmt das eingetragene nicht an. Ein abgelaufenes Zertifikat des Proxys oder eine falsche Uhr am Server nennt es eigens.

### Sicherheit
- Internetzugang: Der Schlüssel des eigenen Zertifikats lässt sich nur setzen und entfernen, nie anzeigen. Er steht nicht in der Datenbank, in Protokollen oder Sicherungen; das Kennwort der Datei wird gleich nach dem Öffnen verworfen.
- Internetzugang: Zertifikat und Schlüssel lassen sich nur hochladen, wenn das PDH über https:// geöffnet ist. Über http:// fehlen die Felder, und der Server lehnt es ab.

## [0.82.531] – 2026-12-31

### Geändert
- Druckvorschau: Hat eine Dokumentart keine Standardvorlage, stehen dort jetzt trotzdem alle freigegebenen Vorlagen zur Wahl, zum Beispiel Hoch- und Querformat der Werkzeugauswertung.
- Werkzeugauswertung: „Letzte Monate“ hat jetzt richtige Knöpfe, und bei mittlerer Fensterbreite nutzen die Tabellen den Platz besser.
- ESPPDH: Die gedruckte Einkaufsliste nennt das Gerät und die Vorlage.

### Behoben
- ESPPDH: Eine eigene Vorlage lässt sich erst freigeben, wenn alle Änderungen gespeichert sind – bisher wurde ohne Rückfrage der alte Stand freigegeben.
- ESPPDH: Die Einkaufsliste nennt immer die ganze Menge, bei „Plattenstärke“ mit zwei Sensoren also auch für Wandler, Widerstände und Dioden.
- ESPPDH: Das Rechenbeispiel einer Vorlage nimmt einen Wert aus dem Messbereich statt immer 10.
- ESPPDH: Auf dem Handy ragen die Aufzählungspunkte der Gefahrenhinweise nicht mehr aus der Karte.
- Werkzeugauswertung: Die Arbeitszeit in Euro wird erst am Ende gerundet, die Summe stimmt jetzt auf den Cent.
- Werkzeugauswertung: Der Titel der Druckvorschau zeigt das Datum in deutscher Schreibweise, auf der nächsten Seite steht die Gruppe wieder über den Zeilen, und die Spalte „Wert“ in Excel ist nicht mehr so breit.
- Internetzugang: Lange Adressen brechen nur noch an einem Punkt um, und die Ziele stehen bei beiden Servern in derselben Reihenfolge.
- Etiketten-Designer: Der Hinweis auf einen zu kleinen QR-Code erscheint auch nach „Rückgängig“ und „Wiederholen“ und verschiebt die Zeichenfläche nicht mehr.
- Startseite: Die Kacheln „Tabelle“, „Zeitstrahl“, „Schichtplan“ und „Lageplan“ erzeugen keine Meldungen mehr im Sicherheitsbericht.

## [0.82.530] – 2026-12-31

### Neu
- ESPPDH: Eigene Vorlagen für Messgeräte – auf einer mitgelieferten Vorlage aufbauen, Angaben fest vorgeben, aus dem Messwert eine andere Größe rechnen (z. B. Liter aus der Füllhöhe), Grenzen und Hinweise zum Einbau ergänzen. Sie stehen nach dem Freigeben unter „Aus Vorlage“.
- ESPPDH: Freigegebene Vorlagen haben Fassungen. Vorhandene Geräte behalten ihre Fassung; Vorlagen lassen sich zurückziehen und wieder anbieten. Passt eine nach einem Update nicht mehr, sagen das Gerät, Ampel und Vorlage.
- Copilot: Auf der Seite „Eigene Vorlagen“ schlägt der Copilot eine Vorlage vor. „Übernehmen“ macht daraus nur einen Entwurf, prüfen und freigeben musst du ihn selbst.

### Sicherheit
- Neues Recht „ESPPDH: Vorlagen anlegen und freigeben“. Es haben alle Rollen und Personen, die bisher Bereichsadministrator von ESPPDH sind; wirksam ist es nur, wenn es in allen Abteilungen gilt.
- ESPPDH: Sensor, Pins, elektrischer Anschluss und Gefahrenhinweise einer eigenen Vorlage kommen immer aus der mitgelieferten Grundlage und lassen sich nicht ändern oder weglassen. Eigene Texte stehen immer getrennt mit dem Hinweis, dass das PDH sie nicht prüft und die Grundlage gilt.

## [0.82.529] – 2026-12-31

### Neu
- ESPPDH: Neue Vorlage „Plattenstärke“ – ein oder zwei Laser-Abstandssensoren mit 4–20 mA messen berührungslos, das PDH rechnet daraus die Stärke in mm. Wie genau das ist, wurde noch nicht an echten Platten geprüft; Vorlage und Handbuch nennen dazu die Angaben des Herstellers.
- ESPPDH: Geräte aus dieser Vorlage lassen sich mit einer Platte bekannter Stärke kalibrieren, ohne neue Firmware. Datum, Person und Abweichung jeder Kalibrierung bleiben stehen; ohne Kalibrierung zeigt die Ampel „nicht kalibriert“ statt „in Toleranz“, und berechneter Wert und Messstelle liefern nichts.
- ESPPDH: Kalibrieren geht erst, wenn die Firmware auf dem Gerät zu den gespeicherten Angaben passt. Das Grundmaß lässt sich später ohne neue Firmware ändern, danach ist neu zu kalibrieren.
- ESPPDH: Den Laser-Abstandssensor gibt es auch als einzelnen Baustein.

## [0.82.528] – 2026-12-31

### Neu
- ESPPDH: Drei neue Vorlagen für Messgeräte – „Temperatur“ (Fühler DS18B20), „Raumklima“ (Temperatur und Luftfeuchte mit SHT3x oder BME280, beim BME280 auch der Luftdruck) und „Druck oder Füllstand“ (Geber mit 4–20 mA). Jede bringt Einkaufsliste, Anschlussbild, Zuordnungen, Messstellen und Ampel mit.
- ESPPDH: Die drei Sensoren gibt es auch als einzelne Bausteine. Mehrere Raumklima-Sensoren und bis zu vier Geber je Wandler dürfen sich zwei Leitungen teilen; doppelte Adressen meldet das PDH beim Speichern.
- ESPPDH: Bei „Druck oder Füllstand“ wählst du Einheit und Messbereich selbst. Bei Drahtbruch zeigt das PDH „kein Wert“ statt einer falschen Zahl.
- ESPPDH: Hast du Messbereich oder Einheit geändert, zeigt die Ampel „Firmware veraltet“, bis die neue Firmware auf dem Gerät ist. So lange liefern berechnete Werte aus diesem Messwert nichts.

### Geändert
- ESPPDH: „In Toleranz“, „läuft“ und berechnete Werte gibt es bei Geräten aus einer Vorlage nur noch, wenn die Firmware auf dem Gerät sicher zu den gespeicherten Angaben passt. Kann das PDH das nicht feststellen, steht dort „Firmware unbekannt“: einmal neu bauen und aufspielen. „Außerhalb“ wird weiter gemeldet.
- ESPPDH: Nach einem Neustart von Gerät oder Server steht bis zu etwa einer Minute „wird geprüft“, bis Firmware und Messwert zusammen gemeldet sind.

### Sicherheit
- ESPPDH: Geber mit 4–20 mA gehen nur über einen Wandler mit Schutzbeschaltung, nie direkt an die ESP-Platine. Das Handbuch nennt dazu die Grenzen der Olimex ESP32-POE ohne galvanische Trennung.

## [0.82.527] – 2026-12-31

### Neu

- Werkzeuge → Werkzeugauswertung: Laufzeit, Wechsel, Standzeit je Schärfung, Schärfzeit, Durchlaufzeit, Schärfkosten, Lebensdauer und Kosten je Einheit, gruppiert nach Hersteller, Typ, Art oder Anlage und filterbar nach Zeitraum, Einsatzstelle und Abteilung.
- Werkzeugauswertung: Ranglisten zeigen die häufigsten Gründe für außerplanmäßige Wechsel und für das Ausmustern.
- Werkzeugauswertung: Es steht immer dabei, auf wie vielen Einsätzen ein Wert beruht, wie viele Werte fehlen und wo es nur wenige Daten gibt.
- Werkzeugauswertung als CSV und als Druckblatt (PDF, Word, Excel); die Vorlage gibt es im Hoch- und im Querformat, und du kannst sie im Designer anpassen.
- Startseite: neues Widget „Werkzeugauswertung“ mit den Wechseln der letzten 12 Monate und dem Anteil außerplanmäßiger.

### Behoben

- Werkzeuge: In der Akte (Reiter „Schärfungen“ und „Buchungen“), an der Anlage und am Kleinteil zählt ein Betrag beim Ausmustern nur noch zu den Schärfkosten, wenn das Werkzeug aus einem Schärfauftrag ausgemustert wurde; eine Entsorgung zählt nicht mehr mit. Der Betrag selbst steht weiter im Verlauf.

### Sicherheit

- Neues Recht „Werkzeuge: Arbeitszeit in Euro und Kosten je Einheit sehen“ für die Werkzeugauswertung, auch je Abteilung: Ohne dieses Recht stehen auf der Seite und in jeder Datei nur Minuten und eingetragene Beträge, damit niemand den Stundensatz ausrechnen kann. Beim Update bekommt es, wer das Projektbudget sehen darf; der Bereichsadministrator der Werkzeuge hat es nicht von selbst.

## [0.82.526] – 2026-12-31

### Neu

- Internetzugang im Verbund: Stammzertifikat und Proxy samt Anmeldung und Ausnahmen trägst du jetzt auch mit zwei Servern ein. Zuerst übernimmt der andere Server, danach der aktive; klappt es an einem nicht, behalten beide den alten Stand.
- Internetzugang, Karte „Server im Verbund“: Sie zeigt, was an welchem Server eingetragen ist, und meldet „Partner abweichend“. „Angleichen“ überträgt den Stand des aktiven Servers auf den anderen.
- „Verbindung prüfen“ prüft im Verbund beide Server und zeigt die Ergebnisse getrennt.
- Widget „Internetzugang“: Es zeigt im Verbund, ob beide Server denselben Stand haben und ob der andere alle Ziele erreicht.
- Internetzugang: Für den Zeugen steht auf der Seite, welche Ziele er braucht und was dort von Hand zu tun ist.

### Geändert

- Ausfallschutz: Solange eine Änderung am Internetzugang auf Bestätigung wartet, startet kein Update des Verbunds.

### Sicherheit

- Das Kennwort des Proxys geht nur verschlüsselt und nur vom aktiven zum anderen Server. Es steht in keinem Protokoll und nicht in der Datenbank.
- Internetzugang: „Angleichen“ braucht das Recht „Server-Einstellungen“ ohne Abteilungsgrenze und das eigene Kennwort; alle Administratoren bekommen eine Nachricht.

## [0.82.525] – 2026-12-30

### Geändert

- Werkzeugwechsel, Schritt „Prüfen“ (PC und Terminal): Die Laufleistung steht für Kopf und Messer getrennt, und beim neuen Kopf stehen die Messer dabei, die darin stecken.
- Verlauf eines Kopfs: Das erste Einsetzen heißt „Messer eingesetzt“ und das Leeren „Messer herausgenommen“; „Messer getauscht“ steht nur noch, wenn wirklich getauscht wurde.
- Personen: Der Knopf im Menüband heißt jetzt „Passwortwechsel …“ und sagt im Tooltip, dass der Wechsel erst im Reiter Stammdaten verlangt wird.
- Benutzermenü (neue Oberfläche): Die Darstellung steht am PC neben den anderen Einträgen, damit Größe und „Speichern“ auch bei großer Schrift sichtbar bleiben.

### Behoben

- Design, Aushang: Tauschst du das Bild, bekommt der QR-Code bei einem passenden Bild seine alte Größe zurück und wird nicht mehr mit jedem Wechsel kleiner; wird er klein, sagt das PDH es dazu.
- Design, Aushang: „Rückgängig“ nimmt einen Bildwechsel in einem Schritt zurück.
- Design, Aushang ohne Bild: Der QR-Code verdeckt den Hinweis „noch kein Bild“ nicht mehr.
- Etiketten als PDF: Gedankenstriche bleiben Gedankenstriche und werden nicht mehr zu kurzen Bindestrichen.
- Werkzeuge auf Handy und Tablet: In den geteilten Tabellen steht das Werkzeug oben in der Zeile, und die Kästchen zum Ankreuzen sind richtig beschriftet.
- Bereichsleiste bei großer Schrift: Unter dem Benutzerknopf schaut kein abgeschnittener Eintrag mehr hervor.
- Server-Einstellungen → Passwörter: Ein leeres Feld „Wechsel verschieben“ behält die bisherige Zahl und wird nicht mehr still zu 0.
- Anmeldung und Passwortwechsel im Stil Fluent: Die Hinweistexte sind heller und besser lesbar.
- Terminal, Werkzeugwechsel: Die Meldung „Wechsel gespeichert.“ hat einen grünen statt eines orangen Rahmens.

## [0.82.524] – 2026-12-30

### Neu

- Passwort ändern: Ist dein Passwort abgelaufen oder wurde der Wechsel verlangt, kannst du ihn bei der Anmeldung mit „Später“ verschieben; der Knopf zeigt, wie oft es noch geht, danach ist der Wechsel Pflicht.
- Server-Einstellungen → Passwörter: „Wechsel verschieben“ legt fest, wie oft „Später“ geht (0 bis 10, Vorgabe 3; 0 = sofort wechseln wie bisher).
- Benutzerstamm: Neben „Wechsel bei nächster Anmeldung“ und „Passwort abgelaufen“ steht, wie oft die Person noch verschieben kann.

### Sicherheit

- Ein vom Administrator vergebenes Passwort (neues Konto oder zurückgesetzt) lässt sich nie mit „Später“ behalten: Ist der Wechsel fällig, muss es sofort geändert werden, auch wenn er zwischendurch erlassen wurde oder das Passwort erst später abläuft. Das gilt auch für alle beim Update offenen Wechsel, deren Grund nicht feststeht.
- Schnittstelle, Anmeldung während einer Wartung, Override am Terminal, Bildschirmschoner und KI-Zugang kennen kein „Später“: Mit fälligem Wechsel bleiben sie bis zum neuen Passwort gesperrt.
- Terminal: Wer sich mit Passwort anmeldet und es ändern muss, kann „PDH öffnen“ erst nach dem Ändern nutzen; das Terminal sagt, was zu tun ist. Stempeln und Buchen geht weiter, die Karte ist nicht betroffen.

## [0.82.523] – 2026-12-30

### Neu

- QR-Codes für Anlagen als Aushang in A5, A4 und A3: Die mitgelieferte Vorlage „Aushang A4 mit Bild“ hat eine Fläche für dein eigenes Bild (PNG, JPEG, WebP), den QR-Code auf einem Schild und darunter Freitext, Anlagenname, Linienname und Gerätename.
- Etiketten-Designer: Vorlagen für Anlagen und IT-Geräte können eigene Bilder tragen; Blätter bis A3 sind als Größe wählbar.
- Anmelde-Hintergrund und Arbeitsflächen-Hintergrund: Unter „Darstellung“ wählst du, ob das Bild die Fläche ausfüllt (wie bisher) oder immer ganz sichtbar ist.
- QR-Etiketten: Zeigt die Vorlage einen Freitext, lässt er sich in der Druckvorschau für diesen Ausdruck ändern.

### Geändert

- Designer: „Einpassen“ heißt bei Bildern jetzt „Einpassen (ganz sichtbar)“. Auf Etiketten bleibt der QR-Code an derselben Stelle des Bilds, auch bei anderem Blatt oder anderem Bild.
- Etikettenvorlagen für Anlagen kennen zusätzlich die Felder Anlagenname, Linienname und Gerätename aus dem Anlagenbaum.

### Behoben

- Bilder im Format WebP wirkten in PDF-Dateien blass, Weiß war leicht grau; jetzt stimmen die Farben.

## [0.82.522] – 2026-12-30

### Neu

- Tabellen (neue Oberfläche): Passt eine Liste nicht in die Breite – halbes Fenster, große Schrift, Handy –, teilt sich jeder Eintrag: oben über die ganze Breite der Titel, darunter die übrigen Angaben mit ihrem Spaltennamen in Spalten. Auch Filterzeilen, Kacheln und Formulare brechen um. Seitwärts rollen ist nicht mehr nötig; Schichtplan, Planer, Kalender und Kreuztabellen bleiben ein Raster.
- Darstellung: − und + bei Größe und Zeilenhöhe zählen beim Gedrückthalten von selbst weiter, auch mit der Leertaste.

### Geändert

- Darstellung: Größe und Zeilenhöhe gehen jetzt von 70 bis 200 % in Schritten von 1 %, ebenso die Größe am Leitstand und die Vorgabe der Firma.

### Behoben

- Am Handy war das Benutzermenü rechts abgeschnitten; Uhr und Benutzermenü sind jetzt auch bei 200 % ganz zu sehen und zu bedienen.
- Klassische Oberfläche bei starker Vergrößerung: Das Benutzermenü ragte unten aus dem Fenster, am Handy lag ein unsichtbarer Griff über dem Benutzerknopf.

## [0.82.521] – 2026-12-30

### Geändert

- Kleinteile, die in Stück geführt werden, lassen sich beim Werkzeugwechsel, Versenden, Schärfen und Ausmustern nur noch in ganzen Zahlen buchen; ein krummer Altbestand geht weiter als Ganzes, beim Ausbau aufgeteilt in ganze Stücke und einmal den krummen Rest.
- Neues Werkzeug: Zur Wahl stehen nur Arten, die auch als Einzelstücke geführt werden.
- Als Lagerort eines Einzelwerkzeugs lässt sich „im Einsatz“ nicht mehr wählen, bei scharfen Werkzeugen auch nicht „stumpf“ und „außer Haus“; bisherige Lagerorte bleiben.
- Werkzeuge: Ein Werkzeug, das scharf ins Lager kommt, kann nicht am Lagerort für stumpfe Teile bleiben; das PDH verlangt dann einen anderen. Das gilt auch, wenn du einen Vorschlag zum Ausmustern ablehnst.
- Terminal, Werkzeugwechsel: Einsatzstellen mit Kleinteilen werden genannt, mit dem Hinweis „Bitte am PC wechseln“.

### Behoben

- Startseite: Listen-Kacheln verdecken keine Zeilen mehr; am Bildschirm rollt die Kachel, im Ausdruck wächst sie.
- Arten und Gründe: Nach einer Ablehnung bleiben alle Eingaben stehen, und das beanstandete Feld ist markiert.
- Arten und Gründe: Arten nur für Mengen heißen jetzt „nur als Menge“, und bei einem Werkzeug steht „1 Werkzeug“.
- Werkzeugwechsel mit Kleinteilen: „Weiter“ prüft die Menge gleich, die Meldung nennt das Feld beim Namen, und die Zusammenfassung zeigt die Einheit des Teils.
- Kleinteil: Nach einer ungültigen Mindestzahl steht deine Eingabe noch da, nicht der alte Wert.
- Kleinteil: Lässt es sich nicht mehr aus dem Werkzeugarchiv nehmen, sagt die Meldung das auch so.
- Kleinteil: Die Karten zum Einstellen der Warnung und der Werkzeugart fehlen jetzt im Ausdruck.
- Kennwörter: Ist der Kennwort-Tresor nicht eingerichtet, erklärt das eine lesbare Seite statt „404 page not found“.
- Server-Einstellungen: Die Marken „Datenbank“, „Umgebung“ und „Datei“ sind in allen Designs gut lesbar.

### Sicherheit

- Lose Messer im Kopf: Wie lange sie liefen, trägt nur noch ein, wer sie auch wechseln darf; Sehen allein genügt nicht.

## [0.82.520] – 2026-12-30

### Neu

- Werkzeuge: **Zerspanerköpfe mit Messern**. Ein Kopf zeigt in seiner Akte, welche Messer darin stecken, seit wann und wie lange sie schon laufen (nur neuer Rahmen).
- Kopf und Messer gehen beim Werkzeugwechsel zusammen hinein und heraus, am PC und am Terminal. Kopf und Messer zählen ihre Laufleistung getrennt.
- „Messer tauschen“ am Kopf: Der Kopf darf dabei eingebaut bleiben. Alte Messer gehen ins Lager oder warten auf Schärfen, der Tausch steht im Verlauf von Kopf und Messern.
- Messersätze haben eine eigene Akte. Mit „Messer ersetzen“ hältst du fest, wenn einzelne Messer erneuert wurden, auf Wunsch mit Entnahme aus dem Lager.
- Beim Anlegen eines Werkzeugs wählst du die Ausführung: Werkzeug, Messersatz oder Kopf für Messer. Die Vorgabe dafür steht bei der Art.
- Neues Widget „Köpfe und Messer“: Köpfe, deren Messer nicht als scharf gemeldet, fällig oder nicht vorhanden sind, stehen oben.

### Geändert

- Nach einem Messertausch ist der Kopf gesperrt, bis die Person, die schärft, „Messer scharf melden“ bucht; erst dann lässt er sich wieder einbauen. Ein eingebauter Kopf läuft weiter.
- „Messer ersetzen“ an einem Satz im Kopf sperrt den Kopf ebenso, egal wie viele Messer ersetzt wurden. Zurücknehmen am Satz stellt den Stand des Kopfs davor wieder her.
- Der Ausbau eines Kopfs sperrt nichts: Die Messer bleiben darin, und ihre Laufleistung zählt nach dem nächsten Einbau weiter.
- Die Seite „Schärfen“ zeigt die Köpfe, deren Messer noch nicht als scharf gemeldet sind.

## [0.82.519] – 2026-12-30

### Neu

- Cloudflare-Geräte: Zugelassene Personen erreichen das PDH mit Handy oder PC von unterwegs über die Cloudflare-App (Cloudflare One, früher WARP) unter einem eigenen Namen. Ein- und ausschalten unter „Netzwerk & Fernzugang → Cloudflare-Geräte“ (neue Oberfläche); ab Werk aus, Tailscale und die bisherige Adresse bleiben unverändert.
- Cloudflare-Geräte: Eine Prüfliste zeigt, was am Cloudflare-Konto noch fehlt, und das Widget „Cloudflare-Geräte“, ob der Zugang offen ist und wie viele Plätze belegt sind.
- Freigabeliste für die Firewall: Ist der Zugang für Cloudflare-Geräte eingeschaltet, stehen seine Ziele darauf.

### Behoben

- Cloudflare: Beim Ändern eines DNS-Eintrags im PDH bleibt sein Vermerk bei Cloudflare erhalten.

### Sicherheit

- Cloudflare-Geräte: Herein kommt nur, wer im PDH zugelassen ist, ein Gerät der eigenen Cloudflare-Organisation benutzt und sich dort mit einem Code per E-Mail angemeldet hat. Das PDH prüft den Nachweis bei jeder Anfrage selbst und zählt den Zugang immer als außerhalb; mit Karte anmelden geht darüber nicht.
- Cloudflare-Geräte: Ist der Schutz bei Cloudflare gelockert oder kommt von außen eine Antwort ohne Anmeldung, schließt das PDH den Zugang selbst und meldet es. Lässt sich der Schutz mehrmals nicht prüfen, kommt niemand herein, bis eine Prüfung wieder gelingt.
- Cloudflare-Geräte: Der eigene Name bleibt nach dem Ausschalten reserviert und gesperrt, und die Anmeldung bei Cloudflare bleibt davor stehen, bis er mit „Namen freigeben“ gelöst wird.
- Cloudflare-Geräte: Wird der Zugang ausgeschaltet, eine Person entfernt oder läuft ihre Anmeldung ab, enden auch ihre offenen Live-Verbindungen.
- Cloudflare: Steht der Kennwort-Tresor nach außen offen, lässt sich sein DNS-Eintrag nur noch beim Tresor ändern. Tresor und Cloudflare-Geräte können nie denselben Namen benutzen.
- Neues Recht „Cloudflare-Geräte: Zugang für Handys und PCs schalten, Personen zulassen“ (`system.warp`), ab Werk nur für Administratoren.

## [0.82.518] – 2026-12-30

### Neu

- Internetzugang: Geht der Server nur über einen Proxy ins Internet, trägst du ihn jetzt auf der Seite „Internetzugang“ ein, mit oder ohne Benutzer und Kennwort. Er gilt für den ganzen Server: PDH und Updates, Betriebssystem, Nextcloud, ESPHome und Docker (nach dessen Neustart).
- „Prüfen“ zeigt vorher, welche Ziele über den Proxy ankommen; ohne Bestätigung innerhalb von 5 Minuten oder bei einer Verschlechterung gilt wieder der alte Stand.
- Ausnahmen für den Proxy: Das eigene Netz geht immer direkt, weitere Namen und Netze trägst du selbst ein; Namen aus den Einstellungen, die ins eigene Netz zeigen, schlägt das PDH vor.
- Das Widget „Internetzugang“ zeigt den Proxy und meldet, wenn die Verbindung dorthin nicht läuft.
- „Update prüfen“ und der Start eines Updates nennen den Proxy, wenn GitHub seinetwegen nicht erreichbar ist.

### Geändert

- Ein von Hand oder bei der Installation eingetragener Proxy wird auf der Seite „Internetzugang“ angezeigt und nie überschrieben; eigene Ausnahmen in Nextcloud bleiben stehen.
- Zusatzdienste: „Neue Versionen prüfen“ geht jetzt auch über den Proxy des Servers.

### Behoben

- ESPHome ließ sich hinter einem Proxy nicht über das PDH einrichten.

### Sicherheit

- Das Kennwort des Proxys liest nur der Server selbst; es steht nie in Anzeige, Protokoll, Docker oder Nextcloud und kommt nicht in Sicherung und Spiegelung. Nach einer Wiederherstellung bitte neu eintragen.
- Über die Verbindung zum Proxy erreicht der Server nur Ziele im Internet; Namen aus dem eigenen Netz gehören in die Ausnahmen.

## [0.82.517] – 2026-12-30

### Neu
- Kennwort-Tresor: Unter „Kennwörter“ holt sich jede berechtigte Person ihren Zugang selbst: Hinweis lesen, bestätigen, Einladung per E-Mail. Die Seite zeigt den nächsten Schritt, die Adresse als QR-Code und die Links zu Apps und Erweiterungen.
- Kennwort-Tresor: „Tresor verwalten“ zeigt, wer einen Zugang hat, wem der zweite Faktor oder die Kontowiederherstellung fehlt und wer auf Bestätigung wartet, je nach Recht für alle oder nur für die eigene Abteilung.
- Kennwort-Tresor: Das PDH legt je Abteilung eine Gruppe im Tresor an und hält ihre Mitglieder aktuell. So bekommt eine Abteilung ihre gemeinsamen Kennwörter.
- Kennwort-Tresor: Konten lassen sich erneut einladen, zuordnen, überall abmelden, sperren und entsperren; der Bereichsadministrator kann außerdem den zweiten Faktor zurücksetzen und Konten löschen.
- Kennwort-Tresor: Kommt jemand mit einem neuen PDH-Konto zurück, kann der Bereichsadministrator das frühere Konto im Tresor übergeben. Der persönliche Tresor bleibt erhalten.
- Kennwort-Tresor: Mit „Zugang von außen“ ist der Tresor auch unterwegs ohne VPN erreichbar, über den Cloudflare-Tunnel. Ab Werk ist das aus; die Karte nennt, was zum Einschalten noch fehlt.
- Neues Widget „Kennwörter“ mit dem eigenen nächsten Schritt, für Verwalter mit den offenen Punkten.

### Sicherheit
- Kennwort-Tresor: Scheidet jemand aus, sperrt das PDH das Konto im Tresor von selbst und legt eine Aufgabe „Gemeinsame Kennwörter ändern“ an. Nach 90 Tagen fragt es, ob das Konto gelöscht werden soll; von selbst löscht es nichts.
- Kennwort-Tresor: Konten, die nicht das PDH eingeladen hat, rührt es nicht an. Verlören auf einmal viele Personen den Zugang, hält es an, nennt die Namen und fragt den Bereichsadministrator.
- Kennwort-Tresor: Lässt sich das Konto eines Ausgeschiedenen nicht sicher zuordnen, meldet es das PDH, statt zu raten. Auch wenn nur noch ein oder kein Hauptverwalter Zugang hat, kommt gleich eine Meldung; den letzten Besitzer sperrt das PDH nie von selbst, es meldet ihn aber täglich und hält den Zugang von außen so lange zu.
- Kennwort-Tresor: Ist der Zugang von außen eingeschaltet, prüft das PDH alle sechs Stunden von außen, dass die Verwaltungsseite gesperrt ist, und schließt ihn sonst sofort; gelingt die Prüfung 24 Stunden lang nicht, schließt es ihn auch. Führt im Tunnel ein anderes Ziel zum Tresor, bleibt er zu. Nach einem Wechsel des aktiven Servers bleibt er zu, bis ihn jemand wieder einschaltet.
- Kennwort-Tresor: Eingeladen wird erst, wenn die Aufklärung bestätigt ist und die vier Richtlinien im Tresor eingeschaltet sind, darunter zweiter Faktor und Kontowiederherstellung.

## [0.82.516] – 2026-12-30

### Neu

- Werkzeuge: **Kleinteile als Menge**. Zerspanermesser und andere Kleinteile bleiben Ersatzteile im Lager und lassen sich trotzdem an der Einsatzstelle wechseln. Die neue Seite „Kleinteile“ zeigt je Teil, wie viele scharf, im Einsatz, stumpf und außer Haus sind (nur neuer Rahmen).
- Werkzeugwechsel mit Kleinteilen: Beim Einbau trägst du die Stückzahl ein, beim Ausbau, wie viele stumpf, unbenutzt zurück oder ausgemustert sind. Das Lager bucht dabei von selbst mit.
- Kleinteile versenden, geschärft oder ungeschärft zurücknehmen und ausmustern; jeder Schritt steht im Verlauf und lässt sich mit Grund zurücknehmen.
- Neues Werkzeug „Aus dem Lager übernehmen“: Liegt es schon als Ersatzteil im Lager, kommen die Angaben von dort, und ein Stück wird ausgebucht.
- Arten und Gründe: Je Art ist wählbar, ob sie als Einzelstück, als Menge oder beides geführt wird. Dazu legst du die Lagerorte für „im Einsatz“, „stumpf“ und „außer Haus“ fest.
- Am Ersatzteil, am Lagerort und an der Anlage steht, welche Kleinteile im Einsatz sind. Neues Widget „Kleinteile nach Zustand“; Strg+K findet Kleinteile.
- Warnung „zu wenig einsatzbereit“: Je Werkzeugart schaltest du sie ein und legst fest, wie viele scharfe Stück von jedem Teil da sein sollen; am einzelnen Teil lässt sich die Zahl ändern. Sie steht in der Liste, am Teil, im Lager und im Widget, und die Zuständigen bekommen eine Nachricht. Ab Werk ist sie aus, der Mindestbestand zählt unverändert alle Teile.

### Geändert

- Lagerbewegungen aus dem Werkzeugarchiv lassen sich nicht im Lager stornieren, sondern nur am Werkzeug oder Kleinteil zurücknehmen. So bleiben Einsatz und Bestand gleich.
- Am Lagerort „im Einsatz“ bucht nur noch der Werkzeugwechsel. Weicht der Bestand dort nach einer Inventur ab, sagt ein Hinweis am Kleinteil, wie du ihn berichtigst.
- Am Terminal lassen sich Kleinteile nicht wechseln; dort steht ein Hinweis, das am PC zu tun.

## [0.82.515] – 2026-12-30

### Geändert

- Ausdruck der Startseite: Kacheln mit einer Liste zeigen auf dem Papier alle Zeilen der Kachel statt nur der sichtbaren.
- Ausdruck am PC: Zeitstrahl, Boards und Tabellen in schmalen Kacheln werden verkleinert, bis sie auf das Blatt passen; reicht das nicht, steht es über der Vorschau.
- Ausdruck: „Neue Messstelle“, das „×“ an zuständigen Personen, die Kataloge unter der Anlagenliste (Meldetexte, Stillstandsgründe, Rüsttasten) und „Einträge heute“ bei den Zeitbuchungen stehen nicht mehr auf dem Papier. Eine Auswahl in einer Tabelle steht dort als ganzer Text (z. B. „noch offen“ statt „noch of“).
- Etikettenvorschau am Handy: Breite Etiketten und Bögen sind ganz zu sehen, gedruckt wird in voller Größe.
- Terminal, Werkzeugwechsel: Ist die Laufleistung keine Zahl, sagt es schon „Weiter“ und markiert das Feld.
- Datennetz: Gilt die Anmeldung eines Servers im Tailnet nicht mehr, steht das mit dem nächsten Schritt auf der Seite, statt alle 5 Sekunden im Server-Protokoll.
- Zustellregeln: Hat der Drucker einen Auftrag sicher nicht angenommen (nicht erreichbar oder abgelehnt), heißt es „Nicht gedruckt“ und das PDH versucht es später noch einmal; „unklar“ steht nur noch da, wenn wirklich offen ist, ob gedruckt wurde.
- Fertigstellen am Terminal und am Leitstand: Wer sich mit Karte oder Kennwort anmeldet, sieht im Schritt „Zeit“ die eigenen belegten Zeiten und Lücken; bei einer nur ausgewählten Person sagt ein Hinweis, dass erst beim Speichern geprüft wird.

### Behoben

- Ausfallschutz: Die Spalte „Wege“ zeigt beim anderen Server nicht mehr die eigene Adresse; hat er die Verbindung aufgebaut, steht dort „eingehende Verbindung“.
- Verbund: Nach einem Rollentausch kommt kein falscher Alarm „Daten unsicher. Neu kopieren …“ mehr, während der Spiegel noch hochfährt.
- Ausfallschutz: Bleibt der Spiegel nach einer Wiederanbindung beim Hochfahren hängen, hilft „sudo pdh-ha rejoin“ jetzt wirklich: Der Befehl stoppt die Datenbank und kopiert sie neu vom aktiven Server.
- Verbund: Ein Server prüft unmittelbar vor der Übernahme noch einmal, ob er übernehmen darf und seine Daten aktuell sind.
- Terminal: Nach „PDH öffnen“ bleibt die Sitzung bestehen; bisher konnte sie gleich nach dem Laden der ersten Seite enden.
- Server-Protokoll: Eine abgebrochene Anfrage eines Terminals steht nicht mehr als Fehler da.
- Druckvorschau: Ein anderes Format zu wählen zählt nicht mehr als ungespeicherte Änderung der Seite.
- Drucker anlegen: Nach „Abbrechen“ bleibt die Fehlermeldung nicht mehr in der Statusleiste stehen.

### Sicherheit

- Datennetz: Der Anmeldelink für das Tailnet steht nicht mehr im Server-Protokoll.

## [0.82.514] – 2026-12-30

### Geändert

- Supportvertrag: Abschnitt „Haftung“ sagt gleich am Anfang ausdrücklich, dass der Anbieter keine Haftung übernimmt; danach stehen die Fälle, die das Gesetz davon ausnimmt.

## [0.82.513] – 2026-12-30

### Behoben

- Terminal und Anmeldeseiten über http: Direkt abgeschickte Formulare (z. B. Werkzeugwechsel speichern, Vorgang starten, Testansicht beenden) werden nicht mehr als „Anfrage von fremder Seite“ abgewiesen.
- Terminal: Die Seite „Stillstand“ lädt sich nach dem Anmelden nicht mehr ständig neu und lässt sich wieder bedienen.
- Terminal-Benutzer: Der Schalter „Werkzeugwechsel“ steht jetzt unter „Funktionen am Terminal“, und normales Speichern der Stammdaten schaltet die Funktion nicht mehr aus.
- Verbund: Die Freigabeliste für die Firewall, der Link zum anderen Server unter „Netzwerk“ und der Hinweis am Spiegelserver nennen die richtige Adresse des anderen Servers.

## [0.82.512] – 2026-12-30

### Geändert

- Ausdruck von Seiten: Ist eine Tabelle breiter als das Blatt, wird das Druckbild am PC verkleinert, statt Spalten abzuschneiden – auch bei Tabellen, die am Bildschirm in einem Kasten gerollt werden (z. B. Rollen & Berechtigungen, Messstellen). Reicht das nicht, sagt es die Vorschau.
- Ausdruck: Filterfelder im Kalender, Reiter der Betriebsmittelausgabe, leere Auswahlfelder bei Wartung und Projekt, Kästchen der Protokollliste sowie „auf-/zuklappen“ und „Verlauf“ stehen nicht mehr auf dem Papier. Die Meldungen eines Vorgangs werden vor dem Drucken geladen; gelingt das nicht, steht es auf dem Blatt, und die Vorschau bietet „Neu laden“ an.
- Ausdruck der IT-Liste und der KVP-Liste: Kategorie und Status, nach denen gefiltert ist, stehen oben in der Zeile „Filter“.
- Freigabeliste für die Firewall: Im Verbund stehen beide Server darauf; ist der andere oder seine Adresse gerade nicht bekannt, steht das dabei.
- Server-Einstellungen: „Speichern“ und „Verwerfen“ im Menüband sind grau, wenn es auf dem Reiter nichts zu speichern gibt.
- Druckerliste: Die Symbole zum Bearbeiten und Löschen haben eine Erklärung.
- Drucker: Nach dem Anlegen ist das Formular geschlossen, und „Abbrechen“ nimmt die rote Markierung weg (neuer Rahmen).
- KVP: Die Buchstaben P, D, C und A sind besser lesbar.

### Behoben

- KVP: Vorschläge lassen sich wieder durch alle Schritte führen (Bewertung beginnen, Umsetzung starten, Check, Act, Abschließen, Zurückstellen und wieder aufnehmen).
- Etikettenvorschau: Beim Tippen springt der Cursor nicht mehr in ein anderes Feld mit einer falschen Zahl zurück.
- Prüfauftrag (Labor): Die Spalte „Ergebnis“ ist wieder auf dem Ausdruck.
- Zeitbuchungen: Die Druckvorschau im Hochformat zeigt die Spalte „Dauer“.
- Drucker anlegen: Lehnt das PDH eine Angabe ab, bleiben im neuen Rahmen alle Eingaben und die Druckerart stehen, und das Feld ist markiert.
- Etiketten-Designer: Eine ungültige Breite oder Höhe wird am Feld gemeldet und nicht mehr still geändert.
- Projekt: Gibt es keine freie Aufgabe zum Zuordnen, steht das jetzt da statt „Fehler beim Laden“.
- „Endgültig löschen“ im Menüband: Der Knopf der Rückfrage heißt „Löschen“ statt „Ausführen“.
- Dateinamen von Arbeitsscheinen enthalten keine mehrfachen Leerzeichen mehr.

### Sicherheit

- Drucker: Im Verbund lehnt das PDH auch die Adressen des anderen Servers als Druckerziel ab, ebenso wenn er im Ausfallschutz mit Namen eingetragen ist, und seine IPv6-Adressen.

## [0.82.511] – 2026-12-30

### Neu
- Werkzeuge wechseln direkt an der Maschine: Am Terminal führt die Kachel „Werkzeugwechsel“ mit großen Tasten durch dieselben Schritte wie am PC. Sie wird je Terminal eingeschaltet (Funktionen am Terminal, Grundwert aus) und verlangt immer die Karte.
- Werkzeuge scannen: Der QR-Code auf dem Etikett, die Werkzeugnummer oder die eingravierte Nummer öffnet die Akte und wählt das Werkzeug im Wechsel aus.
- Etiketten für Werkzeuge mit QR-Code, Bezeichnung, Nummer und Gravur, einzeln aus der Akte, für die gefilterte Liste oder gleich nach „Mehrere anlegen“. Im Etiketten-Designer gibt es dafür die Art „Werkzeug“.
- Schärfkosten nachtragen, wenn die Rechnung später kommt: je Werkzeug oder als Rechnungsbetrag gesamt, an der Sendung, am Schärfauftrag und in der Akte. Vom Rechnungsbetrag zieht das PDH schon eingetragene Beträge ab und verteilt nur den Rest. Im Verlauf steht, wer den Betrag wann eingetragen hat und was vorher dort stand.
- Widget „Schärfkosten fehlen“ mit den Sendungen, zu denen noch ein Betrag fehlt.

### Geändert
- Kosten von Werkzeugen nimmt das PDH nur noch auf den Cent genau an; „0,004“ zählte bisher als kostenlos.
- Rückkehr vom Schärfen buchen: Das Feld heißt jetzt „Kosten dieser Rückkehr“. Darunter steht, was am Auftrag schon eingetragen ist, damit eine Rechnung bei Teilrückgaben nicht doppelt zählt.

### Behoben
- Etiketten für Teile, Lagerorte, Anlagen und IT-Geräte: Beim Druck aus dem Browser lief langer Text über sein Feld und den Rand hinaus.
- „Mehrere Werkzeuge anlegen“ zeigte bei sehr vielen Werkzeugen eine Fehlerseite, obwohl alles angelegt war. Leere Zeilen zählen jetzt nicht mehr zur Höchstzahl von 100.
- „Mehrere Werkzeuge anlegen“: Ein erneut gesendetes altes Formular führt wieder zu den Etiketten seiner eigenen Reihe.
- Werkzeugwechsel am PC: Passt eine Eingabe oder ein Scan zu keinem Werkzeug, oder zu mehreren mit derselben Gravur, bleibt das vorher gewählte nicht mehr unbemerkt ausgewählt. Von selbst gewählt wird nur, was genau passt (Nummer, Gravur oder QR-Code).

### Sicherheit
- Der Werkzeugwechsel am Terminal gilt nur für Einsatzstellen an der Anlage des Terminals und darunter; es zählen die eigenen Rechte der Person mit der Karte.

## [0.82.510] – 2026-12-30

### Neu
- Ausfallschutz: Fehlt das Netzlaufwerk länger, hält das PDH die Sicherung der Datenbank-Änderungen an, bevor der Datenträger des Servers voll ist. PDH und Spiegelung laufen weiter; vorher kommt eine Meldung mit dem freien Platz.
- Ausfallschutz: Ist das Netzlaufwerk wieder da, geht es von selbst weiter, und eine neue Grundsicherung beginnt sofort.
- Ausfallschutz: Die Karte zeigt „Lücken in der Aufzeichnung“ – Zeiten, auf die sich nicht zurückgehen lässt. Bis zur neuen Grundsicherung gilt die Sicherung nicht als in Ordnung.

### Geändert
- Ausfallschutz: Ausschalten der Sicherung startet die Datenbank nicht mehr neu.
- Ausfallschutz: Eine Meldung kommt nur noch einmal je Zustand, nicht bei jeder neuen Zahl darin.
- Wiederaufbau: `pdh-restore.sh` lehnt einen Zeitpunkt in einer Lücke ab und nennt die Sicherung für den letzten Stand davor. Reicht die Aufzeichnung nicht bis zum Zeitpunkt, bricht es gleich ab statt nach 30 Minuten.
- Ausfallschutz: Fehlt im Archiv eine Datei, bemerkt das PDH das selbst, zeigt es als Lücke und beginnt eine neue Grundsicherung.
- Ausfallschutz: Ausschalten geht auch, wenn das Netzlaufwerk gerade hängt.
- Ausfallschutz: Setzt sich ein Update selbst zurück, läuft die Sicherung der Datenbank-Änderungen auch mit der älteren Version weiter; war sie unterbrochen, zeigt die Karte es. Lässt sich das nicht sicherstellen, hält das Zurücksetzen mit einer Meldung an.
- Wiederaufbau: `pdh-restore.sh` nennt am Ende die Zeit der letzten Änderung in der Datenbank und warnt, wenn das Ende der Aufzeichnung fehlt.

### Behoben
- Ausfallschutz: Nach dem Aus- und wieder Einschalten beginnt sofort eine neue Grundsicherung; bisher fehlten bis zur Nacht unbemerkt Änderungen.
- Ausfallschutz: Bricht das Aus- oder Einschalten mittendrin ab oder ändert jemand die Datenbank-Einstellung, stellt das PDH sie selbst wieder her und meldet die Lücke.
- Wiederaufbau: `pdh-restore.sh` meldet nur noch Erfolg, wenn wirklich die wiederhergestellte Datenbank antwortet.
- Ausfallschutz mit zwei Servern: Eine ausgeschaltete Sicherung lief nach einem Rollentausch auf dem anderen Server weiter.

### Sicherheit
- Ausfallschutz: Der Update-Agent überträgt und löscht im Zwischenspeicher nur noch echte Datenbank-Dateien und folgt keinen Verknüpfungen.

## [0.82.509] – 2026-12-30

### Neu
- Kennwort-Tresor im Ausfallschutz-Verbund: Der Tresor läuft nur auf dem aktiven Server und zieht beim Wechsel mit um. Der andere Server lädt Programm, Einstellungen und Dateien vorher und meldet auf der Karte, ob er bereit ist.
- Kennwort-Tresor: Beide Server sichern jede Nacht für sich. Mit der Sicherung aufs Netzlaufwerk gehen auch die Dateien des Tresors außer Haus, und der Wiederaufbau eines Servers bringt sie zurück. Danach melden sich alle am Tresor einmal neu an.
- Kennwort-Tresor: Fehlt in einer Sicherung zu Anhängen die Datei, steht in der Auswahl „unvollständig“.
- Kennwort-Tresor: Nach einem Serverwechsel prüft das PDH, ob Einstellungen und Anhänge vollständig sind, und meldet, was fehlt.

### Geändert
- Der Ausfallschutz lässt sich jetzt auch einrichten, wenn auf dem ersten Server schon ein Kennwort-Tresor läuft. Ein zweiter Server mit eigenem Tresor wird weiter abgelehnt.
- Kennwort-Tresor: Eine neue Version wird im Verbund erst eingespielt, wenn sie auch auf dem anderen Server bereitliegt.
- Kennwort-Tresor: Lässt sich der Dienst beim Abschalten nicht stoppen, versucht es das PDH von selbst weiter; ein hängender Auftrag wird gemeldet.

### Behoben
- Kennwort-Tresor: Ein beim Zurückspielen weggestellter Stand wird gesichert, bevor ihn ein neuer Versuch ersetzt.

## [0.82.508] – 2026-12-29

### Geändert

- Ausdruck von Listen und Seiten: Knöpfe, Reiter, Filter und leere Eingabeformulare stehen nicht mehr auf dem Papier; wonach gefiltert ist (auch über Links), steht als Zeile oben. Gespeicherte Angaben werden immer gedruckt.
- Druckvorschau: Eine ungültige Anzahl (0, leer, zu groß, 2,5) wird am Feld gemeldet und nicht mehr still geändert; Drucken und Speichern bleiben so lange gesperrt.
- Druckmeldungen nennen die Ursache auf Deutsch, und „Bitte am Drucker nachsehen“ steht nur noch da, wenn etwas gesendet worden sein kann. Übernimmt ein Netzwerkdrucker die Angaben eines Auftrags nicht, steht dabei, dass die Anzahl zu prüfen ist.
- Kanban: Die Meldung nach dem Senden zählt Karten statt Etiketten.

### Behoben

- Drucker lassen sich wieder anlegen (Netzwerk, Zebra und Dymo).
- Druckvorschau kleiner Seiten: Manchmal zeigte sie die Bildschirmansicht statt des Druckbilds.
- Kanban-Vorschau am Handy: Der linke Rand der Karten ist wieder zu sehen; die Auswahl „Lagerort wählen“ bleibt am Tablet im Bild.
- Gespeicherte PDF heißen, wie der Server sie ausgibt: Das Original des Inventurprotokolls heißt nicht mehr „Kopie“, das Laborprotokoll heißt „Prüfprotokoll“.
- Laborprotokoll: Nach der Zurück-Taste entsteht keine zweite gleiche Datei mehr am Auftrag. Liegt dort schon ein älteres Protokoll, fragt das PDH vor dem Ablegen nach.
- Schichtplan: Der Ausdruck im Hochformat zeigt wieder alle sieben Tage.
- Lagerort ohne Namen wird abgelehnt.
- KVP: Die Wirksamkeitsprüfung lässt sich wieder speichern.
- Projekte: Meilensteine lassen sich wieder nach oben und unten verschieben.
- Druckerliste: Die Marken „Standard“ und „aus“ sind besser lesbar.

### Sicherheit

- Drucker: Die Adressen des Servers selbst, auch die im Firmennetz, werden jetzt bei allen Netzwerkdruckern und bei Zebra abgelehnt.

## [0.82.507] – 2026-12-29

### Neu
- Internetzugang (Server-Einstellungen, neue Oberfläche): „Jetzt prüfen“ zeigt je Ziel, ob die Firewall es durchlässt, sperrt oder die Verschlüsselung aufbricht, und nennt den nächsten Schritt.
- Internetzugang: Freigabeliste zum Drucken für den Betreuer der Firewall, mit Zielen, Ports, der Bitte, diese Ziele nicht aufzubrechen, und den offenen Fragen.
- Internetzugang: Das Stammzertifikat der Firewall lässt sich für den ganzen Server eintragen. Ohne Bestätigung innerhalb von 5 Minuten stellt der Server den alten Stand selbst wieder her; im Verbund geht das Eintragen noch nicht.
- Notausgang am Server: `sudo pdh-internet zurueck` nimmt die letzte Änderung zurück, `sudo pdh-internet aus` entfernt alles, was das PDH dort eingetragen hat – auch ohne laufendes PDH.
- Widget „Internetzugang“ mit Ablauf der Zertifikate, letzter Prüfung und wartender Änderung.

### Sicherheit
- Stammzertifikate trägt nur ein Administrator mit dem Recht „Server-Einstellungen“ ohne Abteilungsgrenze ein, nach Vergleich des Fingerabdrucks und mit eigenem Kennwort. Vor dem Ablauf kommt 60, 30 und 7 Tage vorher eine Nachricht.
- Trägt jemand ein Stammzertifikat ein oder entfernt es, bekommen alle Administratoren eine Nachricht mit Name und Fingerabdruck.
- Solange eine Änderung am Internetzugang auf Bestätigung wartet, starten Updates, Sicherungen und Einrichtungen nicht – und umgekehrt.

## [0.82.506] – 2026-12-29

### Geändert

- Zeitbuchungen: „Zu bestätigen“ und „Text nachtragen“ stehen jetzt ganz oben vor dem Filter, damit du sie auch am Handy sofort siehst.
- Rückfragen vor dem endgültigen Löschen nennen überall den Namen, und der Knopf heißt „Löschen“.
- IT-Löschungen: Aufgehobene Vormerkungen heißen „aufgehoben“, Aufträge ohne Löschung sind nicht mehr grün „fertig“, und das Datum lautet „frühestens am …“. Was später mit dem Gerät geschah, sieht nur, wer es heute verwalten darf.
- Update-Prüfung: Liegt auf GitHub nur ein neuerer Zwischenstand derselben Version, steht dort „Keine neue Version“ statt „Update verfügbar“.
- Werkzeugliste und Einsatzstellen erscheinen am Handy als Karten mit Beschriftung.
- Schmale Etiketten für Ersatzteile zeigen den Lagerplatz in der Hauptzeile bei Bedarf zweizeilig statt gekürzt, soweit Platz ist (etwa 29 × 62 mm); unveränderte mitgelieferte Vorlagen ziehen beim Update nach.

### Behoben

- Rote, grüne und gelbe Knöpfe sind im Stil Fluent wieder gut lesbar, ebenso die Marken auf der Seite „Ausfallschutz“.
- Projekt-Zeitstrahl: Ein Doppelklick auf einen Balken öffnet das Fenster zum Bearbeiten, ein Klick weiterhin die Aufgabe; die Auswahlfelder darin sind in deiner Sprache.
- Wird beim Speichern nur ein Teil angenommen, steht die Meldung sichtbar auf der Seite, und die Statusleiste nennt den Abschnitt.
- Der Link auf ein gelöschtes IT-Asset führt nicht mehr wortlos zur Liste, sondern sagt, dass es das Gerät nicht mehr gibt.
- Schnittstelle: Unbekannte Anlagentypen, Wartungsarten und Zeitarten werden mit klarem Satz abgelehnt, und fehlende Pflichtangaben nennen das Feld.
- Kostenstellen und Tätigkeiten: Wird eine Eingabe abgelehnt, bleibt das Formular offen und springt zum Feld.
- Designer: Zwei rasche Klicks auf „Vorschau“ melden keinen Fehler mehr, und eine ungültige Zahl bekommt einen Hinweis, statt still geändert zu werden.
- Nach „Text nachtragen“ stimmt die Zeile in der Liste sofort, ohne die Seite neu zu laden.
- Etiketten halten „sch“, „ch“ und „ck“ beim Trennen zusammen, auch in Großbuchstaben.

## [0.82.505] – 2026-12-29

### Neu
- Kennwort-Tresor (Server-Einstellungen → Kennwort-Tresor, ab Werk aus): Das PDH richtet auf dem eigenen Server einen Tresor-Dienst (Vaultwarden) für Apps und Browser-Erweiterungen ein, aktualisiert und sichert ihn und schaltet ihn ab, ohne Daten zu löschen.
- Kennwort-Tresor: Startet eine neue Version nicht, setzt der Server Programm und Daten von selbst auf den Stand davor zurück; Sicherungen lassen sich auf der Karte zurückspielen.
- Kennwort-Tresor: Eine neue Version, eine fehlgeschlagene Sicherung oder ein stehender Dienst werden den Bereichsadministratoren gemeldet.
- Kennwort-Tresor: Ein laufender Auftrag übersteht den Neustart des Update-Agenten; PDH-Update und Tresor-Auftrag warten aufeinander.
- Kennwort-Tresor: Die Sicherungen liegen nur auf demselben Server, gehören nicht zur Datensicherung des PDH und sind als Datei nicht verschlüsselt – Karte und Handbuch weisen darauf hin.
- Im Ausfallschutz-Verbund lässt sich der Kennwort-Tresor noch nicht einschalten; ein Server mit Tresor lässt sich keinem Verbund hinzufügen.

### Sicherheit
- Kennwort-Tresor: Jede Version wird vor dem Einspielen auf Herkunft und Prüfsummen geprüft; die Verwaltungsseite des Dienstes ist von außen gesperrt, und das PDH prüft das täglich – ist sie doch erreichbar, schließt es den Zugang oder stoppt den Dienst und meldet das nachgemessene Ergebnis.
- Neue Rechte in der Gruppe „Dienste“: Kennwort-Tresor nutzen (ab Werk niemand), ansehen, verwalten und Bereichsadministrator (ab Werk nur Administrator); ohne zweiten Faktor sind alle vier gesperrt.

## [0.82.504] – 2026-12-29

### Neu
- SNMP: Im Zugangsprofil lässt sich wählen, womit ein Gerät arbeitet – SNMP v1, v2c oder v3 ohne Anmeldung, mit Anmeldung oder mit Anmeldung und Verschlüsselung. Das Formular zeigt nur die Felder der gewählten Art; vorhandene Profile bleiben unverändert.
- SNMP: Für alte v3-Geräte gibt es auch die Verfahren MD5 und DES.

### Geändert
- SNMP: Lehnt das PDH eine Eingabe im Zugangsprofil oder in der Geräteliste ab, springt es zu dem Feld.
- SNMP: Antwortet ein Gerät nur langsam oder gibt es keine Angaben frei, sagt „Prüfen“ das deutlich. Von einem langsamen Gerät übernimmt das PDH, was es lesen konnte. Kann ein Gerät einen Wert nicht senden, weil er zu groß für eine Antwort ist, steht auch das da.
- SNMP: Hat jemand ein Zugangsprofil geändert, während ein Formular offen war, speichert das PDH die alten Eingaben nicht mehr darüber, sondern zeigt den aktuellen Stand.

### Behoben
- Server-Einstellungen: Lehnt das PDH eine Eingabe beim Speichern über das Menüband ab, steht der Grund wieder lesbar in der Statusleiste statt mit Zeichen wie „%20“.

### Sicherheit
- SNMP: Bei v1 und v2c geht die Community unverschlüsselt an die Adresse des Geräts. Ein solches Profil zuweisen und Adresse oder Port eines solchen Geräts ändern darf deshalb nur, wer das Recht „SNMP-Zugangsprofile verwalten“ hat; sehen, prüfen und alles andere bleibt wie bisher.
- SNMP: Wer ein benutztes v3-Profil auf v1 oder v2c umstellt, sieht vorher die Adressen aller betroffenen Geräte und muss sie bestätigen.
- SNMP: Unsichere Arten und Verfahren tragen einen Warnhinweis; empfohlen und voreingestellt bleibt v3 mit Anmeldung und Verschlüsselung. Die Community von v1 und v2c wird verschlüsselt gespeichert, nie angezeigt und bei einer Testkopie entfernt.

## [0.82.503] – 2026-12-29

### Neu
- Druckvorschau überall: Listen, Berichte, Protokolle, Scheine, Etiketten und Kanban-Karten erscheinen erst auf dem Bildschirm. Gedruckt wird mit „Drucken“, verworfen mit „Abbrechen“ oder der Taste Esc.
- Auch PDF-Dateien öffnen zuerst in der Vorschau. Dort wählst du „Als PDF speichern“, „Drucken“ oder „Abbrechen“; abgelegt oder vermerkt wird erst danach.
- In der Vorschau sind Drucker, Anzahl, Vorlage und Format wählbar, soweit es sie für den Ausdruck gibt; das Bild passt sich an. Vorgewählt ist der eingerichtete Standarddrucker, sonst „Dieses Gerät“.
- PDF-Unterlagen und Kanban-Karten lassen sich direkt an einen eingerichteten Netzwerkdrucker senden (eigenes Recht), Etiketten und Kanban-Karten auch als PDF speichern.
- Kommt beim Drucken keine Antwort, fragt die Vorschau nach, was aus dem Auftrag geworden ist; neu gesendet wird nur mit „Erneut drucken“. Ein Auftrag, der nicht angekommen ist, lässt sich verwerfen.
- Dymo: Die Vorschau zählt mit und druckt nach einer Unterbrechung auf Wunsch nur den Rest. Ist unklar, ob ein Etikett noch gedruckt wurde, fragt sie danach, statt es doppelt zu drucken.
- Mehrere Protokolle druckst du zusammen aus einer Vorschau; als ZIP gibt es sie weiterhin.

### Geändert
- Etiketten und Kanban-Karten: statt „Drucken“ und „Direkt drucken“ gibt es eine Leiste mit der Wahl des Druckers. Bei Zebra und DYMO zeigt das Bild das Etikett so, wie es im Drucker liegt.
- Laborprotokoll und nachträgliches Inventurprotokoll: Die Taste öffnet die Vorschau, abgelegt wird erst mit „Am Auftrag ablegen“ bzw. „Protokoll ablegen“. Bis dahin trägt jeder Ausdruck den Aufdruck „Entwurf“.

### Behoben
- Ein Druckauftrag wird genau einmal gesendet, auch bei Doppelklick, Zurück-Taste oder schlechter Verbindung.
- Ansehen zählt nicht mehr als Drucken: Der Verwendungsvermerk einer Vorlage und das Original eines Inventurprotokolls entstehen erst beim Drucken oder Speichern.
- Schaltflächen in den Zeilen einer Liste („Zuweisen“, „Fertigstellen“) werden nicht mehr mitgedruckt.

### Sicherheit
- Neues Recht „PDF-Unterlagen und Kanban-Karten an Netzwerkdrucker senden“: ab Werk nur für Administratoren, Manager und Techniker, soweit sie Drucker benutzen dürfen. Andere Rollen, auch selbst angelegte, können Kanban-Karten am Netzwerkdrucker erst wieder drucken, wenn sie dieses Recht bekommen. Alle anderen drucken über das eigene Gerät oder speichern die PDF; Etiketten bleiben beim Recht „Direkt auf Drucker drucken“.
- Ein einzelnes Protokoll drucken oder speichern (auch als Word oder Excel) darf nur noch, wer „Formulare drucken“ hat oder für das Protokoll verantwortlich ist; ansehen geht weiterhin ohne dieses Recht.

## [0.82.502] – 2026-12-29

### Geändert

- Sehr kurze Buchungen und Anteile zeigen „unter 1 min“; in Summen zählt eine kurze Buchung weiterhin als eine Minute.
- Werkzeug- und Auftragslisten erscheinen am Handy als Karten mit Beschriftung, auch bei „Einsätze“, „Schärfungen“ und „Buchungen“.
- Rückfragen beim Löschen nennen den Namen des Eintrags, z. B. bei Aufgaben, Wartungen, Projekten, Dokumenten und Werkzeugen.
- Schnittstelle für Aufgaben: Ein leer mitgesendeter Beginn (`start_date`) entfernt jetzt den Beginn; ein weggelassenes Feld bleibt, wie es ist.
- Farbige Marken und Hinweise sind in allen Farbschemata besser lesbar.

### Behoben

- Ein leerer Titel oder eine andere fehlende Pflichtangabe wird nicht mehr still verworfen und als gespeichert gemeldet: Das PDH nennt das Feld und springt hin, auch die Schnittstelle meldet einen Fehler.
- Beim Schärfen und bei betrieblichen Pflichten springt eine abgelehnte Eingabe zum betroffenen Feld.
- Wer eine Aufgabe im Zeitplan des Projekts bearbeitet, verliert ihre Beschreibung nicht mehr.
- Wer eine Eingabe auf den alten Wert zurücktippt, hat keine offene Änderung mehr.
- Der Hinweis zur Zwei-Faktor-Anmeldung verdeckt keine Knöpfe mehr.
- Im Assistenten „Fertigstellen“ verschwindet der Hinweis, sobald mit „Alle geschärft“ alles ausgefüllt ist, und „Fertig“ stößt nicht mehr an den Rand.
- Der Reiter „Werkzeuge“ an der Firma und am Lagerort zählt auch laufende Sendungen mit.
- Der Lieferschein nennt keine Freigabe mehr, wenn niemand die Vorlage freigegeben hat.
- Im Ausdruck des Rechtskatasters steht bei betrieblichen Pflichten am Handy „Abteilung und Frist“ statt „Anlagen“.
- Beim Wiederherstellen mitgelieferter Vorlagen steht ehrlich dabei, wenn sich nicht mehr feststellen lässt, ob eine Vorlage gelöscht oder nie angelegt wurde.
- Scheitert beim Speichern ein Abschnitt, werden die schon gespeicherten beim nächsten Versuch nicht noch einmal gesendet; die Meldung nennt sie.
- Ein IT-Gerät, das inzwischen gelöscht wurde, meldet beim Statuswechsel nicht mehr „gespeichert“.

## [0.82.501] – 2026-12-29

### Neu
- IT-Assets samt ihren Tickets, Störungen, Aufgaben und Wartungen löschen: ein Gerät, mehrere angekreuzte oder alle gefilterten. Eine Übersicht zeigt vorher, was gelöscht wird, was ins Archiv geht und was bleibt.
- IT-Assets zum Löschen vormerken: Nach 30 Tagen löscht das PDH sie von selbst, mit Bescheid 7 Tage und mindestens 24 Stunden vorher. Aufheben geht bis zuletzt.
- Seite „IT: Löschungen“ mit vorgemerkten Geräten und Protokoll, dazu das Widget „IT: Löschungen“ für das Dashboard.
- Netz-Abgleich: Gelöschte Geräte legt er nicht wieder an, bis jemand sie unter „Gelöschte Geräte“ wieder zulässt – auch von Hand angelegte mit bekannter MAC-Adresse.

### Geändert
- Gebuchte Zeiten bleiben nach dem Löschen eines IT-Assets bei der Person und in der Auswertung, mit dem Vermerk „gelöschtes IT-Asset“ und dessen Namen.
- Vorgänge mit Lagerbuchung, abgegebenem Formular, ausgefüllten Prüfpunkten, Protokoll oder einer PDF- oder Office-Datei werden dabei abgeschlossen und archiviert; Vorgänge anderer Anlagen, Projekte, Stillstände oder Wartungspläne und solche, die mit einem bleibenden Vorgang verknüpft sind, bleiben.

### Sicherheit
- IT-Assets löscht nur der Bereichsadministrator IT, mit Grund und Kennwort; vor größeren und allen automatischen Löschungen legt das PDH eine Sicherung an und löscht ohne sie nichts.
- Gelöscht wird nur, was die bestätigte Übersicht gezeigt hat: Ändert sich danach ein Vorgang, ein verknüpfter Vorgang, eine Datei oder eine Zeit, bleibt das Gerät stehen. Eine Vormerkung muss dann neu bestätigt werden, auch wenn das Gerät die Anlage oder Abteilung wechselt.
- Den Text einer Buchung auf einen gelöschten Vorgang sieht nur, wer den Vorgang sehen durfte; den Namen des Geräts nur, wer IT-Assets an dessen Anlage ansehen darf.

## [0.82.500] – 2026-12-29

### Behoben
- Update: Startet das PDH oder der Server während des Bauens oder im Countdown neu, läuft es mit der bisherigen Version weiter. Die neue Version wird erst nach der Rückfallkopie der Datenbank eingesetzt.
- Update: Nach einem Stromausfall macht das Update an der richtigen Stelle weiter; die Rückfallkopie wird dabei neu angelegt.
- Update: Lässt sich die neue Version nicht einsetzen, läuft sofort wieder die bisherige. Die Datenbank bleibt dann unberührt.
- Zurücksetzen: Das bisherige Programm kommt jetzt vor der Datenbank zurück. Lässt es sich nicht wieder einsetzen, bleibt auch die Datenbank unverändert, und die Meldung sagt, was zu prüfen ist.
- Update: Fällt der Server beim Abschluss länger aus, führt das PDH das Update danach zu Ende, statt eine gesunde neue Version zurückzusetzen.
- Update: Führt das PDH gerade selbst ein Update aus, lehnen `install_update.sh` und `install-update-agent.sh` einen Aufruf von Hand ab.
- Update: `install_update.sh --rollback` von Hand sagt jetzt deutlich, dass nur das Programm zurückgedreht wird, nicht die Datenbank.
- Beim Update **auf** diese Version gilt noch der alte Ablauf: Startet der Server dabei während des Countdowns neu, kann die neue Version schon vor der Rückfallkopie starten. Der Schutz wirkt ab dem nächsten Update.
- Meldet das nächste Update „Der laufende Update-Agent ist aelter als dieses Skript“, einmal auf dem Server `sudo systemctl restart pdh-update-agent` ausführen und das Update wiederholen.

## [0.82.499] – 2026-12-29

### Neu
- Etiketten-Designer: „Verkleinern bis“ legt je Feld die kleinste Schrift fest – lange Texte brechen um und werden bis dahin kleiner, statt abgeschnitten zu werden. Ein Feld darf jetzt bis zu acht Zeilen haben.

### Geändert
- Mitgelieferte Etiketten und Kanban-Karten sind neu aufgeteilt: mehr Zeilen, größere Schrift, wo Platz ist, und etwas mehr Abstand zum QR-Code. Unveränderte mitgelieferte Vorlagen bekommen die neue Gestaltung beim Update als neue Revision, auch wenn sie als Standard gesetzt sind; geänderte, umbenannte und gelöschte bleiben, wie sie sind.
- Etikett 62 × 50 mm: Der QR-Code ist kleiner als bisher, weil daneben kaum Platz für den Text blieb.
- Der Druck ohne eigene Vorlage sieht im Browser, als PDF, auf Zebra und auf DYMO jetzt gleich aus.

### Behoben
- Mitgelieferte Etiketten und Kanban-Karten schneiden Text nicht mehr mitten im Buchstaben ab: Er bricht um, wird bis zu einer lesbaren Größe kleiner und endet erst dann mit „…“. Teile-, Serien- und Inventarnummern stehen vollständig da. Eine Zahl wird nie zerschnitten: Bei Mengen fällt zuerst die Einheit weg, und passt die Zahl gar nicht, steht dort „…“.
- Druck querformatiger Etiketten auf einem Netzwerkdrucker: Die Seite lag hochkant und der Text neben dem QR-Code fehlte. Jetzt hat sie die Größe des Etiketts.
- Die Zeichenfläche des Etiketten-Designers zeigt bei diesen Feldern denselben Umbruch wie der Druck.

## [0.82.498] – 2026-12-29

### Neu
- PDH-App: Ein Telefon kann einem Team gehören (Team-Gerät). In der App wird gewählt, wer dabei ist; Zeiten und Eintragungen gelten dann für alle Gewählten, ohne dass jede Person einzeln bestätigt. Es gilt nur, was alle Gewählten dürfen; Unterschriften und Chat-Nachrichten bleiben persönlich. Ab Werk ausgeschaltet, einzuschalten unter „App-Geräte“ (ab App-Version 1.6).
- Zeitbuchungen: Den Text zu einer Zeit vom Team-Gerät trägt jede Person selbst nach. Oben auf der Seite steht dafür die Karte „Text nachtragen“, in der Liste „Text fehlt noch“. Die Zeit zählt schon vorher. In der App lässt sich stattdessen ein Text für alle eingeben.

## [0.82.497] – 2026-12-29

### Neu
- Werkzeuge: Stumpfe Werkzeuge gibst du jetzt gesammelt zum Schärfen – im Haus als Aufgabe mit Zuständigen, Termin und Arbeitszeit oder als Sendung an einen Schärfdienst.
- Werkzeuge: Beim Fertigstellen eines Schärfauftrags fragt der Assistent je Werkzeug nach dem Ergebnis; „Alle geschärft“ füllt alles auf einmal aus.
- Werkzeuge: Die Rückkehr einer Sendung lässt sich in Teilen buchen, mit Kosten je Werkzeug oder als Gesamtbetrag.
- Werkzeuge: Zu jeder Sendung gibt es einen Lieferschein als PDF, mit mitgelieferten Vorlagen im Hoch- und Querformat.
- Werkzeuge: Je Art lässt sich einstellen, ab wie vielen wartenden Werkzeugen ein Schärfauftrag von selbst entsteht; ab Werk ist das aus.
- Werkzeuge: Ist eine Sendung überfällig, bekommt die Person, die sie verschickt hat, einmal eine Nachricht.
- Werkzeuge: Die Akte zeigt im Reiter „Buchungen“ Aufträge, Sendungen und Arbeitszeit; an der Anlage stehen die Schärfkosten.
- Verzeichnis: Firmen lassen sich als „Schärfdienst“ kennzeichnen und zeigen ihre Sendungen.
- Neues Widget „Werkzeuge beim Schärfen“ mit überfälligen Rückkehren und fehlenden Ergebnissen zuerst.
- Rechtskataster: Betriebliche Pflichten ohne Anlage, zum Beispiel Unterweisung, Meldung oder Gefährdungsbeurteilung, mit eigener Frist, Zuständigen und freiwilliger Abteilung.
- „Erledigt“ an einer betrieblichen Pflicht speichert Tag, Person, Notiz und Nachweisdatei und setzt die nächste Frist; Dateien lassen sich nachreichen.
- Das PDH erinnert die Zuständigen vor der Frist und noch einmal, wenn sie abgelaufen ist.
- Zwei neue Vorschläge mit Quelle: Unterweisung zu Arbeitsmitteln (BetrSichV § 12) und zu wassergefährdenden Stoffen (AwSV § 44).
- Dashboard: Widget „Betriebliche Pflichten“; das Widget „Rechtskataster“ zeigt fällige betriebliche Pflichten zuerst.
- Aufgaben und Projekte lassen sich im Menüband endgültig löschen (nur Bereichsadministrator); die Rückfrage beim Projekt nennt, was mitgelöscht wird und was bleibt.
- Design-Arbeitsplatz: Gelöschte mitgelieferte Vorlagen (Etiketten und Formulare) lassen sich mit „Mitgelieferte Vorlagen wiederherstellen“ zurückholen; Vorhandenes bleibt unverändert.
- Werkzeuge: Beim Anlegen lässt sich ein fehlender Lagerort mit „+“ gleich neu anlegen.
- Projekte: Der Status lässt sich im Menüband ändern; der Wechsel steht in der Historie.

### Geändert
- Werkzeuge: Ein Werkzeug, das beim Schärfen ist, wird über das Ergebnis des Auftrags ausgemustert und nicht mehr über die eigene Akte.
- Druck und CSV des Rechtskatasters enthalten die betrieblichen Pflichten mit Abteilung und Stand der Frist.
- Eine Vorschrift mit Nachweisen und eine Abteilung mit betrieblichen Pflichten lassen sich nicht mehr löschen; die Meldung nennt Zahl und Weg.
- Nächste Frist einer Prüfpflicht: Gibt es den Tag im Zielmonat nicht, gilt dessen letzter (31. August plus 6 Monate ist der 28. Februar statt Anfang März). Bestehende Termine bleiben.
- Rechtskataster: Wird eine vorhandene Prüfpflicht mit längerem Abstand zugeordnet, als die Pflicht verlangt, warnt das PDH mit beiden Abständen und verlangt eine Bestätigung.
- ESPPDH: Die Rückfrage beim Löschen eines Geräts nennt, wie viele Zuordnungen und Messstellen stehen bleiben und wo.
- ESPPDH: Die Einkaufsliste nennt den Bürdenwiderstand nur noch, wenn der gewählte Stromwandler ihn braucht.
- Projekte mit gebuchter oder laufender Zeit lassen sich nicht löschen, auch nicht über die Schnittstelle; das PDH nennt den Grund.
- Werkzeuge: Neue und frisch geschärfte Werkzeuge stehen bei 0 statt „Stand unbekannt“, Altbestand ohne Laufleistung bleibt offen; mehr Betriebsstunden als seit dem Einbau vergangen sind ergeben einen Hinweis.
- Werkzeuge: Das Widget wird erst rot, wenn ein Wechsel fällig ist, „bald fällig“ ist gelb; stillgelegte Einsatzstellen bieten kein „Wechseln“ mehr an.
- „Speichern“ und „Abbrechen“ im Menüband eines Vorgangs sind erst aktiv, wenn etwas geändert wurde.
- Gebuchte Zeiten unter einer Minute heißen „unter 1 min“ statt „0min“.
- Zeitplan für Protokolle: Zur gewählten Protokollart stehen nur noch passende Bereiche und Zeiträume zur Wahl.
- SSH im Verbund: Die Karte sagt klarer, was schon geht (eigenes Netz, Schlüssel für beide Server) und was noch kommt (befristeter Zugang von außen).

### Behoben
- Werkzeuge: Wer beim Zurücknehmen eines Ausbaus schon denselben Wert als Endstand nachgetragen hatte, verliert diese Angabe nicht mehr.
- Abteilungen & Gruppen: Lässt sich etwas nicht speichern oder löschen, steht dort kein technischer Datenbanktext mehr.
- Pflicht auf Anlagen anwenden: Wird eine Prüfpflicht nach der Vorschau umbenannt, ordnet das PDH sie nicht mehr zu, sondern meldet es.
- Lehnt das PDH eine Eingabe ab, steht der Grund jetzt in der Statusleiste, und die Seite springt zum betroffenen Feld, zum Beispiel bei einer neuen Vorschrift ohne Link.
- IT-Geräte: Ungültige IP-Adressen wie „999.1.1“ werden abgelehnt, auch über die Schnittstelle; schon gespeicherte alte Angaben verhindern das Speichern anderer Felder nicht.
- Rechtskataster: Der alte Grund verschwindet nach „gilt für uns“, und Druckseite und Prüfpflichten passen auf das Handy.
- ESPPDH: Der Reiter „Messwerte“ an der Anlage nennt die vorhandenen Messstellen, statt „keine Messgrößen“ zu melden.
- Archivierte statt gelöschte Aufträge melden das jetzt auch so, statt „Gelöscht.“ anzuzeigen.
- Etikettenvorschau: Hinweise nennen das Feld beim Namen („Serien-Nr.“) statt mit seiner internen Kennung.
- Designer: Die Objektliste zeigt lesbare Namen, und „Speichern“ steht nur noch einmal im Menüband.
- Chat: Hervorhebungen erscheinen fett statt mit Sternchen.
- Der Hinweis auf die Zwei-Faktor-Anmeldung verdeckt am Handy und Tablet keine Inhalte mehr.
- Dashboard am Handy und Tablet: Die Leiste mit „Speichern“ und das Angebot „Neu im PDH?“ verdecken keine Inhalte mehr.
- Werkzeuge: Auswahl „Zustand“, Spalte „Schärfungen“ und die Felder beim Schärfen sind auch auf schmalen Bildschirmen ganz zu sehen.

### Sicherheit
- Werkzeuge: Schärfkosten sieht nur noch, wer an dem Werkzeug schärfen oder es pflegen darf.
- Aufgaben: Die Aufgabe eines Schärfauftrags löscht nur, wer an allen Werkzeugen ohne Ergebnis schärfen darf.
- Betriebliche Pflichten sehen nur Personen mit dem Recht in der Abteilung und die Zuständigen; Nachweise lassen sich weder ändern noch löschen und nur über die Pflicht herunterladen.

## [0.82.496] – 2026-12-29

### Neu
- Skript „pdh-ip-wechsel.sh“: Ein Einzelserver zieht mit einem Befehl in ein anderes Netz um; Adresse, nginx, Nextcloud und Firewall werden zusammen angepasst, und ohne Bestätigung kommt die alte Adresse von selbst zurück.
- Firewall des Servers: Das Skript gibt alle unter „Netzwerk“ eingetragenen VLANs automatisch frei, Gastnetze nur auf Wunsch; nach einem neuen VLAN genügt „--vlans“.

## [0.82.495] – 2026-12-29

### Behoben
- Update: Startet das PDH neu, während die neue Version noch gebaut wird, läuft es jetzt mit der bisherigen Version weiter. Bisher brach der Start ab, bis die neue Version fertig war.
- Update: Die bisherige Version führt in dieser Zeit keine Datenbank-Änderungen der neuen Version mehr aus.
- Beim Update **auf** diese Version kann das ein letztes Mal auftreten: Startet das PDH dabei von selbst neu, ist es bis zum Ende des Updates nicht erreichbar.
- Verbund: Der wartende Server startet nicht mehr alle 35 Sekunden neu, wenn der aktive Server schon aktualisiert ist und er selbst noch die alte Version hat.
- Verbund: Kann der wartende Server den Stand der Datenbank nicht lesen, bleibt die Anmeldung dort eingeschränkt, bis die Prüfung gelingt.
- Update: Lässt sich nicht feststellen, ob Datenbank-Änderungen anstehen, bricht der Start mit einer Meldung ab. Bisher liefen sie dann ohne Sicherung.
- Lässt sich die Anmeldeseite nicht aufbauen, erscheint ein verständlicher Hinweis statt einer leeren Seite.

## [0.82.494] – 2026-12-29

### Neu
- PDH-App: Ersatzteile lassen sich in der App je Lagerort ansehen, suchen und buchen (ab App-Version 1.5); fällt die Verbindung aus, wird trotzdem nur einmal gebucht.
- PDH-App: Beim Beenden eines Vorgangs führt derselbe Assistent wie im Browser durch Material, Zeit, Mitwirkende, Kommentar und Abschluss.
- PDH-App: Zeiten von Hand eintragen, zurücknehmen und Vorschläge bestätigen, aufgebaut wie im Browser.
- PDH-App: Schichtplan der Woche ansehen sowie Chat lesen und schreiben; es gelten dieselben Rechte wie im Browser.

## [0.82.493] – 2026-12-29

### Neu
- PDH-App: Der Server liefert Anlagen und Betriebsmittel mit Stammdaten, Prüfungen und gespeicherten Dokumenten zum Nachschlagen an die App (ab App-Version 1.4).
- PDH-App: Freigegebene Dokumente der Managementsysteme und Ersatzteile mit Bestand je Lagerort lassen sich in der App lesen; es gelten dieselben Rechte wie im Browser.

## [0.82.492] – 2026-12-29

### Neu
- SSH im Verbund: Die Karte „SSH-Zugang über Cloudflare“ zeigt je Server Rolle, SSH-Dienst, Schlüssel und Host-Fingerabdruck und nennt fertige Zeilen für `known_hosts`.
- Schlüssel für den SSH-Zugang werden im Verbund an beiden Servern eingetragen und entfernt; ist der andere Server gerade aus, holt das PDH es nach.
- Dashboard: Widget „Server-Zugänge“ mit SSH-Zugang, Schlüsseln je Server und offenen Terminals im Browser.

### Geändert
- Vor einem Rollentausch und einem Verbund-Update weist das PDH darauf hin, dass der SSH-Zugang geschlossen wird und offene Terminals im Browser abbrechen.

### Behoben
- „Rollen tauschen“: Die Rückfrage nennt jetzt, ob neue Dateien vorher noch abgeglichen werden, statt immer vor fehlenden Anhängen zu warnen.
- Nach einem Rollentausch hieß es, der SSH-Schlüssel sei „von Hand entfernt“; jetzt steht dort, dass er nur am anderen Server eingetragen ist.

### Sicherheit
- Der SSH-Zugang über Cloudflare schließt bei jedem Rollentausch; antwortet Cloudflare nicht, versucht es das PDH jede Minute, warnt und schaltet bis dahin nichts frei.
- Nach einem Rollentausch löscht das PDH bei Cloudflare nur, was eindeutig von ihm stammt; Unklares meldet die Karte rot.
- Steht ein entfernter SSH-Schlüssel am anderen Server vielleicht noch, warnt die Karte und nennt den Befehl zum Entfernen von Hand.

## [0.82.491] – 2026-12-29

### Neu
- ESPPDH: „Aus Vorlage“ legt ein Messgerät Schritt für Schritt an – für Energie, vorhandene Zähler, „Maschine läuft oder steht“ und Stückzahl, samt Zuordnungen und Messstellen.
- ESPPDH-Vorlagen: Einkaufsliste zum Drucken und Anschlussbild; das Bild erscheint erst, wenn der Hinweis auf elektrische Gefahr bestätigt ist.
- ESPPDH: Die Karte „Inbetriebnahme“ zeigt am Gerät, welcher Schritt noch fehlt.
- ESPPDH: Geräte aus einer Vorlage haben eine Ampel mit eigenen Grenzen – am Gerät und an der Anlage.
- ESPPDH: Je Gerät lässt sich eine Nachricht bei Grenzwert einschalten; ein Ticket entsteht dabei nie von selbst.
- Dashboard: Widget „Messgeräte“ mit Ampel und letztem Wert, auffällige Geräte zuerst.
- Zähler und Stückzahl aus einer Vorlage zählen nach einem Neustart des Geräts richtig weiter.

### Behoben
- ESPPDH, S0-Zähler: Die Leistung kommt jetzt alle 10 Sekunden, auch bei kleiner Last und bei 0 W. Bisher galt sie dann als veraltet. Vorhandene Geräte brauchen dafür eine neu gebaute Firmware.
- Grafana, „Anlagen & Energie“: Bei Zählern steht jetzt der Verbrauch statt der Summe der Zählerstände. Die Rohstände der ESPPDH-Geräte zählen nicht doppelt.

## [0.82.490] – 2026-12-29

### Neu
- Aus „Rechtsquellen“ wird das „Rechtskataster“: Im neuen Rahmen stehen links alle Vorschriften nach Gruppen, und je Vorschrift hältst du fest, ob sie für euch gilt, mit Begründung, Name und Tag.
- Rechtskataster: Zu jeder Vorschrift gehören Pflichten mit Paragraf, Turnus, Zuständigen und Nachweis; ein Assistent führt beim Anlegen durch fünf kurze Schritte.
- Rechtskataster: Das PDH schlägt Pflichten mit Gesetz, Paragraf, Link und Stand vor; jede wird einzeln übernommen oder verworfen, vorher entsteht keine Frist.
- Rechtskataster: Höchstfristen stehen als „spätestens alle … Monate“, und Angaben, die nicht am amtlichen Original gelesen wurden, sind gekennzeichnet.
- Rechtskataster: Pflichten einer Vorschrift, die nicht gilt oder ersetzt wurde, lassen sich nicht mehr anwenden; vorhandene Prüfpflichten bleiben und zeigen einen Hinweis.
- Rechtskataster: „Auf Anlagen anwenden“ legt nach einer Vorschau Prüfpflichten an mehreren Anlagen auf einmal an oder ordnet vorhandene zu, ohne sie zu ändern.
- Prüfpflichten an der Anlage zeigen ihre Vorschrift und melden „Vorschrift geändert – bitte prüfen“, wenn sich die Quelle geändert hat; Fristen ändert das PDH nie selbst.
- Das Rechtskataster lässt sich drucken und als CSV herunterladen, und ein neues Widget zeigt auf dem Dashboard, was zu prüfen ist.

### Geändert
- Rechtskataster: Neue Vorschriften brauchen im neuen Rahmen Fundstelle und Stand, außer bei eigenen Auflagen auch einen Link.

### Behoben
- Rechtskataster: Kündigt die amtliche Seite die Aufhebung eines Gesetzes an, erkennt die automatische Prüfung das jetzt als Änderung.

### Sicherheit
- Wer Prüfpflichten für alle Abteilungen pflegen darf, darf jetzt auch das Rechtskataster bearbeiten; Rechte mit Abteilungsgrenze und ausdrücklich entzogene Rechte bleiben unverändert.

## [0.82.489] – 2026-12-29

### Neu
- Neuer Bereich „Werkzeuge“: Sägebänder, Sägeblätter, Bohrer, Fräser und Zerspaner haben je eine Akte mit Einsätzen, Schärfungen und Verlauf.
- Mit „Mehrere anlegen“ kommt eine Papierliste schnell ins PDH: oben die gemeinsamen Angaben, darunter eine Zeile je Werkzeug.
- Der Assistent „Werkzeugwechsel“ bucht Ausbau und Einbau in einem Schritt, planmäßig oder außerplanmäßig mit Grund und Störung.
- Beim Ausbau trägst du die Laufleistung ein, zum Beispiel Betriebsstunden, Stück oder Meter; die Einheiten sind je Art wählbar und lassen sich ergänzen.
- Hat die Anlage einen passenden Zähler, schlägt das PDH einen Mindestwert mit dem Datum der Stände vor; übernommen wird er nur auf Knopfdruck, geschätzt wird nie.
- „Geschärft zurück“ bucht mehrere Werkzeuge auf einmal; an der Schärfgrenze erscheint ein Hinweis.
- Wechselintervalle nach Laufleistung und nach Tagen gibt es je Art und bei Bedarf je Werkzeug, mit einstellbarer Vorwarnung.
- Die Zuständigen bekommen eine Meldung, wenn ein Wechsel bald fällig, fällig oder laut Zähler voraussichtlich fällig ist; je Art lässt sich eine Aufgabe einschalten, die sich mit dem Wechsel von selbst erledigt.
- Einsatzstellen lassen sich nach Fälligkeit sortieren und filtern.
- Ausmustern braucht ein eigenes Recht; alle anderen können es mit Grund vorschlagen.
- Anlagen, Hersteller, Lieferanten und Lagerorte haben einen Reiter „Werkzeuge“, dazu gibt es fünf Widgets und die Suche mit Strg+K.

### Sicherheit
- Neue Rechte „Werkzeuge“ (ansehen, Wechsel buchen, Schärfen buchen, ausmustern, anlegen und pflegen, Bereichsadministrator) und „Bereich Werkzeuge anzeigen“, alle auch je Abteilung. Wer bisher Anlagen ansehen, bearbeiten oder verwalten durfte, bekommt die passenden Rechte in derselben Abteilung.

## [0.82.488] – 2026-12-29

### Neu
- IT-Assets lassen sich endgültig löschen (Menüband „Löschen“, nur Bereichsadministrator IT), wenn nichts mehr daran hängt. Sonst nennt das PDH, was noch da ist; dann hilft „Außer Dienst“.
- Projektliste: neue Spalte „Zuständig“, und beim nächsten Termin zählen jetzt auch Meilensteine mit.

### Geändert
- Handbuch: Die Neuinstallation steht jetzt auch als ein einziger Befehl zum Kopieren da, und die Schlussmeldung nennt, wo der Einrichtungscode steht.
- IT-Assets: Nach „Erfassen“ öffnet sich das neue Gerät. Fehler stehen in der Statusleiste, das Formular bleibt ausgefüllt.
- Wartung, Störung, Ticket und Aufgabe: Die leere Leiste mit dem Knopf „Warten“ ist weg; „Warten“ steht im Menüband. Läuft eine Wiedervorlage, erscheint die Leiste wie bisher.
- Lageplan bearbeiten: Die Flächen tragen nur noch den eigenen Namen statt des ganzen Pfads; der Pfad steht im Hinweis beim Darüberfahren.
- Verschobene Fälligkeiten am Handy: jeder Termin als Block, die Knöpfe sind ohne seitliches Rollen erreichbar.
- Eine neue „Eigene Folie“ ist erst ausgeschaltet und läuft auf keinem Bildschirm, bis du sie in der Folienliste einschaltest. Das PDH sagt das beim Anlegen und beim Speichern.
- Dokumente, die nie freigegeben oder verwendet wurden, löschst du im Menüband der Dokumentseite oder im Design-Arbeitsplatz; geht es nicht, nennt die Taste den Grund.
- Ausfüllformular-Designer: Die Werkzeuge stehen im Menüband gleich nach „Datei“ und sind niedriger, sodass sie auch auf kleineren Bildschirmen zu sehen sind.
- Designer: Die Objektliste nennt bei Feldern und Tabellen den Namen und nummeriert gleiche Objekte; Bedingungen und Seitengestaltungen zeigen Namen statt technischer Kürzel.
- Etiketten-Vorschau: Das PDH meldet, wenn ein Text nicht in sein Feld passt und abgeschnitten wird.
- Zeitplan für Protokolle: Das Formular zeigt nur die Felder, die zur Auswahl passen.
- Server-Protokoll: Die Kachel „Abgelehnte Anmeldungen und Zugriffe“ zeigt die Zahl der letzten 24 Stunden und öffnet die Liste dazu.
- Infobildschirm, Server-Protokoll, Hersteller & Lieferanten und der Formular-Designer sind jetzt auch auf Englisch, Mazedonisch, Rumänisch und Türkisch beschriftet.

### Behoben
- Erstinstallation: Ein neuer Server, der noch auf die Einrichtung im Browser wartet, gilt nicht mehr als Fehler; Grafana, n8n, pgAdmin, code-server und ESPHome werden jetzt gleich mit eingerichtet.
- Erstinstallation: Der Einrichtungscode bleibt gültig, wenn das PDH während der Einrichtung neu startet (höchstens 24 Stunden).
- Erstinstallation: Ist die Einrichtung im Browser schon geöffnet, startet das Skript das PDH nicht mehr neu, sondern nennt am Ende den nächsten Schritt.
- Erstinstallation: Erreicht das PDH seine Datenbank nicht, sagt das Skript das jetzt ausdrücklich.
- Betriebsmittel: „Neues Gerät“ öffnet jetzt das Formular mit wählbarer Art.
- „Speichern“ im Menüband blieb orange, wenn du mit dem Knopf im Formular gespeichert hast; „Zuständig“ und der Baum zeigten noch den alten Stand.
- Nach dem Anlegen einer Prüfpflicht öffnete sich das leere Formular wieder.
- Am Handy zeigte „Alle Personen“, „Alle Projekte“ usw. im Baum keine Liste.
- Anlagenauswahl: Die Knöpfe Standort, Kostenstelle und Lageplan brechen auf schmalen Anzeigen um, und das Aufklappfeld liegt nicht mehr unter Seitenleiste oder Fußzeile.
- Prioritäten und die Monatsnamen im Zeitstrahl stehen auf Deutsch bzw. in deiner Sprache statt auf Englisch.
- Meldungen am Vorgang zeigen Hinweise aus dem Chat ohne Sternchen und ohne Adressen.
- Darstellung: Kartentitel nicht mehr auseinandergezogen, Betriebsmittelausgabe mit passenden Feldbreiten und Abständen, „Betriebsmittel“ in der Leiste links ganz lesbar, Gerätename beim Erfassen am Handy, Nummern im KI-Zugang innerhalb der Karte, „1 Projekt“ statt „1 Projekte“.
- „Seite nur, wenn Inhalt da ist“ wirkt jetzt auch in Dokumenten mit Firmenkopf, im PDF wie in Word und Excel.
- Benutzer bearbeiten oder kopieren: Der Haken „Rufbereitschaft“ zeigte immer „aus“ und ging beim Speichern verloren.
- Designer im dunklen Aussehen: Texte auf der weißen Zeichenfläche sind wieder lesbar.
- Design-Prüfseite: Die Auswahl des Profils hat wieder ihren richtigen Wert.
- Designer in Fiori: Die gewählte Seite ist in der Leiste wieder hervorgehoben.
- Etikett 29 × 62 hochkant: Ausgeschaltete Felder verdecken nichts mehr, lange Teilenummern und der Mindestbestand passen auf neue Etiketten.
- Der Hinweis zur Zwei-Faktor-Anmeldung verdeckt am Handy die untere Leiste nicht mehr, und „Später“ gilt bis zur nächsten Anmeldung.
- Arbeitsschein: „Gemeldet am“ zeigt das Datum statt „vor 17d“, und interne Verweise werden nicht mehr mitgedruckt.
- Infobildschirm am Handy: „Eigene Folie gestalten“ ragt nicht mehr aus der Seite.
- Word und Excel aus dem Menüband öffnen kein leeres Fenster mehr.
- Ausfallschutz: Der veraltete rote Hinweis bei echter Umschaltung ist weg; gewarnt wird nur noch, wenn die mitwandernde Adresse nicht eingeschaltet ist.
- Handbuch: Findet die Suche nichts, steht jetzt „Keine Treffer.“ da. Im Datennetz sind die Zustände der Rechner wieder farbig.
- Folien-Vorschau ohne Datenobjekte sagt das jetzt, statt nichts zu tun. Dateigrößen stehen mit Komma.
- Verknüpfung mit domainctl: Die Felder der Ausfallwarnung sehen aus wie überall.

### Sicherheit
- Setzt ein Administrator die Zwei-Faktor-Anmeldung einer Person zurück (oder die IT mit `pdh 2fa-reset`), wird jetzt auch die PDH-App auf allen ihren Geräten abgemeldet. Die Person bekommt darüber eine Nachricht und koppelt ihr Telefon wieder.

## [0.82.487] – 2026-12-28

### Neu
- Export „Fuhrpark-CSV“: Die tägliche Datei für das Energiemanagement kann jetzt auch Druckgeräte, Hydraulikaggregate, Schlauchleitungen, Gebäude, Gebäudeteile und Gebäudetechnik enthalten. Du kreuzt an, was hinein soll; vorhandene Exporte liefern unverändert nur Fahrzeuge und Anhänger.
- Verwaltung › „Anhänge aufräumen“ (nur Administratoren): zeigt Anhänge von Vorgängen, die es nicht mehr gibt, mit Größe und Summe, und löscht die ausgewählten nach Rückfrage. Steht noch irgendwo ein Verweis auf die Datei, bleibt sie. Von selbst löscht das PDH nichts.
- Neues Widget „Anhänge gelöschter Vorgänge“ mit Zahl und Größe.

### Geändert
- Folien: „Folie duplizieren“ geht nicht mehr, wenn die Folie Daten zeigt, die du nicht sehen darfst oder die es nicht mehr gibt. Das PDH sagt das, ohne den Namen zu nennen.

### Sicherheit
- Meldest du dich mit einem Ersatzcode an, wird jetzt auch die PDH-App auf allen deinen Geräten abgemeldet. Du bekommst darüber eine Nachricht und koppelst dein neues Telefon wieder. Wird im selben Moment ein Gerät freigegeben, lehnt das PDH die Freigabe ab.
- Neues Recht „Anhänge gelöschter Vorgänge aufräumen“, ab Werk nur bei Administratoren. Mit der Grenze der Stammabteilung ist die Seite gesperrt.

## [0.82.486] – 2026-12-28

### Neu
- KI-Zugang, Bereich „Wartung“: Die KI legt Wartungsaufträge an, ändert sie, füllt die Checkliste aus und schließt sie ab. Wartungen aus einer Prüfpflicht bereitet sie nur vor.
- KI-Zugang, Bereich „Zeiten“: Die KI liest deine eigenen Zeiten und schlägt Buchungen vor, auf Wunsch mit „war dabei“. Gebucht wird erst, wenn du es im PDH bestätigst; Kolleginnen und Kollegen bestätigen ihre Zeit selbst.
- KI-Zugang, Bereich „Material“: Die KI sucht Teile und reserviert sie. Entnahme, Zugang, Rückgabe und Umbuchung schlägt sie vor, du bestätigst im PDH.
- Neue Seite zum Bestätigen einer Zeit oder Materialbuchung der KI, mit „frei jetzt → danach“ und Hinweis auf doppelte Buchungen. Ein Vorschlag gilt 24 Stunden.
- Die Kachel „KI-Zugang“ zeigt, wie viele Buchungen auf deine Bestätigung warten.
- In der Zeitliste gibt es die Herkunft „KI-Zugang“.

### Geändert
- Schließt die KI einen Vorgang ab, gilt der Abschluss sofort; die Arbeitszeit dazu wartet jetzt auf deine Bestätigung im PDH.
- Läuft auf dem Vorgang noch deine Zeit, wartet noch eine Entnahme oder ist noch Material reserviert, schließt die KI ihn nicht ab.

### Behoben
- Reserviertes Material wurde beim Abschluss über die KI ohne Nachfrage verbraucht. Jetzt schließt die KI einen Vorgang mit reserviertem Material nicht ab, sondern nennt die Teile und den Link; verbraucht wird es nur, wenn du selbst im PDH abschließt.
- An erledigten oder archivierten Vorgängen lässt sich auch in einer Sammelbuchung kein Material mehr reservieren.

### Sicherheit
- Die drei Bereiche sind nach dem Update ausgeschaltet. Einschalten kann sie nur die Verwaltung des KI-Zugangs; am Schalter steht, wer den Bereich nutzen kann. Beim Ausschalten verfallen wartende Vorschläge endgültig.
- Beim Bestätigen einer KI-Buchung prüft das PDH Zugang, Bereich, Rechte und Vorgang im Augenblick des Buchens neu. Kam dieselbe Materialbuchung inzwischen dazu, fragt es noch einmal nach.
- Eigene Zeiten und Lagerbestände liest die KI nur über einen Zugang „Anlegen und ändern“.
- Am Schalter „Zeiten“ steht ein Hinweis zu Datenschutz und Betriebsrat.
- Neue Rechte „KI-Zugang (MCP)“ für Wartung, Material und Zeiten. Wer bisher Vorgänge über die KI bearbeiten durfte, hat sie schon.
- Zeiten anderer Personen kann die KI nie lesen. Buchungsvorschläge sieht und bestätigt nur die eigene Person, angemeldet im Browser. Uhrzeiten, Namen, Teile und Mengen stehen nicht im KI-Protokoll.

## [0.82.484] – 2026-12-28

### Neu
- Terminal: Die Anlage lässt sich auf dem Lageplan antippen – bei Störung, Ticket, Stillstand, Rüsten, Zeiterfassung und Formularen; die Liste bleibt daneben erhalten.
- Lageplan am Terminal: mit zwei Fingern vergrößern, mit einem schieben; kleine Flächen haben einen größeren Tippbereich, und bei mehreren Treffern fragt das Terminal „Welche?“.
- Benutzer › Stammdaten eines Terminals: einstellbar, ob die Auswahl mit der Liste oder dem Lageplan beginnt, mit welchem Plan, oder ob der Lageplan aus ist.
- Betriebsmittelausgabe und Material buchen: Auch hier lässt sich die Anlage am Terminal auf dem Lageplan antippen.

### Behoben
- Terminal: „Mit Benutzer und Passwort“ öffnet die Anmeldung jetzt auch, wenn der Kartenleser funktioniert.
- Material buchen: Am gekoppelten Terminal lässt sich die Anlage jetzt auswählen; bisher blieb die Auswahl dort leer.

### Sicherheit
- Ein Terminal bekommt nur die Lagepläne seiner Anlage und darunter, und nur mit gültiger Gerätekopplung; einen Plan darüber zeigt es nur, wenn ihn die Verwaltung für genau diesen Standort ausdrücklich auswählt.

## [0.82.483] – 2026-12-28

### Neu
- Rechtsquellen: Das PDH schlägt die neue Maschinenverordnung (EU) 2023/1230, die ab 20.01.2027 gilt, das deutsche Durchführungsgesetz und die bisherige Maschinenrichtlinie für ältere Maschinen vor; eigene Einträge und Prüfpflichten bleiben unverändert.

### Behoben
- Rechtsquellen: Ein mitgeliefertes Gesetz, dessen amtliche Seite keinen Stand nennt, wird nach dem Übernehmen nicht mehr fälschlich als geändert gemeldet; wirkliche Änderungen werden weiter erkannt.

## [0.82.482] – 2026-12-28

### Neu
- Ein Vorgang mit mehreren Zuständigen erscheint jetzt überall bei jeder zuständigen Person: im Kalender, im Leitstand der Abteilung oder Gruppe, in „Mein Kalender“, in Outlook und in der Vorgangsplanung.
- Geplante Wartungstermine übernehmen alle Zuständigen des Wartungsplans und geben sie an den Auftrag weiter.
- PDH-App: Der Server liefert alle Zuständigen, und wer einen Vorgang bearbeiten darf, kann sich selbst dazunehmen oder herausnehmen; die Knöpfe dafür kommen mit einer neuen App-Version.

### Geändert
- Planer und Kalender: Wechselst du die Person, bleiben die weiteren Zuständigen eingetragen und stehen im Fenster; „niemand“ entfernt alle.
- Der Planer warnt bei Wartungen, wenn irgendeine zuständige Person abwesend ist oder keine Schicht hat, nicht nur bei der ersten.
- Wer am Terminal bei „Macht jemand weiter?“ übernimmt, wird zusätzlich zuständig und findet den Vorgang in den eigenen Listen.
- Hinweise in Teams und über eine Antwort per E-Mail gehen an alle Zuständigen.

### Behoben
- Kalender, „Besetzen“ an einem geplanten Wartungstermin: „unverändert“ und „niemand“ sind jetzt getrennt; ist die Hauptperson nicht mehr aktiv, entfernt bloßes Speichern oder ein Wechsel der Gruppe niemanden mehr.

### Sicherheit
- Wartungskalender im Planer: Den Grund einer Abwesenheit (zum Beispiel „Krank“) liest nur noch, wer die Abwesenheiten dieser Abteilung sehen darf, und jede Person bei sich selbst; alle anderen lesen nur „abwesend“.
- Leitstand ohne Anmeldung: Geplante Wartungstermine nennen dort keine Namen der Zuständigen.
- Wer sich in der App oder am Terminal zu einem Vorgang dazunimmt oder ihn in der App beginnt, wird im Moment des Speicherns noch einmal geprüft; ist der Vorgang inzwischen abgeschlossen, verschoben oder das Recht entzogen, wird nichts eingetragen.

## [0.82.481] – 2026-12-28

### Neu
- Designer: Die Schriften Inter und Roboto bringt das PDH jetzt selbst mit. Folien, Infobildschirm und Ausdruck zeigen damit dieselbe Schrift, auch ohne Internet und mit türkischen, rumänischen und mazedonischen Buchstaben.
- Design › Import: Folien, Bausteine und Formatvorlagen als Designpaket aus einem anderen PDH übernehmen. Eine übernommene Folie bleibt ausgeschaltet, bis du sie einschaltest.
- Design › Import: eigene Schriften als TrueType-Datei einlesen und nach dem Lesen der Lizenz freischalten.
- Folien gestalten: „Datei“ › „Als Designpaket herunterladen“ speichert die Folie samt Bildern als Datei.
- Formulare, Protokolle und Scheine: Die Schriftart ist je Text und je Tabelle wählbar.

### Behoben
- Eine Schriftart, die nur für ein einzelnes Textfeld einer Folie gewählt war, erschien auf dem Infobildschirm nicht.
- Folien gestalten: Text ohne eigene Farbe war auf der Zeichenfläche dunkel auf dunkel. Er steht jetzt wie auf dem Infobildschirm da.
- Ausdrucke: „✓“ erschien als „x“ und „✗“ als „?“. Haken, Kreuze und Ankreuzkästchen stehen jetzt richtig da, auch in Inventur- und Schichtplan-Ausdrucken.

### Sicherheit
- Das PDH prüft Designpakete und Schriften beim Einlesen am Inhalt: feste Obergrenzen, keine Verweise nach außen, keine Skripte. Gespeichert wird nur der geprüfte Teil.
- Ein heruntergeladenes Designpaket enthält keine ausgeblendeten Objekte und keine Daten, die du selbst nicht sehen darfst. Fehlt deshalb etwas, nennt das PDH vorher die Zahl der Objekte.
- Folien gestalten: Auch bei Listen und Statistiken prüft das PDH beim Speichern, ob du die gewählten Anlagen und Projekte sehen darfst. Ein Objekt mit Daten, die du nicht sehen darfst, lässt sich nicht kopieren.
- Schriften, Bausteine und Formatvorlagen für alle liest nur ein, wer „Design-Administrator“ in allen Abteilungen ist.

## [0.82.480] – 2026-12-28

### Neu
- Mehrere Zuständige gibt es jetzt auch bei Wartungen, Rüstzeiten, Projekten und IT-Geräten: bis zu zehn Personen, die erste ist hauptzuständig. Alle finden den Vorgang unter „meine“ und bekommen die Hinweise.
- Wartungspläne geben ihre Zuständigen an neue und offene Aufträge weiter; von Hand besetzte Aufträge bleiben unverändert.
- Beim Abschließen einer Wartung sind die übrigen Zuständigen unter „Wer war dabei?“ vorausgewählt.
- Im Menüband geht „Diesen Vorgang zuweisen“ jetzt auch bei Rüstzeiten.

### Geändert
- „Annehmen“ im Leitstand und der Start am Terminal verdrängen bei Wartungen niemanden mehr: Die bisherige Person bleibt zuständig und bekommt einen Hinweis.

### Sicherheit
- Weitere Zuständige von Wartungen, Rüstzeiten, Projekten und IT-Geräten gelten als beteiligt und sehen den Datensatz auch, wenn er zu einer anderen Abteilung gehört. An Anlagen im Bau lassen sich weiterhin nur Personen des Projekts zuweisen. Projektmitglieder bekommen dadurch keine zusätzlichen Rechte.

## [0.82.479] – 2026-12-28

### Neu
- Die PDH-App für Android lässt sich aus dem PDH herunterladen, ohne Store: App-Datei unter „App-Geräte“ ablegen, danach im Benutzermenü „App installieren“ öffnen und den QR-Code mit dem Telefon scannen.

### Behoben
- App-Konfiguration: Beim Freigeben eines Telefons lässt sich die Person wieder auswählen; bisher öffnete sich stattdessen „Neu anlegen“.

### Sicherheit
- Die App-Datei bekommt nur, wer einen Link aus „App installieren“ hat; er gilt eine Stunde. Ablegen dürfen sie nur Administratoren mit dem Recht für die Server-Einstellungen.

## [0.82.478] – 2026-12-28

### Neu
- Energiedaten: Auf der Seite „Messstellen“ schlägt der Copilot im neuen Rahmen neue Formeln für berechnete Messstellen vor, zum Beispiel „Ab 1. Januar kommt Presse 4 in die Hallensumme“. Du siehst die Formel bisher und neu und übernimmst sie selbst; er plant frühestens ab morgen, nie rückwirkend.

### Sicherheit
- Vorschläge des Copilot für Messstellen brauchen das Recht „Messstellen pflegen“ an der Messstelle, auch beim Übernehmen; hat jemand die Messstelle oder eine Messstelle aus der Formel inzwischen geändert, wird der Vorschlag abgewiesen.
- Auf der Seite „Messstellen“ bekommt der Copilot nur Messstellen, keine Vorgänge und keine Namen von Personen; geplante Fassungen sieht er nur, wo du sie selbst öffnen darfst.

## [0.82.477] – 2026-12-28

### Neu
- QR-Codes scannen geht jetzt auch auf iPhone und iPad direkt mit der Kamera: Code in den Rahmen halten, die Anlage mit ihren offenen Vorgängen öffnet sich.
- Neue Oberfläche: Am Handy steht „Scannen“ oben im Menüband, am Tablet dort im Reiter „Start“, ohne dass vorher ein Widget nötig ist.

### Geändert
- „Als App installieren“ erklärt auf iPhone und iPad, wie das PDH auf den Home-Bildschirm kommt.
- Beim Scannen lässt sich die Nummer auch eintippen; ist die Kamera nicht freigegeben, sagt das PDH das und bietet ein Foto an.

## [0.82.476] – 2026-12-28

### Neu
- „Freigeben“ direkt im Designer: Wer einreichen und freigeben darf, gibt einen gespeicherten Entwurf auf der Zeichenfläche oder in der Übersicht in einem Schritt frei. Hat die Vorlage Fehler, bleibt sie ein Entwurf.
- Das Vier-Augen-Prinzip bei der Freigabe von Formularen lässt sich unter „Formulare › Einstellungen“ ausschalten (nur Formular-Administrator). Ab Werk bleibt es eingeschaltet.

### Geändert
- Kannst du eine Revision nicht freigeben, steht der Grund jetzt deutlich über den Revisionen und im Designer – beim Vier-Augen-Prinzip samt dem Weg, es auszuschalten.
- „Veröffentlichen“ sagt jetzt, dass es keine Revision freigibt; die Meldung danach nennt die geltende und die noch wartende Revision.

### Behoben
- „Freigeben“ und „Zurückgeben“ im Menüband des Designers sprangen nur zum Knopf in der Mitte, oft ohne sichtbare Wirkung; jetzt lösen sie die Freigabe mit Rückfrage bzw. das Zurückgeben aus.
- Die Übersicht im Designer zeigte „Freigeben: erlaubt“ auch ohne das Recht „Formulare freigeben“.

### Sicherheit
- Wer die eigene Revision bei ausgeschaltetem Vier-Augen-Prinzip freigibt, wird als Selbstfreigabe vermerkt und den Formular-Administratoren gemeldet; das Umschalten steht im Verlauf.

## [0.82.475] – 2026-12-28

### Neu
- Meilensteine über die Schnittstelle: Fremdprogramme können Meilensteine eines Projekts lesen, anlegen, ändern, als erreicht melden, Aufgaben verknüpfen und löschen – mit denselben Rechten wie auf der Seite.
- KI-Zugang: Claude kann die Meilensteine deiner Projekte lesen, zum Beispiel „Welche Meilensteine sind verpasst?“. Ändern kann Claude sie nicht.

### Sicherheit
- Ist eine Rolle auf eine Abteilung begrenzt, gilt das jetzt auch beim Eintragen in Checklisten über die Schnittstelle sowie im KI-Zugang bei Feldwerten von Vorgängen und Projekten und beim Einrichten von Wartungsplänen: Daten anderer Abteilungen lassen sich dort nicht mehr lesen oder ändern.
- Zeit lässt sich über die Schnittstelle nur noch auf Vorgänge und Projekte starten, die du in der Oberfläche sehen darfst; für Projekte gilt das jetzt auch beim Buchen im PDH selbst.

## [0.82.474] – 2026-12-28

### Neu
- Anmelden mit Face ID, Fingerabdruck oder Windows Hello (Passkey), ohne Kennwort und Code: einrichten unter „Zwei-Faktor-Anmeldung“, mehrere Geräte je Person, mit Namen und letzter Benutzung.
- Ist in der App vom Startbildschirm eine neue Anmeldung fällig, fragt das PDH gleich nach dem Passkey, wenn er dort schon benutzt wurde.

### Behoben
- Wer sich unmittelbar nach dem Zurücksetzen von Zwei-Faktor neu anmeldet, bleibt angemeldet; bisher konnte diese Anmeldung sofort wieder enden.
- Administratoren mit Zwei-Faktor kommen am Spiegelserver wieder herein: Die Eingabe des Codes war dort gesperrt.

### Sicherheit
- Ein Passkey zählt als zweiter Faktor und lässt sich nur mit Kennwort (oder frischer SSO-Anmeldung) und Code einrichten; er gilt nur unter den eingetragenen Adressen mit https.
- Ein benutzter Ersatzcode beendet alle anderen Anmeldungen des Kontos (eine gekoppelte PDH-App sperrst du unter „App-Geräte“) und entfernt alle Passkeys; beim Abschalten und Zurücksetzen von Zwei-Faktor ist es ebenso. Zum Einrichten eines Passkeys gilt nur der Code aus der App.
- Das Entfernen eines Passkeys beendet alle anderen Anmeldungen des Kontos.
- Beim Einrichten und Entfernen eines Passkeys und beim Verdacht auf eine Kopie bekommt die Person eine Nachricht.

## [0.82.473] – 2026-12-28

### Behoben

- KI-Zugang: Lässt sich ein Vorgang nicht abschließen, meldet die KI das jetzt mit dem Grund, statt „Abgeschlossen“ zu sagen und in den Verlauf zu schreiben.
- KI-Zugang: Hinweise beim Abschließen, zum Beispiel zu einer nicht angelegten Stillstandszeit, kommen jetzt bei der KI an.
- Wartungsaufträge: Scheitert das Fertigstellen, ist kein Material mehr gebucht und die Merkliste bleibt, wie sie war.
- Wartungsaufträge: Stellen zwei Personen denselben Auftrag gleichzeitig fertig, wird das Material nur einmal gebucht.
- Störungen, Tickets und Aufgaben: Scheitert das Abschließen, bleiben die Reservierungen am Vorgang und gelten nicht mehr als verbraucht.

## [0.82.472] – 2026-12-28

### Neu
- Abgleich mit domainctl: „Koppeln aktivieren“ zeigt 120 Sekunden lang einen Code für domainctl; den Schlüssel tauschen beide Seiten danach selbst aus.
- Eine Kopplung wird auf beiden Seiten gemeinsam gelöst; antwortet kein Gerät mehr, zum Beispiel nach einer Neuinstallation, lässt sie sich im PDH allein löschen. Benutzer und Verknüpfungen bleiben.
- Ausfallwarnung: Meldet sich domainctl nicht mehr, bekommt die IT eine Warnung und genau ein Ticket (Vorgabe nach 24 Stunden, einstellbar von 5 Minuten bis 4 Tage); nach 5 Tagen endet die Kopplung.
- Die Seite „Abgleich mit domainctl“ und das Widget zeigen, ob die Geräte von domainctl antworten und ob das Hauptgerät fehlt.

### Geändert
- Im Designer für den Schichtplan steht jetzt sichtbar, warum Logo, Anschrift oder Fuß grau sind und wie man sie ändert.

### Sicherheit
- Koppeln, gemeinsam lösen und allein löschen darf nur ein Administrator, der mit Zwei-Faktor angemeldet ist.
- Beim Koppeln vergleicht das PDH sein eigenes Zertifikat mit dem, das domainctl sieht, und bricht ab, wenn jemand dazwischensitzt; der Code selbst wird nie übertragen.

## [0.82.471] – 2026-12-28

### Neu

- In Grafana gibt es das Dashboard „Serverauslastung“ mit den Verläufen von Server, Diensten, Datenbank, Zwischenspeicher und Nextcloud; bei zwei Servern wählst du den Server aus.

### Sicherheit

- Dashboard und Datenquelle der Serverauslastung öffnen nur mit dem Recht „Serverauslastung ansehen“; die Grafana-Datenquelle „PDH“ liest die Messwerte nicht mehr.
- Grafana-Momentaufnahmen und öffentliche Dashboards mit personenbezogenen Auswertungen oder der Serverauslastung lassen sich nur noch mit dem passenden Recht anlegen und ansehen; alle anderen bleiben wie bisher offen.
- Ältere Grafana-Momentaufnahmen, deren Dashboard gelöscht ist, öffnen nur noch mit dem Recht für personenbezogene Auswertungen.
- Grafana-Dashboards und Alarmregeln lassen sich nur noch speichern, wenn sie keine Datenquelle nennen, für die dir das Recht fehlt; Alarmregeln auf der Serverauslastung gibt es nicht.
- Personenbezogene Datenquellen lassen sich in Grafana nicht mehr über die neue Abfrage-Schnittstelle oder über Alarmregeln erreichen.
- Bilder von Grafana-Dashboards (Bild-Link) gibt es nur noch mit dem Recht „Statistik: Dashboards in Grafana bearbeiten“ und nur, wenn du den Inhalt sehen darfst.
- Bei der Einrichtung von Grafana landen die Kennwörter der Datenbankbenutzer nicht mehr im Protokoll der Datenbank.

## [0.82.470] – 2026-12-28

### Neu

- Export „Fuhrpark-CSV (Energiedaten)“: je Tag eine Datei für das Energiemanagement mit Betriebsstunden, Kilometerstand und Tankmenge der Fahrzeuge und Anhänger – zum Abholen, auf ein Netzlaufwerk oder per FTP/SFTP.
- Fuhrpark-Export: Der erste Lauf liefert gleich die letzten 31 Tage, soweit es Werte gibt.
- Fuhrpark-Export: Wird ein Wert nachgetragen oder ungültig gesetzt oder das Dateiformat geändert, entstehen alle betroffenen Dateien der letzten 31 Tage innerhalb von etwa 15 Minuten neu und werden erneut zugestellt.
- Fuhrpark-Export: Je Gerät und Messgröße gibt es eine eindeutige, änderbare Kennung, die beim Umbenennen des Geräts gleich bleibt.
- Widget „Energie-Exporte“: Zustand der Efficio- und Fuhrpark-Exporte mit letztem Lauf, wartenden Dateien und Fehlern.

### Behoben

- Efficio-Export: „Prüfen“ meldet nicht mehr fälschlich „Noch keine Felder“ und „kein Zeitplan“.

### Sicherheit

- Fuhrpark-Export: Einrichten, bedienen und herunterladen geht mit den vorhandenen Export-Rechten nur in Abteilungen, in denen die Person auch Betriebsmittel und Anlagen sehen darf.
- Fuhrpark-Export: Wird die Abteilung geändert, entfernt das PDH die bisherigen Dateien und beginnt neu – so bleiben keine Zeilen fremder Abteilungen stehen.

## [0.82.469] – 2026-12-28

### Neu
- Zwei-Faktor-Anmeldung mit Microsoft Authenticator: unten links auf den Namen tippen, „Zwei-Faktor-Anmeldung“, QR-Code scannen; dazu 10 Ersatzcodes.
- Verwaltung → „Zwei-Faktor-Anmeldung“: Regel für alle ein- oder ausschalten (ab Werk aus), Konten ansehen und den zweiten Faktor zurücksetzen; am Server mit „pdh 2fa-reset BENUTZERNAME“ und „pdh 2fa-aus“.
- Widget „Konten ohne 2FA“ für die Benutzerverwaltung.

### Geändert
- Als App vom Startbildschirm geöffnet, bleibst du angemeldet, solange du das PDH benutzt; nach 24 Stunden ohne Benutzung meldest du dich neu an.
- Eine Anmeldung über Microsoft, Nextcloud oder einen anderen Anbieter (SSO) gilt 24 Stunden.
- Muss ein Konto mit Zwei-Faktor sein Kennwort wechseln, kommt zuerst der Code und danach das neue Kennwort.

### Sicherheit
- Ist die Regel eingeschaltet, gelten ohne zweiten Faktor nur die Rechte in der eigenen Stammabteilung; die Anmeldung mit Karte und das Öffnen aus Nextcloud zählen nicht als zweiter Faktor.
- Konten mit Zwei-Faktor geben bei jeder Anmeldung mit Kennwort den Code ein; die Anmeldung nur mit Kennwort über die Schnittstelle und am Terminal ist für sie gesperrt.
- Terminals, App-Geräte und KI-Zugänge zählen nur dann als „mit Zwei-Faktor“, wenn sie aus einer solchen Anmeldung neu gekoppelt wurden.
- Wird der zweite Faktor eines Kontos eingerichtet, abgeschaltet oder zurückgesetzt, bekommt die Person eine Nachricht.
- Die Regel ausschalten und den zweiten Faktor anderer zurücksetzen geht nur mit dem eigenen Kennwort oder einem Code; einschalten dürfen nur Administratoren.
- Der letzte Administrator mit Zwei-Faktor kann bei eingeschalteter Regel weder abschalten noch gesperrt, gelöscht oder herabgestuft werden.

## [0.82.468] – 2026-12-28

### Neu

- Betriebsmittel „Erfassen“: Fahrzeug oder Gerät suchen oder per QR-Code öffnen und Tanken, Kilometerstand oder andere Zählerstände eintragen – mit denselben Regeln wie im Reiter „Messwerte“.
- Betriebsmittel „Erfasste Werte“: Liste der eingetragenen Werte aller Geräte nach Zeitraum, Standort und Zweig, mit CSV, Drucken und „Ungültig setzen“ mit Grund.
- Terminal: Kachel „Erfassen“ für Tanken und Zählerstände, je Terminal einschaltbar (ab Werk aus). Mit Karte zählt die Person, ohne Karte gilt dieselbe Betriebsart wie beim Materialbuchen.
- Widget „Erfassen“: Sprung zur Erfassung und die zuletzt eingetragenen Werte, auch auf der Startseite Betriebsmittel.

### Geändert

- Setzt jemand einen Messwert ungültig, steht das jetzt mit Wert, Grund und Person im Verlauf der Anlage – auch im Reiter „Messwerte“.
- Reiter „Messwerte“: Bleibt der Zeitpunkt unverändert, gilt der Moment des Speicherns – auch wenn die Seite schon länger offen ist. Von Hand gehen nur noch übliche Dezimalzahlen, nicht mehr Schreibweisen wie „1e300“.

### Behoben

- Reiter „Messwerte“: Eine Tankung mit Zählerstand wird nicht mehr abgelehnt, wenn in derselben Minute schon ein kleinerer Stand eingetragen wurde.

### Sicherheit

- „Erfassen“, „Erfasste Werte“, CSV, Widget und Terminal zeigen nur Geräte, die die Person sehen darf; eintragen lässt sich nur mit dem Recht „Anlagenwerte eintragen und Zähler zurücksetzen“ oder „Anlagen bearbeiten“ in der Abteilung des Geräts.

## [0.82.467] – 2026-12-28

### Neu

- Protokolle, Scheine und Ausfüllformulare gibt es jetzt auch im Querformat; das Format wählst du im Designer, alle Objekte werden umgerechnet.
- Je Art ist eine Vorlage im Hoch- und eine im Querformat mitgeliefert; der bisherige Standard bleibt.
- Der Schichtplan lässt sich im Druckfenster und im Dokument auch als „A4 hoch“ ausgeben (PDF, Word und Excel).
- Etiketten gibt es auch hochkant als eigene Größen (z. B. 29 × 62 mm), dazu je Art eine Vorlage im Hoch- und eine im Querformat.

### Geändert

- Kopf und Fuß der Firma richten sich im Designer und im Druck nach dem Format der Vorlage.
- In der Etikettenansicht ist das Feld „Vorlage“ immer da, weil es nun mitgelieferte Vorlagen zur Auswahl gibt.
- Die mitgelieferten Ausfüllformulare sind Muster: Zum Ausfüllen erscheinen sie erst, wenn du sie bearbeitet und freigegeben hast.
- Stellt die Firma eine Vorlage auf Hoch- oder Querformat um, stehen Ableitungen mit eigenen Objekten auf „bitte prüfen“; bis dahin gilt die Firmenvorlage.

## [0.82.466] – 2026-12-28

### Behoben
- Ein belegter oder nicht erlaubter Port wird in den Server-Einstellungen nicht mehr gespeichert; die Meldung nennt den Grund und den nächsten Schritt.
- Lässt sich der eingestellte Port beim Start nicht öffnen, läuft das PDH auf dem zuletzt funktionierenden Port (sonst 8090) weiter und zeigt in den Server-Einstellungen einen Hinweis; ein am Server fest vorgegebener Port bleibt unverändert.
- Die Prüfung nach einem Update und der Ausfallschutz finden das PDH auch dann, wenn es auf einen anderen Port ausgewichen ist.

## [0.82.465] – 2026-12-28

### Neu

- Im neuen Designer sperrst du in einer Firmenvorlage Teile und einzelne Objekte für Ableitungen.
- Ableitungen gestaltest du jetzt im neuen Designer; Gesperrtes ist blass dargestellt und nicht zu ändern.
- „Ableiten“ und „Erneut prüfen“ gibt es im Menüband des Design-Arbeitsplatzes.
- Seitengestaltungen (Kopf, Fuß, Ränder) wählst du je Seite, kopierst und entfernst sie oder übernimmst den Firmenkopf.

### Geändert

- Der Designer öffnet jede Vorlage der gestalteten Arten; der alte Editor ist dafür nicht mehr nötig.
- Das Widget „Vorlagen in Arbeit“ zeigt auch Ableitungen mit „bitte prüfen“.

### Sicherheit

- Sperren der Firmenvorlage prüft das PDH beim Speichern auf dem Server; gesperrte Objekte bleiben dabei unverändert erhalten.

## [0.82.464] – 2026-12-28

### Neu

- Abgleich mit domainctl: Eine Sperre aus domainctl lässt sich auf der Verwaltungsseite mit „Sperre aufheben“ auch ohne domainctl lösen; eine Kopie wird dabei wieder Kopie.
- Abgleich mit domainctl: Bei geschützten Konten lässt sich die Verknüpfung auf der Verwaltungsseite lösen (nur Administratoren); beim Aufheben einer Sperre steht der Hinweis, dass domainctl wieder sperrt, solange das Konto in der Domäne gesperrt ist.
- Das Widget „Abgleich mit domainctl“ nennt auch die Zahl der gesperrten Konten.

### Behoben

- Zeitplan am Projekt: Ziehst du einen Meilenstein auf einen freien Tag, wirkt die Antwort auf die Rückfrage jetzt; brichst du ab, springt er an seinen alten Platz zurück.
- Ein von domainctl gesperrtes Konto lässt sich jetzt auch im PDH deaktivieren (Knopf „Dauerhaft sperren“ auf der Verwaltungsseite); bisher meldete das PDH „nicht gefunden“.

### Sicherheit

- Eine Deaktivierung im PDH hat Vorrang vor der Sperre aus domainctl (auch beim Einsatzende einer Zeitarbeitskraft): danach hebt weder domainctl noch „Sperre aufheben“ die Sperre auf.
- „Sperre aufheben“ braucht die Rechte „Abgleich mit domainctl einrichten“ und „Benutzer verwalten“ für alle Abteilungen; geschützte Konten entsperrt nur ein Administrator, und jedes Aufheben steht mit der Person im Verlauf.

## [0.82.463] – 2026-12-27

### Neu

- Schnittstelle zu domainctl (Verwaltung → Abgleich mit domainctl, Vorgabe aus): domainctl kann Benutzer lesen, als Kopie anlegen, verknüpfen, ändern und sperren.
- Neuer Zustand „Kopie“: Das Konto kann sich nirgends anmelden, erscheint in keiner Auswahl und sein Nextcloud-Konto bleibt unberührt, bis es in der Benutzerverwaltung freigeschaltet wird.
- Widget „Abgleich mit domainctl“: wartende Kopien und verknüpfte Konten.

### Sicherheit

- Die Schnittstelle antwortet nur mit HTTPS und eigenem Schlüssel aus dem eigenen Netz oder über Tailscale, nie aus dem Internet oder über den Cloudflare-Tunnel.
- Administratoren und alle Konten mit Verwaltungsrechten sind geschützt; domainctl kann sie nicht ändern und keine solche Rolle vergeben.
- Neues Recht „Abgleich mit domainctl einrichten“ (zunächst nur Administratoren).

## [0.82.462] – 2026-12-27

### Neu

- Im Design-Arbeitsplatz (neue Oberfläche) legst du neue Dokumente direkt an.
- Entwürfe gibst du dort und auf der Zeichenfläche zur Prüfung; zurückgeben, freigeben und Entwurf löschen gehen in der Übersicht des Dokuments und im Menüband.
- Das Widget „Vorlagen in Arbeit“ führt in den Design-Arbeitsplatz.

## [0.82.461] – 2026-12-27

### Neu

- Der Bereich Betriebsmittel beginnt mit einer Startseite für alle Geräte und Fahrzeuge: überfällige und bald fällige Prüfungen, Geräte mit offenen Vorgängen, auffälligste Geräte und nächste Prüffristen.
- Dieselben Kacheln gibt es als Widgets für das Dashboard.
- Die Prüffristen lassen sich auf „Alle Geräte (ohne Maschinen)“ und „in den nächsten 30 Tagen“ filtern.

## [0.82.460] – 2026-12-27

### Neu

- Im Ausfüllformular wählst du im Designer jetzt den Dokumentenkopf und blendest Texte und Tabellen über „Nur, wenn Inhalt da ist“ oder „Ohne Inhalt weglassen“ aus.
- Ins Ausfüllformular lassen sich im Designer auch Kennzahl, Änderungshistorie, Dokumentenkopf, Seitenzahl und Datum einfügen.
- Seitenzahl und Datum lassen sich bei Protokollen und Scheinen auch im Inhalt einer Seite setzen.
- „Seite kopieren“ legt im Designer eine Seite samt Inhalt ein zweites Mal an.
- Etiketten: A4-Bögen sind im Designer in drei Größen wählbar, und die Pfeiltasten schieben in Schritten von 0,1 mm.
- Etikettenvorlagen lassen sich im Design-Arbeitsplatz anlegen, kopieren, umbenennen, löschen und als Standard setzen.

### Behoben

- Neu angelegte Protokoll- und Scheinvorlagen starten mit der mitgelieferten Gestaltung und lassen sich bearbeiten; schon angelegte leere Entwürfe werden beim Start ergänzt.
- Eigene Folien haben im Design-Arbeitsplatz jetzt „Bearbeiten“.
- Sind die alten Editoren ausgeblendet, steht „Alter Editor“ auch beim Gestalten nicht mehr im Baum.

## [0.82.459] – 2026-12-27

### Neu

- Anlagen lassen sich in der neuen Oberfläche auf einem Lageplan wählen: vom Gelände über die Halle bis zur Maschine.
- Den Geländeplan und je Anlage einen eigenen Plan legst du an, indem du ein Bild hochlädst und darauf Flächen zeichnest.
- Das neue Widget „Lageplan“ zeigt den Geländeplan auf der Startseite und öffnet die angetippte Anlage.
- Beim Bauteiltausch übernimmt der Nachfolger Fläche und Plan.

### Sicherheit

- Der Lageplan zeigt nur Anlagen und Bilder, die du auch sonst sehen darfst; Pläne ändert nur, wer die Anlage bearbeiten darf.

## [0.82.458] – 2026-12-27

### Neu

- In der neuen Oberfläche gibt es den Bereich „Betriebsmittel“ nach „Anlagen“.
- „Geräte & Fahrzeuge“ zeigt Fuhrpark, Druckluft, Hydraulik und Schläuche sowie Gebäude als Baum und Liste mit Standort und nächster Prüffrist.
- „Prüffristen“ listet die Fristen aller Anlagen, filterbar nach Zweig, Standort, Abteilung, Art und Fälligkeit, mit Drucken und CSV-Export.

### Sicherheit

- Neues Recht „Betriebsmittel ansehen“: Es bekommt, wer Anlagen ansehen darf, in derselben Abteilung; Einzelverbote gelten weiter.
- Neues Recht „Betriebsmittel: Administrator“: Es bekommt, wer Anlagen-Administrator ist, in derselben Abteilung.
- Neues Anzeigerecht „Bereich Betriebsmittel anzeigen“: Es bekommt, wer den Bereich „Anlagen“ sieht.

## [0.82.457] – 2026-12-27

### Behoben
- Öffnest du während eines Updates eine Seite, kommt jetzt der Hinweis „Das PDH wird gerade aktualisiert“ statt eines Vorlagenfehlers. Das wirkt ab dem nächsten Update nach diesem.

## [0.82.456] – 2026-12-27

### Behoben
- Den firmenweiten Kopf und Fuß kannst du im Design-Arbeitsplatz wieder bearbeiten: „Bearbeiten“ legt bei einer freigegebenen Vorlage selbst eine neue Revision an und öffnet sie im neuen Designer.

### Geändert
- „Bearbeiten“ gibt es so auch für freigegebene Protokolle, Scheine, Formulare, Schichtplan und Mails, die der neue Designer beherrscht; „Freigabe“ führt zu den Revisionen.

## [0.82.455] – 2026-12-27

### Neu
- Betriebsmittel für ein Terminal-Lager bestellst du jetzt am Terminal oder im PDH beim Zentrallager (Kachel „Bestellung“).
- Mit „Freigabe nötig“ wartet die Bestellung auf „Freigeben“, sonst ist die Menge im Zentrallager sofort reserviert.
- Die verantwortliche Person der Anlage wird benachrichtigt und kann freigeben oder stornieren.
- Im neuen Reiter „Bestellungen“ bucht das Zentrallager eine Bestellung mit „Buchen“ in das Terminal-Lager um.
- Fällt ein Terminal-Lager unter den Mindestbestand, entsteht von selbst eine Bestellung bis zum Höchstbestand.
- Neuer Reiter „Übersicht“ mit den Beständen der Terminal-Lager und ihrer Unterlagerorte gegen Mindest- und Höchstbestand.
- Neue Dashboard-Widgets „Betriebsmittel-Bestellungen“ und „Offene Betriebsmittel-Bestellungen“.

### Sicherheit
- Bestellen, Freigeben, Stornieren und Buchen prüfen die Rechte je Lagerort und Abteilung; am Terminal wird nur bestellt und die eigene Bestellung storniert.

## [0.82.454] – 2026-12-27

### Neu
- Formular-Designer: Eine zweite oder spätere Seite eines Protokolls oder Scheins lässt sich nur dann drucken, wenn ein gewähltes Feld oder eine Tabelle Inhalt hat.
- Formular-Designer: Tabellen und Wiederholbereiche lassen sich nach einer Spalte gruppieren, auf Wunsch mit Zwischensumme je Gruppe (Dauer bzw. Menge).

## [0.82.453] – 2026-12-27

### Neu
- Fälligkeiten an Arbeitstagen gelten jetzt auch für Prüfpflichten, Messmittel, Leihen, Meilensteine, KVP-Termine, Dokumentenprüfungen und Wiedervorlagen; vorhandene offene Termine werden ab heute umgestellt.
- Bei Prüfpflichten und Messmitteln bleibt die Frist stehen; daneben steht der Prüftermin am letzten Arbeitstag davor.
- Die Liste und das Widget „Verschobene Fälligkeiten“ zeigen auch diese Termine, jeweils nur mit der Sicht auf den Eintrag.

### Geändert
- Wer bei diesen Terminen von Hand einen freien Tag einträgt, wird vorher gefragt.
- Beim Verschieben mehrerer Vorgänge nach „Wartet“ bleibt ein Vorgang stehen, wenn die zuständige Person an dem Tag nicht da ist; er lässt sich einzeln verschieben.

## [0.82.452] – 2026-12-27

### Neu
- KI-Zugang „Einrichten“: Die KI legt Etikettenvorlagen, Export-Vorlagen, Felder ausgeschalteter Export-Verbindungen, Folien und Leitstände an und ändert die Firmenvorgabe für Startseite, Schnellstart und Menü – mit „Zurücknehmen“.
- Als Vorschlag, den ein Mensch unter „KI-Vorschläge“ übernimmt: Export-Verbindung (ohne Kennwort, ausgeschaltet) und Zeitplan, Folien und Leitstände mit Internetadresse, Standard-Einkäufer, M365-Signaturen, Firmenstammdaten, Name und Farben des PDH und die Push-Regeln.
- Die Kachel „KI-Änderungen“ meldet auch Vorschläge, die auf die Übernahme warten.

### Sicherheit
- Zuordnungen an einer eingeschalteten Export-Verbindung legt die KI nicht mehr direkt an, sondern schlägt sie vor.
- Eine Export-Vorlage, die eine eingeschaltete Verbindung verwendet, ändert die KI nur als Vorschlag – auch nicht über „Zurücknehmen“.
- Adressen mit eingebauten Zugangsdaten, auch signierte Freigabe-Links, nimmt „Einrichten“ weder an noch zeigt es sie.
- Auf der Vorschlagsseite lassen sich lange Werte vor dem Übernehmen ganz aufklappen.

## [0.82.451] – 2026-12-27

### Neu
- Anlagen im Bau übergibst du jetzt mit einer Prüfliste in den Betrieb: Pflichtenheft, Gefährdungsbeurteilung, Abnahme, Cybersecurity und offene Vorgänge; offene Punkte warnen und verlangen einen Grund, sperren aber nicht.
- Neue Menüband-Gruppe „Projekt“ an der Anlage mit Projektmodus, Mitgliedern und „In Betrieb übergeben“.
- Neue Art „Abnahme“ bei den Prüfungen und Nachweisen einer Anlage.
- Neues Dashboard-Widget „Vor der Übergabe“ mit den Anlagen im Bau und der Zahl ihrer offenen Punkte.

### Geändert
- Wartungspläne an Anlagen im Bau ruhen bis zur Übergabe; danach laufen sie ab dem Übergabetag, ohne liegengebliebene Termine nachzuholen.
- „Projektmodus beenden“ heißt jetzt „In Betrieb übergeben“ und trägt die Inbetriebnahme ein, wenn das Feld leer ist.

### Sicherheit
- Die Übergabe-Prüfliste zählt nur Vorgänge und Nachweise, die man selbst sehen darf; wer nicht alles sieht, gibt beim Übergeben immer einen Grund an.
- An Anlagen im Bau wird niemand mehr neu zugewiesen, der nicht im Projekt ist; die Person zuerst auf der Projektseite aufnehmen. Das gilt auch beim Besetzen geplanter Wartungstermine.

### Behoben

- „Speichern“ im Menüband schaltet auf der Anlagenseite den Projektmodus nicht mehr ohne Vorschau ein.

## [0.82.450] – 2026-12-27

### Neu
- Projektprotokoll und Meilensteinprotokoll mit Entwurf, Freigabe, Versand, Zeitplan, PDF, Word und Excel; Teilnehmende und Beschlüsse lassen sich am Entwurf eintragen.
- Widget „Nächste Meilensteine“ für die Startseite.
- Folie „Meilensteine eines Projekts“ für den Infobildschirm, nur für dafür freigegebene Projekte und nur mit Name und Termin.
- Erinnerungen an Meilensteine: vor dem Termin an die verantwortliche Person, nach Ablauf auch an die Projektleitung und dann wöchentlich. Eine nicht zugestellte Chat-Nachricht wird nachgereicht.
- Meilensteine, die beim Update schon überfällig sind, bleiben still; erst ein verschobener Termin wird wieder erinnert.

### Geändert
- Die Freigabe eines Projektprotokolls hält die Meilenstein-Termine fest; wer sie danach verschiebt, muss einen Grund angeben.

### Behoben
- Beim Erstellen eines Wochenberichts oder einer Vorgangsplanung erscheint nicht mehr zusätzlich das Formular des Zeitprotokolls.

## [0.82.449] – 2026-12-27

### Neu
- Ausfallschutz: Stehen die beiden Server auf unterschiedlichem Stand, bringt „Partner nachziehen“ nur den passiven Server auf den Stand des aktiven – ohne Rollentausch und ohne Unterbrechung.

### Behoben
- Wird ein Update durch eine Übernahme oder einen Abbruch beendet, installiert der Server danach nichts mehr und startet nicht neu.
- Die Meldungen nennen bei unterschiedlichem Stand und bei automatisch eingeschalteter Wartung den nächsten Schritt.
- Eine durch eine Übernahme abgebrochene Version gilt nicht mehr als fehlerhaft.
- Beim endgültigen Löschen von Aufgaben und Projekten werden auch ihre Anhänge gelöscht.
- Wichtig beim Einspielen dieser Version im Verbund: Vorher am aktiven Server „Automatik aus“ wählen und erst nach dem Abschluss wieder einschalten – der neue Schutz wirkt erst ab dem nächsten Update.

## [0.82.448] – 2026-12-27

### Behoben
- Nach einer Rückfrage („Stillstand beenden?“, „Server neu starten?“, „Löschen?“, Sammel-Freigabe) wird die Aktion nach „Ja“ wieder ausgeführt; bei „Abbrechen“ passiert nichts.
- Beim Löschen einer Abfrage am Import/Export wird jetzt auch die zweite Frage („Zuordnungen mitlöschen?“) beachtet.
- „Speichern“ im Menüband speichert auf den Detailseiten von Wartung, Störung, Ticket und Aufgabe wieder geänderte Formulare, statt „Keine Änderung zu speichern“ zu melden.
- „Speichern“ im Menüband speichert in den Server-Einstellungen auch ein neues Ziel im Cloudflare-Tunnel und den Syslog-Empfang.
- Designer: „Text“ und „Linie“ aus der Werkzeugleiste liegen wieder innerhalb der Seite.
- Die Widgets „KI-Zugang“, „KI-Änderungen“ und „Tailnet-Zugang“ zeigen wieder ihre Kennzahl.
- „Überfällig“ bei Wartungen und Prüfungen (Übersicht Anlagen, Schnellübersicht, Widget „Wartung fällig“, Plan im Bericht) rechnet nach dem Ortstag wie die Liste.
- Bei genau einem steht die Einzahl („1 Ticket“, „1 Anlage“).
- Excel „Statistik Trockenkammern“: „Gemeldet“ und „Behoben“ sind Datumswerte, die Dauer ist eine Zahl.
- Dunkle Darstellung: Das Kalendersymbol in Datums- und Zeitfeldern ist wieder sichtbar.
- Grüne Abschlussknöpfe und die Kürzel-Kreise sind besser lesbar.
- KI-Zugang: „Meine Zugänge“ steht nur noch einmal im Baum, das Kennwortfeld im Löschantrag ist gestaltet.
- „Speichern“ im Menüband sendet auf den Detailseiten der Vorgänge nur Formulare zum Bearbeiten – nie solche, die buchen, beenden (z. B. eine laufende Rüstzeit), anlegen oder löschen.
- Rückfragen führen nach „Ja“ genau die gefragte Aktion aus; vor dem „Ja“ passiert nichts und nichts läuft doppelt.
- „Speichern“ im Menüband legt keine Meilensteine, Projektmitglieder oder KVP-Maßnahmen mehr an; beim geplanten Stillstand speichert es „Zeitraum ändern“.
- Die Update-Anzeige im Verbund lädt nicht nach, solange eine Rückfrage offen ist.
- „Abfrage löschen“: Die Taste Esc bei der zweiten Frage bricht ab, statt die Abfrage zu löschen.
- Lädt eine Karte oder Seite nach, während eine Rückfrage offen ist, wird nichts anderes ausgeführt: Die Karte wartet, sonst erscheint „Nicht ausgeführt“.
- Bei Protokoll-Freigabe und „Seite entfernen“ im Gestalter gilt die Auswahl, nach der gefragt wurde.
- „Wartung abbrechen“ auf der Sperrseite fragt wieder nach.
- Die Taste Esc in einer Rückfrage schließt nicht mehr den Abschluss-Assistenten dahinter.

## [0.82.447] – 2026-12-26

### Geändert
- Wartungsaufträge mit gebuchter Zeit oder offener Arbeit am Terminal werden nicht mehr gelöscht; erst die Zeitbuchungen entfernen (und bei Bedarf neu buchen) bzw. die Arbeit beenden.
- „Plan ruhen lassen“ lässt einen offenen Auftrag mit gebuchter Zeit oder offener Arbeit am Terminal stehen.

### Behoben
- Auf einen inzwischen gelöschten Wartungsauftrag wird keine Zeit mehr neu gebucht oder gestartet.

## [0.82.446] – 2026-12-26

### Neu
- Dokumenten-Designer: Wiederholbereich – ein Rahmen mit Texten, Feldern und Linien wird je Zeile einer Tabelle einmal gedruckt, auch in mehreren Spalten nebeneinander und über mehrere Seiten.
- Mehrere Seitenarten im Druck: Mit „Alle Seiten drucken“ erscheinen alle Seiten eines Dokuments, jede mit dem Kopf und Fuß ihres Masters (auch in Word und Excel); ältere Fassungen drucken wie bisher nur die erste Seite.
- Dashboard-Widget „Vorlagen in Arbeit“: offene Entwürfe, die du gestalten darfst, und Vorlagen in Prüfung, die du freigeben darfst.

### Geändert
- Ausfüllformulare mit mehreren Seiten drucken jetzt alle ausgefüllten Seiten; PDF sowie ein neuer Word- oder Excel-Export können deshalb mehr Seiten haben als bisher.

### Behoben
- Bei Ausfüllformularen mit mehreren Seiten fehlten im PDF die Antworten ab der zweiten Seite.

## [0.82.445] – 2026-12-26

### Sicherheit
- Rüstzeiten und Stillstände sieht nur noch, wer das Ansichtsrecht (oder Bearbeiten) in der Abteilung der Anlage hat oder beteiligt ist – bei Stillständen auch die Anlagenverantwortlichen.
- Zeitbuchungen, Export, Anwesenheit, Protokolle und Projektbudget zeigen bei Vorgängen, die du nicht sehen darfst, „Vorgang einer anderen Abteilung“ statt des Titels; Zeiten und Summen bleiben gleich.
- Lagerbewegungen folgen derselben Sicht wie die Vorgangslisten: Das Verbot an der Person gilt auch dort, Aufgaben verlangen das Ansichtsrecht oder die Beteiligung.
- Die Zahlen je Kategorie zählen nur Vorgänge, die du sehen darfst; lassen sie sich nicht sicher zählen, werden sie ausgeblendet.
- Auch die Karte „Zu bestätigen“, die Zeiten-Schnittstelle und die Anzeige „steht“ an Anlagen verraten nichts mehr über Vorgänge, die du nicht sehen darfst.

### Behoben
- Wer an einem Vorgang nur beteiligt ist oder ihn nur bearbeiten darf, findet jetzt auch Menüpunkt, Kacheln, Widgets, App-Liste, Suche und Copilot dazu.
- Beteiligte sehen ihre Stillstände auch im klassischen Rahmen („Meine Stillstände“ unter der Auswertung).

### Geändert
- Die Vorgangslisten bleiben auch bei sehr vielen Vorgängen für Rollen mit Abteilung schnell.

## [0.82.444] – 2026-12-26

### Neu
- KI-Zugang „Einrichten“: Die KI legt auf Wunsch Checklistenvorlagen, Wartungspläne, Kategorien, Rüst- und Stillstandsgründe, Rüsttasten, Meldetexte und Standard-Fristen an oder ändert sie – neue Wartungspläne sind dabei ausgeschaltet.
- Seite KI-Zugang → „KI-Änderungen“: Jede Änderung der KI steht mit „Vorher → Nachher“ da und lässt sich 90 Tage lang zurücknehmen, solange seither niemand etwas geändert hat.
- Wartungsplan ein- oder ausschalten und die Tage bis zum Archivieren kann die KI nur vorschlagen; übernommen wird unter „KI-Vorschläge“.
- Dashboard-Kachel „KI-Änderungen“.
- Auf einen freien Tag legt die KI keinen Wartungstermin; sie bekommt den Arbeitstag davor genannt.

### Sicherheit
- Neues Recht „KI-Zugang (MCP): Einrichten“ (nur an Rollen mit „Rollen verwalten“) und eigener Haken „Einrichten“ beim Anlegen eines Schlüssels bzw. beim Freigeben; vorhandene Zugänge bekommen ihn nicht. Zusätzlich gilt immer das Recht der jeweiligen Seite samt Abteilung.

## [0.82.443] – 2026-12-26

### Neu
- Fälligkeiten von Tickets, Aufgaben und Wartungen fallen auf einen Arbeitstag: Liegt ein gerechneter Termin auf Wochenende, Feiertag, Betriebsruhe oder in der genehmigten Abwesenheit der zuständigen Person, wird er auf den letzten Arbeitstag davor gelegt.
- Wer von Hand einen freien Tag einträgt, wird gefragt: Vorschlag nehmen, trotzdem setzen oder abbrechen. Das gilt auch, wenn bei einem geplanten Wartungstermin nur die Person gewechselt wird und sie an dem Tag abwesend ist.
- Neue Seite „Verschobene Fälligkeiten“ (Vorgänge) und gleichnamiges Widget: alter und neuer Tag, Zurücksetzen und Bestätigen; ein inzwischen geänderter Termin wird dabei nicht überschrieben.
- Fällt der Grund weg, zum Beispiel ein stornierter Urlaub, geht die Fälligkeit wieder auf den ursprünglichen Tag.

### Geändert
- Vorhandene offene Termine ab heute werden nach dem Update einmalig auf Arbeitstage gelegt; erkennbar von Hand gesetzte bleiben und stehen unter „Bitte bestätigen“.
- Störungen, Maschinenstillstand und Termine aus dem Abgleich mit Fremdsystemen werden nie verlegt.

### Sicherheit
- Neues Recht „Verschobene Fälligkeiten ansehen“; Liste und Widget zeigen nur Vorgänge, die man sehen darf.

## [0.82.442] – 2026-12-26

### Neu
- Die Serverauslastung hat die Bereiche „Zwischenspeicher“ und „Nextcloud“ mit aktuellen Werten und Verlauf; das Widget zeigt dafür bei Bedarf eigene Ampeln.
- Die Kachel „Optimierung“ schlägt Speichergrenze und Verhalten des Zwischenspeichers vor und ändert beides nach Rückfrage, mit Verlauf und Zurücksetzen.
- Für die Datenbank zeigt die Serverauslastung Vorschläge zum Arbeitsspeicher mit Befehlen zum Kopieren; das PDH ändert an der Datenbank nichts.

### Geändert
- „Valkey installieren“ behält eine geänderte Speichergrenze und das Verfahren bei vollem Speicher bei.

### Behoben
- Zahlen auf der Serverauslastung stehen mit Komma statt mit Punkt.

### Sicherheit
- Den Zwischenspeicher ändert nur, wer die Warnungen der Serverauslastung und die Server-Einstellungen bearbeiten darf; der Update-Agent nimmt dafür nur eine Zahl im erlaubten Bereich und ein Verfahren aus fester Liste an.

## [0.82.441] – 2026-12-26

### Sicherheit
- Störungen, Tickets, Aufgaben und Wartung sieht nur noch, wer das Ansichtsrecht der Art in der Abteilung des Vorgangs hat oder daran beteiligt ist (bei Anlagen im Bau auch als Projektmitglied) – in Listen, Detailseiten, Druck, Export, Kalender, Dashboard, Anlagen-Historie, Suche, Copilot, KI-Zugang, App und Schnittstelle.
- Bearbeiten, Beheben oder Abschließen und der Bereichsadministrator zählen als Ansehen; ein Verbot des Ansichtsrechts an der Person geht vor. Die Abteilung der Rolle begrenzt wie bisher zusätzlich.
- Vorgänge ohne Zuständigen sieht, schließt und bebucht nur noch, wer das Ansichtsrecht hat, beteiligt ist oder sie als Broker verteilt. Wer das Verhalten von früher will, schaltet unter Verwaltung → Security „Vorgänge ohne Zuständigen für alle sichtbar“ ein.
- Alarm-Empfänger ohne Sicht auf den Vorgang sehen nur den Alarmtext und können annehmen; den Verweis auf den Vorgang gibt es erst mit Sicht. Ähnliche Störungen zeigen nur sichtbare Fälle; eine gespeicherte Analyse wird ausgeblendet, wenn eine ihrer Quellen nicht sichtbar ist.
- Auch Zeit buchen, Suche, Chat-Kommentare und jede Änderung an einem Vorgang verlangen, dass man ihn sehen darf.
- Anlagen-Übersicht und Trockenkammer-Statistik zählen dieselben Vorgänge, die auch in den Listen erscheinen.
- Rechte werden beim Update nicht verändert: Rollen ohne Ansichts-, Bearbeiten- oder Abschlussrecht einer Art sehen danach nur noch Vorgänge, an denen sie beteiligt sind – bitte vor dem Einspielen unter Rollen & Rechte prüfen.
- Die Alarmseite und Verweise im Chat zeigen Titel und Vorgang nur noch nach derselben Regel.

## [0.82.440] – 2026-12-26

### Neu
- Der Bereich Anlagen beginnt in der neuen Oberfläche mit einer Übersicht: Anlagen nach Rot, Gelb, Grün und Stillstand, die auffälligsten Anlagen, offene Störungen und Tickets, fällige Wartungen und Prüfungen; jede Zahl führt in die passende Liste.
- Neue Seite „Trockenkammern“ mit Vergleich der Kammern, Ausfällen je Motor und Bauteilgruppe, Monatsverlauf, Dauer bis zur Behebung, Ursachen, wiederkehrenden Ausfällen und letzten Wechseln, samt Export als CSV und Excel.
- Neue Dashboard-Widgets „Anlagen nach Zustand“, „Auffälligste Anlagen“ und „Trockenkammern: Ausfälle“.

### Sicherheit
- Die Statistik Trockenkammern hat ein eigenes Recht; es bekommt, wer bisher Anlagen und Auswertungen sieht (in der engeren der beiden Abteilungen, Einzelverbote gelten weiter), sowie die Bereichsverwaltung der Anlagen.

## [0.82.439] – 2026-12-26

### Neu
- Beim Fertigmelden eines Tickets zu einem Bauteil einer Trockenkammer wählst du „Repariert“ oder „Getauscht“; nur „Getauscht“ setzt den letzten Wechsel auf das Datum des Fertigmeldens.
- Am Bauteil steht „OK bestätigt am … durch …“ mit dem Ticket, im Reiter „Bauteile“, in der Kurzinfo der Schnellübersicht und in der Historie der Anlage.
- Rote Bauteile, deren Ticket schon erledigt ist, zeigen „Ticket erledigt, bitte bestätigen“ mit dem Knopf „OK bestätigen“.

### Behoben
- Wird das Ticket zu einem roten Bauteil gelöst oder geschlossen, springt das Bauteil jetzt auf OK, auf jedem Weg; wird das Ticket wieder geöffnet, wird es wieder rot.
- Ein Speichern im Reiter „Bauteile“ überschreibt nicht mehr, was sich seit dem Öffnen der Seite geändert hat und nicht angefasst wurde.

## [0.82.438] – 2026-12-26

### Neu
- Neue Seite „Serverauslastung“ unter Verwaltung: Prozessor, Arbeitsspeicher, Auslagerung, Laufwerke, Netzwerk, Laufzeit und Temperatur des PDH-Servers mit Ampel und Verlauf von einer Stunde bis zu einem Jahr.
- Verbrauch je Dienst und Datenbankwerte: Größe, Wachstum, Verbindungen, Trefferquote, größte Tabellen und, falls eingerichtet, langsame Abfragen.
- Warnungen mit einstellbaren Grenzen: PDH meldet einmal, wenn ein Wert kritisch wird, und einmal bei Entwarnung.
- Neues Dashboard-Widget „Serverauslastung“ mit vier Ampeln.
- Mit zwei Servern zeigt die Seite jeden Server für sich; dafür müssen beide auf diesem Stand sein.

### Sicherheit
- Die Serverauslastung sehen und die Warnungen einstellen kann nur, wer das neue Recht dafür hat; anfangs sind das nur Administratoren.
- Abfragetexte der Datenbank werden nur ohne eingesetzte Werte angezeigt.

## [0.82.437] – 2026-12-26

### Neu
- Der Server ist bereit für Ausfüllformulare in der PDH-App: Vorlagen laden, ohne Verbindung ausfüllen, mit Fotos und Unterschrift übertragen und abgeben. Die App selbst bekommt die Funktion mit einer eigenen App-Version.
- Am Formular, in den Listen und im Verlauf steht, dass es aus der App kommt.
- Bei einer Unterschrift ohne Verbindung gilt die Uhrzeit des Servers beim Empfang; die Uhrzeit laut Gerät steht zusätzlich dabei, auch im PDF.
- Das Dashboard-Widget „Meine Formular-Entwürfe“ zeigt deine angefangenen Formulare, auch die aus der App.

### Sicherheit
- Neues Recht „Formulare in der App ausfüllen“: Es bekommt, wer bisher die App nutzen und Formulare sehen durfte, in derselben Abteilung.
- Rechte, Abteilungsgrenze und Anlagen im Bau werden beim Übertragen und beim Abgeben noch einmal geprüft.
- Eine Unterschrift aus der App gilt nur für den Inhalt, den die Person gesehen hat (auch für den Inhalt jedes Fotos); sonst muss sie neu unterschreiben.
- „Formulare in der App ausfüllen“ und das Formularrecht müssen für dieselbe Abteilung gelten.
- Die Anlagenliste und das Scannen in der App nennen im Pfad keine Namen übergeordneter Anlagen mehr, die in fremden Abteilungen liegen oder für dich im Bau gesperrt sind.
- Ein neuer Entwurf aus der App geht nur mit einer Fassung, die heute gilt oder in den letzten 30 Tagen galt.
- Dieselbe Unterschrift lässt sich nicht in zwei Feldern eines Formulars verwenden, auch nicht am PC und am Terminal.
- Uploads aus der App werden erst nach der Prüfung von Gerät, Konto und Recht angenommen und sind gleichzeitig begrenzt.

## [0.82.436] – 2026-12-26

### Geändert
- In Claude stehen die Berechtigungen des PDH-Konnektors jetzt mit deutschen Namen, zum Beispiel „Vorgang anlegen“ statt „work_create“.

## [0.82.435] – 2026-12-26

### Behoben
- Eine Aufgabe mit gebuchter Zeit oder offener Arbeit am Terminal lässt sich auch über die Schnittstelle nicht mehr löschen; die Antwort nennt den Grund.
- Auf eine gelöschte Aufgabe lässt sich keine neue Zeit buchen und keine Arbeit beginnen, auch nicht, wenn sie gerade erst gelöscht wird; begonnene Arbeit lässt sich noch beenden.
- Wird eine Aufgabe gelöscht, während gerade eine Datei zu ihr hochgeladen wird, wird die Datei nicht gespeichert und das PDH meldet es.
- Kostenstellen lassen sich nicht zusammenführen, wenn die bleibende mehrere Ebenen unter der Dublette liegt oder ein Kreis entstünde; das PDH sagt, was erst umzuhängen ist.
- Beim Zusammenführen von Kostenstellen behalten die Unterstellen der Dublette ohne eigenen Stundensatz den bisher geerbten Satz, alte Buchungen werden nicht neu bewertet.
- Die Vorschau beim Zusammenführen nennt die betroffenen Unterstellen und wo bisher unbewertete Zeiten einen Stundensatz bekommen.

## [0.82.433] – 2026-12-26

### Neu
- Das PDH kann die Meldungen von Geräten im Netz empfangen (Syslog über UDP und TCP, üblich Port 514); der Empfang ist zunächst aus und wird unter Server-Einstellungen → Protokoll eingeschaltet.
- Die Meldungen stehen unter „Protokoll ansehen“ in der Quelle „Geräte im Netz“ und am IT-Asset im Reiter „Meldungen“ (neue Oberfläche).
- Angenommen wird nur, was von der IP-Adresse eines angelegten IT-Assets kommt; gespeichert wird höchstens 30 Tage und 2 GB.
- Das Dashboard-Widget „Geräte mit Fehlermeldungen heute“ nennt die Geräte mit Fehlern seit Mitternacht.

### Sicherheit
- Neues Recht „IT: Geräte-Meldungen ansehen“ (mit Abteilung), anfangs nur für Administratoren und die IT-Bereichsverwaltung.
- Kennwörter, Schlüssel und Token in Geräte-Meldungen werden schon beim Speichern unkenntlich gemacht.
- Damit der PDH-Dienst Port 514 öffnen darf, ohne als root zu laufen, erhält er beim Update genau das Recht für Ports unter 1024.

## [0.82.431] – 2026-12-26

### Neu
- Jedes Projekt hat in der neuen Oberfläche den Reiter „Ressourcen“: Person, Abteilung oder Fremdfirma mit Zeitraum und geplanten Stunden, daneben die gebuchten Stunden.
- Der Planer zeigt im Reiter „Projekteinsätze“ alle Einsätze der nächsten Wochen und weist auf Doppelbelegung und Abwesenheit hin, ohne etwas zu sperren.
- Das Dashboard-Widget „Ressourcen-Engpässe“ nennt Einsätze mit Doppelbelegung oder Abwesenheit.

### Sicherheit
- Personen und Abteilungen außerhalb der eigenen Abteilungsgrenze werden in den Ressourcen nicht genannt.
- Grund und offene Anträge einer Abwesenheit sieht in den Ressourcen nur, wer die Abwesenheiten der Person sehen darf; alle anderen lesen nur „abwesend“.

## [0.82.430] – 2026-12-26

### Neu
- Jedes Projekt hat in der neuen Oberfläche den Reiter „Budget“: Plan und Ist für Material, eigene Arbeitszeit, Fremdfirmen und Sonstiges, gelb ab 80 % und rot ab 100 %.
- Zeiten und Material der Projektaufgaben und der verbundenen Wartung zählen mit, jede Buchung genau einmal.
- Kostenstellen haben Stundensätze mit „gültig ab“ und Verlauf; jede Buchung zählt mit dem Satz ihres Tages, ohne Satz zeigt das Budget nur Stunden.
- Eine Rückgabe zählt im Budget mit dem mittleren Entnahmepreis des Teils im Projekt.
- Ändern zwei Personen den Plan gleichzeitig, überschreibt PDH nichts still, sondern meldet es.
- Werden Firmen zusammengeführt, werden ihre Projektpläne addiert.
- Werden Kostenstellen zusammengeführt, bleiben die Buchungen der behaltenen unverändert bewertet; Stundensätze der Dublette gelten nur für Zeiten, in denen für sie noch keiner galt, und die Vorschau zeigt, welche.
- Fehlt zu gebuchten Stunden ein Stundensatz, steht neben der Budget-Ampel „Stundensatz fehlt“.
- Kosten von Fremdfirmen und sonstige Kosten werden von Hand erfasst.
- Dashboard-Kachel „Budget über Plan“; die Kachel „Generalüberholungen“ zeigt die Budget-Ampel mit.

### Behoben
- Bleibt beim Verwerfen einer unklaren Lagerbuchung offen, ob sie noch läuft, wird sie danach nicht mehr unbemerkt doch verworfen.

### Sicherheit
- Neue Rechte „Projektbudget sehen“ und „Projektbudget bearbeiten“, je Abteilung. Durch das Update bekommen sie nur Administratoren, Asset-Manager, Manager und wer den Bereich Projekte verwaltet; Werker und Techniker nicht.

## [0.82.429] – 2026-12-26

### Neu

- Die KI kann das Löschen einer Aufgabe beantragen; gelöscht wird erst, wenn du den Antrag unter „KI-Zugang (MCP)“ → „Löschanträge“ selbst bestätigst (neue Oberfläche).
- Vor dem Bestätigen steht da, was an der Aufgabe hängt: Maßnahmen, Kommentare, Anhänge, Zeit- und Lagerbuchungen; die Kachel „KI-Zugang“ zeigt wartende Anträge.

### Sicherheit

- Beim Löschantrag stehen auch Ersteller, Anlagedatum, Status, Beschreibung, Verknüpfungen und offene Arbeit vom Terminal; hat die KI Titel oder Beschreibung kürzlich geändert, wird das mit dem früheren Wortlaut angezeigt.
- Läuft auf der Aufgabe noch Arbeit am Terminal oder kommt während des Löschens eine Buchung oder ein Anhang dazu, wird nicht gelöscht.
- Die Seite „KI-Zugang“ lässt sich nicht mehr in andere Seiten einbetten.
- Rechte, Konto und KI-Zugang zählen im Augenblick des Löschens; während des Löschens kommt keine Zeit, Terminal-Arbeit oder Datei mehr dazu.
- Verknüpfungen, die du nicht sehen darfst, werden beim Löschantrag nur erwähnt, ohne Art und Anzahl.
- Wird ein KI-Zugang zurückgezogen oder läuft er ab, sind seine Löschanträge sofort erledigt.
- Zum Bestätigen eines Löschantrags wird jedes Mal dein Kennwort verlangt, mit derselben Bremse gegen Fehlversuche wie bei der Anmeldung; ohne Kennwort (oder bei „Nur SSO“ ohne Ausnahme) lässt sich nur ablehnen.

- Ein Löschantrag gilt 24 Stunden und nur für deine eigene Anmeldung im Browser – nicht mit Schlüssel, App, Terminal, Leitstand oder Karte.
- Löschen darf nur, wer Aufgaben in der Abteilung endgültig löschen darf; das wird beim Beantragen und beim Bestätigen geprüft, ebenso Anlage im Bau, Archiv und ob sich die Aufgabe inzwischen geändert hat.
- Aufgaben mit gebuchter Zeit werden so nicht gelöscht; Störungen und Tickets lassen sich weiterhin gar nicht löschen.

## [0.82.428] – 2026-12-25

### Neu

- Protokolle, abgegebene Ausfüllformulare, Ausgabeschein, Arbeitsschein, Prüfprotokoll und Schichtplan lassen sich in der neuen Oberfläche neben dem PDF auch als Word- oder Excel-Datei herunterladen – mit denselben Rechten wie beim PDF.
- In Word stehen Firmenkopf und Fuß in der Kopf- und Fußzeile, in Excel sind Zahlen und Datumswerte echte Werte.
- Stornierte Formulare tragen in Word und Excel deutlich den Vermerk „STORNIERT“ mit Datum.

## [0.82.427] – 2026-12-25

### Neu
- Claude lässt sich mit der eigenen PDH-Anmeldung verbinden, ohne Schlüssel zu kopieren: „Mit Claude verbinden“ auf der Seite KI-Zugang, Freigabe mit Kennwort, 90 Tage gültig, jederzeit zurückziehbar. Die Verwaltung schaltet die Verbindung von außen erst ein (Standard: aus).
- Die KI kann Störungen, Tickets und Aufgaben anlegen, ändern, kommentieren, abschließen und wieder öffnen – nur mit den eigenen Rechten, sichtbar im Verlauf als „über den KI-Zugang“; gelöscht wird nie.
- Dashboard-Kachel „KI-Zugang“ mit den eigenen gültigen Zugängen und Hinweis vor dem Ablauf.

### Geändert
- Die Seite KI-Zugang ist im neuen Rahmen wie die anderen Seiten aufgebaut: Baum links, ein Bereich in der Mitte, Aktionen im Menüband.
- Sehr lange Antworten an die KI werden gekürzt und als gekürzt gekennzeichnet.

### Sicherheit
- Neue Rechte „Claude über die Anmeldung verbinden“ (an Rollen mit dem KI-Zugang) und „Störungen, Tickets und Aufgaben anlegen und ändern“ (an Rollen mit dem Schreibrecht des KI-Zugangs).
- Vorhandene Schlüssel „lesen und schreiben“ dieser Personen können die neuen Vorgangs-Werkzeuge sofort nutzen.
- Die Abteilungsgrenze für Administratoren gilt in der App und beim KI-Zugang auch dann, wenn die Person am Vorgang beteiligt ist.
- Solange ein Kennwortwechsel fällig ist, lässt sich Claude nicht verbinden und kein KI-Zugang nutzen.
- Nach Kennwort-, Rollenwechsel oder Sperre stehen Verbindungen in der Liste als zurückgezogen.
- Offene Verbindungsanfragen sind je Absender begrenzt, und Kommentare über den KI-Zugang brauchen dasselbe Recht wie im PDH.
- Verbindet sich ein Programm auf dem eigenen Rechner, zeigt die Freigabeseite Adresse und Port und nennt es nicht „Claude“.
- Ändert jemand einen Vorgang, während die KI schreibt, ändert oder öffnet sie nichts.
- Je Verbindung gilt immer nur eine Token-Kette, und das Ausschalten der Verbindung von außen greift auch bei gleichzeitigen Anfragen.

## [0.82.426] – 2026-12-25

### Neu
- Du gestaltest Kopf und Fuß einmal für die ganze Firma, getrennt für Hochformat und Querformat, im Designer mit Prüfung und Freigabe.
- Je Vorlage wählst du für Kopf und Fuß: Firmenkopf, eigener oder ohne – im Designer und im bisherigen Editor.
- Die neue Startseiten-Kachel „Dokumente mit eigenem Kopf oder Fuß“ zeigt, welche Vorlagen vom Firmenkopf abweichen.

### Geändert
- Alle Protokolle, Scheine, Ausfüllformulare und der Schichtplan drucken den freigegebenen Firmenkopf, auch Vorlagen, die schon freigegeben waren, und der Schichtplan auch im Rückfall; früher angepasste Köpfe bleiben gespeichert und gelten mit der Wahl „eigener“ wieder.
- Freigegebene Protokolle und abgegebene Formulare bleiben unverändert.
- Auf dem Schichtplan steht im Fuß die Dokumentnummer, aber keine Zeile „Freigegeben von“.

### Behoben
- In Vorschauen und Ausfüllformularen erscheint keine leere Zeile „Freigegeben von am 01.01.0001“ mehr.

### Sicherheit
- Neues Recht „Firmenkopf gestalten“ (nur für alle Abteilungen); beim Update erhält es, wer „Formulare verwalten“ überall hat.

## [0.82.425] – 2026-12-25

### Neu

- Unter Protokollierung gibt es den Wochenbericht Vorgänge: Kennzahlen, Störungen, Tickets, Aufgaben, Wartungen, Rüstzeiten und Stillstände einer Woche für eine Abteilung, eine Anlage oder das ganze Unternehmen (nur neue Oberfläche).
- Die Vorgangsplanung zeigt als Protokoll, was in den nächsten Wochen ansteht, die Last je Person, nicht Zugewiesenes und Überfälliges (nur neue Oberfläche).
- Beide Berichte lassen sich freigeben, senden und über den Zeitplan automatisch als Entwurf anlegen.
- Das neue Dashboard-Widget „Protokolle zur Freigabe“ zeigt die Entwürfe, die du freigeben darfst.

### Sicherheit

- Ein Wochenbericht oder eine Planung enthält nur Vorgänge, die die erstellende Person sehen darf, und öffnet sich nur für Personen, die alle enthaltenen Vorgänge sehen dürfen.
- Eine Trigger-Regel mit Abteilung trifft einen Bericht nur, wenn sein Bereich ganz in dieser Abteilung liegt, nie den Bericht für das ganze Unternehmen.

## [0.82.424] – 2026-12-25

### Neu

- Generalüberholung: Im neuen Rahmen lässt sich an einer Wartung oben der Haken „Generalüberholung“ setzen und dabei ein Projekt anlegen oder ein vorhandenes Projekt derselben Anlage verbinden – am Projekt ebenso mit einer Wartung.
- Haken entfernen löst nur die Verbindung, gelöscht wird nichts.
- Haben Wartung und Projekt nachträglich verschiedene Anlagen, weist die Karte darauf hin.
- Wer beim Abschließen der Wartung das verbundene Projekt noch offen hat, bekommt einen Hinweis; das Projekt wird von Hand abgeschlossen.
- Neues Widget „Generalüberholungen“ mit laufenden und kommenden Generalüberholungen und ihrem Termin.

### Sicherheit

- Verbinden und Lösen brauchen die Rechte „Wartung bearbeiten“ und „Projekte bearbeiten“ in der jeweiligen Abteilung; wer die Gegenseite nicht sehen darf, sieht nur „verbunden“, ohne Titel und Stand.

## [0.82.421] – 2026-12-25

### Neu

- Projektmodus freigeschaltet: Eine Anlage lässt sich „im Bau“ setzen (Karte „Projektmodus“ an der Anlage, Sonderrecht „Anlagen im Bau“); dann sehen sie und ihre Unteranlagen nur die Personen des Projekts.

### Sicherheit

- Wartungsprotokolle, ihre Kopien, Stationsfotos und Zahlen im Archiv eines Rundgangs mit einer Station an einer Anlage im Bau sehen nur noch Personen mit Zugang zu dieser Station.
- Die Rückmeldung nach einer Wartung nennt Prüfpunkte einer Station im Bau nur noch Personen, die die Station sehen dürfen.
- Eine laufende Verbindung zum Bediengerät (HMI) endet, sobald die Person keinen Zugang mehr zur Anlage hat.
- Ausgefüllte Formulare und Entwürfe zu einer Anlage im Bau oder zu ihren Vorgängen sehen nur noch Personen mit Zugang.
- Eine früher gespeicherte Störungsanalyse, die Fälle an einer Anlage im Bau nennt, wird Außenstehenden nicht mehr gezeigt und beim Umwandeln nicht in den Verlauf übernommen.
- Auswertungen über das Werk (Stillstände, Rüstzeiten, Zeiten in der Statistik) zählen Anlagen im Bau nicht mehr mit.

## [0.82.420] – 2026-12-25

### Neu

- Protokoll ansehen: Grafana, n8n, code-server und Gitea sind als Quellen wählbar, als Container oder als Dienst am Server; das Widget „Fehler im Protokoll“ zählt ihre Fehler mit.

### Behoben

- Widget „Fehler im Protokoll“: Ein nicht eingerichtetes Nextcloud, nginx oder PostgreSQL erscheint nicht mehr unter „Nicht gelesen“.

### Sicherheit

- Server-Protokoll: Verschlüsselungsschlüssel (z. B. von n8n) werden vor der Anzeige unkenntlich gemacht.

## [0.82.419] – 2026-12-25

### Geändert

- Abgleich: Ist der Lösungsverlauf länger als die Spalte im Fremdsystem, fallen jetzt die ältesten Einträge weg statt der neuesten; ein Hinweis am Anfang zeigt, dass Älteres gekürzt ist.

## [0.82.418] – 2026-12-25

### Neu

- Tailnet: Die Taste „Tailnet-Zugang einrichten“ (Menüband und Karte, neuer Rahmen) richtet „tailscale serve“ für https über den Update-Agenten ein und trägt den Tailnet-Namen des Servers ein.
- Widget „Tailnet-Zugang“ für die Startseite: zeigt, ob der Server über Tailscale mit https erreichbar ist.

### Sicherheit

- Den Tailnet-Zugang richtet nur ein Administrator mit dem Recht „Server-Einstellungen“ ein. Eine vorhandene andere Einstellung auf Port 443 wird erst gezeigt und nur nach Bestätigung ersetzt.

## [0.82.417] – 2026-12-25

### Geändert

- Grafana: Die mitgelieferten Dashboards zählen Störungen, Tickets und Aufgaben mit dem Kennzeichen „geplant in produktionsfreier Zeit“ wie das PDH nicht mehr als offen, neu, erledigt oder überfällig, sondern getrennt als „geplant“; in Durchlaufzeit, Schweregrad und Priorität bleiben sie außen vor. Eigene Dashboards nutzen dafür die neuen Sichten `stat.faults_planned`, `stat.tickets_planned` und `stat.tasks_planned` (Spalte `planned`).

## [0.82.416] – 2026-12-25

### Neu

- Widget „Fehler im Protokoll“: zeigt Anzahl und neueste Fehler der letzten 24 Stunden aus dem PDH und den Diensten am Server, mit Sprung in die gefilterte Liste; nur für Administratoren mit dem Recht „Server-Protokoll ansehen“.

## [0.82.415] – 2026-12-25

### Neu

- Benutzerverwaltung: „Benutzer“ öffnet mit dem Recht „Benutzer verwalten“ zuerst eine Übersicht mit Widgets (aktive und deaktivierte Konten, nie angemeldet, offene Punkte, nach Abteilung und Rolle, zuletzt angemeldet). Die Widgets gibt es auch für die Startseite.

### Geändert

- Neue Oberfläche: Nach dem Speichern bleibt die Seite im Bearbeiten und an derselben Stelle (Reiter, Scrollstand, Aufgeklapptes, Auswahl im Baum); verlassen wird das Bearbeiten erst mit „Abbrechen“, „Übersicht“ oder beim Wechsel auf eine andere Seite.
- **Rollen & Rechte**, **Abgleich-Profile** und Dokumente im **Design-Arbeitsplatz** öffnen in der neuen Oberfläche zuerst als Übersicht; bearbeitet wird über den Stift **Bearbeiten** im Menüband. So ändert niemand versehentlich Daten.
- Bei **Rollen & Rechte** wird im Bearbeiten nichts mehr sofort gespeichert: **Speichern** im Menüband sichert alle Änderungen, **Abbrechen** verwirft sie.
- Das Formular **Neues Profil** beim Abgleich erscheint erst nach **Neues Profil**.

### Behoben

- IT-Assets: „Speichern“ im Menüband sichert jetzt auch das Bearbeiten-Formular eines Geräts.

## [0.82.414] – 2026-12-25

### Neu

- Bei Wartungen und Aufgaben planst du mit **Anlage steht dafür** einen Stillstand mit Beginn und Ende.
- Geplante Stillstände stehen auf der Anlagenseite und im Kalender (Ebene **Geplante Stillstände**).
- Beim Arbeitsbeginn fragt PDH „Steht die Anlage jetzt?“, nach dem Abschluss „Läuft sie wieder?“ – bei Ja beginnt bzw. endet ein echter Stillstand, auch am Terminal.
- Stillstandsauswertung, Infobildschirm und Grafana zeigen geplante und ungeplante Stillstände getrennt.
- Neues Startseiten-Widget „Geplante Stillstände“ (laufende und kommende); „Laufende Stillstände“ kennzeichnet geplante.

### Behoben

- Die Update-Prüfung bricht nicht mehr mit „context deadline exceeded“ ab, wenn GitHub für den Vergleich länger braucht; jede Abfrage hat jetzt ihr eigenes Zeitlimit.

## [0.82.413] – 2026-12-25

### Neu

- Betriebsmittel haben jetzt eine Art: Rückgabeartikel, Hilfsmittel oder Hilfsstoff, einstellbar am Teil und unter „Ausgabestellen“.
- Rückgabeartikel werden mit Rückgabedatum ausgegeben (vorbelegt aus der Leihdauer, änderbar), auch am Terminal.
- Die Übersicht „Geliehen“ zeigt offene Leihen an der Ausgabestelle, an der Person und am Teil; Überfälliges ist rot.
- Die ausleihende Person wird am Tag vor dem Termin erinnert; bei Überfälligkeit erfahren es die Verantwortlichen ihrer Gruppe oder Abteilung und der Ausgabestelle, danach wöchentlich.
- Verantwortliche können eine Leihe verlängern oder als Bruch bzw. Schwund ausbuchen, mit oder ohne Kosten für die Person, und eine Ausbuchung wieder aufheben.
- Jede Ausgabestelle kann eine verantwortliche Person bekommen.
- Neue Dashboard-Widgets „Geliehen“ (Zahl offener und überfälliger Leihen) und „Offene Leihen“ (Liste).
- Anlagen zeigen im Reiter „Betriebsmittel“ die darauf und darunter gebuchten Ausgaben, Rückgaben und Schwund mit Kosten.

### Geändert

- Rückgabeartikel kosten bei der Ausgabe nichts mehr; frühere Ausgaben bleiben unverändert.
- Der Haken „Rücknahme“ heißt jetzt „Art“; Teile mit Haken sind Rückgabeartikel, alle anderen Hilfsmittel.

## [0.82.412] – 2026-12-25

### Neu

- Neue Dashboard-Kachel „Anlagen im Bau“: Beteiligte sehen ihre Anlagen im Projektmodus mit Projekt und Link. Sie bleibt leer, bis der Projektmodus freigeschaltet ist.

### Sicherheit

- Vorbereitung Projektmodus (noch nicht einschaltbar): Anlagen im Bau bleiben für Nicht-Beteiligte auch in Schnittstelle, App, Copilot und KI-Zugang, Terminals, Lager und Stücklisten, Abgleich, Import und Export sowie bei berechneten Werten verborgen oder gesperrt.

## [0.82.411] – 2026-12-25

### Neu

- „Protokoll ansehen“ zeigt wahlweise auch die Meldungen von Update-Agent, nginx, PostgreSQL, Cloudflare-Tunnel, Tailscale, WireGuard, Valkey, Ausfallschutz und Nextcloud – nach Zeit gemischt, mit Filter und Download.

### Sicherheit

- Kennwörter, Schlüssel und Token in diesen Meldungen werden unkenntlich gemacht; Zugriff hat nur, wer das Server-Protokoll ansehen darf.

## [0.82.410] – 2026-12-25

### Geändert

- Der Knopf „Alle aufklappen“ ist entfallen (Bäume, Anlagen- und Lagerortseite): offen ist immer nur ein Ast. „Alle zuklappen“ bleibt.

### Behoben

- Die Weiterleitung /git/ zu Gitea ging nach einem Zertifikatslauf verloren. Die vom PDH geschriebene nginx-Seite bindet sie jetzt selbst ein.

## [0.82.409] – 2026-12-25

### Neu

- Solange es etwas zu speichern gibt, ist die Taste **Speichern** im Menüband farbig hinterlegt und umrandet (neue Oberfläche).
- Rahmen, Farben, Transparenz und ruhiges Blinken stellst du im Benutzermenü unter **Darstellung** → **Speichern-Taste** ein; **wie Firmenvorgabe** stellt die Vorgabe wieder her.
- Die Firmenvorgabe dafür steht unter Verwaltung → Gestaltung.

## [0.82.408] – 2026-12-24

### Behoben

- **Speichern** im Menüband speichert jetzt auch Eingaben in Karten mit eigenem Knopf, zum Beispiel im Reiter Cloudflare-Tunnel (Ziele im Tunnel, Verschlüsselung der Domain, SSH-Zugang, Zertifikatsnamen).
- Sind mehrere Formulare geändert, speichert **Speichern** alle nacheinander statt nur eines; die übrigen Eingaben gehen dabei nicht mehr verloren.
- Fehlt ein Pflichtfeld, klappt das PDH den Bereich auf, springt zum Feld und nennt es. Lehnt der Server ab, steht der Grund in der Statusleiste; die übrigen geänderten Formulare werden trotzdem gespeichert.
- Auf Seiten, auf denen **Speichern** im Menüband bisher grau war, weil jedes Formular seinen eigenen Knopf hat, speichert die Taste jetzt ebenfalls.
- Im Reiter **Zwischenspeicher** ist **Speichern** im Menüband nicht mehr grau.

## [0.82.407] – 2026-12-24

### Neu
- Den Verwaltungsbaum ordnet die Firma jetzt selbst: Unter „Stammdaten & Gestaltung › Verwaltungsbaum ordnen“ Gruppen und Einträge ziehen oder mit Knöpfen verschieben, auch in eine andere Gruppe. „Zurücksetzen“ stellt die Vorgabe wieder her.

### Sicherheit
- Neues Recht „Verwaltungsbaum ordnen“ (nur überall wirksam). Rollen und Personen mit „Oberfläche: Vorgaben für Firma und Rollen“ bekommen es; an der Sicht auf die Seiten ändert die Ordnung nichts.

## [0.82.406] – 2026-12-24

### Neu
- Neue Oberfläche: Neben dem Baum steht ein Hintergrundbild, solange nichts gewählt ist oder eine Liste leer ist. Unter Server-Einstellungen → Erscheinungsbild lädst du ein eigenes Bild hoch und stellst die Transparenz ein (Vorgabe 85 %); ohne eigenes Bild gilt das Bild der Anmeldeseite.

## [0.82.405] – 2026-12-24

### Geändert

- Ein Klick im Baum auf eine Person, ein Ersatzteil, ein Messmittel oder einen Prüfplan öffnet jetzt gleich die Übersicht des Datensatzes, statt nur die Zeile in der Liste aufzuklappen.
- Bearbeitet wird nur noch über den Stift: Prüfpläne und IT-Assets zeigen in der neuen Oberfläche zuerst die Übersicht, das Formular öffnet erst „Bearbeiten“.

## [0.82.404] – 2026-12-24

### Geändert
- In allen Bäumen der neuen Oberfläche, auch im Verwaltungsbaum, siehst du beim Öffnen nur die Hauptgruppen bzw. den Weg zum gewählten Eintrag.
- Im Baum ist immer nur ein Ast offen: Klappst du einen anderen auf, schließt der bisherige; die Suche zeigt weiterhin alle Treffer.

## [0.82.403] – 2026-12-24

### Behoben
- Der Auto-Logout zählt ab deiner letzten Eingabe in allen PDH-Fenstern und eingebetteten Seiten gemeinsam: Maus, Tippen, Berührung, Wischen, Mausrad und Tastatur. Ein unbedientes zweites Fenster meldet dich nicht mehr ab.

## [0.82.402] – 2026-12-24

### Neu
- Jede Person kann den Bildschirmschoner im Benutzermenü für sich ein- oder ausschalten; die Einstellung der Firma ist nur noch die Vorgabe.

### Geändert
- Mit diesem Update steht die Vorgabe der Firma auf „aus“ (nicht, wenn Windows-PCs mit dem Bildschirmschoner gekoppelt sind).

### Sicherheit
- Neues Recht „Bildschirmschoner für sich selbst ein- oder ausschalten“, alle bisherigen Rollen haben es.

## [0.82.401] – 2026-12-24

### Behoben
- Neue Oberfläche: Wer das Server-Protokoll sehen darf, kommt über den Reiter „Protokolle“ im Menüband wieder dorthin; die Wartungs- und Zeitprotokolle stehen unter „Protokollierung“.

## [0.82.400] – 2026-12-24

### Neu
- Störungen, Tickets und Aufgaben lassen sich als „geplant in produktionsfreier Zeit“ kennzeichnen und wieder freigeben (Menüband bzw. Detailseite); das Kennzeichen steht in Detailseite, Kurzansicht, Liste und Board.
- Die Listen haben dafür den Filter „Geplant (produktionsfrei)“.

### Geändert
- Gekennzeichnete Vorgänge zählen in Kennzahlen, Verlaufsdiagramm, Statistik-Folien, Jahres-Dashboard, Anlagen-Schnellübersicht und Terminal nicht mehr als offene Störung, Ticket oder Aufgabe, sondern getrennt als „geplant“. Stillstände bleiben unverändert.

### Sicherheit
- Neue Rechte „als geplant in produktionsfreier Zeit kennzeichnen“ je für Störungen, Tickets und Aufgaben (mit Abteilungsebene). Wer die Art bisher bearbeiten durfte, hat das Recht in derselben Abteilung.

## [0.82.399] – 2026-12-24

### Neu
- Zeitbuchungen werden automatisch geteilt in „während der Produktion“ und „produktionsfrei“ – in der Liste, in den Zeiten an Anlage, IT-Gerät und Vorgang und in den CSV-Exporten.
- Core-Einstellungen → Zeiterfassung: Faktoren für produktionsfreie Zeit (werktags, Samstag, Sonntag, Feiertag) für die gewerteten Stunden; ändern nur mit „Zeiterfassung verwalten“.

## [0.82.398] – 2026-12-24

### Geändert
- Die Grafana-Dashboards „Betrieb gesamt“ und „Anlagen & Energie“ zeigen Stillstände in Produktionszeit und daneben die Dauer nach Uhrzeit.
- Das Grafana-Dashboard „Vorgänge“ zeigt die Durchlaufzeit von Störungen und Tickets ebenso in Produktionszeit und nach Uhrzeit; bei Störungen zählt sie ab der Meldung.
- Die Aufteilungen nach Stillstandsgrund, Anlage und Abteilung sind dort Balkendiagramme mit beiden Werten (vorher Ring- und Balkenanzeige).

## [0.82.397] – 2026-12-24

### Neu
- Stillstände zeigen die Produktionszeit und daneben die Dauer nach Uhrzeit (Auswertung, Liste, Lesebereich, CSV-Export, Folie „Statistik Stillstände“).
- Störungen, Tickets und Aufträge zeigen in der Detail- und Kurzansicht Produktionszeit und Dauer nach Uhrzeit von der Meldung bis zur Erledigung.

### Geändert
- Die Folie „Statistik Stillstände“ und die Startseiten-Liste „Laufende Stillstände“ rechnen in Produktionszeit; Stillstände ganz außerhalb davon zählt die Folie nicht.

## [0.82.396] – 2026-12-24

### Sicherheit
- Der Windows-Bildschirmschoner (Gerät zuordnen, Verteilcode erzeugen, PC koppeln und anmelden) geht jetzt auch über das Tailnet, ohne dass dafür etwas eingestellt werden muss; von außerhalb und über Cloudflare bleiben Zuordnen, Verteilcode und Koppeln gesperrt.
- Das Bildschirmschoner-Programm für Windows hat die Version 1.1.3 (Hinweistext „Nur im Firmennetz oder Tailnet“).

## [0.82.395] – 2026-12-24

### Neu

- Arbeitszeiten: Eine Ausnahme lässt sich auf ein weiteres Datum oder auf Wochentage eines Zeitraums kopieren.
- Instandhaltung → Wartungsregeln: Vorgabe der Produktionszeit (Mo–Fr 07:00–14:30, Pause 12:00–12:30) für Anlagen ohne eigene Arbeitszeiten.

### Geändert

- Stillstandsauswertung: Feiertage und Betriebsruhe zählen nicht mehr mit, und Anlagen ohne Arbeitszeiten rechnen mit der Vorgabe statt rund um die Uhr. Das wirkt auch auf zurückliegende Zeiträume.

## [0.82.394] – 2026-12-24

### Behoben

- Grafana 13: Betrachter und Wandbildschirme bekommen wieder Zahlen – ihre Abfragen wurden abgelehnt.

### Sicherheit

- Grafana 13: Die Grenzen für personenbezogene und nicht freigegebene Dashboards gelten auch auf den neuen Zugriffswegen von Grafana.

## [0.82.393] – 2026-12-24

### Behoben

- Zusatzdienste: code-server meldete „Prüfung fehlgeschlagen“, weil er mehr Versionen hat, als Docker Hub ohne Anmeldung herausgibt. Die Liste kommt dann vollständig aus der Docker-Registry.
- Grafana: Ein erneutes Ausführen von `install-grafana.sh` setzt eine neuere laufende Version nicht mehr auf 11.2.0 zurück.

## [0.82.392] – 2026-12-24

### Behoben

- Server-Einstellungen: Nach einem Knopf, dessen Antwort die ganze Karte neu lädt, blieb „Speichern läuft …“ stehen und der nächste Klick wurde eine Minute lang verworfen – zum Beispiel „Trotzdem aktualisieren“ bei den Zusatzdiensten.

## [0.82.391] – 2026-12-24

### Behoben

- Datensicherung: Sicherungen von vor Version 0.82.319 lassen sich wieder zurückspielen; die damals am Benutzer hinterlegten Karten kommen als angelernte Karten mit.

### Sicherheit

- Bildschirmschoner: Wird an einer freigegebenen Folie Textfarbe, Hintergrundfarbe oder Schrift ohne das Freigaberecht geändert, ist die Freigabe wieder aufgehoben.
- Die Systemrollen „Terminal“ und „Bildschirmschoner“ verlieren die versehentlich mitvergebenen Rechte für Messenger-Kanäle und die Wahl der Startseite.

## [0.82.390] – 2026-12-24

### Behoben

- Zusatzdienste: Die Nachfrage vor einem Update steht jetzt direkt beim angeklickten Dienst. Bisher stand sie ganz oben in der Karte, wurde übersehen, und das Update (z. B. n8n) schien sich nie einzuspielen.

## [0.82.389] – 2026-12-24

### Sicherheit

- Statistik: Wer Grafana nicht bearbeiten darf, sieht nur noch die Zahlen der eigenen Abteilung samt Unterabteilungen. Anlagen ohne Abteilung und personenbezogene Auswertungen sehen nur Personen mit Bearbeitungsrecht; gebuchte Stunden zählen zur Abteilung der Person. Wer keiner Abteilung zugeordnet ist, sieht keine Zahlen. Nach dem Update einmal `sudo bash scripts/install-grafana.sh` ausführen.

## [0.82.388] – 2026-12-24

### Geändert

- Leitstand ohne Anmeldung: Die Hinweisseite zeigt das Hintergrundbild der Anmeldeseite und in der Mitte ein Feld mit Text und Anmelde-Link.

### Behoben

- Statistik: Die Dashboards mit der Datenquelle „PDH Statistik“ blieben leer, wenn der Datenbankbenutzer des PDH keine Benutzer anlegen darf. Die Einrichtung (`install-grafana.sh`) legt die Statistik-Benutzer jetzt selbst an.

### Sicherheit

- Grafana: Dashboards bearbeiten (auch die Datenbank eines Panels wechseln) darf nur noch, wer das neue Recht „Statistik: Dashboards in Grafana bearbeiten“ hat – Administrator, Bereichsadministratoren und Instandhaltungsleiter. Alle anderen sehen nur an; die Kostenstellenverwaltung allein genügt nicht mehr.
- Grafana: Die Datenquelle „PDH“ (alle Tabellen) ist nur noch mit diesem Recht nutzbar. „PDH Übersicht“ liest dafür aus den geprüften Statistik-Sichten; eigene Dashboards auf „PDH“ sehen Betrachter nicht mehr.

## [0.82.387] – 2026-12-24

### Neu

- Ausfüllformulare am Terminal: Kachel „Formular“ – nach Karte oder Anmeldung wird Schritt für Schritt ausgefüllt, unterschrieben und abgegeben; Entwürfe bleiben erhalten.
- Die Funktion „Formular ausfüllen“ schaltest du je Terminal ein (nach dem Update ist sie aus). Es zählen die Rechte der angemeldeten Person.

## [0.82.386] – 2026-12-24

### Behoben

- Security, Mailversand: Der Hinweis „übernommen aus PDH_SMTP_INSECURE“ verschwindet, sobald du die TLS-Prüfung selbst schaltest.
- Security, Mailversand: Wird die TLS-Einstellung gespeichert, während das PDH sie gerade liest, gilt jetzt sofort der neue Wert.

## [0.82.385] – 2026-12-23

### Neu

- Handbuch: Zwei neue Skizzen zeigen die Kombinationsansicht (Reiter mit Haken) und das Menüband des Designers.

## [0.82.384] – 2026-12-23

### Neu

- E-Mail-Eingang: Antwortet der Absender auf die Eingangsbestätigung (Bezugscode im Betreff), wird die Antwort als Kommentar an das Ticket bzw. die Störung gehängt – samt geprüften Anhängen, ohne zitierten Verlauf und mit Hinweis an die zugewiesene Person.
- E-Mail-Eingang: Antworten von anderen Absendern, mit unbekanntem Bezugscode oder auf abgeschlossene Vorgänge warten in der Prüfliste; dort gibt es den neuen Knopf „Als Kommentar anhängen“.
- E-Mail-Eingang: Schlüsselwörter im Betreff bestimmen die Art – je Postfach einstellbare Störungswörter und Ticketwörter (Vorgabe wie bisher „Störung“).
- E-Mail-Eingang: Sperrliste mit einzelnen Adressen und ganzen Domains; „Domain sperren“ in der Prüfliste, Pflege und Sperre aufheben in den Einstellungen, die Prüfliste zeigt die gesperrten Absender.
- E-Mail-Eingang: Aufbewahrung mit einstellbaren Fristen (offene Mails der Prüfliste 30, verworfene Mails 30, Nachweis angelegter Mails 365 Tage) und täglichem Aufräumen; „Jetzt aufräumen“ in den Einstellungen, Ergebnis im Server-Protokoll.

### Sicherheit

- E-Mail-Eingang: Eine Antwort wird nur dann automatisch angehängt, wenn sie vom selben Absender kommt, der die Bestätigung bekam, die Absenderprüfung besteht und der Vorgang offen ist – ein erratener oder weitergeleiteter Bezugscode schleust keine Kommentare ein.
- E-Mail-Eingang: Das Aufräumen berührt nur Daten des E-Mail-Eingangs; Anhänge an Tickets und Störungen bleiben erhalten.

## [0.82.383] – 2026-12-23

### Behoben

- Das Skript `scripts/setup-claude-access.sh` erkennt jetzt, ob Grafana als Docker-Container oder als Dienst läuft, und erlaubt den Neustart entsprechend.

## [0.82.382] – 2026-12-23

### Neu

- Zurück-Pfeile auf jedem Fenster: In der Kopfzeile links neben dem Logo springst du mit den Pfeilen zur zuletzt geöffneten Seite zurück oder wieder vor. Der dritte Knopf mit dem Verlaufssymbol (und ein Rechtsklick auf die Pfeile) zeigt die Merkliste der letzten 20 Seiten dieser Sitzung mit Titel und Uhrzeit – ein Klick springt direkt dorthin. Die Liste bleibt nur in deinem Browser, wird beim Abmelden und beim Schließen des Tabs gelöscht; Tasten: Alt+Umschalt+← / → / ↓. Im neuen Rahmen steht dasselbe auch im Menüband unter Ansicht → Verlauf.

### Geändert

- Klassischer Rahmen: Die Kopfleiste hat links die Verlaufspfeile; bei wenig Platz blenden sie sich als Erstes aus.

## [0.82.381] – 2026-12-23

### Neu

- Designer-Übernahme: Mehrere Master gehen jetzt, solange alle Seiten denselben nutzen; die übrigen Master bleiben unberührt.
- Designer-Übernahme: Eine Firmenvorlage mit gesperrten Teilen wird übernommen, solange keine Ableitung darauf aufbaut (die Sperren bleiben erhalten).
- Designer-Übernahme: Ein Schichtplan oder eine Mail ohne Angaben bekommt im Entwurf die mitgelieferten Angaben ergänzt; gedruckt und versendet wird wie bisher.
- Designer-Übernahme: Scheitert nur der Gleichheitsnachweis, zeigt die Liste unter „Trotzdem umwandeln (Vorschau)“ Zeile für Zeile, was sich ändern würde; nach deiner Bestätigung entsteht ein Entwurf, die freigegebene Revision bleibt unverändert.

### Geändert

- Designer-Übernahme: Vorlagen, die der Designer nicht bearbeiten kann (zum Beispiel Ableitungen), gelten nie als übernommen, auch wenn sie schon Kennungen tragen; so lassen sich die alten Editoren nicht ausblenden, solange eine Vorlage nur dort zu bearbeiten ist.
- Designer-Übernahme: Ein Dokument ohne Revision hält die Übernahme nicht mehr auf.

## [0.82.380] – 2026-12-23

### Neu

- Telegram-Bot mit Firmenlogo: Das Firmenlogo schickt der Bot einmal zur Begrüßung – nach dem Koppeln und bei /start oder /hilfe ohne Kopplung, nie bei Hinweisen. Unter Verwaltung → Messenger lässt sich das mit „Firmenlogo im Bot senden“ ausschalten; ohne Logo oder bei einem Fehler bleibt es beim Text.

## [0.82.378] – 2026-12-23

### Neu

- Neues Skript `scripts/setup-claude-access.sh`: richtet auf einem Server einen eingeschränkten Zugang für den KI-Assistenten ein (nur lesen, drei Dienste neu starten) und nimmt ihn mit `--entfernen` wieder zurück.

### Behoben

- Die neuen Grafana-Dashboards (Vorgänge, Anlagen & Energie, Betrieb, Personen & Zeit) zeigen wieder Werte: Der Typ der Datenquelle war falsch eingetragen, nach dem Update ist ein Neustart von Grafana nötig.

## [0.82.375] – 2026-12-23

### Neu

- Zeilenfarben nach Schweregrad: Unter Server-Einstellungen → Erscheinungsbild stellst du für Kritisch, Hoch, Mittel und Niedrig (Schweregrad und Priorität) je Farbe und Stärke ein; die Zeile des Vorgangs trägt diese Farbe in den Listen, im Leitstand, auf der Startseite und in den Widgets. Vorgabe: kritisch kräftig rot, hoch rot, mittel und niedrig ohne Farbe; ganz aus, solange der Haken oben nicht gesetzt ist.

### Geändert

- Gelöste und erledigte Vorgänge erscheinen in der Liste grün statt rot (nie rot), unabhängig vom Schweregrad.

## [0.82.374] – 2026-12-23

### Geändert

- Abfragen („Wirklich löschen?“, „Gerät sperren?“, „Änderungen verwerfen?“ u. a.) erscheinen jetzt in einem eigenen Fenster mitten im sichtbaren Bildschirm statt oben am Rand des Browsers. Es zeigt das Firmenlogo, eine Überschrift mit der Aktion, einen Satz zu Gegenstand und Folgen und einen Knopf mit passendem Verb („Löschen“, „Entfernen“, „Sperren“ …); bei unwiderruflichen Aktionen ist er rot. Die Seite dahinter scrollt nicht mit; Esc oder „Abbrechen“ lässt alles unverändert.

## [0.82.373] – 2026-12-23

### Neu
- Statistik: drei fertige Grafana-Dashboards „Betrieb gesamt“, „Vorgänge“ und „Anlagen & Energie“ mit Auswahlfeldern für Abteilung, Anlage und Zeitraum; die Seite Statistik gruppiert die Kacheln nach Bereich.
- Jedes Panel der neuen Dashboards gibt es als Vorlage für das Grafana-Widget (Startseite, Bereichsübersichten, Leitstand).
- Wandbildschirme: unter Core-Einstellungen → Grafana & Statistik legst du fest, welche Dashboards ein Wandbildschirm zeigen darf; er meldet sich über eine Terminal-Sitzung an (neues Recht „Statistik: freigegebene Dashboards am Wandbildschirm anzeigen“).
- Neues Dashboard „Zeit je Person“ (gebuchte Wochenstunden je Person) nur mit dem neuen Recht „Statistik: Auswertungen mit Personenbezug“, vergeben nur an die Rolle admin; Gruppen unter 5 Personen werden nicht gezeigt. Vor dem echten Einsatz Betriebsrat und Datenschutz klären.

### Sicherheit
- Die neuen Dashboards lesen nur geprüfte Sichten (Schema `stat`, ohne Freitexte, Namen und Kartennummern) mit eigenen, nur lesenden Datenbankkonten mit Zeitbegrenzung.
- Das PDH sperrt personenbezogene Dashboards und die zugehörige Datenquelle für alle ohne das Recht, auch über direkte Adressen und Abfragen; Wandbildschirme sehen nur freigegebene Dashboards, nie personenbezogene.

## [0.82.372] – 2026-12-23

### Geändert

- Alle Aufklappzeilen sehen aus wie im Leitstand bei „Vorgänge“: Beim Anklicken eines Vorgangs in der Startseiten-Liste, in den Widgets, im Reiter „Vorgänge“ einer Anlage und in den Listen mit aufklappbaren Zeilen erscheint dieselbe Fläche mit Infos, Meldungen und den Reitern der Detailseite. Zuweisen und Fertigstellen stehen überall in derselben Reihenfolge oben in der Zeile; ohne Recht bleiben die Knöpfe sichtbar, sind ausgegraut und nennen den Grund.
- Mit der Tastatur: Enter oder Leertaste klappt eine Zeile auf, Escape schließt sie und setzt den Fokus zurück.
- Vorgänge mit Schweregrad bzw. Priorität Hoch oder Kritisch sind jetzt auch in den Listen „Meine Vorgänge“ und „Wartungen“ der Startseite, im Reiter „Vorgänge“ einer Anlage, auf der Anlagen-Infoseite und auf der alten Startseite in der eingestellten Farbe und Stärke hinterlegt (Server-Einstellungen → Erscheinungsbild).
- Einfache Ausklappfelder („Status“, „Bearbeiten“, „Verlauf“ u. a.) haben überall denselben Pfeil und Fokusrahmen.

## [0.82.371] – 2026-12-23

### Neu

- Design: Auf der Folie wählst du Bilder jetzt aus einem Auswahlfenster mit Vorschaukacheln und Suche: Firmenlogos und Hintergründe, Bilder, die im Designer schon benutzt werden, und Bilddateien aus dem PDH, die du sehen darfst. Ein neues Bild hochladen geht weiter.
- Design: In allen Textfeldern der Zeichenfläche macht Alt+Enter eine neue Zeile (Enter allein wirkt wie bisher). Beim Etikett gilt das für den Freitext (bis zu 4 Zeilen); er wird mit den Zeilenumbrüchen auf Zebra, DYMO und PDF gedruckt.

### Geändert

- Handbuch: Kapitel „Design-Arbeitsplatz“ erklärt „Bild auswählen“ und „Neue Zeile mit Alt+Enter“. Vorlagen, die im alten Weg bleiben (Ableitungen, mehrere Master, gesperrte Teile), stehen weiter mit Grund in der Karte „Alte Vorlagen übernehmen“.

## [0.82.370] – 2026-12-23

### Neu

- Datennetz: Nicht verbundene Server (z. B. ein nicht mehr vorhandener Produktivserver) lassen sich in der Tabelle „Datennetz des PDH“ mit „Löschen“ aus dem PDH entfernen. Dieser Server und verbundene Server bleiben geschützt; bei tailscale.com wird nichts geändert, das Gerät dort entfernst du selbst.

## [0.82.369] – 2026-12-23

### Neu

- Meine Kanäle: Beim Koppeln mit Telegram erscheint neben dem Code ein QR-Code. Mit der Handy-Kamera scannen öffnet Telegram den Bot und koppelt dich selbst, ohne Abtippen. Daneben stehen der Link als Text und der Knopf „Code erneuern“. Im QR-Code steckt nur der Einmal-Code (10 Minuten, einmal nutzbar, nur für dein Konto).
- Telegram: Mit `/status` zeigt der Bot deine offenen Vorgänge – die dir zugewiesenen und die von dir gemeldeten – mit Vorgangsnummer, Art, „hoch“ und Fälligkeit; Dringendes steht oben, höchstens 10 Zeilen, der Rest als „… und n weitere“.
- Telegram: Mit `/melden` meldest du im Chat eine Störung oder ein Ticket: Anlage wählen (nur Anlagen, an denen du auch im PDH melden darfst), Art wählen, Kurztext schreiben. Der Bot legt den Vorgang in deinem Namen an (Herkunft „Telegram“) und antwortet mit der Vorgangsnummer. `/abbrechen` bricht ab; Fotos übernimmt der Bot noch nicht.
- Telegram: Wer auf eine Bot-Nachricht zu einem Vorgang antwortet, schreibt damit einen Kommentar an diesen Vorgang (mit dem Vermerk „über Telegram“). Der Bot bestätigt mit der Vorgangsnummer; ohne Recht am Vorgang sagt er freundlich ab.
- Neues Recht „Per Chat melden und kommentieren“ (`messenger.report`), vergeben an alle Rollen, die „Messenger nutzen“ hatten. Am Vorgang zählen zusätzlich die Rechte wie in der Oberfläche; Betrachter melden und kommentieren nie per Bot.
- Handbuch: Kapitel „Messenger (Telegram)“ mit „Mit dem QR-Code koppeln“, „Störung per Telegram melden“, „Status abfragen“, „Als Kommentar antworten“ und Hinweisen zum Datenschutz (Betriebsrat und Datenschutzbeauftragte sind vor dem echten Einsatz noch zu beteiligen).

### Sicherheit

- Telegram-Befehle: strenger Befehlsleser (nur bekannte Befehle), alle Eingaben werden bereinigt und gekürzt und immer als reiner Text behandelt (nie als Markup); höchstens 20 Nachrichten je Minute, 5 Meldungen und 30 Kommentare je Stunde und Person; Nachrichten nicht gekoppelter oder gesperrter Konten lösen nichts aus; der Bot-Token und Chat-Kennungen erscheinen nie in Protokollen.

## [0.82.368] – 2026-12-23

### Neu

- Stammseiten lassen sich im Rastermodus feiner einteilen: Der Inhalt zerfällt in die drei Bausteine „Kopfbereich“ (Symbol, Name, Pfad, Meldungen, Reiterleiste), „Info (angehakte Reiter)“ und „Allgemein“ (der geöffnete Reiter). Jeden verschiebst und skalierst du einzeln unter Ansicht → Anpassen → Seite anordnen; die Anordnung gilt je Seitenart und Person. Vorgabe wie bisher: oben durchgehend der Kopf, links die Info, rechts Allgemein. Das gilt für Anlage, Störung, Ticket, Aufgabe, Projekt, KVP-Vorschlag, Rüstvorgang, Ersatzteil, Benutzer, Wartungsauftrag, Lagerort, Hersteller und Lieferant, Messmittel und Prüfauftrag; eine ältere Anordnung mit dem einen Baustein „Inhalt“ wird beim Anzeigen automatisch zerlegt.

### Geändert

- Speichern und Abbrechen der Stammdaten stehen im neuen Rahmen im Menüband (Gruppe „Bearbeiten“) statt unten im Formular – bei Anlage, Ersatzteil, Lagerort, Benutzer sowie im Reiter „Bearbeiten“ von Störung, Ticket und Aufgabe. Die Tasten werden aktiv, sobald du ein Feld änderst; das „Leeren“ und „+“ an Auswahlfeldern bleibt am Feld. Die klassische Oberfläche ist unverändert.

## [0.82.367] – 2026-12-23

### Neu

- Abgleich: Zu jedem Profil kannst du ein Logo des Fremdsystems hinterlegen (Profil → Schritt „Quelle“ → „Logo des Fremdsystems“: Hochladen, Ersetzen, Entfernen). Das Logo erscheint bei importierten Vorgängen in den Listen, am Vorgang, in den Startseiten- und Leitstand-Widgets und bei übernommenen Kommentaren und Maßnahmen; in der Profilliste und im Profilkopf siehst du es ebenfalls. Ohne Logo bleibt alles wie bisher.

## [0.82.366] – 2026-12-23

### Geändert

- Dringendes steht in allen Listen mit Vorgängen oben: Störungen, Tickets, Aufgaben und Wartungen mit Schweregrad bzw. Priorität Hoch oder Kritisch stehen immer ganz vorn, danach nach Fälligkeit (Überfälliges zuerst, ohne Termin zuletzt), bei gleichem Termin der ältere zuerst. Das gilt für die Vorgangslisten und das Board, den Baum, „Meine Vorgänge“, die Startseiten-Widgets, den Leitstand, das Anlagenterminal, die App, die Anlagen-Infoseite, die Zuweisungsseite und die Schnittstellen. Wo du selbst eine andere Sortierung wählst, gilt deine Wahl; erledigte und archivierte Vorgänge bleiben nach Abschlussdatum sortiert.

## [0.82.365] – 2026-12-23

### Geändert

- Design: Der Baum bleibt auch in der Zeichenfläche links stehen, das Gestaltungswerkzeug liegt immer in der Mitte, und die Knopfleisten (Menüs, Variable einfügen, Mit KI vorschlagen, Schrift, Vorschau, Werkzeuge, Speichern) liegen im Menüband.
- Design-Arbeitsplatz: Statt der großen Dokumentarten-Tabelle zeigt die Mitte eine knappe Übersicht; „Alter Editor“ steht am Baum-Eintrag und im Menüband, die Karte „Alte Vorlagen übernehmen“ erreichst du im Menüband unter „Verwaltung“.

## [0.82.364] – 2026-12-23

### Neu

- Neuer Leitstand-Baustein „Dashboard“: Ein Dashboard einer Abteilung liegt als Seite im Leitstand – mit Auswahl nach Abteilung, Höhe und Überschrift. Jede Person sieht darin die Widgets mit ihren eigenen Rechten; wer das Dashboard nicht sehen darf (oder nicht angemeldet ist), bekommt nur den Hinweis „Kein Zugriff“.
- Dashboards der Abteilungen: Unter Verwaltung → Leitstände legst du Dashboards je Abteilung an, benennst sie um und löschst sie. Das Raster stellst du wie die Startseite zusammen (auch mit dem Grafana-Widget); es gilt für alle, die das Dashboard sehen, und öffnet sich unter „Dashboards“ in der Liste.

### Geändert

- Die Verwaltungsseite eines Leitstands behält die Einstellungen der Bausteine „Grafana“ und „Dashboard“ beim Speichern (bisher gingen sie dort verloren).

### Sicherheit

- Die Sicht auf ein Dashboard wird bei jedem Aufruf geprüft (Seite, Widgets und Baustein im Leitstand), nie zwischengespeichert: Mitglieder der Abteilung und ihrer Unterabteilungen sowie Personen mit „Leitstand verwalten“ in der Abteilung sehen es, Administratoren mit Stammabteilung nur innerhalb ihrer Grenze. Wer den Leitstand bearbeitet, kann nur Dashboards wählen, die er selbst sehen darf. Anlegen, ändern und löschen verlangt „Leitstand verwalten“ in der Abteilung des Dashboards.

## [0.82.363] – 2026-12-23

### Neu

- Je Abteilung ist einstellbar, wo das PDH nach der Anmeldung startet (Dashboard oder Leitstand) und wohin es nach längerer Ruhe zurückspringt (Dashboard, Leitstand oder aus). Beides steht im Abteilungsformular unter „Abteilungen & Gruppen“. Zum Beispiel: Gruppe Instandhaltung startet im Dashboard, nach Ruhe springt das PDH zum Leitstand, der dann wie ein Bildschirmschoner läuft. Eine Unterabteilung ohne eigene Angabe übernimmt die Einstellung der übergeordneten Abteilung; ohne jede Angabe bleibt alles wie bisher.
- Der Rücksprung nach Ruhe meldet nicht ab: Die Person bleibt angemeldet und landet auf der gewählten Seite. Die Wartezeit ist die der automatischen Abmeldung in den Core-Einstellungen. Auch die PDH-Sitzung am Terminal startet auf der Startseite der Abteilung.
- Mit dem neuen Recht „Startseite und Rücksprung nach Leerlauf selbst wählen“ stellen Personen beides für sich selbst unter „Mein Konto“ → „Nach der Anmeldung“ ein; „Wie meine Abteilung“ nimmt die eigene Wahl zurück.

### Sicherheit

- Das neue Recht `profile.start_choice` (Gruppe „Leitstand & Dashboards“) geht bei der Aktualisierung an alle bestehenden Rollen, damit niemand die bisherige Wahl „Leitstand nach der Anmeldung“ verliert. Wer es nicht hat, sieht die Wahl nicht, und eine früher gespeicherte eigene Wahl wird ignoriert; es gilt die Abteilung. Das Speichern prüft das Recht serverseitig.

## [0.82.362] – 2026-12-22

### Neu

- Neues Widget „Grafana“ für das Dashboard, die Übersichten der Bereiche und den Leitstand: Ein ganzes Grafana-Dashboard oder ein einzelnes Panel (Diagramm, Kennzahl) erscheint direkt in der Kachel. Unter den Einstellungen wählst du das Dashboard und das Panel aus der Liste aus Grafana (oder trägst die Kennung ein), dazu Zeitraum, Aktualisierung und eine Variable wie die Anlage.
- Im Widget-Katalog gibt es die neue Gruppe „Vorlagen“: fertige Widgets zum Einfügen mit einem Klick (+) oder per Ziehen, mit Vorschau über das Auge. Dabei sind „Wartungen diese Woche“, „Offene Tickets“, „Aufgaben der Woche“, „Mir zugewiesen“, Zähler und weitere Widgets des PDH sowie alle Panels des mitgelieferten Grafana-Dashboards „PDH Übersicht“. Im Leitstand-Raster stehen die Grafana-Vorlagen als Bausteine bereit.

### Sicherheit

- Das Grafana-Widget bettet nie eine frei eingegebene Adresse ein: Das PDH baut sie selbst aus der eingetragenen Grafana-Adresse und geprüften Angaben (Kennung, Panel-Nummer, Zeitraum, Variable). Gezeigt wird es nur mit dem Recht „Statistik ansehen“ (überall); ohne eingerichtetes Grafana oder ohne das Recht steht nur ein Hinweis in der Kachel, nie ein Rahmen und nie ein Zugangsdatum.

## [0.82.361] – 2026-12-22

### Neu

- Alle Designer (Etikett, Folie, Formular, Protokoll, Schein, Mail) haben jetzt oben eine sichtbare Menü- und Knopfleiste: die Menüs „Datei“, „Bearbeiten“, „Einfügen“ und „Ansicht“ (Speichern, Vorschau, Rückgängig, Wiederholen, Duplizieren, Löschen, nach vorn und hinten, Ausrichten, Textfeld, Linie, Kasten, Bild, Tabelle, Barcode, Unterschriftslinien, Seitenzahl, Datum je nach Art) und daneben die Knöpfe „Variable einfügen“, „Mit KI vorschlagen“ und „Vorschau“.
- „Variable einfügen“ öffnet eine durchsuchbare Liste aller Variablen der Art, nach Gruppen geordnet und mit Beispielwert. Ein Klick setzt die Variable an der Schreibmarke in den Text, sonst legt er ein neues Textfeld an (beim Etikett wird das Feld sichtbar gemacht). Gibt es für die Art keine Variablen, steht das mit Grund in der Liste.
- „Mit KI vorschlagen“: Du beschreibst in einem Satz, was du brauchst; der Copilot schlägt Objekte aus den vorhandenen Variablen vor. Du siehst den Vorschlag und übernimmst oder verwirfst ihn. Die KI bekommt nur deine Beschreibung und die Namen der Variablen, keine Daten; ihre Antwort wird geprüft (nur Variablen und Objektarten der Vorlage, kein HTML). Ohne eingerichteten Copilot ist der Knopf ausgegraut, alles andere funktioniert wie bisher.
- Folie: „Einfügen → Bild aus dem PDH“ legt Firmenlogo, Logo für Druck oder Export und das Hintergrundbild der Anmeldeseite als Bild oder als Folienhintergrund an.
- Schriftleiste: Schriftart (Folie), Größe, Fett, Kursiv, Ausrichtung und Textfarbe für das gewählte Textobjekt – nur, was die Art auch ausgeben kann.

### Geändert

- Der „Vorschau“-Knopf der Leiste zeigt das Ergebnis wie die Ausgabe: beim Formular, Protokoll und Schein als PDF (ein offener Entwurf wird vorher gespeichert), beim Etikett die Druckervorschau, bei der Folie die Daten der Folie, bei der Mail die Mailvorschau.
- Das kleine Auswahlfeld „Platzhalter einfügen“ im Textobjekt des Formulars und die Variablenknöpfe der Mail sind in die Variablenliste der Leiste aufgegangen.

### Sicherheit

- Der KI-Vorschlag nutzt den vorhandenen Copilot-Zugang und das Recht „Design: gestalten und speichern“ am Dokument (kein neues Recht); er ist je Person auf 12 Anfragen in 10 Minuten begrenzt. Bilder des Erscheinungsbilds werden nur über die geprüfte Bildroute des Dokuments ausgeliefert.

## [0.82.360] – 2026-12-22

### Neu

- Fortlaufende Vorgangsnummer für alle Vorgänge: Störungen (ST-0012), Tickets (TK-0007), Aufgaben (AU-0031), Wartungsaufträge (WA-0004) und Projekte (PR-0002) bekommen beim Anlegen automatisch eine eigene, nie wieder vergebene Nummer – auf jedem Weg (Oberfläche, App, Abgleich, E-Mail-Eingang, Wartungspläne). Jede Art zählt für sich; Rüstzeiten (RZ-) und KVP-Vorschläge behalten ihre bisherige Nummer.
- Die Nummer steht vor dem Titel im Kopf des Vorgangs, in den Listen und auf den Tafeln, in „Meine Aufgaben“, in der Suche (Strg+K, Listensuche, Zeitbuchung: „ST-0012“ findet den Vorgang), in Telegram-Hinweisen, Push- und Systemnachrichten, im Arbeitsschein und im Wartungsprotokoll (neue Variable „Vorgangsnummer“ für eigene Vorlagen) sowie als eigene Spalte „Nummer“ in den CSV-Listen von Vorgängen und Projekten.
- Der Text der Eingangsbestätigung im Abgleich kennt den neuen Platzhalter `{pdh_nummer}` (PDH-Nummer des angelegten Vorgangs); `{nummer}` bleibt die Nummer der Meldung im Fremdsystem.
- Die Schnittstelle (`/api/v1`) liefert die laufende Zahl im neuen Feld `number` der Vorgänge; nichts wurde entfernt.

### Geändert

- Beim Einspielen werden alle vorhandenen Vorgänge nach ihrem Anlegedatum durchnummeriert (der älteste bekommt die 1); Änderungsdaten und Verläufe bleiben unberührt (Migration 447).

## [0.82.359] – 2026-12-22

### Geändert

- Alle aufgeklappten Zeilen sehen jetzt aus wie im Leitstand: Ein Klick auf einen Eintrag der Startseiten-Karten („Mir zugewiesen“ u. a.) klappt direkt darunter Infos, Meldungen, Reiter und Aktionen auf, statt die Meldungen unter der Liste zu zeigen.
- Die Aufklappfläche der Listen mit „Ansehen/Bearbeiten/Fertigstellen“ und der Leseblock unter dem Board haben dieselbe Fläche wie die Leitstand-Zeile; die geöffnete Zeile ist hervorgehoben, „Fertigstellen“ steht immer zuletzt.
- Unter dem Board zeigt der Leseblock jetzt Infos | Meldungen und die Reiter wie die aufgeklappte Zeile.
- In der Tafel „Offene Vorgänge“ des Leitstands werden Zeilen und Kacheln mit hohem oder kritischem Schweregrad in der eingestellten Zeilenfarbe getönt.

## [0.82.358] – 2026-12-22

### Neu

- Designer, Paket 6 „Aufräumen“: Im Design-Arbeitsplatz gibt es die Karte „Alte Vorlagen übernehmen“. Sie zeigt je Dokumentart, wie viele Vorlagen schon im neuen Format vorliegen, was noch zu übernehmen ist (Vorschau mit Namen) und was im alten Weg bleibt (mit Grund, z. B. Ableitung der Firmenvorlage, mehrere Master, gesperrte Teile). „Übernehmen“ gibt es je Art und für alle.
- Jede Vorlage wird vor der Übernahme umgerechnet und geprüft: Öffnen und Speichern darf nichts außer den Kennungen der Objekte ändern, und die Prüfung der Freigabe muss dasselbe melden. Besteht eine Vorlage die Prüfung nicht, bleibt sie unberührt. Freigegebenes wird nie überschrieben: Es entsteht eine neue Revision im Entwurf mit dem Vermerk „Übernahme ins neue Format“, die du wie gewohnt prüfst und freigibst; ein offener Entwurf wird an Ort und Stelle ergänzt. Etiketten aus der alten Tabelle und Folien ohne Dokument werden über dieselbe Karte als Dokumente angelegt.
- Neuer Schalter „Alte Editoren ausblenden“ (Voreinstellung aus, Verwaltung des Bereichs Design): Er lässt sich nur einschalten, wenn die neuen Editoren aktiv sind (kein Rückfall-Schalter an) und alle Vorlagen im neuen Format vorliegen. Dann verschwinden die Verweise „Alter Editor“ und der Weg über `?alt=1`. Schaltest du einen Rückfall ein oder kommt eine Vorlage im alten Format dazu, erscheinen die Verweise sofort wieder.

### Geändert

- Die Zähler „im neuen Format“ im Design-Arbeitsplatz zählen jetzt auch Etiketten und Folien (sie sind schon Dokumente) und Vorlagen ohne Objekte als übernommen.
- Die alten Editoren, die Rückfall-Schalter und die alte Tabelle `label_templates` bleiben erhalten; sie werden erst entfernt, wenn der Anwender das nach der Abnahme entscheidet.

## [0.82.357] – 2026-12-22

### Geändert

- Widget „Aktuelle Vorgänge“: Die aufgeklappte Zeile sieht jetzt aus wie im Leitstand bei den Vorgängen (gleiche Fläche, markierte Zeile, „Zuweisen“ bei Vorgängen ohne Zuständigen, „Fertigstellen“ und „Zuweisen“ ohne Recht ausgegraut statt versteckt).
- Alle aufgeklappten Zeilen (Leitstand und Widgets) nutzen dieselbe Fläche. Vorgänge mit Schweregrad oder Priorität hoch/kritisch werden jetzt auch auf den Board-Karten eingefärbt; die Farbe ist standardmäßig das Rot des Farbschemas, und unter Server-Einstellungen › Erscheinungsbild lässt sich die Stärke (Transparenz, 5–60 %) neben der Farbe einstellen.

## [0.82.356] – 2026-12-22

### Neu

- Designer, Paket 5 „Protokoll, Schein, Mail, Plan“: Wartungs- und Zeitprotokolle sowie Ausgabe-/Übergabeschein, Arbeitsschein und Prüfprotokoll gestaltest du jetzt auf der Zeichenfläche des Bereichs Design – maßstäblich in mm mit Text, Feld, Tabelle, Kennzahl, Bild, Fotoreihe, Linie, Kasten, Unterschriftslinien, Dokumentenkopf, Änderungshistorie, Seitenzahl und Datum. Mehrere Seiten, Kopf und Fuß, Rand, der Dokumentenkopf des Dokuments und die Einstellungen je Objekt („nur, wenn Inhalt da ist“, Gitternetz, Linie darunter, Schriftgrau) stellst du dort ein; gestrichelte Linien zeigen die Seitenwechsel. Das PDF sieht bei unveränderter Vorlage genau so aus wie vorher.
- Der Schichtplan hat eine Seitenskizze mit allen Blöcken des PDF (Logo, Überschrift, Firma, Anschrift, Auswahl, Stand, Verantwortliche, Planraster, Legende, Pflichtangaben, Seitenzahl) samt Schaltern und Format A4/A3.
- Die Mail-Vorlagen (Protokoll-Versand, Absender und Fußzeile, Statusmeldung, Passwort zurücksetzen, Testmail) hast du im Designer mit Betreff, Text, Einfügeknöpfen für die Variablen und einer Vorschau mit Beispielwerten. Die Mail selbst wird unverändert als HTML-Mail versendet.
- Freigabe, Archiv und Versand der Protokolle und Mails bleiben unverändert; beim Speichern in den Entwurf steht ab der zweiten Revision ein Änderungsvermerk, und ein gleichzeitig geänderter Entwurf wird nicht überschrieben.
- Die Tabelle „Dokumentarten“ im Design-Arbeitsplatz zählt auch für Protokolle und Scheine, wie viele schon im neuen Format vorliegen; bei Schichtplan und Mail bleibt das Format gleich.
- Neuer Schalter unter Formulare › Einstellungen: „Protokolle, Scheine, Schichtplan und Mails im alten Editor gestalten (Rückfall)“; der bisherige Editor bleibt außerdem über „Alter Editor“ erreichbar.

### Geändert

- Ableitungen der Firmenvorlage, Firmenvorlagen mit gesperrten Teilen und Dokumente mit mehreren Mastern öffnen weiter im bisherigen Editor.

## [0.82.355] – 2026-12-22

### Neu

- Designer, Paket 4 „Formular“: Ausfüllformulare gestaltest du jetzt auf der Zeichenfläche des Bereichs Design – maßstäblich in mm, mit den Eingabefeldern (Text, Zahl, Datum, Auswahl, Haken, Foto, Unterschrift, Bezug) sowie Text, Feld, Linie, Kasten und Unterschriftslinien als Objekten auf der Seite. Mehrere Seiten, Kopf und Fuß, Rand und Höhe von Kopf und Fuß, der Bezug des Formulars und die Eigenschaften jedes Feldes (Beschriftung, Pflichtfeld, Hilfetext, Auswahlwerte, Einheit, „Sichtbar, wenn“ …) stellst du dort ein.
- Unter der Fläche zeigt die „Prüfung“, was vor dem Einreichen noch offen ist (zum Beispiel eine fehlende Beschriftung); ein Klick springt zum Objekt. Beim Speichern in den Entwurf steht ab der zweiten Revision ein Änderungsvermerk, und ein gleichzeitig geänderter Entwurf wird nicht überschrieben.
- Die Tabelle „Dokumentarten“ im Design-Arbeitsplatz zählt jetzt auch für Ausfüllformulare, wie viele schon im neuen Format vorliegen.
- Neuer Schalter unter Formulare › Einstellungen: „Ausfüllformulare im alten Editor gestalten (Rückfall)“; der bisherige Editor bleibt außerdem über „Alter Editor“ erreichbar.

### Geändert

- „Bearbeiten“ eines Formular-Entwurfs öffnet die Zeichenfläche des Designers (mit dem Recht „Design: gestalten und speichern“; wer „Formulare erstellen“ hatte, hat es bekommen). Formulare, die von einer Firmenvorlage abgeleitet sind oder mehrere Master haben, öffnen weiter den bisherigen Editor. Ausfüllseite, Antworten, Abgabe, PDF, Ablage, Versand und das Terminal ändern sich nicht; ein Prüftest hält fest, dass Öffnen und Speichern ohne Änderung an der Definition nichts verändert. Die Reihenfolge der Felder beim Ausfüllen folgt nach dem Verschieben ihrer Lage auf der Seite.

## [0.82.354] – 2026-12-22

### Neu

- Dashboard-Widget „Aktuelle Störungen“: Unter Einstellungen wählst du den Vorgang – Störung, Wartung, Ticket oder Aufgabe –, die Kachel heißt dann „Aktuelle Wartungen“, „Aktuelle Tickets“ usw. Die Liste hat keine feste Obergrenze mehr: je höher du die Kachel ziehst, desto mehr Einträge zeigt sie. Oben steht der Zähler aller offenen Vorgänge dieser Art (abschaltbar), und mit drei Symbolen schaltest du zwischen Liste, Kacheln und Board (Spalten nach Status) um.
- Dasselbe Widget zeigt die Liste mit den Spalten Vorgang (mit letzter Maßnahme), Zuständig, Status, Schweregrad und Termin sowie dem Knopf „Fertigstellen“ (nur mit Recht). Ein Klick auf die Zeile klappt sie wie im Leitstand auf. Sortiert wird nach Schweregrad (hoch zuerst), darin der Älteste zuerst; erledigte Vorgänge erscheinen nie, und was erst später als die einstellbare Zeitspanne fällig ist (Vorgabe 14 Tage), bleibt weg.
- Neue Einstellung unter Server-Einstellungen → Erscheinungsbild: „Zeile bei Schweregrad hoch“. Mit gesetztem Haken wird die ganze Zeile jedes Vorgangs mit Schweregrad hoch oder kritisch in einer frei wählbaren Firmenfarbe eingefärbt (Vorgangslisten und Widget). Vorgabe: aus.

## [0.82.353] – 2026-12-22

### Neu

- Designer, Paket 3 „Etikett“: Etikettenvorlagen gestaltest du jetzt auf der Zeichenfläche des Bereichs Design – maßstäblich in mm, mit Beispieltexten, Größe aus der Liste oder frei, Felder ein- und ausblendbar, Rückgängig und Wiederholen.
- Etiketten lassen sich drehen (0°, 90°, 180°, 270°) und bekommen neue Objekte: Freitext, Linie, Kasten und Barcode (Code 128, mit oder ohne Klartext darunter, Inhalt fest oder aus einem Feld).
- „Vorschau je Drucker“ zeigt, was Zebra (203 und 300 dpi), DYMO und PDF aus dem Etikett machen, mit dem echten Druckcode und Hinweisen (Schrift, QR-Code oder Barcode zu fein, Element ragt über den Rand).
- Neuer Schalter unter Formulare › Einstellungen: „Etiketten im alten Editor gestalten (Rückfall)“; der bisherige Editor bleibt außerdem über „Alter Editor“ erreichbar.

### Geändert

- „Bearbeiten“ einer Etikettenvorlage öffnet die Zeichenfläche des Designers (mit dem Recht „Design: gestalten und speichern“; wer „Etiketten gestalten“ hatte, hat es bekommen). Browser, PDF, Zebra und DYMO drucken ein Etikett ohne gedrehte oder zusätzliche Objekte Zeichen für Zeichen wie vorher; ein Prüftest hält das fest.

### Behoben

- Das PDF-Etikett konnte mit einer Fehlermeldung abbrechen, wenn ein mehrzeiliges Feld Zeichen außerhalb von Latin-1 enthielt (z. B. typografische Anführungszeichen).

## [0.82.352] – 2026-12-22

### Neu

- E-Mail-Eingang (Paket E1, Abholung): Das PDH holt Mails des Postfachs über Microsoft Graph ab (Takt 1–30 Minuten, „Jetzt abholen“ und „Postfach prüfen“ in der Einrichtung) und legt daraus Tickets oder Störungen an. Steht „Störung“ im Betreff, entsteht eine Störung, sonst ein Ticket.
- Bekannte Absender (E-Mail-Adresse eines aktiven Benutzers) mit bestandener Absenderprüfung legen sofort an und bekommen eine Eingangsbestätigung mit Bezugscode im Betreff (z. B. [PDH-T-ABCD2345]). Alle anderen Mails kommen in die Prüfliste; dort geht keine Bestätigung hinaus.
- Automatische Antworten, Mails von der eigenen Adresse, doppelte Mails, gesperrte Absender und Absender mit zu vielen Mails pro Stunde werden verworfen. Verarbeitete Mails wandern in den Ordner „PDH verarbeitet“ des Postfachs.
- Anhänge werden auf Dateiart und Größe geprüft und über einen ClamAV-Dienst (clamd) untersucht. Ohne eingetragenen Virenscanner bleiben Anhänge gesperrt; die Mail wird trotzdem angelegt.

### Sicherheit

- Die Absenderprüfung zählt nur die oberste Zeile „Authentication-Results“ des vertrauten Microsoft-Servers; weiter unten eingefügte, gefälschte Zeilen gelten nicht. Besteht sie nicht, legt auch ein bekannter Absender nichts selbst an.
- Ausführbare Dateien, Archive und Webseiten als Anhang werden nie übernommen; verseuchte oder nicht prüfbare Anhänge bleiben gesperrt und halten die Mail in der Prüfliste.

## [0.82.351] – 2026-12-22

### Neu

- E-Mail-Eingang (Paket E0, Grundlage): Unter Vorgänge → E-Mail-Eingang gibt es eine Prüfliste für Mails, aus denen Tickets oder Störungen werden sollen. Du siehst Absender, Betreff und Text, warum die Mail wartet, und entscheidest: Ticket anlegen, Störung anlegen, Verwerfen oder Absender sperren. Mails sind nur Text, Formatierung und Skripte werden nicht übernommen.
- Neuer Haken „Broker für E-Mail-Eingang“ in den Stammdaten des Benutzers (neben den vier bisherigen Brokern). Neue Mails in der Prüfliste melden sich bei diesen Personen; ist niemand gesetzt, bei den Brokern für Tickets und Störungen, danach bei den Administratoren.
- Unter „Postfach einrichten“ legst du das Postfach fest (Takt, Vorgabe Ticket oder Störung, Grenzen für Mail- und Anhanggröße, Mails je Absender und Stunde, Virenscanner, Text der Eingangsbestätigung). Es sind mehrere Postfächer möglich.
- Tickets und Störungen aus Mails tragen die Herkunft „E-Mail“. Neues Handbuch-Kapitel „E-Mail-Eingang“ (mit der Voraussetzung in Microsoft 365).

### Sicherheit

- Neue Rechte „E-Mail-Eingang: Prüfliste ansehen und entscheiden“ und „E-Mail-Eingang: Administrator“ (Kategorie Vorgänge, nur überall). Sie sind zunächst nur der Rolle Administrator gegeben. Der Haken „Broker für E-Mail-Eingang“ gibt allein keinen Zugriff.
- Anhänge aus Mails liegen in einem Ordner, den /uploads nie herausgibt; die Prüfliste liefert nur geprüfte Anhänge und nur als Download.

## [0.82.350] – 2026-12-22

### Neu

- Designer, Paket 2 „Folie: Datenobjekte“: Auf einer Eigenen Folie setzt du jetzt Vorgänge, Statistik, Plan, Aufgaben und Projekte als frei verschiebbare und skalierbare Objekte auf die Fläche (Werkzeugleiste „Daten …“). Die Zahlen werden bei jedem Anzeigen neu geholt.
- Neues Objekt „Messwert“: zeigt eine Kennzahl aus einem Energiezähler, einer Messung an einer Anlage oder einem Import, mit Einheit, Nachkommastellen, Warn- und Kritisch-Schwelle und dem Hinweis „veraltet“.
- Neues Objekt „QR-Code“ für Links und kurze Texte.
- Fünf neue Folienvorlagen (Störungen und Tickets, Zwei Statistiken, Plan und Aufgaben, Tafel, Info mit QR-Code) und sechs fertige Bausteine zum Einfügen.
- „Echte Daten zeigen“ ersetzt in der Vorschau des Editors die Platzhalter durch die Daten, die du selbst sehen darfst.

### Geändert

- Bildschirmschoner: Eine Eigene Folie mit Datenobjekten zählt als Datenfolie. Sie braucht die Freigabe, es gilt die Abteilungsgrenze des Schoners, und Objekte ohne erlaubte Daten werden weggelassen.

### Sicherheit

- Ein Messwert wird nur gezeigt, wenn seine Quelle zu einer Anlage gehört, die der Betrachter sehen darf; im Editor lassen sich nur Quellen wählen, die du selbst sehen darfst. Die Quelle selbst gelangt nie in die Anzeige.
- Ändert jemand ohne das Recht „Folien für den Bildschirmschoner freigeben“ die Datenobjekte einer freigegebenen Folie, nimmt PDH die Freigabe zurück.

## [0.82.347] – 2026-12-22

### Neu

- Messenger (Telegram): Hinweise „Mir zugewiesen“, Alarm bei Störungen, Fälligkeiten und Antworten kommen auf Wunsch als kurze Telegram-Nachricht mit Link. Einrichtung unter Verwaltung → Messenger, Kopplung unter Meine Kanäle (Code, 10 Minuten gültig). Die Nachrichten nennen nur die Art und den Link, keinen Titel.

### Sicherheit

- Bot-Token verschlüsselt gespeichert und nie wieder angezeigt. Kopplung nur mit einmaligem Code; fremde Chats, falsche oder abgelaufene Codes und gesperrte Personen werden abgewiesen. Die Kopplung endet mit dem Konto bzw. dem Einsatzende.

## [0.82.346] – 2026-12-22

### Neu

- Grundlage für den Messenger: Kanalschnittstelle, Warteschlangen für Ein- und Ausgang, Protokoll und die Rechte „Messenger nutzen/ansehen/einrichten/sperren/verwalten“.

## [0.82.345] – 2026-12-22

### Neu

- Designer, Paket 1 „Profil Folie“: Eigene Folien gestaltest du jetzt auf einer Zeichenfläche (Design › Folie gestalten, erreichbar über Infobildschirm › Eigene Folie gestalten). Du setzt Text mit Absätzen (Überschrift, Aufzählung, Nummerierung, fett, kursiv, unterstrichen, Größe, Farbe, Markierung), Bilder, Rechtecke, Linien sowie Uhr und Datum frei auf die Folie und stellst Hintergrund, Schriftfarbe und Schrift ein. Jedes Speichern gilt sofort auf den Bildschirmen.
- Neue Folien starten aus einer Vorlage: „Leere Folie“, „Titel“, „Titel und Bild“ oder „Zwei Spalten“. Eine Folienübersicht mit Vorschaubildern steht links neben der Zeichenfläche; „Folie duplizieren“ legt eine Kopie samt Bildern an.
- Eine Textfolie lässt sich mit „In Eigene Folie umwandeln“ in eine frei gestaltbare Folie umwandeln; Titel, Text, Farben und Schrift bleiben erhalten.
- Infobildschirm, Terminal und Bildschirmschoner zeigen Bilder, Formen und die laufende Uhr von Eigenen Folien. Die Vorschau im Editor und die Wiedergabe nutzen dieselbe Zeichenfunktion.
- Hinweis unter der Zeichenfläche, wenn Schrift und Hintergrund kaum Kontrast haben.

## [0.82.344] – 2026-12-22

### Geändert

- Easy-Modus: Beim Melden ist „Zustand der Anlage“ schon vorbelegt – bei einem Ticket „Anlage läuft“, bei einer Störung „Anlage steht“. Wer etwas anderes meint, tippt die andere Antwort an.

## [0.82.343] – 2026-12-22

### Neu

- Detailseiten mit angehakten Reitern (Kombinationsansicht): Der Trenner zwischen den angehakten Reitern und dem offenen Reiter lässt sich jetzt verschieben – mit der Maus ziehen, mit den Pfeiltasten bewegen, Doppelklick setzt die Grundbreite zurück. Die Breite bleibt im Browser gespeichert.

## [0.82.342] – 2026-12-22

### Geändert
- Im Export der Zeitbuchungen (CSV) steht die Kostenstelle jetzt in einer eigenen Spalte „Kostenstelle“ als Nummer und Name (z. B. „4711 Presswerk“, ohne Kostenstelle „ohne Kostenstelle“); die bisherige Spalte „Anlage / Kostenstelle“ heißt „Anlage“. Die Kostenstelle ist dieselbe wie in Filter, Summen und Monatsauswertung. Die Monatsauswertung zeigt Nummer und Name wie bisher in den Spalten „Kostenstelle“ und „Bezeichnung“.

## [0.82.341] – 2026-12-22

### Neu
- Chat: Rechtsklick auf den Titel eines Chats (am Handy langes Drücken, mit der Tastatur Menütaste oder Umschalt+F10, dazu das Symbol ⋮ und das Menüband „Nachrichten“) bietet „Nachrichten archivieren“, „Archiv ansehen“ und „Archiv leeren“; archivierte Nachrichten verschwinden nur aus der eigenen Sicht und lassen sich wiederherstellen.
- Chat: Endgültig gelöscht werden können nur archivierte Nachrichten (einzeln ausgewählt oder „Archiv leeren“ mit Anzahl in der Rückfrage); der Server lehnt das Löschen nicht archivierter Nachrichten ab, und Nachrichten samt Anhängen verschwinden erst ganz, wenn alle Teilnehmenden sie gelöscht haben.

### Geändert
- Chat: Nachrichten lassen sich nur noch über das Archiv löschen; der Papierkorb an einzelnen Nachrichten (Chat-Seite und Seitenleiste) entfällt.

## [0.82.340] – 2026-12-22

### Neu

- Abgleich: Neue **Eingangsbestätigung** im Schritt „Rückmeldung“ – mit einem Haken und einem frei eingegebenen Text (Platzhalter `{nummer}` und `{titel}`) legt der Abgleich an jeder neu angelegten Störung und jedem neuen Ticket genau einen Kommentar an; er geht ins Fremdsystem zurück, wenn das Profil Kommentare dorthin schreibt, sonst bleibt er im PDH.

## [0.82.339] – 2026-12-22

### Neu

- pgAdmin lässt sich ohne zweite Anmeldung öffnen: In den Server-Einstellungen (Reiter „Cloudflare-Tunnel“) gibt es die Karte „pgAdmin-Anmeldung über das PDH“ (Vorgabe aus). Ist der Haken gesetzt, meldet das PDH den angemeldeten Administrator mit seinem PDH-Benutzernamen bei pgAdmin an; ein Kennwort steht nie in einer Adresse.
- Das Skript `scripts/reset-pdh-pgadmin.sh` richtet pgAdmin dafür mit `--webserver-auth` ein (und mit `--no-webserver-auth` wieder zurück); es sichert vorher, schreibt nur eine eigene Compose-Datei und zeigt mit `--dry-run` die Änderung.
- Das Handbuch beschreibt die Einrichtung und die Grenze: Automatisch angelegte pgAdmin-Benutzer sehen die Verbindung „PDH“ nur, wenn sie gemeinsam genutzt ist oder selbst angelegt wird.

### Sicherheit

- Das PDH löscht bei jeder Anfrage an pgAdmin alle vom Browser gesendeten Kopfzeilen mit einem Benutzernamen (auch in der Schreibweise mit Unterstrich) und setzt die Kopfzeile nur selbst – nur für angemeldete PDH-Administratoren, nur bei eingeschaltetem Haken und nur mit einem sicheren Benutzernamen (Buchstaben, Ziffern, `. _ - @`, höchstens 64 Zeichen); sonst wird die Anfrage abgewiesen.
- Der Haken lässt sich nur einschalten, wenn pgAdmin ausschließlich über 127.0.0.1 erreichbar ist (das PDH prüft Adresse und die anderen Adressen des Servers); wird die Anbindung später unsicher, setzt das PDH die Kopfzeile nicht mehr.
- Neues Recht „pgAdmin-Anmeldung über das PDH ein- und ausschalten“ (nur überall); Rollen und Personen mit „Server-Einstellungen“ übernehmen es beim Update. Ein- und Ausschalten steht im Server-Protokoll.

## [0.82.336] – 2026-12-22

### Geändert
- Der hereinkommende Takt eines Abgleich-Profils (und der Abfragetakt über VPN) lässt sich jetzt auf 1 bis 30 Minuten einstellen (bisher 5 bis 30). Ist nichts gesetzt, bleibt es bei 5 Minuten.

### Behoben
- Im Abgleich (neuer Rahmen) stehen die sieben Schritte eines Profils (Quelle, Ziel, Zuordnungen, Kommentare, Rückmeldung, Test, Betrieb) wieder als Knöpfe oben im Profil; sie waren dort ausgeblendet.

## [0.82.334] – 2026-12-22

### Neu

- Neuer Bereich **Design** mit dem Design-Arbeitsplatz: ein Baum der Dokumentarten, die Bibliothek aller Vorlagen und die Eigenschaften des gewählten Dokuments; die bisherigen Editoren öffnest du von dort weiter.
- Neue Prüfseite unter Design zeigt ein Beispieldokument mit der gemeinsamen Zeichenfunktion und dem Kern des Designers (Zeichenfläche mit Auswahl, Verschieben, Größe ändern, Ausrichten, Ebenen und Rückgängig); sie legt nichts an und speichert nichts.
- Dokumente können Bilder (PNG, JPEG, GIF, WebP bis 10 MB) im Dokument selbst speichern; das Anzeigen folgt der Sicht auf das Dokument.
- Das Dokumentmodell kennt jetzt Ebenen, Namen, Drehung, Sperre, formatierten Text, Farben, Schriftart, Rahmen und Bildanpassung; bestehende Dokumente bleiben unverändert.

### Sicherheit

- Neue Rechte „Design: ansehen“, „gestalten und speichern“, „freigeben“, „löschen“, „Design-Administrator“, „globale Dashboards freigeben“ und das Anzeigerecht „Bereich Design“; beim Update übernehmen Rollen und Personen sie aus ihren bisherigen Rechten für Formulare, Infobildschirm und Etiketten, ein Verbot wird nie zum Anzeigerecht.
- Bilder werden nur nach Inhaltsprüfung gespeichert (SVG, HTML und PDF werden abgelehnt) und mit Sperrheadern ausgeliefert; Foliendokumente sieht nur, wer gestalten darf.

## [0.82.333] – 2026-12-22

### Neu

- Steht im Meldetext einer importierten Zeile „Umbau“, legt der Abgleich sie als Rüstzeit an – außer sie ist der Instandhaltung (elektrisch, mechanisch) zugeordnet; ausdrückliche Regeln gehen vor, bestehende Vorgänge bleiben.

## [0.82.332] – 2026-12-22

### Neu

- Aufgeklappte Zeilen in den Listen (Störungen, Tickets, Aufgaben, Wartungsaufträge, Rüstzeiten, KVP, Projekte) zeigen unter den Meldungen dieselben Reiter wie die Detailseite; ein Reiter lädt erst beim Anklicken.
- Reiter, für die dir das Recht fehlt, bleiben sichtbar, sind aber ausgegraut und tragen den Hinweis „Dafür fehlt dir das Recht“.
- In der obersten Zeile eines Eintrags stehen „Fertigstellen“ (auch zugeklappt) und bei nicht zugewiesenen Einträgen „Zuweisen“; ohne Recht sind die Knöpfe ausgegraut.
- Reiter, die du an der Detailseite angeheftet hast, sind auch in der aufgeklappten Zeile gleich offen.

### Geändert

- Ein Klick auf die Zeile (oder Eingabe- bzw. Leertaste) klappt sie auf; der Knopf „Ansehen“ entfällt, „Bearbeiten“ steht im Menüband.
- Der Link „Zuweisen“ öffnet die Detailseite und springt zum Feld „Zuweisen“.

## [0.82.331] – 2026-12-22

### Neu
- Bei Textfolien (Infobildschirm, Terminal, Bildschirmschoner) lassen sich jetzt Hintergrund, Schriftfarbe und Schriftart wählen: mit Schnellfarben (Schwarz, Dunkelgrau, Hellgrau, Weiß, Blau, Grün, Rot, Gelb, Orange), Farbwähler oder eigener Farbe als `#RRGGBB`, dazu fünf Systemschriften ohne Internet. Der Editor zeigt eine Vorschau und warnt bei zu wenig Kontrast (unter 3 : 1).

### Geändert
- Standard der Textfolie ist jetzt Hellgrau auf Schwarz mit der Systemschrift. Das gilt auch für alle bestehenden Textfolien, bei denen nichts gewählt ist: Sie erscheinen nicht mehr in den hellen oder dunklen Farben des Terminals, sondern hellgrau auf Schwarz, bis am Formular etwas anderes gewählt wird.

## [0.82.330] – 2026-12-22

### Neu
- Messwerte an der Anlage haben jetzt ein Feld „Beschreibung / Info“ (was gemessen wird, wo, Hinweise zur Messung; bis 2000 Zeichen): beim Anlegen und Aufnehmen eines Messwerts sowie unter „Angaben an dieser Anlage“. Es steht als aufklappbares „Info“ an der Messgröße im Reiter „Messwerte“ und als Hinweis unter dem Punkt in der Checkliste der Wartung.
- Zu jedem Messwert lassen sich bis zu 12 Vergleichsbilder hinterlegen (Sollzustand, Zeigerstellung, Foto der Messstelle), mit Bildunterschrift: per Knopf „Vergleichsbild hinzufügen“ oder per Drag-and-drop auf die Karte der Messgröße. Die Vorschaubilder öffnen sich mit einem Tipp groß; Hochladen, Beschriften und Entfernen geht mit dem Recht „Infrastruktur bearbeiten“, sehen darf sie, wer die Messwerte der Anlage sehen darf.

## [0.82.329] – 2026-12-22

### Neu
- In den Listen der neuen Oberfläche (Vorgänge, KVP, Projekte, Rüstzeiten, Stillstände, Messmittel, Anlagen und weitere), auf den Kacheln des Dashboards und auf den Terminalseiten ist jede zweite Zeile leicht abgesetzt; die aufgeklappte Zeile behält ihre Hervorhebung. Die Farbe folgt Stil (Fiori/Fluent) und hell/dunkel.

- Im Menüband der Vorgangslisten gibt es eine Büroklammer „Dokument/Bild hinzufügen“ für den markierten bzw. aufgeklappten Eintrag (mehrere Dateien, am Handy auch Kamera, Bilder werden wie bisher verkleinert); ohne Eintrag oder ohne Recht ist sie ausgegraut.
- Dateien lassen sich per Ziehen und Ablegen direkt auf einen Listeneintrag (auch zugeklappt), eine Kachel der Startseite oder eine Boardkarte legen; sie hängen dann an genau diesem Vorgang. Beim Darüberziehen erscheint „Datei hier ablegen“; das Verschieben der Boardkarten bleibt unverändert, ohne Recht kommt der Hinweis „Dafür fehlt dir das Recht“.

### Geändert
- Entwurf „Detail als Aufklappelement“: Entscheidungen des Anwenders vom 22.12.2026 eingetragen (in allen Ansichten ist immer nur ein Element offen; nur neuer Rahmen; Zustand nur für die Sitzung). Eine aufgeklappte Listenzeile klappt beim Öffnen einer anderen von selbst zu – das Handbuch sagt es jetzt ausdrücklich.

## [0.82.328] – 2026-12-22

### Neu
- Die Reiter aller Detailansichten sehen aus wie Browser-Reiter und haben das Kästchen „Dauerhaft anzeigen“ (Kombinationsansicht): Störung, Ticket, Aufgabe, Wartungsauftrag, Rüstzeit, KVP-Vorschlag, Projekt, Anlage, Fuhrpark, IT-Gerät, Teil, Lagerort, Person, Partner, Messmittel und Prüfauftrag. Angehakte Reiter stehen links neben dem gewählten Reiter, in der Übersicht als eigene Karten unter Beschreibung und Meldungen. Die Haken merkt sich der Browser je Datenart.
- Im Menüband unter „Ansicht“ gibt es „Kombinationsansicht als Standard“ (die jetzt angehakten Reiter gelten für alle Detailansichten mit einem Reiter dieses Namens; eigene Haken an einer Seite gehen vor) und „Kombinationsansicht beenden“ (nimmt alle Haken der Seite zurück). Der Standard gilt je Benutzer und bleibt auf allen Geräten erhalten.
- Wartungsauftrag, Rüstzeit, KVP-Vorschlag und Projekt haben jetzt wie die Störung einen Reiter „Meldungen“; der Wartungsauftrag außerdem einen Reiter „Dokumente“.

### Geändert
- In der Übersicht von Störung, Ticket, Aufgabe, Wartungsauftrag, Rüstzeit, KVP-Vorschlag und Projekt stehen links unter der Beschreibung immer die Meldungen (ohne Kästchen, denn sie sind immer da), darunter die angehakten Reiter. Die Leiste „Maßnahmen | Meldungen | Kommentare | Dokumente | Ursachen“ aus 0.82.321 entfällt; Dokumente sind jetzt ein Reiter, den man anhaken kann.
- Die Auswahlliste „Reiter“ in der Baumansicht entfällt bei allen Detailansichten; die Reiterleiste bleibt sichtbar. Beim Partner sehen die Reiter wie die der übrigen Detailansichten aus.

## [0.82.327] – 2026-12-22

### Geändert
- Im neuen Rahmen steht der Knopf „Status“ (Sperren, Deaktivieren, Zum Löschen vormerken, Endgültig löschen) jetzt im Menüband, in der Gruppe „Datensatz“ – bei Anlagen, Ersatzteilen, Lagerorten und Herstellern & Lieferanten, auf der Detailseite und in Liste und Baum für den gewählten Eintrag. Ohne Auswahl oder ohne Recht ist er grau mit Hinweis; das Menü zeigt zuerst den aktuellen Zustand, die Taste ist hervorgehoben, solange der Datensatz gesperrt, deaktiviert oder vorgemerkt ist. Die Leiste auf der Detailseite zeigt dort nur noch das Kennzeichen; der klassische Rahmen behält den Knopf wie bisher. Die frühere Taste „Sperren/Ausblenden“ der Gruppe „Ersatzteil“ entfällt (dieselbe Funktion).

## [0.82.323] – 2026-12-22

### Neu
- Die Stillstandszeit gibt es jetzt auch an den anderen Wegen, eine Störung zu beheben: auf der Seite „Beheben“ (Feld Stillstandszeit in Minuten), in der Schnittstelle (`POST /api/v1/faults/{id}/resolve` mit `downtime_minutes` und optional `downtime_reason_id`) und beim Abschluss in der App (dieselben Felder). Es gelten dieselben Regeln wie im Assistenten: leer oder 0 heißt kein Stillstand, ein Stillstand braucht das Recht „Stillstände bearbeiten“ für die Anlage, ungültige Werte oder ein fehlendes Recht lehnen das Beheben ab, bevor etwas gespeichert wird, und bei einem vorhandenen oder überschneidenden Stillstand wird kein zweiter angelegt.

## [0.82.322] – 2026-12-22

### Neu
- Im Abschluss-Assistenten einer Störung gibt es im letzten Schritt das Feld „Stillstandszeit“ (Minuten, mit Schnellwahl und freiwilligem Grund): Mit „Fertig“ entsteht an der Anlage ein Stillstand, der beim Fertigmelden endet; leer oder 0 heißt kein Stillstand. Das Feld gibt es am Rechner, auf der Tafel und am Terminal, nur mit dem Recht „Stillstände bearbeiten“ für die Anlage. Ist zur Störung schon ein Stillstand da oder überschneidet sich einer an der Anlage, wird kein zweiter angelegt.

## [0.82.321] – 2026-12-22

### Neu
- In der Übersicht von Störung, Ticket, Aufgabe und Wartungsauftrag steht links neben den Details eine Leiste mit den Knöpfen „Maßnahmen“, „Meldungen“, „Kommentare“, „Dokumente“ und „Ursachen“; jeder Knopf zeigt ein eigenes Feld (mit Zähler, ohne Neuladen, per Tastatur bedienbar, die Wahl wird gemerkt). Beim ersten Öffnen ist das erste Feld mit Inhalt gewählt. Unter 900 Pixel Breite steht die Kartenreihe unter den Details.

- Die Reiter von Störung, Ticket, Aufgabe und Wartungsauftrag sehen aus wie Browser-Reiter und haben links ein Kästchen „Dauerhaft anzeigen“: Angehakte Reiter stehen immer in der linken Spalte neben dem gewählten Reiter; die Haken merkt sich der Browser je Vorgangsart.

### Geändert
- Die Auswahlliste „Reiter“ entfällt bei diesen vier Vorgangsarten, die Reiterleiste bleibt auch in der Baumansicht sichtbar.
- Die feste Zweispaltenansicht ab 1360 Pixel (Dokumente und Meldungen neben den Eigenschaften) entfällt; die Kartenreihe der Übersicht ersetzt sie auch auf kleineren Fenstern. Im Wartungsauftrag stehen Maßnahmen und Dokumente jetzt ebenfalls in dieser Kartenreihe.

## [0.82.320] – 2026-12-22

### Geändert
- Das alte Kartenfeld an den Benutzern ist entfallen: Karten werden nur noch über „Meine Karten“ am Terminal oder von Administratoren auf der Seite der Person angelernt.
- Auf „Meine Karten“ kannst du deine angelernten Karten jetzt selbst löschen und danach wieder anlernen; dabei melden sich alle Geräte von dir ab.
- Beim Update werden Karten aus dem alten Feld als angelernte Karten übernommen; steht dieselbe Karte bei zwei Personen, bricht das Update mit einer klaren Meldung ab, statt Karten zu verlieren.

### Neu
- Neues Recht „Karten anlernen“ (Personal): Wer Karten löschen durfte, hat es mit dem Update bekommen und kann Karten auf der Seite der Person anlernen, auch für Zeitarbeitskräfte ohne Kennwort.

### Sicherheit
- Das Anlernen für andere Personen prüft das Recht je Abteilung der Person und zählt Fehlversuche mit; die Kartennummer steht nirgends im Verlauf.

## [0.82.319] – 2026-12-22

### Geändert
- Abgleich: Ein neuer Stillstand an einer importierten Störung entsteht nur noch, wenn in der Beschreibung oder in einem Kommentar „Stillstand“ oder ein ähnliches Wort steht.

## [0.82.318] – 2026-12-21

### Neu
- Der Wartungsauftrag hat jetzt wie Störung, Ticket und Aufgabe einen Reiter „Ersatzteile“: Material reservieren oder zurücknehmen und Stücklisten übernehmen oder speichern.
- Die App-Schnittstelle für den Scan liefert auf Wunsch (`choice=1` oder `?scan=1` im Code) die Auswahl wie im Web: je offener Störung und je offenem Ticket, ob Kommentieren und Fertigmelden erlaubt ist, und ob an der Anlage neu gemeldet werden darf. Bestehende Apps sind nicht betroffen.

### Geändert
- In der Stückliste eines Vorgangs öffnet „Im Lager anlegen“ bei einem Teil, das nicht im Lager ist, das Formular „Teil anlegen“ mit Teilenummer und Bezeichnung schon eingetragen (nur mit dem Recht zum Anlegen).

## [0.82.317] – 2026-12-21

### Neu
- Stücklisten lassen sich aus einer Excel- (XLSX) oder CSV-Datei importieren (Spalten Nummer, Bezeichnung, Menge, Einheit, Bemerkung): erst eine Vorschau mit „Teil gefunden“, „nicht im Lager“ und „Fehler“, dann „Übernehmen“. Die gültigen Zeilen werden an eine bestehende Stückliste angehängt oder in einer neuen angelegt; nichts wird ohne Bestätigung gespeichert, Fehlerzeilen werden nicht übernommen. Der Import steht im Verlauf der Stückliste.

## [0.82.316] – 2026-12-21

### Neu
- Neuer Reiter „Ersatzteile“ an der Anlage: Er zeigt die Stücklisten, die an der Anlage hängen (bei einem Gebäude auch die der Linien darunter), und darunter gelb als Vorschlag die Teile, die bisher über Vorgänge dieser Anlage gebucht wurden – mit Summe, Zahl der Vorgänge und den einzelnen Buchungen. Es zählt dasselbe wie in der Ersatzteil-Auswertung der Anlagen-Historie; Reservierungen zählen nicht.
- Die verantwortliche Person der Anlage (oder der Bereichsadministrator) bestätigt ein Teil dort als „Originalteil“ oder „Alternativartikel“ und kann die Bestätigung zurücknehmen; sie steht auch unter „Änderungen“ der Anlage.
- Im Editor der Stückliste (Material → Stücklisten) wählst du die Anlage, an die sie gehängt wird, oder löst sie wieder. Eine Stückliste hängt an höchstens einer Anlage.

### Sicherheit
- Wer die Anlage sehen darf, sieht im Reiter „Ersatzteile“ Stücklisten und Summen. Die Einzelbuchungen anderer Personen sieht nur, wer Lagerbewegungen an der Abteilung der Anlage ansehen darf; die eigenen sieht jede Person. Teile aus Vorgängen einer Art ohne Ansichtsrecht zählen wie in der Anlagen-Historie nicht mit.
- Eine Stückliste an eine Anlage hängen oder von ihr lösen darf nur, wer das Recht „Stücklisten anlegen und pflegen“ hat und die Anlage bearbeiten darf („Infrastruktur bearbeiten“ an der alten und der neuen Anlage). Teile bestätigen darf nur die verantwortliche Person der Anlage oder deren Bereichsadministrator, zusätzlich mit „Infrastruktur bearbeiten“ an der Anlage.

## [0.82.315] – 2026-12-21

### Geändert
- Bei Störung, Ticket und Aufgabe stehen in den Reitern „Übersicht“ und „Bearbeiten“ die Dokumente und Meldungen jetzt auf breiten Bildschirmen automatisch links neben den Eigenschaften; auf schmalen Bildschirmen bleibt es bei den Reitern.

## [0.82.314] – 2026-12-21

### Neu
- Im Reiter „Ersatzteile“ von Störung, Ticket und Aufgabe gibt es den Kasten „Stücklisten“: Du übernimmst eine Stückliste (auf Wunsch mit Faktor) und reservierst ihre Teile gleich. Reicht der Bestand nicht, reserviert PDH, was da ist; der Rest und Teile, die es im Lager nicht gibt, bleiben als Bedarf „noch nicht reserviert“ am Vorgang stehen und lassen sich später reservieren oder entfernen.
- Aus den Teilen eines Vorgangs (reserviert, verbraucht, vorgemerkt) speicherst du mit einem Klick eine neue Stückliste.
- Wurde dieselbe Stückliste an einem Vorgang schon übernommen, weist PDH darauf hin; welche Stücklisten übernommen wurden, steht im Kasten.

### Sicherheit
- Eine Stückliste übernehmen darf, wer an dem Vorgang Material nehmen darf (wie bei „Ersatzteil reservieren“), nur an offenen Vorgängen und nur Stücklisten, die er sehen darf; reserviert wird nur aus Lagerorten, aus denen er für diesen Vorgang nehmen darf. „Als Stückliste speichern“ braucht zusätzlich das Recht „Stücklisten anlegen und pflegen“ an der gewählten Abteilung.

## [0.82.313] – 2026-12-21

### Neu
- Neue Seite „Stücklisten“ unter Material: eine Stückliste ist eine benannte Liste von Ersatzteilen mit Menge, zum Beispiel ein Wartungssatz. Du legst sie an, ergänzt Positionen mit Teilenummer und Menge, änderst oder entfernst sie und setzt eine Stückliste auf „inaktiv“, wenn du sie nicht mehr brauchst. Eine Stückliste bucht nichts.
- Teile, die es im Lager noch nicht gibt, kannst du mit Bezeichnung in die Stückliste schreiben; sie stehen mit der Marke „nicht im Lager“ in der Liste und bleiben als Bedarf stehen.
- Neues Recht „Stücklisten anlegen und pflegen“ (Lager): Alle Rollen und Personen, die bisher Ersatzteile bearbeiten durften, haben es mit derselben Abteilungsebene. Ansehen darf, wer Ersatzteile ansehen darf.

### Sicherheit
- Stücklisten gehören zu einer Abteilung (oder zu keiner): Du siehst und pflegst nur die deiner Abteilungen; auch eine Abteilung für eine neue Stückliste kannst du nur wählen, wenn du dort Stücklisten pflegen darfst. Endgültig löschen darf nur der Bereichsadministrator Lager.

## [0.82.312] – 2026-12-21

### Geändert
- Im Lesebereich unter einer aufgeklappten Zeile (Leitstand, Dashboard, Listen) zeigt die dritte Spalte jetzt die **Dokumente** des Vorgangs mit Vorschaubildern statt des Verlaufs. Der Verlauf steht weiter auf der Detailseite im Reiter „Historie“. Wer die Anhänge nicht sehen darf, und Gäste über den Leitstand-Link, sehen wie bisher den Verlauf.

## [0.82.311] – 2026-12-21

### Neu
- Kiosk-Terminals lassen sich wahlweise direkt (wie bisher) oder über Cloudflare koppeln: Bei „Kopplung: Über Cloudflare“ trägst du eine https-Adresse mit öffentlichem Namen und den Access-Service-Token (Client-ID und Client-Secret) ein; einen Fingerabdruck gibt es dann nicht. Der Terminal-Schlüssel gilt zusätzlich.
- „Verbindung prüfen“ unterscheidet bei Cloudflare Access-Fehler (Token oder Richtlinie, Anmeldeseite) von Tunnel-Fehlern (Tunnel offline, 1033, 502, 530) und nennt jeweils, was zu prüfen ist.
- Das Handbuch (Kapitel „Kiosk-Terminals“) erklärt Schritt für Schritt, wie du Tunnel, Access-Anwendung und Service-Token in Cloudflare Zero Trust anlegst und in PDH einträgst.

### Geändert
- Terminals werden beim Löschen genauer behandelt: Ein bereits gelöschtes Terminal meldet „nicht gefunden“ statt „gelöscht“, und läuft gerade ein Befehl an das Terminal, bittet PDH, kurz zu warten.

### Sicherheit
- Client-ID und Client-Secret des Service-Tokens werden verschlüsselt gespeichert (wie der Terminal-Schlüssel), nie angezeigt und nie protokolliert. Ändern sich Adresse oder Kopplungsart, verlangt PDH den Token neu.
- Auf dem Weg über Cloudflare prüft PDH das Zertifikat normal (kein Fingerabdruck), erlaubt nur öffentliche Namen (keine IP-Adressen, kein Firmennetz, kein Loopback) und folgt keinen Weiterleitungen.

## [0.82.310] – 2026-12-21

### Geändert
- Detailseite von Störung, Ticket und Aufgabe: Der Reiter „Maßnahmen & Ersatzteile“ und der Reiter „Kommentare“ sind jetzt der Reiter „Meldungen“ und der Reiter „Ersatzteile“. „Meldungen“ zeigt Maßnahmen, Ursache und Lösung, Kommentare und Chat in einer Liste (neueste zuerst), jeder Eintrag mit Vermerk, was es ist, und die Eingabe „Neue Meldung“ mit Wahl der Art; die Ersatzteile stehen getrennt im eigenen Reiter. Alte Adressen mit „?tab=work“ und „?tab=comments“ führen auf „Meldungen“.

## [0.82.309] – 2026-12-21

### Neu
- Angemeldet scannen: Liest das Widget „Scannen“ den QR-Code einer Anlage, zeigt die Infoseite oben die Karte „Gescannt“. Bei offenen Störungen oder Tickets wählst du „Kommentar zu einer Meldung“ (Text, „Hinzufügen“ – der Kommentar steht unter deinem Namen) oder „Fertigmelden“ (öffnet den Abschluss-Assistenten) oder „Neue Meldung“ (gewohnter Assistent mit vorbelegter Anlage oder kurze Meldung in deinem Namen).

### Geändert
- Meldet PDH eine über den QR-Sprung begonnene Sitzung nach dem Fertigmelden automatisch ab, bleibt ein per „Dieses Gerät merken“ gemerktes Gerät gemerkt; es meldet danach aber niemanden von selbst an, bis du dich selbst wieder anmeldest. Der Knopf „Abmelden“ vergisst das Gerät wie bisher.

### Sicherheit
- In einer über den QR-Sprung begonnenen Sitzung gilt die strengere Fertigmelde-Regel (nur Instandhaltung und Anlagenverantwortliche mit dem Recht zum Abschließen) jetzt auch auf der Tafel (Verschieben einer Störung oder eines Tickets) und an der Schnittstelle (Lösen und Statuswechsel von Störung und Ticket). Normale Sitzungen bleiben unberührt.
- Die kurze Meldung nach dem Scannen („/a/…/report“) läuft in der Sitzung der Person: Ersteller ist die Person, Abteilungssicht, Bau-Sperre und Recht der Art gelten, höchstens 20 Meldungen in 10 Minuten.

## [0.82.308] – 2026-12-21

### Neu
- QR-Code scannen ohne Anmeldung: Gibt es an der Anlage offene Störungen oder Tickets, fragt die Easy-Seite zuerst „Kommentar zu einer Meldung“ oder „Neue Meldung“. Der Kommentar (Kürzel oder Name freiwillig, bei Eingabe mindestens 3 Buchstaben) wird als „Gast“ an die Meldung angehängt, wie die Meldung ins Deutsche übersetzt und geht nie an ein Fremdsystem.
- „Fertigmelden“ auf der Easy-Seite springt zur Anmeldung und öffnet danach den Abschluss-Assistenten für genau diese Meldung, der eingegebene Text ist schon als Kommentar eingetragen. Nach dem Fertigmelden gibt es „Abmelden“, und nach einigen Minuten (Vorgabe 2, einstellbar) meldet PDH die Sitzung automatisch ab – nur wenn sie über diesen Weg begonnen wurde.
- Neue Einstellungen unter Core-Einstellungen → Easy-Mode: „Kommentare ohne Anmeldung“ (Vorgabe an) und die Minuten bis zur automatischen Abmeldung.

### Sicherheit
- In einer über den QR-Sprung begonnenen Sitzung dürfen nur Instandhaltung (Abteilung heißt genau wie in den Core-Einstellungen oder ist eine Unterabteilung davon, kein Teilstring) und Anlagenverantwortliche mit dem Recht zum Abschließen fertigmelden – im Assistenten und beim Lösen oder Ändern des Status von Störung und Ticket; die Regel „ohne Zuständige darf jeder“ gilt dort nicht.
- Eine Sitzung über den QR-Sprung endet serverseitig nach höchstens 30 Minuten, nach dem Fertigmelden schon nach der eingestellten Zeit (Merker ist signiert, nicht verlängerbar); das gilt für alle Anmeldearten, auch SSO, Kennwortwechsel und gemerktes Gerät.
- Kommentare ohne Anmeldung sind begrenzt: Herkunftsprüfung, 10 je Minute und Gerät, 200 je Stunde insgesamt, 20 je Anlage und 10 je Meldung in der Stunde, höchstens 2000 Zeichen, doppelter Text wird verworfen (auch bei anderer Groß-/Kleinschreibung der Adresse), der Name ist eine Zeile mit Buchstaben, Ziffern, Leerzeichen, - . und Apostroph, gesperrt während der Wartung und für Anlagen im Bau.
- Hinweis: Mit der Vorgabe „Kommentare ohne Anmeldung: an“ sehen Personen ohne Anmeldung nach dem Update über den QR-Code die Titel der offenen Störungen und Tickets der Anlage; wer das nicht möchte, schaltet den Schalter in den Core-Einstellungen aus.
- Die Seiten „/a/…“ (QR-Infoseite), „/work/…“ (Lesebereich) und „/complete/…“ (Abschluss) prüfen jetzt auch die Stammabteilung der Administratoren.

## [0.82.307] – 2026-12-21

### Neu
- In der Benutzerstammdaten gibt es den Reiter „Zusatzrolle“ mit der Auswahl keine, Keyuser oder Administrator.
- Ein Keyuser ist Bereichsadministrator für die Abteilung der Person; die Bereiche werden aus einer Liste gewählt (Vorgabe: alle). Ernennen und Entziehen dürfen nur der Vorgesetzte der Abteilung und ein Administrator ohne Stammabteilung. Den Vorgesetzten einer Abteilung setzt nur noch ein Administrator ohne Stammabteilung.
- Ein Zusatz-Administrator hat die Rechte der Abteilungsarbeit in seiner Stammabteilung samt Unterabteilungen (feste Erlaubnisliste), nicht „Administrator überall“. Fremde Abteilungen gibt ein Fenster mit dem eigenen Kennwort frei (15 Minuten je Abteilung; Datensätze und Schreibwege prüfen die Freigabe je Sitzung, die Rechte selbst gelten für die Person 15 Minuten auch in einer zweiten Sitzung); Systemfunktionen bleiben den Administratoren vorbehalten.
- Die Zusatzrolle wird im Protokoll festgehalten, die Administratoren werden benachrichtigt. Bei einem Abteilungswechsel entfällt sie automatisch.

### Sicherheit
- Neue Rechte „Zusatzrolle Administrator vergeben“ und „Zusatzrolle Keyuser vergeben“ (`users.extra_role_admin`, `users.extra_role_keyuser`); den Zusatz-Administrator ernennt oder entzieht nur ein Administrator ohne Stammabteilung, nie für sich selbst.
- Die Abteilungsgrenze des Zusatz-Administrators gilt immer, auch wenn der Schalter „Abteilungsgrenze“ auf „aus“ oder „nur melden“ steht; Zugangsschlüssel bleiben in der Stammabteilung.
- Der Zusatz-Administrator bekommt nur Rechte von einer Erlaubnisliste (Lesen und Tätigkeiten der Abteilungsarbeit, Benutzerverwaltung im eigenen Baum) und nur in seiner Stammabteilung samt Unterabteilungen. Alles andere – Systemfunktionen, Import, Export, Sync, ESPPDH, HMI- und Drucker-Verwaltung, Verzeichnis-Zugangsdaten, Firma, Feldsätze, Kategorien, Kostenstellen, Folien, Rollenverwaltung, Sicherung und jedes künftig neue Recht – fehlt ihm auch nach einer Kennwort-Freigabe. Firmenweite Regeln, Einstellungen und Freigaben legt er nie an.
- Personen legt der Zusatz-Administrator nur in bestehenden, aktiven Abteilungen seines Baums an (ein unbekannter Name legt keine Abteilung an, nie ohne Abteilung); die Schnittstelle (Benutzer anlegen und deaktivieren) bleibt für ihn in der Stammabteilung (403 ohne Fenster). Gruppen und deren Mitglieder ändert er nur aus seinem Baum.
- Nach einer Pause liest der Rechte-Zwischenspeicher die Zusatzrollen vor der Prüfung neu; ein Lesefehler lässt die Zusatzrollen ruhen.
- Der Zusatz-Administrator ändert den Abteilungsbaum nur unterhalb seiner Stammabteilung (nie die eigene, nie mit Kennwort) und Personen nur im eigenen Abteilungsbaum; Administratoren und Personen ohne Abteilung nie, fremde Abteilungen nur nach Kennwort-Freigabe.
- Fällt die Stammabteilung, die Abteilung der Person oder das Konto weg oder wird die Rolle „Administrator“ vergeben, wird die Zusatzrolle sofort geleert (sie lebt später nicht wieder auf); der Rechte-Zwischenspeicher liest die Zusatzrollen spätestens nach wenigen Sekunden neu.
- Den Vorgesetzten einer Abteilung setzt nur ein Administrator ohne Stammabteilung; ein Vorgesetzter vergibt Keyuser-Bereiche nur, wenn er dort selbst Bereichsadministrator der Abteilung ist. Bereiche ohne Datensatzbezug (Sync, Datennetz, Geräte, ESPPDH, App, Verzeichnis, Leitstand, IT, Energie, Dienste, KI-Zugang) sind für Keyuser nicht wählbar.

## [0.82.306] – 2026-12-21

### Neu
- Personen lernen ihre RFID-Karte selbst an: Im Benutzermenü gibt es „Meine Karten“ – aber nur an einem Terminal, an dem ein Administrator das Anlernen erlaubt hat (Verwaltung → Kiosk-Terminals, Knopf „Karten anlernen“, Vorgabe gesperrt). Die Karte wird am USB-Leser gehalten, zur Bestätigung fragt PDH das Kennwort der Person ab. Mehrere Karten je Person sind möglich.
- Neue Seite „Karten“ unter Personal: Sie zeigt je Person die Zahl der angelernten Karten und die letzte Verwendung der Karte (Anmeldung, Leitstand, Terminal) – nie die Kartennummer. Administratoren können Karten dort löschen; das steht im Verlauf der Person.
- Neue Rechte „Karten: Seite ‚Karten‘ ansehen“ und „Karten: angelernte Karten löschen“ (Kategorie Personal) sowie „Personal: Bereichsadministrator“. Wer bisher Benutzer verwalten durfte, bekommt die beiden Karten-Rechte mit dem Update.

### Geändert
- Die Kartenanmeldung sucht in den angelernten Karten. Die bisher am Benutzer eingetragene Karte wurde als Karte der Person übernommen und gilt unverändert weiter. Das Kartenfeld am Benutzer (auch bei Zeitarbeitskräften und über die Schnittstelle) speichert neue Karten jetzt als angelernte Karte und prüft sie gegen alle vergebenen; das alte Feld wird nicht mehr beschrieben. Ändert oder leert ein Administrator das Kartenfeld am Benutzer, gilt nur die frühere Altkarte nicht mehr; angelernte Karten löscht man unter Personal → Karten. Am Benutzer steht dazu die Zahl der angelernten Karten mit Hinweis und Link. Steht dieselbe Altkarte bei mehreren Konten, gilt die angelernte Karte, sonst das älteste Konto (Warnung im Server-Protokoll).

### Sicherheit
- Eine Karte gehört genau einer Person. Eine schon vergebene Karte meldet nur „bereits vergeben“ – nie, bei wem; wiederholte Versuche werden gebremst.
- Neu angelernte Karten werden nur als Prüfsumme gespeichert; Kartennummern stehen nirgends im Protokoll, im Verlauf, in Listen oder in Exporten. Bereits vorhandene Karten bleiben im alten Feld am Benutzer lesbar, bis eine Folgeversion sie endgültig entfernt (zusammen mit einer zusätzlichen Absicherung der Prüfsumme). Personen können ihre Karten nicht selbst entfernen.
- Wird eine Karte gelöscht, enden alle Anmeldungen der Person (auch „Dieses Gerät merken“). Jeder Anlernversuch ohne Erfolg zählt in die Bremse (5 Versuche in 15 Minuten); die Obergrenze von zehn Karten wird vor der Prüfung auf „vergeben“ geprüft, sodass sich vergebene Karten nicht ausprobieren lassen.

## [0.82.305] – 2026-12-21

### Behoben
- Die Kachel „Offene Vorgänge“ auf der Startseite nutzt jetzt die ganze Höhe der Kachel: Tabelle, Kacheln und Board füllen den Platz, statt nach etwa der Hälfte zu enden. Bei Bedarf rollt die Liste unter der Kopfzeile. Auf Tablet und Handy bleibt es bei der bisherigen Höhe.

## [0.82.304] – 2026-12-21

### Neu
- Im Benutzermenü gibt es den Knopf „Passwort ändern“: Er öffnet dieselbe Maske wie der Passwortwechsel bei der Erstanmeldung (mit Abfrage des aktuellen Passworts); danach geht es zur vorherigen Seite zurück und dieses Gerät bleibt angemeldet.

## [0.82.303] – 2026-12-21

### Neu

- Verwaltung → Security hat die neue Karte „Abteilungsgrenze für Administratoren“: Sie zeigt den Stand (aus, nur melden, an), die Administratoren mit Stammabteilung und die Zahl der Meldungen des Probelaufs. Der Schalter lässt sich dort umlegen – mit dem eigenen Kennwort als Bestätigung; jedes Umschalten steht im Anmeldeprotokoll und alle Administratoren bekommen eine Nachricht.
- Der Probelauf („Nur melden“) meldet jetzt auch gefilterte Listen, Auswahlen und Live-Verbindungen im Server-Protokoll und nennt den Zugangsweg (Cookie, Bearer, App, KI-Zugang, Karte, Copilot). „Sicht würde eingeschränkt“ steht nur dort, wo die Sicht tatsächlich Abteilungen wegnähme; „würde nach dem Kennwort fragen“ nur bei einer echten Ablehnung. Kennungen, Zahlen und Dateinamen kommen nicht ins Protokoll.

### Geändert

- Neue Installationen starten mit der Abteilungsgrenze „aus“ (bisher „nur melden“). Bestehende Installationen behalten ihren Stand „nur melden“.

### Sicherheit

- Neues Recht „Abteilungsgrenze der Administratoren umschalten“ (`system.admin_home_switch`, nur für alle Abteilungen). Rollen mit „Rollen verwalten“ haben es mit dem Update bekommen. Umschalten geht nur mit dem ausdrücklich vergebenen Recht (überall), immer mit dem eigenen Kennwort und nie als Administrator mit Stammabteilung: Er sieht die Karte nur lesend (403 beim Umschalten), damit die Grenze nicht von ihr selbst gelöst wird. Fehlversuche stehen im Anmeldeprotokoll (Verfahren „stammabteilung-fehler“). Die Notbremse in der Datenbank bleibt (`UPDATE app_settings SET value='off' WHERE key='rights.admin_home';`).

## [0.82.302] – 2026-12-20

### Neu

- Das PDH spielt nach der Anmeldung einen kurzen Willkommensklang und kann bei einer neuen Störung läuten. Beides stellt jede Person unter Mein Konto → Klänge selbst ein: Willkommensklang bei jeder Anmeldung (Vorgabe), einmal am Tag oder aus; Störungsklang aus (Vorgabe), für alle Störungen, die man sehen darf, oder nur für die Instandhaltung.
- Unter Verwaltung → Gestaltung gibt es die Karte Klänge: Dort lassen sich eigene Klangdateien (MP3, OGG oder WAV, höchstens 1 MB) hochladen, anhören und wieder entfernen; ohne eigene Datei gelten zwei mitgelieferte Standardklänge.
- Am Terminal, am Handscanner, am Leitstand und in Druckansichten bleibt es still; Browser spielen Klänge erst nach dem ersten Klick oder Tippen.

### Sicherheit

- Neues Recht „Klänge hochladen“ (nur für alle Abteilungen); wer die Gestaltung ändern durfte, hat es mit dem Update bekommen. Der Upload prüft den Inhalt der Datei statt des Namens.
- Der Störungsklang zeigt nur Störungen, die die Person auch in der Störungsliste sieht; eigene Meldungen läuten nie.

## [0.82.301] – 2026-12-20

### Neu

- Für die Anmeldeseite lässt sich ein Hintergrundbild wählen (Server-Einstellungen → Erscheinungsbild → Anmelde-Hintergrund) mit Vorschau, Entfernen und einem Regler für die Abdunklung (0 bis 80 %, Vorgabe 35 %).
- Das Handbuch erklärt im Kapitel „Server-Einstellungen“, wie man das Hintergrundbild wählt und worauf bei der Lesbarkeit zu achten ist.

### Sicherheit

- Der Upload des Anmelde-Hintergrunds nimmt nur PNG, JPG und WebP bis 2 MB an, prüft den Inhalt des Bildes statt der Dateiendung, lehnt SVG ab und zeigt nur Bilder aus dem Ordner für Firmenlogos an.

## [0.82.300] – 2026-12-20

### Neu

- n8n mit Postgres-Datenbank auf diesem Server bekommt jetzt Knopf und Haken: Das PDH sichert die Datenbank vor dem Update mit (als Datenbank-Administrator, ohne Kennwort), prüft die Sicherung und tauscht erst danach aus.
- Geht das Update schief, spielt das PDH die Datenbank selbst zurück; Datenbank-Änderungen der neuen n8n-Version lassen sich dadurch rückgängig machen.
- Gelingt das Zurückspielen nicht, bleibt n8n gestoppt und die Karte nennt den Ordner der Sicherung zum Prüfen von Hand.
- Bekannte Grenze: Neue Tabellen eines gescheiterten Updates können im alten Stand zurückbleiben.

### Sicherheit

- Vor dem Sichern und Zurückspielen prüft das PDH, dass die Datenbank existiert, keine Systemdatenbank ist und der n8n-Rolle gehört; der Dump ist über Prüfsumme und Datenbankname an den Auftrag gebunden, und zurückgespielt wird nur, wenn kein Container des Dienstes mehr läuft.
- Die Datenbank gilt nur als lokal, wenn n8n sie aus Sicht des Containers wirklich auf diesem Server erreicht (Docker-Adresse, `host-gateway` oder Host-Netz); der Weg gilt nur für n8n.
- Die Datenbanksicherung liegt im Ordner der Sicherung (nur für Administratoren lesbar, Datei 0600); n8n mit Datenbank auf einem anderen Rechner, mit ungewöhnlichem Datenbanknamen oder mit Zugangsdaten aus Dateien bleibt bei den Befehlen zum Kopieren.

## [0.82.299] – 2026-12-20

### Neu

- Neues Hilfsskript `scripts/setup-pdh-server.ps1`: richtet einen Windows Server nur für die PDH-VM (Hyper-V) und `pdhnas` ein (mit `-Plan` nur anzeigen, ändert nur nach Bestätigung, löscht nichts).
- `pdhnas` besteht aus vier verschlüsselten Freigaben: `Datensicherung` (hartes Kontingent, Vorgabe 500 GB) und `Import_Export` für den Benutzer `pdhsync`, `Daten` und `Dokumentenablage` für die Gruppe `PDH-Nutzer`.
- Das Handbuch (Ausfallschutz) beschreibt Plattenaufteilung, Reihenfolge der Einrichtung und den Hinweis auf das zweite Sicherungsziel.

## [0.82.298] – 2026-12-20

### Neu

- Gitea (Repositories und Einstellungen) wird jetzt im Ausfallschutz mitgesichert und beim Wiederaufbau zurückgespielt.

## [0.82.297] – 2026-12-20

### Neu

- Neues Hilfsskript `scripts/export-pdh-vm.ps1`: sichert die PDH-VM von Hand auf ein USB-Laufwerk (mit Prüfsummen, Größenkontrolle und Aufräumen nur eigener älterer Exporte).
- Neues Hilfsskript `scripts/import-pdh-vm.ps1`: spielt einen solchen Export auf einem anderen Hyper-V-Server ein, startet die VM ohne Netz und lässt dich zwischen alter und neuer Adresse wählen; am Ende steht eine Checkliste.
- Handbuch, Kapitel „Ausfallschutz & Wiederaufbau“: neuer Abschnitt „So sicherst du die VM auf ein USB-Laufwerk und ziehst um“.

## [0.82.296] – 2026-12-20

### Neu

- Zusatzdienste aktualisiert das PDH jetzt selbst: In Server-Einstellungen › Cloudflare-Tunnel gibt es bei Grafana, code-server, n8n und pgAdmin den Knopf „Jetzt aktualisieren“ – das PDH sichert die Daten des Dienstes, tauscht das Image, prüft 60 Sekunden lang den Start und die Gesundheitsadresse und geht bei einem Fehler von selbst auf die vorige Version zurück.
- Pro Dienst gibt es den Haken „beim PDH-Update mit aktualisieren“ (Vorgabe: aus): Nach einem erfolgreichen PDH-Update werden diese Dienste nacheinander aktualisiert. Der Haken fasst nur Dienste mit festem, nummeriertem Tag an und nur Neben- und Korrekturversionen – Hauptversionen, bewegliche Tags (z. B. latest) und früher gescheiterte Versionen gibt es nur per Knopf mit Rückfrage. Kann der Lauf nicht stattfinden, wird er nicht später nachgeholt, sondern unter „Zuletzt“ vermerkt.
- Eine Version, die gescheitert ist, steht als „gescheitert“ an der Karte und wird nie von selbst erneut versucht; das Ergebnis des letzten Laufs steht je Dienst unter „Zuletzt“.
- Dienste mit Datenbank außerhalb des Dienstes aktualisiert das PDH nicht selbst, weil es die Datenbank weder sichert noch zurückspielt: Das betrifft n8n mit Postgres (auch auf diesem Server). Die Karte zeigt dort „Datenbank liegt außerhalb des Dienstes – bitte erst die Datenbank sichern“ und die Befehle zum Kopieren. Dasselbe gilt für Dienste mit geteilten Ordnern (z. B. unter /home, /mnt, /srv/pdh-nas), Symlink-Ordnern, ohne Gesundheitsprüfung und für Ollama.
- Bei zwei Servern im Verbund zeigt die Karte nur an (kein Knopf, kein Haken), wie bisher. Für n8n weist das Handbuch darauf hin, erst nach dem Einspielen gesicherter Daten zu aktualisieren; Grafana und code-server richtet das PDH-Skript ein, dabei startet das PDH kurz neu.

### Sicherheit

- Neues Recht „Zusatzdienste aktualisieren“ (`system.service_update_run`) für Knopf und Haken, nur überall vergeben; Rollen mit „Betriebssystem aktualisieren“ haben es durch das Update bekommen. Die Zielversion bestimmt allein der Update-Agent, die Schritte sind fest vorgegeben und laufen außerhalb des Agenten.
- Die Installationsskripte laufen mit Administratorrechten: Das PDH führt sie nur aus, wenn Skript und Dockerfile genau dem Stand der Versionsverwaltung entsprechen. Der Rückfall wartet auf alle noch laufenden Schritte, bevor er beginnt, und die Sicherungen sind nur für Administratoren lesbar.

## [0.82.295] – 2026-12-20

### Behoben

- Datenabgleich (neue Oberfläche): Scharf schalten, Unscharf schalten (Anhalten), Jetzt abgleichen, Takt ändern, Betrieb und Profil löschen stehen jetzt im Menüband in der Gruppe „Profil“, sobald ein Profil gewählt ist. Bisher gab es sie nur im Reiter „Betrieb“ und waren im Menüband nicht zu finden.

## [0.82.294] – 2026-12-20

### Neu

- Neues Hilfsskript `scripts/pdh-firewall.sh`: richtet die Firewall (ufw) des Servers ein. Es erlaubt SSH, Web und PDH nur aus den gewählten Netzen, hält die Datenbank und die Hilfsdienste von außen gesperrt, sichert die alten Regeln und schaltet die Firewall nach 120 Sekunden von selbst wieder aus, wenn du sie nicht bestätigst – so sperrst du dich nicht aus.

## [0.82.293] – 2026-12-19

### Neu

- Zwischenspeicher Valkey: Nach dem Zurückspielen einer Sicherung wird der Zwischenspeicher geleert und neu eingerichtet; ein Update oder Neustart des PDH beginnt ohnehin immer mit einem leeren Bereich. Das war im Handbuch bereits zugesagt und ist jetzt vollständig umgesetzt.
- Mehrere PDH-Systeme an einem gemeinsamen (externen) Valkey: Jeder Lauf legt seine Daten in einem eigenen, zufällig benannten Bereich ab. Eine kopierte Datenbank mit gleicher Kennung – etwa eine Testkopie – liest und leert die Daten des Originals nie.
- Handbuch „Zwischenspeicher (Valkey)“: Hinweise zu kopierten Systemen, zum Wort in `/health` und zu den geprüften Systemen (Debian 13 mit Valkey 8.1.1; unter Ubuntu 26.04 ist die Einrichtung noch nicht abgenommen). Erste Nutzer des Zwischenspeichers gibt es bewusst noch nicht: Die vorhandenen Zwischenspeicher des PDH halten Daten länger als wenige Sekunden oder entscheiden über Rechte; dafür bringt der Zwischenspeicher keinen belegbaren Gewinn.

### Geändert

- Die Schlüssel der Zwischenspeicher-Bereiche verfallen im Dienst nach spätestens 2 Stunden; frühere Läufe hinterlassen dort nichts Bleibendes.
- „Wiederherstellen als Testkopie“ übernimmt die Einstellungen des Zwischenspeichers aus der Sicherung nicht mehr; in der Testkopie ist der Zwischenspeicher danach aus und muss dort bei Bedarf neu eingerichtet werden.

### Behoben

- Der Zeuge des Ausfallschutzes konnte seit einer früheren Version nicht mehr neu gebaut werden (im Bau-Rezept fehlte ein Ordner) und blieb deshalb auf einem alten Stand; das Rezept ist ergänzt.

### Sicherheit

- `/health` nennt zum Zwischenspeicher nur eines von drei festen Wörtern („aus“, „ok“, „gestört“) – nie Adresse, Benutzer, Kennwort oder Fehlertext – und das nur aus dem eigenen Netz; ein Test sichert das ab.

## [0.82.292] – 2026-12-19

### Behoben

- „Valkey installieren“ meldete auf deutschsprachigen Servern fälschlich, das Paket „valkey-server“ sei nicht vorhanden, obwohl es in den Paketquellen steht. Das Skript liest die Paketquelle jetzt unabhängig von der Systemsprache.

## [0.82.291] – 2026-12-19

### Geändert

- Netzwerk: Für „Gilt als innerhalb“ und „Karten erlaubt“ dürfen jetzt auch globale IPv6-Bereiche des eigenen Anschlusses eingetragen werden (beginnen mit 2, höchstens /48 groß). Bisher lehnte das PDH sie als „nicht privat“ ab, sodass Geräte im IPv6-Netz – etwa beim Installieren des Bildschirmschoners – als außerhalb galten. Nur eintragen, wenn das Netz dir allein gehört; größere Bereiche (Provider), Link-Local und fremde IPv4-Bereiche bleiben verboten.

## [0.82.290] – 2026-12-19

### Neu

- Optionaler Zwischenspeicher Valkey als Grundlage: Server-Einstellungen → Zwischenspeicher. Er ist für unkritische Daten gedacht, die das PDH kurz merken kann; **Sicherheitsentscheidungen (Freigaben der Abteilungsgrenze, Sicht auf Dateien, Netze innen/außen, Rechte) laufen bewusst nicht über den Zwischenspeicher** – die Nutzung für unkritische Daten folgt in späteren Paketen, bis dahin legt das PDH dort noch nichts ab. Jeder Server hat seinen eigenen, unabhängigen Valkey (ohne Verbindung untereinander); er speichert nichts auf die Festplatte, steht nicht in der Sicherung und wird nach jedem Update und jeder Wiederherstellung geleert.
- „Valkey installieren“: Der Update-Agent installiert das Paket „valkey-server“ des Betriebssystems und richtet den eigenen Dienst „valkey-pdh“ ein: nur über einen Unix-Socket (kein Netzwerkport), mit Kennwort, höchstens 64 MB; der Dienst darf nur Schlüssel dieser PDH-Installation lesen und schreiben. Das PDH-Dienstkonto wird in die Gruppe „pdh-valkey“ aufgenommen (wirkt nach einem Neustart des PDH-Dienstes). Den Paketdienst „valkey-server“ lässt der Agent unberührt, fremde Dateien, Benutzer oder Gruppen gleichen Namens überschreibt er nie, und „Valkey entfernen“ löscht nur, was ein root-eigener Besitznachweis ausweist. Fehlt das Paket in den Paketquellen, endet die Installation mit einer klaren Meldung und ohne Änderung. Ein externer Valkey des Betriebs lässt sich stattdessen eintragen (nur mit TLS); eingeschaltet wird immer erst nach einer gelungenen Prüfung (Schreiben, Lesen, Ablaufen).
- Der Zustand des Zwischenspeichers (aus, ok, gestört) steht auf der Karte und in /health (Feld „valkey“, nur aus dem Firmennetz).

### Sicherheit

- Ist Valkey aus, gestört oder zu langsam (mehr als 80 Millisekunden je Zugriff, einschließlich Verbindungsaufbau), fragt das PDH die Datenbank. Nach einem Fehler versucht es 5 Sekunden lang gar nicht erst, Valkey zu fragen; eine verspätete Antwort schließt den Schutzschalter nicht wieder, und es gibt nie mehr als eine Handvoll gleichzeitiger Zugriffe.
- Entwertung: Jeder Bereich hat ein zufälliges Kennzeichen (128 Bit); verdrängte oder fehlende Kennzeichen werden nie durch alte ersetzt. Verspätete Antworten einer alten Einrichtung werden verworfen.
- Externer Valkey: nur verschlüsselt (TLS); Ziele im eigenen Gerät, die eigenen Adressen des Servers, Link-Local- und Metadaten-Adressen werden bei jedem Verbindungsaufbau geprüft und abgelehnt (die geprüfte Adresse wird angewählt, keine zweite Namensauflösung). Das Kennwort gilt nur für Adresse, Benutzer und Modus, für die es eingegeben wurde; die Einstellung wird als ein Datensatz gespeichert. Meldungen auf der Karte sind feste Texte, Zugangsdaten stehen nie in Oberfläche oder Protokoll. Antworten von Valkey werden in Zeilenlänge, Tiefe und Gesamtgröße (4 MiB) begrenzt.
- Die Installationskennung muss sich speichern lassen, sonst bleibt der Zwischenspeicher aus (keine gemeinsame Vorgabe); der lokale Dienst darf nur Schlüssel dieser Kennung anfassen.
- Der Update-Agent (läuft als root) schreibt seinen Besitznachweis nur in einen Ordner, den allein root beschreiben kann, fasst nichts per Pfad im Arbeitsordner des Dienstkontos an und weist Links zurück.
- Der Update-Agent prüft den Besitznachweis vor jeder Änderung auf Besitzer (root), Rechte und Links, ersetzt Konfigurationsdateien nur atomar, löscht Benutzer und Gruppe nur, wenn UID und GID noch denen entsprechen, die beim Anlegen festgehalten wurden, behält den Nachweis bei einem fehlgeschlagenen Entfernen und bricht ab, wenn /run/pdh-valkey schon existiert und nicht zu seinem Dienst gehört. Eine verspätete Fehlermeldung öffnet den Schutzschalter nach einer erfolgreichen Probe nicht erneut, und die Antwortgrenze (4 MiB) zählt auch Zeilen und Arrays.

## [0.82.289] – 2026-12-19

### Neu

- Ausfüllformulare: Abgegebene Formulare lassen sich durch Regeln ablegen und versenden. Unter Verwaltung → Protokolle → Trigger gibt es das Ereignis „Formular abgegeben → ablegen oder senden“ mit den Zielen Netzlaufwerk (Pfadmuster mit Anlage und Formularnummer), E-Mail und Netzwerkdrucker; die Regel kann auf eine Vorlage, eine Abteilung oder eine Anlage (Bezug) beschränkt werden. Jedes Ziel wird je Formular höchstens einmal bedient, Fehler werden wiederholt, stornierte Formulare nicht mehr neu zugestellt (ein schon laufender Versand lässt sich nicht zurückholen). Am Netzlaufwerk heißt die Datei mit der vollen Kennung des Formulars; eine vorhandene gleiche Datei zählt als erledigt, eine andere wird nie überschrieben. Hinweis zum Update: vorher offene Formular-Ereignisse abwarten, ältere Programmstände kennen sie nicht. Die Kopie am Bezug unter „Dokumente“ entsteht weiter beim Abgeben selbst.

### Sicherheit

- Ausfüllformulare: Eine Regel handelt nur mit den Rechten der Person, die sie gespeichert hat („Formulare verwalten“ an der Abteilung des Formulars, Sicht auf den Bezug, für fremde Adressen „Formulare freigeben“, für Druck „Formulare drucken“); fehlt ein Recht, wird das Ziel abgelehnt und gezählt. Ein Netzlaufwerk als Ziel verlangt dort das Recht, Netzlaufwerke zu verwalten; Benutzer als Empfänger bekommen das Formular nur, wenn sie es sehen dürfen.
- Ausfüllformulare: Ob eine Person die PDF-Kopie am Bezug ablegen darf, folgt jetzt genau der Regel für Anhänge dort (auch Beteiligte an Vorgängen, Bau-Sperre, Lagerort-Sicht), statt einer eigenen Ableitung.
- Ausfüllformulare: Die Aufbereitung hochgeladener Fotos zählt jeden Versuch, auch beschädigte Dateien – höchstens 10 Dateien je Speichervorgang werden überhaupt bearbeitet.

## [0.82.288] – 2026-12-19

### Sicherheit

- Die Stammabteilung eines Administrators ist jetzt eine echte Grenze (im Modus „on“ von `rights.admin_home`): Sie gilt auch für Schreibwege, die Schnittstelle, KI-Zugang, Copilot sowie Lager und Messmittel, nicht nur für Seiten und Listen. Fremde Abteilungen gibt nur die Kennwort-Freigabe in der Oberfläche frei; ein Listenfilter auf eine fremde Abteilung zeigt den Hinweis „Freigabe nötig“. Die Stammabteilung eines Administrators ändert nur noch die Benutzerverwaltung mit frischer Kennwort-Bestätigung. Im Modus „report“ ändert sich nichts.
- Nachbesserung zur Grenze: Das Umhängen, Wiederbeleben und Löschen einer Abteilung im Bereich der Stammabteilung eines Administrators verlangt eine frische Kennwort-Bestätigung (Kennwortfeld im Formular); die eigene Stammabteilung samt übergeordneten Abteilungen löst ein Administrator nie selbst auf (auch nicht mit Kennwort), eine Stammabteilung wird erst gelöscht, wenn ihre Administratoren umgesetzt sind, und ein Administrator mit Stammabteilung ändert die eines anderen nur innerhalb seiner eigenen Grenze, auch die Zyklusprüfung der Abteilungen – Prüfung und Schreiben laufen dabei unter einer gemeinsamen Sperre. Eine stillgelegte Stammabteilung sperrt die Sicht statt alles freizugeben, ein nicht lesbarer Schalter gilt im Zweifel als „on“, und eine nicht auflösbare Abteilung eines Datensatzes sperrt (nie „abteilungslos“). Lagerbewegungen, Zeitbuchungen, Ansichtsrechte (jetzt geschnitten, nicht nur ersetzt), Abteilungsdokumente, Schicht-PDF, die PDH-App, die Karte am Leitstand, Dateien (Sicht-Zwischenspeicher je Freigabe) und das Rechte-Tor der Schnittstelle halten die Stammabteilung ein; Beteiligt-Sein hebt sie nicht auf; beim Anlegen über die Schnittstelle werden Anlage und Abteilung im Inhalt geprüft, auch bei tief verschachteltem oder unlesbarem Inhalt. Freigaben enden mit ihrem echten Ablauf, beim Abmelden und bei Kennwort- oder Rollenwechsel. Im Modus „report“ treffen Rechteprüfung am Datensatz, Schnittstelle (mit Inhaltsprüfung), Abteilungsbaum und Stammabteilung dieselbe Entscheidung, aber nur protokolliert; gefilterte Listen und Live-Verbindungen zeigt er nicht an. Ein Administrator mit Stammabteilung ändert die eines anderen nur mit bisheriger und konkreter neuer Abteilung in der eigenen Grenze (Leeren geht nicht, auch beim Vergeben der Rolle); in Listen gilt ein Datensatz mit ungeklärter Abteilung als gesperrt. Nicht erfasst bleiben Grafana, pgAdmin, n8n, code-server, das Host-Terminal, ein zweites Administratorkonto ohne Stammabteilung, eine eigene Rolle mit allen Rechten und bereits geöffnete Live-Verbindungen; das steht ehrlich im Handbuch.

## [0.82.287] – 2026-12-19

### Sicherheit

- Ausfüllformulare: Ausfüllen, Fotos, Unterschrift, Abgeben und Verwerfen verlangen das Recht „Formulare lesen und verwenden“ an der Abteilung des Formulars, auch für den Ersteller; eigene abgegebene Formulare bleiben einsehbar.
- Ausfüllformulare: Die PDF-Kopie am Bezug wird nur abgelegt, wenn die Person dort Dateien ablegen darf; sonst wird trotzdem abgegeben und ein Hinweis gezeigt.
- Ausfüllformulare: Das Recht wird vor dem Anlegen geprüft, es entsteht kein Entwurf mehr ohne Recht.
- Ausfüllformulare: Die Datenbank sichert abgegebene Formulare vollständig (nur als Entwurf anlegen, nur die nötigen Spalten je Zustandswechsel, PDF-Prüfsumme, Antworten, Fotos und Unterschriften nie in andere Formulare verschiebbar, Abgabe und gleichzeitige Änderung warten aufeinander, Unterschrift nur auf das eigene Bild).
- Ausfüllformulare: Fotos werden begrenzt (12000 Pixel je Seite, 24 Megapixel), vollständig geprüft und neu abgelegt; beschädigte Fotos werden abgewiesen. Die Aufbereitung läuft vor dem Speichern, ohne die Formularzeile zu sperren.

### Behoben

- Ausfüllformulare: Die Unterschrift gilt nur für den bestätigten Stand; ändern sich Antworten oder Fotos, muss neu unterschrieben werden. Leere und schon verwendete Unterschriften werden abgewiesen.
- Ausfüllformulare: Eine Unterschrift wird erst gesendet, wenn der Stand sicher gespeichert ist (kein Fehler, keine neuen Eingaben, keine offenen Fotos); sonst wartet sie mit Hinweis. Abgeben geht nur einmal zugleich.
- Ausfüllformulare: Eine Unterschrift gilt nur für den Stand beim Klick; wird danach noch etwas geändert, wird sie verworfen und muss neu gezeichnet werden. Ein schon beanstandeter Stand wird nicht noch einmal gesendet.
- Ausfüllformulare: Die PDF-Kopie eines abgegebenen Formulars muss in derselben Buchung wie die Abgabe entstanden sein, zu diesem Formular und seinem Bezug gehören und darf nur einem Formular zugeordnet werden; dasselbe Unterschriftsbild nehmen auch zwei Formulare gleichzeitig nicht an; die Fotos eines Speichervorgangs sind schon beim Aufbereiten auf 60 MB begrenzt.
- Ausfüllformulare: Zahlen werden im Browser wie auf dem Server als Text normalisiert (ohne Rundungsfehler, kein „-0“, große Werte exakt).
- Ausfüllformulare: Bei Eingabe- oder Foto-Problemen wird nicht mehr abgegeben, der Entwurf bleibt mit den Hinweisen.
- Ausfüllformulare: Das Zwischenspeichern verliert keine Eingaben mehr, die während des Speicherns gemacht wurden, meldet Eingabeprobleme und wartet bei Speichern und Abgeben auf einen laufenden Speichervorgang.
- Ausfüllformulare: Bedingungen („Sichtbar, wenn“) werten im Browser wie auf dem Server aus (Dezimalkomma, Auswahl und Ja/Nein getrennt).
- Ausfüllformulare: Gleichzeitiges Abgeben und Verwerfen meldet nicht mehr fälschlich „verworfen“; die Liste „Alle abgegebenen“ zeigt zuerst, was du sehen darfst.

## [0.82.286] – 2026-12-19

### Neu

- Auf der Karte „Dieser Server“ (Verwaltung › Netzwerk) gibt es jetzt „Adresse bearbeiten“: Du stellst eine andere IPv4-Adresse mit Präfix, ein anderes Gateway, ein bis drei DNS-Server und eine Suchdomäne ein oder gehst zurück auf automatisch (DHCP). „Prüfen“ zeigt vorher und nachher nebeneinander, ändert aber noch nichts.
- Vor dem Anwenden prüft der Server per ARP (arping), ob die neue Adresse im Netz schon belegt ist, und ob das Gateway antwortet; ohne gelungene Prüfung (auch ohne installiertes arping, Hinweis „arping installieren“) wird nichts geändert. Liegt die neue Adresse in einem anderen Netz, musst du das ausdrücklich bestätigen und hast 5 statt 2 Minuten Zeit. Bei einer neuen Adresse bietet die Karte den Link auf die neue Adresse an, von dem aus du bestätigst; ohne Bestätigung kommt die alte Einstellung von selbst zurück.
- Im Verbund ändern Adresse und Präfix nur Server, die ausdrücklich als passiv gemeldet sind (der aktive Server erst nach einem Rollentausch; eine andere Präfixlänge zählt wie eine neue Adresse; der Server prüft die Rolle unmittelbar vor dem Anwenden noch einmal), und wartet am Partner eine Netzänderung auf Bestätigung, ist jede Änderung hier gesperrt. „Zurück auf DHCP“ gibt es nur am Einzelserver; im Verbund ist es gesperrt, weil der Router dem Server eine Adresse des Verbunds geben könnte. Die Verbundadresse selbst wird mit diesem Paket nicht umgestellt: Partner und Zeuge müssen danach angepasst werden (eigenes Paket).
- Die Suchdomänen des Servers stehen schon im Formular und werden in der Vorschau mit dem Jetztstand verglichen. Die neuen Texte von „Adresse bearbeiten“ gibt es auch auf Englisch, Mazedonisch, Rumänisch und Türkisch.

### Geändert

- Zurück auf DHCP prüft der Server zusätzlich die zusammengeführte Netzwerk-Einstellung ohne die PDH-Datei und lässt die Bestätigung erst zu, wenn die Karte eine Adresse vom Router und eine Standardroute desselben Leases hat; sonst stellt er sofort die vorige Einstellung wieder her. Lassen sich die Adressen der Karte nicht lesen, gilt sie als nicht bereit.
- Liegt die neue Adresse in einem anderen Netz, prüft das PDH vorab nur die Schreibweise der DNS-Server; der Server testet sie nach der Änderung und hält die Bestätigung zurück, bis das Ergebnis da ist.
- Im Verbund liest der Update-Agent die Rolle direkt vor dem Start noch einmal und schaltet bei jeder Änderung von Adresse oder Präfix die Wartung des Ausfallschutzes ein. Der Stand einer wartenden Änderung am Partner kann bis zu etwa 30 Sekunden alt sein (Handbuch: nie an beiden Servern gleichzeitig ändern).
- Fehler beim Update-Agenten zeigt die Karte mit festen Texten; die technischen Einzelheiten stehen nur im Server-Protokoll.
- Die Wartung des Ausfallschutzes wird automatisch gesetzt und unter Sperre noch einmal geprüft; greift sie nicht, ändert der Server nichts. Eine Reservierung je Auftrag gibt es nicht: Im Verbund nie an beiden Servern gleichzeitig ändern. Sie wird bei jedem Ausgang (bestätigt, zurückgestellt, abgebrochen, nach einem Neustart) wieder ausgeschaltet, und der Countdown zum Bestätigen beginnt erst, nachdem die neue Einstellung angewendet und geprüft ist.
- Nach dem Anwenden prüft der Server, ob Adresse samt Präfix, Standardroute und DNS/Suchdomäne wirklich wirken, und lehnt Änderungen ab, bei denen andere Netplan-Dateien der Karte eigene Adressen, Routen oder DNS-Server einschleusen. Beim Zurück auf DHCP zählen alle Netplan-Ordner; eine feste Adresse oder Route als Rest gilt nicht als Erfolg.
- Die ARP-Prüfung verlangt `arping` aus iputils, eine Karte mit Netzanschluss und tatsächlich gesendete Prüfpakete; ein Ping ersetzt sie nicht.
- Bei einer neuen Adresse in einem anderen Netz speichert der Server das Ergebnis der DNS-Prüfung. „Einstellung behalten“ erscheint erst danach; antworten die DNS-Server nicht, geht die Bestätigung nur über „Trotzdem bestätigen“.
- Die Vorschau meldet dem Update-Agenten den erwarteten Zustand: Hat sich seit der Vorschau etwas geändert, wird nichts angewendet („Der Zustand hat sich seit der Vorschau geändert“). Die Vorschau nennt im Verbund das mögliche Zeitfenster, in dem der Partner den Server nicht sieht, und die Texte zu Gateway-Prüfung und Cloud-init stimmen jetzt mit dem tatsächlichen Ablauf überein.
- Ließen sich die jetzigen Suchdomänen nicht lesen, überschreibt „Adresse bearbeiten“ sie nicht stillschweigend: Du trägst sie ein oder setzt „Keine Suchdomäne“.
- Der Rückfall hat Vorrang: Ist die Frist einer Änderung abgelaufen, wird zuerst zurückgestellt; die DNS-Prüfung (zeitlich begrenzt) hält den Rückfall nie auf, auch nicht bei wiederholten Speicherfehlern.
- Eine neue Frist wird zuerst gespeichert und erst danach der Wecker gestellt; ein zu früh ablaufender Wecker stellt sich neu oder löst sofort zurück. Alle Programmaufrufe unter der Sperre (ip, resolvectl, ping, systemctl, pdh-ha, arping) haben je eine Zeitgrenze; dauern die Vorprüfungen insgesamt zu lange, ändert der Server nichts (eine harte Gesamtgrenze ist das nicht).
- Der Server vergleicht den erwarteten Ausgangszustand noch einmal unter der Sperre. Ändert der Auftrag dann Adresse, Präfix oder DHCP, gilt im Verbund immer „nur passiv“.
- Zurück auf DHCP ist im Verbund ganz gesperrt (Karte, Update-Agent und Skript lehnen es ab); am Einzelserver müssen Adresse und Standardroute zum selben DHCP-Lease gehören, und lassen sich die Adressen der Karte nicht lesen, gilt sie als nicht bereit.
- Gelingt der Rückfall nicht, meldet die Karte „Rückfall fehlgeschlagen“ (nicht „wiederhergestellt“). Der Server versucht es weiter, die Wartung bleibt eingeschaltet, bis die vorige Einstellung wirklich wieder gilt.
- Bricht die Verbindung zum Update-Agenten nach der Annahme ab, zeigt die Karte „Ergebnis unbekannt“ und fragt den Stand weiter ab, statt den Auftrag als abgelehnt zu behandeln.

### Sicherheit

- „Adresse bearbeiten“ geht nur mit dem Recht „Server-Einstellungen“ (Administrator) und verlangt zum Anwenden eine frische Anmeldung (höchstens 10 Minuten) oder dein Kennwort. Jede Änderung steht mit Person sowie alter und neuer Adresse im Server-Protokoll. Der Update-Agent prüft alle Werte noch einmal und lehnt die gemeinsame Adresse des Verbunds, Partner und Zeugen als neue Adresse ab.
- Die Vorschau bindet den Auftrag: Angewendet wird nur mit einer Marke aus der Vorschau, die 5 Minuten gilt, genau einmal, nur für dieselben Werte, dieselbe Sitzung und denselben Zustand des Servers. Ein zweiter Klick startet nichts doppelt. Den Link auf die neue Adresse baut die Karte nur aus dem Auftrag, den der Update-Agent gespeichert hat, nie aus der Adresszeile. Anfragen von fremden Seiten an „Adresse bearbeiten“ werden auch bei frischer Anmeldung abgewiesen.

## [0.82.285] – 2026-12-19

### Neu

- Das Netz, in dem der Server selbst hängt, zählt jetzt automatisch als „innerhalb“: Auf der Seite „Netzwerk“ zeigt die neue Karte „Netze dieses Servers (automatisch innen)“, welche Bereiche das PDH erkannt hat (IPv4-Subnetz und IPv6-/64, aus dem der Server wirklich ins Netz geht: Maßgeblich ist die Standardroute mit der besten Metrik je Adressart, und die Karte muss als echte Ethernet-/WLAN-Karte nachweisbar sein. Führt die bevorzugte Route über Brücke, Docker, Tunnel, WireGuard oder Tailscale oder gibt es mehrere gleichrangige Routen, zählt für diese Adressart nichts. Von der Karte zählt nur ein eindeutiges Netz: bei IPv4 das Netz mit dem Gateway der Standardroute, bei IPv6 das einzige globale oder fd…-Netz der Karte. Mehrere Netze auf dem Anschluss: bitte von Hand eintragen). Du musst dein eigenes Netz nicht mehr von Hand eintragen; weitere Netze fügst du weiter selbst hinzu.
- Neuer Schalter „Eigenes Netz automatisch als innen zählen“ auf der Karte (Vorgabe: an; ändern nur Administratoren mit dem Recht „Server-Einstellungen“, die Änderung steht im Server-Protokoll). Die Karte sagt jetzt genau, was gilt: Ohne ein Netz mit dem Haken „innerhalb“ zählt weiter jede private Adresse.
- Netze aus UniFi (und Omada) lassen sich beim Übernehmen gleich als „innerhalb“ und/oder „Karten erlaubt“ markieren. Beide Haken sind zunächst aus, nichts ändert sich ohne deinen Klick; „Alle übernehmen“ setzt nie einen Haken. Beim ersten Haken warnt die Seite vorher: Danach gelten nur noch die gewählten Netze statt jeder privaten Adresse.
- Die Hinweiszeile „Du kommst gerade aus …“ nennt das eigene Netz des Servers als Grund.
- Das Server-Protokoll meldet jede Änderung der erkannten eigenen Netze und jeden Fehler bei der Erkennung einmal je Änderung; liest das PDH eine der beiden Routendateien nicht, bleibt nur diese Adressart leer.

### Geändert

- Die Nachricht an die Administratoren nach „Angleichen“ eines Netzes nennt genau die Haken, die weggefallen sind („innerhalb“, „Karten erlaubt“ oder beide). Die Übernahme eines Netzes aus dem Controller steht mit Benutzer und gesetzten Haken im Server-Protokoll.
- Ändert sich die Route, die Adresse (mit Netzlänge) oder der Nachweis der Karte (auch unter VLAN und Bündel), erkennt das PDH sein Netz nach wenigen Sekunden neu (spätestens nach einer Minute); beim Umschalten des Schalters sofort. Die Texte auf der Seite „Netzwerk“, die Warnung vor dem ersten Haken und die Meldung beim Einschalten sagen, was wirklich gilt; das Protokoll der Übernahme nennt die Haken, wie sie danach gespeichert sind.
- Ein IPv6-Netz länger als /64 (z. B. /80) zählt genau so, wie es eingestellt ist – nicht mehr das ganze umgebende /64.

### Sicherheit

- Eine Anmeldung aus dem eigenen Netz des Servers zählt jetzt auch dann als „innerhalb“, wenn die Adresse öffentlich ist (IPv6-Präfix des Providers): Dort gilt die Anmeldebremse für innen (nicht die strengere für außen), Gäste sehen im Haus mehr am Leitstand, und der Bildschirmschoner-Verteilcode ist erreichbar. Neu eingestellte Netze mit Haken schließen das eigene Netz nicht mehr aus. Karten und Namensauswahl ändert das nie: Das eigene Netz wird nicht automatisch zum Kartennetz. Über Cloudflare, mit gefälschten Weiterleitungs-Kopfzeilen oder von einem anderen /64 aus ist die Anfrage weiterhin außen.
- Die automatische Erkennung entscheidet nur, wenn das Ergebnis eindeutig ist, und braucht dafür keine Probeverbindung mehr. Ändert sich während der Erkennung etwas, wird das Ergebnis nicht gespeichert und einmal neu ermittelt. Die Karte „Netze dieses Servers“ und das Handbuch warnen: Die Erkennung gilt nur für Netze, die dir allein gehören; bei geteilten Netzen (Hotspot, Rechenzentrum, Mietnetz) ausschalten, bei Policy-Routing eigene Netze von Hand eintragen. VLAN und Bündel zählen nur, wenn alle Karten darunter lückenlos als echt nachgewiesen sind (Linkziele werden aufgelöst); fehlt oder widerspricht sich eine Angabe, bleibt die Adressart leer.

## [0.82.283] – 2026-12-19

### Neu

- Ausfüllformulare lassen sich jetzt ausfüllen und abgeben: Unter Ausfüllformulare startest du beim freigegebenen Formular „Ausfüllen“, wählst falls nötig den Bezug (Anlage, Messmittel, Teil, Person, Lagerort oder Vorgang, mit den Rechten und der Abteilung des Bezugs) und füllst die Felder am Bildschirm aus. Pflichtfelder und „Sichtbar, wenn“-Bedingungen prüft das PDH; der Entwurf wird alle paar Sekunden zwischengespeichert und lässt sich auf einem anderen Gerät weiterfüllen.
- Bis zu 10 Fotos je Formular (jedes wird vor dem Hochladen verkleinert, das Foto-Feld entfällt auf Geräten ohne Kamera) und eine frisch gezeichnete Unterschrift mit Name und Uhrzeit; es wird nie eine Unterschrift gespeichert oder wiederverwendet.
- Beim Abgeben erzeugt das PDH automatisch ein PDF mit allen Antworten und legt es an Anlage, Lagerort oder Vorgang unter „Dokumente“ ab. Ein abgegebenes Formular ist unveränderlich und wird genau einmal abgegeben, auch bei Doppeltipp oder Funkloch. Zum Berichtigen storniert ein Formular-Administrator es mit Grund, danach wird ein neues ausgefüllt.
- Neue Listen „Meine Formulare“ und „Alle abgegebenen“ mit Detailseite, PDF und Fotos; Entwürfe kannst du verwerfen. Es gibt keine neuen Rechte: Ausfüllen mit „Formulare ansehen“, Drucken mit „Formulare drucken“, Stornieren nur für Formular-Administratoren.

## [0.82.282] – 2026-12-19

### Neu

- Neue Dokumentart „Ausfüllformular“: Du gestaltest ein Formular, das später am Bildschirm ausgefüllt wird. Im Editor gibt es dafür die Palette „Eingabefelder“ mit Text, Zahl (mit Einheit, Minimum und Maximum), Datum, Auswahl (auch Ja/Nein und Mehrfachauswahl), Haken, Foto, Unterschrift und Bezug auf Anlage, Messmittel, Teil, Person oder Lagerort. Jedes Feld hat Beschriftung, Pflicht, Hilfetext und eine feste Schlüsselkennung, dazu kannst du ein Feld nur einblenden, wenn ein weiter oben stehendes passt.
- Je Formular legst du fest, ob ein Bezug zu Anlage, Messmittel, Person, Lagerort oder Vorgang Pflicht, erlaubt oder nicht vorgesehen ist.
- Das Eingabeschema ist Teil der freigegebenen Revision und ihres Fingerabdrucks; eine freigegebene Revision bleibt unveränderlich, und die Schlüsselkennung eines schon freigegebenen Feldes lässt sich nicht mehr ändern. Das PDH prüft das Schema beim Speichern und vor der Freigabe (eindeutige Kennungen, gültige Auswahl und Grenzen, Bedingungen nur auf frühere Felder).
- Verwaltung › Ausfüllformulare zeigt die Vorlagen mit Zahl der Eingabefelder und Bezug; die Vorschau zeichnet die Felder als leere Kästen. Das Ausfüllen selbst folgt mit dem nächsten Paket. Unter Formulare › Einstellungen lässt sich die Seite mit „Ausfüllformulare einschalten“ aus- und einschalten (Vorlagen bleiben erhalten).
- Es wird keine Unterschrift an deiner Person gespeichert oder wiederverwendet: Jede Unterschrift zeichnest du bei jedem Formular frisch.

## [0.82.281] – 2026-12-19

### Sicherheit

- Strenge Skript-Regel, in dieser Version nur als Meldung: Das PDH meldet, welche Inline-Skripte und Ereignis-Attribute die Seiten noch haben (Inventur für die spätere Umstellung auf Nonce in den Vorlagen). Es wird nichts gesperrt und nichts durchgesetzt. Unter Verwaltung → Server → Security wählst du „Nur melden: Skript-Blöcke (Vorgabe)“, „Nur melden: Skript-Blöcke und Ereignis-Attribute“ oder „Aus“; die Fundstellen (script-src-elem, script-src-attr) stehen in der Tabelle der Content-Security-Policy. Die Nonce setzt das PDH beim Ausliefern vor jedes Skript-Tag; das schützt noch nicht vor eingeschleusten Skript-Blöcken. Durchsetzen ist erst sinnvoll, wenn die Vorlagen die Nonce selbst setzen und die Meldungen leer sind.
- Dateien unter `/uploads` mit Zugangsschlüssel: Auch hier gelten jetzt eine beendete Terminal-PDH-Sitzung und ein gesperrtes oder entkoppeltes Terminal wie in der Oberfläche.
- Dateien unter `/uploads` im Modus „Aus“ (Notbremse) bekommen `Cache-Control: private, no-cache` und landen nie in einem gemeinsamen Zwischenspeicher.
- Die Fotos der Lieferschein-Erkennung werden nur noch ausgeliefert, wenn die Adresse eine Datei und keinen Ordner meint (keine Ordnerliste).
- Geprüft und schon vorher in Ordnung: Word- und Excel-Vorschau bereinigen den Inhalt (nur erlaubte Tags, keine Skripte, keine fremden Bilder); Schlüssel deaktivierter Benutzer werden an der Schnittstelle höchstens 30 Sekunden lang weiter angenommen; Systembenutzer legt und ändert nur, wer das Recht „Systembenutzer“ hat.

## [0.82.280] – 2026-12-19

### Neu
- Beide folgenden Funktionen wirken in dieser Version nur im Meldemodus: Sie ändern nichts, das Server-Protokoll nennt nur, wo sie etwas ändern würden. Umgeschaltet wird nur in der Datenbank (Tabelle `app_settings`, Schlüssel `rights.hierarchy` und `rights.admin_home`; je Server nach spätestens 10 Sekunden bzw. nach dem Neuladen der Rechte wirksam). Die Abteilungssicht der Stammabteilung gilt für Detailseiten und Listen der Oberfläche, nicht für Schnittstelle, KI-Zugang und Schreibwege.
- Rechte-Hierarchie: Wer eine Tätigkeit ausführen darf (zum Beispiel Störungen bearbeiten), darf dieselben Einträge auch ansehen, und der Bereichsadministrator hat alle Rechte seines Bereichs. Ein ausdrückliches Verbot geht immer vor. Abgeleitete Rechte erscheinen in der Rollenmatrix und bei den Einzelrechten grau mit „durch …“; das Handbuch erklärt es unter „Was schließt was ein“.
- Administrator mit Stammabteilung: Hat ein Administrator eine Stammabteilung, sieht er standardmäßig nur diese Abteilung samt Unterabteilungen; für eine andere Abteilung fragt das PDH beim Öffnen eines Eintrags nach dem Kennwort, danach gilt die Freigabe 15 Minuten.

### Geändert
- „Fremddatenbanken lesen“ (`mcp.read_external`) gehört nicht mehr zum KI-Administrator. Wer bisher KI-Administrator war, behält das Recht: Rollen und Personen bekommen es per Migration ausdrücklich; wem „KI-Administrator“ ausdrücklich verboten war, bekommt dafür ein Verbot, außer die Rolle hat das Recht schon.

### Sicherheit
- Empfängerlisten (zum Beispiel für Abwesenheits-Genehmigungen und Meldungen) berücksichtigen die abgeleiteten Rechte und ein ausdrückliches Verbot – erst, wenn `rights.hierarchy` auf „on“ steht. Im Modus „on“ antwortet das PDH bei einem Datenbankfehler lieber mit „503, später noch einmal versuchen“, als ohne Prüfung zu öffnen.

## [0.82.279] – 2026-12-19

### Sicherheit

- Fotos, Anhänge und Dokumente unter `/uploads` liefert das PDH künftig nur noch mit Anmeldung und nur dann aus, wenn die Person den zugehörigen Vorgang oder Datensatz auch auf dessen Seite sehen darf (Abteilung, „Anlage im Bau“, Archiv). Öffentlich bleiben nur Firmenlogos und Signaturbilder.
- Unter Verwaltung → Server → Security legst du für diese Prüfung fest: „Nur melden“ (Vorgabe, nichts wird gesperrt, nur gezählt, was künftig abgewiesen würde), „Durchsetzen“ oder „Aus“ als Notbremse. Die Zähler der letzten 7 Tage stehen auf derselben Seite, ohne Namen von Personen oder Dateien.
- Profilbilder, Office-Vorlagen und die Fotos der Lieferschein-Erkennung sind unter `/uploads` immer gesperrt (auch bei „Aus“); sie öffnen sich nur über ihre eigenen Seiten mit Prüfung des Rechts. Pfade mit Rückwärtsstrich oder `..` und andere Schreibweisen dieser Ordner weist das PDH ab; jede Ablehnung wird nicht zwischengespeichert.
- Gäste am Leitstand öffnen die Dokumente eines Bausteins „Dokumente“ über ihren Leitstand, nicht mehr über die Dateiadresse.
- Für die Datei unter `/uploads` gilt dieselbe Sichtregel wie für die Anhangsliste der Schnittstelle (`/api/v1/attachments/{art}/{id}`): Ansichtsrecht der Art oder Beteiligung, dazu die Abteilung.
- Die Rückmeldung „Wartung erledigt“ enthält keine Dateiadresse mehr, sondern verweist auf den Auftrag.
- Dateien werden mit `Cache-Control: private, no-cache` und dem ursprünglichen Dateinamen ausgeliefert. Nach dem Umschalten auf „Durchsetzen“ kann ein davorgeschalteter Cache (z. B. Cloudflare) noch alte Antworten halten – dort einmal alles aus dem Cache löschen.

## [0.82.278] – 2026-12-19

### Sicherheit
- Die Lesewege der Schnittstelle prüfen jetzt Recht und Sicht wie die Seiten: Das Verzeichnis der Hersteller und Lieferanten zeigt ohne das Ansichtsrecht nur Name und Nummer (Bankdaten nur mit dem Bearbeiten-Recht), Zeitbuchungen eines Vorgangs und Anhänge gibt es nur mit Sicht auf den Vorgang bzw. den Datensatz, Wartungs-Checklisten nur mit dem Recht „Wartung ansehen“; ein Test erzwingt für jeden neuen lesenden Weg eine Regel. Das Recht der Seite genügt (Ansehen, Bearbeiten oder Erledigen). „Anhänge nur mit Sicht“ betrifft nur die Liste über die Schnittstelle; die Dateien selbst unter `/uploads` bleiben, bis ein späteres Paket den Zugriff sperrt, ohne Anmeldung lesbar.
- Fremde Seiten dürfen das PDH standardmäßig nicht mehr einbetten (Schutz vor Clickjacking); wer das PDH bewusst einbettet, trägt die Herkunft unter Verwaltung › Server › Security ein oder wählt dort „Nur melden“. Wer seit 0.82.265 dort etwas gespeichert hat, behält seine Wahl (meist „Nur melden“) und stellt selbst auf „Einbetten sperren, sonst melden“ um; die gespeicherte Wahl zeigt `SELECT value FROM app_settings WHERE key='security.csp_mode';`. Die Nextcloud-Einbettung ist nur erlaubt, wenn die Browser-Adresse genau `PDH_NEXTCLOUD_BASEURL` entspricht – sonst die Adresse unter „Weitere Herkünfte“ eintragen, vorher die Melde-Tabelle der Security-Seite ansehen.
- Add-in-Webhooks, Drucker (IPP) und die Ollama-Adresse des Copilot erreichen das Firmennetz, aber keine Adressen des Servers selbst (außer Ollama auf demselben Rechner), keine Link-local- und keine Cloud-Daten-Adressen; das Webhook-Geheimnis eines Add-ins zeigt die Schnittstelle nie, nur „gesetzt“, und Fehlermeldungen nennen keine Netzdetails mehr; das Geheimnis lässt sich nur noch mit dem ausdrücklichen Parameter `clear_webhook_secret` entfernen. Ziele auf dem Server selbst (`localhost`, `127.0.0.1`, z. B. n8n oder ein Drucker auf dem PDH-Rechner) gehen nicht mehr: den Dienst über die Adresse im Firmennetz ansprechen; wird auch diese abgewiesen, liegt sie im Bereich des Servers selbst – dann den Dienst auf einem anderen Rechner betreiben.
- Beim Umstellen des Datenschlüssels werden auch alte Klartext-Kennwörter der Verbindungen verschlüsselt; Grafana liest die Einstellungen, die Konfiguration der Verbindungen und die Sitzungs-Verwaltung nicht mehr, und bei SQL-Server- und MySQL-Verbindungen ohne TLS warnt die Verbindungsseite.
- Ein Rollen- oder Kartenwechsel vergisst die gemerkten Geräte („Angemeldet bleiben“) der Person, und „Passwort vergessen“ begrenzt die Anfragen nach der Adresse des Absenders statt der des Proxys.

## [0.82.277] – 2026-12-19

### Sicherheit
- Mailversand: Die Umgebungsvariable `PDH_SMTP_INSECURE` (Anmeldung am Mailserver ohne geprüftes TLS) wird einmalig als Einstellung übernommen. Auf der Seite Security zeigt eine neue Karte „E-Mail-Versand (SMTP)“ klar „TLS-Prüfung ist ausgeschaltet“ und den Knopf „TLS-Prüfung einschalten“; Ausschalten verlangt eine Bestätigung. Änderungen stehen im Verlauf der Karte und im Server-Protokoll. Danach zählt nur noch die gespeicherte Einstellung.
- SQL-Server- und MySQL-Verbindungen: Neuer Haken „Zertifikat vertrauen (nicht prüfen)“ im Verbindungsformular. Vorgabe aus: Das Zertifikat des Servers wird geprüft. Mit Haken bleibt die Verbindung verschlüsselt, das Zertifikat wird aber nicht geprüft; die Verbindungsprüfung warnt dann, und die Änderung steht im Server-Protokoll. Bestehende Verbindungen laufen wie bisher.

## [0.82.276] – 2026-12-19

### Neu
- Die Benachrichtigungs-Mails sind als Dokumente gestaltbar: „Mail: Statusmeldung“ (alle Erinnerungen, Fälligkeiten, Alarme und Zuweisungen), „Mail: Passwort zurücksetzen“ und „Mail: Testmail“ unter Formulare, mit Betreff, Text und Variablen wie die Protokoll-Mail und einer Vorschau mit Beispielwerten. Ohne Änderung bleibt der bisherige Text; der Rückfall „Schichtplan-PDF und Mails mit den fest eingebauten Texten erzeugen“ gilt auch für sie.
- Fußzeile und Absendername dieser Mails gelten nur, wenn ihr Dokument und „Mail: Absender und Fußzeile“ sie erlauben.

## [0.82.275] – 2026-12-19

### Geändert

- Das Recht „Folien des Infobildschirms gestalten“ gilt nur noch in allen Abteilungen; wer es bisher nur für eine Abteilung hatte, hat es jetzt überall, ein Verbot bleibt ein Verbot.

### Sicherheit

- Eine Folie samt ihren Freigaben löschst du endgültig nur mit dem Recht „Folien des Infobildschirms gestalten“, der Formular-Administrator allein darf das nicht.

## [0.82.274] – 2026-12-18

### Sicherheit
- Nach einer Kennwortänderung, einem Zurücksetzen des Kennworts, einem Rollenwechsel oder einem Deaktivieren und Wiedereinschalten des Kontos melden sich alle alten Anmeldungen (Browser und Schnittstelle) ab. Wer sein eigenes Kennwort ändert, bleibt auf diesem Gerät angemeldet. Neu: „Alle Anmeldungen beenden“ in der Benutzerverwaltung und unter „Mein Konto“. Auch der Wechsel in oder aus einem Systembenutzer und ein Kartentausch beenden die Anmeldungen. „Alle Anmeldungen beenden“ am eigenen Konto verlangt zur Bestätigung das Kennwort, wenn die Anmeldung älter als zehn Minuten ist, und macht aus einer alten Sitzung keine frische (SSO-Änderungen verlangen weiter eine neue Bestätigung). Terminals, App-Geräte und KI-Zugangsschlüssel bleiben von einer Kennwortänderung unberührt (sie werden über ihre eigene Sperre beendet). Auch Löschvormerkungen und die Rechte-Sperre nehmen ein so beendetes Token nicht mehr als Person an.
- Systembenutzer (Terminal, Leitstand) anlegen, umstellen oder ändern darf nur noch, wer das neue Recht „Systembenutzer anlegen und ändern“ überall hat (der Administrator und wer bisher „Terminals verwalten“ hatte). Das gilt auch für Terminal koppeln, sperren und löschen, Terminal-PIN, Testzugriff, Einzelrechte, Nextcloud-Konto und Kennwortwechsel eines Systembenutzers. Die Anmeldung eines Systembenutzers gilt jetzt 365 Tage statt 10 Jahre (einstellbar unter Verwaltung › Server › Security bis 10 Jahre); bestehende Anmeldungen laufen bis zum Ablauf oder bis „Alle Anmeldungen beenden“.
- Grafana und die Statistik sehen alle Abteilungen und stehen deshalb nur mit dem Recht „Statistik ansehen“ überall zur Verfügung, nicht mehr mit einem Recht nur in einer Abteilung. Der Nur-Lese-Datenbankbenutzer von Grafana liest keine Spalten mit Kartennummern mehr.
- Neue Kennwörter werden mit Kostenfaktor 12 statt 10 verschlüsselt (bcrypt, Terminal-PINs ebenso). Bestehende Kennwörter bleiben gültig und werden bei der nächsten erfolgreichen Anmeldung still auf Kostenfaktor 12 gehoben, ohne Anmeldungen und gemerkte Geräte zu beenden; Sperrwerte, Spiegelserver und Wartung bleiben ausgenommen. Die Anmeldung dauert dadurch etwas länger (rund 0,25 Sekunden).
- Kartennummern (RFID) stehen in den Formularen der Benutzerverwaltung nur noch gekürzt (letzte vier Zeichen). Bleibt das Feld unverändert, bleibt die Karte erhalten; zum Ändern die neue Nummer eintragen.
- Die Word- und Excel-Vorschau (Dokumente am Leitstand und in Widgets) setzt den Inhalt der Datei nicht mehr ungeprüft ein: Nur harmlose Tags und Attribute bleiben, Skripte, Ereignisse und „javascript:“-Links entfallen, Bilder nur eingebettet.

## [0.82.273] – 2026-12-18

### Neu
- Ausgabe-/Übergabeschein (Betriebsmittel und Messmittel), Arbeitsschein und Prüfprotokoll sind jetzt Dokumentarten unter Formulare: mit Vorlage, Revisionen, Freigabe und Verwendungsvermerk. Wer „Formulare drucken“ hat, kann sie als PDF drucken; dort, wo man sie braucht, steht ein Link (Auswertung der Betriebsmittelausgabe, Verlauf des Messmittels, Vorgang im Menüband und in der Kurzansicht, Nachweise einer Prüfpflicht).
- Unter Formulare › Einstellungen lässt sich je Dokumentart auf die mitgelieferte Vorlage zurückschalten (Rückfall); sie gilt sofort.
- Die Scheine und Prüfprotokolle respektieren das Recht „Formulare drucken“ je Abteilung, nennen nur Anlagen, die du sehen darfst, und lassen stornierte Positionen weg; die Taste „Arbeitsschein“ ist ohne das Recht ausgegraut.
- Auf dem Ausgabe- und Rückgabebeleg stehen Kostenstelle und Anlage je Position; gleiche Teile mit gleichem Ziel werden zusammengefasst, verschiedene Ziele bleiben getrennte Zeilen. Beim Messmittelschein erscheint auch eine interne Kalibrierstelle als Empfänger.

## [0.82.272] – 2026-12-18

### Neu
- Dokumente: Das Schichtplan-PDF ist jetzt ein Dokument. Format (A4 oder A3), Überschrift, Kopf, Fuß und Legende legst du unter Formulare fest; das Planraster zeichnet das PDH wie bisher.
- Dokumente: Neue Dokumentart „Mail“. Betreff und Text der Protokoll-Mail sowie Fußzeile und Absendername aller Mails kommen aus je einem Dokument; ohne Änderung bleibt jede Mail für die Empfänger unverändert.
- Dokumente: Im Editor der Protokolle fügt „Firmenkopf als Master“ den Briefkopf der Firma (Logo, Anschrift, Pflichtangaben) hinzu.
- Formulare › Einstellungen: zweiter Rückfall – Schichtplan-PDF und Mails nehmen wieder die fest eingebauten Texte.
- Schichtplan-PDF: Im Planer-Dialog gilt „Wie im Dokument“ (Vorgabe) das Format des Dokuments; A4 oder A3 überschreibt es für diesen Abzug.
- Dokumente: Schichtplan und Mails gibt es nur als Firmendokument; für eine Abteilung lehnt das PDH sie ab.

## [0.82.271] – 2026-12-18

### Neu
- **Folien des Infobildschirms sind Dokumente:** Jede Folie hat jetzt ein Dokument der Art „Folie“ (16:9) mit Nummer und Revisionen. Bestehende Folien wurden übernommen und sehen genauso aus wie vorher: Eine Folie mit Vorgängen, Statistik, Planung, Aufgaben, Projekten, Bild, Text, Grafana oder Website ist ein Dokument mit einem Live-Objekt über die ganze Fläche. Die Daten liest das PDH wie bisher bei jedem Anzeigen neu, mit den Rechten und der Abteilung des Bildschirms oder Schoners.
- Neu: **„Eigene Folie gestalten“** im Infobildschirm. Die Folie wird im Dokumenten-Designer gestaltet (Text, Linien, Rahmen, Firmenzeile, Datum) und nach der Freigabe auf den Bildschirmen gezeigt.
- Neu: **Anzeigezeiten je Folie** (Wochentage, Uhrzeit von/bis, Gültig ab/bis). Hat eine Folie Anzeigezeiten, erscheint sie nur, solange eine davon gilt.
- Neu: In den Einstellungen der Formulare gibt es den Schalter „Folien des Infobildschirms aus den alten Einstellungen zeigen (Rückfall)“.

### Geändert
- Folien im Infobildschirm anlegen, ändern, verschieben und löschen verlangt jetzt das neue Recht „Folien des Infobildschirms gestalten“ (Kategorie Formulare), das das frühere „Infobildschirm bearbeiten“ 1:1 ablöst. Rollen und Einzelrechte wurden mit gleicher Erlaubnis und gleichen Verboten übernommen; andere Rechte (auch „Formulare erstellen“) bleiben unberührt. Das Recht gilt jetzt nur noch in allen Abteilungen: Wer „Infobildschirm bearbeiten“ nur in einer Abteilung hatte, verliert den Zugang (selten – die Migration vergab das Recht nur an Administratoren und Manager ohne Abteilung). Das alte Recht bleibt als Zeile stehen, wird aber nicht mehr geprüft, angezeigt oder vergeben.
- Das Löschen einer Folie löscht auch ihr Dokument.
- Eine neue eigene Folie erscheint erst auf den Bildschirmen, wenn sie gestaltet und freigegeben wurde (vorher wäre eine leere Folie gelaufen). Anzeigezeiten mit gleichem Von und Bis werden abgelehnt; ein Fenster über Mitternacht gehört zum Wochentag und Datum seines Beginns (Ortszeit des Servers). Bilder fehlen in eigenen Folien vorerst, weil der Player sie noch nicht zeichnet. Jede Folie verbraucht eine Nummer aus dem Nummernkreis der Formulare.

### Sicherheit
- Das Recht für die Folien wurde nicht auf „Formulare erstellen“ abgebildet, sondern durch ein eigenes Recht ersetzt: Wer Folien gestalten durfte, bekommt dadurch nicht das Recht, Protokolle und Firmendokumente zu bearbeiten; wem es verboten war, bleibt es. Das neue Recht gilt nur noch in allen Abteilungen: Wer das alte Recht nur in einer Abteilung hatte, verliert den Zugang zu den Folien (selten). Der Formular-Administrator hat dieses Recht nicht automatisch: Es wird ausdrücklich vergeben. Eigene Folien gestalten, einreichen und freigeben verlangt dieses Recht, „Formulare erstellen“ und „Formulare freigeben“ genügen dafür nicht, und die Einstellungen der Folien-Dokumente sehen nur Personen mit diesem Recht.
- Gibt jemand die Revision einer Folie frei, der die Freigabe für den Bildschirmschoner nicht hat, wird deren Freigabe für den Schoner zurückgenommen (mit Eintrag im Verlauf der Folie), wie beim Speichern im Infobildschirm.
- Folien-Dokumente lassen sich nicht ableiten, nicht in der Formularverwaltung anlegen oder löschen. Die Sperre gegen das Löschen freigegebener Dokumente gilt weiter für alle anderen Dokumente; Folien (und Etikettenvorlagen) sind davon ausgenommen.
- Ein verändertes Dokument kann die Art einer Folie nicht ändern; der Bildschirmschoner zeigt weiterhin nur freigegebene Folien und nie Daten ohne Abteilungsgrenze (Grafana nie).

## [0.82.270] – 2026-12-18

### Neu
- Etikettenvorlagen sind jetzt Dokumente (Arten „Etikett: Lagerplatz“, „Anlage“, „IT“ und „Kanban-Karte“): Sie haben eine Nummer, jedes Speichern im Etiketten-Designer ist eine neue, sofort freigegebene Revision, und beim Drucken auf Zebra, DYMO, Netzwerkdrucker und Kanban-Karten wird vermerkt, welche Revision wie oft gedruckt wurde. Aussehen und Druck bleiben unverändert; Zebra-Text, DYMO-Vorlage und PDF sind gleich wie vorher. Vorhandene Vorlagen werden beim Start einmal übernommen.
- Unter Formulare › Einstellungen gibt es den Schalter „Etiketten mit den alten Vorlagen drucken (Rückfall)“ für eine Nebenversion. Änderungen an Vorlagen gelten immer nur in dem Speicher, in dem sie gemacht wurden: Was im Rückfall gespeichert wird, fehlt nach dem Ausschalten, und umgekehrt.
- Wartet die Übernahme der alten Vorlagen noch (zum Beispiel nach einem Fehler beim Start), weist der Etiketten-Designer darauf hin.

### Geändert
- Die Druckansicht im Browser (Etiketten, A4-Bögen, Kanban-Karten) vermerkt die benutzte Vorlage als verwendet; eine Vorlage mit Verwendung oder mit mehreren Revisionen wird beim Löschen nur ausgeblendet. Ihr Name wird wieder frei, auch bei mehrfachem Ausblenden am selben Tag.
- In der allgemeinen Formularverwaltung gibt es keine Etikettenarten beim Anlegen und keine PDF-Vorschau für Etiketten mehr; die Vorschau zeigt der Etiketten-Designer.

### Sicherheit
- Neues Recht „Etiketten gestalten“ (`forms.labels`, Kategorie Formulare) löst das alte Recht gleichen Namens (`labels.design`) ab. Die Migration überträgt jede Rolle und jedes Einzelrecht 1:1 – Erlaubnis wie Verbot, mit derselben Abteilungsebene; „Formulare erstellen“ ändert sich dadurch weder für Rollen noch für Personen. Gestaltet wird weiter nur mit dem Recht überall, gelöscht nur vom Bereichsadministrator der Art. Folge: Wer Etiketten gestalten durfte, darf weiter genau das und nicht mehr; wer ein Einzelverbot hatte, behält es. Das alte Recht bleibt als Zeile stehen, wird aber nirgends mehr geprüft oder angezeigt.
- Etikettenvorlagen lassen sich in der allgemeinen Formularverwaltung nicht ändern, freigeben oder ableiten; das geht nur im Etiketten-Designer mit seinem Recht.

## [0.82.269] – 2026-12-18

### Sicherheit
- Gespeicherte Geheimnisse (Kennwörter von Fremdsystemen, WLAN-Kennwörter, Zertifikats-, VPN- und SSH-Schlüssel, Microsoft-Tokens) bekommen je Verwendungszweck einen eigenen Teilschlüssel aus dem Datenschlüssel `PDH_SETTINGS_KEY` und ein Formatkennzeichen (`v2`). Der Schlüssel gehört wie die ganze Einstellungsdatei in jede Sicherung; ohne sie sind die Geheimnisse verloren – das Handbuch weist deutlich darauf hin.
- Das neue Format wird erst nach Freigabe in den Server-Einstellungen geschrieben (Karte „Datenschlüssel“, „Ins neue Format umschreiben“, Recht „Security“ in allen Abteilungen). Im Verbund prüft das PDH vorher selbst, dass jeder Server erreichbar ist, die Version hat und dieselbe Schlüssel-Kennung meldet; die Umstellung läuft im Hintergrund, zählt umgeschriebene, nicht lesbare und übersprungene Werte und lässt sich mit „Zurück zum alten Format“ rückgängig machen (mit Wartezeit, damit auch der zweite Server den Schalter kennt). Alte Werte bleiben immer lesbar.
- Lässt sich ein Geheimnis im neuen Format nicht öffnen (falscher Schlüssel), erzeugen Mail-Brücke und ESPPDH kein Ersatzkennwort mehr, das den gespeicherten Wert überschriebe; sie melden den Fehler mit Hinweis auf `PDH_SETTINGS_KEY`.
- E-Mail: Die Anmeldung am Mailserver geht nur noch über TLS mit geprüftem Zertifikat. Bei der Verschlüsselung „none“ wurde bisher das Kennwort auch dann gesendet, wenn der Server kein TLS anbot. Ausnahme bleibt der eigene Rechner (Mail-Brücke); für ein Relais im Haus ohne TLS gibt es den ausdrücklichen Schalter `PDH_SMTP_INSECURE` samt Warnung, die schon vor dem Abweisen erscheint. **Wer ein solches Relais nutzt, muss den Schalter nach dem Update setzen oder das Relais auf STARTTLS umstellen.**
- SQL-Server- und MySQL-Verbindungen (Import/Export): Neue Verbindungen sind mit TLS-Verschlüsselung vorbelegt, ein Hinweis erklärt den Grund und den Umgang mit selbst erzeugten Zertifikaten. Bestehende Verbindungen laufen unverändert weiter.

## [0.82.267] – 2026-12-18

### Sicherheit
- Ausgehende Aufrufe mit frei wählbarem Ziel (Web-Push, Web- und REST-Importe, Bild- und Dokumentensuche) laufen über eine gemeinsame Schutzregel: Der Name wird vor dem Verbinden aufgelöst, es wird nur an die geprüfte Adresse verbunden, und der PDH-Server selbst, Adressen wie 169.254.169.254 (Cloud-Daten), Multicast und Zahlenschreibweisen wie 0x7f.1 oder 2130706433 sind gesperrt. Weiterleitungen werden neu geprüft, nie von https auf http und nie auf den eingerichteten Proxy selbst. Vollbreite-Schreibweisen wie ０ｘ７ｆ．１ gelten wie die normale Adresse.
- Web-Push-Adressen müssen öffentliche Namen sein; schon gespeicherte Abonnements mit unzulässiger Adresse werden entfernt.
- Web- und REST-Importe dürfen weiter Rechner im Firmennetz abfragen, folgen Weiterleitungen aber nur auf denselben Rechner (Zugangsdaten bleiben beim Ziel). Mit PDH_IMPORT_ALLOW_PRIVATE=0 (auch false, aus, off) in der Einstellungsdatei wird auch das Firmennetz gesperrt. Ein eingerichteter Proxy (HTTPS_PROXY, NO_PROXY) wird weiter genutzt, das Ziel wird vor dem Proxy geprüft. Ein Abfragepfad einer Web-Verbindung darf nicht auf einen anderen Rechner zeigen.
- Import- und Export-Dateien: Relative Pfade und .. verlassen den Datenspeicher nicht mehr (früher galt .. ab dem Programmordner), Systemordner, der PDH-Ordner und das ganze Heimverzeichnis des Dienstkontos sind gesperrt, in SQLite-Pfaden werden %, ? und # unschädlich gemacht. Der Laufwerksbrowser, die Dokumentenablage und die Nextcloud-Ordner folgen keinen Verknüpfungen mehr aus ihrem Bereich heraus; Dateinamen . und .. werden ersetzt.
- Hochgeladene Sicherungen: nur ZIP-Archive, höchstens 20 GB und nur wenn der Platz reicht (eine Reserve bleibt frei, gleichzeitige Uploads teilen sich den Platz, Namen sind eindeutig); beim Wiederherstellen sind entpackt höchstens 200 GB erlaubt (die Prüfung läuft auch bei erfundenen Größenangaben nicht über), Verknüpfungen und Geräte im Archiv werden ausgelassen und jede Datei bleibt in ihrer angekündigten Größe.
- Anhänge: Bezugsart und Kennung dürfen nur Buchstaben, Ziffern, _ und - enthalten.

## [0.82.266] – 2026-12-18

### Behoben
- Das Update auf 0.82.265 brach ab und wurde zurückgesetzt: Beim Anlegen des neuen Rechts „Sicherheitseinstellungen verwalten“ scheiterte die Datenbank-Änderung an einem Typfehler. Die Änderung ist berichtigt; das Update auf 0.82.266 holt alles von 0.82.265 nach (Seite „Security“, Leitstand-Absicherung). Die Server sind nach dem Abbruch auf 0.82.263 unverändert weitergelaufen.

## [0.82.265] – 2026-12-18

### Neu
- Neue Seite **Verwaltung › Server › Security** (Recht „Sicherheitseinstellungen verwalten“, nur überall): zeigt den Sicherheitszustand des Servers und schaltet Schutz vor Anfragen fremder Seiten, Content-Security-Policy, Einbetten, CORS, Größengrenze und die Adresse /health.
- Meldungen der Content-Security-Policy werden gesammelt und je Regel gezählt; die Seite zeigt die der letzten 7 Tage. Die drei Leitstand-Schalter (Ein, Aus oder „Nicht festgelegt“ mit der Vorgabe des PDH) wertet der Leitstand mit Sicherheitspaket 2 aus.

### Sicherheit
- Schreibende Anfragen aus dem Browser (POST, PUT, PATCH, DELETE) werden abgewiesen, wenn sie von einer fremden Seite kommen (Sec-Fetch-Site, sonst Origin oder Referer). Zugangsschlüssel, Terminals, App, pdh-ha, Update-Agent und Werkzeuge ohne Anmelde-Cookie sind nicht betroffen.
- Alle Antworten tragen jetzt X-Content-Type-Options, Referrer-Policy und Permissions-Policy (Kamera, Mikrofon und Standort bleiben für das PDH selbst erlaubt); HSTS lässt sich auf der Seite Security zuschalten (ab Werk aus, weil Terminals über http laufen können).
- Einbetten durch fremde Seiten wird zunächst nur gemeldet (Modus „Nur melden“); im Modus „Durchsetzen“ sind nur das PDH selbst, die öffentliche Adresse, Nextcloud und die Herkünfte erlaubt, die du auf der Seite Security einträgst.
- CORS: Das bisherige „für alle offen“ ist weg. Offen bleibt nur die App-Schnittstelle (mit Zugangsschlüssel); für andere Webseiten trägst du Herkünfte auf der Seite Security ein. Anmeldedaten gehen nie mit.
- „Zurück“-Adressen (Sprache, Übersetzung, Kanban, Profilbild, Zertifikate) nehmen nur noch eigene Adressen an; Backslash, Tabulator und Steuerzeichen führen zur Startseite.
- JSON- und Formularanfragen sind auf 5 MB begrenzt (einstellbar); Dateien, Terminal-Fotos, App und Chat haben ihre eigenen Grenzen.
- Der Server wartet höchstens 10 Sekunden auf Kopfzeilen und trennt untätige Verbindungen nach 120 Sekunden.
- /health meldet von außen und über Cloudflare nur noch „ok“; Version, Modus und Stand der Migrationen sehen nur Geräte im eigenen Netz (pdh-ha, Update-Agent, Zeuge). Auf der Seite Security lässt sich das wieder öffnen.

## [0.82.264] – 2026-12-18

### Sicherheit
- Leitstand: Annehmen, Warten, Verwerfen, Zuweisen und Anlegen brauchen jetzt einen Nachweis (Anmeldung, Kurzanmeldung oder RFID-Karte) und prüfen Recht, Abteilung, Sperre „Anlage im Bau“ und Sicht am Vorgang; zugewiesen wird nur an Personen, die den Vorgang sehen dürfen. „Fertigmeldung starten“ prüft Sicht, Abteilung und Bau-Sperre; das Recht selbst wird erst im Abschluss-Assistenten geprüft.
- Leitstand: Die Namensauswahl ohne Karte entfällt. „privat = Kartennetz“ gilt am Leitstand nur noch mit ausdrücklich freigegebenen Kartennetzen oder an gekoppelten Terminals – auch beim Öffnen eines Vorgangs per Karte. Bestehende Wandbildschirme in Standardnetzen brauchen Anmeldung oder den Rückfall „Personenauswahl ohne Karte“ (Verwaltung → Server → Security).
- Leitstand: Die Tafel zeigt Gästen im Firmennetz nur Titel, Anlage, Status und Priorität, von außen nur den Anmeldehinweis; auch Kalender, Schichtplan, „Neu“-Markierung und Meldungen über den Link folgen dieser Regel (Schalter „Tafel für Gäste“ unter Verwaltung → Server → Security).
- Leitstand: Das Anlegen ist je Person (30 pro Stunde) und je Absender (10 pro Minute) begrenzt; Wege ohne Anmeldung und Karte zählen zusätzlich gemeinsam.

## [0.82.263] – 2026-12-18

### Sicherheit
- Update-Agent (Installation ohne Docker): Der Agent läuft als root und las bisher die Datei `.env` des PDH – eine Datei, die der Dienstbenutzer selbst schreibt. Er liest jetzt seine eigenen Einstellungen aus `/etc/pdh/update-agent.env` (nur root lesbar). **Einmalig nach dem Update auf jedem Server:** im PDH-Ordner `sudo ./install-update-agent.sh` ausführen, das legt die Datei aus der bisherigen `.env` an (das Token bleibt gleich) und frischt sie bei jedem Lauf auf. Bis dahin läuft alles wie bisher; Agent und Update warnen im Protokoll. Die Datei wird im Verbund nicht gespiegelt. Der Update-Zweig wird dem Update-Skript vom Agenten mitgegeben.
- Update: Programme (PDH, Update-Agent, `pdh-ha`) baut root nicht mehr im PDH-Ordner, den der Dienstbenutzer ändern kann, sondern aus dem geprüften Stand (`git archive`) in einem Ordner, der nur root gehört, mit fester Go-Umgebung (der Bau lädt bei Bedarf die Go-Version aus `go.mod` von proxy.golang.org nach). Agent und `pdh-ha` werden aus `/var/lib/pdh-build/stage` eingesetzt, die Hilfsskripte von root (`pdh-ha`, ESPHome, Betriebssystem-Update) kommen aus dem geprüften Stand; root schreibt nicht mehr in `bin/` und `.env`. Das erste Update nach dem Wechsel (gebaut noch vom alten Skript) wird beim Abschluss erkannt und baut den Agenten einmal nach. Vor jeder Änderung prüft das Update, dass der Dienstbenutzer `bin/` und `.env` schreiben kann (sonst „Nichts geändert“ mit dem passenden `chown`-Befehl). Im Verbund `install-update-agent.sh` erst ausführen, wenn beide Server diese Version haben; nach einer Änderung des Datenbank-Kennworts das Skript erneut ausführen. **Noch nicht abgedeckt:** `install_update.sh` und `install-update-agent.sh` führt der Agent weiter aus dem PDH-Ordner aus, ebenso `install-code-server.sh` sowie `pdh-install`, `pdh-ha-join`, `pdh-restore` und `pdh-vm-prepare`; `.git/` gehört dem Dienstbenutzer (git liest es nur als Dienstbenutzer, ohne Hooks); das erste Update nach dem Wechsel läuft mit dem alten Agenten ohne Abgleich des vorab gebauten Stands; `git archive` achtet weiter auf `.gitattributes` (nur Einstellungen des Benutzers sind abgeschaltet).
- Programmbibliotheken aktualisiert, damit bekannte Schwachstellen wegfallen: Go 1.27.5, golang.org/x/net, pgx, excelize, jwt, go-smtp, klauspost/compress, chi (Web-Router), sftp und weitere. `govulncheck` meldet danach nichts mehr und läuft künftig bei jedem Push in der automatischen Prüfung.
- Mitgelieferte Browser-Bibliotheken für die Dokumentansicht erneuert: mammoth 1.11.0 (Word) und SheetJS 0.20.3 (Excel, schließt bekannte Lücken der Version 0.18.5).

### Geändert
- Die Mail-Brücke bringt die Anmeldung per LOGIN jetzt selbst mit (die Bibliothek hat sie entfernt); Altgeräte mit nur LOGIN funktionieren weiter.

## [0.82.262] – 2026-12-18

### Neu
- Bildschirmschoner für Windows (Programm 1.1.2): Das Programm erzeugt beim Koppeln einen eigenen Schlüssel, meldet sich signiert unter /screensaver an und erneuert seine Identität ab 30 Tage vor Ablauf selbst.
- Bereits gekoppelte PCs werden im Firmennetz beim nächsten Start automatisch auf die Geräteidentität umgestellt.
- Pipinet: Jedes Gerät bekommt beim Koppeln eine eigene Identität mit unveränderlichem Namen (`<art>-<name>.pipinet`) und eigenem Schlüssel; jede Anfrage des Geräts ist signiert und gilt auf jedem Weg – Firmennetz, Tailnet, Cloudflare.
- Neue Seite Verwaltung → Geräteidentitäten (Pipinet): alle Identitäten mit Ablauf und Fingerabdruck, Sperren mit einem Klick (neues Recht „Geräteidentitäten verwalten“, bisherige Inhaber von „Netzwerk verwalten“ haben es).
- Erneuerung von selbst 30 Tage vor Ablauf (Laufzeit 90 Tage, alter Schlüssel noch 7 Tage gültig); 14 Tage vor Ablauf meldet das PDH ein Gerät, das nicht erneuert hat.
- Bildschirmschoner für Windows, Serverseite: Koppeln, Anmelden, Abmelden und Nachrüsten mit Geräteidentität unter `/screensaver/v1/…`. Die Anmeldung eines PCs mit gültiger Identität gilt unabhängig vom Netzort (Firmennetz, Tailnet, Cloudflare) als „innerhalb“; Koppeln und Nachrüsten bleiben auf das Firmennetz begrenzt. Die alten Wege bleiben vorerst als Rückfall.
- Der Download-Befehl für das Programm braucht keine Ausnahme mehr für den Netzort, sondern nur noch den Einmal-Code (15 Minuten, genau einmal).
- Neues Handbuch-Kapitel „Pipinet – Geräteidentitäten“; eine Testkopie sperrt alle Geräteidentitäten.

### Sicherheit
- Das Programm fällt bei einem älteren Server auf die alten Wege zurück; ein Gerät mit gültiger Identität gilt unabhängig vom Netzort als innerhalb, ein gesperrtes sofort nicht mehr.- Anfragen von Geräten sind gegen Wiederholung (Zeitfenster, einmalige Kennung), Verfälschung (Pfad und Inhalt sind mitsigniert) und Rechtegewinn gesichert; eine Sperre wirkt sofort. Am Spiegelserver sind nur lesende Anfragen erlaubt. - Gerätezertifikate stammen aus einer eigenen Pipinet-Zertifizierungsstelle mit eigenem Schlüssel und eigener Sperrliste (`/pipinet/crl.pem`), getrennt von der PDH-Zertifizierungsstelle – ein Gerät kommt damit nie an der Zertifikatspflicht der Nextcloud vorbei. - Fehlversuche zählen je Absender-Adresse hinter dem Proxy (nicht mehr für alle gemeinsam) und bei Geräteanfragen je Gerätekennung; erfundene Kennungen sperren kein echtes Gerät aus. - Die Bremse trifft nur ungültige Geräteanfragen (auch je Netz bei IPv6); gültig signierte Anfragen werden nie gebremst, eine falsche Uhr zählt nicht als Fehlversuch. - Die Sperrliste nennt alle Zertifikate einer gesperrten Identität, auch frühere, und wird höchstens einmal je Minute neu erstellt; Zertifizierungsstelle und Sperrliste legen die Stelle nie selbst an. Der Schlüssel der Pipinet-Zertifizierungsstelle liegt in eigener Tabelle, für Grafana gesperrt. - Nach einem Neustart des Servers werden vor dem Start signierte Anfragen abgewiesen (leerer Speicher für benutzte Anfragen); das Gerät versucht es von selbst erneut. - Unbekannte Kennungen und Fingerabdrücke werden aus einem Verzeichnis im Speicher abgewiesen, ohne Datenbankabfrage und ohne den Inhalt zu lesen; gebremste Absender prüfen höchstens 4 Anfragen gleichzeitig (insgesamt 16). Auch gebremste Absender erfahren bei gültig signierten Anfragen die echte Ablehnungsart. - Eine Sperre von Hand gilt auch für eine schon automatisch gesperrte Identität; beim Neu-Koppeln wird die Abteilung nachgezogen. Der Menüpunkt Geräteidentitäten erscheint nur mit dem Recht überall. - Ein Gerät lässt sich von Hand auch dann sperren, wenn es schon automatisch gesperrt war; danach ist es nicht mehr neu koppelbar. Erneuern mit dem vorherigen Schlüssel geht nur, solange der aktuelle noch nie benutzt wurde (verlorene Antwort). - Beim erneuten Koppeln ist der Beweis der früheren Identität an den neuen Schlüssel und den Verteilcode gebunden; ersetzte oder verwaiste Identitäten werden gesperrt, die Abteilung zieht mit.

## [0.82.261] – 2026-12-18

### Neu
- Dashboard: In den Einstellungen jeder Kachel wählst du „Anzeigen auf“ (Allen Geräten, Nur Smartphone und Tablet, Nur PC). Die Kachel „Scannen“ ist beim neuen Hinzufügen auf „Nur Smartphone und Tablet“ voreingestellt; bestehende Kacheln bleiben unverändert.

## [0.82.260] – 2026-12-18

### Neu
- SSH-Zugang über Cloudflare: Die Karte kann jetzt einen SSH-Schlüssel erzeugen oder deinen eigenen öffentlichen Schlüssel übernehmen und zeigt Zustand, öffentlichen Schlüssel und Fingerabdruck. Den privaten Schlüssel zeigt sie nur einmal beim Erzeugen.

- Beim Übernehmen gilt ein Schlüssel nur für Verbindungen vom Server selbst (so kommt der Cloudflare-Tunnel an, das gilt aber für jeden Prozess auf dem Server); wahlweise lässt sich „auch direkt im Firmennetz“ erlauben. Agent- und X11-Weiterleitung sind immer gesperrt.
- Der private Schlüssel steht nach dem Erzeugen versteckt in der Seite und erscheint erst mit „Anzeigen“; nach dem Download wird er wieder verborgen. Im Verbund wirkt Entfernen nur auf dem jeweiligen Server; am Spiegel zeigt die Karte dazu einen Hinweis.

### Sicherheit
- Schlüssel schreibt nur der Update-Agent, nur ins Dienstkonto (nie root), über geöffnete Dateien statt Pfade (keine Verknüpfungen, Besitzer und Rechte am Handle geprüft) und mit Sicherung der Datei; vorhandene Schlüssel bleiben, eine gleichzeitig geänderte Datei wird nicht überschrieben. Erzeugen, Übernehmen und Entfernen fragen nach dem Kennwort, verlangen zusätzlich das Recht „Terminal zum Linux-Host“ überall und sind am Spiegel und in der Wartung gesperrt.
- Der Agent setzt `from="127.0.0.1,::1"` selbst; eigene Optionen aus der Eingabe werden abgelehnt. Der private Schlüssel lässt sich nur herunterladen, nicht kopieren.

## [0.82.259] – 2026-12-18

### Sicherheit
- Anhänge werden mit festem Dateityp ausgeliefert: Bilder (JPG, PNG, GIF, WebP) und PDF (ohne eigene Schutz-Regel, damit die Betrachter laufen) erscheinen wie bisher im Browser, alle anderen Anhänge (auch Text, CSV, Verknüpfungen) werden heruntergeladen und nie als Webseite geöffnet. Damit lässt sich über hochgeladene Dateien kein Schadcode mehr einschleusen.
- Das Anmelde-Cookie ist für Skripte der Seite nicht mehr lesbar (HttpOnly) und wird bei verschlüsselter Verbindung nur verschlüsselt gesendet (Secure); dasselbe gilt für das Rückkehr-Cookie am Terminal und Leitstand.

## [0.82.258] – 2026-12-18

### Neu

- Protokolle: Ein Trigger kann ein freigegebenes Protokoll nicht nur per E-Mail zustellen, sondern auch als Anhang an die Anlage, auf ein Netzlaufwerk (Pfadmuster aus festen Platzhaltern) und auf einem festen Netzwerkdrucker ausgeben.
- Zeitpläne und Trigger haben ein Zeitfenster (gültig ab/bis, Wochentage).
- Jede Zustellung wird je Protokoll, Regel und Ziel nur einmal ausgeführt; eindeutige Fehler werden nach 15 Minuten, 1, 6 und 24 Stunden wiederholt, unklare nie.

### Geändert

- Die Regeltabellen der Protokollierung heißen jetzt „doc_*“ und gelten für alle Dokumentarten; die vorhandenen Regeln laufen unverändert weiter.

### Sicherheit

- Zustellungen laufen mit den Rechten der Person, die die Regel zuletzt gespeichert hat; Druck verlangt „Formulare drucken“, Adressen außerhalb der Benutzerliste „Formulare freigeben“. Druck ist je Regel auf 200 Kopien begrenzt, Netzlaufwerk-Pfade enthalten nie „..“.
- Als Ziel eines Triggers erscheinen nur Netzlaufwerke, die für Import und Export freigegeben und schreibbar sind; ein neues Laufwerk wählt nur, wer Netzlaufwerke verwalten darf.
- Der Anhang an der Anlage gilt nur für Wartungsprotokolle und legt keine zweite Kopie ab, wenn das Protokoll seine schon hat. Ein Wartungsprotokoll mit Auftrag gilt als abgelegt, sobald seine freigegebene Kopie an der Anlage liegt; fehlt sie noch, wartet das Ziel, danach meldet es einen Fehler mit Wiederholung. Nur eine Entwurfskopie zählt nicht.
- Das Pfadmuster eines Netzlaufwerk-Ziels ändern und das Netzlaufwerk einer Regel entfernen darf nur, wer Netzlaufwerke verwalten darf. Ist ein eingetragenes Laufwerk nicht mehr freigegeben, bleibt es in der Auswahl sichtbar („nicht mehr freigegeben“), und die Regel lässt sich nur mit einem anderen Laufwerk speichern – das Ziel entfällt nie stillschweigend.

### Behoben

- Ein nicht erreichbarer Mailserver gilt bei einer Zustellung als Fehler mit Wiederholung statt als abgelehnt.
- Ein Datenbankfehler beim Prüfen des Netzlaufwerks gilt als Fehler mit Wiederholung statt als dauerhaft abgelehnt; ausgeschaltete Regeln und geänderte Regeln verlängern die Wartezeit eines Ereignisses nicht mehr.
- Wartende Wiederholungen halten neue Ereignisse nicht mehr auf, und die Regelliste behält den letzten Fehler beim Warten und zählt Zustellungen mit Fehler, unklar oder abgelehnt.

## [0.82.257] – 2026-12-18

### Neu
- Formulare: Firmenvorlagen lassen sich in Abteilungen und für Personen ableiten. Die Firma sperrt Seitenformat, Ausgabearten, Dokumentenkopf, Master, Seitenaufbau oder einzelne Objekte; gesperrte Teile kommen immer aus der aktuellen Firmenvorlage.
- Formulare: Eine Firmenvorlage kann als Standardvorlage der Art verbindlich sein oder Abweichungen erlauben. Beim Erzeugen eines Protokolls gilt zuerst die persönliche, dann die Standardvorlage der Abteilung, dann die der Firma.
- Formulare: Gibt die Firma eine neue Revision frei, melden wir das den Verantwortlichen der Ableitungen; passt eine Ableitung nicht mehr, steht sie auf „Basis geändert – bitte prüfen“ und es gilt bis dahin die Firmenvorlage.
- Formulare: Befristete Ausnahmen von den Sperren beantragt die Abteilung, der Formular-Administrator genehmigt oder lehnt ab. Nach Ablauf ist der Teil von selbst wieder gesperrt.

### Sicherheit
- Formulare: Gesperrte Teile einer Ableitung prüft der Server bei jedem Speichern, auch über die Schnittstelle; der Pflichtteil des Dokumentenkopfs bleibt immer – auch bei einem eigenständigen Dokument mit Ausnahme.
- Formulare: Persönliche Dokumente sind nur für ihre Eigentümerin oder ihren Eigentümer und die Formular-Administratoren sichtbar; den persönlichen Standard setzt nur die Person selbst.
- Formulare: Das Overlay einer Revision in Prüfung ist unveränderlich und gehört zum Fingerabdruck; ein Protokoll hält fest, auf welcher Revision der Firmenvorlage es beruht.
- Formulare: Eine Ausnahme, die die antragstellende Person selbst genehmigt, wird im Vermerk gekennzeichnet und den Formular-Administratoren gemeldet.

### Behoben
- Formulare: Ändert die Firmenvorlage ihre Sperren, steht kein Objekt doppelt und keines fehlt: Objekte der Firmenvorlage sind die Untergrenze (auch mit der Ausnahme „Gesperrte Objekte“, die sie ändern, aber nicht entfernen lässt); eine Ableitung mit geänderten Sperren steht auf „bitte prüfen“.
- Formulare: Ein eigenständiges Dokument behält den Pflicht-Dokumentenkopf auch beim Einreichen, Freigeben und Setzen als Standard; ältere Revisionen ohne Kopf bekommen ihn bei der Auswahl. Wer ein Dokument im Editor speichert, nachdem sich die Firmenvorlage geändert hat, bekommt den Hinweis „Bitte neu laden“.
- Formulare: Eine persönliche Ableitung kann ihre Eigentümerin auch ohne Stammabteilung bearbeiten, einreichen und mit Ausnahme versehen; freigeben darf der Formular-Administrator überall. Fremde sehen persönliche Ableitungen nicht in der Liste der Firmenvorlage.
- Formulare: Eine neue Revision einer Ableitung behält ihre Abweichungen; der Editor arbeitet auf der wirksamen Fassung, auch wenn sich die Firmenvorlage geändert hat. Gesperrte Objekte stehen an ihrer Stelle und verdoppeln sich nach Ablauf einer Ausnahme nicht.

## [0.82.256] – 2026-12-18

### Behoben
- Anmeldemaske: Das unsichtbare Kartenfeld bekam fälschlich auch ein Auge; es hat jetzt keins mehr.

## [0.82.251] – 2026-12-18

### Neu
- Anmeldemaske: An jedem Passwortfeld zeigt ein Auge das Passwort an oder verbirgt es wieder.

### Geändert
- Anmeldung mit Karte: Der Kartencode lässt sich nicht mehr von Hand eingeben und wird nie angezeigt. Die Maske zeigt nur noch grün „Karte erkannt“ oder rot „Access denied“.

## [0.82.245] – 2026-12-18

### Neu
- Bildschirmschoner für Windows: Beim Erzeugen des Installationsbefehls wählst du, worüber der PC das PDH erreicht – intern, Tailnet oder Cloudflare. So lädt ein PC im Haus nicht versehentlich über Cloudflare und wird als „außen“ abgewiesen.

## [0.82.244] – 2026-12-17

### Behoben

- Formulare: Am Entwurf einer Revision fehlte die Taste „Bearbeiten“, der Editor war nicht erreichbar.

## [0.82.243] – 2026-12-17

### Sicherheit

- Ein Versand-Trigger an Adressen außerhalb der Benutzerliste verlangt „Formulare freigeben“ – beim Speichern und bei jedem Lauf. Fehlt das Recht dem Besitzer der Regel, wird nichts gesendet und die Regel ruht mit Grund.
- Die Freigabe eines Dokuments verlangt die Prüfsumme der gesehenen Revision; ohne sie wird nicht freigegeben.
- Ein Einzelverbot von „Protokolle versenden“ verbietet „Formulare freigeben“ auch dann, wenn zugleich „Protokolle freigeben“ einzeln erlaubt war (Verbot gewinnt).

### Behoben

- Lässt sich der Dokumentkopf (Dok.-Nr., Historie) nicht lesen, wird das Protokoll nicht ohne ISO-Kopf erzeugt oder eingefroren, sondern die Aktion bricht mit Fehler ab.

## [0.82.242] – 2026-12-17

### Sicherheit

- Protokolle an Adressen außerhalb der Benutzerliste verschicken darf nur, wer „Formulare freigeben“ hat.
- Ein Einzel-Verbot von „Protokolle versenden“ gilt nach dem Umstellen der Rechte als Verbot von „Formulare freigeben“; Verbote bleiben Verbote.
- Freigabe einer Revision prüft den Stand unter der Sperre: Hat sich die Revision seit dem Öffnen der Seite geändert, wird nicht freigegeben. Wer irgendwann an der Revision mitgeschrieben hat, gibt sie nicht allein frei.
- Größen- und Wertegrenzen beim Speichern (Lage 0–1000 mm, Schriftgröße 4–72, höchstens 20 Seitenarten und Master, 1 MB); die Vorschau zeigt nur Dokumente ohne offene Punkte.
- Das PDF eines Protokolls am Bildschirm braucht nur das Leserecht; „Formulare drucken“ gilt für den Sammeldruck (das eigene Zeitprotokoll bleibt druckbar).

### Geändert

- Der ISO-Dokumentenkopf erscheint in echten Protokollen (Dok.-Nr., Revision, Historie).
- Die erste Revision eines Dokuments lässt sich nur mit dem ganzen Dokument löschen; ein Dokument kann nur auf eine freigegebene eigene Revision zeigen.
- Der Menüpunkt „Formulare“ erscheint auch mit „Formulare erstellen“.

## [0.82.241] – 2026-12-17

### Neu

- Formulare: Der Editor zeigt die Elemente auf einer freien Fläche – ziehen, einrasten, mit Pfeiltasten verschieben, Größe ändern, auch per Berührung.
- Mehrere Seitenarten und Master (Rand, Kopf- und Fußhöhe) je Dokument, Tabellenspalten, Bedingungen, „Ausblenden, wenn leer“ und eine Hilfe zum Einfügen von Variablen.

## [0.82.240] – 2026-12-17

### Neu

- Formulare: Entwürfe lassen sich mit „Bearbeiten“ ändern – Elemente von Kopf, Inhalt und Fuß in einer Liste mit Art, Text, Feld, Lage, Größe und Ausrichtung; hinzufügen, entfernen, Dokumentenkopf wählen, Vorschau, offene Punkte vor der Prüfung.

## [0.82.239] – 2026-12-17

### Neu

- Formulare: Zu jeder Revision gibt es eine Vorschau als PDF mit Beispieldaten; ein Dokumentenkopf (ISO oder kompakt) zeigt Nummer, Revision, Gültig ab und Freigabe.
- Für Wartungs- und Zeitprotokoll liegt einmalig ein Entwurf „Revision 2“ mit ISO-Kopf bereit, den ein Mensch prüft und freigibt.
- Im Menüband der Formulare stehen „Neues Formular“ und „Einstellungen“ (ohne Recht grau mit Grund).

### Geändert

- Protokoll-PDF und Sammeldruck verlangen das Recht „Formulare drucken“ (die verantwortliche Person darf ihr Protokoll weiter drucken).
- Gibt jemand ausnahmsweise selbst frei, weil niemand sonst freigeben darf, erfahren es alle mit „Formulare verwalten“.

## [0.82.238] – 2026-12-17

### Neu
- Wartungs- und Zeitprotokolle erzeugen ihr Aussehen jetzt aus der freigegebenen Revision des Firmendokuments (Verwaltung › Formulare). Jedes Protokoll merkt sich Dokument und Revision, und das freigegebene PDF trägt eine Prüfsumme.
- Unter Formulare › Einstellungen lässt sich ein Rückfall einschalten, der Protokolle wieder mit der mitgelieferten Vorlage erzeugt.

## [0.82.237] – 2026-12-17

### Neu
- Unter Verwaltung › Formulare gibt es jetzt Dokumente mit Nummer (FB-0001) und Revisionen: Entwurf, Prüfung, Freigabe, ersetzte Fassungen bleiben nachlesbar. Die beiden Protokollarten sind als mitgelieferte Firmendokumente schon da; ihr Aussehen ändert sich nicht.
- Eine freigegebene Revision ist unveränderlich. Bei Firmendokumenten gibt nie dieselbe Person frei, die zuletzt bearbeitet oder eingereicht hat; ist niemand sonst berechtigt, ist die Selbstfreigabe möglich und wird vermerkt.
- Das Muster der Dokumentnummer lässt sich unter Formulare › Einstellungen ändern.

### Geändert
- Die Rechte der Protokollierung heißen jetzt „Formulare“ (lesen und verwenden, erstellen, drucken, freigeben, Formular-Administrator). Vorhandene Rechte von Rollen und Personen wurden übernommen; die alten Rechte sind aus der Rechteverwaltung verschwunden.

### Sicherheit
- Firmendokumente ändern, prüfen und freigeben nur Personen mit dem Recht in allen Abteilungen; Abteilungsdokumente nur in ihrer Abteilung.

## [0.82.236] – 2026-12-17

### Neu
- Messwerte und Wartungspläne: Ein Messwert wird bei genau einem Plan der Anlage abgefragt. Ein neuer Messwert wird sofort vom vorhandenen aktiven Plan mitgenommen, auch in schon offenen Aufträgen. Bei mehreren Plänen wählt man im Plan unter „Stamm-Checkpunkte aufnehmen“, welche Messwerte er abfragt.
- Ohne aktiven Wartungsplan steht am Messwert „Zurückgestellt – wartet auf einen Wartungsplan“. Ruht der zuständige Plan, steht dort „Pausiert – Plan ruht“; die Abfrage läuft beim Aktivieren weiter. Wird ein Plan endgültig gelöscht, gehen seine Messwerte an den ältesten verbleibenden Plan zurück.

## [0.82.235] – 2026-12-17

### Neu
- Plausibilitätsprüfung für Messwerte: Je Messwert lässt sich einschalten, dass Zahlenwerte gegen den Vorwert (Prozent oder absolut) und gegen Min/Max geprüft werden. Ein unplausibler Wert wird erst nach einer Rückfrage mit Grund gespeichert und rot gezeigt – in Checkliste, Reiter „Messwerte“, Diagramm und Auftragsverlauf. Werte aus Dateien, Quellen, Tankbuchungen, dem KI-Zugang und der PDH-App werden nur rot gekennzeichnet. Auch das Feldsatz-Formular und die Schnittstelle (Antwort „ask: implausible“, Bestätigung mit „confirm_plausible“ und „note“) fragen nach. Das Ticket nennt den Vorwert.

## [0.82.234] – 2026-12-17

### Neu
- Terminal zum Linux-Host: Unter Dienste › Terminal öffnest du im Browser eine echte Shell auf dem Server, an dem du angemeldet bist – als Dienstbenutzer des PDH, `sudo` wirkt wie am Server eingerichtet. Eine Sitzung je Person, höchstens vier je Server, Schluss nach 15 Minuten ohne Eingabe oder nach 8 Stunden; mit der Shell endet alles, was darin läuft.
- In der Karte „Zusatzdienste und Updates“ bringt „Im Terminal öffnen“ den Befehl eines Schritts ins Terminal; erst „Befehl einsetzen“ setzt ihn ein, ohne ihn auszuführen – du prüfst ihn und drückst selbst die Eingabetaste.
- Unter „Letzte Sitzungen“ steht, wer wann eine Shell hatte, wie lange, von welcher Adresse und warum sie endete; Eingaben und Befehlsverlauf speichert das PDH nie.

### Sicherheit
- Neues Recht „Terminal zum Linux-Host öffnen“: entspricht root auf dem Server (auch ohne `sudo`), gilt nur überall, nach dem Update nur bei der Rolle Administrator und ausdrücklich nicht im Bereichsadministrator „Dienste“ enthalten.
- Das Terminal verlangt eine eigene, volle Anmeldung und bei jedem Öffnen das Kennwort, bei „Nur SSO“ eine neue Anmeldung beim SSO-Anbieter; es öffnet nur im Firmennetz, im Tailnet oder über https, nur aus der eigenen PDH-Seite und nie am Spiegelserver, während einer Wartung, am Terminal-Systembenutzer oder im Leitstand.
- Abmelden, ein entzogenes Recht, eine gesperrte Person, eine Wartung oder der Wechsel zum Spiegelserver beenden eine offene Shell spätestens nach etwa einer halben Minute; jedes Öffnen steht mit Namen auch im Protokoll des Update-Agenten am Server.
- Die Einmal-Kennung zum Verbinden steht nie lesbar im Anfrage-Protokoll.
- Öffentliche Seiten von n8n (Webhooks, Formulare) laufen abgeschottet und können weder Cookies noch die Anmeldung des PDH nutzen.

## [0.82.233] – 2026-12-17

### Neu
- Arbeitszeiten der Anlage: Die Zeiten eines Wochentags lassen sich mit „Auf andere Tage kopieren“ auf beliebige andere Tage (Mo–So) übertragen, wahlweise ersetzend (mit Nachfrage) oder hinzufügend; Pausen werden mitkopiert.

## [0.82.232] – 2026-12-17

### Neu
- Beim Hinzufügen eines Messwerts an der Anlage lässt sich jetzt gleich festlegen, wie oft gemessen wird (bei jeder Wartung, im Zeitabstand oder nur bei Ereignis) und ob die Eingabe Pflicht ist. Das gilt für „Neuer Messwert“ und für „Aufnehmen“ eines vorhandenen Feldes.

## [0.82.231] – 2026-12-17

### Neu
- Messwerte direkt am Gerät festlegen: Im Reiter „Messwerte“ der Anlage gibt es unter „Messwert hinzufügen“ die Auswahl eines Feldes aus dem Anlagenstamm („Aufnehmen“) und „Neuer Messwert“ (Name, Zahl oder Ja/Nein, Einheit, Min und Max). Der Messwert gilt nur an dieser Anlage und erscheint bei jeder Wartung automatisch als Checklistenpunkt. Der Reiter ist für alle sichtbar, die die Anlage bearbeiten dürfen.

## [0.82.230] – 2026-12-17

### Behoben
- Ein Stillstand, der aus einer Störmeldung des Fremdsystems entstanden ist, endet jetzt mit der Störung: Wird die Störung erledigt, endet auch der laufende Stillstand dazu. Bisher blieb er auf „läuft“ stehen, wenn das Fremdsystem kein Stillstandsende lieferte. Schon hängende Stillstände erledigter Störungen werden beim Update beendet.

## [0.82.229] – 2026-12-17

### Behoben
- Laufende Stillstände (zum Beispiel aus dem Abgleich) lassen sich jetzt im Menüband mit „Stillstand beenden“ von Hand beenden, bisher ging das nur am Anlagenterminal.

## [0.82.228] – 2026-12-17

### Neu

- Rüstzeiten, Stillstände, KVP-Vorschläge und Projekte haben in der neuen Oberfläche denselben Lesebereich wie die Vorgänge: Zeile antippen zeigt Infos, Meldungen und Verlauf in drei Spalten.
- Im Lesebereich dieser Listen trägt „Neue Meldung“ einen Kommentar ein – bei Rüstzeit, Stillstand und Projekt als Kommentar an der Anlage mit Bezug auf den Datensatz, beim KVP-Vorschlag in seine Kommentare.
- KVP: „Meine Vorschläge“ steht im Menüband unter „Ansichten“.

### Behoben

- Rüstzeiten-Liste in der neuen Oberfläche: Das Aufklappen einer Zeile meldete „Die Meldungen konnten nicht geladen werden.“

### Sicherheit

- Kurzansicht eines KVP-Vorschlags oder Projekts, das man nicht sehen darf, antwortet wie ein unbekannter Datensatz (404) statt „Keine Berechtigung“.
- Ein Kommentar im Lesebereich von Rüstzeit, Stillstand und Projekt braucht wie auf der Anlagenseite „Infrastruktur ansehen“ in der Abteilung der Anlage; hängt der Datensatz inzwischen an einer anderen Anlage, wird nichts gespeichert und die Seite bittet um Neuladen.

## [0.82.227] – 2026-12-17

### Neu
- Neue Seite „Stammdaten zusammenführen“ (Verwaltung): doppelt angelegte Hersteller, Lieferanten oder Kostenstellen werden vorgeschlagen und nach Vorschau und Bestätigung zu einem Eintrag zusammengeführt; alle Anlagen, Ersatzteile, Bestellungen, Vorgänge und Buchungen zeigen danach auf den behaltenen Eintrag, ein Protokoll hält fest, wer wann was zusammengeführt hat.
- Im Menüband steht auf den Seiten mit solchen Auswahlfeldern die Gruppe „Stammdaten“ mit „Hersteller/Lieferant hinzufügen“ und „Kostenstelle hinzufügen“; ohne das passende Recht sind die Tasten grau und nennen den Grund.

### Geändert
- Hersteller, Lieferanten und Kostenstellen gibt es nur noch einmal: Der Hersteller an Anlagen, Ersatzteilen und IT-Geräten ist ein Eintrag aus „Hersteller & Lieferanten“; frühere Freitexte wurden beim Update einem vorhandenen Eintrag zugeordnet oder als neuer Hersteller angelegt, abweichende alte Texte bleiben gesichert. Platzhalter wie „-“, „?“, „k. A.“ oder „unbekannt“ wurden nie zu Herstellern.
- Kommt ein Herstellername über Import, Abgleich oder Schnittstelle herein, verknüpft PDH ihn mit dem passenden vorhandenen Eintrag; einen neuen Hersteller legt PDH dabei nie selbst an – der Name bleibt dann als Text stehen, bis jemand mit dem Recht „Hersteller & Lieferanten bearbeiten“ ihn auswählt oder über „+“ anlegt.
- Benennst du einen Hersteller um, ändert sich der Name an allen Anlagen, Ersatzteilen und IT-Geräten mit.
- Das „+“ neben den Auswahlfeldern öffnet überall dasselbe Fenster und nimmt einen vorhandenen Eintrag mit gleichem Namen, statt eine Dublette anzulegen. Bei Kostenstellen zählt allein die Nummer: Gibt es den Namen schon unter einer anderen Nummer, wird die neue trotzdem angelegt und ein Hinweis nennt die vorhandene.
- Wer noch eine zusammengeführte Dublette auswählt (z. B. in einem offenen Formular oder über die Schnittstelle), bekommt automatisch den behaltenen Eintrag.
- Lieferanten-Auswahl in Rahmenverträgen, Bestellungen, Lieferschein-Scans und Kanban sowie die Hersteller-Auswahl am Messmittel nutzen dieselbe Auswahl mit „+“.
- Alte Freitexte „Kostenstelle“ an Anlagen und externe Firmen an Vorgängen wurden beim Update mit dem passenden Eintrag verknüpft, wenn er eindeutig war.

### Behoben
- Eine geleerte Hersteller-Auswahl an einer Anlage blieb nicht leer, weil das Formular den alten Freitext mitschickte.
- Lädt die Liste der Hersteller, Lieferanten oder Kostenstellen nicht (z. B. Netzstörung) oder ist der gewählte Eintrag ausgeschaltet, bleibt die bisherige Wahl beim Speichern erhalten, statt still geleert zu werden.

### Sicherheit
- Zusammenführen dürfen nur Personen mit „Hersteller & Lieferanten: Bereichsadministrator“ bzw. „Kostenstellen verwalten“ (ersatzweise „Rollen verwalten“), jeweils für alle Abteilungen. Ein zusammengeführter Eintrag lässt sich auf keinem Weg wieder einschalten; ein ausgeblendeter oder gesperrter Eintrag lässt sich nicht als behaltener wählen.

## [0.82.226] – 2026-12-17

### Geändert
- Neuer Rahmen, IT-Assets: Links steht der Baum Kategorie → Gerät mit Schild für offline, Wartung und inaktiv, oben die Auswahl „Alle“ oder „Nur offline“; der Baum bleibt auch auf der Seite eines Geräts stehen.
- Neuer Rahmen, IT-Assets: „Neues Asset“ steht im Menüband unter „Bearbeiten“, „QR-Etiketten“, „Kategorien“ und „Netz-Abgleich“ (mit der Zahl offener Vorschläge) in der Gruppe „IT“; ohne Recht ist „Neues Asset“ grau und nennt den Grund.
- Neuer Rahmen, Managementsysteme: Links steht der Baum System → Dokumentart → Dokument mit den Ansichten „Gültig“, „Von mir zu lesen“, „In Prüfung“, „Entwürfe“, „Überprüfung fällig“ und „Zurückgezogen“; „Neues Dokument“, „Systeme“ und „Zurückgezogen“ stehen im Menüband.
- Neuer Rahmen, Import und Export: Links steht der Baum Verbindungsart → Verbindung, auch auf der Seite einer Verbindung; „Neue Verbindung“, „Zuordnungen“, „Vorlagen“ bzw. „ESPPDH“ stehen im Menüband.
- Neuer Rahmen, Abgleich: Links stehen die Profile nach Ziel geordnet mit ihrem Zustand; „Neues Profil“ und „Importe verwalten“ stehen im Menüband.
- Neuer Rahmen, Planer: Die Reiter stehen im Menüband in der Gruppe „Reiter“, nicht mehr über der Seite; fehlt ein Recht, ist der Reiter grau mit Grund.
- Neuer Rahmen: Planer, Kalender, Statistik, Schulungen, Vorlagen & Signaturen, Datennetz, VPN, ESPPDH, IT-Assets, Managementsysteme, Import, Export und Abgleich zeigen ihre Überschrift nur noch in der Kopfzeile; „Kacheln verwalten“ (Statistik) und „Einrichtung“ (VPN) stehen im Menüband. Der klassische Rahmen bleibt unverändert.
- Neuer Rahmen: „Neu“ im Menüband öffnet auf ESPPDH, Datennetz, VPN, Vorlagen & Signaturen, Schulungen und im Planer (Urlaub, Schichtmodelle) das passende Formular – auch nach einem Wechsel des Reiters, Beschriftung und Ziel gehen mit; ohne Recht ist die Taste grau und nennt das fehlende Recht. Der Kalender hat keine Taste „Neu“ mehr, weil er nichts anlegt.
- Neuer Rahmen, IT-Assets: Ohne das Recht, IT-Assets zu bearbeiten, gibt es das Formular „Neues Asset“ nicht mehr, auch nicht über einen Link; die Gerätseite zeigt am „Netz-Abgleich“ ebenfalls die Zahl offener Vorschläge.

## [0.82.225] – 2026-12-17

### Neu
- Leitstand im Raster (neue Oberfläche): Unter Start → Leitstand → „Bearbeiten“ ordnest du die Bausteine des Leitstands im Mittelfeld auf demselben Raster wie die Startseite an – verschieben, Breite und Höhe ziehen, bis zu 40 Bausteine. Speichern, Zurücksetzen und „Als Standard für alle“ stehen im Menüband.
- Übersicht je Bereich (neue Oberfläche): Jeder Bereich der Leiste außer Start und Verwaltung hat im Menüband den Reiter „Übersicht“ – ein Raster aus Widgets, vorbelegt passend zum Bereich, für jede Person anpassbar; mit dem Recht für die Gestaltung lässt sich die Zusammenstellung als Vorgabe der Firma setzen.
- Neue Kennzahlen-Widgets: „Messmittel fällig“, „Prüfaufträge offen“, „Prüfpflichten fällig“ und „Bestellungen offen“, jeweils mit „davon überfällig“ und nur mit dem, was du sehen darfst.

### Behoben
- Leitstand: „Ziehen zum Anordnen“ unter Verwaltung → Leitstände ändert die Reihenfolge wieder; Hinweistexte, Webseiten und Leitstand-Listen gehen beim Speichern im Raster nicht mehr verloren, wenn ihre Kachel noch nicht geladen war; ausgeblendeter Zeitstrahl lässt keine Lücke mehr.
- Ein Vorgang mit Ende vor dem Beginn ließ den Zeitstrahl auf Startseite und Leitstand einen Fehler in die Konsole schreiben (Balken mit negativer Breite).
- Die Ecke „Anmelden“ am Leitstand deckt die Legende des Zeitstrahls nicht mehr ab.
- Neue Oberfläche: Die Statusleiste zeigt am Handy wieder ihren Text, „Verwaltung“ steht in der Bereichsleiste ungekürzt, und die eingeklappte rechte Leiste wirft bis 1024 px Breite keinen Schatten mehr in den Rand.

### Sicherheit
- „Als Standard für alle“ beim Leitstand verlangt jetzt das Recht „Leitstand verwalten“ überall; den Aufbau eines Leitstands ordnen darf nur, wer das Recht in dessen Abteilung hat.
- Leitstände ändern, zuordnen und löschen darf nur noch, wer „Leitstand verwalten“ in der Abteilung des Leitstands hat; ein Leitstand ohne Abteilung gilt für alle und braucht das Recht überall. Die Kurzsitzung per Karte am Leitstand verwaltet keine Leitstände und setzt keinen Standard. In der Liste der Leitstände steht „Bearbeiten“ nur bei denen, die du ändern darfst.

## [0.82.221] – 2026-12-17

### Neu
- Neue Oberfläche: Auf jeder Seite mit Baum ordnest du Baum, Inhalt und die Bausteine „Kennzahlen“ und „Schnellstart“ unter „Ansicht › Anpassen › Seite anordnen“ frei auf einem Raster mit zwölf Spalten an – ziehen, Größe an der Ecke ändern, ausblenden, auch mit Berührung und mit den Pfeiltasten.
- Jeder Schritt lässt sich bis zum Speichern rückgängig machen; „Zurücksetzen“ holt die Vorgabe zurück, vor dem Verwerfen und beim Verlassen fragt PDH nach.
- Die Anordnung gilt je Seite und Person an jedem Gerät; wer das Recht „Oberfläche: Vorgaben für Firma und Rollen“ überall hat, setzt sie als Firmenvorgabe für alle oder entfernt diese wieder.
- Der Inhalt bleibt immer sichtbar, Bausteine zeigen nur, wofür du das Recht hast; das Raster gilt ab 1024 Pixel Breite, am Handy stehen eingeblendete Bausteine in fester Reihenfolge über der Liste.

## [0.82.220] – 2026-12-17

### Neu
- Fuhrpark: Der Feldsatz „Fahrzeug“ bekommt die Messgrößen Kilometerstand, Betriebsstunden und Tankmenge. An Fahrzeugen mit Tankmenge gibt es im Reiter „Messwerte“ den Knopf „Tanken“: Liter, Kilometerstand und Betriebsstunden werden gemeinsam und mit den Regeln der Handeingabe gespeichert.
- Der Verbrauch seit der letzten Tankung (Liter je 100 km, bei Betriebsstunden Liter je Stunde) steht bei der Tankmenge und im Verlauf – nur als Anzeige, unter der Annahme, dass jedes Mal vollgetankt wurde.

- Neue Zyklusart „nur bei Ereignis“ für Messgrößen: Der Wert wird bei einem Anlass eingetragen (Tanken, Datei, von Hand) und in Wartungen nie abgefragt. Kilometerstand, Betriebsstunden und Tankmenge im Feldsatz „Fahrzeug“ haben sie; Kilometerstand und Betriebsstunden lassen sich je Anlage auf „bei jeder Wartung“ umstellen. Die Felder können auch an einen firmeneigenen Feldsatz „Fahrzeug“ gehängt werden.

### Geändert
- Beim Tanken wird die Bestätigung eines auffälligen Zählerstands je Zähler einzeln gefragt, der Grund eines Zählertauschs nur an diesem Zähler vermerkt, der Zeitpunkt auf die Minute gesetzt und bei der Tankmenge kein allgemeines Eintragsformular mehr angeboten.
- Der Verbrauch wird nur für Tankmenge als „Verbrauch“ und Kilometerstand/Betriebsstunden als „Zählerstand“ gerechnet, zeigt nach einem Zählertausch und bei Strecken unter 1 km bzw. 0,1 h nichts und liest die Zählerstände zu den Tankzeitpunkten gezielt.

## [0.82.219] – 2026-12-17

### Neu
- Messwerte aus einer Datei: Im Reiter „Messwerte“ der Anlage (und für viele Anlagen unter „/readings/import“) lässt sich eine CSV- oder Excel-Datei mit Anlage, Messgröße, Datum/Zeit, Wert und Vermerk hochladen. Die Vorschau zeigt je Zeile „neu“, „schon vorhanden“ oder „fehlerhaft“ mit Grund; „Übernehmen“ speichert die neuen Zeilen, die ältesten zuerst, mit den Regeln der Handeingabe. Eine Vorlage zum Herunterladen und eine Fehlerliste als CSV gehören dazu.

### Sicherheit
- Messwerte aus einer Datei prüfen Recht und Abteilung je Zeile an der jeweiligen Anlage; eine nicht eindeutig gefundene Anlage wird nie geraten. Am Spiegel und in der Wartungssperre wird nichts gespeichert.

## [0.82.218] – 2026-12-16

### Neu
- Anmeldung per SSO (OpenID Connect): Auf der Anmeldeseite erscheint der Knopf „Mit Microsoft anmelden“ und für weitere Anbieter (zum Beispiel Keycloak) je ein eigener Knopf. Das PDH legt dabei keine Konten an – wer sich anmeldet, braucht ein bestehendes PDH-Konto mit Verbindung.
- Neue Seite „Anmeldung per SSO“ in der Verwaltung: Anbieter einrichten, prüfen, die Anmeldung testen, zusätzliche Adressen eintragen und „Nur SSO“ einschalten.
- „Nur SSO“: Die Anmeldung mit Passwort entfällt auch an der Schnittstelle, für die Wartung, für „Override“ und für „PDH öffnen“ am Terminal (nach einer Kennwort-Anmeldung dort). Ausgenommene Personen bleiben als Notzugang; Karte, PIN, Terminal-Anmeldung und Bildschirmsperre ändern sich nicht. Beim Anlegen eines Benutzers ist das Kennwort dann freiwillig.
- Fällt der Anbieter länger als 5 Minuten aus, öffnet das PDH bei „Nur SSO“ die Passwort-Anmeldung wieder (abschaltbar) und schließt sie von selbst, sobald der Anbieter antwortet; die Verantwortlichen werden benachrichtigt.
- In „Mein Konto“ und im Benutzerstamm lässt sich die Verbindung zum Firmenkonto verbinden und lösen.
- Im Benutzerstamm merkt die Verwaltung die erwartete Kennung beim Anbieter vor (bei Microsoft Objekt-ID oder Benutzerprinzipalname, sonst Kennung oder bestätigte E-Mail); die erste Anmeldung damit verbindet das Konto.

### Sicherheit
- Neues Recht „Anmeldung per SSO einrichten“ (nur überall, nur für Rollen mit Server-Einstellungen vorbelegt).
- Anmeldung mit PKCE, State und Nonce; Rückkehr nur zu freigegebenen Adressen; eine gleiche E-Mail-Adresse verbindet nie von selbst ein Konto – die erste Verbindung entsteht nur selbst unter „Mein Konto“ oder über eine vom Administrator vorgemerkte Kennung, die genau einmal gilt; die Verbindung zählt nach Tenant und Objektkennung (Microsoft) bzw. Aussteller und Kennung.
- Start aus Nextcloud: Links gelten nur noch einmal und höchstens 60 Sekunden, Systembenutzer sind ausgeschlossen, die Nextcloud-Kennung muss zu genau einem Konto gehören, Fehlversuche werden gezählt und die Weiterleitung prüft die Zieladresse.
- Anbieter, Schlüssel und Rückkehr laufen nur über https (http nur für localhost im Labor); die Adressen der Anbieter-Beschreibung müssen auf dem Host des Ausstellers liegen.
- „Nur SSO“ öffnet nie still: Ist die Anbieter-Einstellung nicht lesbar oder nicht entschlüsselbar, bleibt das Kennwort gesperrt (nur Ausnahmen kommen herein). Als Ausfall zählen nur echte Verbindungsfehler und Zeitüberschreitungen (auch beim Namensdienst) oder Serverfehler, die Beschreibung und Schlüssel des Anbieters zugleich melden – mindestens dreimal in Folge und über 5 Minuten. Ist kein Anbieter mehr nutzbar, schließt sich ein offener Ausfall wieder. Weiterleitungen zu einem anderen Server folgt das PDH bei Anbieter-Abrufen nicht.
- Solange „Nur SSO“ an ist, ändert die Systembenutzer-Eigenschaft nur, wer „Anmeldung per SSO einrichten“ hat. Jede Änderung, nach der kein Notzugang mehr bliebe – niemand mit diesem Recht, der ausgenommen ist und ein Kennwort hat (Deaktivieren, auch über die Schnittstelle, Rolle oder Rechte ändern, Rolle löschen, Ausnahme entfernen, Verbindung lösen, Anbieter abschalten, löschen oder umstellen) –, wird abgelehnt; eine Verbindung zu einem Anbieter allein zählt dafür nicht. Prüfung und Änderung laufen unter einer gemeinsamen Sperre beider Server.
- Verbinden und Lösen unter „Mein Konto“, Vormerken einer Kennung und das erste Kennwort gehen nur nach erneuter Eingabe des Kennworts oder höchstens 10 Minuten nach einer Anmeldung mit Kennwort oder per SSO – nie aus einer Anmeldung per Karte, mit „Angemeldet bleiben“, am Terminal, am Leitstand oder über „Override“. Die Person bekommt bei jeder neuen oder gelösten Verbindung einen Hinweis.
- Vorgemerkte Kennungen gelten 30 Tage. Bei der Anmeldung prüft das PDH, ob die Person, die vorgemerkt hat, das Recht noch hat und über dem Konto steht. Ändern sich Rolle oder Einzelrechte des Kontos, fallen seine Vormerkungen weg; bei einer Beförderung werden Verbindungen gelöst, die über eine Vormerkung entstanden sind.
- Ausnahmen setzen und fremde Verbindungen lösen geht nur bei Konten mit niedrigerem Rang.
- Ein neues Client-Secret lässt sich eintragen, ohne den Anbieter abzuschalten; ändert sich der Aussteller, muss das Secret neu eingegeben werden.
- „PDH öffnen“ am Terminal lehnt ab, wenn die Anmeldeart der Terminal-Sitzung nicht lesbar ist.
- „Verbinden“ und „Testen“ laufen nur in der Sitzung, die sie gestartet hat; beim Wechsel von Aussteller oder Mandant kann ein gerade laufender Rückruf keine Verbindung mehr anlegen; ein Pflichtwechsel-Token und ein vorher verschickter Link zum Zurücksetzen gelten bei „Nur SSO“ nicht mehr.
- „Angemeldet bleiben“ meldet bei „Nur SSO“ nur noch ausgenommene Personen von selbst wieder an; ein vorher gemerktes Gerät öffnet für alle anderen keine Sitzung mehr.
- Zeitarbeitskräfte melden sich per SSO nur an, solange ihr Einsatz läuft und ihre Anmeldeart nicht „nur Karte“ ist.

## [0.82.217] – 2026-12-16

### Neu

- Bildschirmschoner für Windows: Ein Windows-PC zeigt die freigegebenen Folien seines Profils als echten Bildschirmschoner, auch ohne offenes PDH. Eingerichtet wird er unter Verwaltung › Bildschirmschoner für Windows.
- Ein PC wird mit einem Verteilcode gekoppelt (für mehrere PCs, höchstens 24 Stunden gültig, nur aus dem Firmennetz erzeugt); danach meldet er sich selbst an.
- Die Seite erzeugt den fertigen PowerShell-Befehl zum Installieren und Aktualisieren. Er lädt die Programmdatei mit einem Einmal-Code (15 Minuten) vom PDH und installiert sie nur, wenn die Prüfsumme stimmt.
- Gekoppelte PCs stehen mit Profil, Programmversion und letztem Kontakt in einer Liste und lassen sich umhängen, sperren oder entfernen. PCs ohne Kontakt seit 180 Tagen sperrt das PDH selbst.
- Das PDH erstellt auf Wunsch ein eigenes Code-Signatur-Zertifikat (Core-Einstellungen › Zertifikate) und signiert die Programmdatei damit. Vertraut ein PC dem Zertifikat, startet der Bildschirmschoner ohne Warnung und aktualisiert sich selbst.

### Sicherheit

- Neues Recht „Bildschirmschoner für Windows einrichten und PCs verwalten“ mit Abteilungsebene; signieren nur mit dem Recht für alle Abteilungen, das Zertifikat nur mit dem Recht für Zertifikate.
- Der private Schlüssel des Code-Signatur-Zertifikats bleibt verschlüsselt im PDH und lässt sich weder ansehen noch herunterladen. Einen offenen Download der Programmdatei gibt es nicht.
- Ein von Hand gesperrter PC koppelt sich nie von selbst neu, auch nicht unter demselben Rechnernamen; erst „Entfernen“ gibt ihn frei.
- Das PDH signiert nur die Programmdatei, die das Update selbst aus dem eingespielten Stand gebaut und mit Prüfsumme und Commit an einer nur für den Administrator des Servers beschreibbaren Stelle festgehalten hat; in den Programmordner schreibt das Update dabei nur mit den Rechten des Dienstbenutzers. Jedes Signieren steht im Server-Protokoll und wird den Berechtigten und den Administratoren gemeldet.
- Das Zertifikat kommt auf den PCs nur unter „Vertrauenswürdige Stammzertifizierungsstellen“, nicht mehr unter „Vertrauenswürdige Herausgeber“; empfohlen ist der Befehl für den angemeldeten Benutzer, „für alle Benutzer“ und die Gruppenrichtlinie sind bewusst zu wählende Varianten.
- Befehle zum Installieren und Vertrauen gibt es nur bei verschlüsseltem Aufruf (https). Der Vertrauensbefehl prüft vorher Fingerabdruck, „nur Codesignatur“ und „keine Zertifizierungsstelle“, der Installationsbefehl zusätzlich die Signatur und den erwarteten Unterzeichner.
- Der Schlüssel der Code-Signatur ist für die Statistik (Grafana) nicht lesbar; Reste abgebrochener Signierläufe löscht das PDH beim Start.
- Eine Wiederherstellung als Testkopie entfernt Code-Signatur, signierte Programmdatei, Verteil- und Download-Codes und sperrt alle gekoppelten PCs.

## [0.82.216] – 2026-12-16

### Neu
- Projekte haben den Reiter „Zeitplan“: Aufgaben als Balken, Meilensteine als Raute am prognostizierten Termin mit Marke des geplanten Termins und Linie für heute.
- Die Raute im Zeitplan lässt sich ziehen oder mit den Pfeiltasten verschieben; das ändert die Prognose (nur wer das Projekt bearbeiten darf, und die verantwortliche Person).
- Meilensteine lassen sich mit Aufgaben des Projekts verknüpfen; auf Wunsch gilt ein Meilenstein von selbst als erreicht, sobald alle verknüpften Aufgaben erledigt sind, und ist wieder offen, wenn eine davon wieder geöffnet wird.

### Geändert
- Verworfene Aufgaben zählen bei den Aufgaben eines Meilensteins nicht mehr mit.

## [0.82.215] – 2026-12-16

### Behoben

- SSH-Zugang über Cloudflare: Ein Server mit eingerichtetem Ausfallschutz in der Betriebsart „einzel“ gilt jetzt als Einzelserver; die Karte lässt sich nutzen.

### Sicherheit

- SSH-Zugang über Cloudflare: Der Tunnel (cloudflared) auf dem Server prüft die Access-Anmeldung jetzt zusätzlich selbst, bevor er zum SSH-Dienst weiterleitet.
- Dafür braucht der API-Token das Recht „Zugriff: Organisationen, Identitätsanbieter und Gruppen – Lesen“; fehlt es, lässt sich der Zugang wie bisher freischalten und die Karte weist darauf hin.
- Ein beim Update schon offener Zugang bleibt unverändert; die zusätzliche Prüfung kommt nach dem Ausschalten und erneuten Freischalten.

## [0.82.214] – 2026-12-16

### Neu

- Die Erstinstallation richtet auf Wunsch auch die eigene Nextcloud-App „PDH“ ein: bei „Nextcloud-Apps“ die Kennung `pdh` eintragen.

## [0.82.213] – 2026-12-16

### Neu

- Erstinstallation mit Dialogen (`scripts/pdh-erstinstallation.sh`): prüft die Voraussetzungen, fragt Rolle und Einstellungen ab und richtet einen einzelnen Server, den ersten oder zweiten Server eines Verbunds oder den Zeugen ein.
- Umzug mit Stichtag (`scripts/pdh-zeiten-stichtag.sh`): entfernt nach dem Zurückspielen die Zeitbuchungen vor einem Datum und meldet offene Störungen, Tickets, Aufgaben, Rüstzeiten und Stillstände von davor als erledigt; Vorgänge samt Meldungen und Ursachen bleiben, Wartungsaufträge bleiben offen.

### Behoben

- Große Datensicherungen brechen beim Herunter- und Hochladen nicht mehr nach 15 bzw. 120 Sekunden ab.

## [0.82.212] – 2026-12-16

### Neu

- Messwerte kommen auf Wunsch von selbst an die Anlage: Im Reiter „Messwerte“ wählst du je Messgröße eine Import-Zuordnung als Quelle, mit Faktor, Versatz und Übernahme stündlich, täglich (Vorgabe), wöchentlich oder monatlich.
- Passt ein Wert aus der Quelle nicht (kleinerer Zählerstand, zu hoher Anstieg, keine Zahl), entsteht ein Prüffall, den du an der Messgröße entscheidest; die verantwortliche Person wird benachrichtigt.
- Je Messgröße und Anlage gibt es den Haken „Zähler darf rückwärts laufen“: Kleinere Stände werden dann ohne Rückfrage angenommen.

### Geändert

- Werte, die eine Quelle liefert, fragt der Wartungsauftrag nicht mehr ab, solange sie Daten liefert.
- Eine Zuordnung, die als Quelle einer Messgröße dient, lässt sich erst löschen, wenn die Quelle entfernt ist.

## [0.82.211] – 2026-12-16

### Geändert

- Im Schichtplan und im PDF stehen die Nummern der Bereitschaft jetzt unter dem Namen statt beim Datum: Mobil und Festnetz mit Durchwahl.
- Die Zeilen der Bereitschaftsdienste sind doppelt so hoch, lange Namen werden dort umgebrochen.
- Bei externen Einträgen im Schichtplan lässt sich zusätzlich zur Mobilnummer eine Festnetznummer eintragen.

## [0.82.210] – 2026-12-16

### Geändert

- Die Kostenstelle einer Zeitbuchung sucht PDH jetzt auch beim Vorgang und bei dessen Anlage, bei Anlagen auch bei der übergeordneten; Filter, Monatsauswertung, Kostenstellen-Dashboard und Grafana rechnen gleich, auch für ältere Buchungen.

## [0.82.209] – 2026-12-16

### Neu

- Im Schichtplan wählst du oben eine oder mehrere Abteilungen; PDH merkt sich die Wahl und kreuzt sie auch beim PDF an.
- Unter den Schichten zeigt der Schichtplan die Zeile „Abwesend“ mit „Urlaub“ oder „abwesend“, auch für Personen ohne Einteilung; Eingeteilte, die fehlen, sind am Namen gekennzeichnet.
- In jedes Feld des Schichtplans lassen sich Externe ohne Benutzerkonto eintragen (Name oder Firma, Telefon); sie zählen zur Mindestbesetzung.
- Neben dem Datum stehen im Schichtplan und im PDF die Telefonnummern der Bereitschaft des Tages.
- Im PDF-Fenster wählst du die Verantwortlichen, die über der Tabelle stehen – Personen oder freier Text.

### Geändert

- Das Schichtplan-PDF sieht aus wie der Plan am Bildschirm, mit den Abteilungen in der Überschrift und einer Seite je Woche; Urlaub ist grün und schraffiert und damit auch im Schwarzweißdruck erkennbar.
- Alle Gründe einer Abwesenheit außer Urlaub heißen im Schichtplan und im PDF für alle „abwesend“.

### Behoben

- Beim Besetzen eines Feldes werden ausgeblendete Personen (andere Abteilung oder Gruppe) nicht mehr aus der Schicht oder dem Dienst entfernt.
- Wer Urlaub und keine Einteilung hat, fehlt nicht mehr im PDF, wenn ein Schichtmodell oder Plan gewählt ist.

### Sicherheit

- Der Schichtplan und das Startseiten-Widget „Schichtplan“ zeigen nur noch Personen (samt Telefonnummern) aus Abteilungen, für die du den Planer ansehen darfst.
- Externe Einträge darf nur anlegen und ändern, wer in ihrer Abteilung Schichten planen darf.

## [0.82.208] – 2026-12-16

### Neu
- **Zeiterfassung:** **Monatsauswertung (CSV)** neben dem bisherigen Export – Stunden je Mitarbeiter und Kostenstelle je Monat, mit Summe je Mitarbeiter und Gesamtsumme, mit denselben Filtern und derselben Sicht wie die Liste.

## [0.82.207] – 2026-12-16

### Neu

- Der Fertigstellen-Assistent hat im letzten Schritt die Taste „Warten“: Zeit, Mitwirkende und Kommentar werden gespeichert, Material und Messwerte bleiben erhalten, und der Vorgang steht mit Wiedervorlage und Wartegrund auf „Wartet“ – bei Störung, Ticket, Aufgabe und Wartungsauftrag, auch am Leitstand und Anlagenterminal.

## [0.82.206] – 2026-12-16

### Behoben

- Projekte: Die Menüband-Taste „Neuer Meilenstein“ lässt sich wieder benutzen, sobald der Bereich Meilensteine geladen ist.
- Anlagenterminal: Der Assistent bietet „Fertig melden“ nur noch bei laufenden Vorgängen an – bei wartenden und offenen endete die Taste in der Meldung „Der Vorgang läuft nicht (mehr).“.

## [0.82.205] – 2026-12-16

### Neu
- **Anlagenwerte:** Felder eines Anlagen-Feldsatzes lassen sich als Messgröße einrichten (Messwert, Zählerstand, Verbrauch, Zustand, Text) – mit Grenzen, Zyklus (bei jeder Wartung, Zeitintervall oder nach Zähler), Pflicht und Ticket.
- Die Anlage hat den Reiter **Messwerte** mit letztem Wert, Verlauf, Diagramm, Eingabe von Hand (auch Tankungen und Betriebsstunden), Ungültig setzen und CSV-Export.
- Fällige Werte erscheinen von selbst in jedem Wartungsauftrag der Anlage; im Fertigstellen-Assistenten stehen Vorwert, Datum, Person und der Unterschied. Ein Checklistenpunkt kann auch gezielt auf eine Messgröße zeigen.
- Wartungspläne können **nach Zähler** fällig werden (z. B. alle 500 Betriebsstunden, alle 10 000 m oder ab einem Abnutzungswert).
- Liegt ein Wert außerhalb der Grenzen, kann PDH je Messpunkt selbst ein Ticket für die Instandhaltung anlegen – höchstens ein offenes je Anlage und Messgröße. Zuständig ist die an der Messgröße gewählte Gruppe, sonst die Instandhaltung.
- Je Messgröße wählbar (von Haus aus aus): Eine fällige Messung löst allein einen Wartungsauftrag aus, wenn kein offener oder anstehender Auftrag sie abfragt – höchstens einer offen je Anlage.

### Geändert
- Ein Zählerstand kann nicht kleiner werden; nach einem Zählertausch wird er ausdrücklich und mit Grund zurückgesetzt. Die Art eines Feldes mit Messwerten lässt sich nicht mehr ändern.
- Eingaben wie „1.234“ sind mehrdeutig und werden nicht angenommen; schreib „1234“ oder „1,234“.

### Sicherheit
- Neues Recht **Anlagenwerte eintragen und Zähler zurücksetzen**; wer Anlagen oder Wartungen bearbeiten bzw. abschließen darf, hat es von Anfang an. Ohne dieses Recht (oder „Infrastruktur bearbeiten“) lässt sich auch im Wartungsauftrag kein Zählertausch speichern oder zurücknehmen.

## [0.82.204] – 2026-12-16

### Neu

- Tickets, Störungen und Aufgaben können bis zu zehn zuständige Personen haben; die erste ist hauptzuständig, die Verantwortliche bleibt ein eigenes Feld.
- Beim Anlegen und am Vorgang wählst du die Zuständigen mit einer Suche aus, änderst die Reihenfolge und kannst daneben eine Gruppe eintragen.
- Listen und Kacheln zeigen die hauptzuständige Person und dahinter „+1“, „+2“ für weitere.

### Geändert

- Alle zuständigen Personen sehen den Vorgang unter „meine“, bekommen die Hinweise und sind beim Fertigstellen als Mitwirkende vorausgewählt.
- Wer aus den Zuständigen herausgenommen wird, bekommt einen Hinweis.
- „Annehmen“ im Leitstand und aus der Benachrichtigung macht die annehmende Person hauptzuständig; die bisherige bleibt zuständig und bekommt einen Hinweis.
- „Starten“ am Anlagenterminal trägt alle gewählten Personen als zuständig ein; die bisherige Hauptperson bleibt.

## [0.82.203] – 2026-12-16

### Neu
- Wartende Störungen, Tickets, Aufgaben und Wartungsaufträge bekommen eine Wiedervorlage: ein Datum und auf Wunsch den Wartegrund.
- Ab dem Termin zeigt das PDH die gelbe Marke „Wiedervorlage fällig“ und schickt den Zuständigen einmal eine Nachricht.
- Im Arbeitsbereich filtert der Chip „Wiedervorlage fällig“ die Vorgänge, die wieder angepackt werden sollen.
- Am Anlagenterminal wählst du beim Warten mit einem Tipp morgen, 1 Woche oder 2 Wochen.

### Geändert
- Beim Setzen auf „Wartet“ ist in Oberfläche und Terminal ein Datum der Wiedervorlage Pflicht (vorbelegt in einer Woche).
- Wartende Vorgänge gelten nirgends mehr als überfällig; in Kalender, Planer und Terminal-Plan stehen sie am Tag der Wiedervorlage.
- „Warten“ am Leitstand ändert die Fälligkeit nicht mehr, sondern setzt die Wiedervorlage.

## [0.82.202] – 2026-12-16

### Neu
- Server-Einstellungen → Cloudflare-Tunnel: Die Karte „SSH-Zugang über Cloudflare“ schaltet einen SSH-Zugang zu diesem Server für 1, 8 oder 24 Stunden frei (auf Wunsch ohne Frist) und beendet ihn danach selbst. Das PDH legt dafür Tunnel-Ziel, DNS-Name und Cloudflare-Access-Anwendung an und räumt alles beim Ausschalten wieder auf.
- Die Karte zeigt fertige Zeilen für ssh und ~/.ssh/config (Windows, macOS, Linux) und die Anmeldungen am sshd; während der Zugang offen ist, steht eine Warnung in der Statusleiste und die Berechtigten bekommen eine Nachricht.

### Sicherheit
- Der SSH-Zugang lässt sich nur freischalten, wenn Cloudflare Access den Namen schützt und nur die eingetragenen E-Mail-Adressen erlaubt. Der sshd wird nie verändert, nur gelesen; ist die Kennwortanmeldung aktiv, warnt die Karte und nennt den Befehl zum Abschalten.
- Neues Recht „SSH-Zugang über Cloudflare freischalten und beenden“ (nur Administratoren, überall); zusätzlich ist „Cloudflare verwalten“ nötig. Am Spiegel und im Verbund lässt sich nichts freischalten, nur ausschalten.
- Die Access-Anwendung darf nur einzelne E-Mail-Adressen zulassen; weitere Anwendungen zum selben Namen werden erkannt. Das PDH prüft das laufend und beendet den Zugang, wenn er nicht mehr geschützt ist.
- Neue Adressen und ein Zugang ohne Frist verlangen dein Kennwort.
- Unter „DNS, Proxy und Tunnel-Ziele“ lässt sich kein SSH-Ziel ohne Cloudflare Access mehr anlegen; vorhandene werden gemeldet.
- Hinweis: Über den Tunnel sieht der sshd nur 127.0.0.1 – fail2ban nützt hier nichts, die Herkunft steht im Protokoll von Cloudflare Access.

## [0.82.201] – 2026-12-16

### Neu
- Den Schichtplan gibt es als PDF im Querformat A4 oder A3: für eine bis acht Wochen oder einen Monat, je Abteilung, Schichtmodell oder Schichtplan, mit Firmenbriefkopf, Stand und Legende (Planer → Schichtplan → PDF).

### Sicherheit
- Das PDF enthält nur die Abteilungen, für die man den Planer ansehen darf; Abwesenheitsgründe nur nach den vorhandenen Regeln.

## [0.82.200] – 2026-12-16

### Neu
- Projekte haben einen Reiter **Meilensteine**: mit Phase, geplantem Termin, Prognose, Verantwortlichen und Status (offen, in Gefahr, erreicht, entfällt). Ein überfälliger, nicht erreichter Meilenstein gilt von selbst als „verpasst“; die Änderungen stehen in der Historie.
- Die Übersicht des Projekts zeigt die Karte **Nächster Meilenstein**; im Menüband steht die Taste „Neuer Meilenstein“, und Strg+K findet Meilensteine.
- Neues Startseiten-Widget **Projekt-Zeitstrahl**: ein oder mehrere Projekte als Zeitstrahl mit Projektbalken, Meilensteinen als Raute in Statusfarbe und der Linie für heute. Antippen oder Enter zeigt Termine, Status und Verantwortliche; es erscheinen nur Projekte, die du sehen darfst.

## [0.82.199] – 2026-12-16

### Geändert
- Am Anlagenterminal öffnen die Kacheln Zeiterfassung, HMI und Schichtplan jetzt im Assistenten-Bildschirm: eine Frage je Schritt, große Tasten, kein Scrollen.
- Die Zeiterfassung am Terminal bucht Kommen, Gehen und Pause mit einem Tipp; die Frage „Macht jemand weiter?“ erscheint im Assistenten.
- Der Schichtplan am Terminal zeigt Abteilung, Plan und Woche als Reiter ohne Neuladen und blättert nach Personen und Tagen.
- Die HMI-Ansicht am Terminal schließt mit „Schließen“ zur Startseite.
- Die Vorgangsleiste auf der Startseite führt Zeilen und Tasten direkt in den Assistenten „Vorgänge“ bzw. „Wartung“ mit gewähltem Vorgang und gewählter Aktion; die alten Seiten bleiben als Rückweg.

## [0.82.198] – 2026-12-15

### Geändert

- Terminal-Assistent Paket 2: Die Kacheln „Vorgänge“ und „Wartungen“ öffnen einen Assistenten mit großen Tasten – Vorgang wählen (mit Reitern Meine, Störungen, Tickets, Aufgaben), dann Starten, Wartet, Fertig melden oder Ergänzen. „Fertig melden“ öffnet den Abschluss-Assistenten im Bildschirm des Terminals.
- Wiederholtes Antippen oder eine Netzstörung bucht nichts doppelt (Einmal-Kennung wie bei Störung und Rüsten).
- Im Querformat mit wenig Höhe (844 × 390) ist im Prüfschritt das Feld „Kürzel/Name“ jetzt ganz sichtbar.

### Behoben

- Die Formulare der alten Vorgangsleiste am Terminal arbeiten wieder wie vorher; der Assistent wird eindeutig erkannt.
- Wartungen im Assistenten zeigt und bearbeitet das Terminal nur mit Karte; die Schalter „Vorgänge“ und „Wartungen“ gelten je Art des Vorgangs.
- Der Assistent zeigt Störungen und Tickets nur mit dem jeweiligen Ansichtsrecht.

## [0.82.197] – 2026-12-15

### Geändert

- Importe verwalten: Am Handy steht die Tabelle „Importierte Vorgänge je Profil“ untereinander, der Knopf „Importe löschen“ ist nicht mehr abgeschnitten.
- Links in Hinweiszeilen (z. B. „Zurück zu den Inventuren“) sind als Link erkennbar.

## [0.82.196] – 2026-12-15

### Neu

- Gesamtinventur: Unter Inventur › Gesamtinventur fasst PDH die Inventuren aller Abteilungen zu einem Stichtag zusammen (ein Teil je Abteilung). Jeder Teil wird wie eine Inventur gezählt und abgegeben; ein anderer prüft eine Stichprobe blind nach (Wertgrenze und Anteil einstellbar). Beim Beenden wird ein Gesamtprotokoll mit Prüfsumme festgeschrieben, die Erinnerung an den nächsten Termin kommt einmal. Ein beendetes Gesamtprotokoll lässt sich nicht mehr ändern; Prüfer sehen die Zählung eines abgegebenen Teils erst nach dem Buchen, und Teile ohne Recht an ihren Lagerorten erscheinen im Gesamtprotokoll nur mit Kopfzeile.

### Sicherheit

- Neues Recht „Lager: Gesamtinventur anlegen, Stichprobe prüfen und beenden“ (inventory.review): Anlegen, Einstellen und Beenden nur überall, Prüfen und Zurückgeben in der Abteilung des Teils. Wer geprüft hat, hat die Position nie selbst gezählt.

## [0.82.195] – 2026-12-15

### Neu

- Unter Abgleich gibt es die Seite „Importe verwalten“: Sie zeigt je Profil, was der Abgleich im PDH angelegt hat, und nimmt einen Fehlimport gesammelt zurück – mit Vorschau, Grund, Eintippen der Zahl und einer Datensicherung vorher.
- Das Profil und seine Karte „Importe löschen“ verweisen auf diese Seite; auch Importe von Profilen, die es nicht mehr gibt, lassen sich zurücknehmen.
- Jedes Löschen steht mit Ergebnis und Grund je Vorgang im Protokoll (auch als CSV).

### Geändert

- Nach dem Löschen bleibt das Profil angehalten; gelöschte Vorgänge liest der Abgleich nur neu ein, wenn du es ausdrücklich wählst.

### Sicherheit

- Gelöscht wird nur mit dem Recht „Abgleich verwalten“ am Profil und dem Bereichsadministrator der Art in der Abteilung des Vorgangs; Zeit- und Materialbuchungen, von Hand angelegte Vorgänge und das Fremdsystem bleiben immer unberührt.
- Vorgänge, für die du kein Ansichtsrecht hast, erscheinen in Vorschau, Protokoll und CSV nur als Zahl – ohne Titel, Anlage und Fremdschlüssel; das Protokoll siehst du nur mit „Abgleich verwalten“, und ausführen kann nur die Person, die die Vorschau erstellt hat.

## [0.82.194] – 2026-12-15

### Neu

- Das Handbuch nennt, wie du Text sprichst statt tippst: Mikrofon-Symbol der Bildschirmtastatur am Handy, Windows+H am PC.

### Geändert

- Im Fertigstellen-Assistenten, Schritt „Zeit“, rechnet sich der Beginn rückwirkend aus der gewählten Dauer (jetzt minus Dauer); wer den Beginn selbst ändert, behält ihn.
- Der Assistent prüft Beginn und Dauer sofort gegen die eigenen Zeiten des Tages, zeigt Überschneidungen samt freien Zeiten an und lässt erst mit freier Zeit weiter.
- Im Schritt „Zeit“ zeigt der Assistent den Zeitstrahl des Tages wie bei „Zeit manuell erfassen“: belegte Zeiten, freie Lücken zum Antippen und die gewählte Zeit als Rahmen. Eine freie Lücke setzt den Beginn.

## [0.82.193] – 2026-12-15

### Geändert

- Leitstand und Startseite (Offene Vorgänge) blenden Aufgaben mit Termin nach dieser Woche aus; der neue Filter „Später fällig“ blendet sie wieder ein.

## [0.82.192] – 2026-12-15

### Neu

- Im Menüband der Benutzerverwaltung gibt es „Speichern“ (für den offenen Reiter der Person) und „Kopieren“ (neue Person mit Rolle, Abteilung, Vorgesetztem und Schichtkennzeichen der gewählten Person vorbelegt).

### Geändert

- Beim Anlegen und Bearbeiten von Benutzern ist die E-Mail-Adresse keine Pflicht mehr.
- Die Aufgabenliste und die Kachel „Meine Aufgaben“ zeigen nur Aufgaben ohne Termin, überfällige und die dieser Woche; später fällige stehen hinter dem Filter „Später fällig“.

### Behoben

- Der Titel einer Aufgabe lässt sich im Reiter „Bearbeiten“ wieder ändern, zusammen mit der Beschreibung.

## [0.82.191] – 2026-12-15

### Neu

- Auf der Startseite zeigt das Widget „Offene Vorgänge“ (bisher „Tabelle offener Vorgänge“) die Vorgänge wahlweise als Tabelle, als Kacheln wie am Leitstand oder als Board nach Status; die Wahl wird je Person gemerkt, die Filter gelten in allen drei Ansichten.
- Im Widget „Offene Vorgänge“ blendet der Schalter „Erledigte“ die erledigten, noch nicht archivierten Vorgänge der letzten 14 Tage in allen drei Ansichten ein oder aus (Vorgabe aus, je Person gemerkt); neu angekommene Störungen (Status „Erkannt“) sind in Tabelle, Kacheln und Board rot hinterlegt und tragen zusätzlich das Schild „Neu“.

## [0.82.190] – 2026-12-15

### Neu
- Verwaltung → Support: zeigt das Modell (selbst betrieben kostenlos, Kosten nur mit Supportvertrag), die drei Stufen mit der zur Benutzerzahl passenden, Supportvertrag und Haftungsausschluss zum Lesen, Drucken und als PDF.
- Supportvertrag anfragen: Das Formular schickt auf Klick eine E-Mail an den Anbieter (nur deine Angaben, PDH-Version und Benutzerzahl), listet alle Anfragen mit Stand und zeigt bei fehlendem oder gestörtem Mailversand die Adresse zum Selberschreiben.

### Sicherheit
- Neues Recht „Support: Vertrag ansehen und Supportvertrag anfragen“, nach dem Update nur bei der Rolle Administrator; höchstens 3 Anfragen je Stunde.

## [0.82.189] – 2026-12-15

### Neu
- Auf der Anlagen-Schnellübersicht steht unter jeder Karte „Zuständig“; wer die Anlage bearbeiten darf, wählt die Person dort selbst.
- Ein neues Ticket aus einer nOK-Meldung oder einem nOK-Bauteil wird der zuständigen Person der Anlage zugewiesen.

### Geändert
- Beim Zuweisen (Zuständig, Zugewiesen, Verantwortlich, Mitwirkende, „Wer war dabei?“) stehen zuerst nur die Personen der Instandhaltung samt Unterabteilungen zur Wahl; alle anderen erst mit „Alle Abteilungen anzeigen“.
- Die Core-Einstellung der Abteilungen heißt jetzt „Instandhaltung: Zuweisungen und „Wer war dabei?““ und gilt für beides.

### Behoben
- „Wer war dabei?“: Angekreuzte Personen gehen beim Suchen oder Filtern nicht mehr verloren.
- Planer: Die Personenauswahl im Fenster eines Wartungstermins zeigt wieder die Namen.

## [0.82.188] – 2026-12-15

### Neu
- Etiketten-Designer als eigene Seite unter Verwaltung: mehrere benannte Vorlagen für Lagerplatz-, Anlagen- und IT-Etiketten und Kanban-Karten, auch in eigenen Größen, mit Standardvorlage je Art.
- Beim Drucken wählst du die Vorlage; sie gilt für Browser-Druck, Netzwerk-, Zebra- und DYMO-Drucker. Ohne eigene Vorlage sieht jedes Etikett aus wie bisher.
- Neues Feld „Anlage (Zugehörigkeit)“ für Lagerplatz-Etiketten und Kanban-Karten.
- Kanban-Karten lassen sich einzeln als Etikett ausgeben und direkt auf Zebra- und DYMO-Drucker drucken.

### Geändert
- Die bisher gespeicherten Layouts stehen als Vorlagen „Eigene …“ im Designer und gelten unverändert für ihre Größe.

### Behoben
- Designer: Das Leerzeichen hinter einem Präfix (z. B. „Min “) ging beim Speichern verloren.

### Sicherheit
- Neues Recht „Etiketten gestalten“. Alle, die bisher gestalten durften (Lager bearbeiten, Lager-Administrator, Drucker verwalten), haben es; das Löschen einer Vorlage verlangt den Bereichsadministrator.

## [0.82.187] – 2026-12-15

### Neu
- Protokollierung: Wartungs- und Zeitprotokolle als PDF mit Nummer, Entwurf, Freigabe und neuer Fassung – unter dem Reiter „Protokollierung“ in jedem Bereich (klassisch: Menüpunkt „Protokolle“).
- Freigegebene Protokolle lassen sich per E-Mail senden; jeder Versand steht mit Empfängern und Ergebnis am Protokoll.
- Automatik, Zeitplan und Trigger: Entwürfe selbsttätig anlegen, Freigeber benachrichtigen und Freigegebenes an feste Empfänger senden.

### Geändert
- Das Wartungsprotokoll, das beim Abschluss an Auftrag und Anlage abgelegt wird, trägt bis zur Freigabe den Aufdruck „Entwurf“; danach ersetzt das freigegebene PDF diesen Stand.

### Sicherheit
- Fünf neue Rechte „Protokollierung“ (ansehen, erstellen, freigeben, senden, verwalten) je Abteilung; zusätzlich gilt immer, was du von den enthaltenen Daten sehen darfst.

## [0.82.186] – 2026-12-15

### Geändert

- Am Leitstand stehen im aufgeklappten Vorgang die Knöpfe „Stammdaten“, „Bearbeiten“ und „Fertigstellen“ nicht mehr; gearbeitet wird mit „Annehmen“, „Fertig“ und „Verwerfen“ darunter.

## [0.82.185] – 2026-12-15

### Geändert
- Gelöste Störungen und Tickets bleiben auch am Leitstand und am Anlagenterminal 24 Stunden stehen, grün hinterlegt, ohne Knöpfe und ohne in den Zählern, Ampeln oder „dringend“-Anzeigen mitzuzählen.
- Der ganze Lagerpfad steht jetzt auch auf den kleinen Etiketten und beim Direktdruck auf Netzwerk-, Zebra- und DYMO-Drucker; lange Pfade werden kleiner gesetzt statt abgeschnitten.
- Kleine Etiketten mit Lagerpfad zeigen die Teilenummer über die ganze Breite, Hersteller und Mindestmenge darunter in einer Zeile.
- Wird ein Vorgang nach dem Wiederöffnen erneut abgeschlossen, geht wie vorgesehen der ganze Lösungsverlauf ins Fremdsystem; das Handbuch beschreibt das jetzt.

### Behoben
- Abgleich: Eine Maßnahme, die schon in der Lösung steht, wurde nach einem Wiederöffnen ein zweites Mal ins Fremdsystem geschrieben.

## [0.82.184] – 2026-12-15

### Neu
- Bereiche der linken Seitenleiste lassen sich je Rolle oder Person ausblenden: neue Rechte „Bereich … anzeigen“ in der Gruppe „Bereiche (nur Anzeige)“ unter Rollen & Rechte; „Start“ ist immer sichtbar.
- Ein ausgeblendeter Bereich fehlt samt Unterseiten und Favoriten in der neuen Oberfläche, seine Einträge fehlen im klassischen Menü, und Strg+K und Schnellstart bieten seine Menüpunkte nicht an.
- Beim Update haben alle vorhandenen Rollen alle Bereiche bekommen, neue Rollen haben sie vorausgewählt; es ändert sich also erst etwas, wenn du ein Häkchen entfernst.

### Sicherheit
- Ausblenden ist kein Sperren: Seiten, Verweise, Suchtreffer für Datensätze, Schnittstelle, Terminal und App bleiben allein durch ihre bisherigen Rechte geschützt.

## [0.82.183] – 2026-12-15

### Neu
- Neue Oberfläche: Zeitbuchungen und Anwesenheit & Arbeitszeit haben links einen Baum mit Abteilungen, Teams und Personen; darunter stehen die Buchungen bzw. Tage, und ein Klick wählt Person, Abteilung oder Team.
- Anwesenheit & Arbeitszeit lässt sich nach Abteilung (mit Unterabteilungen) oder Team einschränken, auch beim CSV-Export.

## [0.82.182] – 2026-12-15

### Neu
- Startseite: neue Kacheln für laufende Stillstände, laufende Rüstzeiten, offene Projekte, offene Prüfaufträge im Labor, fällige Prüfpflichten, IT-Geräte offline oder in Wartung und offene Bestellungen – jede zeigt nur, was du auch auf der jeweiligen Seite sehen darfst.

### Behoben
- Die Kachel „Fällige Messmittel“ blieb leer, auch wenn Messmittel fällig waren.

## [0.82.180] – 2026-12-15

### Neu
- Rechtsquellen: PDH prüft Gesetze und Verordnungen bei gesetze-im-internet.de regelmäßig auf einen neuen Stand und schlägt die Änderung zum Übernehmen oder Verwerfen vor; automatisch geändert wird nichts.
- Rechtsquellen: Je Quelle gibt es Ausgabe/Stand, Prüfart (automatisch oder von Hand), Prüfadresse, Abstand und eine verantwortliche Person, dazu „Geprüft“ und einen Verlauf.
- Die verantwortliche Person, sonst der Bereichsadministrator, bekommt eine Nachricht bei einer gefundenen Änderung und wenn eine Prüfung von Hand fällig ist.
- Vorschriften für prüfpflichtige Betriebsmittel (u. a. BetrSichV, AwSV, StVZO §29, DGUV, ASR) erscheinen mit Fundstelle, Link und Stand als Vorschläge unter Wissen › Rechtsquellen.
- Kann eine Quelle nicht abgerufen werden, steht dort „nicht prüfbar seit …“ statt „aktuell“; die automatische Prüfung lässt sich abschalten.

### Sicherheit
- Automatisch abgerufen wird nur www.gesetze-im-internet.de über https, mit Zeit- und Größengrenze und ohne Angaben zum Betrieb; andere Stellen werden nur verlinkt.
- Vorschläge übernehmen, „Geprüft“ und das Ein- und Ausschalten verlangen die vorhandenen Rechtsquellen-Rechte für alle Abteilungen (kein neues Recht).

## [0.82.179] – 2026-12-14

### Neu
- Die Vorgangslisten zeigen je Zeile die neueste Mitteilung oder Maßnahme mit Datum und Name.
- Gelöste Tickets und Störungen bleiben 24 Stunden in der offenen Liste und im Baum stehen, als gelöst gekennzeichnet; sie zählen nicht mehr als offen.
- Erledigte und gelöste Vorgänge sind in Listen, Baum und Board grün hinterlegt.

### Geändert
- „Erledigt“ und „Archiv“ sehen aus wie die offene Liste, mit denselben Spalten (statt Termin „Gelöst am“), Lösung, Ursache und neuestem Eintrag in der Zeile; dazu Filter nach Priorität und Gruppieren nach Infrastruktur.
- Kommentare aus dem Fremdsystem werden wie eigene Mitteilungen und Maßnahmen behandelt; am Verfasser steht „Fremdsystem“ bzw. „Name (Fremdsystem)“.
- Zum Mitlesen von Kommentaren braucht die Verbindung kein „Schreiben erlaubt“ mehr; ins Fremdsystem geschrieben wird dann nichts.

### Behoben
- Ein neuer Kommentar an einer sonst unveränderten Meldung kommt jetzt herein, auch bei erledigten und archivierten Vorgängen; bisher fehlende ältere Kommentare werden einmalig ohne Benachrichtigung nachgeholt.
- Die Vorgangsliste ist nicht mehr schmal zusammengedrückt: Ohne Anlagenbaum nutzt sie die ganze Breite, und an breiten Bildschirmen steht die Vorschau rechts neben der Liste statt in ihrer Mitte.

## [0.82.178] – 2026-12-14

### Neu

- Stillstände und Störungen: Beginnt oder endet ein Anlagenstillstand, frischen sich die Liste Stillstände, die Liste Störungen, der Leitstand und die Infoseite am Terminal innerhalb von etwa 20 Sekunden von selbst auf, ohne laufende Eingaben zu verlieren.
- Unter Verwaltung → Gestaltung lässt sich der Grünton einstellen, mit dem Erledigtes hinterlegt ist.

### Geändert

- Die Stillstandsliste im neuen Rahmen ist wie die Störungsliste gebaut: Anlagenpfad, Grund, Bemerkung und verknüpfte Störung, erfasst von, Status, Beginn, Ende und Dauer; laufende mit rotem Rand, beendete grün, wahlweise als Liste oder nach Anlage gruppiert.
- Die Liste der Rüstzeiten im neuen Rahmen zeigt je Vorgang Beginn, Ende bzw. Laufzeit, Dauer, Bediener und Notiz.

## [0.82.177] – 2026-12-14

### Neu
- Im neuen Rahmen zeigen die Seiten „Messstellen“ und „Anlagen-Schnellübersicht“ links den Anlagenbaum; ein Klick auf eine Anlage oder Messstelle grenzt die Anzeige darauf ein.
- Die Tasten beider Seiten (neu, bearbeiten, Schwellwerte, Fassungen, löschen, Übersicht wechseln, nur Auffälliges) stehen im neuen Rahmen im Menüband.

### Behoben
- Die Seite „Messstellen“ läuft bei schmaleren Fenstern (z. B. 1024 px) nicht mehr seitlich über.

### Sicherheit
- Die Spalte „Anlage“ und der Anlagenfilter der Messstellen nennen keine Anlagen fremder Abteilungen mehr; dort steht „Anlage ohne Zugang“.

## [0.82.176] – 2026-12-14

### Neu
- Aus einer Prüfpflicht entsteht auf Wunsch im Erinnerungsvorlauf ein Wartungsauftrag; je Eintrag gibt es nur einen offenen.
- Beim Fertigstellen dieses Auftrags wählst du „ohne Mängel“ oder „mit Mängeln“ und kannst den Prüfbericht anhängen; der Nachweis an der Anlage und die nächste Fälligkeit werden dabei erfasst.
- Neue Art „Wechselfrist“ unter „Prüfungen & Nachweise“, z. B. für Schlauchleitungen.
- Fälligkeiten lassen sich auf das Monatsende legen (z. B. TÜV).
- Maschinen haben im Reiter „Verknüpfungen“ eine Schlauchliste mit Material, Einbaudatum, nächster Prüfung und nächstem Wechsel.
- „Schläuche erfassen“ legt mehrere Schläuche samt Lagerartikel, Anschlüssen und Fristen auf einmal an.
- Nach einem Wechsel legt „Nachfolger anlegen“ den neuen Schlauch aus den Daten des alten an.

### Geändert
- Ein Wartungsauftrag aus einer Prüfpflicht lässt sich nur mit Ergebnis der Prüfung abschließen.
- „Erledigt erfassen“ am Eintrag schließt den offenen Wartungsauftrag mit, wenn die Durchführung den Termin abdeckt.

## [0.82.175] – 2026-12-14

### Geändert
- Auf Lagerplatz-Etiketten steht beim Feld „Lagerpfad“ der ganze Pfad mit „-“ getrennt (Lager-Regal-Fach-Platz); lange Pfade werden kleiner gedruckt statt abgeschnitten.

## [0.82.174] – 2026-12-14

### Neu
- Jede Inventur bekommt eine fortlaufende Nummer je Geschäftsjahr (z. B. INV-2026-0007), und die Seite „Inventur“ listet alle offenen, gebuchten, abgebrochenen und stornierten Inventuren mit Filtern, Wert der Differenzen und Export.
- Beim Zählen bleibt jede Eingabe mit Person und Uhrzeit im Verlauf der Zeile erhalten, auch wenn sie später geändert wird.
- Wer gezählt hat, bestätigt die eigene Zählung; gebucht wird ohne alle Bestätigungen nur noch mit Grund.
- Zählliste (mit oder ohne Soll) und Inventurprotokoll lassen sich als PDF drucken; nach einem Storno gibt es einen Nachtrag.
- Nur der erste Ausdruck von Protokoll und Nachtrag ist das Original, jeder weitere ist als „Kopie“ gekennzeichnet.
- Das unterschriebene Protokoll lässt sich als Scan an der Inventur ablegen; bis dahin steht dort „Unterschrift fehlt“.
- Protokoll und Storno-Nachtrag nennen Lagerorte, Teile und Personen mit dem Stand beim Abschluss, auch wenn sie erst später erzeugt werden.
- Lagerbuchungen lassen sich mit Grund stornieren: Es entsteht eine Gegenbuchung, die alte Zeile bleibt stehen; auch eine ganze gebuchte Inventur lässt sich stornieren.
- Die Lagerbewegungen zeigen Stückpreis und Wertänderung zum Zeitpunkt der Buchung.
- Neue Seite „Inventar zum Stichtag“: Bestand und Wert zu einem Datum je Lagerort und Kategorie, mit Export.
- Neue Seite „Lagerbuch prüfen“: Das PDH versiegelt die Buchungen jede Nacht und zeigt, ob nachträglich etwas verändert wurde.
- Teileliste, Kurzansicht und Lagerortseite zeigen, wann zuletzt gezählt wurde.
- In der Betriebsmittelausgabe lassen sich Person, Kostenstelle und Anlage einer Buchung mit Grund berichtigen.
- In den Firmenstammdaten lässt sich der Beginn des Geschäftsjahrs festlegen (gilt nie rückwirkend).
- Neue Seite Wissen › Rechtsquellen mit den Rechtsgrundlagen zur Inventur samt Fundstelle, Link, Abrufdatum und Kennzeichen.
- Das Handbuch hat ein neues Kapitel „Inventur – Verfahrensdokumentation“, und in den Managementsystemen liegt der Entwurf „Inventurrichtlinie (Muster)“ zum Ausfüllen.

### Geändert
- Gebuchte Lagerbewegungen, Betriebsmittelausgaben und abgeschlossene Inventuren lassen sich nicht mehr ändern oder löschen; Fehler werden mit Storno oder Korrektur berichtigt.
- Während einer Inventur ist der ganze gezählte Bereich gesperrt, auch leere und neu dazukommende Unterorte.
- Eine Inventur abzubrechen braucht jetzt einen Grund und das Korrektur-Recht; nur wer sie angelegt hat, darf sie ohne dieses Recht abbrechen, solange nichts gezählt ist.
- Das frühere Inventurfenster entfällt; die Taste „Inventur“ öffnet die Seite „Inventur“.
- Der Verbrauch einer Reservierung wird als eigene Zeile „Verbrauch aus Reservierung“ gebucht, die Reservierung selbst bleibt unverändert stehen.
- Auch eine Zählung ohne Abweichung steht als „Zählung ohne Abweichung“ in den Lagerbewegungen.
- Wartungsaufträge und Aufgaben mit Lagerbuchungen werden statt gelöscht verworfen und archiviert.

### Sicherheit
- Neues Recht „Lager: Inventuren, Protokolle, Inventar zum Stichtag und Lagerbuch-Prüfung ansehen“ für Buchhaltung und Prüfer; Rollen mit Bestandskorrektur oder Lager-Bereichsadministrator haben es schon.
- Stornieren darf nur, wer das neue Recht „Lager: Buchungen und Inventuren stornieren“ hat; beim Update bekommen es nur Administratoren und Lager-Bereichsadministratoren.
- Neue Rechte „Rechtsquellen: ansehen“, „anlegen und bearbeiten“ und „endgültig löschen“, verteilt wie die Rechte der Managementsysteme.
- Die Datenbank selbst lehnt Änderungen an festgeschriebenen Lagerdaten ab, auch von anderen Programmen.

## [0.82.173] – 2026-12-14

### Neu
- Ein Anlagenterminal lässt sich per Direktlink oder QR-Code mit der eigenen Anmeldung im Browser ausprobieren (Testansicht). Der Zugang wird je Terminal auf der Benutzerseite eingeschaltet; Buchungen sind echt.
- Neues Recht „Terminal zum Testen öffnen“, zunächst bei allen Rollen.

## [0.82.172] – 2026-12-13

### Neu
- „Zeit manuell erfassen“ zeigt die Zeiten, in die dich Kollegen im Fertigstellen-Assistenten eingetragen haben: im Zeitstrahl als gelbes Feld, das sich wie „frei“ antippen lässt (Zeit wird übernommen, unten „Bestätigen“), dazu oben als Liste „Zu bestätigen“ mit allen Tagen.

## [0.82.171] – 2026-12-13

### Behoben
- Auf der Seite „Zeitbuchungen“ öffnet „Manuell“ jetzt dasselbe Fenster wie „Manuell erfassen“ im Menüband – mit dem Zeitstrahl des Tages und den antippbaren freien Zeiten, auch in der klassischen Oberfläche.

### Geändert
- Im Fenster „Zeit manuell erfassen“ lässt sich eine Tätigkeit wählen. Eine abweichende Kostenstelle trägst du bei Bedarf nach dem Buchen unter „Eintrag bearbeiten“ ein.

## [0.82.170] – 2026-12-12

### Behoben

- Am Handy öffnet „Zeitarbeitskraft anlegen“ auf der Seite „Benutzer“ jetzt sein Fenster; es blieb in der Baumansicht unsichtbar.

## [0.82.169] – 2026-12-12

### Neu

- Zeitarbeitskräfte: Unter „Benutzer“ legst du Kräfte aus einer Zeitarbeitsfirma mit einem schlanken Stamm an – Vorname, Nachname, Benutzername, Zeitarbeitsfirma, Abteilung, Rolle, Karte und Einsatzende, ohne E-Mail-Adresse, Telefon und Privatdaten.
- Je Zeitarbeitskraft wählst du die Anmeldung: Kennwort, Karte (RFID) oder beides. Die Wahl gilt am Bildschirm, am Terminal und an der Schnittstelle.
- Nach dem Einsatzende ist das Konto gesperrt; die Benutzerliste zeigt sieben Tage vorher „läuft ab am …“ und das Schild „Zeitarbeit · Firma“.

### Geändert

- Die E-Mail-Adresse eines Kontos darf fehlen. Wo PDH bisher eine Adresse voraussetzte (Benachrichtigungen, Berichte, Verzeichnisabgleich, Kennwort vergessen), werden Konten ohne Adresse übersprungen.

### Sicherheit

- Eine Zeitarbeitskraft kann sich nur auf dem gewählten Weg anmelden; nach dem Einsatzende wird sie überall abgewiesen und laufende Sitzungen enden.

## [0.82.168] – 2026-12-11

### Neu

- Bei der Anmeldung mit Passwort kannst du „Auf diesem Gerät angemeldet bleiben“ ankreuzen (90 Tage ab der letzten Nutzung).
- „Mein Konto“ zeigt die angemeldeten Geräte; dort entfernst du einzelne oder alle.

### Sicherheit

- Abmelden vergisst das Gerät; ein neues Passwort oder ein gesperrtes Konto vergisst alle. Systembenutzer (Terminals, Wandbildschirme) werden nie gemerkt, und solange der Bildschirmschoner sperrt, meldet sich das Gerät nicht von selbst an.

## [0.82.167] – 2026-12-11

### Geändert

- E-Mail-Signaturen: Bilder dürfen beim Hochladen bis 2 MB groß sein (bisher 1 MB).

### Behoben

- Noch benutzte Einträge löschen (z. B. Projekt mit Anlage im Bau, SNMP-Profil, Lagerort mit Buchungen): Auf Servern mit PostgreSQL 18 kam 

## [0.82.166] – 2026-12-11

### Neu

- E-Mail-Signaturen gestaltest du jetzt wie in Word, mit Bildern per Hochladen oder Link; das HTML bleibt über einen Knopf erreichbar.

### Behoben

- Checklisten (Wartung): Die Felder zum Bearbeiten eines Punkts sind erst nach Klick auf den Stift zu sehen – bisher standen sie bei jedem Punkt offen.

## [0.82.165] – 2026-12-11

### Neu

- Checklisten lassen sich als einklappbarer Baum aufbauen: Punkte bekommen eine Gruppe, mit „/“ auch Untergruppen, und beim Abhaken zeigt die Übersicht denselben Baum.

### Geändert

- Im Reiter Checklisten sind die Checklisten zunächst zugeklappt; „nach oben“ und „nach unten“ verschieben einen Punkt innerhalb seiner Gruppe.

## [0.82.164] – 2026-12-11

### Neu

- Eigene Kommen-, Gehen- und Pausenzeiten kannst du im laufenden Monat selbst korrigieren und nachtragen, jede Änderung mit Begründung.
- Vorgesetzte korrigieren alle Anwesenheits- und Buchungszeiten ihrer Mitarbeitenden.

### Geändert

- Eigene Zeitbuchungen lassen sich nur noch im laufenden Monat ändern, löschen oder nachtragen; ältere korrigiert die vorgesetzte Person oder die Verwaltung.

### Sicherheit

- Neues Recht „Eigene Anwesenheitszeiten im laufenden Monat korrigieren“; alle Rollen außer dem Terminal haben es.

## [0.82.163] – 2026-12-11

### Neu

- Unter „Mein Konto“ wählst du, ob es nach der Anmeldung zur Startseite oder zum Leitstand geht.

### Geändert

- Wer sich über „Anmelden“ am Leitstand anmeldet, landet auf der Startseite statt wieder auf dem Leitstand.

## [0.82.162] – 2026-12-11

### Neu

- Bilder und Dokumente lassen sich überall, wo du Dateien auswählen kannst, auch mit der Maus hineinziehen und loslassen.

## [0.82.161] – 2026-12-11

### Neu

- Checklisten: Jeder Punkt kann auf einen Eintrag aus dem Bereich „Dienste“ verweisen (z. B. ein Grafana-Dashboard). Im Fertigstellen-Assistenten öffnet ein Knopf beim Punkt den Dienst in einem neuen Fenster.

## [0.82.160] – 2026-12-11

### Geändert

- Das Menüband zeigt nur noch Symbole; der Text erscheint, wenn man mit der Maus darauf fährt. Wer ihn immer sehen will, stellt unter „Mein Konto“ → „Menüband“ auf „Symbole mit Text“. Auf Handy und Tablet steht der Text weiterhin da.
- Neue Oberfläche: Im Baum lässt sich erst per Ziehen verschieben, wenn unter „Einstellungen“ der „Bearbeitungsmodus“ eingeschaltet ist – so verschiebt niemand mehr versehentlich eine Anlage oder einen Lagerort. „Verschieben nach …“ geht weiterhin immer.
- Kategorien (#) sind ausgeblendet; der Knopf „# Kategorien“ blendet sie ein und aus. Ein laufender Filter bleibt sichtbar.

## [0.82.159] – 2026-12-11

### Geändert
- Schnellübersicht: Ein Bauteil auf NOK und wieder auf OK schalten darf jetzt, wer die Infrastruktur ansehen darf; „Infrastruktur bearbeiten“ braucht es dafür nicht mehr.

### Sicherheit
- Schnellübersicht: Schalten und „nOK melden“ gehen nur an Anlagen, die die Übersicht der Person zeigt, und beachten die Abteilung des Rechts. Auch der Reiter „Bauteile“ speichert nur noch mit dem Bearbeiten-Recht in der Abteilung der Anlage.

## [0.82.158] – 2026-12-10

### Neu

- Anlagen-Schnellübersicht: Wird ein Bauteil auf nOK gesetzt, legt das PDH ein Ticket an der Anlage an; solange es offen ist, entsteht kein zweites.
- Anlagen-Schnellübersicht: Über „nOK melden“ meldest du an jeder Anlage und Unteranlage, was nicht in Ordnung ist – daraus wird ein Ticket.

### Geändert

- Anlagen-Schnellübersicht: Auch offene Tickets, Aufgaben und laufende Rüstzeiten färben eine Anlage gelb, kritische Tickets und nOK-Meldungen rot.
- Bäume sind beim Einstieg in eine Seite zugeklappt; was du öffnest, bleibt offen, solange du auf der Seite bleibst.

## [0.82.157] – 2026-12-10

### Geändert
- KVP im neuen Rahmen: Links steht der Anlagenbaum mit den Vorschlägen samt Gruppe „Ohne Anlage“, in der Mitte die Liste mit Kurzansicht bzw. der Vorschlag, und die Funktionen samt Dashboard, PDCA-Board und Regeln stehen im Menüband (ohne Recht grau mit Grund).
- Die KVP-Liste im neuen Rahmen ist nach Anlage gruppiert und lässt sich als CSV exportieren, drucken und in den Spalten anpassen; Filter bleiben beim Öffnen und Speichern erhalten.
- Stillstände im neuen Rahmen: Links steht der Anlagenbaum mit den Stillständen, in der Mitte die Liste mit Kurzansicht; die Auswertung je Grund und je Anlage sowie die weiteren Funktionen stehen im Menüband (ohne Recht grau mit Grund). Die Liste lässt sich als CSV exportieren, drucken und in den Spalten anpassen.

## [0.82.156] – 2026-12-10

### Geändert
- Infrastruktur im neuen Rahmen: Links steht der Anlagenbaum, in der Mitte die Liste mit Kurzansicht bzw. die Anlage mit allen Reitern, und die Funktionen stehen im Menüband (ohne Recht grau mit Grund).
- Die Anlagenliste im neuen Rahmen lässt sich als CSV exportieren, drucken und in den Spalten anpassen.

## [0.82.155] – 2026-12-10

### Geändert
- Labor im neuen Rahmen: Prüfaufträge und Prüfpläne zeigen links den Baum nach Anlage mit den Einträgen darin, in der Mitte Liste oder Detail, und alle Funktionen im Menüband (ohne Recht grau mit Grund).

### Sicherheit
- Labor im neuen Rahmen: Namen von Anlagen, die man nicht sehen darf, erscheinen weder in Liste, Baum, Kurzansicht, Detailseite noch in der CSV-Datei.

## [0.82.154] – 2026-12-10

### Neu
- Messmittel sehen in der neuen Oberfläche aus wie das Material: links der Baum mit den Messmitteln nach Einsatzort oder Aufbewahrungsort (dazu „Extern bei Kalibrierstelle“ und „Ohne Ort“), darüber Kennzahlen, und die Kurzansicht klappt unter der Zeile auf.
- Neu anlegen, Ausgeben, Zurücknehmen, Kalibrierung erfassen, Versenden, Export und Drucken stehen im Menüband; was gerade nicht geht, ist grau und nennt den Grund.

### Sicherheit
- Baum, Liste und Kurzansicht der Messmittel in der neuen Oberfläche nennen keine Namen von Anlagen oder Lagerorten fremder Abteilungen – auch nicht als übergeordnete Anlage im Pfad und nicht auf der Detailseite.

## [0.82.153] – 2026-12-10

### Behoben

- Die Übersicht eines Messmittels zeigt Feldnamen und Werte jetzt in zwei Spalten wie die Kurzansicht, und die Aufzählung der letzten Kalibrierungen ragt nicht mehr links hinaus.
- Auf der Seite eines Messmittels entfällt der Knopf „Öffnen“, der nur auf dieselbe Seite führte.
- Wird das Speichern eines Messmittels abgelehnt, bleiben die Eingaben im Formular stehen.
- In der Datensicherung passt das Formular zum Wiederherstellen auch am Handy vollständig auf den Bildschirm.

## [0.82.152] – 2026-12-10

### Neu

- Das Skript scripts/pdh-install.sh prüft einen neuen Server (Debian 13 oder Ubuntu 24.04) auf alle Voraussetzungen und installiert auf Wunsch Fehlendes samt Grafana, Nextcloud, n8n, pgAdmin und code-server.

### Behoben

- Auf einer neu installierten, leeren Datenbank startet der Einrichtungsassistent wieder.

## [0.82.151] – 2026-12-10

### Neu

- Beim Aufbewahrungsort eines Messmittels gibt es „Einsatzort (fest verbaut)“ für Messmittel, die fest an einer Anlage stehen oder in einer Abteilung verbaut sind.
- Als Kalibrierstelle wählst du jetzt zuerst Extern oder Intern; intern sind es Abteilungen, die als „Interne Prüfstelle“ mit namentlich genannten Prüfverantwortlichen gekennzeichnet sind.
- Im Partnerstamm gibt es den Haken „Prüfdienst“; die Liste der Messmittel zeigt zusätzlich den Aufbewahrungsort.

### Geändert

- Als externe Kalibrierstelle sind nur noch Firmen mit dem Haken „Prüfdienst“ wählbar; alle bisher als Kalibrierstelle verwendeten Firmen haben ihn automatisch bekommen.

### Sicherheit

- Eine interne Kalibrierung dürfen nur die Prüfverantwortlichen der Prüfstelle und Messmittel-Administratoren eintragen, zusätzlich zum Recht „Kalibrierung erfassen“.
- Liegt ein Messmittel bei einer internen Prüfstelle, gilt das auch dann, wenn beim Eintragen keine Stelle genannt wird; eine Abteilung, bei der noch Messmittel liegen, lässt sich nicht entfernen.

## [0.82.150] – 2026-12-10

### Neu

- Beim Wiederherstellen einer Sicherung gibt es den Haken „Als Testkopie“: So lässt sich der echte Datenstand auf ein Testsystem holen, ohne dass dieses Mails oder Meldungen verschickt oder in Fremdsysteme schreibt.

### Behoben

- Nach dem Wiederherstellen einer Sicherung laufen keine Zeitpläne und Verbindungen mehr mit dem Stand von vorher weiter; ein Neustart ist dafür nicht nötig.

## [0.82.149] – 2026-12-10

### Neu

- Die Suche (Strg+K) findet jetzt auch Aufgaben, Wartungsaufträge, Projekte und KVP-Vorschläge, die du sehen darfst; Aufgaben nur mit dem Recht für Aufgaben oder wenn du beteiligt bist.

### Behoben

- Am Leitstand sehen Gäste in der neuen Oberfläche nur noch einen Anmelde-Knopf.
- Am Ticket ist der Papierkorb-Knopf entfernt; er hatte keine Wirkung.

## [0.82.148] – 2026-12-10

### Neu

- Ein selbst gebauter code-server (Docker Compose mit eigener Dockerfile) wird erkannt: Das PDH zeigt die laufende und die neueste Version und den Befehl zum Neubauen.

### Behoben

- Andere selbst gebaute Compose-Dienste stehen als „lokal gebaut“ in der Update-Karte statt mit einer fehlgeschlagenen Prüfung.

## [0.82.147] – 2026-12-09

### Behoben

- Auf der Seite eines eingebetteten Dienstes zeigt das Menüband jetzt auch die Bänder der Dienste und die Update-Seiten.

## [0.82.146] – 2026-12-09

### Geändert
- Neue Oberfläche: Im Menüband steht auf jeder umgestellten Seite als erste Gruppe **Bearbeiten** mit immer denselben acht Tasten – Plus (Neu), Speichern, Kopieren, Einfügen, Sammelanlegen, Abbrechen, Ausschneiden, Zum Löschen vormerken. Was auf der Seite nicht geht oder wofür das Recht fehlt, ist grau; der Hinweis nennt den Grund.
- Neue Oberfläche: Bis 1180 Pixel Breite (Handy und Tablet) erscheinen dieselben Tasten als Leiste oben im Formular, die Gruppe im Band entfällt dann.
- Neue Oberfläche: Im Band Start stehen nur noch **Neu** (Assistent) und **Zuweisen** (als Auswahl: offene Vorgänge ohne Zuweisung, diesen Vorgang zuweisen); Speichern und Abbrechen der Startseite stehen nur noch in der Gruppe Bearbeiten, „Zuweisen“ nicht mehr zusätzlich im Band der Vorgänge.
- Infrastruktur und Lager (Lagerorte, Ersatzteile, Lagerbewegungen) haben die Gruppe Bearbeiten: Ein Eintrag im Baum lässt sich kopieren, ausschneiden und an anderer Stelle einfügen; Ausschneiden und Einfügen verschiebt über dieselbe geprüfte Route wie das Ziehen im Baum, mit Nachfrage und Rückgängig. „Zum Löschen vormerken“ fragt nach einem Grund.

### Behoben
- Ausschneiden, Zum Löschen vormerken und Einfügen werden erst frei, wenn du am markierten Eintrag bzw. am Ziel das Recht hast – sonst grau mit Grund. Im Lager passt Einfügen zur Art der Ablage (Verschieben, Kopieren, ganz oben).
- Einfügen nach Ausschneiden: Die Ablage bleibt, bis der Server das Verschieben bestätigt hat; bei einem Fehler nennt die Statusleiste den Grund.
- Löschvormerkung: Das Textfeld hat seine Beschriftung, der Dialog ist für Vorlesegeräte benannt, der markierte Eintrag im Baum wird als aktuell gemeldet.

## [0.82.145] – 2026-12-09

### Neu
- Im Bereich „Dienste“ steht im neuen Rahmen jeder Dienst als eigenes Band im Menüband, dazu ein Band „Updates“ mit Verweisen auf Core-Einstellungen, Server-Einstellungen und Datensicherung.
- Nextcloud erscheint in der Übersicht „Dienste“ auch dann, wenn noch kein Dienst eingetragen ist.

### Geändert
- Als eigene Dienste hinter der PDH-Anmeldung sind jetzt auch /pgadmin, /code und /n8n erlaubt (bisher nur /grafana). Sie laufen wie bisher schon beim direkten Aufruf in derselben Origin hinter der PDH-Anmeldung; neu ist nur das Einbetten im mittleren Feld.

## [0.82.144] – 2026-12-09

### Behoben
- Der Zeit-Baustein an IT-Gerät und Vorgängen lädt jetzt auch am Handy; er blieb dort auf „Wird geladen …“ stehen.

## [0.82.143] – 2026-12-09

### Neu
- An jeder Anlage (auch Fahrzeug und Anhänger), jedem IT-Gerät und jedem Vorgang (Störung, Ticket, Aufgabe, Wartungsauftrag) siehst du die gebuchte Zeit: Summe, Verlauf je Monat, Aufteilung nach Ziel und Person, Einzelbuchungen und CSV-Export.
- Zeiten an einem Vorgang ohne eigene Anlage zählen in der Summe der Anlage des Vorgangs mit; IT-Zeiten werden nicht doppelt gezählt, „Sonstiges“ nie.
- In „Zeitbuchungen“ findet der Anlagenfilter jetzt auch Buchungen an Vorgängen dieser Anlage; neu sind die Filter nach IT-Gerät, Vorgang und Fuhrpark (der Fuhrparkfilter zählt auch Buchungen an Vorgängen eines Fahrzeugs). Der Link „In Zeitbuchungen öffnen“ übernimmt den ausgeschalteten Haken „Unteranlagen“, und der Haken setzt den Zeitraum nicht mehr zurück.

### Geändert
- Die Zeitliste an Störung, Ticket und Aufgabe ist durch den neuen Baustein ersetzt; der Wartungsauftrag bekommt einen Reiter „Zeit“.

### Sicherheit
- Ohne das Recht für fremde Zeiten zeigt der Baustein nur Summe, Monats- und Zielwerte – keine Personenzahl, keine Buchungsdaten und keine Zähler fremder Buchungen; die CSV nennt nie den Namen einer nicht sichtbaren Anlage.
- Die Summe sieht, wer den Datensatz sehen darf; Einzelbuchungen anderer und die Aufteilung je Person sehen nur noch Personen mit „Zeiten aller sehen“ (überall oder in der Abteilung), Vorgesetzte und Zeiterfassungs-Administratoren – bisher sah jeder mit Zugriff auf den Vorgang alle Buchungen.

## [0.82.142] – 2026-12-09

### Neu
- „Manuell erfassen“ zeigt deine Einträge des gewählten Tages als Zeitstrahl und schlägt freie Zeiträume zum Antippen vor.
- Tippst du einen freien Bereich an, passen sich Von und Bis genau an diesen Bereich an; die Schnellwahl bleibt dann darin.
- Von und Bis lassen sich groß eintippen („730“ wird 07:30), mit −/+ um 15 Minuten verschieben oder per Schnellwahl setzen.
- Bei „Woran gearbeitet?“ wählst du Vorgang, Anlage, Fuhrpark, IT oder Sonstiges und suchst den Eintrag direkt im Fenster; Anlage und Fuhrpark wählst du im gewohnten Anlagenbaum.
- Nach dem Buchen bleibt das Fenster offen, der Eintrag erscheint sofort und lässt sich mit „Rückgängig“ zurücknehmen.

### Geändert
- Überschneidet sich die gewählte Zeit mit einer eigenen Buchung, ist „Buchen“ gesperrt und die Buchung rot markiert.

### Behoben
- „Manuell erfassen“: Beim Tageswechsel verschwinden die Einträge und freien Zeiten des alten Tages sofort, „Buchen“ ist bis zum Laden des neuen Tages gesperrt; Schließen während einer Buchung lädt die Seite danach trotzdem neu.
- An Tagen mit Zeitumstellung zeigt „Manuell erfassen“ keine freien Zeiträume und keinen Zeitstrahl, sondern nur die Liste; Überschneidungen prüft der Server beim Buchen.
- Die Schnellwahl bis 24:00 (Lücke 23:30–24:00) bucht jetzt bis Mitternacht statt bis 23:59.
- Eine Anlage einer anderen Abteilung meldet beim Zeitbuchen „Anlage nicht gefunden.“ wie eine unbekannte Anlage.
- Eine Eingabe in Von/Bis verschluckt den Klick auf einen freien Zeitraum nicht mehr; alte Suchantworten überschreiben keine neueren.
- Eine unvollständige Skizze im Handbuch (Kapitel Prüflabor) verhinderte das Laden der Vorlagen.

### Sicherheit
- Zeit auf einen Vorgang buchen geht nur noch, wenn du den Vorgang sehen darfst (auch bei „Zeit starten“ ohne Vorgangsseite).
- Zeit auf eine Anlage oder ein Fahrzeug buchen geht nur noch, wenn du die Infrastruktur in deren Abteilung sehen darfst und die Anlage aktiv ist.

## [0.82.141] – 2026-12-09

### Neu

- Betriebsmittelausgabe im Kiosk-Stil: drei Schritte „Was – Artikel – Person & Buchen“ mit großen Kacheln (mindestens 64 px, am Terminal und mit Handschuhen bedienbar). Schritt 1: Ausgabe, Rückgabe oder Reservierung; die Ausgabestelle wird je Gerät gemerkt. Schritt 2: Artikelkacheln mit Bild, Bestand und – nur mit Recht – Preis, oben „Häufig genutzt“ (Ausgaben der letzten 90 Tage an dieser Stelle), großes Suchfeld auch für Scanner, ein Tipp legt 1 Stück in den Korb; Ausverkauftes ist grau mit „nicht vorrätig“. Schritt 3: Person (Karte oder Name), Anlage oder Kostenstelle, Zusammenfassung, großer Knopf „Buchen“ und eine Bestätigung, die nach 8 Sekunden zu Schritt 1 zurückkehrt. Ohne JavaScript bleibt alles über Formulare bedienbar.
- Reservierung von Betriebsmitteln: Die Menge wird sofort aus dem freien Bestand genommen und liegt für die Person bereit (Abholtag, vorbelegt morgen). Abholen bei der Ausgabe, Stornieren durch die Person oder mit dem Recht „Betriebsmittel freigeben“; nicht abgeholte Reservierungen verfallen nach einer einstellbaren Zahl Tage (Vorgabe 7, unter Ausgabestellen). Offene Reservierungen stehen an der Ausgabestelle.
- Die Kostenstelle kommt von der Anlage: Wählst du bei der Ausgabe eine Anlage, übernimmt PDH deren Kostenstelle, sonst die der nächsten übergeordneten Anlage; sie wird angezeigt und mit der Ausgabe gespeichert (auch über die Schnittstelle). Ohne Anlage wählst du die Kostenstelle von Hand; fehlt beides, erscheint eine Fehlermeldung.

- Eine Ausgabestelle ist immer ein Lagerort (kein Regal, Fach oder Platz); der Schalter ist nur dort möglich, auch beim Terminal-Lager. Ihr Bestand umfasst alle Regale, Fächer und Plätze darunter: Bei der Ausgabe wird dort gebucht, wo das Teil liegt (automatisch der Ort mit dem größten Bestand, reicht er nicht, wird die Menge auf mehrere Orte verteilt; im Korb lässt sich ein Ort ausdrücklich wählen). Ausgeben, Reservieren, Abholen und Stornieren prüfen das Recht an dem Ort, an dem wirklich gebucht wird: Regale und Fächer einer anderen Abteilung zählen weder zum Bestand noch zur Auswahl. Eine Ausgabestelle mit offenen Reservierungen lässt sich nicht aufheben, die Rückgabe geht standardmäßig an den Ort der letzten Ausgabe. Offene Mengen und Reservierungen gelten je Ausgabestelle. Eine bisher an einem Unterort festgelegte Ausgabestelle wandert beim Update zum Lagerort darüber; ohne Lagerort darüber zeigt die Verwaltung „kein Lagerort – bitte umstellen“.

### Geändert
- Rückgabe: Das Teil geht an den Ort der letzten Ausgabe an dieselbe Person, Ausgabestelle und Kostenstelle oder Anlage; die Person lässt sich auch über die Namenssuche finden. Reservierungen zum Abholen sind nicht mehr vorangekreuzt. Für andere Personen reservieren darf nur, wer an der Ausgabestelle ausgeben darf; offene Reservierungen mit Namen sehen nur Berechtigte, die Person sieht ihre eigenen, und die anlegende Person darf sie stornieren.
- Die Anlage in Schritt 3 wird nur übernommen, wenn du sie sehen darfst; eine nicht vorhandene Kostenstelle wird abgelehnt. Reservierungen, die beim Verfall einen Fehler melden, blockieren den Lauf nicht mehr. Auf dem Handy ist die Seite bis 320 Pixel Breite und bei Schrift 110 bis 130 % bedienbar.
- Die Reiter der Betriebsmittelausgabe haben Abstand, einen Rahmen und eine Tippfläche von mindestens 44 Pixeln; der aktive Reiter ist mit dem Akzent hervorgehoben.
- Eine Anlage ohne hinterlegte Kostenstelle genügt für die Ausgabe; die Kostenstelle ist dann freiwillig. Die Fehlermeldung kommt nur noch, wenn weder Anlage noch Kostenstelle gewählt sind.
- Die alten Reiter „Ausgabe“ und „Rückgabe“ der Betriebsmittelausgabe sind in den neuen Ablauf übergegangen; das Terminal zeigt denselben Ablauf mit seinem eigenen Lager.

### Behoben
- Betriebsmittelausgabe, Rückgabe: Das Teil geht nur noch an die Orte zurück, an denen es ausgegeben wurde (älteste Ausgabe zuerst, je Ort höchstens die dort ausgegebene Menge) – und nur an aktive Orte, an denen du buchen darfst. Gibt es keinen solchen Ort, lehnt PDH mit einer klaren Meldung ab, statt ins Hauptlager zu buchen.
- Betriebsmittelausgabe: Können die Rechte der Lagerorte nicht geprüft werden, wird die Buchung abgelehnt, statt alle Orte freizugeben. Ein Ort, der erst nach der Rechteprüfung unter die Ausgabestelle verschoben wird, wird nicht mehr belastet.
- Betriebsmittelausgabe: Wer für andere reserviert, braucht auch an dem Lagerort, an dem wirklich gebucht wird, das Ausgaberecht; „Ausgabestelle aufheben“ und gleichzeitiges Reservieren schließen sich jetzt gegenseitig aus.
- Betriebsmittelausgabe, Schritt 3: Die Kostenstelle kommt aus der Anlage; eine andere Kostenstelle zur gewählten Anlage wird abgelehnt. Ist die Anlage der letzten Ausgabe für dich nicht sichtbar, wird auch ihre Kostenstelle nicht vorbelegt.

### Sicherheit
- Reservierungen der Betriebsmittelausgabe können nicht mehr mit ihrem Teil oder Lagerort gelöscht werden (Fremdschlüssel beschränken statt zu löschen); beim Umstellen alter Ausgabestellen bleiben Terminal-Lager und Bezugslager getrennt.

## [0.82.140] – 2026-12-09

### Neu

- Neuer Bereich **Labor** (Teil 1): **Prüfpläne** mit Merkmalen (Messwert, berechnet mit Formel, i.O./n.i.O., Text; Grenzen, Messmittel-Pflicht je Merkmal) und **Prüfaufträge** LA-00001 … mit fest kopierten Merkmalen. Werte je Stück und Merkmal von Hand oder per Import aus CSV und Excel (Spaltenzuordnung wird am Plan gemerkt, Dezimalkomma wird verstanden).
- Auswertung je Plan und überschreibbar je Merkmal: jedes Stück i.O., Mittelwert gegen die Grenzen oder Statistik mit s, Cp und Cpk (Mindest-Cpk Vorgabe 1,33). Das Protokoll zeigt Mittelwert, Minimum und Maximum, bei Statistik dazu s, Cp und Cpk.
- Optional **Vier-Augen-Freigabe** je Prüfplan: eine Person schlägt die Bewertung vor, eine andere gibt frei oder weist mit Grund zurück.
- Das benutzte Messmittel wird je Merkmal erfasst; ein gesperrtes Messmittel (Frist abgelaufen, extern, ausgemustert) lehnt PDH ab.
- **PDF-Protokoll** am Prüfauftrag, auf Wunsch zusätzlich auf dem Netzlaufwerk des Plans abgelegt. Strg+K findet Prüfaufträge.
- Neue Rechte „Labor“ (ansehen, beantragen, prüfen, freigeben, Pläne pflegen, Bereichsadministrator) mit Abteilungsebene.
- Vorbereitet für Teil 2 (Anforderung, Auslöser, Folgen bei n.i.O.): die Spalten sind da, die Abläufe noch nicht.
- Beim Update bekommen alle Rollen außer Betrachter, Terminal und Bildschirmschoner „Labor ansehen“ und „Labor: beantragen“; Prüfen, Freigeben, Prüfpläne pflegen und Verwalten bekommen nur Administratoren. „Beantragen“ wirkt erst mit Teil 2.
- Werte von Hand speichern schreibt nur geänderte Zellen; hat jemand anderes inzwischen denselben Wert geändert, bleibt dessen Wert stehen und PDH meldet es. Der Import meldet doppelte Stücke und Spalten sowie zu kurze Zeilen.

### Sicherheit

- Neue Rechte `lab.view`, `lab.request`, `lab.test`, `lab.release`, `lab.edit` und `lab.admin` (Bereichsadministrator, löscht als Einziger endgültig), jeweils überall oder nur in einer Abteilung.
- Die Vier-Augen-Freigabe gilt nur für die Fassung des Vorschlags, die die Person gesehen hat; weder wer vorgeschlagen noch wer den Auftrag angelegt hat darf freigeben.
- Prüfaufträge und Prüfpläne bekommen die Abteilung der Anlage, sonst die des Plans, und behalten sie – auch wenn die Anlage später die Abteilung wechselt oder gelöscht wird. Haben beide keine, bleibt der Auftrag ohne Abteilung (die Abteilungen der anlegenden Person zählen nie); ihn sieht nur ein Recht „überall“. Die Migration ordnet vorhandene Aufträge und Pläne nur einmal zu. An Anlagen im Bau sehen sie nur Projektmitglieder.
- Werte speichern und Import übernehmen verlangen „Labor ansehen“ und „Prüfen“ am Auftrag; die Spaltenzuordnung am Plan wird erst nach dem Sperren des Plans mit „Prüfpläne pflegen“ geprüft (Plan vor Auftrag, keine Verklemmung beim Löschen).
- Den Zielordner am Netzlaufwerk ändert nur, wer Netzlaufwerke verwalten darf; Laufwerk und Ordner werden gegen den gesperrten Stand des Plans geprüft; auch das Entfernen eines eingetragenen Laufwerks verlangt dieses Recht.
- Bei der Statistik ist ein Ergebnis ohne berechenbaren Cpk (ein Stück, alle Werte gleich, fehlende Grenze, Zahlenbereich unter- oder überschritten) nie i.O.: Es heißt „nicht bewertbar“ und zählt wie nicht bestanden; die Einzelbewertung springt nicht mehr ein. Statistik und Mittelwert werden nie vorzeitig bewertet; nur im Modus „jedes Stück“ macht ein Stück außerhalb der Grenzen den Auftrag sofort n.i.O.
- Eine Wertkorrektur lässt das Messmittel des Stücks unverändert (auch wenn es inzwischen gesperrt ist); das gilt auch, wenn gleichzeitig die Messmittel-Spalte gewechselt wird und das Stück ein anderes Messmittel hat, als die Spalte zeigte. Das Protokoll nennt verschiedene Messmittel je Stück.
- Der Import hält die gelesene Datei 30 Minuten auf dem Server (an Person und Auftrag gebunden); die Kennung wird vor dem Schreiben verbraucht, ein zweiter Versuch meldet „bereits übernommen“; scheitert das Festschreiben, bleibt die Datei für einen neuen Versuch da; Stücknummern der Zuordnung werden vollständig geprüft, Kollisionen der Spalten gemeldet, Excel-Zeilen mit leeren Zellen am Ende gelten nicht als zu kurz; die Planliste zählt nur sichtbare Aufträge.
- Netzlaufwerke für die Protokoll-Ablage legt nur fest, wer Netzlaufwerke verwalten darf; Messmittel kann nur angeben, wer sie sehen darf; die Spaltenzuordnung des Imports speichert nur, wer Prüfpläne pflegen darf.

## [0.82.139] – 2026-12-09

### Neu

- Der Lesebereich eines Vorgangs hat **drei Spalten**: links Infos und Knöpfe, in der Mitte die Meldungen, rechts der Verlauf – unter der aufgeklappten Zeile, Kachel oder Board-Karte. Jede Spalte zeigt höchstens so viele Zeilen, wie du eingestellt hast.
- **Zeilen im Lesebereich** (3, 5, 10 oder 20) stellst du im Menüband unter Ansicht › Darstellung ein; die Firma legt unter Verwaltung › Gestaltung › Lesebereich die Vorgabe fest (sonst 5).
- Gibt es mehr Einträge, als die Spalte zeigt, öffnet der Knopf „…“ die Detailseite im passenden Reiter; **Zurück** bringt dich dorthin zurück, wo du warst, der Vorgang ist wieder aufgeklappt. Am Leitstand und am Terminal lädt „…“ die ganze Spalte nach.
- **Neue Meldung** ist jetzt ein Fenster mit Art (Maßnahme, Kommentar, Ursache, Lösung) und Text. Nach dem Speichern lädt die mittlere Spalte neu; bei einem Fehler bleibt das Fenster offen und nennt den Grund.
- Am Leitstand und Anlagenterminal ohne Karte lassen sich Maßnahme und Kommentar eintragen (Autor: zugewiesene, sonst verantwortliche Person, sonst das Gerät, mit dem Zusatz „am Gerät“).
- **Gäste über den Link des Leitstands** sehen Infos, Meldungen und den Verlauf (nur die Art der Änderung, Namen gekürzt) der angezeigten Vorgänge und dürfen Maßnahme und Kommentar eintragen – als „Gast“ und mit der Marke „über Link, ohne Anmeldung“. Die Firma kann das unter Verwaltung › Gestaltung › Lesebereich ausschalten.
- Kacheln und Board-Karten mit einer **neuen Meldung von jemand anderem** (oder einem neuen Vorgang) leuchten hellblau und tragen die Marke „Neu“, bis du den Vorgang aufklappst oder öffnest. Im Leitstand gilt das auch für Gäste und Geräte (neuer als 30 Minuten, ohne Speicher).
- Meldungen von Gästen tragen ihre Herkunft jetzt als eigenes Merkmal (nicht mehr als Textzusatz); der CSV-Export der Anlagen-Historie hat dafür die Spalte „Herkunft“.
- Meldungen von Gästen tragen die Marke „über Link, ohne Anmeldung“ auch in den Karten „Kommentare“ und „Durchgeführte Maßnahmen“ der Detailseite, in der Kurzansicht und im Wartungsprotokoll. auch mit Bildschirmtastatur bedienbar: „Hinzufügen“ ist immer sichtbar und antippbar.
- Neue Seite **Verwaltung → Direktlinks**: fertige Adressen für Geräte-Seiten (Leitstand im Vollbild, auch je Tafel, Betriebsmittelausgabe, Anlagenterminal und Infobildschirm, Material buchen, Inventur) zum Eintragen als Startseite im Browser – mit Kopieren, Öffnen, QR-Code und Hinweis, was die Seite braucht.
- Die Adresse kommt aus der öffentlichen Adresse der Server-Einstellungen oder dem Cloudflare-Namen; kennt das PDH mehrere, lässt sich oben die gewünschte wählen. Ist keine feste Adresse bekannt, zeigt die Seite nur Pfade (ohne QR-Code und Kiosk-Befehl) und nennt den Weg, die Adresse einzutragen.
- Handbuch: „Startseite am Gerät einrichten“ im Kapitel Administration, samt Kiosk-Start für Edge.

### Geändert

- Der rechte Lesebereich neben der Liste ab 1200 Pixel Breite und „Weitere laden“ je Abschnitt entfallen; die drei Spalten ersetzen sie. Die klassische Oberfläche bleibt unverändert.

### Sicherheit

- Gäste ohne Anmeldung können nur Maßnahme und Kommentar eintragen, nur an Vorgängen, die der Leitstand ihres Links zeigt, höchstens 10 Meldungen je Absenderadresse und Minute (IPv6 je /64-Netz) und 200 je Stunde für alle Gäste, die gespeichert werden (eine abgelehnte Meldung zählt nicht mit) (Text höchstens 2000 Zeichen). Die Abfrage „Neu“ prüft höchstens 50 Vorgänge je Aufruf und zählt zum Lesekontingent. Geräte dürfen höchstens 30 Meldungen in der Minute eintragen; Ursache und Lösung gibt es dort nur mit Anmeldung oder Karte.
- Die Rücksprung-Adresse („Zurück“) wird geprüft: nur eigene Pfade der Anwendung.
- Die Adressen entstehen nur aus der eingestellten öffentlichen Adresse oder dem Cloudflare-Namen, nie aus dem Namen im Aufruf (den kann ein Absender frei wählen). Im Link steht nie ein Kennwort oder Token. Die Seite braucht das Recht „Oberfläche: Vorgaben für Firma und Rollen“.
- Gäste sind an die Tafel ihres Links gebunden (ohne Tafel im Link, unbekannte oder abgeschaltete Tafel: nicht gefunden) und sehen Störungen wie alle anderen offenen Vorgänge. Was auf einer öffentlichen Tafel steht, ist samt Meldungen für jeden mit dem Link lesbar – Gästen werden Namen nur als „Vorname + Initiale“ gezeigt (z. B. „Michael S.“). Lesen ist je Absenderadresse begrenzt (120 je Minute), Schreiben zuerst je Adresse, dann für alle; Anfragen von fremden Seiten im Browser (Herkunft, Sec-Fetch-Site oder Referer) werden vor dem Speichern abgewiesen.
- Meldungen von Gästen laufen unter einem gesperrten Benutzer „Gast“ (nicht anmeldbar, nicht in Listen) und landen nie an einem inzwischen archivierten Vorgang (die Datenbank prüft das beim Speichern selbst) und gehen nie in die Warteliste des Abgleichs mit Fremdsystemen – auch nicht als Kopie in einem verknüpften Vorgang. Das Gast-Konto lässt sich auf keinem Weg ändern oder löschen (die Datenbank selbst lehnt es ab, zusätzlich die Benutzerverwaltung und die Schnittstelle) und wird bei einer Wiederherstellung im gesperrten Zustand neu angelegt (ein fremdes Konto mit dem Namen „pdh-guest“ bricht sie klar ab). Die Voreinstellung für alle (Meldungen über Link, Zeilen im Lesebereich) braucht das Recht „Oberfläche: Vorgaben für Firma und Rollen“ überall.
- CSV-Dateien aus Listen schützen Zellen, die mit Leerraum oder einem Steuerzeichen (Tabulator, Zeilenumbruch) beginnen, vor Formeln in Excel; eine Anfrage nur mit Referer von fremder Seite wird abgewiesen.
- Der Kommentar im Lesebereich folgt derselben Regel wie an Ticket und Störung (wer den Vorgang sehen darf); Maßnahme und Ursache brauchen weiter das Bearbeiten-Recht.
- Der CSV-Export der Anlagen-Historie schützt Zellen, die mit =, +, - oder @ beginnen, gegen Formeln.

## [0.82.138] – 2026-12-09

### Neu
- Neue Karte „Zusatzdienste und Updates“ in den Server-Einstellungen (Reiter „Cloudflare-Tunnel“): Sie zeigt für Grafana, code-server, n8n, pgAdmin, Ollama und weitere Dienste auf dem Server, welche Version läuft und ob eine neuere da ist. Neu dazukommende Dienste erkennt das PDH selbst.
- Das PDH meldet nur: Es führt kein Update selbst aus. Zu jedem Dienst mit neuer Version zeigt die Karte den fertigen Befehl für diesen Server und diese Version (jeder Schritt mit eigenem „Kopieren“) und verweist auf die Anleitung „So aktualisierst du einen Dienst von Hand“ im Handbuch. Aktualisieren per Knopf folgt in einer späteren Version.
- Kann das PDH eine Quelle nicht lesen, ist ihre Liste unvollständig oder lässt sich der laufende Tag nicht mit den Tags der Registry vergleichen, steht „Prüfung fehlgeschlagen“ mit dem Grund – nie „aktuell“. „Alle Dienste sind aktuell“ sagt die Karte nur, wenn jeder Dienst geprüft ist; Ungeprüftes und nur Angezeigtes steht ehrlich dabei. Bewegliche Tags wie `latest` werden mit dem Stand des gerade laufenden Images (und nur dem Digest seines Repositorys) verglichen.
- Die Befehle sagen, was sie nicht können: Bei Docker-Compose-Diensten steht die Änderung der Zeile `image:` als „Pflicht, von Hand“ vor dem Neuladen (einen gemeinsamen Befehl für alle Schritte gibt es nicht); bei beweglichen Tags (auch bei Grafana und Containern ohne Compose) und bei Ollama steht der Hinweis, dass der Stand bzw. das Installationsskript erst beim Ausführen geladen wird. Mehrschrittige Abläufe sind ein Befehl, der nur bei Erfolg weitermacht (Ollama lädt in eine Datei, löscht sie auch bei einem Fehler und startet nur bei Erfolg neu; bei code-server ändert, baut und prüft der erste Befehl die Version des Abbilds genau (ohne Pipe), und das Starten ist ein eigener zweiter Schritt). Über dem Compose-Befehl steht der Hinweis, dass Ordner und Dateien aus den Angaben des Containers stammen und vor dem Ausführen zu prüfen sind. Die Befehle sichern nichts und halten keinen Dienst an.
- „Jetzt prüfen“ geht auch am Spiegel (es liest nur die Registries). Läuft schon eine Prüfung, wartet der Knopf auf deren Ende; gespeichert wird erst am Ende eines vollständigen Laufs (alles oder nichts; ein Abbruch bis unmittelbar vor dem Schreiben schreibt nichts und setzt keine Wartefrist), eine abgebrochene Prüfung ändert den gespeicherten Stand nicht und sperrt den Knopf nicht. Kann der Agent nicht antworten, steht nie „Geprüft.“.
- Die Liste der Docker-Hub-Versionen wird bis zur Seitengrenze gelesen; ist sie erreicht (z. B. bei n8n), steht „nicht sicher prüfbar“ statt „aktuell“ – dann prüfst du selbst. Ebenso bei mehreren Ständen desselben Images, fehlender Image-Kennung und einer GitHub-Veröffentlichung ohne festen Stand oder ohne Anhang.
- Scheitert eine Prüfung, verschwindet das frühere Ergebnis (Ziel und Befehle): Der Dienst steht als „Prüfung fehlgeschlagen“ da und zählt als unsicher.
- Liegt ein Image in einer privaten oder internen Registry, steht „nicht prüfbar (interne Registry)“; es gibt keine Ausnahme.
- In der Statusleiste steht ein Hinweis auf Dienste mit neuer Version – nur für Personen mit dem Recht „Updates der Zusatzdienste sehen“. Ein Schild an der Seite „Dienste“ gibt es nicht.

### Geändert
- Karte und Statusleiste zählen gleich (jeder Dienst mit neuer Version, auch wenn er nur angezeigt wird); der Kartentext nennt nur Zahlen („Außerdem: 1 nicht geprüft“), nie „die übrigen sind aktuell“. Ein Fehler des Agenten ist kein gültiger Stand. An den Diensten selbst ändert das Update nichts.

### Sicherheit
- Neues Recht „Updates der Zusatzdienste sehen“ (`system.service_update`, nur überall gültig, mit Zugang zu den Server-Einstellungen; die Karte gibt es nur mit diesem Recht und nie am Terminal). Wer „Cloudflare verwalten“ hat, bekommt es mit dem Update – auch ausdrückliche Verweigerungen werden übernommen.
- Das PDH schreibt keine Compose-Dateien, startet nichts neu, lädt keine Images oder Programme und baut nichts. Es führt auch kein fremdes Programm und keinen Container zur Versionsabfrage aus: Die installierte Version von Ollama fragt es nie ab (eine Antwort auf 127.0.0.1:11434 beweist nicht, dass sie von Ollama stammt): Ollama steht als „nicht sicher prüfbar“ da, mit der neuesten Version und dem Befehl. Die von code-server liest es aus den Angaben des Images. Es fragt nur die Quellen nach der neuesten Version (nur https, nur öffentliche Adressen, keine Ausnahme für interne Registries; GitHub nur über die letzte Veröffentlichung; jede Folgeseite nur mit https, derselben Adresse und demselben Repository-Pfad wie die erste, sonst geht kein Anmelde-Header dorthin; bei jeder Weiterleitung fällt der Anmelde-Header weg; Weiterleitungen und Anmeldedienste bleiben auf öffentliche Adressen beschränkt).
- Die Befehle stehen mit „--“ vor Namen und Pfaden (nie als Option lesbar); Namen mit „-“ am Anfang sowie alles außer druckbarem ASCII (auch unsichtbare oder täuschende Zeichen) werden nicht dargestellt. Das Journal des Agenten enthält bei Fehlern nur feste Texte (Art des Fehlers) und den Exit-Code, nie die Ausgabe eines Befehls oder den Wortlaut einer Fehlermeldung.
- Die Karte zeigt nie Zugangsdaten, Inhalte von `.env`- oder Compose-Dateien, Startbefehle der Container oder rohe Ausgaben. Enthält ein Name oder Pfad Steuerzeichen oder Zeilenumbrüche, steht statt des Befehls „Befehl nicht sicher darstellbar“; alle erkannten Werte stehen in einfachen Anführungszeichen.
- Der Hinweis in der Statusleiste sehen nur Personen, die auch die Karte sehen – nicht in der Kurzsitzung des Leitstands und nicht ohne Anmeldung.

## [0.82.137] – 2026-12-09

### Behoben

- Am Handy sind beim Anlegen und Abschließen von Vorgängen „OK – weiter“ und „Anlegen“ immer sichtbar und tippbar – auch bei vergrößerter Darstellung (Größe über 100 %) und bei offener Bildschirmtastatur: Die Knopfleiste bleibt einzeilig, „Abbrechen“, „Zurück“ und „Anlegen & nächster“ zeigen bei wenig Platz nur ihr Symbol.

## [0.82.136] – 2026-12-09

### Neu
- Betriebsmittelausgabe (Material › Betriebsmittelausgabe): Handschuhe, Schürzen und anderes Verbrauchsmaterial an Mitarbeiter ausgeben – Person über Namen oder RFID-Karte, dazu Kostenstelle oder Anlage; die Kosten (Menge mal Preis) werden mitgeschrieben.
- Rückgabe für Teile mit dem neuen Haken „Rücknahme“: höchstens die Menge, die die Person noch hat; dazu die Übersicht „Wer hat noch was“.
- Lagerorte lassen sich als Ausgabestelle festlegen; Zu- und Abgang ohne Person und eine Auswertung mit CSV-Export gehören dazu.
- Terminal-Lager mit Mindest- und Höchstbestand je Teil, Bezugs-Ausgabestelle und Schalter „Freigabe nötig“; neue Terminalfunktion „Betriebsmittel-Lager“ (Kachel am Terminal zum Ausgeben und Zurücknehmen aus dem eigenen Lager, in der Benutzerverwaltung des Terminals einzuschalten).
- Rückgabe je Ausgabestelle: Zurückgegeben wird dort, wo ausgegeben wurde; „Wer hat noch was“ und die Rückgabe zeigen nur Mengen der gewählten Stelle. Die Gutschrift geht zum Preis der Ausgabe (älteste zuerst) an dieselbe Kostenstelle oder Anlage; am Terminal mit Karte ist der Karteninhaber immer der Empfänger.
- Neue Rechte „Betriebsmittel ausgeben und zurücknehmen“, „bestellen“, „freigeben“ und „verwalten“ (gelten je Ausgabestelle in deren Abteilung); wer bisher im Lager buchen, ansehen, bearbeiten oder verwalten durfte, bekommt das passende Recht.

## [0.82.135] – 2026-12-09

### Neu

- Neuer Bereich **Messmittel**: Prüf- und Messmittel mit Nummer (MM-00001 …), Art, Seriennummer, Messbereich, Einsatzort, Aufbewahrungsort, Verantwortlichem, Kalibrierintervall und Frist – Liste mit Reitern und Gruppen nach Einsatzort, Kurzansicht, Detailseite, Export und Suche mit Strg+K.
- An der Anlage zeigt der neue Reiter **Messmittel**, welche Messmittel dort eingesetzt sind.
- Neue Rechte „Messmittel“ (ansehen, anlegen und pflegen, ausgeben, Kalibrierung erfassen, Bereichsadministrator) mit Abteilungsebene; Rollen mit Lager-Rechten und persönlich vergebene Lager-Rechte (auch Sperren) haben sie in derselben Abteilung bekommen.
- Die Frist ändert sich nur durch eine Kalibrierung; ein nachgetragener älterer Kalibrierschein steht nur im Verlauf. Ein geändertes Intervall gilt ab der nächsten Kalibrierung.
- Das Ticket zu einer Kalibrierung außerhalb der Toleranz lässt sich nur einmal anlegen, danach führt der Knopf zum Ticket.
- Anlage, Abteilung und Lagerort eines Messmittels werden einzeln geprüft; Rechte werden beim Ausgeben, Zurücknehmen, Versenden und Ausmustern unter der Sperre erneut geprüft.
- Kalibrierung erfassen: Datum, Ergebnis, Messwerte und Kalibrierschein (nur für Berechtigte sichtbar); die nächste Frist rechnet PDH aus dem Kalibrierintervall, bei „außerhalb der Toleranz“ bietet es ein Ticket an.
- Rechtzeitig vor Ablauf der Frist legt PDH genau eine Aufgabe zur Kalibrierung an; das Widget „Fällige Messmittel“ zeigt abgelaufene und bald ablaufende Fristen.
- Messmittel ausgeben (an eine Person oder per RFID-Karte), zurücknehmen, an die Kalibrierstelle versenden und ausmustern – mit Historie; gesperrte Messmittel lassen sich nicht ausgeben.

## [0.82.134] – 2026-12-09

### Neu
- Der Reiter „Dokumente“ der Anlage zeigt alle Dateien der Anlage und ihrer Unteranlagen als Baum nach Art (Wartungsprotokolle, Fotos, Datenblätter, Handbücher, Sonstige), Anlage und Datum – die neueste Datei oben.
- Dort stehen auch die Anhänge der Störungen, Tickets, Aufgaben, Wartungsaufträge und Rüstzeiten der Anlage, mit Herkunft und Verweis; filtern geht nach Art, Zeitraum und Dateiname, sortieren neueste oder älteste zuerst.

### Geändert
- Wartungsprotokolle (PDF) sind als Art „Wartungsprotokoll“ gekennzeichnet; bereits vorhandene wurden beim Update nachgetragen.

## [0.82.133] – 2026-12-09

### Neu
- Am Ersatzteil (Reiter „Verwendung“, Karte „Verwendet in“) lassen sich jetzt Anlagen wählen: mehrere nacheinander im Anlagenbaum, jede mit Menge und Einbauort, alles mit einem Knopf gespeichert. Schon eingetragene Anlagen änderst oder entfernst du direkt dort.
- Die verbaute Stückzahl ist freiwillig: Das Feld „Menge“ darf leer bleiben (dann steht das Teil ohne Stückzahl da). Neue Zeilen sind mit 1 vorbelegt – am Teil wie an der Anlage.

### Geändert
- Im Verlauf der Anlage steht bei einer Mengenänderung ohne Stückzahl „ohne Menge“.

### Sicherheit
- Das „+“ zum Anlegen eines Herstellers, Lieferanten oder Servicepartners neben den Auswahlfeldern erscheint nur noch mit dem Recht „Hersteller & Lieferanten bearbeiten“ (der Server verlangte es schon).
- Anlagen am Teil einzutragen verlangt „Infrastruktur bearbeiten“ an jeder betroffenen Anlage (mit Abteilung) und beachtet die Sperre für Anlagen im Bau; fehlt es an einer, wird nichts gespeichert. Es gibt kein neues Recht.

## [0.82.132] – 2026-12-08

### Neu
- Neue Anlagentypen im Baum und in allen Auswahllisten: Ordner, Fahrzeug, Anhänger, Druckgerät, Hydraulikaggregat, Schlauchleitung, Gebäudeteil und Gebäudetechnik.
- Neuer Abschnitt „Standort und Zugehörigkeit“ in den Stammdaten einer Anlage: Standort, „Gehört zu“ mit Position und „Versorgt“.
- Im Reiter „Verknüpfungen“ steht jetzt auch die Gegenrichtung (z. B. „Zugeordnete Betriebsmittel“ an der Halle), die Zahl steht am Reiter.
- Vier mitgelieferte Feldsätze: Fahrzeug, Druckgerät, Schlauchleitung und Brandmeldeanlage.
- Anlegen mit vorbelegtem Typ über die Adresse `/infrastructure?new=<Typ>`.
- Neben Auswahlfeldern der Feldsätze gibt es ein „+“, um einen neuen Eintrag anzulegen (Recht „Auswahlwerte in Auswahlfeldern ergänzen“).
- Ersatzteile am Gerät: In den Stammdaten einer Anlage lässt sich eintragen, welches Teil aus dem Lager das Gerät in welcher Menge und an welchem Einbauort braucht (mit verfügbarem Bestand und Hinweis „unter Mindestbestand“); auf der Teileseite steht umgekehrt „Verwendet in“.

### Geändert
- Bei Ordnern, Fahrzeugen, Anhängern, Schlauchleitungen, Gebäudeteilen und Gebäudetechnik sind die Reiter Meldetexte, Rüsttasten und Stillstandsgründe ausgeblendet.
- Die Legende der Anlagentypen zeigt alle Typen in denselben Farben wie der Baum.
- Der Anlagen-Picker nennt die Typbezeichnung in der gewählten Sprache.

### Behoben
- Zwei gleichzeitige Änderungen der Verknüpfungen können keine Verknüpfung ohne Ziel und keinen Kreis mehr hinterlassen; die Kreisprüfung gilt für beliebig lange Ketten, und ein veraltetes Formular überschreibt keine Positionen mehr.

### Sicherheit
- Verknüpfungen lassen sich nur mit Bearbeiten-Recht am Gerät und Sicht auf das Ziel in dessen Abteilung setzen; Namen fremder Abteilungen erscheinen weder in der Anzeige noch in der Historie.
- Das „+“ an Auswahlfeldern braucht das neue Recht „Auswahlwerte in Auswahlfeldern ergänzen“; es wurde allen Rollen und Benutzern gegeben, die „Feldsätze verwalten“ in allen Abteilungen haben (nicht denen, die es nur in einer Abteilung haben).
- Bei Anlagen im Bau gilt die Sperre auch für das bisherige Ziel: Standort und Verknüpfungen lassen sich dort weder leeren noch entfernen noch ändern, wenn man nicht zum Projekt gehört.

## [0.82.131] – 2026-12-08

### Behoben
- Im dunklen Modus sind Auswahl und Textfeld bei „Meldung ergänzen“ im Lesebereich und am Leitstand nicht mehr weiß.

## [0.82.130] – 2026-12-08

### Neu
- Lesebereich „Meldungen des Vorgangs“: Maßnahmen, Ursache und Lösung, Kommentare, Chat, Verknüpfungen und Verlauf eines Vorgangs lassen sich in der neuen Oberfläche direkt lesen – rechts neben der Vorgangsliste, im Board, im Reiter „Vorgänge“ einer Anlage sowie in den Kacheln der Startseite und des Leitstands.
- Neues Feld „Meldung ergänzen“ im Lesebereich: Maßnahme, Kommentar, Ursache oder Lösung eintragen, ohne die Seite zu verlassen.
- Nach dem Eintragen einer Lösung fragt das PDH „Vorgang jetzt beenden?“ und öffnet bei „Ja“ den Abschluss-Assistenten mit der Lösung als Kommentar.
- Aufgaben und Wartungen können jetzt Kommentare erhalten (Migration 263).
- Handbuch: neuer Abschnitt „Meldungen des Vorgangs lesen und ergänzen“ mit Skizze.

### Geändert
- Im Board öffnet im neuen Rahmen ein Klick auf den Titel einer Karte den Lesebereich; die Detailseite öffnet sich mit Strg-Klick, Doppelklick oder dem Knopf „Öffnen“.

### Sicherheit
- Der Lesebereich zeigt nur, was die Person auch auf der Detailseite sehen darf (Abteilung und Ansichtsrecht des Vorgangs); Chat-Nachrichten nur aus Unterhaltungen, in denen sie Mitglied ist. Der Leitstand zeigt Meldungen nie einem Gast.

## [0.82.129] – 2026-12-08

### Neu
- Fotos (JPEG) werden vor dem Hochladen automatisch verkleinert: höchstens 2560 Pixel an der längsten Kante. Das gilt überall, wo Dateien hochgeladen werden (Dokumente, Abschluss-Assistent, Chat, Prüfpunkte, Pflichtenhefte, Bestellungen). Bildschirmfotos und Grafiken (PNG, GIF, WebP, SVG), PDF, Word- und Excel-Dateien und Fotos unter 1 MB bleiben unverändert; ebenso Bilder für Infobildschirm, Bildschirmschoner und Terminal-Folien sowie Profilbild und Logo (volle Auflösung). Ob eine Datei ein Foto ist, erkennt PDH am Inhalt, nicht am Namen; HEIC-Fotos, die der Browser nicht lesen kann, gehen unverändert hoch (es gelten die Grenzen des Servers). Ein Foto mit Ortsangaben wird verkleinert, auch wenn es dadurch nicht kleiner würde. Easy-Modus, Terminal und die Bestellerfassung verkleinern weiter selbst auf 1600 Pixel.
- Ist eine Datei zu groß, nennt das PDH den Grund, z. B. „Datei zu groß (24,3 MB) – höchstens 20 MB je Datei.“, und lädt die übrigen Dateien weiter hoch. Schickt ein anderer Weg eine einzelne Datei über 20 MB oder alle Dateien zusammen über 60 MB, lehnt der Server die ganze Anfrage mit dem Grund ab.
- Sehr große Fotos (über 50 Megapixel) und Fotos, deren Bildgröße sich nicht aus dem Dateikopf lesen lässt, werden zum Schutz des Arbeitsspeichers unverändert hochgeladen; bei HEIC wird die Größe aus dem Dateikopf gelesen, und zwar nur für das Hauptbild (nicht für Vorschaubilder). HEIC wird nur an der Kennung (heic, heix, hevc, heim, heis) erkannt; die Inhaltsprüfung gilt für jede Datei unter 40 MB, unabhängig vom gemeldeten Typ. Wird das verkleinerte Foto zu groß, obwohl das Original passt, geht das Original hoch.
- Vor dem Absenden eines Formulars prüft das PDH die Summe aller Dateien noch einmal – auch bei Profilbild, Logo, Terminal-Folien und Teile-Bildern.
- Im Chat werden die Dateien einer Auswahl der Reihe nach vorbereitet; wechselst du währenddessen in einen anderen Chat, werden sie nicht angehängt und du bekommst einen Hinweis. Wer während des Sendens weiterschreibt oder eine Antwort beginnt, behält seinen Entwurf. Die Meldung „Zusammen zu groß“ nennt die beteiligten Dateien.

### Behoben
- Fotos als Dokument anhängen scheiterte mit einer Fehlermeldung, wenn vor dem PDH ein nginx mit der Standardgrenze von 1 MB lief. Das Einrichtungs-Skript `configure-pdh-nginx-websockets.sh` trägt jetzt genau eine Zeile `client_max_body_size 64m` in `location /` des einen Server-Blocks ein, dessen `location /` auf den PDH-Port zeigt (Vorgabe 8090, `--pdh-port` oder `PDH_SERVER_PORT`; bei keinem oder mehreren Treffern, bei einem `include` oder einer `client_max_body_size` auf Server-Ebene oder in `location /` ändert es nichts und endet mit Fehler; ein Symlink bleibt, geändert wird die Zieldatei), wenn dort und im Server-Block keine Grenze steht, und warnt mit dem Wert, wenn eine eigene Grenze zu klein ist. Es schreibt über eine Hilfsdatei mit Sicherung und nimmt bei einem Fehler von `nginx -t` alles zurück (Fehlercode ungleich 0). Das Update setzt die Grenze nicht selbst: bestehende Server einmal mit `sudo bash scripts/configure-pdh-nginx-websockets.sh` einrichten.
- Die Meldung bei zu großen Dateien kommt immer in deiner Sprache und nennt die Dateien, auch wenn nginx mit einer HTML-Seite antwortet; eine einzelne zu große Datei wird nicht mehr als „zusammen zu groß“ gemeldet. Kommt die Ablehnung nicht vom PDH, sondern von nginx, steht keine erfundene Zahl in der Meldung. Im Chat gilt die Gesamtgrenze für alle angehängten Dateien zusammen (etwas unter 64 MB wegen des Rumpfs der Anfrage); Abschluss-Assistent, Wartung und Anlege-Assistent melden „zu groß“ ebenfalls klar. Die Statusleiste „Bilder werden verkleinert …“ bleibt nach einer neuen Auswahl nicht mehr stehen.
- Zu große Anhänge wurden bisher ohne Meldung übersprungen; jetzt kommt eine klare Antwort („413“) mit dem Grund.
- Teilebild, Profilbild und Logo werden ohne Seitenwechsel hochgeladen: Lehnt der Server die Datei als zu groß ab, steht der Grund mit dem Dateinamen in der Statusleiste statt einer nackten Fehlerseite.
- Im Chat bleibt der gesendete Text nicht mehr im Eingabefeld stehen, wenn du während des Sendens nur einen Anhang gewählt oder entfernt hast.

## [0.82.128] – 2026-12-08

### Behoben
- Die Hilfe auf „Rollen & Rechte“ zeigt jetzt eine Skizze des Rollenbaums statt der des Einstellbaums.
- Die Benutzerliste passt sich der Breite an: Wird es eng, fallen Kontakt, Status und Abteilung weg, und nichts läuft mehr seitlich über; Details stehen im aufgeklappten Eintrag.
- Die Rollentabelle ist am Handy und bei schmaler Mitte lesbar: Rolle, Rang, Benutzer und Löschen stehen in einer Zeile, Abteilung und Pflichtschulungen darunter.
- Reicht der Platz im Menüband nicht, zum Beispiel bei den Reitern einer Person, schieben sich die Funktionen seitlich (Rad, Wischen, Tab-Taste), und der Rand zeigt, dass es weitergeht.

## [0.82.127] – 2026-12-08

### Neu
- Neue Seite „Tailnet“ unter Administration › Netzwerk: zeigt nur lesend, wie dieser Server im Tailnet steht (angemeldet, Name, Adressen, https über „tailscale serve“), die Tailnet-Namen der Server mit Vorschlag aus Tailscale, den Schalter „Karten nur über das Tailnet“ und die Terminals mit ihrem Weg (Tailnet oder Firmennetz) samt Hinweis nach 3 Tagen ohne Tailnet.
- Neues Handbuch-Kapitel „Tailnet“ mit Skizze; die Kapitel „Netzwerk“, „Terminal“ und „Datennetz“ verweisen darauf.

### Geändert
- Der Schalter „Karten nur über das Tailnet“ zieht von der Seite Netzwerk auf die Seite Tailnet, die Tailnet-Namen der Server ziehen aus den Core-Einstellungen (Terminal) dorthin; an den alten Orten steht ein Verweis. Die Rechte zum Ändern bleiben wie bisher; die Seite sehen auch Benutzer, die die Tailnet-Namen bisher in den Core-Einstellungen ändern durften (sie sehen dort nur die Namen).

### Sicherheit
- Wer das Recht „Netzwerk“ hat, sieht die Tailnet-Namen der Server jetzt nur lesend auf der Seite Tailnet (bisher nur in den Core-Einstellungen für Benutzerverwalter). Geändert werden sie weiterhin nur mit dem Recht „Benutzer verwalten“ überall; die Terminal-Liste sieht nur, wer zusätzlich Terminals einrichten darf. Die Seite ruft Tailscale nur lesend und mit schlanker Umgebung auf (kein Geheimnis des PDH) und warnt deutlich, wenn Funnel den Server öffentlich im Internet erreichbar macht (mit den betroffenen Ports), und zeigt vom „serve“-Ziel nur Schema, Host und Port.

### Behoben
- Am Spiegelserver sind die Formulare der Seite Tailnet ausgeblendet („Am aktiven Server ändern“); der Zustand bleibt lesbar. Nach einem Fehler beim Speichern der Namen steht nur die Meldung da (nichts davon in der Adresse), im Formular bleiben die gespeicherten Werte.

## [0.82.126] – 2026-12-08

### Behoben
- Die Update-Prüfung nennt jetzt den Grund, wenn GitHub die Abfragen begrenzt (60 je Stunde und Internet-Adresse): mit der Uhrzeit, ab der es wieder geht, statt „HTTP 403“. Bis dahin fragt das PDH nicht erneut an, prüft die Version aber trotzdem; nur die Commit-Liste fehlt. Dasselbe gilt für die cloudflared-Prüfung.
- Im Protokoll „Letztes Update“ stehen keine Warnungen mehr über nicht lesbare Dateien unter `/root/.config/git/`.

## [0.82.125] – 2026-12-08

### Neu

- Benutzer in der neuen Oberfläche: Links steht ein Baum mit den Abteilungen und ihren Personen. Ein Klick auf eine Abteilung zeigt in der Mitte ihre Personen samt Unterabteilungen, „Ohne Abteilung“ zeigt alle ohne Zuordnung.
- Ein Klick auf eine Person klappt darunter eine Kurzansicht auf (Abteilung, Vorgesetzte, Kontakt); Doppelklick oder „Öffnen“ zeigt die ganze Personenseite.
- Das Menüband der Personen hat die Gruppen „Person“ (Neu, Öffnen, Bearbeiten, Einzelrechte, Rolle ändern, Deaktivieren, Kennwortwechsel verlangen), „Abteilung“ und „Ansichten“ (Liste, Organigramm). Was du wegen Recht oder Rang nicht darfst, ist grau und nennt den Grund.
- Das Organigramm gibt es als Ansicht und als Eintrag im Baum; die im Baum gewählte Abteilung ist dort hervorgehoben.
- „Rollen & Rechte“ zeigt links die Rangstufen mit ihren Rollen. Ein Klick auf eine Rolle zeigt in der Mitte nur ihre Rechte; „Rang ändern“, „Abteilung“ und „Löschen“ stehen im Menüband und sind bei zu niedrigem Rang grau.
- Das Handbuch zeigt eine Skizze der neuen Personenseiten und erklärt Personen und Rollen in „So geht's“-Schritten.
- Im Bereich Verwaltung der neuen Oberfläche gibt es oben nur noch drei Reiter: „Systemeinstellungen“, „Benutzer & Abteilungen“ und „Rollen & Rechte“. Einen Reiter siehst du nur, wenn du mindestens eine seiner Seiten öffnen darfst; die Funktionen der offenen Seite stehen unter dem aktiven Reiter.

### Geändert

- Die Seiten Benutzer, Abteilungen & Gruppen, Organigramm und Rollen & Rechte haben im neuen Rahmen keine zweite Überschrift mehr; der klassische Rahmen bleibt unverändert.
- Die Gruppe „Oberfläche“ unter „Ansicht“ im Menüband entfällt: Gestaltung und Seitenaufbau stehen im Einstellbaum unter „Stammdaten & Gestaltung“. Die übrigen Verwaltungsseiten bleiben im Bereich (Bereichsleiste, Favoriten, Strg+K), haben aber keinen eigenen Reiter mehr.
- „Bildschirmschoner dieses Geräts“ (PC einem Schoner-Profil zuordnen) steht jetzt ebenfalls im Einstellbaum unter „Stammdaten & Gestaltung“; sichtbar nur mit dem Recht zum Zuordnen.

## [0.82.124] – 2026-12-08

### Neu
- Kiosk-Terminals verbinden sich zuerst über das Tailnet und nehmen nur bei Netzfehlern das Firmennetz (https); in Core-Einstellungen → Terminal trägst du je Server den Tailnet-Namen ein (nur https, Name auf .ts.net).
- Bereits gekoppelte Terminals bekommen den Tailnet-Namen des aktiven Servers beim Statusabruf gemeldet und stellen sich selbst um; ein am Terminal von Hand eingetragener Name hat Vorrang.
- In der Liste Kiosk-Terminals erscheint ein Hinweis, wenn ein Terminal seit über 3 Tagen nur über das Firmennetz kommt, obwohl ein Tailnet-Name hinterlegt ist.

### Geändert
- Am Terminal erscheint die Taste „Foto aufnehmen“ in den Assistenten nur noch, wenn eine Kamera vorhanden ist.

## [0.82.123] – 2026-12-08

### Neu
- Bildschirmschoner: Nach einer einstellbaren Zeit ohne Bedienung zeigt das PDH die freigegebenen Folien des Infobildschirms – in der installierten App und im Browser.
- Die Firma legt unter Verwaltung → Gestaltung Bildschirmschoner-Profile mit Abteilung an; ein PC wird unter Ansicht › Oberfläche einem Profil zugeordnet.
- Auf der Seite „Infobildschirm“ wird jede Folie einzeln für den Bildschirmschoner freigegeben; nach dem Update ist keine freigegeben.

### Sicherheit
- Springt der Bildschirmschoner an, ist die Person abgemeldet; mit nicht gespeicherten Eingaben wird das Fenster gesperrt und nur dieselbe Person kann es wieder öffnen.
- Das gesperrte Fenster öffnet nur dieselbe Person mit ihrem Kennwort, mit Karte nur dort, wo Karten erlaubt sind; am Gerät steht nur ihr Name, und nach mehreren falschen Versuchen muss man warten.
- Hat irgendein PDH-Fenster desselben Browsers nicht gespeicherte Eingaben – auch eines im Hintergrund oder ein schlafender Tab –, werden alle gesperrt statt abgemeldet; eine neue Anmeldung in einem anderen Fenster verwirft die Sperre in den anderen Fenstern – sofort nach einer Anmeldung über die Anmeldeseite, sonst spätestens beim nächsten Entsperren, wenn die Sitzung dabei geprüft werden kann.
- Während der Sperre zeigen Fenstertitel und Druck nichts von der Seite darunter.
- Springt der Bildschirmschoner an, trennt der HMI-Viewer die Verbindung zur Anlage; nach dem Entsperren verbindet er neu.
- Ist das PDH beim Anspringen des Bildschirmschoners nicht erreichbar, sperrt er die Fenster trotzdem („PDH nicht erreichbar – gesperrt“) und versucht es weiter, bis der Server wieder antwortet.
- Springt der Bildschirmschoner in mehreren Fenstern fast gleichzeitig an, gilt am Ende immer die Sperre – gleich, in welcher Reihenfolge die Antworten ankommen; eine spätere neue Anmeldung bleibt davon unberührt, auch wenn beide Fenster gleichzeitig beim Server ankommen.
- Nach dem Entsperren sperrt keine verspätete Anfrage eines anderen Fensters den Bildschirm wieder.
- Ist die Datenbank kurz nicht erreichbar, bleibt ein gesperrtes Fenster gesperrt und behält seine Eingaben, statt sie zu verwerfen.
- Erlaubt der Server für eine Anmeldung keinen Bildschirmschoner (mehr), bietet die Sperre ohne Server „Neu anmelden“ an und hört auf zu fragen; ein anderes Fenster kann weiter fragen.
- Eine ältere, noch gültige Anmeldung entsperrt die Sperre ohne Server nur, wenn sie nach dem Sperrbeginn ausgestellt wurde – gemessen in der Zeit des Servers, auch bei verspäteter Antwort.
- Der Bildschirmschoner zeigt nur freigegebene Folien der Abteilung seines Profils samt Unterabteilungen, außerhalb des Firmennetzes nur Folien ohne Daten.
- Grafana-Folien zeigt der Bildschirmschoner nie, weil er ohne Anmeldung läuft und Grafana keine Abteilungen kennt; sie lassen sich für ihn nicht freigeben.
- Neue Rechte „Folien für den Bildschirmschoner freigeben“ und „Browser einem Bildschirmschoner-Profil zuordnen“, vergeben an die Rollen, die Folien überall bzw. die Gestaltung schon bearbeiten durften.

## [0.82.122] – 2026-12-08

### Neu
- In den Server-Einstellungen zeigt der Reiter „Cloudflare-Tunnel“ die Karte „cloudflared auf diesem Server“: installierte und laufende Version, neueste Version bei GitHub mit Datum, Art der Installation, Stand des Tunnels und letzter Lauf.
- „Jetzt aktualisieren“ spielt eine neue cloudflared-Version ein, nach einer Rückfrage wegen der kurzen Unterbrechung des Tunnels; das PDH prüft danach Dienst und Verbindungen.
- Klappt ein Update nicht, stellt das PDH die vorige Version selbst wieder her und merkt sich die gescheiterte Version samt Grund und Protokoll.
- „Zurück zu …“ setzt cloudflared auf die vorige Version zurück; „Tunnel neu starten“ übernimmt eine schon installierte neuere Version, die der Tunnel noch nicht nutzt.
- Ist der Tunnel gestört, steht eine Warnung in der Statusleiste, bis er wieder läuft; die Karte nennt den passenden Befehl für die Konsole.
- Das Update läuft weiter, wenn die Verbindung zum PDH oder der Update-Agent kurz abbricht; die Karte zeigt nach dem Neuladen den laufenden Schritt.

### Sicherheit
- Das PDH spielt eine cloudflared-Datei nur ein, wenn sie von GitHub (`cloudflare/cloudflared`) stammt, GitHub mindestens eine Prüfsumme dazu nennt und alle genannten stimmen.
- Prüfen, Aktualisieren, Zurücksetzen und Neustarten verlangt das Recht „Cloudflare verwalten (DNS, Proxy, Tunnel)“ überall und den Zugang zu den Server-Einstellungen.
- Der Tunnel-Token steht nie im Protokoll.

## [0.82.121] – 2026-12-08

### Neu

- Projekte haben eine Mitgliederliste; Mitglieder sehen das Projekt und die Anlagen, die für dieses Projekt im Bau sind.
- Projektmodus: Eine Anlage im Bau (samt Unteranlagen, Vorgängen und Prüfpflichten) ist nur für Mitglieder des Bauprojekts zugänglich; alle anderen sehen nur den obersten Knoten ausgegraut mit dem Schild „Im Bau“ und eine Hinweisseite mit der Ansprechperson.
- Mitglieder sehen das Schild „Im Bau“ in Bäumen, in der Anlagen-Auswahl und in der Suche (Strg+K).
- IT-Geräte und Messstellen an einer Anlage im Bau bleiben mit dem Fachrecht sichtbar, nennen als Anlage aber nur den obersten Knoten mit „Im Bau“.
- Der Schalter zum Einschalten des Projektmodus ist gebaut, bleibt aber bis zum nächsten Teil verborgen.

### Sicherheit

- Neue Rechte „Anlagen im Bau – Sonderrecht“ (ohne Mitgliedschaft ansehen und bearbeiten) und „Investitionen“ (Mitglieder bearbeiten Anlagen im Bau über die Abteilungsgrenze); beide zunächst nur für Administratoren.
- Listen, Zähler, Kalender, Suche, Historie, Etiketten und Schnittstellen zeigen keine Vorgänge, Anhänge oder Prüfpflichten einer gesperrten Anlage im Bau; bei jedem Fehler gilt sie als gesperrt.
- Neu an eine Anlage im Bau hängen dürfen Vorgänge nur Mitglieder und Personen mit dem Sonderrecht.

## [0.82.120] – 2026-12-07

### Neu
- Der Baum links (Vorgänge, Lager) zeigt vor jedem Eintrag ein Symbol: bei Vorgängen die Priorität (Kritisch, Hoch, Mittel, Niedrig – Rüstzeiten das Symbol ihrer Art), bei Ersatzteilen die Art, dazu in der zweiten Zeile Zuständigen, Fälligkeit („überfällig seit …“) bzw. Nummer und Menge samt Status-Marke.
- Über dem Baum klappen zwei Knöpfe **Alle aufklappen** und **Alle zuklappen** alle Knoten auf einmal auf bzw. zu; die Suche im Baum findet auch Wörter der zweiten Zeile.
- Im Reiter „Vorgänge“ an der Anlage, in der Auswahl „Geöffnet“ und in den Zeitbuchungen steht vor jedem Eintrag das Symbol seiner Art (offene Vorgänge mit Prioritätston, erledigte gedämpft).

### Geändert
- Jede Vorgangsart (Störung, Ticket, Aufgabe, Wartung, Rüstzeit, Stillstand, Projekt, KVP) hat überall dasselbe Symbol, und eine Änderung unter Verwaltung › Symbole wirkt an allen Stellen: Menü, Kalender, Terminal, Startseiten-Widgets, Assistenten, Verknüpfungen, Handbuch und Server-Einstellungen.
- Dabei sichtbar geändert: Folienart „Projekte“ und Projektzeile im Kalender (Zeitstrahl-Symbol → Projekt-Symbol), Widget „Aktuelle Störungen“ (Achteck → Störungs-Symbol), gesperrte Kachel „Rüsten“ am Terminal (Werkzeug → Rüstzeit-Symbol), „Offene Vorgänge je Kostenstelle“, Partnerliste „Vorgänge“ und Terminal-Kachel „Vorgänge“ (jetzt ein neutrales Listen-Symbol).
- Menüeinträge der Vorgangsarten folgen dem Symbol der Art, solange der Eintrag selbst nicht geändert wurde.

### Behoben
- Das Dropdown „Geöffnet“ im Menüband blieb leer, wenn das Register zu einer Art kein Symbol oder keine Bezeichnung kannte; der Eintrag erscheint jetzt mit einem neutralen Symbol. Gemerkte Adressen, die keinem Vorgang entsprechen, werden nicht angezeigt.

## [0.82.119] – 2026-12-07

### Neu
- Neue Oberfläche: Die Einstellungen der Verwaltung stehen links in einem Einstellbaum mit Gruppen; ein Klick zeigt die Seite in der Mitte.
- Core-Einstellungen zeigen ohne Auswahl ein Cockpit aus Widgets, das man sich zusammenstellen kann.
- Strg+K findet auch Einstellseiten.

### Geändert
- Neue Oberfläche: Speichern und Verwerfen stehen nur noch im Menüband; wer mit ungespeicherten Änderungen weggeht, wird gefragt.
- Server-Einstellungen ohne Reiterleiste, Core-Einstellungen ohne Kacheln; nach dem Speichern bleibt der Abschnitt offen.
- Wer nur einzelne Rechte hat, sieht in den Core-Einstellungen genau seine Abschnitte.
- Neue Oberfläche: Die Regelarbeitszeit steht im Einstellbaum unter Betrieb & Geräte › Zeiterfassung und wird im Menüband gespeichert.
- Eine alte Adresse oder ein Lesezeichen auf einen Abschnitt, den du nicht sehen darfst, öffnet deinen ersten Eintrag im Einstellbaum.

### Behoben
- Das Speichern über das Menüband funktioniert bei UniFi, Omada, den Zertifikat-Einstellungen und den SNMP-Profilen wieder (der Knopf „Speichern“ fehlt dort im neuen Rahmen, das Formular verwies aber noch auf ihn).
- „Speichern“ im Menüband speichert nur Einstellungen; hast du nur etwas mit eigenem Knopf geändert (z. B. „Eintrag anlegen“), sagt die Statusleiste das, statt es auszulösen.
- Die Karte „Betriebssystem“ bleibt beim Aktualisieren und bei „Abbrechen“ beim gewählten Eintrag im Einstellbaum.
- Cockpit: Kann das PDH deine Zusammenstellung nicht lesen, setzt „Als Standard für alle setzen“ nichts und meldet „Nicht gespeichert.“
- Haben zwei Teile ungespeicherte Änderungen und du speicherst einen, fragt das PDH beim Weggehen weiter nach dem anderen.
- Während gespeichert wird, nimmt das PDH keinen zweiten Speichern-Klick an und zeigt „Speichern läuft …“.
- Karten, die sich selbst neu laden (z. B. im Reiter Cloudflare-Tunnel), ersetzen keine Eingaben mehr, die du gerade tippst.

### Sicherheit
- Firmenweite Core-Einstellungen sehen und ändern nur Personen, die das Recht ohne Abteilungsgrenze haben; am Terminal und in der Kurzsitzung am Leitstand gibt es keine Core-Einstellungen. Update-Stand und Abteilungsliste bleiben der Verwaltung vorbehalten.
- Die Regelarbeitszeit lässt sich am Terminal und in der Kurzsitzung am Leitstand nicht mehr ändern, auch mit dem Recht „Zeiterfassung verwalten“.

## [0.82.118] – 2026-12-07

### Behoben

- Bei laufender Zeit zeigt die Seite Zeitbuchungen wieder die richtige Dauer statt „NaNmin NaNs“.
- Die Fenster „Zeit starten“, „Manuell erfassen“ und „Eintrag bearbeiten“ der Zeitbuchungen passen auf kleine Bildschirme, rollen bei Bedarf und lassen „Speichern“ erreichbar.
- Liegt beim manuellen Erfassen das Ende vor dem Beginn, nennt die Oberfläche denselben Grund wie die Schnittstelle: „Das Ende liegt vor dem Beginn.“
- Der Board-Hinweis sagt bei einer Minute „Gebucht wurde nur 1 Minute“ (auch in den übersetzten Sprachen).
- Der Hinweis nach „Zeit starten“ („Die laufende Zeit … wurde beendet.“) bleibt im klassischen Rahmen stehen und wird nicht mehr von „Fertig“ überschrieben.
- Das Handbuch erklärt genauer, welche Zeit das Board bucht, wenn nur ein Teil der Stunde frei ist.

## [0.82.117] – 2026-12-07

### Neu
- Zeitbuchungen werden beim Speichern geprüft: keine Überschneidung mit eigenen Buchungen, kein Ende vor dem Beginn, nicht mehr als 5 Minuten in der Zukunft; die Meldung nennt die andere Buchung.
- In den Core-Einstellungen gibt es die Einstellung „Regelarbeitszeit je Tag“ (Vorgabe 8 Stunden).
- Gehen und Pause am Terminal beenden die laufende Arbeit und die laufende Zeit im PDH; arbeitet noch niemand weiter, fragt das Terminal „Macht jemand weiter?“ (Karte vorhalten und „übernimmt“, sonst „Nein“; ohne Antwort gilt nach 5 Minuten „Nein“).
- Wer eine Zeitbuchung korrigiert, die sich überschneiden würde, bekommt sie in die längste freie Strecke eingepasst; der Hinweis und der Verlauf nennen die gebuchte Zeit.

### Geändert
- „Zeit starten“ beendet die laufende Zeit, auch die Arbeit am Terminal – und umgekehrt; ein Hinweis in der Statusleiste sagt, was beendet wurde.
- Eine vergessene Zeit (über 18 Stunden), die ein neuer Start beendet, wird nur bis zur Regelarbeitszeit gebucht und bekommt den Vermerk „vergessen – nur bis zur Regelarbeitszeit gebucht, Ende bitte nachtragen“.
- Zweimal „Zeit starten“ auf denselben Vorgang lässt die Zeit weiterlaufen („Die Zeit läuft schon.“); ein zweites „Stopp“ meldet „Die Zeit läuft nicht mehr.“
- Board und Terminal buchen nur die freie Zeit und sagen es; die Terminal-Meldungen dazu sind kürzer.
- Der Fertigstellen-Assistent nennt die Person, deren Zeit sich überschneidet; eigene Minuten bei laufender Uhr an einem anderen Vorgang werden abgelehnt.
- Schnittstelle `/api/v1/time`: Start beendet die laufende Zeit, derselbe Start noch einmal antwortet 200 mit Hinweis, ein zweiter Stopp 409, eine fremde oder ungültige Kennung 404, Ablehnungen 409 mit einem Satz.
- Ein Stopp über die Schnittstelle mit unlesbarem Inhalt (auch mit Zeichen hinter den Angaben) wird mit 400 abgewiesen, die Zeit läuft dann weiter; ohne Inhalt stoppt er wie bisher sofort.
- Fehlermeldungen beim Speichern von Zeiten sind Sätze statt „Speichern nicht möglich“ und erscheinen in der Statusleiste.

### Behoben
- „Stopp“ meldete einen Fehler nicht.
- Über die Schnittstelle ließ sich eine Zeit mit Ende vor dem Beginn buchen.
- Fehlermeldungen beim Starten einer Zeit zeigten Datenbanktext.
- Der Hinweis beim Kürzen einer Buchung sagte „davor“, auch wenn die belegte Zeit danach lag.
- „Zeit starten“ und „Manuell buchen“ meldeten einen Fehler, obwohl die Zeit gebucht war, wenn danach die Tätigkeit nicht gespeichert werden konnte; ein zweiter Start mit Tätigkeit setzt sie jetzt an der laufenden Zeit nach.

### Sicherheit
- Neues Recht „Zeiterfassung verwalten“ (Regelarbeitszeit) für alle, die Rollen verwalten dürfen; es schließt „Zeiten aller sehen“ ein.
- Das Fenster „Macht jemand weiter?“ am Terminal zeigt den Vorgang und den Namen der gehenden Person nur einer Karte, die den Vorgang sehen darf.

## [0.82.116] – 2026-12-07

### Geändert
- Störung, Ticket, Stillstand und Rüsten am Anlagenterminal laufen als Assistent auf einem Bildschirm: eine Frage je Schritt, große Tasten, kein Scrollen; mit „Zurück“ gehst du einen Schritt zurück und deine Eingaben bleiben.
- Beim Wechsel der Karte lädt das Terminal die Seite nicht mehr neu, deine Eingaben bleiben stehen.
- 20 Sekunden vor der Rückkehr zur Startseite fragt das Terminal „Noch da?“.
- Rüstzeit nachtragen geht im Assistenten mit fester Auswahl für Beginn und Dauer; die alte Seite nimmt nur noch Werte aus diesen Listen an.
- Den Fotoschritt bietet der Assistent nur an Geräten mit Kamera an (Handy, Tablet, Terminal mit Kamera); an einem PC oder Terminal ohne Kamera kannst du am Terminal keine Fotos mehr anhängen, vorher gab es dort immer eine Dateiauswahl. Ein fest montiertes Terminal mit Kamera bekommt den Fotoschritt nur, wenn es das PDH über https aufruft.

### Behoben
- Eingaben am Terminal gehen bei einer Fehlermeldung, beim Kartenwechsel und bei einer kurzen Netzstörung nicht mehr verloren.
- „Nochmal“ nach einer Netzstörung meldet nichts doppelt; solange „Keine Verbindung“ dasteht, kehrt das Terminal erst 10 Minuten nach der letzten Berührung zur Startseite zurück.
- Fotos in einem Format, das das Terminal nicht verarbeiten kann, gehen nicht mehr still verloren: Der Assistent nimmt sie nicht an und sagt es.

## [0.82.115] – 2026-12-06

### Neu
- Wurde ein Prüfpunkt einer Wartung inzwischen anders gespeichert, zeigt das PDH den gespeicherten Wert und fragt, welcher gilt.

### Geändert
- Eine geänderte Checkliste im Wartungsplan gilt sofort für alle noch nicht abgeschlossenen Aufträge, an denen noch nichts erfasst ist – eine neu dazugekommene Pflicht-Checkliste muss dort vor „Fertig“ ausgefüllt werden.

### Behoben
- Öffnen zwei Geräte dieselbe Wartung, entstehen keine doppelten Prüfpunkte mehr, und gespeicherte Werte gehen nicht mehr verloren.
- Das bloße Ansehen einer Wartung ändert nichts mehr (auch nicht am Spiegel).
- Wird ein Wartungsplan deaktiviert, bleibt ein Auftrag erhalten, an dem schon ein Foto oder gerade ein erster Wert gespeichert wurde.
- Scheitert das Speichern eines Wartungsplans, bleibt auch keine Teiländerung (Name, Termin, Besetzung) zurück.

## [0.82.114] – 2026-12-05

### Behoben
- Kann ein Kommentar an einer Anlage nicht gespeichert werden, erscheint eine Meldung, und dein Text bleibt im Feld stehen.

### Sicherheit
- Bei einer Aufgabe in der Anlagen-Historie steht der Name ihres Projekts nur noch, wenn du das Projekt ansehen darfst – auch in Suche und Export.
- Kommentare an einer Anlage, die dir deren Historie nicht zeigt – etwa weil sie auf einen Vorgang zeigen, den du nicht ansehen darfst –, kannst du weder bearbeiten noch anheften noch löschen, auch nicht als Verfasser.
- Die Auswahl „Bezug zu einem Vorgang“ beim Kommentieren an einer Anlage nennt nur noch Vorgänge, die du ansehen darfst; einen Bezug auf einen anderen Vorgang lehnt das PDH beim Speichern ab.
- Die Filter der Anlagen-Historie zeigen nur noch Arten, die du ansehen darfst.
- Filter und Zähler „Projekte“ der Anlagen-Historie siehst du nur noch mit dem Recht, Projekte anzusehen, oder wenn an der Anlage ein Projekt liegt, an dem du beteiligt bist.
- Ist deine Rolle auf eine Abteilung begrenzt, zeigt die Anlagen-Historie keine Titel und Nummern von Vorgängen anderer Abteilungen mehr – auch nicht über gebuchte Ersatzteile, Maßnahmen, Kommentare, die Suche, die Zähler oder den Export.
- Wird ein Bezug beim Kommentieren abgelehnt, lautet die Meldung immer gleich, und Fehler der Datenbank erscheinen in der Anlagen-Historie nur noch als allgemeiner Hinweis.

## [0.82.113] – 2026-12-05

### Behoben
- Tickets, Störungen und Wartungsaufträge lassen sich im Kalender wieder per Ziehen auf einen anderen Tag legen.

### Sicherheit
- Die Historie einer Anlage zeigt Vorgänge, Maßnahmen, Kommentare und Teile nur noch, wenn die Person die Art (Störungen, Tickets, Aufgaben, Wartung, Rüstzeiten, Stillstände) ansehen darf; Filter für Arten ohne Recht werden nicht angezeigt.

## [0.82.112] – 2026-12-05

### Neu
- Auf der Seite Netzwerk lassen sich Netze als innerhalb markieren und für Karten freigeben, auch mit mehreren Adressbereichen.
- Die Einstellungsseiten zeigen, von wo du gerade kommst.

### Geändert
- Wandbildschirme und Terminals mit Systembenutzer melden sich nicht mehr mit einer eigenen Karte auf der Anmeldeseite an.
- In den Einstellseiten der neuen Oberfläche steht „Speichern“ nur noch im Menüband (oder mit der Eingabetaste im Textfeld); Aktionen wie „Testen“ bleiben im Abschnitt, bei zwei geänderten Teilen kommt ein Hinweis, und eine Karte, die sich von selbst neu lädt, überschreibt keine ungespeicherten Eingaben. Das gilt auch für UniFi, Omada, SNMP und die Zertifikatseinstellungen im Reiter Cloudflare-Tunnel; ein „Speichern“, das du selbst auslöst oder bestätigst, blockiert dort kein anderes geändertes Teil mehr.

### Sicherheit
- Nach mehreren falschen Passwörtern muss man warten; Versuche von außen halten Kolleginnen und Kollegen innen nicht auf.
- Anmelden mit Karte und die Namensauswahl am Leitstand gehen nur noch im Firmennetz oder an gekoppelten Terminals.
- Ein Schalter erlaubt Karten nur noch an gekoppelten Terminals über das Tailnet.
- Der Spiegel antwortet Personen ohne Administratorrecht auf ein richtiges und ein falsches Passwort gleich und verrät so kein Passwort.
- Wechselnde IPv6-Adressen von außerhalb umgehen die Bremse nicht mehr: Neben jeder einzelnen Adresse zählt das ganze Netz (/64) mit höchstens 100 Fehlversuchen in 10 Minuten; für unbekannte Anmeldenamen kommt höchstens ein Sammelhinweis je Stunde.
- Ein geprüftes Passwort zählt als Fehlversuch, auch wenn die Seite gleich danach geschlossen wird; Anmeldenamen über 255 und Kartennummern über 100 Zeichen sind immer ungültig.
- Am Spiegel gehen laufende Sperren nicht verloren, wenn viele verschiedene Absender es versuchen; ist der Speicher voll, heißt es nur für Anmeldenamen, die es nicht gibt, und für Karten neuer Adressen „Gerade melden sich viele gleichzeitig an“ (ohne Prüfung) – echte Konten, auch Administratoren, melden sich mit dem Passwort weiter an, ein falsches Passwort zählt immer am Konto und wird gebremst, und Karten bekannter Adressen werden weiter gezählt.
- Aus einem IPv6-Netz (/64) von außerhalb laufen höchstens 16 Passwortprüfungen gleichzeitig, und eine Sperre, die während des Wartens greift, gilt sofort.
- Am Spiegel antwortet auch die Schnittstelle Personen ohne Administratorrecht auf ein richtiges Passwort wie auf ein falsches, und der Versuch zählt.
- Ältere Einstellungen mit Haken „Karten erlaubt“ gelten als bewusste Auswahl; gleichzeitige Änderungen an den Haken kommen sich nicht mehr in die Quere.
- Fällt der letzte Haken „Karten erlaubt“ durch eine Übernahme aus UniFi oder Omada weg, gehen Karten nur noch an gekoppelten Terminals statt wieder überall im Haus; die Meldung sagt das nur noch, wenn es auch so ist.
- Sind die Netz-Einstellungen nicht lesbar, geht keine Karte und keine Namensauswahl mehr, auch nicht an gekoppelten Terminals.
- Tailscale-IPv6-Adressen gelten wie Tailnet-IPv4 nicht von selbst als Firmennetz.
- Erfolgreiche Anmeldungen an der Schnittstelle stehen im Anmeldeprotokoll.

### Behoben
- Bei voller Warteschlange heißt es „Gerade melden sich viele gleichzeitig an“ statt „Zu viele Fehlversuche“ – jetzt auch am Leitstand, am Terminal und beim Wechsel der Person –, und bei einer Minute steht „in einer Minute“.
- Sind die Netz-Einstellungen gestört, sagt der Leitstand das, statt nur „nicht erlaubt“ zu melden.
- Ist „Karten nur über das Tailnet“ eingeschaltet, nennt die Nachricht nach einer Übernahme aus UniFi oder Omada diese Regel statt „jede private Adresse“.
- Leitstand und „Passwort ändern“ zeigen bei Datenbankfehlern einen verständlichen Satz statt technischer Meldungen.

## [0.82.111] – 2026-12-05

### Neu
- Der Reiter *Prüfungen & Nachweise* jeder Anlage kennt jetzt zwei neue Arten: *Cybersecurity* (Schutzbedarf, Fernzugang, Netz, Firmware-/Patchstand) und *Pflichtenheft* (Dokumentart, Fassung, Lieferant, Status Entwurf, Freigegeben, Abgenommen oder Ersetzt).
- Ein Pflichtenheft lässt sich freigeben, als abgenommen setzen, zurück auf Entwurf setzen und als neue Fassung anlegen; die bisherige Fassung steht danach unter *Frühere Fassungen*.
- An Prüfungen, Gefährdungsbeurteilungen, Cybersecurity-Einträgen und Pflichtenheften lassen sich Dateien ablegen; beim Erledigen kann der Prüfbericht gleich mitgegeben werden.
- Ein Cybersecurity-Eintrag mit Nachweisen oder Dateien lässt sich nicht in eine andere Art ändern; lege dann einen neuen Eintrag an.

### Geändert
- Der Reiter heißt jetzt *Prüfungen & Nachweise* (vorher *Prüfungen & GBU*).
- Ein freigegebenes oder abgenommenes Pflichtenheft ist gegen Änderungen gesperrt – auch das Löschen von Dateien an seinen Nachweisen; eine ersetzte Fassung ist nur noch zum Lesen da und nirgends mehr fällig.
- Eine neue Fassung einer freigegebenen oder abgenommenen Fassung braucht das Recht zum Freigeben und übernimmt Intervall und nächste Fälligkeit der alten.
- Der Überblick auf der Seite Infrastruktur heißt *Fällige Prüfungen & Nachweise*.

### Sicherheit
- Prüfpflichten lassen sich nur noch in Abteilungen bearbeiten, in denen du das Recht dazu hast.
- Überblick, Kalender und Planer zeigen Prüfpflichten nur aus Abteilungen, in denen du ein Infrastruktur-Recht hast.
- Cybersecurity-Einträge sieht nur, wer das Recht dafür an der Anlage hat – auch im Überblick, im Kalender, im Planer und in „Mein Kalender“; sie färben den Kasten der Schnellübersicht nie.
- Dateien an Prüfungen und Nachweisen sind nur über die Seite der Anlage abrufbar.
- Einen Eintrag endgültig löschen darf nur noch der Bereichsadministrator Infrastruktur.
- Das neue Recht *Cybersecurity-Einträge ansehen und pflegen* bekommen beim Update alle Rollen, die Infrastruktur oder IT bearbeiten dürfen (in der Grundeinstellung alle außer dem Betrachter). Prüfe unter *Rollen & Rechte*, ob das für deinen Betrieb passt, und nimm es Rollen weg, die Cybersecurity-Einträge nicht sehen sollen.
- Wer die Anlagenseiten nicht sehen darf, hat auch an Einträgen keine Rechte – selbst mit dem Recht für Cybersecurity oder Prüfpflichten.
- Wer kein Recht zum Erledigen hat, bringt das Programm nicht mehr dazu, einen hochgeladenen Prüfbericht zu lesen; ein kaputter Upload erzeugt keinen Nachweis mehr.

## [0.82.110] – 2026-12-05

### Geändert
- Das Plus-Zeichen neben der Kostenstellen-Auswahl („Neue Kostenstelle anlegen“) erscheint nur noch mit dem Recht „Kostenstellen verwalten“ (ersatzweise „Rollen verwalten“).

### Behoben
- Der gelbe Kasten „Die Buchung wurde vielleicht schon ausgeführt …“ bei „Material buchen“ und „Umbuchen“ (und der Hinweis zum erledigten Vorgang) hat jetzt Rahmen und Hintergrund.
- Im klassischen Rahmen steht eine Warnung in der Fußzeile nicht mehr zweimal.
- Vorgesetzte ohne Benutzerverwaltung bekommen auf der Seite ihrer Mitarbeitenden keine Fehlermeldung mehr, weil der Reiter „Feldsätze“ ohne Recht nicht mehr abgefragt wird.

### Sicherheit
- Vorgesetzte dürfen Mitarbeitende weiter in eine andere Abteilung umsetzen, aber nicht mehr auf „keine Abteilung“ – das tut nur die Benutzerverwaltung; das Formular bietet „keine“ nur an, wenn die Person schon keine Abteilung hat.
- Neue Kostenstellen lassen sich über die Schnittstelle nur noch mit dem Recht „Kostenstellen verwalten“ (ersatzweise „Rollen verwalten“) anlegen; bisher konnte es jede angemeldete Person.

## [0.82.109] – 2026-12-05

### Neu
- Abgleich, neuer Schritt „Rückmeldung“: Wird ein verknüpfter Vorgang im PDH von einer Person erledigt, meldet das PDH das Beenden ins Fremdsystem zurück – Erledigt-Spalte, „Beendet am“ und „Beendet von“ (ohne bekannte Person steht „PDH“), auf Wunsch nur wenn eine Bedingung zutrifft („Nur wenn …“).
- Wird der Vorgang im PDH wieder geöffnet, wird die Meldung im Fremdsystem wieder offen.
- Maßnahmen als Kommentar übertragen: Jede Maßnahme geht als neue Zeile in die Kommentartabelle des Fremdsystems; die Lösung geht nur einmal hinaus, ohne Text steht „Im PDH erledigt“.
- Kommentare: neue freiwillige Spalte „Lösung“ (Ja/Nein) – beim Beenden steht der Lösungstext mit „ja“, alle anderen Kommentare mit „nein“; sie lässt sich festlegen, sobald der Schritt „Rückmeldung“ gespeichert ist.
- Trockenlauf und Schreibversuch zeigen und probieren die Rückmeldung in beiden Richtungen (Beenden und Wiederöffnen); Vorlagen und der KI-Zugang kennen sie.

### Geändert
- Die Schrittleiste des Abgleichs hat sieben Schritte: Quelle, Ziel, Zuordnungen, Kommentare, Rückmeldung, Test, Betrieb.
- Ein bestehendes Profil schreibt erst Neues ins Fremdsystem, wenn der Schritt „Rückmeldung“ gespeichert, das Profil getestet und wieder scharf geschaltet ist.
- Im Entwurf sammeln sich die Rückmeldungen und gehen beim Scharfschalten hinaus.
- Ändert jemand die Meldung im Fremdsystem, während das PDH sie beenden oder wieder öffnen will, schreibt das PDH nicht darüber, sondern prüft sie neu.
- Wird ein Vorgang erledigt, wieder geöffnet und neu erledigt, bevor das erste Beenden hinausging, meldet das PDH nur den letzten Abschluss mit seinem eigenen Lösungstext.
- Solange die Rückmeldung eingeschaltet ist und die Verbindung „Schreiben nicht erlaubt“ hat, lassen sich die Zuordnungen nicht speichern: erst Schreiben erlauben oder die Rückmeldung ausschalten (geht auch ohne lesbare Fremddatenbank).
- „Maßnahmen als Kommentar übertragen“ braucht eine Kommentartabelle.
- Spalten, deren Typ sich nicht vergleichen lässt (z. B. geography), meldet der Schritt „Rückmeldung“ schon beim Einrichten statt erst im Betrieb.
- Die Rückmeldung auszuschalten schaltet nur die Rückmeldung aus: Ein scharfes Profil läuft ohne neuen Test weiter, noch nicht gesendete Rückmeldungen werden verworfen und gehen auch nach dem Wiedereinschalten nicht hinaus.

## [0.82.108] – 2026-12-05

### Neu
- Neue Seite *Verwaltung → KI-Vorschläge*: Sie zeigt alle offenen und erledigten Vorschläge von KI-Werkzeugen, die du gemacht hast oder übernehmen darfst; auf der Seite *KI-Zugang (MCP)* steht die Zahl der offenen.
- Erledigte Störungen und Aufgaben, die noch nicht archiviert sind, haben eine Taste „Wieder öffnen“, zum Beispiel um Material nachzutragen.
- Am erledigten Vorgang führt ein Verweis zu „Material zurückgeben“.

### Geändert
- Wird ein Vorgang wieder geöffnet, bleiben damit verknüpfte archivierte Vorgänge im Archiv; sie werden nie mitgeändert.
- Der graue Status eines erledigten Vorgangs nennt „Wieder öffnen“, wenn du ihn wieder öffnen darfst.
- Ist die Anmeldung abgelaufen, ruhen die Abfragen im Hintergrund (Kacheln, Zähler), bis du wieder angemeldet bist; danach erholen sie sich von selbst, auch nach einer Anmeldung in einem anderen Tab.

### Behoben
- „Material buchen“ sagt jetzt, warum an einem erledigten oder archivierten Vorgang nichts gebucht werden kann; bisher verschwand der Bezug ohne Hinweis.
- Bei Wartung, Neustart des Servers, ohne Netz oder nach abgelaufener Anmeldung melden „Umbuchen“ und „Material buchen“ den Grund sofort, senden nicht trotzdem ab und behalten die Eingaben.
- Bleibt nach „Buchen“ bei „Material buchen“ oder „Umbuchen“ die Antwort aus, hängt die Seite nicht mehr: Sie zeigt, ob schon gebucht ist, bietet „Unverändert erneut senden“ (bucht nie doppelt) und „Neue Buchung beginnen“, das die erste Buchung nach Rückfrage endgültig verwirft und erst dann die Eingaben zum Ändern freigibt.
- Eine alte Antwort „abgemeldet“, die nach einer gelungenen neueren Anfrage eintrifft, meldet keine abgelaufene Anmeldung mehr.
- Ist die Anmeldung abgelaufen, erscheint beim Löschen im Lager und beim Bearbeiten eines Vorgangs ein verständlicher Satz statt einer fremden Seite, und die Statusleiste zeigt keine Aktion mehr als erfolgreich an.
- Das Ändern des Status einer Aufgabe meldet einen Konflikt verständlich, statt still zu scheitern.
- Ein mit der Tastatur gewähltes Band im Menüband ist immer ganz zu sehen.
- Der Reiter „Lager“ eines Ersatzteils lässt sich auf schmalen Handys nicht mehr seitlich verschieben.

### Sicherheit
- Vorgesetzte ohne Verwaltungsrecht ändern bei ihren Mitarbeitenden nur noch Name, Telefon, Abteilung, Vorgesetzte/n, die Qualifikationen für den Schichtplan und die Nachweise. E-Mail, Passwort, Kartennummer, Nextcloud-Konto, Systemnutzer, Gruppen und die übrigen Stammdaten ändert nur die Benutzerverwaltung; Kartennummer und Nextcloud-Kennung sehen Vorgesetzte nicht mehr.
- Vorgesetzte versetzen Mitarbeitende nur in vorhandene Abteilungen und nicht in eine, in der sie selbst App-Geräte freigeben.
- Die Benutzerliste zeigt nur noch feste Meldungen und keinen Text mehr aus der Adresse.
- Ältere Checklisten: Die Seite braucht „Wartung ansehen“; über die Schnittstelle anlegen nur mit „Wartung bearbeiten“, Protokolle schreiben auch Beteiligte des Auftrags.
- Der Verweis auf das Etikett und das Menüband nennen keine Lagerorte anderer Abteilungen mehr.

## [0.82.107] – 2026-12-05

### Geändert
- Fremdprogramme, die über die Schnittstelle schreiben: Es gelten dieselben Rechte wie in der Oberfläche, auch je Abteilung. Wege, die es nicht gibt, und ungültige Kennungen antworten mit 404. Konten ändert man nur noch im Benutzerstamm; über die Schnittstelle lassen sie sich mit dem Recht „Benutzer verwalten“ anlegen und deaktivieren.

### Sicherheit
- Wichtig, bitte bald einspielen: Die Schnittstelle für Benutzer war zu offen. Konten lassen sich darüber nicht mehr ändern; anlegen und deaktivieren kann nur, wer „Benutzer verwalten“ hat, und nur Konten mit niedrigerem Rang. Andere Konten liest nur, wer „Benutzer verwalten“ hat. Kartennummern stehen in keiner Antwort mehr.
- Anlagen, Kostenstellen, Schichten, Wartungspläne, Anhänge und Zeiten verlangen beim Schreiben über die Schnittstelle dieselben Rechte wie in der Oberfläche. Ungewöhnlich geschriebene Adressen führen nicht mehr an der Rechteprüfung vorbei.
- Ein leeres Passwort und eine leere Kartennummer melden niemanden mehr an.
- Wird ein Konto deaktiviert oder seine Rolle geändert, gilt das auch an der Schnittstelle, spätestens nach 30 Sekunden.

## [0.82.106] – 2026-12-04

### Geändert
- Material am Vorgang: Die Auswahl in Störung, Ticket, Aufgabe und im Fertigstellen-Assistenten sucht ab zwei Zeichen oder per Scan und zeigt nur Teile mit Bestand, die Lagerorte, an denen sie liegen, und die freie Menge. Zur Wahl stehen Orte ohne Abteilung, Orte der Abteilung des Vorgangs und der eigenen (samt über- und untergeordneten) und Orte, an denen man ohnehin buchen darf.
- Reservieren geht nur an offenen Vorgängen; zum Nachtragen den Vorgang erst wieder öffnen. An archivierten Vorgängen lässt sich eine Reservierung erst nach dem Zurückholen entfernen oder zurückbuchen. Wer nur ansehen darf (Betrachter), reserviert nicht mehr.
- Fremdprogramme, die `/api/v1/inventory` oder `/api/v1/storage` lesen, brauchen einen Benutzer mit einem Lager-Recht, sonst bekommen sie 403. Leere Listen kommen als `[]`; ein Teil, das es nicht gibt, heißt beim Ändern 404 statt „gespeichert“, eine vergebene Teilenummer 409, eine unbekannte Anlage 400.
- Menüband: Passen nicht alle Bänder neben das Suchfeld, schieben sie sich mit Mausrad, Wischen oder Pfeiltasten; das gewählte ist immer ganz zu sehen.

### Behoben
- Wer einen Vorgang im Assistenten fertig melden durfte, konnte dort teils kein Material reservieren (Vorgang ohne Zuständige, Bearbeiten-Recht nur in einer anderen Abteilung, Leitstand und Anlagenterminal).
- Die Statusleiste nennt bei einer Ablehnung den Grund statt „HTTP 409“ und zeigt keinen vollen Balken mehr; am Handy steht der ganze Satz da. Eine abgelaufene Anmeldung meldete sie als „Fertig“.
- Die Seite „Lagerbewegungen“ ließ sich nicht öffnen (Fehler 500), wenn die Rolle eine Abteilung hat und die Bewegung eines fremden Vorgangs ohne Zuständige dabei war.
- Lagerbewegungen aus Reservierung und Abschluss zeigen Art und Titel des Vorgangs bzw. die Anlage statt einer Kennung, auch bei alten Buchungen.
- Der Wareneingang nennt, welches Teil nicht gebucht wurde und warum, ohne Meldung der Datenbank.
- Lehnt PDH das Löschen, Deaktivieren oder Bearbeiten eines Lagerorts ab, steht der Grund als Text da statt als HTML; die klassische Lagerseite lud danach neu, und die Meldung war weg.
- Ein Handscanner mit zwei Enter oder eine gehaltene Enter-Taste reservierte sofort 1 Stück.
- Konnte der Assistent die reservierten Teile nicht laden, stand dort „Noch kein Material reserviert“.
- Erledigte Aufgaben zeigen die verwendeten Teile auch dann, wenn nichts mehr reserviert ist.
- Meldungen auf den Lagerseiten beginnen mit einem großen Buchstaben.
- Antwortete der Server beim Reservieren nicht rechtzeitig, reservierte ein erneuter Klick mit derselben Auswahl doppelt.
- „Zurückbuchen“ und „Verbraucht“ beim Ersatzteil nennen bei abgelaufener Anmeldung oder einer Störung des Servers den Grund, und die Tasten stehen nur noch da, wo es geht – auch nach dem Lagerort.
- Die Zeitbuchungen ließen sich nicht öffnen, wenn eine Buchung keine Beschreibung hat.
- Hat inzwischen jemand anders die Anlage eines Teils geändert, überschreibt das Speichern über die Schnittstelle sie nicht mehr, sondern antwortet mit 409.
- KI-Vorschlag: Die Seite neu zu laden, nachdem man auf „Übernehmen“ oder „Verwerfen“ geklickt hat, führt wieder zum Vorschlag statt zu einem Fehler.

### Sicherheit
- Die Lager-Schnittstelle (`/api/v1/inventory`, `/api/v1/storage`) las jeder angemeldete Benutzer mit Preisen, Beständen und Bewegungen. Jetzt braucht es ein Lager-Recht, und es gilt die Abteilung wie auf den Lagerseiten.
- Eine Reservierung lässt sich nur noch an dem Vorgang entfernen, zu dem sie gehört, und Material nur aus erlaubten Lagerorten nehmen.
- Zurückbuchen und Verbrauchen einer Reservierung an einer Anlage braucht das Recht zum Buchen in der Abteilung der Anlage; bisher genügte es in irgendeiner. Am Terminal gelten dafür Schalter und Karte wie beim Buchen.
- Eine Reservierung an einem Vorgang als verbraucht zu buchen folgt derselben Regel wie das Reservieren; bisher ging es auch an Vorgängen anderer Abteilungen und für Betrachter.
- Copilot und KI-Zugang zeigen Ersatzteile, Bestände und Lagerorte nur noch aus den Abteilungen, in denen man das Lager sehen darf.
- Titel, Verweis und Notiz eines Vorgangs stehen bei Lagerbewegungen, am Ersatzteil, am Lagerort, im Export und an der Schnittstelle nur, wenn man den Vorgang sehen darf; die Suche findet die Buchung sonst nicht darüber. Gibt es den Vorgang einer Rückbuchung nicht mehr, steht ihre Notiz nur bei der eigenen Buchung.
- Die Anlage eines Teils über die Schnittstelle zu setzen oder zu entfernen prüft dieselben Rechte wie die Stammdaten.
- Ablehnungen beim Löschen, Deaktivieren, Bearbeiten und Verschieben eines Lagerorts nennen keine Lagerorte und Teile anderer Abteilungen, und Meldungen rund um Lager, Material und Abschluss zeigen keine Texte der Datenbank.
- Beim Fertigmelden am Leitstand und am Anlagenterminal bleibt nach dem Schließen nichts von der Materialauswahl für die nächste Person stehen.

## [0.82.105] – 2026-12-04

### Neu
- KI-Vorschlag für die Zuordnungsliste eines Abgleichs: Das KI-Werkzeug schlägt vor, welche Nummern des Fremdsystems künftig auf welche Anlage, Kategorie oder welchen Grund zeigen und welche Unteranlagen dafür fehlen. Die Seite „KI-Vorschlag“ zeigt alles als „Bisher → Neu“, einzelne Zeilen lassen sich abwählen, und „Übernehmen“ legt die Anlagen an und ändert die Nummern mit einem Klick – alles zusammen oder gar nicht.
- Was jemand seit dem Vorschlag geändert hat, überschreibt PDH nicht ungefragt; eine inzwischen angelegte Anlage wird verwendet statt doppelt angelegt, und die Zuständigkeit an Kategorien bleibt.

### Geändert
- Reiter „Vorgänge“ an der Anlage: Alle Vorgänge sind erreichbar, auch tausende archivierte. Oben steht, wie viele zur gewählten Filterung offen, erledigt und archiviert sind, unten kommen mit „Weitere laden“ je 200 dazu; vorher endete die Liste nach den neuesten 200.

### Behoben
- Im Handbuch zerfielen viele „So geht's“-Kästen, weil jedes fette Wort eine eigene Zeile bekam; der Text darin hat jetzt überall dieselbe Größe, und lange Befehle machen die Seite am Handy nicht mehr seitlich verschiebbar.
- Der Änderungshinweis beim Archivieren und Zurückholen nannte zusätzlich „weitere Angaben geändert“, obwohl sonst nichts geändert war.

### Sicherheit
- Übernehmen darf nur, wer „Abgleich einrichten“ am Profil hat; jede Anlage braucht dazu „Infrastruktur bearbeiten“ in ihrer Abteilung, neue Anlagen am übergeordneten Element. Anlagen anderer Abteilungen nennt die Seite nicht.
- Wer einen KI-Vorschlag gemacht hat, aber kein Recht (mehr) am Profil hat, sieht nur den Vorschlag, nicht die jetzigen Zuordnungen.

## [0.82.104] – 2026-12-04

### Geändert
- „Auf alle bisherigen Importe anwenden“ berichtigt auch automatisch archivierte Vorgänge, samt Umwandeln der Art, Anlage, Kategorie, Zuständigkeit, Priorität, Enddatum und Kommentaren: Was erledigt bleibt, steht danach wieder im Archiv, was dadurch wieder offen ist, kommt heraus; die Vorschau nennt, wie viele es sind. Von Hand Archiviertes bleibt unverändert und steht in der Ergebnisliste.
- Die Tage bis zum Archivieren zählen ab dem Tag, an dem ein Vorgang im PDH erledigt wurde, wenn dieser nach dem Abschlussdatum liegt (Meldungen aus dem Abgleich außer der Historie, nachgetragene Rüstzeiten und Stillstände); Abschlussdatum und Auswertungen bleiben, wie sie sind.

### Behoben
- Aus dem Abgleich übernommene Vorgänge gingen oft schon in der ersten Nacht ins Archiv statt nach den eingestellten Tagen. Nach dem Update stehen die zu früh archivierten wieder unter „Erledigt“, bis die Tage seit der Übernahme um sind; von Hand Archiviertes und Historie (im Fremdsystem vor dem Scharfschalten des Profils beendet) bleiben im Archiv.
- Ein Stillstandsgrund, Rüstgrund oder eine Kategorie als Name – auch als Vorgabewert im Abgleich-Profil – ließ die Zeile bei jedem Lauf mit einer Datenbankmeldung scheitern. Ein im PDH eindeutiger Name gilt jetzt, sonst kommt die Meldung ohne diese Angabe und der Lauf nennt sie; unbekannte Vorgabewerte meldet PDH schon beim Speichern.
- Von Hand gesetzte Anlagen und Kategorien an übernommenen Meldungen gingen verloren, wenn die Nummer des Fremdsystems nicht oder erst später zugeordnet war oder die Meldung in Rüstzeit, Ordnung & Sauberkeit oder Stillstand umgewandelt wurde.
- Ordnet man ein Feld erstmals zu, überschreibt der Abgleich Lösung, Ursache, Ende, Termin und Status nicht mehr, wenn sie laut Verlauf eine Person gesetzt hat.
- Ist nur „Anlagenteil“ zugeordnet, berichtigt „Auf alle bisherigen Importe anwenden“ jetzt auch die Anlage, und die Vorgabe für „Anlage“ gilt bei leerer Spalte.
- Ändert sich nach der Vorschau eine Zuordnungsliste, verlangt PDH vor „Jetzt anwenden“ eine neue Vorschau.
- Änderten sich die Regeln, bevor eine vorgemerkte Meldung angelegt war, suchte der Abgleich den Vorgang danach in der falschen Art und meldete „Datensatz im PDH nicht mehr vorhanden“. Betroffene Verknüpfungen stellt das Update richtig, sie werden beim nächsten Lauf wieder abgeglichen.
- War „Beendet am“ falsch zugeordnet, ließen sich die dadurch geschlossenen Vorgänge nicht mehr berichtigen. Zuordnung ändern oder entfernen und „Auf alle bisherigen Importe anwenden“ öffnet sie jetzt wieder, außer das Fremdsystem meldet sie als erledigt.
- Änderte sich eine Meldung im Fremdsystem, während der Vorgang im Archiv lag, ging diese Änderung verloren; sie wird jetzt beim rückwirkenden Anwenden oder nach dem Zurückholen nachgeholt.
- Die Vorschau zu „Auf alle bisherigen Importe anwenden“ zählt genau das, was die Ausführung ändert, auch wieder geöffnete Vorgänge und Zeilen mit Fehler; scheitert eine Zeile, bleibt der Vorgang ganz, wie er war.

## [0.82.103] – 2026-12-03

### Neu
- Seite „Umbuchen“ (Bereich Material, Menüband des Lagers): mehrere Teile auf einmal von einem Lagerort an einen anderen – gesucht oder gescannt, ganz oder gar nicht gebucht; auch am Anlagenterminal, wenn dort „Material buchen“ eingeschaltet ist.
- Seite „Inventur“ (Bereich Material, Menüband des Lagers): einen Lagerort samt Unterorten auch zu mehreren zählen, scannen, fehlende Teile ergänzen und die Differenzen zusammen buchen; was andere inzwischen gezählt haben, überschreibt die Seite nie ungefragt.
- Die Zählliste zeigt, wie viel an einem Lagerort reserviert ist – das ist schon abgebucht und wird nicht mitgezählt.

### Geändert
- Eine Inventur zu buchen verlangt zusätzlich das Recht „Bestandskorrekturen und sonstige Buchungen“; anlegen, zählen und abbrechen geht weiter mit dem Buchungsrecht.
- Umbuchen über die Schnittstelle bucht am Ziel gleich zu, verlangt einen Ziel-Lagerort und das Buchungsrecht an beiden Lagerorten; das Korrektur-Recht allein reicht nicht mehr.
- In den Lagerbewegungen stehen beide Seiten einer Umbuchung unter „Umlagerung“, nicht unter „Zugang“.
- Am Anlagenterminal gibt es keine Inventur.

### Behoben
- Das Inventur-Fenster (seit 0.82.100) und das Buchen über die Schnittstelle (seit 0.82.97) lehnten jede Person mit „keine Berechtigung“ ab, auch Administratoren.
- Eine Umlagerung über die Schnittstelle buchte nur am alten Lagerort ab und nirgends zu.
- Eine Inventur konnte doppelt oder nur halb gebucht und nach dem Buchen noch weiter gezählt werden.
- Bestand direkt an einem Lagerort mit Unterorten fehlte in der Inventur.
- Eine gezählte Menge ohne Ersatzteil ging beim Buchen der Inventur still verloren; jetzt lehnt PDH das Buchen ab, bis ein Teil zugeordnet ist.
- Die Zählliste im Inventur-Fenster zeigte nach dem Anlegen „undefined“ statt der Namen von Lagerort und Teil.
- Wurde während einer Inventur reserviertes Material zurückgebucht (auch durch Löschen oder Verwerfen des Vorgangs), ging es beim Buchen der Inventur verloren; jetzt lehnt PDH das bis zum Ende der Inventur ab und nennt den Lagerort.
- Ein Lagerort, an dem oder unter dem eine Inventur läuft, lässt sich nicht mehr löschen, zum Löschen vormerken oder deaktivieren.
- Das Inventur-Fenster nennt jetzt den Grund, wenn ein gesperrtes Teil oder ein gesperrter Lagerplatz das Buchen verhindert.
- Kanban-Karten folgen jetzt auch dem Bestand, den eine Inventur gebucht hat.
- „Material buchen“ meldete bei kleinen Dezimalmengen (z. B. 0,1 und 0,2 bei Bestand 0,3) fälschlich „nicht genug Bestand“.
- Nach einer abgelehnten Buchung kommt eine lange Notiz wieder ganz zurück statt abgeschnitten.
- Der Reiter „Vorgänge“ einer Anlage ist am Handy ganz zu sehen, die Angaben stehen untereinander.
- Das Handbuch nannte eine Taste „Archivieren“, die es nicht mehr gibt.

### Sicherheit
- Inventuren mit Lagerorten anderer Abteilungen lassen sich über die Schnittstelle nicht mehr lesen, und Namen fremder Lagerorte erscheinen dort nicht.
- Liegt an einem Lagerort ohne Abteilung ein Teil einer anderen Abteilung, zeigt die Zählliste es ohne Namen, Nummer und EAN; zählen geht trotzdem.

## [0.82.102] – 2026-12-02

### Neu
- An jeder Anlage zeigt der Reiter „Vorgänge“ offene, erledigte und archivierte Vorgänge (filterbar, mit Unteranlagen); es erscheinen nur Arten, die du ansehen darfst.
- Archivierte Vorgänge stehen weiter sichtbar in den Listen (Filter „Archiv“) und im Baum unter ihrer Anlage; „Erledigt“ ist ein eigener Filter.
- „Aus dem Archiv zurückholen“ mit Grund: wahlweise erledigt lassen und nachbearbeiten oder wieder öffnen; der Grund steht im Verlauf.
- Die Tage bis zur automatischen Archivierung stellst du je Art ein (Vorgabe 10, 0 = nie); für Stillstände auch in der Karte „Stillstandsgründe“ unter Infrastruktur.

### Geändert
- Erledigtes wird erst nach der eingestellten Zahl von Tagen archiviert und bleibt bis dahin bearbeitbar; archiviert wird jede Nacht um 02:30.
- Tickets, Störungen und Aufgaben, die vor dem Update erledigt wurden, sind schon archiviert und damit schreibgeschützt; zum Nachtragen holst du sie aus dem Archiv zurück.
- Wartungsaufträge, Rüstzeiten und Stillstände archiviert der erste nächtliche Lauf nach dem Update, wenn ihr Abschluss bzw. Ende länger als die eingestellten Tage zurückliegt.
- Der Abgleich übernimmt an archivierten Vorgängen keine Änderungen aus dem Fremdsystem mehr (er öffnet sie nicht wieder und leert kein „Beendet am“), sondern schreibt einen Vermerk in den Verlauf – auch bei einem archivierten Stillstand einer Störmeldung.
- Den Abschluss-Assistenten eines archivierten Vorgangs kannst du ansehen; abschließen geht erst nach dem Zurückholen.
- „Erledigt lassen, nur nachbearbeiten“ schreibt nur den Grund in den Verlauf, ohne Statuswechsel; die Statusauswahl erscheint nur bei „Wieder öffnen“.
- Archiviertes ist schreibgeschützt und zählt weiter in allen Auswertungen und Zeitsummen; Zeitbuchungen lassen sich mit Grund korrigieren, Material kann bis 90 Tage nach dem Abschluss zurückgegeben werden.
- Die Kennzahl „Erledigt <Jahr>“ führt ins Archiv.
- Die Schnittstellen /api/v1/faults und /api/v1/tickets liefern ohne status nur offene Vorgänge, mit status=done die erledigten und mit status=archive die archivierten.

### Sicherheit
- Checklisten, Zuweisen, Planer und das Verschieben auf dem Board prüfen die Abteilung des Vorgangs: Vorgänge einer fremden Abteilung, an denen du nicht beteiligt bist, lassen sich dort nicht mehr ändern.
- Neue Rechte „aus dem Archiv zurückholen“ je Art (Tickets, Störungen, Aufgaben, Wartung, Rüstzeiten, Stillstände), vergeben an Administrator und Manager.

## [0.82.101] – 2026-12-02

### Neu
- Der Abgleich legt aus einer Tabelle nach einer Regel-Liste Störmeldungen, Tickets, Rüstzeiten, Ordnung & Sauberkeit oder Stillstände an – je Zeile die erste passende Regel; fehlen Anlage, Beginn oder Rüstgrund, meldet der Lauf die Zeile als Fehler und versucht sie beim nächsten Mal erneut.
- Ordnung & Sauberkeit ist eine eigene Zeitart: Sie zählt nicht als Rüsten, hat keine Grund-Auswahl und löst keine Überschreitung aus.
- „Beendet am“ schließt einen Vorgang mit dem Datum des Fremdsystems; solange es gesetzt ist, öffnet ein offener Status im Fremdsystem ihn nicht wieder, wird das Datum geleert, öffnet er wieder.
- „Auf alle bisherigen Importe anwenden“ stellt schon übernommene Vorgänge still auf die neuen Regeln um, mit Vorschau, Fortschrittsbalken und Eintrag im Protokoll; Angaben, die es in der neuen Art nicht gibt, stehen als Vermerk am Vorgang.
- Kategorien und Zuordnungslisten im Abgleich legen fest, wer zuständig ist; ausgeschiedene Zuständige lassen sich ersetzen.
- Kommentare aus dem Fremdsystem werden per Regel zu Kommentar, Maßnahme oder Ursache.
- In der Rüstzeit-Auswertung wählst du bei „Art“ zwischen Rüsten und Ordnung & Sauberkeit und siehst die einzelnen Zeiten.

### Geändert
- Das Ziel je Zeile lässt sich auch ändern, wenn schon Verknüpfungen bestehen.
- Alte Adressen umgestellter Vorgänge leiten auf den neuen Vorgang weiter, wenn du ihn sehen darfst.
- Beim Umstellen entfallen noch nicht gesendete Änderungshinweise des alten Vorgangs.
- Rüstzeiten aus dem Abgleich zeigen keine Überschreitung der Höchstdauer und lösen keine „Störung durch Rüsten“ aus – das Fremdsystem führt sie.
- Nach dem Update kommen Kommentare aus dem Fremdsystem erstmals herein; ältere kommen still, ohne Benachrichtigung.
- Das Vorgangsbrett Rüstzeiten zeigt die Herkunft (Easy-Modus, Terminal, Abgleich) als Schild.
- Die Kommentare haben im Abgleich-Profil einen eigenen Schritt.
- Vorlagen mit Zuständigkeit lassen sich auf Versionen vor 0.82.101 nicht einspielen.

### Behoben
- Kommentare aus dem Fremdsystem wurden seit 0.82.74 nie übernommen.
- Bei „je nach Regel“ standen Verlaufseinträge und Änderungen fürs Fremdsystem teils unter der falschen Vorgangsart.
- Ist eine Nachschlagetabelle nicht lesbar, sagt die Vorschau das jetzt, statt still leere Texte zu zeigen.

### Sicherheit
- Zuständige an Kategorien lassen sich nur aus Abteilungen wählen, in denen man Tickets oder Störmeldungen bearbeiten darf.

## [0.82.100] – 2026-12-02

### Neu
- Neue Oberfläche: Ersatzteile, Lager und Lagerbewegungen zeigen links den Lagerortbaum; ein Teil an mehreren Orten steht an jedem Ort.
- Ein Klick auf ein Ersatzteil klappt eine Kurzansicht auf – Bestand je Ort, Mindestbestand, reserviert, Lieferant und die letzten Bewegungen.
- Menüband „Lager“ mit Neu, Buchen, Ersatzteil, Lagerort, Ansichten und Liste; eine graue Taste nennt im Hinweis, warum sie nicht geht.
- Lagerorte bekommen eine Abteilung, die Unterorte erben; ein Ersatzteil gilt dort, wo es liegt.
- Die Ersatzteilliste lässt sich exportieren, die Spalten sind wählbar.
- Lagerbewegungen siehst du auch dann, wenn nur der Lagerort der Buchung in deiner Abteilung liegt.

### Geändert
- Lagerorte ordnest du in der neuen Oberfläche direkt im Baum per Ziehen.
- Ein neuer oberster Lagerort bekommt eine Abteilung; das Recht „Lager anlegen“ in dieser Abteilung genügt, ohne Abteilung braucht es das Recht in allen Abteilungen.
- Das Feld „Abteilung“ steht auch in der klassischen Oberfläche – im Formular des Lagerorts, bei „Neuer Lagerort“ und in der Übersichtszeile; sonst sieht sie aus wie bisher.
- „Material buchen“ und die Lagerseiten haben in der neuen Oberfläche keine zweite Überschrift mehr.
- Die Lagerort-Auswahl der klassischen Lagerbewegungen zeigt nur noch Lagerorte, die du sehen darfst.
- Die Startseiten-Widgets „Nachbestellen“ und „Bestellliste“ zeigen nur noch Teile aus deinen Abteilungen.
- Im Lagerortbaum hat der Teilename Vorrang vor Nummer und Menge; das Schild „Ohne Lieferant“ steht nicht mehr am Eintrag (die Auswahl oben im Baum bleibt).
- Ist ein Lagerort gewählt, ist „Material buchen“ im Menüband nur frei, wenn du dort buchen darfst.

### Sicherheit
- Ersatzteile und Lagerorte zeigt das PDH nur noch dort, wo du ein Lager-Recht in ihrer Abteilung hast; gebucht wird mit dem Recht in der Abteilung des Lagerorts.
- Die Seite eines Lagerorts zeigt nur die Teile und Bewegungen, die du sehen darfst; die Historie eines Ersatzteils sieht nur, wer das Teil sehen darf.
- Etiketten und die Suche mit Strg+K beachten die Abteilungen der Lagerorte.
- Die Inventur prüft Recht und Abteilung der Lagerorte; beim Buchen gilt für jedes Teil dieselbe Regel wie beim einzelnen Buchen.
- Wer Lager-Rechte nur in einer Abteilung hat, sieht Ersatzteile nicht mehr, deren Anlage zu einer anderen Abteilung gehört.
- Lagerorte über die Schnittstelle anlegen prüft die Abteilung: ein Unterort braucht „Lager anlegen“ in der Abteilung des Oberorts, ein oberster Lagerort das Recht in allen Abteilungen.
- Eine Kopie ganz oben (ohne Abteilung) und das Entfernen der Anlage eines Teils, das danach für alle sichtbar wäre, gehen nur mit dem Recht in allen Abteilungen.
- Fehlermeldungen beim Bearbeiten eines Lagerorts nennen keine Lagerorte anderer Abteilungen mehr.

## [0.82.99] – 2026-12-02

### Neu
- Neue Oberfläche: Ein Klick auf einen Vorgang in der Liste oder im Baum klappt unter seiner Zeile eine Kurzansicht auf – Status, Anlage, Zuständig, Termin, Beschreibung und die letzten Maßnahmen.
- Die Knöpfe für den aufgeklappten Vorgang stehen im Menüband (Gruppe Bearbeiten); neu ist dort „Öffnen“ für die volle Detailseite, ebenso per Doppelklick auf die Zeile.

### Geändert
- Ein Vorgang im Baum öffnet nicht mehr die Detailseite, sondern die Liste mit seiner aufgeklappten Kurzansicht; die Adresse merkt sich die Zeile.
- Bearbeiten, Zuweisen, Drucken und die Reiter im Menüband öffnen bei einem aufgeklappten Vorgang die passende Stelle der Detailseite.

### Sicherheit
- Ersatzteilliste, Ersatzteil-Seite und die Seite Lager prüfen jetzt am Server, ob man eines der Lager-Rechte hat; bisher blendete nur das Menü sie aus.
- Die Vorschau einer Rüstzeit in der Liste zeigt sich nur noch mit dem Recht „Rüstzeiten: ansehen“ in deren Abteilung – wie die Detailseite.

## [0.82.98] – 2026-12-02

### Neu
- Neue Oberfläche: Störungen, Tickets, Aufgaben, Wartung und Rüstzeiten zeigen links den Anlagenbaum mit den offenen Vorgängen und in der Mitte die Liste oder den gewählten Vorgang.
- Im Baum wählst du oben die Ansicht (z. B. Alle offenen, Meine, Überfällig), jeder Knoten zählt seine Vorgänge, und mit der Tastatur geht es wie im Explorer.
- Unter Ansicht › Baum wählst du „Vollständig“ oder „Nur Anlagen“; das PDH merkt sich die Wahl für dich auf allen Geräten.
- Die Funktionen des Vorgangs stehen im Menüband in den Gruppen Neu, Bearbeiten, Vorgang und Ansichten – jede Taste ist immer da, eine graue nennt im Hinweis, warum sie nicht geht (z. B. das fehlende Recht samt Abteilung).
- Die Reiter eines Vorgangs öffnest du im Menüband oder über die Auswahl „Reiter“ über dem Vorgang.
- Rechts im Menüband steht ein Suchfeld (Strg+K, am Handy die Lupe); es findet jetzt auch Ersatzteile nach Name, Teilenummer und Herstellernummer.
- Die Vorgangsliste hat im Menüband die Gruppe Liste: Spalten wählen, Drucken und Export als CSV-Datei mit genau den sichtbaren Vorgängen.
- Die Breite des Baums lässt sich ziehen, am Tablet lässt er sich einklappen, am Handy sind Baum und Vorgang eigene Seiten mit „Zurück“.

### Geändert
- In der neuen Oberfläche öffnen die Vorgangsseiten immer mit der Liste; Dashboard, Board und Regeln stehen im Menüband unter Ansichten.
- Keine doppelte Überschrift mehr auf den Vorgangsseiten der neuen Oberfläche.
- Die klassische Oberfläche bleibt unverändert.

## [0.82.97] – 2026-12-01

### Neu
- Neue Seite „Material buchen“ unter Material (auch im Schnellstart und im Menüband): Entnahme, Zugang, Reservierung, Rückgabe und Korrektur an einer Stelle, mehrere Teile auf einmal – per Scan oder Suche, je Zeile mit Lagerort und Bestand; alle Zeilen werden zusammen gebucht oder gar nicht.
- Vor dem Buchen warnt die Seite, wenn ein Lagerort leer wird, und lässt nicht mehr entnehmen als vorhanden.
- Rückgabe: Nicht verbrauchte Teile lassen sich auf einen Vorgang zurückbuchen, auch bis 90 Tage nach dessen Abschluss.
- Anlagenterminal: neue Kachel „Material buchen“ (Schalter je Terminal, Grundwert aus). Es gilt das Recht des Terminals, als Buchender steht die Person mit der Karte.

### Geändert
- Etiketten-QR-Code, Kanban-Karte, Ersatzteilliste und Teil öffnen jetzt „Material buchen“; der Buchungsdialog der Ersatzteilliste und das Buchungsformular im Teil entfallen. Gedruckte Etiketten funktionieren weiter und behalten ihren Lagerplatz.
- Die Art „Sonstiges“ ist in der Korrektur aufgegangen (mit Gründen wie Ausschuss oder Fund).
- Die Rolle „Terminal“ darf Material buchen (Ersatzteile ein-/ausbuchen und reservieren) – nur mit eingeschaltetem Schalter und, bei „Nur mit Karte“, mit Karte.
- Wer bisher mit „Lager bearbeiten“ buchen durfte, bekommt das Recht „Ersatzteile ein-/ausbuchen und reservieren“ in derselben Abteilung dazu.
- Rückgaben und Rückbuchungen zählen im Vorgang und im Wartungsprotokoll als Gegenbuchung, nicht mehr als zusätzlicher Verbrauch.
- Ein eindeutiger Barcode-Treffer und „Buchen“ in der Bauteil-Erkennung öffnen „Material buchen“ (ohne Buchungsrecht wie bisher das Teil).
- Beim Scannen bleibt der gescannte Lagerplatz stehen (ist dort nichts, meldet die Zeile das), ein schneller zweiter Scan überschreibt keine Menge, und nach einer abgelehnten Buchung wird der Bestand frisch geladen.

### Sicherheit
- Buchen verlangt das Recht „Ersatzteile ein-/ausbuchen und reservieren“ (bisher reichte auch „Lager bearbeiten“) und prüft es je Abteilung – für das Teil und für den Vorgang oder die Anlage, auf die gebucht wird.
- Die Schnittstelle POST /api/v1/inventory/book verlangt für Korrektur, Inventur und Umlagerung zusätzlich das Korrektur-Recht, prüft die Abteilung je Teil und Bezug, lässt bei einer Entnahme keinen Minusbestand und keine ungültigen Mengen mehr zu und nimmt keine Buchungen von Terminals an.
- Eine Inventur kann nicht mehr mitten in eine laufende Buchung hinein starten; Buchungen in einem Lagerort mit laufender Inventur werden sicher abgewiesen.
- Ein doppelt abgeschicktes Buchungsformular bucht auch nach einem Neustart oder Serverwechsel nur einmal.
- Am Terminal mit „Nur mit Karte“ zeigt die Teilesuche ohne Karte keine Teile und Bestände; eine vorbelegte Anlage erscheint nur mit Recht für ihre Abteilung.

## [0.82.96] – 2026-12-01

### Neu
- Neue Seite „Lagerbewegungen“ unter Material: jede Buchung im Lager mit Teil, Menge, Bestand, Lagerort, Anlage, Vorgang und Person – mit Reitern nach Art, Zeitraum, Suche und Filtern nach Lagerort, Anlage (jeweils mit Unterorten), Vorgang und Person.
- Lagerbewegungen und Zeitbuchungen sind nach Anlage gruppiert (Reihenfolge des Anlagenbaums), zeigen eine Buchung im Detail daneben und lassen sich als CSV exportieren, drucken und in den Spalten anpassen.
- Zeitbuchungen: freier Zeitraum von–bis mit Schnellwahl, Filter nach Person, Team, Abteilung, Anlage mit Unteranlagen, Ziel, Kostenstelle, Tätigkeit und Herkunft, Reiter „Läuft“, „Unbestätigt“ und „Vergessen“ sowie Summen je Anlage und je Person.
- Im Reiter „Vergessen“ steht vergessene Arbeit vom Terminal; „Prüfen und korrigieren“ führt direkt zu „Anwesenheit & Arbeitszeit“.

### Geändert
- Der Menüeintrag „Zeiterfassung“ heißt jetzt „Zeitbuchungen“.
- In der neuen Oberfläche stehen Exportieren, Drucken, Spalten und Gruppieren der Listen im Menüband – genau die Tasten, die der Seitenaufbau für Listen vorsieht.

### Sicherheit
- Wer „Zeiten aller sehen“ nur in einer Abteilung hat, sieht in der Liste der Zeitbuchungen nur noch die Zeiten dieser Abteilung und ihrer Unterabteilungen (bisher alle).

## [0.82.95] – 2026-11-30

### Neu

- Neue Seite „Seitenaufbau“ unter Verwaltung (auch Ansicht → Oberfläche im Menüband): Sie zeigt die zehn Seitenvorlagen mit Zweck und Tasten und alle Seiten, die sie nutzen, samt Bereich.

### Geändert

- Jede Seite gehört jetzt ausdrücklich zu genau einer Seitenvorlage, auch Detail-, Druck- und Aktionsseiten; der Hinweis über dem Seitentitel nennt sie auch dort.

### Sicherheit

- Der alte, ungenutzte Buchungsweg für Ersatzteile ist entfernt – er prüfte die Abteilung nicht.

## [0.82.94] – 2026-11-30

### Neu

- Zugangsschlüssel für den KI-Zugang (MCP) haben jetzt eine Art: „nur lesen“ (Standard) oder „lesen und schreiben“; vorhandene Schlüssel bleiben „nur lesen“, die Liste zeigt die Art.
- Der KI-Zugang hilft bei Import und Export: Er liest Verbindungen, Zuordnungen und Quellwerte, holt Vorschläge und legt mit einem Schreib-Schlüssel Zuordnungen direkt an – ändern oder löschen kann er nichts.
- Der KI-Zugang kann Fremddatenbanken lesen (Tabellen, Aufbau, Beispielzeilen, Werte einer Spalte); freie Leseabfragen gehen nur über eine Anmeldung, die nur lesen darf.
- Abgleich-Profile lassen sich mit „Als Vorlage speichern“ sichern und beim Anlegen eines neuen Profils unter „Vorlage“ wiederverwenden; Vorlagen einer gelöschten Abteilung löscht das PDH mit.
- Der KI-Zugang kann Abgleich-Entwürfe anlegen, Zuordnungen vorschlagen, Trockenlauf und Schreibversuch starten und um Freigabe bitten – scharf schaltet immer eine Person im PDH.
- Bittet der KI-Zugang um Freigabe, steht am Profil im Schritt Test „Freigabe angefragt“, und alle mit „Abgleich: scharf schalten“ in der Abteilung bekommen eine Nachricht mit Link.
- Der KI-Zugang kann Feldsätze für Anlagen vorschlagen, benannt nach dem Fremdsystem; angelegt werden sie erst, wenn jemand mit „Feldsätze verwalten“ den Vorschlag auf der Seite „KI-Vorschlag“ bestätigt.
- Der KI-Zugang kann Feldwerte an Anlagen setzen – mit dem Recht „Infrastruktur bearbeiten“ an der Anlage; jede Änderung steht im Verlauf der Anlage.
- Feldsätze eines Fremdsystems zeigen an der Anlage die Zeile „Felder aus …“ mit dem Namen des Systems.
- Wer „alle Zugangsschlüssel sehen und zurückziehen“ darf, sieht auf der Seite KI-Zugang (MCP) das Protokoll der schreibenden Aufrufe und der Abfragen an Fremddatenbanken (die letzten 200 Einträge).

### Geändert

- Neue Rechte in der Gruppe „KI-Zugang“: „Zuordnungen und Abgleich-Entwürfe anlegen und testen“ und „Fremddatenbanken lesen – Daten gehen an den KI-Anbieter“; sie liegen bei den Rollen, die Rollen überall verwalten dürfen.
- Frei geschriebene Abfragen (Verbindungsseite, KI-Zugang): Bei MySQL ist kein Backslash und kein „/*! … */“ mehr erlaubt; Spaltennamen wie Begin, Commit, Save, Enable oder sp_… müssen in Klammern oder Anführungszeichen stehen (z. B. [Enable]) – sonst lehnt das PDH die Abfrage beim Speichern und beim Ausführen ab.

### Behoben

- Leitstand und Infobildschirm-Folien mit Kennzahlen hängen nicht mehr, wenn es sehr viele Anlagen gibt (ab rund 300 suchte die Farbvergabe endlos).
- Eine Abgleich-Vorlage anwenden speichert alles oder nichts – scheitert ein Schritt, bleibt das Profil wie vorher.
- Ein Profil, das eine Person inzwischen scharf geschaltet hat, ändert der KI-Zugang nicht mehr.
- Beginnt beim Anlegen von Zuordnungen über den KI-Zugang eine Wartung, hört das PDH sofort auf und meldet, welche Zeilen schon angelegt sind.

### Sicherheit

- Schreibende KI-Werkzeuge gehen nur mit einem Schreib-Schlüssel und dem eigenen Recht, mit eigenem Takt (10 je Minute, 20 an Fremddatenbanken), mit Protokoll und nie am Spiegel oder während einer Wartung.
- Zuordnungen über den KI-Zugang prüfen Recht und Abteilung je Anlage, Kennwörter der Verbindungen werden in allen Antworten geschwärzt (auch mit Sonderzeichen und an der Kürzungsgrenze langer Antworten), und direktes Lesen am Gerät ist begrenzt.
- Frei geschriebene Abfragen werden jetzt so geprüft, wie die Datenbank sie liest: Bei SQL Server ließen sich vorher hinter Hochkommas in Namen oder „--“ in Texten weitere Befehle verstecken, ebenso in verschachtelten Kommentaren und in der MariaDB-Form „/*M! … */“ – das gilt auch für Abfragen der Verbindungsseiten.
- Schreibversuche an Tabellen mit Auslösern (Trigger) startet der KI-Zugang nie selbst, und scharf geschaltet wird nur auf der Bestätigungsseite im PDH.
- Die älteren KI-Werkzeuge für Messwerte und Anlagenübersicht (import_values, asset_overview) zeigen Werte nur noch aus Abteilungen, in denen die Person „Import ansehen“ oder „Export ansehen“ hat.
- Ergebnisse von Abfragen an Fremddatenbanken werden nicht im Protokoll des KI-Zugangs gespeichert.
- Frei geschriebene Abfragen des KI-Zugangs gehen bei MySQL nur mit einer Anmeldung, die nur SELECT und SHOW VIEW hat; bei SQL Server und MySQL dürfen sie keine anderen Datenbanken desselben Servers nennen. Ob die Anmeldung nur lesen darf, prüft der KI-Zugang bei jeder freien Abfrage neu.
- Sichten liest der KI-Zugang nur, wenn die Anmeldung ihre Definition sehen darf (SQL Server „VIEW DEFINITION“, MySQL „SHOW VIEW“) und die Sicht keine Kennwort-, Token- oder PIN-Spalte ausgibt; gesperrt sind auch Sichten, die mit „*“ Spalten umbenennen oder „*“ über eine Tabelle mit solcher Spalte lesen.
- Kennwort-, Token- und PIN-Spalten erkennt der KI-Zugang unabhängig von der Schreibweise (z. B. „UserPin“, „USERPIN“, mit Akzenten oder in voller Zeichenbreite); Objekte aus einer anderen Datenbank oder einem anderen Schema mit gleichem Namen gelten als nicht lesbar; Abfragen und Sichten dürfen nur Tabellen und Sichten lesen, die die Anmeldung sieht – Funktionen als Quelle und Sichten über unsichtbare Objekte sind gesperrt, Binärwerte erscheinen nur als „(Binärwert, N Byte)“.
- Eine Kennung in Großbuchstaben umgeht die Prüfung auf „Import ansehen“ beim Anlegen von Export-Zuordnungen nicht mehr, und Messwerte werden vor dem Kürzen geschwärzt.
- Ändert jemand ein Abgleich-Profil, während der KI-Zugang einen Entwurf oder Zuordnungsvorschläge speichert (Abteilung, Zuordnungen), speichert der KI-Zugang nichts und meldet „inzwischen geändert“; Fehler in einer fremden Vorlage verraten ihren Namen nicht, und zu große Vorlagen werden schon beim Speichern abgelehnt.
- Das Protokoll des KI-Zugangs speichert nur die bekannten Angaben eines Werkzeugs, Werte nur als Art und Länge; Filterbedingungen und Fehlermeldungen von Fremddatenbanken stehen weder dort noch im Server-Protokoll.
- Eine request_id des KI-Zugangs gilt je Werkzeug nur einmal: Ein fehlgeschlagener oder unklar beendeter Auftrag läuft damit nie ein zweites Mal, damit nichts doppelt geschrieben wird.
- Die Abgleich-Werkzeuge des KI-Zugangs, die die Fremddatenbank öffnen (Entwurf, Vorschläge, Trockenlauf, Schreibversuch, Freigabe-Anfrage), brauchen zusätzlich „Fremddatenbanken lesen“; ohne das Recht zeigt der KI-Zugang bei Profilen und Vorlagen keine Werte aus der Fremddatenbank und keinen Lese-Filter, Fehler früherer Läufe nur als Anzahl.
- Eine Abgleich-Vorlage aus einem Profil braucht „Abgleich einrichten“ am Profil und liegt in dessen Abteilung – für andere oder alle Abteilungen nur mit dem Recht überall; das gilt auch für „Als Vorlage speichern“. Anwenden lässt sich die Vorlage einer Abteilung nur in Profilen genau dieser Abteilung, im PDH und über den KI-Zugang.
- Werte und Zählungen der Import/Export-Werkzeuge des KI-Zugangs kommen nur aus Abteilungen, in denen die Person das passende Ansehen-Recht hat; ein Export-Feld aus einem Importwert legt der KI-Zugang nur an, wenn die Person diesen Importwert sehen darf („Import ansehen“ an seiner Anlage).

## [0.82.93] – 2026-11-30

### Neu

- Board von Tickets, Störungen, Aufgaben und Wartung: Karten lassen sich per Ziehen in eine andere Spalte oder nach „Erledigt“ verschieben – am Touch-Bildschirm Karte kurz halten, dann ziehen.
- Mit dem Recht „Vorgänge auf dem Board ohne Abfrage verschieben“ wird die Karte sofort verschoben; dazu braucht es das Bearbeiten-Recht und für „Erledigt“ das Abschließen-Recht. Für dich wird je Verschieben 1 Stunde gebucht; läuft dein Timer für diesen Vorgang, wird er gestoppt. Nach „Erledigt“ wird der Vorgang mit einer Maßnahme abgeschlossen; reservierte Teile werden verbraucht, Material wird nicht abgefragt.
- Alarm-Tickets ohne Ursache und Wartungen mit offener Pflicht-Checkliste schließt das Board nicht ab – das geht im Assistenten.
- Mit dem Recht lassen sich mehrere Karten über die Kästchen auswählen und mit „Verschieben nach …“ auf einmal verschieben (höchstens 200). Beim Verschieben mehrerer Karten wird je Karte 1 Stunde gebucht. Was nicht geklappt hat, steht danach über dem Board in einer Liste – je Karte mit Titel und Grund.
- Lässt sich die Zeit nicht buchen, ist die Karte trotzdem verschoben – die Meldung sagt das, die Zeit bitte von Hand nachtragen.
- Ohne das Recht ziehst du nur eigene Vorgänge (dir oder deiner Gruppe zugewiesen, von dir verantwortet, bei Aufgaben auch als Mitwirkende/r). Dann öffnet der Fertigstellen-Assistent. Er fragt Text und Zeit ab – Zeit nur, wenn auf dem Vorgang noch keine erfasst ist. Wer dabei war, ist freiwillig. Material fragt er nur beim Ziehen nach „Erledigt“ ab. „Abbrechen“ legt die Karte zurück.
- Rüstzeiten lassen sich nicht ziehen; anstehende Wartungen stehen nicht auf dem Board, sondern in der Liste unter „Geplant“. Eine Karte, die du nicht ziehen darfst, nennt den Grund im Tooltip (andere Abteilung, nur eigene Vorgänge).

### Geändert

- Unter „Rollen & Rechte“ gibt es die neue Gruppe „Vorgänge“, ganz oben.

### Behoben
- Schlägt beim Abschließen die Buchung eines vorgemerkten Ersatzteils fehl, bleibt der Vorgang offen, und kein Teil geht verloren oder wird nur teilweise gebucht.
- Scheitert das Speichern im Fertigstellen-Assistenten, nimmt er die schon gebuchte Zeit zurück; erneutes Absenden bucht sie nur einmal, Mitwirkende werden erst danach benachrichtigt.
- Eine anstehende Wartung lässt sich auch über den Assistenten nicht in eine offene Spalte verschieben.
- Bricht beim Ziehen die Verbindung ab, lädt das Board den Stand vom Server neu, statt die Karte zurückzulegen.

- Während des Speicherns schließen Esc und „Abbrechen“ den Abschluss-Assistenten nicht mehr – sonst würde nur halb gespeichert.
- Wurde ein Vorgang gerade anderswo abgeschlossen (Board, anderer Server), schließen Abschluss-Assistent, Leitstand und Detailseite ihn nicht ein zweites Mal, sondern melden, dass er schon abgeschlossen bzw. inzwischen geändert ist – Lösung, Ursache und Historie bleiben unverändert.
- Werden Tickets, Störungen oder Aufgaben gleichzeitig an zwei Stellen abgeschlossen, wird jedes vorgemerkte Ersatzteil nur einmal aus dem Lager ausgebucht.
- Hat jemand den Vorgang verschoben, während der Assistent offen war, speichert „Verschieben“ nichts mehr (keine Zeit, kein Text) und meldet, dass die Seite neu zu laden ist; bisher wurde trotzdem gebucht.
- Ist nach dem Ziehen auf dem Board unklar, ob gespeichert wurde, meldet das Board das und lädt nach etwa 1,5 Sekunden den aktuellen Stand neu, statt gesperrt stehen zu bleiben.
- Wird der Assistent für einen anderen Vorgang geöffnet, solange der erste noch lädt, zeigt er nicht mehr Daten des ersten an.
- Eine verworfene Aufgabe lässt sich nicht mehr nachträglich über „Erledigen“, das Terminal oder die Schnittstelle abschließen.

### Sicherheit

- Neues Recht „Vorgänge auf dem Board ohne Abfrage verschieben (auch mehrere)“ (`work.board_move`) für Administrator und Manager, auch auf eine Abteilung begrenzbar; alle anderen verschieben nur eigene Vorgänge und nur über den Assistenten.
- Auch der Fertigstellen-Assistent verschiebt in eine andere offene Spalte nur mit diesem Recht oder bei eigenen Vorgängen – nicht zugewiesene Vorgänge zählen nicht als eigene.
- Verschieben ohne Assistent braucht zusätzlich das Bearbeiten-Recht des Vorgangs und nach „Erledigt“ das Abschließen-Recht des Bereichs, jeweils in der Abteilung des Vorgangs.

## [0.82.92] – 2026-11-30

### Neu

- Import-Zuordnungen: „Anlage ändern“ stellt die Anlage um, ohne die Zuordnung zu löschen.
- Import-Zuordnungen: Beim Umstellen der Anlage bleiben Quelle, letzter Wert und Bezüge in Formeln und Exporten erhalten.
- Projekte: Die Anlage lässt sich jetzt beim Anlegen und auf der Projektseite in der Karte „Anlage“ festlegen und ändern.

### Geändert

- Im Leitstand wählt „Neu anlegen“ die Anlage aus einem aufklappbaren Anlagenbaum mit Pfad – auch gleich benannte Anlagenteile sind unterscheidbar und am Touch-Bildschirm gut zu treffen.
- Der Filter „Anlage“ in Vorgangsliste, Board und Archiven von Vorgängen und Wartung wählt die Anlage aus dem Anlagenbaum mit Pfad und Suche.
- „Übergeordnet“ in der Infrastruktur (Hinzufügen, Sammelanlegen, Kopieren, Stammdaten) wird im Anlagenbaum gewählt; leer heißt oberste Ebene.
- Rundgang-Stationen werden im Anlagenbaum gewählt (auch Anlagenteile, mit Pfad) und lassen sich über den Stift „Anlage ändern“ nachträglich umhängen.
- Enter im Suchfeld des Anlagenbaums in Formularen und Filtern wählt den ersten Treffer und schickt das Formular nicht mehr ab.

### Behoben

- Ticket, Störung und Aufgabe: Eine im Reiter „Bearbeiten“ geänderte Anlage wird wieder gespeichert; vorher kam „Keine Änderungen“.
- Wartungsauftrag bearbeiten: Eine geänderte Anlage wird übernommen.
- Wartungsauftrag bearbeiten: Die Anlage ist Pflicht – das Leeren meldete vorher „Gespeichert“, ohne etwas zu ändern.
- Wartungsauftrag bearbeiten: Die Kostenstelle bleibt beim Speichern erhalten.
- Zeiterfassung: Im Fenster „Eintrag bearbeiten“ lässt sich die Anlage einer Buchung jetzt ändern, und Fehler werden im Fenster angezeigt.
- Zeiterfassung: Zeiten, Text, Anlage und Tätigkeit einer Buchung werden zusammen oder gar nicht gespeichert.
- Zeiterfassung: Lehnt der Server das Löschen ab, bleibt die Zeile stehen und der Grund erscheint.
- Infrastruktur: Schlägt das Speichern der Stammdaten fehl, wird nichts davon gespeichert – die Anlage wird auch nicht schon verschoben.
- Gleichzeitige Änderungen an Stammdaten der Infrastruktur, Import-Zuordnungen und Zeitbuchungen melden „Inzwischen geändert – bitte neu laden“, statt fremde Änderungen zu überschreiben.
- Zuordnungslisten im Abgleich: Speichern verwirft keine gespeicherte Zuordnung mehr, die nicht in der Auswahl steht (ausgeblendete Anlage, fremde Abteilung, inaktive Kategorie).
- Zuordnungslisten im Abgleich: Anlage und Anlagenteil wählt man über „Im Baum wählen“.
- Infrastruktur: Das Speichern der Stammdaten verschiebt ein inzwischen umgehängtes Element nicht mehr zurück.
- Infobildschirm und Efficio-Export: Eine im Baum gewählte Anlage wird sofort übernommen; vorher ging sie ohne den Knopf „Anlage hinzufügen“ beim Speichern verloren.
- Die Historie von Ticket, Störung und Projekt zeigt beim Wechsel der Anlage den alten und neuen Anlagenpfad statt einer Kennung.

### Sicherheit

- Ticket und Störung: Auf eine andere Anlage wechseln darf nur, wer das Bearbeiten-Recht auch in der Abteilung der neuen Anlage hat.
- Ticket und Störung: Wer nur beteiligt ist, wählt eine Anlage, für die er „Infrastruktur ansehen“ in ihrer Abteilung hat.
- Ticket, Störung und Projekt: Die Anlage ganz entfernen darf nur, wer das Bearbeiten-Recht in allen Abteilungen hat oder wessen Vorgang über die Gruppe in einer Abteilung bleibt.
- Wartungsauftrag: Die Anlage lässt sich nur noch auf eine Anlage wechseln, für die man in deren Abteilung berechtigt ist.
- Infrastruktur: Anlegen, Speichern und Sammelanlegen prüfen „Infrastruktur bearbeiten“ am Element und am Übergeordneten, jeweils in dessen Abteilung, die oberste Ebene nur mit dem Recht überall.
- Infrastruktur: Sammelanlegen unter einem vorhandenen, gleichnamigen Element braucht das Bearbeiten-Recht an diesem Element.
- Infrastruktur: Kopieren braucht Ansehen an der Quelle und Bearbeiten am Ziel und in jeder Abteilung, die die Kopie übernimmt.
- Projekte: Ein Projekt an eine Anlage hängen – beim Anlegen oder später – darf nur, wer „Projekte bearbeiten“ in der Abteilung dieser Anlage hat, beim Ändern auch am Projekt.
- Import-Zuordnungen: „Anlage ändern“ braucht „Import verwalten“ an der bisherigen und an der neuen Anlage.
- Abgleich: Neue Anlagen in den Zuordnungslisten brauchen „Infrastruktur bearbeiten“ in ihrer Abteilung.
- Abgleich: Eine Zuordnung auf eine Anlage einer fremden Abteilung lässt sich nicht mehr entfernen, leeren oder umhängen.
- Zeiterfassung: Die Anlage einer Buchung lässt sich nur auf Anlagen ändern, die man in deren Abteilung sehen darf (fremde Buchungen: „Zeiten aller sehen“ dort).
- Zeiterfassung: Eine fremde oder gelöschte Buchung bekommt immer dieselbe Meldung „Eintrag nicht gefunden oder keine Berechtigung.“
- Zeiterfassung: Die Buchung einer anderen Person ändern oder löschen darf nur, wer „Zeiten aller sehen“ in deren Abteilung hat.
- Copilot und KI-Zugang (MCP): Messwerte aus den Import-Verbindungen zeigen sie nur noch mit dem Recht „Import ansehen“ und nur für Anlagen der eigenen Abteilung.
- Abgleich: Eine Zuordnung auf eine Anlage einer Abteilung, die man nicht sehen darf, zeigt nur „Anlage einer anderen Abteilung – bleibt erhalten“ statt des Pfades.

## [0.82.91] – 2026-11-30

### Neu

- **KI-Zugang (MCP).** KI-Werkzeuge wie Claude Desktop oder Claude Code fragen das PDH über das Model Context Protocol ab: suchen, Vorgänge und Anlagen lesen, Bestände, Kennzahlen, Messwerte und fällige Wartungen. Den persönlichen Zugangsschlüssel legt man unter Verwaltung → KI-Zugang (MCP) an; die Seite zeigt die fertige Einrichtungszeile für Claude Code und Claude Desktop (Migration 237).

### Behoben

- Die Suche des Copilot über alle Vorgangsarten scheiterte an den Symptomen der Störungen und lieferte keinen Treffer; sie durchsucht die Symptome jetzt mit.

### Sicherheit

- Neue Rechte „KI-Zugang (MCP): eigene Zugangsschlüssel anlegen und nutzen“ und „… alle Zugangsschlüssel sehen und zurückziehen“ (Bereichsadministrator), beide zunächst nur für Rollen mit systemweiter Rollenverwaltung. Das KI-Werkzeug sieht nur, was die Person sehen darf, und kann nichts ändern; der Schlüssel wird nur als Prüfsumme (SHA-256) gespeichert, gilt höchstens 365 Tage, sofort nicht mehr nach Zurückziehen oder Sperren des Benutzers (am Spiegel mit der Verzögerung der Spiegelung), und nie über das Anmelde-Cookie. Höchstens 60 Abfragen je Minute und Schlüssel, jede Abfrage im Server-Protokoll. Über unverschlüsseltes http nur aus dem Firmennetz, nie aus einem Browser (Webseiten); alle Schlüssel sehen und zurückziehen nur mit dem Recht in allen Abteilungen.

## [0.82.90] – 2026-11-30

### Neu

- **Dienste im mittleren Feld.** Zusatzdienste wie Grafana, Nextcloud oder das Intranet trägt man unter Verwaltung → Dienste verwalten ein (Name, Adresse, Symbol, einbetten ja/nein, welche Rollen sie sehen). Der Bereich Dienste zeigt sie als Kacheln; ein Klick öffnet den Dienst im mittleren Feld, Kopfzeile, Bereiche, Menüband und Statusleiste bleiben vom PDH. Im Menüband stehen „Neu laden“ und „In neuem Fenster öffnen“. Ohne eingetragenen Dienst gibt es den Eintrag nicht (Migration 236).

### Sicherheit

- Neue Rechte „Dienste: Bereich Dienste sehen“ (alle Rollen, wie bisher der Nextcloud-Eintrag) und „Dienste: anlegen, ändern, löschen“ (Bereichsadministrator; Rollen mit systemweiter Rollenverwaltung). Adressen nur mit https/http (fremde Dienste laufen abgeschirmt in ihrem eigenen Bereich, „sandbox“) oder als Pfad zum Grafana des PDH (/grafana), keine Zugangsdaten und keine Leerzeichen in der Adresse; das PDH ruft sie nie selbst ab, sie öffnen sich nur im Browser. Sind die Rollen beim Bearbeiten nicht lesbar, bleibt die gespeicherte Rollenauswahl erhalten.

## [0.82.89] – 2026-11-30

### Behoben

- **Geöffnet:** Schloss man mit der Tastatur den letzten Eintrag, ging der Fokus verloren. Jetzt steht er wieder auf dem Knopf „Geöffnet“.

## [0.82.88] – 2026-11-30

### Neu

- **Dropdown „Geöffnet“ (neue Oberfläche).** Im Band Start, Gruppe Finden, stehen die zehn zuletzt geöffneten Vorgänge (Störungen, Tickets, Aufgaben, Wartungen, Rüstzeiten, Projekte, KVP) zum schnellen Zurückspringen. Mit × nimmt man einen heraus, „Alle schließen“ leert die Liste. Die Liste liegt nur im Browser und ist je Person getrennt – an einem gemeinsam genutzten Rechner sieht niemand die Liste eines anderen.

## [0.82.87] – 2026-11-30

### Neu

- **Strg+K findet Störungen und Tickets.** Die Befehlszeile sucht jetzt auch im Titel von Störungen und Tickets – offene zuerst, je Art höchstens fünf, mit Art und Status als Hinweis. Gezeigt wird nur, was du am Vorgang sehen darfst; die Abteilungsbegrenzung gilt schon bei der Suche.
- **Startseiten-Vorschläge je Rolle.** Für die eingebauten Rollen (Instandhalter, Manager, Anlagenverantwortliche, Mitarbeiter, Betrachter, Administrator) bringt das PDH einen passenden Vorschlag für die Startseite mit. Unter Verwaltung → Gestaltung → Startseite je Rolle übernimmt man ihn mit „Vorschlag des PDH übernehmen“; danach ist er eine gewöhnliche Vorgabe der Rolle. Von selbst ändert sich keine Startseite.

## [0.82.86] – 2026-11-30

### Neu

- **Widget „Schnellstart“ für die Startseite.** Es zeigt die Schnellstart-Funktionen eines Bereichs als große Kacheln – dieselben wie im Menüband, mit deiner eigenen Auswahl oder der Vorgabe der Firma. In den Einstellungen des Widgets wählst du den Bereich; die Kachel „Anpassen“ führt zur Auswahl. Zusammen mit der Startseite je Rolle bekommt so jede Rolle ihre Schnellstart-Kacheln oben auf der Startseite.

## [0.82.85] – 2026-11-30

### Neu

- **Startseite je Rolle.** Unter Verwaltung → Gestaltung → Startseite je Rolle übernimmt, wer die Gestaltung verwalten darf, seine jetzige Startseite als Vorgabe einer Rolle – mit allen Widgets, ihrer Lage im Raster und ihrer Größe. Im Band Dashboard führt „Als Vorgabe für eine Rolle …“ direkt dorthin.
- Es gilt die eigene Startseite, sonst die Vorgabe der Rolle, sonst die Vorgabe der Firma. Wer seine Startseite schon angepasst hat, behält sie; „Auf Vorgabe zurücksetzen“ im Band Dashboard holt die Vorgabe der eigenen Rolle.
- Die Karte zeigt je Rolle, ob es eine Vorgabe gibt, wie viele Kacheln sie hat und wer sie wann gesetzt hat; „Zurücksetzen“ löscht sie wieder.

## [0.82.84] – 2026-11-30

### Geändert

- **Schnellstart:** Die Neu-Knöpfe tragen das Symbol ihrer Vorgangsart (Störung, Ticket, Aufgabe, Wartung) statt eines Pluszeichens. Ist das Band Start eng und die Beschriftungen fallen weg, bleiben sie so unterscheidbar.

### Behoben

- Neue Oberfläche: In der Statusleiste stand „Fertig100 %“ ohne Abstand – jetzt „Fertig 100 %“.

## [0.82.83] – 2026-11-30

### Neu

- **Schnellstart je Bereich (neue Oberfläche).** Im Band Start steht in jedem Bereich die Gruppe Schnellstart mit den Funktionen, die man dort am häufigsten braucht – Neu-Arten wie „Störung melden“ oder Seiten wie „Ersatzteile“. Ab Werk hat jeder Bereich eine passende Auswahl.
- Welche Funktionen dort stehen und in welcher Reihenfolge, wählt jeder für jeden Bereich eigens: in der Gruppe auf „Anpassen“ oder unter Ansicht → Anpassen → Schnellstart anpassen (höchstens acht je Bereich). „Auf Vorgabe zurücksetzen“ holt die Auswahl der Firma zurück.
- Wer die Gestaltung verwalten darf (Recht „Oberfläche: Vorgaben für Firma und Rollen“), legt auf derselben Seite unter „Vorgabe der Firma“ fest, was in jedem Bereich gilt, solange jemand keine eigene Auswahl hat.

### Sicherheit

- Der Schnellstart zeigt nur Funktionen, für die die Person das Recht hat; eine Auswahl der Firma gibt niemandem Zugriff. Gespeicherte Funktionen, für die gerade das Recht fehlt, bleiben erhalten und erscheinen wieder, wenn das Recht zurückkommt.

## [0.82.82] – 2026-11-30

### Geändert

- **Abgleich, Störungsregel:** Ist das Ziel eines Profils schon fest (Meldungen verknüpft) und keine Regel eingeschaltet, zeigt die Karte nur noch den Hinweis, dass dafür ein neues Profil nötig ist – statt eines Editors, dessen Speichern abgelehnt würde.
- Sind die Spalten der Quelle gerade nicht lesbar, sagt die Karte Störungsregel das jetzt ausdrücklich; eine gespeicherte Regel gilt weiter.

## [0.82.81] – 2026-11-30

### Neu

- **Abgleich: Stillstand mit Beginn und Ende.** Die Störmeldung hat zwei neue Zielfelder, Stillstand Beginn und Stillstand Ende. Liefert das Fremdsystem diese Zeiten, trägt das PDH den Stillstand mit dem zugeordneten Grund in die Stillstandserfassung der Anlage ein und verknüpft ihn mit der Störmeldung (Migration 235).
- Kommt das Ende später, wird derselbe Eintrag ergänzt – nie ein zweiter. Ohne Anlage oder wenn an der Anlage schon ein Stillstand läuft, entsteht kein Eintrag; der Verlauf der Störmeldung nennt den Grund, und beim nächsten Abgleich der Zeile wird der Stillstand nachgeholt. Ein am Terminal gesetztes Ende bleibt erhalten, archivierte Stillstände bleiben unverändert, erfasste Stillstände löscht der Abgleich nie.

## [0.82.80] – 2026-11-30

### Neu

- **Abgleich: Störungsregel mit UND und ODER.** Ob aus einer Zeile eine Störmeldung oder ein Ticket wird, entscheidet jetzt eine Regel aus Gruppen statt einer einzigen Ja/Nein-Spalte: Bedingungen einer Gruppe gelten mit UND, Gruppen untereinander mit ODER – z. B. „IstStoerung ist wahr UND Grund ist eins von Ölmangel, Werkzeugbruch“ ODER „Art ist eins von elektrisch“.
- Eine Bedingung prüft eine Spalte der Meldung oder einen aufgelösten Text aus einer Nachschlagetabelle: ist wahr, ist falsch, ist eins von, ist keins von, ist leer, ist nicht leer.
- **Mehrfachauswahl der Werte:** „Werte aus der Quelle laden“ zeigt die vorkommenden Werte bzw. die Texte der Nachschlagetabelle zum Ankreuzen; fehlende Werte lassen sich von Hand ergänzen.
- Unter der Karte steht die Regel als lesbarer Satz; der Probelauf nennt je Zeile, welche Gruppe zugetroffen hat.

### Geändert

- Profile mit der bisherigen Ja/Nein-Spalte entscheiden unverändert; ihre Einstellung erscheint als Regel mit einer Bedingung.

### Behoben

- Wechselte eine schon verknüpfte Zeile die Art (z. B. aus Ticket wird Störmeldung), suchte der Abgleich den Vorgang im falschen Bestand und meldete ihn als gelöscht. Jetzt bleibt der Vorgang, was er ist, wird weiter abgeglichen, und der Lauf nennt die Zeile als Hinweis.

## [0.82.79] – 2026-11-30

### Behoben

- **Abgleich in Störmeldungen lief nicht.** Seit 0.82.74 scheiterte jede Zeile, die eine Störmeldung anlegen oder ändern sollte, mit „column downtime_reason_id does not exist“: Die Spalte für den Stillstandsgrund an der Störmeldung fehlte in der Datenbank. Sie wird jetzt angelegt (Migration 233). Zeilen, die deshalb als fehlgeschlagen stehen, holt der nächste Lauf nach.

## [0.82.78] – 2026-11-30

### Neu

- **Vorgangsliste: jede Zeile beginnt mit der Anlage.** Oben in der Zeile stehen Anlage mit vollem Pfad (z. B. „Halle A › Linie 1 › Presse“) und die Priorität, darunter Titel und darunter die Zeit – so, wie es der Entwurf für die Vorgangslisten vorsieht. Auf schmalen Bildschirmen wird der Pfad vorn gekürzt, damit die Maschine sichtbar bleibt.
- **Gruppen lassen sich zuklappen.** In der nach Infrastruktur gruppierten Liste klappt ein Klick auf den Pfeil im Gruppenkopf die Zeilen dieser Anlage zu und wieder auf; die Anzahl bleibt am Kopf stehen.
- **Innerhalb einer Anlage zählt die Priorität.** Wurde nach Infrastruktur gruppiert, stehen Überfälliges und Dringendes je Anlage oben – bisher galt überall nur der Termin.

### Geändert

- Die Zeile der Vorgangsliste ist umgebaut: der Anlagenname stand vorher klein unter dem Titel, jetzt steht er mit Pfad über dem Titel. Der Zuständige, der Status und der Termin bleiben eigene Spalten.

## [0.82.77] – 2026-11-29

### Neu

- **Vorgänge: Anlagenbaum links in der Liste.** Die Liste der Tickets, Störungen, Aufgaben, Wartungen und Rüstzeiten zeigt links den Anlagenbaum mit der Zahl der Vorgänge je Anlage (einschließlich Unteranlagen). Ein Klick auf eine Anlage filtert die Liste auf sie und alles darunter – eine Halle zeigt also auch die Vorgänge ihrer Maschinen. „Alle Anlagen“ hebt den Filter wieder auf. Unter 1100 px Breite entfällt der Baum, die Auswahl „Anlage“ im Filter bleibt.
- **Vorgänge: nach Infrastruktur gruppieren.** Der Umschalter „Liste | Infrastruktur“ über der Tabelle gruppiert die Vorgänge nach Anlage – in der Reihenfolge des Anlagenbaums, Unteranlagen eingerückt unter ihrer Anlage, Vorgänge ohne Anlage zuletzt. Jeder Gruppenkopf nennt Pfad und Anzahl und führt auf Wunsch auf genau diese Anlage.
- **Vorgänge: Vorschau rechts.** Ab 1400 px Breite steht rechts eine Spalte mit der Vorschau des angeklickten Vorgangs: Art, Titel, Status, Priorität und Überfälligkeit, dazu Anlage, Zuständige/r, Gemeldet und Termin sowie der Knopf „Öffnen“ zur Detailseite. Ohne JavaScript bleibt der Titel ein gewöhnlicher Link zum Vorgang.

### Geändert

- **Jeder Anlagenfilter schließt die Unteranlagen ein**, auch im Archiv von Tickets, Störungen und Aufgaben.
- Kein neues Recht: Baum, Gruppierung und Vorschau gelten für alle, die die Liste sehen dürfen – die Abteilungs-Sichtbarkeit des Moduls bleibt unverändert (eine Vorschau auf einen nicht sichtbaren Vorgang antwortet mit „nicht gefunden“).

## [0.82.76] – 2026-11-29

### Neu

- **Dashboard: Raster mit zwölf Spalten.** Jede Kachel hat jetzt einen festen Platz: Spalte 1–12 und Zeile 1–40, dazu Breite (1–12 Spalten) und Höhe (1–6 Zeilen à 88 px). Am Griff ziehen verschiebt (Maus und Finger), auf eine andere Kachel ziehen tauscht die Plätze, an der Ecke unten rechts oder im Menü ändert sich die Größe in Rasterstufen. Mit der Tastatur: Griff mit Tab anwählen, Pfeiltasten verschieben, Strg+Pfeile ändern die Größe, Enter öffnet die Einstellungen. Jede Bewegung meldet die Statusleiste („Widget ‚Offene Tickets‘ an Platz 3, 6 Spalten“).
- **Was man ablegt, rastet ein.** Kacheln überlappen nie und passen nie über den Rand; Lücken schließen sich beim Ablegen. Höchstens 40 Widgets je Dashboard.

### Geändert

- Die Lage einer Kachel wird mitgespeichert (`col`, `row`, `span`, `height`); die bisherige Breite (`size` 1–4) bleibt gültig und wird weitergeschrieben, damit alte Sicherungen und Firmenvorgaben unverändert funktionieren. Ein alter Stand ohne Lage wird beim Anzeigen einmalig eingerastet.
- Die Firmenvorgabe (Core-Einstellungen → Standards für alle → Dashboard) nimmt die Rasterlage mit – sie ist die Vorlage für den Bereich Start.
- Auf schmalen Bildschirmen (bis 900 px) steht jede Kachel in einer Spalte über die volle Breite, die Höhe folgt dem Inhalt; Ziehen ordnet dort die Reihenfolge.

## [0.82.75] – 2026-11-29

### Neu

- **Oberfläche: Menü zuordnen.** Unter Verwaltung → Gestaltung legt die Firma fest, in welchem Bereich eine Seite steht, wie der Bereich heißt (z. B. „Werkstatt“ statt „Start“) und in welcher Reihenfolge die Einträge stehen – auch Einträge ohne Bereich wie Chat oder Handbuch lassen sich wieder in einen Bereich holen. Ein Knopf setzt alles auf die Vorgabe des PDH zurück. Die Änderung gilt sofort für alle, die in der neuen Oberfläche arbeiten.
- **Rechte gehen vor.** Eine Zuordnung kann niemandem Zugriff geben: ein Eintrag erscheint weiterhin nur bei denen, die ihn sehen dürfen.

### Geändert

- Die Zuordnung liegt in `app_settings` (Schlüssel `defaults.nav_assignment`); ohne Eintrag gilt die Vorgabe im Code. Kein neues Recht, keine Datenbank-Änderung: die Karte und beide Wege brauchen „Oberfläche: Vorgaben für Firma und Rollen“ (`system.ui_defaults`).
- Gespeichert wird immer die ganze, geprüfte Zuordnung: unbekannte Bereiche und Menüeinträge fallen weg, fehlende Einträge kommen in ihren Bereich, Bereichenamen höchstens 40 Zeichen.

## [0.82.74] – 2026-11-29

### Neu

- **Abgleich: Kommentare einlesen.** Hat ein Profil eine Kommentartabelle, übernimmt der Abgleich die Kommentare ins PDH – mit Verfasser und Zeit aus dem Fremdsystem. Jeder Kommentar kommt genau einmal herein: der Schlüssel ist der Zeilenschlüssel der Kommentartabelle, sonst ein Prüfwert aus Text, Verfasser und Zeit. Gelesen wird einmal je Seite für alle Nummern der Seite, nicht je Zeile; ein Fehler dabei hält den Lauf nicht an, sondern steht als Hinweis im Lauf.
- **Kommentare an der Störmeldung.** Die Störmeldung hat jetzt denselben Kommentar-Reiter wie das Ticket (Lesen, Schreiben, Sortieren). Bisher gab es Kommentare nur am Ticket, an der Störmeldung war der einzige Ort die Anlagen-Historie.
- **Abgleich: Vorlage beim Anlegen.** Beim neuen Profil lässt sich die Vorlage „Störmeldung mit Anlage, Anlagenteil, Grund, Art und Kommentaren“ wählen. Sie setzt das Ziel auf Störmeldung und stellt im Schritt Quelle die vier üblichen Nachschlagetabellen als Zeilen bereit – gewählt werden nur noch Tabelle und Spalten. Zeilen ohne Tabelle werden beim Speichern übergangen, es entstehen also keine leeren Einträge.
- Kommentare, die im PDH geschrieben und ins Fremdsystem übertragen wurden, kommen nicht als fremde Kommentare zurück: der eigene Verfasser („PDH“) wird übergangen, und ein eingelesener Kommentar geht nicht wieder hinaus.

### Geändert

- Datenbank (Migration 230 bis 232, nur hinzufügend): Tabellen `sync_comment_imports` und `fault_comments` samt Auslöser für die Warteliste des Abgleichs, Spalte `sync_profiles.template` für die Vorlage. Kein neues Recht.
- Der Lauf nennt am Ende, wie viele Kommentare er übernommen hat.

## [0.82.73] – 2026-11-27

### Neu

- **Abgleich: Nachschlagen.** Steht in einer Meldung nur eine Nummer (z. B. die Anlage), holt das PDH den Text aus einer Nachschlagetabelle – einmal je Seite, nicht je Zeile. Bis zu acht Tabellen je Profil; der aufgelöste Text steht in den Zuordnungen als eigene Spalte („aufgelöst: Anlage.Bezeichnung“) für Titel, Beschreibung und weitere Felder bereit. Fehlt eine Nummer, bleibt der Text leer und der Lauf nennt sie einmal als Hinweis.
- **Abgleich: Ziel je Zeile.** Eine Ja/Nein-Spalte der Quelle entscheidet, ob aus einer Meldung ein Ticket oder eine Störmeldung wird. Verglichen wird ohne Groß/Klein; `true`, `1`, `ja` und `wahr` bedeuten dasselbe. Beide Feldsätze dürfen zugeordnet werden – je Zeile gilt der passende.
- **Abgleich: Gemeldet von.** Gibt das Fremdsystem einen Meldenden mit, sucht das PDH nach genau einer passenden aktiven Person (Benutzername, Vor- und Nachname, E-Mail). Passt genau eine, wird sie Ersteller und bekommt die Benachrichtigung; sonst steht der Text als externer Meldender am Datensatz und in der Detailansicht unter „Gemeldet von“.
- **Abgleich: Zuordnungslisten.** Für Anlage, Anlagenteil, Kategorie und Stillstandsgrund wird die Nummer des Fremdsystems einmal je Profil einem PDH-Eintrag zugeordnet; ein Lauf liest die Listen einmal, nicht je Zeile. Ist ein Anlagenteil zugeordnet, hängt die Meldung an der Unteranlage, sonst an der Anlage. Nicht zugeordnete Nummern stehen als „nicht zugeordnet“ in der Liste – die Meldung kommt ohne Anlage, Kategorie bzw. Grund herein und der Lauf nennt die Nummer einmal als Hinweis.
- **Abgleich: Vorschlag nach dem Namen.** Liefert das Fremdsystem zu einer Nummer einen Namen (eigene Spalte oder Nachschlagetabelle), schlägt das PDH den passenden PDH-Eintrag vor – der Name muss ganz oder als letzter Pfadabschnitt passen, Groß- und Kleinschreibung sowie Leerzeichen zählen nicht. Bei mehreren gleichnamigen Einträgen wird nichts vorgeschlagen. Der Vorschlag ist in der Liste vorausgewählt und als Vorschlag gekennzeichnet; gespeichert wird er erst mit „Zuordnungen speichern“.
- **Abgleich: Kategorie gleich anlegen.** Fehlt zu einer Nummer die Kategorie, lässt sie sich in der Zuordnungsliste neu anlegen (Name bis 60 Zeichen, Recht „Kategorien verwalten“). Gibt es den Namen schon, wird die vorhandene Kategorie verwendet.
- **Abgleich: Anlagen nur nach Recht.** Als Ziel einer Zuordnung stehen nur Anlagen zur Wahl, die die Person bearbeiten darf (`infrastructure.edit` in der Abteilung der Anlage).
- **Handbuch:** Kapitel „Abgleich mit Fremdsystemen“ um Nachschlagen, Ziel je Zeile, den Meldenden und den Abschnitt „Mehrere Tabellen nutzen“ ergänzt.

### Geändert

- Datenbank (Migration 228 und 229, nur hinzufügend): Tabellen `sync_lookups` und `sync_map_entries`, Spalten `sync_profiles.row_target_column`, `sync_profiles.row_target_fault_value`, `tickets.reporter_name`, `faults.reporter_name`.

## [0.82.72] – 2026-11-26

### Neu

- **Anlagen und Lagerplätze per Ziehen verschieben:** Im Baum der Infrastruktur und des Lagers lässt sich ein Knoten am Griff auf ein neues übergeordnetes Element ziehen – mit Maus oder Finger; alternativ „Verschieben nach …“ mit Suche.
- **Nachfrage und Rückgängig:** Vor dem Verschieben fragt das PDH mit bisherigem und neuem Ort nach; danach steht über dem Baum „Rückgängig“, die Verschiebung steht im Verlauf.

### Sicherheit

- **Verschieben nur mit Bearbeiten-Recht am alten und neuen Ort:** Bei der Infrastruktur zählt die Abteilung beider Orte, ganz nach oben nur mit dem Recht überall; gleichzeitige Verschiebungen durch andere werden gemeldet statt überschrieben.

## [0.82.71] – 2026-11-26

### Behoben

- **Abgleich: Schritte nach dem Test erreichbar:** Wer nach einem Trockenlauf oder Schreibversuch im Abgleich auf einen anderen Schritt (z. B. „Zuordnungen“) klickte, bekam „Seite nicht erreichbar“; die Schritte und Verweise führen jetzt immer zur richtigen Seite.

## [0.82.70] – 2026-11-26

### Neu

- **Abgleich mit Zeitstempel samt Zeitzone:** Eine Spalte vom Typ `datetimeoffset` lässt sich jetzt als Änderungsspalte und als Anlagedatum wählen; das PDH vergleicht nach dem echten Zeitpunkt, auch wenn die Zeilen in verschiedenen Zeitzonen gespeichert sind.

## [0.82.69] – 2026-11-26

### Neu

- **Vorlagen zum Auslesen einer Datenbank:** Unter „Abfragen“ einer SQL-Server-, MySQL- oder SQLite-Verbindung gibt es jetzt „Alle Tabellen und Sichten“, „Spalten einer Tabelle“, „Tabelle ansehen (20 Zeilen)“ und „Zeilen je Tabelle“.
- **Hinweis bei abgelehnter Windows-Anmeldung:** Meldet der SQL Server „nicht vertrauenswürdige Domäne“, nennt die Prüfung die möglichen Gründe und den sicheren Weg mit einem eigenen SQL-Benutzer.

### Behoben

- **„Datenbank durchsuchen“ bei SQL Server:** Die Vorschau einer Tabelle scheiterte mit „Falsche Syntax in der Nähe von "20"“; ebenso „Werte aktualisieren“.
- **Tabellen in eigenem Schema und Sichten:** „Datenbank durchsuchen“ zeigt bei SQL Server jetzt auch Tabellen außerhalb von `dbo` (z. B. `erp.Artikel`) und Sichten.

## [0.82.68] – 2026-11-26

### Neu

- **Neue Oberfläche – Bereich Start:** Die Bänder Zeiterfassung, Dashboard und Leitstand stehen im Menüband; die Zuweisung erreichst du über „Zuweisen“ im Band Start.
- **Rückgängig bis zum Speichern:** Beim Bearbeiten des Dashboards nimmt „Rückgängig“ (oder Strg+Z) jeden Schritt zurück, bis du speicherst; die Statusleiste zeigt, was noch nicht gespeichert ist.
- **Nachfrage vor dem Verwerfen:** Willst du mit ungespeicherten Änderungen woandershin, fragt PDH „Änderungen speichern?“ – ohne Bestätigung wird verworfen.
- **Zeit starten und manuell erfassen** gehen in der neuen Oberfläche direkt über das Band Start, in jedem Bereich; läuft eine Zeit, zeigt die Taste die Dauer.
- **Leitstand im Rahmen:** Der Leitstand erscheint im Mittelfeld; Berechtigte setzen ihn mit „Als Standard für alle setzen“ als Leitstand für alle.
- **PDH als App:** Über HTTPS lässt sich das PDH mit „Als App installieren“ als eigenes Fenster ohne Adresszeile starten.

### Geändert

- **Neue Oberfläche:** Oben stehen nur noch Logo, Seitentitel und Uhr; das Benutzermenü steht links unten; die Unterseiten eines Bereichs sind Bänder im Menüband statt Reiter darüber.
- **Menüband:** Es beginnt immer mit Start (Rückgängig, Neu, Zeit, Suchen, Copilot und die Knöpfe der offenen Seite), am Ende stehen Ansicht, Einstellungen und Hilfe.
- **Statusleiste:** Rechts stehen die Version und wie viele gerade angemeldet sind (z. B. 12/40).
- **Ohne Anmeldung** zeigt die neue Oberfläche nur den Leitstand und links unten „Anmelden“.

## [0.82.67] – 2026-11-26

### Sicherheit

- **IT-Assets nur noch aus der eigenen Abteilung:** Wer „IT-Infrastruktur ansehen“ oder „IT-Assets bearbeiten“ nur für eine Abteilung hat, sah bisher die IT-Assets aller Abteilungen. Jetzt gilt das Recht je Asset (Anlage des Assets, samt Unterabteilungen; Assets ohne Anlage sieht jeder mit IT-Recht). Das betrifft: die Liste „IT-Assets“ mit ihren Kennzahlen und Filtern, die Seite eines Assets, die QR-Seite (/a/…), den Scan in der App, die Etiketten, die Anzeige des Assets in Tickets, Störungen, Aufgaben und Wartungen, das Zuordnen eines Assets zu einem Vorgang, „Neu anlegen“ mit Asset, die IT-Assets und ihre Zahl bei Herstellern und Lieferanten, die SNMP-Geräteliste unter Netz-Abgleich, die Chat-Karten und die Schnittstelle (Liste und Kennzahlen). Fremde Assets erscheinen dort nicht mehr; im Chat zeigt die Karte nur „IT-Asset“ ohne Namen und Link. Wer die Rechte für alle Abteilungen hat, merkt nichts.
- **Beteiligte bleiben drin:** Wer an einem IT-Asset beteiligt ist (angelegt, verantwortlich oder zugewiesen), sieht dieses Asset auch ohne IT-Recht, und die Seite „IT-Assets“ zeigt ihm genau diese Assets.
- **Seite und Schnittstelle brauchen ein IT-Recht:** Die Seite „IT-Assets“, die Asset-Seiten und die Schnittstelle (Liste, Kennzahlen) waren bisher für jeden Angemeldeten offen.
- **Anlegen, Verschieben, Zuweisen:** Ein IT-Asset lässt sich in der Oberfläche und über die Schnittstelle nur in einer Anlage anlegen oder dorthin verschieben, für deren Abteilung „IT-Assets bearbeiten“ gilt; ohne Anlage (oder die Anlage leeren) darf nur, wer das Recht für alle Abteilungen hat. Hersteller oder Lieferant eines Assets zuweisen oder lösen (Seite des Partners) braucht „IT-Assets bearbeiten“ für genau dieses Asset.

## [0.82.66] – 2026-11-26

### Sicherheit

- **Abmelden beendet die Sitzung auch am Server:** Nach „Abmelden“ gilt die Sitzung dieses Geräts nicht mehr – auch nicht mit einer vorher kopierten Anmeldung, weder in der Oberfläche noch an der Schnittstelle. An anderen Geräten bleibt man angemeldet; die Rückkehr am Terminal ist nicht betroffen.
- **Auch die kurze Anmeldung am fremden Bildschirm endet am Server:** Wer am Terminal „Zurück zum Systemnutzer“ wählt oder nach dem Öffnen per Karte zum Leitstand zurückkehrt, dessen Sitzung gilt danach ebenfalls nicht mehr.

## [0.82.65] – 2026-11-25

### Neu

- **Neue Oberfläche zum Ausprobieren:** Im Benutzermenü „Neue Oberfläche ausprobieren“ – links neun Bereiche mit eigenen Favoriten, oben Reiter für die Unterseiten und ein Menüband mit den Funktionen der Seite; „Klassische Oberfläche“ führt zurück.
- **Befehlszeile Strg+K:** In der neuen Oberfläche findet „Was möchtest du tun?“ Seiten, Anlagen und Aktionen wie „Störung melden“ – nur was du darfst.
- **Statusleiste mit Meldungen:** In der neuen Oberfläche zeigt die Statusleiste unten laufende Updates, die nächste automatische Wartung und den Spiegelserver; antippen öffnet die letzten Meldungen.
- **Neue Oberfläche für alle:** Unter Verwaltung → Gestaltung schaltet ein Administrator die neue Oberfläche und die Reihenfolge der Bereiche für alle ein; die eigene Wahl jedes Benutzers bleibt.

### Sicherheit

- **Keine neuen Rechte:** Die Vorgaben für alle brauchen das vorhandene Recht „Oberfläche: Vorgaben für Firma und Rollen“.

## [0.82.64] – 2026-11-25

### Neu

- **Zeit ohne Vorgang buchen:** In der Zeiterfassung (Zeit starten und Manuell) und am Terminal gibt es neben Störung, Ticket und Wartung die Ziele **Anlage**, **IT-Asset** und **Sonstiges** (mit kurzem Text). Die Zeit zählt auf die Kostenstelle der Tätigkeit, sonst auf die der Anlage; in Liste, Zeitstrahl und CSV-Export steht sie als „Anlage: …“, „IT-Asset: …“ oder „Sonstiges: …“.
- **Terminal, Bereich „Arbeit ohne Vorgang“:** Anlage im Anlagenbaum wählen, IT-Asset suchen (nur Geräte aus der Anlage des Terminals) oder Sonstiges mit Text (höchstens 200 Zeichen); optional mit Tätigkeit.
- **Schnittstelle /api/v1/time:** Beim Starten sind die Felder `target_kind` (`plant`, `it_asset`, `other`) und `it_asset_id` möglich; ohne sie arbeitet die Schnittstelle wie bisher.

### Geändert

- **Hinweis zum Update im Verbund:** Eine ältere Programmversion kann laufende Arbeiten der neuen Arten (IT-Asset, Sonstiges) am Terminal nicht beenden. Alle Server deshalb gemeinsam aktualisieren und vorher laufende Terminal-Arbeiten beenden.
- **CSV-Export der Zeiterfassung:** Zellen, die mit =, +, - oder @ beginnen, bekommen ein Apostroph davor, damit Tabellenprogramme sie nicht als Formel ausführen.

### Behoben

- **Arbeit an einer Anlage am Terminal wurde nicht als Zeit gebucht:** Beim Beenden entsteht jetzt ein Zeiteintrag. Frühere Anlagen-Sitzungen ohne Buchung bleiben, wie sie waren.

## [0.82.62] – 2026-11-25

### Neu

- **Seite „Gestaltung“:** Unter Verwaltung → Gestaltung stehen alle Farben, Abstände, Schriftgrößen, Ecken und Grundbausteine der Oberfläche – so, wie sie im gewählten Stil und Modus aussehen.

### Geändert

- **Seiten bauen schneller auf:** Gestaltung und Skripte der Seiten kommen als zwischengespeicherte Dateien statt bei jedem Aufruf neu.

### Sicherheit

- **Neues Recht „Oberfläche: Vorgaben für Firma und Rollen“:** Es öffnet die Seite „Gestaltung“; es bekommen alle Rollen, die Rollen und Rechte überall verwalten dürfen (nicht nur in einer Abteilung).

## [0.82.61] – 2026-11-25

### Neu

- **Schichtplan am Terminal: Plan wählen:** Gelten in der Woche mehrere veröffentlichte Pläne, erscheinen auf der Terminalseite Knöpfe für jeden Plan und „Alle“; gezeigt werden nur die Einteilungen des gewählten Plans. Entwürfe zeigt das Terminal nie.
- **Schichtplan beim Öffnen:** In den Terminal-Einstellungen (Stammdaten des Terminal-Benutzers) legst du fest, welchen Plan die Seite zuerst zeigt – „Alle“ ist die Vorgabe. Gilt der Plan in der Woche nicht, erscheinen alle Pläne. Die Folie „Schichtplan“ im Infobildschirm hat dieselbe Auswahl.
- **HMI: Maus mit dem Finger bedienen:** Beim Bedienen eines HMI (am Anlagenterminal und im Web-Viewer) steht über dem Bild eine Leiste mit **Links**, **Rechts**, **Doppel**, **Ziehen** und **Scrollen**. Antippen gilt für den nächsten Tipp, langes Drücken hält die Art fest. Der **Touchpad-Modus** zeigt einen Mauszeiger, den der Finger wie auf einem Laptop bewegt; zwei Finger scrollen. Beim reinen Ansehen und mit angeschlossener Maus ändert sich nichts.

### Geändert

- **Rüstzeiten: alle Anlagen in einem Diagramm:** Die Auswertung (Seite „Rüstzeiten – Auswertung“ und Infobildschirm-Folie „Statistik Rüstzeiten“) zeigt einen Kreis, dessen Stücke die Anlagen sind – mit ihrem Anteil an der gesamten Rüstdauer. Jede Anlage hat ihre eigene Farbe, die immer gleich bleibt; die Legende nennt Dauer, Anteil und Anzahl der Rüstvorgänge. Auf der Seite zeigt Antippen eines Stücks oder Legendeneintrags die Rüstgründe dieser Anlage. Alle Anlagen erscheinen (keine „Sonstige“). Die Einzeldiagramme je Anlage entfallen.

### Behoben

- **Terminal im hellen Schema:** Die farbigen Kacheln (Störung, Ticket, Rüsten, Vorgänge, Wartungen, HMI, Schichtplan, Zeiterfassung) und die Balken des Jahresbands sind jetzt hell mit dunkler Schrift (Kontrast mindestens 4,5:1); im dunklen Schema bleibt alles wie bisher. Der grüne Knopf „ok“ ist im hellen Schema dunkler, damit die weiße Schrift lesbar bleibt.

## [0.82.60] – 2026-11-25

### Behoben

- **Betriebssystem: Neustart nach Kernel-Update unter Debian:** „Neustart nötig“ erscheint jetzt auch, wenn ein neuerer Kernel installiert ist als der laufende (Debian legt dafür keine Neustart-Datei an); ein Neustart ohne neu eingespielte Pakete passiert nur über den Knopf „Betriebssystem aktualisieren“, nie beim PDH-Update oder im Wartungsfenster.

### Neu

- **Zurückgehaltene Pakete getrennt gezählt:** Mit `apt-mark hold` zurückgehaltene Pakete spielt das PDH nicht ein und zeigt sie auf der Karte „Betriebssystem“ als „· N zurückgehalten“.

## [0.82.59] – 2026-11-24

### Neu

- **Betriebssystem-Updates im PDH:** Die Karte „Betriebssystem“ in den Core-Einstellungen zeigt offene Pakete, Sicherheitsupdates, „Neustart nötig“ und den letzten Lauf.
- **Betriebssystem aktualisieren:** Der Knopf spielt die Pakete wie das PDH-Update ein – mit Countdown, Sperre, Sicherung, Neustart nur bei Bedarf und Prüfung danach (bei einem einzelnen Server; im Verbund kommt das mit einer späteren Version).
- **Neustart ohne offene Pakete:** Steht nur „Neustart nötig“ da, startet „Betriebssystem aktualisieren“ den Server geordnet neu.
- **Haken „beim PDH-Update mit aktualisieren“:** Das PDH-Update spielt dann die Betriebssystem-Pakete im selben Durchgang ein, und das Wartungsfenster spielt bei offenen Sicherheitsupdates alle offenen Pakete auch ohne PDH-Update ein; die Rückfrage bei „Update installieren“ weist darauf hin.
- **Klare Ergebnisse:** Scheitert der Betriebssystem-Teil, steht im Ergebnis „Update auf X abgeschlossen. Achtung: Betriebssystem-Teil fehlgeschlagen – Grund“; wartet eine Netz-Änderung oder fehlt Platz, bleibt das System unverändert und das PDH läuft weiter.
- **Wartungsfenster und Verbund-Update warten auf kurze Sperren** (Prüfung, ESPHome-Einrichtung, Netz-Änderung) und nennen sonst den Besitzer der Sperre.

### Geändert

- Die Betriebssystem-Prüfung läuft von selbst höchstens einmal je Prüfintervall, auch ohne Internetverbindung, und meldet „aktuell“ nur nach einer gelungenen Prüfung; ohne Prüfung steht „noch nicht geprüft“.
- Das Einspielen der Pakete hängt nicht mehr am Update-Agenten: Ein Neustart oder Absturz des Agenten unterbricht apt nicht, und die Zeitgrenzen greifen.

### Sicherheit

- Neues Recht „Betriebssystem aktualisieren“ (`system.os_update`); es bekommen alle Rollen, die Rollen verwalten dürfen. Dieses Recht und „Rollen & Berechtigungen verwalten“ müssen überall gelten – ein nur für eine Abteilung vergebenes Recht reicht für die Karte nicht.
- Ein neuer PDH-Update-Auftrag startet nie neben den noch laufenden Paketen eines beendeten Auftrags.

## [0.82.58] – 2026-11-24

### Geändert

- **Seiten zeichnen noch schneller:** Selten genutzte Symbole werden erst nach dem Laden der Seite nachgeladen; alle Symbole bleiben wie bisher nutzbar.

## [0.82.57] – 2026-11-24

### Geändert

- **Seiten bauen beim ersten Aufruf deutlich schneller auf:** Die Symbole kommen jetzt als kleine Grafiken statt als eine große Schrift (1,4 MB); alle rund 5.900 Symbole bleiben wählbar und sehen aus wie vorher, auch beim Drucken und im Windows-Kontrastmodus.
- **Das PDH lädt nichts mehr aus dem Internet:** Bedienbibliotheken, Diagramme, Excel- und Word-Vorschau sowie die Schriften der Darstellung werden mitgeliefert, die Seiten funktionieren auch ohne Internetzugang.

### Behoben

- **Terminal: Symbol bei „Keine Rüsttasten an dieser Anlage“:** Dort fehlte bisher das Symbol, weil der Name falsch geschrieben war.

## [0.82.56] – 2026-11-24

### Neu

- **Terminal, Verbindungsweg:** PDH merkt sich, ob ein PDH-Terminal (ab PDH-Terminal 0.5.0) den Server direkt im Haus (LAN) oder über das Tailnet als Rückfall erreicht (Kopfzeile `X-Terminal-Route`). In der Liste **Kiosk-Terminals** und in **Gekoppelte Geräte** steht „Weg LAN“ bzw. „Weg Tailnet“; ältere Terminals (vor 0.5.0) ohne Kopfzeile zeigen „LAN“. Kopplung, Statusabfrage und Ereigniskanal funktionieren über den Tailnet-Namen genauso wie über die Adresse im Haus.

## [0.82.55] – 2026-11-24

### Neu

- **Terminal, anderer lokaler Port:** Läuft die lokale Startseite eines PDH-Terminals (ab Terminal 0.4.6) auf einem anderen Port als 8080, weil 8080 am Windows-PC gesperrt ist, merkt sich PDH den Port des Geräts (Kopfzeile `X-Terminal-Local-Port`). Kartenleser, Bildschirmtastatur, Rückkehr zur Startseite und das Zahnrad (Port + 1) der Terminalseiten nutzen dann genau diesen Port. In der Liste **Kiosk-Terminals** und in **Gekoppelte Geräte** steht „lokaler Port 18080“, wenn er von 8080 abweicht. Ältere Terminals ohne Kopfzeile laufen unverändert auf 8080.

### Geändert

- Datenbank (Migration 220, nur hinzufügend): Spalte `terminal_devices.local_port` (leer = 8080, erlaubt 1024–65534).

## [0.82.54] – 2026-11-24

### Neu

- **Messstellen, Fassungen der Formel:** Eine berechnete Messstelle bekommt mit „Fassungen“ eine neue Formel ab einem Tag – sie gilt ab 00:00 Uhr dieses Tages; die Liste zeigt geplant, gilt und abgelöst mit Person und Zeitpunkt.
- **Rückwirkend neu rechnen:** Mit einem Tag bis heute rechnet das PDH die gespeicherten Minutenwerte der Messstelle und aller, die auf ihr aufbauen, Tag für Tag neu; vorher zeigt „Prüfen“ Zeitraum, Messstellen und Efficio-Dateien.
- **Efficio nach einer Neurechnung:** Dateien, von denen noch nichts verschickt ist, erzeugt das PDH mit den neuen Werten neu; schon verschickte bleiben und werden im Ergebnis genannt.

### Geändert

- **Formeln der Momentanwerte:** Berechnete Messstellen der Art Momentanwert können jetzt Funktionen und Vergleiche nutzen (z. B. `MAX`, `WENN`); Zählerstände und Verbräuche bleiben bei + − × ÷.
- **Zum Abholen im PDH:** Eine Efficio-Datei gilt nach dem ersten Herunterladen als verschickt.

### Sicherheit

- **Rückwirkend neu rechnen** darf nur der Bereichsadministrator der Energiedaten (`energy.admin`); geplante Fassungen pflegt, wer Messstellen pflegen darf (`energy.edit`).

## [0.82.53] – 2026-11-24

### Neu

- **Terminal, Zeiterfassung:** Neue Terminalseite **Zeiterfassung** (Funktionsschalter `zeiterfassung`, nur in PDH einstellbar und für alle Terminals **standardmäßig aus**; Kachel auf der Seite Neu, wenn an). Anwesenheit mit **Kommen, Gehen, Pause Beginn, Pause Ende** je Person – per Karte oder (Betriebsart „ohne Karte“) durch Wählen aus der Personenauswahl des Terminals, dann mit der Herkunft „am Terminal gewählt“. Unsinnige Folgen (Gehen ohne Kommen, doppeltes Kommen, Pause ohne Anwesenheit, Gehen in der Pause) lehnt der Server mit einer deutschen Meldung ab. **Arbeit beginnen/beenden** an einem Vorgang (Störung, Ticket, Aufgabe, Wartung) oder an einer Anlage, auch für mehrere Personen gleichzeitig; je Person läuft höchstens eine Arbeit (eine neue beendet die vorherige, Gehen und Pause Beginn beenden sie mit Meldung). Beim Beenden entsteht ein Zeiteintrag am Vorgang mit Herkunftsmarke (bei am Terminal gewählten Personen unbestätigt) und ein Verlaufseintrag. Der öffentliche Stand zeigt nur anwesend, in Pause und „arbeitet an …“ – **ohne Uhrzeiten einzelner Personen**; die eigenen Zeiten sieht nur die Person nach der Kartenanmeldung. Ohne Karte ohne Person oder mit Person außerhalb der Auswahl: 422, „nur mit Karte“ ohne Karte: 403, ohne Gerätesitzung: 403.
- **Anwesenheit & Arbeitszeit (PDH):** Neue Seite `/attendance` (Bereich Personen) mit Anwesenheit und Arbeitszeit je Person und Tag (Kommen, Gehen, Pausen, Anwesenheit netto, Arbeit, Vergleich mit der geplanten Arbeitszeit der Anlage, wo die Person gearbeitet hat und Arbeitszeiten hinterlegt sind), **Korrekturen** (ändern, nachtragen, löschen; Begründung Pflicht, Verlauf mit alt und neu, Ablaufprüfung wie am Terminal) und **CSV-Export**.

### Sicherheit

- Neue Rechte **„Anwesenheit & Arbeitszeit ansehen“** (`attendance.view`) und **„… korrigieren“** (`attendance.edit`), beide abteilungsbezogen nach der Abteilung der Person; vorbelegt für Administrator und Manager. Personenbezogene Daten: vor dem Einschalten mit Betriebsrat und Datenschutz abstimmen.

### Geändert

- Datenbank (Migrationen 216 und 217, nur hinzufügend): Tabellen `attendance_events`, `work_sessions`, `attendance_history`, Spalte `time_entries.origin_via`, Schalter `terminal_settings.fn_zeiterfassung`., `work_sessions.forgotten` und ein Namensfeld im Verlauf der Korrekturen (der Verlauf bleibt nach dem Löschen einer Person erhalten).
- **Zeiterfassung, Grenzen:** Eine am Terminal vergessene, länger als 18 Stunden laufende Arbeit wird nicht mit der ganzen Dauer gebucht, sondern ohne Zeiteintrag geschlossen und in PDH als „vergessen – bitte prüfen“ angezeigt. Korrekturen der Arbeitszeit in PDH: Zeiteinträge am Vorgang ändert man nur, solange sie unbestätigt sind oder mit dem Bearbeitungsrecht am Vorgang; höchstens 24 Stunden, keine Überschneidung mit anderer Arbeit der Person, Eintrag im Verlauf des Vorgangs. Inaktive Personen sind korrigierbar; fremde und unbekannte Einträge antworten gleich (403).

## [0.82.52] – 2026-11-24

### Neu

- **Terminal, Vorgangsleiste:** Beim Aufwecken aus dem Bildschirmschoner und auf der Startseite (`/terminal/info`) zeigt das Terminal die offenen **Störungen, Tickets und fälligen Wartungen** (heute fällig oder überfällig, dazu laufende und wartende) seiner Anlage und der Unteranlagen. Auf schmalen Bildschirmen steht die Leiste oben (höchstens die halbe Höhe, blätterbar), auf breiten (ab 1200 px oder quer mit genug Breite) als linke Spalte. Je Eintrag: **Details** öffnen, **Ergänzen** (Kommentar oder Maßnahme), **Starten** bzw. **Warten** und **Fertig melden**. Die Leiste hängt am Schalter **Vorgänge** (kein neuer Schalter) und nutzt die Schreibwege der Vorgänge: nur in der Gerätesitzung, Betriebsart „Ohne Karte“ / „Nur mit Karte“, Flag „Freier Terminal-Benutzer“, mit Karte die eigenen Rechte der Person. Jeder Schritt steht mit Herkunftsmarke („am Terminal gewählt“ bzw. „mit Karte“) im Verlauf. **Fertig melden** verlangt immer eine Person – die Kartenperson oder eine Person aus der Auswahl; anonym geht es nicht. Danach läuft der gewohnte Abschluss-Assistent mit Einmal-Token, bei Wartungen mit der Checkliste. Die Leiste aktualisiert sich alle 30 Sekunden.
- **Terminal, Personenauswahl:** Wer am Terminal gewählt werden kann (Vorgänge und Vorgangsleiste), ist jetzt die Vereinigung aus den Abteilungen des Terminals, den im Abschnitt „Freier Terminal-Benutzer“ eingestellten **Gruppen, Abteilungen und einzelnen Personen**, den Inhabern des Rechts **„Am Terminal auswählbar“** (in der Abteilung der Terminal-Anlage) und – immer – den Personen der Abteilung **„Instandhaltung“** (bisher nur als Ersatz, wenn die Abteilungen des Terminals niemanden hatten). Es zählen nur aktive Mitarbeitende, keine Systembenutzer, Bots oder Betrachter. Der Server nimmt als Zuweisung genau diese Menge an.

### Geändert

- **Terminal, Freier Terminal-Benutzer:** Zu den Terminalfunktionen des Flags gehören nun auch Wartungen für die Vorgangsleiste (`maintenance.view`, `maintenance.edit`, `maintenance.complete`), mit denselben Grenzen wie bisher (Gerätesitzung, Anlagenbaum, keine Wirkung im übrigen PDH).
- **Terminal, Vorgänge:** Der Hinweis „Keine Personen in den Abteilungen des Terminals – Instandhaltung“ entfällt, weil die Instandhaltung immer zur Auswahl gehört.

### Sicherheit

- Neues Recht **„Am Terminal auswählbar“** (`terminal.selectable`, Kategorie „Infrastruktur & Anlagen“, in Rollen und als Einzelberechtigung abteilungsbezogen vergebbar, keiner Rolle vorbelegt): Es macht eine Person nur in der Personenauswahl der Terminals sichtbar, deren Anlage in der Abteilung des Rechts liegt. Es gibt keine weiteren Rechte, zeigt keine zusätzlichen Daten und ändert nichts an den Rechten der Person.

## [0.82.51] – 2026-11-24

### Neu

- **Anlagen, Arbeitszeiten:** Jede Anlage hat den neuen Reiter **Arbeitszeiten**. Je Wochentag legst du eine oder mehrere Schichten an (Name, Beginn, Ende – das Ende darf nach Mitternacht liegen), jede mit beliebig vielen Pausen. **Ausnahmen** je Datum: geschlossen (Feiertag, Betriebsferien) oder mit anderen Schichten. Die Zeiten gelten wie die Rüsttasten auch für alle Unteranlagen; mit **Eigene Arbeitszeiten** überschreibt eine Anlage sie. Optional übernimmst du die Schichten eines Schichtmodells aus der Schichtplanung. Ändern darf, wer Infrastruktur bearbeiten darf (in der Abteilung der Anlage).
- **Stillstände, Anteil an der Arbeitszeit:** Die Seite Stillstände zählt jetzt nur Stillstand innerhalb der Arbeitszeit der Anlage (ohne Pausen und Zeit außerhalb der Schichten) und zeigt je Grund sowie je Anlage und Grund den **Anteil an der Arbeitszeit**. Mit **Zeitbasis: Gesamte Zeit (Rohsummen)** siehst du alle Stillstände ungekürzt wie bisher. Anlagen ohne Arbeitszeiten zählen mit der ganzen Dauer.

## [0.82.50] – 2026-11-24

### Neu

- **Rüstzeiten, Auswertung:** Im Arbeitsbereich Rüstzeiten öffnet **Auswertung** (`/setup/report`) die abgeschlossenen Rüstzeiten je Anlage und Grund (Anzahl, Gesamtdauer, Ø Dauer, Anteil), geordnet nach dem Anlagenpfad. Ein **Kreisdiagramm** zeigt den Anteil der Rüstgründe an der Gesamtdauer, für alle Anlagen und – per Auswahl – für jede einzelne Anlage; die Prozentwerte ergeben immer 100 %. Es zählen nur Anlagen, für die das Recht „Rüstzeiten: ansehen“ in der Abteilung der Anlage besteht.
- **Infobildschirm, Statistik Rüstzeiten:** Die Folie zeigt neben dem Säulendiagramm dasselbe Kreisdiagramm mit Auswahl „Alle Anlagen“ / je Anlage. Berechtigung und Abteilungsgrenzen bleiben wie bisher.

### Geändert

- **Terminal, Anmeldung ohne Kartenleser:** Das Ziffernfeld (0–F) ist eingeklappt. Zu sehen sind nur das Feld „Kartennummer eingeben“ und der Knopf „Mit Benutzer und Passwort“. Das Ziffernfeld (bei „Karte und PIN“ mit PIN-Feld) klappt erst auf, wenn das Kartenfeld angetippt wird, und wieder zu nach **OK**, mit **Schließen**, nach erfolgreicher Anmeldung und bei der Rückkehr zum Schoner. Die Bildschirmtastatur erscheint weiter nur nach einer echten Berührung.

## [0.82.49] – 2026-11-24

### Behoben

- **Planer, Reiter „Wartung“:** Wer an einem Wartungsauftrag nur den Tag ändert, merkt die Person nicht mehr als „von Hand besetzt“ – eine geänderte Besetzung des Plans kommt wieder am Auftrag an, und die Person bekommt keine zweite Nachricht „zugewiesen“.
- **Verlauf der Wartung:** Beim Besetzen im Kalender und im Planer stehen im Verlauf Namen von Person und Gruppe statt Kennungen.
- **Kalender, Fenster zum Besetzen:** Das Fenster öffnet mittig, sein Titel enthält den Zieh-Hinweis nicht mehr, und nach einer Fehlermeldung bleibt es offen.
- **Geplante Wartungstermine:** Wird aus einem Termin ein Auftrag, während ihn jemand verschiebt oder besetzt, meldet PDH das, statt „gespeichert“ zu zeigen.
- **Wartung, stündlicher Abgleich:** Ein einzelner Plan mit Fehler hält die Aufträge und Jahrespläne der übrigen Pläne nicht mehr auf; das Server-Protokoll nennt den Plan.
- **Leitstand am Handy und Tablet:** Die Knöpfe der Kopfzeile brechen bis 1050 px Breite um, die Seite läuft nicht mehr über den Rand.

## [0.82.48] – 2026-11-23

### Neu

- **Wartung, Jahresplan erzeugen:** Am Wartungsplan (und für alle aktiven Pläne auf einmal) plant der Knopf „Jahresplan erzeugen“ die Termine der nächsten 12 Monate; PDH verlängert den Jahresplan jeden Tag selbst.
- **Kalender, Ebene „Wartungstermine“:** Geplante Termine stehen gestrichelt im Kalender und im Leitstand-Kalender; mit „Wartung bearbeiten“ lassen sie sich per Ziehen verschieben, per Klick mit Person und Gruppe besetzen und mit „Zurück zum Plan“ zurücksetzen.
- **Wartungsregeln:** Unter „Regeln & Einstellungen“ der Wartung steht der Vorlauf für den Durchführungsauftrag in Arbeitstagen (Vorgabe 5); jeder Plan kann einen eigenen Vorlauf haben.
- **Geplante Termine überall:** Planer-Reiter „Wartung“, Infobildschirm-Folie „Wartungsplanung“ („Geplant“), Zeitstrahl, „Mein Kalender“ und Outlook zeigen die geplanten Wartungstermine; im Kalender und Planer zählen sie bei Abwesenheit und „ohne Schicht“ mit.
- **Nachricht beim automatischen Auftrag:** Entsteht ein Wartungsauftrag mit dem Vorlauf, bekommen die zugewiesene Person bzw. die Mitglieder der Gruppe eine Nachricht.

### Geändert

- **Wartung, Folgeauftrag:** Der nächste Durchführungsauftrag entsteht erst mit dem Vorlauf vor dem Termin, nicht mehr sofort nach dem Abschluss.
- **Wartung, Vorlauf in Arbeitstagen:** Der Vorlauf eines Plans zählt Arbeitstage (ohne Wochenende, Feiertage und Betriebsruhe) statt Kalendertage; vorhandene Werte wurden umgerechnet.
- **Nach dem Abschluss:** Assistent, Rückmeldung und Auftragsseite nennen den nächsten Termin und „Auftrag entsteht am …“.
- **Wartung bei verspätetem Abschluss:** Dabei übersprungene geplante Termine gelten als „entfallen“ und stehen so im Jahresplan.

## [0.82.47] – 2026-11-23

### Neu

- **Terminal, „Freier Terminal-Benutzer“:** Bei den Stammdaten des Terminal-Benutzers gibt es den Schalter „Freier Terminal-Benutzer“ (nur Benutzerverwaltung, nur für Terminal-Systembenutzer, Änderung steht im Verlauf). Ist er an, darf das Terminal in seiner Anlage und darunter Störungen, Tickets und Aufgaben ansehen und bearbeiten (starten, warten, beenden, Abschluss-Assistent), rüsten, Stillstände melden und HMIs ansehen – ohne dass die Rolle diese Rechte einzeln bringt. Grenzen: nur Terminalfunktionen, nur im Anlagenbaum des Terminals, nur am gekoppelten Gerät, in „Nur mit Karte“ nur mit angemeldeter Karte, nie Bedienen von HMIs. Wo die Kartenperson mit ihren eigenen Rechten handelt (Vorgänge mit Karte, HMI „nur mit Karte“), zählt das Flag nicht; eine Karte nimmt dem Terminal aber nie Rechte (Rüsten, Stillstand, Melden, HMI „jeder“). Im übrigen PDH ändert sich nichts. Vorgabe: aus.
- **Terminal, Vorgänge:** Vorgänge, die man nicht bearbeiten darf, bleiben antippbar und nennen den Grund („Keine Berechtigung: <Recht> in Abteilung <Name>“ bzw. „Nur mit Karte – bitte Karte vorhalten“), statt nichts zu tun.

## [0.82.46] – 2026-11-23

### Behoben

- **Terminal, Vorgänge:** Hat keine Abteilung des Terminals wählbare Personen, zeigt die Auswahl „Wer arbeitet daran?“ ersatzweise die Personen der Abteilung „Instandhaltung“ (erkannt am Namen) und weist darauf hin. Nur die gezeigten Personen sind auch als Zuweisung erlaubt. Gibt es keine solche Abteilung, bleibt die Auswahl leer, mit klarer Meldung.
- **Terminal, Bildschirmtastatur:** Die Tastatur ging beim Öffnen von Seiten (z. B. Stillstand) kurz auf und wieder zu, obwohl niemand ein Feld berührt hatte. Sie erscheint jetzt nur noch, wenn ein Feld tatsächlich angetippt wurde – nicht mehr bei Fokus, den die Seite oder der Browser selbst setzt.

## [0.82.45] – 2026-11-23

### Neu

- **Berechnete Werte (virtuelle Messwerte):** Unter Import gibt es die eingebaute Verbindung „Berechnete Werte“. Dort rechnest du einen Wert aus anderen Werten – z. B. die Gesamtleistung einer Halle, einen Wirkungsgrad oder „Anlage läuft“. Der berechnete Wert lässt sich danach nutzen wie jeder andere: als Export-Feld, als Quelle einer Messstelle und im Copilot.
- **Formelgenerator:** Eingangswerte suchen und anklicken (in der Formel heißen sie A, B, C …), Rechenzeichen und Funktionen per Knopf einsetzen. Unter der Formel steht sofort, ob sie stimmt, und die Probe mit den Werten von jetzt.
- **Mehr Rechenumfang:** Vergleiche, Potenz und die Funktionen MIN, MAX, SUMME, MITTELWERT, BETRAG, RUNDEN, WURZEL, WENN, UND, ODER und NICHT. Englische Namen wie in Excel gelten auch.
- **Formel zu einem Stichtag ändern:** Eine geänderte Formel gilt sofort oder ab einem Datum („gültig ab“). Jede Fassung zeigt, wer sie wann angelegt hat; geplante Fassungen lassen sich ändern und löschen.
- **Kein Wert statt falscher Zahl:** Fehlt ein Eingangswert, ist er keine Zahl oder älter als das Höchstalter (vorbelegt mit 10 Minuten), bleibt der berechnete Wert leer und nennt den Grund.
- **Copilot:** Auf der Seite „Berechnete Werte“ schlägt der Copilot berechnete Werte und neue Formeln vor – mit Formel und Probe in der Änderungsliste. Angelegt wird erst mit „Übernehmen“; löschen macht er nie.

### Geändert

- Ein Wert, der in einer geltenden oder geplanten Formel als Eingangswert steht, lässt sich nicht mehr löschen – auch nicht zusammen mit seiner Verbindung oder einer gespeicherten Abfrage. Das PDH nennt die berechneten Werte, die ihn brauchen.
- Energiedaten: Ein berechneter Wert ist als Quelle einer Messstelle wählbar (Momentanwert und Zählerstand, nicht Verbrauch). Die Formeln der Messstellen selbst bleiben bei + − × ÷.

### Behoben

- Beim Löschen einer gespeicherten Abfrage „samt Zuordnungen“ ging ein Fehler beim Löschen der Zuordnungen unter. Jetzt bleibt die Abfrage stehen und das PDH meldet den Fehler.

### Sicherheit

- Berechnete Werte anlegen, ändern und löschen darf, wer „Import verwalten“ hat – und zwar an der Anlage des Werts. Gilt das Recht nur in einer Abteilung, sind Werte an Anlagen anderer Abteilungen gesperrt, auch das Verschieben dorthin. Es gibt kein neues Recht.

## [0.82.44] – 2026-11-23

### Neu

- **Infobildschirm: Folien „Aufgaben“ und „Projekte im Jahresband“.** Die **Aufgabenfolie** zeigt offene Aufgaben mit Fälligkeit von dieser Woche bis zu einem Ende, das du wählst (Ende dieser Woche, 2, 4, 8 oder 12 Wochen oder ein festes Datum), nach Woche und Tag gruppiert, je Aufgabe mit Titel, Anlage, Zuständigen, Fälligkeit und Status. **Überfällige** offene Aufgaben stehen oben und sind als „überfällig“ gekennzeichnet. Die **Projektfolie** zeigt ein Jahresband mit Monatsspalten und je Projekt einem Balken von Start bis Ende (Farbe nach Status, rote Linie für heute). Du wählst das aktuelle Jahr, das nächste Jahr oder „ab heute 12 Monate“ (kann zwei Kalenderjahre überspannen) und ob nur aktive Projekte erscheinen. Je Seite stehen höchstens 14 Balken; weitere Seiten wechseln automatisch (mindestens 4 s je Seite, die Anzeige verlängert sich bei Bedarf).
- Wie bei den Planungsfolien wählst du die **Abteilungen** (leer = alle); am Terminal gilt die Schnittmenge mit den Abteilungen des Terminals, und gezeigt wird nur, wofür der Terminal-Benutzer in der Abteilung **Aufgaben ansehen** bzw. **Projekte ansehen** hat. Die Abteilung eines Datensatzes ist die seiner Anlage; ohne Anlage erscheint er nur bei einem Recht ohne Abteilungsgrenze. Die Folien stehen nicht im Zwischenspeicher des Geräts und entfallen ohne Verbindung wie Website-Folien.
- Migration 210: Spalten `task_range`, `task_until`, `year_mode` und `only_active` an `terminal_slides`, erweiterte Folienart-Prüfung (alle bisherigen Arten bleiben). Nur hinzufügend; vorhandene Folien und ältere Stände bleiben gültig.
- Handbuch, Kapitel „Infobildschirm“: die neuen Folienarten beschrieben.

## [0.82.43] – 2026-11-23

### Neu

- **Terminal: Zahnrad zur Verwaltungsseite.** In **Gekoppelte Geräte** und in der Liste der Kiosk-Terminals öffnet ein Zahnrad die Verwaltungsseite des Terminals in einem neuen Tab. Das Terminal meldet seine Adresse ab Version 0.4.5 selbst; bei älteren Terminals ist das Zahnrad grau. Die Verwaltungsseite fragt nach ihrem eigenen Administrator-Passwort, und beim ersten Besuch warnt der Browser vor dem selbst signierten Zertifikat.

## [0.82.42] – 2026-11-23

### Neu

- **Infobildschirm: Planungsfolien.** Vier neue Folienarten aus dem Planer, jede eine eigene Folie: **Schichtplan** (Personen je Schicht und Tag), **Abwesenheiten**, **Dienste und Bereitschaft** (Sonderdienste je Dienstart) und **Wartungsplanung** (offene Wartungsaufträge nach Fälligkeit). Je Folie wählst du den **Zeitraum** (heute, diese Woche, nächste Woche oder die nächsten N Tage, N von 1 bis 31) und die **Abteilungen** (mehrere möglich, leer = alle). Am Terminal gilt zusätzlich die Abteilungsgrenze des Terminals (Schnittmenge), und gezeigt wird nur, wofür der Terminal-Benutzer in der Abteilung das Recht hat (Planer ansehen bzw. Wartung ansehen). Bei Abwesenheiten steht nur „abwesend“, Art und Grund verlassen den Server nie. Hat ein globales Terminal weder Anlage noch Abteilungs-Einstellung, zeigt die Folie alle Abteilungen, die der Terminal-Benutzer sehen darf (Personen und Anlagen ohne Abteilung nur, wenn das Recht überall gilt). Die Wartungsplanung zeigt auch überfällige offene Aufträge, als „Überfällig“ markiert. Die Folien stehen nicht im Zwischenspeicher des Geräts und entfallen ohne Verbindung wie Website-Folien.
- Migration 208: Spalten `plan_range`, `plan_days` und `department_ids` an `terminal_slides`, erweiterte Folienart-Prüfung. Nur hinzufügend; vorhandene Folien und ältere Stände bleiben gültig.
- Handbuch, Kapitel „Infobildschirm“: die neuen Folienarten beschrieben.

## [0.82.41] – 2026-11-23

### Neu

- **Terminal: Schichtplan.** Neue Funktion **Schichtplan** (Schalter beim Systembenutzer und am Terminal, Grundwert an; Migration 207) mit Kachel auf der Seite „Neu“ und der Seite `/terminal/schichtplan`: heute und die Woche (diese oder nächste) je Abteilung des Terminals, mit Name und Schicht je Tag aus dem Planer (nur veröffentlichte Pläne) sowie den Sonderdiensten. Wählbar sind nur Abteilungen des Terminals, für die der Terminal-Benutzer `shifts.view` hat; eine andere Abteilung wird abgewiesen. Nur lesend, ohne Anmeldung.
- **Datenschutz:** Abwesende erscheinen am Terminal nur als „abwesend“. Die Art der Abwesenheit (Urlaub, Krank, Schulung …) und Notizen werden nicht gelesen und verlassen den Server nicht.
- Handbuch, Kapitel „Anlagenterminal“: Schichtplan ergänzt.

## [0.82.40] – 2026-11-23

### Neu

- **Terminal: Vorgänge.** Neue Kachel und Seite **Vorgänge** am Anlagenterminal: offene Störungen, Tickets und Aufgaben der Anlage und ihrer Unteranlagen mit Stand (offen, in Arbeit, wartet). Einen offenen Vorgang antippen, Mitarbeitende wählen (mehrere), **Starten** – der Vorgang geht auf „In Arbeit“ und die Personen werden zugewiesen. Einen laufenden Vorgang antippen: **Warten (geht noch weiter)** setzt ihn auf „Wartet“ (Zuweisung bleibt), **Beenden** öffnet bei Störungen und Tickets den Abschluss-Assistenten (wie im Leitstand), bei Aufgaben ist sie danach erledigt. Eine vorgehaltene Karte öffnet den Stand der Person mit ihren laufenden Vorgängen (Beenden, Warten) und wählt sie in der Auswahl vor.
- **Einstellung „Bearbeiten am Terminal“** beim Systembenutzer: **Ohne Karte (Eingewöhnung)**, Vorgabe für alle bestehenden Terminals – am Terminal darf jede Person durch Wählen der Mitarbeitenden starten, warten lassen und beenden (Rechte des Terminal-Benutzers in der Abteilung der Anlage, nur in der Gerätesitzung) – oder **Nur mit Karte** (ohne Karte nur Ansicht; mit Karte handelt die Person mit ihren eigenen Rechten). Die Rolle „Terminal“ hat die Rechte zum Beenden und für Aufgaben nicht von Haus aus; der Betreiber vergibt sie bei Bedarf.
- **Einstellung „Abteilungen des Terminals“** beim Systembenutzer: aus diesen Abteilungen stammen die wählbaren Mitarbeitenden (Vorgabe: Abteilung der Terminal-Anlage). Auch für weitere Terminalfunktionen gedacht.
- **Schalter „Vorgänge“** in den Funktionen des Terminals (Grundwert an). Der Schalter steht im Funktionen-Abgleich; ältere Terminals kennen ihn nicht und schicken ihn nicht, unbekannte Schlüssel in der Anfrage werden wie bisher übergangen.
- **Verlauf mit Herkunft.** Jeder Schritt am Terminal steht im Verlauf des Vorgangs mit den gewählten Personen, dem Terminal als Ort und der Herkunft „am Terminal gewählt“ oder „mit Karte“ (neue Felder `origin_via`, `place`, `people_ids` im Verlauf, für Auswertungen filterbar).
- **Handeln im Namen anderer ist gekennzeichnet.** Bei „Ohne Karte“ steht im Verlauf, in der Maßnahme und in den Zeiteinträgen des Abschluss-Assistenten ausdrücklich „am Terminal gewählt, nicht selbst angemeldet“. Wird ein Vorgang am Terminal neu gestartet und fallen früher gewählte Personen weg, nennt der Verlauf sie („nicht mehr dabei“).
- **Abschluss-Token des Terminals** (Sicherheit): Laufzeit 5 Minuten, gilt nur zusammen mit der Gerätesitzung dieses Terminals (auch für die Material-Schnittstelle), bei „mit Karte“ nur bei weiterhin angemeldeter Kartenperson, ist einmalig (nach dem Abschluss verbraucht) und es gilt nur das jeweils neueste Token je Vorgang. Die Kennung liegt in `app_settings` (Schlüssel `tcomplete:…`), ohne neues Schema.
- Migration 206 (nur hinzufügend). Handbuch, Kapitel „Anlagenterminal“, um „Vorgänge am Terminal“ ergänzt.

## [0.82.39] – 2026-11-23

### Behoben

- **Terminal: Anmeldedialog nur auf Klick.** Der Dialog **Mit Benutzer und Passwort** öffnet sich nur noch, wenn man den Knopf antippt. Bisher ging er bei Anmeldeart „Benutzer und Passwort“ ohne erkannten Kartenleser von selbst auf und nach jedem Leser- oder Einstellungsereignis wieder, also praktisch bei jeder Berührung.

## [0.82.38] – 2026-11-23

### Neu

- **Gekoppelte Terminals löschen.** Beim Systembenutzer gibt es in der Karte „Gekoppelte Geräte“ bei **gesperrten** Geräten den Knopf **Löschen** (mit Bestätigung, gleiches Recht wie „Sperren“). Das Gerät und alles, was an ihm hängt (PDH-Sitzungen am Terminal), wird entfernt; ein aktives Gerät lässt sich nicht löschen. Im Verlauf des Systembenutzers steht „Terminal gelöscht“ mit Name und Person.
- **Umzug beim erneuten Koppeln.** Die Kopplungsschnittstelle nimmt die freiwillige Angabe `previous` (`device_id` und altes `secret`) an. Passen beide, wird der alte Eintrag des Terminals – aktiv oder gesperrt, bei jedem Systembenutzer – in derselben Transaktion durch den neuen ersetzt; die Antwort enthält dann zusätzlich `"moved": true`. Beide Systembenutzer bekommen einen Verlaufseintrag („umgezogen zu …“, „übernommen von …“). Fehlt die Angabe oder passt sie nicht, wird ganz normal gekoppelt, ohne Fehler und ohne Unterschied in der Antwort. Ältere Terminals ohne `previous` arbeiten unverändert.
- Handbuch, Kapitel „Anlagenterminal“: Abschnitt „Gerät sperren“ um Löschen und Umzug ergänzt.

## [0.82.37] – 2026-11-23

### Neu

- **PDH-App: Arbeiten ohne Verbindung (Server-Seite).** Jeder schreibende Schritt der App trägt eine vom Telefon vergebene Kennung und wird **genau einmal** ausgeführt; der Merkzettel dazu wird jetzt **90 Tage** aufbewahrt statt 10 Minuten. Reißt die Verbindung nach dem Senden ab, kann die App den Schritt auch nach Tagen wiederholen, ohne dass etwas doppelt entsteht.
- **Zusammenführen bei Änderungen im Web.** Der Status im PDH gilt: Ein offline gedrücktes „Starten“ oder „Abschließen“ entfällt, wenn der Vorgang inzwischen anders steht; die App bekommt einen Hinweis, der auch im Verlauf des Vorgangs steht. Kommentare, Maßnahmen und Abschlusstexte werden an den Vorgang angehängt, auch an geschlossene. Eine offline gemeldete Störung wird an eine beim Eintreffen offene Störung derselben Anlage angehängt, statt eine zweite anzulegen.
- **Anlagenliste für die App** (`GET /api/app/v1/assets`): Die App lädt die Anlagen ihres Bereichs (höchstens 5000, mit Pfad) in den Offline-Speicher, damit Störungen auch ohne Verbindung gemeldet werden können. Ausgeblendete Anlagen fehlen samt Unteranlagen. Ohne Recht zum Melden bleibt die Liste leer.
- Entfällt ein offline gedrücktes „Starten“, weil ein noch offener Vorgang inzwischen anders steht, bekommen die zugewiesenen Personen (bei Aufgaben alle Zugewiesenen) eine PDH-Nachricht und je nach Einstellung eine E-Mail, dass jemand in der App mitarbeiten wollte, und können diese Person beim Abschließen als mitarbeitend eintragen.
- Handbuch, Kapitel „PDH-App“: neuer Abschnitt „Mit der App ohne Verbindung arbeiten“.

### Sicherheit

- Schritte aus dem Offline-Speicher prüfen die Rechte **beim Eintreffen**, nicht zum Zeitpunkt der Eingabe: Ist ein Recht entzogen oder das Telefon gesperrt, wird der Schritt abgelehnt und mit Grund angezeigt – auch beim Nachtrag auf einem inzwischen geschlossenen Vorgang (Maßnahme, Abschluss und Annehmen brauchen dasselbe Recht wie am offenen). Die Anlagenliste hält die Abteilungsgrenzen ein.

## [0.82.36] – 2026-11-23

### Behoben

- **Zuordnungen vorschlagen am Handy und Tablet:** Die Liste war eine breite Tabelle – neben der Quelle musste man weit zur Seite rollen, um Anlage, Bezeichnung und Notiz zu sehen. Bis 900 px Breite stehen die Angaben einer Zeile jetzt untereinander; lange Quellnamen brechen um.
- Der Hinweis „Auf dieser Seite gehen Quellwerte und Anlagennamen an Anthropic“ in der Copilot-Leiste einer Verbindung erscheint nur noch, wenn der Copilot mit Claude (Anthropic) läuft. Mit Ollama oder ohne Copilot stimmte er nicht.

### Sicherheit

- **Internetsuche des Copilot getrennt von den Betriebsdaten:** Auf der Seite einer Verbindung sucht der Copilot nur noch im Internet, wenn man unter dem Eingabefeld „Im Internet nach einer Vorlage suchen“ anhakt. Die Suche läuft als eigener Schritt und kennt nur die gestellte Frage und die Art der Verbindung – keine Quellwerte, Anlagennamen oder Einstellungen. Der Schritt, der die PDH-Daten liest und den Vorschlag baut, hat keinen Internetzugang. Bisher hielt den Copilot nur eine Anweisung davon ab, Betriebsdaten in eine Suche zu schreiben.

## [0.82.35] – 2026-11-23

### Neu

- **Zuordnungen vorschlagen:** Im Reiter „Zuordnungen“ (beim Export „Felder“) einer Verbindung listet der Knopf „Zuordnungen vorschlagen“ alle noch offenen Quellwerte – MQTT-Themen, Spalten aus Excel/CSV und Abfragen, OPC-UA-Knoten – und schlägt je Zeile Anlage, Bezeichnung und Einheit vor. Ändern, abwählen, „Ausgewählte übernehmen“. Das geht ohne Copilot und ohne Internet.
- **Copilot ordnet zu:** Auf der Seite einer Verbindung versteht der Copilot Aufträge wie „Ordne alle Themen von Halle 2 den Pressen zu“ oder „Warum kommt hier nichts an?“. Er antwortet mit einer Änderungsliste (+ neu, ~ geändert, = unverändert, – wird nicht angefasst) samt Begründung; angelegt wird erst mit „Übernehmen“. Löschen schlägt er nur vor – gelöscht wird von Hand. Nur mit Claude (Anthropic-Schlüssel).
- **Vorlagen aus dem Internet:** Auf einer Verbindungsseite sucht der Copilot auf Wunsch z. B. die Modbus-Registertabelle eines Zählers oder die MQTT-Themen eines Geräts und macht daraus einen Vorschlag. Die Quellen stehen als Links dabei.

### Geändert

- Legt man eine Zuordnung von Hand an, die es an der Verbindung schon gibt (gleiche Quelle, gleiche Anlage), kommt jetzt eine Meldung, statt dass sie doppelt entsteht.
- Ein Vorschlag des Copilot gehört der Person, die gefragt hat, und gilt 24 Stunden (Migration 204). Auf dem Spiegelserver und während der Wartung wird nichts übernommen.

### Behoben

- „Vorlage anwenden“ legte die Zuordnungen bzw. Felder einer Vorlage nicht an (nur die Abfragen kamen an). Jetzt werden sie übernommen; die Meldung nennt, was übersprungen wurde.

### Sicherheit

- Zuordnungen lassen sich nur noch an Anlagen der eigenen Abteilung anlegen und löschen: Wer „Import verwalten“ bzw. „Export verwalten“ nur in einer Abteilung hat, kann Werte nicht mehr Anlagen anderer Abteilungen zuordnen – von Hand, über die Vorschlagsliste, über den Copilot, mit dem TIA-Baustein („Zuordnungen anlegen“) und mit „Vorlage anwenden“.
- Themen, Knoten und Spalten direkt vom Gerät liest der Copilot nur für Personen, die die Verbindung ausführen oder bearbeiten dürfen. Wer sie nur sehen darf, bekommt die Spalten gespeicherter Abfrage-Ergebnisse.
- Kennwörter, Schlüssel und Tokens einer Verbindung gehen nie an den Copilot – auch nicht, wenn sie in einer Fehlermeldung stehen oder in einer Adresse stecken (Kennwort im Benutzerteil, Parameter wie „apikey“ oder „token“). Quellwerte, Anlagennamen und die übrigen Einstellungen der Verbindung gehen auf dieser Seite an Anthropic; der Hinweis steht unter dem Eingabefeld.

## [0.82.34] – 2026-11-23

### Neu

- **Infobildschirm: Folie „Website“.** Eine Webseite lässt sich als Folie zeigen (Adresse mit http:// oder https://, Anzeigedauer wie bei den anderen Folien, optional alle n Minuten neu laden). Sie läuft in einem abgeschotteten Rahmen ohne Kamera, Mikrofon, Standort, Downloads, Formulare und Fenster, nur solange die Folie zu sehen ist, und ist nicht bedienbar (Tippen blättert weiter). Im Formular zeigt „Vorschau“ die Seite im selben Rahmen; ein Hinweis erinnert, dass viele Websites das Einbetten verbieten. Ohne Verbindung wird die Folie übersprungen. Migration 203.

### Sicherheit

- Website-Folien nehmen nur http- und https-Adressen ohne Zugangsdaten an (höchstens 2048 Zeichen); die eigene PDH-Adresse ist nicht erlaubt. Die Seiten des Infobildschirms dürfen nur PDH, Grafana und die Adressen aktiver Website-Folien einbetten.

## [0.82.32] – 2026-11-22

### Neu

- **Herkunft von Tickets und Störungen:** Jeder Vorgang merkt sich, woher er kam – Easy-Modus, Anlagenterminal (mit seiner Anlage), App, Fremdsystem über den Abgleich (z. B. „SAP PM“), Alarm (Energiedaten, IT-Netz) oder das PDH selbst (Firewall-Freigabe, Rüstzeit). Sie steht als Schild in den Listen und oben auf der Seite des Vorgangs.
- **Startseite:** „Offene Tickets“ und „Aktive Störungen“ zeigen unter der Zahl, woher die offenen Vorgänge kommen („davon 3 aus SAP PM · 2 aus der App · 1 vom Terminal“); „Aktuelle Störungen“ und „Mir zugewiesen“ zeigen die Herkunft als Schild.
- **Startseite: Hintergrundfarbe je Kachel.** Unter „Dashboard anpassen“ → Einstellungen der Kachel einen hellen Hintergrund wählen (Hellblau, Mint, Hellgrün, Hellgelb, Pfirsich, Rosé, Flieder, Hellgrau); im dunklen Modus erscheint derselbe Ton gedämpft.

### Geändert

- Vorhandene Tickets und Störungen bekommen ihre Herkunft nachträglich, soweit sie sich erkennen lässt (Abgleich, App, Alarm, Terminal, Easy-Modus, Firewall-Freigabe, Rüstzeit). Migration 202.

### Sicherheit

- Den Namen eines Fremdsystems sieht nur, wer den Abgleich in der Abteilung dieses Fremdsystems sehen darf; sonst steht dort „Fremdsystem“. Die Zählung in den Kacheln gilt nur für Vorgänge der eigenen Abteilungen.

## [0.82.31] – 2026-11-22

### Neu

- **Terminal: Funktionen ein- und ausschalten.** Beim Terminal-Benutzer (Benutzerdetail) lassen sich **Störung, Ticket, Rüsten, Stillstand, HMI, Wartungen** und die **Folienschau als Bildschirmschoner** einzeln abschalten; eine ausgeschaltete Funktion verschwindet von der Seite **Neu**, ihre Seiten antworten mit „nicht gefunden“ (GET und POST). Die Schalter werden mit der Admin-Seite des PDH-Terminals abgeglichen: je Schalter gewinnt die **jüngere Änderung**, bei gleichem Zeitpunkt PDH, Zeitpunkte mehr als 5 Minuten in der Zukunft gelten als Serverzeit. Neue Schnittstelle `PUT /api/terminal/v1/functions`; `GET /api/terminal/v1/device` und das Ereignis `settings` tragen die neuen Felder `functions` und `theme`; der Ereigniskanal `/terminal/events` nimmt auch das Geräte-Geheimnis an. Die Folienschau behält ihr Feld `saver_slides` (ältere Terminals). Migration 201.
- **Terminalseiten in den PDH-Farben.** Hintergrund und Farben der Terminalseiten entsprechen dem übrigen PDH, **hell oder dunkel** (Einstellung beim Terminal-Benutzer); das Terminal bekommt dieselben Farben für seine eigenen Seiten.
- **Kiosk-Terminals: PDH-Terminals.** Die Liste zeigt die gekoppelten PDH-Terminals mit Typ, Version, Online-Status und Kopplung und verweist auf ihre Einstellungen.
- **Bildschirmtastatur am Terminal.** Auf dem Gerät erscheint die Tastatur beim Antippen eines Eingabefelds und verschwindet danach wieder.

### Geändert

- Nur hinzufügend: ältere Terminals und ältere Stände arbeiten in jeder Kombination weiter, vorhandene Werte (auch die Folienschau) bleiben erhalten.

## [0.82.30] – 2026-11-22

### Neu

- **Stillstandsgründe.** Neuer Katalog der Gründe (**Infrastruktur** → Karte **Stillstandsgründe**) und an jeder Anlage der Reiter **Stillstandsgründe**: Gründe zuordnen; eine Zuordnung an einer Halle oder Linie gilt auch für alle Anlagen darunter (wie die Rüsttasten). Vorgabe-Gründe: Störung / Defekt, Material fehlt, Kein Personal, Geplanter Stillstand – sie müssen erst Anlagen zugeordnet werden (Karte im Katalog oder Reiter an der Anlage), vorher zeigt das Terminal sie nicht. Neue Rechte `downtime.view`, `downtime.edit` (Stillstände erfassen, Katalog pflegen) und `downtime.admin` (Gründe löschen); sie folgen aus „Anlagen sehen/bearbeiten“, die Rolle Terminal bekommt ansehen und erfassen. Migrationen 198 bis 200.
- **Terminal: Stillstand melden.** Die Kachel **Stillstand** auf der Seite **Neu** (bisher nur ein Platzhalter) öffnet die Seite **Stillstand**: erst die Anlage wählen (Ebene für Ebene), dann den **Grund**; **Ende** beendet den Stillstand. Die Anmeldung per Karte ist freiwillig: ohne Karte meldet der Terminal-Benutzer (nur in der Gerätesitzung des Terminals, mit freiwilligem Kürzel/Name), mit Karte die Person. Es gilt `downtime.edit` des Terminal-Benutzers für die Abteilung der Anlage. An einer Anlage läuft höchstens ein Stillstand.
- **Auswertung der Stillstände.** Neue Seite **Stillstände** (Arbeitsbereich): Anzahl, Gesamtdauer und mittlere Dauer je Grund für 7 Tage, die letzten 5 Wochen oder 90 Tage, auf Wunsch für eine Anlage samt Unteranlagen; es zählen nur Anlagen, für die das Recht `downtime.view` gilt. Dazu die neue Folienart **Statistik Stillstände** im Infobildschirm (Kennzahlen und Minuten je Grund).

### Geändert

- Ältere Stände und vorhandene Daten bleiben unberührt: der Grund eines Stillstands ist ein freier Verweis (darf leer sein, auch wenn der Grund später gelöscht wird), Migrationen nur hinzufügend.

## [0.82.29] – 2026-11-22

### Neu

- **Netzwerk: Freigabe für ESPPDH-Updates in UniFi anlegen.** Beim Netz der ESPPDH-Geräte legt ein Knopf in UniFi die Firewall-Regel an, damit der Server neue Firmware übers Netz aufspielen kann: Erlauben, nur TCP-Port 3232 und 8266, nur von den Servern zum Adressbereich des Netzes. Liegt der Server im selben Netz oder in derselben Firewall-Zone, braucht es keine Regel; das PDH sagt das.
- **Ticket an die IT, wenn das nicht geht:** Ist UniFi nicht eingerichtet, zu alt (vor UniFi Network 10) oder darf der Schlüssel das nicht, legt das PDH ein Ticket mit Netz, Adressbereich, Server-Adressen, Ports und Grund an – je Netz nur eines, solange es offen ist.

### Sicherheit

- Den Knopf hat nur, wer das Recht „Netzwerk: VLANs und WLANs löschen (Bereichsadministrator)“ hat. Das PDH ändert oder löscht nie eine vorhandene Firewall-Regel.

## [0.82.28] – 2026-11-22

### Neu

- **Terminal: Kachel HMI.** Auf der Seite **Neu** steht neben **Rüsten** die Kachel **HMI**. Sie listet die HMIs der Anlage des Terminals und ihrer Unteranlagen und öffnet sie in einer eigenen Terminalseite (nur ansehen oder bedienen). Es gelten die vorhandenen Regeln des HMI-Fernzugriffs je Abteilung der Anlage: **Ansehen am Terminal** und **Bedienen am Terminal** (jeder / nur mit Karte / nie, mit „Bedienen erlaubt“ verrechnet) sowie die Rechte `hmi.view` und `hmi.control` – bei „jeder“ die des Terminal-Benutzers, bei „nur mit Karte“ die der angemeldeten Person. Die Kachel erscheint nur, wenn mindestens ein HMI sichtbar ist. Die Rolle Terminal bringt `hmi.view` mit (Migration 197), `hmi.control` nicht.
- **Terminal: Wartungen nach der Kartenanmeldung.** Die angemeldete Person sieht die offenen Wartungsaufträge der Anlage des Terminals und ihrer Unteranlagen – nur die, die sie selbst sehen darf (`maintenance.view` je Abteilung). **Öffnen** führt über „PDH öffnen“ in den Auftrag im normalen PDH, wo mit den eigenen Rechten der Person gearbeitet wird (`maintenance.edit`, `maintenance.complete`). Ohne Kartenanmeldung gibt es weder Kachel noch Liste.
- **Terminal: PDH öffnen.** In der Anmeldeleiste (nur mit angemeldeter Person) öffnet **PDH öffnen** das normale PDH im Browser des Terminals, angemeldet als diese Person mit ihren eigenen Rechten. Migration 196.

### Sicherheit

- **PDH-Sitzung am Terminal.** Das Öffnen verlangt die Gerätesitzung des Terminals **und** die aktive Kartenanmeldung derselben Person. Ein Einmal-Ticket (60 Sekunden, nur als Hash gespeichert, nie in einer Adresse) wird per POST eingelöst und setzt eine Sitzung von höchstens **15 Minuten ohne Verlängerung**. Sie ist serverseitig widerrufbar und an das Gerät gebunden: Ohne die Gerätesitzung desselben Terminals (auch an der Schnittstelle) gilt sie nicht. Sie endet bei Kartenabmeldung, Kartenwechsel, Abmelden in PDH und bei jedem Aufruf einer Terminalseite (Ruhezeit, Zurück); danach ist das Terminal wieder in seiner Gerätesitzung. Der normale PDH-Anmeldeweg bleibt unverändert.

## [0.82.27] – 2026-11-22

### Geändert

- **Terminal: Störung und Ticket ohne Anmeldung.** Wie beim Rüsten ist die Anmeldung freiwillig. Ohne Anmeldung meldet der Terminal-Benutzer; ein freiwilliges **Kürzel/Name** steht in der Beschreibung (wie im Easy-Modus). Mit Anmeldung meldet weiter die Person. Berechtigung bleibt `faults.edit` bzw. `tickets.edit` des Terminal-Benutzers.
- **Terminal: Anlagenwahl Ebene für Ebene.** Störung, Ticket und Rüsten zeigen zuerst nur die Anlage des Terminals und ihre direkten Unteranlagen; Antippen einer Anlage mit Unteranlagen öffnet deren Ebene, gewählt werden kann auf jeder Ebene.
- **Terminal: Meldetexte und Rüsttasten erst nach der Anlagenwahl** und die der gewählten Anlage (einschließlich geerbter).
- **Terminal: Feld Kürzel/Name größer** – volle Breite, große Schrift, fingerfreundlich (Störung, Ticket, Rüsten).
- **Terminal: Folienschau als Bildschirmschoner.** Neue Einstellung **Folienschau als Bildschirmschoner** neben „Globales Terminal“ auf der Seite des Systembenutzers (aus, wenn nicht gesetzt). Ist sie an, spielt der Schoner des normalen Terminals die Folien des Infobildschirms statt des Platzhalters. Berührung außerhalb eines Vorgangs und jede Karte wecken das Terminal wie bisher; ein Vorgang lässt sich antippen und nur lesen. Der Zwischenspeicher für den Ausfall bleibt dem globalen Terminal vorbehalten.

## [0.82.26] – 2026-11-22

### Behoben

- **Terminal: Rüsten geht ohne Anmeldung.** Die Kachel **Rüsten** verlangt keine Anmeldung mehr. Ohne Anmeldung rüstet der Terminal-Benutzer; beim Starten und Nachtragen kann ein freiwilliges **Kürzel/Name** eingetragen werden (wie im Easy-Modus). Mit Anmeldung rüstet weiter die angemeldete Person. Das Recht `setup.edit` hat weiterhin der Terminal-Benutzer; ohne es steht „Keine Berechtigung zum Rüsten“. Störung und Ticket brauchen weiter die Anmeldung.

## [0.82.25] – 2026-11-22

### Neu

- **ESPPDH: Firmware übers Netz aufspielen.** Auf der Seite eines Geräts spielt der Knopf **Firmware aufspielen** die zuletzt gebaute Firmware ohne USB-Kabel auf. Als gelungen gilt das Update erst, wenn das Gerät nach dem Neustart den neuen Bau meldet; sonst steht dort „aufgespielt, meldet sich nicht“.
- **ESPPDH: Alle veralteten Geräte aktualisieren.** Auf der Übersicht baut und spielt eine Sammelaktion alle Geräte nacheinander auf, deren Konfiguration geändert ist oder die nicht den letzten Bau melden. Geräte ohne Update-Baustein, ohne bestätigte Adresse oder außerhalb eines freigegebenen Netzes werden mit Grund übersprungen. Abbrechen ist möglich.
- **ESPPDH: Das Gerät meldet seinen Bau.** Die Seite des Geräts zeigt „Auf dem Gerät“ und „Zuletzt gebaut“.

### Geändert

- **ESPPDH:** Die Firmware enthält jetzt einen Update-Baustein mit eigenem Kennwort je Gerät und den Sicherheitsmodus von ESPHome. Nach dem Update gelten deshalb alle ESPPDH-Geräte einmal als „neu bauen“ und brauchen die neue Firmware **einmal per USB**; danach geht es übers Netz.
- **ESPPDH:** Aufgespielt wird nur in Netze, die auf der Seite „Netzwerk“ für ESPPDH-Geräte freigegeben sind und einen Adressbereich haben. Der Server muss das Gerät auf TCP-Port 3232 (ESP32) bzw. 8266 (ESP8266) erreichen.
- **ESPPDH:** „Neues MQTT-Kennwort“ erneuert auch das Kennwort für Updates übers Netz. Ist dieses nach einem Wechsel des Schlüssels nicht mehr lesbar, sagt die Seite des Geräts das, statt still ein neues anzulegen.

### Sicherheit

- **Neues Recht „ESPPDH: Firmware übers Netz aufspielen“** (`esppdh.ota`). Alle, die bisher Geräte bauen und flashen durften (`esppdh.edit`), bekommen es automatisch in derselben Abteilung. Die Sammelaktion braucht das Recht in allen Abteilungen.
- Updates nimmt ein Gerät nur mit seinem eigenen Kennwort an. Das Kennwort steht verschlüsselt im PDH und erscheint nie im Verlauf.

### Behoben

- **Startseite:** Unter der Begrüßung stand fest „Werk Augsburg“ (aus den ersten Beispieldaten). Dort stehen jetzt Firma und Ort aus den Firmenstammdaten (Infrastruktur → oberster Knoten → Reiter „Firma“); ohne Eintrag nur das Datum.

## [0.82.24] – 2026-11-22

### Neu

- App-Schnittstellen für die PDH-App: Vorgänge mit Starten, Maßnahme, Kommentar, Checkliste und Abschließen (der Text beim Abschließen wird als Maßnahme eingetragen).
- Scannen: Die App löst QR-Codes von Anlagen und IT-Assets auf und zeigt deren offene Vorgänge; Lager- und Kanban-Codes öffnen die passende Seite im Browser.
- Störung melden aus der App – nur mit der Freigabe „Vorgänge aus der App anlegen“ am Telefon und dem Recht „App: Vorgänge anlegen“.
- Handbuch: Kapitel „PDH-App“ um „Mit der App arbeiten“ ergänzt.

### Sicherheit

- Die App darf nie mehr als das Web: Es gelten die Rechte der Person, eingeschränkt auf die Freigabe des Telefons; Anlagen außerhalb des eigenen Abteilungsbereichs lassen sich nicht per Scan öffnen.
- Jede schreibende App-Eingabe wird genau einmal ausgeführt (Wiederholung nach einem Verbindungsabbruch trägt nichts doppelt ein); ein Fehler beim Prüfen meldet „vorübergehend nicht verfügbar“ statt eines falschen Konflikts.
- Auf Spiegelservern (nur lesen) und während der Wartungssperre nimmt der Server keine App-Eingaben an.
- Gescannte Adressen werden streng geprüft: nur Adressen dieses Servers, kein verstecktes „..“ (auch doppelt kodiert oder mit Rückwärtsstrich).

## [0.82.23] – 2026-11-22

### Neu

- **Rüsttasten am Anlagenterminal:** Auf der Seite „Neu“ erscheint unterhalb von Störung und Ticket die Kachel **Rüsten**, sobald an der Anlage des Terminals (direkt oder von Halle/Linie darüber geerbt) Rüsttasten vorhanden sind. Eine eigene Terminalseite (`/terminal/rusten`) zeigt die Tasten, das laufende Rüsten mit **Fertig** und **Rüstzeit nachtragen** (Rüsttaste, Beginn und Dauer per Antippen). Es gibt keinen Umweg über die Meldeseite des Easy-Modus. Rüstzeiten werden immer von der am Terminal angemeldeten Person erstellt (Karte oder manuelle Anmeldung); ohne Anmeldung verlangt die Seite zuerst die Anmeldung. Das Recht „Rüstzeiten: erfassen …“ (`setup.edit`) für die Abteilung der Anlage braucht der Terminal-Benutzer (Rolle Terminal), die angemeldete Person ist nur der Akteur. Gleiche Prüfungen und Bremse wie im Easy-Modus. Keine Migration.
- **Störung und Ticket am Anlagenterminal:** Die Kacheln auf „Neu“ öffnen jetzt eigene Terminalseiten (`/terminal/stoerung`, `/terminal/ticket`) statt der Meldeseite des Easy-Modus; sie funktionieren auch bei ausgeschaltetem Easy-Modus. Die Anlage des Terminals ist vorgegeben (eine Unteranlage darunter ist wählbar), dazu Meldetexte der Anlage oder freier Text, Art, „Anlage steht“ und optional Fotos. Gemeldet wird immer von der am Terminal angemeldeten Person (Karte oder manuell; ohne Anmeldung steht „Bitte zuerst anmelden“); der Terminal-Benutzer braucht `faults.edit` bzw. `tickets.edit` für die Abteilung der Anlage (Rolle Terminal bringt sie mit). Anlegen, Benachrichtigungen und Alarm bei „Anlage steht“ wie bisher.

### Behoben

- „Rüsttasten werden nicht angezeigt“: Das Anlagenterminal hatte bisher gar keine Rüsttasten; sie gab es nur auf der Meldeseite des Easy-Modus (und dort nur bei eingeschaltetem Easy-Modus).
- Die Meldeseite des Easy-Modus (`/e/…`) passt sich jetzt der Bildschirmgröße an (Handy, Terminal 1280×800 und 1920×1080, Hochformat) statt eines festen schmalen Streifens: breiteres Raster, größere Schrift und Tasten für Berührung.

## [0.82.22] – 2026-11-21

### Behoben

- Nach dem Öffnen des Reiters „Firma“ in der Infrastruktur antworteten fast alle Seiten mit einem Fehler (auch die Anmeldung), bis der Dienst neu startete. Der Reiter zeigt seine Inhalte jetzt so an, dass die übrigen Seiten unberührt bleiben.

## [0.82.21] – 2026-11-21

### Neu

- Firmenstammdaten: Im Reiter „Firma“ an jedem obersten Knoten der Infrastruktur pflegt ihr Name, Anschrift, Kontakt, Pflichtangaben und Bank eurer Firma – einmal für das ganze Unternehmen.
- Mails des PDH gehen mit dem Firmennamen als Absender hinaus und tragen eine Fußzeile mit Ansprechpartner (wer die Mail auslöst), Anschrift und Pflichtangaben.
- Druckkopf und Wartungsprotokoll zeigen Firmenname und Anschrift; das Protokoll nennt im Fuß Pflichtangaben und Ansprechpartner.
- Neue Platzhalter für M365-Signaturen: {Firmenanschrift}, {Firmentelefon} und {Website}; {Firma} kommt aus den Firmenstammdaten.

### Geändert

- Der Firmenname für M365-Signaturen wird nicht mehr auf der M365-Seite gepflegt, sondern in den Firmenstammdaten; ein vorhandener Wert wird übernommen.

### Sicherheit

- Neues Recht „Firmenstammdaten bearbeiten“ (company.edit); es wirkt nur, wenn es für das ganze Unternehmen gilt. Es bekommen die Rollen und Benutzer, die bisher Server-Einstellungen, M365-Vorlagen oder Rollen verwalten durften.

## [0.82.20] – 2026-11-21

### Neu

- Easy-Modus: beim Rüsten gibt es ein freiwilliges Feld „Kürzel/Name“ (steht bei der laufenden Rüstzeit) und unter „Rüstzeit nachtragen“ lässt sich eine schon beendete Rüstzeit mit Beginn und Ende oder Dauer erfassen – ohne Anmeldung, mit denselben Bremsen wie die Meldungen.

## [0.82.19] – 2026-11-21

### Neu

- Infobildschirm: neue Folien „Statistik Störungen“, „Statistik Tickets“ und „Statistik Rüstzeiten“ (Kennzahlen und Säulendiagramm für 7 oder 30 Tage, für die gewählten Anlagen samt Unteranlagen) sowie „Grafana-Dashboard“ zum Einbetten eines Dashboards.
- Neue fertige Rolle „Terminal“: darf Tickets, Störungen und Rüstzeiten ansehen und melden, sonst nichts; über die Abteilung im Rollen-Dialog auf eine Halle begrenzbar (Handbuch „Anlagenterminal“).

### Sicherheit

- Die Folienschau darf per Content-Security-Policy nur PDH selbst und die Adresse der Grafana-Folien einbetten; Statistik und Grafana-Folien zeigen nur, was der Terminal-Benutzer sehen darf.

## [0.82.18] – 2026-11-21

### Neu

- PDH-App, Zugang (Paket 1): Ein Telefon kann den Zugang anfragen; dabei entsteht ein APP-Ticket für die Gruppe „App-Administratoren“ und das Telefon zeigt einen Code.
- Neue Seite „App-Konfiguration“: Der Administrator gibt den Code ein, wählt die Person und die erlaubten Vorgangsarten und gibt das Telefon frei oder lehnt die Anfrage ab; das Ticket wird dabei geschlossen.
- Neue Seite „App-Geräte“ unter Verwaltung: eingerichtete Telefone mit Benutzer, System, App-Version und letztem Zugriff, Sperren sowie Einstellungen für die App (zusätzliche Adressen, neueste und vorige App-Version, Store-Adressen).
- Im Benutzermenü gibt es „App installieren“ mit QR-Code und Store-Knöpfen; am Benutzer stehen seine App-Geräte samt Sperren.
- Das Handbuch hat ein neues Kapitel „PDH-App“ mit Skizze und Schritt-für-Schritt-Anleitungen. Die App selbst folgt mit den nächsten Paketen.

### Sicherheit

- Neue Rechte „App: nutzen“, „App: Vorgänge anlegen“, „App: Cockpits verwalten“, „App: Telefon-Sensoren ansehen“ und „App: Geräte freigeben und sperren“ (Gruppe „App“); wirksam ist, was die Person und das Gerät gemeinsam dürfen – das Gerät kann nur einschränken.
- Jedes Telefon hat einen eigenen Schlüssel; Anfragen sind signiert und nur kurz gültig, der Zugangsschlüssel wird nur als Prüfwert gespeichert. Die bisherige Schnittstelle `/api/v1` lehnt App-Zugänge ab.
- Eine Sperre trennt das Telefon sofort, spätestens nach 30 Sekunden. Danach muss die App zurückgesetzt und der Zugang neu angefragt werden.
- Die Abteilungsliste für die Anfrage ist ohne Anmeldung lesbar und enthält nur Abteilungsnamen.

## [0.82.17] – 2026-11-21

### Geändert

- Ein MQTT-Name wird auch ohne Eintrag im DNS im Haus scharf geschaltet, sobald Zertifikat und Firewall stehen; der fehlende Eintrag steht in der Prüfliste als Hinweis.

## [0.82.16] – 2026-11-21

### Neu

- Am gekoppelten PDH-Terminal öffnet ein kleines Zahnrad oben rechts die Einstellungen des Terminals (in allen Ansichten, auch Schoner und Folienschau).

## [0.82.15] – 2026-11-21

### Behoben

- Ein neuer MQTT-Name kann den Zugang zum PDH nicht mehr unterbrechen: Der Update-Agent prüft nach jeder neuen nginx-Seite, ob alle anderen Namen ihr Zertifikat behalten, und nimmt sie sonst zurück.
- Eine nginx-Seite des Update-Agenten hört nur noch dann auf IPv6, wenn alle anderen Seiten auf Port 443 das auch tun.
- Nach einer Änderung des WebSocket-Ports zeigt die Tunnel-Zeile des MQTT-Namens selbst auf den neuen Port.

### Geändert

- Ein neuer oder geänderter MQTT-Name ist zuerst vorgemerkt und wird erst scharf geschaltet, wenn Zertifikat, Eintrag im Haus und Firewall stehen; was das PDH nicht selbst darf, zeigt die Prüfliste mit dem genauen Eintrag.
- Der Cloudflare-Tunnel erreicht die Dienste über 127.0.0.1 statt localhost; vorhandene Zeilen mit localhost gelten weiter als richtig.

## [0.82.14] – 2026-11-21

### Neu

- Auf den Seiten „Kiosk-Terminals“ und beim Systembenutzer (Gekoppelte Geräte) führt der Link „Terminal-Software herunterladen“ zur neuesten Ausgabe der Terminal-Software auf GitHub: Raspberry-Pi-Abbild, Windows-Setup (EXE/MSI) und Updates.

## [0.82.13] – 2026-11-21

### Neu

- Am Systembenutzer eines Terminals lässt sich einstellen, wie ein Windows-Terminal im Hintergrund auf eine gelesene Karte aufmerksam macht: Windows-Mitteilung, Fenster in der Mitte (Vorgabe), Leiste oben, Terminal nach vorn oder keine Benachrichtigung. Die Einstellung erreicht das Terminal sofort; ältere Terminals ignorieren sie.
- Am Systembenutzer eines Terminals gibt es das Kästchen „Globales Terminal (Infobildschirm)“. Dazu gehören ein Speicher für Folien (Bild, Text, Vorgänge mit Dauer und Reihenfolge) und das neue Recht „Infobildschirm bearbeiten“ (Admin und Manager); die Umschaltung erreicht das Terminal sofort.
- Ein globales Terminal (Infobildschirm) zeigt jetzt die Folien: Bild, Text oder die offenen Störungen und Tickets ausgewählter Anlagen, jede so lange, wie ihre Dauer sagt. Tippen oder Wischen nach links blättert weiter; ein angetippter Vorgang öffnet eine reine Leseansicht (Titel, Status, Anlage, Beschreibung, die letzten fünf Verlaufseinträge, keine Anhänge, nur „Zurück“), die nach der Rückkehrzeit zur Folienschau zurückkehrt. Zu sehen ist nur, was der Terminal-Benutzer für die gewählten Anlagen sehen darf. Ein globales Terminal liest keine Karten und bietet keine Anmeldung. Das Terminalprogramm erhält zudem einen Zwischenspeicher der Folien für den Betrieb ohne PDH; ältere Terminals ignorieren das.
- Neue Seite „Infobildschirm“ (Administration, mit dem Recht „Infobildschirm bearbeiten“): Folien für globale Terminals anlegen, ändern, löschen und mit Hoch/Runter ordnen – als Bild (JPEG, PNG, WebP, bis 5 MB), Text (bis 2000 Zeichen) oder Vorgänge (Störungen und Tickets ausgewählter Anlagen), je mit Dauer und Aktiv-Haken. Jede Änderung erreicht die Infobildschirme sofort. Das Handbuch hat dazu das Kapitel „Infobildschirm“.
- Windows-Terminals melden nach jeder Anmeldung und Abmeldung per Karte das Ergebnis an das lokale Terminalprogramm, damit es im Hintergrund benachrichtigen kann. Ältere Terminals ohne diese Schnittstelle laufen unverändert weiter.

### Geändert

- Eine Karte weckt jetzt auch den Bildschirmschoner eines Terminals (auch am Raspberry Pi): Die Störungsinfo öffnet sich und die Person ist gleich angemeldet.

### Behoben

- Meldet das Terminal die Abmeldung per Karte an das lokale Terminalprogramm, gilt sie nur noch dann als gelungen, wenn PDH sie angenommen hat; bei einem Fehler zeigt die Benachrichtigung die Störung statt „Abgemeldet“.
- Infobildschirm bei Ausfall von PDH: Nach drei fehlgeschlagenen Abrufen der Folien oder des Ereignisstroms in Folge wechselt ein globales Terminal zur Startseite des Terminalprogramms, die die gespeicherte Folienschau zeigt und nach PDH zurückkehrt, sobald es antwortet. Auch „Zurück“ und die Rückkehrzeit der Vorgang-Ansicht prüfen vorher, ob PDH antwortet.
- Ein Terminal mit Anlage oder ohne Anlage wird sofort zur Folienschau, wenn es als globales Terminal gekennzeichnet wird; bisher galt das nur für die Info- und Neu-Seiten. Eine noch offene Kartensitzung eines globalen Terminals wird beim Wechsel beendet, und die Meldung „Keine Folien eingerichtet“ nennt den Namen der Instanz statt „PDH“.

## [0.82.12] – 2026-11-21

### Geändert

- PDH steht jetzt unter der Lizenz AGPL-3.0-or-later (vorher GPL-3.0-only); was PDH für dich erzeugt (z. B. SCL-Bausteine, ESPHome-YAML, Exporte), gehört dir (Ausnahme in `LICENSE-EXCEPTION.md`), und `THIRD_PARTY_LICENSES.md` nennt die Lizenzen aller Fremdbestandteile.
- Das PDH heißt jetzt „PDH – Pulse Data Hub“ (vorher „Prozess Data Hub“); der lange Name steht auf der Anmeldeseite, im Handbuch und in der Nextcloud-App, in der Kopfzeile bleibt es beim kurzen „PDH“.
- Handbuch, Hilfetexte und Eingabefelder zeigen als Beispiel jetzt neutrale Adressen (z. B. 192.0.2.202 und 2001:db8::15) statt Adressen aus einem echten Netz.

## [0.82.11] – 2026-11-21

### Neu

- ESPPDH-Geräte haben eine eigene Webseite (ESPHome-Webserver Version 3) mit eigenem Kennwort; sie lässt sich je Gerät ausschalten und ist nur im Netz der Geräte erreichbar.
- ESPPDH-Geräte melden ihre Adresse; die Geräteseite zeigt einen Knopf „Webseite des Geräts“, sobald die Adresse zur Verbindung des Geräts passt.
- Die Geräteseite zeigt die letzten Werte des Geräts nach Gruppen und seinen Handshake (Laufzeit-Zähler: grün „läuft“, rot „steht seit …“).
- An der Anlage gibt es den neuen Reiter „ESPPDH“ mit den Geräten dieser Anlage, ihren letzten Werten, dem Handshake und Links zum Gerät.
- Am Anlagenterminal sieht ein Instandhalter nach der Kartenanmeldung die Sensoren und Handshakes der Anlage samt Unteranlagen.
- Die Anlagen-Schnellübersicht zeigt je Anlage die Handshakes von ESPPDH-Geräten und Steuerungen (z. B. TIA-Baustein) mit laufendem Zähler; steht einer, wird die Karte gelb.

### Sicherheit

- Das Kennwort der Geräte-Webseite steht verschlüsselt im PDH; „Kennwort anzeigen“ braucht das Recht zum Bearbeiten, und jedes Anzeigen steht im Server-Protokoll.
- Über die Geräte-Webseite lässt sich im Betrieb keine Firmware aufspielen (nur im Notzugang), und nichts schalten.
- Neues Recht „ESPPDH: Sensorwerte ansehen (Anlage und Terminal)“ für Administrator, Manager, Anlagenverantwortliche und Techniker.

## [0.82.10] – 2026-11-21

### Behoben

- Das Startseiten-Widget „Bestellliste“ (Ersatzteile unter Mindestbestand) blieb leer und schrieb bei jedem Laden eine Warnung ins Server-Protokoll; es zeigt die Teile jetzt wieder, mit dem Lagerplatz, an dem die meisten liegen.

## [0.82.9] – 2026-11-21

### Behoben

- Fälligkeiten mit reinem Datum (Kanban, Rahmenverträge, Bestellungen, Projekte, Schulungen, Qualifikationen, Vertragsende bei Partnern, Wiedervorlage im Leitstand) und die Startseiten-Liste rechnen jetzt mit dem Kalendertag in Ortszeit; vorher galt zwischen Mitternacht und 1 Uhr (Sommer 2 Uhr) noch der Vortag, und eine Schulung, die am letzten Tag der Vorwarnfrist abläuft, wurde nicht als „bald fällig“ gezeigt.
- Den Knopf „Neues Projekt“ gibt es nur noch mit dem Recht „Projekte bearbeiten“ – ohne das Recht scheiterte bisher erst das Speichern. Das Recht hieß unter „Rollen & Rechte“ bisher „Projekte: Zusatzfelder (Feldsätze) bearbeiten“, obwohl es seit 0.76.4 auch das Anlegen und Bearbeiten von Projekten regelt.
- Ändert man am aktiven Server die DNS-Server oder stellt die Adresse fest ein, erscheint „Seite erreichbar – Einstellung behalten“ erst, wenn auch die gemeinsame Adresse wieder da ist; vorher schaltete schnelles Bestätigen die Wartung aus, während sie noch fehlte.

## [0.82.8] – 2026-11-20

### Geändert

- Kann PDH die Einstellungsdatei nicht speichern, nennt die Seite „Server-Einstellungen“ jetzt den Grund (etwa „Die Datei gehört „root“, PDH läuft als „michael“.“) und den Befehl zur Abhilfe am Server; geprüft wird auch der Ordner, in dem PDH beim Speichern eine Hilfsdatei anlegt.

### Sicherheit

- Die Seite „Server-Einstellungen“ warnt, wenn die Einstellungsdatei für andere Benutzer des Servers lesbar ist – sie enthält Kennwörter und Schlüssel –, und nennt den Befehl, um das abzustellen.

## [0.82.7] – 2026-11-20

### Behoben

- Handbuch und Änderungsprotokoll zu 0.82.5 sagen jetzt richtig, wie ein Netzlaufwerk den neuen Besitzer übernimmt: Laufwerk öffnen und „Speichern“ drücken; „Trennen“ hätte das automatische Einbinden ausgeschaltet.

## [0.82.6] – 2026-11-20

### Behoben

- Ist am Update-Agenten nur die Gruppe für Netzlaufwerke fest eingestellt (`PDH_MOUNT_GID`), gilt sie jetzt auch, wenn der Benutzer selbst ermittelt wird; vorher konnte die Gruppe des Dienstes sie überschreiben.

## [0.82.5] – 2026-11-20

### Behoben

- „Testen“ bei einem Netzlaufwerk nennt jetzt den echten Grund, wenn PDH nicht schreiben kann (Zugriff verweigert, nur lesend eingebunden, kein Speicherplatz frei oder Verbindung zum NAS gestört), statt immer „Freigabe-/Dateirechte prüfen“; die Liste der Laufwerke zeigt den Grund neben „nicht beschreibbar“.
- Der Zeuge im Docker-Container zieht wieder selbst auf die neue Version nach; seit 0.82.4 fehlte beim Bau ein Programmteil, er blieb deshalb auf 0.82.2 stehen.
- Läuft der PDH-Dienst unter einem anderen Benutzer als „pdh“, gehören eingebundene SMB-Laufwerke jetzt diesem Benutzer, sodass PDH dort schreiben darf; ein schon eingebundenes Laufwerk dafür einmal öffnen und „Speichern“ drücken (nicht „Trennen“ – das schaltet das automatische Einbinden aus).

## [0.82.4] – 2026-11-20

### Neu

- Die Seite „Netzwerk“ schlägt Netze und WLANs aus UniFi (Network ab Version 10.0) und Omada vor, du übernimmst sie mit einem Klick oder gleichst abweichende Einträge an.
- WLAN-Kennwörter werden verschlüsselt mit übernommen, wenn der Controller sie herausgibt; sonst weist die Seite darauf hin, sie von Hand einzutragen.
- Vorschläge lassen sich ausblenden, und Einträge, die am Controller nicht mehr vorhanden sind, werden markiert, aber nie gelöscht.
- Neue Karte „Dieser Server“ zeigt Adresse, Gateway, DNS-Server und ob die Adresse fest oder automatisch ist, im Verbund auch die des Partners.
- Administratoren können die jetzige Adresse fest einstellen und die DNS-Server ändern; bleibt die Bestätigung nach 2 Minuten aus, stellt der Server die vorige Einstellung selbst wieder her.

### Geändert

- Der Ausfallschutz meldet dem Partner-Server jetzt die eigenen Netzwerkdaten, damit die Seite „Netzwerk“ beide Server zeigen kann.
- Die Anleitung zu festen IP-Adressen verweist auf die neue Karte; das Konsolen-Skript funktioniert weiter wie bisher.

## [0.82.3] – 2026-11-19

### Neu

- Zwei neue Rechte: „Projekte: ansehen“ und „KVP: alle Vorschläge ansehen“ bestimmen, wer Projekte bzw. alle KVP-Vorschläge sieht, auch begrenzt auf eine Abteilung.
- Alle bisherigen Rollen haben beide Rechte, bis ein Administrator sie entzieht; neu angelegte Rollen bekommen sie nicht von selbst.
- Wer an einem Projekt oder einer KVP-Idee beteiligt ist, sieht sie immer, auch ohne das Ansehen-Recht.

### Geändert

- Ohne „Projekte: ansehen“ fehlt der Menüpunkt Projekte, die Liste zeigt nur „Meine Projekte“, und Detail, Kalender, Schnittstelle, Copilot und Zähler zeigen nur sichtbare Projekte.
- Ohne „KVP: alle Vorschläge ansehen“ zeigt die KVP-Seite nur „Meine Vorschläge“ und „Idee einreichen“, ohne Kennzahlen und Board; Einreichen dürfen weiter alle.
- Das Widget „KVP-Vorschläge“ auf der Startseite erscheint nur noch mit dem Recht und zählt nur sichtbare Ideen.
- „Projekte bearbeiten“ und „KVP steuern“ wirken ohne das Ansehen-Recht nur an Vorgängen, an denen man beteiligt ist.
- Aufgaben, Partner und Anlagen-Kommentare lassen sich nur noch mit Projekten verknüpfen, die man sehen darf; ein schon verknüpftes Projekt bleibt beim Speichern erhalten.
- Ein Projekt-Link im Chat zeigt den Projektnamen nur, wenn der Absender das Projekt sehen darf.
- Die Historie von Aufgaben und Wartungen sieht jetzt, wer die Aufgabe oder Wartung öffnen darf, wie die Seite selbst.
- Im Server-Protokoll erscheinen die Felder „von“ und „bis“ nur noch, wenn beim Zeitraum „frei wählen …“ ausgewählt ist.

### Behoben

- Der Reiter „Zuständigkeiten“ auf der Benutzerseite war für alle leer und zeigt wieder die offenen Vorgänge.
- Die Reiter der Projektübersicht zählen bei Rollen mit Abteilung dieselben Projekte, die die Liste zeigt.
- Auf der KVP-Seite zeigen der Reiter „Meine Vorschläge“ und der Filter „Meine“ dieselben Ideen, auch solche, bei denen man nur für eine Maßnahme eingetragen ist.
- Der aktive Knopf der Sortier-Leiste hat in Fiori wieder einen 1 Pixel dünnen Unterrand.
- In der KVP-Karte „Do“ bricht die Sortier-Leiste nicht mehr auf mehrere Zeilen um, sondern ist ein Auswahlfeld.
- Eine einzelne Zeile direkt unter einer aufgeklappten Gruppe in Verläufen, Maßnahmen und Kommentaren hat jetzt Abstand.
- Im Server-Protokoll überlappt das Feld „Stufe“ nicht mehr das Feld „bis“, sondern bricht in die nächste Zeile um.

### Sicherheit

- Der Leitstand-Kalender ohne Anmeldung zeigt Gästen genau die Einstellung des Leitstands, keine anderen Arten, Abteilungen oder Personen über die Adresse und keine Auswahllisten von Abteilungen, Gruppen und Personen; ein unbekannter Leitstand ergibt „nicht gefunden“.
- Unter `/uploads/` gibt es keine Ordnerlisten mehr.
- Datensatz-Kennungen in anderer Schreibweise in Adressen werden abgewiesen, Kennungen in Großbuchstaben auf die normale Schreibweise umgeleitet; vorher umgingen solche Adressen die Abteilungssperre und die Sichtprüfung.
- Die Rechteprüfung beim Speichern und Löschen erkennt die angemeldete Person jetzt genau wie die Anmeldung selbst und weist Anfragen ab, deren Anmeldung nicht mehr gilt; vorher ließ sie sich mit einer leicht veränderten Anmeldung umgehen.
- Die Schnittstelle (API) weist beim Abruf einzelner Vorgänge, von Vorgangslisten und von KVP-Anhängen Zugriffs-Token ab, deren Benutzer sich nicht bestimmen lässt oder deaktiviert ist, auch wenn das Token mit Leerzeichen geschrieben ist; vorher umgingen solche Anfragen die Abteilungssperre.
- Die Liste der Anhänge einer KVP-Idee und das Hochladen über die Schnittstelle gehen nur noch mit dem Ansehen-Recht oder als Beteiligter; wer den Link einer Datei hat, kann sie weiterhin öffnen.

## [0.82.2] – 2026-11-19

### Neu

- Über Verläufen, Maßnahmen, Kommentaren und Protokoll-Listen steht jetzt die Leiste „Sortieren:“ mit Neueste zuerst, Älteste zuerst, Häufigste zuerst, Gleiches zusammen, Nach Person und Nach Art; bei den KVP-Maßnahmen zusätzlich Nach Termin.
- „Häufigste zuerst“ und „Gleiches zusammen“ fassen gleiche Einträge zu einer Zeile wie „12× Text – zuletzt 18.11.2026“ zusammen, die sich zum Ansehen der Einzeleinträge aufklappen lässt.
- Texte, die sich nur in Groß- und Kleinschreibung, Umlauten, Satzzeichen oder Leerzeichen unterscheiden, zählen als gleich.
- PDH merkt sich die Sortierung je Benutzer und Listenart; am Spiegelserver gilt sie nur für den Aufruf.
- Auf schmalen Bildschirmen (bis 760 Pixel) wird die Leiste zu einem Auswahlfeld.
- Die Historie eines Datensatzes zeigt zuerst 30 Einträge und lädt mit „Weitere laden“ nach.
- Sortiert und zusammengefasst werden die neuesten 5000 Einträge, darüber steht ein Hinweis.
- Die Anlagen-Historie hat die Sortier-Leiste neben den Filtern (die Filter bleiben beim Umschalten erhalten) und berücksichtigt bis zu 2000 Einträge.
- Sortieren lassen sich außerdem Lagerbewegungen, Prüfnachweise und HMI-Zugriffe einer Anlage, VPN-Ereignisse, ESPPDH-Bauläufe, Sicherungen, die beiden Listen der Bereinigung, Abgleich-Läufe, Efficio-Export-Läufe und das Server-Protokoll.

### Geändert

- Die Maßnahmen an einer Wartung stehen jetzt immer im Reiter „Übersicht“ (dort nur zum Lesen; eingetragen wird weiter beim Abschließen).
- Maßnahmen an Störung, Ticket, Aufgabe und Wartung sowie Kommentare an Ticket und KVP sind je ein gemeinsamer Baustein und aktualisieren sich ohne Neuladen der Seite.
- Eine abgewiesene oder ungültige Eingabe bei Maßnahmen und Kommentaren zeigt eine Meldung auf Deutsch im Baustein.
- Kommentare an Tickets sind auf 4000 Zeichen begrenzt.
- Im Server-Protokoll dreht „Älteste zuerst“ nur die zuletzt geladenen Zeilen um; ein Hinweis sagt das.

### Sicherheit

- Das Löschen einer Maßnahme über die Schnittstelle (API) prüft jetzt, ob die Maßnahme zu dem Vorgang gehört, unter dem sie gelöscht wird.
- Die Historie einer Anlage und eines Lagerorts kann nur noch abrufen, wer diese Anlage oder diesen Lagerort sehen darf; vorher ging das für jeden angemeldeten Benutzer.

## [0.82.1] – 2026-11-19

### Neu

- ESPPDH: ESPHome hält sich selbst aktuell – jeder Server prüft einmal am Tag auf eine neuere Version, richtet sie neben der laufenden ein, probt sie an den Geräten und schaltet nur um, wenn die Probe klappt.
- Die Probe prüft die Konfiguration aller nicht gesperrten Geräte und baut am aktiven Server je verwendeter Chip-Familie probeweise eine Firmware mit einem Gerät, dessen letzter Bau geklappt hat.
- Scheitert die Probe, bleibt die bisherige Version, und die ESPPDH-Bereichsadministratoren bekommen einmal je Version eine Meldung.
- Das PDH merkt sich alle gescheiterten ESPHome-Versionen und versucht keine davon täglich neu.
- Ein Neustart des PDH während der Probe, zu wenig freier Platz oder ein Gerät, das schon mit der bisherigen Version nicht durchgeht, zählt nicht gegen die neue Version.
- Server-Einstellungen, Reiter **ESPPDH**: Schalter „ESPHome selbst aktuell halten“ (ab Werk an), Knöpfe „Jetzt prüfen“ und „Zurück zur vorigen Version“ sowie Anzeige von letzter Prüfung, Ergebnis und gescheiterter Version mit Ausgabe.
- Die Seite eines Geräts weist darauf hin, wenn seine Firmware mit einer älteren ESPHome-Version gebaut wurde als die, die der Server jetzt hat; neu bauen ist möglich, aber nicht nötig.
- Handbuch: Unterabschnitt „ESPHome bleibt von selbst aktuell“ im Kapitel „ESPPDH – eigene Mess- und Zählgeräte“.

### Geändert

- Die ESPHome-Version, die mit dem PDH kommt, ist jetzt die Mindestversion; „veraltet“ zeigt der Reiter nur noch bei einer älteren Umgebung.
- PDH-Updates stufen ESPHome nicht mehr herab: eine neuere, selbst geholte Version bleibt bestehen.
- Ein echter Bau und eine Probe laufen nie zugleich: Ein Bau, der während einer Probe startet, ist nach dem laufenden Prüfschritt dran und lässt sich bis dahin abbrechen.

### Sicherheit

- Der Update-Agent holt nur das Paket `esphome` von PyPI und nimmt nur Versionsangaben der Form JJJJ.M.P an.
- Eine neue ESPHome-Version muss mindestens 3 Tage veröffentlicht sein, bevor das PDH sie probt (Karenz).
- Der Update-Agent stuft nie von selbst auf eine ältere ESPHome-Version herab – zurück geht es nur auf die eine aufbewahrte vorige Version – und löscht keine Umgebung, solange eine eingerichtet wird.
- Der Update-Agent richtet keine ESPHome-Version ein, die er danach nicht einschalten dürfte, und nimmt den Ordner der Versionen nicht aus einer Umgebungsvariable.
- Kein neues Recht: Schalter und Knöpfe prüfen dasselbe Recht wie „Umgebung einrichten“.
- Die Meldung bei gescheiterter Probe geht an alle mit dem Recht `esppdh.admin`.

## [0.82.0] – 2026-11-19

### Neu

- Neue Seite **Daten → ESPPDH**: eigene Mess- und Zählgeräte aus ESP32- und ESP8266-Platinen anlegen, je Gerät mit Name, Kennung, Platine und Netzanschluss (WLAN von der Seite „Netzwerk“ oder Kabel).
- Bausteine für die Geräte: S0-Zähler, Stromzange SCT-013, Energiemesser PZEM-004T und Stückzähler (Lichtschranke); das PDH prüft die Anschlüsse der Platine und meldet falsche Belegungen verständlich.
- Server-Einstellungen, neuer Reiter **ESPPDH**: Umgebung für die Firmware einrichten (ESPHome 2026.10.2 in fest vorgegebener Version, je Server einmal) und ESPPDH ein- oder ausschalten; jedes PDH-Update bringt die passende ESPHome-Version mit.
- Die Firmware wird am Server gebaut, mit Warteschlange und Protokoll je Lauf; sie sendet die Messwerte an den eingebauten MQTT-Broker.
- Firmware herunterladen oder direkt im Browser per USB auf die Platine spielen (Chrome oder Edge, über eine https-Adresse).
- Zustand je Gerät: verbunden, nicht verbunden oder gesperrt; Geräte lassen sich sperren, wieder freigeben und trennen.
- Handbuch: Kapitel „ESPPDH – eigene Mess- und Zählgeräte“. Noch nicht an echter Hardware geprüft: Platinen, Bausteine und USB-Flash wurden bisher nur automatisch getestet.

### Geändert

- MQTT-Broker: Gerätezugänge dürfen sich nur mit ihrer eigenen Client-ID verbinden und können keine fremde Sitzung übernehmen.
- MQTT-Broker: Der Hauptbenutzer des Brokers darf nicht mit „esppdh-“ beginnen; diese Namen sind für ESPPDH-Geräte reserviert.
- Seite „Netzwerk“: Jedes WLAN hat den neuen Haken „Für ESPPDH-Geräte nutzbar“ (ab Werk aus), freigegebene WLANs tragen in der Liste das Abzeichen „ESPPDH“.

### Sicherheit

- ESPPDH bietet nur WLANs an, die auf der Seite „Netzwerk“ für ESPPDH-Geräte freigegeben sind, denn wer Geräte bauen darf, kann das WLAN-Kennwort aus der Firmware lesen; den Haken setzen darf nur, wer die Seite „Netzwerk“ pflegt (`system.network`).
- Neue Rechte **ESPPDH: Geräte und Zustand ansehen** (`esppdh.view`), **… anlegen, ändern, sperren, bauen und flashen** (`esppdh.edit`) und **… löschen** (`esppdh.admin`, Bereichsadministrator). Ansehen und pflegen dürfen automatisch alle Rollen mit dem Recht „Import-Verbindungen verwalten“, löschen nur Rollen, die zusätzlich die Server-Einstellungen ändern dürfen; die Rechte gelten je Abteilung.
- Jedes Gerät hat einen eigenen Zugang am MQTT-Broker, beschränkt auf sein eigenes Thema `esppdh/<kennung>/…`; ein gesperrtes Gerät kommt nicht mehr hinein.
- Die fertige Firmware und die Gerätekennwörter werden verschlüsselt abgelegt; Firmware laden darf nur, wer das Pflegerecht (`esppdh.edit`) für das Gerät hat.
- Die Seite eines ESPPDH-Geräts warnt, wenn sein Broker anonyme Verbindungen erlaubt, denn dann kann jeder im Netz unter dem Thema des Geräts senden.
- Der MQTT-Broker kennt von jedem Gerät nur einen Prüfwert des Kennworts, nie das Kennwort selbst, und die Geräte behalten ihren Zugang auch nach einem Wechsel des Schlüssels – vor dem nächsten Bau der Firmware braucht ein Gerät dann ein neues MQTT-Kennwort.
- ESPPDH ist im Docker-Testbetrieb nicht verfügbar, nur im Betrieb mit systemd.

## [0.81.6] – 2026-11-18

### Behoben

- Nummern von Rüstzeiten und KVP-Vorschlägen werden ab 10000 nicht mehr abgeschnitten („RZ-10105“ statt „RZ-1010“); Bestell- und Partnernummern bleiben auch bei langen Zählerständen eindeutig.

## [0.81.5] – 2026-11-18

### Behoben

- Efficio-Export, Karte „Anmeldung mit Schlüssel“: Der Fingerabdruck des Schlüssels bricht auf schmalen Bildschirmen jetzt um, statt über den Kartenrand hinauszulaufen.

## [0.81.4] – 2026-11-18

### Neu

- Neue Seite **Administration → Netzwerk**: die Netze (VLANs mit Nummer, Adressbereich und Zweck) und die WLANs des Betriebs an einer Stelle. Andere Bereiche wählen künftig daraus, statt WLAN-Namen und Kennwörter selbst zu führen.
- Handbuch: Kapitel „Netzwerk (VLANs und WLANs)“.

### Sicherheit

- Neue Rechte **Netzwerk: VLANs und WLANs pflegen** (`system.network`) und **… löschen** (`system.network_admin`, Bereichsadministrator). Pflegen dürfen automatisch alle Rollen, die die UniFi-Anbindung verwalten; löschen nur, wer zusätzlich Bereichsadministrator der Zertifikate ist.
- WLAN-Kennwörter werden verschlüsselt gespeichert und nie angezeigt.

## [0.81.3] – 2026-11-18

### Neu

- Efficio-Export per SFTP: Anmeldung jetzt auch mit **Schlüssel** statt Kennwort. Das PDH erzeugt dafür ein eigenes Schlüsselpaar; den öffentlichen Schlüssel zeigt die Seite **Dateien & Protokoll** zum Kopieren und Hinterlegen am Server. Kennwort und FTP gehen weiter wie bisher.
- Handbuch: Schritt „Schlüssel erzeugen“ im Kapitel zum Efficio-Export.

### Sicherheit

- Der private SFTP-Schlüssel wird verschlüsselt in der Verbindung gespeichert und nie angezeigt, auch nicht in Sicherungen im Klartext. Erzeugen und Ersetzen darf, wer die Verbindung bearbeiten darf (`export.write`).

## [0.81.2] – 2026-11-18

### Neu

- Anlagenterminal: Karte am Terminal anmelden. Die Terminalseite nimmt Karten vom lokalen Kartendienst des Raspberry Pi entgegen (nur gekoppelte Geräte, nicht im Bildschirmschoner) und zeigt die Leiste „Angemeldet: Name“ mit dem Knopf „Abmelden“; eine unbekannte Karte meldet „Karte nicht registriert“ für 4 Sekunden. Die Kartensitzung endet nach 2 Minuten, mit „Abmelden“ oder mit dem Bildschirmschoner. Handbuch-Abschnitt „Kartenleser und Kartensitzung“.
- Anlagenterminal: Anmeldung ohne Kartenleser. Meldet das Terminal keinen oder einen gestörten Kartenleser, gilt die Anmeldeart des Terminals (am Systembenutzer einstellbar): Kartennummer + PIN (Standard), Benutzer + Passwort, nur Kartennummer oder keine; mit Leser gibt es zusätzlich den Knopf „Mit Benutzer und Passwort“ (je Terminal abschaltbar). Die Terminal-PIN (4 bis 8 Ziffern) setzt jede Person unter „Mein Konto“; nach 5 falschen PINs ist sie 15 Minuten gesperrt (an allen Terminals). Geänderte Einstellungen übernimmt das Terminal sofort ohne Neuladen. Ältere Geräte und Terminals ohne Meldung des Lesers funktionieren unverändert.
- Anlagenterminal: Unter `/terminal` zeigt ein Wandbildschirm den Bildschirmschoner, die offenen Störungen und Tickets der Anlage samt Unteranlagen und führt über „Neu“ zur Meldeseite des Easy-Mode; Störung und Ticket öffnen vorerst beide diese Seite, Stillstand ist noch nicht verfügbar. Es läuft mit einem Systembenutzer, dessen Terminal-Standort die Anlage ist.
- Rückkehrzeit zum Bildschirmschoner: in den Core-Einstellungen für alle Terminals (Standard 120 Sekunden, erlaubt 30 bis 3600) und je Terminal am Systembenutzer; leer heißt „global“.
- HMI-Verbindungen haben die neuen Felder „Ansehen am Terminal“ (Jeder, Nur mit Karte, Niemand) und „Bedienen am Terminal“ (Niemand, Nur mit Karte, Jeder); bei ausgeschaltetem „Bedienen erlaubt“ gilt am Terminal immer „Niemand“, bei „Jeder“ warnt das Formular. Wirksam sind die Felder am Terminal erst, sobald dort HMIs angezeigt werden.
- Handbuch-Kapitel „Anlagenterminal“.
- Kiosk-Terminals: Im Reiter HMI einer Anlage öffnet „Am Terminal zeigen“ das HMI direkt auf dem Bildschirm des hmi-kiosk-Terminals am Bedienplatz, „Am Terminal bedienen“ mit Tastatur und Maus (nur wo Bedienen erlaubt ist); ist das Terminal belegt, nennt PDH das laufende HMI und seit wann.
- Neue Verwaltung „Kiosk-Terminals“ (Core-Einstellungen und Navigation): Terminals mit Adresse, Schlüssel und Fingerabdruck anlegen, ändern, löschen und mit „Verbindung prüfen“ testen; in den Stammdaten einer Anlage wählst du ihr Kiosk-Terminal.
- Befehle an ein Terminal stehen unter „Letzte Zugriffe“ des HMI mit dem Namen des Terminals.
- Ist das Terminal gerade nicht bereit, zeigt PDH den Grund, den das Terminal nennt (z. B. Wartung, Sicherung oder HMI vom Terminal aus nicht erreichbar).
- Handbuch-Kapitel „Kiosk-Terminals“, auch zum PDH-Terminalmodus (Web-Kachel mit angemeldetem Systembenutzer am Terminal).
- Terminal koppeln: Am Systembenutzer erzeugt „Gerät koppeln“ in der Karte „Gekoppelte Geräte“ einen Code (XXXX-XXXX, 10 Minuten gültig, nur einmal verwendbar). Am PDH-Terminal gibst du ihn auf der Admin-Seite unter „PDH“ ein; danach meldet sich das Terminal bei jedem Start selbst an.
- Gekoppelte Geräte: Die Karte am Systembenutzer zeigt jedes Gerät mit Status „aktiv“ oder „gesperrt“ und dem letzten Kontakt; „Sperren“ sperrt ein Gerät nach Rückfrage.
- Ein neuer Kopplungscode ersetzt den noch offenen Code des Benutzers.
- Die Wartungssperre meldet gekoppelte Terminals nicht ab; ein gesperrtes oder entkoppeltes Terminal sieht eine Fehlerseite statt einer Weiterleitung.

### Geändert

- Anlagenterminal: Störungen und Tickets zeigt das Terminal nur, wenn der Terminal-Benutzer „Störungen ansehen“ bzw. „Tickets ansehen“ für die Abteilung der Anlage hat; sonst erscheint an der Stelle ein Hinweis, ohne beide Rechte „Keine Berechtigung“.
- Anlagenterminal: Ist der Easy-Mode ausgeschaltet, sind „Störung“ und „Ticket“ unter „Neu“ abgeblendet und das Terminal erklärt es, statt zur Anmeldeseite zu führen.
- Die Karte „Anlagenterminal: Rückkehrzeit“ in den Core-Einstellungen sehen nur Personen, die sie auch speichern dürfen (Benutzer verwalten).
- Kartennummern (RFID) werden ohne Rücksicht auf Groß- und Kleinschreibung und Leerzeichen am Rand verglichen: Ein gespeichertes `deadbeef` passt zu einer gelesenen `DEADBEEF`.

### Behoben

- HMI speichern: Fehlen „Ansehen/Bedienen am Terminal“ in einer Anfrage (z. B. älteres Formular), bleiben die gespeicherten Werte erhalten, statt auf die Standardwerte zurückzufallen.
- Rückkehrzeit des Terminals: Datenbankfehler beim Speichern werden gemeldet, statt „gespeichert“ zu zeigen.

### Sicherheit

- Karte am Terminal: höchstens 10 unbekannte Karten je Minute und Terminal; danach antwortet PDH mit „Zu viele unbekannte Karten“ (429).
- Neues Recht „HMI am Kiosk-Terminal der Anlage zeigen“ (`hmi.kiosk`) für Administratoren, Manager, Techniker und Anlagenverantwortliche; es gilt je Anlage, bei Rechten auf Abteilungsebene also nur für die Anlagen dieser Abteilung.
- HMI-Verbindungen anlegen und ändern verlangt „HMI-Verbindungen einrichten“ jetzt für die Abteilung der Anlage (bisher genügte das Recht in irgendeiner Abteilung).
- Terminals einrichten, ändern, prüfen und löschen nur mit „HMI-Verbindungen einrichten“ ohne Abteilungsbegrenzung (standardmäßig Administratoren).
- Ändert sich Adresse oder Fingerabdruck eines Terminals, verwirft PDH den gespeicherten Schlüssel und verlangt einen neuen – Schlüssel und VNC-Passwörter lassen sich so nicht auf ein anderes Gerät umlenken.
- An ein Terminal geht immer nur ein Befehl gleichzeitig; Befehle für archivierte Anlagen werden abgewiesen.
- PDH vertraut einem Terminal nur, wenn der Fingerabdruck seines Zertifikatsschlüssels stimmt; Schlüssel und VNC-Passwort werden verschlüsselt gespeichert, nie angezeigt und nie protokolliert.
- Terminal-Kopplung: Kopplungscodes und Geräte-Geheimnisse werden nur als SHA-256-Hash gespeichert, nie im Klartext.
- Nach 5 Fehlversuchen innerhalb von 5 Minuten je Quelle sind Kopplung und Geräteanmeldung für 5 Minuten gesperrt.
- Ein gesperrtes Gerät wird innerhalb von 30 Sekunden abgemeldet.
- Geräte-Zugänge werden von der JSON-Schnittstelle `/api/v1` abgewiesen.
- Die Geräte-Anmeldung liegt als HttpOnly-Cookie vor; Seiten-Skripte können sie nicht lesen.
- Gesperrte Geräte können Stammdaten nicht mehr zur Löschung vormerken.

## [0.81.1] – 2026-11-18

### Behoben

- Wartung: Ein Auftrag oder Plan, der heute fällig ist, wird nicht mehr schon ab 01:00 Uhr (im Sommer ab 02:00 Uhr) als „überfällig“ angezeigt.
- Leitstand und Übersichten im Browser: „Überfällig“ und „heute“ richten sich nach dem Datum vor Ort – bisher galt ein gestern fälliger Vorgang den ganzen Tag noch nicht als überfällig.
- Neu anlegen: Die Schnellwahl der Fälligkeit („heute“, „morgen“ …) und der Beginn einer Aufgabe nehmen kurz nach Mitternacht nicht mehr den Vortag.
- Anlagen-Verlauf und Zeitstrahl: Zeitraum-Knöpfe und der Sammler „Erledigt“ nutzen das Datum vor Ort statt UTC.
- Outlook-Kalender: Schichten erscheinen zur richtigen Uhrzeit (bisher 1–2 Stunden zu spät), Nachtschichten auch über die Zeitumstellung; schon eingetragene Schichten korrigiert der nächste Abgleich.
- Microsoft-Konto: „Letzter Sync“ zeigt die Ortszeit statt UTC.
- KVP-Auswertung: Der Zwölf-Monats-Verlauf hängt nicht mehr davon ab, dass Programm und Datenbank dieselbe Zeitzone haben.
- Datensicherung: Bei der Umstellung auf Winterzeit läuft ein Zeitplan um 02:xx nicht mehr doppelt; zwei Sicherungen derselben Uhrzeit überschreiben sich nicht mehr.

### Geändert

- Datensicherung: Neue Zeitpläne starten mit 03:00 Uhr statt 02:00 Uhr; das Formular weist darauf hin, dass eine Sicherung zwischen 02:00 und 02:59 im März ausfällt.

## [0.81.0] – 2026-11-18

### Neu

- Neu anlegen: Mit dem Recht „Rüstzeiten: erfassen …“ gibt es im Assistenten die Kachel **Rüstzeit** – Grund, Anlage und Beginn Schritt für Schritt wählen; ohne Ende läuft die Rüstzeit, mit Ende oder Dauer wird sie nachgetragen.
- Neu anlegen: Auf der Seite ohne Assistent führt der Knopf **Rüstzeit** zur Seite „Rüstzeit anlegen“, mit der Anlage der QR-Infoseite vorbelegt.
- Handbuch: „So legst du eine Rüstzeit über „Neu anlegen“ an“.

## [0.80.25] – 2026-11-18

### Geändert

- Netz-Abgleich: Sehen UniFi und Omada denselben Client (gleiche MAC-Adresse), steht er nur noch einmal in der Liste der Vorschläge. **Ausblenden** und **Zurückholen** gelten für den Client, egal aus welcher Quelle er stammt.
- Netz-Abgleich: Vorschläge einer ausgeschalteten Quelle erscheinen nicht mehr in der Liste und zählen nicht mehr mit. Sie bleiben gespeichert und sind wieder da, sobald die Quelle eingeschaltet wird.

### Behoben

- Eingebauter MQTT-Broker: War der TLS-Port schon von einem anderen Programm belegt, startete der ganze Broker nicht. Jetzt laufen die übrigen Ports weiter; die Prüfliste nennt in der Zeile **TLS-Port (mqtts)** den Grund.
- Broker-Status: Nach einem Knopf der Prüfliste konnte die Meldung eines anderen Eintrags erscheinen (z. B. der alte Fehler eines anderen Zertifikats). Jetzt zeigt die Prüfliste nur das Ergebnis der eigenen Aktion.
- Omada: Sonderzeichen im Standortnamen konnten die Chat-Meldung „Omada-Anbindung geändert“ verunstalten. Die Meldung nennt den Namen jetzt ohne diese Zeichen.

## [0.80.24] – 2026-11-17

### Behoben

- Während eines Updates konnte eine Seite kurz „Template-Fehler … no such template“ zeigen (z. B. die Server-Einstellungen), weil die neue Seite schon da war, das Programm aber noch nicht neu gestartet. Jetzt steht dort „Das PDH wird gerade aktualisiert“, und die Seite lädt von selbst neu.

## [0.80.23] – 2026-11-17

### Neu

- Eingebauter MQTT-Broker: Das PDH öffnet den MQTT-Port und den TLS-Port (z. B. 1883 und 8883) bei jedem Start des Brokers selbst in der Firewall des Servers (ufw) – Geräte im Haus erreichen den Broker ohne Handarbeit am Server.
- Broker-Status: Die Prüfliste zeigt die neue Zeile **Firewall am Server** mit dem Knopf **Ports öffnen**. Kann das PDH die Firewall nicht ändern (kein Update-Agent, Docker-Betrieb, Fehler), steht dort der Befehl für den Server.
- Broker-Status: Die Prüfliste gibt es jetzt auch für einen Broker ohne eigenen Namen – dort mit der Zeile zur Firewall.
- Handbuch: „So geht's: Ports in der Firewall öffnen“.

### Behoben

- Broker-Status: „Name im Haus“ meldete „zeigt im Haus auf Cloudflare“, obwohl der Name an der UDM Pro richtig eingetragen war – wenn der Server selbst zusätzlich einen DNS außerhalb des Hauses fragt. Jetzt zählt der Eintrag an der UDM Pro.
- Broker-Status: Zeigt der Name über IPv6 weiter nach außen, steht das als Hinweis bei „Name im Haus“ – Geräte, die IPv6 bevorzugen, erreichen mqtt und mqtts sonst nicht.

### Sicherheit

- Wer eine Import-Verbindung bearbeiten darf (`import.write`), lässt damit die Ports des eingebauten Brokers in der Firewall des Servers öffnen. Geöffnet werden nur TCP-Ports ab 1024 und nie die von Datenbank, Ausfallschutz oder Update-Agent; ins Internet wird nichts freigegeben, und das PDH schließt oder ändert keine anderen Regeln.

## [0.80.22] – 2026-11-17

### Neu

- IT-Assets → Netz-Abgleich: **SNMP v3** ist die dritte Quelle neben UniFi und Omada – Geräte ohne Controller (Switches anderer Hersteller, Drucker, USV, NAS) werden einzeln gefragt und IT-Assets mit Modell, Firmware, MAC, Zustand und Anschlüssen.
- Server-Einstellungen: neuer Reiter **SNMP** für Zugangsprofile (Benutzer, Verfahren, zwei Kennwörter); ein Profil gilt für viele Geräte.
- Seite Netz-Abgleich: neue Karte **SNMP-Geräte** mit Adresse, Port, Profil, Zustand und letztem Fehler; **Prüfen** zeigt sofort, was ein Gerät antwortet, oder den Grund in Klartext.
- Schutz vor falschem Alarm: Lehnt ein Gerät den Zugang ab, gilt es als „unbekannt“ statt offline; antwortet keines von mindestens 3 Geräten, entsteht kein Ausfall-Ticket.
- SNMP: Ein Gerät gilt erst als „offline“, wenn es dem gerade fragenden Server schon einmal geantwortet hat – nach einer Umschaltung im Verbund, einem Neustart oder einer längeren Pause entstehen so keine Tickets für Geräte, die den Server nur nicht freigeschaltet haben.
- SNMP: Antwortet länger als die Karenz kein einziges Gerät, bekommen die Verantwortlichen des Netz-Abgleichs eine Nachricht statt vieler Tickets.
- SNMP: Kann der PDH-Server selbst nicht senden (z. B. kein Weg ins Netz), gelten die Geräte als „unbekannt“ statt offline.
- SNMP: Reicht die Zeit eines Laufs nicht für alle Geräte, behalten die nicht gefragten ihren Zustand, und der nächste Lauf beginnt bei ihnen.
- SNMP-Geräteliste: Hinweis mit Link, wenn das IT-Asset eines Geräts vom Abgleich getrennt ist; doppelte Einträge desselben Geräts ergeben kein zweites Asset; konnte gar kein Gerät gefragt werden, steht das an der Quelle.
- SNMP: Die MAC-Adresse eines Geräts ohne Bridge-Adresse stammt vom ersten echten Netzwerkanschluss (bevorzugt einem aktiven), nicht mehr von einer virtuellen Schnittstelle.
- Hinweis: SNMP v3 ist im Labor geprüft und noch nicht an echten Switches und Druckern erprobt.
- Handbuch: „So bindest du ein Gerät per SNMP v3 an“ und „So legst du ein SNMP-Zugangsprofil an“.

### Geändert

- Die Seite Netz-Abgleich zeigt den Stand für drei Quellen; Vorschläge kommen weiter nur aus UniFi und Omada, SNMP liefert keine.
- Am IT-Asset erscheint die Spalte PoE der Anschluss-Tabelle nur noch, wenn das Gerät PoE meldet.

### Sicherheit

- Neues Recht „SNMP-Zugangsprofile verwalten“ (`system.snmp`): Es bekommen alle Rollen und Benutzer, die „Namen im Haus eintragen (UniFi)“ (`system.unifi`) haben – niemand wird ausgesperrt, niemand bekommt mehr als bisher.
- Neues Recht „SNMP: Zugangsprofile löschen (Bereichsadministrator)“ (`system.snmp_admin`): Nur damit lässt sich ein Zugangsprofil endgültig löschen; es bekommen nur Rollen, die schon Bereichsadministrator der Zertifikate sind und die Profile verwalten dürfen.
- Das PDH fragt Geräte nur angemeldet und verschlüsselt (SNMP v3); SNMP v1/v2c, MD5 und DES gibt es nicht, und abgefragt werden nur Adressen im eigenen Netz.
- Die Kennwörter der Zugangsprofile liegen nur verschlüsselt in der Datenbank und werden nie wieder angezeigt oder protokolliert.
- Ein Gerät aus der SNMP-Geräteliste entfernen darf nur die IT-Administration (`it.admin`); hat das Gerät schon ein IT-Asset, zählt das Recht für dessen Abteilung. Das IT-Asset bleibt dabei bestehen.
- Handbuch: Für SNMP-Zugangsprofile werden lange, zufällige Kennwörter (mindestens 16 Zeichen) empfohlen.

## [0.80.21] – 2026-11-17

### Neu

- IT-Assets → Netz-Abgleich: **Omada (TP-Link)** ist die zweite Quelle neben UniFi – Switches, Access Points und Gateways aus dem Omada-Controller werden IT-Assets mit Hersteller TP-Link, verbundene Geräte erscheinen als Vorschläge.
- Server-Einstellungen: neuer Reiter **Omada** für Adresse, Omada-ID, Client-ID, Client-Secret und Standort des Controllers, mit Bestätigung des Fingerabdrucks und dem Knopf **Verbindung prüfen**.
- Hinweis: Die Omada-Anbindung ist nach der Dokumentation des Herstellers gebaut und noch nicht an einem echten Controller erprobt.
- Handbuch: „So bindest du einen Omada-Controller an“ und „Omada als zweite Quelle“ im Abschnitt Netz-Abgleich.

### Geändert

- Die Seite Netz-Abgleich zeigt den Stand je Quelle (UniFi, Omada) und hat in den Einstellungen einen Schalter je Quelle; „Jetzt abgleichen“ läuft über alle eingeschalteten Quellen.
- Die Liste der Vorschläge gilt für beide Quellen und hat die neue Spalte „Quelle“; ein Gerät, das schon als Asset aus der anderen Quelle bekannt ist, wird nicht noch einmal vorgeschlagen.
- Bei Omada-Geräten gibt es keine Anschluss-Tabelle und keinen Hinweis „Update verfügbar“; ein unbekannter Zustand löst nie ein Ausfall-Ticket aus.

### Sicherheit

- Neues Recht „Omada-Controller anbinden“ (`system.omada`): Es bekommen alle Rollen und Benutzer, die „Namen im Haus eintragen (UniFi)“ (`system.unifi`) haben – niemand wird ausgesperrt, niemand bekommt mehr als bisher.
- Das Omada-Client-Secret liegt verschlüsselt in der Datenbank und wird nie angezeigt, gemeldet oder protokolliert.
- Das PDH verbindet sich nur mit einem Omada-Controller im Hausnetz (https, private Adresse) und nur, wenn er den bestätigten Fingerabdruck zeigt; es liest nur und ändert am Controller nichts.
- Eine geänderte Controller-Adresse verlangt das Client-Secret neu und löscht den bestätigten Fingerabdruck.

## [0.80.20] – 2026-11-17

### Neu

- MQTT: Der integrierte Broker kann einen **eigenen Namen** bekommen (z. B. `mqtt.firma.de`, Feld „Name des Brokers“ an der Verbindung) – Geräte und Apps tragen den Namen ein statt einer IP-Adresse.
- MQTT: Mit Name gibt es einen zusätzlichen **TLS-Port (mqtts, z. B. 8883)**; das Zertifikat kommt aus der Zertifikatsliste und gilt nach einer Erneuerung ohne Neustart. Der bisherige Port ohne TLS läuft unverändert weiter.
- MQTT: Apps und Dienste erreichen den Broker unter `wss://name/` (Port 443) – im Haus und von außen mit derselben Adresse.
- Der Broker-Status zeigt eine **Prüfliste** (Zertifikat, Name im Haus, Tunnel, TLS-Port, WebSocket über 443) mit Knöpfen zum Einrichten.
- Server-Einstellungen → Cloudflare-Tunnel: Die Tabelle der Tunnel-Ziele hat eine Zeile **MQTT** für jeden Broker mit eigenem Namen.
- Handbuch: neues Kapitel „MQTT-Broker unter eigenem Namen“.

### Geändert

- Der Broker-Status nennt die fertigen Adressen (`mqtt://`, `mqtts://`, `wss://`) zum Kopieren, wenn der Broker einen Namen hat.
- TIA-Baustein: Hat der Broker einen Namen, ist er als Adresse vorbelegt; mit dem Haken „TLS“ setzt die Seite den Namen und den TLS-Port ein.

### Behoben

- IT-Assets: Auf schmalen Bildschirmen (Handy) sind die Knöpfe im Kopf der Asset-Seite wieder ganz sichtbar; sie rutschen in eine zweite Zeile.
- IT-Assets: Der Hinweis im Feld „Eigene Karenz“ ist ganz lesbar.

## [0.80.19] – 2026-11-16

### Neu

- IT-Assets: Die neue Seite **IT-Kategorien** (Knopf „Kategorien“ auf der IT-Seite) lässt dich Kategorien mit Name, Symbol und Reihenfolge anlegen, bearbeiten, aus- und einblenden und – wenn keine Assets darin liegen – löschen; die bisherigen sieben Arten sind jetzt Kategorien.
- IT-Assets: Jede Kategorie hat eine **Karenz** bis zum Ausfall-Ticket; leer gilt der allgemeine Wert aus dem Netz-Abgleich.
- IT-Assets: Auf der Karte „Netz“ lässt sich eine **eigene Karenz** je Gerät eintragen; es gilt erst der Wert am Gerät, dann der der Kategorie, dann der allgemeine.
- Das Ausfall-Ticket „Netzgerät offline“ nennt die wirksame Karenz („Karenz: N min“).

### Geändert

- Netz-Abgleich: Ob ein neu übernommenes Gerät überwacht wird, steht jetzt in der Kategorie („Neu übernommene Geräte überwachen“); die Vorgaben bleiben wie bisher (Workstation, Telefon und Tablet aus, alle anderen an).
- Netz-Abgleich: Beim Übernehmen stehen alle aktiven Kategorien außer Netzwerk zur Wahl.
- Listen, Filter und Formulare der IT-Assets nutzen die Kategorien; ausgeblendete Kategorien bleiben an Assets sichtbar, die sie schon haben.
- Lieferanten und Hersteller zeigen bei IT-Assets den Namen der Kategorie statt eines internen Schlüssels.

### Behoben

- Sicherung: Eine ältere Sicherung lässt sich auch dann wiederherstellen, wenn ein Update inzwischen eine Verknüpfung in der Datenbank angelegt hat; die Wiederherstellung bricht nicht mehr ab.
- IT-Assets: Verknüpfte IT-Assets zeigen ohne Hostnamen den Namen der Kategorie statt eines internen Schlüssels.

### Sicherheit

- Neues Recht „IT-Kategorien pflegen“ (`it.categories`); es haben automatisch alle Rollen mit „IT: Bereichsadministrator“ (`it.admin`), mit deren Abteilung. Die Seite ansehen darf, wer IT-Infrastruktur ansehen darf.
- Eine IT-Kategorie endgültig löschen darf nur, wer „IT: Bereichsadministrator“ (`it.admin`) hat – wie bei allen anderen Bereichen.

## [0.80.18] – 2026-11-16

### Behoben

- IT-Assets: Die Port-Tabelle der Karte „Netz“ zeigt Zustand und PoE jetzt auf Deutsch („aktiv“, „getrennt“, „an“, „aus“) statt „UP“/„DOWN“.

## [0.80.17] – 2026-11-16

### Neu

- IT-Assets: Die neue Seite **Netz-Abgleich** liest Switches, Access Points und Gateways aus UniFi und legt sie als IT-Assets an; IP, Modell, Firmware, Zustand, Uplink und Ports bleiben automatisch aktuell.
- Clients aus dem Netz erscheinen als Vorschläge, die du als Arbeitsplatz, Drucker, Telefon, Tablet, Server oder Sonstiges übernehmen oder ausblenden kannst.
- Ist ein überwachtes Netzgerät länger als die eingestellte **Karenz bis zum Alarm** offline, entsteht das Alarm-Ticket „Netzgerät offline“; beim Lösen ist die Ursache Pflicht.
- Die IT-Liste zeigt den Zustand als Marke und hat den Filter „Nur offline“; auf dem Gerät gibt es die Karte „Netz“ mit Port-Tabelle und die Knöpfe „Quelle trennen“ und „Wieder verbinden“.

### Sicherheit

- Neues Recht „Netz-Abgleich einrichten und Vorschläge übernehmen“ (`it.netsync`); es haben automatisch alle Rollen, die IT-Assets bearbeiten dürfen; die Bereichsadministratoren IT haben es über `it.admin`.

## [0.80.16] – 2026-11-15

### Behoben

- Startseite: Die Widgets werden beim Öffnen nur noch einmal geladen statt manchmal doppelt; das spart Anfragen an den Server und beseitigt eine Fehlermeldung in der Browser-Konsole.

## [0.80.15] – 2026-11-15

### Neu

- Energiedaten: An jeder Messstelle lassen sich **Schwellwerte** festlegen (über oder unter einem Grenzwert, mit Zeitraum, Rückschaltzeit, Tag, Priorität und Verantwortlichem). Das PDH wertet je Messart aus (Mittelwert, Menge, Summe) und prüft nur vollständige Zeiträume.
- Bei einer Überschreitung entsteht **ein Alarm-Ticket** mit Tag, Anlage und Priorität; die Verantwortlichen bekommen eine Nachricht im Chat und per Mail. Der Alarm endet erst nach der Rückschaltzeit am Stück. Wird die Grenze bei offenem Ticket erneut überschritten, kommt ein Eintrag „Erneut überschritten …“ statt eines neuen Tickets.
- Die Messstellen-Übersicht hat die Spalte **Schwellwerte** (Anzahl · Alarme) und den Filter „mit offenem Alarm“.

### Behoben

- Ticketlisten funktionieren auch bei Tickets ohne Beschreibung.

### Sicherheit

- Neues Recht **Schwellwerte pflegen** (`energy.thresholds`); alle Rollen mit „Messstellen pflegen“ haben es. Schwellwerte löschen darf nur der Bereichsadministrator.
- Alarm-Tickets lassen sich auf keinem Weg lösen, schließen, archivieren oder verwerfen, ohne dass die Ursache beschrieben ist.

## [0.80.14] – 2026-11-15

### Behoben

- TIA-Baustein: Der vorgeschlagene Topic schreibt Umlaute im Namen der Verbindung jetzt aus („Prüfung“ wird zu „pruefung“) statt sie durch Bindestriche zu ersetzen.

## [0.80.13] – 2026-11-15

### Neu

- Siemens-Steuerungen: An MQTT-Verbindungen gibt es unter „Werkzeuge“ den **TIA-Baustein zum Herunterladen**. Das PDH erzeugt daraus fertige Quellen für das TIA Portal (S7-1500, S7-1200 ab Firmware 4.2) in zwei Varianten: eigenständig ohne TLS oder mit der Siemens-Bibliothek LMQTT (TLS möglich).

- Die Werte kommen aus einem eigenen Datenbaustein der Steuerung. Große Datenmengen gehen automatisch in mehreren Nachrichten mit gleichem Zeitstempel. Vor dem Herunterladen zeigt „Prüfen“, was gesendet wird und was nicht (das geht auch auf dem Spiegelserver).

- Auf Wunsch legt das PDH beim Herunterladen die Zuordnungen gleich an, dazu eine für den Heartbeat. Ein erneutes Herunterladen erzeugt keine Doppelten; nur das Heartbeat-Intervall wird übernommen (Heartbeat 0 schaltet die Überwachung ab).

- Neue Anzeige „Steuerung meldet sich nicht“, wenn der Heartbeat länger als drei Intervalle ausbleibt: als Hinweis auf der Verbindungsseite, als Marke in der Zuordnung und in der Übersicht der Zuordnungen.

- Neues Handbuch-Kapitel „Steuerung per MQTT anbinden (TIA Portal)“ mit Schritt-für-Schritt-Anleitung und Statuscodes.

### Sicherheit

- Neues Recht „Steuerungsbaustein (TIA Portal) herunterladen“ (`import.tia`, Gruppe „Daten & Schnittstellen“). Es haben alle Rollen mit „Import ansehen“; niemand wird durch das Update ausgesperrt.

- Das Kennwort der Verbindung steht nur in der Datei, wenn es ausdrücklich angekreuzt wird – und nur mit dem Recht „Import verwalten“. Das Herunterladen mit Kennwort wird im Verlauf der Verbindung festgehalten. Sonst steht ein Platzhalter in der Datei.

## [0.80.12] – 2026-11-15

### Neu

- Energiedaten: Neue Seite „Messstellen“ (Navigation → Daten). Jeder importierte Wert lässt sich in einer Tabelle einer Anlage zuweisen – mit Messstellen-ID, Einheit, Art (Zählerstand, Verbrauch, Momentanwert) und Faktor.

- Energiedaten: Berechnete Messstellen rechnen mit einer Formel aus anderen Messstellen, zum Beispiel `[GESAMT] - [LINIE-A]`. Zirkelbezüge und unbekannte Messstellen weist das PDH mit einer verständlichen Meldung ab. Ändert sich Quelle, Faktor, Art oder Formel, zählt der Sprung nicht als Verbrauch.

- Energiedaten: Das PDH legt jede Minute den Wert jeder Messstelle ab und behält die Minutenwerte 400 Tage. Jede Lesung zählt genau einmal in der Minute, in der sie ankam, auch wenn die Quelle öfter als einmal je Minute liefert. Ist die Quelle zu alt oder kein Zahlenwert, oder kam bei Verbrauch keine Lesung, gibt es für diese Minute keinen Wert – nie eine 0.

- Energiedaten: Die Übersicht über alle Messstellen aller Anlagen lässt sich nach Anlage, echt oder berechnet, exportieren, aktiv, Einheit, Art, Verbindung und Suchtext filtern; „Nur ohne aktuellen Wert“ zeigt Messstellen, deren Quelle nicht mehr liefert.

- Energiedaten: Im Reiter „Einstellungen“ der Messstellen legt der Bereichsadministrator fest, nach wie vielen Minuten ein Quellwert als veraltet gilt, wie lange Minutenwerte bleiben und welche Vorgaben neue Efficio-Exporte bekommen.

- Export: Neue Art „Efficio-CSV (Energiedaten)“ liefert die Minutenwerte der Messstellen als CSV für Berg Efficio. Die Datei wird alle 15 Minuten ergänzt (einstellbar) und enthält Zeilen im Minutentakt (einstellbar); Zeitformat, Zeitbezug (Ortszeit, UTC oder Ortszeit mit Zeitzonenangabe), Dezimalkomma, Kopfzeile, Zeichensatz, Dateilänge und Aufbewahrung lassen sich einstellen.

- Export, Efficio: Die Dateien liegen zum Abholen im PDH, auf einem Netzlaufwerk oder auf einem FTP- bzw. SFTP-Server. Dateien werden erst vollständig geschrieben und dann umbenannt, damit nie eine halbe Datei gelesen wird; was nicht ankommt, wird beim nächsten Lauf nachgelegt. Ist ein Ziel nicht erreichbar, hält das die anderen Exporte nicht auf.

- Export, Efficio: Die Seite „Dateien & Protokoll“ zeigt die erzeugten Dateien zum Herunterladen und die letzten 30 Läufe samt Lücken; „Verbindung testen“ prüft die Ablage und „Jetzt exportieren“ startet einen Lauf von Hand.

- Export, Efficio: Läuft ein Lauf ohne Messwerte, entsteht keine Datei – auch keine nur mit Kopfzeile. Fehlende Werte werden nicht erfunden, sie stehen als Hinweis im Protokoll.

### Sicherheit

- Neue Rechte „Messstellen sehen“, „Messstellen pflegen“ und „Messstellen löschen (Bereichsadministrator)“; wer bisher Export ansehen oder verwalten durfte, bekommt die ersten beiden mit gleicher Abteilung. Die Einstellungen der Energiedaten ändert nur der Bereichsadministrator.

- Efficio-Export: Das FTP-/SFTP-Kennwort wird verschlüsselt gespeichert und nie angezeigt; SFTP verbindet nur mit einem Server, dessen Fingerabdruck du bestätigt hast.

## [0.80.11] – 2026-11-14

### Neu

- Verbindungen: Neuer Reiter „Explorer“ für MQTT-, OPC-UA- und Modbus-Verbindungen. Er zeigt Werte der Maschine live (höchstens 15 Minuten je Sitzung, drei Sitzungen je Benutzer, 20 am Server) und lässt einzelne Werte testweise schreiben – nach Rückfrage und mit Eintrag im Verlauf der Verbindung. Auf dem Spiegelserver ist er nur lesend.

- Explorer, MQTT: Er zeigt die Themen als Baum mit letztem Wert, Anzahl, Zeit und Retained-Kennzeichen, stellt JSON-Werte aufbereitet dar, zeichnet bei Zahlen eine kleine Kurve, filtert mit Platzhaltern und sendet Werte testweise. Der gesendete Inhalt steht im Verlauf der Verbindung.

- Explorer, OPC UA: Knoten lassen sich schrittweise aufklappen; der Explorer zeigt Wert, Datentyp, Zeitstempel, Qualität und Zugriffsrechte, verfolgt mehrere Knoten live und schreibt testweise (nur beschreibbare Knoten). Meldet sich die Verbindung mit Benutzer und Passwort an, weist der Explorer darauf hin, dass die Verbindung ohne Verschlüsselung (Sicherheitsrichtlinie None) läuft und das Passwort im Klartext übers Netz geht.

- Explorer, Modbus TCP: Er liest Coils, Discrete Inputs, Holding und Input Register (bis 125 Register bzw. 2000 Bits je Lesen), deutet jedes Register als 16-, 32- und 64-Bit-Ganzzahl oder Gleitkommazahl in den vier gängigen Byte- und Wortreihenfolgen (ABCD, CDAB, BADC, DCBA), verfolgt den Bereich live im Takt von 1 bis 60 Sekunden und schreibt Coils und Holding Register testweise; je Verbindung sind höchstens zwei Zugriffe gleichzeitig möglich. Beim Verfolgen kommen nur geänderte Werte der gewählten Reihenfolge; die Matrix aller Reihenfolgen lädt erst der Klick auf eine Zeile. Auch abgelehnte Schreibversuche stehen im Verlauf.

### Geändert

- Zuordnungen: Im Explorer wird ein Wert mit „Als Zuordnung übernehmen“ (im Export „Als Zielfeld übernehmen“) direkt zur Zuordnung, ohne die Seite neu zu laden. Bei MQTT kann eine Zuordnung ein einzelnes JSON-Feld eines Themas sein, bei Modbus enthält sie zusätzlich die Byte- und Wortreihenfolge (z. B. CDAB bei WAGO); der Export schreibt Modbus-Werte in dieser Reihenfolge, auch als 64-Bit-Wert. Bestehende Zuordnungen bleiben unverändert gültig. Zuordnungen mit Reihenfolge (Modbus) oder JSON-Pfad (MQTT, `thema#pfad`) versteht erst Version 0.80.11 und neuer – im Verbund beide Server gleich aktualisieren.

- Zuordnungen: Bei Modbus- und OPC-UA-Verbindungen holt der Knopf „Werte jetzt aktualisieren“ im Reiter „Zuordnungen“ alle Werte sofort.

- Explorer, Modbus: Testweise geschrieben wird nur noch mit der Einheit der Verbindung; Einheit 0 (Rundruf) ist gesperrt, das Schreibformular sperrt sich bei abweichender Einheit und die Rückfrage nennt die Einheit.

- Der MQTT-Sniffer, „Namespace durchsuchen“ und „Register lesen“ sind im Explorer aufgegangen; die Werkzeuge der Verbindung führen jetzt zum Reiter „Explorer“, alte Lesezeichen leiten dorthin um.

- Bibliotheken angehoben (MQTT paho 1.5.1, OPC UA gopcua 0.9.1). Die Modbus-Bibliothek wurde gewechselt (simonvetter/modbus 1.6.4 statt goburrow); Vorschau, Export, Abfragen und Verbindungsprüfung verhalten sich unverändert, Fehlermeldungen von Geräten können aber anders lauten.

### Sicherheit

- Der Explorer belastet echte Geräte und verlangt deshalb das Recht „Import ausführen“ bzw. „Export ausführen“; Schreiben zusätzlich „Import verwalten“ bzw. „Export verwalten“. Schreiben und Senden fragen vorher nach, stehen im Verlauf der Verbindung (auch abgelehnte Versuche) und sind auf dem Spiegelserver gesperrt; Sitzungen sind auf 15 Minuten, drei je Benutzer und 20 je Server begrenzt.

## [0.80.10] – 2026-11-14

### Neu

- Datennetz: Der neue Abschnitt „Datennetz prüfen“ zeigt mit ✓, ⚠ und ✗, ob dieser Server, die anderen PDH-Server und jeder Client im Datennetz sind, die richtigen Tags tragen und ihre Ports erreichbar sind – mit Klartext und Hinweis zur Abhilfe, z. B. „Gerät trägt tag:pdh-test1 statt tag:pdh – der Client lässt es nicht herein.“
- Datennetz: Optional lässt sich ein Tailscale-API-Token hinterlegen. Dann liest die Prüfung zusätzlich die Geräteliste und die Access controls, meldet fehlende tagOwners und Freigaben und zeigt die fehlenden Zeilen zum Kopieren. Die Access controls ändert das PDH nie selbst. Das Ergebnis bleibt 30 Sekunden gespeichert.
- Datennetz: Der Knopf „Tags korrigieren“ ergänzt bei PDH-Servern tag:pdh und bei Clients tag:pdh-data, ohne andere Tags zu entfernen, und ordnet Geräte nur über ihre Adresse im Datennetz zu (nach Rückfrage, nur für den Bereichsadministrator und nicht auf dem Spiegelserver); jede Änderung steht im Ereignisprotokoll.
- Das Handbuch erklärt im Kapitel „Datennetz“, wie man das Datennetz prüft und einen API-Token anlegt, und nennt „Anmeldung EOF“ als Zeichen für falsche Tags.

### Geändert

- Der Daten-Client schreibt ins Protokoll, wenn er eine Gegenstelle ohne tag:pdh abweist („Verbindung von … abgewiesen: Tags …, erwartet tag:pdh“), höchstens einmal je Minute und Adresse.

### Sicherheit

- Der Tailscale-API-Token wird verschlüsselt gespeichert, nie angezeigt und nie im Protokoll genannt; der Zugriff auf Tailscale geschieht nur auf Knopfdruck und mit Zeitgrenzen. Tags korrigieren braucht das Recht „Datennetz: Clients löschen (Bereichsadministrator)“.

## [0.80.9] – 2026-11-14

### Behoben

- Updates auf Servern scheiterten beim Nachladen der neuen Go-Version (fehlendes GOPATH); das Update setzt es jetzt selbst und zeigt Fehler verständlich an. Wer 0.80.8 einspielen will und hängen bleibt: einmalig `GOPATH=/var/cache/pdh-updater/go` in /opt/pdh-server/.env eintragen und den Update-Agenten neu starten.

## [0.80.8] – 2026-11-14

### Neu

- Datennetz: Der Daten-Client läuft am Standort neben der Fremddatenbank (z. B. SQL Server oder MySQL) und verbindet sie über ein privates Netz (Tailscale) mit den PDH-Servern, ohne dass dafür ein Port ins Internet geöffnet wird. Server und Client finden sich über das Netz von tailscale.com, die Daten selbst laufen direkt zwischen beiden; Betriebsprotokolle werden nicht an Tailscale gesendet.
- Neues Programm „Daten-Client“ für Windows und Linux: Es wird auf dem Rechner am Standort der Fremddatenbank mit einem Befehl eingerichtet und läuft danach im Hintergrund. Es kennt alle PDH-Server und meldet sich nach einem Rollentausch von selbst beim neuen aktiven Server.
- Neuer Verbindungsweg „Datennetz“: Eine Verbindung (SQL Server oder MySQL) läuft statt über einen Instanznamen über einen festen Port eines Daten-Clients im Datennetz; MySQL-Verbindungen haben jetzt auch die Wege VPN und Datennetz.
- Neue Seite „Datennetz“ mit den Clients, der Freigabe-Zeile für das Tailnet, dem Sperren und Entfernen von Clients und den Downloads des Daten-Clients.
- Das Handbuch erklärt im Kapitel „Datennetz“ Einschalten, Einrichten eines Clients, Umstellen einer Verbindung und Sperren.

### Geändert

- Das PDH baut jetzt mit Go 1.27 und aktuellen Bibliotheken. Beim nächsten Update lädt der Server dafür einmalig die neue Go-Version (Download unter 100 MB, entpackt etwa 250 MB) aus dem Internet nach; ohne Internetzugang bricht das Update ab und die bisherige Version bleibt in Betrieb.
- Die Programme des Daten-Clients stehen erst nach dem zweiten Update zum Download bereit: Das erste Update bringt den Bau mit, danach liegen die Dateien auf dem Server.

### Sicherheit

- Das Datennetz hat eigene Rechte; wer es bisher stillschweigend verwalten durfte (Administratoren), bekommt sie, alle anderen nicht.
- Der Zugangsschlüssel (Token) eines Clients wird nur einmal angezeigt und nur als Prüfwert (Hash) gespeichert.
- Über das Datennetz sind nur feste, freigegebene Ports erreichbar, keine beliebigen Ziele.
- Beim Sperren eines Clients wird seine Verbindung sofort getrennt.

## [0.80.7] – 2026-11-14

### Behoben

- Im Chat lassen sich Nachrichten jetzt auch am Handy (Nachricht antippen) und im Chat-Reiter der rechten Seitenleiste löschen, jeweils mit Rückfrage.

## [0.80.6] – 2026-11-14

### Neu

- Server-Einstellungen, Reiter Cloudflare-Tunnel: Die neue Karte „Client-Zertifikate bei Cloudflare (mTLS)“ zeigt je Name, ob Cloudflare dafür ein Client-Zertifikat verlangt, und kennzeichnet die Namen von PDH und Nextcloud.
- Mit „Abschalten“ nimmt das PDH nur diesen einen Namen aus der mTLS-Liste von Cloudflare; „Einschalten“ macht es rückgängig. Damit hört die Nextcloud-App auf dem Handy auf, über das Internet nach einem Zertifikat zu fragen.
- Die Karte zeigt auch die WAF-Regeln mit Zertifikatsprüfung und weist nach dem Abschalten auf aktive Regeln hin, die im Cloudflare-Dashboard zu prüfen sind; Regeln ändert das PDH nie.
- Das Handbuch erklärt unter „So behebst du: Nextcloud-App fragt über das Internet nach einem Zertifikat“ Ursache und Abhilfe.

### Sicherheit

- Das Abschalten von mTLS bei Cloudflare braucht das Recht „Cloudflare verwalten“ und geht als Nachricht an alle Administratoren; ohne mTLS schützt von außen die Anmeldung, im Firmennetz weiter die Zertifikatspflicht von nginx.

## [0.80.5] – 2026-11-14

### Sicherheit

- Easy-Modus: Die Bremse gegen zu viele Meldungen von derselben Adresse lässt sich nicht mehr mit einer erfundenen Absenderangabe (X-Forwarded-For) umgehen; weitergereichte Adressen zählen nur noch, wenn die Anfrage über den eigenen Server (Cloudflare-Tunnel) kommt.

## [0.80.4] – 2026-11-14

### Neu

- Mail-Brücke: Nextcloud verschickt seine Mails (neues Konto, Freigaben, „Passwort vergessen“, Benachrichtigungen) jetzt immer über das PDH – auch wenn das PDH über Microsoft 365 sendet, was Nextcloud selbst nicht kann.
- Ändert sich der Versandweg im PDH (SMTP oder Microsoft 365), gilt das sofort auch für Nextcloud, ohne Neustart.
- In den Server-Einstellungen unter Nextcloud zeigt die neue Karte „Mailversand über das PDH“, ob die Brücke läuft, wann Nextcloud angeschlossen wurde, wann die letzte Mail wegging und was zuletzt schiefging; ein Knopf schließt Nextcloud an, das PDH tut es nach dem Start auch von selbst.
- Der SMTP-Versand des PDH funktioniert jetzt mit jedem Anbieter: Verschlüsselung per STARTTLS, SSL/TLS oder gar nicht, mit und ohne Anmeldung, und der übliche Port richtet sich nach der Verschlüsselung (587, 465, 25).

### Geändert

- Der SMTP-Port hat keinen festen Standard mehr: Ist keiner eingetragen, gilt der übliche zur Verschlüsselung (STARTTLS 587, SSL/TLS 465, ohne 25); ein eingetragener Port bleibt, wie er ist.
- Beim SMTP-Versand ohne Verschlüsselungspflicht nutzt das PDH STARTTLS trotzdem, wenn der Server es anbietet, und meldet sich nur an, wenn der Server eine Anmeldung anbietet.

### Behoben

- Apps lassen sich in Nextcloud 35 über die Oberfläche installieren: Das Installationsskript liefert `.mjs`-Dateien als JavaScript aus und setzt den Sicherheitskopf `Strict-Transport-Security`.

### Sicherheit

- Die Mail-Brücke nimmt nur Verbindungen von diesem Server an (127.0.0.1), verlangt eine Anmeldung mit zufälligem, verschlüsselt gespeichertem Passwort und begrenzt Mails auf 25 MB, 50 Empfänger und 300 je Stunde.
- Das Passwort für Nextcloud geht nicht über Prozess-Argumente oder Protokolle an den Update-Agenten; Fehlertexte von Microsoft stehen nur im Server-Protokoll.
- Mail-Brücke: Verdeckte Empfänger (Bcc) gehen nie an die anderen Empfänger; es bleibt genau ein Absender (PDH), weitere From-, Sender- und Resent-Zeilen entfallen; über Microsoft 365 müssen alle Empfänger der Kopfzeilen auch im Umschlag stehen (Grenze von 50 Empfängern).
- Mail-Brücke: Nach einer falschen Anmeldung wartet das PDH eine Sekunde und trennt nach drei Fehlversuchen; das Protokoll warnt höchstens einmal je Minute. Ist der Port der Brücke von einem anderen Programm belegt, steht das im Fehlerprotokoll und auf der Karte.

## [0.80.3] – 2026-11-14

### Neu

- Rüstzeiten: Umrüsten, Reinigen und Formatwechsel sind jetzt ein eigener Vorgang (RZ-0001, …) mit Liste und Detailseite unter „Rüstzeiten“ und den Status Rüsten, Beendet und Störung durch Rüsten.
- Rüstzeiten: An der Anlage und im Easy-Modus starten Rüsttasten mit einem Tippen die Rüstzeit, „Fertig“ beendet sie.
- Rüstzeiten: Rüstgründe und Rüsttasten werden im Katalog unter Infrastruktur gepflegt und den Anlagen zugeordnet.
- Rüstzeiten: In den Core-Einstellungen gelten die maximale Rüstzeit (Standard 120 Minuten) und die Karenzzeit (Standard 15 Minuten); jede Anlage darf eine kürzere Höchstdauer haben, bei einem zu hohen Wert erscheint ein Hinweis.
- Rüstzeiten: Läuft das Rüsten länger als Höchstdauer plus Karenzzeit, entsteht genau eine Störmeldung „Störung durch Rüsten“, die Anlage gilt als stehend und die Störungsrichtlinie greift.
- Zertifikate: Die Zertifikatsseite und die Karte „Zertifikat für die Nextcloud-App“ zeigen jetzt, ob Nextcloud überhaupt Zertifikate abfragt („Zertifikatspflicht aktiv“, „nicht eingerichtet“ mit dem fertigen Befehl, „nicht prüfbar“); bei „Server (Nextcloud)“ erklärt ein Hinweis, wann das Let's-Encrypt-Zertifikat reicht.

### Sicherheit

- Neue Rechte „Rüstzeiten: ansehen“, „Rüstzeiten: erfassen, korrigieren, Katalog und Höchstdauer pflegen“ und „Rüstzeiten: Bereichsadministrator“; endgültig löschen darf nur der Bereichsadministrator, bisherige Rollen mit Anlagenrechten haben die passenden Rechte automatisch bekommen.

## [0.80.2] – 2026-11-13

### Neu

- Abgleich mit Fremdsystemen: Meldungen aus einer fremden SQL-Server-Datenbank werden im PDH zu Tickets oder Störmeldungen, Änderungen und Kommentare gehen zurück – ein Zusatz, ohne den alles unverändert läuft. Im Fremdsystem wird nie gelöscht und keine Meldung angelegt.
- Abgleich: Neuer Bereich „Abgleich“ in der Navigation mit einem Cockpit je Profil in fünf Schritten – Quelle, Ziel, Zuordnungen, Test, Betrieb.
- Abgleich: Vor dem Scharfschalten zeigt ein Trockenlauf, was entstünde, und ein Schreibversuch prüft das Zurückschreiben und nimmt es wieder zurück; hat die Tabelle Auslöser, fragt das PDH vorher nach.
- Abgleich: Meldungen von früher werden still als Historie übernommen, abgeschlossene gleich archiviert; neue Meldungen benachrichtigen wie von Hand angelegte.
- Abgleich: An übernommenen Tickets und Störmeldungen steht die Herkunft mit der Nummer im Fremdsystem und dem Stand des Abgleichs.
- Abgleich: Bei hoher Serverlast wartet der Abgleich und holt danach auf – die Benutzer haben Vorrang. Der Takt ist von 5 bis 30 Minuten einstellbar.
- Verbindungen (MSSQL): Der Weg ist „Direkt“ oder ein VPN-Tunnel mit eigenem Abfragetakt und eigener Zeitgrenze; das Serverzertifikat wird über einen einmal bestätigten Fingerabdruck geprüft.

### Geändert

- Verbindungen: Beim Bearbeiten bleibt das gespeicherte Kennwort erhalten, wenn das Kennwortfeld leer bleibt.
- Verbindungen: Die Prüfung nennt die Absenderadresse des Servers und zeigt Tunnel, Adresse, Port, Anmeldung, Lese- und Schreibrecht einzeln.

### Sicherheit

- Kennwörter und Schlüssel von Verbindungen werden verschlüsselt gespeichert und nicht mehr an den Browser gegeben; vorhandene werden beim Start einmalig verschlüsselt.
- In eine fremde Datenbank schreibt das PDH nur, wenn an der Verbindung „Schreiben erlaubt“ eingeschaltet ist.
- Neue Rechte für den Abgleich (sehen, einrichten und testen, scharf schalten, Bereichsadministrator); sie gelten überall oder nur in einer Abteilung. Rollen, die Import bearbeiten dürfen, bekommen sie automatisch; Profile löscht nur der Bereichsadministrator.

## [0.80.1] – 2026-11-12

### Neu

- Ausfallschutz: Der aktive Server kann zusätzlich eine IPv6-Adresse tragen, die beim Rollentausch mitwandert – Feld „IPv6-Ende“ bei der mitwandernden Adresse, ein Zusatz, ohne den alles unverändert läuft.
- Namen im Haus: Mit einer UniFi UDM Pro trägt das PDH für jeden Namen, der dort auf die mitwandernde Adresse zeigt, auch den IPv6-Eintrag ein – auch für von Hand eingetragene Namen – und hält ihn aktuell, wenn der Anbieter das Präfix wechselt. Geräte mit IPv6 gehen damit im Haus direkt zum Server.
- Namen im Haus: Ein IPv6-Eintrag, der woandershin zeigt, wird nie von selbst geändert – dafür gibt es einen eigenen Knopf „Überschreiben“ mit Rückfrage, auch für von Hand eingetragene Namen.

### Geändert

- Die nginx-Seite des PDH hört auch auf IPv6; nimmt nginx die IPv6-Zeilen nicht an, bleibt sie bei IPv4 und die Zertifikate-Karte sagt es.

## [0.80.0] – 2026-11-12

### Neu

- Zertifikate von Let's Encrypt: Im Reiter Cloudflare-Tunnel („Zertifikate laden“) holt das PDH je Name ein Zertifikat, erneuert es 30 Tage vor Ablauf und warnt rechtzeitig – ein Zusatz, ohne den alles unverändert läuft.
- Namen im Haus: Mit einer UniFi UDM Pro trägt das PDH die Namen im Firmennetz selbst ein – Adresse und API-Schlüssel stehen in den Server-Einstellungen im eigenen Reiter „UniFi“; ohne UniFi bleibt der Eintrag Typ A am DNS-Server von Hand.
- Full (strict): Ein Knopf stellt Tunnel und Domain auf geprüfte Verschlüsselung um, „Zurückstellen“ nimmt es wieder zurück.
- Im Ausfallschutz-Verbund werden die Zertifikate auf den zweiten Server gespiegelt und in die Sicherung aufgenommen; sobald Zertifikate vorhanden sind, richtet das Update nginx auf beiden Servern ein.
- Das Handbuch erklärt Zertifikate, Namen im Haus, Full (strict) und die möglichen Fehlerbilder.

### Geändert

- Ausfallschutz: Der Hinweis „Das Zertifikat von Nextcloud enthält die mitwandernde Adresse nicht“ erscheint nicht mehr, wenn Nextcloud ein vom PDH geholtes Zertifikat nutzt – dort zählt der Name, im Haus führt er über „Namen im Haus“ zum Server.

### Sicherheit

- Neue Rechte „Zertifikate verwalten (Let's Encrypt)“ (`system.certs`), „Zertifikate: entfernen und widerrufen (Bereichsadministrator)“ (`system.certs_admin`) und „Namen im Haus eintragen (UniFi)“ (`system.unifi`); Rollen mit dem Cloudflare-Recht bekommen sie mit dem Update.
- Entfernen und Widerrufen eines Zertifikats darf nur, wer das Recht `system.certs_admin` hat.
- Die privaten Schlüssel der Zertifikate und der UniFi-API-Schlüssel liegen nur verschlüsselt in der Datenbank.
- Die UniFi UDM Pro wird nur mit bestätigtem Fingerabdruck und nur über Adressen im eigenen Netz angesprochen.

## [0.77.10] – 2026-11-12

### Geändert

- Cloudflare: Meldungen, die die Karte „DNS, Proxy und Tunnel-Ziele“ anzeigt, stehen jetzt auch im Protokoll (Bereich cloudflare) – so lässt sich später nachsehen, was Cloudflare abgelehnt hat.

## [0.77.9] – 2026-11-09

### Neu
- Ausfallschutz mit zwei Servern: Die neue Datei-Spiegelung überträgt Anhänge, Chat-Dateien und die Einstellungen in `/etc/pdh` fast in Echtzeit auf den passiven Server – nach einem Tausch fehlt keine Datei mehr; Standard ist aus.
- Nextcloud im Verbund: Mit „Nextcloud mitnehmen“ werden Datenordner, Programm, nginx-Einstellungen und Zertifikate mitgespiegelt, Nextcloud ist auf beiden Servern startbereit und arbeitet immer nur auf dem aktiven – für Clients bleibt es derselbe Server.
- Das Nextcloud-Installationsskript kennt `--verbund aktiv-neu`, `--verbund aktiv-vorhanden` und `--verbund passiv` und nennt am Ende den fertigen Befehl für den anderen Server.
- Neue Karte „Datei-Spiegelung“ im Reiter Ausfallschutz mit Zustand, letztem Abgleich je Quelle, Fortschritt des Erstabgleichs, Papierkorb, Warnungen und Einstellungen; `pdh-ha status` hat eine Zeile „Spiegelung“, dazu `pdh-ha mirror status`, `pdh-ha mirror run` und `pdh-ha mirror trash-empty`.
- Beim Rollentausch läuft in der kurzen Sperre ein letzter Abgleich der Dateien (höchstens 120 Sekunden); klappt er nicht, bricht der Tausch ohne Änderung ab.
- Gelöschte und überschriebene Dateien landen am passiven Server 14 Tage lang in einem Papierkorb; „Papierkorb leeren“ leert ihn vorher.
- Am Partner wird erst gelöscht, wenn sein Stand belegt ist: Ein gefüllter Ordner wartet auf „Dieser Server ist vollständig“ (Knopf oder `pdh-ha mirror confirm`).
- Nach einem harten Ausfall nennt der neue aktive Server die Nextcloud-Dateien, die noch nicht übertragen waren, in der Karte und im Alarm.
- Jeder gespiegelte Ordner trägt eine Kennungsdatei `.pdh-mirror-id`; nach einem Plattentausch oder bei nicht eingehängtem Laufwerk löscht die Spiegelung nichts und meldet sich.
- Handbuch: neuer Abschnitt „Datei-Spiegelung und Nextcloud im Verbund“ mit Einschalten, Bestätigen, Nextcloud, Papierkorb und Fehlerbildern.
- Nextcloud verbindet sich von selbst: Liegt Nextcloud auf demselben Server, legt das PDH sein Konto „pdhNCadmin“ ohne Zutun an und trägt Adresse, Benutzer und Passwort in den Server-Einstellungen ein; alle Administratoren bekommen eine Nachricht.
- Das Nextcloud-Installationsskript richtet bei einer neuen Nextcloud gleich Kalender, Kontakte und Deck ein (`--apps` wählt andere oder keine).
- Abgleich mit Nextcloud, das PDH hat Vorrang: Jeder aktive Benutzer bekommt ein Nextcloud-Konto mit Namen, E-Mail und Sprache aus dem PDH; Rollen, Abteilungen und Gruppen werden zu Nextcloud-Gruppen, deaktivierte Personen dort gesperrt. Einschalten unter Server-Einstellungen → Nextcloud.
- Ist eine Person einem Microsoft-Konto zugeordnet und die Microsoft-Anmeldung für Nextcloud eingerichtet, bekommt ihr Nextcloud-Konto die Microsoft-E-Mail als Benutzer-ID – die Anmeldung klappt dann ohne eigenes Passwort.
- Der Abgleich richtet in Nextcloud die Apps ein, die das PDH braucht (Kalender, Kontakte, je nach Einstellung Deck, externer Speicher, Microsoft-Anmeldung); weitere Apps installieren Administratoren in Nextcloud wie gewohnt.
- Cloudflare im PDH: Mit einem API-Token lassen sich unter Server-Einstellungen → Cloudflare-Tunnel DNS-Einträge, der Proxy je Eintrag, die Verschlüsselung der Domain und die Ziele im Tunnel pflegen; für PDH und Nextcloud zeigt eine Tabelle, was fehlt, und richtet es auf Knopfdruck ein.
- Benutzerkarte: Haken „Administrator in Nextcloud“ und Knopf „Neues Startpasswort“ für das Nextcloud-Konto.
- Netzlaufwerke in Nextcloud: Mit dem Haken „in Nextcloud zeigen“ erscheint ein Laufwerk dort im Ordner „PDH-Laufwerke“; Laufwerke, die das PDH selbst benutzt, sind nur lesbar.
- Haben `pdh` (und mit „Nextcloud mitnehmen“ `www-data`) auf den beiden Servern verschiedene Benutzer- oder Gruppennummern, hält die Spiegelung die betroffenen Ordner mit einem Alarm an – auch schon beim ersten Abgleich nach dem Einschalten; Karte und `pdh-ha mirror status` nennen beide Nummern.

### Geändert
- Die Navigation zeigt Tickets, Störungen, Wartung, Aufgaben, Kalender, Ersatzteile, Lager, IT-Assets und Hersteller & Lieferanten nur noch, wenn die Person in dem Bereich wenigstens ein Recht hat.
- „Rollen tauschen“ und die Prüfung „alles grün“ vor einem Update warten, bis der Erstabgleich der Dateien fertig ist.
- Ein gescheiterter Tausch wird in zwei Schritten zurückgenommen: erst die Rolle, eine Sekunde später Datenbank, Dienste und mitwandernde Adresse.
- Scheitert die Rücknahme, bleibt die Automatik an; der Server versucht es jede Sekunde neu, bleibt solange nur lesend ohne Dienste und zeigt solange die Warnung „Rücknahme hängt“.
- Ohne Sicht auf den Partner (und im Trio auf den Zeugen) nimmt ein Server einen gescheiterten Tausch nicht zurück, sondern bleibt abgeschottet.
- Rollenskripte laufen nur noch bei einem echten Rollenwechsel, nicht beim Neustart von `pdh-ha`.
- Sicherung, Wiederaufbau und Rückspielen nehmen die Kennungsdatei `.pdh-mirror-id` nicht mit.
- Die Karte vergleicht neben der `.env` auch `/etc/pdh/pdh.env`; das Token des Update-Agenten gehört nur in die `.env`, `scripts/repair-update-agent-token.sh` nimmt es aus `pdh.env` heraus.
- Nextcloud-Daten- und Programmordner dürfen nicht unter `/etc/pdh/ha` liegen und müssen verschieden sein.

### Behoben
- Übernimmt der Partner mitten in einem Tausch, wird der alte Server automatisch wieder als passiver Server angebunden, statt ohne Datenbank stehen zu bleiben.
- Bricht das Zurückspulen der Datenbank beim Wiederanbinden ab, startet der halb zurückgespulte Stand nicht mehr unbemerkt; `pdh-ha rejoin` kopiert die Datenbank dann neu, `pdh-restore.sh` räumt die Markierung auf.
- Ein offener Update-Auftrag, den der aktive Partner nicht führt, meldet sich mit Alarm und lässt sich am passiven Server mit `pdh-ha update abort` beenden.
- „Papierkorb leeren“ meldet die Rückkehrer-Dateien nur noch als erledigt, wenn wirklich alles geleert ist, und hört nach einem Rollenwechsel auf.
- War der passive Server so lange weg, dass seine Datenbank neu kopiert werden muss, beginnt die Neukopie erst, wenn der aktive Server dafür bereit ist; sie scheitert nicht mehr gleich und wartet dann zehn Minuten.
- Der Eintrag „Nextcloud“ in der Navigation öffnet jetzt die Nextcloud-Adresse aus den Server-Einstellungen statt einer fest eingebauten Adresse; ohne eingetragene Adresse erscheint er nicht.
- Das Nextcloud-Installationsskript bricht nach der Installation nicht mehr mit „Memcache … not available“ ab; der Zwischenspeicher wird richtig eingetragen.
- Die Datei-Spiegelung erkennt den Datenordner neuerer Nextcloud-Fassungen (ab 30, Kennungsdatei `.ncdata`) und meldet ihn nicht mehr als leer.
- Die Karte „Datei-Spiegelung“ frischt sich während Erstabgleich und Abgleich selbst auf; neu laden ist nicht mehr nötig.
- Ist der zweite Server nicht erreichbar, zeigen Karte und `pdh-ha status` „wartet auf den zweiten Server“ statt „läuft“ mit einer rohen Fehlermeldung.
- Bei einem Rollentausch erscheint nicht mehr jedes Mal die Warnung „Dateien … abgelehnt: Dieser Server ist nicht passiv“; der kurze Moment der Übergabe ist nur noch ein Hinweis.
- Das Ereignisprotokoll des Verbunds verliert bei einem Stromausfall die letzten Zeilen nicht mehr, und Zeilen nach einem früheren Ausfall werden wieder gelesen.
- Kommt ein Ordner erst nach einer Übernahme neu dazu, nennt der Alarm das jetzt so („Der Ordner ist neu dazugekommen …“) statt „bevor der Erstabgleich fertig war“.
- Cloudflare: Ein API-Token, der in Cloudflare unter dem Konto angelegt ist, wird nicht mehr als „Invalid API Token (1000)“ abgelehnt.

### Sicherheit
- Vier neue Rechte (Kategorie „System & Sicherheit“): „Nextcloud-Abgleich einstellen und starten“, „Netzlaufwerke in Nextcloud nutzen“, „Netzlaufwerke in Nextcloud: auch PDH-Daten bearbeiten“ und „Cloudflare verwalten (DNS, Proxy, Tunnel)“. Mit dem Update bekommen sie die Rollen, die überall die Server-Einstellungen pflegen dürfen.
- Administrator in Nextcloud ist nur noch, wer im PDH Administrator ist und das Kennzeichen „Administrator in Nextcloud“ trägt; das Kennzeichen setzen nur Administratoren. Ohne eingeschalteten Abgleich ändert sich nichts.
- Beim Einschalten des Nextcloud-Abgleichs bekommen PDH-Administratoren, die in Nextcloud schon Administrator sind, das Kennzeichen von selbst – niemand sperrt sich aus; die Meldung nennt die Namen, die Historie der Person hält es fest.
- Neue Rechte „Datei-Spiegelung einstellen“ und „Datei-Spiegelung: Löschen am Partner freigeben und Papierkorb leeren“; Rollen, die „Server-Einstellungen (.env) bearbeiten & Server neu starten“ überall hatten, bekommen beide automatisch.
- Die Dateien laufen durch den verschlüsselten Kanal des Verbunds (Port 7480) mit den Zertifikaten der Server; der Zeuge bekommt keine Dateien.
- Der Empfänger nimmt nur Dateien an, wenn er passiv ist und sie vom aktuell aktiven Server kommen, setzt Zielpfad und Papierkorb selbst und lässt nur eine feste Liste von rsync-Optionen zu.
- `/etc/pdh/ha/`, die `.env` und `cloudflared` werden nie gespiegelt.
- „Dieser Server ist vollständig“ und „Papierkorb leeren“ lehnen Anfragen ab, die von einer fremden Seite kommen (auch von einer Nachbarseite wie Nextcloud unter derselben Domain).
- Texte vom Partner und Dateinamen erscheinen in Protokoll, Alarm, Chat und Mail ohne Steuerzeichen, Zeilentrenner und Schreibrichtungs-Zeichen.

## [0.77.8] – 2026-10-30

### Neu
- Update im Verbund: „Update installieren“ bringt beide Server und den Zeugen auf denselben Stand – wahlweise ohne Unterbrechung (mit Rollentausch) oder alle nacheinander; bei jedem Fehler setzt das System auf den bisherigen Stand zurück, auch nach Datenbank-Änderungen. Bei „alle nacheinander“ wird der Spiegel nur mit bestätigtem Gleichstand eingefroren, sonst bricht das Update ohne Änderung ab („Spiegel nicht auf Gleichstand“).
- Während eines Updates lehnt `pdh-ha` Rollentausch und Wartung von Hand ab („zuerst `pdh-ha update abort`“); nach einem Zurücksetzen macht die Ausfallschutz-Sicherung sofort eine neue Grundsicherung und legt den verworfenen Stand auf dem Laufwerk beiseite.
- Wartungsfenster im Reiter Ausfallschutz: täglich oder wöchentlich nach der Grundsicherung spielt das System automatisch die neue Version ein; fehlerhafte Versionen werden gemerkt und übersprungen, bis eine neuere kommt oder ein Administrator sie wieder zulässt.
- Wartungsbildschirm mit Fortschrittsbalken und Restzeit während der Sperre (hell oder dunkel wie das Gerät), vorher ein Band mit Countdown; Administratoren dürfen dort abbrechen und zurücksetzen, solange das Update weder zurückgesetzt wird noch schon freigegeben ist (Notbremse auf der Konsole: `pdh-ha update abort`).
- Der Zeuge zieht selbst nach, wenn beide Server auf demselben Stand sind (Container-Helfer `updater`, abschaltbar mit `PDH_HA_AUTOUPDATE=0`); der Reiter warnt „Zeuge veraltet“, falls er es nicht schafft.
- Geplanter Rollentausch im Wartungsfenster (Einstellung „Rollen im Fenster tauschen“).
- Bei „Automatik aus (Wartung)“ fragt das Wartungsfenster vor dem Update nach; ohne Bestätigung innerhalb von 3 Minuten entfällt das Update.
- Ein laufendes Update lässt sich vor der Sperre im Wartungs-Band und unter Ausfallschutz abbrechen.
- `pdh-ha update confirm` bestätigt die Nachfrage auf der Befehlszeile.

### Geändert
- Update auf dem Einzelserver läuft mit Countdown, Sperre und automatischem Rückweg auf den alten Stand, wenn die Prüfung scheitert; die Sicherung vor dem Update entsteht bei angehaltenem PDH.
- Ein Spiegel, dessen Datenbank neuer ist als sein Programm, meldet „Programm zu alt für diese Datenbank“ und sperrt sich.
- Der Befehl zum Nachziehen von Hand (`pdh-ha-join.sh --update`) ist jetzt nur noch der Notweg.
- „Update installieren“ funktioniert im Verbund auch bei „Automatik aus (Wartung)“.

### Behoben
- `pdh-ha update status` zeigt ein entfallenes oder abgesagtes Update als „nicht durchgeführt“ und nicht mehr als „abgebrochen (100 %)“, denn dabei wurde nichts geändert.
- Ein Server verliert den Kontakt zum Verbund nicht mehr, wenn das Netzwerk seine feste Adresse neu setzt: Die mitwandernde Adresse liegt jetzt als `/32` auf der Karte und wird nie Absender. Bestehende Server stellen sich im laufenden Betrieb um.
- `pdh-ha status` zeigt am Zeugen keine irreführende Zeile „Skripte: 0, anders als beim Partner“ mehr, denn der Zeuge führt keine Skripte aus.
- Das Band am Spiegel verweist auf den Reiter Ausfallschutz.
- Der Update-Zweig (`PDH_UPDATE_BRANCH`) gilt nur noch aus der `.env`: Ein in die Datenbank übernommener Wert wird nicht mehr beachtet, sonst prüfte das PDH einen anderen Zweig, als der Update-Agent einspielt.
- Core-Einstellungen zeigen bei „Version auf GitHub“ und „Branch“ den eingestellten Update-Zweig statt immer `main`.

### Sicherheit
- Neue Rechte „Wartungsfenster einstellen“ und „Automatische Wartung abbrechen“; Rollen mit den bisher zuständigen Rechten bekommen sie automatisch.
- Während der Wartung werden alle Benutzer abgemeldet, auch Systembenutzer (Terminals, Leitstand-Anzeigen); nur Inhaber des Abbruch-Rechts bleiben angemeldet.
- „Automatische Wartung abbrechen“ erlaubt jetzt auch Absagen und Abbrechen vor der Sperre; das Durchführen der Nachfrage braucht das Recht „Rollen & Berechtigungen verwalten“.

## [0.77.7] – 2026-10-29

### Behoben
- Ausfallschutz: Schaltet das Tunnel-Skript aus den Server-Einstellungen den Autostart von `cloudflared` wieder ein, schaltet `pdh-ha` ihn innerhalb von 30 Sekunden ab – sonst startete der Tunnel nach einem Neustart auch am passiven Server, und Cloudflare schickte Anfragen auch dorthin.

## [0.77.6] – 2026-10-29

### Neu
- Ausfallschutz mit zwei Servern: eine mitwandernde Adresse im LAN liegt immer auf dem aktiven Server und wechselt bei einer Umschaltung in wenigen Sekunden mit – Geräte und Lesezeichen müssen nicht mehr umgestellt werden.
- Der Cloudflare-Tunnel wird auf beiden Servern automatisch mit demselben Token eingerichtet und läuft immer nur auf dem aktiven Server.
- Eigene Skripte in `/etc/pdh/ha-hooks/` laufen bei jedem Rollenwechsel, z. B. um einen DNS-Eintrag umzustellen; testen mit `sudo pdh-ha hook run`.
- Das Skript `pdh-ha-adresse.sh` führt Schritt für Schritt durch die Umstellung einer bisherigen Server-Adresse zur mitwandernden Adresse, jeder Schritt zurücknehmbar.
- Neue Karte „Zugangsweg“ im Reiter Ausfallschutz: Zustand von Tunnel, mitwandernder Adresse und Skripten, Adresse testen und einschalten, Skripte ein- und ausschalten oder sofort ausführen.

### Geändert
- Das Update von `pdh-ha` installiert auf jedem Server – auch am ersten – die Pakete `iproute2` und `iputils-arping`; `pdh-ha-join.sh` legt zusätzlich den Ordner für die Skripte an und richtet mit `--voll` auch `cloudflared` ein.
- Am Spiegel führt der Link „Bitte den aktiven Server verwenden“ auf die mitwandernde Adresse, sobald sie eingeschaltet ist.
- Wird `pdh-ha` beendet, gibt der Server die mitwandernde Adresse bei automatischer Umschaltung „echt“ ab, damit der Partner sie bei einem Ausfall bekommt; im Beobachtungsmodus bleibt sie liegen.
- Auf einem Server ohne Datenbank-Spiegel bleibt der Autostart des Cloudflare-Tunnels, wie er ist – der Tunnel kommt nach einem Neustart weiter von selbst hoch.
- Die Karte „Zugangsweg“ meldet „Token fehlt“, wenn auf diesem oder dem anderen Server kein Tunnel-Token liegt, statt den Tunnel als bereit zu zeigen; ein Verbund ganz ohne Tunnel-Token gilt als „nicht eingerichtet“, nicht als Fehler.
- `pdh-ha-adresse.sh uebergabe` schaltet die Adresse zuerst mitwandernd ein und nimmt sie erst dann aus der festen Netzwerkkonfiguration – die Lücke dauert nur wenige Sekunden, egal wie lange die Bestätigung dauert.
- Ein Adresstest mit der eingeschalteten mitwandernden Adresse wird abgelehnt; dafür eine freie Testadresse nehmen.
- Meldungen zur mitwandernden Adresse kommen höchstens einmal je Stunde, auch wenn ein Netzwerkdienst die Adresse laufend entfernt.
- Die mitwandernde Adresse wird nach einem Wechsel auch als ARP-Antwort angekündigt: Windows-Rechner (z. B. im WLAN) erreichen den neuen Server nach etwa 10 Sekunden statt erst nach bis zu 30.
- Der Adresstest gibt jedem Teilnehmer bis zu 15 Sekunden, die Prüfadresse zu erreichen – so besteht er auch mit einem Zeugen auf einem Windows-PC, der den neuen Halter erst nach kurzer Rückfrage annimmt.

### Behoben
- Rollentausch, Update und Neustart: Das PDH beendet sich sofort, statt bis zu 30 Sekunden auf offene Browser-Seiten (Chat-Verbindung) zu warten – ein Rollentausch im Ausfallschutz dauert dadurch nur noch wenige Sekunden statt über eine halbe Minute.
- `pdh-ha-adresse.sh uebergabe`: Wird der Testlauf nicht bestätigt, wartet das Skript, bis die mitwandernde Adresse wirklich abgegeben ist, und prüft danach, dass die feste Adresse wieder anliegt; scheitert das Einschalten, bleibt auch die erzeugte Netzwerkeinstellung unverändert.

### Sicherheit
- Skripte beim Rollenwechsel laufen nur, wenn der Ordner `/etc/pdh/ha-hooks` root gehört und nicht für Gruppe oder andere schreibbar ist; Verknüpfungen im Ordner werden einmal gemeldet und nie ausgeführt.

## [0.77.5] – 2026-10-29

### Behoben
- Leitstand: eingeschaltetes Vollbild bleibt beim Weiterblättern und beim Wechsel zu einem anderen Leitstand an, bis es bewusst ausgeschaltet wird; nach einem Neustart bietet der Bildschirm „Tippen für Vollbild“ an.

## [0.77.4] – 2026-10-29

### Geändert
- Schichtplan-Widget und Leitstand-Baustein „Schichtplan“: die Namensfelder werden so breit, dass Name und Telefonnummer immer ganz zu sehen sind; reicht der Platz nicht, lässt sich der Plan seitlich schieben.

## [0.77.3] – 2026-10-29

### Neu
- Leitstand: beim Weiterblättern können Grafana-Dashboards aus der Statistik als zusätzliche Stationen gezeigt werden (Leitstand → Dashboards → nächster Leitstand), bildschirmfüllend und auch im Kioskmodus.
- In Grafana neu angelegte Dashboards stehen automatisch zur Wahl – im Leitstand-Editor und unter Core → Grafana & Statistik („Neu in Grafana“, mit einem Klick übernehmen).
- Widget und Leitstand-Baustein „Dokumente“: Bilder, PDF, Word- und Excel-Dateien direkt hochladen und anzeigen; mehrere wechseln sich ab.

### Sicherheit
- Neues Recht „Dokumente für Dashboard und Leitstand hochladen“ (für Administratoren, Manager und wer Leitstände verwaltet) und neuer Bereichsadministrator „Leitstand & Dashboards“.

## [0.77.2] – 2026-10-29

### Neu
- Leitstand-Baustein „Webseite“: eine externe Seite (oder eine PDH-Seite) direkt im Leitstand einbetten, mit einstellbarer Höhe und automatischem Neuladen.
- Direktlink zum Leitstand mit Vollbild und Kioskmodus: unter Leitstände → Bearbeiten → Direktlink den Link zusammenstellen und kopieren; der Kioskmodus zeigt nur den Inhalt ohne Kopfzeile und Knöpfe.

### Geändert
- Schichtplan-Widget und Leitstand-Baustein „Schichtplan“: die Namensfelder sind doppelt so groß, die Feldhöhen ebenfalls.

## [0.77.1] – 2026-10-29

### Neu
- Widget und Leitstand-Baustein „Schichtplan“: der Schichtplan so, wie er im Planer aussieht – Schichten × Tage mit Namen, darunter Sonderdienste und Bereitschaft; Woche, Schichtmodell und Feldhöhe oben wählen.
- Sonderdienste können die Telefonnummer der eingeteilten Person mit anzeigen (Haken „Telefon“ bei der Dienstart; Rufbereitschaft ist voreingestellt) – im Schichtplan, Kalender, Widget und Leitstand.
- Schichtplan: die Höhe der Namensfelder ist einstellbar (Klein, Normal, Groß, Sehr groß, Automatisch).
- Kalender: Kalenderwochen stehen oben, angezeigt werden immer ganze Wochen ab Montag (1 bis 6 Wochen).

### Geändert
- Kalender: Projekte stehen ganz oben – je Projekt eine Zeile mit durchgehendem Balken, ohne Zuordnung zu Personen.

## [0.77.0] – 2026-10-28

### Neu
- Das PDH läuft jetzt auch auf dem passiven Server („Spiegel“) im Lesemodus: anmelden und ansehen geht, jede Änderung wird mit einem Hinweis abgelehnt.
- Am Spiegel melden sich Administratoren an; fällt der aktive Server aus, dürfen sich alle anmelden (nur lesen), andere sehen „Bitte den aktiven Server verwenden“.
- Ein Band oben auf jeder Seite zeigt am Spiegel den Datenstand („aktuell“ oder „vor …“), den aktiven Server und – bei Ausfall – den Stand der letzten Daten.
- Übernimmt der Spiegel die Rolle, startet das PDH dort nach etwa 10 Sekunden von selbst neu und ist schreibbar; Anmeldungen bleiben gültig.
- `/health` zeigt die Betriebsart (`spiegel` oder `normal`).
- Wartet der Spiegel auf das Update des aktiven Servers, startet das PDH dort kurz nach diesem Update von selbst neu und zeigt wieder alle Seiten.

### Geändert
- `pdh-ha` startet das PDH jetzt auch auf dem passiven Server (als Spiegel), der Cloudflare-Tunnel läuft nur noch auf dem aktiven.
- Am Spiegel entfallen VPN-Schlüssel und Zertifizierungsstelle neu anlegen, Passwort vergessen oder ändern, Hintergrundaufgaben und Benachrichtigungen; reines Ansehen von Seiten schreibt dort nichts mehr.

### Behoben
- Docker-Testsystem: Der Build bricht nicht mehr wegen der eingebetteten Skripte ab.
- Der Reiter VPN zeigt Fehlermeldungen, statt einen leeren Schlüssel anzuzeigen.

## [0.76.6] – 2026-10-28

### Neu
- Schichtplan: Namen lassen sich auf einen anderen Tag oder in eine andere Schicht ziehen (Strg oder „Kopieren“ = kopieren); am rechten Rand gezogen trägt PDH die Person an jedem Tag ein – z. B. Montag bis Freitag. Urlaub und schon vergebene Schichten werden übersprungen und gemeldet.
- Sonderdienste: Bereitschaft, besondere Tätigkeiten und Zusatzaufgaben werden im Schichtplan unter den Schichten eingeteilt. Eine Dienstart kann eine Qualifikation aus dem Personalstamm verlangen – dann stehen nur Personen mit gültigem Nachweis zur Auswahl (Planer → Einstellungen → Sonderdienste, neues Recht „Sonderdienste einteilen“).
- Kalender: Schichten und Sonderdienste ziehen (auch auf eine andere Person), am Rand über weitere Tage verlängern, Urlaub und Abwesenheit am Rand verlängern oder verkürzen und die Fälligkeit von Störungen, Tickets, Aufgaben und Wartungen per Ziehen verschieben.
- Kalender zeigt die Sonderdienste als eigene Art.
- Navigation anpassen: ganze Gruppen lassen sich mit Pfeilen nach oben oder unten verschieben.
- Leitstand-Baustein „Kalender“: derselbe Kalender mit Schichten, Sonderdiensten, Abwesenheit und fälligen Vorgängen, Auswahl (Zeitraum, Abteilung, Gruppe, Person, Arten) oben im Baustein; voreingestellt auf die Abteilung bzw. Gruppe des Leitstands. Ohne Anmeldung nur lesbar, Abwesenheiten ohne Grund.

## [0.76.5] – 2026-10-28

### Neu
- Bestellvorgänge (Navigation → Bestellvorgänge): ein Vorgang je Lieferant mit mehreren Positionen verfolgt Angebot, Bestellung, Auftragsbestätigung, Lieferung und Rechnung.
- Die Auftragsbestätigung wird je Position mit der Bestellung verglichen (Menge, Preis) und ihr Liefertermin mit dem Wunschtermin; Abweichungen sind gelb markiert und stehen in der Historie.
- Lieferungen, auch Teillieferungen, werden mit der AB verglichen (Überlieferung, Rest offen, überfällig) und buchen beim „Wareneingang buchen“ direkt ins Lager; volle Kanban-Karten werden dabei zurückgesetzt.
- „Rechnung OK“ schließt den Vorgang – auch ohne hinterlegte Rechnung, weil die Rechnung in ELO bearbeitet wird; eine Rechnungs- oder ELO-Nummer kann optional eingetragen werden.
- Bestellvorgänge stehen beim Ersatzteil (Reiter Lieferanten & Einkauf, dort auch „+ Bestellvorgang“) und beim Lieferanten (Reiter Bestellungen); Angebot, AB und Lieferschein lassen sich als Dokument anhängen.
- Neue Rechte „Bestellvorgänge anlegen und bearbeiten“, „Wareneingang buchen“ und „Rechnung OK setzen“ (auch je Abteilung); wer bisher bestellen bzw. ins Lager buchen durfte, bekommt sie. Löschen darf nur der Bereichsadministrator Beschaffung.

## [0.76.4] – 2026-10-28

### Neu
- Standards für alle: Unter Core-Einstellungen übernimmt ein Administrator seine eigene Darstellung, sein Menü und sein Dashboard mit einem Klick als Standard – wer nichts Eigenes gespeichert hat, sieht diesen Stand; auf Wunsch werden auch die eigenen Einstellungen aller ersetzt, „Werksvorgabe“ stellt die Auslieferung wieder her.
- Neues Recht „Standards für alle festlegen“ (anfangs nur Administratoren).
- Neues Recht „Leitstand verwalten“ (Verwerfen, Aufgaben und Wartung im Leitstand anlegen) – bisher fest an Administrator und Manager gebunden, beide haben es weiterhin.
- Alles auf dem Dashboard ist jetzt ein Widget: „Tabelle offener Vorgänge“ und „Zeitstrahl“ sind neu im Katalog, Aktive Störungen, Schichten und fällige Wartung kommen aus den passenden Widgets – alles lässt sich verschieben, verbreitern oder herausnehmen. Wer schon ein eigenes Dashboard hatte, findet die bisher festen Teile unten angehängt.
- Neues Widget „Mein Kalender“: die eigenen nächsten 7 Tage mit Schicht, Urlaub, fälligen Vorgängen und Prüfpflichten (neues Recht „Widget Mein Kalender“, anfangs für alle).
- Neues Widget „Schichtplan Team“: wer aus der eigenen Abteilung in den nächsten 7 Tagen welche Schicht hat, mit Urlaub und Abwesenheit (Recht „Schichtplan sehen“).
- Rechte auf Abteilungsebene: In der Rollen-Matrix und bei den Einzelrechten lässt sich jedes Recht auf eine Abteilung samt Unterabteilungen begrenzen – z. B. Störungen bearbeiten nur in Halle 2.
- Bereichsadministrator: Für jeden Bereich (Störungen, Tickets, Wartung, Aufgaben, Projekte, KVP, Infrastruktur, IT, Lager, Beschaffung, Hersteller & Lieferanten, Schichten, Abwesenheit, Managementsysteme) gibt es ein Recht, das alle Rechte des Bereichs umfasst und endgültiges Löschen erlaubt.
- Stammdaten können vom Bereichsadministrator sofort „endgültig gelöscht“ werden; noch verwendete werden stattdessen ausgeblendet.
- Mehrere Leitstände: unter Navigation → Leitstände bekommt jede Abteilung, Gruppe oder jedes Team einen eigenen Leitstand aus Bausteinen (Neu anlegen, Vorgänge, Zeitstrahl, Kennzahlen, aktuelle Störungen, fällige Wartung, Hinweistext, Knöpfe zu anderen Leitständen), der nur ihre Vorgänge zeigt.
- Leitstände blättern auf Wunsch nach einer einstellbaren Zeit zum nächsten weiter; Bedienung am Bildschirm hält das Weiterblättern an.
- Terminals bekommen im Benutzerstamm einen festen Leitstand; sonst gilt der ihrer Gruppe, dann der ihrer Abteilung, dann der Standard-Leitstand.

- Das Logo dreht sich beim Laden einer Seite und solange gearbeitet wird – eine kleine Spielerei (aus bei „Bewegung reduzieren“).

### Geändert
- Der bisherige Leitstand ist jetzt der Standard-Leitstand und lässt sich wie jeder andere bearbeiten; Überschrift und Untertitel ändert, wer das Recht „Leitstand verwalten“ hat.
- Der Leitstand zeigt immer die Standard-Darstellung (Farbschema und Design-Stil) – unabhängig davon, wer gerade angemeldet ist.
- „Standard“ in Navigation anpassen und Dashboard anpassen holt jetzt den Firmenstandard zurück.
- Rollen & Rechte übersichtlicher: Rollen mit Rang, Abteilung, Pflichtschulungen und Benutzerzahl in eigener Tabelle; die Matrix hat ein Suchfeld, Gruppen zum Auf- und Zuklappen, eine feste Kopfzeile und Häkchen für ganze Gruppen; die Rechte sind neu gegliedert (z. B. „System & Sicherheit“, „Stammdaten“, „Daten & Schnittstellen“).
- „Zeiterfassung: Zeiten aller sehen, bearbeiten und löschen“ wird jetzt wirklich geprüft (bisher fest Administrator und Manager; Manager haben es weiterhin).
- Auto-Logout steht jetzt unter Core-Einstellungen statt unter Rollen & Rechte.
- Benutzerverwaltung: die Rollen-Knöpfe ergeben sich aus allen vorhandenen Rollen (auch eigenen), „Inaktive anzeigen“ blendet deaktivierte Benutzer ein, Gruppen stehen unter der Abteilung.
- Der Knopf „Zeitstrahl“ oben auf dem Dashboard entfällt – den Zeitstrahl nimmst du unter „Dashboard anpassen“ heraus oder fügst ihn hinzu.

### Behoben
- Inaktive Benutzer erschienen nie in der Benutzerverwaltung.
- Knöpfe mit Symbol und Text (z. B. „+ Neuer Benutzer“) waren im hellen Modus weiß auf weiß und abgeschnitten.
- Farbige Abzeichen (Rolle, Priorität, Status) sind im hellen Modus jetzt gut lesbar.

### Sicherheit
- Viele Aktionen prüften bisher nur die Anmeldung, nicht das Recht – z. B. Störungen und Tickets abschließen, Status ändern, Aufgaben, Projekte, Wartungen und IT-Geräte anlegen und bearbeiten, Ersatzteile und Lagerorte anlegen, Buchungen und Inventur über die Schnittstelle. Jetzt brauchen sie das passende Recht (in der Abteilung des Vorgangs); wer an einem Vorgang beteiligt ist, darf ihn weiter bearbeiten. Störungen und Tickets melden, kommentieren und Zeiten erfassen bleibt für alle offen.
- Damit niemand ausgesperrt wird, bekommen beim Update alle Rollen außer „Betrachter“ die Rechte zum Bearbeiten und Abschließen von Störungen, Tickets, Wartungen, Aufgaben, Projekten und IT; wer das Lager sieht, bekommt „Ersatzteile und Lagerorte anlegen“ (neu) und „Buchen“. Unter Rollen & Rechte lassen sie sich danach wegnehmen oder auf Abteilungen begrenzen.
- Wartungsaufträge, Aufgaben, Projekte und KVP-Vorschläge kann nur noch der jeweilige Bereichsadministrator endgültig löschen – bisher ging das bei Aufgaben, Projekten und Wartungsaufträgen für jeden.
- Stammdaten über die Schnittstelle zum Löschen vormerken braucht jetzt das Bearbeiten-Recht des Bereichs; Sperren, Deaktivieren und Feldsätze von Anlagen brauchen „Infrastruktur bearbeiten“.
- Rechte zum Bearbeiten und Abschließen von Vorgängen beachten jetzt die Abteilung des Vorgangs.
- Wer Rollen verwalten darf, aber kein Administrator ist, konnte anderen Rollen und Personen Rechte geben, die er selbst nicht hat – das geht jetzt nicht mehr.

## [0.76.3] – 2026-10-28

### Behoben
- Auf Smartphone und Tablet war der Knopf für das Benutzermenü rechts aus dem Bild gerutscht – Uhr und Benutzermenü bleiben jetzt immer ganz sichtbar.
- Mit vergrößerter Schrift war das geöffnete Benutzermenü auf dem Smartphone links abgeschnitten – es passt jetzt immer ins Bild.

### Geändert
- Ist die Kopfleiste zu schmal, kürzt sich zuerst der Seitentitel; danach werden Knöpfe ausgeblendet: Im Chat teilen, Copilot, Hell/Dunkel, Chat, rechte Seitenleiste, zuletzt die Sprache. „Im Chat teilen“, „Hell/Dunkel“ und „Suche, Hilfe & mehr“ stehen dann im Benutzermenü, Chat und Copilot als Reiter in der rechten Seitenleiste.
- Anmeldeseite, Easy-Mode und Leitstand folgen jetzt ebenfalls dem Design-Stil (Fiori oder Fluent).

## [0.76.2] – 2026-10-28

### Neu
- Design-Stil zum Umschalten: „Fiori“ (wie SAP, jetzt Standard) mit weißer Kopfleiste, Karten mit Schatten, Knöpfen mit blauer Schrift und durchgehend unterstrichenen Reitern, oder wie bisher „Fluent“ (wie Windows 11) – jeder wählt ihn im Benutzermenü unter „Darstellung“, der Firmenstandard steht unter Server-Einstellungen → Erscheinungsbild.

### Geändert
- Kopfleiste aufgeräumt: Chat teilen, Chat, Copilot, Hell/Dunkel und Sprache sind kleine Symbolknöpfe in Gruppen; was ein Knopf tut, zeigt der Hinweis beim Darüberfahren mit der Maus.

## [0.76.1] – 2026-10-28

### Behoben
- Die Netzlaufwerk-Sicherung verweigert einen Sicherungsordner, der schon einem anderen Server gehört (zwei Server mit gleichem Namen), statt die Sicherungen beider zu vermischen.
- Eine Änderungsdatei (WAL) mit gleichem Namen, aber fremdem Inhalt wird jetzt erkannt und gemeldet, statt verworfen.
- Verweise, die auf ihren eigenen Ordner zeigen (z. B. `uploads/uploads`), führen beim Dateiabgleich nicht mehr zu „rsync endete mit Fehler 23“ und endlosen Kopien.
- Bei Fehlern im Dateiabgleich zeigt der Reiter Ausfallschutz jetzt die betroffene Datei und den Grund.
- Nach einem Wechsel des Sicherungsordners (z. B. Server umbenannt) starten Grundsicherung und Dateiabgleich sofort statt erst in der Nacht.

## [0.76.0] – 2026-10-27

### Neu
- Datenbank-Spiegel im Ausfallschutz: Der aktive Server schreibt jede Speicherung synchron auch auf den zweiten Server (`pdh-ha-join.sh --voll`).
- „Rollen tauschen“ und „Übernahme erzwingen“ schalten jetzt wirklich um – Datenbank und PDH wechseln auf den anderen Server.
- Ein zurückkehrender Server gliedert sich selbst als Spiegel wieder ein; Daten, die nur auf ihm lagen, werden vorher gesichert und als „Abgezweigte Daten“ zur Prüfung angezeigt.
- Fällt der zweite Server aus, arbeitet der aktive nach kurzer Zeit asynchron weiter – im Trio erst nach Bestätigung des Zeugen.
- Einstellung „Automatische Umschaltung: Beobachtung oder echt“; „echt“ erst nach der Pflicht-Testumschaltung (hin und zurück).
- Neue Einstellungen „Asynchron nach“, „Verzögerungsgrenze“ und „Höchstmenge zurückgehaltener Änderungen“.
- Der Cloudflare-Tunnel läuft im Verbund nur auf dem aktiven Server und wechselt mit der Rolle – Anwender erreichen so immer den aktiven Server.
- Hat der aktive Server zu viele Änderungen für den ausgefallenen zweiten zurückgehalten, wird dieser bei seiner Rückkehr automatisch neu kopiert (mit Alarm).
- Neues Skript `scripts/pdh-static-ip.sh` stellt die jetzige IP-Adresse eines Servers fest ein (mit automatischem Zurücksetzen, falls die Verbindung abreißt).

### Geändert
- Die Netzlaufwerk-Sicherung läuft im Verbund nur noch auf dem aktiven Server; nach einer Übernahme schaltet der neue aktive Server sie mit den gespeicherten Einstellungen selbst ein und beginnt mit einer neuen Grundsicherung.
- Im Beobachtungsmodus ändern automatische Entscheidungen keine Rollen und Amtszeiten mehr, sie werden nur gemeldet.
- Auf dem passiven Server läuft das PDH nicht; Updates starten es dort nicht mehr.

### Behoben
- Kommentare zu einem Ticket werden nach dem Neuladen der Seite wieder angezeigt (vorher erschienen sie nur direkt nach dem Schreiben).

## [0.75.1] – 2026-10-25

### Behoben
- Der Zeugen-Container startet auch, wenn er auf einem Windows-Rechner gebaut wurde.
- Ein Zeuge hinter Docker-Portweiterleitung zeigt seinen Verbindungsweg richtig an und meldet keinen falschen Ausfall mehr.
- In der Knotenübersicht steht beim Zeugen kein irreführendes „Gateway: nein“ mehr.

## [0.75.0] – 2026-10-25

### Neu
- Ausfallschutz mit zwei Servern und optionalem Zeugen im Beobachtungsmodus: Server koppeln, die Server prüfen sich gegenseitig über LAN und VPN, Rollen und Ereignisse ansehen – es wird noch nichts umgeschaltet.
- Testlabor für den Ausfallschutz (Docker).
- Bei unterschiedlichen Versionen zeigt die Übersicht den Update-Befehl für den zweiten Server und den Zeugen.

### Geändert
- Der Reiter Ausfallschutz zeigt an, ob die Netzlaufwerk-Sicherung auf einem passiven Server künftig pausieren würde – in dieser Version läuft sie weiter.

### Sicherheit
- Die Schlüssel des Ausfallschutzes mit zwei Servern werden nicht aufs Netzlaufwerk gesichert und beim Wiederaufbau nicht zurückgespielt.

## [0.74.2] – 2026-10-24

### Behoben
- Nach der Ersteinrichtung ließ sich der im Einrichtungsassistenten angelegte Administrator nicht anmelden („Benutzer nicht gefunden“) – fehlende Angaben zu Abteilung und Telefon werden jetzt als leer behandelt; betroffene Konten gehen nach dem Update wieder.

## [0.74.1] – 2026-10-24

### Behoben
- Einrichtung des Update-Agenten und Wiederaufbau brachen mit „detected dubious ownership“ ab, wenn das PDH-Verzeichnis dem Benutzer pdh gehört (z. B. nach pdh-vm-prepare.sh --neu).

## [0.74.0] – 2026-10-24

### Neu
- Skript pdh-vm-prepare.sh (Server-Einstellungen → Ausfallschutz): bereitet eine frische Ubuntu-VM vor – Zeitzone, Firewall, Gast-Agent für Proxmox/VMware/Hyper-V – und richtet wahlweise eine neue PDH-Installation ein oder bindet die Sicherungsfreigabe für den Wiederaufbau dauerhaft ein.

## [0.73.0] – 2026-10-24

### Neu
- Ausfallschutz (Server-Einstellungen): Der Server sichert Datenbank, Dateien und Konfiguration von PDH, Nextcloud und n8n laufend auf ein Netzlaufwerk; mit pdh-restore.sh lässt sich daraus ein neuer Server oder eine VM aufbauen – auch auf einen bestimmten Zeitpunkt.
- Ausfallschutz: Status der VM-Sicherung (Datum oder Zeitstempel-Datei) mit Warnung an die Administratoren, wenn sie zu alt ist.
- Nextcloud-Installationsskript: Wiederherstellungsmodus `--restore` für den Wiederaufbau.

## [0.72.1] – 2026-10-24

### Behoben
- Docker: Das PDH-Netz liegt jetzt fest auf 172.31.254.0/24 (änderbar über `PDH_DOCKER_SUBNET` in `.env.docker`) statt auf einem von Docker gewählten Netz, das VPN-Netze überschneiden konnte – das Update stellt bestehende Installationen um und startet dabei alle Dienste einmal neu.
- Docker: Neuinstallationen legen auch die Docker-eigenen Netze in 172.31.0.0/16, damit sie nicht mit WireGuard-Netzen kollidieren.
- VPN: Tunnel mit Adressen in 172.17.x (z. B. 172.17.214.2/24) starten jetzt – das Installationsskript verlegt das Docker-Standardnetz docker0 von 172.17.0.0/16 nach 172.31.255.0/24 (danach einmal das Installationsskript erneut ausführen).
- VPN: Meldet der Dienst pdh-wireguard einen Fehler (z. B. ein Tunnel überschneidet ein Netz des Servers), zeigen die Tunnel und Geräte weiter ihren echten Zustand statt „Status unbekannt – VPN-Dienst läuft nicht“; die Fehlermeldung steht oben im VPN-Reiter.

## [0.72.0] – 2026-10-23

### Geändert
- Administratoren werden nicht mehr wegen Inaktivität abgemeldet, solange Code-Editor, n8n oder pgAdmin in einem anderen Tab offen sind – bisher beendete der PDH-Tab im Hintergrund die Sitzung, und das Werkzeug blieb hängen.

### Behoben
- VPN: Ein importierter Tunnel zum Maschinennetz verbindet sich jetzt wie im WireGuard-Client, auch wenn das VPN für Geräte und Gateways ausgeschaltet ist – bisher blieb er ohne eingeschaltetes VPN und öffentlichen Namen stumm (danach einmal das Installationsskript erneut ausführen).

## [0.71.0] – 2026-10-23

### Neu
- Lagerverwaltung: Unter „Bearbeiten“ lässt sich die Art eines Knotens ändern (Lagerort, Regal, Fach, Platz) und der Knoten samt Inhalt an eine andere Stelle im Baum verschieben; PDH erlaubt nur, was zu Lage und Unterknoten passt.

### Geändert
- Lagerverwaltung: Löschen wirkt sofort – ohne Bestand wird der Knoten mit allen Unterknoten gelöscht, mit alten Buchungen ausgeblendet; liegt noch Bestand dort, nennt PDH die Teile und löscht nichts. Gründe, warum etwas nicht geht, stehen direkt unter der Zeile.

## [0.70.0] – 2026-10-23

### Neu
- Die Statusleiste unten ist höher und zeigt im Balken, was PDH gerade macht und wie weit es ist (z. B. „Speichere: Anlegen … 62 %“), bei Uploads mit echtem Fortschritt; Hintergrund-Aktualisierungen lassen den Balken in Ruhe.

### Geändert
- Lager → Sammelanlegen: Der Dialog hat beschriftete Knöpfe „Abbrechen“ und „Anlegen“, bleibt nach dem Anlegen offen und zeigt das Ergebnis mit „Weitere anlegen“ und „Fertig“; das Ziel wird im Baum aufgeklappt und markiert.
- Knöpfe, die mit Beschriftung gedacht sind (z. B. Speichern, Abbrechen, Anlegen in Dialogen), zeigen jetzt neben dem Symbol auch ihren Text.

### Behoben
- Lager → Sammelanlegen: Der Knopf zum Anlegen war nur ein unbeschriftetes Symbol und leicht zu übersehen; Fehler erscheinen jetzt direkt im Dialog („Nichts angelegt: …“).

## [0.69.0] – 2026-10-23

### Neu
- VPN: Jede Verbindung zeigt deutlich, ob sie steht – „verbunden“, „getrennt – letzter Kontakt vor …“, „keine Antwort vom Server“, „noch nie verbunden“ –, mit Datenmenge; die Anzeige und die Zusammenfassung („Tunnel 1/1 verbunden“) aktualisieren sich alle 10 Sekunden.
- VPN: Geräte, Standort-Gateways und Tunnel lassen sich deaktivieren und wieder aktivieren, ohne sie zu sperren – die Konfiguration bleibt gültig.

### Behoben
- Das VPN-Installationsskript bricht nicht mehr mit „Syntax error: redirection unexpected“ ab, wenn es mit „sh“ statt „bash“ gestartet wird; das Dienst-Skript im Repository heißt jetzt pdh-wireguard-daemon.sh und erklärt beim versehentlichen Start, dass das Installationsskript aus Server-Einstellungen → VPN gemeint ist.

## [0.68.0] – 2026-10-23

### Neu
- VPN: Den Tunnel zum Maschinennetz legst du an, indem du die .conf-Datei des Routers hochlädst oder hineinziehst; „Prüfen“ zeigt vorab Endpunkt, Tunneladresse und Netze.
- VPN: Neue Konfiguration in einen bestehenden Tunnel einspielen, z. B. nach neuen Schlüsseln am Router – Name und Protokoll bleiben.
- VPN: Konfigurationen für mehrere Benutzer auf einmal erstellen und alle zusammen als ZIP herunterladen (je Person ein Ordner).

## [0.67.0] – 2026-10-23

### Geändert
- VPN: WireGuard läuft jetzt direkt auf dem Server als systemd-Dienst „pdh-wireguard“ statt in einem eigenen Docker-Container; ein Installationsskript richtet ihn mit einem Befehl ein.
- Die Einrichtung des VPN (Einstellungen, Standort-Gateways, ausgehende Tunnel, alle Geräte, Protokoll) liegt unter Server-Einstellungen → VPN und ist nur für Administratoren; die Seite „VPN Maschinennetz“ zeigt nur noch die eigenen Geräte.
- Das Recht „VPN verwalten“ entfällt – die Verwaltung gehört zu den Server-Einstellungen.

### Sicherheit
- Der VPN-Dienst prüft vor dem Start, ob sich ein Netz mit dem Netz des Servers (LAN, Docker) überschneidet, und setzt seine Firewall-Regeln nur für VPN-Verkehr.

## [0.66.0] – 2026-10-23

### Neu
- VPN ins Maschinennetz (WireGuard): Mit Laptop oder Handy über PDH in die Netze der Maschinen – Zugang je Gerät mit Konfiguration zum Herunterladen und QR-Code für die WireGuard-App.
- Standort-Gateways: Router im Maschinennetz wählen sich bei PDH ein und geben ihre Netze frei, ohne dass am Router ein Port offen sein muss.
- Ausgehende Tunnel: PDH verbindet sich als Client zu einem vorhandenen WireGuard-Server im Maschinennetz; die Client-Konfiguration lässt sich einfach einfügen.
- Zugänge lassen sich sofort sperren; ein Protokoll zeigt, wer wann Zugänge angelegt, geladen oder gesperrt hat (neue Rechte „VPN nutzen“ und „VPN verwalten“).

## [0.65.0] – 2026-10-23

### Neu
- In der Schnellübersicht schaltet ein Klick auf einen Motor, ein Ventil oder ein anderes Bauteil einer Trockenkammer zwischen grün (OK) und rot (NOK) um.
- Die Schnellübersicht zeigt zugeordnete Energiewerte (z. B. kWh, Leistung, Verbrauch) mit dem letzten Messwert.
- Dashboard-Widget „Anlagen-Schnellübersicht“: die Ampel einer gewählten Übersicht direkt auf der Startseite.
- Dashboard-Widget „Scannen“ im Schnellzugriff: QR-Codes und Barcodes mit der Handy-Kamera scannen – öffnet Anlage, Ersatzteil oder Kanban-Karte, auch für Handscanner.

## [0.64.0] – 2026-10-23

### Neu
- Anlagen-Schnellübersicht: Anlagen mit besonderem Augenmerk (einzeln gewählt oder ganze Anlagentypen, z. B. alle Trockenkammern) auf einer Seite mit Ampel für offene Störungen, überfällige Wartungen und Prüfungen sowie NOK-Bauteile.
- Trockenkammern zeigen in der Schnellübersicht Motoren, Klappenmotoren, Heizungsventile, Heizungspumpen, Torrollen und Tordichtungen als farbige Kästchen mit ihrem Status.
- Schnellübersichten lassen sich für Gruppen und einzelne Benutzer freigeben (neues Recht „Anlagen-Schnellübersichten einrichten“); jede Person kann sich zusätzlich eigene Übersichten anlegen.

## [0.63.1] – 2026-10-22

### Geändert
- Symbole erscheinen schneller: Die Symbol-Bibliothek wird komprimiert übertragen und bleibt im Browser gespeichert, statt täglich neu geladen zu werden.

## [0.63.0] – 2026-10-22

### Neu
- Bauteil per Foto erkennen: Beim Anlegen als neues Teil schlägt PDH ein passendes Teilebild aus dem Internet vor (Suche nach Hersteller und Teilenummer); wahlweise eigenes Foto oder kein Bild.

### Behoben
- Große Handyfotos brechen die Foto-Erkennung nicht mehr mit „Bild zu groß“ ab: PDH verkleinert sie im Browser und auf dem Server, ein vom Proxy abgewiesener Upload wird automatisch kleiner wiederholt.
- Teilebilder aus Fotos werden verkleinert gespeichert und erscheinen richtig gedreht.

## [0.62.0] – 2026-10-22

### Geändert
- Tickets, Störungen und Aufgaben sind auf der Detailseite aufgebaut wie der KVP: Zuständigkeit, Termin, Anlage und Kostenstelle ändert man im neuen Reiter „Bearbeiten“ mit einem gemeinsamen „Speichern“ statt in vielen Einzelfeldern rechts.
- Die Zeiterfassung hat auf Ticket, Störung und Aufgabe einen eigenen Reiter „Zeit“; die Karte „Details“ in der Übersicht zeigt alles auf einen Blick zum Nachlesen.
- Aufgaben haben jetzt wie Tickets und Störungen den Reiter „Maßnahmen & Ersatzteile“.
- Die Detailseiten sind im Windows-11-Stil gestaltet: Einstellungs-Zeilen im Reiter „Bearbeiten“, Meldungsleisten, Eigenschaftenliste in „Details“ und ein Windows-11-Dialog zum Reservieren von Ersatzteilen.
- Schaltflächen auf den Detailseiten tragen wie beim KVP Symbol und Beschriftung; der doppelte „Abschließen“-Knopf und das Menü oben rechts entfallen – abgeschlossen wird über die Karte in der Übersicht.
- Der Ticket-Status lässt sich im Reiter „Bearbeiten“ ändern; „Gelöst“ und „Geschlossen“ gehen nur noch über den Abschluss-Assistenten.

## [0.61.0] – 2026-10-22

### Neu
- Managementsysteme (eigene Gruppe in der Navigation): gelenkte Dokumente für Qualität (ISO 9001), Umwelt (14001), Arbeitsschutz (45001), Energie (50001), Informationssicherheit (27001) und das integrierte System – Handbücher, Prozessbeschreibungen, Verfahrens- und Arbeitsanweisungen, Formblätter & Vorlagen, Leitlinien
- Dokumentnummern automatisch (z. B. QM-PB-001), neue Dokumente starten mit passender Gliederung; Inhalt mit Überschriften, Listen, Tabellen und Live-Vorschau, Dateien als Anhang
- Fassungen mit Änderungsgrund: Entwurf → Prüfung → Freigabe nach dem Vier-Augen-Prinzip; ältere Fassungen bleiben einsehbar, Dokumente lassen sich zurückziehen
- Kenntnisnahme je Fassung (alle oder eine Abteilung) mit Übersicht, wer bestätigt hat; Überprüfungsfrist mit Markierung, wenn sie fällig ist; mitgeltende Dokumente verknüpfbar
- Eigene Rechte: lesen, anlegen/bearbeiten, prüfen/freigeben, Systeme verwalten; weitere Managementsysteme lassen sich ergänzen

## [0.60.0] – 2026-10-22

### Neu
- Fotos beim Melden: Im Erstellungs-Assistenten (auch im Leitstand) bis zu fünf und im Easy-Mode bis zu drei Fotos aufnehmen oder auswählen – sie werden auf dem Gerät verkleinert und stehen danach unter „Dokumente“ am Vorgang

### Behoben
- Kalender: Aufgaben fehlten ganz (Abfrage nutzte ein seit der Mehrfach-Zuweisung entfallenes Feld) – sie stehen jetzt bei allen Zuständigen, ohne Zuständige bei der verantwortlichen Person; Tickets, Störungen und Wartungen ohne Zuweisung ebenfalls bei der verantwortlichen Person
- Kalender: Kann eine Art nicht geladen werden, steht oben eine Meldung, statt dass die Einträge still fehlen

## [0.59.0] – 2026-10-22

### Neu
- Etiketten: Auswahl nach Lagerort – in der Etikettenansicht Lager, Regal, Fach oder Platz anhaken (mit allen Unterplätzen, Zahl der Etiketten je Ort, Suche, „nur mit Bestand“)
- Etiketten-Designer (Etikettenansicht → Designer): je Etikettengröße Felder frei platzieren und in der Größe ändern – QR-Code, Logo, Lagerplatz, Lagerpfad, Bezeichnung, Kategorie, Teilenummer, Hersteller, Hersteller-Teilenummer, Mindestmenge, EAN, Freitext; je Feld Schriftgröße, fett, Festbreite, Ausrichtung, maximale Zeichen und Zeilen, Präfix und Linie
- Das gestaltete Layout gilt für alle Druckwege: Browser, Netzwerkdrucker (PDF), Zebra und Dymo; „Standard“ stellt die bisherige Gestaltung wieder her

### Behoben
- Kalender: Angelegte Vorgänge ohne Fälligkeitsdatum fehlten – sie stehen jetzt am Tag ihrer Anlage; überfällige und ältere offene Vorgänge stehen (mit ⚠ bzw. Hinweis) in der Spalte „heute“

## [0.58.0] – 2026-10-22

### Neu
- Kalender (Instandhaltung → Kalender): je Mitarbeiter eine Zeile mit Urlaub, Schichten, fälligen Wartungen, Prüfpflichten, Tickets, Störungen, Aufgaben und laufenden Projekten – standardmäßig 14 Tage, wählbar was angezeigt wird sowie Abteilung, Gruppe und Person; Überschneidungen (abwesend, aber Schicht oder fälliger Auftrag) sind rot umrandet, die Auswahl merkt sich PDH

### Geändert
- Neues Erscheinungsbild im Stil von Windows 11: Navigation und Kopfzeile auf ruhigem Hintergrund, Inhalt als Fläche mit runder Ecke, Navigation mit Markierung der aktiven Seite, flachere Knöpfe und Eingabefelder, Reiter mit kurzem Unterstrich, schmale Scrollbalken – Firmenfarbe und Erscheinungsbild-Einstellungen gelten weiter
- Navigation links: Es ist immer nur die Gruppe der geöffneten Seite aufgeklappt, beim Aufklappen einer anderen Gruppe schließen sich die übrigen
- Leitstand im selben Design wie das übrige PDH: Farbschema und Firmenfarbe aus dem Erscheinungsbild, Windows-11-Grautöne, gleiche Schrift
- Einheitliche Farben für die Arten in Leitstand und Kalender: Störung orange, Ticket hellblau, Wartung gold, Aufgabe violett – Rot steht nur noch für „überfällig“ und Überschneidungen
- Handbuch im neuen Design (Inhaltsverzeichnis mit Markierung, Karten, Anleitungen mit Farbleiste); die Skizze zum Aufbau der Oberfläche zeigt die neue Navigation

## [0.57.0] – 2026-10-21

### Neu
- Planer (Instandhaltung → Planer) ersetzt den Schichtplan: Schichtplan, Urlaub & Abwesenheit, Wartungsplanung, Schichtmodelle & Vorlagen und Einstellungen an einer Stelle
- Schichtplan als Wochenkalender: oben die Tage, links die Schichten des rechts gewählten Schichtmodells, im Feld die eingeteilten Mitarbeiter – ein Klick öffnet die Auswahl mit Hinweisen auf Urlaub und andere Schichten
- Mindestbesetzung je Schicht (Feld rot, wenn zu wenige eingeteilt), Feiertage und Betriebsruhe im Kalender, Filter nach Abteilung und Gruppe, „Vorwoche übernehmen“
- Vorlagen für Schichtmodelle: Tagschicht, 2-Schicht, 3-Schicht, 4- und 5-Schicht-Kontischicht, 12-Stunden Tag/Nacht (2-2-3) und Rufbereitschaft – legen Schichten und Rotationsmuster in einem Schritt an
- Schichtmodelle, Schichten (Zeiten, Farbe, Pause, Mindestbesetzung) und Rotationsmuster lassen sich bearbeiten; „Plan erzeugen“ verteilt ein Muster auf Mannschaften mit automatischem Versatz, zuerst als Entwurf
- Urlaub & Abwesenheit: Antrag mit halben Tagen und Vertretung, Genehmigung mit Hinweis auf Schichten und gleichzeitig abwesende Kollegen, Urlaubsanspruch mit Übertrag und Resturlaub, Teamkalender je Monat, Benachrichtigung per Chat
- Arbeitstage werden ohne Wochenende, gesetzliche Feiertage (Bundesland wählbar) und Betriebsruhe gezählt
- Wartungsplanung: Monatskalender mit offenen Wartungen und Prüfpflichten, Warnung wenn die zugewiesene Person abwesend ist oder keine Schicht hat, Leute im Dienst je Tag, Verschieben und Zuweisen an verfügbare Mitarbeiter
- Neue Rechte: „Eigene Abwesenheit beantragen“, „Abwesenheiten genehmigen“, „Abwesenheitsgrund aller sehen“

### Geändert
- „Schichtplan ansehen/bearbeiten“ heißen jetzt „Planer ansehen“ und „Schichten planen“ und werden überall geprüft; ohne Recht sehen Kollegen bei fremden Abwesenheiten nur „abwesend“
- Der Wochenstreifen auf dem Dashboard zeigt die eigenen Schichten (ohne Entwürfe)

### Behoben
- Der Dashboard-Wochenstreifen zeigte die Schichten einer beliebigen Person und sonntags schon die nächste Woche

## [0.56.2] – 2026-10-21

### Behoben
- Der Schichtplan war nach 0.56.1 nicht erreichbar (Weiterleitung auf den noch nicht fertigen Planer) – die bisherige Seite ist wieder da

### Sicherheit
- Schichtplan-Schnittstelle prüft jetzt die Rechte: ansehen mit „Planer ansehen“, ändern mit „Schichten planen“; Abwesenheiten für andere anlegen oder genehmigen nur mit „Abwesenheiten genehmigen“, fremde Abwesenheiten sehen nur mit dem passenden Recht

## [0.56.1] – 2026-10-21

### Geändert
- Ersatzteil-Etiketten zeigen die Teilenummer vollständig über die ganze Breite (lange Nummern brechen um bzw. werden kleiner gedruckt), darunter den Hersteller – im Browser-Druck, auf Zebra und auf Dymo

### Behoben
- „Kanban aktivieren“ bzw. Speichern im Reiter Kanban scheiterte mit „inkonsistente Typen für Parameter $3“

## [0.56.0] – 2026-10-21

### Neu
- Beschaffung & Einkauf (Material & Anlagen, auch über Core-Einstellungen): Kanban-Tafel, Bestellvorschlag aus leeren Kanban-Karten, offene Bestellungen mit Liefertermin und Rahmenverträge
- Kanban je Ersatzteil zum Aktivieren (Reiter „Kanban“ im Ersatzteilstamm): Anzahl Karten, Menge je Karte, Lagerplatz, Lieferant und Rahmenvertrag; Karten werden bei sinkendem Bestand automatisch leer gemeldet und lassen sich mit QR-Code drucken
- Kanban-Karte scannen: Behälter leer melden oder Wareneingang buchen direkt am Lagerplatz
- Rahmenverträge mit Positionen, Vertragspreis und Rahmenmenge; Kanban-Bestellungen rufen die Menge ab, der Status warnt vor Ablauf und Ausschöpfung
- Buchungserfassung je Ersatzteil mit Bild und Beschreibung – der QR-Code auf dem Lagerplatz-Etikett führt jetzt direkt dorthin: Einbuchung, Ausbuchung, Reservierung, Sonstiges und Korrektur
- Ausbuchung und Reservierung fragen, welchem Vorgang (Störung, Ticket, Aufgabe, Wartung) oder welcher Anlage aus dem Infrastruktur-Baum die Teile zugeordnet werden
- Eigene Rechte in Rollen & Rechte: „Ersatzteile ein-/ausbuchen und reservieren“, „Bestandskorrekturen und sonstige Buchungen“ sowie vier Rechte der Gruppe „Beschaffung“

### Geändert
- Teile mit Kanban stehen nicht mehr im täglichen Bestellvorschlag nach Mindestbestand – sie bestellt der Kanban-Kreislauf
- Eine Ausbuchung über die Buchungserfassung oder den Teilestamm kann einen Lagerplatz nicht mehr ins Minus buchen

### Behoben
- Ersatzteile → Scannen: Fehlermeldungen (z. B. „Position 3: Menge fehlt“, Upload zu groß) wurden nicht angezeigt
- Ersatzteile → Scannen: Eine Erkennung, die das Zeitlimit überschritt oder durch einen Neustart abbrach, blieb für immer auf „läuft“ – sie wird jetzt mit Hinweis als Fehler beendet
- Ersatzteile → Scannen: Ein Lieferschein ließ sich durch doppeltes Absenden zweimal buchen, aus einem Bauteil-Foto ließen sich mehrere Teile anlegen
- Ersatzteile → Scannen: Ein abgelehnter Upload zeigte eine leere 404-Seite statt der Fehlermeldung; bestellte Mengen und Rückstände stehen mit Komma
- Barcode-Suche erkennt die QR-Codes von PDH-Etiketten und Kanban-Karten
- Zwei gleichzeitige Buchungen am selben Lagerplatz konnten sich gegenseitig überschreiben
- Die Schnellbuchung im Lager prüfte keine Rechte
- Formulare mit mehreren Aktionsknöpfen (z. B. „In Nextcloud einrichten“) schickten an eine falsche Adresse („/admin/[object HTMLButtonElement]“, 404) und taten scheinbar nichts – der PDH-Administrator in Nextcloud ließ sich so nicht anlegen
- „scripts/repair-update-agent-token.sh“ trägt auch die fehlende Adresse des Update-Agenten wieder ein – ohne sie war das PDH „ohne Update-Agent“ und z. B. „In Nextcloud einrichten“ gesperrt
- Der Hinweis „In der Einstellungsdatei stehen Werte, die noch nicht in der Datenbank sind“ nennt das Update-Agent-Token nicht mehr – es bleibt absichtlich in der Datei
- Server-Einstellungen → Nextcloud: Schlägt „In Nextcloud einrichten“ fehl, steht der Grund jetzt rot direkt in der Karte „PDH-Administrator in Nextcloud“ statt nur oben auf der Seite
- Gesperrte Knöpfe sind jetzt blasser dargestellt und sehen nicht mehr wie klickbare aus; die Karte „PDH-Administrator in Nextcloud“ sagt, wenn noch die Nextcloud-Adresse fehlt
- Fehlermeldungen von occ-Befehlen nennen die eigentliche Fehlerzeile statt einer Zwischenüberschrift
- Ein abgebrochenes Nextcloud-System-Update lässt Nextcloud nicht mehr im Wartungsmodus zurück (Nextcloud antwortete dann mit „503 Service Unavailable“)

## [0.55.2] – 2026-10-21

### Behoben
- Update-Agent startete nach einem Neustart nicht mehr („PDH_UPDATE_AGENT_TOKEN must be at least 32 characters“): Beim Übernehmen der Einstellungsdatei in die Datenbank wurde auch das Agent-Token übernommen und in der Datei auskommentiert – Token und Adresse des Agenten bleiben jetzt immer in der Datei
- Server-Protokoll: „copilot bereit“ nennt bei Claude das tatsächlich genutzte Modell statt des Ollama-Modells
- nginx-Einrichtungsskripte legen ihre Sicherungen jetzt unter `/etc/nginx/pdh-backups/` ab statt in `sites-enabled` – dort wurden sie mitgeladen und erzeugten „conflicting server name“

## [0.55.1] – 2026-10-21

### Behoben
- „Update-Agent antwortet mit 401 Unauthorized“: Token und Adresse des Update-Agenten lassen sich nicht mehr über die Server-Einstellungen in die Datenbank speichern, dort vorhandene Werte werden beim Start entfernt; „scripts/repair-update-agent-token.sh“ gleicht PDH und Agent wieder an

## [0.55.0] – 2026-10-21

### Neu
- Nextcloud: eigenes Admin-Konto für das PDH (Vorgabe „pdhNCadmin“) – Server-Einstellungen → Nextcloud → „In Nextcloud einrichten“ legt es an, erzeugt ein zufälliges Passwort und trägt es im PDH ein
- Das PDH hat beim Passwort Vorrang: Alle 6 Stunden prüft es die Anmeldung und setzt sein Passwort und die Admin-Rechte in Nextcloud wieder, wenn sie dort geändert wurden; „Neues Passwort“ tauscht es jederzeit aus

### Geändert
- Handbuch „Versionen & Updates“: Hinweis, dass ein Update am Server „install_update.sh“ braucht – „git pull“ allein baut das Programm nicht neu

## [0.54.0] – 2026-10-21

### Neu
- Ersatzteile: Feld „EAN / GTIN“ in den Stammdaten (mit Barcode-Knopf und Prüfziffern-Kontrolle); die Ersatzteil-Suche findet Teile auch über die EAN
- Ersatzteile → Barcode: Strichcode fotografieren öffnet das passende Teil direkt zum Buchen (EAN, Teile-, Hersteller- oder Lieferanten-Nummer); ohne Barcode-Unterstützung im Browser lässt sich die Nummer eintippen
- Lieferschein-Scan: bestellte Menge und Rückstand werden mitgelesen, Positionen mit Rückstand und Teile aus dem Bestellvorschlag sind markiert; nach dem Buchen zeigt PDH die Teile des Lieferanten, die noch unter Mindestbestand liegen
- Lieferschein- und Bauteil-Scan übernehmen eine erkannte EAN in neue Teile und ergänzen sie bei vorhandenen Teilen ohne EAN
- n8n und pgAdmin unter der PDH-Adresse (/n8n/, /pgadmin/), nur für Administratoren und in den Core-Einstellungen verlinkt; n8n-Webhooks bleiben ohne Anmeldung erreichbar – Einrichtung mit „scripts/configure-pdh-admin-tools.sh“

### Sicherheit
- „scripts/configure-pdh-admin-tools.sh --disable-old-code-site“ schaltet die alte nginx-Seite des Code-Editors ab, die ihn ohne PDH-Anmeldung erreichbar machte

### Geändert
- „scripts/configure-pdh-nginx-websockets.sh“ richtet die WebSockets jetzt für /code/, /n8n/ und /pgadmin/ ein und übernimmt von Hand eingetragene Blöcke

## [0.53.0] – 2026-10-20

### Neu
- Ersatzteile → Scannen: Lieferschein mit dem Smartphone fotografieren (oder als PDF wählen) – PDH erkennt Lieferant, Lieferschein-Nr. und Positionen und schlägt je Position einen Zugang zu einem vorhandenen Teil oder eine Neuanlage vor; nach Prüfung werden alle Positionen zusammen gebucht
- Beim Buchen eines Lieferscheins merkt sich PDH die Artikelnummern des Lieferanten am Teil, damit der nächste Lieferschein die Teile direkt findet
- Bauteil per Foto erkennen: Bezeichnung, Hersteller, Typ und Merkmale vom Foto bzw. Typenschild, passende Teile im Lager mit Bestand, sonst vorausgefüllte Neuanlage mit dem Foto als Teilebild
- Infrastruktur: Feld „Verantwortlich“ in den Stammdaten; ohne eigene Angabe gilt die Person des übergeordneten Elements, die Stammkarte zeigt „geerbt von …“
- Neue Tickets, Störungen, Wartungsaufträge und Aufgaben ohne Verantwortliche/n übernehmen automatisch die Person der Anlage – abschaltbar unter Core-Einstellungen → „Verantwortliche aus der Infrastruktur“

### Geändert
- Infrastruktur: Der Servicepartner wird aus den Lieferanten gewählt; ein bisher eingetragener Servicepartner, der kein Lieferant ist, bleibt sichtbar und erhalten

### Behoben
- Code-Editor hinter nginx: „WebSocket close with status code 1006“ – „sudo bash scripts/configure-pdh-nginx-websockets.sh“ reicht die WebSockets für /code/ durch
- Infrastruktur → Prüfungen & GBU: Mit dem Recht „Prüfpflichten“ allein war die Auswahl der Verantwortlichen leer

## [0.52.1] – 2026-10-19

### Behoben
- Code-Editor ohne Docker: „scripts/install-code-server.sh“ sucht selbst einen freien Port, zeigt an, welches Programm einen Port belegt, und übernimmt mit „--existing PORT“ einen schon laufenden code-server

## [0.52.0] – 2026-10-19

### Neu
- Nextcloud mit Microsoft 365: Unter Core-Einstellungen → Microsoft 365 legt der Abgleich auf Wunsch fehlende Nextcloud-Konten an, mit der Microsoft-E-Mail als Benutzer-ID
- Nextcloud-Anmeldung mit Microsoft: Core-Einstellungen → Microsoft 365 → „In Nextcloud einrichten“ richtet den Knopf „Mit Microsoft anmelden“ ein, mit den Zugangsdaten aus den Server-Einstellungen; nur Personen mit Nextcloud-Konto aus dem PDH kommen hinein (ohne Update-Agent: Skript „scripts/configure-nextcloud-microsoft-login.sh“)
- Benutzerstamm → Zuständigkeiten: Bei Brokern zeigt „Wartet auf Zuweisung (als Broker)“ die offenen Vorgänge ihrer Arten, die noch niemandem gehören
- Neues Modul „Vorlagen & Signaturen“: Firmenvorlagen für Word, Excel und PowerPoint zentral hochladen, versionieren und herunterladen, auf Wunsch in eine SharePoint-Bibliothek gespiegelt, damit sie in Office unter „Neu“ erscheinen
- E-Mail-Signaturen mit Platzhaltern wie {Name}, {Position}, {Telefon} oder {Mobil}, je Abteilung oder für alle, mit Vorschau je Person; das Exchange-Skript rollt sie als Transportregel an jede ausgehende Mail aus
- „Werte nach Microsoft 365 übertragen“ schreibt Position, Abteilung, Telefon, Mobil, Standort und Firma aus dem Benutzerstamm nach Microsoft 365; leere Felder übernimmt PDH von dort
- Benutzerstamm → Übersicht → E-Mail: Knopf „Testmail senden“ prüft den Versand an die Adresse der Person
- Schalter „Statusmeldungen auch per E-Mail“ je Person: Die Hinweise von PDH-System kommen dann zusätzlich zum Chat per E-Mail, mit Link zum Vorgang
- Infrastruktur-Auswahl umschaltbar „Nach Standort“ oder „Nach Kostenstelle“: Die Kostenstellen lassen sich aufklappen, darunter steht ihre Infrastruktur im gewohnten Baum
- Infrastruktur-Rechte wie bei den übrigen Modulen: „Infrastruktur ansehen“ und „Prüfpflichten & Gefährdungsbeurteilungen pflegen und erledigen“ zusätzlich zu „bearbeiten“; alle Rollen behalten das Ansehen
- Neue Rolle „Anlagenverantwortliche/r“: Infrastruktur und Prüfpflichten verwalten, dazu Tickets, Störungen und Wartung bearbeiten und abschließen
- Zertifikate für Nextcloud: eigene Zertifizierungsstelle im PDH stellt persönliche Zertifikate für die Nextcloud-App, Geräte- und Server-Zertifikate als passwortgeschützte .p12 zum Herunterladen aus (Core-Einstellungen → Zertifikate, selbst unter Mein Konto); gesperrte Zertifikate lehnt nginx über die Sperrliste ab („scripts/configure-nextcloud-client-certs.sh“)
- Code-Editor für Administratoren: VS Code im Browser (code-server) mit dem PDH-Quellcode unter /code/, Anmeldung über das PDH, verlinkt in den Core-Einstellungen; Docker-Installation automatisch, ohne Docker einmalig „sudo bash scripts/install-code-server.sh“

### Behoben
- Benutzerstamm → Zuständigkeiten zeigt jetzt auch Vorgänge, die einer Gruppe der Person zugewiesen sind, sowie Projekte, denen sie zugewiesen ist; erledigte Aufgaben erscheinen nicht mehr als offen

## [0.51.0] – 2026-10-18

### Neu
- E-Mail-Versand über Microsoft 365 ohne SMTP: Unter Server-Einstellungen → E-Mail den Versandweg „graph“ wählen – der PDH sendet dann über die App-Registrierung aus dem Reiter Microsoft 365 (Berechtigung Mail.Send), auch wenn SMTP AUTH im Tenant abgeschaltet ist

### Behoben
- E-Mail-Versand über Microsoft 365 (smtp.office365.com): Die Anmeldung scheiterte mit „504 5.7.4 Unrecognized authentication type“, jetzt meldet sich der PDH per AUTH LOGIN an, wenn der Server kein AUTH PLAIN anbietet

## [0.50.1] – 2026-10-18

### Neu
- Installation ohne Docker (systemd): Grafana einmalig mit „sudo bash scripts/install-grafana.sh“ einrichten – lokaler Container, Nur-Lese-Benutzer und Verbindung zum PDH in einem Schritt

### Behoben
- Statistik bei Installationen ohne Docker: Die Grafana-Datenquelle fand die PDH-Datenbank nicht, und der Nur-Lese-Benutzer ließ sich ohne Rollenrechte des PDH-Datenbankbenutzers nicht einrichten

## [0.50.0] – 2026-10-18

### Neu
- Server-Einstellungen, Reiter „Störungen“: Schalter „Ticket zu jeder Störung anlegen“ – ausgeschaltet bekommen Störungen kein automatisches Ticket mehr (Standard: aus, wirkt sofort ohne Neustart)
- Benutzerstamm: Knopf „Nextcloud-Konto anlegen“ beim Feld Nextcloud-Benutzer – legt das Konto in Nextcloud an, verknüpft es und zeigt das Startpasswort einmalig an
- Lagerverwaltung: „Sammelanlegen“ – Ziel wählen, dann Fächer und Plätze per „von–bis“ (z. B. A01–A12 mit je Platz 1–10) in einem Schritt anlegen; vorhandene werden übernommen, so lassen sich auch Plätze in bestehende Fächer ergänzen
- Lagerverwaltung: Lagerorte, Regale und Fächer kopieren – samt Unterknoten und auf Wunsch mehrfach mit Namensreihe (ohne Bestand)
- Infrastruktur: „Sammelanlegen“ (z. B. Presse 1–6 mit je Motor 1–3) und Kopieren einer Anlage samt Unteranlagen, Stammdaten, Partnern und Kostenstelle
- Neues Kostenstellen-Dashboard (Navigation → Kostenstellen bzw. Core-Einstellungen): Stunden je Kostenstelle und Tätigkeit, offene Vorgänge je Kostenstelle, Pflege von Kostenstellen mit Unterstellen und Verantwortlichen
- Tätigkeiten (z. B. Rüsten, Reinigung) – für alle oder je Kostenstelle; in der Zeiterfassung beim Starten, manuellen Erfassen und Bearbeiten wählbar, die Zeit zählt dann auf die Kostenstelle der Tätigkeit
- Neue Seite „Statistik“ mit großen Touch-Kacheln, die Grafana-Dashboards im PDH oder in einem neuen Tab öffnen; Kacheln mit Symbol, Farbe, Kiosk-Ansicht und Aktualisierung unter Core-Einstellungen → Grafana & Statistik
- Docker-Installation: Grafana läuft mit (Port 3000) – mit fertiger Datenquelle „PDH“ (nur lesen, ohne Passwörter und Schlüssel) und dem Dashboard „PDH Übersicht“
- Server-Einstellungen: Zugangsdaten aus der .env.docker (Microsoft 365, Nextcloud, Copilot, DeepL, E-Mail …) mit einem Klick verschlüsselt in die Datenbank übernehmen – danach gelten sie aus der Datenbank und sind in den Reitern bearbeitbar
- Server-Einstellungen: „Verbindung testen“ jetzt auch für Microsoft 365, Nextcloud und DeepL; das Ergebnis bleibt gespeichert und zeigt sich als grüner oder roter Punkt am Reiter
- Server-Einstellungen: Sind Werte übernommen und der Test grün, entfernt „Aus .env.docker entfernen“ sie über den Update-Agenten aus der .env.docker (ohne Klartext-Kopie)
- Server-Einstellungen → Nextcloud: „Nextcloud im PDH-Look“ überträgt Name, Firmenfarbe, Logo und Adresse des PDH in die Theming-App von Nextcloud – direkt oder per herunterladbarem occ-Skript
- Doppel-Absende-Sperre: Ein Doppelklick oder erneutes Absenden legt nichts mehr doppelt an – jedes Absenden trägt einen einmaligen Schlüssel, der nur einmal ausgeführt wird
- Core-Einstellungen: neue Kachel „Nextcloud-Updates“ neben den PDH-Updates – prüft System- und App-Updates von Nextcloud und spielt sie mit einem Klick ein („Alle Apps aktualisieren“, „System-Update“)
- Grafana läuft durch das PDH unter /grafana/ – gleiche Adresse und HTTPS wie das PDH (auch über Cloudflare), Anmeldung automatisch mit dem PDH-Konto

### Geändert
- Neue Datensätze bekommen zeitlich sortierte IDs (UUIDv7) – schnellere Datenbank-Indizes, bestehende IDs bleiben unverändert

### Behoben
- Statistik: Grafana-Kacheln brachen über HTTPS/Cloudflare mit „ERR_SSL_PROTOCOL_ERROR“ ab (Aufruf über Port 3000) – Grafana läuft jetzt unter /grafana/ durch das PDH
- Mein Konto: „Geschäftskonto verbinden“, „Privates Konto verbinden“ und „Teams freigeben“ brachen mit „login.microsoftonline.com hat die Verbindung verweigert“ ab, wenn das PDH eingebettet lief (z. B. in Nextcloud) – die Microsoft-Anmeldung öffnet sich dann in einem neuen Tab

## [0.49.0] – 2026-10-10

### Neu
- Infrastruktur: neuer Anlagentyp „Trockenkammer“ mit Reiter „Bauteile“ – je Gruppe (Motoren, Klappenmotoren, Heizungsstellventile, Heizungspumpen, Torrollen, Tordichtungen) die Anzahl eintragen, dann entsteht je Stück eine Kachel mit Typ aus den Ersatzteilen, NOK, letztem Wechsel und Ursache

### Behoben
- Leitstand im Kachelmodus: Die Auswahl „Wer führt aus?“ schloss sich am Tablet sofort wieder (beim Scrollen oder mit Bildschirmtastatur) – jetzt lässt sich die Person wählen

## [0.48.2] – 2026-10-09

### Behoben
- Push-Benachrichtigungen: Die Karte zum Einschalten auf dem Handy steht jetzt sichtbar unter Mein Konto → Reiter „Konto & Dienste“ und erscheint auch, solange Push noch ausgeschaltet ist – mit Hinweis, wo man es einschaltet

## [0.48.1] – 2026-10-09

### Behoben
- Doppelt eingetragene Seitenadressen (Meldetexte, Leitstand-Einstellung, Schichtplan, Zeiterfassung an Störungen) bereinigt

### Geändert
- Schnellere Seiten: Die Angaben zur angemeldeten Person werden je Seitenaufruf mit einer statt sieben Datenbankabfragen gelesen
- Die Suche nach neuen Störungen und Tickets für Push-Nachrichten ist entlastet, und doppelte Datenbank-Indizes im Schichtplan sind entfernt
- Anwesenheit, Aktivität und Alarm-Prüfung werden nur noch abgefragt, solange der Browser-Tab sichtbar ist – beim Zurückkehren sofort

## [0.48.0] – 2026-10-09

### Neu
- Push-Benachrichtigungen aufs Handy: Neue Störungen und Tickets gehen an die in den Core-Einstellungen gewählten Benutzergruppen – mit Inhalt und „Annehmen“; wer zuerst annimmt, wird zuständig und bei den anderen verschwindet die Nachricht (einschalten unter Mein Konto)
- „Anlage steht“ beim Anlegen von Störungen und Tickets (Assistent, Leitstand, Easy-Mode): Der Push-Alarm wiederholt sich, bis jemand annimmt, und erscheint in der PDH-App bildschirmfüllend

## [0.47.0] – 2026-10-09

### Neu
- Easy-Mode-Meldetexte: Vorformulierte Meldungen im Infrastruktur-Stamm pflegen (Infrastruktur → Easy-Mode: Meldetexte) und je Anlage im neuen Reiter „Meldetexte“ zuordnen – an einer Halle oder Linie zugeordnet gelten sie für alle Anlagen darunter
- Easy-Mode: Die Meldetexte der Anlage erscheinen als große Tasten in der Sprache des Handys; antippen genügt, eigener Text ist dann freiwillig, und ein Text kann „elektrisch/mechanisch“ vorgeben
- Die Reihenfolge der Meldetexte lässt sich im Katalog mit ▲/▼ festlegen; so erscheinen sie auch im Easy-Mode und an der Anlage

### Geändert
- Leitstand: Statt die RFID-Karte zu scannen, wählt man bei Annehmen, Verwerfen und Fertig aus der Liste der Mitarbeitenden aus Instandhaltung und IT, wer ausführt; unter Core-Einstellungen lässt sich die Liste auf angemeldete Terminals beschränken – an anderen Geräten gilt dann weiter die Karte
- Leitstand: Die Knöpfe „Info“ und „Warten“ und das Kommentarfeld im Bearbeitungsfenster entfallen; ein Kommentar ist dort nicht mehr nötig

## [0.46.2] – 2026-10-09

### Geändert
- Easy-Mode: Der Schritt „Wer meldet?“ entfällt – eine Meldung hat nur noch drei Schritte (Was ist zu melden, Art, Zustand der Anlage), ein Name wird nicht mehr abgefragt oder auf dem Handy gespeichert

## [0.46.1] – 2026-10-09

### Geändert
- Leitstand: Ist der Zeitstrahl ausgeblendet, füllen die Kacheln (bzw. die Tabelle) den ganzen restlichen Bildschirm

## [0.46.0] – 2026-10-09

### Neu
- Benutzermenü → Darstellung: neue Einstellung „Zeilenhöhe“ macht die Zeilen in Tabellen und Listen niedriger oder höher (70–150 %), die Schrift passt sich dabei automatisch an; mit „Speichern“ gilt sie auf allen Geräten
- Leitstand: Die offenen Vorgänge erscheinen als große, antippbare Kacheln; in der Kopfzeile lässt sich auf die Tabelle umschalten
- Leitstand: Größe der Kacheln bzw. Tabellenzeilen direkt in der Kopfzeile einstellen (− / +), die Schrift passt sich an
- Leitstand und Dashboard: Der Zeitstrahl lässt sich per Knopf aus- und wieder einblenden; Ansicht, Größe und Zeitstrahl merkt sich das Gerät

## [0.45.0] – 2026-10-08

### Neu
- Server-Einstellungen → Cloudflare-Tunnel: Tunnel-Token und Hostname dort pflegen, mit Schritt-für-Schritt-Anleitung, Installationsskript für Linux und Windows zum Herunterladen und einer Prüfung, ob das PDH über den Tunnel erreichbar ist
- Live-Übersetzung: Im Benutzerstamm einschaltbar (auch im Benutzermenü) – übersetzt Oberfläche und Inhalte jeder Seite live in die Sprache der Oberfläche oder eine frei gewählte Sprache, mit DeepL oder dem Copilot; einzurichten unter Server-Einstellungen → Übersetzung

### Geändert
- Der Copilot weiß, dass eine Störung und das daraus erstellte Ticket derselbe Vorgang sind: Er zählt sie nicht doppelt und nennt beide Links
- Die automatischen Copilot-Vorschläge zeigen das aus einer Störung erstellte Ticket (und umgekehrt) nicht mehr als mögliche Dopplung, und gelöste Fälle erscheinen nicht doppelt als Störung und Ticket
- Der Infrastruktur-Baum und die Anlagenauswahl starten zugeklappt; offen ist nur der Ast, den du gerade geöffnet hast – die übrigen klappen dabei zu

## [0.44.1] – 2026-10-08

### Geändert
- Die Seite „Zuweisung“ zeigt alle offenen Vorgänge ohne Zuweisung – Störungen, Tickets, Aufgaben und Wartungen; zuweisen dürfen die Broker der jeweiligen Art und Administratoren, sonst steht dort, wer zuweist

### Behoben
- Termin im Zeitstrahl verschieben meldete „kein token“, wenn die Anmeldung abgelaufen war – jetzt geht es zur Anmeldung und danach zurück auf die Seite
- Auf der öffentlichen Leitstand-Tafel (ohne Anmeldung) lassen sich Termine im Zeitstrahl nicht mehr verschieben; ein Hinweis erklärt das, Antippen und Doppelklick funktionieren weiter

## [0.44.0] – 2026-10-08

### Neu
- Profilbild: auf „Mein Konto“ (oder im eigenen Benutzerstamm) ein Foto wählen; es erscheint im Chat, in der Kopfleiste, in der Benutzerliste, im Organigramm und bei „Aktivität“ – mit „Benutzer verwalten“ auch für andere

### Geändert
- Systemmeldungen im Chat kommen jetzt von „Service“ mit dem PDH-Logo (bzw. dem Firmenlogo aus dem Branding) statt von „PDH System“; „Service“ taucht nicht in Personen-Auswahllisten auf
- Das automatische Ticket aus einer Störung entsteht erst nach der Zuweisung an eine Person oder Gruppe (bis dahin Hinweis auf der Störung) und übernimmt auch die zugewiesene Gruppe

### Behoben
- Symbole erschienen hinter Cloudflare als leere Kästchen: Die Symbol-Schrift steckt jetzt direkt in der Symbol-Datei, und deren Adresse ändert sich mit jeder Version

## [0.43.0] – 2026-10-08

### Neu
- Prüfpflichten und Gefährdungsbeurteilungen je Anlage (Reiter „Prüfungen & GBU“): Grundlage, Prüfer, Intervall, nächste Fälligkeit, Verantwortliche; „Erledigt erfassen“ mit Ergebnis setzt die nächste Fälligkeit und führt einen Nachweis
- Erinnerung an Prüfpflichten und Gefährdungsbeurteilungen per Chat (PDH System) an die verantwortliche Person bzw. die Admins – zu Beginn des Vorlaufs und noch einmal bei Überfälligkeit
- Überblick „Fällige Prüfungen & GBU“ über alle Anlagen oben auf der Infrastruktur-Seite
- Symbole anpassen (Verwaltung → Symbole): für Navigation, Vorgangsarten, Anlagen-, Lager- und IT-Typen sowie Knöpfe das Symbol aus der Bibliothek (rund 5.900 Symbole, mit Suche) wählen

### Geändert
- Die Infrastruktur-Auswahl zeigt Gebäude, Linie, Anlage und Gerät nur noch als Symbol (Name im Tooltip) statt als englischen Text
- Alle Symbole kommen jetzt vom eigenen Server statt aus dem Internet; PDH sieht auch ohne Internetzugang vollständig aus
- Anlagen-, Lager- und IT-Typen haben einheitliche Symbole statt Emoji

### Behoben
- Die Easy-Mode-Seite zeigte statt des Anlagensymbols dessen technischen Namen

## [0.42.0] – 2026-10-08

### Neu
- Knopf „Easy-Mode testen“ an jeder Anlage (nur Admins): öffnet die Meldeseite wie nach einem QR-Scan, auch wenn der Easy-Mode ausgeschaltet ist; Testmeldungen beginnen mit „TEST:“

## [0.41.0] – 2026-10-08

### Neu
- Der Copilot schlägt bei offenen Störungen und Tickets automatisch Lösungen aus euren Daten vor: bewährte Lösungen aus gelösten Störungen und Tickets (mit Ursache, Maßnahmen und verbauten Teilen) sowie oft benötigte Ersatzteile mit aktuellem Bestand
- Mögliche Dopplungen: Der Copilot zeigt offene Störungen und Tickets, die vermutlich dasselbe beschreiben; gleiche Lösungen erscheinen nur einmal mit Anzahl („2× so gelöst“)
- Gibt es Vorschläge, blinkt der Copilot-Reiter in der Seitenleiste gelb – auf der Störungs- und Ticketseite und während der Behebung; im Assistenten öffnet ein gelber Knopf die Vorschläge, ohne ihn zu schließen
- Easy-Mode: Wer ohne Anmeldung den QR-Code einer Anlage scannt, kann in der Sprache seines Handys eine Störung oder ein Ticket melden – Name, Text, elektrisch/mechanisch, Anlage läuft/steht, fertig; die letzten 5 Meldungen der Anlage stehen darüber, oben führt „Anmelden“ in den Normalmodus
- Meldungen aus dem Easy-Mode werden automatisch ins Deutsche übersetzt; der deutsche Text steht immer über dem Original
- Copilot-Knopf in der Kopfleiste: klappt die Copilot-Hilfen auf und zu (wie der Chat) und blinkt gelb, wenn es Vorschläge gibt

### Geändert
- Auf der QR-Infoseite einer Anlage klappen offene Vorgänge beim Antippen auf; „Beheben“ bzw. „Abschließen“ startet direkt den Abschluss-Assistenten
- Der Easy-Mode lässt sich unter Core-Einstellungen abschalten; dann führen QR-Codes wie bisher zur Anmeldung

## [0.40.0] – 2026-10-08

### Neu
- Alle Listen und Tabellen bedienen sich gleich: Zeile anklicken klappt sie auf, darunter erscheinen „Ansehen“ (Schnellansicht), „Bearbeiten“ und – bei Tickets, Störungen, Aufgaben und Wartungen – „Fertigstellen“; ein Doppelklick öffnet den Datensatz direkt

### Geändert
- Die Knopfleiste „Auswahl öffnen / kopieren / erledigen“ über den Listen und die Knöpfe am Zeilenende entfallen; IT-Status, Zeiteinträge bestätigen/bearbeiten/löschen und „Unteranlage hinzufügen“ stehen jetzt in der aufgeklappten Zeile
- Im Anlagenbaum klappt der Pfeil die Unteranlagen auf, ein Klick auf die Zeile zeigt die Aktionen
- Der Abschluss-Knopf für Tickets heißt in Listen und auf dem Board jetzt „Abschließen“ statt „Bearbeiten“

### Behoben
- Im Anlagenbaum verlor eine Zeile nach dem Anspringen aus dem Schnellzugriff ihren Hintergrund
- Die Auswahl „Zugewiesene Gruppe“ bei Aufgaben, Tickets, Störungen, Wartungen und Projekten blieb bei „Lädt…“ stehen; eine Gruppe ließ sich nicht auswählen

## [0.39.1] – 2026-10-08

### Behoben
- Auf der Detailseite einer Störung war die linke Navigation leer; außerdem fehlten dort Sprache, Branding und berechtigungsabhängige Knöpfe

## [0.39.0] – 2026-10-08

### Neu
- Infrastruktur: neuer Reiter „Stammdaten“ auf jeder Anlage mit allen Angaben in einem Formular – auch Typ, übergeordnetes Element (Umhängen samt Unteranlagen), Beschreibung und „In Betrieb seit“
- Änderungen an den Stammdaten einer Anlage stehen jetzt im Reiter „Änderungen“

### Geändert
- Die Infrastruktur-Detailseite hat den Aufbau der übrigen Stammdaten (Kopfzeile, Übersicht mit allen Angaben, einheitliche Reiter)
- Neue Anlagen und Unteranlagen werden mit Name, Typ und Standort angelegt und öffnen sich danach direkt im Reiter „Stammdaten“ zum Vervollständigen
- Der Anlagenbaum ist stabil sortiert (Gebäude, Linien, Anlagen, Geräte, jeweils nach Name)

### Behoben
- Beim Anlegen einer Anlage in der Infrastruktur erschien die komplette Seite noch einmal verschachtelt im Anlagenbaum
- Speichern einer Anlage löschte Modell und Beschreibung

## [0.38.2] – 2026-10-08

### Behoben
- Tickets, Störungen, Aufgaben und Wartungen ohne verantwortliche Person (oder Wartungen ohne Termin) fehlten in der Liste, im Board und im Dashboard des Moduls, obwohl der Leitstand sie zeigte

## [0.38.1] – 2026-10-08

### Behoben
- Wieder geöffnete Tickets, Störungen und Aufgaben blieben als „archiviert“ markiert: Sie fehlten in der Liste und in den Dashboard-Zählern, erschienen aber im Leitstand und bei der Zuweisung – jetzt hebt das Wiederöffnen die Archivierung auf, bestehende Fälle werden beim Update bereinigt
- Dashboard-Kacheln führen direkt in die passende Liste („Alle offenen“, „Fällig“, „Meine“) statt auf die Startseite des Moduls
- „Wartung fällig“ zählte Wartungen nicht mit, die heute erst später fällig sind; der neue Chip „Fällig“ unter Aufträge zeigt genau diese
- „Meine Aufgaben“ zählt jetzt wie der Chip „Meine“ auch Aufgaben, für die man verantwortlich ist
- Die Tabelle der offenen Vorgänge im Dashboard zeigt keine Wartungen mehr, deren Vorlauf noch nicht begonnen hat (wie Leitstand und „Alle offenen“); im Zeitstrahl stehen sie weiter

## [0.38.0] – 2026-10-07

### Sicherheit
- Passwortwechsel-Zwang: Wer sich mit einem vom Administrator vergebenen Passwort zum ersten Mal anmeldet oder dessen Passwort im Benutzerstamm geändert wurde, muss zuerst ein eigenes Passwort vergeben – vorher gibt es keine Anmeldung, auch nicht über Schnittstelle oder Override
- Passwort-Richtlinie in den Server-Einstellungen (Reiter „Passwörter“): Mindestlänge, Groß-/Kleinbuchstaben, Ziffer, Sonderzeichen, Höchstalter und Sperre für die letzten Passwörter; gilt sofort für jedes neue Passwort
- Benutzerstamm: „Passwortwechsel verlangen“ bzw. „Erlassen“ und Anzeige, ob ein Wechsel aussteht oder das Passwort abgelaufen ist; alle Passwortfelder zeigen die geltenden Regeln

## [0.37.0] – 2026-10-07

### Neu
- Neue Seite „Zuweisung“ nur für Broker: Alle offenen Vorgänge ohne Zuweisung ihrer Arten laufen hier auf und lassen sich direkt einer Person, einer Gruppe oder sich selbst zuweisen
- Wer etwas anlegt (Ticket, Störung, Aufgabe, Projekt, Wartung, KVP-Vorschlag), bekommt von PDH-System eine Bestätigung im Chat – mit dem Zuständigen oder den Brokern, an die der Vorgang ging
- Wer beim Anlegen als Zuständige/r, Verantwortliche/r oder über eine Gruppe eingetragen wird, bekommt den Hinweis „Neu für dich“
- KVP: Ideen reicht man jetzt Schritt für Schritt im Einreich-Assistenten ein (Thema → Was stört? → Vorschlag → Wo? → Team → Einreichen), auch über „Neu anlegen“ → „KVP-Idee“
- KVP: „Nächster Schritt“ öffnet einen Assistenten, der durch Bewertung, Entscheidung, Plan, Maßnahmen, Wirksamkeit und Standardisierung führt und weiterschaltet – oder nur speichert („geht noch weiter“)
- Tickets, Störungen, Aufgaben und Wartungen haben einen Reiter „Regeln & Einstellungen“ mit den Regeln des Moduls, der Standard-Frist und den Brokern

### Geändert
- Tickets, Störungen, Aufgaben und Wartungen sind aufgebaut wie der KVP: Dashboard mit Kennzahlen des Jahres, Ablauf, 12-Monats-Verlauf und „Braucht Aufmerksamkeit“, Liste mit Filter-Chips und Anzahl, Board nach Status
- Die Ansichten „Anstehend“ und „Liste“ sind in der neuen Liste mit Filter-Chips aufgegangen; das Archiv ist dort der Chip „Archiv“ – alte Links führen in den passenden Chip
- Wartung: „Anstehend“ heißt jetzt „Aufträge“; Aufträge vor dem Vorlauf stehen unter dem Chip „Geplant“, Jahresplan, Pläne, Rundgänge und Checklisten bleiben eigene Reiter

### Behoben
- Ohne Zuweisung angelegte Tickets, Störungen, Aufgaben und Wartungen gingen nur aus dem Leitstand an die Broker – jetzt auch über „Neu anlegen“, die Modulseiten und die Schnittstelle
- Aufgaben: Die Ansichten „Anstehend“ und „Archiv“ blieben leer, weil sie nach einer nicht mehr vorhandenen Einzelzuweisung fragten – jetzt mit allen Zuständigen und der Gruppe
- Tickets und Störungen: „Ohne Zuweisung“ zeigte auch Vorgänge, die einer Gruppe zugewiesen sind
- Leitstand: Vorgänge, die einer Gruppe zugewiesen sind, zeigen die Gruppe als zuständig und gelten bei „Nur ohne Zuständigen“ nicht mehr als frei

## [0.36.0] – 2026-10-07

### Neu
- KVP (Kontinuierliche Verbesserung): Jede/r reicht Verbesserungsideen mit Ist-Zustand, Vorschlag, Nutzen, Anlage und Team ein; alle sehen alle Vorschläge
- KVP-Dashboard mit Kennzahlen des Jahres (Vorschläge je Mitarbeitende/n, Annahmequote, Zeit bis zur Entscheidung, Beteiligung, Einsparungen, Prämien), Ablauf, 12-Monats-Verlauf, Themen, Nutzen-Aufwand-Matrix und allem Überfälligen
- KVP-Ablauf nach PDCA mit Bewertungsbogen (Nutzen/Aufwand, Einsparung, Amortisation), Maßnahmenplan (wer · was · bis wann), Wirksamkeitsprüfung und Standardisierung; PDCA-Board mit allen Vorschlägen in Umsetzung
- KVP-Regeln werden eingehalten: Rückmeldung binnen Frist (einstellbar, mit täglicher Erinnerung), jede Entscheidung mit Begründung, nächster Schritt erst, wenn alles Nötige erfasst ist; Einreichende bekommen jede Entscheidung im Chat
- KVP-Vorschlag als A3-Report drucken; Vorher/Nachher-Fotos, Kommentare, Kategorien, Feldsätze, Verknüpfungen und Historie wie bei Tickets
- Dashboard-Kachel „KVP-Vorschläge“ und Schnellaktion „Idee einreichen“; neues Recht „KVP steuern“
- „Neue Zuweisung“ heißt jetzt „Neu anlegen“; im Auswahlschritt gibt es zusätzlich die Kachel „KVP-Idee“ zum schnellen Einreichen (für alle)
- Chat steht jetzt in der Gruppe „Instandhaltung“ und als Knopf im Leitstand (neben dem Chat-Schnellzugriff im persönlichen Dashboard)
- Persönliches Dashboard: neue Tabelle der offenen Vorgänge oberhalb des Zeitstrahls; Tabelle und Zeitstrahl haben wie im Leitstand eine eigene Auswahl (Vorgangsarten, nur überfällig, nur ohne Zuständigen), die der Browser sich merkt
- Netzlaufwerke (Core-Einstellungen): SMB/CIFS- und NFS-Freigaben oder bereits eingebundene Pfade einbinden, testen und durchsuchen; Passwörter verschlüsselt, automatisches Wiederverbinden mit Hinweis an die Administratoren
- Netzlaufwerk als globaler Datenspeicher, für Import & Export (Pfad-Vorschläge), für die Datensicherung und als Dokumentenablage, die alle Anhänge nach Vorgang sortiert ablegt

### Geändert
- Tickets, Störungen und Aufgaben sehen aus und arbeiten wie die Wartung: neue Startansicht „Anstehend“ mit Karten nach Dringlichkeit (Überfällig, Heute, Nächste 7 Tage, Später, Ohne Termin), Filtern „Nur meine“, „Ohne Zuweisung“, Priorität, Anlage und Projekt und einem Knopf direkt zum Abschluss-Assistenten
- Neues Archiv für Tickets, Störungen und Aufgaben mit Suche (auch in der Lösung), Anlage, Zeitraum und aufklappbarer Lösung & Ursache; die bisherige Tabelle bleibt als Ansicht „Liste“
- Detailseiten von Tickets, Störungen und Aufgaben zeigen oben eine „Bearbeiten/Beheben/Erledigen“-Karte wie der Wartungsauftrag
- Projekte als übergeordnetes Aufgabenmanagement: Projektkarten mit Fortschrittsbalken, überfälligen Aufgaben und nächstem Termin; im Projekt stehen die Aufgaben gruppiert als Karten mit „Erledigen“

## [0.35.1] – 2026-10-06

### Behoben
- Checklisten: „+ Punkt“ lud die Seite neu und sprang zurück auf „Anstehend“ – jetzt bleibt die Checkliste offen und man legt Punkt für Punkt weiter an
- Checklisten: „Anlegen“ einer neuen Checkliste brach mit „Bitte einen Namen angeben“ ab, obwohl ein Name eingetragen war
- Wartungsplan-Editor, HMI-Zugang an der Anlage und „Neues Projekt“: Speichern lud die Seite nicht mehr zusätzlich neu (konnte Eingaben verwerfen)

## [0.35.0] – 2026-10-06

### Neu
- Wartung: neuer Reiter „Archiv“ (ersetzt „Erledigt“) mit Suche, Filter nach Anlage (inkl. Unteranlagen und Rundgang-Stationen), Plan, Zeitraum, Status und „nur mit Abweichungen“, seitenweise
- Im Archiv klappt die erledigte Checkliste direkt auf – jeder Punkt mit Wert, Vorgabe, wer ihn wann erfasst hat und den Fotos; dazu Ausführende, Fotozahl und Protokoll-PDF je Wartung
- Seitenleiste „Aktivität“: wer gerade online ist und wer nicht – mit „zuletzt gesehen“
- Neue Zuweisung: Broker sehen je Art die offenen, noch nicht zugewiesenen Vorgänge als Schnelleinstieg

### Geändert
- Checklisten: Nach „+ Punkt“ bleibt das Anlegen offen – Art, Pflicht und Einheit bleiben stehen, der Cursor steht im Namensfeld; Messwert-Vorgaben (Einheit, Soll, Min, Max) gibt man gleich beim Anlegen ein
- „Dashboard anpassen“ und „Navigation anpassen“ stehen jetzt im Benutzermenü
- Neue Zuweisung: Aufgaben und Wartungen legen dort nur Administratoren und Manager an

### Behoben
- Übersprungene Wartungen erscheinen im Archiv mit dem Datum des Überspringens statt mit dem Fälligkeitsdatum

## [0.34.0] – 2026-10-06

### Neu
- Kontrollrundgang: ein Wartungsplan, der nacheinander mehrere Anlagen (Stationen) mit je einer Checkliste abfragt – neuer Reiter „Rundgänge“ in der Wartung
- Rundgang anlegen mit Bereich, Stationen in fester Reihenfolge und „Alle Unteranlagen“ zum schnellen Übernehmen; jede Station kann ihren eigenen Takt haben
- Im Rundgang zeigt der Assistent „Station 2 von 5“ mit Anlagenname; „Mangel melden“ legt direkt eine Störung zu dieser Anlage an und kehrt in den Rundgang zurück
- Auftrag und Wartungsprotokoll (PDF) gliedern die Ergebnisse eines Rundgangs nach Stationen
- Einführungs-Rundgang durch PDH: Sprechblasen erklären Navigation, Dashboard, Melden, Seitenleiste und Konto – Start im Benutzermenü, im Handbuch und beim ersten Besuch auf dem Dashboard
- Eigene Rundgänge für Dashboard, Störungen und Wartung über „Rundgang für diese Seite“ im Hilfe-Reiter

## [0.33.0] – 2026-10-06

### Neu
- Wartung neu aufgebaut mit den Reitern Anstehend, Jahresplan, Pläne, Erledigt und Checklisten
- Anstehend zeigt die Wartungen nach Überfällig, Heute, Nächste 7 Tage und Demnächst, jeweils mit Knopf „Durchführen“ und dem Stand der Checklisten
- Jahresplan: je Plan eine Zeile mit allen erledigten, offenen und geplanten Terminen des Jahres
- Ein Wartungsplan kann mehrere Checklisten mit eigenem Takt haben (z. B. „bei jedem Termin“, „alle 2 Wochen“, „monatlich“); fällige Checklisten werden bei der Durchführung zu einer Liste zusammengeführt
- Neuer Plan-Editor auf eigener Seite: Intervall frei wählbar („alle N Tage/Wochen/Monate/Jahre“), Vorlauf in Tagen, Vorschau der nächsten Termine und „zuletzt abgefragt“ je Checkliste
- Foto je Checklistenpunkt direkt im Abschluss-Assistenten – in der App, am Handy und am Leitstand
- Das Wartungsprotokoll (PDF) liegt jetzt auch am Auftrag und in der Liste „Erledigt“

### Geändert
- Der Wartungsauftrag ist schlanker: ein Knopf „Wartung durchführen“ öffnet den Assistenten, darunter das Ergebnis je Checkliste mit Werten, Fotos und Protokoll
- Bestehende Pläne, Checklisten und offene Aufträge wurden übernommen; Checklistenpunkte mit eigenem Intervall wurden zu eigenen Checklisten mit diesem Takt
- Leitstand: Wartungen erscheinen ab „Fälligkeit minus Vorlauf“ des Plans
- Ruhende Pläne haben keinen offenen Auftrag mehr; beim Aktivieren wird er wieder angelegt

### Behoben
- Ein beschädigtes Foto lässt das Fertigmelden nicht mehr scheitern – es fehlt dann nur im Protokoll
- Verlaufseinträge aus der Wartungsausführung erscheinen jetzt im Verlauf des Auftrags

## [0.32.1] – 2026-10-06

### Behoben
- Fertigmelden ging in der App nicht für Mitarbeitende ohne die Rollenrechte „Wartung bearbeiten/abschließen“ (der Assistent brach mit „Keine Berechtigung“ ab): Wer zugewiesen, verantwortlich oder in der zugewiesenen Gruppe ist, darf jetzt fertig melden; Aufträge ohne Zuweisung darf jeder übernehmen (außer Betrachtern). Gilt auch für Tickets, Störungen und Aufgaben
- Leitstand: Bei täglichen und wöchentlichen Plänen erschien der Folgeauftrag sofort wieder als „Offen“, als wäre nicht abgeschlossen worden – die Tabelle blendet Wartungen jetzt aus, bis sie fällig sind (Knopf „Geplante Wartungen“ zeigt sie)

### Geändert
- Wartungsauftrag: Die eigene Zeiterfassung im Auftrag entfällt – die Arbeitszeit fragt der Abschluss-Assistent ab
- Abschluss-Assistent: Die Meldung „… abgeschlossen. Nächster Termin: …“ bleibt länger stehen

## [0.32.0] – 2026-10-06

### Neu
- Wartungspläne legen ihren Auftrag selbst an: Zu jedem aktiven Plan gibt es immer genau einen offenen Auftrag – nach dem Anlegen des Plans, nach jedem Abschluss oder Überspringen und stündlich für Pläne, denen einer fehlt
- Wartungsplan: „Nächster Termin nach Durchführung“ wählbar – ab Durchführung (Erledigt-Datum + Intervall) oder fester Rhythmus (Fälligkeit + Intervall); Monate, Quartale und Jahre werden kalendergenau gerechnet
- Automatische Rückmeldung nach jeder erledigten Wartung: Verantwortliche, Zugewiesene und Ersteller bekommen eine Chat-Nachricht mit Ergebnis, Abweichungen der Checkliste, Bemerkung, nächstem Termin und Link zum Protokoll
- Nach „Fertig“ zeigt der Abschluss-Assistent den nächsten Termin; im erledigten Auftrag führt ein Link zum Folgeauftrag
- Der Abschluss-Assistent schlägt bei Wartungen die geplante Dauer des Plans als Arbeitszeit vor
- Zeitstrahlen (Dashboard, Leitstand, Projekte): Erledigte erscheinen als ein Sammler „✓ Erledigt (Anzahl)“, offene und laufende als einzelne Balken; Klick auf den Sammler zeigt die Erledigten einzeln

### Geändert
- Wartungsauftrag: Die doppelte Erfassung von Maßnahmen und Ersatzteilen im Ausführungsformular entfällt – Material und Kommentar (als Maßnahme) fragt der Abschluss-Assistent ab
- Wartung: Der Knopf „Erzeugen“ heißt „Fehlende Aufträge anlegen“ und legt keine doppelten Aufträge mehr an
- Ändert man die nächste Fälligkeit eines Plans, zieht der noch nicht begonnene Auftrag mit

### Behoben
- „Aufträge erzeugen“ legte bei jedem Klick erneut Aufträge für alle fälligen Pläne an (Duplikate), und nach dem Abschluss konnte ein zweiter Auftrag für denselben Termin entstehen
- Am Leitstand verworfene Wartungen ließen den Plan ohne nächsten Termin
- Wartungsliste: Der Zähler „Aktuell“ zählt jetzt offene, laufende und wartende Aufträge

## [0.31.2] – 2026-10-06

### Behoben
- Leitstand: Nach dem Fertigmelden einer Wartung erschien sofort der nächste Auftrag des Wartungsplans mit gleichem Namen als „Offen“ – es sah aus, als wäre nicht abgeschlossen worden. Geplante Wartungen, die erst in mehr als 7 Tagen fällig sind, blendet die Tabelle jetzt aus (Knopf „Geplante Wartungen“ zeigt sie)
- Wartung: Der nächste Auftrag eines Plans fragt die Checkliste wieder ab – fällig ist ein Punkt, wenn sein Intervall bis zum Fälligkeitstag des Auftrags abgelaufen ist, nicht erst ab heute gerechnet

## [0.31.1] – 2026-10-06

### Behoben
- Leitstand: Wartungen (und andere Vorgänge) lassen sich per Karte wieder fertig melden, auch wenn die Rolle der Person kein Bearbeiten-Recht für diese Vorgangsart hat – bisher brach der Abschluss-Assistent mit „Keine Berechtigung“ ab

## [0.31.0] – 2026-10-06

### Neu
- Anlagen haben einen Reiter „HMI“: Bediengeräte per VNC direkt im Browser ansehen oder bedienen – ohne eigenes VNC-Programm, auch ohne Internet
- Drei Stufen über Berechtigungen: HMI ansehen, HMI bedienen und HMI-Verbindungen einrichten; je HMI lässt sich das Bedienen ganz sperren
- Jeder HMI-Zugriff wird mit Name, Zeit, Modus und Dauer protokolliert und ist unter „Letzte Zugriffe“ sichtbar
- Wartung fertig melden: Im Abschluss-Assistenten ist die Checkliste jetzt der erste Schritt – Punkt für Punkt, auch beim Fertigmelden per Karte am Leitstand; ohne ausgefüllte Pflichtpunkte kein Abschluss
- Beim Abschluss einer Wartung legt PDH das Wartungsprotokoll als PDF an der Anlage ab (Dokumente) – mit Firmenlogo, Datum, Ausführenden, Checkliste samt Bewertung und Fotos, Maßnahmen und Ersatzteilen
- Neuer Status „Wartet“ auch für Störungen, Wartungen und Aufgaben (bei Tickets bisher „Ausstehend“); wartende Vorgänge bleiben in allen Listen offen

### Geändert
- Leitstand: „Warten“ per Karte setzt den Vorgang jetzt wirklich auf „Wartet“ – sichtbar in allen Listen, nicht nur am Leitstand; bestehende Wartestellungen werden beim Update übernommen
- Leitstand: Nach „Geht noch weiter“ steht der Vorgang wieder auf „In Arbeit“ statt weiter „Wartet“ anzuzeigen
- Leitstand: Wer per Karte fertig meldet (Instandhaltung/IT), kann im Abschluss-Assistenten auch abschließen – der Knopf „Fertig“ ist nicht mehr gesperrt, wenn der Rolle das Abschluss-Recht fehlt

### Sicherheit
- Beim HMI-Fernzugriff bleibt das VNC-Passwort auf dem Server; im Modus „ansehen“ verwirft der Server Tastatur, Maus und Zwischenablage

## [0.30.0] – 2026-10-06

### Neu
- Leitstand: Wer ohne Anmeldung einen Vorgang oder eine Anlage öffnet (Info/Öffnen, Doppelklick im Zeitstrahl), scannt seine RFID-Karte und wird nur kurz angemeldet
- Der Kurzzugang endet bei Inaktivität nach der Override-Zeit, mit „Zurück zum Leitstand“, beim Schließen des Browsers oder sobald der Leitstand wieder aufgerufen wird

## [0.29.0] – 2026-10-06

### Neu
- Leitstand: Die Tabelle zeigt bei allen Vorgängen den Ersteller bzw. Melder (zwischen „Fällig“ und „Zuständig“)

### Geändert
- Leitstand: Jede zweite Tabellenzeile ist farblich abgesetzt, damit sich die Zeilen leichter lesen lassen
- Leitstand: Ein Klick auf eine Tabellenzeile klappt die Werkzeuge (Annehmen, Fertig, Verwerfen, Warten, Info) direkt unter der Zeile auf statt unterhalb des Zeitstrahls; erneuter Klick klappt sie zu

## [0.28.0] – 2026-10-06

### Neu
- Leitstand: Tabelle und Zeitstrahl haben je eine eigene Auswahl, was angezeigt wird – Störungen, Tickets, Wartung, Aufgaben, nur überfällige oder nur Vorgänge ohne Zuständigen

### Geändert
- Leitstand: Die Tabelle der offenen Vorgänge steht jetzt über dem Zeitstrahl

## [0.27.0] – 2026-10-06

### Neu
- Wartung abschließen: Die Checklistenpunkte werden Schritt für Schritt abgearbeitet – ein Punkt auf einmal mit Fortschritt, Zurück/Weiter und Übersicht am Ende
- Jeder Checklisten-Schritt wird beim „Weiter“ gespeichert; nach einer Unterbrechung geht es am offenen Punkt weiter
- Zu einem Wartungsauftrag lässt sich eine weitere Checklisten-Vorlage auswählen – auch bei Aufträgen ohne Wartungsplan

## [0.26.0] – 2026-10-05

### Neu
- Copilot in der Seitenleiste beantwortet Fragen zu euren Daten: Er sucht selbst in Störungen, Tickets, Aufgaben, Wartungen, Projekten, Anlagen, Ersatzteilen und Messwerten – nur mit den Rechten der fragenden Person, ohne etwas zu ändern und ohne Internet
- Copilot-Antworten enthalten anklickbare Links zu den gefundenen Vorgängen, Anlagen und Teilen; darunter steht, welche PDH-Daten benutzt wurden
- Drucker (Navigation → Drucker): Zebra ZT4xx, Dymo LabelWriter (über DYMO Connect am PC) und Netzwerkdrucker (IPP oder RAW 9100) einrichten, prüfen – mit Zustand, Papier, Farbband bzw. Toner – und einen Testdruck senden
- Etiketten-Druckansicht: „Direkt drucken“ schickt die Etiketten ohne Druckdialog an einen eingerichteten Drucker
- Jede Import- und Export-Verbindung hat eine eigene Seite mit Übersicht, Prüfungen, Zuordnungen, Vorlagen und Werkzeugen – erreichbar per Klick auf den Namen in der Liste
- „Jetzt prüfen“ auf der Verbindungsseite testet Einstellungen, Erreichbarkeit, TLS, Anmeldung, Abfragen, Zuordnungen und Hintergrund-Abrufe und zeigt jedes Ergebnis mit Grund
- Import-Verbindungen können mehrere benannte Abfragen haben (SQL, Web-Endpunkt, Modbus-Register, OPC-UA-Knoten, Excel-/CSV-Zeile), jede mit eigenem Intervall und Ergebnistabelle; Spalten lassen sich direkt einer Anlage zuordnen
- Eingebaute Abfrage-Vorlagen je Verbindungstyp sowie eigene Vorlagen, die Abfragen und Zuordnungen auf eine gleichartige Verbindung übertragen
- Anmeldeseite: „Passwort vergessen?“ schickt einen Link an die hinterlegte E-Mail-Adresse, mit dem man ein neues Passwort vergibt – er gilt eine Stunde und nur einmal
- Mein Konto → Konto & Dienste: eigenes Passwort ändern (mit dem aktuellen Passwort) bzw. ein erstes Passwort festlegen, wenn man sich bisher nur per Karte oder Microsoft anmeldet
- QR-Codes für jede Anlage und jedes IT-Asset: Scannen öffnet eine Infoseite fürs Handy mit allen offenen Störungen, Tickets, Aufträgen und Wartungen – antippen zum Bearbeiten – und Knöpfen zum Neuanlegen mit vorbelegter Anlage bzw. vorbelegtem Gerät
- QR-Etiketten für Anlagen und IT-Assets drucken – einzeln, für eine Anlage samt Unteranlagen oder für den ganzen Bestand, in allen Etikettenformaten und direkt auf eingerichtete Drucker
- Vorgänge können einem IT-Asset zugeordnet werden; das Gerät steht im Reiter Verknüpfungen
- Wer ohne Anmeldung einen QR-Code scannt, kommt nach der Anmeldung direkt auf die gescannte Seite
- Leitstand: „Fertig“ startet nach dem Scannen der RFID-Karte den geführten Abschluss-Assistenten (Material, Zeit, wer war dabei, Kommentar) im Namen der Person mit der Karte – statt nur eines Kommentarfelds

### Geändert
- Handbuch: neue Kapitel „Drucker“ und „Import, Export & Verbindungsseite“; die Kontexthilfe auf Import und Export zeigt jetzt das neue Kapitel

### Behoben
- Die Anmeldung mit RFID-Karte auf der Anmeldeseite leitete ohne bestehende Sitzung zum Leitstand um, statt anzumelden
- Kostenstelle: Auf der Anlagen-Detailseite, beim Anlegen von Anlagen und im Benutzerstamm war die Auswahl leer – Speichern löschte dort die hinterlegte Kostenstelle. Die Liste wird jetzt überall geladen
- Ticket-Liste: Den Status über die Auswahl in der Zeile zu ändern schlug fehl und ersetzte danach die ganze Zeile; jetzt wird der Status gespeichert und nur die Statusanzeige aktualisiert
- Wartungsauftrag bearbeiten: Speichern auf der Detailseite schlug fehl
- Anlage, Beteiligte und Gruppe an Tickets, Störungen, Wartungen, Aufgaben und Projekten ließen sich hinter manchen Proxys (Cloudflare, Nginx) nicht speichern
- Neu angelegte Wartungspläne trugen als Ersteller den ältesten Benutzer statt der Person, die sie angelegt hat

### Sicherheit
- Wartungspläne anlegen, bearbeiten, vormerken und „alle wiederherstellen“ war ohne Anmeldung möglich; diese Aktionen erfordern jetzt eine Anmeldung und beachten die Abteilungs-Sicht
- Die Karte für die Fertigmeldung am Leitstand gilt nur für den gewählten Vorgang und höchstens 20 Minuten; sie ist keine Anmeldung am Terminal
- Links zum Zurücksetzen des Passworts werden nur aus der eingestellten öffentlichen Adresse gebaut, sind nur als Prüfsumme gespeichert und pro Konto und Adresse begrenzt; die Seite verrät nicht, ob ein Konto existiert

## [0.25.0] – 2026-10-02

### Neu
- Navigation und rechte Seitenleiste lassen sich am Innenrand per Ziehen in der Breite ändern; der Browser merkt sich die Breite, Doppelklick stellt den Standard wieder her, mit der Tastatur über die Pfeiltasten

## [0.24.0] – 2026-10-02

### Neu
- Ersatzteile: Datenblatt und Benutzerhandbuch aus dem Internet holen – im Reiter Dokumente auf „Datenblatt & Handbuch suchen“. Gesucht wird zuerst beim Hersteller (mit Claude-Websuche, wenn ein Anthropic-Schlüssel hinterlegt ist, sonst über DuckDuckGo); angezeigt werden nur Adressen, hinter denen wirklich ein PDF liegt
- Übernommene Dokumente werden im PDH gespeichert und tragen das Etikett „Datenblatt“ oder „Benutzerhandbuch“, den Stand und einen Link zur Quelle; eine PDF-Adresse lässt sich auch direkt einfügen
- „Aktualisieren“ (je Dokument oder „Alle aktualisieren“) lädt die Dokumente erneut von der Quelle und ersetzt sie nur, wenn der Anbieter eine neue Fassung hat – vermerkt im Verlauf des Teils
- Server-Einstellungen → Copilot: „Verbindung testen“ zeigt, mit welchem Anthropic-Schlüssel der Server gerade läuft und welcher eingestellt ist (maskiert, mit Quelle), ob ein Neustart fehlt, ob eine Umgebungsvariable den Schlüssel aus der Datenbank verdeckt – und prüft kostenlos, ob Anthropic den Schlüssel annimmt und das Modell verfügbar ist

### Behoben
- Server-Einstellungen: Leere Einträge von außen (z. B. `PDH_COPILOT_ANTHROPICKEY=` in `.env.docker` aus dem Installationsskript) verdeckten den in der Datenbank gespeicherten Wert; sie zählen jetzt nicht mehr als gesetzt
- Copilot: Ein Anthropic-Schlüssel aus einer Umgebungs- bzw. .env-Datei mit Leerzeichen, Windows-Zeilenende oder Anführungszeichen wurde unverändert gesendet und von Anthropic mit „HTTP 401 – API key is invalid“ abgelehnt; diese Zeichen werden jetzt entfernt. Die Fehlermeldung bei 401 sagt genauer, wo der Schlüssel zu prüfen und einzutragen ist

## [0.23.0] – 2026-10-02

### Neu
- Mehrsprachigkeit, Stufe 3: Erstellungs-Assistent und Abschluss-Assistent sind übersetzt – alle Schritte, Hinweise, Schnellwahlen, Zusammenfassung und Prüfmeldungen, auch im Leitstand-Modus
- Rückmeldungen des Servers beim Abschließen (z. B. „Bitte die Arbeitszeit erfassen.“, „Ticket abgeschlossen.“) und beim Anlegen im Leitstand (Prüffehler, Verteilung an die Broker) kommen in der eingestellten Sprache

### Geändert
- Der Leitstand übernimmt die Sprache des Browsers bzw. der zuletzt gewählten Flagge und setzt sie auch für Datumsangaben im Assistenten

## [0.22.0] – 2026-10-02

### Neu
- Ersatzteil-Reservierung: Teile für Störungen, Tickets, Aufgaben und Wartungen werden reserviert und dabei sofort vom gewählten Lagerplatz abgebucht. Liegt dort nicht genug, wird abgelehnt und die freie Menge genannt
- Reservierte Mengen stehen in Klammern neben dem Bestand: in der Ersatzteilliste, beim Teil (Kopf, Kennzahl, je Lagerplatz), in der Seitenleiste und bei der Teilesuche im Abschluss-Assistenten
- Nicht benötigte Mengen lassen sich zurückbuchen, ganz oder teilweise, an der Position im Vorgang, im Abschluss-Assistenten oder beim Teil in der neuen Karte „Reservierungen“ (Reiter Lager & Bewegungen)
- Beim Abschluss wird die Reservierung zum Verbrauch des Vorgangs, ohne doppelte Abbuchung. Wird ein Vorgang verworfen, archiviert oder gelöscht, gehen offene Reservierungen automatisch an ihren Lagerplatz zurück
- Neue Bewegungsarten „Reservierung“ und „Rückbuchung Reservierung“ in der Bewegungsliste. Bei den Verknüpfungen eines Vorgangs stehen reservierte Teile als „reserviert“
- Zeitstrahlen (Dashboard, Leitstand, Projekte) zeigen den Zustand am Rand der Balken: laufend gelb, fällig rot, überfällig rot blinkend, nicht zugewiesen lila, beendet grün umrandet und ausgegraut; Legende unter jedem Zeitstrahl, Zustand auch im Tooltip
- Theming: neue Karte „Zeitstrahl“ unter Server-Einstellungen → Erscheinungsbild – Farbe je Zustand, Ausgrau-Farbe, Randstärke, Randhelligkeit, Balkenhöhe und ab wann „fällig“ gilt, mit Live-Vorschau
- Broker auch für Aufgaben und Wartungen: im Benutzerstamm „Broker für Aufgaben“ und „Broker für Wartungen“; im Leitstand angelegte Aufgaben und Wartungen gehen wie Tickets und Störungen an diese Broker
- Mehrsprachigkeit, Stufe 2: Dashboard und alle Dashboard-Widgets sind übersetzt (Begrüßung, Kennzahlen, Listen, Status, Schweregrad, Wochentage, Schnellaktionen, Widget-Katalog)

### Geändert
- Alle Wege zum Anlegen von Tickets, Störungen, Aufgaben und Wartungsaufträgen öffnen jetzt den Erstellungs-Assistenten: auch die Dashboard-Schnellaktionen „Störung melden“ und „Ticket anlegen“, das + bei den Aufgaben eines Projekts (Aufgabe gehört gleich zum Projekt) und Links mit `?create=`. Die alten Eingabeformulare der Listen sind entfernt; die Kostenstelle kommt wie bisher aus der Anlage
- Leitstand: Anlegen über denselben Assistenten im Leitstand-Modus – Art → Was? → Wo? → Wer meldet? → Wann? → Anlegen. Es wird dort nichts zugewiesen; der Vorgang geht an die Broker, und der Assistent zeigt, an wen
- „Ersatzteil vormerken“ heißt jetzt „Ersatzteil reservieren“. Bereits vorgemerkte Teile sind noch nicht abgebucht und werden wie bisher erst beim Abschluss gebucht
- Manuelle Buchungen können keine Reservierungsarten buchen; Reservierungen entstehen nur über Vorgänge

### Behoben
- Leitstand: In der Wartungsauswahl fehlte bei offenen Wartungen der Knopf „Start“ – alle wurden als „In Arbeit“ angezeigt, weil der angezeigte Status („Offen“) statt des Statuscodes verglichen wurde
- Copilot mit Anthropic-Schlüsseln ohne Workspace-Bindung brach mit „HTTP 400 – … must include the anthropic-workspace-id header“ ab. Neue Einstellung „Anthropic-Workspace-ID“ (Server-Einstellungen → Copilot, `PDH_COPILOT_ANTHROPICWORKSPACE`) sendet die ID mit; die Fehlermeldung verweist jetzt direkt darauf
- Dashboard-Kopfzeile: Das Datum zeigte immer „Mo“ und den englischen Monatsnamen; jetzt mit richtigem Wochentag in der eingestellten Sprache

## [0.21.0] – 2026-10-01

### Neu
- Erstellungs-Assistent im Stil des Abschluss-Assistenten: Tickets, Störungen, Aufgaben und Wartungsaufträge Schritt für Schritt anlegen (Art → Was? → Wo? → Wer? → Wann? → Anlegen), mit Gruppen-Zuweisung, Schnellwahl der Fälligkeit, ähnlichen gelösten Störungen schon beim Tippen und „Anlegen & nächster“; öffnet über Neue Zuweisung, Neu/Neue Aufgabe und in der Wartung über „Neuer Auftrag“
- Neue Zuweisung: Im Feld „Zugewiesen an“ lassen sich neben Personen jetzt auch Gruppen auswählen (Tickets, Aufgaben, Wartungen, Störungen)
- Mehrsprachigkeit (erste Stufe): Deutsch, Englisch, Rumänisch, Türkisch und Mazedonisch; Umschalten über eine Flagge in der Kopfzeile und auf der Anmeldeseite, Vorwahl im Benutzerstamm (Stammdaten → Sprache), sonst Browsersprache; übersetzt sind Navigation, Kopfzeile, Menüs, Seitenleiste, Anmeldung und Seitentitel, Datum/Uhrzeit folgen der Sprache – weitere Seiten folgen schrittweise und erscheinen bis dahin auf Deutsch
- Lernende Text-Vorschläge: In Titeln, Beschreibungen, Maßnahmen, Ursachen, Lösungen, Kommentaren, Schulungsinhalten und Checklisten-Freitext schlägt PDH beim Tippen ganze Formulierungen, das nächste Wort oder das Wortende vor – gelernt aus den gespeicherten Texten; übernommene Vorschläge rücken nach oben (Tab übernimmt)
- Störungen zeigen ähnliche gelöste Fälle mit Ähnlichkeit in Prozent auch ohne Copilot-Analyse
- Rechte je Abteilung: Anlagen bekommen eine Abteilung (Unteranlagen erben sie); Rollen mit Abteilung sehen nur Vorgänge ihrer Abteilung und der Unterabteilungen (Listen, Detailseiten, Bearbeiten, Dashboard-Kennzahlen, -Verlauf, -Listen und Zeitstrahl, Anlagen-Historie samt CSV, Leitstand bei Anmeldung und Schnittstelle) – plus Vorgänge ohne Anlage und alles, woran man beteiligt ist. Instandhaltung, IT, Office und GL sind als übergeordnet vorbelegt und sehen alles
- Abteilungen mit übergeordneter Abteilung (Hierarchie); das Organigramm zeigt den Abteilungsbaum mit Leitung, Mitarbeitenden und Rollen, Rollen zeigen ihre Abteilung
- Schulungs- und Qualifikationsmatrix: Katalog mit Wiederholungsintervall, Vorlauf und Verantwortlichem; Pflicht je Rolle, Abteilung, Gruppe oder Person; Matrix je Person (gültig, läuft bald ab, abgelaufen, fehlt, geplant) mit Filtern; eigener Stand unter „Meine Schulungen“ und im Benutzerstamm (Reiter Schulungen); Pflichtschulungen auch auf der Rollenseite
- Schulungsnachweise: je Termin ein eigener Nachweis mit Inhalt in Stichpunkten, Schulende/r und Teilnehmenden, die am Bildschirm unterschreiben; vollständig unterschrieben wird er archiviert und ist danach unveränderlich; Druckansicht; Wiedervorlage als leeres Formular für den nächsten Termin
- Bei Fälligkeit legt PDH automatisch einen Schulungsnachweis mit allen Fälligen an und benachrichtigt den/die Verantwortliche/n im Chat
- Vorgänge (Tickets, Störungen, Wartungspläne und -aufträge, Aufgaben, Projekte) lassen sich zusätzlich einer Gruppe zuweisen: Mitglieder sehen sie unter „Mir zugewiesen“, bekommen die Änderungshinweise, und die Gruppe steht bei den Beteiligten; Benutzerliste filtert nach Abteilung und Gruppe
- Personalstamm: Abteilungen als Stammdaten mit Leitung (statt Freitext; vorhandene Angaben werden übernommen, Umbenennen wirkt bei allen, Microsoft-Abgleich legt fehlende an) und Gruppen mit Mitgliedern, Abteilung und Leitung – neue Seite „Abteilungen & Gruppen“, Auswahl im Benutzerstamm
- Rollen lassen sich einer Abteilung zuordnen (Rollen & Rechte)
- Einheitlich zwei Zuständigkeiten in allen Modulen („Verantwortlich“ und „Zugewiesen“): neu bei Wartungsplänen (Verantwortlich), Projekten (Zugewiesen, inkl. Bearbeiten auf der Projektseite und Änderungshinweisen) und IT-Assets (Verantwortlich); Aufträge aus einem Wartungsplan übernehmen den Verantwortlichen des Plans
- Wartungs-Checklisten: Messwerte mit Einheit und einzeln aktivierbaren Vorgaben Soll, Min und Max; bei der Durchführung zeigt PDH sofort, ob der Wert im Bereich liegt, und fragt bei Abweichungen nach
- Wartungs-Checklisten: an jedem Punkt Bilder zur Darstellung (in der Vorlage) und Fotos zur Dokumentation (bei der Durchführung, am Handy direkt mit der Kamera)
- Wartungsauftrag: Checklisten-Protokoll mit allen erfassten Werten, Bewertung, wer/wann und Fotos
- Abschluss-Assistent: Der grüne Haken zum Fertigsetzen von Tickets, Störungen, Aufgaben und Wartungen führt Schritt für Schritt durch Material (vormerken oder „kein Material“), Zeit (laufender Timer wird gestoppt), „Wer war dabei?“, Kommentar und Ursache – am Ende „Fertig“ oder „Geht noch weiter“ (bleibt in Bearbeitung)
- Wer beim Abschluss als „dabei“ ausgewählt wird, bekommt denselben Zeitraum als gelben, unbestätigten Eintrag in die Zeiterfassung und einen Chat-Hinweis; bestätigt wird mit dem grünen Haken (Karte „Zu bestätigen“ in der Zeiterfassung)
- Core-Einstellungen: Abteilungen, deren Mitarbeitende im Assistenten vorgeschlagen werden (Standard: Instandhaltung, Elektro, Mechanik)

### Geändert
- Navigation: Einträge in einklappbaren Gruppen (Instandhaltung, Material & Anlagen, Personal, Verwaltung, Daten, Hilfe & Links); „Navigation anpassen“ erlaubt eigene Gruppen, Umbenennen und Verschieben per Ziehen – gespeichert am Benutzerkonto, „Standard“ stellt die Vorgabe wieder her; Gruppen sind standardmäßig zugeklappt, der Klappzustand bleibt im Browser, die Gruppe der geöffneten Seite ist immer offen
- Copilot spricht Claude jetzt über das offizielle Anthropic-SDK für Go (automatische Wiederholung bei Überlast, typisierte Fehler); dafür braucht der Build Go 1.24: Docker-Image `golang:1.24`, die Update-Skripte laden auf Servern mit älterem Go (ab 1.21, z. B. Ubuntu 24.04) die passende Version automatisch nach
- Copilot: Standardmodell für Anthropic ist jetzt claude-opus-5-5 (mit serverseitigem Ausweichmodell bei Ablehnungen); bereits eingetragene Modelle bleiben
- Copilot: ähnliche Fälle werden jetzt inhaltlich gesucht (Titel, Beschreibung, Symptome; Wortformen und Umlaute egal, seltene Fachbegriffe gewichtet; gleiche Anlage/Linie bevorzugt) statt einfach die zuletzt gelösten zu nehmen; die Analyse bekommt Ursachen, Lösungen, Maßnahmen und den Anlagenpfad mit, Ollama liefert erzwungen JSON, die Konfidenz wird auf 0–100 % begrenzt und Fehler der KI-Dienste werden klar gemeldet
- Notizzettel auf dem Dashboard ist jetzt immer direkt beschreibbar und speichert automatisch; der Umweg über „Dashboard anpassen“ → Einstellungen entfällt
- Zeitstrahl (Dashboard, Leitstand, Projekte) folgt jetzt dem Dunkelmodus statt hell zu bleiben
- Kopfzeile: Die Benutzer-Schaltfläche hat jetzt dieselbe Höhe, Schrift und Umrandung wie die übrigen Knöpfe
- Abschließen verlangt jetzt auch eine erfasste Arbeitszeit; Material und Kommentar waren schon Pflicht
- „Auswahl erledigen“ in den Listen von Tickets und Störungen öffnet den Assistenten
- Bei Wartungen mit fälligen Checklistenpunkten werden zuerst die Messwerte erfasst, dann geht es im Assistenten weiter
- Unbestätigte Zeiten zählen nicht in Wochen-/Monatssummen, Diagrammen, Export und im Dashboard-Widget „Meine Stunden“

### Behoben
- Copilot: Analyse und Chat lieferten mit aktuellen Claude-Modellen keine oder unbrauchbare Antworten – das Antwortlimit (1500 Tokens) wurde vom Denken aufgebraucht und es wurde der erste statt des Text-Blocks gelesen; jetzt genug Spielraum, nur Textblöcke, Ablehnungen und API-Fehler werden mit Grund angezeigt
- Copilot-Analyse lief unsichtbar im Hintergrund, Fehler gingen verloren; jetzt sichtbar mit Ergebnis bzw. genauer Fehlermeldung
- Copilot in der Seitenleiste funktionierte außerhalb von Störungen nicht und zeigte Antworten ungeschützt als HTML an
- Copilot: Die angezeigte Ähnlichkeit der Vergleichsfälle war ein fester Platzhalterwert (80/70/60 %)
- Dashboard-Widgets „Mir zugewiesen“ und „Meine Aufgaben“ konnten nicht laden (Abfrage auf eine nicht mehr vorhandene Spalte der Aufgaben)
- Wartungsplan bearbeiten: Die zugewiesene Person wurde bisher nicht gespeichert
- Wartungs-Checklisten: Pflichtpunkte werden beim Abschluss wirklich geprüft (Browser und Server); Messwerte mit Komma werden akzeptiert
- Wartungs-Checklisten: Bearbeiten eines Punkts löscht die Beschreibung nicht mehr
- Wartungsauftrag: Der Abschluss-Assistent öffnet sich nicht mehr von selbst beim Aufrufen eines Auftrags ohne fällige Checklistenpunkte
- Der grüne Haken „Archivieren“ auf den Detailseiten von Tickets und Störungen schloss Vorgänge ohne Maßnahme und ohne Material-Angabe ab; er ist durch den Abschluss-Assistenten ersetzt

## [0.20.0] – 2026-10-01

### Neu
- Dashboard-Widgets: Jeder Benutzer stellt sich sein Dashboard selbst zusammen – Widgets aus dem Katalog ins Raster ziehen, verschieben, Breite ändern, einstellen; gespeichert am Konto. 15 Widgets: Schnellaktionen, Eigene Links, Kennzahlen (offene Tickets, aktive Störungen, Wartung fällig, Nachbestellen, meine Aufgaben, meine Stunden, Verlauf 14 Tage), Listen (Mir zugewiesen, aktuelle Störungen, Wartungen nächste 7 Tage, Bestellliste) sowie Meine Schichten und Notizzettel. Widgets aktualisieren sich selbst und erscheinen nur mit passender Berechtigung
- Uhr in der Kopfleiste aller Seiten mit Wochentag, Datum und sekundengenauer Uhrzeit (Kalenderwoche als Hinweis); sie läuft mit der Uhr des PDH-Servers, damit alle Geräte dieselbe Zeit zeigen, und öffnet per Klick die Zeiterfassung. Auf dem Smartphone wird nur die Uhrzeit gezeigt, auf dem Tablet Wochentag und Uhrzeit

### Geändert
- Die feste Kennzahlenzeile auf dem Dashboard ist jetzt Teil der Widgets; ohne eigene Zusammenstellung zeigt das Dashboard dieselben Kennzahlen plus Schnellaktionen und „Mir zugewiesen“

## [0.19.0] – 2026-10-01

### Neu
- Terminal-Standort: Systembenutzern (Terminals) lässt sich in den Stammdaten ein Standort im Infrastruktur-Baum geben; beim Anlegen von Tickets, Störungen & Co. an diesem Terminal klappt die Infrastruktur-Auswahl bis dorthin auf und hebt ihn hervor – auch bei kurzer Anmeldung mit eigenem Konto
- Die Infrastruktur-Auswahl klappt beim Bearbeiten bis zur bereits gewählten Anlage auf und markiert die Auswahl

- Theme-Galerie: 57 bekannte Home-Assistant-Themes (Nordic, Caule Themes Pack, iOS Themes, Metro & Fluent) lassen sich unter „Erscheinungsbild“ mit einem Klick übernehmen oder direkt als Firmenstandard setzen – mit Vorschau für Hell und Dunkel
- Schriftart und Größe: Der Administrator legt Schrift (z. B. Inter, Roboto, Atkinson Hyperlegible) und Größe (70–160 %) als Firmenstandard fest
- Jeder Benutzer stellt im Benutzermenü unter „Darstellung“ Farbschema, Schriftart und Größe (−/+) ein; mit „Speichern“ gilt das an seinem Konto auf allen Geräten

- Bedienung per Smartphone und Tablet: Navigation als ausfahrbares Menü (☰), Chat/Suche/Hilfe als Leiste von rechts, kompakte Kopfzeile, einspaltige Formulare, seitlich wischbare Tabellen und größere Tippflächen
- Lange drücken ersetzt auf Touch-Geräten den Rechtsklick (Kontextmenüs, auch auf iPhone/iPad)
- Zeitbalken in der Zeiterfassung lassen sich auch mit Finger oder Stift verschieben
- PDH lässt sich wie eine App auf den Startbildschirm von Smartphone oder Tablet legen

### Geändert
- Auf Smartphone und Tablet öffnet sich die Chat-Leiste bei neuen Nachrichten nicht mehr von selbst (nur der Zähler)
- Das eigene Farbschema wird jetzt am Benutzerkonto statt nur im Browser gespeichert; eine bisher nur im Browser gewählte Farbe muss einmal neu gewählt und gespeichert werden
- Home-Assistant-Import: Dateien mit mehreren YAML-Dokumenten (---) werden vollständig gelesen, unsichtbare Rahmenfarben (transparent) durch passende ersetzt

### Behoben
- Die „…“-Menüs und das Benutzermenü hatten durch einen Fehler im Stylesheet keine Abstände; die Einträge standen teils nebeneinander

### Sicherheit
- Neue Berechtigung „Infrastruktur anlegen, bearbeiten & deaktivieren“: Den Anlagenbaum ändern dürfen nur noch Rollen mit dieser Berechtigung (anfangs Administratoren und Manager); bisher durfte das jeder angemeldete Benutzer

## [0.18.0] – 2026-10-01

### Neu
- Farbschemata: Unter „Server-Einstellungen → Erscheinungsbild“ legt der Administrator die Farben der Oberfläche für alle fest – sieben Vorlagen (PDH-Blau, Petrol, Industriegrün, Signalorange, Bordeaux, Violett, Anthrazit) oder eine eigene Firmenfarbe, die für Hell und Dunkel automatisch lesbar angepasst wird
- Themes aus Home Assistant übernehmen (z. B. Nordic): Theme-Datei hochladen oder einfügen – Akzent-, Hintergrund-, Karten-, Text- und Rahmenfarben werden übernommen, getrennt für Hell und Dunkel
- Jeder Benutzer kann im Benutzermenü (oben rechts auf den Namen) ein eigenes Farbschema wählen; der Administrator kann das abschalten

### Geändert
- Die Anmeldeseite zeigt das gewählte Farbschema

## [0.17.0] – 2026-09-30

### Neu
- Unter „Mein Konto“ lässt sich zusätzlich zum Geschäftskonto ein privates Microsoft-Konto (Outlook.com, Hotmail, Microsoft 365 Single/Family) verbinden – mit eigener Kalenderauswahl, Synchronisierung und Busy-Blockern im Schichtplan

### Geändert
- Kalenderauswahl, Synchronisierung und Trennen gelten jetzt getrennt je Microsoft-Konto; bestehende Verknüpfungen werden als Geschäftskonto übernommen

## [0.16.0] – 2026-09-30

### Neu
- Eigenes PDH-Symbol (Favicon) im Browser-Tab, in Lesezeichen und beim Ablegen auf dem Startbildschirm von Handy und Tablet; ein hochgeladenes App-Logo hat weiterhin Vorrang

## [0.15.0] – 2026-09-30

### Neu
- Handbuch in der Hilfe (bebildert, Kontexthilfe je Seite, eigene Bildschirmfotos)
- Datensicherung & Wiederherstellung mit Auswahl der Bestandteile, Zeitplänen, Upload/Download und automatischer Sicherheitskopie vor jeder Wiederherstellung
- Automatische Vollsicherung vor jedem Update (vor den Datenbank-Änderungen)
- Löschvormerkung für Stammdaten: Sperren, Deaktivieren, Zum Löschen vormerken, Bereinigungslauf mit Chat-Bericht an alle Administratoren
- Systembenutzer „PDH-System“ mit Chat-Hinweisen bei Änderungen an Tickets, Störungen, Aufgaben, Projekten und Wartungen
- Kategorien (#Energie, #Optimierung, #Zufriedenheit, #Versuch, #Produktiv, #Efficio) für alle Module mit Listenfilter und Übersichtsseite
- Einrichtungsassistent für die Erstinstallation (Datenbank prüfen oder automatisch anlegen, ersten Administrator anlegen)
- Server-Einstellungen in der Oberfläche; Werte liegen in der Datenbank (Geheimnisse verschlüsselt), bestehende `.env` wird automatisch übernommen
- Ausführliches Server-Protokoll mit Filtern, Live-Ansicht und Download
- Erscheinungsbild: Anzeigename und Logos für App, Exporte (PDF/Excel) und Druck
- Versionierung: Versionsnummer in der Kopfzeile, Änderungsprotokoll im Handbuch (Kapitel „Versionen & Updates“), bei der Update-Prüfung Anzeige der neuen Version mit allen Änderungen; Versionsnummer auch in Sicherungen, Server-Protokoll und `/health`

### Geändert
- Buchungen auf gesperrte Ersatzteile und Lagerplätze werden von der Datenbank abgewiesen

### Sicherheit
- `POST /api/v1/users/register` ist nicht mehr öffentlich; die Admin-Rolle vergeben nur Administratoren

## [0.14.0] – 2026-09-29

### Neu
- Infrastrukturbezogene Historie und Kommentarverwaltung mit Filter und Suche
- Hersteller & Lieferanten: Stammdaten, Support-Hotline, Portale mit Einbettung, verschlüsselte Shop-Zugangsdaten, täglicher Bestellvorschlag
- Interner Chat im Teams-Stil (Seitenleiste, Teams und Kanäle)
- Reiter, Feldsätze und Listen für alle Module; Bildsuche im Internet für Ersatzteile; Etikettendruck mit QR-Code
- Broker-Verteilung nicht zugewiesener Meldungen aus dem Leitstand
- Benutzerstamm mit Reitern, privaten Daten, Nachweisen und Einzelrechten; Rücksprung zur vorherigen Seite

## [0.13.0] – 2026-09-28

### Neu
- Docker-Installation, Update-Prüfung und Update-Agent, Core-Einstellungen
- Leitstand (globales Dashboard) mit Zeitstrahl
- Microsoft-365-Anbindung, Benutzerverwaltung mit Organigramm
- Import/Export: MQTT (Broker, Sniffer, Zuordnung), OPC UA, Modbus, SQLite, MySQL, MS SQL, Excel, CSV, REST/Web
- Standard-Fälligkeiten für Tickets und Aufgaben

## [0.12.0] – 2026-07-31

### Neu
- Lagerort-Baum mit Bestand je Lagerort und Buchungs-Popup; Kostenstellen für Infrastruktur
- Wartungsausführung mit Checkliste, Maßnahmen, Ersatzteilen und Folgeaufträgen
- Aufgaben- und Projektmodul, Synchronisation Störung ↔ Ticket ↔ Aufgabe, Gantt-Zeitstrahl
- Zeiterfassung mit eigener Zeitachse, Schichtplanung per Klick
- Rollen- und Berechtigungsverwaltung, Auto-Logout, Systemnutzer-Override, Anmeldung per Benutzername oder RFID

## [0.11.0] – 2026-06-01

### Neu
- Mehrere Feldsätze und Auswahllisten für Ersatzteile, Lager in der Ersatzteil-Auswahl
- Checklisten-Vorlagen für Wartungspläne (mehrere je Plan)
- Einheitliche Symbol-Schaltflächen; Werkzeuge für Nextcloud-Betrieb

## [0.10.0] – 2026-05-20

### Neu
- Wiederverwendbare Widgets: Infrastruktur-Auswahlbaum, Aktionsschaltflächen, Design-Umschalter
- Datensatz-Galerie, Historie und Archiv

## [0.9.0] – 2026-05-17

### Neu
- Detailseiten, Upload (Galerie/Kamera/Dokument), Checklisten, Kontextmenü, IT-Assets

## [0.8.0] – 2026-05-17

### Neu
- Web-Oberfläche mit Templates, Anmeldung, Dashboard und HTMX

## [0.7.0]

### Neu
- Ersatzteillager: Verwaltung, Buchungen, Mindestbestand, Statistiken

## [0.6.0]

### Neu
- Wartungsplanung: Pläne, Aufträge, Intervalle, automatische Erzeugung

## [0.5.0]

### Neu
- Infrastruktur-Topologie: Baum, Verwaltung, Suche, Statistiken

## [0.4.0]

### Neu
- Zeiterfassung: Start/Stopp, Übersicht, Bezüge

## [0.3.0]

### Neu
- Schichtplanung: Modelle, Zuweisungen, Wochenplan

## [0.2.0]

### Neu
- Erste lauffähige Version: Programm, systemd-Dienst, Störungen mit Copilot, `.env`-Konfiguration
