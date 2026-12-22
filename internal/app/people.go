package app

import (
	"log"
	"slices"
	"strings"
	"time"
	"unicode"

	kit "github.com/Bush2021/mygo-kit"

	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

const (
	// peopleDelay is how long typing in the search field pauses before
	// people are looked up.
	peopleDelay = 150 * time.Millisecond
	// peopleMax is the most people suggested.
	peopleMax = 3
)

// personWord is the end of a search that may name a person.
type personWord struct {
	// before is the search up to what choosing a person replaces, lead what
	// was typed of the term before the name, as from:, and key the key of
	// the term that takes its place.
	before, lead, key string
	text              string
}

// personWords returns what the end of the search typed may name a person
// by: the value of a from:, to:, cc: or with: term, or else words, with the
// two before the last one first, as a full name, then the last one alone.
func personWords(typed string) []personWord {
	start, quoted := 0, false
	for i, r := range typed {
		switch {
		case r == '"':
			quoted = !quoted
		case !quoted && (unicode.IsSpace(r) || r == '(' || r == ')'):
			start = i + len(string(r))
		}
	}
	term := typed[start:]
	if strings.HasPrefix(term, "-") {
		start++
		term = term[1:]
	}
	before := typed[:start]
	if key, value, ok := strings.Cut(term, ":"); ok {
		name := strings.TrimPrefix(value, "\"")
		if !slices.Contains([]string{"from", "to", "cc", "with"}, strings.ToLower(key)) || strings.TrimSpace(name) == "" || strings.Contains(name, "\"") {
			return nil
		}
		return []personWord{{before: before, lead: term[:len(term)-len(name)], key: key + ":", text: name}}
	}
	plain := func(w string) bool { return w != "" && w != "OR" && !strings.ContainsAny(w, "\":()") && w[0] != '-' }
	if !plain(term) {
		return nil
	}
	last := personWord{before: before, key: "with:", text: term}
	whole := last
	for range 2 {
		rest, ok := strings.CutSuffix(whole.before, " ")
		if !ok {
			break
		}
		w := rest[strings.LastIndexAny(rest, " ()\"")+1:]
		if !plain(w) {
			break
		}
		whole.before, whole.text = rest[:len(rest)-len(w)], w+" "+whole.text
	}
	if whole == last {
		return []personWord{last}
	}
	return []personWord{whole, last}
}

// peopleFound are the people a word of the search field names.
type peopleFound struct {
	word   personWord
	people []store.Contact
}

// lookUpPeople looks for the people the search typed may name, once typing
// pauses, among the mail of the accounts the list shows.
func (a *App) lookUpPeople() {
	if a.lookingUp != nil {
		a.lookingUp()
	}
	a.lookingUp = a.c.After(peopleDelay, func() {
		a.lookingUp = nil
		typed := a.typed.Peek()
		words := personWords(typed)
		if len(words) == 0 {
			a.suggested.Set(peopleFound{})
			return
		}
		src := a.list.src.Peek()
		account := src.account
		if src.unified {
			account = ""
		}
		var own []string
		for _, acc := range a.accounts.List {
			for _, id := range acc.Identities() {
				own = append(own, id.Email)
			}
		}
		go func() {
			var found peopleFound
			for _, w := range words {
				people, err := a.store.SearchContacts(account, w.text, peopleMax, own...)
				if err != nil {
					log.Printf("search contacts: %v", err)
				}
				if len(people) > 0 {
					found = peopleFound{w, people}
					break
				}
			}
			a.post(func() {
				if a.typed.Peek() == typed {
					a.suggested.Set(found)
				}
			})
		}()
	})
}

// searchSuggestions are the search as typed, then the people its end may
// name. Those found for what was typed before stay while they still fit,
// until the next are found.
func (a *App) searchSuggestions() []kit.Suggestion {
	typed, found := a.typed.Get(), a.suggested.Get()
	name, ok := strings.CutPrefix(typed, found.word.before+found.word.lead)
	if !ok || strings.TrimSpace(name) == "" {
		return nil
	}
	name = strings.ToLower(name)
	var out []kit.Suggestion
	for _, p := range found.people {
		if !strings.Contains(strings.ToLower(p.Name), name) && !strings.Contains(p.Addr, name) {
			continue
		}
		addr := p.Addr
		if strings.ContainsAny(addr, " ()") {
			addr = "\"" + addr + "\""
		}
		row := kit.Suggestion{Text: p.Name, Detail: p.Addr, Query: found.word.before + found.word.key + addr + " "}
		if p.Name == "" || p.Name == p.Addr {
			row.Text, row.Detail = p.Addr, ""
		}
		out = append(out, row)
	}
	if len(out) == 0 {
		return nil
	}
	return append([]kit.Suggestion{{Text: locales.SearchFor(strings.TrimSpace(typed)), Query: typed}}, out...)
}
