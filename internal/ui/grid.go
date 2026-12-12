package ui

import (
	"image"
	"math"
)

// The tiles layout is a grid shared by the workspace: each tile owns a
// cell, X the column and Y the line, both from 1. {0,0} means no cell.
// The grid has as many columns and lines as the cells use; a tile grows
// over the empty cells around it, first in height then in width, one
// tile after the other in pane order.

// gridShares holds the proportions of the columns and lines. A slice
// whose length differs from the grid's means equal shares.
type gridShares struct {
	Cols, Rows []float64
}

// gridSize is the number of columns and lines the cells use.
func gridSize(cells []image.Point) (cols, rows int) {
	for _, c := range cells {
		cols, rows = max(cols, c.X), max(rows, c.Y)
	}
	return cols, rows
}

// gridBounds cuts [lo, hi) into n spans by the shares: n+1 bounds.
func gridBounds(lo, hi, n int, shares []float64) []int {
	b := make([]int, n+1)
	size := hi - lo
	sum := 0.0
	if len(shares) == n {
		for _, s := range shares {
			sum += s
		}
	}
	if sum <= 0 {
		for i := range b {
			b[i] = lo + size*i/n
		}
	} else {
		acc := 0.0
		for i := range n {
			b[i] = lo + int(float64(size)*acc/sum)
			acc += shares[i]
		}
		b[n] = hi
	}
	if size >= n {
		// Every span keeps at least one pixel.
		for i := 1; i <= n; i++ {
			b[i] = max(b[i], b[i-1]+1)
		}
		for i := n - 1; i >= 0; i-- {
			b[i] = min(b[i], b[i+1]-1)
		}
	}
	return b
}

// gridSpans grows each tile over the empty cells: the columns and lines
// it covers, as [left, right] and [top, bottom], 1-based.
func gridSpans(cells []image.Point) (cs, rs [][2]int) {
	cols, rows := gridSize(cells)
	claimed := make([][]int, cols+2)
	for c := range claimed {
		claimed[c] = make([]int, rows+2)
		for l := range claimed[c] {
			claimed[c][l] = -1
		}
	}
	for i, p := range cells {
		if p.X > 0 && p.Y > 0 && claimed[p.X][p.Y] < 0 {
			claimed[p.X][p.Y] = i
		}
	}
	free := func(c, l int) bool { return c >= 1 && c <= cols && l >= 1 && l <= rows && claimed[c][l] < 0 }
	cs, rs = make([][2]int, len(cells)), make([][2]int, len(cells))
	for i, p := range cells {
		if p.X < 1 || p.Y < 1 {
			continue
		}
		c := p.X
		top, bottom := p.Y, p.Y
		for free(c, top-1) {
			top--
			claimed[c][top] = i
		}
		for free(c, bottom+1) {
			bottom++
			claimed[c][bottom] = i
		}
		colFree := func(c int) bool {
			for l := top; l <= bottom; l++ {
				if !free(c, l) {
					return false
				}
			}
			return true
		}
		left, right := c, c
		for colFree(left - 1) {
			left--
			for l := top; l <= bottom; l++ {
				claimed[left][l] = i
			}
		}
		for colFree(right + 1) {
			right++
			for l := top; l <= bottom; l++ {
				claimed[right][l] = i
			}
		}
		cs[i], rs[i] = [2]int{left, right}, [2]int{top, bottom}
	}
	return cs, rs
}

// gridRects gives each cell its rectangle in area, after growth.
func gridRects(cells []image.Point, g gridShares, area image.Rectangle) []image.Rectangle {
	out := make([]image.Rectangle, len(cells))
	cols, rows := gridSize(cells)
	if cols == 0 || rows == 0 {
		return out
	}
	xb := gridBounds(area.Min.X, area.Max.X, cols, g.Cols)
	yb := gridBounds(area.Min.Y, area.Max.Y, rows, g.Rows)
	cs, rs := gridSpans(cells)
	for i := range cells {
		if cs[i][0] == 0 {
			continue
		}
		r := image.Rect(xb[cs[i][0]-1], yb[rs[i][0]-1], xb[cs[i][1]], yb[rs[i][1]])
		// A grid wider than the area: overlap rather than an empty pane.
		r.Max.X = max(r.Max.X, r.Min.X+1)
		r.Max.Y = max(r.Max.Y, r.Min.Y+1)
		out[i] = r
	}
	return out
}

// autoCells gives n tiles the cells of the fixed tiles layout: master
// left and a stack on the right up to 3, a 2x2 grid for 4, then
// ceil(sqrt(n)) columns filled line by line.
func autoCells(n int) []image.Point {
	switch n {
	case 0:
		return nil
	case 1:
		return cellPts(1, 1)
	case 2:
		return cellPts(1, 1, 2, 1)
	case 3:
		return cellPts(1, 1, 2, 1, 2, 2)
	}
	cols := int(math.Ceil(math.Sqrt(float64(n))))
	out := make([]image.Point, n)
	for i := range out {
		out[i] = image.Pt(i%cols+1, i/cols+1)
	}
	return out
}

func cellPts(xy ...int) []image.Point {
	out := make([]image.Point, 0, len(xy)/2)
	for i := 0; i+1 < len(xy); i += 2 {
		out = append(out, image.Pt(xy[i], xy[i+1]))
	}
	return out
}

// compactGrid drops the columns and lines no cell uses, with their
// shares, and renumbers the cells.
func compactGrid(cells []image.Point, g gridShares) ([]image.Point, gridShares) {
	cols, rows := gridSize(cells)
	// Shares longer than the grid: the last columns or lines lost their
	// panes, and their shares go with them.
	cols, rows = max(cols, len(g.Cols)), max(rows, len(g.Rows))
	usedC, usedR := make([]bool, cols+1), make([]bool, rows+1)
	for _, p := range cells {
		if p.X > 0 && p.Y > 0 {
			usedC[p.X], usedR[p.Y] = true, true
		}
	}
	remap := func(used []bool, shares []float64) ([]int, []float64) {
		n := len(used) - 1
		idx := make([]int, len(used))
		var out []float64
		keep := len(shares) == n
		k := 0
		for i := 1; i <= n; i++ {
			if used[i] {
				k++
				idx[i] = k
				if keep {
					out = append(out, shares[i-1])
				}
			}
		}
		return idx, out
	}
	ci, cshares := remap(usedC, g.Cols)
	ri, rshares := remap(usedR, g.Rows)
	out := make([]image.Point, len(cells))
	for i, p := range cells {
		if p.X > 0 && p.Y > 0 {
			out[i] = image.Pt(ci[p.X], ri[p.Y])
		}
	}
	return out, gridShares{Cols: cshares, Rows: rshares}
}

// equalShares is n equal parts.
func equalShares(n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = 1 / float64(n)
	}
	return out
}

// fillShares returns shares of length n that sum to 1: equal parts when
// the length or the sum does not fit.
func fillShares(s []float64, n int) []float64 {
	sum := 0.0
	for _, v := range s {
		sum += v
	}
	if len(s) != n || sum <= 0 {
		return equalShares(n)
	}
	out := make([]float64, n)
	for i, v := range s {
		out[i] = v / sum
	}
	return out
}

// insertShare adds a part at index at (0-based), the mean of the others,
// then renormalizes.
func insertShare(s []float64, n, at int) []float64 {
	s = fillShares(s, n)
	mean := 1.0
	if n > 0 {
		mean = 1 / float64(n)
	}
	out := make([]float64, 0, n+1)
	out = append(out, s[:at]...)
	out = append(out, mean)
	out = append(out, s[at:]...)
	return fillShares(out, n+1)
}

// insertCol makes room for a column at col (1-based): the cells from col
// on move right.
func insertCol(cells []image.Point, g gridShares, col int) ([]image.Point, gridShares) {
	cols, rows := gridSize(cells)
	for i, p := range cells {
		if p.X >= col {
			cells[i].X++
		}
	}
	return cells, gridShares{Cols: insertShare(g.Cols, cols, col-1), Rows: fillShares(g.Rows, rows)}
}

// insertRow makes room for a line at row (1-based).
func insertRow(cells []image.Point, g gridShares, row int) ([]image.Point, gridShares) {
	cols, rows := gridSize(cells)
	for i, p := range cells {
		if p.Y >= row {
			cells[i].Y++
		}
	}
	return cells, gridShares{Cols: fillShares(g.Cols, cols), Rows: insertShare(g.Rows, rows, row-1)}
}

// placeNew puts cell i, which has none, in a new column right of the
// active tile, at its line. Without an active tile it goes right of the
// last column, line 1, or to {1,1} in an empty grid.
func placeNew(cells []image.Point, g gridShares, i, active int) ([]image.Point, gridShares) {
	cells = append([]image.Point(nil), cells...)
	cells[i] = image.Point{}
	cols, _ := gridSize(cells)
	if cols == 0 {
		cells[i] = image.Pt(1, 1)
		return cells, gridShares{Cols: []float64{1}, Rows: []float64{1}}
	}
	at := image.Pt(cols+1, 1)
	if active >= 0 && active < len(cells) && active != i && cells[active].X > 0 {
		at = cells[active].Add(image.Pt(1, 0))
	}
	cells, g = insertCol(cells, g, at.X)
	cells[i] = at
	return compactGrid(cells, g)
}

// moveCell moves tile i to the next column or line (left, right, up,
// down). Sideways it joins the column at its line, pushing down the tiles
// from there; up and down it swaps with the nearest tile of its column.
// At an edge a new column or line opens. Empty columns and lines go.
func moveCell(cells []image.Point, g gridShares, i int, dir string) ([]image.Point, gridShares) {
	cells = append([]image.Point(nil), cells...)
	cols, rows := gridSize(cells)
	g = gridShares{Cols: fillShares(g.Cols, cols), Rows: fillShares(g.Rows, rows)}
	p := cells[i]
	if p.X < 1 {
		return cells, g
	}
	switch dir {
	case "left", "right":
		c := p.X - 1
		if dir == "right" {
			c = p.X + 1
		}
		if c < 1 {
			cells, g = insertCol(cells, g, 1)
			c = 1
		} else if c > cols {
			cells, g = insertCol(cells, g, cols+1)
		}
		l := cells[i].Y
		taken := false
		for j, q := range cells {
			if j != i && q == image.Pt(c, l) {
				taken = true
			}
		}
		if taken {
			_, rows := gridSize(cells)
			last := 0
			for j, q := range cells {
				if j != i && q.X == c {
					last = max(last, q.Y)
				}
			}
			if last >= rows {
				g.Rows = insertShare(g.Rows, rows, rows)
			}
			for j, q := range cells {
				if j != i && q.X == c && q.Y >= l {
					cells[j].Y++
				}
			}
		}
		cells[i] = image.Pt(c, l)
	case "up", "down":
		step := -1
		if dir == "down" {
			step = 1
		}
		near := -1
		for j, q := range cells {
			if j == i || q.X != p.X || (q.Y-p.Y)*step <= 0 {
				continue
			}
			if near < 0 || (q.Y-p.Y)*step < (cells[near].Y-p.Y)*step {
				near = j
			}
		}
		switch {
		case near >= 0:
			cells[i].Y, cells[near].Y = cells[near].Y, p.Y
		case step < 0 && p.Y == 1:
			cells, g = insertRow(cells, g, 1)
			cells[i].Y = 1
		case step > 0 && p.Y == rows:
			cells, g = insertRow(cells, g, rows+1)
			cells[i].Y = rows + 1
		default:
			cells[i].Y += step
		}
	}
	return compactGrid(cells, g)
}

// resizeShare grows part i by delta, kept between 0.1 and 0.9; the other
// parts give or take in proportion.
func resizeShare(shares []float64, i int, delta float64) []float64 {
	n := len(shares)
	s := fillShares(shares, n)
	if n < 2 || i < 0 || i >= n {
		return s
	}
	v := min(0.9, max(0.1, s[i]+delta))
	rest := 1 - s[i]
	for j := range s {
		if j == i {
			continue
		}
		if rest > 0 {
			s[j] = s[j] / rest * (1 - v)
		} else {
			s[j] = (1 - v) / float64(n-1)
		}
	}
	s[i] = v
	return s
}

// gridFromRatios turns the old ratio and ratio2 into shares: two columns
// split by ratio, two lines by ratio2, equal parts otherwise.
func gridFromRatios(cols, rows int, ratio, ratio2 float64) gridShares {
	g := gridShares{Cols: equalShares(cols), Rows: equalShares(rows)}
	if cols == 2 && ratio > 0 && ratio < 1 {
		g.Cols = []float64{ratio, 1 - ratio}
	}
	if rows == 2 && ratio2 > 0 && ratio2 < 1 {
		g.Rows = []float64{ratio2, 1 - ratio2}
	}
	return g
}
