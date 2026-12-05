package schoner

import (
	"encoding/json"
	"regexp"
	"testing"
)

func TestContractJSON(t *testing.T) {
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(ProgramVersion) {
		t.Errorf("ProgramVersion %q", ProgramVersion)
	}
	cases := []struct {
		name string
		v    any
		want string
		dst  any
	}{
		{"PairRequest", PairRequest{Code: "c", Name: "n", Version: "1.0.0", OS: "w", PrevDeviceID: "d", PrevSecret: "s"},
			`{"code":"c","name":"n","version":"1.0.0","os":"w","prev_device_id":"d","prev_secret":"s"}`, &PairRequest{}},
		{"PairResponse", PairResponse{DeviceID: "d", Secret: "s", Profile: "p"},
			`{"device_id":"d","secret":"s","profile":"p"}`, &PairResponse{}},
		{"LoginRequest", LoginRequest{Secret: "s", Version: "1.0.0", OS: "w"},
			`{"secret":"s","version":"1.0.0","os":"w"}`, &LoginRequest{}},
		{"LoginResponse", LoginResponse{Pass: "p", Exp: 5, RenewAfter: 1800, Profile: "x", Server: "0.1.2", Allow: []string{"https://a"},
			Program: &ProgramInfo{Version: "1.0.1", SHA256: "ab", Size: 7, Signed: true}},
			`{"pass":"p","exp":5,"renew_after":1800,"profile":"x","server_version":"0.1.2","allow":["https://a"],"program":{"version":"1.0.1","sha256":"ab","size":7,"signed":true}}`, &LoginResponse{}},
		{"LoginResponseOhneProgramm", LoginResponse{Allow: []string{}},
			`{"pass":"","exp":0,"renew_after":0,"profile":"","server_version":"","allow":[]}`, &LoginResponse{}},
		{"ErrorResponse", ErrorResponse{Error: "e", Kind: "voll"}, `{"error":"e","kind":"voll"}`, &ErrorResponse{}},
		{"ErrorResponseGesperrtVonHand", ErrorResponse{Error: "e", Kind: ErrCodeLocked}, `{"error":"e","kind":"locked"}`, &ErrorResponse{}},
	}
	for _, c := range cases {
		b, err := json.Marshal(c.v)
		if err != nil {
			t.Fatal(c.name, err)
		}
		if string(b) != c.want {
			t.Errorf("%s: %s, erwartet %s", c.name, b, c.want)
		}
		if err := json.Unmarshal([]byte(c.want), c.dst); err != nil {
			t.Fatal(c.name, err)
		}
		b2, _ := json.Marshal(c.dst)
		if string(b2) != c.want {
			t.Errorf("%s Rundreise: %s", c.name, b2)
		}
	}
	if PathPair != "/schoner/pc/koppeln" || PathLogin != "/schoner/pc/anmelden" || PathLogout != "/schoner/pc/abmelden" ||
		PathProgram != "/schoner/pc/programm" || PathShow != "/schoner?pc=1" || FileName != "pdh-bildschirmschoner.scr" {
		t.Error("Wege oder Dateiname weichen ab")
	}
}
