// Package appprune prunes old IAVL versions from a Cosmos SDK v0.50 (store
// v1.x, IAVL v1) application database.
//
// Layout read here, as written by github.com/cosmos/cosmos-sdk/store/v2/rootmulti:
//
//	s/latest          latest committed version (gogoproto Int64Value)
//	s/<version>       CommitInfo for that version
//	s/k:<store>/...   one IAVL tree per module store
//
// Every tree is pruned to the same version, and each tree's root hash is
// checked against the commit info before and after, so a store that does not
// match is left untouched and a prune that changed the latest state is caught.
package appprune

import (
	"bytes"
	"errors"
	"fmt"
	"sort"

	dbm "github.com/cosmos/cosmos-db"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	gogotypes "github.com/cosmos/gogoproto/types"
	"github.com/cosmos/iavl"
	idb "github.com/cosmos/iavl/db"
)

const (
	latestVersionKey = "s/latest"
	commitInfoKeyFmt = "s/%d"
	storePrefixFmt   = "s/k:%s/"

	// deleteChunk bounds how many versions one DeleteVersionsTo call removes,
	// so progress is visible and each commit stays small.
	deleteChunk = 1000
)

// LatestVersion returns the latest committed app version, 0 if none.
func LatestVersion(db dbm.DB) (int64, error) {
	bz, err := db.Get([]byte(latestVersionKey))
	if err != nil {
		return 0, err
	}
	if bz == nil {
		return 0, nil
	}
	var v int64
	if err := gogotypes.StdInt64Unmarshal(&v, bz); err != nil {
		return 0, fmt.Errorf("decode %s: %w", latestVersionKey, err)
	}
	return v, nil
}

// CommitInfo returns the commit info stored for version.
func CommitInfo(db dbm.DB, version int64) (*storetypes.CommitInfo, error) {
	bz, err := db.Get([]byte(fmt.Sprintf(commitInfoKeyFmt, version)))
	if err != nil {
		return nil, err
	}
	if bz == nil {
		return nil, fmt.Errorf("no commit info for version %d", version)
	}
	ci := &storetypes.CommitInfo{}
	if err := ci.Unmarshal(bz); err != nil {
		return nil, fmt.Errorf("decode commit info %d: %w", version, err)
	}
	return ci, nil
}

func openTree(db dbm.DB, name string) *iavl.MutableTree {
	pdb := dbm.NewPrefixDB(db, []byte(fmt.Sprintf(storePrefixFmt, name)))
	// skipFastStorageUpgrade=true: never write fast-node data; we only delete.
	return iavl.NewMutableTree(idb.NewWrapper(pdb), 0, true, iavl.NewNopLogger())
}

// StoreStatus describes one module store.
type StoreStatus struct {
	Name     string
	First    int64 // oldest version on disk
	Latest   int64
	Versions int
	Err      error // store cannot be pruned safely; left untouched
}

// Inspect loads every store listed in the latest commit info and checks that
// the tree at the latest version has the committed root hash.
func Inspect(db dbm.DB) (latest int64, stores []StoreStatus, err error) {
	latest, err = LatestVersion(db)
	if err != nil {
		return 0, nil, err
	}
	if latest == 0 {
		return 0, nil, errors.New("application.db has no committed version")
	}
	ci, err := CommitInfo(db, latest)
	if err != nil {
		return latest, nil, err
	}
	infos := append([]storetypes.StoreInfo{}, ci.StoreInfos...)
	sort.Slice(infos, func(i, j int) bool { return infos[i].Name < infos[j].Name })

	for _, si := range infos {
		st := StoreStatus{Name: si.Name}
		tree := openTree(db, si.Name)
		st.Err = checkTree(tree, latest, si.CommitId.Hash)
		if st.Err == nil {
			vs := tree.AvailableVersions()
			if len(vs) == 0 {
				st.Err = errors.New("no versions found")
			} else {
				st.First, st.Latest, st.Versions = int64(vs[0]), int64(vs[len(vs)-1]), len(vs)
			}
		}
		stores = append(stores, st)
	}
	return latest, stores, nil
}

func checkTree(tree *iavl.MutableTree, version int64, want []byte) error {
	if _, err := tree.LoadVersion(version); err != nil {
		return fmt.Errorf("load version %d: %w", version, err)
	}
	if got := tree.Hash(); !bytes.Equal(got, want) {
		return fmt.Errorf("root hash %X does not match commit info %X", got, want)
	}
	return nil
}

// Prune deletes, in every healthy store, all versions <= latest-keep.
// progress is called after each chunk; it may be nil.
func Prune(db dbm.DB, latest int64, stores []StoreStatus, keep uint64,
	progress func(store string, to, target int64)) (pruned []string, errs []error) {

	target := latest - int64(keep)
	ci, err := CommitInfo(db, latest)
	if err != nil {
		return nil, []error{err}
	}
	hashes := map[string][]byte{}
	for _, si := range ci.StoreInfos {
		hashes[si.Name] = si.CommitId.Hash
	}

	for _, st := range stores {
		if st.Err != nil || target < st.First {
			continue
		}
		if st.Latest != latest {
			errs = append(errs, fmt.Errorf("%s: latest version %d != app version %d, skipped", st.Name, st.Latest, latest))
			continue
		}
		tree := openTree(db, st.Name)
		if err := checkTree(tree, latest, hashes[st.Name]); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", st.Name, err))
			continue
		}
		var perr error
		for to := min(st.First+deleteChunk-1, target); ; to = min(to+deleteChunk, target) {
			if perr = tree.DeleteVersionsTo(to); perr != nil {
				break
			}
			if progress != nil {
				progress(st.Name, to, target)
			}
			if to == target {
				break
			}
		}
		if perr != nil {
			errs = append(errs, fmt.Errorf("%s: delete versions: %w", st.Name, perr))
			continue
		}
		// Re-open from disk and make sure the latest state is unchanged.
		if err := checkTree(openTree(db, st.Name), latest, hashes[st.Name]); err != nil {
			errs = append(errs, fmt.Errorf("%s: after prune: %w", st.Name, err))
			continue
		}
		pruned = append(pruned, st.Name)
	}
	return pruned, errs
}
