package app

import (
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

var collators = struct {
	sync.Mutex
	by map[string]*collate.Collator
}{by: map[string]*collate.Collator{}}

// compareNames orders names as the language loc does, whatever their case
// and accents, and the numbers in them by value: ep2 before ep10. In
// Chinese, names that start in Chinese come first, by their pinyin, as
// Windows' Explorer lists them.
func compareNames(loc, x, y string) int {
	if strings.HasPrefix(loc, "zh") {
		if hx, hy := startsHan(x), startsHan(y); hx != hy {
			if hx {
				return -1
			}
			return 1
		}
	}
	collators.Lock()
	defer collators.Unlock()
	c := collators.by[loc]
	if c == nil {
		c = collate.New(language.Make(loc), collate.Numeric, collate.Loose)
		collators.by[loc] = c
	}
	return c.CompareString(x, y)
}

func startsHan(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return unicode.Is(unicode.Han, r)
}
