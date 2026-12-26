package main

import (
	"context"
	"time"

	"pdh/internal/core/sysload"
)

// loadEvery: so oft misst pdh-ha die Auslastung des eigenen Servers (Seite „Serverauslastung“
// im PDH). Der passive Server kann nicht in die Datenbank schreiben; seine Messung reist
// deshalb im Lebenszeichen zum aktiven, der sie ablegt.
var loadEvery = time.Minute

// loadLoop läuft wie netLoop immer; ohne Einrichtung bzw. am Zeugen misst sie nicht.
func (d *daemon) loadLoop(ctx context.Context) {
	collect := d.loadCollect
	if collect == nil {
		c := &sysload.Collector{Units: sysload.DefaultUnits}
		collect = c.Sample
		c.Sample(ctx) // Vorwert für die Differenzen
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
		d.lock()
		ok := d.configured && d.node.Kind == "node"
		d.unlock()
		if !ok {
			d.ownLoad.Store(nil)
			continue
		}
		if s, ok := collect(ctx); ok {
			d.ownLoad.Store(&s)
		}
	}
}
