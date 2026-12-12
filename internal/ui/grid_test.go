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
