package app

import (
	"slices"
	"testing"
)

func TestUnreadOutside(t *testing.T) {
	h := newHarness(t, false)
	var shown []string
	var counts []int
	h.trayIcons = [2][]byte{[]byte("plain"), []byte("dot")}
	h.setTrayIcon = func(png []byte) { shown = append(shown, string(png)) }
	h.setBadgeCount = func(n int) { counts = append(counts, n) }
	h.showUnread()
	if !slices.Equal(shown, []string{"dot"}) || !slices.Equal(counts, []int{2}) {
		t.Fatalf("with unread mail the tray shows %q, the taskbar %v", shown, counts)
	}
	h.act(verbRead, h.list.threads.Peek(), 0)
	h.settle()
	if !slices.Equal(shown, []string{"dot", "plain"}) || !slices.Equal(counts, []int{2, 0}) {
		t.Errorf("with every thread read the tray shows %q, the taskbar %v", shown, counts)
	}
}
