# vmchamp apparmor-profile

Print the AppArmor profile for vmchamp's virtiofsd.

## Usage

```text
Usage: vmchamp apparmor-profile

Print the AppArmor profile that lets vmchamp's virtiofsd sandbox itself
where AppArmor restricts user namespaces (e.g. Ubuntu 23.10 and later).

Options:
  -h, --help  show this help

Examples:
  vmchamp apparmor-profile | sudo tee /etc/apparmor.d/vmchamp-virtiofsd
  sudo apparmor_parser -r /etc/apparmor.d/vmchamp-virtiofsd
```

virtiofsd serves `/work` and the home of vm machines, and its sandbox makes a
user namespace. Ubuntu 23.10 and later restrict those through AppArmor, so
virtiofsd needs this profile there. `vmchamp start` and `vmchamp status` say
when. The profile allows only that, for every virtiofsd version vmchamp
extracts. Install it once:

```sh
vmchamp apparmor-profile | sudo tee /etc/apparmor.d/vmchamp-virtiofsd >/dev/null && sudo apparmor_parser -r /etc/apparmor.d/vmchamp-virtiofsd
```

Run it again after moving vmchamp's cache directory (`VMCHAMP_DIR`,
`XDG_CACHE_HOME`). Without root, use the weaker sandbox instead:
`vmchamp self config virtiofsd_sandbox confine` (Landlock and seccomp, no
namespaces). See [self](self.md).
