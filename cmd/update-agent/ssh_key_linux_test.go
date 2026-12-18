//go:build linux

package main

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func sshLinuxAcct(t *testing.T) (termAccount, *os.Root) {
	t.Helper()
	oOwner, oChown := sshKeyOwner, sshKeyChown
	sshKeyChown = false
	sshKeyOwner = func(fi os.FileInfo) (string, bool) { return sshFileOwner(fi) }
	t.Cleanup(func() { sshKeyOwner, sshKeyChown = oOwner, oChown })
	home := t.TempDir()
	uid := os.Geteuid()
	acct := termAccount{Name: "t", UID: itoa10(uid), GID: itoa10(os.Getegid()), Home: home}
	r, err := os.OpenRoot(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return acct, r
}

func itoa10(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

// .ssh wird neu mit 0700 angelegt und gehört dem Prozess.
func TestSSHMkdirOwnedCreates(t *testing.T) {
	acct, home := sshLinuxAcct(t)
	if err := sshMkdirOwned(home, acct); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(filepath.Join(acct.Home, ".ssh"))
	if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("%v %v", fi, err)
	}
}

// Liegt an der Stelle von .ssh schon eine Verknüpfung (zum Beispiel auf einen fremden Ordner), wird nichts
// angelegt, nichts übergeben und nichts über die Verknüpfung verändert.
func TestSSHMkdirOwnedRefusesPlantedSymlink(t *testing.T) {
	acct, home := sshLinuxAcct(t)
	other := t.TempDir()
	if err := os.Symlink(other, filepath.Join(acct.Home, ".ssh")); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(other)
	if err := sshMkdirOwned(home, acct); err == nil {
		t.Fatal("trotz Verknüpfung angelegt")
	}
	after, _ := os.Stat(other)
	if before.Mode() != after.Mode() {
		t.Error("Ziel der Verknüpfung verändert")
	}
	if fi, _ := os.Lstat(filepath.Join(acct.Home, ".ssh")); fi == nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Error("Verknüpfung entfernt oder ersetzt")
	}
}

// Ein FIFO statt authorized_keys lässt den Agenten nicht hängen und wird abgelehnt.
func TestSSHReadAuthRefusesFIFOWithoutHanging(t *testing.T) {
	acct, home := sshLinuxAcct(t)
	if err := os.Mkdir(filepath.Join(acct.Home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(acct.Home, ".ssh", "authorized_keys"), 0o600); err != nil {
		t.Skip("Mkfifo nicht möglich:", err)
	}
	sub, err := home.OpenRoot(".ssh")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	done := make(chan error, 1)
	go func() { _, _, e := sshReadAuth(sub, acct); done <- e }()
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("FIFO angenommen")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("hängt am FIFO")
	}
}

// Eine Verknüpfung als authorized_keys wird ausdrücklich abgelehnt (auch wenn sie auf eine normale Datei zeigt).
func TestSSHReadAuthRefusesSymlink(t *testing.T) {
	acct, home := sshLinuxAcct(t)
	_ = os.Mkdir(filepath.Join(acct.Home, ".ssh"), 0o700)
	target := filepath.Join(acct.Home, "elsewhere")
	_ = os.WriteFile(target, []byte("# x\n"), 0o600)
	if err := os.Symlink(target, filepath.Join(acct.Home, ".ssh", "authorized_keys")); err != nil {
		t.Fatal(err)
	}
	sub, _ := home.OpenRoot(".ssh")
	defer sub.Close()
	if _, _, err := sshReadAuth(sub, acct); err == nil {
		t.Fatal("Verknüpfung angenommen")
	}
}
