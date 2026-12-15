// Copyright (c) The Conn3x Authors
// SPDX-License-Identifier: MPL-2.0

package tls

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/opentofu/opentofu/internal/conn3x/modules"
	"github.com/opentofu/opentofu/internal/conn3x/modules/file"
	"github.com/opentofu/opentofu/internal/conn3x/transport/ssh"
)

var dhParamsSize = regexp.MustCompile(`^\s*DH Parameters: \(([0-9]+) bit\)$`)

// DHParams is a Diffie-Hellman parameter file generated on the host.
type DHParams struct {
	Path               string
	Size               int
	Mode, Owner, Group string
}

func (d DHParams) WithDefaults() DHParams {
	if d.Size == 0 {
		d.Size = 2048
	}
	return d
}

func (d DHParams) Validate() error {
	d = d.WithDefaults()
	if err := absolute("path", d.Path); err != nil {
		return err
	}
	if d.Size < 2048 || d.Size > 8192 || d.Size%256 != 0 {
		return fmt.Errorf("size %d must be a multiple of 256 from 2048 to 8192 bits", d.Size)
	}
	if d.Mode != "" && !modeOctal.MatchString(d.Mode) {
		return fmt.Errorf("mode %q must be four octal digits, like \"0644\"", d.Mode)
	}
	return nil
}

type DHParamsState struct {
	Exists             bool
	Size               int
	Mode, Owner, Group string
}

func (d DHParams) Matches(s DHParamsState) bool {
	d = d.WithDefaults()
	return s.Exists && s.Size == d.Size && (d.Mode == "" || s.Mode == d.Mode) &&
		(d.Owner == "" || s.Owner == d.Owner) && (d.Group == "" || s.Group == d.Group)
}

// ReadDHParams reads the file's size from openssl's first text line. Files
// OpenSSL cannot parse are reported as existing with size zero, so apply can
// replace them with valid parameters.
func ReadDHParams(ctx context.Context, r modules.Runner, p string) (DHParamsState, error) {
	script := modules.Settled + fmt.Sprintf(`p=%s
route_settled "$p" || exit 0
[ -e "$p" ] || exit 0
[ -f "$p" ] || { echo "$p is not a regular file" >&2; exit 1; }
stat -c '%%a %%U %%G' -- "$p"
command -v openssl >/dev/null 2>&1 || { echo "openssl isn't installed; add a package step for it first" >&2; exit 1; }
openssl dhparam -in "$p" -noout -text 2>/dev/null || true`, ssh.Quote(p))
	res, err := r.Run(ctx, modules.Guard(script, modules.Follow(p)), nil)
	if err := check(res, err); err != nil {
		return DHParamsState{}, err
	}
	out := string(res.Stdout)
	if strings.TrimSpace(out) == "" {
		return DHParamsState{}, nil
	}
	first, rest, _ := strings.Cut(out, "\n")
	f := strings.Fields(first)
	if len(f) != 3 {
		return DHParamsState{}, fmt.Errorf("reading %s: unexpected stat output %q", p, first)
	}
	s := DHParamsState{Exists: true, Mode: strings.Repeat("0", max(0, 4-len(f[0]))) + f[0], Owner: f[1], Group: f[2]}
	line, _, _ := strings.Cut(rest, "\n")
	if m := dhParamsSize.FindStringSubmatch(line); m != nil {
		s.Size, _ = strconv.Atoi(m[1])
	}
	return s, nil
}

func ApplyDHParams(ctx context.Context, r modules.Runner, d DHParams) error {
	if err := d.Validate(); err != nil {
		return err
	}
	d = d.WithDefaults()
	have, err := ReadDHParams(ctx, r, d.Path)
	if err != nil {
		return err
	}
	write := fmt.Sprintf(`openssl dhparam -out "$tmp" %d 2>&1 >/dev/null`, d.Size)
	mode := d.Mode
	if mode == "" {
		mode = "0644"
		if have.Exists {
			mode = have.Mode
		}
	}
	if have.Exists && have.Size == d.Size {
		write = `cp -- "$p" "$tmp"`
	}
	script := fmt.Sprintf(`set -e
umask 077
p=%[1]s
[ ! -L "$p" ] || { echo "$p is a link; DH parameters go in a regular file" >&2; exit 1; }
command -v openssl >/dev/null 2>&1 || { echo "openssl isn't installed; add a package step for it first" >&2; exit 1; }
mkdir -p -- "$(dirname -- "$p")"
tmp=$(mktemp "$(dirname -- "$p")/.conn3x.XXXXXX")
trap 'rm -f -- "$tmp"' EXIT
%[2]s
chmod %[3]s "$tmp"
%[4]s`+file.SyncFile+`
`+file.Replace+`
trap - EXIT
`+file.SyncDir+`
if command -v restorecon >/dev/null 2>&1; then restorecon -- "$p" 2>/dev/null || true; fi`,
		ssh.Quote(d.Path), write, mode, file.Ownership(d.Owner, d.Group))
	res, err := r.Run(ctx, modules.GuardWrite(script, modules.Write{Owner: d.Owner, Group: d.Group, Path: d.Path}, modules.Parent(d.Path)), nil)
	if err := check(res, err); err != nil {
		return err
	}
	got, err := ReadDHParams(ctx, r, d.Path)
	if err != nil {
		return err
	}
	if !d.Matches(got) {
		return fmt.Errorf("%s doesn't hold the requested %d-bit DH parameters after writing it: found %d bits, mode %s, owner %s:%s", d.Path, d.Size, got.Size, got.Mode, got.Owner, got.Group)
	}
	return nil
}

func DeleteDHParams(ctx context.Context, r modules.Runner, p string) error {
	return file.Delete(ctx, r, p)
}
