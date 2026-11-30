package extsync

import "testing"

// Codex Runde 5 (0.82.94): Name, Takt und Obergrenze neuer Meldungen gehören zum
// Fingerabdruck – sonst überschreibt ein KI-Entwurf eine Änderung daran still.
func TestProfileFingerprintCoversNameIntervalMaxNew(t *testing.T) {
	base := func() *Profile {
		return &Profile{Name: "A", IntervalMinutes: 5, MaxNew: 50, SourceTable: "T"}
	}
	f0 := ProfileFingerprint(base(), nil, nil)
	for name, change := range map[string]func(*Profile){
		"Name":            func(p *Profile) { p.Name = "B" },
		"IntervalMinutes": func(p *Profile) { p.IntervalMinutes = 10 },
		"MaxNew":          func(p *Profile) { p.MaxNew = 7 },
	} {
		p := base()
		change(p)
		if ProfileFingerprint(p, nil, nil) == f0 {
			t.Errorf("%s ändert den Fingerabdruck nicht", name)
		}
	}
	if ProfileFingerprint(base(), nil, nil) != f0 {
		t.Error("Fingerabdruck nicht stabil")
	}
}
