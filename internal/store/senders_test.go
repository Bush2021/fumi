package store

import (
	"slices"
	"testing"
)

func TestFromSenders(t *testing.T) {
	s := open(t)
	boxes, _ := s.SetMailboxes("a", []Mailbox{{Name: "INBOX", Role: RoleInbox}, {Name: "Junk", Role: RoleJunk}, {Name: "Sent", Role: RoleSent}, {Name: "Work"}})
	id := map[string]int64{}
	for _, b := range boxes {
		id[b.Name] = b.ID
	}
	s.AddMessages([]Message{
		{Account: "a", Mailbox: id["INBOX"], UID: 1, MessageID: "1", From: Address{"Spam", "Spam@x.com"}},
		{Account: "a", Mailbox: id["Work"], UID: 1, MessageID: "2", From: Address{"Spam", "spam@x.com"}},
		{Account: "a", Mailbox: id["Junk"], UID: 1, MessageID: "3", From: Address{"Spam", "spam@x.com"}},
		{Account: "a", Mailbox: id["Sent"], UID: 1, MessageID: "4", From: Address{"Spam", "spam@x.com"}},
		{Account: "a", Mailbox: id["INBOX"], UID: 2, MessageID: "5", From: Address{"Lin", "lin@x.com"}},
	})
	got, err := s.FromSenders(0, []string{"spam@x.com"})
	if err != nil || len(got) != 1 || len(got["a"]) != 2 {
		t.Fatalf("%v %v", got, err)
	}
	ids := slices.Sorted(slices.Values(got["a"]))
	if after, _ := s.FromSenders(ids[0], []string{"spam@x.com"}); !slices.Equal(after["a"], ids[1:]) {
		t.Errorf("after %d: %v", ids[0], after)
	}
	if none, _ := s.FromSenders(0, nil); len(none) != 0 {
		t.Errorf("no senders: %v", none)
	}
	if got, _ := s.WithMessageIDs(id["Work"], []string{"2", "1", "9"}); len(got) != 1 || got[0].MessageID != "2" || got[0].Thread == 0 {
		t.Errorf("by Message-ID %+v", got)
	}
}
