package ui

import (
	"image"
	"slices"
)

// The grid in the App: each tile keeps its cell on its paneBase, the
// shares of the columns and lines live in a.grid (one per workspace).

// normalizeGrid gives every tile a cell before the layout. Without any
// cell (an old layout, another layout until now) the tiles take the cells
// of the fixed tiles layout. A tile without a cell, or whose cell an
// earlier tile already holds, is placed as a new pane. Empty columns and
// lines go.
func (a *App) normalizeGrid(tiles []Pane) {
	for _, p := range a.panes {
		if b := p.Base(); !isTile(p) && b.away == 0 {
			b.cell = image.Point{}
		}
	}
	cells := make([]image.Point, len(tiles))
	any := false
	for i, p := range tiles {
		cells[i] = p.Base().cell
		any = any || cells[i] != (image.Point{})
	}
	if !any {
		cells = autoCells(len(tiles))
		cols, rows := gridSize(cells)
		a.grid = gridFromRatios(cols, rows, a.ratio, a.ratio2)
	} else {
		seen := map[image.Point]bool{}
		var pending []int
		for i, c := range cells {
			if c.X < 1 || c.Y < 1 || seen[c] {
				cells[i] = image.Point{}
				pending = append(pending, i)
				continue
			}
			seen[c] = true
		}
		if len(pending) > 0 {
			anchor := -1
			for _, p := range []Pane{a.activeTile(), a.lastTile} {
				if i := slices.Index(tiles, p); p != nil && i >= 0 && cells[i] != (image.Point{}) {
					anchor = i
					break
				}
			}
			// Each one goes right of the one placed before it: they
			// keep their order.
			for _, i := range pending {
				cells, a.grid = placeNew(cells, a.grid, i, anchor)
				anchor = i
			}
		}
	}
	cells, a.grid = compactGrid(cells, a.grid)
	cols, rows := gridSize(cells)
	a.grid = gridShares{Cols: fillShares(a.grid.Cols, cols), Rows: fillShares(a.grid.Rows, rows)}
	for i, p := range tiles {
		p.Base().cell = cells[i]
	}
}

// gridNeighbor returns the tile closest to p's cell, the one on its left
// first: a tile that floats or leaves comes back next to it.
func (a *App) gridNeighbor(p Pane) Pane {
	c := p.Base().cell
	var best Pane
	bestD := 0
	for _, q := range a.panes {
		qc := q.Base().cell
		if q == p || !isTile(q) || qc.X < 1 {
			continue
		}
		dx, dy := qc.X-c.X, qc.Y-c.Y
		d := 2*(absInt(dx)+absInt(dy)) + boolInt(dx >= 0)
		if best == nil || d < bestD {
			best, bestD = q, d
		}
	}
	return best
}

// gridTiles lists the tiles and their cells, made consistent first.
func (a *App) gridTiles() ([]Pane, []image.Point) {
	var tiles []Pane
	for _, p := range a.panes {
		if isTile(p) {
			tiles = append(tiles, p)
		}
	}
	a.normalizeGrid(tiles)
	cells := make([]image.Point, len(tiles))
	for i, p := range tiles {
		cells[i] = p.Base().cell
	}
	return tiles, cells
}

// moveTile moves the active tile to the next column or line (h, j, k, l
// as left, down, up, right): mod+shift+h/j/k/l in the tiles layout.
func (a *App) moveTile(dir string) {
	tiles, cells := a.gridTiles()
	i := slices.Index(tiles, a.activeTile())
	if i < 0 {
		return
	}
	cells, a.grid = moveCell(cells, a.grid, i, dir)
	for k, p := range tiles {
		p.Base().cell = cells[k]
	}
	a.relayout()
}

// gridResizeChar resizes the column (h, l) or the line (k, j) of the
// active tile; = gives every column and line an equal share.
func (a *App) gridResizeChar(r rune, step float64) {
	tiles, cells := a.gridTiles()
	if r == '=' {
		cols, rows := gridSize(cells)
		a.grid = gridShares{Cols: equalShares(cols), Rows: equalShares(rows)}
		return
	}
	i := slices.Index(tiles, a.activeTile())
	if i < 0 {
		return
	}
	c := cells[i]
	switch r {
	case 'h':
		a.grid.Cols = resizeShare(a.grid.Cols, c.X-1, -step)
	case 'l':
		a.grid.Cols = resizeShare(a.grid.Cols, c.X-1, step)
	case 'k':
		a.grid.Rows = resizeShare(a.grid.Rows, c.Y-1, -step)
	case 'j':
		a.grid.Rows = resizeShare(a.grid.Rows, c.Y-1, step)
	}
}
