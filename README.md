# cosmos-pruner

Offline pruner for nodes on **CometBFT v0.38** and **Cosmos SDK v0.50 (store v1, IAVL v1)**, such as AtomOne v4.

This branch (`sdk-0.55`) targets the newest generation: **CometBFT v0.40** and **Cosmos SDK v0.55** (`cosmos-sdk/store/v2`, IAVL v1.2.x).
For CometBFT v0.38 and SDK v0.50 to v0.53 (for example AtomOne v4) use the `main` branch.

| Library | Version |
|---|---|
| cometbft | v0.40.1 |
| cometbft-db | v0.14.3 |
| github.com/cosmos/cosmos-sdk/store/v2 | v2.0.0 |
| cosmos/iavl | v1.2.9 |
| cosmos/cosmos-db | v1.1.3 |

Tested with unit tests against the real stores and indexers of these versions. It has not yet been run against a live SDK v0.55 node: use `info` and `--dry-run` first.

## What it prunes

| Database | How |
|---|---|
| `blockstore.db`, `state.db` | CometBFT's own `BlockStore.PruneBlocks` and `Store.PruneStates`, the same code path as `min-retain-blocks`. Headers, commits and validator sets still inside the evidence window (`max_age_num_blocks` and `max_age_duration`) are kept, as the node would keep them. |
| `tx_index.db` | Tx hashes, tx events and block events (kv indexer) below the retain height. A key is deleted only when its height parses exactly. |
| `state.db` leftovers | Validators, consensus params and ABCI responses at heights below the lowest block header still kept. CometBFT cannot find these again after a prune, so they pile up over time. Entries still referenced by newer heights are kept. |
| `application.db` commit infos | The SDK never deletes the `s/<version>` commit infos, so there is one per block ever committed. Those older than the oldest kept IAVL version are deleted. |
| `application.db` | Each module's IAVL tree is pruned to `latest - versions` with IAVL v1 `DeleteVersionsTo`. Each tree's root hash is checked against the commit info before and after. A store that does not match is skipped. |

## Safety

- The node **must be stopped**. If the database is locked, the pruner refuses with "is the node still running?".
- It never creates databases. A wrong path is an error.
- The backend (goleveldb or pebbledb) is detected from the files on disk.
- Blocks the app has not applied yet are always kept, so the node can replay them on start.
- `--dry-run` shows the plan and changes nothing.
- The exit code is non-zero if any step fails.

## Build

```sh
make build      # -> build/cosmos-pruner
make install    # -> $GOPATH/bin/cosmos-pruner
make test
```

This needs Go 1.26 or newer. With `GOTOOLCHAIN=auto`, Go downloads it automatically.

## Usage

```sh
cosmos-pruner info  ~/.atomone/data                  # read-only overview
cosmos-pruner prune ~/.atomone/data --dry-run        # show plan
cosmos-pruner prune ~/.atomone/data --blocks 100 --versions 10
cosmos-pruner stats ~/.atomone/data                  # what takes space, per db and key type
```

| Flag | Default | Meaning |
|---|---|---|
| `--blocks` | 100 | Newest blocks to keep (min 2) |
| `--versions` | 10 | Newest app versions to keep (min 2) |
| `--backend` | auto | `auto`, `goleveldb` or `pebbledb` |
| `--tendermint` | true | Prune `blockstore.db` and `state.db` |
| `--cosmos-sdk` | true | Prune `application.db` |
| `--tx_index` | true | Prune `tx_index.db` |
| `--compact` | true | Compact the databases afterwards |
| `--force` | false | Also delete block headers, commits and parts that are kept for the evidence window, and the state entries below the retain height. The node can then no longer verify evidence older than the retained blocks. |
| `--dry-run` | false | Change nothing |

## Not supported

- Other SDK/CometBFT generations: use the `main` branch for CometBFT v0.38 / SDK v0.50 to v0.53. SDK ≤ v0.47 with IAVL v0.x is not supported.
- rocksdb and cleveldb backends.

## Warning

This tool deletes data. Run it only on a stopped node, try `info` and `--dry-run` first, and keep a backup of anything you cannot re-sync. It is provided as is, without warranty (see `LICENSE`).

## License

MIT, see `LICENSE`.
