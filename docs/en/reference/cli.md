---
title: "Command line"
description: "Every command of mistgate and mistgate-node with its flags, environment variables, defaults and examples."
meta:
  Binaries: "mistgate and mistgate-node"
  Flags: "with one dash or two"
  Help: "<command> -h"
---

- **Two binaries.** `mistgate` is the panel, `mistgate-node` is the node agent. Both take a command, then flags.
- **A flag beats a variable.** Many flags fall back to an environment variable; the flag on the command line wins.
- **Help for a command.** `<command> -h` prints the flags of a command.

Mistgate has two binaries: `mistgate` is the panel, `mistgate-node` is the node agent. Both take a command and then flags. Flags can be written with one dash or two (`-data-dir` or `--data-dir`); this page uses two. `<command> -h` prints the flags of a command.

Many flags fall back to an environment variable. A flag given on the command line wins over the variable. Every flag and variable of `serve` and `setup` is also described, with the layout of the data directory, in [Configuration](configuration.md).

*Where to go*

## Parts of the page

- [Panel commands](cli/panel.md): the commands of `mistgate`: serve, setup, backup, auth, admin-address, mcp, release, edge and version
- [Node agent commands](cli/node.md): the commands of `mistgate-node` with their flags and environment variables

## Next

- [Configuration](configuration.md): the flags of serve and setup, the data directories
- [Install the panel](../getting-started/install-panel.md): the commands at work
- [Admin API](api.md): the same from scripts
