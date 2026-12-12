# C06: two-wide finals corridors, bounded experiment

Comparable first-frame visible cross-sections at 0.55–0.75R, never completing across time: 18538/18539 have 370/422 of width two and zero of width three; archived sim finals 42–49 has 561/7384 of width two and 6754/7384 of width three. Untuned 18540 held-out 37/47 two-wide, no width three. The live-finals generator actually uses hardStride=4 pads shared with live-hard, not stride=8 DFS. A narrow simulation is a geometry calibration, not a proof of the actual underlying map generator and not a bot update.

Keep exact default geometry for every existing profile; make the new two-wide geometry explicit and only for finals. Consume the same RNG sample before the width choice and keep graph topology, but do not assume room connectors/resources/whole boards stay identical. Check map viability with all 70 doors, observed hallway widths, explored areas/detours and separate fixed-policy paired trials. Never mix metrics across calibration geometries without labels. Independent pre-code Astra Ultra review: conditional GO for isolated comparison, not release.

Attempt B retains exact baseline rooms/lanes and pad widths near them while narrowing whole pads elsewhere. No per-cell radial clipping seam. Reconstruct with the same geometry RNG stream and keep the original spawn groups, then overlay only as usual. New flag `-finals-protect-entrances` requires `-finals-two-wide`. This addresses entrance calibration, not artificially long U-turns or ring-like observations. Independently reviewed before code.

## Reproducing the frozen experiment

This is a local-only patch against `ad33d526`. Apply it to a throwaway worktree, not to the running checkout. It does not start a bot or contact the game service.

```sh
git apply docs/experiments/C06_TWO_WIDE.patch
go run ./cmd/sim -profile live-finals -finals-two-wide -finals-protect-entrances -seed 42 -rounds 4 -timing=false
```

Use separate output filenames for each run; seeded geometry modes intentionally reuse the sim round label. The stock test, stock live-finals and production game are unchanged. This width adjustment is not a redesign or a result on the real game. Narrow variants still miss observed radial bands and create overly straight paths; the protected variant's first block exposes about 55% floor, compared with about 68–71% in the three live recordings.
