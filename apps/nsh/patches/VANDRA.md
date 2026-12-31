# nsh 0.8.1, with eight fixes

## nsh-base, with three from upstream

`nsh-base-0.8.1.patch` changes three files of the `nsh-base` 0.8.1 crate as
published on crates.io (sha256
`c1b3a7027e64e2c3eb90011eac9ba2a5153612fc94ce708a82b3dbcd4d341e92`, from
<https://github.com/longbridge/nsh> at `98b97b1cca7ee1a316e22747458d11c112b44c47`).
The crate, and so the code the patch quotes and adds, is Copyright 2026
Longbridge, under the Apache License 2.0: [LICENSE-APACHE](LICENSE-APACHE), as
nsh installs it. The crate has neither that file nor a NOTICE of its own.

In `src/rich_editor/view/controller.rs`, `sink_selection` no longer follows
the caret a deletion leaves. It is the check upstream added in
`7a885eff9414a4f14ee57dcf38e41c746fc3d735` (longbridge/nsh#4393), first
released in 0.9.0. Without it, deleting several characters in a row on iOS
takes some of the wrong ones. `../ext/nsh-base-test` covers it.

In `src/rich_editor/view/render.rs`, `inline_of` appends a zero-width
`Piece::Filler` whenever a textblock ends in a hard line break (`hardBreak` or
a trailing newline in a code block), as upstream added in
`1e2045adf1c239fa7426ab8d8a1c96818d6ca95f` (longbridge/nsh#4305, widened in
`a8277b4689`, longbridge/nsh#5839). Without it, CoreText gives the empty line
after a trailing newline no line box, so inserting one or more consecutive line
breaks in the composer leaves the caret on the preceding line and the editor
one line too short. `../ext/nsh-base-test/tests/newlines.rs` covers it.

In `src/rich_editor/view/geometry.rs` and `src/rich_editor/view/controller.rs`,
`Geometry::line_edge` returns `(usize, Affinity)` and keeps `Downstream`
affinity on empty hard lines instead of forcing `Upstream` (upstream
`a8277b4689`, longbridge/nsh#5839). Without it, pressing `Cmd+Right` on an
empty line between consecutive hard breaks snapped the caret back to the
previous line, and `Cmd+Backspace` then deleted the previous line.

## nsh-core, with one of our own

`nsh-core-0.8.1.patch` changes two files of the `nsh-core` 0.8.1 crate as
published on crates.io (sha256
`ad4d1b16bf80a42175276b5e918fe38babab810f735cad7b72a7253d9d7515b3`), from the
same commit and under the same licence.

nsh makes a list's views out of sight over several frames. A view still
waiting when what it is in left the tree was forgotten, though its made parents
are kept and not made again when they are back: a sidebar row stayed blank
after the sidebar folded or the phone closed. `src/core/pace.rs` now sets such
views aside, and `src/core/mod.rs` has them wait again when something is put
back. `../ext/nsh-base-test/tests/waiting_views.rs` covers it.

## nsh-platform-macos, with four fixes

`nsh-platform-macos-0.8.1.patch` changes six files of the `nsh-platform-macos`
0.8.1 crate as published on crates.io (sha256
`221e379a14774a9729ae5fb7488e91888d985d7a5eda9fa7441d904544df4284`), from the
same commit and under the same licence.

On a Mac, Command+C and Command+A go to whatever has the keyboard focus. A
focused button or row looked for the window's selection only in itself, found
none and kept the key, so text selected in a conversation was not copied after
any button had been pressed. In `src/view.rs` it now asks the window it is in,
as the context menu's Copy does.

Window capture can leave the progress input of a shader advancing while all
three output surfaces are in use. In `src/shader.rs`, if a progress effect
still needs a frame after 100 ms with no pending work and no available
surface, it switches to the engine's asynchronous pixel path. Keep showing
the previous frame until the next one arrives.

Key-down events holding shortcut modifiers (`Command`, `Control`, or `Option`)
unconditionally switched `InputModality` to `Keyboard` in `src/keymap.rs`,
`src/keyboard.rs`, and `src/input.rs`, even when the shortcut matched no
binding. Pressing `Cmd+R` or `Cmd+C` after clicking a view revealed a stale
`focus-visible:` ring around that pointer-focused view (fixed upstream after
0.8.1 in longbridge/nsh#5639). Shortcut-modified key events now leave the
current input modality unchanged.

In `src/text.rs`, `break_len` also recognizes VT (`\u{b}`) and FF (`\u{c}`) as
hard line breaks (upstream `a8277b4689`, longbridge/nsh#5839), matching iOS and
Windows so hit-testing blank lines separated by those breaks resolves back to
the blank line, with regression tests covering multiple consecutive trailing
newlines under CoreText.

## How they are built in

`../prepare-nsh-base.py` takes the published crates from cargo's cache, or has
cargo download them, checks their sha256, unpacks them below `../.nsh` and applies
the patches. `../.cargo/config.toml` puts the results in place of the published
crates; cargo's cache and nsh's own files stay as they are. When it was not
run, cargo stops at the missing `.nsh/run-prepare-nsh-base.py-first/nsh-base`
rather than build without the fixes. That setting holds for the crates in
`../ext` too, so their `Cargo.lock` files say it.

Once `nsh.json` asks for a release containing all three `nsh-base` fixes
(#4393, #4305, #5839), delete the `nsh-base` patch and its entries in
`../prepare-nsh-base.py` and `../.cargo/config.toml`. The other two stay until
a release has a fix of its own, so make them again for the version asked for:
for `nsh-core`, 0.10.1 has none; for `nsh-platform-macos`, look. With none left,
delete this directory, the script and the calls to it, `../ext/nsh-base-test`
and `../.cargo/config.toml`.
