# Werkzeugarchiv, Paket 5b: Kopf, Messersatz, lose Messer (0.82.518)

Grundlage: `../specs/2026-12-28-werkzeugarchiv-design.md`, Abschnitte 5 bis 7 und 21.

## Modell (Migration 642)

- **Ausführung** (`tooling_items.build`: Werkzeug, Messersatz, Kopf) wählt man beim Anlegen; die Art gibt sie vor. `pieces` = Messer im Satz bzw. Plätze im Kopf. Die Art eines Kopfs nennt die Art seiner Messer (`tooling_kinds.insert_kind_id`).
- **Satz im Kopf:** `tooling_items.parent_id`, höchstens ein Satz je Kopf. **Lose Messer im Kopf:** `tooling_head_parts`, eine Sorte je Kopf; ihr Bestand liegt am Ort „im Einsatz“, auch wenn der Kopf in der Werkstatt steht.
- **Einsatz des Inhalts:** Sitzt der Kopf in einer Anlage, hat der Inhalt einen eigenen Einsatz mit `parent_use_id`. So zählt jede Laufleistung beim richtigen Stück.
- **Gemeinsame Schritte:** Die Schritte des Inhalts tragen `main_event_id` = Schritt am Kopf. Zurückgenommen wird nur am Kopf, dann alles zusammen.
- `tooling_parts_in_use`: eingebaute Menge je Teil und Ort (Einsätze und Köpfe) für den Wächter im Lager und den Hinweis am Kleinteil.

## Abläufe (Kern `internal/core/tooling/heads.go`)

1. `Change`: Kopf mit Inhalt ein- und ausbauen. Mit stumpfem Inhalt geht kein Einbau, mit Inhalt kein Ausmustern.
2. `HeadChange`: Messer tauschen, herausnehmen oder einsetzen, eingebaut oder in der Werkstatt. Der Kopf bleibt, wo er ist.
3. `Replace`: einzelne Messer eines Satzes ersetzen, mit Anzahl und Grund, auf Wunsch mit Entnahme aus dem Lager.
4. Ein Satz im Kopf lässt sich dort schärfen, sonst aber nicht einzeln bewegen, versenden, ausmustern oder löschen.

## Schritte

1. Migration und Kern mit Tests (Gleichzeitigkeit, Zurücknehmen, Laufleistung, Lager).
2. Oberfläche: Ausführung beim Anlegen und in den Einstellungen, Karte „Messer im Kopf“, Messertausch, Ersetzen, Wechsel, Listen, Einsatzstellen, Anlage.
3. Terminal: Kopf samt Inhalt wechseln; Messertausch am Kopf nur am PC.
4. Etiketten, Aufträge, Kosten, Suche, Widget „Köpfe und Messer“, Handbuch, Übersetzungen, Version.
5. Prüfen: Migration zweimal, gezielte Tests, Browser.
