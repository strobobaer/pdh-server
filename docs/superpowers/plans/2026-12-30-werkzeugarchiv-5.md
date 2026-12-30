# Werkzeugarchiv Paket 5 – Bauplan

Entwurf: `docs/superpowers/specs/2026-12-28-werkzeugarchiv-design.md` (Abschnitte 5, 6, 7, 11, 15). Der Umfang ist für eine Prüfung
zu groß, deshalb zwei Teile: **5a Menge und Lager** (0.82.515) und **5b Zerspaner: Kopf, Messer, Satz**. Nach 5a wird gemeldet.

## Entscheidungen zu 5a

1. **Kein zweiter Bestand.** Kleinteile bleiben Ersatzteile. „scharf / im Einsatz / stumpf / außer Haus“ sind Lagerorte. Jede Änderung ist
   eine Lagerbuchung in derselben Transaktion wie der Einsatz.
2. **Lagerorte mit Aufgabe** (`tooling_stock_roles`): je Abteilung oder für alle ein Ort für „im Einsatz“, „stumpf“, „außer Haus“. Ein Ort hat
   höchstens eine Aufgabe, Unterorte erben sie, alles andere ist scharf. Beim Buchen gilt die Abteilung der Anlage, dann die übergeordneten
   Abteilungen, dann „für alle“.
3. **Werkzeugart am Teil** (`tooling_parts`): höchstens eine. Die Art sagt über „Führung“, ob es Einzelstücke, Menge oder beides gibt.
4. **Wechsel:** derselbe Assistent. Einbau = Umbuchung nach „im Einsatz“. Beim Ausbau wird die Menge aufgeteilt in stumpf, unbenutzt zurück und
   ausgemustert (Arten ohne Schärfen: verbraucht). Ausgemustertes ist eine Entnahme mit Bezug auf die Anlage.
5. **Laufleistung** je Einsatz mit denselben Einheiten und Intervallen; Schärfungen je Stück gibt es bei Mengen nicht.
6. **Schärfen der Menge** ohne Auftrag: versenden, geschärft zurück (mit Kosten), ungeschärft zurück, ausmustern. Der Schärfauftrag bleibt für
   Einzelstücke.
7. **Zurücknehmen** storniert die Lagerbuchungen des Schritts. In den Lagerbewegungen lassen sie sich nicht einzeln stornieren, sonst liefen
   Einsatz und Bestand auseinander.
8. **Aus dem Lager übernehmen:** beim Anlegen eines Einzelwerkzeugs ein Teil samt Lagerort wählen; je Werkzeug wird ein Stück ausgebucht. Leere
   Felder (Hersteller, Preis, Artikelnummer) kommen vom Teil. Löschen des Werkzeugs bucht das Stück zurück.
9. **Rechte:** kein neues. Kleinteile sehen: `tooling.view` und `inventory.view` am Teil. Buchen: das Werkzeugrecht und `inventory.book` an jedem
   beteiligten Lagerort.
10. **Terminal:** Kleinteile werden dort verständlich abgelehnt („bitte am PC wechseln“).

## Sperren

Inventursperre (geteilt) zuerst, dann wie bisher Anlagen und Lagerorte, Einsatzstellen, Aufgaben, Werkzeuge, Einsätze, Schärfaufträge, Gravur; zuletzt
die Ersatzteile (sortiert) und ihre Bestandszeilen. Ereignisse des Lagers erst nach dem Commit.

## Tabellen (Migration 640)

`tooling_parts`, `tooling_stock_roles`, `tooling_part_events` (Verlauf der Mengen), `tooling_stock_moves` (Lagerbewegung → Schritt oder Werkzeug), Spalte
`tooling_items.part_id` (Herkunft), Sicht `tooling_node_roles`. Nur hinzufügend; vorhandene Werkzeuge und Einsätze bleiben unverändert.

## Schritte

1. Lager: Umbuchung, Storno und Ausbuchung in fremder Transaktion; Sperre gegen das Stornieren im Lager.
2. Migration und Kern (`core/tooling/parts.go`), Wechsel mit Menge, Laufleistung für Mengen.
3. Seiten: Liste und Detail „Kleinteile“, Einstellungen (Führung, Lagerorte), Assistent, „Aus dem Lager“.
4. Stammseiten: Teil, Lagerort, Anlage, Einsatzstelle; Widget, Strg+K.
5. Handbuch, Übersetzungen, Änderungsprotokoll, Version, AGENTS, Entwurf Abschnitt 21.
6. Prüfen: vet, gezielte Tests, Migration zweimal, Browser.

## Tests

Bestand und Einsatz stimmen nach Einbau, geteiltem Ausbau, Zurücknehmen; zu wenig Bestand bucht nichts; gleichzeitige Wechsel; laufende Inventur;
doppeltes Absenden; fremde Abteilung und fehlendes Lagerrecht; Storno im Lager abgelehnt; Führung schützt vorhandenen Bestand; Übernahme aus dem Lager
samt Löschen; Terminal lehnt ab; Einzelwerkzeuge unverändert.

## Teil 5b (danach)

Ausführung beim Anlegen (Einzelwerkzeug, Messersatz, Kopf), Kopf an der Stelle mit Satz oder losen Messern als Einsatz darin (`parent_use_id`),
gemeinsamer Ein- und Ausbau, Satz im Kopf wechseln, einzelne Messer ersetzen, getrennte Laufleistung und Schärfungen.
