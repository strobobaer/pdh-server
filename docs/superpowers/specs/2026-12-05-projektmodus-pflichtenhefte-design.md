# Projektmodus für Anlagen im Bau, Cybersecurity und Pflichtenhefte je Anlage – Entwurf

Stand 05.12.2026, Branch `feature/projektmodus` (ab `main` 0.82.108). Nur Entwurf, noch nichts gebaut.

## 1. Anlass und Ziel

Wunsch des Anwenders (wörtlich):

> „Was wir auf jeden Fall noch benötigen ist wie bei prüfpflichten und gefährdungsbeurteilungen,
> cybersecurity und Pflichtenhefte ebenso für Anlagen im Bau bzw Neuanschaffungen einen projektmode,
> welche Zugang zu der Anlage im Infrastruktur Baum nur den projektmitgliedern erteilt.“

Auf die Rückfrage „unsichtbar oder mit Vermerk ‚Im Bau‘?“: **„transparent mit watermark im bau“**.

Daraus (unser Verständnis, vom Anwender zu bestätigen) zwei Teile:

1. **Cybersecurity** und **Pflichtenhefte** als weitere Arten im Reiter „Prüfungen & GBU“ jeder Anlage –
   gepflegt, erinnert und nachgewiesen wie Prüfpflichten und Gefährdungsbeurteilungen.
2. **Projektmodus** für Anlagen im Bau und Neuanschaffungen: Die Anlage bleibt im Infrastruktur-Baum für alle
   sichtbar, für Nicht-Mitglieder aber **abgeblendet mit dem Wasserzeichen „Im Bau“**. Öffnen, Inhalte sehen und
   bearbeiten dürfen nur die **Mitglieder des Projekts**. Mit der **Übergabe in den Betrieb** endet der Modus.

Nicht-Ziele (dieses Pakets):
- Zugang für Externe ohne Benutzerkonto (Lieferanten-Monteure brauchen ein Konto und werden Mitglied).
- Pflichtenheft mit einzelnen Anforderungspunkten und Abnahme je Punkt (später, wenn gewünscht).
- Rechtskataster selbst (Punkt 43, eigenes Paket „Baum und Detail“ Paket 5); hier nur die Anschlussstelle.
- Eine Anlage ganz verbergen (vom Anwender abgelehnt: „transparent“).
- Anhänge unter `/uploads/` grundsätzlich hinter die Anmeldung legen (eigener offener Punkt, siehe 4.6).

## 2. Bestand

- **Prüfpflichten und GBU** (Migration 109, `internal/web/infra_obligations.go`): Tabelle `infra_obligations`
  (`kind` = `inspection` | `risk_assessment`, Titel, Grundlage als freier Text, Prüfer, Intervall in Monaten,
  0 = einmalig, zuletzt/nächste Fälligkeit, Vorlauf der Erinnerung, verantwortliche Person, Notiz) und
  `infra_obligation_log` (Durchführung mit Datum, Ergebnis „ohne/mit Mängeln“, Notiz). Reiter „Prüfungen & GBU“
  (`?tab=checks`, `web/templates/infra_detail.gohtml`), Überblick „fällig“ oben auf `/infrastructure`,
  Kalender (`calendar_board.go`, Widget „Mein Kalender“ `dashboard_widgets_calendar.go`), Planer
  (`planner_maint.go`), Schnellübersicht (`plant_watch.go`, überfällige Prüfpflicht = gelb).
  Erinnerung alle 6 h über den PDH-System-Chat an die verantwortliche Person, ohne sie an die Administratoren
  (`runObligationReminders`). Handbuch: Kapitel `infrastructure`, Abschnitt `#obligations`.
- **Rechte** (Migration 125): `infrastructure.view`, `infrastructure.edit`, `infrastructure.obligations`
  (pflegen und erledigen; `infrastructure.edit` schließt es ein), Bereichsadministrator `infrastructure.admin`
  (Migration 147). **Befunde im Bestand:** Die drei Schreibwege der Prüfpflichten prüfen `hasPerm` statt
  `hasPermRec` (Abteilung zählt nicht); Löschen geht mit `infrastructure.obligations` statt mit dem
  Bereichsadministrator; Kalender und Planer zeigen Prüfpflichten aller Abteilungen; Einträge haben keine Anhänge.
- **Infrastruktur:** Baum `/infrastructure` und Detail `/infrastructure/{id}` prüfen nur `canViewInfra`
  (Recht irgendwo) – jede Anlage ist heute für alle mit Ansichtsrecht sichtbar, die Abteilung grenzt nur
  Bearbeiten und Vorgänge ein (`infrastructure_department`, Migration 087; `hasPermRec`, `scopeCond` in
  `dept_scope.go`). Baum im neuen Rahmen: `tree_frame.go` (`assembleTree`), `work_tree.go`, `stock_tree.go`,
  `pdh-tree.js`. QR-Infoseite `/a/{id}` (`asset_info.go`), Strg+K (`palette.go`), App-Anlagenliste
  (`app_assets.go`), Schnittstelle `GET /api/v1/infrastructure[/tree|/search|/{id}]` (Paket
  `internal/core/infrastructure`, nur Anmeldung, kein Recht).
- **Projekte** (Migration 038, `projects_handler.go`, `view_rights.go`): Projekt mit Verantwortlicher Person,
  zugewiesener Person (083), Gruppe (085) und **einer** Anlage (`projects.infrastructure_id`, Karte „Anlage“,
  `POST /projects/{id}/infrastructure`). Es gibt **keine Mitgliederliste**; „beteiligt“ heißt: angelegt,
  verantwortlich, zugewiesen oder in der Gruppe (`scopeTables["project"]`). Rechte `projects.view`,
  `projects.edit`, `projects.admin`.
- **Anhänge** liegen unter `/uploads/` ohne Rechteprüfung (`uploads.go`; offener Vorschlag „Anhänge nur mit
  Anmeldung“ aus 0.82.3).

## 3. Wege

### Teil 1 – Cybersecurity und Pflichtenhefte

**1a. Eigene Tabellen je Art** (`infra_cyber`, `infra_specs`). Vorteil: passende Spalten je Art. Nachteil: Reiter,
Erinnerung, Kalender, Planer, Schnellübersicht und Handbuch je Art doppelt; der Überblick „fällig“ muss drei
Quellen vereinen.

**1b. Neue gemeinsame Tabelle „Nachweis“ mit Art**, Prüfpflichten werden dorthin umgezogen. Vorteil: sauberer
Neuanfang. Nachteil: Umzug der Bestandsdaten und aller Abfragen (Kalender, Planer, Schnellübersicht, Statistik),
Risiko ohne Nutzen für den Anwender.

**1c. Prüfpflichten um zwei Arten erweitern** (`cybersecurity`, `specification`) plus wenige allgemeine Spalten
(Status, Fassung, Lieferant, Art-Angaben als JSON) und Anhänge. Vorteil: Erinnerung, Fälligkeit, Nachweise,
Kalender, Planer und Schnellübersicht gelten sofort; das Rechtskataster hängt später an **einem** Feld
„Grundlage“ (so schon in Checkliste F vorgesehen, dort auch „Abnahme als eigene Art“). Nachteil: Ein Pflichtenheft
ist eher ein Dokument mit Status als eine wiederkehrende Pflicht – das deckt Intervall 0 („einmalig“) plus Status ab.

**Empfehlung: 1c.**

### Teil 2 – Projektmodus

**2a. Kennzeichen an der Anlage + Mitglieder aus dem verknüpften Projekt.** Die Anlage zeigt auf ein Projekt;
Mitglieder sind die Beteiligten des Projekts plus eine neue Mitgliederliste am Projekt. Vorteil: Das Projekt ist
der natürliche Ort für Team, Termine und Aufgaben eines Baus; eine Liste für alle Anlagen des Projekts; Ende des
Projekts und Übergabe gehören zusammen. Nachteil: neue Mitgliederliste an Projekten nötig.

**2b. Eigene Mitgliederliste an der Anlage.** Vorteil: unabhängig von Projekten. Nachteil: Bei fünf Anlagen eines
Neubaus fünfmal pflegen; Projekt und Anlage laufen auseinander; der Wunsch spricht ausdrücklich von
„Projektmitgliedern“.

**2c. Abbildung über Abteilungsrechte** (je Bau eine Abteilung, die Anlage hängt daran). Vorteil: kein neues
Prüfwerk. Nachteil: Erfüllt den Wunsch nicht – Rollen mit Recht „überall“ (Instandhaltung, IT, Leitung) sehen
weiter alles; Rechte hängen an Rollen, nicht an Personen (je Mitglied eine Einzelberechtigung); der Baum ist
heute gar nicht nach Abteilung gefiltert.

**Empfehlung: 2a.**

## 4. Festlegungen der empfohlenen Lösung

### 4.1 Datenmodell (Migrationen ab 254; 253 ist in einem offenen Branch vergeben – beim Merge neu prüfen)

**Migration 254 `infra_obligation_kinds` (Teil 1):**
- `infra_obligations.kind` erlaubt zusätzlich `cybersecurity` und `specification` (CHECK neu setzen).
- Neue Spalten: `status VARCHAR(20) NOT NULL DEFAULT ''` (Pflichtenheft: `draft` Entwurf, `released` freigegeben,
  `accepted` abgenommen, `superseded` ersetzt; andere Arten leer), `version VARCHAR(40) NOT NULL DEFAULT ''`,
  `partner_id UUID REFERENCES business_partners(id) ON DELETE SET NULL` (Lieferant bzw. Ersteller),
  `details JSONB NOT NULL DEFAULT '{}'` (Angaben je Art, Felder im Code festgelegt, siehe 4.5),
  `released_by UUID`, `released_at TIMESTAMPTZ`.
- Anhänge über die vorhandene Tabelle `attachments` mit `ref_type` `obligation` (Eintrag, z. B. das Pflichtenheft
  als PDF) und `obligation_log` (Nachweis, z. B. Prüfbericht) – gilt auch für die alten Arten.
- Kennungen neuer Zeilen mit `pdh_uuid_v7()`.

**Migration 255 `infra_construction` (Teil 2):**
- `infrastructure.construction_project_id UUID REFERENCES projects(id) ON DELETE RESTRICT` (gesetzt = im Bau),
  `construction_since TIMESTAMPTZ`, `construction_by UUID REFERENCES users(id) ON DELETE SET NULL`.
  Ein Projekt mit Anlagen im Bau kann nicht gelöscht werden.
- Neue Tabelle `project_members (project_id, user_id, added_by, added_at, PRIMARY KEY (project_id, user_id))`,
  beide mit `ON DELETE CASCADE`.
- Sicht `project_people (project_id, user_id)`: Mitgliederliste ∪ verantwortlich ∪ zugewiesen ∪ angelegt ∪
  Mitglieder der zugewiesenen Gruppe (wie „beteiligt“ heute).
- Sicht `infrastructure_construction (infrastructure_id, project_id, root_id)`: rekursiv wie
  `infrastructure_department` – eine Anlage ist im Bau, wenn sie selbst oder ein Vorfahr ein Projekt trägt
  (nächster gewinnt, Tiefe ≤ 50).
- Regel (Auslöser): Unter einer Anlage im Bau darf keine Unteranlage ein **anderes** Projekt tragen.
- Historie: `infrastructure.construction_*` in der Anlagen-Historie, Mitglieder in der Projekt-Historie.

### 4.2 Rechte

| Recht | Bedeutung | Kategorie | Per Migration an |
|---|---|---|---|
| `infrastructure.cyber` | Cybersecurity-Einträge ansehen und pflegen | Infrastruktur & Anlagen | Rollen mit `infrastructure.edit` und Rollen mit `it.edit` (gleiche Abteilungsebene wie dort) – Frage 6 |
| `infrastructure.construction` | Projektmodus ein- und ausschalten, Anlage in Betrieb übergeben | Infrastruktur & Anlagen | Rollen mit `infrastructure.edit` (gleiche Abteilungsebene) |
| `infrastructure.construction_view` | Anlagen im Bau ohne Mitgliedschaft einsehen (nur ansehen) | Infrastruktur & Anlagen | Rolle `admin` – Frage 1 |

Meine Festlegungen dazu:
- Pflichtenhefte anlegen, ändern, Nachweise erfassen: `infrastructure.obligations` (wie bisher). **Freigeben**
  und **als abgenommen setzen**: `infrastructure.edit` an der Anlage.
- Alle Schreibwege der Reiter-Einträge prüfen künftig `hasPermRec(…, "infrastructure", id)` (Befund aus 2).
  **Endgültig löschen** eines Eintrags nur noch `infrastructure.admin` (AGENTS-Regel; Änderung am Bestand, steht
  im Änderungsprotokoll unter „Sicherheit“).
- `infrastructure.admin` schließt die drei neuen Rechte ein (Bereichsadministrator, `rbac.AreaAdminKey`).
- Mitglieder hinzufügen und entfernen: `projects.edit` am Projekt **und** selbst Mitglied (oder
  `infrastructure.construction_view`) – Zugang nur weitergeben, den man selbst hat.
- Mitgliedschaft ist eine **zusätzliche Bedingung**: Mitglieder brauchen weiter die üblichen Rechte
  (z. B. `faults.edit`). Für Mitglieder gilt die Anlage beim **Ansehen** als „beteiligt“, auch außerhalb ihrer
  Abteilung; Bearbeiten über Abteilungsgrenzen hinweg ist Frage 2.

### 4.3 Projektmodus genau

**Einschalten.** Beim Anlegen einer Anlage Haken „Anlage im Bau (Projektmodus)“ mit Auswahl des Projekts oder
„Neues Projekt anlegen“; bei einer bestehenden Anlage im Menüband (Gruppe „Projekt“) bzw. klassisch in der Karte
„Projektmodus“ im Reiter Stammdaten. Recht: `infrastructure.construction` an der Anlage und `projects.edit` am
Projekt. Die Nachfrage nennt, was für Nicht-Mitglieder verschwindet („12 offene Vorgänge, 3 Prüfpflichten,
2 Messwerte“) und listet Personen, die an diesen Vorgängen beteiligt, aber keine Mitglieder sind – mit Haken
„als Mitglied aufnehmen“. Wer einschaltet, wird Mitglied. Die Anlage zeigt danach auf das Projekt; das Projekt
zeigt eine Karte „Anlagen im Bau“. Hat das Projekt noch keine Anlage (`projects.infrastructure_id`), wird diese
gesetzt; ein Projekt kann aber mehrere Anlagen im Bau haben (z. B. ganze Linie samt Nebenanlagen).

**Unteranlagen** erben den Modus (auch später angelegte oder hineingezogene). Herausziehen einer Unteranlage
aus dem Bau braucht `infrastructure.construction` an ihr. Anlegen unter einer Anlage im Bau nur für Mitglieder.

**Ausschalten = Übergabe in den Betrieb.** Taste „In Betrieb übergeben“ (Recht `infrastructure.construction`,
dazu Mitglied). Ein kurzer Assistent zeigt eine Prüfliste: Pflichtenheft abgenommen?, Gefährdungsbeurteilung
vorhanden?, Prüfung vor Inbetriebnahme (BetrSichV §14) erfasst?, Cybersecurity-Bewertung vorhanden?, offene
Vorgänge der Bauphase. Offene Punkte warnen (Frage 5). Danach: Kennzeichen weg, `installed_at` (Inbetriebnahme)
= Übergabetag, falls leer; Historie; Hinweis im System-Chat an die Anlagenverantwortliche Person; Angebot,
das Projekt abzuschließen. Für einen späteren **Umbau** lässt sich der Modus wieder einschalten.

**Wer ist Mitglied:** siehe Sicht `project_people`. Administratoren nur über `infrastructure.construction_view`
(nur ansehen) oder als Mitglied.

**Was Nicht-Mitglieder sehen** (mit ihren sonstigen Rechten, ohne `infrastructure.construction_view`):

| Weg | Verhalten |
|---|---|
| Infrastruktur-Baum (klassisch und neuer Rahmen, auch Baum bei Vorgängen und Lager) | Zeile sichtbar: Name und Typ, abgeblendet, Wasserzeichen „Im Bau“. Keine Zahl offener Vorgänge, keine Blätter. Unteranlagen nicht aufklappbar (Frage 3) |
| Detailseite `/infrastructure/{id}` samt aller Reiter (Stammdaten, Prüfungen, Historie, Kommentare, Feldsätze, HMI, ESPPDH, Bauteile, Meldetexte, Rüsttasten, Arbeitszeiten, Vorgänge) | Hinweisseite statt Inhalt: Name, Pfad, „Im Bau“, Projekt (Name nur mit Sicht auf das Projekt), Projektleitung als Ansprechperson. Fragmente und Exporte (`history.csv`, Etiketten) 403 |
| QR-Infoseite `/a/{id}` | dieselbe Hinweisseite, keine Knöpfe zum Neuanlegen |
| Strg+K | Treffer mit Schild „Im Bau“, führt zur Hinweisseite; keine Vorgänge aus dem Teilbaum |
| Anlagen-Auswahl in Formularen (Ticket, Störung, Wartung, Zuordnung …) | Eintrag ausgegraut „Im Bau“, nicht wählbar; der Server lehnt ab |
| Vorgänge an der Anlage (Störungen, Tickets, Aufgaben, Wartung, Rüstzeiten, Stillstände) | in Listen, Board, Kalender, Planer, Startseiten-Widgets und Zählern nicht enthalten; direkte Adresse 403 mit Hinweis „Anlage im Bau“ – auch für bisher Beteiligte |
| Prüfpflichten, GBU, Cybersecurity, Pflichtenhefte | nur Mitglieder; Überblick „fällig“, Kalender, Planer, Mein Kalender ohne diese Einträge |
| Lager | Teil bleibt sichtbar (eigene Lagerort-Sicht); Anlage am Teil und in Lagerbewegungen als „Anlage im Bau“ ohne Verweis; Merkliste/Reservierungen der Anlage nur Mitglieder |
| Messwerte, Import-Zuordnungen, berechnete Werte, Energie-Messstellen | Werte laufen weiter (Inbetriebnahme); Anzeige und Anlegen nur Mitglieder; in Zuordnungslisten Zeile „Anlage im Bau“ ohne Wert |
| Alarme und Benachrichtigungen (Störungsmeldung, Push, MQTT-Alarme, Erinnerungen) | nur an Mitglieder; ist die verantwortliche Person kein Mitglied, an die Projektleitung |
| Anlagen-Schnellübersicht | Kasten grau „Im Bau“, keine Ampel |
| Leitstand (auch ohne Anmeldung) | Anlage grau „Im Bau“, keine Vorgänge, keine Werte |
| Anlagenterminal einer Anlage im Bau | zeigt „Im Bau“; Funktionen nur nach Karten-Anmeldung eines Mitglieds. Kiosk-Terminals: Anlage nicht wählbar |
| PDH-App (`/api/app/v1`) | Anlagenliste mit Kennzeichen `construction: true`, ohne Vorgänge; Störung melden und Schritte ohne Verbindung an dieser Anlage werden abgelehnt (Text „Anlage im Bau – nur für Projektmitglieder“) |
| Schnittstelle `/api/v1` | Baum/Liste/Suche: Kennung, Name, Elternknoten, Typ, `under_construction: true`; Einzelabruf, Unterobjekte und Schreiben 403. Systembenutzer (Fremdprogramme) sind keine Mitglieder |
| Copilot und KI-Zugang (MCP) | arbeiten mit den Rechten der Person: `asset_tree` nennt die Anlage mit „im Bau“, `asset_overview` und alle Werkzeuge mit Daten der Anlage lehnen ab |
| Abgleich mit Fremdsystemen | legt Vorgänge an Anlagen im Bau weiter an (das Fremdsystem kennt die Anlage); sichtbar nur für Mitglieder |
| Statistik und Kennzahlen | Anlagen im Bau zählen für niemanden in Werks-Kennzahlen (Inbetriebnahme verfälscht sie); Mitglieder sehen sie an der Anlage |
| Anhänge | über die Seiten nur für Mitglieder; Bestand: Dateien unter `/uploads/` sind mit bekannter Adresse ohne Prüfung abrufbar (siehe 4.6) |

**Wartungspläne** an einer Anlage im Bau ruhen: Es entstehen keine Aufträge bis zur Übergabe; der Übergabe-Assistent
bietet „Jahresplan erzeugen“ an (Frage 4).

**Zuweisen an Nicht-Mitglieder:** Die Auswahl warnt „kein Projektmitglied – aufnehmen?“; ohne Aufnahme wird
nicht zugewiesen.

### 4.4 Umsetzung der Sperre (meine Festlegung)

- Eine Stelle entscheidet: `h.constructionSight(r)` liefert je Anfrage die **gesperrten Anlagen-Kennungen** dieser
  Person (Anlagen im Bau minus die Projekte, in denen sie Mitglied ist; leer mit `infrastructure.construction_view`).
  Zwischenspeicher je Server 30 s, verworfen bei jeder Änderung an Modus oder Mitgliedern (Muster wie
  `session_revoke.go`). Es gibt nur wenige Bauprojekte – die Menge ist klein.
- SQL-Listen bekommen **immer** (auch ohne Abteilungseinschränkung) die Bedingung
  `r.infrastructure_id IS NULL OR r.infrastructure_id <> ALL($gesperrt)`. Dafür wird `scopeSQL` zu
  `sightSQL(scope, gesperrt, …)` erweitert, damit kein Weg sie vergisst.
- `hasPermRec`, `canViewRec`, `recordInvolved` und die Rechte-Regeln (`perm_gate.go`) prüfen für `infrastructure`
  und jeden Datensatz mit Anlage zusätzlich die Sperre – Lesen wie Schreiben. Bei einem Datenbankfehler gilt
  **gesperrt** (nie offen).
- Pakete ohne Zugriff auf den Web-Handler (`internal/core/infrastructure`, `projects`, `inventory`, App,
  Schnittstelle) bekommen eine eingehängte Prüfung wie `projects.Handler.AssetAllowed` (in `cmd/server/main.go`).
- Spiegelserver: Lesen nach denselben Regeln; Ein/Aus und Mitglieder nur am aktiven Server.

### 4.5 Darstellung (Fiori und Fluent, hell und dunkel, nur Werte aus `tokens.css`)

```text
Baum (Nicht-Mitglied):
  ▸ Halle 3
      Presse 7                                   ● 2
      Linie 4 (neu) ··················· ⟋ IM BAU ⟋     ← Zeile mit 45 % Deckkraft, Schrift --muted,
                                                         Schild schräg (-8°), --fs-xs, gestrichelter Rand --border
Baum (Mitglied):
      Linie 4 (neu)                     [Im Bau]  ● 3   ← volle Deckkraft, Schild --warn-soft / --warn

Hinweisseite:
  ┌──────────────────────────────────────────────┐
  │   Halle 3 › Linie 4 (neu)        I M  B A U   │  ← großes Wasserzeichen diagonal, Deckkraft ~8 %, --text
  │   Diese Anlage ist im Bau.                    │
  │   Zugang haben nur die Mitglieder des          │
  │   Projekts „Neubau Linie 4“.                  │
  │   Ansprechperson: Projektleitung (Name)        │
  └──────────────────────────────────────────────┘
```

Mitglieder sehen die Detailseite vollständig mit einem Streifen „Im Bau – Projekt … · n Mitglieder“ oben (nicht
abgeblendet). Bildschirmleser: `aria-label="… – im Bau, kein Zugang"`; das Wasserzeichen ist rein dekorativ
(`aria-hidden`). Neuer Rahmen: Menüband der Anlage, Gruppe **Projekt** mit „Projektmodus“, „Mitglieder“,
„In Betrieb übergeben“ (ohne Recht ausgegraut mit Grund). Klassisch: Karte im Reiter Stammdaten.

**Teil 1 im Reiter** – umbenannt in **„Prüfungen & Nachweise“** mit vier Abschnitten (Prüfpflichten,
Gefährdungsbeurteilungen, Cybersecurity, Pflichtenhefte). Angaben je Art (`details`):
- **Cybersecurity:** Grundlage (z. B. IEC 62443, NIS-2, Maschinenverordnung (EU) 2023/1230 Anhang III, Cyber
  Resilience Act), Schutzbedarf (normal/hoch/sehr hoch), Fernzugang (keiner/VPN/Hersteller-Portal/anderer, mit
  Beschreibung), Netz/VLAN (Auswahl aus der Seite „Netzwerk“), Firmware-/Patchstand, nächste Überprüfung
  (Intervall wie gewohnt). Nachweis = Überprüfung mit Ergebnis „ohne/mit Mängeln“.
- **Pflichtenheft:** Art (Lastenheft/Pflichtenheft), Fassung, Lieferant, Status mit Freigabe (wer, wann),
  Dokument als Anhang, Grundlage (z. B. VDI 2519), Intervall 0 = einmalig. Eine neue Fassung setzt die alte auf
  „ersetzt“.
- Erinnerung, Fälligkeit, Kalender, Planer, Schnellübersicht wie bei den Prüfpflichten; Cybersecurity-Einträge
  erscheinen dort nur mit `infrastructure.cyber`. Pflichtenhefte ohne Termin erinnern nicht; im Status „Entwurf“
  länger als 30 Tage erscheinen sie im Überblick als „offen“.
- Feld „Grundlage“ bleibt freier Text mit Vorschlägen; mit dem Rechtskataster wird daraus eine Auswahl
  (`legal_ref_id`, eigenes Paket).

### 4.6 Bekannte Grenze Anhänge

`/uploads/` prüft heute keine Rechte. Für Anlagen im Bau (Pflichtenhefte sind oft vertraulich) liefert dieses Paket
neue Anhänge der Reiter-Einträge über einen geprüften Weg `GET /attachments/{id}` aus; ältere Dateien bleiben über
ihre Adresse erreichbar. Die grundsätzliche Lösung („Anhänge nur mit Anmeldung“) bleibt eigener Punkt.

### 4.7 Handbuch, Änderungsprotokoll, Übersetzungen

- Kapitel `infrastructure`: Abschnitt `#obligations` → „Prüfungen & Nachweise“ mit Cybersecurity und
  Pflichtenheft (So-geht's: „Pflichtenheft anlegen und freigeben“); neuer Abschnitt `#construction`
  „Anlagen im Bau (Projektmodus)“ mit drei So-geht's: einschalten, Mitglieder aufnehmen, in Betrieb übergeben.
- Projekte: „Projektmitglieder“. Administration: die drei neuen Rechte. Skizze in
  `widgets/help_figures.gohtml`: Baumzeile mit Wasserzeichen.
- Keine neue Seite, also kein neuer Eintrag in `helpChapterIDs`; `TestHelpChaptersMatch` mit neuem Abschnitt.
- `CHANGELOG.md` je Teilpaket (Neu, Sicherheit), Texte in `web/i18n/*.json`.

### 4.8 Tests und Wächter

- `TestObligationKindsComplete`: jede Art hat Beschriftung, Übersetzung, Abschnitt im Reiter und im Handbuch.
- `TestObligationWritesUseRecordPerm`: alle Schreibwege der Reiter-Einträge prüfen mit `hasPermRec`.
- `TestConstructionSightCoverage` (Integration, Muster `dept_scope_integration_test.go`): Tabelle **aller** Wege aus
  4.3 – Nicht-Mitglied bekommt Hinweis/403/kein Treffer, Mitglied 200, `construction_view` nur lesend.
- Statischer Wächter `TestSightSQLEverywhere`: keine Listenabfrage mehr mit `scopeSQL` allein; jede Stelle mit
  `infrastructure_department` als Sicht nutzt `sightSQL` (Ausnahmeliste mit Begründung).
- `TestConstructionFailsClosed`: Datenbankfehler in der Sperre ⇒ gesperrt.
- Benachrichtigungen: Nicht-Mitglied bekommt keine Störungsmeldung, Erinnerung geht an die Projektleitung.
- Baum: Goldens des klassischen Rahmens bleiben für Anlagen ohne Projekt gleich; Zeile im Bau in beiden Stilen.
- Tempo: Störungsliste mit 10 000 Vorgängen und 5 Bauprojekten höchstens 5 ms langsamer.
- Browser: Baum, Hinweisseite, Reiter in Fiori/Fluent, hell/dunkel, 320–1366 px; Mitglied und Nicht-Mitglied.

## 5. Schnitt in Teilpakete (je nächste freie Korrekturversion, heute ab 0.82.109)

1. **A – Cybersecurity und Pflichtenhefte** (Migration 254, Recht `infrastructure.cyber`): zwei neue Arten,
   Status/Fassung/Freigabe, Anhänge an Einträgen und Nachweisen über den geprüften Weg, Reiter „Prüfungen &
   Nachweise“, Erinnerung/Kalender/Planer, Abteilungsprüfung der Schreibwege, Löschen nur Bereichsadministrator.
   Unabhängig von Teil 2, sofort nutzbar.
2. **B1 – Projektmodus: Grundlage und Weboberfläche** (Migration 255, Rechte `infrastructure.construction`,
   `infrastructure.construction_view`): Mitglieder am Projekt, Sperre (`constructionSight`, `sightSQL`,
   `hasPermRec`), Baum mit Wasserzeichen, Hinweisseite, QR, Strg+K, Auswahl, Listen, Kalender, Planer, Widgets,
   Benachrichtigungen. **Der Schalter zum Einschalten bleibt bis B2 verborgen** – sonst wäre die Anlage über
   Schnittstelle und App noch offen.
3. **B2 – Projektmodus: übrige Wege, Schalter frei**: `/api/v1`, App, Copilot/MCP, Leitstand, Terminals, Lager,
   Messwerte, Statistik, Abgleich; danach Einschalten für Anwender sichtbar.
4. **C – Übergabe und Komfort**: Übergabe-Assistent mit Prüfliste, Wartungspläne ruhen bis zur Übergabe, Menüband-
   Gruppe „Projekt“, Warnung beim Zuweisen an Nicht-Mitglieder, ggf. Art „Abnahme“ (Frage 7).

## 6. Offene Fragen an den Anwender

1. **Wer darf Anlagen im Bau ohne Mitgliedschaft ansehen?** Empfehlung: nur wer das neue Recht „Anlagen im Bau
   einsehen“ hat – per Migration nur die Rolle Administrator (der Bereichsadministrator Infrastruktur hat es
   ohnehin). Alternative: niemand, auch Administratoren müssen Mitglied werden. Ändert: wer das Recht per
   Migration bekommt.
2. **Dürfen Mitglieder aus anderen Abteilungen an der Anlage auch bearbeiten** (mit den Rechten ihrer Rolle),
   z. B. die Konstruktion an einer Anlage der Produktion? Empfehlung: ja, solange die Anlage im Bau ist. Ändert:
   ob die Mitgliedschaft die Abteilungsgrenze nur fürs Ansehen oder auch fürs Bearbeiten öffnet.
3. **Unteranlagen einer Anlage im Bau für Nicht-Mitglieder:** nur der oberste Knoten mit „Im Bau“ (Empfehlung –
   verrät nichts über den Aufbau) oder alle Unteranlagen ebenfalls abgeblendet sichtbar? Ändert: Baumaufbau und
   Strg+K.
4. **Wartungspläne an Anlagen im Bau ruhen bis zur Übergabe?** Empfehlung: ja, die Übergabe bietet „Jahresplan
   erzeugen“ an. Ändert: Planlauf und Übergabe-Assistent (Paket C).
5. **Übergabe bei offenen Punkten** (Pflichtenheft nicht abgenommen, Prüfung vor Inbetriebnahme fehlt):
   Empfehlung: warnen und mit Grund bestätigen lassen, nicht sperren. Ändert: Assistent und Historie.
6. **Cybersecurity:** Wer bekommt das Recht per Migration – Empfehlung: Rollen, die Anlagen bearbeiten, und die
   IT, Techniker nicht; und sehen Personen ohne Recht die Einträge gar nicht (Empfehlung) oder nur den Titel?
   Ändert: Migration und Anzeige im Reiter.
7. **„Abnahme“ als eigene Art** (BetrSichV §14, CE-Konformität; in Checkliste F schon vorgesehen) gleich mit
   Paket C? Empfehlung: ja, die Übergabe-Prüfliste stützt sich darauf. Ändert: eine weitere Art in Migration 254
   oder später.

Alles Übrige in Abschnitt 4 ist meine Festlegung und kann beim Bestätigen geändert werden.
