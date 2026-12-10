package cmd

import (
	"fmt"
	"sort"
	"strings"

	"github.com/aidilfahmi/cosmotrim/internal/dbutil"
)

type iterator interface {
	Valid() bool
	Next()
	Key() []byte
	Value() []byte
	Error() error
	Close() error
}

// group names the kind of data a key belongs to.
//
//	application: s/k:<store>/<node-kind byte>   (IAVL node, root, fast node)
//	others:      the text before the first ':' or '/'
func group(db string, key []byte) string {
	s := string(key)
	if db == "application" && strings.HasPrefix(s, "s/k:") {
		if i := strings.IndexByte(s[4:], '/'); i >= 0 {
			rest := s[4+i+1:]
			kind := "?"
			if len(rest) > 0 {
				kind = fmt.Sprintf("0x%02x", rest[0])
			}
			return s[:4+i+1] + kind
		}
	}
	if db == "tx_index" && len(key) == 32 {
		return "<tx result>"
	}
	end := len(s)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ':' || c == '/' || c < 0x20 || c > 0x7e {
			end = i
			break
		}
	}
	if end == 0 {
		return fmt.Sprintf("0x%02x...", s[0])
	}
	return s[:end]
}

func tally(name string, it iterator) error {
	defer it.Close()
	type agg struct{ n, bytes int64 }
	m := map[string]*agg{}
	var total agg
	for ; it.Valid(); it.Next() {
		g := group(name, it.Key())
		a := m[g]
		if a == nil {
			a = &agg{}
			m[g] = a
		}
		sz := int64(len(it.Key()) + len(it.Value()))
		a.n++
		a.bytes += sz
		total.n++
		total.bytes += sz
	}
	if err := it.Error(); err != nil {
		return err
	}
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	sort.Slice(names, func(i, j int) bool { return m[names[i]].bytes > m[names[j]].bytes })
	fmt.Printf("%s.db: %d keys, %s live data\n", name, total.n, human(total.bytes))
	for i, k := range names {
		if i == 12 {
			fmt.Printf("  ... %d more groups\n", len(names)-i)
			break
		}
		fmt.Printf("  %-32s %10d keys %10s\n", k, m[k].n, human(m[k].bytes))
	}
	return nil
}

func human(b int64) string {
	const u = 1024
	if b < u {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(u), 0
	for n := b / u; n >= u; n /= u {
		div *= u
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGT"[exp])
}

func runStats(dataDir string, o options) error {
	dir, err := resolve(dataDir, &o)
	if err != nil {
		return err
	}
	for _, name := range []string{"blockstore", "state", "tx_index", "evidence", "application"} {
		if !dbutil.Exists(dir, name) {
			continue
		}
		db, err := dbutil.OpenComet(name, o.backend, dir)
		if err != nil {
			return err
		}
		it, err := db.Iterator(nil, nil)
		if err == nil {
			err = tally(name, it)
		}
		db.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}
