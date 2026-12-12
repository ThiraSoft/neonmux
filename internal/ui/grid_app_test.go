package ui

import (
	"encoding/json"
	"image"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/ThiraSoft/neonmux/internal/theme"
)

// cellsOf lists the cells of the tiles, in pane order.
func cellsOf(a *App) []image.Point {
	var out []image.Point
	for _, p := range a.panes {
		if isTile(p) {
			out = append(out, p.Base().cell)
		}
	}
	return out
}

func gridApp(n int) (*App, []Pane) {
	a, ps := testApp(make([]bool, n)...)
	a.layout = "tiles"
	a.ratio, a.ratio2 = 0.5, 0.5
	a.relayout()
	return a, ps
}

func TestNewPaneNewColumn(t *testing.T) {
	a, ps := gridApp(2)
	a.setFocus(0)
	a.addPane(&fakePane{})
	wantCells(t, cellsOf(a), pts(1, 1, 3, 1, 2, 1)...)
	if a.focused() == ps[0] || a.focused() == ps[1] {
		t.Fatal("the new pane should have the focus")
	}
	for i, r := range gridRects(cellsOf(a), a.grid, area300) {
		if r.Min.Y != 0 || r.Max.Y != 300 {
			t.Fatalf("rect %d = %v, want the full height", i, r)
		}
	}
}

func TestSwapMovesInTiles(t *testing.T) {
	a, ps := gridApp(3)
	a.setFocus(2)
	a.do("swap.left")
	wantCells(t, cellsOf(a), pts(1, 1, 2, 1, 1, 2)...)
	if a.focused() != ps[2] {
		t.Fatal("the focus should stay on the moved pane")
	}
	b, qs := gridApp(3)
	b.layout = "columns"
	for i, r := range tile("columns", 3, area300, 0.5, 0.5) {
		qs[i].Base().target = r
	}
	b.setFocus(2)
	b.do("swap.left")
	if b.panes[1] != qs[2] || b.panes[2] != qs[1] {
		t.Fatalf("columns: panes not swapped: %v", ids(b.panes))
	}
}

func TestGarageLeavesCell(t *testing.T) {
	a, ps := gridApp(3)
	a.park(ps[1])
	a.relayout()
	// {1,1} and {2,2} remain: no column or line is empty, each pane
	// grows to a full column.
	wantCells(t, cellsOf(a), pts(1, 1, 2, 2)...)
	if ps[1].Base().cell != (image.Point{}) {
		t.Fatalf("a parked pane keeps no cell: %v", ps[1].Base().cell)
	}
	// Floating then back to a tile: a new pane right of the active tile.
	a, ps = gridApp(3)
	ps[0].Base().geom = floatGeom{X: 0.1, Y: 0.1, W: 0.5, H: 0.5}
	a.setFocus(0)
	a.do("pane.float")
	if ps[0].Base().cell != (image.Point{}) {
		t.Fatal("a floating pane keeps no cell")
	}
	wantCells(t, cellsOf(a), pts(1, 1, 1, 2)...)
	a.setFocus(1) // the tile in {1,1}
	a.setFocus(0)
	a.do("pane.float")
	wantCells(t, cellsOf(a), pts(2, 1, 1, 1, 1, 2)...)
}

func TestWorkspaceKeepsCells(t *testing.T) {
	a, _ := gridApp(3)
	a.setFocus(1)
	a.do("swap.left") // pane 2 joins column 1 at line 1: {1,2} {1,1} {2,2}
	before := cellsOf(a)
	wantCells(t, before, pts(1, 2, 1, 1, 2, 2)...)
	a.do("ws.2")
	a.do("ws.1")
	wantCells(t, cellsOf(a), before...)
	a.setFocus(0)
	a.do("ws.move.3")
	a.do("ws.3")
	wantCells(t, cellsOf(a), pts(1, 1)...)
}

func TestDuplicateCellReplaced(t *testing.T) {
	a, ps := gridApp(2)
	ps[0].Base().cell, ps[1].Base().cell = image.Pt(1, 1), image.Pt(1, 1)
	a.relayout()
	c := cellsOf(a)
	if c[0] == c[1] {
		t.Fatalf("same cell: %v", c)
	}
	r := gridRects(c, a.grid, area300)
	if r[0].Overlaps(r[1]) {
		t.Fatalf("overlap: %v", r)
	}
}

func TestResizeGrid(t *testing.T) {
	a, _ := gridApp(2)
	a.setFocus(0)
	a.mode = "resize"
	a.resizeChar('l')
	if !near(a.grid.Cols, []float64{0.54, 0.46}) {
		t.Fatalf("cols = %v", a.grid.Cols)
	}
	a.resizeChar('=')
	if !near(a.grid.Cols, []float64{0.5, 0.5}) {
		t.Fatalf("cols after = : %v", a.grid.Cols)
	}
	b, _ := gridApp(3) // {1,1} {2,1} {2,2}
	b.setFocus(1)
	b.resizeChar('j')
	if !near(b.grid.Rows, []float64{0.54, 0.46}) {
		t.Fatalf("rows = %v", b.grid.Rows)
	}
}

func TestFullTilesNewPaneTakesCell(t *testing.T) {
	a, ps := gridApp(2)
	a.cfg.MaxPanes = 2
	a.setFocus(0)
	n := &fakePane{}
	a.addPane(n)
	if !isParked(ps[0]) || n.cell != image.Pt(1, 1) {
		t.Fatalf("the new pane should take the cell of the parked one: %v", n.cell)
	}
	wantCells(t, cellsOf(a), pts(1, 1, 2, 1)...)
}

func TestGridRoundTrip(t *testing.T) {
	t.Setenv("NEONMUX_STATE", t.TempDir())
	a, _ := testApp()
	a.layout, a.ratio, a.ratio2 = "tiles", 0.5, 0.5
	a.focus = -1
	var ps []Pane
	for i := range 3 {
		h := NewHelpPane(i + 1)
		a.addPane(h)
		ps = append(ps, h)
	}
	ps[0].Base().cell, ps[1].Base().cell, ps[2].Base().cell = image.Pt(1, 1), image.Pt(1, 2), image.Pt(2, 1)
	a.grid = gridShares{Cols: []float64{0.3, 0.7}, Rows: []float64{0.5, 0.5}}
	a.relayout()
	a.setFocus(0)
	a.do("ws.2") // workspace 1 hidden, with its grid
	a.addPane(NewHelpPane(9))
	a.addPane(NewHelpPane(10))
	a.grid = gridShares{Cols: []float64{0.8, 0.2}, Rows: []float64{1}}
	a.relayout()
	data, _ := json.Marshal(a.layoutState())
	if err := os.WriteFile(layoutPath(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	b := &App{cfg: DefaultConfig(), theme: theme.Get("neon-tokyo"), layout: "tiles", ratio: 0.5, ratio2: 0.5}
	if !b.restoreLayout() {
		t.Fatal("restore refused")
	}
	if !near(b.grid.Cols, []float64{0.8, 0.2}) {
		t.Fatalf("shown workspace: cols %v", b.grid.Cols)
	}
	wantCells(t, cellsOf(b), pts(1, 1, 2, 1)...)
	b.do("ws.1")
	wantCells(t, cellsOf(b), pts(1, 1, 1, 2, 2, 1)...)
	if !near(b.grid.Cols, []float64{0.3, 0.7}) {
		t.Fatalf("hidden workspace: cols %v", b.grid.Cols)
	}
}

func TestGridFromOldLayout(t *testing.T) {
	t.Setenv("NEONMUX_STATE", t.TempDir())
	old := `{"version":1,"layout":"tiles","ratio":0.6,"ratio2":0.4,"focus":0,"zoomed":false,
"panes":[{"kind":"help"},{"kind":"help"},{"kind":"help"}]}`
	if err := os.MkdirAll(filepath.Dir(layoutPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(layoutPath(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	b := &App{cfg: DefaultConfig(), theme: theme.Get("neon-tokyo"), layout: "tiles", ratio: 0.5, ratio2: 0.5}
	if !b.restoreLayout() {
		t.Fatal("restore refused")
	}
	got := gridRects(cellsOf(b), b.grid, area300)
	if want := tile("tiles", 3, area300, 0.6, 0.4); !reflect.DeepEqual(got, want) {
		t.Fatalf("grid %v, before %v", got, want)
	}
}

func TestPendingTilesKeepOrder(t *testing.T) {
	// Panes added in another layout come back to the tiles in their order.
	a, ps := gridApp(1)
	a.layout = "columns"
	a.setFocus(0)
	a.addPane(&fakePane{})
	a.addPane(&fakePane{})
	a.focus = slices.Index(a.panes, ps[0])
	a.noteFocus()
	a.layout = "tiles"
	a.relayout()
	wantCells(t, cellsOf(a), pts(1, 1, 2, 1, 3, 1)...)
}

func TestFloatRoundTripComesBack(t *testing.T) {
	// A tile floated and put back returns next to where it was, not at
	// the far right.
	a, ps := gridApp(3) // {1,1} {2,1} {2,2}
	a.setFocus(2)
	a.do("swap.right") // pane 3 to column 3: {1,1} {2,1} {3,2}
	a.setFocus(1)
	ps[1].Base().geom = floatGeom{X: 0.1, Y: 0.1, W: 0.5, H: 0.5}
	a.do("pane.float")
	a.do("pane.float")
	wantCells(t, cellsOf(a), pts(1, 1, 2, 1, 3, 2)...)
}

func TestSavedCellBounded(t *testing.T) {
	// A hand-edited cell far out of range is dropped: the tile is placed
	// as a new pane instead of a huge grid being allocated.
	if c := (paneState{Cell: []int{1000000000, 1}}).cell(); c != (image.Point{}) {
		t.Fatalf("cell = %v", c)
	}
	if c := (paneState{Cell: []int{2, maxTotalPanes}}).cell(); c != image.Pt(2, maxTotalPanes) {
		t.Fatalf("cell in range = %v", c)
	}
}
