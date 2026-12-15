// Copyright (c) The Conn3x Authors
// SPDX-License-Identifier: MPL-2.0

//go:build unix

package provider

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zclconf/go-cty/cty"

	"github.com/opentofu/opentofu/internal/providers"
)

// A group_vars file linked out of the inventory's directory would lose its
// variables at plan without a word, so the function errors, naming the
// link and never what it points at.
func TestInventoryFunctionLinkOut(t *testing.T) {
	base := t.TempDir()
	inv, outside := filepath.Join(base, "inv"), filepath.Join(base, "canary_target.yml")
	if err := os.MkdirAll(filepath.Join(inv, "group_vars"), 0o755); err != nil {
		t.Fatal(err)
	}
	for p, s := range map[string]string{filepath.Join(inv, "hosts.ini"): "[prod]\nweb1\n", outside: "ansible_user: canary_user\n"} {
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(inv, "group_vars", "prod.yml")); err != nil {
		t.Fatal(err)
	}
	p, _ := New()
	resp := p.CallFunction(ctx, providers.CallFunctionRequest{Name: "inventory", Arguments: []cty.Value{cty.StringVal(filepath.Join(inv, "hosts.ini")), cty.StringVal("prod")}})
	want := "inventory: " + filepath.Join(inv, "group_vars", "prod.yml") + ": a link out of the inventory's directory"
	if resp.Error == nil || !strings.Contains(resp.Error.Error(), want) || strings.Contains(resp.Error.Error(), "canary") {
		t.Fatalf("error = %v, want %q", resp.Error, want)
	}
}
