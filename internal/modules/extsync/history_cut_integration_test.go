//go:build integration

package extsync

import (
	"strings"
	"testing"
)

const (
	histA = "01.12.2026 08:00 Anna Muster: erste Lösung"
	histB = "02.12.2026 09:00 Ben Muster: zweite Lösung"
	histC = "03.12.2026 10:00 Cem Muster: dritte Lösung"
	histD = "04.12.2026 11:00 Dora Muster: vierte Lösung"
	hintT = "[Älteres gekürzt]\n\n"
)

func historyFix(t *testing.T) (*outFix, string) {
	info := fakeMeldungenInfo(true)
	info.Columns = append(info.Columns, Column{Name: "Loesung", Type: "nvarchar", MaxLen: 70, Nullable: true})
	maps := append(stdMaps(RefTicket), FieldMap{ForeignColumn: "Loesung", PDHField: "resolution", Direction: DirBoth, Position: 9})
	f := newOutFix(t, fixOpt{info: info, maps: maps})
	return f, f.synced(1, "Alt", "hoch", "offen")
}

func (f *outFix) resolution(id string) (s string) {
	f.t.Helper()
	must(f.t, f.sf.pool.QueryRow(f.t.Context(), `SELECT COALESCE(resolution,'') FROM tickets WHERE id = $1`, id).Scan(&s))
	return s
}

// noEcho: Der nächste Lauf ändert am PDH nichts und reiht nichts ein.
func (f *outFix) noEcho(id, want string) {
	f.t.Helper()
	box, hist := f.outbox(), len(f.history(id, "sync"))
	r := f.run(RunOptions{})
	if got := f.resolution(id); r.Failed != 0 || got != want || f.outbox() != box || len(f.history(id, "sync")) != hist {
		f.t.Fatalf("kein Echo: %+v, Lösung %q, Warteliste %d -> %d, Verlauf %+v", r, got, box, f.outbox(), f.history(id, "sync")[hist:])
	}
}

func TestOutboundHistoryKeepsNewest(t *testing.T) {
	f, id := historyFix(t)
	two := histA + "\n\n" + histB
	f.userUpdate(id, "resolution = $2", two)
	f.processAll(true)
	if got := f.ff.get(1)["Loesung"]; got != hintT+histB {
		t.Fatalf("Fremdlösung %q", got)
	}
	// Nicht erneut geschrieben.
	f.enqueue(f.link(k(1)).ID, KindUpdate, map[string]any{"fields": map[string]any{"resolution": two}})
	f.processAll(true)
	if n := len(f.updates()); n != 1 {
		t.Fatalf("%d Befehle", n)
	}
	f.noEcho(id, two)
	// Ein neuer Eintrag im PDH, noch nicht hinausgeschrieben: kein Widerspruch.
	three := two + "\n\n" + histC
	f.pdhUpdate(id, "resolution = $2", three)
	f.ff.set(1, "Prio", "hoch") // Zeile neu lesen, nichts geändert
	f.noEcho(id, three)
}

// Zwischen Schreiben und erstem Einlesen kommt ein Eintrag hinzu.
func TestInboundHistoryFoldsAgainstWritten(t *testing.T) {
	f, id := historyFix(t)
	two := histA + "\n\n" + histB
	f.userUpdate(id, "resolution = $2", two)
	f.processAll(true)
	three := two + "\n\n" + histC
	f.pdhUpdate(id, "resolution = $2", three)
	f.noEcho(id, three)
}

// Ein vor 0.82.419 hinten gekürzter Wert bleibt ein Echo und ersetzt die PDH-Lösung nicht.
func TestInboundHistoryOldCutStaysEcho(t *testing.T) {
	f, id := historyFix(t)
	full := strings.Join([]string{histA, histB, histC}, "\n\n")
	f.userUpdate(id, "resolution = $2", full)
	f.processAll(true)
	f.ff.set(1, "Loesung", string([]rune(full)[:70]))
	f.noEcho(id, full)
	// Der nächste Eintrag geht trotzdem mit dem Neuesten hinaus.
	four := full + "\n\n" + histD
	f.userUpdate(id, "resolution = $2", four)
	f.processAll(true)
	if got := f.ff.get(1)["Loesung"]; got != hintT+histD {
		t.Fatalf("Fremdlösung %q", got)
	}
	f.noEcho(id, four)
}
