package main

import (
	"context"
	"testing"
)

// Eingerichtetes pdh-ha (node.json) in der Betriebsart „einzel“ ist ein Einzelserver: cloudflared-,
// Betriebssystem-Update und Zusatzdienste melden keinen Verbund.
func TestSingleModeIsNoCluster(t *testing.T) {
	a, _ := osTestAgent(t)
	haInstalled(t)
	haFakeSocket(t, `{"ok":true,"configured":true,"mode":"einzel","self":{"id":"a","role":"aktiv"}}`)
	ctx := context.Background()
	for name, f := range map[string]func(context.Context) (bool, string, bool){
		"cloudflared": a.cfdAvailable, "betriebssystem": a.osAvailable, "dienste": a.svcAvailable,
	} {
		if ok, reason, cluster := f(ctx); !ok || cluster || reason != "" {
			t.Errorf("%s: ok=%v verbund=%v grund=%q", name, ok, cluster, reason)
		}
	}
}
