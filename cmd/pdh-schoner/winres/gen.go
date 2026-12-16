//go:build ignore

// Erzeugt cmd/pdh-schoner/rsrc_windows_amd64.syso (Name, Symbol, Versionsangaben, Manifest).
// Aufruf aus dem Hauptverzeichnis: go run cmd/pdh-schoner/winres/gen.go [Zieldatei]
// Die Erzeugung ist deterministisch (TestSysoUpToDate vergleicht die Bytes).
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"unicode/utf16"

	"github.com/tc-hib/winres"
	"github.com/tc-hib/winres/version"

	"pdh/internal/schoner"
)

const productTitle = "PDH-Bildschirmschoner" // Zeichenfolge 1: Windows zeigt sie in der Auswahl

func main() {
	out := filepath.Join("cmd", "pdh-schoner", "rsrc_windows_amd64.syso")
	if len(os.Args) > 1 {
		out = os.Args[1]
	}
	if err := run(out); err != nil {
		fmt.Fprintln(os.Stderr, "winres:", err)
		os.Exit(1)
	}
}

func run(out string) error {
	rs := &winres.ResourceSet{}

	f, err := os.Open(filepath.Join("cmd", "pdh-schoner", "winres", "icon.png"))
	if err != nil {
		return err
	}
	img, err := png.Decode(f)
	f.Close()
	if err != nil {
		return err
	}
	icon, err := winres.NewIconFromImages([]image.Image{img})
	if err != nil {
		return err
	}
	if err := rs.SetIcon(winres.Name("APP"), icon); err != nil {
		return err
	}

	rs.SetManifest(winres.AppManifest{
		Description:    productTitle,
		ExecutionLevel: winres.AsInvoker,
		DPIAwareness:   winres.DPIPerMonitorV2,
	})

	if err := rs.Set(winres.RT_STRING, winres.ID(1), winres.LCIDDefault, stringBlock(productTitle)); err != nil {
		return err
	}

	vi := version.Info{}
	vi.SetFileVersion(schoner.ProgramVersion + ".0")
	vi.SetProductVersion(schoner.ProgramVersion + ".0")
	for k, v := range map[string]string{
		version.CompanyName:      "",
		version.ProductName:      "PDH",
		version.FileDescription:  productTitle,
		version.FileVersion:      schoner.ProgramVersion,
		version.ProductVersion:   schoner.ProgramVersion,
		version.OriginalFilename: "pdh-bildschirmschoner.scr",
		version.InternalName:     "pdh-schoner",
	} {
		if err := vi.Set(winres.LCIDDefault, k, v); err != nil {
			return err
		}
	}
	rs.SetVersionInfo(vi)

	var buf bytes.Buffer
	if err := rs.WriteObject(&buf, winres.ArchAMD64); err != nil {
		return err
	}
	return os.WriteFile(out, buf.Bytes(), 0o644)
}

// stringBlock baut den Zeichenfolgenblock 1 (Nummern 0 bis 15): Zeichenfolge 1 trägt den Namen,
// alle anderen sind leer. Jede Zeichenfolge steht mit ihrer Länge (UTF-16-Einheiten) davor.
func stringBlock(name string) []byte {
	var b bytes.Buffer
	for i := 0; i < 16; i++ {
		s := ""
		if i == 1 {
			s = name
		}
		u := utf16.Encode([]rune(s))
		binary.Write(&b, binary.LittleEndian, uint16(len(u)))
		binary.Write(&b, binary.LittleEndian, u)
	}
	return b.Bytes()
}
