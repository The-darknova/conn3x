// Copyright (c) The Conn3x Authors
// SPDX-License-Identifier: MPL-2.0

// Package system sets host-wide basics: kernel parameters, the hostname and
// the time zone.
package system

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/opentofu/opentofu/internal/conn3x/modules"
	"github.com/opentofu/opentofu/internal/conn3x/modules/file"
	"github.com/opentofu/opentofu/internal/conn3x/transport/ssh"
)

var sysctlKey = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*([./][A-Za-z0-9_-]+)+$`)

// Sysctl is one kernel parameter, kept in its own file in /etc/sysctl.d.
type Sysctl struct{ Key, Value string }

// Validate checks a Sysctl before anything is written.
func (s Sysctl) Validate() error {
	if !sysctlKey.MatchString(s.Key) {
		return fmt.Errorf("name %q is not a sysctl key such as net.ipv4.ip_forward", s.Key)
	}
	if strings.TrimSpace(s.Value) == "" {
		return errors.New("value must not be empty")
	}
	if strings.ContainsAny(s.Value, "\r\n") {
		return errors.New("value must be a single line")
	}
	return nil
}

// Path is the drop-in file that keeps the setting across reboots. A / in a
// key (an interface name such as eth0/100) is not allowed in a file name.
func (s Sysctl) Path() string {
	return "/etc/sysctl.d/90-conn3x-" + strings.ReplaceAll(s.Key, "/", "_") + ".conf"
}

// Content renders the drop-in file.
func (s Sysctl) Content() string {
	return fmt.Sprintf("# Managed by Conn3x.\n%s = %s\n", s.Key, normalize(s.Value))
}

// Matches reports whether live, as printed by sysctl -n, is the wanted value.
func (s Sysctl) Matches(live string) bool { return normalize(live) == normalize(s.Value) }

func normalize(v string) string { return strings.Join(strings.Fields(v), " ") }

// ReadSysctl returns the live value of a key.
func ReadSysctl(ctx context.Context, r modules.Runner, key string) (string, error) {
	res, err := r.Run(ctx, "sysctl -n -- "+ssh.Quote(key), nil)
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("sysctl %s: %s", key, strings.TrimSpace(string(res.Stderr)))
	}
	return string(res.Stdout), nil
}

// ApplySysctl writes the drop-in file and loads it into the running kernel.
// Some minimal images, such as Rocky Linux's ubi-init, have no /etc/sysctl.d,
// so it is created first. Some sysctl builds, such as Ubuntu 24.04's, exit 0
// when the kernel refuses a key, so the running value is read back after.
func ApplySysctl(ctx context.Context, r modules.Runner, s Sysctl) error {
	if err := s.Validate(); err != nil {
		return err
	}
	if res, err := r.Run(ctx, "mkdir -p -m 0755 /etc/sysctl.d", nil); err != nil {
		return err
	} else if res.ExitCode != 0 {
		return fmt.Errorf("creating /etc/sysctl.d: %s", strings.TrimSpace(string(res.Stderr)))
	}
	if err := file.Apply(ctx, r, file.Desired{Path: s.Path(), Content: s.Content(), Mode: "0644", Owner: "root", Group: "root"}); err != nil {
		return err
	}
	if err := check(r.Run(ctx, "sysctl -p "+ssh.Quote(s.Path()), nil)); err != nil {
		return err
	}
	live, err := ReadSysctl(ctx, r, s.Key)
	if err != nil {
		return err
	}
	if !s.Matches(live) {
		return fmt.Errorf("the kernel kept %q after loading %s; the key may be read-only on this host, as in a container", normalize(live), s.Path())
	}
	return nil
}

var hostLabel = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

// ValidateHostname checks a name against RFC 1123 and Linux's 64-byte limit.
func ValidateHostname(name string) error {
	if name == "" || len(name) > 64 {
		return fmt.Errorf("hostname %q must be 1 to 64 characters", name)
	}
	for _, label := range strings.Split(name, ".") {
		if !hostLabel.MatchString(label) {
			return fmt.Errorf("hostname %q may only use letters, digits and inner hyphens between dots", name)
		}
	}
	return nil
}

// ReadHostname returns the name in /etc/hostname and the running kernel's.
func ReadHostname(ctx context.Context, r modules.Runner) (static, live string, err error) {
	res, err := r.Run(ctx, "cat /etc/hostname 2>/dev/null; echo; uname -n", nil)
	if err != nil {
		return "", "", err
	}
	lines := strings.Split(strings.TrimSpace(string(res.Stdout)), "\n")
	return strings.TrimSpace(lines[0]), strings.TrimSpace(lines[len(lines)-1]), nil
}

// ApplyHostname sets the hostname now and across reboots.
func ApplyHostname(ctx context.Context, r modules.Runner, name string) error {
	if err := ValidateHostname(name); err != nil {
		return err
	}
	return check(r.Run(ctx, "hostnamectl set-hostname "+ssh.Quote(name), nil))
}

var zoneName = regexp.MustCompile(`^[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+)*$`)

// ValidateTimezone checks the shape of an IANA zone name such as Europe/Dublin.
func ValidateTimezone(zone string) error {
	if !zoneName.MatchString(zone) {
		return fmt.Errorf("time zone %q is not an IANA name such as Europe/Dublin or UTC", zone)
	}
	return nil
}

// ReadTimezone returns the zone /etc/localtime points at, or "" if none.
func ReadTimezone(ctx context.Context, r modules.Runner) (string, error) {
	res, err := r.Run(ctx, "readlink /etc/localtime", nil)
	if err != nil {
		return "", err
	}
	return zoneFromLink(string(res.Stdout)), nil
}

func zoneFromLink(link string) string {
	link = strings.TrimSpace(link)
	if i := strings.Index(link, "zoneinfo/"); i >= 0 {
		return link[i+len("zoneinfo/"):]
	}
	return link
}

// ApplyTimezone points /etc/localtime at the zone. It uses timedatectl where
// systemd-timedated runs, and links the file itself where it does not.
func ApplyTimezone(ctx context.Context, r modules.Runner, zone string) error {
	if err := ValidateTimezone(zone); err != nil {
		return err
	}
	q := ssh.Quote(zone)
	script := fmt.Sprintf(`test -f /usr/share/zoneinfo/%[1]s || { echo "unknown time zone %[1]s; is the tzdata package installed?" >&2; exit 1; }
timedatectl set-timezone %[1]s 2>/dev/null || ln -sfn /usr/share/zoneinfo/%[1]s /etc/localtime || exit 1
if [ -f /etc/timezone ]; then echo %[1]s > /etc/timezone; fi`, q)
	return check(r.Run(ctx, script, nil))
}

var localeName = regexp.MustCompile(`^(C|POSIX|C\.[A-Za-z0-9-]+|[a-z]{2,3}(_[A-Z]{2})?(\.[A-Za-z0-9-]+)?(@[a-z]+)?)$`)

// ValidateLocale checks the shape of a locale name such as en_US.UTF-8.
func ValidateLocale(name string) error {
	if !localeName.MatchString(name) {
		return fmt.Errorf("locale %q is not a name such as en_US.UTF-8 or C.UTF-8", name)
	}
	return nil
}

// NormalizeLocale spells a locale the way locale -a does, so en_US.UTF-8
// and en_US.utf8 compare equal.
func NormalizeLocale(name string) string {
	base, enc, ok := strings.Cut(name, ".")
	if !ok {
		return name
	}
	mod := ""
	if i := strings.Index(enc, "@"); i >= 0 {
		enc, mod = enc[:i], enc[i:]
	}
	return base + "." + strings.ToLower(strings.ReplaceAll(enc, "-", "")) + mod
}

// ReadLocale returns the system's LANG from the file ApplyLocale writes:
// /etc/default/locale where update-locale exists (Debian family), else
// /etc/locale.conf. It returns "" if LANG isn't set.
func ReadLocale(ctx context.Context, r modules.Runner) (string, error) {
	res, err := r.Run(ctx, "if command -v update-locale >/dev/null 2>&1; then cat /etc/default/locale; else cat /etc/locale.conf; fi 2>/dev/null; true", nil)
	if err != nil {
		return "", err
	}
	return langFrom(string(res.Stdout)), nil
}

func langFrom(conf string) string {
	for _, line := range strings.Split(conf, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "LANG="); ok {
			return strings.Trim(v, `"'`)
		}
	}
	return ""
}

// LocaleGen is one locale generated on the host without changing LANG.
type LocaleGen struct {
	Name   string
	Absent bool
}

// Validate checks a LocaleGen before anything runs on the host.
func (g LocaleGen) Validate() error {
	return ValidateLocale(g.Name)
}

// LocaleListHas reports whether output from locale -a lists name, comparing
// encodings the way locale -a spells them (for example de_DE.utf8 matches
// de_DE.UTF-8).
func LocaleListHas(output, name string) bool {
	want := NormalizeLocale(name)
	for _, line := range strings.Split(output, "\n") {
		if line = strings.TrimSpace(line); line != "" && NormalizeLocale(line) == want {
			return true
		}
	}
	return false
}

// ReadLocaleGen reports whether locale -a lists name on the host.
func ReadLocaleGen(ctx context.Context, r modules.Runner, name string) (bool, error) {
	if err := ValidateLocale(name); err != nil {
		return false, err
	}
	res, err := r.Run(ctx, "locale -a", nil)
	if err != nil {
		return false, err
	}
	if res.ExitCode != 0 {
		return false, fmt.Errorf("locale -a: %s", strings.TrimSpace(string(res.Stderr)))
	}
	return LocaleListHas(string(res.Stdout), name), nil
}

const localeGenPath = "/etc/locale.gen"

// localeLang returns the language prefix of a locale name, such as "de" from
// "de_DE.UTF-8", used to name the glibc-langpack-* package on Red Hat hosts.
func localeLang(name string) string {
	if i := strings.IndexAny(name, "_.@"); i >= 0 {
		return name[:i]
	}
	return name
}

// localeCharset returns the charset column to append to /etc/locale.gen when
// name isn't listed there yet.
func localeCharset(name string) string {
	_, enc, ok := strings.Cut(name, ".")
	if !ok {
		return "UTF-8"
	}
	if i := strings.Index(enc, "@"); i >= 0 {
		enc = enc[:i]
	}
	if enc == "" {
		return "UTF-8"
	}
	return enc
}

// editLocaleGen enables (absent=false) or comments out (absent=true) name in
// the contents of /etc/locale.gen, returning the updated text and whether
// anything changed.
func editLocaleGen(content, name string, absent bool) (string, bool) {
	raw := strings.TrimSuffix(content, "\n")
	var lines []string
	if raw != "" {
		lines = strings.Split(raw, "\n")
	}
	want := NormalizeLocale(name)

	if absent {
		changed := false
		for i, line := range lines {
			trimmed := strings.TrimLeft(line, " \t")
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			fields := strings.Fields(trimmed)
			if len(fields) >= 1 && len(fields) <= 2 && NormalizeLocale(fields[0]) == want {
				lines[i] = "# " + trimmed
				changed = true
			}
		}
		if !changed {
			return content, false
		}
		return strings.Join(lines, "\n") + "\n", true
	}

	commentIdx := -1
	commentBody := ""
	for i, line := range lines {
		trimmed := strings.TrimLeft(line, " \t")
		if trimmed == "" {
			continue
		}
		if !strings.HasPrefix(trimmed, "#") {
			fields := strings.Fields(trimmed)
			if len(fields) >= 1 && len(fields) <= 2 && NormalizeLocale(fields[0]) == want {
				return content, false
			}
			continue
		}
		if commentIdx >= 0 {
			continue
		}
		body := strings.TrimLeft(strings.TrimPrefix(trimmed, "#"), " \t")
		fields := strings.Fields(body)
		// Commented locale entries always carry "<locale> <charset>"; prose
		// comments with more words are skipped.
		if len(fields) == 2 && NormalizeLocale(fields[0]) == want {
			commentIdx = i
			commentBody = body
		}
	}
	if commentIdx >= 0 {
		lines[commentIdx] = commentBody
	} else {
		lines = append(lines, name+" "+localeCharset(name))
	}
	return strings.Join(lines, "\n") + "\n", true
}

// ApplyLocaleGen generates name on the host, or removes it when Absent is
// true. On Debian and Ubuntu it edits /etc/locale.gen and runs locale-gen; on
// the Red Hat family there is no locale-gen, so it fails and names the
// glibc-langpack-* package to manage with a package step instead.
func ApplyLocaleGen(ctx context.Context, r modules.Runner, g LocaleGen) error {
	if err := g.Validate(); err != nil {
		return err
	}
	have, err := ReadLocaleGen(ctx, r, g.Name)
	if err != nil {
		return err
	}
	if have == !g.Absent {
		return nil
	}

	res, err := r.Run(ctx, "if [ -L /etc/locale.gen ]; then echo symlink; else command -v locale-gen || true; fi", nil)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return errors.New(strings.TrimSpace(string(res.Stderr) + string(res.Stdout)))
	}
	localeGenBin := strings.TrimSpace(string(res.Stdout))
	if localeGenBin == "symlink" {
		return errors.New("/etc/locale.gen is a symbolic link; refusing to overwrite it")
	}
	if localeGenBin == "" {
		lang := localeLang(g.Name)
		if g.Absent {
			return fmt.Errorf("locale %s can't be removed without locale-gen; on the Red Hat family remove glibc-langpack-%s with a package step instead", g.Name, lang)
		}
		return fmt.Errorf("locale %s isn't installed; on the Red Hat family add a package step for glibc-langpack-%s first, or on Debian and Ubuntu install the locales package", g.Name, lang)
	}

	a, err := file.Read(ctx, r, localeGenPath)
	if err != nil {
		return err
	}
	mode, owner, group := a.Mode, a.Owner, a.Group
	if mode == "" {
		mode = "0644"
	}
	if owner == "" {
		owner = "root"
	}
	if group == "" {
		group = "root"
	}

	changed := false
	if a.Exists {
		var updated string
		updated, changed = editLocaleGen(a.Content, g.Name, g.Absent)
		if changed {
			if err := file.Apply(ctx, r, file.Desired{Path: localeGenPath, Content: updated, Mode: mode, Owner: owner, Group: group}); err != nil {
				return err
			}
		}
	}

	restore := func() {
		if changed {
			_ = file.Apply(ctx, r, file.Desired{Path: localeGenPath, Content: a.Content, Mode: mode, Owner: owner, Group: group})
		}
	}

	if g.Absent {
		// Ubuntu's locale-gen keeps already-compiled locales unless --purge
		// is passed, and also reads /var/lib/locales/supported.d/*. Debian's
		// locale-gen always rebuilds from /etc/locale.gen and takes no --purge.
		re := strings.ReplaceAll(g.Name, ".", `\.`)
		script := fmt.Sprintf(`set -e
re=%[1]s
if [ -d /var/lib/locales/supported.d ]; then
  for f in /var/lib/locales/supported.d/*; do
    [ -f "$f" ] && [ ! -L "$f" ] || continue
    if grep -Eiq "^[[:space:]]*${re}([[:space:]]|$)" "$f"; then
      sed -E -i "/^[[:space:]]*${re}([[:space:]]|$)/Id" "$f"
    fi
  done
fi
if grep -q -- '--purge' %[2]s 2>/dev/null; then
  locale-gen --purge >/dev/null
else
  locale-gen >/dev/null
fi`, ssh.Quote(re), ssh.Quote(localeGenBin))
		if err := check(r.Run(ctx, script, nil)); err != nil {
			restore()
			return err
		}
	} else {
		cmd := "locale-gen >/dev/null"
		if !a.Exists {
			cmd = "locale-gen " + ssh.Quote(g.Name) + " >/dev/null"
		}
		if err := check(r.Run(ctx, cmd, nil)); err != nil {
			restore()
			return err
		}
	}

	// locale-gen on Debian/Ubuntu/Arch ignores localedef errors and can exit 0
	// without generating (or removing) the locale, so read locale -a back.
	have, err = ReadLocaleGen(ctx, r, g.Name)
	if err != nil {
		restore()
		return err
	}
	if have != !g.Absent {
		restore()
		if g.Absent {
			return fmt.Errorf("locale %s is still listed by locale -a after running locale-gen; it may be built in or enabled by a package", g.Name)
		}
		return fmt.Errorf("locale %s still isn't listed by locale -a after running locale-gen; check that it is listed in /usr/share/i18n/SUPPORTED", g.Name)
	}
	return nil
}

// ApplyLocale sets the system's LANG. A locale that isn't installed is
// generated where locale-gen exists (Debian, Ubuntu): it's enabled in
// /etc/locale.gen and built alone with localedef, so other compiled locales
// stay. On the Red Hat family it needs its glibc-langpack package first.
func ApplyLocale(ctx context.Context, r modules.Runner, name string) error {
	if err := ApplyLocaleGen(ctx, r, LocaleGen{Name: name}); err != nil {
		return err
	}
	script := fmt.Sprintf(`set -e
want=%[1]s
if command -v update-locale >/dev/null 2>&1; then
  update-locale LANG="$want"
elif localectl set-locale LANG="$want" 2>/dev/null; then
  :
else
  printf 'LANG=%%s
' "$want" > /etc/locale.conf
fi`, ssh.Quote(name))
	return check(r.Run(ctx, script, nil))
}

func check(res ssh.Result, err error) error {
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return errors.New(strings.TrimSpace(string(res.Stderr) + string(res.Stdout)))
	}
	return nil
}
