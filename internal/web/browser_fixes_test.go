package web

import "testing"

func TestChatPlain(t *testing.T) {
	const id = "019b0000-0000-7000-8000-000000000001"
	for in, want := range map[string]string{
		"✅ Angelegt: Projekt **Halle 3**\nZuständig: Anna\n/projects/" + id:                  "✅ Angelegt: Projekt Halle 3 · Zuständig: Anna",
		"🔧 Dir wurde die Wartung **Öl** zugewiesen. [Öffnen](/maintenance/tasks/" + id + ")": "🔧 Dir wurde die Wartung Öl zugewiesen. Öffnen",
		"💡 Du bist eingetragen: /kvp/" + id + "?tab=pdca":                                    "💡 Du bist eingetragen",
		"/tickets/" + id:               "/tickets/" + id, // nur ein Verweis: bleibt stehen, sonst wäre die Zeile leer
		"Druck 5 * 3, Pfad /opt/daten": "Druck 5 * 3, Pfad /opt/daten",
	} {
		if got := chatPlain(in); got != want {
			t.Errorf("chatPlain(%q) = %q, erwartet %q", in, got, want)
		}
	}
}

func TestCountLine(t *testing.T) {
	for n, want := range map[int]string{0: "0 Projekte", 1: "1 Projekt", 2: "2 Projekte"} {
		if got := countLine("de", n, "Projekt", "%d Projekte"); got != want {
			t.Errorf("%d: %q", n, got)
		}
	}
}
