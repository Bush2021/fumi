package app

import (
	"slices"
	"testing"
)

func TestCompareNames(t *testing.T) {
	names := []string{"ep10", "Zoe", "ep2", "张三", "Émile", "alice", "阿明", "Bob"}
	for _, c := range []struct {
		loc  string
		want []string
	}{
		{"zh-Hans", []string{"阿明", "张三", "alice", "Bob", "Émile", "ep2", "ep10", "Zoe"}},
		{"en", []string{"alice", "Bob", "Émile", "ep2", "ep10", "Zoe", "张三", "阿明"}},
	} {
		got := slices.Clone(names)
		slices.SortStableFunc(got, func(x, y string) int { return compareNames(c.loc, x, y) })
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.loc, got, c.want)
		}
	}
}
