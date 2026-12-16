# vmchamp completion

Install or print shell completion (bash, zsh or fish).

## Usage

```text
Usage: vmchamp completion --install [SHELL]
       vmchamp completion --uninstall [SHELL]
       vmchamp completion SHELL

Set up shell completion for bash, zsh or fish, or print its script.

Options:
  --install    install it for $SHELL, or for SHELL
  --path FILE  the script runs the vmchamp at FILE (absolute)
  --uninstall  remove what --install installed
  -h, --help   show this help

Examples:
  vmchamp completion --install
  source <(vmchamp completion bash)
```

`vmchamp completion --install` sets it up for `$SHELL`, or the shell you name.
The installed lines run the `vmchamp` in `PATH` each time, so upgrades need
nothing more. A new shell loads it.

| shell | where |
|---|---|
| bash | `~/.local/share/bash-completion/completions/vmchamp` (needs bash-completion and bash 4 or newer; macOS has bash 3.2: `brew install bash bash-completion@2`) |
| fish | `~/.config/fish/completions/vmchamp.fish` |
| zsh | `_vmchamp` in a directory of your `fpath` if you run compinit, else `~/.local/share/vmchamp/completion.zsh` and one line at the end of `~/.zshrc` that sources it |

It honours `XDG_DATA_HOME`, `XDG_CONFIG_HOME`, `ZDOTDIR` and
`BASH_COMPLETION_USER_DIR`, never replaces a file it did not install, and
prints the line instead for a `.zshrc` that is a symlink (dotfiles). With
`compinit -C`, run `rm ~/.zcompdump` once.
`--uninstall` removes what `--install` added; `vmchamp self uninstall` does too.

By hand:

```sh
source <(vmchamp completion bash)      # ~/.bashrc
source <(vmchamp completion zsh)       # ~/.zshrc, after compinit
vmchamp completion fish | source       # ~/.config/fish/config.fish
```

A printed script runs the vmchamp that printed it. `--path FILE` names
another one, an absolute path: the .deb and .rpm packages carry scripts
printed with `--path /usr/bin/vmchamp`.

It completes commands, options, machine names, directories, `self config` keys
and values, feature names, the KEY=VALUE keys of setup, start and scratch,
mount paths, the tools and keys of `vmchamp auth` (for `auth ssh add` the key
file, no `*.pub`), and network rules word by word with their numbers.
