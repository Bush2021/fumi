package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestPersonWords(t *testing.T) {
	for typed, want := range map[string][]personWord{
		"":                   nil,
		"ada ":               nil,
		"OR":                 nil,
		"is:unread":          nil,
		"from:":              nil,
		"https://ada":        nil,
		"ada":                {{key: "with:", text: "ada"}},
		"-ada":               {{before: "-", key: "with:", text: "ada"}},
		"(ada":               {{before: "(", key: "with:", text: "ada"}},
		"is:unread ada":      {{before: "is:unread ", key: "with:", text: "ada"}},
		"is:unread ada love": {{before: "is:unread ", key: "with:", text: "ada love"}, {before: "is:unread ada ", key: "with:", text: "love"}},
		"a b c d":            {{before: "a ", key: "with:", text: "b c d"}, {before: "a b c ", key: "with:", text: "d"}},
		"x From:ada":         {{before: "x ", lead: "From:", key: "From:", text: "ada"}},
		"to:\"ada l":         {{lead: "to:\"", key: "to:", text: "ada l"}},
		"to:\"ada l\"":       nil,
	} {
		got := personWords(typed)
		if len(got) != len(want) {
			t.Errorf("%q: %+v, want %+v", typed, got, want)
			continue
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("%q: %+v, want %+v", typed, got[i], want[i])
			}
		}
	}
}

// typeSearch types q in the empty search field, and waits for the lookup
// that starts once typing pauses.
func (h *harness) typeSearch(q string) {
	h.search("")
	h.settle()
	h.searchField.Focus()
	h.tt.Type(q)
	h.settle()
	h.settle()
}

func TestSearchPeople(t *testing.T) {
	h := newHarness(t, false)
	h.typeSearch("林")
	if !h.tt.HasText("搜索“林”") || !h.tt.HasExactText("lin@example.com") {
		t.Fatalf("no suggestions: %q", h.tt.Texts())
	}
	h.shot(t, "search-people")

	// Enter searches for the word as typed.
	h.tt.Key(0, ui.KeyEnter)
	h.settle()
	if q := h.list.source().query; q != "林" || h.tt.HasText("搜索“林”") {
		t.Fatalf("query %q: %q", q, h.tt.Texts())
	}

	// A person takes the place of the word alone.
	h.typeSearch("is:unread 林")
	h.tt.Key(0, ui.KeyDown)
	h.tt.Key(0, ui.KeyEnter)
	h.settle()
	if q := h.list.source().query; q != "is:unread with:lin@example.com " || !h.tt.HasText("本周周报") {
		t.Fatalf("query %q: %q", q, h.tt.Texts())
	}

	// from: keeps its key, and finds the addresses no one replies to too.
	h.typeSearch("from:git")
	h.tt.Key(0, ui.KeyDown)
	h.tt.Key(0, ui.KeyEnter)
	h.settle()
	if q := h.list.source().query; q != "from:notifications@github.com " || !h.tt.HasText("[Bush2021/fumi]") {
		t.Fatalf("query %q: %q", q, h.tt.Texts())
	}

	// Escape closes the suggestions, then clears the search.
	h.typeSearch("林")
	h.tt.Key(0, ui.KeyEscape)
	h.settle()
	if h.typed.Peek() != "林" || h.tt.HasText("搜索“林”") {
		t.Fatalf("Escape: %q, %q", h.typed.Peek(), h.tt.Texts())
	}
	h.tt.Key(0, ui.KeyEscape)
	h.settle()
	if h.typed.Peek() != "" || h.list.source().query != "" {
		t.Fatalf("second Escape: %q, %q", h.typed.Peek(), h.list.source().query)
	}
	// No one of that name: nothing to choose from.
	h.typeSearch("zzz")
	if h.tt.HasText("搜索“zzz”") {
		t.Fatalf("suggestions for no one: %q", h.tt.Texts())
	}
}
