package cmd

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/aidilfahmi/cosmotrim/internal/appprune"
	"github.com/aidilfahmi/cosmotrim/internal/cometprune"
	"github.com/aidilfahmi/cosmotrim/internal/dbutil"
	"github.com/aidilfahmi/cosmotrim/internal/orphans"
	"github.com/aidilfahmi/cosmotrim/internal/txindex"
)

var logger = log.New(os.Stdout, "", log.LstdFlags)

func logf(format string, a ...any) { logger.Printf(format, a...) }

func resolve(dataDir string, o *options) (string, error) {
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		return "", err
	}
	if !dbutil.Exists(abs, "blockstore") && !dbutil.Exists(abs, "application") {
		return "", fmt.Errorf("%s does not look like a node data dir (no blockstore.db or application.db)", abs)
	}
	if o.backend == "auto" {
		if o.backend, err = dbutil.DetectBackend(abs); err != nil {
			return "", err
		}
		logf("backend: %s (detected)", o.backend)
	} else {
		if err := dbutil.ValidateBackend(o.backend); err != nil {
			return "", err
		}
		logf("backend: %s", o.backend)
	}
	return abs, nil
}

// appHeight reads the latest app version, opening application.db briefly.
func appHeight(dir, backend string) (int64, error) {
	if !dbutil.Exists(dir, "application") {
		return 0, nil
	}
	db, err := dbutil.OpenApp("application", backend, dir)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	return appprune.LatestVersion(db)
}

func openComet(dir, backend string) (*cometprune.Stores, error) {
	bdb, err := dbutil.OpenComet("blockstore", backend, dir)
	if err != nil {
		return nil, err
	}
	sdb, err := dbutil.OpenComet("state", backend, dir)
	if err != nil {
		bdb.Close()
		return nil, err
	}
	s, err := cometprune.Open(bdb, sdb)
	if err != nil {
		bdb.Close()
		sdb.Close()
		return nil, err
	}
	return s, nil
}

func runInfo(dataDir string, o options) error {
	dir, err := resolve(dataDir, &o)
	if err != nil {
		return err
	}
	if dbutil.Exists(dir, "blockstore") {
		s, err := openComet(dir, o.backend)
		if err != nil {
			return err
		}
		ev := s.State.ConsensusParams.Evidence
		fmt.Printf("blockstore: base=%d height=%d (%d blocks)\n", s.Blocks.Base(), s.Blocks.Height(), s.Blocks.Size())
		fmt.Printf("state:      last_block_height=%d chain_id=%s\n", s.State.LastBlockHeight, s.State.ChainID)
		fmt.Printf("evidence:   max_age_num_blocks=%d max_age_duration=%s\n", ev.MaxAgeNumBlocks, ev.MaxAgeDuration)
		s.Close()
	}
	if dbutil.Exists(dir, "application") {
		db, err := dbutil.OpenApp("application", o.backend, dir)
		if err != nil {
			return err
		}
		defer db.Close()
		latest, stores, err := appprune.Inspect(db)
		if err != nil {
			return err
		}
		fmt.Printf("application: latest_version=%d stores=%d\n", latest, len(stores))
		for _, st := range stores {
			if st.Err != nil {
				fmt.Printf("  %-24s ERROR: %v\n", st.Name, st.Err)
				continue
			}
			fmt.Printf("  %-24s versions %d..%d (%d)\n", st.Name, st.First, st.Latest, st.Versions)
		}
	}
	return nil
}

func runPrune(dataDir string, o options) error {
	if o.blocks < 2 {
		return errors.New("--blocks must be at least 2")
	}
	if o.versions < 2 {
		return errors.New("--versions must be at least 2")
	}
	dir, err := resolve(dataDir, &o)
	if err != nil {
		return err
	}
	if o.dryRun {
		logf("DRY RUN: nothing will be changed")
	}
	started := time.Now()

	var (
		mu       sync.Mutex
		failures []error
	)
	fail := func(step string, err error) {
		logf("ERROR %s: %v", step, err)
		mu.Lock()
		failures = append(failures, fmt.Errorf("%s: %w", step, err))
		mu.Unlock()
	}

	app, err := appHeight(dir, o.backend)
	if err != nil {
		return fmt.Errorf("read app height: %w", err)
	}

	// The application state does not depend on the CometBFT databases (the app
	// height above is already read), so it runs alongside them. Only tx_index
	// needs the retain height from the block store, so those two stay in order.
	// --drop-tx-index replaces the (slow) tx_index scan.
	scanTx := o.txIndex && !o.dropTxIndex

	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		// 1. Block store + state store. The retain height also drives tx_index.
		var retain int64
		if dbutil.Exists(dir, "blockstore") && (o.tendermint || scanTx) {
			var err error
			if retain, err = pruneComet(dir, app, o); err != nil {
				fail("blockstore/state", err)
			}
		}
		// 2. Tx and block index.
		if scanTx && retain > 0 && dbutil.Exists(dir, "tx_index") {
			if err := pruneTxIndex(dir, retain, o); err != nil {
				fail("tx_index", err)
			}
		}
		if o.dropTxIndex && dbutil.Exists(dir, "tx_index") {
			if err := dropTxIndex(dir, o); err != nil {
				fail("tx_index", err)
			}
		}
	}()

	go func() {
		defer wg.Done()
		// 3. Application state.
		if o.cosmosSdk && dbutil.Exists(dir, "application") {
			if err := pruneApp(dir, o); err != nil {
				fail("application", err)
			}
		}
	}()

	wg.Wait()

	logf("finished in %s", time.Since(started).Round(time.Second))
	if len(failures) > 0 {
		return fmt.Errorf("%d step(s) failed: %w", len(failures), errors.Join(failures...))
	}
	return nil
}

func pruneComet(dir string, app int64, o options) (int64, error) {
	s, err := openComet(dir, o.backend)
	if err != nil {
		return 0, err
	}
	defer s.Close()

	plan, err := cometprune.MakePlan(s.Blocks.Base(), s.Blocks.Height(), s.State.LastBlockHeight, app, o.blocks)
	if err != nil {
		return 0, err
	}
	logf("blockstore: base=%d height=%d state=%d app=%d -> retain from %d (%d blocks to prune)",
		plan.Base, plan.Height, plan.StateHeight, plan.AppHeight, plan.RetainHeight, plan.Pruned())
	if plan.Clamped {
		logf("WARNING: app is behind the block store; keeping blocks from app height+1 so the node can replay them")
	}
	if !o.tendermint {
		return plan.RetainHeight, nil
	}

	changed := false
	if !o.dryRun && plan.Pruned() > 0 {
		res, err := s.Prune(plan)
		if err != nil {
			return 0, err
		}
		changed = true
		logf("blockstore: pruned %d blocks; headers/commits from %d kept for evidence; new base=%d",
			res.BlocksPruned, res.EvidenceRetainFrom, s.Blocks.Base())
	}

	// Leftovers below the pruned range that normal pruning never reaches.
	verb := "deleted"
	if o.dryRun {
		verb = "would delete"
	}
	floor := plan.RetainHeight
	if o.force {
		n, err := sweepStep("blockstore", func() (int, int, error) {
			return orphans.Blocks(s.BlockDB, plan.RetainHeight, o.dryRun)
		})
		if err != nil {
			return plan.RetainHeight, err
		}
		logf("blockstore: --force: %s %d keys (headers, commits, parts) below height %d", verb, n, plan.RetainHeight)
		changed = changed || n > 0
	} else if low, err := orphans.LowestHeader(s.BlockDB); err != nil {
		return plan.RetainHeight, err
	} else if low > 0 && low < floor {
		floor = low
	}
	vf, pf, err := orphans.StateFloors(s.StateDB, floor, plan.RetainHeight)
	if err != nil {
		return plan.RetainHeight, fmt.Errorf("state cleanup: %w", err)
	}
	if vf != floor {
		logf("state: lowest header is %d but its validators are already gone; cleaning below %d instead", floor, vf)
	}
	n, err := sweepStep("state", func() (int, int, error) {
		return orphans.State(s.StateDB, vf, pf, floor, o.dryRun)
	})
	if err != nil {
		return plan.RetainHeight, err
	}
	logf("state: %s %d leftover keys (validators below %d, params below %d, abci responses below %d)", verb, n, vf, pf, floor)
	changed = changed || n > 0

	if o.compact && !o.dryRun && changed {
		// Independent databases: compact them at the same time.
		var cwg sync.WaitGroup
		cwg.Add(2)
		go func() {
			defer cwg.Done()
			compact("blockstore", func() error { return dbutil.CompactComet(s.BlockDB) })
		}()
		go func() {
			defer cwg.Done()
			compact("state", func() error { return dbutil.CompactComet(s.StateDB) })
		}()
		cwg.Wait()
	}
	return plan.RetainHeight, nil
}

// sweepStep runs one cleanup and returns the number of keys deleted (or that
// would be deleted in a dry run).
func sweepStep(name string, fn func() (scanned, deleted int, err error)) (int, error) {
	_, deleted, err := fn()
	if err != nil {
		return deleted, fmt.Errorf("%s cleanup: %w", name, err)
	}
	return deleted, nil
}

func dropTxIndex(dir string, o options) error {
	if o.dryRun {
		logf("tx_index: would delete tx_index.db entirely (--drop-tx-index)")
		return nil
	}
	freed, err := dbutil.Drop("tx_index", o.backend, dir)
	if err != nil {
		return err
	}
	logf("tx_index: deleted tx_index.db (%.2f GB freed); the node recreates it empty on start", float64(freed)/1e9)
	return nil
}

func pruneTxIndex(dir string, retain int64, o options) error {
	db, err := dbutil.OpenComet("tx_index", o.backend, dir)
	if err != nil {
		return err
	}
	defer db.Close()
	verb := "deleted"
	if o.dryRun {
		verb = "would delete"
	}
	logf("tx_index: scanning (can take a while on a large index)...")
	last := time.Now()
	scanned, deleted, err := txindex.Prune(db, retain, o.dryRun, func(sc, del int) {
		if time.Since(last) > 30*time.Second {
			logf("tx_index: scanned %d keys, %s %d so far", sc, verb, del)
			last = time.Now()
		}
	})
	logf("tx_index: scanned %d keys, %s %d below height %d", scanned, verb, deleted, retain)
	if err != nil {
		return err
	}
	if o.compact && !o.dryRun && deleted > 0 {
		compact("tx_index", func() error { return dbutil.CompactComet(db) })
	}
	return nil
}

func pruneApp(dir string, o options) error {
	floor, changed, err := pruneAppVersions(dir, o)
	// Commit infos: only when every store was inspected cleanly.
	if floor > 1 {
		db, oerr := dbutil.OpenComet("application", o.backend, dir)
		if oerr != nil {
			return errors.Join(err, oerr)
		}
		defer db.Close()
		_, n, cerr := orphans.CommitInfos(db, floor, o.dryRun)
		if cerr != nil {
			return errors.Join(err, fmt.Errorf("commit info cleanup: %w", cerr))
		}
		verb := "deleted"
		if o.dryRun {
			verb = "would delete"
		}
		logf("application: %s %d old commit infos (s/<version>) below version %d", verb, n, floor)
		changed = changed || n > 0
		if o.compact && !o.dryRun && changed {
			compact("application", func() error { return dbutil.CompactComet(db) })
		}
	} else if o.compact && !o.dryRun && changed {
		db, oerr := dbutil.OpenComet("application", o.backend, dir)
		if oerr != nil {
			return errors.Join(err, oerr)
		}
		defer db.Close()
		compact("application", func() error { return dbutil.CompactComet(db) })
	}
	return err
}

// pruneAppVersions prunes IAVL versions. It returns the lowest version still
// kept in every store (0 if that is not known for sure) and whether anything
// was deleted.
func pruneAppVersions(dir string, o options) (floor int64, changed bool, err error) {
	db, err := dbutil.OpenApp("application", o.backend, dir)
	if err != nil {
		return 0, false, err
	}
	defer db.Close()

	latest, stores, err := appprune.Inspect(db)
	if err != nil {
		return 0, false, err
	}
	target := latest - int64(o.versions)
	logf("application: latest=%d, keeping versions > %d, %d stores", latest, target, len(stores))

	var errs []error
	todo := 0
	floor = latest
	for _, st := range stores {
		switch {
		case st.Err != nil:
			logf("  %-24s SKIP: %v", st.Name, st.Err)
			errs = append(errs, fmt.Errorf("%s: %w", st.Name, st.Err))
			floor = 0
		case target < st.First:
			logf("  %-24s versions %d..%d, nothing to prune", st.Name, st.First, st.Latest)
			if floor != 0 && st.First < floor {
				floor = st.First
			}
		default:
			todo++
			logf("  %-24s versions %d..%d, prune %d", st.Name, st.First, st.Latest, target-st.First+1)
			if floor != 0 && target+1 < floor {
				floor = target + 1
			}
		}
	}
	if o.dryRun || todo == 0 {
		return floor, false, errors.Join(errs...)
	}

	last := time.Now()
	pruned, perrs := appprune.Prune(db, latest, stores, o.versions, func(name string, to, tgt int64) {
		if time.Since(last) > 30*time.Second || to == tgt {
			logf("  %-24s deleted up to %d / %d", name, to, tgt)
			last = time.Now()
		}
	})
	logf("application: pruned %d stores, root hashes verified", len(pruned))
	for _, e := range perrs {
		logf("  ERROR %v", e)
	}
	errs = append(errs, perrs...)
	if len(perrs) > 0 {
		floor = 0 // some store may still hold older versions
	}
	return floor, len(pruned) > 0, errors.Join(errs...)
}

func compact(name string, fn func() error) {
	t := time.Now()
	logf("%s: compacting...", name)
	if err := fn(); err != nil {
		logf("WARNING %s: compaction failed: %v", name, err)
		return
	}
	logf("%s: compacted in %s", name, time.Since(t).Round(time.Second))
}
