// Copyright (c) The Conn3x Authors
// SPDX-License-Identifier: MPL-2.0

package system

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/opentofu/opentofu/internal/conn3x/modules"
	"github.com/opentofu/opentofu/internal/conn3x/transport/ssh"
)

func TestSysctl(t *testing.T) {
	s := Sysctl{Key: "net.ipv4.ip_local_port_range", Value: "1024   65000"}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := s.Path(); got != "/etc/sysctl.d/90-conn3x-net.ipv4.ip_local_port_range.conf" {
		t.Fatalf("path = %s", got)
	}
	if got := s.Content(); got != "# Managed by Conn3x.\nnet.ipv4.ip_local_port_range = 1024 65000\n" {
		t.Fatalf("content = %q", got)
	}
	// sysctl -n separates multi-value settings with tabs.
	if !s.Matches("1024\t65000\n") || s.Matches("32768\t60999\n") {
		t.Fatal("Matches compares the wrong thing")
	}
	if got := (Sysctl{Key: "net.ipv4.conf.eth0/100.rp_filter", Value: "1"}).Path(); strings.Count(got, "/") != 3 {
		t.Fatalf("a / in the key leaked into the file name: %s", got)
	}
	for _, bad := range []Sysctl{
		{Key: "", Value: "1"},
		{Key: "ip_forward", Value: "1"},
		{Key: "net.ipv4.ip_forward; reboot", Value: "1"},
		{Key: "net/../../etc", Value: "1"},
		{Key: "net.ipv4.ip_forward", Value: ""},
		{Key: "net.ipv4.ip_forward", Value: "1\nkernel.panic = 1"},
	} {
		if bad.Validate() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestValidateHostname(t *testing.T) {
	for _, ok := range []string{"web1", "web-1.example.com", "a", strings.Repeat("a", 63)} {
		if err := ValidateHostname(ok); err != nil {
			t.Errorf("rejected %q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "-web", "web-", "web_1", "web 1", "web..example", strings.Repeat("a", 64), strings.Repeat("a.", 33)} {
		if ValidateHostname(bad) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestTimezone(t *testing.T) {
	for _, ok := range []string{"UTC", "Europe/Dublin", "America/Argentina/Buenos_Aires", "Etc/GMT+5"} {
		if err := ValidateTimezone(ok); err != nil {
			t.Errorf("rejected %q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "../etc/passwd", "Europe/../../etc", "/UTC", "Europe/", "Europe Dublin"} {
		if ValidateTimezone(bad) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for link, want := range map[string]string{
		"/usr/share/zoneinfo/Europe/Dublin\n": "Europe/Dublin",
		"../usr/share/zoneinfo/Etc/UTC\n":     "Etc/UTC",
		"":                                    "",
	} {
		if got := zoneFromLink(link); got != want {
			t.Errorf("zoneFromLink(%q) = %q, want %q", link, got, want)
		}
	}
}

func TestSysctlKeyIsNotAFlag(t *testing.T) {
	if (Sysctl{Key: "-p/etc/shadow", Value: "1"}).Validate() == nil {
		t.Fatal("accepted a key that sysctl reads as a flag")
	}
}

// sysctlHost answers sysctl -n with live and every other command with
// success, as Ubuntu 24.04 does when the kernel refuses a key.
type sysctlHost struct {
	live string
	ran  []string
}

func (h *sysctlHost) Run(_ context.Context, cmd string, _ []byte) (ssh.Result, error) {
	h.ran = append(h.ran, cmd)
	if strings.HasPrefix(cmd, "sysctl -n ") {
		return ssh.Result{Stdout: []byte(h.live)}, nil
	}
	return ssh.Result{}, nil
}

func TestApplySysctlChecksTheKernelTookTheValue(t *testing.T) {
	s := Sysctl{Key: "net.ipv4.ip_local_port_range", Value: "20000 60999"}
	h := &sysctlHost{live: "32768\t60999\n"}
	err := ApplySysctl(context.Background(), h, s)
	if err == nil || !strings.Contains(err.Error(), `kept "32768 60999"`) {
		t.Fatalf("apply = %v, want it to fail and name the value the kernel kept", err)
	}

	// sysctl -n separates multi-value settings with tabs.
	h = &sysctlHost{live: "20000\t60999\n"}
	if err := ApplySysctl(context.Background(), h, s); err != nil {
		t.Fatal(err)
	}
	if last := h.ran[len(h.ran)-1]; !strings.HasPrefix(last, "sysctl -n ") || !strings.HasPrefix(h.ran[len(h.ran)-2], "sysctl -p ") {
		t.Fatalf("want sysctl -p, then the read-back, last; ran %q", h.ran)
	}
}

func TestLocale(t *testing.T) {
	for _, ok := range []string{"C", "C.UTF-8", "POSIX", "en_US.UTF-8", "en_GB.utf8", "de_DE", "sr_RS@latin", "ast_ES.UTF-8"} {
		if err := ValidateLocale(ok); err != nil {
			t.Errorf("%q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "en US", "en_US.UTF-8;rm -rf /", "../etc", "LANG=en_US"} {
		if ValidateLocale(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	// locale -a spells the same locale differently from LANG.
	for a, b := range map[string]string{"en_US.UTF-8": "en_US.utf8", "C.UTF-8": "C.utf8", "de_DE": "de_DE"} {
		if NormalizeLocale(a) != NormalizeLocale(b) {
			t.Errorf("%q and %q should match", a, b)
		}
	}
	if NormalizeLocale("en_US.UTF-8") == NormalizeLocale("en_GB.UTF-8") {
		t.Error("different locales matched")
	}
}

func TestReadLocale(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "locale.conf"), []byte("# set by hand\nLANG=\"en_GB.UTF-8\"\nLC_TIME=C\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := langFrom(readFileString(t, filepath.Join(dir, "locale.conf"))); got != "en_GB.UTF-8" {
		t.Fatalf("langFrom = %q", got)
	}
	if got := langFrom("LC_ALL=C\n"); got != "" {
		t.Fatalf("no LANG gives %q", got)
	}
}

func readFileString(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestApplyLocaleBuildsOnlyThatLocale guards #2272: a bare locale-gen
// deletes every compiled locale /etc/locale.gen doesn't list.
func TestApplyLocaleBuildsOnlyThatLocale(t *testing.T) {
	h := &sysctlHost{}
	if err := ApplyLocale(context.Background(), h, "sr_RS.UTF-8@latin"); err != nil {
		t.Fatal(err)
	}
	script := h.ran[0]
	if !strings.Contains(script, "\nwant='sr_RS.UTF-8@latin'\n") {
		t.Fatalf("locale not quoted into the script:\n%s", script)
	}
	if !strings.Contains(script, `localedef -i "$input" -c -f "$charset" ${alias:+-A "$alias"} "$want"`) {
		t.Fatalf("no localedef for just the one locale:\n%s", script)
	}
	if !strings.Contains(script, `if [ -z "$charset" ]; then`) {
		t.Fatalf("a locale.gen line with no charset must fail, not build as ASCII:\n%s", script)
	}
	if regexp.MustCompile(`(?m)^\s*locale-gen\s*(>|$)`).MatchString(script) {
		t.Fatalf("script still runs a bare locale-gen:\n%s", script)
	}
	if strings.Contains(script, "%!") {
		t.Fatalf("format error in script:\n%s", script)
	}
	if ApplyLocale(context.Background(), h, "de_DE.UTF-8'; rm -rf /'") == nil || len(h.ran) != 1 {
		t.Fatal("an unsafe locale name reached the host")
	}
}

func TestLocaleListHas(t *testing.T) {
	out := "C\nC.utf8\nPOSIX\nde_DE.utf8\nde_DE.iso88591\nde_DE.utf8@euro\nsr_RS@latin\n"
	for _, want := range []string{
		"C", "C.UTF-8", "C.utf8", "POSIX",
		"de_DE.UTF-8", "de_DE.utf8", "de_DE.UTF8",
		"de_DE.ISO-8859-1", "de_DE.iso88591",
		"de_DE.UTF-8@euro", "sr_RS@latin",
	} {
		if !LocaleListHas(out, want) {
			t.Errorf("LocaleListHas missed %q", want)
		}
	}
	for _, missing := range []string{"en_US.UTF-8", "en_GB.UTF-8", "de_DE", "de_DE@euro", "fr_FR.UTF-8"} {
		if LocaleListHas(out, missing) {
			t.Errorf("LocaleListHas matched missing %q", missing)
		}
	}
}

func TestEditLocaleGen(t *testing.T) {
	const base = "# de_DE.UTF-8 is a German locale\n# de_DE.UTF-8 UTF-8\n# de_DE ISO-8859-1\nen_US.UTF-8 UTF-8\n"

	// Uncommenting finds the real entry, not the prose comment above it.
	got, changed := editLocaleGen(base, "de_DE.UTF-8", false)
	if !changed {
		t.Fatal("expected change uncommenting de_DE.UTF-8")
	}
	want := "# de_DE.UTF-8 is a German locale\nde_DE.UTF-8 UTF-8\n# de_DE ISO-8859-1\nen_US.UTF-8 UTF-8\n"
	if got != want {
		t.Fatalf("uncommented =\n%s\nwant:\n%s", got, want)
	}

	// Normalized spelling (de_DE.utf8) matches the commented canonical line.
	gotNorm, changed := editLocaleGen(base, "de_DE.utf8", false)
	if !changed || gotNorm != want {
		t.Fatalf("normalized uncomment changed=%v got:\n%s", changed, gotNorm)
	}

	// Already enabled is a no-op.
	if gotSame, changed := editLocaleGen(want, "de_DE.UTF-8", false); changed || gotSame != want {
		t.Fatalf("already enabled changed=%v", changed)
	}

	// Missing entry is appended with its charset.
	gotAdd, changed := editLocaleGen(base, "fr_FR.UTF-8", false)
	if !changed || !strings.HasSuffix(gotAdd, "fr_FR.UTF-8 UTF-8\n") {
		t.Fatalf("append changed=%v got:\n%s", changed, gotAdd)
	}
	gotISO, changed := editLocaleGen(base, "fr_FR.ISO-8859-1", false)
	if !changed || !strings.HasSuffix(gotISO, "fr_FR.ISO-8859-1 ISO-8859-1\n") {
		t.Fatalf("append ISO changed=%v got:\n%s", changed, gotISO)
	}

	// Absent comments out an active line and leaves already-commented lines alone.
	gotOff, changed := editLocaleGen(want, "de_DE.UTF-8", true)
	if !changed || gotOff != base {
		t.Fatalf("absent changed=%v got:\n%s\nwant:\n%s", changed, gotOff, base)
	}
	if _, changed := editLocaleGen(base, "de_DE.UTF-8", true); changed {
		t.Fatal("absent on already-commented locale should not change")
	}
}

// localeGenHost fakes a host for ApplyLocaleGen unit tests.
type localeGenHost struct {
	locales     []string
	localeGen   string // empty simulates Red Hat (no locale-gen)
	symlink     bool
	fileExists  bool
	fileContent string
	// ignoreGen simulates locale-gen exiting 0 without changing locale -a.
	ignoreGen bool
	ran       []string
}

func (h *localeGenHost) ReadFile(_ context.Context, p string) (modules.FileStat, error) {
	if p != localeGenPath || !h.fileExists {
		return modules.FileStat{}, nil
	}
	return modules.FileStat{
		Exists:  true,
		Regular: true,
		Mode:    0o644,
		Owner:   "root",
		Group:   "root",
		Content: []byte(h.fileContent),
	}, nil
}

func (h *localeGenHost) Run(_ context.Context, cmd string, stdin []byte) (ssh.Result, error) {
	h.ran = append(h.ran, cmd)
	switch {
	case cmd == "locale -a":
		return ssh.Result{Stdout: []byte(strings.Join(h.locales, "\n") + "\n")}, nil
	case strings.Contains(cmd, "command -v locale-gen"):
		if h.symlink {
			return ssh.Result{Stdout: []byte("symlink\n")}, nil
		}
		if h.localeGen == "" {
			return ssh.Result{}, nil
		}
		return ssh.Result{Stdout: []byte(h.localeGen + "\n")}, nil
	case strings.Contains(cmd, `cat > "$tmp"`):
		h.fileExists = true
		h.fileContent = string(stdin)
		return ssh.Result{}, nil
	case strings.Contains(cmd, "locale-gen"):
		if h.ignoreGen {
			return ssh.Result{}, nil
		}
		// Rebuild locales from uncommented lines in /etc/locale.gen, keeping
		// built-ins C, C.utf8 and POSIX.
		next := []string{"C", "C.utf8", "POSIX"}
		if h.fileExists {
			for _, line := range strings.Split(h.fileContent, "\n") {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" || strings.HasPrefix(trimmed, "#") {
					continue
				}
				fields := strings.Fields(trimmed)
				if len(fields) >= 1 {
					next = append(next, NormalizeLocale(fields[0]))
				}
			}
		}
		h.locales = next
		return ssh.Result{}, nil
	}
	return ssh.Result{}, nil
}

func TestApplyLocaleGen(t *testing.T) {
	ctx := context.Background()

	t.Run("invalid name rejected before running commands", func(t *testing.T) {
		h := &localeGenHost{}
		if err := ApplyLocaleGen(ctx, h, LocaleGen{Name: "de_DE;rm -rf /"}); err == nil {
			t.Fatal("accepted invalid locale name")
		}
		if len(h.ran) != 0 {
			t.Fatalf("ran commands for invalid name: %v", h.ran)
		}
	})

	t.Run("already present is a no-op", func(t *testing.T) {
		h := &localeGenHost{locales: []string{"C", "C.utf8", "de_DE.utf8"}}
		if err := ApplyLocaleGen(ctx, h, LocaleGen{Name: "de_DE.UTF-8"}); err != nil {
			t.Fatal(err)
		}
		if len(h.ran) != 1 {
			t.Fatalf("expected only locale -a, ran: %v", h.ran)
		}
	})

	t.Run("debian generates and removes", func(t *testing.T) {
		h := &localeGenHost{
			locales:     []string{"C", "C.utf8", "POSIX"},
			localeGen:   "/usr/sbin/locale-gen",
			fileExists:  true,
			fileContent: "# de_DE.UTF-8 UTF-8\n",
		}
		if err := ApplyLocaleGen(ctx, h, LocaleGen{Name: "de_DE.UTF-8"}); err != nil {
			t.Fatal(err)
		}
		if h.fileContent != "de_DE.UTF-8 UTF-8\n" {
			t.Fatalf("fileContent = %q", h.fileContent)
		}
		if !LocaleListHas(strings.Join(h.locales, "\n"), "de_DE.UTF-8") {
			t.Fatalf("locales = %v", h.locales)
		}
		if err := ApplyLocaleGen(ctx, h, LocaleGen{Name: "de_DE.UTF-8", Absent: true}); err != nil {
			t.Fatal(err)
		}
		if h.fileContent != "# de_DE.UTF-8 UTF-8\n" {
			t.Fatalf("after absent fileContent = %q", h.fileContent)
		}
		if LocaleListHas(strings.Join(h.locales, "\n"), "de_DE.UTF-8") {
			t.Fatalf("locale still present: %v", h.locales)
		}
	})

	t.Run("redhat missing locale names glibc-langpack package", func(t *testing.T) {
		h := &localeGenHost{locales: []string{"C", "C.utf8", "POSIX"}}
		err := ApplyLocaleGen(ctx, h, LocaleGen{Name: "de_DE.UTF-8"})
		if err == nil || !strings.Contains(err.Error(), "glibc-langpack-de") {
			t.Fatalf("err = %v, want glibc-langpack-de hint", err)
		}
	})

	t.Run("redhat absent names glibc-langpack package", func(t *testing.T) {
		h := &localeGenHost{locales: []string{"C", "C.utf8", "de_DE.utf8"}}
		err := ApplyLocaleGen(ctx, h, LocaleGen{Name: "de_DE.UTF-8", Absent: true})
		if err == nil || !strings.Contains(err.Error(), "glibc-langpack-de") {
			t.Fatalf("err = %v, want glibc-langpack-de hint", err)
		}
	})

	t.Run("read-back failure restores /etc/locale.gen", func(t *testing.T) {
		const orig = "# zz_ZZ.UTF-8 UTF-8\n"
		h := &localeGenHost{
			locales:     []string{"C", "C.utf8", "POSIX"},
			localeGen:   "/usr/sbin/locale-gen",
			fileExists:  true,
			fileContent: orig,
			ignoreGen:   true,
		}
		err := ApplyLocaleGen(ctx, h, LocaleGen{Name: "zz_ZZ.UTF-8"})
		if err == nil || !strings.Contains(err.Error(), "still isn't listed") {
			t.Fatalf("err = %v, want read-back failure", err)
		}
		if h.fileContent != orig {
			t.Fatalf("/etc/locale.gen was not restored: %q", h.fileContent)
		}
	})

	t.Run("refuses symlink /etc/locale.gen", func(t *testing.T) {
		h := &localeGenHost{
			locales:   []string{"C", "C.utf8", "POSIX"},
			localeGen: "/usr/sbin/locale-gen",
			symlink:   true,
		}
		err := ApplyLocaleGen(ctx, h, LocaleGen{Name: "de_DE.UTF-8"})
		if err == nil || !strings.Contains(err.Error(), "symbolic link") {
			t.Fatalf("err = %v, want symbolic link error", err)
		}
	})
}
