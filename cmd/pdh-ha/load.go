package main

import (
	"context"
	"encoding/json"
	"log"
	"time"

	"pdh/internal/core/sysload"
)

// loadEvery: so oft misst pdh-ha die Auslastung des eigenen Servers (Seite „Serverauslastung“
// im PDH). Der passive Server kann nicht in die Datenbank schreiben; seine Messung reist
// deshalb im Lebenszeichen zum aktiven, der sie ablegt.
var loadEvery = time.Minute

const (
	loadMaxBytes = 16 << 10        // mehr gehört nicht ins Lebenszeichen
	loadMaxAge   = 3 * time.Minute // ältere Messungen reisen nicht mit
)

// packLoad: Namen gekürzt; nicht darstellbar (NaN, Inf) oder zu groß = keine Messung.
func packLoad(s sysload.Sample) *sysload.Sample {
	s = s.Clip()
	if b, err := json.Marshal(s); err != nil || len(b) > loadMaxBytes {
		return nil
	}
	return &s
}

// freshLoad: die eigene Messung mit ihrem Alter in Sekunden (die Uhren der Server weichen ab),
// nil = keine oder zu alt.
func (d *daemon) freshLoad() *sysload.Sample {
	s := d.ownLoad.Load()
	if s == nil {
		return nil
	}
	age := time.Since(s.At)
	if age > loadMaxAge {
		return nil
	}
	cp := *s
	cp.Age = max(age.Seconds(), 0)
	return &cp
}

// safeSample: ein Absturz in der Messung trifft nur diesen Wert, nie den Dienst.
func safeSample(ctx context.Context, collect func(context.Context) (sysload.Sample, bool)) (s sysload.Sample, ok bool) {
	defer func() {
		if p := recover(); p != nil {
			log.Printf("auslastung: messung abgebrochen: %v", p)
			s, ok = sysload.Sample{}, false
		}
	}()
	return collect(ctx)
}

// loadLoop läuft wie netLoop immer; ohne Einrichtung bzw. am Zeugen misst sie nicht.
func (d *daemon) loadLoop(ctx context.Context) {
	collect := d.loadCollect
	if collect == nil {
		c := &sysload.Collector{Units: sysload.DefaultUnits}
		collect = c.Sample
		safeSample(ctx, c.Sample) // Vorwert für die Differenzen
	}
	// kurz nach dem Start der erste Wert, danach im Minutentakt
	wait := min(loadEvery, 5*time.Second)
	if d.loadCollect != nil {
		wait = 0
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = loadEvery
		if d.loadCollect == nil {
			wait = time.Until(sysload.NextTick(time.Now()))
		}
		d.lock()
		ok := d.configured && d.node.Kind == "node"
		d.unlock()
		if !ok {
			d.ownLoad.Store(nil)
			continue
		}
		if s, ok := safeSample(ctx, collect); ok {
			d.ownLoad.Store(packLoad(s))
		}
	}
}
