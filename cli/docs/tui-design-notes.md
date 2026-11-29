# TUI design notes

The CLI is line-oriented by design, but its banner and footer still follow the
same visual language as the terminal dashboards users already know. This note
records the references checked, what was borrowed, and how the result was
verified.

## References checked

- **lazygit** — <https://github.com/jesseduffield/lazygit> ·
  [screenshot](https://user-images.githubusercontent.com/8456633/174470852-339b5011-5800-4bb9-a628-ff230aa8cd4e.png).
  Lessons: one consistent surface, strong accent color for the active thing,
  dim labels, aligned values, a persistent footer rather than scattered hints.
- **btop** — <https://github.com/aristocratos/btop> ·
  [screenshot](https://raw.githubusercontent.com/aristocratos/btop/main/Img/normal.png).
  Lessons: near-black background with very few, low-chroma accents; glyphs carry
  meaning alongside color; a dense panel still needs generous whitespace.
- **TUI design guidance** — <https://github.com/diegomarino/tui-design> and the
  "Monospace Design TUI" examples at
  <https://coreyt.github.io/monospace-design-tui/examples/>. Rules applied:
  status is a **glyph plus color** (`✓`, `▲`, `↻`, `◉`, `●`, `○`); color alone
  never carries a state; labels are dim, values are normal; a footer is one
  surface, not a log; use a `▸`/`·` hierarchy instead of decoration.

Reference screenshots were downloaded and their palettes and luminance layout
were measured (btop: ~86% near-black, sparse low-chroma accents; lazygit: bright
semantic accents on a light terminal). The CLI deliberately does **not** paint a
background: it inherits the user's terminal theme, which is the correct choice
for a tool that composes with other programs.

## Applied to CodyPaste

- Banner: `● CodyPaste · session …` followed by aligned `file`, `editor`,
  `mode`, `role`, `link`, `pin`, and `authority` rows. Labels are dim; the link
  is cyan; the offline warning is yellow with `▲`.
- Footer: one redrawn line — state glyph + label, clock, bytes, peers, mode,
  role, PIN. It is cleared before every log line and repainted after, so output
  never fights the editor pane.
- Width awareness: the footer drops low-value fields (clock, bytes, role, pin,
  read-only) before it wraps; at 40 columns it keeps `state · peers · mode`;
  below that it truncates with `…`. `status --watch` truncates every line to the
  terminal width too.
- No color and no footer when stdout is not a TTY, `NO_COLOR`, `TERM=dumb`,
  `--no-color`, `--json`, or `--quiet` is in effect.
- `status` uses an aligned panel with a `▲` session glyph, a dim label column,
  and a plan/limits footer.

## Verification

The binary was run in a real Windows ConPTY (`winpty`/`pywinpty`) at 110×30,
80×30, 60×30, and 40×30. The raw VT stream was parsed with a small ANSI screen
emulator to preserve dim/bold/color, and the final screens were rendered to the
PNGs in this directory:

- [`tui-preview.png`](./tui-preview.png) — the live banner and in-place footer.
- [`status-preview.png`](./status-preview.png) — the `status --watch` panel.

Captured 60-column footer:

```text
  ✓ synced · 0 peers · offline · editor · pin 4821
```

Captured 40-column status panel:

```text
  ▲ T4YEFCASX3VM  offline · editor · p…
    file     S:\lesson.py
    peers    SKM_AVBS15 (host, idle)
    sync     CLEAN · ↑0B · pid 28944
    link     http://127.0.0.1:10188
    pin      4821
    expires  in 8h

  plan free · history 7d · snapshots 5…
```

Repeated redraw frames overwrite the same line (`\r` + clear), so the footer
never scrolls the screen or leaves duplicates. Unit tests cover the width budget,
ANSI-aware length/truncation, and the footer's clear/redraw behavior.
