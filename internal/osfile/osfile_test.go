package osfile

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestMain is also the child of TestPassPipe and TestLockExcludesAProcess.
func TestMain(m *testing.M) {
	switch os.Getenv("OSFILE_CHILD") {
	case "pipe":
		var fd uintptr
		for _, c := range os.Args[1] {
			fd = fd*10 + uintptr(c-'0')
		}
		f := os.NewFile(fd, "pipe")
		if _, err := f.WriteString("hello\n"); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	case "lock":
		f, err := OpenNoFollow(os.Args[1], os.O_RDWR, 0)
		if err != nil {
			os.Exit(1)
		}
		ok, err := TryLock(f)
		switch {
		case err != nil:
			os.Exit(1)
		case !ok:
			os.Exit(7)
		}
		os.Exit(0) // the lock goes with the process
	}
	os.Exit(m.Run())
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestOpenNoFollowRefusesALink(t *testing.T) {
	dir := t.TempDir()
	file, link, dirLink := filepath.Join(dir, "file"), filepath.Join(dir, "link"), filepath.Join(dir, "dirlink")
	write(t, file, "secret")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		// a junction needs no privilege, so it is what a script would plant
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", dirLink, dir).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v %s", err, out)
		}
	} else if err := os.Symlink(dir, dirLink); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []int{os.O_RDONLY, os.O_WRONLY | os.O_APPEND | os.O_CREATE, os.O_RDWR | os.O_CREATE} {
		if f, err := OpenNoFollow(link, flag, 0o600); err == nil {
			f.Close()
			t.Errorf("flag %#x: the link was opened", flag)
		}
	}
	if f, err := OpenNoFollow(dirLink, os.O_RDONLY, 0); err == nil {
		f.Close()
		t.Error("the link to a directory was opened")
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "secret" {
		t.Errorf("behind the link: %q, %v", b, err)
	}
	f, err := OpenNoFollow(file, os.O_RDWR|os.O_APPEND|NonBlock, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("+"); err != nil {
		t.Error(err)
	}
	if _, err := OpenNoFollow(filepath.Join(dir, "none"), os.O_RDONLY, 0); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file: %v", err)
	}
}

// openToOthers makes a directory everybody can read, as C:\state or a
// directory made under umask 0 is.
func openToOthers(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "open")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("icacls", dir, "/grant", "*S-1-1-0:(OI)(CI)R").CombinedOutput(); err != nil {
			t.Fatalf("icacls: %v %s", err, out)
		}
	} else if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func privacy(t *testing.T, path string) (only, mine bool) {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return OwnerOnly(path, fi), Mine(path, fi)
}

func TestPrivacy(t *testing.T) {
	open := openToOthers(t)
	if only, mine := privacy(t, open); only || !mine {
		t.Fatalf("a directory open to all: owner only %v, mine %v", only, mine)
	}
	// What is made below it is private, and so is a file put in there.
	dir := filepath.Join(open, "state", "watchdeck")
	if err := MkdirPrivate(dir); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "token")
	write(t, file, "x")
	for _, p := range []string{filepath.Dir(dir), dir, file} {
		if only, mine := privacy(t, p); !only || !mine {
			t.Errorf("%s: owner only %v, mine %v", p, only, mine)
		}
	}
	if err := MkdirPrivate(dir); err != nil {
		t.Errorf("a second time: %v", err)
	}
	// One that was there is left alone, until it is tightened.
	if err := MkdirPrivate(open); err != nil {
		t.Fatal(err)
	}
	if only, _ := privacy(t, open); only {
		t.Error("MkdirPrivate changed a directory that was there")
	}
	if err := MakePrivate(open); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Lstat(open)
	if !PrivateDir(open, fi) {
		t.Error("MakePrivate left the directory open")
	}
	if err := MkdirPrivate(filepath.Join(file, "below")); err == nil {
		t.Error("a directory was made below a file")
	}
}

func TestLockExcludesAProcess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	f, err := OpenNoFollow(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	child := func() int {
		cmd := exec.Command(os.Args[0], path)
		cmd.Env = append(os.Environ(), "OSFILE_CHILD=lock")
		_ = cmd.Run()
		return cmd.ProcessState.ExitCode()
	}
	if ok, err := LockWithin(f, time.Second, time.Millisecond); !ok || err != nil {
		t.Fatalf("LockWithin: %v %v", ok, err)
	}
	if got := child(); got != 7 {
		t.Errorf("another process while the lock is held: exit %d, want 7", got)
	}
	// The lock keeps nobody from reading or writing the file itself.
	write(t, path, "text")
	if b, err := os.ReadFile(path); err != nil || string(b) != "text" {
		t.Errorf("reading a locked file: %q %v", b, err)
	}
	g, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if ok, err := LockWithin(g, 20*time.Millisecond, time.Millisecond); ok || err != nil {
		t.Errorf("a second handle: %v %v", ok, err)
	}
	Unlock(f)
	if got := child(); got != 0 {
		t.Errorf("another process after Unlock: exit %d", got)
	}
	if err := Lock(g); err != nil { // the child's lock went with it
		t.Error(err)
	}
}

// TestRenameOverAnOpenFile: a reader that has the old file open for a moment
// does not make a writer fail.
func TestRenameOverAnOpenFile(t *testing.T) {
	dir := t.TempDir()
	dst, src := filepath.Join(dir, "state.json"), filepath.Join(dir, "tmp")
	write(t, dst, "old")
	write(t, src, "new")
	f, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(40*time.Millisecond, func() { f.Close() })
	if err := Rename(src, dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "new" {
		t.Errorf("after the rename: %q", b)
	}
	if err := Rename(src, dst); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing source: %v", err)
	}
}

func TestIDFollowsTheFile(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	write(t, a, "1")
	was, ok := ID(a)
	if !ok {
		t.Fatal("no id")
	}
	if err := os.Rename(a, b); err != nil {
		t.Fatal(err)
	}
	write(t, a, "1")
	moved, _ := ID(b)
	fresh, _ := ID(a)
	if moved != was || fresh == was {
		t.Errorf("was %v, moved %v, new %v", was, moved, fresh)
	}
	if _, ok := ID(filepath.Join(dir, "none")); ok {
		t.Error("a missing file has an id")
	}
}

func TestPassPipe(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "OSFILE_CHILD=pipe")
	cmd.SysProcAttr = Detached()
	fd, err := PassPipe(cmd, w)
	if err != nil {
		t.Fatal(err)
	}
	digits := ""
	for n := fd; n > 0; n /= 10 {
		digits = string(rune('0'+n%10)) + digits
	}
	cmd.Args = append(cmd.Args, digits)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w.Close()
	buf := make([]byte, 16)
	n, _ := r.Read(buf)
	if got := string(buf[:n]); got != "hello\n" {
		t.Errorf("read %q from the child", got)
	}
	if err := cmd.Wait(); err != nil {
		t.Error(err)
	}
}

func TestExecutable(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(self)
	if err != nil || !Executable(self, fi) {
		t.Errorf("%s is not seen as a program (%v)", self, err)
	}
	p := filepath.Join(t.TempDir(), "notes.txt")
	write(t, p, strings.Repeat("x", 3))
	if fi, _ := os.Stat(p); Executable(p, fi) {
		t.Error("a text file is seen as a program")
	}
}
