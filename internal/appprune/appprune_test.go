package appprune

import (
	"fmt"
	"testing"

	"cosmossdk.io/log/v2"
	dbm "github.com/cosmos/cosmos-db"
	pruningtypes "github.com/cosmos/cosmos-sdk/store/v2/pruning/types"
	"github.com/cosmos/cosmos-sdk/store/v2/rootmulti"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
)

var storeNames = []string{"bank", "staking", "gov"}

func newMultiStore(t *testing.T, db dbm.DB) (*rootmulti.Store, map[string]*storetypes.KVStoreKey) {
	t.Helper()
	rs := rootmulti.NewStore(db, log.NewNopLogger())
	rs.SetPruning(pruningtypes.NewPruningOptions(pruningtypes.PruningNothing))
	keys := map[string]*storetypes.KVStoreKey{}
	for _, n := range storeNames {
		keys[n] = storetypes.NewKVStoreKey(n)
		rs.MountStoreWithDB(keys[n], storetypes.StoreTypeIAVL, nil)
	}
	if err := rs.LoadLatestVersion(); err != nil {
		t.Fatal(err)
	}
	return rs, keys
}

// commit writes `n` versions exactly like a running app would.
func commit(rs *rootmulti.Store, keys map[string]*storetypes.KVStoreKey, n int) {
	for i := 0; i < n; i++ {
		v := rs.LastCommitID().Version + 1
		for name, k := range keys {
			kv := rs.GetKVStore(k)
			kv.Set([]byte(fmt.Sprintf("key-%d", v%7)), []byte(fmt.Sprintf("%s-%d", name, v)))
			if v%3 == 0 {
				kv.Delete([]byte(fmt.Sprintf("key-%d", (v+1)%7)))
			}
		}
		rs.Commit()
	}
}

func TestPruneMatchesSDK(t *testing.T) {
	db := dbm.NewMemDB()
	rs, keys := newMultiStore(t, db)
	commit(rs, keys, 2500) // > deleteChunk, so chunking is exercised
	wantHash := rs.LastCommitID().Hash

	latest, stores, err := Inspect(db)
	if err != nil {
		t.Fatal(err)
	}
	if latest != 2500 || len(stores) != len(storeNames) {
		t.Fatalf("latest=%d stores=%d", latest, len(stores))
	}
	for _, st := range stores {
		if st.Err != nil || st.First != 1 || st.Latest != 2500 {
			t.Fatalf("bad status %+v", st)
		}
	}

	pruned, errs := Prune(db, latest, stores, 5, nil)
	if len(errs) > 0 || len(pruned) != len(storeNames) {
		t.Fatalf("pruned=%v errs=%v", pruned, errs)
	}

	// Inspect again: only the newest 5 versions remain.
	_, stores, err = Inspect(db)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range stores {
		if st.Err != nil || st.First != 2496 || st.Versions != 5 {
			t.Fatalf("after prune %+v", st)
		}
	}

	// The SDK store reopens at the same app hash, can read old-but-kept
	// versions, cannot read pruned ones, and keeps committing.
	rs2, keys2 := newMultiStore(t, db)
	if got := rs2.LastCommitID(); got.Version != 2500 || string(got.Hash) != string(wantHash) {
		t.Fatalf("reopened at %v", got)
	}
	if _, err := rs2.CacheMultiStoreWithVersion(2496); err != nil {
		t.Fatalf("kept version unreadable: %v", err)
	}
	if _, err := rs2.CacheMultiStoreWithVersion(2495); err == nil {
		t.Fatal("pruned version still readable")
	}
	commit(rs2, keys2, 3)
	if rs2.LastCommitID().Version != 2503 {
		t.Fatal("commit after prune failed")
	}
}

func TestNothingToPrune(t *testing.T) {
	db := dbm.NewMemDB()
	rs, keys := newMultiStore(t, db)
	commit(rs, keys, 4)
	latest, stores, err := Inspect(db)
	if err != nil {
		t.Fatal(err)
	}
	pruned, errs := Prune(db, latest, stores, 10, nil)
	if len(pruned) != 0 || len(errs) != 0 {
		t.Fatalf("pruned=%v errs=%v", pruned, errs)
	}
}

func TestHashMismatchIsSkipped(t *testing.T) {
	db := dbm.NewMemDB()
	rs, keys := newMultiStore(t, db)
	commit(rs, keys, 20)

	// Corrupt the committed hash of one store in the latest commit info.
	ci, err := CommitInfo(db, 20)
	if err != nil {
		t.Fatal(err)
	}
	ci.StoreInfos[0].CommitId.Hash = []byte("not-the-hash")
	bz, _ := ci.Marshal()
	if err := db.Set([]byte("s/20"), bz); err != nil {
		t.Fatal(err)
	}

	latest, stores, err := Inspect(db)
	if err != nil {
		t.Fatal(err)
	}
	bad := ci.StoreInfos[0].Name
	pruned, _ := Prune(db, latest, stores, 5, nil)
	for _, p := range pruned {
		if p == bad {
			t.Fatalf("store %s with bad hash was pruned", bad)
		}
	}
	if len(pruned) != len(storeNames)-1 {
		t.Fatalf("pruned=%v", pruned)
	}
}
