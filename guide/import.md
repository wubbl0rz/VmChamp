# vmchamp import (experimental)

Set up the project of an export file on this host.

> [!CAUTION]
> Experimental: it works, but rough edges remain.

## Usage

```text
Usage: vmchamp import [--yes] FILE [DIR]

EXPERIMENTAL: set up the project of a vmchamp export file here, in the
new directory DIR (default: its name, here). Show what comes in and ask;
nothing that is there is replaced. Import only files you trust.

Options:
  -y, --yes   do not ask
  -h, --help  show this help

Examples:
  vmchamp import myapp-2027-01-31.vmchamp
  vmchamp import /mnt/usb/myapp.vmchamp ~/src/myapp
```

The file comes from [export](export.md). import checks it, shows what comes
in and asks (`--yes`: do not ask). Then `vmchamp start` builds the machine.

The project directory goes to DIR, which must not exist yet; without DIR it
gets the name of the machine, in the current directory. A file made with
`export --no-dir` is without it: put the directory there first (e.g. with
`git clone`) and name it as DIR. A scratch machine takes no DIR.

### Checks

A file that was cut off or changed since the export is refused before
anything is written. Nothing changes here either if the project or another
one of its name is here already, a group or feature of the same name has other
content, the rules or features do not read, room lacks, or DIR is where no
project may be (in another project, `~/.ssh`, your whole home). The files are
unpacked beside their places and moved there only when all are complete.

### Import only files you trust

The sum in the file finds damage, not a forged file: whoever makes a file
chooses what is in it. The question shows it: network mode, network rules, GPU,
custom setup and features (they run as root in the machine), and a global
group that takes the place of one of vmchamp. In the machine, programs in the
home and the project can do all the machine may.

Never taken from a file, whoever made it:

- mounts and USB devices of this host;
- logins of this host (`auth`, `ssh_keys`): give them to the machine again
  with `vmchamp auth add`;
- setuid bits, devices, and files outside the project directory and home.

Hooks and settings in `.git` that make git on the host run programs come with
the project directory. import names them: look at them before you use git
there.
