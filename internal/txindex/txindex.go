// Package txindex prunes the CometBFT v0.38 "kv" tx and block indexes, which
// share tx_index.db:
//
//	<32-byte tx hash>                                  -> abci.TxResult
//	<composite>/<value>/<height>/<index>[$es$<seq>]    -> tx hash   (tx.height and events)
//	"block_events" + orderedcode(key, height)          -> height    (block primary key)
//	"block_events" + orderedcode(key, value, height, ...) -> height (block events)
//
// A key is deleted only when its height can be parsed exactly; anything
// unrecognised is left alone.
package txindex

import (
	"bytes"
	"strconv"
	"strings"

	cmtdb "github.com/cometbft/cometbft-db"
	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/cometbft/cometbft/crypto/tmhash"
	"github.com/google/orderedcode"
)

const (
	blockEventsPrefix = "block_events"
	eventSeqSeparator = "$es$"
	// keys collected per pass; the iterator is closed before each write so
	// no backend ever sees writes inside a live iterator's range.
	chunk = 10000
)

// HeightOf returns the block height a tx_index.db entry belongs to.
func HeightOf(key, value []byte) (int64, bool) {
	if bytes.HasPrefix(key, []byte(blockEventsPrefix)) {
		return blockKeyHeight(key[len(blockEventsPrefix):])
	}
	if len(key) == tmhash.Size {
		if h, ok := txResultHeight(key, value); ok {
			return h, true
		}
	}
	if len(value) == tmhash.Size {
		return txEventKeyHeight(key)
	}
	return 0, false
}

func txResultHeight(key, value []byte) (int64, bool) {
	var r abci.TxResult
	if err := r.Unmarshal(value); err != nil || r.Height <= 0 {
		return 0, false
	}
	if !bytes.Equal(tmhash.Sum(r.Tx), key) {
		return 0, false
	}
	return r.Height, true
}

// txEventKeyHeight parses ".../<height>/<index>[$es$<seq>]". The composite key
// and value may contain '/', so it is parsed from the end.
func txEventKeyHeight(key []byte) (int64, bool) {
	s := string(key)
	last := strings.LastIndexByte(s, '/')
	if last < 0 {
		return 0, false
	}
	idx := s[last+1:]
	if i := strings.Index(idx, eventSeqSeparator); i >= 0 {
		if _, err := strconv.ParseInt(idx[i+len(eventSeqSeparator):], 10, 64); err != nil {
			return 0, false
		}
		idx = idx[:i]
	}
	if _, err := strconv.ParseUint(idx, 10, 32); err != nil {
		return 0, false
	}
	prev := strings.LastIndexByte(s[:last], '/')
	if prev < 0 {
		return 0, false
	}
	h, err := strconv.ParseInt(s[prev+1:last], 10, 64)
	if err != nil || h <= 0 {
		return 0, false
	}
	return h, true
}

func blockKeyHeight(key []byte) (int64, bool) {
	var (
		k, v string
		h    int64
	)
	if rest, err := orderedcode.Parse(string(key), &k, &h); err == nil && rest == "" && h > 0 {
		return h, true
	}
	if _, err := orderedcode.Parse(string(key), &k, &v, &h); err == nil && h > 0 {
		return h, true
	}
	return 0, false
}

// Prune deletes every entry below retainHeight. With dryRun it only counts.
// progress, if not nil, is called after each chunk with the running totals.
func Prune(db cmtdb.DB, retainHeight int64, dryRun bool,
	progress func(scanned, deleted int)) (scanned, deleted int, err error) {
	var start []byte
	for {
		it, err := db.Iterator(start, nil)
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
			if h, ok := HeightOf(it.Key(), it.Value()); ok && h < retainHeight {
				del = append(del, append([]byte{}, it.Key()...))
			}
		}
		if err := it.Error(); err != nil {
			it.Close()
			return scanned, deleted, err
		}
		it.Close()

		if !dryRun && len(del) > 0 {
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
		if progress != nil {
			progress(scanned, deleted)
		}
		if next == nil {
			return scanned, deleted, nil
		}
		start = next
	}
}
