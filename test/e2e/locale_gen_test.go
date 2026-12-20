// Copyright (c) The Conn3x Authors
// SPDX-License-Identifier: MPL-2.0

//go:build e2e

package e2e

import (
	"strings"
	"testing"
)

type localeGenVars struct{ Port, KeyFile, KnownHosts, Package, Locale, State string }

func TestLocaleGen(t *testing.T) {
	for _, image := range []string{"ubuntu2404", "debian13"} {
		t.Run(image, func(t *testing.T) {
			h := startHost(t, image)
			langBefore := h.exec("", "sh", "-c", "grep '^LANG=' /etc/default/locale /etc/locale.conf 2>/dev/null || true")

			w := newWorkdir(t, "locale_gen")
			w.writeAs("main.circuit.hcl", localeGenVars{h.port, h.keyFile, h.knownHosts, "locales", "de_DE.UTF-8", "present"})
			w.mustConn3x("init", "-no-color")
			w.mustConn3x("apply", "-auto-approve", "-no-color")

			if got := strings.ToLower(h.exec("", "locale", "-a")); !strings.Contains(got, "de_de.utf8") {
				t.Fatalf("de_DE.UTF-8 wasn't generated; locale -a:\n%s", got)
			}
			if langAfter := h.exec("", "sh", "-c", "grep '^LANG=' /etc/default/locale /etc/locale.conf 2>/dev/null || true"); langAfter != langBefore {
				t.Fatalf("LANG changed: before %q, after %q", langBefore, langAfter)
			}
			if out := w.mustConn3x("plan", "-no-color"); !strings.Contains(out, "No changes.") {
				t.Fatalf("plan after apply:\n%s", out)
			}

			// Removing the locale updates in place and leaves locale -a without it.
			w.writeAs("main.circuit.hcl", localeGenVars{h.port, h.keyFile, h.knownHosts, "locales", "de_DE.UTF-8", "absent"})
			out := w.mustConn3x("plan", "-no-color")
			if !strings.Contains(out, `conn3x_locale_gen.lang__gen["box"] will be updated in-place`) {
				t.Fatalf("state=absent not planned as an update:\n%s", out)
			}
			w.mustConn3x("apply", "-auto-approve", "-no-color")
			if got := strings.ToLower(h.exec("", "locale", "-a")); strings.Contains(got, "de_de.utf8") {
				t.Fatalf("de_DE.UTF-8 is still listed after absent; locale -a:\n%s", got)
			}
			if out := w.mustConn3x("plan", "-no-color"); !strings.Contains(out, "No changes.") {
				t.Fatalf("plan after absent:\n%s", out)
			}
		})
	}

	t.Run("rocky10", func(t *testing.T) {
		h := startHost(t, "rocky10")
		w := newWorkdir(t, "locale_gen")
		w.writeAs("main.circuit.hcl", localeGenVars{h.port, h.keyFile, h.knownHosts, "", "de_DE.UTF-8", "present"})
		w.mustConn3x("init", "-no-color")
		out, code := w.conn3x("apply", "-auto-approve", "-no-color")
		if code == 0 {
			t.Fatalf("expected apply to fail without glibc-langpack-de:\n%s", out)
		}
		if !strings.Contains(out, "glibc-langpack-de") {
			t.Fatalf("failure didn't name glibc-langpack-de:\n%s", out)
		}
	})
}
