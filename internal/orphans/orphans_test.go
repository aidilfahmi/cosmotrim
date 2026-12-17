package orphans

import (
	"fmt"
	"testing"

	cmtdb "github.com/cometbft/cometbft-db"
	cmtstate "github.com/cometbft/cometbft/proto/tendermint/state"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
)

func put(t *testing.T, db cmtdb.DB, key string, m interface{ Marshal() ([]byte, error) }) {
	t.Helper()
	bz, err := m.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Set([]byte(key), bz); err != nil {
		t.Fatal(err)
	}
}

func has(db cmtdb.DB, key string) bool { ok, _ := db.Has([]byte(key)); return ok }

func TestStateCleanup(t *testing.T) {
	db := cmtdb.NewMemDB()
	full := &cmtproto.ValidatorSet{}
	params := cmtproto.ConsensusParams{Block: &cmtproto.BlockParams{MaxBytes: 1}}

	// Orphans left by an older tool: validators 5 and 10, no params.
	put(t, db, "validatorsKey:5", &cmtstate.ValidatorsInfo{ValidatorSet: full, LastHeightChanged: 5})
	put(t, db, "validatorsKey:10", &cmtstate.ValidatorsInfo{ValidatorSet: full, LastHeightChanged: 10})
	// Live range 100..300: full set at 100 (the change), pointers after.
	for h := int64(100); h <= 300; h++ {
		vi := &cmtstate.ValidatorsInfo{LastHeightChanged: 100}
		pi := &cmtstate.ConsensusParamsInfo{LastHeightChanged: 100}
		if h == 100 {
			vi.ValidatorSet = full
			pi.ConsensusParams = params
		}
		put(t, db, fmt.Sprintf("validatorsKey:%d", h), vi)
		put(t, db, fmt.Sprintf("consensusParamsKey:%d", h), pi)
	}
	for h := int64(50); h <= 300; h++ {
		if err := db.Set([]byte(fmt.Sprintf("abciResponsesKey:%d", h)), []byte("r")); err != nil {
			t.Fatal(err)
		}
	}
	db.Set([]byte("genesisDoc"), []byte("g"))
	db.Set([]byte("stateKey"), []byte("s"))

	// Candidate floor 80 has no entries: FindFloor must move up to 100.
	vf, pf, err := StateFloors(db, 80, 300)
	if err != nil || vf != 100 || pf != 100 {
		t.Fatalf("floors=%d,%d err=%v", vf, pf, err)
	}

	// A floor above the change height must keep the entry it points to.
	if _, n, err := State(db, 200, 200, 200, true); err != nil || n == 0 {
		t.Fatalf("dry run n=%d err=%v", n, err)
	}
	if !has(db, "validatorsKey:5") {
		t.Fatal("dry run deleted something")
	}
	if _, _, err := State(db, 200, 200, 200, false); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"validatorsKey:100", "consensusParamsKey:100", "validatorsKey:200",
		"consensusParamsKey:200", "abciResponsesKey:200", "genesisDoc", "stateKey"} {
		if !has(db, k) {
			t.Errorf("%s was deleted", k)
		}
	}
	for _, k := range []string{"validatorsKey:5", "validatorsKey:150", "consensusParamsKey:150",
		"abciResponsesKey:50", "abciResponsesKey:199"} {
		if has(db, k) {
			t.Errorf("%s was kept", k)
		}
	}

	// Refuses when the referenced entry is gone.
	db.Delete([]byte("validatorsKey:100"))
	if _, _, err := State(db, 250, 250, 250, false); err == nil {
		t.Fatal("expected refusal")
	}
}

func TestCommitInfos(t *testing.T) {
	db := cmtdb.NewMemDB()
	for _, k := range []string{"s/1", "s/9", "s/10", "s/latest", "s/k:bank/n1", "s/100"} {
		db.Set([]byte(k), []byte("x"))
	}
	scanned, n, err := CommitInfos(db, 10, false)
	if err != nil || n != 2 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	// Only the 4 numeric commit infos are visited, not latest or IAVL keys.
	if scanned != 4 {
		t.Fatalf("scanned=%d, want 4", scanned)
	}
	for _, k := range []string{"s/10", "s/100", "s/latest", "s/k:bank/n1"} {
		if !has(db, k) {
			t.Errorf("%s deleted", k)
		}
	}
}
