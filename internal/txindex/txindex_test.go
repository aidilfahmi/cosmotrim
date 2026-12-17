package txindex

import (
	"fmt"
	"testing"

	cmtdb "github.com/cometbft/cometbft-db"
	abci "github.com/cometbft/cometbft/abci/types"
	blockkv "github.com/cometbft/cometbft/state/indexer/block/kv"
	"github.com/cometbft/cometbft/state/txindex/kv"
	"github.com/cometbft/cometbft/types"
)

// fill indexes txs and block events for heights 1..n with CometBFT's own
// indexers, so the keys are exactly what a node writes.
func fill(t *testing.T, db cmtdb.DB, n int64) {
	t.Helper()
	txi := kv.NewTxIndex(db)
	bi := blockkv.New(cmtdb.NewPrefixDB(db, []byte("block_events")))
	for h := int64(1); h <= n; h++ {
		ev := []abci.Event{{Type: "transfer", Attributes: []abci.EventAttribute{
			{Key: "recipient", Value: fmt.Sprintf("addr/with/slash-%d", h), Index: true},
			{Key: "amount", Value: "10uatone", Index: true},
		}}}
		for i := uint32(0); i < 2; i++ {
			tx := types.Tx(fmt.Sprintf("tx-%d-%d", h, i))
			if err := txi.Index(&abci.TxResult{Height: h, Index: i, Tx: tx,
				Result: abci.ExecTxResult{Events: ev}}); err != nil {
				t.Fatal(err)
			}
		}
		if err := bi.Index(types.EventDataNewBlockEvents{Height: h, Events: ev}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestEveryKeyIsRecognised(t *testing.T) {
	db := cmtdb.NewMemDB()
	fill(t, db, 20)
	it, _ := db.Iterator(nil, nil)
	defer it.Close()
	for ; it.Valid(); it.Next() {
		if _, ok := HeightOf(it.Key(), it.Value()); !ok {
			t.Errorf("unrecognised key %q", it.Key())
		}
	}
}

func TestPrune(t *testing.T) {
	db := cmtdb.NewMemDB()
	fill(t, db, 50)
	if err := db.Set([]byte("unrelated"), []byte("x")); err != nil {
		t.Fatal(err)
	}

	_, wouldDelete, err := Prune(db, 31, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, deleted, err := Prune(db, 31, false, nil)
	if err != nil || deleted != wouldDelete || deleted == 0 {
		t.Fatalf("deleted=%d dry=%d err=%v", deleted, wouldDelete, err)
	}

	it, _ := db.Iterator(nil, nil)
	defer it.Close()
	for ; it.Valid(); it.Next() {
		h, ok := HeightOf(it.Key(), it.Value())
		if ok && h < 31 {
			t.Fatalf("key for height %d left: %q", h, it.Key())
		}
	}
	if v, _ := db.Get([]byte("unrelated")); v == nil {
		t.Fatal("unrelated key deleted")
	}

	// Kept txs are still found through CometBFT's own search.
	txi := kv.NewTxIndex(db)
	for h := int64(1); h <= 50; h++ {
		r, err := txi.Get(types.Tx(fmt.Sprintf("tx-%d-0", h)).Hash())
		if err != nil {
			t.Fatal(err)
		}
		if (r != nil) != (h >= 31) {
			t.Fatalf("height %d: present=%v", h, r != nil)
		}
	}
}
