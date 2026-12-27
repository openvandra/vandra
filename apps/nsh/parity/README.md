# Native/web capture harness

Build the web client with the repository's normal web build first, then run from
this checkout's root:

```sh
python3 apps/nsh/parity/run.py
```

Requires macOS, nsh, Go, Python 3, and Playwright's Chromium (`pnpm exec playwright
install chromium`). Native captures use the sibling agentui-nsh checkout's
`scripts/native.sh` lock. Each native acquisition is bounded to three minutes;
the lock is released before Chromium starts. Capture commands run serially.

The harness starts `test/nsh` with a throwaway home and state directory, serves
the built web client, and seeds synthetic conversations through the app facade.
It never uses an installed Node, saved client identity or real agent. It stops
the fixture when capture completes or fails.

Outputs are local under `.nsh/parity`: light/dark 1440×900 images, an additional
1100×900 shell view, web element measurements, logs and command exit status.
Generated links, temporary paths and identities stay in ignored output files.
The harness archives up to three previous capture sets, then clears the current
images and logs so a failed run cannot present stale screenshots as current
evidence. Inspect result.json before treating a set as complete.

The current pass covers pairing, home/new, conversation/plan/images/requests,
queue, composer typing/attachments/mentions/slash, search, project/menu, settings, network,
sharing sections, anonymous guest, expanded edit diff, conversation menu/rename,
provider editing/delete
confirmation, and a populated remote browser with split panes. A capture is
inspection evidence, not a pixel or markup assertion. Populated sharing reviews and the image viewer are included. The OS attachment
picker and additional menus require further fixture coverage. A successful command
does not claim that the clients match visually.
