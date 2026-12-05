package web

import (
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// „Speichern“ im Band gibt es genau dann, wenn die gerenderte Seite ein Formular mit
// data-settings-form enthält (W1/A10-3): jeder Reiter der Server-Einstellungen im neuen Rahmen.
func TestSettingsFormRendered(t *testing.T) {
	var tabs []string
	var groups []envGroupView
	for _, g := range envGroups {
		tabs = append(tabs, g.Key)
		groups = append(groups, envGroupView{Key: g.Key, Label: g.Label, Icon: "ti-settings"})
	}
	tabs = append(tabs, "passwords", "branding", "dr", "vpn", "esppdh", "unifi", "omada", "snmp")
	for _, tab := range tabs {
		d := frameTestData(true)
		d.Page = "server-config"
		d.Tab = tab
		d.Groups = groups
		d.Policy = &users.PasswordPolicy{}
		d.Unifi.Can, d.Omada.Can, d.SNMP.Can = true, true, true
		d.VPN.Admin = true
		out := renderFrameForTest(t, "server_config", d)
		i := strings.Index(out, `data-pane="`+tab+`"`)
		if i < 0 {
			t.Errorf("%s: Fläche fehlt", tab)
			continue
		}
		pane := out[i:]
		if j := strings.Index(pane[1:], `data-pane="`); j >= 0 {
			pane = pane[:j+1]
		}
		got := strings.Contains(pane, "data-settings-form=")
		if want := settingsLeafHasForm("srv:" + tab); got != want {
			t.Errorf("Reiter %s: gerenderte Formulare mit data-settings-form: %v, settingsLeafHasForm: %v", tab, got, want)
		}
	}
}
