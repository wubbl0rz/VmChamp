# vmchamp pull

Fetch the branches of a cloned machine into the project.

## Usage

```text
Usage: vmchamp pull [-m NAME|DIR]

Fetch the branches of a cloned machine into the project repo as
NAME-ID/BRANCH, uncommitted work as NAME-ID/wip. Nothing is merged.

Options:
  -m, --machine NAME|DIR  the machine, not the one of this directory
  -h, --help              show this help

Examples:
  vmchamp pull
  vmchamp pull -m myapp
```

pull is for projects with the setting `clone` ([setup](setup.md)): their
`/work` is a git repo of the machine itself. For other projects it fails and says so: there is nothing to pull.

- Every branch of the machine arrives as `NAME-ID/BRANCH`, e.g.
  `app-3f9a01c2/main`. Later pulls update the same branches.
- Uncommitted work in `/work` (changed, staged and untracked files, not ignored
  ones) becomes a snapshot commit on `NAME-ID/wip`, new each time.
- Nothing is merged and nothing goes into the machine. Take what you want with
  `git merge` or `git cherry-pick`. Send your commits with `git push vmchamp`.
- A branch the machine rewrote is overwritten, with a warning naming the old
  commit. A branch gone from the machine stays; delete it with `git branch -D`.
- pull never changes a branch checked out on the host.
- A stopped machine is started for the pull and stopped again. `vmchamp rm`
  pulls first too.
