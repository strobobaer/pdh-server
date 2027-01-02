package web

// PhoneLinks: Ziele der Fußleiste am Handy (pdh-phonebar.js), die es im klassischen Rahmen auf der Seite nicht als Knopf gibt.
// Im neuen Rahmen stehen sie im Menüband.
func (b BaseData) PhoneLinks() []ribbonItem {
	if b.NewFrame || b.navCan == nil {
		return nil
	}
	switch {
	case b.Page == "tooling" && b.navCan(permToolingEdit):
		return []ribbonItem{{Key: "tl-new", Label: "Neues Werkzeug", Href: toolingURL + "/neu"}}
	case b.Page == "equipment" && b.CanEditInfra:
		return []ribbonItem{{Key: "eq-new", Label: "Neues Gerät", Href: equipmentNewURL}}
	}
	return nil
}
