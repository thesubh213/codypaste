package appopen

import (
	"errors"
	"runtime"
	"testing"
)

func TestCommandFor(t *testing.T) {
	cases := []struct {
		goos, wantCmd string
		wantLen       int
	}{
		{"windows", "rundll32", 2},
		{"darwin", "open", 1},
		{"linux", "xdg-open", 1},
		{"freebsd", "xdg-open", 1},
	}
	for _, c := range cases {
		cmd, args := commandFor(c.goos, "https://example.test/x")
		if cmd != c.wantCmd || len(args) != c.wantLen {
			t.Fatalf("%s -> %q %v", c.goos, cmd, args)
		}
		if args[len(args)-1] != "https://example.test/x" {
			t.Fatalf("%s args = %v", c.goos, args)
		}
		if c.goos == "windows" && args[0] != "url.dll,FileProtocolHandler" {
			t.Fatalf("windows first arg = %q", args[0])
		}
	}
}

func TestURLLaunches(t *testing.T) {
	oldLook, oldStart := lookPath, startCommand
	t.Cleanup(func() { lookPath, startCommand = oldLook, oldStart })
	lookPath = func(file string) (string, error) { return "/fake/" + file, nil }
	var gotName string
	var gotArgs []string
	startCommand = func(name string, args ...string) error {
		gotName, gotArgs = name, args
		return nil
	}
	if err := URL("https://example.test/pad"); err != nil {
		t.Fatal(err)
	}
	wantCmd, wantArgs := commandFor(runtime.GOOS, "https://example.test/pad")
	if gotName != wantCmd || len(gotArgs) != len(wantArgs) || gotArgs[len(gotArgs)-1] != "https://example.test/pad" {
		t.Fatalf("launched %q %v", gotName, gotArgs)
	}
}

func TestURLErrors(t *testing.T) {
	oldLook, oldStart := lookPath, startCommand
	t.Cleanup(func() { lookPath, startCommand = oldLook, oldStart })

	lookPath = func(string) (string, error) { return "", errors.New("not found") }
	if err := URL("https://x"); err == nil {
		t.Fatal("missing opener should fail")
	}

	lookPath = func(file string) (string, error) { return file, nil }
	startCommand = func(string, ...string) error { return errors.New("spawn failed") }
	if err := URL("https://x"); err == nil {
		t.Fatal("start failure should propagate")
	}
}

func TestDefaultStartCommand(t *testing.T) {
	// Exercise the real command runner with a process that exits immediately.
	// Other tests restore the package hook before returning.
	var err error
	if runtime.GOOS == "windows" {
		err = startCommand("cmd", "/c", "exit", "0")
	} else {
		err = startCommand("true")
	}
	if err != nil {
		t.Fatalf("default startCommand: %v", err)
	}
}

func TestSupportedForEachOS(t *testing.T) {
	oldLook := lookPath
	t.Cleanup(func() { lookPath = oldLook })
	lookPath = func(string) (string, error) { return "", errors.New("missing") }
	if !supported("windows") || !supported("darwin") {
		t.Fatal("windows and darwin always have an opener")
	}
	if supported("linux") {
		t.Fatal("linux without xdg-open should be unsupported")
	}
	lookPath = func(file string) (string, error) { return file, nil }
	if !supported("linux") {
		t.Fatal("linux with xdg-open should be supported")
	}
	if Supported() != supported(runtime.GOOS) {
		t.Fatal("Supported should reflect the runtime OS")
	}
}
