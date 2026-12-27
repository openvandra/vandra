# Conversation history measurement

Run `nsh test bench/history.test.ts` from `apps/nsh`. This headless fixture opens 320 synthetic conversations' turns, each with a completed tool call, then prepends three pages of 64 such turns (64 tool calls per page). Timings include test-driver settlement and are individual observations, not a statistical comparison or native frame measurements.

On the same machine before the indexing change, opening took 4,567 ms and the three prepends took 2,039, 2,027, and 2,067 ms. Afterward, an untraced run took 1,595 ms to open and 25, 29, and 64 ms to prepend; a later untraced run took 528 ms to open and 169, 8, and 21 ms to prepend. The variation includes bundling and host startup. The fixture does not measure native scrolling, or a single turn with 64 tool calls.

The scroller owns virtualized cells and scroll anchoring. The projection retains the same row and its local data when a page leaves it unchanged, while results, requests, or plans that affect it invalidate that row. The headless projection tests check those identity and matching rules; they do not establish native cell lifecycle counts.

## One tool-heavy streaming turn

Run `nsh test bench/heavy-history.test.ts`. The fixture opens 320 earlier turns followed by one running turn with 64 tool calls. It appends the corresponding results at a requested 250 ms interval while three 64-turn pages are prepended. The test checks all results arrive and that the third prepend starts before streaming ends. Timings are individual headless observations; prepend and open include test-driver settlement, while the synchronous write cost excludes later native presentation.

| Version                          | Open ms | Prepend ms            | Mean / maximum result write ms |
| -------------------------------- | ------: | --------------------- | -----------------------------: |
| Before retaining unchanged parts |   1,265 | 2,015 / 2,010 / 2,012 |                      387 / 626 |
| After retaining unchanged parts  |     440 | 35 / 87 / 115         |                        16 / 82 |

The baseline prepends started after 2, 5, and 10 results; the optimized prepends started after 2, 2, and 3. The different host startup and overlapping work affect these individual samples; they are not frame or native-window measurements. The cache rebuilds a part when its item, matching result or request, live state, plan, media, or media callbacks change; it discards entries no longer in the turn.

## A large Network

Run `nsh test bench/large-network.test.ts` (add `--trace` for each step's commit). `LargeNetworkProbe.tsx` opens five synthetic machines: one with 22 projects and 320 conversations, seven of them running, and four with 5 projects and 40 conversations each. Its buttons publish a snapshot that changes nothing shown (quiet), a live tick that moves the running conversations' activity and cost, and a conversation whose turn ends. The test fails when a step takes longer than its bound, settling included.

Before the sidebar and home page read the snapshot through memos, every published snapshot rebuilt the whole sidebar. At 22 projects and 40 conversations on one machine, a quiet tick took 1,277 ms (a 231 ms commit of 70,596 ops and 6,226 mount items) and a live tick 1,480 ms; at the full scale the first frame's JavaScript ran past the test's limit and was interrupted. Afterwards, at the full scale (headless, `--release`, single observations):

| Step                             | Commit ms |    Ops | Mount items |
| -------------------------------- | --------: | -----: | ----------: |
| First frame                      |       318 | 59,518 |      27,383 |
| Quiet tick                       |       1.5 |    260 |          17 |
| Live tick                        |       5.5 |  1,309 |      99–134 |
| Opening a conversation           |        18 | 10,423 |       2,210 |
| Opening another conversation     |        12 |  7,093 |         369 |
| Live tick in a conversation      |       1.1 |    143 |          17 |
| Folding a project                |        23 |    836 |          75 |
| Back to the home page            |        81 | 32,824 |       5,562 |
| A turn ends (sidebar row status) |     43–77 | 33–41k |      25–31k |

The last two are inside agentui-nsh: its sidebar rebuilds every row when any row's data changes, and `ItemGroup` columns measure each meta against all the others.

## Machines with thousands of conversations, at work

`bench/large-nodes.check.ts` opens `LargeNodesProbe.tsx`: the real client and app over five synthetic machines, the first with 3,700 conversations and 300 projects, the second with 1,500 and 80, and ten agents that change their conversations all the while. It fails when the app answers nothing for 100 ms after its start, when another machine takes a second, when a machine is shown as offline or an error appears on the way, or when the changes keep the app at work for a quarter of the time. Copy it to `.nsh/large-nodes.test.ts` and run `nsh test --release .nsh/large-nodes.test.ts`.

The machines are in the app's own process: neither encryption nor a connection is measured, and the window is headless. All numbers below are from this synthetic network and synthetic data (milliseconds, two runs per step on the same machine, `--release`):

| Step                                                            |         Start |          Home longest (CPU) | Conversation longest (CPU) |   Project longest (CPU) |          Open |        Switch there (longest) |         Switch back (longest) | Offline |
| --------------------------------------------------------------- | ------------: | --------------------------: | -------------------------: | ----------------------: | ------------: | ----------------------------: | ----------------------------: | ------: |
| 0. Before                                                       | 1,903 / 1,869 | 1,144 (100%) / 1,108 (100%) |    740 (100%) / 747 (100%) | 755 (100%) / 726 (100%) | 1,237 / 1,216 | 1,872 (1,055) / 1,756 (1,074) | 3,648 (1,079) / 3,728 (1,061) |   5 / 5 |
| 1. Incremental row decoding                                     | 1,619 / 1,543 |       842 (98%) / 824 (98%) |      379 (96%) / 376 (96%) |   382 (96%) / 373 (96%) |     520 / 506 |     1,531 (806) / 1,476 (733) |     2,876 (808) / 2,673 (751) |   5 / 5 |
| 2. Frame-batched & 8 ms sliced decoding (committed with step 1) |     245 / 234 |       781 (96%) / 790 (96%) |      378 (92%) / 380 (92%) |   377 (92%) / 372 (92%) |     497 / 508 |         669 (752) / 687 (749) |     1,450 (612) / 1,337 (556) |   5 / 5 |
| 3. Indexed lookups                                              |     246 / 252 |       122 (61%) / 116 (61%) |      104 (52%) / 101 (51%) |    102 (52%) / 99 (51%) |     134 / 138 |         310 (103) / 320 (108) |         532 (123) / 561 (149) |   5 / 5 |
| 4. Per-field snapshot view & stable lists                       |     244 / 263 |         43 (21%) / 38 (21%) |        42 (14%) / 30 (15%) |     30 (15%) / 32 (14%) |     134 / 134 |           315 (65) / 316 (69) |         535 (126) / 547 (123) |   5 / 5 |
| 5. Connecting state during switch                               |     242 / 239 |         38 (22%) / 37 (22%) |        28 (14%) / 26 (15%) |     31 (15%) / 33 (15%) |     133 / 131 |           319 (67) / 311 (66) |         543 (132) / 536 (131) |   0 / 0 |

Idle process CPU without the measurement beat was 0% before and after (1–2% with the beat while agents are paused). Switching back to the 3,700-conversation / 300-project machine still has one frame slightly above the 100 ms target (131 ms in the step-5 table above; 113 ms on a second headless machine after avoiding BigInt sort allocations and redundant sorts, where 65 ms is `uiPublish` and the remainder is mounting 300 non-virtualized `ProjectLines` rows in `ItemGroup`).

When lists arrive in many small batches (40 rows per batch instead of 1,024) on the same headless synthetic machine, switching dropped from 8,562 ms (95% busy, longest 917 ms) to 697 ms (longest 63 ms) to the second machine, and from 35,017 ms (96% busy, longest 987 ms) to 1,693 ms (longest 118 ms) back to the large machine.
