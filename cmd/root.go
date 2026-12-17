package cmd

import (
	"os"

	"github.com/spf13/cobra"
)

type options struct {
	backend     string
	blocks      uint64
	versions    uint64
	tendermint  bool
	cosmosSdk   bool
	txIndex     bool
	dropTxIndex bool
	compact     bool
	dryRun      bool
	force       bool
}

func Execute() {
	var o options
	root := &cobra.Command{
		Use:           "cosmotrim",
		Short:         "Offline pruner for CometBFT v0.38 / Cosmos SDK v0.50 (IAVL v1) node data",
		SilenceUsage:  true,
		SilenceErrors: false,
	}
	root.CompletionOptions.DisableDefaultCmd = true

	pf := root.PersistentFlags()
	pf.StringVar(&o.backend, "backend", "auto", "database backend: auto, goleveldb or pebbledb")

	prune := &cobra.Command{
		Use:   "prune <data-dir>",
		Short: "Prune blocks, state, tx index and app versions. The node must be stopped.",
		Args:  cobra.ExactArgs(1),
		RunE:  func(_ *cobra.Command, args []string) error { return runPrune(args[0], o) },
	}
	f := prune.Flags()
	f.Uint64VarP(&o.blocks, "blocks", "b", 100, "number of newest blocks to keep (min 2)")
	f.Uint64VarP(&o.versions, "versions", "v", 10, "number of newest app state versions to keep (min 2)")
	f.BoolVar(&o.tendermint, "tendermint", true, "prune blockstore.db and state.db")
	f.BoolVar(&o.cosmosSdk, "cosmos-sdk", true, "prune application.db")
	f.BoolVar(&o.txIndex, "tx_index", true, "prune tx_index.db")
	f.BoolVar(&o.dropTxIndex, "drop-tx-index", false, "delete tx_index.db instead of pruning it (fast; ALL indexed txs, also recent ones, become unsearchable; the node recreates it empty)")
	f.BoolVar(&o.compact, "compact", true, "compact pruned databases afterwards")
	f.BoolVar(&o.force, "force", false, "also delete block headers/commits kept for evidence (node can no longer verify older evidence)")
	f.BoolVar(&o.dryRun, "dry-run", false, "show what would be pruned, change nothing")

	info := &cobra.Command{
		Use:   "info <data-dir>",
		Short: "Show heights and versions without pruning. The node must be stopped.",
		Args:  cobra.ExactArgs(1),
		RunE:  func(_ *cobra.Command, args []string) error { return runInfo(args[0], o) },
	}

	stats := &cobra.Command{
		Use:   "stats <data-dir>",
		Short: "Show what takes space in each database. The node must be stopped.",
		Args:  cobra.ExactArgs(1),
		RunE:  func(_ *cobra.Command, args []string) error { return runStats(args[0], o) },
	}

	root.AddCommand(prune, info, stats)
	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}
