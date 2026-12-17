# cosmotrim

Offline pruner for nodes on **CometBFT v0.38** and **Cosmos SDK v0.50 (store v1, IAVL v1)**, such as AtomOne v4.

It is built against the same library versions as `atomoned` v4.2.0, so it reads and writes the data in exactly the format the node does.

| Library | Version |
|---|---|
| cometbft | v0.38.23 |
| cometbft-db | v0.14.1 |
| cosmossdk.io/store | v1.1.2 |
| cosmos/iavl | v1.2.2 |
| cosmos/cosmos-db | v1.1.3 |
| goleveldb | same replace as the SDK |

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
make build      # -> build/cosmotrim
make install    # -> $GOPATH/bin/cosmotrim
make test
```

This needs Go 1.23 or newer. With `GOTOOLCHAIN=auto`, Go downloads it automatically.

## Usage

```sh
cosmotrim info  ~/.atomone/data                  # read-only overview
cosmotrim prune ~/.atomone/data --dry-run        # show plan
cosmotrim prune ~/.atomone/data --blocks 100 --versions 10
cosmotrim stats ~/.atomone/data                  # what takes space, per db and key type
```

| Flag | Default | Meaning |
|---|---|---|
| `--blocks` | 100 | Newest blocks to keep (min 2) |
| `--versions` | 10 | Newest app versions to keep (min 2) |
| `--backend` | auto | `auto`, `goleveldb` or `pebbledb` |
| `--tendermint` | true | Prune `blockstore.db` and `state.db` |
| `--cosmos-sdk` | true | Prune `application.db` |
| `--tx_index` | true | Prune `tx_index.db` |
| `--drop-tx-index` | false | Delete `tx_index.db` instead of pruning it. Takes seconds, but every indexed tx, recent ones too, can no longer be found by `tx` / `tx_search` until the node indexes new blocks. The node recreates the database empty on start. Use it only if you do not serve tx queries. |
| `--compact` | true | Compact the databases afterwards |
| `--force` | false | Also delete block headers, commits and parts that are kept for the evidence window, and the state entries below the retain height. The node can then no longer verify evidence older than the retained blocks. |
| `--dry-run` | false | Change nothing |

## Not supported

- Other SDK/CometBFT generations, such as SDK ≤ v0.47 with IAVL v0.x, or CometBFT v1.x. Build a matching version for those.
- rocksdb and cleveldb backends.

## Warning

This tool deletes data. Run it only on a stopped node, try `info` and `--dry-run` first, and keep a backup of anything you cannot re-sync. It is provided as is, without warranty (see `LICENSE`).

## License

MIT, see `LICENSE`.
