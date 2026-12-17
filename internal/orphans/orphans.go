// Package orphans removes data that normal pruning never reaches:
//
//   - state.db: validators, consensus params and ABCI responses stored per
//     height, left behind below the pruned range (CometBFT cannot find them
//     again because its height keys are decimal text, not ordered).
//   - application.db: the "s/<version>" commit infos, which the SDK never
//     deletes even after the IAVL versions they describe are pruned.
//   - blockstore.db (force only): headers, commits and parts kept for the
//     evidence window.
//
// Every function deletes only keys whose height it can parse exactly and that
// lie strictly below `floor`.
package orphans

import (
	"bytes"
	"fmt"
	"strconv"

	cmtdb "github.com/cometbft/cometbft-db"
	cmtstate "github.com/cometbft/cometbft/proto/tendermint/state"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
)

const (
	chunk                    = 10000
	valSetCheckpointInterval = 100000
)

// Sweep walks [start,end) and deletes every key pick returns. With dry it only
// counts. The iterator is closed before each write.
func Sweep(db cmtdb.DB, start, end []byte, dry bool,
	pick func(key, value []byte) [][]byte) (scanned, deleted int, err error) {

	for {
		it, err := db.Iterator(start, end)
		if err != nil {
			return scanned, deleted, err
		}
		var del [][]byte
		var next []byte
		for ; it.Valid(); it.Next() {
			if len(del) >= chunk {
				next = append([]byte{}, it.Key()...)
				break
			}
			scanned++
			for _, k := range pick(it.Key(), it.Value()) {
				del = append(del, append([]byte{}, k...))
			}
		}
		if err := it.Error(); err != nil {
			it.Close()
			return scanned, deleted, err
		}
		it.Close()

		if !dry && len(del) > 0 {
			b := db.NewBatch()
			for _, k := range del {
				if err := b.Delete(k); err != nil {
					b.Close()
					return scanned, deleted, err
				}
			}
			if err := b.WriteSync(); err != nil {
				b.Close()
				return scanned, deleted, err
			}
			b.Close()
		}
		deleted += len(del)
		if next == nil {
			return scanned, deleted, nil
		}
		start = next
	}
}

// heightAfter parses the decimal height that follows prefix, up to an
// optional ':' (block part keys are "P:<height>:<index>").
func heightAfter(key []byte, prefix string, allowSuffix bool) (int64, bool) {
	if !bytes.HasPrefix(key, []byte(prefix)) {
		return 0, false
	}
	rest := key[len(prefix):]
	if allowSuffix {
		if i := bytes.IndexByte(rest, ':'); i >= 0 {
			rest = rest[:i]
		}
	}
	h, err := strconv.ParseInt(string(rest), 10, 64)
	if err != nil || h <= 0 {
		return 0, false
	}
	return h, true
}

func prefixEnd(p string) []byte {
	b := []byte(p)
	b[len(b)-1]++
	return b
}

// LowestHeader returns the lowest height that still has a block header ("H:").
// It returns 0 if there is none.
func LowestHeader(db cmtdb.DB) (int64, error) {
	it, err := db.Iterator([]byte("H:"), prefixEnd("H:"))
	if err != nil {
		return 0, err
	}
	defer it.Close()
	var lowest int64
	for ; it.Valid(); it.Next() {
		if h, ok := heightAfter(it.Key(), "H:", false); ok && (lowest == 0 || h < lowest) {
			lowest = h
		}
	}
	return lowest, it.Error()
}

// firstPresent returns the lowest height in [from, upTo] that has a
// "<prefix><height>" entry. Earlier pruning tools could leave headers behind
// whose state entries were already deleted, so a cleanup floor cannot simply
// be the lowest header.
func firstPresent(db cmtdb.DB, prefix string, from, upTo int64) (int64, error) {
	if from < 1 {
		from = 1
	}
	for h := from; h <= upTo; h++ {
		ok, err := db.Has([]byte(fmt.Sprintf("%s%v", prefix, h)))
		if err != nil {
			return 0, err
		}
		if ok {
			return h, nil
		}
	}
	return 0, fmt.Errorf("no %s entry in [%d, %d]", prefix, from, upTo)
}

// StateFloors returns the first height at or above `from` (and up to `upTo`)
// that still has validators, and the first that still has consensus params.
// Validators are kept for the evidence window while CometBFT deletes params
// for every pruned height, so the two floors differ.
func StateFloors(db cmtdb.DB, from, upTo int64) (vals, params int64, err error) {
	if vals, err = firstPresent(db, "validatorsKey:", from, upTo); err != nil {
		return 0, 0, err
	}
	if params, err = firstPresent(db, "consensusParamsKey:", from, upTo); err != nil {
		return 0, 0, err
	}
	return vals, params, nil
}

// keepSet is the set of heights below the floor that must stay because
// entries at or above the floor point to them.
type keepSet map[int64]bool

func loadValidatorsInfo(db cmtdb.DB, h int64) (*cmtstate.ValidatorsInfo, error) {
	bz, err := db.Get([]byte(fmt.Sprintf("validatorsKey:%v", h)))
	if err != nil {
		return nil, err
	}
	if bz == nil {
		return nil, fmt.Errorf("validatorsKey:%d missing", h)
	}
	var v cmtstate.ValidatorsInfo
	if err := v.Unmarshal(bz); err != nil {
		return nil, fmt.Errorf("validatorsKey:%d: %w", h, err)
	}
	return &v, nil
}

func loadParamsInfo(db cmtdb.DB, h int64) (*cmtstate.ConsensusParamsInfo, error) {
	bz, err := db.Get([]byte(fmt.Sprintf("consensusParamsKey:%v", h)))
	if err != nil {
		return nil, err
	}
	if bz == nil {
		return nil, fmt.Errorf("consensusParamsKey:%d missing", h)
	}
	var p cmtstate.ConsensusParamsInfo
	if err := p.Unmarshal(bz); err != nil {
		return nil, fmt.Errorf("consensusParamsKey:%d: %w", h, err)
	}
	return &p, nil
}

// stateKeep works out which entries below floor are still referenced from
// floor and above, and checks they hold full data. If anything is off it
// returns an error and nothing may be deleted.
func stateKeep(db cmtdb.DB, valFloor, paramFloor int64) (vals, params keepSet, err error) {
	vals, params = keepSet{}, keepSet{}

	vi, err := loadValidatorsInfo(db, valFloor)
	if err != nil {
		return nil, nil, err
	}
	if vi.ValidatorSet == nil {
		cp := valFloor - valFloor%valSetCheckpointInterval
		if vi.LastHeightChanged > cp {
			cp = vi.LastHeightChanged
		}
		for _, h := range []int64{vi.LastHeightChanged, cp} {
			if h >= valFloor {
				continue
			}
			full, err := loadValidatorsInfo(db, h)
			if err != nil {
				return nil, nil, err
			}
			if full.ValidatorSet == nil {
				return nil, nil, fmt.Errorf("validatorsKey:%d is referenced from %d but holds no validator set", h, valFloor)
			}
			vals[h] = true
		}
	}

	pi, err := loadParamsInfo(db, paramFloor)
	if err != nil {
		return nil, nil, err
	}
	if pi.ConsensusParams.Equal(&cmtproto.ConsensusParams{}) && pi.LastHeightChanged < paramFloor {
		full, err := loadParamsInfo(db, pi.LastHeightChanged)
		if err != nil {
			return nil, nil, err
		}
		if full.ConsensusParams.Equal(&cmtproto.ConsensusParams{}) {
			return nil, nil, fmt.Errorf("consensusParamsKey:%d is referenced from %d but holds no params", pi.LastHeightChanged, paramFloor)
		}
		params[pi.LastHeightChanged] = true
	}
	return vals, params, nil
}

// State deletes validators below valFloor, consensus params below paramFloor
// and ABCI responses below abciFloor. Use StateFloors to choose them.
func State(db cmtdb.DB, valFloor, paramFloor, abciFloor int64, dry bool) (scanned, deleted int, err error) {
	if valFloor <= 1 && paramFloor <= 1 && abciFloor <= 1 {
		return 0, 0, nil
	}
	vals, params, err := stateKeep(db, valFloor, paramFloor)
	if err != nil {
		return 0, 0, fmt.Errorf("refusing to clean state.db: %w", err)
	}
	pick := func(key, _ []byte) [][]byte {
		if h, ok := heightAfter(key, "validatorsKey:", false); ok && h < valFloor && !vals[h] {
			return [][]byte{key}
		}
		if h, ok := heightAfter(key, "consensusParamsKey:", false); ok && h < paramFloor && !params[h] {
			return [][]byte{key}
		}
		if h, ok := heightAfter(key, "abciResponsesKey:", false); ok && h < abciFloor {
			return [][]byte{key}
		}
		return nil
	}
	// All three prefixes sit between "a" and "w"; other keys are skipped by pick.
	return Sweep(db, []byte("abciResponsesKey:"), []byte("validatorsKey;"), dry, pick)
}

// Blocks deletes block headers, parts, commits and extended commits below
// floor, and the hash index entries of those headers. Used by --force.
func Blocks(db cmtdb.DB, floor int64, dry bool) (scanned, deleted int, err error) {
	if floor <= 1 {
		return 0, 0, nil
	}
	pick := func(key, value []byte) [][]byte {
		for _, p := range []string{"C:", "SC:", "EC:"} {
			if h, ok := heightAfter(key, p, false); ok {
				if h < floor {
					return [][]byte{key}
				}
				return nil
			}
		}
		if h, ok := heightAfter(key, "P:", true); ok {
			if h < floor {
				return [][]byte{key}
			}
			return nil
		}
		if h, ok := heightAfter(key, "H:", false); ok && h < floor {
			out := [][]byte{key}
			var meta cmtproto.BlockMeta
			if meta.Unmarshal(value) == nil && len(meta.BlockID.Hash) > 0 {
				out = append(out, []byte(fmt.Sprintf("BH:%x", meta.BlockID.Hash)))
			}
			return out
		}
		return nil
	}
	return Sweep(db, nil, nil, dry, pick)
}

// CommitInfos deletes the "s/<version>" commit infos below floor from
// application.db. "s/latest" and "s/k:..." keys are never touched.
//
// Only the range ["s/0", "s/:") is scanned: a version starts with a digit
// ('0'..'9'), and ':' is the byte right after '9'. This skips every
// "s/k:<store>/..." IAVL key, which is nearly the whole database.
func CommitInfos(db cmtdb.DB, floor int64, dry bool) (scanned, deleted int, err error) {
	if floor <= 1 {
		return 0, 0, nil
	}
	pick := func(key, _ []byte) [][]byte {
		if h, ok := heightAfter(key, "s/", false); ok && h < floor {
			return [][]byte{key}
		}
		return nil
	}
	return Sweep(db, []byte("s/0"), []byte("s/:"), dry, pick)
}
