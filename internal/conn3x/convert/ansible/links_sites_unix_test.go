// Copyright (c) The Conn3x Authors
// SPDX-License-Identifier: MPL-2.0

//go:build unix

package ansible

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Each read of a role file, whether its values reach the circuit or only
// decide something, goes through the role's root: a file linked out of the
// role reads as if it weren't there, or as one that can't be read, and is
// listed for review, so nothing in it, canary_ here, steers the result.
func TestEachReadStaysInTheRole(t *testing.T) {
	for name, tc := range map[string]struct {
		link, content string
		run           func(c *converter) string
		want          string // in the result too, when set
	}{
		"filesChangeUser": {"group_vars/all.yml", "ansible_user: canary_user\n", func(c *converter) string {
			return c.filesChangeUser(map[string]*yaml.Node{}, false)
		}, "group_vars/all.yml, which can't be read"},
		"rawRegistered": {"tasks/x.yml", "- command: x\n  register: canary_reg\n", func(c *converter) string {
			return fmt.Sprint(c.rawRegistered())
		}, ""},
		"mentioningFiles": {"handlers/main.yml", "canary_word\n", func(c *converter) string {
			return fmt.Sprint(c.mentioningFiles("canary_word", nil), "canary_none")
		}, ""},
		"scanDefined, meta": {"meta/main.yml", "dependencies: [canary_dep]\n", func(c *converter) string {
			c.scanDefined(nil, nil)
			return c.role.unknownVars
		}, ""},
		"scanDefined, tasks": {"tasks/x.yml", "- set_fact: { canary_set: 1 }\n", func(c *converter) string {
			c.scanDefined(nil, nil)
			return fmt.Sprint(c.role.setters)
		}, ""},
		"familyLists": {"vars/Debian.yml", "canary_list: [a, b]\n", func(c *converter) string {
			return fmt.Sprint(c.familyLists([]osFamily{{ansible: "Debian", conn3x: "debian", files: []string{"vars/Debian.yml"}}}))
		}, ""},
		"mentionedOutsideTasks": {"handlers/main.yml", "canary_y\n", func(c *converter) string {
			return fmt.Sprint(c.mentionedOutsideTasks("canary_y"))
		}, "false"},
		"templateNames": {"templates/a.j2", "{{ canary_name }}\n", func(c *converter) string {
			c.role.familyVars = map[string]map[string]string{}
			c.role.defaultOf = map[string]string{"canary_name": "x"}
			return fmt.Sprint(c.templateNames(nil, map[string]*yaml.Node{"src": {Kind: yaml.ScalarNode, Value: "a.j2"}}, nil))
		}, ""},
		"roleFiles": {"tasks/x.yml", "canary_text\n", func(c *converter) string {
			return fmt.Sprint(c.roleFiles())
		}, ""},
		"otherVarFiles": {"vars/x.yml", "canary_key: 1\n", func(c *converter) string {
			return fmt.Sprint(c.otherVarFiles())
		}, ""},
		// An unreadable file counts as naming it, so a link can't hide one.
		"namesManaged": {"defaults/main.yml", "x: 1\n", func(c *converter) string {
			return fmt.Sprint(namesManaged(&input{dir: c.dir, read: c.readFile}))
		}, "true"},
		"unfollowedInclude": {"vars/x.yml", "canary_inc: 1\n", func(c *converter) string {
			var n yaml.Node
			if err := yaml.Unmarshal([]byte("include_vars: { file: x.yml }\n"), &n); err != nil {
				return err.Error()
			}
			return fmt.Sprint(c.unfollowedInclude(n.Content[0]))
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			dir := writeRole(t, map[string]string{"tasks/main.yml": "- debug: { msg: x }\n", "handlers/keep.yml": "", "vars/keep.yml": "", "templates/keep": "", "defaults/keep.yml": "", "meta/keep.yml": "", "group_vars/keep.yml": ""})
			outside := filepath.Join(t.TempDir(), "outside.yml")
			if err := os.WriteFile(outside, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(dir, tc.link)); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			c := &converter{dir: dir, root: root, rootDir: dir, role: &role{defaults: map[string]*roleDefault{}}}
			got := tc.run(c)
			c.reportLinksOut()
			switch {
			case strings.Contains(strings.ReplaceAll(got, "canary_none", ""), "canary"):
				t.Errorf("the linked file steered the result: %s", got)
			case tc.want != "" && !strings.Contains(got, tc.want):
				t.Errorf("%s, want %q", got, tc.want)
			case len(c.res.Review) != 1 || c.res.Review[0].File != tc.link:
				t.Errorf("review %+v, want %s listed", c.res.Review, tc.link)
			}
		})
	}
}

// os.Root follows no absolute link, even one inside the tree, so a file
// a module names, or a vars_files or import_playbook entry, behind one isn't
// read: the reason says so, and its text, canary_abs here, isn't in the
// result. A relative link to the same file is read; a playbook's step reads
// it with file(), so only a role's result holds its text.
func TestAbsoluteLinkNotFollowed(t *testing.T) {
	const real = "- copy: { dest: /canary_abs, content: x }\n"
	for name, tc := range map[string]struct {
		files map[string]string
		link  string // made a link to real.txt beside it
		play  bool
	}{
		"copy":                       {map[string]string{"tasks/main.yml": "- copy: { src: a.txt, dest: /a }\n"}, "files/a.txt", false},
		"template":                   {map[string]string{"tasks/main.yml": "- template: { src: a.j2, dest: /a }\n"}, "templates/a.j2", false},
		"script":                     {map[string]string{"tasks/main.yml": "- script: { cmd: a.sh, creates: /x }\n"}, "files/a.sh", false},
		"signing key":                {map[string]string{"tasks/main.yml": "- rpm_key: {key: 'https://example.com/a.asc'}\n- yum_repository: {name: d, baseurl: 'https://example.com/', gpgcheck: true, gpgkey: 'https://example.com/a.asc'}\n"}, "files/a.asc", false},
		"copy, in a playbook":        {map[string]string{"play.yml": "- hosts: all\n  tasks:\n    - copy: { src: a.txt, dest: /a }\n"}, "files/a.txt", true},
		"script, in a playbook":      {map[string]string{"play.yml": "- hosts: all\n  tasks:\n    - script: { cmd: a.sh, creates: /x }\n"}, "files/a.sh", true},
		"signing key, in a playbook": {map[string]string{"play.yml": "- hosts: all\n  tasks:\n    - rpm_key: {key: 'https://example.com/a.asc'}\n    - yum_repository: {name: d, baseurl: 'https://example.com/', gpgcheck: true, gpgkey: 'https://example.com/a.asc'}\n"}, "files/a.asc", true},
		"vars_files":                 {map[string]string{"play.yml": "- hosts: all\n  vars_files: [v.yml]\n  tasks:\n    - copy: { dest: /a, content: \"{{ v }}\" }\n"}, "v.yml", true},
		"import_playbook":            {map[string]string{"play.yml": "- import_playbook: p.yml\n"}, "p.yml", true},
	} {
		for _, abs := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, absolute %v", name, abs), func(t *testing.T) {
				content := real
				switch tc.link {
				case "v.yml":
					content = "v: canary_abs\n"
				case "p.yml":
					content = "- hosts: all\n  tasks:\n" + strings.ReplaceAll("  "+real, "\n", "\n  ")
				case "files/a.sh":
					content = "#!/bin/sh\necho canary_abs\n"
				case "files/a.asc":
					content = "-----BEGIN PGP PUBLIC KEY BLOCK-----\ncanary_abs\n-----END PGP PUBLIC KEY BLOCK-----\n"
				}
				files := map[string]string{filepath.Join(filepath.Dir(tc.link), "real.txt"): content}
				for k, v := range tc.files {
					files[k] = v
				}
				dir := writeRole(t, files)
				target := "real.txt"
				if abs {
					target = filepath.Join(dir, filepath.Dir(tc.link), "real.txt")
				}
				if err := os.Symlink(target, filepath.Join(dir, tc.link)); err != nil {
					t.Fatal(err)
				}
				var res Result
				var err error
				if tc.play {
					res, err = Convert(filepath.Join(dir, "play.yml"))
				} else {
					res, err = ConvertRole(dir)
				}
				all := fmt.Sprint(err, string(res.HCL), res.Review)
				for p, b := range res.Files {
					if !strings.HasSuffix(p, "real.txt") {
						all += string(b)
					}
				}
				switch {
				case abs && strings.Contains(all, "canary_abs"):
					t.Errorf("the absolute link was followed:\n%s", all)
				case abs && !strings.Contains(all, "follows no link out"):
					t.Errorf("no reason names the link:\n%s", all)
				case abs && strings.Contains(all, "path escapes"):
					t.Errorf("os.Root's own error, not a reason:\n%s", all)
				case !abs && (strings.Contains(all, "follows no link out") || !tc.play && !strings.Contains(all, "canary_abs")):
					t.Errorf("the relative link wasn't followed:\n%s", all)
				}
			})
		}
	}
}

// A vars_files entry outside the playbook's directory isn't walked to see
// whether it sets who tasks run as: "/" would walk the whole disk, and a
// file's name outside would be in the reason.
func TestFilesChangeUserStaysInside(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "play")
	for p, s := range map[string]string{filepath.Join(dir, "keep"): "", filepath.Join(base, "out", "canary_name.yml"): "ansible_user: x\n"} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	c := &converter{dir: dir, root: root, rootDir: dir}
	for _, name := range []string{"../out", filepath.Join(base, "out")} {
		var n yaml.Node
		if err := yaml.Unmarshal([]byte(fmt.Sprintf("vars_files: [%q]\n", name)), &n); err != nil {
			t.Fatal(err)
		}
		if got := c.filesChangeUser(mapping(n.Content[0]), false); got != "" {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// group_vars and host_vars beside the inventory are read only inside the
// inventory's directory: a file or directory there linked out of it, or by
// an absolute link, is left unset with a warning, and nothing in it reaches
// the hosts' variables. A relative link inside it is read.
func TestInventoryVarsLinkOut(t *testing.T) {
	base := t.TempDir()
	inv, out := filepath.Join(base, "inv"), filepath.Join(base, "out")
	for p, s := range map[string]string{
		filepath.Join(inv, "hosts.ini"):           "[web]\nweb1\n",
		filepath.Join(inv, "shared", "web.yml"):   "x: inside\n",
		filepath.Join(out, "cfg", "adc.json"):     `{"refresh_token": "canary_tok", "ansible_user": "canary_user"}`,
		filepath.Join(out, "hv", "web1", "a.yml"): "ansible_password: canary_pw\n",
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		"group_vars/all.yml": "../../out/cfg/adc.json",
		"group_vars/web.yml": "../shared/web.yml",
		"host_vars":          filepath.Join(out, "hv"),
	} {
		p := filepath.Join(inv, link)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
	}
	got, err := ReadInventory(filepath.Join(inv, "hosts.ini"))
	if err != nil {
		t.Fatal(err)
	}
	vars := fmt.Sprint(got.Group("all").Vars("web1"), got.Group("web").Vars("web1"))
	warnings := strings.Join(got.Warnings, "\n")
	switch {
	case strings.Contains(vars+warnings, "canary"):
		t.Errorf("a file outside the inventory's directory was read: %s\n%s", vars, warnings)
	case !strings.Contains(vars, "inside"):
		t.Errorf("the link inside wasn't followed: %s", vars)
	case !strings.Contains(warnings, filepath.Join("group_vars", "all.yml")+" is a link out of the inventory's directory") || !strings.Contains(warnings, "host_vars is a link out"):
		t.Errorf("warnings:\n%s", warnings)
	}
}
