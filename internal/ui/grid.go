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
