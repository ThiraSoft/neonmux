package ui

import (
	"image"
	"math"
	"reflect"
	"testing"
)

var pts = cellPts

func wantRects(t *testing.T, got []image.Rectangle, want ...image.Rectangle) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rects:\n got %v\nwant %v", got, want)
	}
}

var area300 = rect(0, 0, 300, 300)

func TestGridBigLeft(t *testing.T) {
	r := gridRects(pts(1, 1, 2, 1, 2, 2, 2, 3), gridShares{}, area300)
	wantRects(t, r, rect(0, 0, 150, 300), rect(150, 0, 300, 100), rect(150, 100, 300, 200), rect(150, 200, 300, 300))
}

func TestGridTopWide(t *testing.T) {
	r := gridRects(pts(1, 1, 1, 2, 2, 2, 3, 2), gridShares{}, area300)
	wantRects(t, r, rect(0, 0, 300, 150), rect(0, 150, 100, 300), rect(100, 150, 200, 300), rect(200, 150, 300, 300))
}

func TestGridDiagonal(t *testing.T) {
	r := gridRects(pts(1, 1, 2, 2), gridShares{}, area300)
	wantRects(t, r, rect(0, 0, 150, 300), rect(150, 0, 300, 300))
}

func TestGridThreeTwo(t *testing.T) {
	r := gridRects(pts(1, 1, 2, 1, 3, 1, 1, 2, 3, 2), gridShares{}, area300)
	wantRects(t, r, rect(0, 0, 100, 150), rect(100, 0, 200, 300), rect(200, 0, 300, 150),
		rect(0, 150, 100, 300), rect(200, 150, 300, 300))
}

func TestGridShares(t *testing.T) {
	r := gridRects(pts(1, 1, 2, 1), gridShares{Cols: []float64{0.25, 0.75}}, area300)
	wantRects(t, r, rect(0, 0, 75, 300), rect(75, 0, 300, 300))
}

func TestGridManyColumns(t *testing.T) {
	var cells []image.Point
	for i := 1; i <= 8; i++ {
		cells = append(cells, image.Pt(i, 1))
	}
	for i, r := range gridRects(cells, gridShares{}, rect(0, 0, 5, 10)) {
		if r.Dx() < 1 || r.Dy() < 1 {
			t.Fatalf("rect %d = %v", i, r)
		}
	}
}

func TestAutoCells(t *testing.T) {
	want := map[int][]image.Point{
		1: pts(1, 1),
		2: pts(1, 1, 2, 1),
		3: pts(1, 1, 2, 1, 2, 2),
		4: pts(1, 1, 2, 1, 1, 2, 2, 2),
		5: pts(1, 1, 2, 1, 3, 1, 1, 2, 2, 2),
	}
	for n, w := range want {
		if got := autoCells(n); !reflect.DeepEqual(got, w) {
			t.Fatalf("autoCells(%d) = %v, want %v", n, got, w)
		}
	}
	for n := 1; n <= 4; n++ {
		got := gridRects(autoCells(n), gridShares{}, area300)
		if w := tile("tiles", n, area300, 0.5, 0.5); !reflect.DeepEqual(got, w) {
			t.Fatalf("n=%d: grid %v, tile %v", n, got, w)
		}
	}
}

func TestCompactGrid(t *testing.T) {
	cells, g := compactGrid(pts(1, 1, 3, 1, 3, 3), gridShares{Cols: []float64{0.2, 0.3, 0.5}, Rows: []float64{0.4, 0.3, 0.3}})
	if !reflect.DeepEqual(cells, pts(1, 1, 2, 1, 2, 2)) {
		t.Fatalf("cells = %v", cells)
	}
	if !reflect.DeepEqual(g.Cols, []float64{0.2, 0.5}) || !reflect.DeepEqual(g.Rows, []float64{0.4, 0.3}) {
		t.Fatalf("shares = %v", g)
	}
}

func near(a, b []float64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if math.Abs(a[i]-b[i]) > 1e-9 {
			return false
		}
	}
	return true
}

func wantCells(t *testing.T, got []image.Point, want ...image.Point) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("cells: got %v, want %v", got, want)
	}
}

func TestMoveLeftInsert(t *testing.T) {
	c, _ := moveCell(pts(1, 1, 2, 1, 2, 2), gridShares{}, 2, "left")
	wantCells(t, c, pts(1, 1, 2, 1, 1, 2)...)
}

func TestMoveLeftOccupied(t *testing.T) {
	c, _ := moveCell(pts(1, 1, 1, 2, 2, 1), gridShares{}, 2, "left")
	wantCells(t, c, pts(1, 2, 1, 3, 1, 1)...)
}

func TestMoveRightEdge(t *testing.T) {
	c, g := moveCell(pts(1, 1, 2, 1, 2, 2), gridShares{}, 2, "right")
	wantCells(t, c, pts(1, 1, 2, 1, 3, 2)...)
	if len(g.Cols) != 3 || len(g.Rows) != 2 {
		t.Fatalf("shares = %v", g)
	}
	c, _ = moveCell(pts(1, 1, 2, 1), gridShares{}, 1, "right")
	wantCells(t, c, pts(1, 1, 2, 1)...)
}

func TestMoveUpSwap(t *testing.T) {
	c, _ := moveCell(pts(1, 1, 2, 1, 2, 2), gridShares{}, 2, "up")
	wantCells(t, c, pts(1, 1, 2, 2, 2, 1)...)
}

func TestMoveUpEdge(t *testing.T) {
	c, g := moveCell(pts(1, 1, 2, 1), gridShares{}, 0, "up")
	wantCells(t, c, pts(1, 1, 2, 2)...)
	if len(g.Rows) != 2 {
		t.Fatalf("shares = %v", g)
	}
}

func TestMoveDownEmpty(t *testing.T) {
	c, _ := moveCell(pts(1, 1, 2, 1, 2, 2), gridShares{}, 0, "down")
	wantCells(t, c, pts(1, 2, 2, 1, 2, 2)...)
}

func TestMoveDownEdge(t *testing.T) {
	// The pane goes to a new line 3; line 2, left empty, goes away
	// (spec: the line a pane leaves disappears), so nothing moves.
	c, g := moveCell(pts(1, 1, 1, 2, 2, 1), gridShares{}, 1, "down")
	wantCells(t, c, pts(1, 1, 1, 2, 2, 1)...)
	if len(g.Rows) != 2 {
		t.Fatalf("shares = %v", g)
	}
}

func TestPlaceNew(t *testing.T) {
	c, _ := placeNew(pts(1, 1, 2, 1, 0, 0), gridShares{}, 2, 0)
	wantCells(t, c, pts(1, 1, 3, 1, 2, 1)...)
	c, _ = placeNew(pts(1, 1, 2, 1, 0, 0), gridShares{}, 2, -1)
	wantCells(t, c, pts(1, 1, 2, 1, 3, 1)...)
	c, _ = placeNew(pts(0, 0), gridShares{}, 0, -1)
	wantCells(t, c, pts(1, 1)...)
}

func TestResizeShare(t *testing.T) {
	if got := resizeShare([]float64{0.5, 0.5}, 0, 0.04); !near(got, []float64{0.54, 0.46}) {
		t.Fatalf("got %v", got)
	}
	if got := resizeShare([]float64{0.88, 0.12}, 0, 0.04); !near(got, []float64{0.9, 0.1}) {
		t.Fatalf("upper bound: %v", got)
	}
	if got := resizeShare([]float64{0.12, 0.88}, 0, -0.04); !near(got, []float64{0.1, 0.9}) {
		t.Fatalf("lower bound: %v", got)
	}
	if got := resizeShare([]float64{1}, 0, 0.04); !near(got, []float64{1}) {
		t.Fatalf("single: %v", got)
	}
}

func TestGridFromRatios(t *testing.T) {
	g := gridFromRatios(2, 2, 0.6, 0.3)
	if !near(g.Cols, []float64{0.6, 0.4}) || !near(g.Rows, []float64{0.3, 0.7}) {
		t.Fatalf("2x2: %v", g)
	}
	g = gridFromRatios(3, 1, 0.6, 0.3)
	if !near(g.Cols, []float64{1.0 / 3, 1.0 / 3, 1.0 / 3}) || !near(g.Rows, []float64{1}) {
		t.Fatalf("3x1: %v", g)
	}
}

func TestCompactGridLastColumnGone(t *testing.T) {
	// A pane of the last column closed: its share goes, the others stay.
	cells, g := compactGrid(pts(1, 1, 2, 1), gridShares{Cols: []float64{0.2, 0.3, 0.5}, Rows: []float64{1}})
	wantCells(t, cells, pts(1, 1, 2, 1)...)
	if !reflect.DeepEqual(g.Cols, []float64{0.2, 0.3}) {
		t.Fatalf("cols = %v", g.Cols)
	}
}
