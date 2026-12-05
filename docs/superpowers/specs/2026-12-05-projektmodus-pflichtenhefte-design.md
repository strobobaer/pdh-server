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
  als PDF) und `obligation_log` (Nachweis, z. B. Prüfbericht) – gilt auch für die alten Arten. Hochladen, Abrufen
  und Löschen nur über eigene, geprüfte Wege an der Anlage (4.6); `/uploads/obligation*` liefert nichts aus.
- Die Art `acceptance` („Abnahme“) kommt mit Teil C in dessen eigener Migration (Entscheidung 7).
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
| `infrastructure.cyber` | Cybersecurity-Einträge ansehen und pflegen | Infrastruktur & Anlagen | Rollen mit `infrastructure.edit` und Rollen mit `it.edit` (gleiche Abteilungsebene wie dort) – Entscheidung 6 |
| `infrastructure.invest` | **Investitionen:** als Projektmitglied Anlagen im Bau auch aus anderen Abteilungen bearbeiten | Infrastruktur & Anlagen | Rolle `admin`, überall – Entscheidung 2 |
| `infrastructure.construction` | **Anlagen im Bau – Sonderrecht:** ohne Mitgliedschaft ansehen und bearbeiten, Projektmodus ein- und ausschalten (auch Übergabe), Mitglieder pflegen | Infrastruktur & Anlagen | Rolle `admin`, überall – Entscheidung 1 |

**Zwei Rechte, so wenige wie sinnvoll (meine Festlegung):** Die beiden Rechte wirken verschieden und gehören
nicht zusammen. „Investitionen“ ist an die Mitgliedschaft gebunden und hebt nur die **Abteilungsgrenze** auf; das
Sonderrecht hebt die **Sperre** auf (Durchgriff ohne Mitgliedschaft). Das **Schalten** des Projektmodus und das
**Pflegen der Mitglieder** gehören zum Sonderrecht, nicht zu „Investitionen“: Wer Zugang verteilt und Anlagen der
Sicht anderer entzieht, braucht den Durchgriff ohnehin, sonst könnte er sich aus einem verwaisten Projekt nicht
selbst helfen. Ein drittes Recht nur fürs Schalten wäre feiner, bringt aber keinen erkennbaren Nutzen. Einzige
Erleichterung: Die **Projektleitung** (verantwortliche Person des Projekts) pflegt die Mitglieder ihres Projekts
auch ohne Sonderrecht – das ist kein Recht, sondern ihre Rolle am Projekt.

**Sonderrecht und Fachrechte (meine Festlegung, Empfehlung des Koordinators):** Das Sonderrecht hebt nur die Sperre
auf; es ersetzt keine Fachrechte. Wer es hat, sieht und bearbeitet die Anlage im Bau so, als wäre sie nicht im Bau –
also im Rahmen seiner übrigen Rechte (`infrastructure.edit`, `faults.edit` …) und deren Abteilungsebene. Es gilt in
der Abteilung, für die es vergeben ist. Administratoren haben alle Fachrechte überall – damit „dürfen sie alles“.
Ein Admin-Durchgriff im Code gibt es nicht (Rechte kommen auch für `admin` aus `role_permissions`); deshalb bekommt
die Rolle Administrator beide Rechte per Migration, wie bei jedem neuen Recht.

**Migration (meine Festlegung):** beide Rechte nur an die Rolle Administrator (überall); weitere Rollen (z. B. Manager,
Anlagenverantwortliche, Projektleitungen für „Investitionen“) vergibt der Betreiber. Niemand wird ausgesperrt, weil
es die Funktion bisher nicht gab. Der Bereichsadministrator `infrastructure.admin` hat beide ohnehin
(`rbac.AreaAdminKey`).

Weitere Festlegungen:
- Pflichtenhefte anlegen, ändern, Nachweise erfassen: `infrastructure.obligations` (wie bisher). **Freigeben**
  und **als abgenommen setzen**: `infrastructure.edit` an der Anlage.
- Alle Schreibwege der Reiter-Einträge prüfen künftig `hasPermRec(…, "infrastructure", id)` (Befund aus 2).
  **Endgültig löschen** eines Eintrags nur noch `infrastructure.admin` (AGENTS-Regel; Änderung am Bestand, steht
  im Änderungsprotokoll unter „Sicherheit“).
- `infrastructure.admin` schließt alle drei neuen Rechte ein (Bereichsadministrator).
- **Wer was an einer Anlage im Bau darf:**
  - Mitglied **mit** „Investitionen“: Die Abteilungsgrenze gilt an der Anlage (samt Unteranlagen und Vorgängen)
    nicht – die Rechte der Rolle (z. B. `faults.edit`, `infrastructure.edit`) wirken dort, als läge die Anlage in der
    eigenen Abteilung. Technisch: Für diese Person liefert `recordDepartments` an der Anlage „keine Abteilung“
    (dann zählt ein Recht irgendwo, `HasPermissionInDepartment`).
  - Mitglied **ohne** „Investitionen“: sieht die Anlage und ihre Vorgänge (auch außerhalb der eigenen Abteilung, wie
    „beteiligt“); bearbeitet nur im Rahmen seiner übrigen Rechte und seiner Abteilung.
  - **Sonderrecht** ohne Mitgliedschaft: wie ein Mitglied ohne „Investitionen“, aber auch bearbeiten im Rahmen der
    übrigen Rechte; dazu Schalten und Mitglieder pflegen.
  - Alle anderen (auch mit Recht überall): nur ausgegraut mit „Im Bau“.
- Mitglieder hinzufügen und entfernen: Sonderrecht an der Anlage **oder** Projektleitung des Projekts. Jede
  Änderung steht in der Historie von Projekt und Anlage. Die Projektleitung kann sich nicht selbst entfernen.
- Verwaisen kann eine Anlage nicht: Wer das Sonderrecht hat (mindestens die Administratoren), kommt immer hinein.

### 4.3 Projektmodus genau

**Einschalten.** Beim Anlegen einer Anlage Haken „Anlage im Bau (Projektmodus)“ mit Auswahl des Projekts oder
„Neues Projekt anlegen“; bei einer bestehenden Anlage im Menüband (Gruppe „Projekt“) bzw. klassisch in der Karte
„Projektmodus“ im Reiter Stammdaten. Recht: Sonderrecht `infrastructure.construction` an der Anlage und Sicht auf
das Projekt (`projects.view` oder beteiligt). Die Nachfrage nennt, was für Nicht-Mitglieder verschwindet („12 offene Vorgänge, 3 Prüfpflichten,
2 Messwerte“) und listet Personen, die an diesen Vorgängen beteiligt, aber keine Mitglieder sind – mit Haken
„als Mitglied aufnehmen“. Wer einschaltet, wird Mitglied. Die Anlage zeigt danach auf das Projekt; das Projekt
zeigt eine Karte „Anlagen im Bau“. Hat das Projekt noch keine Anlage (`projects.infrastructure_id`), wird diese
gesetzt; ein Projekt kann aber mehrere Anlagen im Bau haben (z. B. ganze Linie samt Nebenanlagen).

**Unteranlagen** erben den Modus (auch später angelegte oder hineingezogene). Herausziehen einer Unteranlage
aus dem Bau braucht das Sonderrecht an ihr. Anlegen unter einer Anlage im Bau nur für Mitglieder und mit
Sonderrecht (jeweils mit `infrastructure.edit`).

**Ausschalten = Übergabe in den Betrieb.** Taste „In Betrieb übergeben“ (Sonderrecht an der Anlage). Ein kurzer Assistent zeigt eine
Prüfliste: Pflichtenheft abgenommen?, Gefährdungsbeurteilung vorhanden?, Abnahme / Prüfung vor Inbetriebnahme
(BetrSichV §14) erfasst?, Cybersecurity-Bewertung vorhanden?, offene Vorgänge der Bauphase. Offene Punkte
**warnen**; wer trotzdem übergibt, nennt einen Grund, der in der Historie steht – gesperrt wird nicht
(Entscheidung 5). Danach: Kennzeichen weg, `installed_at` (Inbetriebnahme)
= Übergabetag, falls leer; Historie; Hinweis im System-Chat an die Anlagenverantwortliche Person; Angebot,
das Projekt abzuschließen. Für einen späteren **Umbau** lässt sich der Modus wieder einschalten.

**Wer ist Mitglied:** siehe Sicht `project_people`. Durchgriff ohne Mitgliedschaft nur mit dem Sonderrecht (4.2).

**Was Nicht-Mitglieder ohne Sonderrecht sehen** (mit welchen übrigen Rechten auch immer):

| Weg | Verhalten |
|---|---|
| Infrastruktur-Baum (klassisch und neuer Rahmen, auch Baum bei Vorgängen und Lager) | Nur der **oberste** Knoten im Bau ist sichtbar: Name und Typ, ausgegraut, Wasserzeichen „Im Bau“. Unteranlagen verborgen und nicht aufklappbar, keine Zahl offener Vorgänge, keine Blätter (Entscheidung 3) |
| Detailseite `/infrastructure/{id}` samt aller Reiter (Stammdaten, Prüfungen, Historie, Kommentare, Feldsätze, HMI, ESPPDH, Bauteile, Meldetexte, Rüsttasten, Arbeitszeiten, Vorgänge) | Hinweisseite statt Inhalt: Name, Pfad, „Im Bau“, Projekt (Name nur mit Sicht auf das Projekt), Projektleitung als Ansprechperson. Eine Unteranlage im Bau führt zur Hinweisseite ihres obersten Knotens. Fragmente und Exporte (`history.csv`, Etiketten) 403 |
| QR-Infoseite `/a/{id}` | dieselbe Hinweisseite, keine Knöpfe zum Neuanlegen |
| Strg+K | nur der oberste Knoten als Treffer mit Schild „Im Bau“, führt zur Hinweisseite; keine Unteranlagen, keine Vorgänge aus dem Teilbaum |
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

**Wartungspläne** an einer Anlage im Bau ruhen: Es entstehen keine Aufträge und keine Jahresplan-Termine bis zur
Übergabe; der Übergabe-Assistent bietet „Jahresplan erzeugen“ an (Entscheidung 4).

**Zuweisen an Nicht-Mitglieder:** Die Auswahl warnt „kein Projektmitglied – aufnehmen?“; ohne Aufnahme wird
nicht zugewiesen.

### 4.4 Umsetzung der Sperre (meine Festlegung)

- Eine Stelle entscheidet: `h.constructionSight(r)` liefert je Anfrage die **gesperrten Anlagen-Kennungen** dieser
  Person (Anlagen im Bau minus die Projekte, in denen sie Mitglied ist, minus Anlagen in Abteilungen, in denen sie
  das Sonderrecht hat), dazu die Menge der Anlagen, an denen für sie die Abteilungsgrenze entfällt (Mitglied mit
  `infrastructure.invest`).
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
  Beschreibung), Netz/VLAN (Text; eine Auswahl aus der Seite „Netzwerk“ ist ein späterer Schritt),
  Firmware-/Patchstand, nächste Überprüfung (Intervall wie gewohnt). Nachweis = Überprüfung mit Ergebnis
  „ohne/mit Mängeln“.
- **Pflichtenheft:** Art (Lastenheft/Pflichtenheft), Fassung, Lieferant, Status mit Freigabe (wer, wann),
  Dokument als Anhang, Grundlage (z. B. VDI 2519), Intervall 0 = einmalig. Eine neue Fassung setzt die alte auf
  „ersetzt“.
- Erinnerung, Fälligkeit, Kalender, Planer, Schnellübersicht wie bei den Prüfpflichten. Cybersecurity-Einträge
  sind ohne `infrastructure.cyber` **ganz unsichtbar** (Reiter, Überblick, Kalender, Planer, Mein Kalender;
  Entscheidung 6) und zählen in der geteilten Schnellübersicht nicht mit. Kalender, Planer und Überblick zeigen
  Einträge nur aus Abteilungen, in denen die Person `infrastructure.view` (bzw. `infrastructure.cyber`) hat.
  Pflichtenhefte ohne Termin erinnern nicht.
- Feld „Grundlage“ bleibt freier Text mit Vorschlägen; mit dem Rechtskataster wird daraus eine Auswahl
  (`legal_ref_id`, eigenes Paket).

### 4.6 Bekannte Grenze Anhänge

`/uploads/` prüft heute keine Rechte, und `GET /api/v1/attachments/{art}/{id}` listet Anhänge ohne Prüfung. Die
Anhänge der Reiter-Einträge (oft vertraulich: Pflichtenhefte, Cybersecurity) laufen deshalb nur über eigene Wege an
der Anlage: `POST /infrastructure/{id}/obligations/{oid}/files`, `GET …/files/{aid}` (Herunterladen nach Prüfung),
`POST …/files/{aid}/delete`. Die Ordner `obligation` und `obligation_log` liefert `/uploads/` nicht aus, die
allgemeine Schnittstelle lehnt diese Arten beim Hochladen und Auflisten ab. Wie alle Anhänge gehen sie an eine
eingerichtete Dokumentenablage (Netzlaufwerk, Nextcloud) – Hinweis im Handbuch. Die grundsätzliche Lösung
(„Anhänge nur mit Anmeldung“) bleibt eigener Punkt.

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
  4.3 – Nicht-Mitglied ohne Sonderrecht (auch mit Rechten überall) bekommt Hinweis/403/kein Treffer, Mitglied 200;
  Mitglied mit „Investitionen“ bearbeitet über die Abteilungsgrenze, Mitglied ohne nur in der eigenen Abteilung;
  Sonderrecht ohne Mitgliedschaft wie ohne Projektmodus; Administrator darf alles.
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
2. **B1 – Projektmodus: Grundlage und Weboberfläche** (Migration 255, Rechte `infrastructure.construction`
   (Sonderrecht) und `infrastructure.invest`): Mitglieder am Projekt, Sperre (`constructionSight`, `sightSQL`,
   `hasPermRec`), Baum mit Wasserzeichen, Hinweisseite, QR, Strg+K, Auswahl, Listen, Kalender, Planer, Widgets,
   Benachrichtigungen. **Der Schalter zum Einschalten bleibt bis B2 verborgen** – sonst wäre die Anlage über
   Schnittstelle und App noch offen.
3. **B2 – Projektmodus: übrige Wege, Schalter frei**: `/api/v1`, App, Copilot/MCP, Leitstand, Terminals, Lager,
   Messwerte, Statistik, Abgleich; danach Einschalten für Anwender sichtbar.
4. **C – Übergabe und Komfort**: Übergabe-Assistent mit Prüfliste, Wartungspläne ruhen bis zur Übergabe, Menüband-
   Gruppe „Projekt“, Warnung beim Zuweisen an Nicht-Mitglieder, Art „Abnahme“ (Entscheidung 7, eigene Migration).

Bauplan Teil A: `docs/superpowers/plans/2026-12-05-pflichtenhefte-cybersecurity.md` (mit Gliederung für B1, B2, C).

## 6. Entscheidungen des Anwenders (05.12.2026)

Antwort wörtlich: „1-alle nur ausgegraut, 2 ja mit recht investitionen, 3 ja, 4 ja, 5 ja., 6 passt, 7 ja“.
Berichtigung zu 1 (wörtlich): „1. mit sonderrech ansehen und bearbeiten Administatoren dürfen alles“.
Zu 2 bestätigt (wörtlich): „2 passt“ (zur unten stehenden Lesart).

1. **Sonderrecht für den Durchgriff.** Wörtlich: alle ohne Mitgliedschaft nur ausgegraut; „mit sonderrech ansehen
   und bearbeiten“; „Administatoren dürfen alles“. *So verstanden:* Wer weder Mitglied ist noch das Sonderrecht
   `infrastructure.construction` hat, sieht die Anlage im Bau nur ausgegraut mit „Im Bau“. Mit dem Sonderrecht
   ansehen und bearbeiten ohne Mitgliedschaft (im Rahmen der übrigen Rechte). Die Rolle Administrator bekommt es
   per Migration. *Meine Festlegung:* Schalten und Mitglieder pflegen gehören zum Sonderrecht (4.2).
2. **„Investitionen“.** Wörtlich: „ja mit recht investitionen“, bestätigt mit „2 passt“: Mitglieder **mit** dem
   Recht `infrastructure.invest` bearbeiten die Anlage im Bau auch aus anderen Abteilungen; Mitglieder ohne das
   Recht sehen sie und bearbeiten nur im Rahmen ihrer übrigen Rechte und ihrer Abteilung. Das Recht wirkt nur
   zusammen mit der Mitgliedschaft. Per Migration an die Rolle Administrator.
3. Nicht-Mitglieder sehen nur den **obersten** Knoten mit „Im Bau“; Unteranlagen bleiben verborgen.
4. Wartungspläne an Anlagen im Bau **ruhen** bis zur Übergabe.
5. Übergabe bei offenen Punkten: **warnen und mit Grund bestätigen**, nicht sperren.
6. Cybersecurity-Recht wie empfohlen: Rollen, die Anlagen bearbeiten, und die IT; ohne Recht **unsichtbar**.
7. **„Abnahme“** als eigene Art kommt mit Teil C.

Alles Übrige in Abschnitt 4 ist meine Festlegung und kann geändert werden.
