package energie

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Rechenweg der ESPPDH-Vorlagen: Zählerstand (S0) und Stückzahl beginnen nach einem Neustart des
// Geräts bei 0. Die Vorlage legt über den Rohstand eine berechnete Zähler-Messstelle [ROH]; nur sie
// wird ausgewertet. Sie wächst nur und zählt nie mehr, als gezählt wurde.

// deviceRun legt je Minute einen Rohstand ab (NaN = keine Meldung, Alter läuft weiter) und liefert
// die Werte der auswertbaren Messstelle (NaN = kein Wert).
func deviceRun(t *testing.T, raws []float64) (*pgxpool.Pool, *Store, string, string, []float64) {
	t.Helper()
	pool, s, sm, infra := samplerEnv(t)
	nan := math.NaN()
	_, mapID := newMapping(t, pool, infra)
	setReading(t, pool, mapID, fmt.Sprint(raws[0]), m0.Add(30*time.Second))
	raw := &Meter{Key: uniq("ROH"), InfraID: infra, Kind: KindCounter, SourceID: mapID, Factor: 1, Active: true}
	save(t, s, raw)
	total, _ := virtual(t, s, infra, KindCounter, "["+raw.Key+"]")
	out := make([]float64, len(raws))
	for i, v := range raws {
		min := m0.Add(time.Duration(i) * time.Minute)
		if !math.IsNaN(v) {
			setReading(t, pool, mapID, fmt.Sprint(v), min.Add(30*time.Second))
		}
		run(t, sm, min)
		out[i] = nan
		if got, ok := valueAt(t, pool, total, min.Add(time.Minute)); ok {
			out[i] = got
		}
	}
	return pool, s, raw.ID, total, out
}

func wantSeries(t *testing.T, got, want []float64) {
	t.Helper()
	last := 0.0
	for i := range want {
		if math.IsNaN(got[i]) != math.IsNaN(want[i]) || (!math.IsNaN(want[i]) && math.Abs(got[i]-want[i]) > 1e-9) {
			t.Errorf("Minute %d: %v, erwartet %v (alle: %v)", i, got[i], want[i], got)
			return
		}
		if !math.IsNaN(got[i]) {
			if got[i] < last {
				t.Errorf("Minute %d: Zählerstand fällt von %v auf %v", i, last, got[i])
			}
			last = got[i]
		}
	}
}

func TestDeviceRestartOnce(t *testing.T) {
	n := math.NaN()
	// 100 → 110 → 120, Neustart, 4 → 9 → 15
	_, _, _, _, got := deviceRun(t, []float64{100, 110, 120, 4, 9, 15})
	wantSeries(t, got, []float64{0, 10, 20, n, 25, 31})
}

func TestDeviceRestartSeveralTimes(t *testing.T) {
	n := math.NaN()
	// drei Neustarts, zwei davon in aufeinanderfolgenden Minuten, einer mit Stand 0
	_, _, _, _, got := deviceRun(t, []float64{50, 60, 5, 2, 7, 12, 0, 3})
	wantSeries(t, got, []float64{0, 10, n, n, 15, 20, n, 23})
}

// Lücke ohne Neustart (Broker oder WLAN aus): das Gerät zählt weiter, nichts geht verloren.
func TestDeviceGapWithoutRestart(t *testing.T) {
	raws := []float64{10, 20}
	want := []float64{0, 10}
	for i := 0; i < 20; i++ { // länger als StaleAfter
		raws = append(raws, math.NaN())
	}
	raws = append(raws, 90, 95)
	_, _, _, _, got := deviceRun(t, raws)
	// bis zur Frischegrenze steht der letzte Stand, danach kein Wert
	for i := 2; i < 22; i++ {
		if !math.IsNaN(got[i]) && got[i] != 10 {
			t.Errorf("Lücke, Minute %d: %v", i, got[i])
		}
	}
	if !math.IsNaN(got[21]) {
		t.Errorf("nach 20 Minuten ohne Meldung noch ein Wert: %v", got[21])
	}
	wantSeries(t, got[:2], want)
	if got[22] != 80 || got[23] != 85 {
		t.Errorf("nach der Lücke %v / %v, erwartet 80 / 85", got[22], got[23])
	}
}

// Neustart in der Lücke: der neue Stand liegt unter dem alten – die Messstelle setzt neu an.
func TestDeviceRestartInsideGap(t *testing.T) {
	raws := []float64{10, 200}
	for i := 0; i < 20; i++ {
		raws = append(raws, math.NaN())
	}
	raws = append(raws, 30, 34)
	_, _, _, _, got := deviceRun(t, raws)
	if !math.IsNaN(got[22]) || got[23] != 194 {
		t.Errorf("nach der Lücke %v / %v, erwartet kein Wert / 194", got[22], got[23])
	}
}

// Versteckter Neustart: in der Lücke zählt das Gerät über den alten Stand hinaus. Das ist am Wert nicht
// zu erkennen; gezählt wird nur der Unterschied – zu wenig, nie zu viel (wirklich: 190 + 250 = 440).
func TestDeviceHiddenRestartNeverOvercounts(t *testing.T) {
	raws := []float64{10, 200}
	for i := 0; i < 20; i++ {
		raws = append(raws, math.NaN())
	}
	raws = append(raws, 250, 260)
	_, _, _, _, got := deviceRun(t, raws)
	if got[22] != 240 || got[23] != 250 {
		t.Errorf("nach der Lücke %v / %v, erwartet 240 / 250", got[22], got[23])
	}
	if got[23] > 190+260 {
		t.Errorf("mehr gezählt als wirklich: %v", got[23])
	}
}

// Auswertung über den Neustart hinweg: der Rohstand ergibt keine brauchbare Menge, die berechnete
// Messstelle schon.
func TestDeviceRestartEvaluation(t *testing.T) {
	_, s, raw, total, _ := deviceRun(t, []float64{100, 110, 120, 4, 9, 15})
	ctx := context.Background()
	rows, err := s.DB.Query(ctx, `SELECT meter_id::text, max(value) FILTER (WHERE ts = $3) - max(value) FILTER (WHERE ts = $2)
		FROM energy_values WHERE meter_id::text IN ($1, $4) GROUP BY 1`, raw, m0.Add(time.Minute), m0.Add(6*time.Minute), total)
	must(t, err)
	defer rows.Close()
	got := map[string]float64{}
	for rows.Next() {
		var id string
		var v float64
		must(t, rows.Scan(&id, &v))
		got[id] = v
	}
	if got[raw] != -85 || got[total] != 31 {
		t.Errorf("Rohstand %v (erwartet -85, unbrauchbar), auswertbar %v (erwartet 31)", got[raw], got[total])
	}
}

// Create ändert nie eine vorhandene Messstelle, und in einer fremden Transaktion bleibt nach dem Abbruch
// nichts zurück; ErrKeyTaken bricht die fremde Transaktion nicht ab.
func TestCreateNeverTouchesExisting(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	st := NewStore(pool)
	infra := newInfra(t, pool, "")
	key := fmt.Sprintf("NEU-%d", time.Now().UnixNano())
	first := Meter{Key: key, Name: "Erste", InfraID: infra, Kind: KindInstant, Unit: "A", Factor: 1, Active: true}
	must(t, st.Create(ctx, &first, ""))
	tx, err := pool.Begin(ctx)
	must(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	in := st.WithTx(tx)
	second := Meter{Key: key, Name: "Zweite", InfraID: infra, Kind: KindInstant, Unit: "A", Factor: 1, Active: true}
	if err := in.Create(ctx, &second, ""); err != ErrKeyTaken {
		t.Fatalf("vergebene Kennung: %v", err)
	}
	second.Key = key + "-2"
	must(t, in.Create(ctx, &second, ""))
	must(t, tx.Rollback(ctx))
	var n int
	var name string
	must(t, pool.QueryRow(ctx, `SELECT count(*), min(name) FROM energy_meters WHERE infrastructure_id = $1::uuid`, infra).Scan(&n, &name))
	if n != 1 || name != "Erste" {
		t.Errorf("danach %d Messstellen, Name %q", n, name)
	}
}
