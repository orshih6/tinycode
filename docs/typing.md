# Typing

This page is not about the model. It is about a small thing that every agent in the terminal needs: when you type `/`, a list of commands appears **before** you press Enter.

## The problem

Normally the terminal collects your line itself. It shows the letters, handles Backspace, and gives the program **only the finished line**. So a program cannot react to `/`: it does not know yet that you typed it.

```mermaid
flowchart LR
    subgraph Normal
        K1["keys: / r e Enter"] --> T1["Terminal<br/>collects the line"] -->|"/re"| P1["Program"]
    end
    subgraph Raw
        K2["keys: / r e Enter"] -->|"every key at once"| P2["Program<br/>must do everything itself"]
    end
```

The second way is called **raw mode**. tinycode turns on most of it with a normal Unix program, `stty`:

```sh
stty -icanon -echo min 1 time 0
```

- `-icanon`: do not wait for Enter
- `-echo`: do not show the letters, we do that

The price: now *we* must do everything, also Backspace, the arrow keys, and long lines. When you have pressed Enter, tinycode puts the old settings back.

## What a key looks like

A letter is one or more bytes. A special key is a small code that starts with Esc (`\x1b`):

| You press | The program gets |
|---|---|
| `a` | `a` |
| `ө` | `\xd3\xa9` (two bytes, one letter) |
| Enter | `\n` |
| Backspace | `\x7f` |
| ↑ | `\x1b[A` |
| ← | `\x1b[D` |

## How the list is drawn

After every key, tinycode does the same three steps:

1. **Clear** the old line and list: go up to the first row, `\r\x1b[J`.
2. **Print** the line and the list again.
3. **Move the cursor back** to its place in the line, for example `\x1b[2A` (2 up).

It is so fast that you see only the change. Claude Code and other agents in the terminal work with the same idea.

## A safety detail

When tinycode asks "Allow?", one key is enough: `y`, `n` or `a`. The question then disappears, because the result below the command says enough. tinycode first throws away all keys from before the question. If not, a `y` that you typed while the model was thinking would say yes to a command that you have not seen.

## The code

[input.go](../input.go):

| Function | What it does |
|---|---|
| `Line` | Turns raw mode on, waits for keys, turns it off |
| `nextKey` | Bytes to a key |
| `press` | Changes the line. Everything that the keys can do is here |
| `matchCommands` | Which commands fit: first the same start, then anywhere in the name |
| `draw` | The three steps above |

`/` shows commands and `@` shows files. Both use the same list. For `@`, the names come from `git ls-files`, so files that git ignores are not in it.

If the input is not a terminal, for example `echo hi | tinycode`, nothing of this is used, and it reads normal lines.

Next: [Claude Code compared](claude-code.md)
