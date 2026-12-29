package web

import "slices"

// Anzeige eines Löschauftrags: Der gespeicherte Zustand sagt nur, was der Auftrag getan hat. Ob seine Vormerkung noch gilt und ob
// überhaupt etwas gelöscht wurde, ergibt sich aus dem heutigen Stand.

// itDelAssetNow: heutiger Zustand eines Geräts (a) im Auftrag (d). Beim Vormerken stehen started_at und marked_at auf derselben
// Zeit (eine Transaktion): Eine spätere Vormerkung gehört zu einem neueren Auftrag.
const itDelAssetNow = `CASE WHEN a.state <> 'vorgemerkt' THEN a.state
	WHEN NOT EXISTS (SELECT 1 FROM it_assets x WHERE x.id = a.asset_id) THEN 'spaeter_geloescht'
	ELSE COALESCE((SELECT CASE WHEN m.marked_at > d.started_at THEN 'neu_vorgemerkt' ELSE 'vorgemerkt' END FROM it_deletion_marks m WHERE m.asset_id = a.asset_id), 'aufgehoben') END`

// itDelNotes: warum eine Vormerkung dieses Auftrags nicht mehr gilt.
var itDelNotes = map[string]string{
	"aufgehoben":        "Die Vormerkung wurde aufgehoben. Durch diesen Auftrag wurde nichts gelöscht.",
	"neu_vorgemerkt":    "Das IT-Asset wurde inzwischen neu vorgemerkt. Es gilt der neuere Auftrag.",
	"spaeter_geloescht": "Das IT-Asset gibt es nicht mehr. Was aus seinen Vorgängen wurde, steht im Protokoll beim Auftrag, der es gelöscht hat.",
}

// settle setzt das Schild nach dem heutigen Stand der Geräte, die die Person sieht.
func (d *itDelHead) settle(lang string, states []string) {
	has := func(s string) bool { return slices.Contains(states, s) }
	set := func(label, class string) { d.StateLabel, d.StateClass = tr(lang, label), class }
	switch {
	case d.State == "fertig" && len(states) > 0 && !has("geloescht"):
		set("nichts gelöscht", "b-amber")
	case d.State == "fertig" && slices.ContainsFunc(states, func(s string) bool { return s != "geloescht" }):
		set("teilweise gelöscht", "b-amber")
	case d.State != "vorgemerkt" || has("vorgemerkt"):
	case has("aufgehoben"):
		d.Ended = true
		if has("spaeter_geloescht") || has("neu_vorgemerkt") {
			set("teilweise aufgehoben", "b-gray")
		} else {
			set("aufgehoben", "b-gray")
		}
	case has("neu_vorgemerkt"):
		d.Ended = true
		set("neu vorgemerkt", "b-gray")
	case has("spaeter_geloescht"):
		d.Ended = true
		set("inzwischen gelöscht", "b-gray")
	}
}
