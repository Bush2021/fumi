package app

import (
	"fmt"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestFolders(t *testing.T) {
	h := newHarness(t, false)
	f := h.fake()
	proj := h.box("Projects")
	menu := func(item string) {
		t.Helper()
		if err := h.tt.RightClick("Projects"); err != nil {
			t.Fatal(err)
		}
		h.tt.Frame()
		if err := h.tt.ChooseMenuItem(item); err != nil {
			t.Fatalf("%v: %q", err, h.tt.Menu())
		}
		h.settle()
	}
	menu("新建子文件夹…")
	if !h.tt.HasText("在“Projects”里新建文件夹") {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.tt.Type("a/b")
	h.tt.Click("新建")
	h.settle()
	if h.folder.err.Peek() != "名字里不能有“/”。" || len(f.boxes) != 0 {
		t.Fatalf("%q %q", h.folder.err.Peek(), f.boxes)
	}
	h.folder.name.Set("Fumi")
	h.tt.Click("新建")
	h.settle()
	if h.folder.err.Peek() != "这里已经有“Fumi”了。" {
		t.Fatalf("%q", h.folder.err.Peek())
	}
	h.folder.name.Set("Design")
	h.shot(t, "new-folder")
	h.tt.Click("新建")
	h.settle()
	if h.folder.open.Peek() || !slices.Equal(f.boxes, []string{fmt.Sprint("create ", proj.ID, " Design")}) {
		t.Fatalf("%+v %q", h.folder, f.boxes)
	}

	menu("重命名…")
	if h.folder.name.Peek() != "Projects" {
		t.Fatalf("name %q", h.folder.name.Peek())
	}
	h.folder.name.Set("Work")
	h.tt.Click("重命名")
	h.settle()
	if f.boxes[1] != fmt.Sprint("rename ", proj.ID, " Work") {
		t.Fatalf("%q", f.boxes)
	}

	menu("删除文件夹…")
	if !h.tt.HasText("删除文件夹“Projects”？") {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.tt.Click("删除")
	h.settle()
	if f.boxes[2] != fmt.Sprint("delete ", proj.ID) {
		t.Fatalf("%q", f.boxes)
	}

	// The inbox is no folder of the user's.
	h.tt.RightClick("收件箱")
	h.tt.Frame()
	if err := h.tt.ChooseMenuItem("重命名…"); err == nil {
		h.settle()
		if h.folder.open.Peek() {
			t.Error("the inbox renamed")
		}
	}
}

func TestDragToFolder(t *testing.T) {
	h := newHarness(t, false)
	from, ok := h.tt.Find("GitHub")
	to, ok2 := h.tt.Find("Projects")
	if !ok || !ok2 {
		t.Fatalf("%q", h.tt.Texts())
	}
	x, y := from.X+from.W/2, from.Y+from.H/2
	h.tt.Press(ui.Point{X: x, Y: y}, 0)
	for i := 1; i <= 10; i++ {
		h.tt.MoveTo(ui.Point{X: x + (to.X+to.W/2-x)*float32(i)/10, Y: y + (to.Y+to.H/2-y)*float32(i)/10})
		h.tt.Frame()
	}
	h.tt.Release(to.Center())
	h.settle()
	moves := h.moves()
	if len(moves) != 1 || moves[0].Dest != h.box("Projects").ID {
		t.Fatalf("moves %+v, %q", moves, h.tt.Texts())
	}
	if h.tt.HasText("GitHub") || !h.tt.HasText("已将会话移到“Projects”") {
		t.Errorf("%q", h.tt.Texts())
	}
}
