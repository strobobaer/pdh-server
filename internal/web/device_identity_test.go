package web

import (
	"strings"
	"testing"

	"pdh/internal/schoner"
)

func TestIdentitySlug(t *testing.T) {
	cases := map[string]string{
		"PC Halle 3":            "pc-halle-3",
		"  Büro-Größe  ":        "buero-groesse",
		"!!!":                   "geraet",
		"":                      "geraet",
		"Ä/Ö\\Ü ß":              "ae-oe-ue-ss",
		strings.Repeat("a", 90): strings.Repeat("a", 40),
	}
	for in, want := range cases {
		if got := identitySlug(in); got != want {
			t.Errorf("identitySlug(%q) = %q, erwartet %q", in, got, want)
		}
		if !identityNameRe.MatchString("schoner-" + identitySlug(in) + pipinetSuffix) {
			t.Errorf("Name zu %q passt nicht zum Namensschema", in)
		}
	}
}

// Die neuen Wege sind am Spiegel nur lesend (Anmelden erlaubt, alles andere wird abgewiesen).
func TestIdentityRoutesMirrorRules(t *testing.T) {
	if !mirrorAllowedWrite("/screensaver/v1/login") {
		t.Error("die signierte Anmeldung muss am Spiegel gehen (nur lesend)")
	}
	for _, p := range []string{schoner.PathIDPair, schoner.PathIDUpgrade, schoner.PathIDLogout, schoner.PathIDRenew} {
		if mirrorAllowedWrite(p) {
			t.Errorf("%s darf am Spiegel nicht schreiben", p)
		}
	}
}

// Alle Wege der Geräteidentität sind ohne Anmeldung eines Menschen erreichbar (die Anfrage-Signatur ist die Prüfung).
func TestIdentityPublicPaths(t *testing.T) {
	for _, p := range []string{schoner.PathIDPair, schoner.PathIDUpgrade, schoner.PathIDLogin, schoner.PathIDLogout, schoner.PathIDRenew,
		schoner.PathIDDownload + "ABCD-EFGH-IJKL-MNOP-QRST"} {
		if !saverPublicPath(p) {
			t.Errorf("%s muss ohne Benutzeranmeldung erreichbar sein", p)
		}
	}
	if saverPublicPath("/screensaver/v1/andere") {
		t.Error("unbekannter Pfad darf nicht öffentlich sein")
	}
}
