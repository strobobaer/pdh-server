package main

import "testing"

func TestAllowList(t *testing.T) {
	a, err := newAllowList("https://pdh.example", []string{"https://pdh.example/grafana/", "https://wetter.example"}, false)
	if err != nil {
		t.Fatal(err)
	}
	ok := []string{"https://pdh.example/schoner?pc=1", "https://pdh.example/schoner/slides.json",
		"https://pdh.example/schoner/slides/abc/image", "https://pdh.example/vendor/0.82.114/ui/pdh-slides.js",
		"https://pdh.example/grafana/d/x?kiosk", "https://wetter.example/heute"}
	bad := []string{"https://pdh.example/tickets", "https://pdh.example/schonerx", "https://pdh.example/api/v1/tickets",
		"https://pdh.example/schoner/pc/koppeln", "https://pdh.example/schoner/../tickets", "https://pdh.example/schoner/%2e%2e/tickets",
		"https://pdh.example/schoner%2f..%2ftickets", "http://pdh.example/schoner", "https://user@pdh.example/schoner",
		"https://pdh.example.boese.example/schoner", "https://pdh.example/grafanax/", "file:///C:/Windows/win.ini",
		"https://wetter.example.boese.example/", "javascript:alert(1)", "data:text/html,x"}
	for _, s := range ok {
		if !a.allowed(s) {
			t.Errorf("abgelehnt: %s", s)
		}
	}
	for _, s := range bad {
		if a.allowed(s) {
			t.Errorf("erlaubt: %s", s)
		}
	}
	if _, err := newAllowList("http://pdh.example", nil, false); err == nil {
		t.Error("http ohne Laborschalter angenommen")
	}
	if _, err := newAllowList("https://pdh.example", []string{"https://pdh.example/"}, false); err == nil {
		t.Error("ganzer eigener Server als Zusatz angenommen")
	}
}

// Ränder der Sperrliste (Prüfung zu Aufgabe 10): nicht normalisierte Pfade, Groß-/Kleinschreibung,
// IPv6 mit Port, Nicht-ASCII-Hosts, Schemata ohne Host, Punkt am Ende, doppelt verschlüsselt.
func TestAllowListEdges(t *testing.T) {
	a, err := newAllowList("https://pdh.example", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		"https://pdh.example/schoner//pc/koppeln", "https://pdh.example/schoner/./pc/koppeln",
		"https://pdh.example/schoner/PC/koppeln", "https://pdh.example/schoner/Pc", "https://pdh.example/schoner/%70c/koppeln",
		"https://pdh.example//schoner", "https://pdh.example/schoner//slides.json", "https://pdh.example/schoner/.",
		"https://pdh.example/schoner/%252e%252e/tickets", "https://pdh.example/schoner/%252e",
		"blob:https://pdh.example/x", "about:blank", "https://@pdh.example/schoner", "https://:@pdh.example/schoner",
		"https://pdh.example./schoner", "https://pdh.exämple/schoner",
		"https://pdh.ехаmple/schoner", "",
	} {
		if a.allowed(s) {
			t.Errorf("erlaubt: %q", s)
		}
	}
	for _, s := range []string{"https://pdh.example/schoner/", "https://PDH.example/vendor/1.0.0/x.js", "https://pdh.example/schoner/%C3%A4"} {
		if !a.allowed(s) {
			t.Errorf("abgelehnt: %q", s)
		}
	}
	// IPv6 mit Port: [::1]:8443 und [::1:8443] sind verschiedene Ursprünge
	v6, err := newAllowList("https://[::1]:8443", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if !v6.allowed("https://[::1]:8443/schoner") || v6.allowed("https://[::1:8443]/schoner") || v6.allowed("https://[::1]/schoner") {
		t.Error("IPv6 mit Port nicht sauber getrennt")
	}
	for _, s := range []string{"https://pdh.exämple", "https://pdh.example./"} {
		if b, err := newAllowList(s, nil, false); err == nil && b.allowed("https://pdh.example/schoner") {
			t.Errorf("Server %q", s)
		}
	}
	if _, err := newAllowList("https://pdh.exämple", nil, false); err == nil {
		t.Error("Nicht-ASCII-Host als Server angenommen")
	}
	if _, err := newAllowList("https://pdh.example", []string{"https://wetter.bäckerei.example"}, false); err == nil {
		t.Error("Nicht-ASCII-Host als Zusatz angenommen")
	}
}

func TestAllowListMore(t *testing.T) {
	// Standardport und Schreibweise des Hosts zählen als derselbe Server.
	a, err := newAllowList("https://PDH.example:443", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if !a.allowed("https://pdh.example/schoner") {
		t.Error("Standardport/Groß-Kleinschreibung nicht gleichgesetzt")
	}
	if a.allowed("https://pdh.example:8443/schoner") {
		t.Error("anderer Port erlaubt")
	}
	// Zusätze: Rückwärtsschritte, Zugangsdaten, falsches Schema.
	for _, x := range []string{"https://x.example/a/../b/", "https://u@x.example/", "http://x.example/", "https://x.example/%2e%2e/", "https://x.example/p/?q=1"} {
		if _, err := newAllowList("https://pdh.example", []string{x}, false); err == nil {
			t.Errorf("Zusatz angenommen: %s", x)
		}
	}
	// Laborbau: http nur mit Schalter.
	b, err := newAllowList("http://pdh.example:8090", []string{"http://wetter.example"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !b.allowed("http://pdh.example:8090/schoner") || b.allowed("https://pdh.example:8090/schoner") {
		t.Error("Laborbau: Schema nicht fest")
	}
	// Pfad-Zusatz ohne Schrägstrich am Ende gilt als Ordner.
	c, err := newAllowList("https://pdh.example", []string{"https://pdh.example/grafana"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !c.allowed("https://pdh.example/grafana") || !c.allowed("https://pdh.example/grafana/d") || c.allowed("https://pdh.example/grafanax") {
		t.Error("Pfad-Zusatz ohne Schrägstrich")
	}
	if _, err := newAllowList("https://pdh.example/pfad/", nil, false); err == nil {
		t.Error("Serveradresse mit Pfad angenommen")
	}
}
