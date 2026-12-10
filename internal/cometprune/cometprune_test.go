package cometprune

import "testing"

func TestMakePlan(t *testing.T) {
	cases := []struct {
		name                     string
		base, height, state, app int64
		keep                     uint64
		retain                   int64
		clamped                  bool
	}{
		{"normal", 1, 1000, 1000, 1000, 100, 901, false},
		{"block saved, state not applied", 1, 1001, 1000, 1000, 100, 901, false},
		{"app behind", 1, 1000, 1000, 800, 100, 801, true},
		{"already pruned", 950, 1000, 1000, 1000, 100, 950, false},
		{"keep one", 1, 1000, 1000, 1000, 1, 1000, false},
	}
	for _, c := range cases {
		p, err := MakePlan(c.base, c.height, c.state, c.app, c.keep)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if p.RetainHeight != c.retain || p.Clamped != c.clamped {
			t.Errorf("%s: retain=%d clamped=%v, want %d %v", c.name, p.RetainHeight, p.Clamped, c.retain, c.clamped)
		}
	}
	if _, err := MakePlan(0, 0, 0, 0, 10); err == nil {
		t.Error("empty store accepted")
	}
}
