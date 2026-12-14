package web

// Verbrauch je Zeile der Lagerbewegungen (Inventur Paket A, R2/FE-19): Menge aus
// qty_before − qty_after (Abgang positiv, Rückgabe und Storno negativ); die Folgebuchung
// „consume“ ändert den Bestand nicht und zählt mit ihrer Menge. Keine festen Arten-Listen
// wie CASE WHEN type IN ('in','unreserve') mehr in Verbrauchsabfragen.
const (
	// consumedSQL: Verbrauch einer Bewegung mit dem Alias sm (nur zusammen mit consumedTypesSQL).
	consumedSQL = `(CASE WHEN sm.type::text = 'consume' THEN sm.qty ELSE sm.qty_before - sm.qty_after END)`
	// consumedTypesSQL: Arten, die den Verbrauch eines Vorgangs bestimmen.
	consumedTypesSQL = `('out', 'in', 'storno', 'consume')`
)
