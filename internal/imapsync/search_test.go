package imapsync

import (
	"reflect"
	"testing"

	"github.com/emersion/go-imap/v2"
)

func TestCriteriaWith(t *testing.T) {
	c, ok := criteria("with:ada")
	field := func(key string) imap.SearchCriteria {
		return imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{{Key: key, Value: "ada"}}}
	}
	want := &imap.SearchCriteria{Or: [][2]imap.SearchCriteria{{field("From"), {Or: [][2]imap.SearchCriteria{{field("To"), field("Cc")}}}}}}
	if !ok || !reflect.DeepEqual(c, want) {
		t.Errorf("criteria %+v, %v", c, ok)
	}
}
