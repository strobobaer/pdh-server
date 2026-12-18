package web

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSafeJoin(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	for rel, wantErr := range map[string]bool{
		"": false, "a": false, "a/b": false, "/a/b": false, "a/../a": false,
		"../x": false, "../../etc/passwd": false, "a/../../x": false, // ".." wird an der Wurzel abgeschnitten, nie hinaus
		`..\..\x`: false, "a/./b": false,
		"C:/Windows": true, `C:\Windows`: true, `\\server\share`: true, "a\x00b": true,
	} {
		got, err := safeJoin(root, rel)
		if (err != nil) != wantErr {
			t.Errorf("%q: Fehler %v, erwartet %v", rel, err, wantErr)
			continue
		}
		if err == nil && !pathInside(root, got) {
			t.Errorf("%q führt nach %s, außerhalb von %s", rel, got, root)
		}
	}
}

func TestSafeJoinSymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Verknüpfungen brauchen unter Windows Sonderrechte")
	}
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := safeJoin(root, "link"); err == nil {
		t.Error("Verknüpfung nach außen wurde zugelassen")
	}
	if _, err := safeJoin(root, "link/neu/datei.txt"); err == nil {
		t.Error("Datei hinter einer Verknüpfung nach außen wurde zugelassen")
	}
	if pathInside(root, filepath.Join(root, "link")) {
		t.Error("pathInside folgt der Verknüpfung nicht")
	}
}

func TestResolveDataPathErr(t *testing.T) {
	data, other := t.TempDir(), t.TempDir()
	old := currentDriveRoles.Load()
	currentDriveRoles.Store(&driveRoles{Data: data})
	defer currentDriveRoles.Store(old)

	if p, err := resolveDataPathErr("export/x.xlsx"); err != nil || p != filepath.Join(data, "export", "x.xlsx") {
		t.Errorf("relativ: %q %v", p, err)
	}
	if p, err := resolveDataPathErr("../../etc/passwd"); err != nil || !pathInside(data, p) {
		t.Errorf("relativ mit ..: %q %v (muss im Datenspeicher bleiben)", p, err)
	}
	if _, err := resolveDataPathErr(`C:\Windows\x.xlsx`); err == nil && runtime.GOOS != "windows" {
		t.Error("Windows-Pfad zugelassen")
	}
	if _, err := resolveDataPathErr("a\x00b"); err == nil {
		t.Error("NUL zugelassen")
	}
	if p, err := resolveDataPathErr(filepath.Join(data, "a.csv")); err != nil || p == "" {
		t.Errorf("absolut im Datenspeicher: %v", err)
	}
	if runtime.GOOS != "windows" {
		for _, p := range []string{"/etc/passwd", "/proc/self/environ", "/root/x.csv", "/var/lib/postgresql/x", "/usr/bin/x"} {
			if _, err := resolveDataPathErr(p); err == nil {
				t.Errorf("%s zugelassen", p)
			}
		}
		t.Setenv("PDH_FILE_ROOTS_STRICT", "1")
		if _, err := resolveDataPathErr(filepath.Join(other, "x.csv")); err == nil {
			t.Error("strenger Modus: Pfad außerhalb der Laufwerke zugelassen")
		}
	}
	if p, err := resolveDataPathErr(""); err != nil || p != "" {
		t.Errorf("leer: %q %v", p, err)
	}
}

func TestRestoreFilesZipSlipAndLimits(t *testing.T) {
	build := func(entries map[string]string) *zip.Reader {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for n, c := range entries {
			w, _ := zw.Create(n)
			w.Write([]byte(c))
		}
		zw.Close()
		zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		if err != nil {
			t.Fatal(err)
		}
		return zr
	}
	dir := t.TempDir()
	if _, err := restoreFiles(build(map[string]string{"files/uploads/../../evil.txt": "x"}), "files/uploads/", filepath.Join(dir, "uploads")); err == nil {
		t.Error("Zip-Slip nicht abgewiesen")
	}
	if _, err := os.Stat(filepath.Join(dir, "evil.txt")); err == nil {
		t.Error("Datei außerhalb geschrieben")
	}
	if n, err := restoreFiles(build(map[string]string{"files/uploads/a/b.txt": "ok"}), "files/uploads/", filepath.Join(dir, "uploads")); err != nil || n != 1 {
		t.Errorf("gültiger Eintrag: %d %v", n, err)
	}
	t.Setenv("PDH_BACKUP_UNPACK_MAX_GB", "1")
	if backupUnpackLimit() != 1<<30 {
		t.Errorf("Grenze %d", backupUnpackLimit())
	}
	if backupUploadLimit() != 20<<30 {
		t.Errorf("Upload-Grenze %d", backupUploadLimit())
	}
}
