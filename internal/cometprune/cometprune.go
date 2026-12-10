// Package cometprune prunes the CometBFT block store and state store.
//
// It calls the same functions CometBFT v0.38 uses for min-retain-blocks
// (BlockStore.PruneBlocks then Store.PruneStates), so the result is exactly
// what the node would produce itself: headers, commits and validator sets
// still inside the evidence window are kept.
package cometprune

import (
	"errors"
	"fmt"

	cmtdb "github.com/cometbft/cometbft-db"
	sm "github.com/cometbft/cometbft/state"
	"github.com/cometbft/cometbft/store"
)

// Stores holds the opened block and state stores.
type Stores struct {
	BlockDB    cmtdb.DB
	StateDB    cmtdb.DB
	Blocks     *store.BlockStore
	StateStore sm.Store
	State      sm.State
}

// Open loads the block store and the latest state. The caller closes them
// with Close.
func Open(blockDB, stateDB cmtdb.DB) (*Stores, error) {
	ss := sm.NewStore(stateDB, sm.StoreOptions{DiscardABCIResponses: false})
	st, err := ss.Load()
	if err != nil {
		return nil, fmt.Errorf("load state: %w", err)
	}
	if st.IsEmpty() {
		return nil, errors.New("state store is empty")
	}
	return &Stores{
		BlockDB:    blockDB,
		StateDB:    stateDB,
		Blocks:     store.NewBlockStore(blockDB),
		StateStore: ss,
		State:      st,
	}, nil
}

// Close closes both stores (and their databases).
func (s *Stores) Close() error {
	return errors.Join(s.Blocks.Close(), s.StateStore.Close())
}

// Plan describes what a prune would do.
type Plan struct {
	Base         int64 // lowest block in the block store
	Height       int64 // highest block in the block store
	StateHeight  int64 // last block applied to the state
	AppHeight    int64 // last committed app version, 0 if unknown
	RetainHeight int64 // first block that will be kept
	Clamped      bool  // retain height lowered to keep blocks the app still needs
}

// Pruned is the number of blocks the plan removes.
func (p Plan) Pruned() int64 {
	if p.RetainHeight <= p.Base {
		return 0
	}
	return p.RetainHeight - p.Base
}

// MakePlan computes the retain height that keeps the newest `keep` blocks.
// The anchor is the lower of the block store height and the state height, so
// a block saved but not yet applied is never counted as kept. If the app is
// behind, CometBFT replays blocks AppHeight+1.. on start, so those are kept.
func MakePlan(base, height, stateHeight, appHeight int64, keep uint64) (Plan, error) {
	p := Plan{Base: base, Height: height, StateHeight: stateHeight, AppHeight: appHeight}
	if keep < 1 {
		return p, errors.New("must keep at least 1 block")
	}
	if height <= 0 || base <= 0 {
		return p, errors.New("block store is empty")
	}
	anchor := min(height, stateHeight)
	retain := anchor - int64(keep) + 1
	if appHeight > 0 && retain > appHeight+1 {
		retain = appHeight + 1
		p.Clamped = true
	}
	if retain < base {
		retain = base
	}
	p.RetainHeight = retain
	return p, nil
}

// Result reports what Prune did.
type Result struct {
	BlocksPruned       uint64
	EvidenceRetainFrom int64 // headers/commits from this height on were kept for evidence
}

// Prune applies the plan.
func (s *Stores) Prune(p Plan) (Result, error) {
	if p.Pruned() == 0 {
		return Result{}, nil
	}
	pruned, evidencePoint, err := s.Blocks.PruneBlocks(p.RetainHeight, s.State)
	if err != nil {
		return Result{}, fmt.Errorf("prune block store: %w", err)
	}
	if err := s.StateStore.PruneStates(p.Base, p.RetainHeight, evidencePoint); err != nil {
		return Result{BlocksPruned: pruned, EvidenceRetainFrom: evidencePoint},
			fmt.Errorf("prune state store: %w", err)
	}
	return Result{BlocksPruned: pruned, EvidenceRetainFrom: evidencePoint}, nil
}
