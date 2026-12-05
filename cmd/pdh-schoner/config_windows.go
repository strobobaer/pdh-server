//go:build windows

package main

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// dpapiProtector schützt Geheimnisse mit DPAPI im Benutzerbereich, ohne Oberfläche.
type dpapiProtector struct{}

// entropy bindet das Ergebnis an dieses Programm (Programme derselben Person ohne diesen Wert lesen es nicht).
var dpapiEntropy = []byte("PDH-Bildschirmschoner")

func systemProtector() protector { return dpapiProtector{} }

func blob(b []byte) *windows.DataBlob {
	if len(b) == 0 {
		return &windows.DataBlob{}
	}
	return &windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}
}

func (dpapiProtector) Protect(plain []byte) ([]byte, error) {
	if len(plain) == 0 {
		return nil, errors.New("leer")
	}
	var out windows.DataBlob
	if err := windows.CryptProtectData(blob(plain), nil, blob(dpapiEntropy), 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, err
	}
	return takeBlob(&out), nil
}

func (dpapiProtector) Unprotect(enc []byte) ([]byte, error) {
	if len(enc) == 0 {
		return nil, errors.New("leer")
	}
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(blob(enc), nil, blob(dpapiEntropy), 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, err
	}
	return takeBlob(&out), nil
}

// takeBlob kopiert das Ergebnis in den Go-Speicher und gibt den Windows-Speicher frei.
func takeBlob(b *windows.DataBlob) []byte {
	if b.Data == nil {
		return nil
	}
	res := append([]byte(nil), unsafe.Slice(b.Data, b.Size)...)
	_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(b.Data)))
	return res
}

// readPolicy liest die Gruppenrichtlinie (nur lesen): je Wert zuerst HKLM, dann HKCU.
// Software\Policies\PDH\Bildschirmschoner: Server, Verteilcode (Text), NurHauptbildschirm (Zahl, ungleich 0 = ja).
func readPolicy() policy {
	var p policy
	var haveServer, haveCode, haveMain bool
	for _, root := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
		k, err := registry.OpenKey(root, `Software\Policies\PDH\Bildschirmschoner`, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		if !haveServer {
			if s, _, err := k.GetStringValue("Server"); err == nil && s != "" {
				p.Server, haveServer = s, true
			}
		}
		if !haveCode {
			if s, _, err := k.GetStringValue("Verteilcode"); err == nil && s != "" {
				p.Code, haveCode = s, true
			}
		}
		if !haveMain {
			if n, _, err := k.GetIntegerValue("NurHauptbildschirm"); err == nil {
				p.MainOnly, haveMain = n != 0, true
			}
		}
		k.Close()
	}
	return p
}

// localAppDataFallback: Ordner Local über Windows selbst, wenn LOCALAPPDATA fehlt (nie Roaming).
func localAppDataFallback() string {
	d, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return ""
	}
	return d
}
