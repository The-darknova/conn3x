// Copyright (c) The Conn3x Authors
// SPDX-License-Identifier: MPL-2.0

//go:build unix

package salt

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// top.sls, the pillar top file, the roster, the master config and the
// grains file are read as find reads an SLS: a FIFO, which would block the
// run, or a file too large, is an error naming why; a link in the state or
// pillar tree that leads out of it is refused, and a link named on the
// command line followed.
func TestReadOnlyRegularFiles(t *testing.T) {
	big := func(dir, name string, size int64) string {
		p := filepath.Join(dir, name)
		f, err := os.Create(p)
		if err == nil {
			err = f.Truncate(size)
		}
		if err == nil {
			err = f.Close()
		}
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	fifo := func(p string) string {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(p, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	tree := func() (string, string) {
		dir := writeTree(t, map[string]string{"top.sls": "base:\n  '*':\n    - s\n", "s.sls": "x:\n  pkg.installed: []\n", "roster": "web1: 10.0.0.1\n", "master": "roster_defaults:\n  user: deploy\n", "grains.json": `{"web1": {}}`})
		if err := os.Mkdir(filepath.Join(dir, "p"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "p", "top.sls"), []byte("base: {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir, filepath.Join(dir, "p")
	}
	for name, tc := range map[string]struct {
		set  func(dir, pdir string)
		want string
	}{
		"top.sls FIFO":        {func(dir, _ string) { fifo(filepath.Join(dir, "top.sls")) }, "top.sls isn't a regular file"},
		"pillar top.sls FIFO": {func(_, pdir string) { fifo(filepath.Join(pdir, "top.sls")) }, "top.sls isn't a regular file"},
		"roster FIFO":         {func(dir, _ string) { fifo(filepath.Join(dir, "roster")) }, "roster isn't a regular file"},
		"master FIFO":         {func(dir, _ string) { fifo(filepath.Join(dir, "master")) }, "master isn't a regular file"},
		"grains FIFO":         {func(dir, _ string) { fifo(filepath.Join(dir, "grains.json")) }, "grains.json isn't a regular file"},
		"top.sls link out of the tree": {func(dir, _ string) {
			out := filepath.Join(t.TempDir(), "top.sls")
			if err := os.Rename(filepath.Join(dir, "top.sls"), out); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(out, filepath.Join(dir, "top.sls")); err != nil {
				t.Fatal(err)
			}
		}, "top.sls is a link that leads outside the tree"},
		"top.sls link in the tree": {func(dir, _ string) {
			if err := os.Rename(filepath.Join(dir, "top.sls"), filepath.Join(dir, "real.sls")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("real.sls", filepath.Join(dir, "top.sls")); err != nil {
				t.Fatal(err)
			}
		}, ""},
		"roster too large": {func(dir, _ string) { big(dir, "roster", maxSLS+1) }, "roster is larger than 10 MiB"},
		"master too large": {func(dir, _ string) { big(dir, "master", maxSLS+1) }, "master is larger than 10 MiB"},
		"grains too large": {func(dir, _ string) { big(dir, "grains.json", maxGrains+1) }, "grains.json is larger than 64 MiB"},
		// The person named the roster, so a link to a regular file is read.
		"roster link": {func(dir, _ string) {
			if err := os.Rename(filepath.Join(dir, "roster"), filepath.Join(dir, "roster.real")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("roster.real", filepath.Join(dir, "roster")); err != nil {
				t.Fatal(err)
			}
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			dir, pdir := tree()
			tc.set(dir, pdir)
			_, err := ConvertTopGrains(dir, filepath.Join(dir, "roster"), pdir, filepath.Join(dir, "master"), filepath.Join(dir, "grains.json"))
			switch {
			case tc.want == "" && err != nil:
				t.Errorf("%v, want none", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Errorf("%v, want %q", err, tc.want)
			}
		})
	}
}

// A link in the state or pillar tree, to an SLS file or through a
// directory to an init.sls, is followed when it leads to a regular file
// inside the same tree, as Salt follows it (fileserver_followsymlinks);
// a link that leaves the tree, or leads to something other than a regular
// file, is refused, each with its own reason.
func TestLinksInTree(t *testing.T) {
	const sls = "x:\n  pkg.installed: []\n"
	link := func(target, p string) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
	}
	const (
		outside = "is a link that leads outside the tree, which the converter doesn't follow"
		special = "is a link to something other than a regular file, such as a FIFO, which the converter doesn't read"
	)
	for name, tc := range map[string]struct {
		set  func(dir, out string)
		want string
	}{
		"file in tree": {func(dir, _ string) { link("shared/real.sls", filepath.Join(dir, "s.sls")) }, ""},
		"link to a link": {func(dir, _ string) {
			link("shared/real.sls", filepath.Join(dir, "mid.sls"))
			link("mid.sls", filepath.Join(dir, "s.sls"))
		}, ""},
		"directory in tree": {func(dir, _ string) { link("shared", filepath.Join(dir, "s")) }, ""},
		"file outside":      {func(dir, out string) { link(filepath.Join(out, "real.sls"), filepath.Join(dir, "s.sls")) }, "s.sls " + outside},
		"relative outside":  {func(dir, out string) { link("../"+filepath.Base(out)+"/real.sls", filepath.Join(dir, "s.sls")) }, "s.sls " + outside},
		"directory outside": {func(dir, out string) { link(out, filepath.Join(dir, "s")) }, "s/init.sls " + outside},
		"FIFO in tree": {func(dir, _ string) {
			mkfifo(t, filepath.Join(dir, "shared", "fifo"))
			link("shared/fifo", filepath.Join(dir, "s.sls"))
		}, "s.sls " + special},
		"directory as the file": {func(dir, _ string) { link("shared", filepath.Join(dir, "s.sls")) }, "s.sls " + special},
		"too large": {func(dir, _ string) {
			if err := os.Truncate(filepath.Join(dir, "shared", "real.sls"), maxSLS+1); err != nil {
				t.Fatal(err)
			}
			link("shared/real.sls", filepath.Join(dir, "s.sls"))
		}, "s.sls is larger than 10 MiB"},
	} {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			dir, out := filepath.Join(base, "tree"), filepath.Join(base, "out")
			for _, d := range []string{dir, out} {
				for _, f := range []string{"real.sls", "init.sls"} {
					p := filepath.Join(d, f)
					if d == dir {
						p = filepath.Join(d, "shared", f)
					}
					if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(p, []byte(sls), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}
			tc.set(dir, out)
			res, err := Convert(dir, "s")
			got := ""
			if err != nil {
				got = err.Error()
			}
			for _, r := range res.Review {
				got += r.Task + " " + r.Reason
			}
			switch {
			case tc.want == "" && (got != "" || res.Converted != 1):
				t.Errorf("converted %d, %s; want the link followed", res.Converted, got)
			case tc.want != "" && !strings.Contains(got, tc.want):
				t.Errorf("%s, want %q", got, tc.want)
			}

			// The same link in a pillar tree.
			pdir := filepath.Join(base, "p")
			if err := os.Rename(dir, pdir); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(pdir, "top.sls"), []byte("base:\n  '*':\n    - s\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			sdir := writeTree(t, map[string]string{"top.sls": "base:\n  '*':\n    - st\n", "st.sls": "x:\n  pkg.installed: []\n", "roster": "web1: 10.0.0.1\n", "grains.json": `{"web1": {}}`})
			pres, err := ConvertTopGrains(sdir, filepath.Join(sdir, "roster"), pdir, "", filepath.Join(sdir, "grains.json"))
			if err != nil {
				t.Fatal(err)
			}
			got = ""
			for _, r := range append(pres.Review, pres.Notes...) {
				got += r.Task + " " + r.Reason + "\n"
			}
			_, why, _ := strings.Cut(tc.want, " ") // the pillar's reason names the SLS, not the file
			switch {
			case tc.want == "" && strings.Contains(got, "pillar SLS s "):
				t.Errorf("pillar: %s; want the link followed", got)
			case tc.want != "" && !strings.Contains(got, why):
				t.Errorf("pillar: %s, want %q", got, why)
			}
		})
	}
}

func TestIncludedSLSReadErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		set  func(t *testing.T, path, outside string)
		want string
	}{
		"FIFO": {
			set: func(t *testing.T, path, _ string) {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				mkfifo(t, path)
			},
			want: "b.sls isn't a regular file, such as a FIFO",
		},
		"link outside the tree": {
			set: func(t *testing.T, path, outside string) {
				if err := os.WriteFile(outside, []byte("included:\n  pkg.installed: []\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, path); err != nil {
					t.Fatal(err)
				}
			},
			want: "b.sls is a link that leads outside the tree",
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := writeTree(t, map[string]string{
				"a.sls": "include:\n  - b\nroot:\n  pkg.installed: []\n",
				"b.sls": "included:\n  pkg.installed: []\n",
			})
			path := filepath.Join(dir, "b.sls")
			tc.set(t, path, filepath.Join(t.TempDir(), "b.sls"))

			res, err := Convert(dir, "a")
			if err != nil {
				t.Fatal(err)
			}
			if res.Converted != 1 {
				t.Errorf("converted %d states, want 1", res.Converted)
			}
			found := false
			for _, review := range res.Review {
				if review.Task != "include b" {
					continue
				}
				found = true
				if !strings.Contains(review.Reason, tc.want) {
					t.Errorf("include reason %q, want it to contain %q", review.Reason, tc.want)
				}
				if !strings.Contains(string(res.HCL), review.Reason) {
					t.Errorf("include reason %q is missing from HCL:\n%s", review.Reason, res.HCL)
				}
			}
			if !found {
				t.Errorf("no review reason for include b: %+v", res.Review)
			}
		})
	}
}

func mkfifo(t *testing.T, p string) {
	t.Helper()
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A salt:// source, copied by file.managed or rendered by a template, is
// read as an SLS file is: a link to a file in the state tree is followed,
// one that leads out of it, to the file or through a directory, is left
// for review, and the file it leads to is never in the result.
func TestSourceLinks(t *testing.T) {
	const secret = "hunter2-outside"
	for name, tc := range map[string]struct {
		set    func(dir, out string) error
		render bool
		want   string
	}{
		"file in tree": {set: func(dir, _ string) error { return os.Symlink("real.txt", filepath.Join(dir, "web", "link.txt")) }},
		"directory in tree": {set: func(dir, _ string) error {
			return errors.Join(os.Remove(filepath.Join(dir, "web", "real.txt")), os.Rename(filepath.Join(dir, "web"), filepath.Join(dir, "shared")), os.Symlink("shared", filepath.Join(dir, "web")), os.Symlink("real.txt", filepath.Join(dir, "shared", "link.txt")), os.WriteFile(filepath.Join(dir, "shared", "real.txt"), []byte("inside\n"), 0o644))
		}},
		"file outside": {set: func(dir, out string) error {
			return os.Symlink("../../"+filepath.Base(out)+"/secret.txt", filepath.Join(dir, "web", "link.txt"))
		}, want: "is a link that leads outside the tree"},
		"file outside, rendered": {set: func(dir, out string) error {
			return os.Symlink(filepath.Join(out, "secret.txt"), filepath.Join(dir, "web", "link.txt"))
		}, render: true, want: "is a link that leads outside the tree"},
		"directory outside": {set: func(dir, out string) error {
			return errors.Join(os.Rename(filepath.Join(out, "secret.txt"), filepath.Join(out, "link.txt")), os.RemoveAll(filepath.Join(dir, "web")), os.Symlink(out, filepath.Join(dir, "web")))
		}, want: "is a link that leads outside the tree"},
		"too large": {set: func(dir, _ string) error {
			return errors.Join(os.Truncate(filepath.Join(dir, "web", "real.txt"), maxSLS+1), os.Symlink("real.txt", filepath.Join(dir, "web", "link.txt")))
		}, want: "is larger than 10 MiB"},
	} {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			dir, out := filepath.Join(base, "tree"), filepath.Join(base, "out")
			sls := "/etc/x:\n  file.managed:\n    - source: salt://web/link.txt\n"
			if tc.render {
				sls += "    - template: jinja\n"
			}
			for p, s := range map[string]string{
				filepath.Join(dir, "s.sls"):        sls,
				filepath.Join(dir, "web/real.txt"): "inside\n",
				filepath.Join(out, "secret.txt"):   secret + "\n",
			} {
				if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(s), 0o644)); err != nil {
					t.Fatal(err)
				}
			}
			if err := tc.set(dir, out); err != nil {
				t.Fatal(err)
			}
			res, err := Convert(dir, "s")
			all := fmt.Sprint(string(res.HCL), res.Review, res.Notes)
			for _, b := range res.Files {
				all += string(b)
			}
			switch {
			case err != nil:
				t.Fatal(err)
			case strings.Contains(all, secret):
				t.Errorf("the file outside the tree is in the result:\n%s", all)
			case tc.want == "" && (len(res.Review) != 0 || string(res.Files["files/web/link.txt"]) != "inside\n"):
				t.Errorf("review %+v, want the link followed:\n%s", res.Review, all)
			case tc.want != "" && (len(res.Review) != 1 || !strings.Contains(res.Review[0].Reason, tc.want)):
				t.Errorf("review %+v, want %q", res.Review, tc.want)
			}
		})
	}
}

// os.Root refuses an absolute link even when it points inside the tree,
// so an SLS file or a salt:// source behind one says so, rather than
// giving os.Root's own error.
func TestAbsoluteLinkInTree(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"real.sls":     "/etc/x:\n  file.managed:\n    - source: salt://web/link.txt\n",
		"web/real.txt": "inside\n",
	})
	for link, target := range map[string]string{"s.sls": "real.sls", "web/link.txt": "web/real.txt"} {
		if err := os.Symlink(filepath.Join(dir, target), filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	res, err := Convert(dir, "s")
	got := fmt.Sprint(err, res.Review)
	if !strings.Contains(got, "s.sls is an absolute link") || strings.Contains(got, "path escapes") {
		t.Errorf("%s", got)
	}
	res, err = Convert(dir, "real")
	got = fmt.Sprint(err, res.Review)
	if !strings.Contains(got, "salt://web/link.txt, which is an absolute link") || strings.Contains(got, "path escapes") {
		t.Errorf("%s", got)
	}
}
