//go:build windows

package main

import (
	"os"
	"strings"
	"testing"
)

// M8: Die von Hand gesetzten Methodennummern stimmen mit der Methodenliste der WebView2-Schnittstellen
// (testdata/webview2-methoden.txt, Quelle im Kopf der Datei) überein.
func TestWebView2MethodSlots(t *testing.T) {
	raw, err := os.ReadFile("testdata/webview2-methoden.txt")
	if err != nil {
		t.Fatal(err)
	}
	type iface struct {
		base    string
		methods []string
	}
	ifs := map[string]iface{}
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		head, list, ok := strings.Cut(line, "=")
		name, base, ok2 := strings.Cut(head, ":")
		if !ok || !ok2 {
			t.Fatalf("Zeile nicht lesbar: %q", line)
		}
		ifs[strings.TrimSpace(name)] = iface{strings.TrimSpace(base), strings.Fields(list)}
	}
	slot := func(name, method string) int {
		t.Helper()
		f, ok := ifs[name]
		if !ok {
			t.Fatalf("Schnittstelle %s fehlt in der Liste", name)
		}
		off := 3
		for b := f.base; b != "IUnknown"; b = ifs[b].base {
			if _, ok := ifs[b]; !ok {
				t.Fatalf("Basis %s fehlt", b)
			}
			off += len(ifs[b].methods)
		}
		for i, m := range f.methods {
			if m == method {
				return off + i
			}
		}
		t.Fatalf("%s.%s fehlt", name, method)
		return -1
	}
	const (
		wv   = "ICoreWebView2"
		ctl  = "ICoreWebView2Controller"
		set  = "ICoreWebView2Settings"
		ck   = "ICoreWebView2Cookie"
		cm   = "ICoreWebView2CookieManager"
		env  = "ICoreWebView2Environment"
		nav  = "ICoreWebView2NavigationStartingEventArgs"
		done = "ICoreWebView2NavigationCompletedEventArgs"
	)
	cases := []struct {
		got        int
		name, meth string
	}{
		{wvGetSettings, wv, "GetSettings"}, {wvNavigate, wv, "Navigate"}, {wvNavigateToString, wv, "NavigateToString"},
		{wvAddNavigationStarting, wv, "AddNavigationStarting"}, {wvAddNavigationDone, wv, "AddNavigationCompleted"},
		{wvAddFrameNavStarting, wv, "AddFrameNavigationStarting"}, {wvAddPermission, wv, "AddPermissionRequested"},
		{wvAddProcessFailed, wv, "AddProcessFailed"}, {wvAddScriptOnCreated, wv, "AddScriptToExecuteOnDocumentCreated"},
		{wvReload, wv, "Reload"}, {wvAddWebMessage, wv, "AddWebMessageReceived"}, {wvAddNewWindow, wv, "AddNewWindowRequested"},
		{wvExecuteScript, wv, "ExecuteScript"}, {wvPostWebMessageAsJSON, wv, "PostWebMessageAsJson"},
		{ctlMoveFocus, ctl, "MoveFocus"},
		{wvAddResourceRequested, wv, "AddWebResourceRequested"}, {wvAddResourceFilter, wv, "AddWebResourceRequestedFilter"},
		{wv2GetCookieManager, "ICoreWebView2_2", "GetCookieManager"},
		{wv4AddDownloadStarting, "ICoreWebView2_4", "AddDownloadStarting"},
		{wv22AddFilterWithKinds, "ICoreWebView2_22", "AddWebResourceRequestedFilterWithRequestSourceKinds"},
		{ctlPutIsVisible, ctl, "PutIsVisible"}, {ctlPutBounds, ctl, "PutBounds"}, {ctlClose, ctl, "Close"},
		{ctlGetCoreWebView2, ctl, "GetCoreWebView2"}, {ctl2PutBackground, "ICoreWebView2Controller2", "PutDefaultBackgroundColor"},
		{ctl4PutExternalDrop, "ICoreWebView2Controller4", "PutAllowExternalDrop"},
		{envCreateController, env, "CreateCoreWebView2Controller"}, {envCreateResponse, env, "CreateWebResourceResponse"},
		{cmCreateCookie, cm, "CreateCookie"}, {cmAddOrUpdate, cm, "AddOrUpdateCookie"}, {cmDeleteAll, cm, "DeleteAllCookies"},
		{ckPutIsHTTPOnly, ck, "PutIsHttpOnly"}, {ckGetIsHTTPOnly, ck, "GetIsHttpOnly"}, {ckPutSameSite, ck, "PutSameSite"},
		{ckGetSameSite, ck, "GetSameSite"}, {ckPutIsSecure, ck, "PutIsSecure"}, {ckGetIsSecure, ck, "GetIsSecure"},
		{argsGetURI, nav, "GetUri"}, {argsGetURI, "ICoreWebView2NewWindowRequestedEventArgs", "GetUri"},
		{argsGetURI, "ICoreWebView2WebResourceRequest", "GetUri"},
		{navGetRedirected, nav, "GetIsRedirected"}, {navPutCancel, nav, "PutCancel"}, {navGetID, nav, "GetNavigationId"},
		{newWinPutHandled, "ICoreWebView2NewWindowRequestedEventArgs", "PutHandled"},
		{permPutState, "ICoreWebView2PermissionRequestedEventArgs", "PutState"},
		{resGetRequest, "ICoreWebView2WebResourceRequestedEventArgs", "GetRequest"},
		{resPutResponse, "ICoreWebView2WebResourceRequestedEventArgs", "PutResponse"},
		{msgTryGetString, "ICoreWebView2WebMessageReceivedEventArgs", "TryGetWebMessageAsString"},
		{failGetKind, "ICoreWebView2ProcessFailedEventArgs", "GetProcessFailedKind"},
		{doneGetIsSuccess, done, "GetIsSuccess"}, {doneGetWebError, done, "GetWebErrorStatus"}, {doneGetNavID, done, "GetNavigationId"},
		{done2GetHTTPStatus, "ICoreWebView2NavigationCompletedEventArgs2", "GetHttpStatusCode"},
		{dlPutCancel, "ICoreWebView2DownloadStartingEventArgs", "PutCancel"},
		{dlPutHandled, "ICoreWebView2DownloadStartingEventArgs", "PutHandled"},
		// M1: Rahmen
		{wv4AddFrameCreated, "ICoreWebView2_4", "AddFrameCreated"},
		{fcGetFrame, "ICoreWebView2FrameCreatedEventArgs", "GetFrame"},
		{frAddDestroyed, "ICoreWebView2Frame", "AddDestroyed"}, {frIsDestroyed, "ICoreWebView2Frame", "IsDestroyed"},
		{fr2AddNavigationCompleted, "ICoreWebView2Frame2", "AddNavigationCompleted"},
		{fr2ExecuteScript, "ICoreWebView2Frame2", "ExecuteScript"},
	}
	for _, c := range cases {
		if want := slot(c.name, c.meth); c.got != want {
			t.Errorf("%s.%s: Nummer %d, laut Liste %d", c.name, c.meth, c.got, want)
		}
	}
	// Einstellungen: put_X = Nummer, get_X = Nummer-1 (putBool liest so zurück)
	for _, s := range settingsList {
		name := set
		if s.iid != nil {
			name = s.iface
		}
		if want := slot(name, "Put"+s.prop); s.slot != want {
			t.Errorf("%s.Put%s: Nummer %d, laut Liste %d", name, s.prop, s.slot, want)
		}
		if want := slot(name, "Get"+s.prop); s.slot-1 != want {
			t.Errorf("%s.Get%s: Nummer %d, laut Liste %d", name, s.prop, s.slot-1, want)
		}
	}
}

// M3: scheitert die Selbstprüfung, löscht die Ansicht ihre Cookies (Ausweis), BEVOR sie sich als gestört markiert –
// danach tut clearCookies nichts mehr (failed).
func TestGuardFailClearsCookiesFirst(t *testing.T) {
	raw, err := os.ReadFile("webview_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(raw), "\r\n", "\n")
	start := strings.Index(src, "func (v *view) guardFailed(")
	if start < 0 {
		t.Fatal("guardFailed fehlt")
	}
	body := src[start:]
	body = body[:strings.Index(body, "\n}\n")]
	ck, fail := strings.Index(body, "v.clearCookies()"), strings.Index(body, "v.fail(")
	if ck < 0 || fail < 0 || ck > fail {
		t.Fatalf("guardFailed: Cookies (%d) nicht vor fail (%d) gelöscht", ck, fail)
	}
}
