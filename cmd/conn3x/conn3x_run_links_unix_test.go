// Copyright (c) The Conn3x Authors
// SPDX-License-Identifier: MPL-2.0

//go:build unix

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A group_vars file linked out of the inventory's directory would leave its
// variables unset, which could change who a run logs in as, so run stops
// before any host, naming the link and never what it points at.
func TestRunStopsOnInventoryLinkOut(t *testing.T) {
	base := t.TempDir()
	inv, outside := filepath.Join(base, "inv"), filepath.Join(base, "canary_target.yml")
	if err := os.MkdirAll(filepath.Join(inv, "group_vars"), 0o755); err != nil {
		t.Fatal(err)
	}
	for p, s := range map[string]string{filepath.Join(inv, "hosts.ini"): "[web]\nweb1 ansible_connection=local\n", outside: "ansible_user: canary_user\n"} {
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(inv, "group_vars", "all.yml")); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	code := runRun(context.Background(), runOptions{inventory: filepath.Join(inv, "hosts.ini"), pattern: "all", args: "echo ran", forks: 1}, &out, &errOut)
	want := filepath.Join(inv, "group_vars", "all.yml") + ": a link out of the inventory's directory"
	if code != 1 || out.Len() != 0 || !strings.Contains(errOut.String(), want) || !strings.Contains(errOut.String(), "make it a relative link inside the inventory's directory, or copy the file in") || strings.Contains(errOut.String(), "canary") {
		t.Errorf("exit %d, %q, %q", code, out.String(), errOut.String())
	}
}

// An inventory warning names a file by its path, which could hold a
// terminal control sequence; run escapes it, as convert does.
func TestRunEscapesInventoryWarnings(t *testing.T) {
	inv := t.TempDir()
	if err := os.WriteFile(filepath.Join(inv, "a\x1b[2J.yml"), []byte("web:\n  hosts:\n    web1:\n      ansible_connection: local\n  bogus: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	code := runRun(context.Background(), runOptions{inventory: inv, pattern: "all", args: "true", forks: 1}, &out, &errOut)
	if code != 0 || !strings.Contains(errOut.String(), "has key \"bogus\"") || strings.Contains(errOut.String(), "\x1b") {
		t.Errorf("exit %d, %q", code, errOut.String())
	}
}
