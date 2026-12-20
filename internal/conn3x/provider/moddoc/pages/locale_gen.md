Use `locale_gen` to generate a locale on a host without changing its system `LANG`. To also make a locale the host's `LANG`, use [`locale`](locale.md).

## Example usage

Generate an extra UTF-8 locale on Debian or Ubuntu while leaving the host's `LANG` untouched:

```hcl
step "locales" {
  package {
    name = "locales"
  }
}

step "german_locale" {
  locale_gen {
    name = "de_DE.UTF-8"
  }
}
```

Remove a generated locale:

```hcl
step "german_locale" {
  locale_gen {
    name  = "de_DE.UTF-8"
    state = "absent"
  }
}
```
<!-- reference -->
## How it works

**Reading.** On every plan, Conn3x runs `locale -a` and compares encodings the way `locale -a` spells them, so `de_DE.UTF-8` matches `de_DE.utf8`.

**Generating and removing.** On Debian and Ubuntu, `state = "present"` uncomments the locale's line in `/etc/locale.gen` (or appends it if missing) and runs `locale-gen`. `state = "absent"` comments the line back out and runs `locale-gen` (`locale-gen --purge` on Ubuntu, which otherwise keeps previously compiled locales). Conn3x reads `locale -a` back after `locale-gen` and restores `/etc/locale.gen` if the locale didn't take.

**Red Hat family.** On Rocky Linux, RHEL and Fedora there is no `locale-gen`: locales come from `glibc-langpack-<language>` packages. If the locale is already installed, `state = "present"` succeeds without changes; otherwise the step fails and names the `glibc-langpack-*` package to manage with a [`package`](package.md) step.

## Removal

`on_remove` defaults to `"forget"`, which leaves the locale as it is when you delete the step from your circuit. Set `on_remove = "delete"` to remove the generated locale on destroy.

## From Ansible

`conn3x convert ansible` maps `community.general.locale_gen` tasks (including lists of locales in `name` and `state: absent`) to `locale_gen` steps.
